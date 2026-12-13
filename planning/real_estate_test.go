package planning_test

import (
	"encoding/json"
	"errors"
	"math"
	"path/filepath"
	"testing"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/planning"
)

func samplePrimaryProperty() planning.RealEstateProperty {
	return planning.RealEstateProperty{
		ID:                        "home-oak-ave",
		Name:                      "Oak Avenue Residence",
		Kind:                      "primary_residence",
		Owner:                     "Alex",
		PurchaseDate:              "2019-06-01",
		PurchasePrice:             planning.USDFromCents(40000000),
		ClosingCosts:              planning.USDFromCents(1000000),
		LandValue:                 planning.USDFromCents(8000000),
		CapitalImprovements:       planning.USDFromCents(4000000),
		PrimaryResidenceStartDate: "2019-06-01",
		PrimaryResidenceEndDate:   "2026-07-15",
	}
}

func sampleRentalProperty(loanID string) planning.RealEstateProperty {
	return planning.RealEstateProperty{
		ID:                  "rental-maple-duplex",
		Name:                "Maple Duplex",
		Kind:                "rental",
		Owner:               "Sam",
		PurchaseDate:        "2021-03-01",
		PurchasePrice:       planning.USDFromCents(50000000),
		ClosingCosts:        planning.USDFromCents(1500000),
		LandValue:           planning.USDFromCents(10000000),
		CapitalImprovements: planning.USDFromCents(0),
		InServiceDate:       "2021-03-01",
		LenderLoanID:        loanID,
	}
}

func sampleConvertedProperty() planning.RealEstateProperty {
	return planning.RealEstateProperty{
		ID:                        "converted-birch-bungalow",
		Name:                      "Birch Bungalow",
		Kind:                      "converted_residence",
		Owner:                     "Alex",
		PurchaseDate:              "2020-01-15",
		PurchasePrice:             planning.USDFromCents(40000000),
		ClosingCosts:              planning.USDFromCents(0),
		LandValue:                 planning.USDFromCents(8000000),
		CapitalImprovements:       planning.USDFromCents(0),
		InServiceDate:             "2024-01-15",
		PrimaryResidenceStartDate: "2020-01-15",
		PrimaryResidenceEndDate:   "2024-01-15",
	}
}

func assertRealEstateInvalidPointer(t *testing.T, err error, want string) {
	t.Helper()
	if !errors.Is(err, planning.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput, got %v", err)
	}
	got, ok := planning.InputPointer(err)
	if !ok || got != want {
		t.Fatalf("expected pointer %q, got %q (ok=%v, err=%v)", want, got, ok, err)
	}
}

