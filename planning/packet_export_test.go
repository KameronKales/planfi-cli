package planning_test

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/planning"
)

type packetExportCountingStore struct {
	inner   household.Store
	views   atomic.Int64
	updates atomic.Int64
}

func (s *packetExportCountingStore) View(ctx context.Context, fn func(household.Reader) error) error {
	s.views.Add(1)
	return s.inner.View(ctx, fn)
}

func (s *packetExportCountingStore) Update(ctx context.Context, fn func(household.Writer) error) error {
	s.updates.Add(1)
	return s.inner.Update(ctx, fn)
}

func (s *packetExportCountingStore) Close() error {
	return s.inner.Close()
}

func TestExportPacketRequestValidation(t *testing.T) {
	t.Run("enum helpers and defaults", func(t *testing.T) {
		wantDefaults := map[planning.PacketKind]planning.ViewScope{
			planning.PacketKindSpouse:     planning.ViewScopeSpouse,
			planning.PacketKindContinuity: planning.ViewScopeExecutor,
			planning.PacketKindOwnership:  planning.ViewScopeEstateAttorney,
			planning.PacketKindCPA:        planning.ViewScopeCPA,
			planning.PacketKindEstate:     planning.ViewScopeEstateAttorney,
		}
		kinds := planning.AllPacketKinds()
		if len(kinds) != len(wantDefaults) {
			t.Fatalf("AllPacketKinds len = %d, want %d", len(kinds), len(wantDefaults))
		}
		for _, k := range kinds {
			if !k.IsValid() {
				t.Fatalf("kind %q should be valid", k)
			}
			if got := k.DefaultViewScope(); got != wantDefaults[k] {
				t.Fatalf("DefaultViewScope(%q) = %q, want %q", k, got, wantDefaults[k])
			}
			wantSVG := k == planning.PacketKindOwnership || k == planning.PacketKindEstate
			if k.SupportsSVG() != wantSVG {
				t.Fatalf("SupportsSVG(%q) = %v, want %v", k, k.SupportsSVG(), wantSVG)
			}
		}
		formats := planning.AllPacketFormats()
		if !slices.Equal(formats, []planning.PacketFormat{planning.PacketFormatJSON, planning.PacketFormatHTML, planning.PacketFormatSVG}) {
			t.Fatalf("AllPacketFormats = %v", formats)
		}
	})

	invalidJSONCases := []struct {
		name    string
		raw     string
		wantPtr string
	}{
		{name: "missing kind", raw: `{"asOf":"2026-06-15"}`, wantPtr: "/kind"},
		{name: "blank kind", raw: `{"kind":"","asOf":"2026-06-15"}`, wantPtr: "/kind"},
		{name: "uppercase kind", raw: `{"kind":"SPOUSE","asOf":"2026-06-15"}`, wantPtr: "/kind"},
		{name: "unknown kind", raw: `{"kind":"tax","asOf":"2026-06-15"}`, wantPtr: "/kind"},
		{name: "null kind", raw: `{"kind":null,"asOf":"2026-06-15"}`, wantPtr: "/kind"},
		{name: "missing asOf", raw: `{"kind":"spouse"}`, wantPtr: "/asOf"},
		{name: "invalid asOf", raw: `{"kind":"spouse","asOf":"2026-02-30"}`, wantPtr: "/asOf"},
		{name: "blank format", raw: `{"kind":"spouse","asOf":"2026-06-15","format":""}`, wantPtr: "/format"},
		{name: "null format", raw: `{"kind":"spouse","asOf":"2026-06-15","format":null}`, wantPtr: "/format"},
		{name: "unknown format", raw: `{"kind":"spouse","asOf":"2026-06-15","format":"pdf"}`, wantPtr: "/format"},
		{name: "svg on spouse", raw: `{"kind":"spouse","asOf":"2026-06-15","format":"svg"}`, wantPtr: "/format"},
		{name: "svg on continuity", raw: `{"kind":"continuity","asOf":"2026-06-15","format":"svg"}`, wantPtr: "/format"},
		{name: "svg on cpa", raw: `{"kind":"cpa","asOf":"2026-06-15","format":"svg"}`, wantPtr: "/format"},
		{name: "blank viewScope", raw: `{"kind":"spouse","asOf":"2026-06-15","viewScope":""}`, wantPtr: "/viewScope"},
		{name: "null viewScope", raw: `{"kind":"spouse","asOf":"2026-06-15","viewScope":null}`, wantPtr: "/viewScope"},
		{name: "unknown viewScope", raw: `{"kind":"spouse","asOf":"2026-06-15","viewScope":"admin"}`, wantPtr: "/viewScope"},
		{name: "taxYear on spouse", raw: `{"kind":"spouse","asOf":"2026-06-15","taxYear":2026}`, wantPtr: "/taxYear"},
		{name: "taxYear zero on spouse", raw: `{"kind":"spouse","asOf":"2026-06-15","taxYear":0}`, wantPtr: "/taxYear"},
		{name: "taxYear on continuity", raw: `{"kind":"continuity","asOf":"2026-06-15","taxYear":2026}`, wantPtr: "/taxYear"},
		{name: "taxYear on ownership", raw: `{"kind":"ownership","asOf":"2026-06-15","taxYear":2026}`, wantPtr: "/taxYear"},
		{name: "taxYear on estate", raw: `{"kind":"estate","asOf":"2026-06-15","taxYear":2026}`, wantPtr: "/taxYear"},
		{name: "taxYear zero on cpa", raw: `{"kind":"cpa","asOf":"2026-06-15","taxYear":0}`, wantPtr: "/taxYear"},
		{name: "taxYear after asOf on cpa", raw: `{"kind":"cpa","asOf":"2026-06-15","taxYear":2027}`, wantPtr: "/taxYear"},
		{name: "taxYear out of range on cpa", raw: `{"kind":"cpa","asOf":"2026-06-15","taxYear":1899}`, wantPtr: "/taxYear"},
		{name: "scenario on continuity", raw: `{"kind":"continuity","asOf":"2026-06-15","scenario":"default"}`, wantPtr: "/scenario"},
		{name: "scenario on ownership", raw: `{"kind":"ownership","asOf":"2026-06-15","scenario":"default"}`, wantPtr: "/scenario"},
		{name: "scenario on cpa", raw: `{"kind":"cpa","asOf":"2026-06-15","scenario":"default"}`, wantPtr: "/scenario"},
		{name: "scenario on estate", raw: `{"kind":"estate","asOf":"2026-06-15","scenario":"default"}`, wantPtr: "/scenario"},
		{name: "blank scenario on spouse", raw: `{"kind":"spouse","asOf":"2026-06-15","scenario":""}`, wantPtr: "/scenario"},
		{name: "fromDate on continuity", raw: `{"kind":"continuity","asOf":"2026-06-15","fromDate":"2026-01-01"}`, wantPtr: "/fromDate"},
		{name: "fromDate on ownership", raw: `{"kind":"ownership","asOf":"2026-06-15","fromDate":"2026-01-01"}`, wantPtr: "/fromDate"},
		{name: "fromDate on cpa", raw: `{"kind":"cpa","asOf":"2026-06-15","fromDate":"2026-01-01"}`, wantPtr: "/fromDate"},
		{name: "fromDate on estate", raw: `{"kind":"estate","asOf":"2026-06-15","fromDate":"2026-01-01"}`, wantPtr: "/fromDate"},
		{name: "fromDate equal asOf on spouse", raw: `{"kind":"spouse","asOf":"2026-06-15","fromDate":"2026-06-15"}`, wantPtr: "/fromDate"},
		{name: "fromDate after asOf on spouse", raw: `{"kind":"spouse","asOf":"2026-06-15","fromDate":"2026-06-16"}`, wantPtr: "/fromDate"},
		{name: "unknown field", raw: `{"kind":"spouse","asOf":"2026-06-15","extra":1}`, wantPtr: "/extra"},
		{name: "duplicate key", raw: `{"kind":"spouse","kind":"spouse","asOf":"2026-06-15"}`, wantPtr: "/kind"},
		{name: "null realEstateMarketValues", raw: `{"kind":"spouse","asOf":"2026-06-15","realEstateMarketValues":null}`, wantPtr: "/realEstateMarketValues"},
	}

	for _, tc := range invalidJSONCases {
		t.Run(tc.name, func(t *testing.T) {
			var req planning.ExportPacketRequest
			err := json.Unmarshal([]byte(tc.raw), &req)
			if err == nil {
				t.Fatalf("expected error for %s, got nil", tc.raw)
			}
			if !errors.Is(err, planning.ErrInvalidInput) {
				t.Fatalf("expected ErrInvalidInput, got %v", err)
			}
			if ptr, ok := planning.InputPointer(err); !ok || ptr != tc.wantPtr {
				t.Fatalf("pointer = (%q, %v), want %q (err=%v)", ptr, ok, tc.wantPtr, err)
			}
		})
	}

	t.Run("valid requests decode and default properly", func(t *testing.T) {
		var req planning.ExportPacketRequest
		if err := json.Unmarshal([]byte(`{"kind":"cpa","asOf":"2026-06-15","taxYear":2026}`), &req); err != nil {
			t.Fatalf("Unmarshal valid cpa request: %v", err)
		}
		if req.EffectiveFormat() != planning.PacketFormatJSON {
			t.Fatalf("EffectiveFormat = %q, want json", req.EffectiveFormat())
		}
		if req.EffectiveViewScope() != planning.ViewScopeCPA {
			t.Fatalf("EffectiveViewScope = %q, want cpa", req.EffectiveViewScope())
		}
	})
}

