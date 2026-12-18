package planning_test

import (
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/internal/storage"
	"github.com/KameronKales/planfi-cli/planning"
)

func openLoanLinkageStores() []struct {
	name string
	open func(t *testing.T) (*planning.Household, household.Store)
} {
	return []struct {
		name string
		open func(t *testing.T) (*planning.Household, household.Store)
	}{
		{"memory", func(t *testing.T) (*planning.Household, household.Store) {
			st := memory.New()
			h, err := planning.WithStore(st)
			if err != nil {
				t.Fatal(err)
			}
			return h, st
		}},
		{"sqlite", func(t *testing.T) (*planning.Household, household.Store) {
			requireSQLite(t)
			h, err := planning.Open(t.Context(), filepath.Join(t.TempDir(), "loan-linkage.sqlite"))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = h.Close() })
			return h, nil
		}},
	}
}

func TestLenderLoanPropertyLinkageAndMetadataRevisions(t *testing.T) {
	ctx := t.Context()

	// Strict JSON decoding and round-trip on planning.LenderLoan.
	var decodedLoan planning.LenderLoan
	rawLoan := `{"id":"oak-mtg","date":"2021-03-01","principal":{"currency":"USD","amount":"350000.00"},"propertyId":"home.oak_ave-1","autopayAccountId":"checking.joint_01"}`
	if err := json.Unmarshal([]byte(rawLoan), &decodedLoan); err != nil {
		t.Fatalf("unmarshal LenderLoan with metadata: %v", err)
	}
	if decodedLoan.PropertyID != "home.oak_ave-1" || decodedLoan.AutopayAccountID != "checking.joint_01" {
		t.Fatalf("decoded metadata mismatch: %+v", decodedLoan)
	}
	var legacyLoan planning.LenderLoan
	if err := json.Unmarshal([]byte(`{"id":"legacy-mtg","date":"2021-03-01","principal":{"currency":"USD","amount":"350000.00"}}`), &legacyLoan); err != nil {
		t.Fatalf("unmarshal legacy LenderLoan: %v", err)
	}
	if legacyLoan.PropertyID != "" || legacyLoan.AutopayAccountID != "" {
		t.Fatalf("expected empty metadata on legacy LenderLoan: %+v", legacyLoan)
	}
	legacyBytes, err := json.Marshal(legacyLoan)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(legacyBytes), "propertyId") || strings.Contains(string(legacyBytes), "autopayAccountId") {
		t.Fatalf("expected omitempty for empty metadata on LenderLoan, got %s", string(legacyBytes))
	}
	for _, badJSON := range []string{
		`{"id":"oak-mtg","date":"2021-03-01","principal":{"currency":"USD","amount":"350000.00"},"propertyId":null}`,
		`{"id":"oak-mtg","date":"2021-03-01","principal":{"currency":"USD","amount":"350000.00"},"autopayAccountId":null}`,
		`{"id":"oak-mtg","date":"2021-03-01","principal":{"currency":"USD","amount":"350000.00"},"unknownField":"x"}`,
	} {
		var tmp planning.LenderLoan
		if err := json.Unmarshal([]byte(badJSON), &tmp); !errors.Is(err, planning.ErrInvalidInput) {
			t.Fatalf("expected ErrInvalidInput for %s, got %v", badJSON, err)
		}
	}

	for _, st := range openLoanLinkageStores() {
		t.Run(st.name, func(t *testing.T) {
			h, _ := st.open(t)

			// Format validation errors at exact JSON Pointers with zero writes.
			for _, tc := range []struct {
				name    string
				loan    planning.LenderLoan
				pointer string
			}{
				{
					name: "invalid propertyId uppercase",
					loan: planning.LenderLoan{
						ID: "loan-bad-prop", Date: "2024-01-01", Principal: planning.USDFromCents(100000),
						PropertyID: "HomeOak",
					},
					pointer: "/propertyId",
				},
				{
					name: "invalid propertyId leading dot",
					loan: planning.LenderLoan{
						ID: "loan-bad-prop2", Date: "2024-01-01", Principal: planning.USDFromCents(100000),
						PropertyID: ".home",
					},
					pointer: "/propertyId",
				},
				{
					name: "invalid propertyId too long",
					loan: planning.LenderLoan{
						ID: "loan-bad-prop3", Date: "2024-01-01", Principal: planning.USDFromCents(100000),
						PropertyID: "a" + strings.Repeat("b", 64),
					},
					pointer: "/propertyId",
				},
				{
					name: "invalid autopayAccountId spaces",
					loan: planning.LenderLoan{
						ID: "loan-bad-auto", Date: "2024-01-01", Principal: planning.USDFromCents(100000),
						AutopayAccountID: "main checking",
					},
					pointer: "/autopayAccountId",
				},
				{
					name: "invalid autopayAccountId slash",
					loan: planning.LenderLoan{
						ID: "loan-bad-auto2", Date: "2024-01-01", Principal: planning.USDFromCents(100000),
						AutopayAccountID: "acct/1",
					},
					pointer: "/autopayAccountId",
				},
			} {
				_, err := h.SaveLenderLoan(ctx, tc.loan)
				assertRealEstateInvalidPointer(t, err, tc.pointer)
			}

			// Missing PropertyID rejected at /propertyId with zero writes.
			_, err := h.SaveLenderLoan(ctx, planning.LenderLoan{
				ID:         "loan-missing-prop",
				Date:       "2024-01-01",
				Principal:  planning.USDFromCents(20000000),
				PropertyID: "nonexistent-home",
			})
			assertRealEstateInvalidPointer(t, err, "/propertyId")
			if loans, err := h.ListLenderLoans(ctx, planning.ListLenderLoansRequest{IncludeArchived: true}); err != nil || len(loans) != 0 {
				t.Fatalf("expected zero persisted loans after invalid/missing saves, got %+v (%v)", loans, err)
			}

			// Create two active properties (including dots/underscores in IDs) and one archived property.
			p1 := samplePrimaryProperty()
			p1.ID = "home.oak_1"
			p1Rec, err := h.SaveRealEstateProperty(ctx, planning.SaveRealEstatePropertyRequest{Property: p1})
			if err != nil {
				t.Fatal(err)
			}
			p2 := sampleRentalProperty("")
			p2.ID = "rental.maple_2"
			p2Rec, err := h.SaveRealEstateProperty(ctx, planning.SaveRealEstatePropertyRequest{Property: p2})
			if err != nil {
				t.Fatal(err)
			}
			pArch := sampleConvertedProperty()
			pArch.ID = "archived-birch"
			pArchRec, err := h.SaveRealEstateProperty(ctx, planning.SaveRealEstatePropertyRequest{Property: pArch})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := h.ArchiveRealEstateProperty(ctx, pArchRec.Property.ID, pArchRec.Revision); err != nil {
				t.Fatal(err)
			}

			// Linking loan to archived property fails closed at /propertyId with zero writes.
			_, err = h.SaveLenderLoan(ctx, planning.LenderLoan{
				ID:         "loan-arch-prop",
				Date:       "2024-01-01",
				Principal:  planning.USDFromCents(20000000),
				PropertyID: pArchRec.Property.ID,
			})
			assertRealEstateInvalidPointer(t, err, "/propertyId")

			// Create loan without metadata, then perform metadata-only edits and verify revision bumps.
			l1, err := h.SaveLenderLoan(ctx, planning.LenderLoan{
				ID:        "oak-mortgage",
				Date:      "2021-03-01",
				Principal: planning.USDFromCents(32000000),
			})
			if err != nil || l1.Revision == "" {
				t.Fatalf("initial SaveLenderLoan: %+v (%v)", l1, err)
			}

			// Stale revision on metadata-only edit fails with ErrRevisionConflict.
			l1Stale := l1
			l1Stale.AutopayAccountID = "checking.main_01"
			l1Stale.Revision = "stale-rev"
			if _, err := h.SaveLenderLoan(ctx, l1Stale); !errors.Is(err, planning.ErrRevisionConflict) {
				t.Fatalf("expected ErrRevisionConflict on stale metadata edit, got %v", err)
			}

			// Metadata-only edit (AutopayAccountID) bumps revision and persists.
			l1EditAuto := l1
			l1EditAuto.AutopayAccountID = "checking.main_01"
			l2, err := h.SaveLenderLoan(ctx, l1EditAuto)
			if err != nil || l2.Revision == l1.Revision || l2.AutopayAccountID != "checking.main_01" || l2.PropertyID != "" {
				t.Fatalf("autopayAccountId metadata edit failed: l1=%+v l2=%+v err=%v", l1, l2, err)
			}

			// Metadata-only edit (PropertyID) bumps revision and persists.
			l2EditProp := l2
			l2EditProp.PropertyID = p1Rec.Property.ID
			l3, err := h.SaveLenderLoan(ctx, l2EditProp)
			if err != nil || l3.Revision == l2.Revision || l3.PropertyID != p1Rec.Property.ID || l3.AutopayAccountID != "checking.main_01" {
				t.Fatalf("propertyId metadata edit failed: l2=%+v l3=%+v err=%v", l2, l3, err)
			}

			// Idempotent retry with identical fields does not bump revision.
			l3Retry, err := h.SaveLenderLoan(ctx, l3)
			if err != nil || l3Retry.Revision != l3.Revision || l3Retry != l3 {
				t.Fatalf("expected idempotent retry to preserve revision: want %+v, got %+v (%v)", l3, l3Retry, err)
			}

			// Symmetric consistency: linking p1 -> oak-mortgage succeeds (matching PropertyID).
			p1Linked := p1Rec.Property
			p1Linked.LenderLoanID = l3.ID
			p1Rev2, err := h.SaveRealEstateProperty(ctx, planning.SaveRealEstatePropertyRequest{
				Property: p1Linked,
				Revision: p1Rec.Revision,
			})
			if err != nil || p1Rev2.Revision != "2" || p1Rev2.Property.LenderLoanID != l3.ID {
				t.Fatalf("consistent bidirectional link on p1 failed: %+v (%v)", p1Rev2, err)
			}

			// Bidirectional conflict direction A: SaveRealEstateProperty on p2 referencing oak-mortgage
			// fails closed with invalid_input at /property/lenderLoanId (since oak-mortgage.PropertyID == p1) and zero mutation.
			p2Conflict := p2Rec.Property
			p2Conflict.LenderLoanID = l3.ID
			_, err = h.SaveRealEstateProperty(ctx, planning.SaveRealEstatePropertyRequest{
				Property: p2Conflict,
				Revision: p2Rec.Revision,
			})
			assertRealEstateInvalidPointer(t, err, "/property/lenderLoanId")
			gotP2, err := h.GetRealEstateProperty(ctx, p2Rec.Property.ID)
			if err != nil || gotP2.Revision != "1" || gotP2.Property.LenderLoanID != "" {
				t.Fatalf("p2 mutated after bidirectional conflict: %+v (%v)", gotP2, err)
			}

			// Bidirectional conflict direction B: SaveLenderLoan changing oak-mortgage.PropertyID to p2
			// fails closed with invalid_input at /propertyId (since active p1.LenderLoanID == oak-mortgage) and zero mutation.
			l3Conflict := l3
			l3Conflict.PropertyID = p2Rec.Property.ID
			_, err = h.SaveLenderLoan(ctx, l3Conflict)
			assertRealEstateInvalidPointer(t, err, "/propertyId")
			listed, err := h.ListLenderLoans(ctx, planning.ListLenderLoansRequest{})
			if err != nil || len(listed) != 1 || listed[0].Revision != l3.Revision || listed[0].PropertyID != p1Rec.Property.ID {
				t.Fatalf("loan mutated after bidirectional conflict: %+v (%v)", listed, err)
			}

			// Multiple loans (e.g. second mortgage / HELOC) can point to p1 without conflicting with p1.LenderLoanID == oak-mortgage.
			heloc, err := h.SaveLenderLoan(ctx, planning.LenderLoan{
				ID:               "oak-heloc",
				Date:             "2023-01-01",
				Principal:        planning.USDFromCents(5000000),
				PropertyID:       p1Rec.Property.ID,
				AutopayAccountID: "checking.main_01",
			})
			if err != nil || heloc.PropertyID != p1Rec.Property.ID {
				t.Fatalf("expected second loan on same property to succeed: %+v (%v)", heloc, err)
			}

			// Direction B with another property linked first (loan has no PropertyID yet):
			// link p2 -> rental-mortgage via SaveRealEstateProperty, then try SaveLenderLoan(rental-mortgage, PropertyID: p1) -> rejected at /propertyId.
			rentalLoan, err := h.SaveLenderLoan(ctx, planning.LenderLoan{
				ID:        "rental-mortgage",
				Date:      "2021-03-01",
				Principal: planning.USDFromCents(40000000),
			})
			if err != nil {
				t.Fatal(err)
			}
			p2Linked := p2Rec.Property
			p2Linked.LenderLoanID = rentalLoan.ID
			p2Rev2, err := h.SaveRealEstateProperty(ctx, planning.SaveRealEstatePropertyRequest{
				Property: p2Linked,
				Revision: p2Rec.Revision,
			})
			if err != nil {
				t.Fatal(err)
			}
			rentalLoanConflict := rentalLoan
			rentalLoanConflict.PropertyID = p1Rec.Property.ID
			_, err = h.SaveLenderLoan(ctx, rentalLoanConflict)
			assertRealEstateInvalidPointer(t, err, "/propertyId")

			// Archiving p2 removes the active conflict so rental-mortgage can now be linked to active p1.
			if _, err := h.ArchiveRealEstateProperty(ctx, p2Rev2.Property.ID, p2Rev2.Revision); err != nil {
				t.Fatal(err)
			}
			rentalLoanMoved, err := h.SaveLenderLoan(ctx, rentalLoanConflict)
			if err != nil || rentalLoanMoved.Revision == rentalLoan.Revision || rentalLoanMoved.PropertyID != p1Rec.Property.ID {
				t.Fatalf("expected relink after archiving conflicting property to succeed: %+v (%v)", rentalLoanMoved, err)
			}

			// Clearing PropertyID (unlinking) bumps revision and persists empty PropertyID.
			unlinkReq := rentalLoanMoved
			unlinkReq.PropertyID = ""
			unlinked, err := h.SaveLenderLoan(ctx, unlinkReq)
			if err != nil || unlinked.Revision == rentalLoanMoved.Revision || unlinked.PropertyID != "" {
				t.Fatalf("expected unlinking PropertyID to succeed and bump revision: %+v (%v)", unlinked, err)
			}

			// If a linked property is archived later, re-saving the loan with that archived propertyId fails closed at /propertyId
			// until unlinked.
			if _, err := h.ArchiveRealEstateProperty(ctx, p1Rev2.Property.ID, p1Rev2.Revision); err != nil {
				t.Fatal(err)
			}
			_, err = h.SaveLenderLoan(ctx, l3)
			assertRealEstateInvalidPointer(t, err, "/propertyId")
			l3Unlink := l3
			l3Unlink.PropertyID = ""
			l4, err := h.SaveLenderLoan(ctx, l3Unlink)
			if err != nil || l4.Revision == l3.Revision || l4.PropertyID != "" {
				t.Fatalf("expected unlinking archived property from loan to succeed: %+v (%v)", l4, err)
			}
		})
	}
}

