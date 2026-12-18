package planning_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/storage"
	"github.com/KameronKales/planfi-cli/planning"
)

func testMandatePayload(
	cashFloorCents int64,
	alertMatCents int64,
	maxSingleStockBps int,
	minUmbrellaRatioBps int,
) planning.HouseholdMandate {
	targetCents := cashFloorCents + 10_000_00
	return planning.HouseholdMandate{
		CashReserveFloor:    planning.USDFromCents(cashFloorCents),
		CashReserveTarget:   planning.USDFromCents(targetCents),
		MonthlyInvestTarget: planning.USDFromCents(2_000_00),
		AllocationTargets: []planning.MandateAllocationTarget{
			{AssetClass: "us_equity", TargetBps: 7000, BandBps: 500},
			{AssetClass: "bonds", TargetBps: 3000, BandBps: 500},
		},
		MaxSingleStockBps:           maxSingleStockBps,
		MinUmbrellaCoverageRatioBps: minUmbrellaRatioBps,
		TaxPriorityOrder: []string{
			planning.TaxPriorityEmergencyCash,
			planning.TaxPriority401kMatch,
			planning.TaxPriorityTaxableBrokerage,
		},
		AlertMaterialityUSD: planning.USDFromCents(alertMatCents),
		FamilyPriorities:    []string{"Maintain liquid emergency floor"},
	}
}

func seedRiskBriefBrokerageAndPolicy(t *testing.T, h *planning.Household, ctx context.Context, withUmbrella bool, withUnvaluedProperty bool) {
	t.Helper()

	if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
		Account: planning.InvestmentAccount{
			ID:          "taxable-main",
			Name:        "Taxable Main",
			Kind:        "brokerage",
			Owners:      []string{"Alex"},
			Institution: "Example",
			AsOf:        "2026-01-01",
			Balance:     planning.KnownBalance(planning.USDFromCents(100_000_00)),
			Holdings: []planning.InvestmentHolding{
				{Name: "Acme Corp", Symbol: "ACME", AssetClass: "us_equity", Value: planning.USDFromCents(9_000_00)},
				{Name: "Total Market", Symbol: "VTI", AssetClass: "us_equity", Value: planning.USDFromCents(91_000_00)},
			},
		},
	}); err != nil {
		t.Fatalf("SaveInvestmentAccount: %v", err)
	}

	if _, err := h.SaveHouseholdEntity(ctx, planning.SaveHouseholdEntityRequest{
		EffectiveAt: "2026-01-01",
		Payload: planning.HouseholdEntity{
			ID:          "alex",
			Kind:        planning.HouseholdEntityPerson,
			DisplayName: "Alex Example",
		},
	}); err != nil {
		t.Fatalf("SaveHouseholdEntity: %v", err)
	}

	if withUmbrella {
		if _, err := h.SaveInsurancePolicy(ctx, planning.SaveInsurancePolicyRequest{
			EffectiveAt: "2026-01-01",
			Payload: planning.InsurancePolicy{
				ID:                "umb-1",
				Kind:              planning.InsurancePolicyUmbrella,
				Carrier:           "Example Excess Mutual",
				PolicyNumber:      "UMB-001",
				EmployerSponsored: false,
				InsuredEntityID:   "alex",
				OwnerEntityID:     "alex",
				CoverageAmount:    planning.USDFromCents(100_000_000), // $1,000,000.00
				Deductible:        planning.USDFromCents(0),
				AnnualPremium:     planning.USDFromCents(450_00),
				RenewalDate:       "2026-01-01",
			},
		}); err != nil {
			t.Fatalf("SaveInsurancePolicy: %v", err)
		}
	}

	if withUnvaluedProperty {
		if _, err := h.SaveRealEstateProperty(ctx, planning.SaveRealEstatePropertyRequest{
			Property: planning.RealEstateProperty{
				ID:                        "home-primary",
				Name:                      "Primary Home",
				Kind:                      "primary_residence",
				Owner:                     "Alex",
				PurchaseDate:              "2025-01-01",
				PurchasePrice:             planning.USDFromCents(500_000_00),
				PrimaryResidenceStartDate: "2025-01-01",
				PrimaryResidenceEndDate:   "2055-01-01",
			},
		}); err != nil {
			t.Fatalf("SaveRealEstateProperty: %v", err)
		}
	}
}

func seedFutureMandateSchemaVersion(t *testing.T, st household.Store, effectiveAt string) {
	t.Helper()
	ctx := context.Background()
	futureEnv := `{"schemaVersion":2,"revision":"1","status":"active","effectiveAt":"` + effectiveAt + `","recordedAt":"2026-01-01T00:00:00Z","payload":{}}`
	recBytes, err := json.Marshal(storage.RevisionRecord{Revision: 1, Envelope: futureEnv})
	if err != nil {
		t.Fatalf("marshal future revision record: %v", err)
	}
	if err := st.Update(ctx, func(tx household.Writer) error {
		if err := tx.Put(storage.K("householdmandate", planning.HouseholdMandateDefaultID), recBytes); err != nil {
			return err
		}
		return tx.Put(household.Key{
			Collection: "v1/householdmandaterev",
			Parts:      []string{planning.HouseholdMandateDefaultID, storage.FormatRevisionKey(1)},
		}, recBytes)
	}); err != nil {
		t.Fatalf("seed future mandate: %v", err)
	}
}