func TestExportPacketAllFiveKindsFormatsDefaultScopesAndSingleSnapshot(t *testing.T) {
	rawStore := memory.New()
	seedH, err := planning.WithStore(rawStore)
	if err != nil {
		t.Fatalf("WithStore: %v", err)
	}
	seedWorkedCase1Household(t, seedH)

	ctx := context.Background()
	if _, err := seedH.SaveHouseholdEntity(ctx, planning.SaveHouseholdEntityRequest{
		Payload:     planning.HouseholdEntity{ID: "alice", Kind: planning.HouseholdEntityPerson, DisplayName: "Alice Example"},
		EffectiveAt: "2025-01-01",
	}); err != nil {
		t.Fatalf("SaveHouseholdEntity(alice): %v", err)
	}
	if _, err := seedH.SaveHouseholdEntity(ctx, planning.SaveHouseholdEntityRequest{
		Payload:     planning.HouseholdEntity{ID: "family-trust", Kind: planning.HouseholdEntityTrust, DisplayName: "Example Family Revocable Trust"},
		EffectiveAt: "2025-01-01",
	}); err != nil {
		t.Fatalf("SaveHouseholdEntity(family-trust): %v", err)
	}
	if _, err := seedH.SaveEstateInstrument(ctx, planning.SaveEstateInstrumentRequest{
		Payload: planning.EstateInstrument{
			ID:          "rev-trust",
			Kind:        planning.EstateInstrumentRevocableTrust,
			SubjectRefs: []planning.AssetRef{"entity:family-trust"},
			Appointments: []planning.EstateAppointment{
				{Role: planning.EstateRoleTrustee, EntityRef: "entity:alice", Priority: 1},
			},
		},
		EffectiveAt: "2025-01-01",
	}); err != nil {
		t.Fatalf("SaveEstateInstrument: %v", err)
	}

	cs := &packetExportCountingStore{inner: rawStore}
	h, err := planning.WithStore(cs)
	if err != nil {
		t.Fatalf("WithStore(countingStore): %v", err)
	}

	for _, kind := range planning.AllPacketKinds() {
		t.Run("default_json/"+string(kind), func(t *testing.T) {
			beforeViews := cs.views.Load()
			beforeUpdates := cs.updates.Load()

			res, err := h.ExportPacket(ctx, planning.ExportPacketRequest{
				Kind: kind,
				AsOf: "2026-06-15",
			})
			if err != nil {
				t.Fatalf("ExportPacket(%s): %v", kind, err)
			}
			if gotViews := cs.views.Load() - beforeViews; gotViews != 1 {
				t.Fatalf("ExportPacket(%s) opened %d View transactions, want 1", kind, gotViews)
			}
			if gotUpdates := cs.updates.Load() - beforeUpdates; gotUpdates != 0 {
				t.Fatalf("ExportPacket(%s) opened %d Update transactions, want 0", kind, gotUpdates)
			}
			if err := res.Validate(); err != nil {
				t.Fatalf("res.Validate(): %v", err)
			}
			if res.SchemaVersion != planning.PacketExportSchemaVersion {
				t.Fatalf("SchemaVersion = %d, want 1", res.SchemaVersion)
			}
			if res.Kind != kind {
				t.Fatalf("Kind = %q, want %q", res.Kind, kind)
			}
			if res.Format != planning.PacketFormatJSON {
				t.Fatalf("Format = %q, want json", res.Format)
			}
			if res.ScopeMeta.ViewScope != kind.DefaultViewScope() {
				t.Fatalf("ScopeMeta.ViewScope = %q, want %q", res.ScopeMeta.ViewScope, kind.DefaultViewScope())
			}
			if res.HTML != "" || res.SVG != "" {
				t.Fatalf("expected empty HTML/SVG for json format, got html=%d svg=%d", len(res.HTML), len(res.SVG))
			}
			wantDigest, err := planning.ComputeExportPacketDigest(res)
			if err != nil {
				t.Fatalf("ComputeExportPacketDigest: %v", err)
			}
			if res.PacketDigest != wantDigest {
				t.Fatalf("PacketDigest = %q, want %q", res.PacketDigest, wantDigest)
			}

			// Strict JSON round-trip check.
			wire, err := json.Marshal(res)
			if err != nil {
				t.Fatalf("json.Marshal: %v", err)
			}
			var decoded planning.ExportPacketResult
			if err := json.Unmarshal(wire, &decoded); err != nil {
				t.Fatalf("json.Unmarshal round-trip: %v", err)
			}
			if decoded.PacketDigest != res.PacketDigest {
				t.Fatalf("round-trip digest drifted: %q vs %q", decoded.PacketDigest, res.PacketDigest)
			}
		})

		t.Run("format_html_meta/"+string(kind), func(t *testing.T) {
			res, err := h.ExportPacket(ctx, planning.ExportPacketRequest{
				Kind:   kind,
				AsOf:   "2026-06-15",
				Format: planning.PacketFormatHTML,
			})
			if err != nil {
				t.Fatalf("ExportPacket(%s, html): %v", kind, err)
			}
			if res.Format != planning.PacketFormatHTML {
				t.Fatalf("Format = %q, want html", res.Format)
			}
			if err := res.Validate(); err != nil {
				t.Fatalf("res.Validate(): %v", err)
			}
		})
	}

	for _, kind := range []planning.PacketKind{planning.PacketKindOwnership, planning.PacketKindEstate} {
		t.Run("format_svg/"+string(kind), func(t *testing.T) {
			res, err := h.ExportPacket(ctx, planning.ExportPacketRequest{
				Kind:   kind,
				AsOf:   "2026-06-15",
				Format: planning.PacketFormatSVG,
			})
			if err != nil {
				t.Fatalf("ExportPacket(%s, svg): %v", kind, err)
			}
			if err := res.Validate(); err != nil {
				t.Fatalf("res.Validate(): %v", err)
			}
			trimmedSVG := strings.TrimSpace(res.SVG)
			if !strings.HasPrefix(trimmedSVG, "<svg ") || !strings.HasSuffix(trimmedSVG, "</svg>") {
				t.Fatalf("unexpected SVG envelope for %s", kind)
			}
			wantDigest := planning.ComputePacketPayloadDigest([]byte(res.SVG))
			if res.PacketDigest != wantDigest {
				t.Fatalf("SVG PacketDigest = %q, want sha256(SVG)=%q", res.PacketDigest, wantDigest)
			}
		})
	}

	t.Run("explicit viewScope override", func(t *testing.T) {
		res, err := h.ExportPacket(ctx, planning.ExportPacketRequest{
			Kind:      planning.PacketKindCPA,
			AsOf:      "2026-06-15",
			ViewScope: planning.ViewScopeFull,
		})
		if err != nil {
			t.Fatalf("ExportPacket(cpa, full): %v", err)
		}
		if res.ScopeMeta.ViewScope != planning.ViewScopeFull {
			t.Fatalf("ScopeMeta.ViewScope = %q, want full", res.ScopeMeta.ViewScope)
		}
	})
}