func TestRealEstateCostBasisAdjustmentAndDualWrite(t *testing.T) {
	ctx := t.Context()

	// JSON serialization rules: nil omitted, explicit $0.00 preserved, positive and negative signed USD preserved, null rejected.
	pNil := samplePrimaryProperty()
	nilBytes, err := json.Marshal(pNil)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(nilBytes), "costBasisAdjustmentUsd") {
		t.Fatalf("expected nil costBasisAdjustmentUsd to be omitted, got %s", string(nilBytes))
	}
	var legacyProp planning.RealEstateProperty
	if err := json.Unmarshal(nilBytes, &legacyProp); err != nil {
		t.Fatalf("unmarshal legacy RealEstateProperty: %v", err)
	}
	if legacyProp.CostBasisAdjustmentUSD != nil {
		t.Fatalf("expected nil CostBasisAdjustmentUSD on legacy payload, got %+v", legacyProp.CostBasisAdjustmentUSD)
	}

	zero := planning.USDFromCents(0)
	pZero := samplePrimaryProperty()
	pZero.CostBasisAdjustmentUSD = &zero
	zeroBytes, err := json.Marshal(pZero)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(zeroBytes), `"costBasisAdjustmentUsd":{"currency":"USD","amount":"0.00"}`) {
		t.Fatalf("expected explicit $0.00 costBasisAdjustmentUsd to be preserved, got %s", string(zeroBytes))
	}
	var decodedZero planning.RealEstateProperty
	if err := json.Unmarshal(zeroBytes, &decodedZero); err != nil {
		t.Fatalf("unmarshal explicit zero CostBasisAdjustmentUSD: %v", err)
	}
	if decodedZero.CostBasisAdjustmentUSD == nil || decodedZero.CostBasisAdjustmentUSD.Cents() != 0 {
		t.Fatalf("expected non-nil $0.00 after round-trip, got %+v", decodedZero.CostBasisAdjustmentUSD)
	}

	var nullProp planning.RealEstateProperty
	if err := json.Unmarshal([]byte(`{"id":"p1","name":"P","kind":"primary_residence","owner":"Alex","purchaseDate":"2020-01-01","purchasePrice":{"currency":"USD","amount":"100.00"},"costBasisAdjustmentUsd":null}`), &nullProp); !errors.Is(err, planning.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for null costBasisAdjustmentUsd, got %v", err)
	}

	for _, st := range openLoanLinkageStores() {
		t.Run(st.name, func(t *testing.T) {
			h, rawStore := st.open(t)

			// Base property has purchasePrice=$400,000 + closingCosts=$10,000 + capitalImprovements=$40,000 = $450,000.00.
			// 1. Positive adjustment (+$5,250.50) accepted and persisted.
			pos := planning.USDFromCents(525050)
			propPos := samplePrimaryProperty()
			propPos.ID = "home-pos-adj"
			propPos.CostBasisAdjustmentUSD = &pos
			rPos, err := h.SaveRealEstateProperty(ctx, planning.SaveRealEstatePropertyRequest{Property: propPos})
			if err != nil || rPos.Property.CostBasisAdjustmentUSD == nil || rPos.Property.CostBasisAdjustmentUSD.Cents() != 525050 {
				t.Fatalf("positive adjustment save failed: %+v (%v)", rPos, err)
			}
			// Mutating caller pointer must not mutate returned record.
			pos = planning.USDFromCents(999999)
			if rPos.Property.CostBasisAdjustmentUSD.Cents() != 525050 {
				t.Fatalf("returned CostBasisAdjustmentUSD aliased caller pointer")
			}

			// 2. Negative §1016 adjustment (-$2,000.00) accepted and persisted cleanly.
			neg2k := planning.USDFromCents(-200000)
			propNeg := rPos.Property
			propNeg.CostBasisAdjustmentUSD = &neg2k
			rNeg, err := h.SaveRealEstateProperty(ctx, planning.SaveRealEstatePropertyRequest{
				Property: propNeg,
				Revision: rPos.Revision,
			})
			if err != nil || rNeg.Revision != "2" || rNeg.Property.CostBasisAdjustmentUSD == nil || rNeg.Property.CostBasisAdjustmentUSD.Cents() != -200000 {
				t.Fatalf("negative -$2,000.00 adjustment save failed: %+v (%v)", rNeg, err)
			}
			gotNeg, err := h.GetRealEstateProperty(ctx, propNeg.ID)
			if err != nil || gotNeg.Property.CostBasisAdjustmentUSD == nil || gotNeg.Property.CostBasisAdjustmentUSD.Cents() != -200000 {
				t.Fatalf("get negative adjustment failed: %+v (%v)", gotNeg, err)
			}

			// Verify C0 dual-write revision envelope captured both rev 1 (+$5,250.50) and rev 2 (-$2,000.00).
			if rawStore != nil {
				var revCount int
				var rev1Payload, rev2Payload planning.RealEstateProperty
				if err := rawStore.View(ctx, func(tx household.Reader) error {
					rows, err := storage.Scan(tx, "realestate_rev")
					if err != nil {
						return err
					}
					for _, row := range rows {
						if len(row.Parts) == 0 || row.Parts[0] != propNeg.ID {
							continue
						}
						revCount++
						var stored storage.RevisionRecord
						if err := json.Unmarshal(row.Value, &stored); err != nil {
							return err
						}
						env, err := storage.DecodeVersioned[planning.RealEstateProperty]([]byte(stored.Envelope), 1, nil)
						if err != nil {
							return err
						}
						switch env.Revision {
						case "1":
							rev1Payload = env.Payload
						case "2":
							rev2Payload = env.Payload
						}
					}
					return nil
				}); err != nil {
					t.Fatalf("verify dual-write revisions: %v", err)
				}
				if revCount != 2 || rev1Payload.CostBasisAdjustmentUSD == nil || rev1Payload.CostBasisAdjustmentUSD.Cents() != 525050 ||
					rev2Payload.CostBasisAdjustmentUSD == nil || rev2Payload.CostBasisAdjustmentUSD.Cents() != -200000 {
					t.Fatalf("dual-write revision envelopes mismatch: count=%d rev1=%+v rev2=%+v", revCount, rev1Payload.CostBasisAdjustmentUSD, rev2Payload.CostBasisAdjustmentUSD)
				}
			}

			// 3. Explicit $0.00 adjustment is preserved (distinct from nil).
			zeroAdj := planning.USDFromCents(0)
			propZero := samplePrimaryProperty()
			propZero.ID = "home-zero-adj"
			propZero.CostBasisAdjustmentUSD = &zeroAdj
			rZero, err := h.SaveRealEstateProperty(ctx, planning.SaveRealEstatePropertyRequest{Property: propZero})
			if err != nil || rZero.Property.CostBasisAdjustmentUSD == nil || rZero.Property.CostBasisAdjustmentUSD.Cents() != 0 {
				t.Fatalf("explicit $0.00 adjustment failed: %+v (%v)", rZero, err)
			}
			gotZero, err := h.GetRealEstateProperty(ctx, propZero.ID)
			if err != nil || gotZero.Property.CostBasisAdjustmentUSD == nil || gotZero.Property.CostBasisAdjustmentUSD.Cents() != 0 {
				t.Fatalf("explicit $0.00 lost on reload: %+v (%v)", gotZero, err)
			}

			// 4. Exact $0.00 total basis boundary (-$450,000.00 on $450,000.00 base basis) is accepted.
			exactZeroBasis := planning.USDFromCents(-45000000)
			propBoundary := samplePrimaryProperty()
			propBoundary.ID = "home-zero-basis"
			propBoundary.CostBasisAdjustmentUSD = &exactZeroBasis
			rBoundary, err := h.SaveRealEstateProperty(ctx, planning.SaveRealEstatePropertyRequest{Property: propBoundary})
			if err != nil || rBoundary.Property.CostBasisAdjustmentUSD == nil || rBoundary.Property.CostBasisAdjustmentUSD.Cents() != -45000000 {
				t.Fatalf("exact $0.00 total basis boundary rejected: %+v (%v)", rBoundary, err)
			}

			// 5. Invalid adjustments: negative total basis (-$600,000.00, -$450,000.01, MinInt64) and positive int64 overflow.
			badCases := []struct {
				name   string
				mutate func(*planning.RealEstateProperty)
			}{
				{
					name: "negative -$600,000.00 drives basis negative",
					mutate: func(p *planning.RealEstateProperty) {
						v := planning.USDFromCents(-60000000)
						p.CostBasisAdjustmentUSD = &v
					},
				},
				{
					name: "one cent past zero basis (-$450,000.01)",
					mutate: func(p *planning.RealEstateProperty) {
						v := planning.USDFromCents(-45000001)
						p.CostBasisAdjustmentUSD = &v
					},
				},
				{
					name: "MinInt64 negative adjustment",
					mutate: func(p *planning.RealEstateProperty) {
						v := planning.USDFromCents(math.MinInt64)
						p.CostBasisAdjustmentUSD = &v
					},
				},
				{
					name: "positive int64 overflow",
					mutate: func(p *planning.RealEstateProperty) {
						p.PurchasePrice = planning.USDFromCents(math.MaxInt64 - 10)
						p.ClosingCosts = planning.USDFromCents(0)
						p.CapitalImprovements = planning.USDFromCents(5)
						v := planning.USDFromCents(100)
						p.CostBasisAdjustmentUSD = &v
					},
				},
			}
			for _, tc := range badCases {
				p := samplePrimaryProperty()
				p.ID = "home-invalid-adj"
				tc.mutate(&p)
				_, err := h.SaveRealEstateProperty(ctx, planning.SaveRealEstatePropertyRequest{Property: p})
				assertRealEstateInvalidPointer(t, err, "/property/costBasisAdjustmentUsd")
			}

			// Verify none of the rejected properties were persisted.
			if _, err := h.GetRealEstateProperty(ctx, "home-invalid-adj"); !errors.Is(err, household.ErrNotFound) {
				t.Fatalf("expected rejected property not to be persisted, got err=%v", err)
			}
		})
	}
}