func TestMandateRiskHydrationThreeModesAndBiTemporal(t *testing.T) {
	ctx := context.Background()

	t.Run("three modes and bi-temporal asOf replay", func(t *testing.T) {
		h, _ := openMandateHydrationHousehold(t, "memory")
		seedRiskBriefBrokerageAndPolicy(t, h, ctx, true, false)

		nw1200k := planning.USDFromCents(120_000_000) // $1,200,000.00
		nw1000k := planning.USDFromCents(100_000_000) // $1,000,000.00

		// Mode 1: No mandate -> byte-identical JSON to explicit C4 defaults (1000 bps / 10000 bps), mandateApplied omitted.
		noMandateOmitted, err := h.AssessHouseholdRisk(ctx, planning.AssessHouseholdRiskRequest{
			AsOf:                "2026-03-15",
			NetWorthOverrideUSD: &nw1200k,
		})
		if err != nil {
			t.Fatalf("AssessHouseholdRisk no mandate: %v", err)
		}
		defStock := planning.DefaultSingleStockThresholdBps
		defUmb := planning.DefaultUmbrellaCoverageRatioBps
		noMandateExplicit, err := h.AssessHouseholdRisk(ctx, planning.AssessHouseholdRiskRequest{
			AsOf:                        "2026-03-15",
			NetWorthOverrideUSD:         &nw1200k,
			SingleStockThresholdBps:     &defStock,
			MinUmbrellaCoverageRatioBps: &defUmb,
		})
		if err != nil {
			t.Fatalf("AssessHouseholdRisk explicit C4 defaults: %v", err)
		}
		omittedJSON, err := json.Marshal(noMandateOmitted)
		if err != nil {
			t.Fatal(err)
		}
		explicitJSON, err := json.Marshal(noMandateExplicit)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(omittedJSON, explicitJSON) {
			t.Fatalf("Mode 1 no-mandate JSON mismatch vs explicit C4 defaults:\n got: %s\nwant: %s", omittedJSON, explicitJSON)
		}
		if bytes.Contains(omittedJSON, []byte(`"mandateApplied"`)) {
			t.Fatalf("expected mandateApplied omitted when no mandate exists: %s", omittedJSON)
		}
		if noMandateOmitted.Concentration.SingleStockThresholdBps != 1000 {
			t.Fatalf("singleStockThresholdBps = %d, want 1000", noMandateOmitted.Concentration.SingleStockThresholdBps)
		}
		for _, p := range noMandateOmitted.Concentration.Positions {
			if p.Symbol == "ACME" && p.BreachesSingleStockThreshold {
				t.Fatalf("expected 9%% ACME not to breach 1000 bps baseline: %+v", p)
			}
		}
		if rec, ok := noMandateOmitted.Umbrella.RecommendedCoverageUSD.Value(); !ok || rec.Cents() != 200_000_000 {
			t.Fatalf("Mode 1 umbrella recommended = %+v, want $2,000,000.00", noMandateOmitted.Umbrella.RecommendedCoverageUSD)
		}

		// Seed bi-temporal mandate revisions:
		// Rev 1 effective 2026-01-01: maxSingleStockBps=800, minUmbrellaCoverageRatioBps=15000 (1.50x)
		// Rev 2 effective 2026-06-01: maxSingleStockBps=500, minUmbrellaCoverageRatioBps=20000 (2.00x)
		// Rev 3 effective 2026-09-01: tombstoned
		rev1, err := h.SaveHouseholdMandate(ctx, planning.SaveHouseholdMandateRequest{
			EffectiveAt: "2026-01-01",
			Payload:     testMandatePayload(20_000_00, 500_00, 800, 15000),
		})
		if err != nil {
			t.Fatalf("SaveHouseholdMandate rev 1: %v", err)
		}
		rev2, err := h.SaveHouseholdMandate(ctx, planning.SaveHouseholdMandateRequest{
			EffectiveAt:      "2026-06-01",
			ExpectedRevision: rev1.Revision,
			Payload:          testMandatePayload(30_000_00, 1_000_00, 500, 20000),
		})
		if err != nil {
			t.Fatalf("SaveHouseholdMandate rev 2: %v", err)
		}
		if _, err := h.ArchiveHouseholdMandate(ctx, planning.ArchiveHouseholdMandateRequest{
			EffectiveAt:      "2026-09-01",
			ExpectedRevision: rev2.Revision,
		}); err != nil {
			t.Fatalf("ArchiveHouseholdMandate rev 3: %v", err)
		}

		// Bi-temporal before Rev 1 (2025-12-31): no active mandate -> baseline defaults, mandateApplied omitted.
		preMandate, err := h.AssessHouseholdRisk(ctx, planning.AssessHouseholdRiskRequest{
			AsOf:                "2025-12-31",
			NetWorthOverrideUSD: &nw1000k,
		})
		if err != nil {
			t.Fatalf("AssessHouseholdRisk pre-mandate: %v", err)
		}
		if preMandate.MandateApplied != nil {
			t.Fatalf("expected nil MandateApplied before Rev 1 effectiveAt, got %+v", preMandate.MandateApplied)
		}
		if preMandate.Concentration.SingleStockThresholdBps != 1000 {
			t.Fatalf("pre-mandate singleStockThresholdBps = %d, want 1000", preMandate.Concentration.SingleStockThresholdBps)
		}

		// Mode 2a: Bi-temporal asOf 2026-03-15 -> resolves Rev 1 (800 bps, 15000 bps = 1.50x).
		// On $1,000,000 net worth with $1,000,000 umbrella:
		// scaleByBps($1,000,000, 15000) = $1,500,000 -> ceilToStep($1M) = $2,000,000 -> recommendedGap = $1,000,000, rawGap = $0.00.
		atRev1, err := h.AssessHouseholdRisk(ctx, planning.AssessHouseholdRiskRequest{
			AsOf:                "2026-03-15",
			NetWorthOverrideUSD: &nw1000k,
		})
		if err != nil {
			t.Fatalf("AssessHouseholdRisk rev 1: %v", err)
		}
		if atRev1.MandateApplied == nil || atRev1.MandateApplied.Revision != "1" || atRev1.MandateApplied.EffectiveAt != "2026-01-01" ||
			!slices.Equal(atRev1.MandateApplied.HydratedFields, []string{"minUmbrellaCoverageRatioBps", "singleStockThresholdBps"}) {
			t.Fatalf("unexpected rev 1 MandateApplied: %+v", atRev1.MandateApplied)
		}
		if atRev1.Concentration.SingleStockThresholdBps != 800 {
			t.Fatalf("rev 1 singleStockThresholdBps = %d, want 800", atRev1.Concentration.SingleStockThresholdBps)
		}
		var acmeBreachRev1 bool
		for _, p := range atRev1.Concentration.Positions {
			if p.Symbol == "ACME" {
				acmeBreachRev1 = p.BreachesSingleStockThreshold
			}
		}
		if !acmeBreachRev1 {
			t.Fatalf("expected 9%% ACME to breach hydrated 800 bps threshold")
		}
		if rec, ok := atRev1.Umbrella.RecommendedCoverageUSD.Value(); !ok || rec.Cents() != 200_000_000 {
			t.Fatalf("rev 1 recommended coverage = %+v, want $2,000,000.00", atRev1.Umbrella.RecommendedCoverageUSD)
		}
		if gap, ok := atRev1.Umbrella.RecommendedGapUSD.Value(); !ok || gap.Cents() != 100_000_000 {
			t.Fatalf("rev 1 recommended gap = %+v, want $1,000,000.00", atRev1.Umbrella.RecommendedGapUSD)
		}
		if rawGap, ok := atRev1.Umbrella.RawNetWorthGapUSD.Value(); !ok || rawGap.Cents() != 0 {
			t.Fatalf("rev 1 raw net worth gap = %+v, want $0.00", atRev1.Umbrella.RawNetWorthGapUSD)
		}

		// Mode 2b: Bi-temporal asOf 2026-06-15 -> resolves Rev 2 (500 bps, 20000 bps = 2.00x).
		// On $1,200,000 net worth: scaleByBps($1.2M, 20000) = $2.4M -> ceilToStep($1M) = $3,000,000 -> recommendedGap = $2,000,000.
		atRev2, err := h.AssessHouseholdRisk(ctx, planning.AssessHouseholdRiskRequest{
			AsOf:                "2026-06-15",
			NetWorthOverrideUSD: &nw1200k,
		})
		if err != nil {
			t.Fatalf("AssessHouseholdRisk rev 2: %v", err)
		}
		if atRev2.MandateApplied == nil || atRev2.MandateApplied.Revision != "2" || atRev2.MandateApplied.EffectiveAt != "2026-06-01" ||
			!slices.Equal(atRev2.MandateApplied.HydratedFields, []string{"minUmbrellaCoverageRatioBps", "singleStockThresholdBps"}) {
			t.Fatalf("unexpected rev 2 MandateApplied: %+v", atRev2.MandateApplied)
		}
		if atRev2.Concentration.SingleStockThresholdBps != 500 {
			t.Fatalf("rev 2 singleStockThresholdBps = %d, want 500", atRev2.Concentration.SingleStockThresholdBps)
		}
		if rec, ok := atRev2.Umbrella.RecommendedCoverageUSD.Value(); !ok || rec.Cents() != 300_000_000 {
			t.Fatalf("rev 2 recommended coverage = %+v, want $3,000,000.00", atRev2.Umbrella.RecommendedCoverageUSD)
		}
		if gap, ok := atRev2.Umbrella.RecommendedGapUSD.Value(); !ok || gap.Cents() != 200_000_000 {
			t.Fatalf("rev 2 recommended gap = %+v, want $2,000,000.00", atRev2.Umbrella.RecommendedGapUSD)
		}

		// Bi-temporal after Rev 3 tombstone (2026-09-15): tombstoned -> baseline defaults, mandateApplied omitted.
		postArchive, err := h.AssessHouseholdRisk(ctx, planning.AssessHouseholdRiskRequest{
			AsOf:                "2026-09-15",
			NetWorthOverrideUSD: &nw1000k,
		})
		if err != nil {
			t.Fatalf("AssessHouseholdRisk post-archive: %v", err)
		}
		if postArchive.MandateApplied != nil {
			t.Fatalf("expected nil MandateApplied after archive effectiveAt, got %+v", postArchive.MandateApplied)
		}
		if postArchive.Concentration.SingleStockThresholdBps != 1000 {
			t.Fatalf("post-archive singleStockThresholdBps = %d, want 1000", postArchive.Concentration.SingleStockThresholdBps)
		}
		if rec, ok := postArchive.Umbrella.RecommendedCoverageUSD.Value(); !ok || rec.Cents() != 100_000_000 {
			t.Fatalf("post-archive umbrella recommended = %+v, want $1,000,000.00", postArchive.Umbrella.RecommendedCoverageUSD)
		}

		// Mode 3a: Partial override — explicit singleStockThresholdBps=2000, omitted minUmbrellaCoverageRatioBps.
		customStock := 2000
		partialStock, err := h.AssessHouseholdRisk(ctx, planning.AssessHouseholdRiskRequest{
			AsOf:                    "2026-06-15",
			NetWorthOverrideUSD:     &nw1200k,
			SingleStockThresholdBps: &customStock,
		})
		if err != nil {
			t.Fatalf("AssessHouseholdRisk partial stock override: %v", err)
		}
		if partialStock.MandateApplied == nil || !slices.Equal(partialStock.MandateApplied.HydratedFields, []string{"minUmbrellaCoverageRatioBps"}) {
			t.Fatalf("unexpected partial stock MandateApplied: %+v", partialStock.MandateApplied)
		}
		if partialStock.Concentration.SingleStockThresholdBps != 2000 {
			t.Fatalf("singleStockThresholdBps = %d, want 2000", partialStock.Concentration.SingleStockThresholdBps)
		}
		if rec, ok := partialStock.Umbrella.RecommendedCoverageUSD.Value(); !ok || rec.Cents() != 300_000_000 {
			t.Fatalf("partial stock umbrella recommended = %+v, want $3,000,000.00", partialStock.Umbrella.RecommendedCoverageUSD)
		}

		// Mode 3b: Partial override — explicit minUmbrellaCoverageRatioBps=5000 (0.50x) with custom $500k min / $250k step, omitted singleStockThresholdBps.
		// scaleByBps($1.2M, 5000) = $600k -> ceilToStep($250k) = $750k -> max($500k, $750k) = $750k -> gap = $0 vs $1M policy.
		halfRatio := 5000
		minCov500k := planning.USDFromCents(50_000_000)
		step250k := planning.USDFromCents(25_000_000)
		partialUmb, err := h.AssessHouseholdRisk(ctx, planning.AssessHouseholdRiskRequest{
			AsOf:                        "2026-06-15",
			NetWorthOverrideUSD:         &nw1200k,
			UmbrellaMinCoverageUSD:      &minCov500k,
			UmbrellaStepUSD:             &step250k,
			MinUmbrellaCoverageRatioBps: &halfRatio,
		})
		if err != nil {
			t.Fatalf("AssessHouseholdRisk partial umbrella override: %v", err)
		}
		if partialUmb.MandateApplied == nil || !slices.Equal(partialUmb.MandateApplied.HydratedFields, []string{"singleStockThresholdBps"}) {
			t.Fatalf("unexpected partial umbrella MandateApplied: %+v", partialUmb.MandateApplied)
		}
		if partialUmb.Concentration.SingleStockThresholdBps != 500 {
			t.Fatalf("hydrated singleStockThresholdBps = %d, want 500", partialUmb.Concentration.SingleStockThresholdBps)
		}
		if rec, ok := partialUmb.Umbrella.RecommendedCoverageUSD.Value(); !ok || rec.Cents() != 75_000_000 {
			t.Fatalf("partial umbrella recommended = %+v, want $750,000.00", partialUmb.Umbrella.RecommendedCoverageUSD)
		}
		if gap, ok := partialUmb.Umbrella.RecommendedGapUSD.Value(); !ok || gap.Cents() != 0 {
			t.Fatalf("partial umbrella gap = %+v, want $0.00", partialUmb.Umbrella.RecommendedGapUSD)
		}

		// Mode 3c: Full explicit override including minUmbrellaCoverageRatioBps=0 -> not_applicable, zero umbrella diagnostics, mandateApplied omitted.
		zeroRatio := 0
		fullOverride, err := h.AssessHouseholdRisk(ctx, planning.AssessHouseholdRiskRequest{
			AsOf:                        "2026-06-15",
			NetWorthOverrideUSD:         &nw1200k,
			SingleStockThresholdBps:     &customStock,
			MinUmbrellaCoverageRatioBps: &zeroRatio,
		})
		if err != nil {
			t.Fatalf("AssessHouseholdRisk full override: %v", err)
		}
		fullJSON, err := json.Marshal(fullOverride)
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(fullJSON, []byte(`"mandateApplied"`)) {
			t.Fatalf("expected mandateApplied omitted on full explicit override: %s", fullJSON)
		}
		if fullOverride.Umbrella.Status != planning.RiskStatusNotApplicable {
			t.Fatalf("umbrella status = %q, want not_applicable", fullOverride.Umbrella.Status)
		}
		if rec, ok := fullOverride.Umbrella.RecommendedCoverageUSD.Value(); !ok || rec.Cents() != 0 {
			t.Fatalf("umbrella recommended = %+v, want $0.00", fullOverride.Umbrella.RecommendedCoverageUSD)
		}
		if gap, ok := fullOverride.Umbrella.RecommendedGapUSD.Value(); !ok || gap.Cents() != 0 {
			t.Fatalf("umbrella recommendedGap = %+v, want $0.00", fullOverride.Umbrella.RecommendedGapUSD)
		}
		if len(fullOverride.Umbrella.Diagnostics) != 0 {
			t.Fatalf("expected zero umbrella diagnostics when ratioBps=0, got %+v", fullOverride.Umbrella.Diagnostics)
		}
	})

	t.Run("ratio zero hydrated from mandate disables umbrella even with unvalued property", func(t *testing.T) {
		h, _ := openMandateHydrationHousehold(t, "memory")
		seedRiskBriefBrokerageAndPolicy(t, h, ctx, false, true)

		if _, err := h.SaveHouseholdMandate(ctx, planning.SaveHouseholdMandateRequest{
			EffectiveAt: "2026-01-01",
			Payload:     testMandatePayload(20_000_00, 500_00, 1000, 0),
		}); err != nil {
			t.Fatalf("SaveHouseholdMandate: %v", err)
		}

		res, err := h.AssessHouseholdRisk(ctx, planning.AssessHouseholdRiskRequest{
			AsOf: "2026-06-15",
		})
		if err != nil {
			t.Fatalf("AssessHouseholdRisk: %v", err)
		}
		if res.Umbrella.Status != planning.RiskStatusNotApplicable {
			t.Fatalf("umbrella status = %q, want not_applicable", res.Umbrella.Status)
		}
		if len(res.Umbrella.Diagnostics) != 0 || len(res.Umbrella.UnvaluedPropertyIDs) != 0 {
			t.Fatalf("expected clean disabled umbrella diagnostic, got diags=%+v unvalued=%+v", res.Umbrella.Diagnostics, res.Umbrella.UnvaluedPropertyIDs)
		}
		if res.MandateApplied == nil || !slices.Equal(res.MandateApplied.HydratedFields, []string{"minUmbrellaCoverageRatioBps", "singleStockThresholdBps"}) {
			t.Fatalf("unexpected MandateApplied: %+v", res.MandateApplied)
		}
	})

	t.Run("validation bounds and future schema fail-closed", func(t *testing.T) {
		h, st := openMandateHydrationHousehold(t, "memory")

		for _, badVal := range []int{-1, 100001} {
			v := badVal
			_, err := h.AssessHouseholdRisk(ctx, planning.AssessHouseholdRiskRequest{
				AsOf:                        "2026-06-15",
				MinUmbrellaCoverageRatioBps: &v,
			})
			if !errors.Is(err, planning.ErrInvalidInput) {
				t.Fatalf("minUmbrellaCoverageRatioBps=%d: expected ErrInvalidInput, got %v", badVal, err)
			}
			if ptr, _ := contractjson.Pointer(err); ptr != "/minUmbrellaCoverageRatioBps" {
				t.Fatalf("minUmbrellaCoverageRatioBps=%d: pointer = %q, want /minUmbrellaCoverageRatioBps", badVal, ptr)
			}
		}

		var decoded planning.AssessHouseholdRiskRequest
		if err := json.Unmarshal([]byte(`{"asOf":"2026-06-15","minUmbrellaCoverageRatioBps":null}`), &decoded); err == nil {
			t.Fatal("expected strict JSON rejection of null minUmbrellaCoverageRatioBps")
		}

		seedFutureMandateSchemaVersion(t, st, "2026-01-01")
		_, err := h.AssessHouseholdRisk(ctx, planning.AssessHouseholdRiskRequest{AsOf: "2026-06-15"})
		if !errors.Is(err, planning.ErrUnsupportedSchemaVersion) {
			t.Fatalf("expected ErrUnsupportedSchemaVersion when hydrating future mandate, got %v", err)
		}

		// Full explicit override bypasses mandate read with zero leakage.
		sBps := 1000
		uBps := 10000
		nw := planning.USDFromCents(100_000_000)
		res, err := h.AssessHouseholdRisk(ctx, planning.AssessHouseholdRiskRequest{
			AsOf:                        "2026-06-15",
			NetWorthOverrideUSD:         &nw,
			SingleStockThresholdBps:     &sBps,
			MinUmbrellaCoverageRatioBps: &uBps,
		})
		if err != nil {
			t.Fatalf("full explicit override must not fail on future mandate schema: %v", err)
		}
		if res.MandateApplied != nil {
			t.Fatalf("expected nil MandateApplied on full explicit override, got %+v", res.MandateApplied)
		}
	})
}