func TestExportPacketWorkedCase1And2AndZeroExistenceOracle(t *testing.T) {
	ctx := context.Background()

	t.Run("Worked Case 1 CPA exact-cent parity and adjacent asOf", func(t *testing.T) {
		h := cpaNewHousehold(t)
		seedWorkedCase1Household(t, h)

		res, err := h.ExportPacket(ctx, planning.ExportPacketRequest{
			Kind:    planning.PacketKindCPA,
			AsOf:    "2026-06-15",
			TaxYear: 2026,
		})
		if err != nil {
			t.Fatalf("ExportPacket(cpa): %v", err)
		}
		if res.CPA == nil {
			t.Fatal("expected non-nil CPA payload")
		}
		if got := res.CPA.RealizedLots.TotalNetRealizedGain.String(); got != "3290.00" {
			t.Fatalf("TotalNetRealizedGain = %s, want 3290.00", got)
		}
		if got := res.CPA.RealizedLots.ShortTermNetGain.String(); got != "-200.00" {
			t.Fatalf("ShortTermNetGain = %s, want -200.00", got)
		}
		if got := res.CPA.RealizedLots.LongTermNetGain.String(); got != "3490.00" {
			t.Fatalf("LongTermNetGain = %s, want 3490.00", got)
		}
		if got := res.CPA.DividendsAndInterest.TotalDividends.String(); got != "500.00" {
			t.Fatalf("TotalDividends = %s, want 500.00", got)
		}
		if got := res.CPA.HSAShoebox.CumulativeUnreimbursedAsOf.String(); got != "1650.25" {
			t.Fatalf("CumulativeUnreimbursedAsOf = %s, want 1650.25", got)
		}

		// Adjacent boundary asOf=2026-06-16 adds +$777.00 sale -> $4,067.00.
		resNext, err := h.ExportPacket(ctx, planning.ExportPacketRequest{
			Kind:    planning.PacketKindCPA,
			AsOf:    "2026-06-16",
			TaxYear: 2026,
		})
		if err != nil {
			t.Fatalf("ExportPacket(cpa, 2026-06-16): %v", err)
		}
		if got := resNext.CPA.RealizedLots.TotalNetRealizedGain.String(); got != "4067.00" {
			t.Fatalf("adjacent TotalNetRealizedGain = %s, want 4067.00", got)
		}

		// Zero-existence-oracle: adding 2 med_poa instruments + 2 med_poa docs produces byte-identical CPA ExportPacketResult and digest.
		beforeBytes, err := json.Marshal(res)
		if err != nil {
			t.Fatalf("json.Marshal(before): %v", err)
		}
		if _, err := h.SaveHouseholdEntity(ctx, planning.SaveHouseholdEntityRequest{
			Payload:     planning.HouseholdEntity{ID: "alice", Kind: planning.HouseholdEntityPerson, DisplayName: "Alice Example"},
			EffectiveAt: "2025-01-01",
		}); err != nil {
			t.Fatalf("SaveHouseholdEntity(alice): %v", err)
		}
		if _, err := h.SaveHouseholdEntity(ctx, planning.SaveHouseholdEntityRequest{
			Payload:     planning.HouseholdEntity{ID: "bob", Kind: planning.HouseholdEntityPerson, DisplayName: "Bob Example"},
			EffectiveAt: "2025-01-01",
		}); err != nil {
			t.Fatalf("SaveHouseholdEntity(bob): %v", err)
		}
		for _, id := range []string{"med-poa-extra-1", "med-poa-extra-2"} {
			if _, err := h.SaveEstateInstrument(ctx, planning.SaveEstateInstrumentRequest{
				Payload: planning.EstateInstrument{
					ID:          id,
					Kind:        planning.EstateInstrumentMedPOA,
					SubjectRefs: []planning.AssetRef{"entity:alice"},
					Appointments: []planning.EstateAppointment{
						{Role: planning.EstateRoleAgent, EntityRef: "entity:bob", Priority: 1},
					},
				},
				EffectiveAt: "2026-01-01",
			}); err != nil {
				t.Fatalf("SaveEstateInstrument(%s): %v", id, err)
			}
			if _, err := h.SaveDocumentRef(ctx, planning.SaveDocumentRefRequest{
				Payload: planning.DocumentRef{
					ID:            "doc-" + id,
					Kind:          planning.DocumentKindPOA,
					POAType:       planning.POATypeMedical,
					Title:         "CANARY_MED_POA_" + id,
					URI:           "file:///synthetic/CANARY_LOCAL_URI_" + id + ".pdf",
					SHA256:        strings.Repeat("a", 64),
					EffectiveDate: "2026-01-01",
					LinkedRefs:    []planning.AssetRef{"entity:alice"},
				},
				EffectiveAt: "2026-01-01",
			}); err != nil {
				t.Fatalf("SaveDocumentRef(%s): %v", id, err)
			}
		}

		afterRes, err := h.ExportPacket(ctx, planning.ExportPacketRequest{
			Kind:    planning.PacketKindCPA,
			AsOf:    "2026-06-15",
			TaxYear: 2026,
		})
		if err != nil {
			t.Fatalf("ExportPacket(cpa after med_poa): %v", err)
		}
		afterBytes, err := json.Marshal(afterRes)
		if err != nil {
			t.Fatalf("json.Marshal(after): %v", err)
		}
		if string(beforeBytes) != string(afterBytes) {
			t.Fatalf("CPA ExportPacket violated zero-existence-oracle:\nbefore=%s\nafter =%s", string(beforeBytes), string(afterBytes))
		}
		if afterRes.PacketDigest != res.PacketDigest {
			t.Fatalf("CPA PacketDigest changed after adding excluded med_poa: %s vs %s", afterRes.PacketDigest, res.PacketDigest)
		}
	})

	t.Run("Worked Case 2A/2B Spouse known $0.00 vs unvalued real estate", func(t *testing.T) {
		h := cpaNewHousehold(t)
		if _, err := h.SetOpeningCash(ctx, "2026-06-01", cpaUSD(t, "12500.00"), ""); err != nil {
			t.Fatalf("SetOpeningCash: %v", err)
		}
		if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
			Account: planning.InvestmentAccount{
				ID:          "acct-brokerage",
				Name:        "Joint Brokerage",
				Owners:      []string{"Alice"},
				Kind:        "brokerage",
				Institution: "Vanguard",
				AsOf:        "2026-06-15",
				Balance:     planning.KnownBalance(cpaUSD(t, "100000.00")),
				Holdings:    []planning.InvestmentHolding{{Name: "VTI", Symbol: "VTI", AssetClass: "us_equity", Value: cpaUSD(t, "100000.00")}},
			},
		}); err != nil {
			t.Fatalf("SaveInvestmentAccount: %v", err)
		}
		apr := 0.06
		term := 360
		pi := cpaUSD(t, "1500.00")
		if _, err := h.SaveLenderLoan(ctx, planning.LenderLoan{
			ID:                 "home-mortgage",
			Date:               "2020-05-01",
			Principal:          cpaUSD(t, "200000.00"),
			DefaultAPR:         &apr,
			OriginalTermMonths: &term,
			MonthlyPI:          &pi,
		}); err != nil {
			t.Fatalf("SaveLenderLoan: %v", err)
		}
		if _, err := h.SaveRealEstateProperty(ctx, planning.SaveRealEstatePropertyRequest{
			Property: planning.RealEstateProperty{
				ID:                        "home",
				Name:                      "Primary Residence",
				Kind:                      "primary_residence",
				Owner:                     "Alice",
				PurchaseDate:              "2020-05-01",
				PrimaryResidenceStartDate: "2020-05-01",
				PrimaryResidenceEndDate:   "2030-05-01",
				PurchasePrice:             cpaUSD(t, "400000.00"),
				LenderLoanID:              "home-mortgage",
			},
		}); err != nil {
			t.Fatalf("SaveRealEstateProperty: %v", err)
		}
		zeroVal := planning.USDFromCents(0)
		if _, err := h.SaveOtherAsset(ctx, planning.SaveOtherAssetRequest{
			Payload: planning.OtherAsset{
				ID:           "vehicle",
				Kind:         planning.OtherAssetVehicle,
				Name:         "Family Sedan",
				ValuationUSD: &zeroVal,
				ValuedAsOf:   "2026-06-15",
			},
			EffectiveAt: "2026-06-15",
		}); err != nil {
			t.Fatalf("SaveOtherAsset: %v", err)
		}

		// Case 2A: unvalued home -> incomplete, missing property:home, vehicle known $0.00.
		res2A, err := h.ExportPacket(ctx, planning.ExportPacketRequest{
			Kind: planning.PacketKindSpouse,
			AsOf: "2026-06-15",
		})
		if err != nil {
			t.Fatalf("ExportPacket(spouse 2A): %v", err)
		}
		if res2A.Completeness.Complete {
			t.Fatalf("Case 2A expected Complete=false, got true")
		}
		if !slices.Contains(res2A.Completeness.MissingInputs, "property:home") {
			t.Fatalf("Case 2A MissingInputs = %v, want property:home", res2A.Completeness.MissingInputs)
		}
		if _, ok := res2A.Spouse.BalanceSheet.NetWorth.Value(); ok {
			t.Fatalf("Case 2A NetWorth should be Unknown when home is unvalued")
		}
		vehVal, vehKnown := res2A.Spouse.BalanceSheet.OtherAssets.Total.Value()
		if !vehKnown || vehVal != planning.USDFromCents(0) {
			t.Fatalf("Case 2A OtherAssets.Total = (%v, %v), want known $0.00", vehVal, vehKnown)
		}

		// Case 2B: supply market value $450,000.00 -> Complete=true, NetWorth = $362,500.00.
		res2B, err := h.ExportPacket(ctx, planning.ExportPacketRequest{
			Kind:                   planning.PacketKindSpouse,
			AsOf:                   "2026-06-15",
			RealEstateMarketValues: map[string]planning.USD{"home": cpaUSD(t, "450000.00")},
		})
		if err != nil {
			t.Fatalf("ExportPacket(spouse 2B): %v", err)
		}
		if !res2B.Completeness.Complete {
			t.Fatalf("Case 2B expected Complete=true, missing=%v", res2B.Completeness.MissingInputs)
		}
		nw, ok := res2B.Spouse.BalanceSheet.NetWorth.Value()
		if !ok || nw.String() != "362500.00" {
			t.Fatalf("Case 2B NetWorth = (%s, %v), want 362500.00", nw.String(), ok)
		}
	})
}