func TestRealEstateLenderLoanReplayZeroDeltaCaseF3(t *testing.T) {
	ctx := t.Context()

	// Seed a synthetic legacy household containing pre-slice LenderLoan and RealEstateProperty JSON
	// payloads directly in storage (no PropertyID, AutopayAccountID, or costBasisAdjustmentUsd keys),
	// plus an active scenario and bank opening cash, and verify exact 0-cent replay parity across
	// LoanRegister, RealEstateProperty reads, project-real-estate, and Review.
	st := memory.New()
	legacyLoanPayload := `{"ID":"maple-mortgage","Date":"2021-03-01","Principal":40000000}`
	legacyPropDoc := `{"id":"rental-maple-duplex","name":"Maple Duplex","kind":"rental","owner":"Sam","purchaseDate":"2021-03-01","purchasePrice":{"currency":"USD","amount":"500000.00"},"closingCosts":{"currency":"USD","amount":"15000.00"},"landValue":{"currency":"USD","amount":"100000.00"},"inServiceDate":"2021-03-01","lenderLoanId":"maple-mortgage"}`
	legacyPropStored, err := json.Marshal(map[string]any{
		"revision":      1,
		"property_json": legacyPropDoc,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Update(ctx, func(tx storage.Writer) error {
		loanRec, err := json.Marshal(struct {
			Revision string
			Payload  string
		}{Revision: "legacy-rev-1", Payload: legacyLoanPayload})
		if err != nil {
			return err
		}
		if err := tx.Put(storage.K("budget", "@lender-loan/maple-mortgage"), loanRec); err != nil {
			return err
		}
		if err := tx.Put(storage.K("realestate", "rental-maple-duplex"), legacyPropStored); err != nil {
			return err
		}
		return nil
	}); err != nil {
		t.Fatalf("seed legacy payloads: %v", err)
	}

	h, err := planning.WithStore(st)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.SetOpeningCash(ctx, "2026-01-01", planning.USDFromCents(2500000), ""); err != nil {
		t.Fatal(err)
	}
	planRaw, err := os.ReadFile(filepath.Join("..", "examples", "plan.json"))
	if err != nil {
		t.Fatalf("read examples/plan.json: %v", err)
	}
	var plan planning.Plan
	if err := json.Unmarshal(planRaw, &plan); err != nil {
		t.Fatalf("unmarshal examples/plan.json: %v", err)
	}
	if _, err := h.CreateScenario(ctx, "base", plan); err != nil {
		t.Fatal(err)
	}

	// 1. Legacy RealEstateProperty read deserializes with CostBasisAdjustmentUSD == nil.
	propRec, err := h.GetRealEstateProperty(ctx, "rental-maple-duplex")
	if err != nil {
		t.Fatalf("GetRealEstateProperty legacy: %v", err)
	}
	if propRec.Property.CostBasisAdjustmentUSD != nil || propRec.Property.LenderLoanID != "maple-mortgage" || propRec.Revision != "1" {
		t.Fatalf("unexpected legacy property read: %+v", propRec)
	}

	// 2. Legacy LoanRegister deserializes with PropertyID == "" and AutopayAccountID == "" and exact balances.
	regBefore, err := h.LoanRegister(ctx, planning.LoanRegisterRequest{LoanID: "maple-mortgage", Date: "2026-06-15"})
	if err != nil {
		t.Fatalf("LoanRegister legacy: %v", err)
	}
	if regBefore.Loan.PropertyID != "" || regBefore.Loan.AutopayAccountID != "" {
		t.Fatalf("expected empty loan metadata on legacy LoanRegister: %+v", regBefore.Loan)
	}
	if regBefore.RemainingDebt.Cents() != 40000000 || regBefore.CashOutlay.Cents() != 0 {
		t.Fatalf("unexpected legacy LoanRegister amounts: %+v", regBefore)
	}

	// 3. project-real-estate produces exact baseline numbers.
	projReq := planning.RealEstateProjectionRequest{
		PropertyID: "rental-maple-duplex",
		TaxContext: planning.RealEstateTaxContext{
			TaxYear:                       2026,
			FilingStatus:                  "single",
			BaselineOrdinaryTaxableIncome: planning.USDFromCents(18000000),
			BaselineMAGI:                  new(planning.USDFromCents(19610000)),
		},
		Sale: planning.RealEstateSaleEvent{
			SaleDate:          "2026-06-15",
			GrossSaleProceeds: planning.USDFromCents(62000000),
			SellingCosts:      planning.USDFromCents(3720000),
		},
	}
	projBefore, err := h.ProjectRealEstate(ctx, projReq)
	if err != nil || projBefore.Status != "complete" || projBefore.Projection == nil {
		t.Fatalf("ProjectRealEstate legacy: %+v (%v)", projBefore, err)
	}
	// Total basis = $500,000 + $15,000 = $515,000.00; linked loan payoff = $400,000.00.
	if projBefore.Projection.TotalBasis.Cents() != 51500000 || projBefore.Projection.LinkedLoanPayoff.Cents() != 40000000 {
		t.Fatalf("unexpected legacy projection basis/payoff: %+v", projBefore.Projection)
	}

	// 4. Review produces exact baseline numbers.
	reviewBefore, err := h.Review(ctx, "base", "2026-06-15")
	if err != nil {
		t.Fatalf("Review before metadata: %v", err)
	}

	// Now attach loan metadata (PropertyID + AutopayAccountID) and a signed §1016 CostBasisAdjustmentUSD
	// on the property, and verify exact 0-cent replay delta on LoanRegister amounts, project-real-estate
	// tax/proceeds projection (formula unchanged), and Review!
	updatedLoan := regBefore.Loan
	updatedLoan.PropertyID = "rental-maple-duplex"
	updatedLoan.AutopayAccountID = "checking-main"
	savedLoan, err := h.SaveLenderLoan(ctx, updatedLoan)
	if err != nil || savedLoan.Revision == regBefore.Loan.Revision {
		t.Fatalf("attach loan metadata: %+v (%v)", savedLoan, err)
	}

	adj := planning.USDFromCents(-200000)
	updatedProp := propRec.Property
	updatedProp.CostBasisAdjustmentUSD = &adj
	savedProp, err := h.SaveRealEstateProperty(ctx, planning.SaveRealEstatePropertyRequest{
		Property: updatedProp,
		Revision: propRec.Revision,
	})
	if err != nil || savedProp.Revision != "2" {
		t.Fatalf("attach property costBasisAdjustmentUsd: %+v (%v)", savedProp, err)
	}

	regAfter, err := h.LoanRegister(ctx, planning.LoanRegisterRequest{LoanID: "maple-mortgage", Date: "2026-06-15"})
	if err != nil {
		t.Fatalf("LoanRegister after metadata: %v", err)
	}
	if regAfter.RemainingDebt != regBefore.RemainingDebt ||
		regAfter.PrincipalReduction != regBefore.PrincipalReduction ||
		regAfter.InterestExpense != regBefore.InterestExpense ||
		regAfter.CashOutlay != regBefore.CashOutlay ||
		regAfter.HouseholdCash != regBefore.HouseholdCash ||
		regAfter.NetAssets != regBefore.NetAssets {
		t.Fatalf("LoanRegister financial delta != 0: before=%+v after=%+v", regBefore, regAfter)
	}
	if regAfter.Loan.PropertyID != "rental-maple-duplex" || regAfter.Loan.AutopayAccountID != "checking-main" {
		t.Fatalf("LoanRegister missing updated metadata: %+v", regAfter.Loan)
	}

	projAfter, err := h.ProjectRealEstate(ctx, projReq)
	if err != nil || projAfter.Status != "complete" || projAfter.Projection == nil {
		t.Fatalf("ProjectRealEstate after adjustment: %+v (%v)", projAfter, err)
	}
	if !reflect.DeepEqual(projAfter.Projection, projBefore.Projection) {
		t.Fatalf("project-real-estate projection changed unexpectedly:\nbefore=%+v\nafter =%+v", projBefore.Projection, projAfter.Projection)
	}

	reviewAfter, err := h.Review(ctx, "base", "2026-06-15")
	if err != nil {
		t.Fatalf("Review after metadata: %v", err)
	}
	if !reflect.DeepEqual(reviewAfter, reviewBefore) {
		t.Fatalf("Review delta != 0:\nbefore=%+v\nafter =%+v", reviewBefore, reviewAfter)
	}
}
