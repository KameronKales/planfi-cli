package planning_test

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/planning"
)

func mustShareQty(t *testing.T, s string) planning.ShareQuantity {
	t.Helper()
	q, err := planning.ParseShareQuantity(s)
	if err != nil {
		t.Fatalf("ParseShareQuantity(%q): %v", s, err)
	}
	return q
}

func equityBoolPtr(v bool) *bool { return &v }
func equityPricePtr(t *testing.T, s string) *planning.UnitPrice {
	t.Helper()
	p := mustUnitPrice(t, s)
	return &p
}

func sampleRSUGrant(t *testing.T, id string) planning.EquityGrant {
	t.Helper()
	return planning.EquityGrant{
		ID:          id,
		Kind:        "rsu",
		Symbol:      "acme",
		Owner:       "  Alex Rivera  ",
		Employer:    "  Acme Corp  ",
		GrantDate:   "2025-02-15",
		TotalShares: planning.WholeShares(1000),
		VestingSchedule: []planning.EquityVestTranche{
			{ID: "t1", VestDate: "2026-02-15", Shares: planning.WholeShares(250)},
			{ID: "t2", VestDate: "2026-02-15", Shares: planning.WholeShares(250)},
			{ID: "t3", VestDate: "2027-02-15", Shares: planning.WholeShares(500)},
		},
	}
}

func sampleISOGrant(t *testing.T, id string) planning.EquityGrant {
	t.Helper()
	return planning.EquityGrant{
		ID:             id,
		Kind:           "iso",
		Symbol:         "ACME",
		Owner:          "Alex Rivera",
		Employer:       "Acme Corp",
		GrantDate:      "2024-03-01",
		TotalShares:    planning.WholeShares(4000),
		StrikePrice:    equityPricePtr(t, "10.00"),
		ExpirationDate: "2034-03-01",
	}
}

func sampleESPPGrant(t *testing.T, id string) planning.EquityGrant {
	t.Helper()
	return planning.EquityGrant{
		ID:            id,
		Kind:          "espp",
		Symbol:        "BETA",
		Owner:         "Sam Rivera",
		Employer:      "Beta Inc",
		GrantDate:     "2024-05-01",
		TotalShares:   mustShareQty(t, "117.647059"),
		PurchaseDate:  "2024-11-01",
		OfferingFMV:   equityPricePtr(t, "100.00"),
		PurchaseFMV:   equityPricePtr(t, "120.00"),
		PurchasePrice: equityPricePtr(t, "85.00"),
		DiscountBps:   intPtr(1500),
		Lookback:      equityBoolPtr(true),
	}
}

