package planning_test

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/internal/storage"
	"github.com/KameronKales/planfi-cli/planning"
)

func openDualWriteStore(t *testing.T, backend, filename string) (household.Store, *planning.Household) {
	t.Helper()
	ctx := context.Background()
	var st household.Store
	var err error
	if backend == "memory" {
		st = memory.New()
	} else {
		st, err = storage.OpenStore(ctx, filepath.Join(t.TempDir(), filename))
		if err != nil {
			if strings.Contains(err.Error(), "SQLite") {
				t.Skip(err)
			}
			t.Fatalf("OpenStore: %v", err)
		}
	}
	h, err := planning.WithStore(st)
	if err != nil {
		st.Close()
		t.Fatalf("WithStore: %v", err)
	}
	t.Cleanup(func() { _ = h.Close() })
	return st, h
}

func readEnvelopes[T any](t *testing.T, store household.Store, revCollection string, entityParts ...string) []storage.VersionedEnvelope[T] {
	t.Helper()
	var out []storage.VersionedEnvelope[T]
	if err := store.View(context.Background(), func(r household.Reader) error {
		rows, err := storage.Scan(r, revCollection, entityParts...)
		if err != nil {
			return err
		}
		for _, row := range rows {
			var rec storage.RevisionRecord
			if err := json.Unmarshal(row.Value, &rec); err != nil {
				return err
			}
			env, err := storage.DecodeVersioned[T]([]byte(rec.Envelope), 1, nil)
			if err != nil {
				return err
			}
			out = append(out, env)
		}
		return nil
	}); err != nil {
		t.Fatalf("read %s(%v): %v", revCollection, entityParts, err)
	}
	return out
}

func assertDateInRange(t *testing.T, label, got, minDate, maxDate string) {
	t.Helper()
	if got < minDate || got > maxDate {
		t.Fatalf("%s effectiveAt = %q, want within [%s, %s]", label, got, minDate, maxDate)
	}
}

func assertStoreVerifiesClean(t *testing.T, store household.Store) map[string]int64 {
	t.Helper()
	var records map[string]int64
	if err := store.View(context.Background(), func(r household.Reader) error {
		recs, issues, err := storage.VerifyReader(r, storage.Version)
		if err != nil {
			return err
		}
		if len(issues) != 0 {
			t.Fatalf("VerifyReader returned unexpected issues: %+v", issues)
		}
		records = recs
		return nil
	}); err != nil {
		t.Fatalf("VerifyReader view: %v", err)
	}
	return records
}