func TestRealEstatePropertyCRUDAndRevisions(t *testing.T) {
	ctx := t.Context()
	stores := []struct {
		name string
		open func(t *testing.T) *planning.Household
	}{
		{"memory", func(t *testing.T) *planning.Household {
			h, err := planning.WithStore(memory.New())
			if err != nil {
				t.Fatal(err)
			}
			return h
		}},
		{"sqlite", func(t *testing.T) *planning.Household {
			requireSQLite(t)
			h, err := planning.Open(ctx, filepath.Join(t.TempDir(), "re.sqlite"))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = h.Close() })
			return h
		}},
	}

	for _, st := range stores {
		t.Run(st.name, func(t *testing.T) {
			h := st.open(t)

			// Empty list returns [] rather than null.
			empty, err := h.ListRealEstateProperties(ctx, planning.RealEstatePropertyFilter{})
			if err != nil {
				t.Fatal(err)
			}
			if raw, err := json.Marshal(empty); err != nil || string(raw) != "[]" {
				t.Fatalf("expected empty list [], got %s (%v)", string(raw), err)
			}

			// Create active LenderLoan for rental linkage.
			loan, err := h.SaveLenderLoan(ctx, planning.LenderLoan{
				ID:        "maple-mortgage",
				Date:      "2021-03-01",
				Principal: planning.USDFromCents(40000000),
			})
			if err != nil {
				t.Fatal(err)
			}

			// Create primary, rental (with lenderLoanId), and converted properties (out of ID order).
			rental := sampleRentalProperty(loan.ID)
			rental.Name = "  Maple Duplex  "
			rental.Owner = "  Sam  "
			r1, err := h.SaveRealEstateProperty(ctx, planning.SaveRealEstatePropertyRequest{Property: rental})
			if err != nil || r1.Revision != "1" || r1.Property.Name != "Maple Duplex" || r1.Property.Owner != "Sam" || r1.Property.LenderLoanID != loan.ID {
				t.Fatalf("save rental failed: %+v (%v)", r1, err)
			}

			p1, err := h.SaveRealEstateProperty(ctx, planning.SaveRealEstatePropertyRequest{Property: samplePrimaryProperty()})
			if err != nil || p1.Revision != "1" {
				t.Fatalf("save primary failed: %+v (%v)", p1, err)
			}

			c1, err := h.SaveRealEstateProperty(ctx, planning.SaveRealEstatePropertyRequest{Property: sampleConvertedProperty()})
			if err != nil || c1.Revision != "1" {
				t.Fatalf("save converted failed: %+v (%v)", c1, err)
			}

			// Duplicate create with empty revision fails with ErrRevisionConflict and zero writes.
			if _, err := h.SaveRealEstateProperty(ctx, planning.SaveRealEstatePropertyRequest{Property: samplePrimaryProperty()}); !errors.Is(err, planning.ErrRevisionConflict) {
				t.Fatalf("expected ErrRevisionConflict on duplicate create, got %v", err)
			}

			// Update primary rev 1 -> 2.
			updatedProp := p1.Property
			updatedProp.CapitalImprovements = planning.USDFromCents(4512345)
			p2, err := h.SaveRealEstateProperty(ctx, planning.SaveRealEstatePropertyRequest{
				Property: updatedProp,
				Revision: "1",
			})
			if err != nil || p2.Revision != "2" || p2.Property.CapitalImprovements.Cents() != 4512345 {
				t.Fatalf("update primary 1->2 failed: %+v (%v)", p2, err)
			}

			// Stale update at revision 1 fails with ErrRevisionConflict and leaves rev 2 intact.
			if _, err := h.SaveRealEstateProperty(ctx, planning.SaveRealEstatePropertyRequest{
				Property: updatedProp,
				Revision: "1",
			}); !errors.Is(err, planning.ErrRevisionConflict) {
				t.Fatalf("expected ErrRevisionConflict on stale update, got %v", err)
			}
			got, err := h.GetRealEstateProperty(ctx, p2.Property.ID)
			if err != nil || got.Revision != "2" || got.Property.CapitalImprovements.Cents() != 4512345 {
				t.Fatalf("get after stale update mismatch: %+v (%v)", got, err)
			}

			// Deterministic ascending ID sort and filters.
			allActive, err := h.ListRealEstateProperties(ctx, planning.RealEstatePropertyFilter{})
			if err != nil || len(allActive) != 3 {
				t.Fatalf("expected 3 active properties, got %+v (%v)", allActive, err)
			}
			if allActive[0].Property.ID != "converted-birch-bungalow" || allActive[1].Property.ID != "home-oak-ave" || allActive[2].Property.ID != "rental-maple-duplex" {
				t.Fatalf("expected ascending ID sort, got %+v", allActive)
			}

			byOwner, err := h.ListRealEstateProperties(ctx, planning.RealEstatePropertyFilter{Owner: "alex"})
			if err != nil || len(byOwner) != 2 || byOwner[0].Property.ID != "converted-birch-bungalow" || byOwner[1].Property.ID != "home-oak-ave" {
				t.Fatalf("case-insensitive owner filter mismatch: %+v (%v)", byOwner, err)
			}

			byKind, err := h.ListRealEstateProperties(ctx, planning.RealEstatePropertyFilter{Kind: "rental"})
			if err != nil || len(byKind) != 1 || byKind[0].Property.ID != "rental-maple-duplex" {
				t.Fatalf("kind filter mismatch: %+v (%v)", byKind, err)
			}

			// Stale archive fails with ErrRevisionConflict.
			if _, err := h.ArchiveRealEstateProperty(ctx, p2.Property.ID, "1"); !errors.Is(err, planning.ErrRevisionConflict) {
				t.Fatalf("expected ErrRevisionConflict on stale archive, got %v", err)
			}

			// Archive rev 2 -> 3.
			p3, err := h.ArchiveRealEstateProperty(ctx, p2.Property.ID, "2")
			if err != nil || p3.Revision != "3" || !p3.Property.Archived {
				t.Fatalf("archive 2->3 failed: %+v (%v)", p3, err)
			}

			// Hidden by default, visible with IncludeArchived, still readable via Get.
			afterArchive, err := h.ListRealEstateProperties(ctx, planning.RealEstatePropertyFilter{})
			if err != nil || len(afterArchive) != 2 {
				t.Fatalf("expected archived property hidden, got %+v (%v)", afterArchive, err)
			}
			withArchived, err := h.ListRealEstateProperties(ctx, planning.RealEstatePropertyFilter{IncludeArchived: true})
			if err != nil || len(withArchived) != 3 || !withArchived[1].Property.Archived {
				t.Fatalf("expected archived property included, got %+v (%v)", withArchived, err)
			}
			gotArch, err := h.GetRealEstateProperty(ctx, p3.Property.ID)
			if err != nil || !gotArch.Property.Archived || gotArch.Revision != "3" {
				t.Fatalf("get archived failed: %+v (%v)", gotArch, err)
			}

			// Editing or double-archiving an archived property fails with invalid_input.
			_, err = h.SaveRealEstateProperty(ctx, planning.SaveRealEstatePropertyRequest{
				Property: updatedProp,
				Revision: "3",
			})
			assertRealEstateInvalidPointer(t, err, "/property/id")
			_, err = h.ArchiveRealEstateProperty(ctx, p3.Property.ID, "3")
			assertRealEstateInvalidPointer(t, err, "/id")

			// Missing ID returns household.ErrNotFound.
			if _, err := h.GetRealEstateProperty(ctx, "missing-prop"); !errors.Is(err, household.ErrNotFound) {
				t.Fatalf("expected ErrNotFound on Get, got %v", err)
			}
			if _, err := h.ArchiveRealEstateProperty(ctx, "missing-prop", "1"); !errors.Is(err, household.ErrNotFound) {
				t.Fatalf("expected ErrNotFound on Archive, got %v", err)
			}
		})
	}
}