func TestEquityGrantCRUDAcrossBackends(t *testing.T) {
	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			ctx := t.Context()
			var h *planning.Household
			var err error
			if backend == "memory" {
				h, err = planning.WithStore(memory.New())
			} else {
				requireSQLite(t)
				h, err = planning.Open(ctx, filepath.Join(t.TempDir(), "grants.sqlite"))
			}
			if err != nil {
				t.Fatal(err)
			}
			defer h.Close()

			// Empty list must return non-nil [] in JSON.
			empty, err := h.ListEquityGrants(ctx, planning.EquityGrantFilter{})
			if err != nil {
				t.Fatal(err)
			}
			if raw, err := json.Marshal(empty); err != nil || string(raw) != "[]" {
				t.Fatalf("expected [], got %s (%v)", string(raw), err)
			}

			// Missing ID returns household.ErrNotFound.
			if _, err := h.GetEquityGrant(ctx, "missing-grant"); !errors.Is(err, household.ErrNotFound) {
				t.Fatalf("expected ErrNotFound, got %v", err)
			}
			if _, err := h.ArchiveEquityGrant(ctx, "missing-grant", "1"); !errors.Is(err, household.ErrNotFound) {
				t.Fatalf("expected ErrNotFound archiving missing grant, got %v", err)
			}

			// Create with stale revision (> 0) for nonexistent grant fails with ErrRevisionConflict.
			if _, err := h.SaveEquityGrant(ctx, planning.SaveEquityGrantRequest{
				Grant:    sampleRSUGrant(t, "rsu-zeta"),
				Revision: "1",
			}); !errors.Is(err, planning.ErrRevisionConflict) {
				t.Fatalf("expected ErrRevisionConflict creating with revision 1, got %v", err)
			}

			// Create RSU, ISO, ESPP out of alphabetical order to verify deterministic sort.
			rsuSaved, err := h.SaveEquityGrant(ctx, planning.SaveEquityGrantRequest{
				Grant: sampleRSUGrant(t, "rsu-zeta"),
			})
			if err != nil {
				t.Fatal(err)
			}
			if rsuSaved.Revision != "1" || rsuSaved.Grant.Symbol != "ACME" || rsuSaved.Grant.Owner != "Alex Rivera" || rsuSaved.Grant.Employer != "Acme Corp" {
				t.Fatalf("unexpected saved RSU: %+v", rsuSaved)
			}

			isoSaved, err := h.SaveEquityGrant(ctx, planning.SaveEquityGrantRequest{
				Grant: sampleISOGrant(t, "iso-alpha"),
			})
			if err != nil || isoSaved.Revision != "1" {
				t.Fatalf("save ISO failed: %+v %v", isoSaved, err)
			}

			esppSaved, err := h.SaveEquityGrant(ctx, planning.SaveEquityGrantRequest{
				Grant: sampleESPPGrant(t, "espp-mid"),
			})
			if err != nil || esppSaved.Revision != "1" {
				t.Fatalf("save ESPP failed: %+v %v", esppSaved, err)
			}
			if esppSaved.Grant.TotalShares.String() != "117.647059" {
				t.Fatalf("expected fractional shares 117.647059, got %s", esppSaved.Grant.TotalShares.String())
			}

			// Zero-discount, lookback:false ESPP round-trips without losing zero/false pointer values.
			zeroESPP := sampleESPPGrant(t, "espp-zero")
			zeroESPP.DiscountBps = intPtr(0)
			zeroESPP.Lookback = equityBoolPtr(false)
			zeroESPP.PurchasePrice = equityPricePtr(t, "120.00")
			zeroSaved, err := h.SaveEquityGrant(ctx, planning.SaveEquityGrantRequest{Grant: zeroESPP})
			if err != nil {
				t.Fatal(err)
			}
			gotZero, err := h.GetEquityGrant(ctx, "espp-zero")
			if err != nil || gotZero.Grant.DiscountBps == nil || *gotZero.Grant.DiscountBps != 0 || gotZero.Grant.Lookback == nil || *gotZero.Grant.Lookback != false {
				t.Fatalf("zero/false ESPP fields lost on round-trip: %+v (%v)", gotZero, err)
			}
			if !reflect.DeepEqual(zeroSaved, gotZero) {
				t.Fatalf("saved vs fetched zero ESPP mismatch:\nsaved=%+v\ngot  =%+v", zeroSaved, gotZero)
			}

			// Duplicate revision:0 create fails with ErrRevisionConflict and leaves rev 1 intact.
			if _, err := h.SaveEquityGrant(ctx, planning.SaveEquityGrantRequest{
				Grant: sampleRSUGrant(t, "rsu-zeta"),
			}); !errors.Is(err, planning.ErrRevisionConflict) {
				t.Fatalf("expected ErrRevisionConflict on duplicate revision:0 create, got %v", err)
			}

			// Update RSU rev 1 -> 2.
			updatedRSU := rsuSaved.Grant
			updatedRSU.Employer = "Acme Holdings"
			rsuV2, err := h.SaveEquityGrant(ctx, planning.SaveEquityGrantRequest{
				Grant:    updatedRSU,
				Revision: rsuSaved.Revision,
			})
			if err != nil || rsuV2.Revision != "2" || rsuV2.Grant.Employer != "Acme Holdings" {
				t.Fatalf("update RSU 1->2 failed: %+v (%v)", rsuV2, err)
			}

			// Stale revision update fails with ErrRevisionConflict and leaves rev 2 untouched.
			staleRSU := rsuV2.Grant
			staleRSU.Employer = "Should Not Persist"
			if _, err := h.SaveEquityGrant(ctx, planning.SaveEquityGrantRequest{
				Grant:    staleRSU,
				Revision: "1",
			}); !errors.Is(err, planning.ErrRevisionConflict) {
				t.Fatalf("expected ErrRevisionConflict on stale update, got %v", err)
			}
			gotRSU, err := h.GetEquityGrant(ctx, "rsu-zeta")
			if err != nil || gotRSU.Revision != "2" || gotRSU.Grant.Employer != "Acme Holdings" {
				t.Fatalf("stale update mutated stored record: %+v (%v)", gotRSU, err)
			}

			// List returns deterministic ascending grant.id order.
			all, err := h.ListEquityGrants(ctx, planning.EquityGrantFilter{})
			if err != nil {
				t.Fatal(err)
			}
			gotIDs := make([]string, len(all))
			for i, rec := range all {
				gotIDs[i] = rec.Grant.ID
			}
			wantIDs := []string{"espp-mid", "espp-zero", "iso-alpha", "rsu-zeta"}
			if !reflect.DeepEqual(gotIDs, wantIDs) {
				t.Fatalf("expected sorted IDs %v, got %v", wantIDs, gotIDs)
			}

			// Filter by owner (case-insensitive), symbol (case-insensitive), and kind.
			byOwner, err := h.ListEquityGrants(ctx, planning.EquityGrantFilter{Owner: "alex rivera"})
			if err != nil || len(byOwner) != 2 || byOwner[0].Grant.ID != "iso-alpha" || byOwner[1].Grant.ID != "rsu-zeta" {
				t.Fatalf("owner filter mismatch: %+v (%v)", byOwner, err)
			}
			bySymbol, err := h.ListEquityGrants(ctx, planning.EquityGrantFilter{Symbol: "beta"})
			if err != nil || len(bySymbol) != 2 || bySymbol[0].Grant.ID != "espp-mid" || bySymbol[1].Grant.ID != "espp-zero" {
				t.Fatalf("symbol filter mismatch: %+v (%v)", bySymbol, err)
			}
			byKind, err := h.ListEquityGrants(ctx, planning.EquityGrantFilter{Kind: "iso"})
			if err != nil || len(byKind) != 1 || byKind[0].Grant.ID != "iso-alpha" {
				t.Fatalf("kind filter mismatch: %+v (%v)", byKind, err)
			}

			// Archive RSU: stale revision fails, matching revision advances 2 -> 3.
			if _, err := h.ArchiveEquityGrant(ctx, "rsu-zeta", "1"); !errors.Is(err, planning.ErrRevisionConflict) {
				t.Fatalf("expected ErrRevisionConflict on stale archive, got %v", err)
			}
			rsuV3, err := h.ArchiveEquityGrant(ctx, "rsu-zeta", rsuV2.Revision)
			if err != nil || rsuV3.Revision != "3" || !rsuV3.Grant.Archived {
				t.Fatalf("archive RSU 2->3 failed: %+v (%v)", rsuV3, err)
			}

			// Get still returns archived grant; List hides archived unless includeArchived: true.
			gotArchived, err := h.GetEquityGrant(ctx, "rsu-zeta")
			if err != nil || !gotArchived.Grant.Archived || gotArchived.Revision != "3" {
				t.Fatalf("GetEquityGrant on archived failed: %+v (%v)", gotArchived, err)
			}
			activeList, err := h.ListEquityGrants(ctx, planning.EquityGrantFilter{})
			if err != nil || len(activeList) != 3 {
				t.Fatalf("expected 3 active grants, got %d (%v)", len(activeList), err)
			}
			for _, rec := range activeList {
				if rec.Grant.ID == "rsu-zeta" {
					t.Fatal("archived grant appeared in active list")
				}
			}
			inclList, err := h.ListEquityGrants(ctx, planning.EquityGrantFilter{IncludeArchived: true})
			if err != nil || len(inclList) != 4 || inclList[3].Grant.ID != "rsu-zeta" || !inclList[3].Grant.Archived {
				t.Fatalf("expected archived grant with IncludeArchived, got %+v (%v)", inclList, err)
			}

			// Editing archived grant: stale revision -> ErrRevisionConflict; current revision -> ErrInvalidInput.
			editArchived := rsuV2.Grant
			editArchived.Archived = false
			if _, err := h.SaveEquityGrant(ctx, planning.SaveEquityGrantRequest{
				Grant:    editArchived,
				Revision: "2",
			}); !errors.Is(err, planning.ErrRevisionConflict) {
				t.Fatalf("expected ErrRevisionConflict on stale save to archived grant, got %v", err)
			}
			if _, err := h.SaveEquityGrant(ctx, planning.SaveEquityGrantRequest{
				Grant:    editArchived,
				Revision: rsuV3.Revision,
			}); !errors.Is(err, planning.ErrInvalidInput) {
				t.Fatalf("expected ErrInvalidInput editing archived grant, got %v", err)
			} else if ptr, ok := planning.InputPointer(err); !ok || ptr != "/grant/id" {
				t.Fatalf("expected /grant/id pointer editing archived grant, got %q (%v)", ptr, ok)
			}
			if _, err := h.ArchiveEquityGrant(ctx, "rsu-zeta", rsuV3.Revision); !errors.Is(err, planning.ErrInvalidInput) {
				t.Fatalf("expected ErrInvalidInput double-archiving grant, got %v", err)
			}
			afterArchived, err := h.GetEquityGrant(ctx, "rsu-zeta")
			if err != nil || !afterArchived.Grant.Archived || afterArchived.Revision != "3" {
				t.Fatalf("archived grant changed unexpectedly: %+v (%v)", afterArchived, err)
			}
		})
	}
}