func TestEquityGrantDualWriteLifecycleAndLazySeed(t *testing.T) {
	ctx := context.Background()
	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			st, h := openDualWriteStore(t, backend, "equity-grant-dual.sqlite")

			shares1, err := planning.ParseShareQuantity("123.456789")
			if err != nil {
				t.Fatal(err)
			}
			shares2, err := planning.ParseShareQuantity("200.500000")
			if err != nil {
				t.Fatal(err)
			}
			strike1, err := planning.ParseUnitPrice("14.375")
			if err != nil {
				t.Fatal(err)
			}
			strike2, err := planning.ParseUnitPrice("18.625")
			if err != nil {
				t.Fatal(err)
			}

			// 1. Create ISO grant -> rev 1 with effectiveAt = grantDate.
			g1 := planning.EquityGrant{
				ID:             "iso-2024",
				Kind:           "iso",
				Symbol:         "SYNTH",
				Owner:          "Alex",
				Employer:       "Acme Corp",
				GrantDate:      "2024-03-15",
				TotalShares:    shares1,
				StrikePrice:    &strike1,
				ExpirationDate: "2034-03-15",
				VestingSchedule: []planning.EquityVestTranche{
					{ID: "tr-1", VestDate: "2025-03-15", Shares: shares1},
				},
			}
			created, err := h.SaveEquityGrant(ctx, planning.SaveEquityGrantRequest{Grant: g1})
			if err != nil || created.Revision != "1" {
				t.Fatalf("SaveEquityGrant create = (%+v, %v)", created, err)
			}

			// 2. Edit ISO grant -> rev 2 with effectiveAt = today UTC.
			beforeEdit := time.Now().UTC().Format("2006-01-02")
			g2 := g1
			g2.TotalShares = shares2
			g2.StrikePrice = &strike2
			g2.VestingSchedule = []planning.EquityVestTranche{
				{ID: "tr-1", VestDate: "2025-03-15", Shares: shares1},
			}
			edited, err := h.SaveEquityGrant(ctx, planning.SaveEquityGrantRequest{
				Grant:    g2,
				Revision: created.Revision,
			})
			afterEdit := time.Now().UTC().Format("2006-01-02")
			if err != nil || edited.Revision != "2" {
				t.Fatalf("SaveEquityGrant edit = (%+v, %v)", edited, err)
			}

			// 3. Stale revision conflict appends 0 revisions.
			if _, err := h.SaveEquityGrant(ctx, planning.SaveEquityGrantRequest{
				Grant:    g2,
				Revision: "1",
			}); !errors.Is(err, planning.ErrRevisionConflict) {
				t.Fatalf("expected ErrRevisionConflict on stale grant edit, got %v", err)
			}

			// 4. Archive retains current row with archived:true and appends active rev 3.
			beforeArchive := time.Now().UTC().Format("2006-01-02")
			archived, err := h.ArchiveEquityGrant(ctx, "iso-2024", edited.Revision)
			afterArchive := time.Now().UTC().Format("2006-01-02")
			if err != nil || !archived.Grant.Archived || archived.Revision != "3" {
				t.Fatalf("ArchiveEquityGrant = (%+v, %v)", archived, err)
			}

			// Editing or re-archiving an archived grant fails and appends 0 revisions.
			if _, err := h.SaveEquityGrant(ctx, planning.SaveEquityGrantRequest{Grant: g2, Revision: archived.Revision}); err == nil {
				t.Fatal("expected error editing archived equity grant")
			}
			if _, err := h.ArchiveEquityGrant(ctx, "iso-2024", archived.Revision); err == nil {
				t.Fatal("expected error re-archiving equity grant")
			}

			// Verify Get / List(IncludeArchived) compatibility.
			got, err := h.GetEquityGrant(ctx, "iso-2024")
			if err != nil || !got.Grant.Archived || got.Revision != "3" {
				t.Fatalf("GetEquityGrant = (%+v, %v)", got, err)
			}
			activeList, err := h.ListEquityGrants(ctx, planning.EquityGrantFilter{})
			if err != nil || len(activeList) != 0 {
				t.Fatalf("ListEquityGrants(active) = (%+v, %v), want 0", activeList, err)
			}
			allList, err := h.ListEquityGrants(ctx, planning.EquityGrantFilter{IncludeArchived: true})
			if err != nil || len(allList) != 1 || !allList[0].Grant.Archived {
				t.Fatalf("ListEquityGrants(includeArchived) = (%+v, %v), want 1 archived", allList, err)
			}

			envs := readEnvelopes[planning.EquityGrant](t, st, "equitygrant_rev", "iso-2024")
			if len(envs) != 3 {
				t.Fatalf("equitygrant_rev len = %d, want 3", len(envs))
			}
			if envs[0].Revision != "1" || envs[0].Status != storage.EnvelopeStatusActive || envs[0].EffectiveAt != "2024-03-15" {
				t.Fatalf("rev 1 envelope = %+v", envs[0])
			}
			if envs[0].Payload.TotalShares.String() != "123.456789" || envs[0].Payload.StrikePrice.String() != "14.375" || envs[0].Payload.Archived {
				t.Fatalf("rev 1 payload precision/fields mismatch: %+v", envs[0].Payload)
			}
			if envs[1].Revision != "2" || envs[1].Status != storage.EnvelopeStatusActive || envs[1].Payload.TotalShares.String() != "200.5" || envs[1].Payload.StrikePrice.String() != "18.625" {
				t.Fatalf("rev 2 envelope = %+v", envs[1])
			}
			assertDateInRange(t, "equity grant edit", envs[1].EffectiveAt, beforeEdit, afterEdit)
			if envs[2].Revision != "3" || envs[2].Status != storage.EnvelopeStatusActive || !envs[2].Payload.Archived {
				t.Fatalf("rev 3 archive envelope = %+v", envs[2])
			}
			assertDateInRange(t, "equity grant archive", envs[2].EffectiveAt, beforeArchive, afterArchive)

			// 5. Lazy pre-v13 seeding on edit and direct archive.
			legacyGrant := planning.EquityGrant{
				ID:          "rsu-legacy",
				Kind:        "rsu",
				Symbol:      "SYNTH",
				Owner:       "Alex",
				GrantDate:   "2023-05-01",
				TotalShares: shares1,
				VestingSchedule: []planning.EquityVestTranche{
					{ID: "v1", VestDate: "2024-05-01", Shares: shares1},
				},
			}
			legacyRaw, err := json.Marshal(legacyGrant)
			if err != nil {
				t.Fatal(err)
			}
			legacyArchiveGrant := legacyGrant
			legacyArchiveGrant.ID = "rsu-legacy-arch"
			legacyArchiveRaw, err := json.Marshal(legacyArchiveGrant)
			if err != nil {
				t.Fatal(err)
			}
			if err := st.Update(ctx, func(w household.Writer) error {
				if err := storage.Put(w, storage.K("equitygrant", "rsu-legacy"), map[string]any{
					"revision":   int64(3),
					"grant_json": string(legacyRaw),
				}); err != nil {
					return err
				}
				return storage.Put(w, storage.K("equitygrant", "rsu-legacy-arch"), map[string]any{
					"revision":   int64(2),
					"grant_json": string(legacyArchiveRaw),
				})
			}); err != nil {
				t.Fatalf("seed raw pre-v13 grants: %v", err)
			}

			updatedLegacy := legacyGrant
			updatedLegacy.TotalShares = shares2
			if _, err := h.SaveEquityGrant(ctx, planning.SaveEquityGrantRequest{
				Grant:    updatedLegacy,
				Revision: "3",
			}); err != nil {
				t.Fatalf("edit pre-v13 grant: %v", err)
			}
			if _, err := h.ArchiveEquityGrant(ctx, "rsu-legacy-arch", "2"); err != nil {
				t.Fatalf("archive pre-v13 grant: %v", err)
			}

			legacyEnvs := readEnvelopes[planning.EquityGrant](t, st, "equitygrant_rev", "rsu-legacy")
			if len(legacyEnvs) != 2 {
				t.Fatalf("rsu-legacy rev len = %d, want 2 (seed rev 3 + edit rev 4)", len(legacyEnvs))
			}
			if legacyEnvs[0].Revision != "3" || legacyEnvs[0].EffectiveAt != "2023-05-01" || legacyEnvs[0].RecordedAt != storage.BackfillRecordedAt || legacyEnvs[0].Payload.TotalShares.String() != "123.456789" {
				t.Fatalf("rsu-legacy seeded rev = %+v", legacyEnvs[0])
			}
			if legacyEnvs[1].Revision != "4" || legacyEnvs[1].Payload.TotalShares.String() != "200.5" {
				t.Fatalf("rsu-legacy edited rev = %+v", legacyEnvs[1])
			}

			archLegacyEnvs := readEnvelopes[planning.EquityGrant](t, st, "equitygrant_rev", "rsu-legacy-arch")
			if len(archLegacyEnvs) != 2 || archLegacyEnvs[0].Revision != "2" || archLegacyEnvs[0].RecordedAt != storage.BackfillRecordedAt || archLegacyEnvs[0].Payload.Archived || archLegacyEnvs[1].Revision != "3" || !archLegacyEnvs[1].Payload.Archived {
				t.Fatalf("rsu-legacy-arch envs = %+v", archLegacyEnvs)
			}

			recs := assertStoreVerifiesClean(t, st)
			if recs["equity_grant"] != 3 || recs["equity_grant_revision"] != 7 {
				t.Fatalf("unexpected equity grant counts: %+v", recs)
			}
		})
	}
}