func TestExportPacketErrorsAndCancellation(t *testing.T) {
	var nilH *planning.Household
	if _, err := nilH.ExportPacket(context.Background(), planning.ExportPacketRequest{
		Kind: planning.PacketKindSpouse,
		AsOf: "2026-06-15",
	}); !errors.Is(err, planning.ErrInvalidInput) {
		t.Fatalf("nil Household ExportPacket err = %v, want ErrInvalidInput", err)
	}

	h := cpaNewHousehold(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := h.ExportPacket(ctx, planning.ExportPacketRequest{
		Kind: planning.PacketKindSpouse,
		AsOf: "2026-06-15",
	}); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled ExportPacket err = %v, want context.Canceled", err)
	}
}

type failingPacketReader struct {
	err error
}

func (f failingPacketReader) Get(household.Key) ([]byte, error) {
	return nil, f.err
}

func (f failingPacketReader) Scan(string, household.ScanOptions) ([]household.Record, error) {
	return nil, f.err
}

func TestExportPacketFromReader(t *testing.T) {
	ctx := t.Context()

	t.Run("parity_with_ExportPacket_inside_single_reader_tx", func(t *testing.T) {
		st := memory.New()
		h, err := planning.WithStore(st)
		if err != nil {
			t.Fatalf("WithStore: %v", err)
		}
		t.Cleanup(func() { _ = h.Close() })

		if _, err := h.SetOpeningCash(ctx, "2026-05-01", cpaUSD(t, "12500.00"), ""); err != nil {
			t.Fatalf("SetOpeningCash: %v", err)
		}
		if _, err := h.SaveHouseholdEntity(ctx, planning.SaveHouseholdEntityRequest{
			EffectiveAt: "2026-01-01",
			Payload: planning.HouseholdEntity{
				ID:          "alice",
				Kind:        planning.HouseholdEntityPerson,
				DisplayName: "Alice Example",
			},
		}); err != nil {
			t.Fatalf("SaveHouseholdEntity: %v", err)
		}
		if _, err := h.SaveDocumentRef(ctx, planning.SaveDocumentRefRequest{
			EffectiveAt: "2026-01-15",
			Payload: planning.DocumentRef{
				ID:            "will-alice",
				Kind:          planning.DocumentKindWill,
				Title:         "Alice Will",
				URI:           "file:///vault/private/alice-will.pdf",
				SHA256:        strings.Repeat("a", 64),
				EffectiveDate: "2026-01-15",
				LinkedRefs:    []planning.AssetRef{"entity:alice"},
			},
		}); err != nil {
			t.Fatalf("SaveDocumentRef: %v", err)
		}

		requests := []planning.ExportPacketRequest{
			{Kind: planning.PacketKindSpouse, AsOf: "2026-06-15", Format: planning.PacketFormatJSON},
			{Kind: planning.PacketKindSpouse, AsOf: "2026-06-15", Format: planning.PacketFormatHTML},
			{Kind: planning.PacketKindContinuity, AsOf: "2026-06-15", Format: planning.PacketFormatJSON},
			{Kind: planning.PacketKindContinuity, AsOf: "2026-06-15", Format: planning.PacketFormatHTML},
			{Kind: planning.PacketKindOwnership, AsOf: "2026-06-15", Format: planning.PacketFormatSVG},
			{Kind: planning.PacketKindCPA, AsOf: "2026-06-15", TaxYear: 2026, Format: planning.PacketFormatJSON},
			{Kind: planning.PacketKindEstate, AsOf: "2026-06-15", Format: planning.PacketFormatSVG},
		}

		wantByIdx := make([]planning.ExportPacketResult, len(requests))
		for i, req := range requests {
			res, err := h.ExportPacket(ctx, req)
			if err != nil {
				t.Fatalf("ExportPacket(%s/%s): %v", req.Kind, req.Format, err)
			}
			wantByIdx[i] = res
		}

		err = st.View(ctx, func(r household.Reader) error {
			for i, req := range requests {
				got, err := planning.ExportPacketFromReader(ctx, r, req)
				if err != nil {
					t.Fatalf("ExportPacketFromReader(%s/%s): %v", req.Kind, req.Format, err)
				}
				if got.PacketDigest != wantByIdx[i].PacketDigest {
					t.Fatalf("(%s/%s) PacketDigest = %q, want %q", req.Kind, req.Format, got.PacketDigest, wantByIdx[i].PacketDigest)
				}
				gotJSON, err := json.Marshal(got)
				if err != nil {
					t.Fatalf("marshal got: %v", err)
				}
				wantJSON, err := json.Marshal(wantByIdx[i])
				if err != nil {
					t.Fatalf("marshal want: %v", err)
				}
				if string(gotJSON) != string(wantJSON) {
					t.Fatalf("(%s/%s) ExportPacketFromReader differs from ExportPacket", req.Kind, req.Format)
				}
			}
			return nil
		})
		if err != nil {
			t.Fatalf("st.View: %v", err)
		}
	})

	t.Run("canonicalization_validation_and_scope_error_sanitization", func(t *testing.T) {
		if _, err := planning.ExportPacketFromReader(ctx, nil, planning.ExportPacketRequest{
			Kind: planning.PacketKindSpouse,
			AsOf: "2026-06-15",
		}); !errors.Is(err, planning.ErrInvalidInput) {
			t.Fatalf("nil reader err = %v, want ErrInvalidInput", err)
		}

		st := memory.New()
		t.Cleanup(func() { _ = st.Close() })
		_ = st.View(ctx, func(r household.Reader) error {
			if _, err := planning.ExportPacketFromReader(ctx, r, planning.ExportPacketRequest{
				Kind:    planning.PacketKindSpouse,
				AsOf:    "2026-06-15",
				TaxYear: 2026,
			}); !errors.Is(err, planning.ErrInvalidInput) {
				t.Fatalf("invalid req err = %v, want ErrInvalidInput", err)
			} else if ptr, ok := planning.InputPointer(err); !ok || ptr != "/taxYear" {
				t.Fatalf("invalid req pointer = (%q, %v), want /taxYear", ptr, ok)
			}

			canceledCtx, cancel := context.WithCancel(ctx)
			cancel()
			if _, err := planning.ExportPacketFromReader(canceledCtx, r, planning.ExportPacketRequest{
				Kind: planning.PacketKindContinuity,
				AsOf: "2026-06-15",
			}); !errors.Is(err, context.Canceled) {
				t.Fatalf("canceled ctx err = %v, want context.Canceled", err)
			}
			return nil
		})

		secretCanary := "file:///Users/alice/secret/CANARY_URI.pdf balance=$987654.32"
		failReader := failingPacketReader{err: errors.New("corrupt record: " + secretCanary)}

		for _, req := range []planning.ExportPacketRequest{
			{Kind: planning.PacketKindContinuity, AsOf: "2026-06-15"},
			{Kind: planning.PacketKindSpouse, AsOf: "2026-06-15"},
		} {
			_, err := planning.ExportPacketFromReader(ctx, failReader, req)
			if err == nil {
				t.Fatalf("expected error for failing reader (%s)", req.Kind)
			}
			if strings.Contains(err.Error(), "CANARY_URI") || strings.Contains(err.Error(), "987654") {
				t.Fatalf("scoped ExportPacketFromReader(%s) leaked secret canary: %v", req.Kind, err)
			}
		}

		_, fullErr := planning.ExportPacketFromReader(ctx, failReader, planning.ExportPacketRequest{
			Kind:      planning.PacketKindContinuity,
			AsOf:      "2026-06-15",
			ViewScope: planning.ViewScopeFull,
		})
		if fullErr == nil || !strings.Contains(fullErr.Error(), "CANARY_URI") {
			t.Fatalf("ViewScopeFull error = %v, want detailed error preserved", fullErr)
		}
	})
}