func TestMandateBriefHydrationThreeModesAndBiTemporal(t *testing.T) {
	ctx := context.Background()

	seedBriefHousehold := func(t *testing.T, withActivePolicy bool) (*planning.Household, household.Store) {
		t.Helper()
		h, st := openMandateHydrationHousehold(t, "memory")

		// Opening cash $10,000.00 on 2026-06-01.
		if _, err := h.SetOpeningCash(ctx, "2026-06-01", planning.USDFromCents(10_000_00), ""); err != nil {
			t.Fatalf("SetOpeningCash: %v", err)
		}
		// Scheduled bills in June 2026:
		// 1. bill-small-past-due: $499.99 due 2026-06-05 (unmatched -> missing_past_due, metric = $499.99 -> below $500 materiality)
		// 2. bill-exact-past-due: $500.00 due 2026-06-06 (unmatched -> missing_past_due, metric = $500.00 -> AT $500 materiality, NOT below)
		// 3. bill-neg-var: $600.00 due 2026-06-08, matched to $400.00 bank posting -> amount_changed variance = -$200.00 -> abs(-$200) < $500 -> below materiality
		// 4. bill-neg-exact: $700.00 due 2026-06-09, matched to $200.00 bank posting -> amount_changed variance = -$500.00 -> abs(-$500) == $500 -> NOT below
		for _, entry := range []planning.Entry{
			{ID: "bill-small-past-due", Name: "Small Past Due", Kind: planning.Expense, Category: "utilities", Frequency: planning.Monthly, StartDate: "2026-06-05", Amount: planning.USDFromCents(499_99)},
			{ID: "bill-exact-past-due", Name: "Exact Past Due", Kind: planning.Expense, Category: "utilities", Frequency: planning.Monthly, StartDate: "2026-06-06", Amount: planning.USDFromCents(500_00)},
			{ID: "bill-neg-var", Name: "Lower Bill Small", Kind: planning.Expense, Category: "utilities", Frequency: planning.Monthly, StartDate: "2026-06-08", Amount: planning.USDFromCents(600_00)},
			{ID: "bill-neg-exact", Name: "Lower Bill Exact", Kind: planning.Expense, Category: "utilities", Frequency: planning.Monthly, StartDate: "2026-06-09", Amount: planning.USDFromCents(700_00)},
		} {
			if _, err := h.SaveEntry(ctx, entry, ""); err != nil {
				t.Fatalf("SaveEntry %s: %v", entry.ID, err)
			}
		}
		for _, p := range []struct {
			id, date, payee string
			cents           int64
		}{
			{"post-neg-var", "2026-06-08", "Lower Bill Small", -400_00},
			{"post-neg-exact", "2026-06-09", "Lower Bill Exact", -200_00},
		} {
			if _, err := h.SaveManualPosting(ctx, planning.ManualPostingRequest{
				ID:          p.id,
				Destination: "checking",
				Date:        p.date,
				Amount:      planning.USDFromCents(p.cents),
				Payee:       p.payee,
				Category:    "utilities",
			}); err != nil {
				t.Fatalf("SaveManualPosting %s: %v", p.id, err)
			}
		}

		seedRiskBriefBrokerageAndPolicy(t, h, ctx, withActivePolicy, false)
		return h, st
	}

	t.Run("three modes, materiality boundaries, 12 sections, and bi-temporal replay", func(t *testing.T) {
		h, _ := seedBriefHousehold(t, true)
		nw1200k := planning.USDFromCents(120_000_000)

		// Mode 1: No mandate -> 12 canonical sections, mandateApplied and belowMateriality omitted.
		noMandate, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{
			AsOf: "2026-06-15",
			HouseholdRisk: &planning.HouseholdRiskBriefInput{
				NetWorthOverrideUSD: &nw1200k,
			},
		})
		if err != nil {
			t.Fatalf("OpportunityBrief Mode 1: %v", err)
		}
		assertBriefCanonicalSectionsAndNoNulls(t, noMandate)
		noMandateJSON, err := json.Marshal(noMandate)
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(noMandateJSON, []byte(`"mandateApplied"`)) {
			t.Fatalf("expected mandateApplied omitted in Mode 1: %s", noMandateJSON)
		}
		if bytes.Contains(noMandateJSON, []byte(`"belowMateriality"`)) {
			t.Fatalf("expected belowMateriality omitted in Mode 1: %s", noMandateJSON)
		}
		// Cash calendar with $0 floor has no breach (cash starts at $10,000, bills total $2,299.99 -> lowest $7,700.01).
		if sec := findBriefSection(t, noMandate, "cash_calendar"); sec.OpportunityCount != 0 {
			t.Fatalf("Mode 1 cash_calendar OpportunityCount = %d, want 0", sec.OpportunityCount)
		}

		// Save bi-temporal mandates:
		// Cash starts at $10,000.00; scheduled bills ($2,299.99) + unlinked manual postings ($600.00)
		// bring lowest projected cash to $7,100.01 on 2026-06-09.
		// Rev 1 effective 2026-01-01: cashReserveFloor=$7,400.00 (creates $299.99 breach < $500.00 materiality!),
		// alertMaterialityUsd=$500.00, maxSingleStockBps=800, minUmbrellaCoverageRatioBps=15000.
		// Rev 2 effective 2026-07-01: cashReserveFloor=$12,000, alertMaterialityUsd=$1,000.00,
		// maxSingleStockBps=500, minUmbrellaCoverageRatioBps=20000.
		rev1, err := h.SaveHouseholdMandate(ctx, planning.SaveHouseholdMandateRequest{
			EffectiveAt: "2026-01-01",
			Payload:     testMandatePayload(7_400_00, 500_00, 800, 15000),
		})
		if err != nil {
			t.Fatalf("SaveHouseholdMandate rev 1: %v", err)
		}
		if _, err := h.SaveHouseholdMandate(ctx, planning.SaveHouseholdMandateRequest{
			EffectiveAt:      "2026-07-01",
			ExpectedRevision: rev1.Revision,
			Payload:          testMandatePayload(12_000_00, 1_000_00, 500, 20000),
		}); err != nil {
			t.Fatalf("SaveHouseholdMandate rev 2: %v", err)
		}

		// Mode 2a: asOf=2026-06-15 selects Rev 1 bi-temporally (NOT Rev 2 which is effective 2026-07-01!).
		// Call with HouseholdRisk == nil so household_risk activates DB-natively via active umbrella policy.
		hydDBNative, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{
			AsOf: "2026-06-15",
		})
		if err != nil {
			t.Fatalf("OpportunityBrief Mode 2 DB-native: %v", err)
		}
		assertBriefCanonicalSectionsAndNoNulls(t, hydDBNative)
		if hydDBNative.MandateApplied == nil || hydDBNative.MandateApplied.Revision != "1" || hydDBNative.MandateApplied.EffectiveAt != "2026-01-01" ||
			!slices.Equal(hydDBNative.MandateApplied.HydratedFields, []string{
				"alertMaterialityUsd",
				"cashCalendar.reserveFloor",
				"householdRisk.minUmbrellaCoverageRatioBps",
				"householdRisk.singleStockThresholdBps",
			}) {
			t.Fatalf("unexpected DB-native MandateApplied: %+v", hydDBNative.MandateApplied)
		}

		// Verify all expected opportunities are present (NEVER dropped!) and exact materiality boundary flags hold.
		byID := map[string]planning.OpportunityItem{}
		for _, it := range hydDBNative.Opportunities {
			byID[it.ID] = it
		}
		// Cash breach: $8,000.00 - $7,700.01 = $299.99 < $500.00 -> belowMateriality=true!
		cashBreach, ok := byID["cash_calendar:breach:2026-06-09"]
		if !ok {
			t.Fatalf("expected cash_calendar breach on 2026-06-09 in %+v", hydDBNative.Opportunities)
		}
		if v, ok := cashBreach.Metric.Value.Value(); !ok || v.Cents() != 299_99 {
			t.Fatalf("cash breach peak gap = %+v, want $299.99", cashBreach.Metric.Value)
		}
		if !cashBreach.BelowMateriality {
			t.Fatalf("expected $299.99 cash breach to have BelowMateriality=true")
		}

		// Bill materiality boundaries ($500.00 threshold):
		for _, tc := range []struct {
			id        string
			wantBelow bool
		}{
			{"bill_variance:missing:bill-small-past-due:2026-06-05", true},  // $499.99 < $500.00
			{"bill_variance:missing:bill-exact-past-due:2026-06-06", false}, // $500.00 == $500.00
			{"bill_variance:changed:bill-neg-var:2026-06-08", true},         // abs(-$200.00) < $500.00
			{"bill_variance:changed:bill-neg-exact:2026-06-09", false},      // abs(-$500.00) == $500.00
		} {
			it, exists := byID[tc.id]
			if !exists {
				t.Fatalf("expected opportunity %q to be preserved (never dropped), got keys %v", tc.id, byID)
			}
			if it.BelowMateriality != tc.wantBelow {
				t.Fatalf("opportunity %q BelowMateriality = %v, want %v (metric=%+v)", tc.id, it.BelowMateriality, tc.wantBelow, it.Metric)
			}
		}

		// Concentration ACME (9% = 900 bps > hydrated 800 bps) emitted with $9,000.00 >= $500 -> BelowMateriality=false!
		acmeItem, ok := byID["household_risk:equity_concentration:ACME"]
		if !ok {
			t.Fatalf("expected hydrated 800 bps threshold to emit ACME concentration opportunity: %+v", hydDBNative.Opportunities)
		}
		if acmeItem.BelowMateriality {
			t.Fatalf("expected $9,000 ACME concentration to have BelowMateriality=false")
		}

		// Verify parity with AssessHouseholdRisk under the same hydrated Rev 2 mandate asOf=2026-07-15!
		hydAtRev2, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{
			AsOf: "2026-07-15",
			HouseholdRisk: &planning.HouseholdRiskBriefInput{
				NetWorthOverrideUSD: &nw1200k,
			},
		})
		if err != nil {
			t.Fatalf("OpportunityBrief Mode 2 rev 2: %v", err)
		}
		directRiskRev2, err := h.AssessHouseholdRisk(ctx, planning.AssessHouseholdRiskRequest{
			AsOf:                "2026-07-15",
			NetWorthOverrideUSD: &nw1200k,
		})
		if err != nil {
			t.Fatalf("AssessHouseholdRisk rev 2: %v", err)
		}
		if hydAtRev2.MandateApplied == nil || hydAtRev2.MandateApplied.Revision != "2" || hydAtRev2.MandateApplied.EffectiveAt != "2026-07-01" {
			t.Fatalf("expected rev 2 MandateApplied at 2026-07-15, got %+v", hydAtRev2.MandateApplied)
		}
		directGap, _ := directRiskRev2.Umbrella.RecommendedGapUSD.Value()
		var briefUmbGap planning.USD
		var foundUmb bool
		for _, it := range hydAtRev2.Opportunities {
			if it.Kind == "risk_umbrella_liability_gap" {
				briefUmbGap, foundUmb = it.Metric.Value.Value()
			}
		}
		if !foundUmb || briefUmbGap.Cents() != directGap.Cents() || briefUmbGap.Cents() != 200_000_000 {
			t.Fatalf("OpportunityBrief umbrella gap (%v, found=%v) != AssessHouseholdRisk (%v), want $2,000,000.00", briefUmbGap, foundUmb, directGap)
		}

		// Mode 3a: Full explicit override ($0.00 reserveFloor, $0.00 materiality, 2500 bps stock, 0 bps umbrella) ->
		// honors overrides 100%, omits mandateApplied and belowMateriality.
		zeroUSD := planning.USDFromCents(0)
		customStock := 2500
		zeroUmb := 0
		fullOverride, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{
			AsOf:                "2026-06-15",
			AlertMaterialityUSD: &zeroUSD,
			CashCalendar:        &planning.CashCalendarBriefOptions{ReserveFloor: &zeroUSD},
			HouseholdRisk: &planning.HouseholdRiskBriefInput{
				NetWorthOverrideUSD:         &nw1200k,
				ExcludeDiversifiedSymbols:   []string{"VTI"},
				SingleStockThresholdBps:     &customStock,
				MinUmbrellaCoverageRatioBps: &zeroUmb,
			},
		})
		if err != nil {
			t.Fatalf("OpportunityBrief Mode 3 full override: %v", err)
		}
		assertBriefCanonicalSectionsAndNoNulls(t, fullOverride)
		fullJSON, err := json.Marshal(fullOverride)
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(fullJSON, []byte(`"mandateApplied"`)) {
			t.Fatalf("expected mandateApplied omitted on full explicit override: %s", fullJSON)
		}
		if bytes.Contains(fullJSON, []byte(`"belowMateriality"`)) {
			t.Fatalf("expected belowMateriality omitted when explicit alertMaterialityUsd=$0.00: %s", fullJSON)
		}
		if sec := findBriefSection(t, fullOverride, "cash_calendar"); sec.OpportunityCount != 0 {
			t.Fatalf("explicit $0.00 reserveFloor should emit 0 cash breaches, got %d", sec.OpportunityCount)
		}
		for _, it := range fullOverride.Opportunities {
			if it.Kind == "risk_umbrella_liability_gap" || it.Kind == "risk_equity_concentration" {
				t.Fatalf("explicit overrides (ratio=0, stock=2500) should suppress risk items, got %+v", it)
			}
		}

		// Mode 3b: Partial override — explicit cashCalendar.reserveFloor=$0.00 & householdRisk.singleStockThresholdBps=2500,
		// omitted alertMaterialityUsd & householdRisk.minUmbrellaCoverageRatioBps.
		partialOverride, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{
			AsOf:         "2026-06-15",
			CashCalendar: &planning.CashCalendarBriefOptions{ReserveFloor: &zeroUSD},
			HouseholdRisk: &planning.HouseholdRiskBriefInput{
				NetWorthOverrideUSD:     &nw1200k,
				SingleStockThresholdBps: &customStock,
			},
		})
		if err != nil {
			t.Fatalf("OpportunityBrief Mode 3 partial override: %v", err)
		}
		if partialOverride.MandateApplied == nil ||
			!slices.Equal(partialOverride.MandateApplied.HydratedFields, []string{"alertMaterialityUsd", "householdRisk.minUmbrellaCoverageRatioBps"}) {
			t.Fatalf("unexpected partial override MandateApplied: %+v", partialOverride.MandateApplied)
		}
	})

	t.Run("inactive household_risk does not hydrate householdRisk fields", func(t *testing.T) {
		h, _ := seedBriefHousehold(t, false)
		if _, err := h.SaveHouseholdMandate(ctx, planning.SaveHouseholdMandateRequest{
			EffectiveAt: "2026-01-01",
			Payload:     testMandatePayload(8_000_00, 500_00, 800, 15000),
		}); err != nil {
			t.Fatalf("SaveHouseholdMandate: %v", err)
		}

		// household_risk has no active policy and req.HouseholdRisk == nil -> does NOT activate.
		res, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{AsOf: "2026-06-15"})
		if err != nil {
			t.Fatalf("OpportunityBrief inactive risk: %v", err)
		}
		if sec := findBriefSection(t, res, "household_risk"); sec.Status != "insufficient_input" {
			t.Fatalf("expected inactive household_risk insufficient_input, got %+v", sec)
		}
		if res.MandateApplied == nil || !slices.Equal(res.MandateApplied.HydratedFields, []string{"alertMaterialityUsd", "cashCalendar.reserveFloor"}) {
			t.Fatalf("expected only alertMaterialityUsd and cashCalendar.reserveFloor hydrated when household_risk inactive, got %+v", res.MandateApplied)
		}

		// When cashCalendar.reserveFloor and alertMaterialityUsd are explicit AND household_risk is inactive -> mandateApplied omitted!
		zeroUSD := planning.USDFromCents(0)
		explicitRes, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{
			AsOf:                "2026-06-15",
			AlertMaterialityUSD: &zeroUSD,
			CashCalendar:        &planning.CashCalendarBriefOptions{ReserveFloor: &zeroUSD},
		})
		if err != nil {
			t.Fatalf("OpportunityBrief explicit with inactive risk: %v", err)
		}
		if explicitRes.MandateApplied != nil {
			t.Fatalf("expected nil MandateApplied when all active fields explicit and household_risk inactive, got %+v", explicitRes.MandateApplied)
		}
	})

	t.Run("explicit alertMaterialityUsd without mandate, validation errors, and future schema", func(t *testing.T) {
		h, st := seedBriefHousehold(t, false)

		// Explicit alertMaterialityUsd=$500.00 with NO mandate tags below-materiality items while omitting mandateApplied.
		mat500 := planning.USDFromCents(500_00)
		explicitNoMandate, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{
			AsOf:                "2026-06-15",
			AlertMaterialityUSD: &mat500,
		})
		if err != nil {
			t.Fatalf("OpportunityBrief explicit materiality without mandate: %v", err)
		}
		if explicitNoMandate.MandateApplied != nil {
			t.Fatalf("expected nil MandateApplied without mandate, got %+v", explicitNoMandate.MandateApplied)
		}
		var sawBelow bool
		for _, it := range explicitNoMandate.Opportunities {
			if it.ID == "bill_variance:missing:bill-small-past-due:2026-06-05" && it.BelowMateriality {
				sawBelow = true
			}
		}
		if !sawBelow {
			t.Fatalf("expected explicit alertMaterialityUsd to tag $499.99 bill as BelowMateriality=true")
		}

		// Negative alertMaterialityUsd -> ErrInvalidInput at /alertMaterialityUsd.
		neg := planning.USDFromCents(-1)
		if _, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{
			AsOf:                "2026-06-15",
			AlertMaterialityUSD: &neg,
		}); !errors.Is(err, planning.ErrInvalidInput) {
			t.Fatalf("expected ErrInvalidInput for negative alertMaterialityUsd, got %v", err)
		} else if ptr, _ := contractjson.Pointer(err); ptr != "/alertMaterialityUsd" {
			t.Fatalf("pointer = %q, want /alertMaterialityUsd", ptr)
		}

		// Out-of-range householdRisk.minUmbrellaCoverageRatioBps -> ErrInvalidInput at /householdRisk/minUmbrellaCoverageRatioBps.
		badUmb := 100001
		if _, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{
			AsOf: "2026-06-15",
			HouseholdRisk: &planning.HouseholdRiskBriefInput{
				MinUmbrellaCoverageRatioBps: &badUmb,
			},
		}); !errors.Is(err, planning.ErrInvalidInput) {
			t.Fatalf("expected ErrInvalidInput for bad householdRisk.minUmbrellaCoverageRatioBps, got %v", err)
		} else if ptr, _ := contractjson.Pointer(err); ptr != "/householdRisk/minUmbrellaCoverageRatioBps" {
			t.Fatalf("pointer = %q, want /householdRisk/minUmbrellaCoverageRatioBps", ptr)
		}

		// Future mandate schemaVersion > 1 fails closed when hydrating, succeeds with zero leakage on full explicit override.
		seedFutureMandateSchemaVersion(t, st, "2026-01-01")
		if _, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{AsOf: "2026-06-15"}); !errors.Is(err, planning.ErrUnsupportedSchemaVersion) {
			t.Fatalf("expected ErrUnsupportedSchemaVersion when hydrating future mandate, got %v", err)
		}

		zeroUSD := planning.USDFromCents(0)
		res, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{
			AsOf:                "2026-06-15",
			AlertMaterialityUSD: &zeroUSD,
			CashCalendar:        &planning.CashCalendarBriefOptions{ReserveFloor: &zeroUSD},
		})
		if err != nil {
			t.Fatalf("full explicit override with inactive risk must not fail on future mandate schema: %v", err)
		}
		if res.MandateApplied != nil {
			t.Fatalf("expected nil MandateApplied on full explicit override, got %+v", res.MandateApplied)
		}
	})
}