func TestRealEstateDualWriteLifecycleAndLazySeed(t *testing.T) {
	ctx := context.Background()
	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			st, h := openDualWriteStore(t, backend, "real-estate-dual.sqlite")

			p1 := planning.RealEstateProperty{
				ID:                        "maple-home",
				Name:                      "Maple Primary",
				Kind:                      "primary_residence",
				Owner:                     "Alex",
				PurchaseDate:              "2021-06-18",
				PurchasePrice:             planning.USDFromCents(48512347),
				ClosingCosts:              planning.USDFromCents(1234567),
				LandValue:                 planning.USDFromCents(9543219),
				CapitalImprovements:       planning.USDFromCents(1876543),
				PrimaryResidenceStartDate: "2021-06-18",
				PrimaryResidenceEndDate:   "2026-06-18",
			}
			created, err := h.SaveRealEstateProperty(ctx, planning.SaveRealEstatePropertyRequest{Property: p1})
			if err != nil || created.Revision != "1" {
				t.Fatalf("SaveRealEstateProperty create = (%+v, %v)", created, err)
			}

			beforeEdit := time.Now().UTC().Format("2006-01-02")
			p2 := p1
			p2.CapitalImprovements = planning.USDFromCents(2987654)
			edited, err := h.SaveRealEstateProperty(ctx, planning.SaveRealEstatePropertyRequest{
				Property: p2,
				Revision: created.Revision,
			})
			afterEdit := time.Now().UTC().Format("2006-01-02")
			if err != nil || edited.Revision != "2" {
				t.Fatalf("SaveRealEstateProperty edit = (%+v, %v)", edited, err)
			}

			// Stale revision conflict appends 0 revisions.
			if _, err := h.SaveRealEstateProperty(ctx, planning.SaveRealEstatePropertyRequest{
				Property: p2,
				Revision: "1",
			}); !errors.Is(err, planning.ErrRevisionConflict) {
				t.Fatalf("expected ErrRevisionConflict on stale property edit, got %v", err)
			}

			beforeArchive := time.Now().UTC().Format("2006-01-02")
			archived, err := h.ArchiveRealEstateProperty(ctx, "maple-home", edited.Revision)
			afterArchive := time.Now().UTC().Format("2006-01-02")
			if err != nil || !archived.Property.Archived || archived.Revision != "3" {
				t.Fatalf("ArchiveRealEstateProperty = (%+v, %v)", archived, err)
			}

			if _, err := h.SaveRealEstateProperty(ctx, planning.SaveRealEstatePropertyRequest{Property: p2, Revision: archived.Revision}); err == nil {
				t.Fatal("expected error editing archived real estate property")
			}

			got, err := h.GetRealEstateProperty(ctx, "maple-home")
			if err != nil || !got.Property.Archived || got.Revision != "3" {
				t.Fatalf("GetRealEstateProperty = (%+v, %v)", got, err)
			}
			activeList, err := h.ListRealEstateProperties(ctx, planning.RealEstatePropertyFilter{})
			if err != nil || len(activeList) != 0 {
				t.Fatalf("ListRealEstateProperties(active) = (%+v, %v), want 0", activeList, err)
			}
			allList, err := h.ListRealEstateProperties(ctx, planning.RealEstatePropertyFilter{IncludeArchived: true})
			if err != nil || len(allList) != 1 || !allList[0].Property.Archived {
				t.Fatalf("ListRealEstateProperties(includeArchived) = (%+v, %v), want 1 archived", allList, err)
			}

			envs := readEnvelopes[planning.RealEstateProperty](t, st, "realestate_rev", "maple-home")
			if len(envs) != 3 {
				t.Fatalf("realestate_rev len = %d, want 3", len(envs))
			}
			if envs[0].Revision != "1" || envs[0].Status != storage.EnvelopeStatusActive || envs[0].EffectiveAt != "2021-06-18" {
				t.Fatalf("rev 1 envelope = %+v", envs[0])
			}
			if envs[0].Payload.PurchasePrice.Cents() != 48512347 || envs[0].Payload.ClosingCosts.Cents() != 1234567 || envs[0].Payload.LandValue.Cents() != 9543219 || envs[0].Payload.CapitalImprovements.Cents() != 1876543 || envs[0].Payload.Archived {
				t.Fatalf("rev 1 exact-cent payload mismatch: %+v", envs[0].Payload)
			}
			if envs[1].Revision != "2" || envs[1].Status != storage.EnvelopeStatusActive || envs[1].Payload.CapitalImprovements.Cents() != 2987654 {
				t.Fatalf("rev 2 envelope = %+v", envs[1])
			}
			assertDateInRange(t, "real estate edit", envs[1].EffectiveAt, beforeEdit, afterEdit)
			if envs[2].Revision != "3" || envs[2].Status != storage.EnvelopeStatusActive || !envs[2].Payload.Archived {
				t.Fatalf("rev 3 archive envelope = %+v", envs[2])
			}
			assertDateInRange(t, "real estate archive", envs[2].EffectiveAt, beforeArchive, afterArchive)

			// Lazy pre-v13 seeding on edit and direct archive.
			legacyProp := p1
			legacyProp.ID = "rental-legacy"
			legacyProp.Kind = "rental"
			legacyProp.PurchaseDate = "2019-09-01"
			legacyProp.InServiceDate = "2019-10-01"
			legacyProp.PrimaryResidenceStartDate = ""
			legacyProp.PrimaryResidenceEndDate = ""
			legacyRaw, err := json.Marshal(legacyProp)
			if err != nil {
				t.Fatal(err)
			}
			legacyArchProp := legacyProp
			legacyArchProp.ID = "rental-legacy-arch"
			legacyArchRaw, err := json.Marshal(legacyArchProp)
			if err != nil {
				t.Fatal(err)
			}
			if err := st.Update(ctx, func(w household.Writer) error {
				if err := storage.Put(w, storage.K("realestate", "rental-legacy"), map[string]any{
					"revision":      int64(2),
					"property_json": string(legacyRaw),
				}); err != nil {
					return err
				}
				return storage.Put(w, storage.K("realestate", "rental-legacy-arch"), map[string]any{
					"revision":      int64(4),
					"property_json": string(legacyArchRaw),
				})
			}); err != nil {
				t.Fatalf("seed raw pre-v13 properties: %v", err)
			}

			editedLegacy := legacyProp
			editedLegacy.CapitalImprovements = planning.USDFromCents(4123456)
			if _, err := h.SaveRealEstateProperty(ctx, planning.SaveRealEstatePropertyRequest{
				Property: editedLegacy,
				Revision: "2",
			}); err != nil {
				t.Fatalf("edit pre-v13 property: %v", err)
			}
			if _, err := h.ArchiveRealEstateProperty(ctx, "rental-legacy-arch", "4"); err != nil {
				t.Fatalf("archive pre-v13 property: %v", err)
			}

			legacyEnvs := readEnvelopes[planning.RealEstateProperty](t, st, "realestate_rev", "rental-legacy")
			if len(legacyEnvs) != 2 {
				t.Fatalf("rental-legacy rev len = %d, want 2", len(legacyEnvs))
			}
			if legacyEnvs[0].Revision != "2" || legacyEnvs[0].EffectiveAt != "2019-09-01" || legacyEnvs[0].RecordedAt != storage.BackfillRecordedAt || legacyEnvs[0].Payload.CapitalImprovements.Cents() != 1876543 {
				t.Fatalf("rental-legacy seeded rev = %+v", legacyEnvs[0])
			}
			if legacyEnvs[1].Revision != "3" || legacyEnvs[1].Payload.CapitalImprovements.Cents() != 4123456 {
				t.Fatalf("rental-legacy edited rev = %+v", legacyEnvs[1])
			}

			archLegacyEnvs := readEnvelopes[planning.RealEstateProperty](t, st, "realestate_rev", "rental-legacy-arch")
			if len(archLegacyEnvs) != 2 || archLegacyEnvs[0].Revision != "4" || archLegacyEnvs[0].RecordedAt != storage.BackfillRecordedAt || archLegacyEnvs[0].Payload.Archived || archLegacyEnvs[1].Revision != "5" || !archLegacyEnvs[1].Payload.Archived {
				t.Fatalf("rental-legacy-arch envs = %+v", archLegacyEnvs)
			}

			recs := assertStoreVerifiesClean(t, st)
			if recs["real_estate_property"] != 3 || recs["real_estate_property_revision"] != 7 {
				t.Fatalf("unexpected real estate counts: %+v", recs)
			}
		})
	}
}