func TestEquityGrantValidationAndPointers(t *testing.T) {
	ctx := t.Context()
	h, err := planning.WithStore(memory.New())
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()

	// Strict JSON unmarshaling checks (unknown fields, duplicate keys, null optional fields).
	jsonCases := []struct {
		name    string
		target  func() any
		raw     string
		wantPtr string
	}{
		{
			name:    "unknown field on SaveEquityGrantRequest",
			target:  func() any { return new(planning.SaveEquityGrantRequest) },
			raw:     `{"grant":{"id":"rsu-1","kind":"rsu","symbol":"ACME","owner":"Alex","grantDate":"2025-01-01","totalShares":10},"extra":true}`,
			wantPtr: "/extra",
		},
		{
			name:    "unknown field on EquityGrant",
			target:  func() any { return new(planning.SaveEquityGrantRequest) },
			raw:     `{"grant":{"id":"rsu-1","kind":"rsu","symbol":"ACME","owner":"Alex","grantDate":"2025-01-01","totalShares":10,"bogus":1}}`,
			wantPtr: "/grant/bogus",
		},
		{
			name:    "unknown field on EquityVestTranche",
			target:  func() any { return new(planning.SaveEquityGrantRequest) },
			raw:     `{"grant":{"id":"rsu-1","kind":"rsu","symbol":"ACME","owner":"Alex","grantDate":"2025-01-01","totalShares":10,"vestingSchedule":[{"id":"t1","vestDate":"2026-01-01","shares":10,"extra":1}]}}`,
			wantPtr: "/grant/vestingSchedule/0/extra",
		},
		{
			name:    "null optional field on EquityGrant",
			target:  func() any { return new(planning.SaveEquityGrantRequest) },
			raw:     `{"grant":{"id":"rsu-1","kind":"rsu","symbol":"ACME","owner":"Alex","grantDate":"2025-01-01","totalShares":10,"strikePrice":null}}`,
			wantPtr: "/grant/strikePrice",
		},
		{
			name:    "unknown field on EquityGrantFilter",
			target:  func() any { return new(planning.EquityGrantFilter) },
			raw:     `{"unknown":true}`,
			wantPtr: "/unknown",
		},
		{
			name:    "duplicate key on EquityGrantFilter",
			target:  func() any { return new(planning.EquityGrantFilter) },
			raw:     `{"kind":"rsu","kind":"iso"}`,
			wantPtr: "/kind",
		},
	}
	for _, tc := range jsonCases {
		t.Run(tc.name, func(t *testing.T) {
			err := json.Unmarshal([]byte(tc.raw), tc.target())
			if !errors.Is(err, planning.ErrInvalidInput) {
				t.Fatalf("expected ErrInvalidInput, got %v", err)
			}
			if ptr, ok := planning.InputPointer(err); !ok || ptr != tc.wantPtr {
				t.Fatalf("expected pointer %q, got %q (%v) err=%v", tc.wantPtr, ptr, ok, err)
			}
		})
	}

	// Domain validation checks on SaveEquityGrant.
	saveCases := []struct {
		name    string
		build   func() planning.SaveEquityGrantRequest
		wantPtr string
	}{
		{
			name: "literal zero revision",
			build: func() planning.SaveEquityGrantRequest {
				return planning.SaveEquityGrantRequest{Grant: sampleRSUGrant(t, "rsu-1"), Revision: "0"}
			},
			wantPtr: "/revision",
		},
		{
			name: "grant.archived true on save",
			build: func() planning.SaveEquityGrantRequest {
				g := sampleRSUGrant(t, "rsu-1")
				g.Archived = true
				return planning.SaveEquityGrantRequest{Grant: g}
			},
			wantPtr: "/grant/archived",
		},
		{
			name: "invalid grant id uppercase",
			build: func() planning.SaveEquityGrantRequest {
				return planning.SaveEquityGrantRequest{Grant: sampleRSUGrant(t, "RSU-1")}
			},
			wantPtr: "/grant/id",
		},
		{
			name: "invalid kind",
			build: func() planning.SaveEquityGrantRequest {
				g := sampleRSUGrant(t, "rsu-1")
				g.Kind = "nso"
				return planning.SaveEquityGrantRequest{Grant: g}
			},
			wantPtr: "/grant/kind",
		},
		{
			name: "symbol with internal whitespace",
			build: func() planning.SaveEquityGrantRequest {
				g := sampleRSUGrant(t, "rsu-1")
				g.Symbol = "AC ME"
				return planning.SaveEquityGrantRequest{Grant: g}
			},
			wantPtr: "/grant/symbol",
		},
		{
			name: "symbol over 32 chars",
			build: func() planning.SaveEquityGrantRequest {
				g := sampleRSUGrant(t, "rsu-1")
				g.Symbol = strings.Repeat("A", 33)
				return planning.SaveEquityGrantRequest{Grant: g}
			},
			wantPtr: "/grant/symbol",
		},
		{
			name: "empty owner",
			build: func() planning.SaveEquityGrantRequest {
				g := sampleRSUGrant(t, "rsu-1")
				g.Owner = "   "
				return planning.SaveEquityGrantRequest{Grant: g}
			},
			wantPtr: "/grant/owner",
		},
		{
			name: "employer over 120 chars",
			build: func() planning.SaveEquityGrantRequest {
				g := sampleRSUGrant(t, "rsu-1")
				g.Employer = strings.Repeat("E", 121)
				return planning.SaveEquityGrantRequest{Grant: g}
			},
			wantPtr: "/grant/employer",
		},
		{
			name: "bad grantDate",
			build: func() planning.SaveEquityGrantRequest {
				g := sampleRSUGrant(t, "rsu-1")
				g.GrantDate = "2025-02-30"
				return planning.SaveEquityGrantRequest{Grant: g}
			},
			wantPtr: "/grant/grantDate",
		},
		{
			name: "zero totalShares",
			build: func() planning.SaveEquityGrantRequest {
				g := sampleRSUGrant(t, "rsu-1")
				g.TotalShares = planning.WholeShares(0)
				return planning.SaveEquityGrantRequest{Grant: g}
			},
			wantPtr: "/grant/totalShares",
		},
		{
			name: "RSU empty vestingSchedule",
			build: func() planning.SaveEquityGrantRequest {
				g := sampleRSUGrant(t, "rsu-1")
				g.VestingSchedule = nil
				return planning.SaveEquityGrantRequest{Grant: g}
			},
			wantPtr: "/grant/vestingSchedule",
		},
		{
			name: "RSU with strikePrice",
			build: func() planning.SaveEquityGrantRequest {
				g := sampleRSUGrant(t, "rsu-1")
				g.StrikePrice = equityPricePtr(t, "10.00")
				return planning.SaveEquityGrantRequest{Grant: g}
			},
			wantPtr: "/grant/strikePrice",
		},
		{
			name: "RSU with expirationDate",
			build: func() planning.SaveEquityGrantRequest {
				g := sampleRSUGrant(t, "rsu-1")
				g.ExpirationDate = "2030-01-01"
				return planning.SaveEquityGrantRequest{Grant: g}
			},
			wantPtr: "/grant/expirationDate",
		},
		{
			name: "RSU with purchaseDate",
			build: func() planning.SaveEquityGrantRequest {
				g := sampleRSUGrant(t, "rsu-1")
				g.PurchaseDate = "2025-06-01"
				return planning.SaveEquityGrantRequest{Grant: g}
			},
			wantPtr: "/grant/purchaseDate",
		},
		{
			name: "ISO missing strikePrice",
			build: func() planning.SaveEquityGrantRequest {
				g := sampleISOGrant(t, "iso-1")
				g.StrikePrice = nil
				return planning.SaveEquityGrantRequest{Grant: g}
			},
			wantPtr: "/grant/strikePrice",
		},
		{
			name: "ISO zero strikePrice",
			build: func() planning.SaveEquityGrantRequest {
				g := sampleISOGrant(t, "iso-1")
				g.StrikePrice = equityPricePtr(t, "0.00")
				return planning.SaveEquityGrantRequest{Grant: g}
			},
			wantPtr: "/grant/strikePrice",
		},
		{
			name: "ISO expirationDate equal to grantDate",
			build: func() planning.SaveEquityGrantRequest {
				g := sampleISOGrant(t, "iso-1")
				g.ExpirationDate = g.GrantDate
				return planning.SaveEquityGrantRequest{Grant: g}
			},
			wantPtr: "/grant/expirationDate",
		},
		{
			name: "ESPP with vestingSchedule",
			build: func() planning.SaveEquityGrantRequest {
				g := sampleESPPGrant(t, "espp-1")
				g.VestingSchedule = []planning.EquityVestTranche{}
				return planning.SaveEquityGrantRequest{Grant: g}
			},
			wantPtr: "/grant/vestingSchedule",
		},
		{
			name: "ESPP with strikePrice",
			build: func() planning.SaveEquityGrantRequest {
				g := sampleESPPGrant(t, "espp-1")
				g.StrikePrice = equityPricePtr(t, "10.00")
				return planning.SaveEquityGrantRequest{Grant: g}
			},
			wantPtr: "/grant/strikePrice",
		},
		{
			name: "ESPP purchaseDate before grantDate",
			build: func() planning.SaveEquityGrantRequest {
				g := sampleESPPGrant(t, "espp-1")
				g.PurchaseDate = "2024-04-30"
				return planning.SaveEquityGrantRequest{Grant: g}
			},
			wantPtr: "/grant/purchaseDate",
		},
		{
			name: "ESPP purchasePrice greater than purchaseFmv",
			build: func() planning.SaveEquityGrantRequest {
				g := sampleESPPGrant(t, "espp-1")
				g.PurchasePrice = equityPricePtr(t, "120.01")
				return planning.SaveEquityGrantRequest{Grant: g}
			},
			wantPtr: "/grant/purchasePrice",
		},
		{
			name: "ESPP discountBps > 1500",
			build: func() planning.SaveEquityGrantRequest {
				g := sampleESPPGrant(t, "espp-1")
				g.DiscountBps = intPtr(1501)
				return planning.SaveEquityGrantRequest{Grant: g}
			},
			wantPtr: "/grant/discountBps",
		},
		{
			name: "ESPP negative discountBps",
			build: func() planning.SaveEquityGrantRequest {
				g := sampleESPPGrant(t, "espp-1")
				g.DiscountBps = intPtr(-1)
				return planning.SaveEquityGrantRequest{Grant: g}
			},
			wantPtr: "/grant/discountBps",
		},
		{
			name: "ESPP missing lookback",
			build: func() planning.SaveEquityGrantRequest {
				g := sampleESPPGrant(t, "espp-1")
				g.Lookback = nil
				return planning.SaveEquityGrantRequest{Grant: g}
			},
			wantPtr: "/grant/lookback",
		},
		{
			name: "non-monotonic vesting dates",
			build: func() planning.SaveEquityGrantRequest {
				g := sampleRSUGrant(t, "rsu-1")
				g.VestingSchedule = []planning.EquityVestTranche{
					{ID: "t1", VestDate: "2026-06-01", Shares: planning.WholeShares(250)},
					{ID: "t2", VestDate: "2026-05-01", Shares: planning.WholeShares(250)},
				}
				return planning.SaveEquityGrantRequest{Grant: g}
			},
			wantPtr: "/grant/vestingSchedule/1/vestDate",
		},
		{
			name: "vestDate before grantDate",
			build: func() planning.SaveEquityGrantRequest {
				g := sampleRSUGrant(t, "rsu-1")
				g.VestingSchedule = []planning.EquityVestTranche{
					{ID: "t1", VestDate: "2025-02-14", Shares: planning.WholeShares(250)},
				}
				return planning.SaveEquityGrantRequest{Grant: g}
			},
			wantPtr: "/grant/vestingSchedule/0/vestDate",
		},
		{
			name: "duplicate tranche ID",
			build: func() planning.SaveEquityGrantRequest {
				g := sampleRSUGrant(t, "rsu-1")
				g.VestingSchedule = []planning.EquityVestTranche{
					{ID: "t1", VestDate: "2026-02-15", Shares: planning.WholeShares(250)},
					{ID: "t1", VestDate: "2027-02-15", Shares: planning.WholeShares(250)},
				}
				return planning.SaveEquityGrantRequest{Grant: g}
			},
			wantPtr: "/grant/vestingSchedule/1/id",
		},
		{
			name: "tranche sum exceeds totalShares",
			build: func() planning.SaveEquityGrantRequest {
				g := sampleRSUGrant(t, "rsu-1")
				g.TotalShares = planning.WholeShares(400)
				g.VestingSchedule = []planning.EquityVestTranche{
					{ID: "t1", VestDate: "2026-02-15", Shares: planning.WholeShares(250)},
					{ID: "t2", VestDate: "2027-02-15", Shares: planning.WholeShares(150)},
					{ID: "t3", VestDate: "2028-02-15", Shares: mustShareQty(t, "0.000001")},
				}
				return planning.SaveEquityGrantRequest{Grant: g}
			},
			wantPtr: "/grant/vestingSchedule",
		},
	}

	for _, tc := range saveCases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := h.SaveEquityGrant(ctx, tc.build())
			if !errors.Is(err, planning.ErrInvalidInput) {
				t.Fatalf("expected ErrInvalidInput, got %v", err)
			}
			if ptr, ok := planning.InputPointer(err); !ok || ptr != tc.wantPtr {
				t.Fatalf("expected pointer %q, got %q (%v) err=%v", tc.wantPtr, ptr, ok, err)
			}
		})
	}

	// Verify invalid filter / get / archive pointers.
	if _, err := h.GetEquityGrant(ctx, "BAD ID"); !errors.Is(err, planning.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput on bad get id, got %v", err)
	} else if ptr, ok := planning.InputPointer(err); !ok || ptr != "/id" {
		t.Fatalf("expected /id pointer, got %q", ptr)
	}
	if _, err := h.ArchiveEquityGrant(ctx, "BAD ID", "1"); !errors.Is(err, planning.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput on bad archive id, got %v", err)
	} else if ptr, ok := planning.InputPointer(err); !ok || ptr != "/id" {
		t.Fatalf("expected /id pointer, got %q", ptr)
	}
	if _, err := h.ArchiveEquityGrant(ctx, "rsu-1", ""); !errors.Is(err, planning.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput on empty revision archive, got %v", err)
	} else if ptr, ok := planning.InputPointer(err); !ok || ptr != "/revision" {
		t.Fatalf("expected /revision pointer, got %q", ptr)
	}
	if _, err := h.ArchiveEquityGrant(ctx, "rsu-1", "0"); !errors.Is(err, planning.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput on literal zero revision archive, got %v", err)
	} else if ptr, ok := planning.InputPointer(err); !ok || ptr != "/revision" {
		t.Fatalf("expected /revision pointer, got %q", ptr)
	}
	if _, err := h.ListEquityGrants(ctx, planning.EquityGrantFilter{Kind: "bogus"}); !errors.Is(err, planning.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput on bad kind filter, got %v", err)
	} else if ptr, ok := planning.InputPointer(err); !ok || ptr != "/kind" {
		t.Fatalf("expected /kind pointer, got %q", ptr)
	}

	// Zero writes survived any invalid call.
	remaining, err := h.ListEquityGrants(ctx, planning.EquityGrantFilter{IncludeArchived: true})
	if err != nil || len(remaining) != 0 {
		t.Fatalf("expected zero persisted grants after invalid requests, got %+v (%v)", remaining, err)
	}
}