func TestRealEstatePropertyLenderLoanLinkage(t *testing.T) {
	requireSQLite(t)
	ctx := t.Context()
	h, err := planning.Open(ctx, filepath.Join(t.TempDir(), "re-loans.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()

	// Missing lenderLoanId returns household.ErrNotFound with zero writes.
	if _, err := h.SaveRealEstateProperty(ctx, planning.SaveRealEstatePropertyRequest{
		Property: sampleRentalProperty("missing-loan"),
	}); !errors.Is(err, household.ErrNotFound) {
		t.Fatalf("expected household.ErrNotFound for missing lenderLoanId, got %v", err)
	}
	if list, err := h.ListRealEstateProperties(ctx, planning.RealEstatePropertyFilter{IncludeArchived: true}); err != nil || len(list) != 0 {
		t.Fatalf("expected zero writes after missing lenderLoanId, got %+v (%v)", list, err)
	}

	// Create and archive a loan; linking to an archived loan returns invalid_input at /property/lenderLoanId with zero writes.
	loan, err := h.SaveLenderLoan(ctx, planning.LenderLoan{
		ID:        "old-mortgage",
		Date:      "2021-03-01",
		Principal: planning.USDFromCents(40000000),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.ArchiveLenderLoan(ctx, loan.ID, loan.Revision); err != nil {
		t.Fatal(err)
	}
	_, err = h.SaveRealEstateProperty(ctx, planning.SaveRealEstatePropertyRequest{
		Property: sampleRentalProperty(loan.ID),
	})
	assertRealEstateInvalidPointer(t, err, "/property/lenderLoanId")
	if list, err := h.ListRealEstateProperties(ctx, planning.RealEstatePropertyFilter{IncludeArchived: true}); err != nil || len(list) != 0 {
		t.Fatalf("expected zero writes after archived lenderLoanId, got %+v (%v)", list, err)
	}

	// Link to active loan, then archive the loan later: get/list/archive still work,
	// while re-saving with the archived loan fails unless unlinked or relinked.
	activeLoan, err := h.SaveLenderLoan(ctx, planning.LenderLoan{
		ID:        "active-mortgage",
		Date:      "2021-03-01",
		Principal: planning.USDFromCents(38000000),
	})
	if err != nil {
		t.Fatal(err)
	}
	saved, err := h.SaveRealEstateProperty(ctx, planning.SaveRealEstatePropertyRequest{
		Property: sampleRentalProperty(activeLoan.ID),
	})
	if err != nil || saved.Revision != "1" {
		t.Fatalf("expected linked rental save to succeed: %+v (%v)", saved, err)
	}
	if _, err := h.ArchiveLenderLoan(ctx, activeLoan.ID, activeLoan.Revision); err != nil {
		t.Fatal(err)
	}
	if got, err := h.GetRealEstateProperty(ctx, saved.Property.ID); err != nil || got.Property.LenderLoanID != activeLoan.ID {
		t.Fatalf("expected Get to still read property after loan archive: %+v (%v)", got, err)
	}
	_, err = h.SaveRealEstateProperty(ctx, planning.SaveRealEstatePropertyRequest{
		Property: saved.Property,
		Revision: "1",
	})
	assertRealEstateInvalidPointer(t, err, "/property/lenderLoanId")
	unlinked := saved.Property
	unlinked.LenderLoanID = ""
	rev2, err := h.SaveRealEstateProperty(ctx, planning.SaveRealEstatePropertyRequest{
		Property: unlinked,
		Revision: "1",
	})
	if err != nil || rev2.Revision != "2" || rev2.Property.LenderLoanID != "" {
		t.Fatalf("expected unlinking archived loan to succeed: %+v (%v)", rev2, err)
	}
}

func TestRealEstatePropertyValidationAndPointers(t *testing.T) {
	ctx := t.Context()
	h, err := planning.WithStore(memory.New())
	if err != nil {
		t.Fatal(err)
	}

	// Converted residence with pre-residence rental use (inServiceDate < primaryResidenceStartDate)
	// is valid at CRUD time so projection can fail closed under IRC section 121(b)(5).
	preRentalConverted := sampleConvertedProperty()
	preRentalConverted.ID = "converted-rental-first"
	preRentalConverted.InServiceDate = "2020-02-01"
	preRentalConverted.PrimaryResidenceStartDate = "2023-01-01"
	preRentalConverted.PrimaryResidenceEndDate = "2026-06-01"
	if rec, err := h.SaveRealEstateProperty(ctx, planning.SaveRealEstatePropertyRequest{Property: preRentalConverted}); err != nil || rec.Revision != "1" {
		t.Fatalf("expected rental-before-primary converted_residence save to succeed, got %+v (%v)", rec, err)
	}

	// Strict JSON decoding rejects unknown fields on all wire types.
	for _, tc := range []struct {
		name string
		raw  string
		dest any
	}{
		{"request unknown", `{"property":{"id":"p1"},"extra":1}`, &planning.SaveRealEstatePropertyRequest{}},
		{"property unknown", `{"id":"p1","bogus":true}`, &planning.RealEstateProperty{}},
		{"record unknown", `{"property":{"id":"p1"},"revision":1,"extra":true}`, &planning.RealEstatePropertyRecord{}},
		{"filter unknown", `{"kind":"rental","extra":1}`, &planning.RealEstatePropertyFilter{}},
	} {
		if err := json.Unmarshal([]byte(tc.raw), tc.dest); !errors.Is(err, planning.ErrInvalidInput) {
			t.Fatalf("%s: expected ErrInvalidInput, got %v", tc.name, err)
		}
	}

	// Exhaustive invalid save cases with exact RFC 6901 pointers.
	cases := []struct {
		name    string
		mutate  func(*planning.SaveRealEstatePropertyRequest)
		pointer string
	}{
		{"literal zero revision", func(r *planning.SaveRealEstatePropertyRequest) { r.Revision = "0" }, "/revision"},
		{"archived true on save", func(r *planning.SaveRealEstatePropertyRequest) { r.Property.Archived = true }, "/property/archived"},
		{"invalid id uppercase", func(r *planning.SaveRealEstatePropertyRequest) { r.Property.ID = "BadID" }, "/property/id"},
		{"empty name", func(r *planning.SaveRealEstatePropertyRequest) { r.Property.Name = "   " }, "/property/name"},
		{"control char in name", func(r *planning.SaveRealEstatePropertyRequest) { r.Property.Name = "Oak\nAve" }, "/property/name"},
		{"invalid kind", func(r *planning.SaveRealEstatePropertyRequest) { r.Property.Kind = "commercial" }, "/property/kind"},
		{"empty owner", func(r *planning.SaveRealEstatePropertyRequest) { r.Property.Owner = "" }, "/property/owner"},
		{"invalid purchaseDate", func(r *planning.SaveRealEstatePropertyRequest) { r.Property.PurchaseDate = "2024-02-30" }, "/property/purchaseDate"},
		{"zero purchasePrice", func(r *planning.SaveRealEstatePropertyRequest) { r.Property.PurchasePrice = planning.USDFromCents(0) }, "/property/purchasePrice"},
		{"negative purchasePrice", func(r *planning.SaveRealEstatePropertyRequest) {
			r.Property.PurchasePrice = planning.USDFromCents(-100)
		}, "/property/purchasePrice"},
		{"negative closingCosts", func(r *planning.SaveRealEstatePropertyRequest) { r.Property.ClosingCosts = planning.USDFromCents(-1) }, "/property/closingCosts"},
		{"negative landValue", func(r *planning.SaveRealEstatePropertyRequest) { r.Property.LandValue = planning.USDFromCents(-1) }, "/property/landValue"},
		{"negative capitalImprovements", func(r *planning.SaveRealEstatePropertyRequest) {
			r.Property.CapitalImprovements = planning.USDFromCents(-1)
		}, "/property/capitalImprovements"},
		{"closingCosts overflow", func(r *planning.SaveRealEstatePropertyRequest) {
			r.Property.PurchasePrice = planning.USDFromCents(math.MaxInt64 - 10)
			r.Property.ClosingCosts = planning.USDFromCents(100)
		}, "/property/closingCosts"},
		{"capitalImprovements overflow", func(r *planning.SaveRealEstatePropertyRequest) {
			r.Property.PurchasePrice = planning.USDFromCents(math.MaxInt64 - 10)
			r.Property.ClosingCosts = planning.USDFromCents(5)
			r.Property.CapitalImprovements = planning.USDFromCents(100)
		}, "/property/capitalImprovements"},
		{"primary with inServiceDate", func(r *planning.SaveRealEstatePropertyRequest) { r.Property.InServiceDate = "2020-01-01" }, "/property/inServiceDate"},
		{"primary missing start", func(r *planning.SaveRealEstatePropertyRequest) { r.Property.PrimaryResidenceStartDate = "" }, "/property/primaryResidenceStartDate"},
		{"primary start before purchase", func(r *planning.SaveRealEstatePropertyRequest) { r.Property.PrimaryResidenceStartDate = "2019-05-31" }, "/property/primaryResidenceStartDate"},
		{"primary missing end", func(r *planning.SaveRealEstatePropertyRequest) { r.Property.PrimaryResidenceEndDate = "" }, "/property/primaryResidenceEndDate"},
		{"primary end before start", func(r *planning.SaveRealEstatePropertyRequest) { r.Property.PrimaryResidenceEndDate = "2019-05-31" }, "/property/primaryResidenceEndDate"},
		{"rental landValue == purchasePrice", func(r *planning.SaveRealEstatePropertyRequest) {
			r.Property = sampleRentalProperty("")
			r.Property.LandValue = r.Property.PurchasePrice
		}, "/property/landValue"},
		{"rental landValue > purchasePrice", func(r *planning.SaveRealEstatePropertyRequest) {
			r.Property = sampleRentalProperty("")
			r.Property.LandValue = planning.USDFromCents(r.Property.PurchasePrice.Cents() + 1)
		}, "/property/landValue"},
		{"rental missing inServiceDate", func(r *planning.SaveRealEstatePropertyRequest) {
			r.Property = sampleRentalProperty("")
			r.Property.InServiceDate = ""
		}, "/property/inServiceDate"},
		{"rental inServiceDate before purchase", func(r *planning.SaveRealEstatePropertyRequest) {
			r.Property = sampleRentalProperty("")
			r.Property.InServiceDate = "2021-02-28"
		}, "/property/inServiceDate"},
		{"rental with primaryStart", func(r *planning.SaveRealEstatePropertyRequest) {
			r.Property = sampleRentalProperty("")
			r.Property.PrimaryResidenceStartDate = "2021-03-01"
		}, "/property/primaryResidenceStartDate"},
		{"rental with primaryEnd", func(r *planning.SaveRealEstatePropertyRequest) {
			r.Property = sampleRentalProperty("")
			r.Property.PrimaryResidenceEndDate = "2022-03-01"
		}, "/property/primaryResidenceEndDate"},
		{"converted landValue >= purchasePrice", func(r *planning.SaveRealEstatePropertyRequest) {
			r.Property = sampleConvertedProperty()
			r.Property.LandValue = r.Property.PurchasePrice
		}, "/property/landValue"},
		{"converted missing inServiceDate", func(r *planning.SaveRealEstatePropertyRequest) {
			r.Property = sampleConvertedProperty()
			r.Property.InServiceDate = ""
		}, "/property/inServiceDate"},
		{"converted inServiceDate before purchase", func(r *planning.SaveRealEstatePropertyRequest) {
			r.Property = sampleConvertedProperty()
			r.Property.InServiceDate = "2020-01-14"
		}, "/property/inServiceDate"},
		{"converted end before start", func(r *planning.SaveRealEstatePropertyRequest) {
			r.Property = sampleConvertedProperty()
			r.Property.PrimaryResidenceStartDate = "2022-01-01"
			r.Property.PrimaryResidenceEndDate = "2021-12-31"
		}, "/property/primaryResidenceEndDate"},
		{"invalid lenderLoanId", func(r *planning.SaveRealEstatePropertyRequest) {
			r.Property.LenderLoanID = "Bad.Loan_ID"
		}, "/property/lenderLoanId"},
	}

	for _, tc := range cases {
		req := planning.SaveRealEstatePropertyRequest{Property: samplePrimaryProperty()}
		req.Property.ID = "invalid-case"
		tc.mutate(&req)
		_, err := h.SaveRealEstateProperty(ctx, req)
		if !errors.Is(err, planning.ErrInvalidInput) {
			t.Fatalf("%s: expected ErrInvalidInput, got %v", tc.name, err)
		}
		if got, ok := planning.InputPointer(err); !ok || got != tc.pointer {
			t.Fatalf("%s: expected pointer %q, got %q (ok=%v, err=%v)", tc.name, tc.pointer, got, ok, err)
		}
	}

	// Invalid filter / get / archive pointers.
	_, err = h.ListRealEstateProperties(ctx, planning.RealEstatePropertyFilter{Kind: "bad"})
	assertRealEstateInvalidPointer(t, err, "/kind")
	_, err = h.GetRealEstateProperty(ctx, "BAD")
	assertRealEstateInvalidPointer(t, err, "/id")
	_, err = h.ArchiveRealEstateProperty(ctx, "BAD", "1")
	assertRealEstateInvalidPointer(t, err, "/id")
	_, err = h.ArchiveRealEstateProperty(ctx, "home-oak-ave", "")
	assertRealEstateInvalidPointer(t, err, "/revision")
	_, err = h.ArchiveRealEstateProperty(ctx, "home-oak-ave", "0")
	assertRealEstateInvalidPointer(t, err, "/revision")

	// Verify only the single valid converted property was ever persisted (zero writes from invalid cases).
	list, err := h.ListRealEstateProperties(ctx, planning.RealEstatePropertyFilter{IncludeArchived: true})
	if err != nil || len(list) != 1 || list[0].Property.ID != "converted-rental-first" {
		t.Fatalf("unexpected persisted records after invalid requests: %+v (%v)", list, err)
	}
}