func TestHSAReceiptDualWriteLifecycleAndLazySeed(t *testing.T) {
	ctx := context.Background()
	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			st, h := openDualWriteStore(t, backend, "hsa-receipt-dual.sqlite")

			if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
				Account: planning.InvestmentAccount{
					ID:          "hsa-main",
					Name:        "Family HSA",
					Kind:        "hsa",
					Institution: "Example HSA",
					Owners:      []string{"Alex"},
					OpenedOn:    "2023-01-01",
					AsOf:        "2026-01-01",
					Balance:     planning.KnownBalance(planning.USDFromCents(500000)),
				},
			}); err != nil {
				t.Fatalf("SaveInvestmentAccount: %v", err)
			}

			// 1. Create receipt -> rev 1 with effectiveAt = serviceDate.
			r1 := planning.HSAReceipt{
				ID:           "dental-2024",
				HSAAccountID: "hsa-main",
				ServiceDate:  "2024-06-15",
				Provider:     "Oak Dental",
				Description:  "Crown",
				Amount:       planning.USDFromCents(123457),
			}
			created, err := h.SaveHSAReceipt(ctx, planning.SaveHSAReceiptRequest{Receipt: r1})
			if err != nil || created.Revision != "1" {
				t.Fatalf("SaveHSAReceipt create = (%+v, %v)", created, err)
			}

			// 2. Edit with newly set reimbursedOn -> rev 2 uses reimbursedOn.
			r2 := r1
			r2.ReimbursedAmount = planning.USDFromCents(45025)
			r2.ReimbursedOn = "2025-03-20"
			ed2, err := h.SaveHSAReceipt(ctx, planning.SaveHSAReceiptRequest{
				Receipt:  r2,
				Revision: created.Revision,
			})
			if err != nil || ed2.Revision != "2" {
				t.Fatalf("SaveHSAReceipt rev 2 = (%+v, %v)", ed2, err)
			}

			// 3. Edit description without changing reimbursedOn -> rev 3 uses today UTC.
			beforeRev3 := time.Now().UTC().Format("2006-01-02")
			r3 := r2
			r3.Description = "Porcelain crown (corrected note)"
			ed3, err := h.SaveHSAReceipt(ctx, planning.SaveHSAReceiptRequest{
				Receipt:  r3,
				Revision: ed2.Revision,
			})
			afterRev3 := time.Now().UTC().Format("2006-01-02")
			if err != nil || ed3.Revision != "3" {
				t.Fatalf("SaveHSAReceipt rev 3 = (%+v, %v)", ed3, err)
			}

			// 4. Edit changing reimbursedOn to a new date -> rev 4 uses new reimbursedOn.
			r4 := r3
			r4.ReimbursedAmount = planning.USDFromCents(123457)
			r4.ReimbursedOn = "2026-01-10"
			ed4, err := h.SaveHSAReceipt(ctx, planning.SaveHSAReceiptRequest{
				Receipt:  r4,
				Revision: ed3.Revision,
			})
			if err != nil || ed4.Revision != "4" {
				t.Fatalf("SaveHSAReceipt rev 4 = (%+v, %v)", ed4, err)
			}

			// 5. Edit clearing reimbursedOn -> rev 5 uses today UTC.
			beforeRev5 := time.Now().UTC().Format("2006-01-02")
			r5 := r4
			r5.ReimbursedAmount = planning.USDFromCents(0)
			r5.ReimbursedOn = ""
			ed5, err := h.SaveHSAReceipt(ctx, planning.SaveHSAReceiptRequest{
				Receipt:  r5,
				Revision: ed4.Revision,
			})
			afterRev5 := time.Now().UTC().Format("2006-01-02")
			if err != nil || ed5.Revision != "5" {
				t.Fatalf("SaveHSAReceipt rev 5 = (%+v, %v)", ed5, err)
			}

			// Stale revision conflict appends 0 revisions.
			if _, err := h.SaveHSAReceipt(ctx, planning.SaveHSAReceiptRequest{
				Receipt:  r5,
				Revision: "2",
			}); !errors.Is(err, planning.ErrRevisionConflict) {
				t.Fatalf("expected ErrRevisionConflict on stale HSA edit, got %v", err)
			}

			// 6. Archive -> retains row with archived:true, appends active rev 6 with today UTC.
			beforeArchive := time.Now().UTC().Format("2006-01-02")
			archived, err := h.ArchiveHSAReceipt(ctx, "dental-2024", ed5.Revision)
			afterArchive := time.Now().UTC().Format("2006-01-02")
			if err != nil || !archived.Receipt.Archived || archived.Revision != "6" {
				t.Fatalf("ArchiveHSAReceipt = (%+v, %v)", archived, err)
			}

			activeList, err := h.ListHSAReceipts(ctx, planning.HSAReceiptFilter{})
			if err != nil || len(activeList) != 0 {
				t.Fatalf("ListHSAReceipts(active) = (%+v, %v), want 0", activeList, err)
			}
			allList, err := h.ListHSAReceipts(ctx, planning.HSAReceiptFilter{IncludeArchived: true})
			if err != nil || len(allList) != 1 || !allList[0].Receipt.Archived {
				t.Fatalf("ListHSAReceipts(includeArchived) = (%+v, %v), want 1 archived", allList, err)
			}

			envs := readEnvelopes[planning.HSAReceipt](t, st, "hsareceipt_rev", "dental-2024")
			if len(envs) != 6 {
				t.Fatalf("hsareceipt_rev len = %d, want 6", len(envs))
			}
			if envs[0].Revision != "1" || envs[0].EffectiveAt != "2024-06-15" || envs[0].Payload.Amount.Cents() != 123457 || envs[0].Payload.ReimbursedAmount.Cents() != 0 {
				t.Fatalf("rev 1 envelope = %+v", envs[0])
			}
			if envs[1].Revision != "2" || envs[1].EffectiveAt != "2025-03-20" || envs[1].Payload.ReimbursedAmount.Cents() != 45025 {
				t.Fatalf("rev 2 envelope = %+v", envs[1])
			}
			if envs[2].Revision != "3" || envs[2].Payload.Description != "Porcelain crown (corrected note)" {
				t.Fatalf("rev 3 envelope = %+v", envs[2])
			}
			assertDateInRange(t, "hsa rev 3 unchanged reimbursedOn", envs[2].EffectiveAt, beforeRev3, afterRev3)
			if envs[3].Revision != "4" || envs[3].EffectiveAt != "2026-01-10" || envs[3].Payload.ReimbursedAmount.Cents() != 123457 {
				t.Fatalf("rev 4 envelope = %+v", envs[3])
			}
			if envs[4].Revision != "5" || envs[4].Payload.ReimbursedOn != "" || envs[4].Payload.ReimbursedAmount.Cents() != 0 {
				t.Fatalf("rev 5 envelope = %+v", envs[4])
			}
			assertDateInRange(t, "hsa rev 5 cleared reimbursedOn", envs[4].EffectiveAt, beforeRev5, afterRev5)
			if envs[5].Revision != "6" || envs[5].Status != storage.EnvelopeStatusActive || !envs[5].Payload.Archived {
				t.Fatalf("rev 6 archive envelope = %+v", envs[5])
			}
			assertDateInRange(t, "hsa rev 6 archive", envs[5].EffectiveAt, beforeArchive, afterArchive)

			// 7. Lazy pre-v13 seeding on edit (with reimbursedOn) and direct archive.
			legacyRx := planning.HSAReceipt{
				ID:           "rx-legacy",
				HSAAccountID: "hsa-main",
				ServiceDate:  "2024-07-01",
				Provider:     "Vision Clinic",
				Amount:       planning.USDFromCents(38999),
			}
			legacyRaw, err := json.Marshal(legacyRx)
			if err != nil {
				t.Fatal(err)
			}
			legacyArchRx := legacyRx
			legacyArchRx.ID = "rx-legacy-arch"
			legacyArchRaw, err := json.Marshal(legacyArchRx)
			if err != nil {
				t.Fatal(err)
			}
			if err := st.Update(ctx, func(w household.Writer) error {
				if err := storage.Put(w, storage.K("hsareceipt", "rx-legacy"), map[string]any{
					"revision":     int64(2),
					"receipt_json": string(legacyRaw),
				}); err != nil {
					return err
				}
				return storage.Put(w, storage.K("hsareceipt", "rx-legacy-arch"), map[string]any{
					"revision":     int64(3),
					"receipt_json": string(legacyArchRaw),
				})
			}); err != nil {
				t.Fatalf("seed raw pre-v13 HSA receipts: %v", err)
			}

			updatedLegacy := legacyRx
			updatedLegacy.ReimbursedAmount = planning.USDFromCents(38999)
			updatedLegacy.ReimbursedOn = "2025-08-15"
			if _, err := h.SaveHSAReceipt(ctx, planning.SaveHSAReceiptRequest{
				Receipt:  updatedLegacy,
				Revision: "2",
			}); err != nil {
				t.Fatalf("edit pre-v13 HSA receipt: %v", err)
			}
			if _, err := h.ArchiveHSAReceipt(ctx, "rx-legacy-arch", "3"); err != nil {
				t.Fatalf("archive pre-v13 HSA receipt: %v", err)
			}

			legacyEnvs := readEnvelopes[planning.HSAReceipt](t, st, "hsareceipt_rev", "rx-legacy")
			if len(legacyEnvs) != 2 {
				t.Fatalf("rx-legacy rev len = %d, want 2", len(legacyEnvs))
			}
			if legacyEnvs[0].Revision != "2" || legacyEnvs[0].EffectiveAt != "2024-07-01" || legacyEnvs[0].RecordedAt != storage.BackfillRecordedAt || legacyEnvs[0].Payload.ReimbursedAmount.Cents() != 0 {
				t.Fatalf("rx-legacy seeded rev = %+v", legacyEnvs[0])
			}
			if legacyEnvs[1].Revision != "3" || legacyEnvs[1].EffectiveAt != "2025-08-15" || legacyEnvs[1].Payload.ReimbursedAmount.Cents() != 38999 {
				t.Fatalf("rx-legacy edited rev = %+v", legacyEnvs[1])
			}

			archLegacyEnvs := readEnvelopes[planning.HSAReceipt](t, st, "hsareceipt_rev", "rx-legacy-arch")
			if len(archLegacyEnvs) != 2 || archLegacyEnvs[0].Revision != "3" || archLegacyEnvs[0].RecordedAt != storage.BackfillRecordedAt || archLegacyEnvs[0].Payload.Archived || archLegacyEnvs[1].Revision != "4" || !archLegacyEnvs[1].Payload.Archived {
				t.Fatalf("rx-legacy-arch envs = %+v", archLegacyEnvs)
			}

			recs := assertStoreVerifiesClean(t, st)
			if recs["hsa_receipt"] != 3 || recs["hsa_receipt_revision"] != 10 {
				t.Fatalf("unexpected HSA receipt counts: %+v", recs)
			}
		})
	}
}

func TestCurrencyDualWriteLifecycleIdempotencyAndLazySeed(t *testing.T) {
	ctx := context.Background()
	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			st, h := openDualWriteStore(t, backend, "currency-dual.sqlite")

			// 1. Reporting currency: create, idempotent replay, CAS conflict, update.
			beforeSet := time.Now().UTC().Format("2006-01-02")
			if _, err := h.SetReportingCurrency(ctx, planning.ReportingCurrency{Currency: "EUR"}); err != nil {
				t.Fatalf("SetReportingCurrency(EUR): %v", err)
			}
			afterSet := time.Now().UTC().Format("2006-01-02")

			// Idempotent replay appends 0 revisions.
			if _, err := h.SetReportingCurrency(ctx, planning.ReportingCurrency{Currency: "EUR"}); err != nil {
				t.Fatalf("SetReportingCurrency(EUR replay): %v", err)
			}
			// Stale expectedCurrency fails and appends 0 revisions.
			if _, err := h.SetReportingCurrency(ctx, planning.ReportingCurrency{Currency: "GBP", ExpectedCurrency: "USD"}); !errors.Is(err, planning.ErrRevisionConflict) {
				t.Fatalf("expected ErrRevisionConflict on stale reporting currency, got %v", err)
			}
			if _, err := h.SetReportingCurrency(ctx, planning.ReportingCurrency{Currency: "GBP", ExpectedCurrency: "EUR"}); err != nil {
				t.Fatalf("SetReportingCurrency(GBP): %v", err)
			}

			settingEnvs := readEnvelopes[planning.ReportingCurrency](t, st, "currency_rev", "settings", "reporting")
			if len(settingEnvs) != 2 {
				t.Fatalf("settings/reporting rev len = %d, want 2", len(settingEnvs))
			}
			if settingEnvs[0].Revision != "1" || settingEnvs[0].Payload.Currency != "EUR" || settingEnvs[1].Revision != "2" || settingEnvs[1].Payload.Currency != "GBP" {
				t.Fatalf("settings/reporting envs = %+v", settingEnvs)
			}
			assertDateInRange(t, "settings rev 1", settingEnvs[0].EffectiveAt, beforeSet, afterSet)
			assertDateInRange(t, "settings rev 2", settingEnvs[1].EffectiveAt, beforeSet, time.Now().UTC().Format("2006-01-02"))

			// 2. Exchange rates: effectiveAt = rate.Date, idempotent replay & conflict append 0.
			rate := planning.StatementQuote{
				Date:          "2026-02-15",
				BaseCurrency:  "EUR",
				QuoteCurrency: "USD",
				Rate:          "1.084250",
				Source:        "ecb",
			}
			resRate1, err := h.SaveExchangeRates(ctx, planning.SaveExchangeRatesRequest{Rates: []planning.StatementQuote{rate}})
			if err != nil || resRate1.Saved != 1 || resRate1.Unchanged != 0 {
				t.Fatalf("SaveExchangeRates create = (%+v, %v)", resRate1, err)
			}
			resRateReplay, err := h.SaveExchangeRates(ctx, planning.SaveExchangeRatesRequest{Rates: []planning.StatementQuote{rate}})
			if err != nil || resRateReplay.Saved != 0 || resRateReplay.Unchanged != 1 {
				t.Fatalf("SaveExchangeRates replay = (%+v, %v)", resRateReplay, err)
			}
			badRate := rate
			badRate.Rate = "1.090000"
			if _, err := h.SaveExchangeRates(ctx, planning.SaveExchangeRatesRequest{Rates: []planning.StatementQuote{badRate}}); !errors.Is(err, planning.ErrRevisionConflict) {
				t.Fatalf("expected ErrRevisionConflict on conflicting rate, got %v", err)
			}

			rateEnvs := readEnvelopes[planning.StatementQuote](t, st, "currency_rev", "rate", "2026-02-15/EUR/USD/ecb")
			if len(rateEnvs) != 1 || rateEnvs[0].Revision != "1" || rateEnvs[0].EffectiveAt != "2026-02-15" || rateEnvs[0].Payload.Rate != "1.084250" {
				t.Fatalf("rate envs = %+v", rateEnvs)
			}

			// 3. Accounts, postings, targets, CAS target updates, idempotent replays.
			beforeAcct := time.Now().UTC().Format("2006-01-02")
			acct := planning.CurrencyAccount{
				ID:      "eur-checking",
				Date:    "2026-01-01",
				Opening: planning.CurrencyAmount{Currency: "EUR", Amount: "1234.56"},
			}
			posting := planning.CurrencyPosting{
				ID:       "eur-exp-1",
				Date:     "2026-02-18",
				Account:  "eur-checking",
				Kind:     "expense",
				Amount:   planning.CurrencyAmount{Currency: "EUR", Amount: "89.73"},
				Category: "groceries",
			}
			target1 := planning.CurrencyBudgetTarget{
				Month:    "2026-03",
				Category: "groceries",
				Target:   planning.CurrencyAmount{Currency: "EUR", Amount: "450.75"},
			}
			saveRes, err := h.SaveCurrencyBudgetRecords(ctx, planning.SaveCurrencyBudgetRecordsRequest{
				Accounts: []planning.CurrencyAccount{acct},
				Postings: []planning.CurrencyPosting{posting},
				Targets:  []planning.CurrencyBudgetTarget{target1},
			})
			afterAcct := time.Now().UTC().Format("2006-01-02")
			if err != nil || saveRes.Saved != 3 || saveRes.Unchanged != 0 {
				t.Fatalf("SaveCurrencyBudgetRecords create = (%+v, %v)", saveRes, err)
			}

			// Idempotent replay of all 3 appends 0 revisions.
			replayRes, err := h.SaveCurrencyBudgetRecords(ctx, planning.SaveCurrencyBudgetRecordsRequest{
				Accounts: []planning.CurrencyAccount{acct},
				Postings: []planning.CurrencyPosting{posting},
				Targets:  []planning.CurrencyBudgetTarget{target1},
			})
			if err != nil || replayRes.Saved != 0 || replayRes.Unchanged != 3 {
				t.Fatalf("SaveCurrencyBudgetRecords replay = (%+v, %v)", replayRes, err)
			}

			// Target CAS update appends rev 2 with effectiveAt = month + "-01".
			prevAmt := target1.Target
			target2 := planning.CurrencyBudgetTarget{
				Month:    "2026-03",
				Category: "groceries",
				Target:   planning.CurrencyAmount{Currency: "EUR", Amount: "525.50"},
				Previous: &prevAmt,
			}
			updRes, err := h.SaveCurrencyBudgetRecords(ctx, planning.SaveCurrencyBudgetRecordsRequest{
				Targets: []planning.CurrencyBudgetTarget{target2},
			})
			if err != nil || updRes.Saved != 1 {
				t.Fatalf("SaveCurrencyBudgetRecords target CAS update = (%+v, %v)", updRes, err)
			}
			// Idempotent CAS replay (already equals target) appends 0 revisions.
			casReplayRes, err := h.SaveCurrencyBudgetRecords(ctx, planning.SaveCurrencyBudgetRecordsRequest{
				Targets: []planning.CurrencyBudgetTarget{target2},
			})
			if err != nil || casReplayRes.Saved != 0 || casReplayRes.Unchanged != 1 {
				t.Fatalf("SaveCurrencyBudgetRecords target CAS replay = (%+v, %v)", casReplayRes, err)
			}
			// Conflicting CAS update fails and appends 0 revisions.
			badTarget := target2
			badTarget.Target = planning.CurrencyAmount{Currency: "EUR", Amount: "600.00"}
			if _, err := h.SaveCurrencyBudgetRecords(ctx, planning.SaveCurrencyBudgetRecordsRequest{
				Targets: []planning.CurrencyBudgetTarget{badTarget},
			}); !errors.Is(err, planning.ErrRevisionConflict) {
				t.Fatalf("expected ErrRevisionConflict on stale target CAS, got %v", err)
			}

			acctEnvs := readEnvelopes[planning.CurrencyAccount](t, st, "currency_rev", "account", "eur-checking")
			if len(acctEnvs) != 1 || acctEnvs[0].Revision != "1" || acctEnvs[0].Payload.Opening.Amount != "1234.56" {
				t.Fatalf("account envs = %+v", acctEnvs)
			}
			assertDateInRange(t, "account rev 1", acctEnvs[0].EffectiveAt, beforeAcct, afterAcct)

			postEnvs := readEnvelopes[planning.CurrencyPosting](t, st, "currency_rev", "posting", "eur-exp-1")
			if len(postEnvs) != 1 || postEnvs[0].Revision != "1" || postEnvs[0].EffectiveAt != "2026-02-18" || postEnvs[0].Payload.Amount.Amount != "89.73" {
				t.Fatalf("posting envs = %+v", postEnvs)
			}

			targetEnvs := readEnvelopes[planning.CurrencyBudgetTarget](t, st, "currency_rev", "target", "2026-03/groceries")
			if len(targetEnvs) != 2 {
				t.Fatalf("target envs len = %d, want 2", len(targetEnvs))
			}
			if targetEnvs[0].Revision != "1" || targetEnvs[0].EffectiveAt != "2026-03-01" || targetEnvs[0].Payload.Target.Amount != "450.75" {
				t.Fatalf("target rev 1 = %+v", targetEnvs[0])
			}
			if targetEnvs[1].Revision != "2" || targetEnvs[1].EffectiveAt != "2026-03-01" || targetEnvs[1].Payload.Target.Amount != "525.50" {
				t.Fatalf("target rev 2 = %+v", targetEnvs[1])
			}

			// 4. Linked bank transfer posting -> unlink tombstones rev 2 -> replay unlink appends 0 -> re-link appends rev 3.
			if _, err := h.ImportBankStatement(ctx, planning.BankStatementRequest{
				BankID:      "demo",
				AccountID:   "100",
				Destination: "usd-checking",
				Statement:   "Date,Payee,Amount,Ref\n2026-02-20,FX Wire,108.43,FX1\n",
				CSVMapping: &planning.BankCSVMapping{
					Currency:        "USD",
					DateFormat:      "YYYY-MM-DD",
					DateColumn:      "Date",
					PayeeColumn:     "Payee",
					AmountColumn:    "Amount",
					ReferenceColumn: "Ref",
				},
			}); err != nil {
				t.Fatalf("ImportBankStatement: %v", err)
			}
			linked := planning.CurrencyPosting{
				ID:       "fx-xfer-1",
				Date:     "2026-02-20",
				Account:  "eur-checking",
				Kind:     "transfer",
				Amount:   planning.CurrencyAmount{Currency: "EUR", Amount: "100.00"},
				To:       "usd-checking",
				Received: &planning.CurrencyAmount{Currency: "USD", Amount: "108.43"},
				BankLeg:  &planning.CurrencyBankLeg{FITID: "FX1", Date: "2026-02-20"},
			}
			if _, err := h.SaveCurrencyBudgetRecords(ctx, planning.SaveCurrencyBudgetRecordsRequest{
				Postings: []planning.CurrencyPosting{linked},
			}); err != nil {
				t.Fatalf("save linked transfer: %v", err)
			}
			if _, err := h.SaveCurrencyBudgetRecords(ctx, planning.SaveCurrencyBudgetRecordsRequest{
				UnlinkBankTransfers: []string{"fx-xfer-1"},
			}); err != nil {
				t.Fatalf("unlink transfer: %v", err)
			}
			// Verify clean immediately after tombstone (no orphan_reference).
			assertStoreVerifiesClean(t, st)
			// Replaying unlink is a no-op.
			if _, err := h.SaveCurrencyBudgetRecords(ctx, planning.SaveCurrencyBudgetRecordsRequest{
				UnlinkBankTransfers: []string{"fx-xfer-1"},
			}); err != nil {
				t.Fatalf("unlink transfer replay: %v", err)
			}
			// Re-linking appends rev 3 (active).
			if _, err := h.SaveCurrencyBudgetRecords(ctx, planning.SaveCurrencyBudgetRecordsRequest{
				Postings: []planning.CurrencyPosting{linked},
			}); err != nil {
				t.Fatalf("re-link transfer: %v", err)
			}

			xferEnvs := readEnvelopes[planning.CurrencyPosting](t, st, "currency_rev", "posting", "fx-xfer-1")
			if len(xferEnvs) != 3 {
				t.Fatalf("fx-xfer-1 rev len = %d, want 3", len(xferEnvs))
			}
			if xferEnvs[0].Revision != "1" || xferEnvs[0].Status != storage.EnvelopeStatusActive || xferEnvs[0].EffectiveAt != "2026-02-20" {
				t.Fatalf("fx-xfer-1 rev 1 = %+v", xferEnvs[0])
			}
			if xferEnvs[1].Revision != "2" || xferEnvs[1].Status != storage.EnvelopeStatusTombstoned || xferEnvs[1].EffectiveAt != "2026-02-20" {
				t.Fatalf("fx-xfer-1 rev 2 tombstone = %+v", xferEnvs[1])
			}
			if xferEnvs[2].Revision != "3" || xferEnvs[2].Status != storage.EnvelopeStatusActive || xferEnvs[2].EffectiveAt != "2026-02-20" {
				t.Fatalf("fx-xfer-1 rev 3 re-link = %+v", xferEnvs[2])
			}

			// 5. Lazy pre-v13 seeding for reporting currency and CAS target updates.
			if err := st.Update(ctx, func(w household.Writer) error {
				// Clear reporting currency revision log to simulate a pre-v13 store holding "CHF".
				for _, rev := range []int64{1, 2} {
					if err := w.Delete(storage.K("currency_rev", "settings", "reporting", storage.FormatRevisionKey(rev))); err != nil {
						return err
					}
				}
				if err := storage.Put(w, storage.K("currency", "settings", "reporting"), map[string]string{
					"document": `{"currency":"CHF"}`,
				}); err != nil {
					return err
				}
				return storage.Put(w, storage.K("currency", "target", "2026-04/dining"), map[string]string{
					"document": `{"month":"2026-04","category":"dining","target":{"currency":"EUR","amount":"300.00"}}`,
				})
			}); err != nil {
				t.Fatalf("seed raw pre-v13 currency rows: %v", err)
			}

			// Idempotent replay of pre-v13 CHF appends 0 revisions.
			if _, err := h.SetReportingCurrency(ctx, planning.ReportingCurrency{Currency: "CHF"}); err != nil {
				t.Fatalf("SetReportingCurrency(CHF replay): %v", err)
			}
			if got := readEnvelopes[planning.ReportingCurrency](t, st, "currency_rev", "settings", "reporting"); len(got) != 0 {
				t.Fatalf("expected 0 revisions after idempotent replay on pre-v13 settings, got %d", len(got))
			}

			// Mutating pre-v13 reporting currency lazily seeds rev 1 (CHF) and appends rev 2 (CAD).
			if _, err := h.SetReportingCurrency(ctx, planning.ReportingCurrency{Currency: "CAD", ExpectedCurrency: "CHF"}); err != nil {
				t.Fatalf("SetReportingCurrency(CAD): %v", err)
			}
			seededSettings := readEnvelopes[planning.ReportingCurrency](t, st, "currency_rev", "settings", "reporting")
			if len(seededSettings) != 2 || seededSettings[0].Revision != "1" || seededSettings[0].EffectiveAt != storage.BackfillFallbackEffectiveAt || seededSettings[0].RecordedAt != storage.BackfillRecordedAt || seededSettings[0].Payload.Currency != "CHF" || seededSettings[1].Revision != "2" || seededSettings[1].Payload.Currency != "CAD" {
				t.Fatalf("lazy seeded settings/reporting = %+v", seededSettings)
			}

			// Mutating pre-v13 target via CAS lazily seeds rev 1 (300.00, effectiveAt 2026-04-01) and appends rev 2 (350.00).
			prevDining := planning.CurrencyAmount{Currency: "EUR", Amount: "300.00"}
			if _, err := h.SaveCurrencyBudgetRecords(ctx, planning.SaveCurrencyBudgetRecordsRequest{
				Targets: []planning.CurrencyBudgetTarget{{
					Month:    "2026-04",
					Category: "dining",
					Target:   planning.CurrencyAmount{Currency: "EUR", Amount: "350.00"},
					Previous: &prevDining,
				}},
			}); err != nil {
				t.Fatalf("CAS update pre-v13 target: %v", err)
			}
			seededTarget := readEnvelopes[planning.CurrencyBudgetTarget](t, st, "currency_rev", "target", "2026-04/dining")
			if len(seededTarget) != 2 || seededTarget[0].Revision != "1" || seededTarget[0].EffectiveAt != "2026-04-01" || seededTarget[0].RecordedAt != storage.BackfillRecordedAt || seededTarget[0].Payload.Target.Amount != "300.00" || seededTarget[1].Revision != "2" || seededTarget[1].EffectiveAt != "2026-04-01" || seededTarget[1].Payload.Target.Amount != "350.00" {
				t.Fatalf("lazy seeded target/2026-04/dining = %+v", seededTarget)
			}

			recs := assertStoreVerifiesClean(t, st)
			if recs["household_currency_record"] != 7 || recs["household_currency_revision"] != 12 {
				t.Fatalf("unexpected currency counts: %+v", recs)
			}
		})
	}
}
