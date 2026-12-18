package planning

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/internal/storage"
)

func openConcentrationTestHousehold(t *testing.T, backend string) (*Household, household.Store) {
	t.Helper()
	ctx := t.Context()
	switch backend {
	case "memory":
		st := memory.New()
		h, err := WithStore(st)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = h.Close() })
		return h, st
	case "sqlite":
		requireSQLite(t)
		path := filepath.Join(t.TempDir(), "concentration.sqlite")
		st, err := storage.OpenStore(ctx, path)
		if err != nil {
			t.Fatal(err)
		}
		h, err := WithStore(st)
		if err != nil {
			_ = st.Close()
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = h.Close() })
		return h, st
	default:
		t.Fatalf("unknown backend %q", backend)
		return nil, nil
	}
}

func runConcentrationView(
	t *testing.T,
	st household.Store,
	asOf string,
	req AssessHouseholdRiskRequest,
) (ConcentrationDiagnostic, []RiskDiagnostic) {
	t.Helper()
	var (
		diag  ConcentrationDiagnostic
		diags []RiskDiagnostic
	)
	err := st.View(t.Context(), func(tx household.Reader) error {
		var err error
		diag, diags, err = assessHouseholdConcentration(tx, asOf, req)
		return err
	})
	if err != nil {
		t.Fatalf("assessHouseholdConcentration(%s): %v", asOf, err)
	}
	return diag, diags
}

func mustUnitPrice(t *testing.T, raw string) UnitPrice {
	t.Helper()
	p, err := ParseUnitPrice(raw)
	if err != nil {
		t.Fatalf("ParseUnitPrice(%q): %v", raw, err)
	}
	return p
}

func TestAssessHouseholdRiskRequestValidationAndJSON(t *testing.T) {
	validJSON := `{
		"asOf": "2026-06-15",
		"realEstateMarketValues": {"main-home": {"currency": "USD", "amount": "500000.00"}},
		"netWorthOverrideUsd": {"currency": "USD", "amount": "1450000.25"},
		"umbrellaMinCoverageUsd": {"currency": "USD", "amount": "1000000.00"},
		"umbrellaStepUsd": {"currency": "USD", "amount": "1000000.00"},
		"insuredAnnualIncomes": {"alex": {"currency": "USD", "amount": "180000.00"}},
		"incomeReplacementMultiple": 10,
		"targetLifeCoverageUsd": {"currency": "USD", "amount": "1800000.00"},
		"termExpiryWarningMonths": 24,
		"symbolPrices": {"acme": {"currency": "USD", "amount": "150.00"}},
		"employerSymbols": ["acme"],
		"excludeDiversifiedSymbols": ["vti", "vxus"],
		"singleStockThresholdBps": 1000,
		"employerEquityThresholdBps": 1500,
		"liquidCashOverrideUsd": {"currency": "USD", "amount": "30000.00"},
		"baselineMonthlySpendUsd": {"currency": "USD", "amount": "5000.00"},
		"discretionaryCategories": ["travel", "dining"],
		"discretionaryCutBps": 10000,
		"discretionaryReductionBps": 2000,
		"targetRunwayMonths": 6
	}`

	var req AssessHouseholdRiskRequest
	if err := json.Unmarshal([]byte(validJSON), &req); err != nil {
		t.Fatalf("valid JSON unmarshal failed: %v", err)
	}
	if !reflect.DeepEqual(req.EmployerSymbols, []string{"ACME"}) {
		t.Fatalf("EmployerSymbols = %v, want [ACME]", req.EmployerSymbols)
	}
	if !reflect.DeepEqual(req.ExcludeDiversifiedSymbols, []string{"VTI", "VXUS"}) {
		t.Fatalf("ExcludeDiversifiedSymbols = %v, want [VTI VXUS]", req.ExcludeDiversifiedSymbols)
	}
	if !reflect.DeepEqual(req.DiscretionaryCategories, []string{"dining", "travel"}) {
		t.Fatalf("DiscretionaryCategories = %v, want [dining travel]", req.DiscretionaryCategories)
	}
	if got, ok := req.SymbolPrices["ACME"]; !ok || got.String() != "150.00" {
		t.Fatalf("SymbolPrices[ACME] = (%v, %v), want 150.00", got, ok)
	}
	if err := req.Validate(); err != nil {
		t.Fatalf("Validate() on valid request failed: %v", err)
	}

	// Verify civil date boundaries and equal reduced/baseline spend.
	for _, raw := range []string{
		`{"asOf": "1900-01-01"}`,
		`{"asOf": "2199-12-31"}`,
		`{"asOf": "2024-02-29"}`,
		`{"asOf": "2026-06-15", "baselineMonthlySpendUsd": {"currency": "USD", "amount": "4000.00"}, "reducedMonthlySpendUsd": {"currency": "USD", "amount": "4000.00"}}`,
		`{"asOf": "2026-06-15", "incomeReplacementMultiple": 1, "termExpiryWarningMonths": 1, "singleStockThresholdBps": 1, "employerEquityThresholdBps": 1, "discretionaryCutBps": 0, "discretionaryReductionBps": 0, "targetRunwayMonths": 1}`,
		`{"asOf": "2026-06-15", "incomeReplacementMultiple": 30, "termExpiryWarningMonths": 120, "singleStockThresholdBps": 10000, "employerEquityThresholdBps": 10000, "discretionaryCutBps": 10000, "discretionaryReductionBps": 9999, "targetRunwayMonths": 36}`,
	} {
		var okReq AssessHouseholdRiskRequest
		if err := json.Unmarshal([]byte(raw), &okReq); err != nil {
			t.Fatalf("expected valid request %s to pass, got %v", raw, err)
		}
	}

	invalidCases := []struct {
		name        string
		raw         string
		wantPointer string
	}{
		{
			name:        "missing asOf",
			raw:         `{}`,
			wantPointer: "/asOf",
		},
		{
			name:        "unknown field",
			raw:         `{"asOf": "2026-06-15", "unknownField": true}`,
			wantPointer: "/unknownField",
		},
		{
			name:        "null optional field",
			raw:         `{"asOf": "2026-06-15", "targetRunwayMonths": null}`,
			wantPointer: "/targetRunwayMonths",
		},
		{
			name:        "invalid leap date",
			raw:         `{"asOf": "2026-02-29"}`,
			wantPointer: "/asOf",
		},
		{
			name:        "asOf below 1900",
			raw:         `{"asOf": "1899-12-31"}`,
			wantPointer: "/asOf",
		},
		{
			name:        "asOf above 2199",
			raw:         `{"asOf": "2200-01-01"}`,
			wantPointer: "/asOf",
		},
		{
			name:        "negative real estate market value",
			raw:         `{"asOf": "2026-06-15", "realEstateMarketValues": {"main-home": {"currency": "USD", "amount": "-0.01"}}}`,
			wantPointer: "/realEstateMarketValues/main-home",
		},
		{
			name:        "invalid real estate slug",
			raw:         `{"asOf": "2026-06-15", "realEstateMarketValues": {"Main Home": {"currency": "USD", "amount": "500000.00"}}}`,
			wantPointer: "/realEstateMarketValues/Main Home",
		},
		{
			name:        "duplicate key inside realEstateMarketValues",
			raw:         `{"asOf": "2026-06-15", "realEstateMarketValues": {"main-home": {"currency": "USD", "amount": "500000.00"}, "main-home": {"currency": "USD", "amount": "510000.00"}}}`,
			wantPointer: "/realEstateMarketValues/main-home",
		},
		{
			name:        "null value inside realEstateMarketValues",
			raw:         `{"asOf": "2026-06-15", "realEstateMarketValues": {"main-home": null}}`,
			wantPointer: "/realEstateMarketValues/main-home",
		},
		{
			name:        "negative netWorthOverrideUsd",
			raw:         `{"asOf": "2026-06-15", "netWorthOverrideUsd": {"currency": "USD", "amount": "-1.00"}}`,
			wantPointer: "/netWorthOverrideUsd",
		},
		{
			name:        "negative umbrellaMinCoverageUsd",
			raw:         `{"asOf": "2026-06-15", "umbrellaMinCoverageUsd": {"currency": "USD", "amount": "-1.00"}}`,
			wantPointer: "/umbrellaMinCoverageUsd",
		},
		{
			name:        "zero umbrellaStepUsd",
			raw:         `{"asOf": "2026-06-15", "umbrellaStepUsd": {"currency": "USD", "amount": "0.00"}}`,
			wantPointer: "/umbrellaStepUsd",
		},
		{
			name:        "zero baselineMonthlySpendUsd",
			raw:         `{"asOf": "2026-06-15", "baselineMonthlySpendUsd": {"currency": "USD", "amount": "0.00"}}`,
			wantPointer: "/baselineMonthlySpendUsd",
		},
		{
			name:        "zero reducedMonthlySpendUsd",
			raw:         `{"asOf": "2026-06-15", "reducedMonthlySpendUsd": {"currency": "USD", "amount": "0.00"}}`,
			wantPointer: "/reducedMonthlySpendUsd",
		},
		{
			name:        "reducedMonthlySpendUsd exceeds baselineMonthlySpendUsd",
			raw:         `{"asOf": "2026-06-15", "baselineMonthlySpendUsd": {"currency": "USD", "amount": "4000.00"}, "reducedMonthlySpendUsd": {"currency": "USD", "amount": "4000.01"}}`,
			wantPointer: "/reducedMonthlySpendUsd",
		},
		{
			name:        "mutually exclusive income inputs",
			raw:         `{"asOf": "2026-06-15", "annualHouseholdIncomeUsd": {"currency": "USD", "amount": "180000.00"}, "insuredAnnualIncomes": {"alex": {"currency": "USD", "amount": "180000.00"}}}`,
			wantPointer: "/insuredAnnualIncomes",
		},
		{
			name:        "invalid insuredAnnualIncomes slug",
			raw:         `{"asOf": "2026-06-15", "insuredAnnualIncomes": {"Alex!": {"currency": "USD", "amount": "180000.00"}}}`,
			wantPointer: "/insuredAnnualIncomes/Alex!",
		},
		{
			name:        "mutually exclusive reduced spend and discretionary categories",
			raw:         `{"asOf": "2026-06-15", "reducedMonthlySpendUsd": {"currency": "USD", "amount": "4000.00"}, "discretionaryCategories": ["dining"]}`,
			wantPointer: "/discretionaryCategories",
		},
		{
			name:        "incomeReplacementMultiple below min",
			raw:         `{"asOf": "2026-06-15", "incomeReplacementMultiple": 0}`,
			wantPointer: "/incomeReplacementMultiple",
		},
		{
			name:        "incomeReplacementMultiple above max",
			raw:         `{"asOf": "2026-06-15", "incomeReplacementMultiple": 31}`,
			wantPointer: "/incomeReplacementMultiple",
		},
		{
			name:        "termExpiryWarningMonths below min",
			raw:         `{"asOf": "2026-06-15", "termExpiryWarningMonths": 0}`,
			wantPointer: "/termExpiryWarningMonths",
		},
		{
			name:        "termExpiryWarningMonths above max",
			raw:         `{"asOf": "2026-06-15", "termExpiryWarningMonths": 121}`,
			wantPointer: "/termExpiryWarningMonths",
		},
		{
			name:        "singleStockThresholdBps below min",
			raw:         `{"asOf": "2026-06-15", "singleStockThresholdBps": 0}`,
			wantPointer: "/singleStockThresholdBps",
		},
		{
			name:        "singleStockThresholdBps above max",
			raw:         `{"asOf": "2026-06-15", "singleStockThresholdBps": 10001}`,
			wantPointer: "/singleStockThresholdBps",
		},
		{
			name:        "employerEquityThresholdBps below min",
			raw:         `{"asOf": "2026-06-15", "employerEquityThresholdBps": 0}`,
			wantPointer: "/employerEquityThresholdBps",
		},
		{
			name:        "employerEquityThresholdBps above max",
			raw:         `{"asOf": "2026-06-15", "employerEquityThresholdBps": 10001}`,
			wantPointer: "/employerEquityThresholdBps",
		},
		{
			name:        "discretionaryCutBps below min",
			raw:         `{"asOf": "2026-06-15", "discretionaryCutBps": -1}`,
			wantPointer: "/discretionaryCutBps",
		},
		{
			name:        "discretionaryCutBps above max",
			raw:         `{"asOf": "2026-06-15", "discretionaryCutBps": 10001}`,
			wantPointer: "/discretionaryCutBps",
		},
		{
			name:        "discretionaryReductionBps below min",
			raw:         `{"asOf": "2026-06-15", "discretionaryReductionBps": -1}`,
			wantPointer: "/discretionaryReductionBps",
		},
		{
			name:        "discretionaryReductionBps above max",
			raw:         `{"asOf": "2026-06-15", "discretionaryReductionBps": 10000}`,
			wantPointer: "/discretionaryReductionBps",
		},
		{
			name:        "targetRunwayMonths below min",
			raw:         `{"asOf": "2026-06-15", "targetRunwayMonths": 0}`,
			wantPointer: "/targetRunwayMonths",
		},
		{
			name:        "targetRunwayMonths above max",
			raw:         `{"asOf": "2026-06-15", "targetRunwayMonths": 37}`,
			wantPointer: "/targetRunwayMonths",
		},
		{
			name:        "invalid employer symbol",
			raw:         `{"asOf": "2026-06-15", "employerSymbols": ["BAD SYMBOL"]}`,
			wantPointer: "/employerSymbols/0",
		},
		{
			name:        "duplicate normalized employer symbol",
			raw:         `{"asOf": "2026-06-15", "employerSymbols": ["acme", "ACME"]}`,
			wantPointer: "/employerSymbols/1",
		},
		{
			name:        "null element in employerSymbols",
			raw:         `{"asOf": "2026-06-15", "employerSymbols": ["ACME", null]}`,
			wantPointer: "/employerSymbols/1",
		},
		{
			name:        "duplicate normalized symbolPrices key",
			raw:         `{"asOf": "2026-06-15", "symbolPrices": {"acme": {"currency": "USD", "amount": "150.00"}, "ACME": {"currency": "USD", "amount": "155.00"}}}`,
			wantPointer: "/symbolPrices/acme",
		},
		{
			name:        "zero symbolPrice",
			raw:         `{"asOf": "2026-06-15", "symbolPrices": {"ACME": {"currency": "USD", "amount": "0.00"}}}`,
			wantPointer: "/symbolPrices/ACME",
		},
		{
			name:        "invalid discretionary category envelope ID",
			raw:         `{"asOf": "2026-06-15", "discretionaryCategories": ["not valid!"]}`,
			wantPointer: "/discretionaryCategories/0",
		},
		{
			name:        "duplicate discretionary category",
			raw:         `{"asOf": "2026-06-15", "discretionaryCategories": ["dining", "dining"]}`,
			wantPointer: "/discretionaryCategories/1",
		},
	}

	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			var dst AssessHouseholdRiskRequest
			err := json.Unmarshal([]byte(tc.raw), &dst)
			if err == nil {
				t.Fatalf("expected error for %s, got nil", tc.name)
			}
			if !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("err = %v, want ErrInvalidInput", err)
			}
			ptr, ok := InputPointer(err)
			if !ok || ptr != tc.wantPointer {
				t.Fatalf("pointer = (%q, %v), want %q (err=%v)", ptr, ok, tc.wantPointer, err)
			}
		})
	}
}

func TestAssessHouseholdRiskResultStrictJSONRoundTrip(t *testing.T) {
	bps := 3137
	ratio := 6897
	fullMonths := 5
	hundredths := 600
	meets := false
	orig := AssessHouseholdRiskResult{
		AsOf:     "2026-06-15",
		Complete: true,
		PolicySummary: RiskPolicyInventorySummary{
			ActivePolicyCount:                2,
			PortablePolicyCount:              1,
			EmployerSponsoredPolicyCount:     1,
			ExpiredPolicyCount:               1,
			TotalAnnualPremiumUSD:            USDFromCents(240000),
			LinkedAnnualPremiumUSD:           USDFromCents(240000),
			UnlinkedPortableAnnualPremiumUSD: USDFromCents(0),
		},
		Umbrella: UmbrellaRiskDiagnostic{
			Status:                               RiskStatusReady,
			NetWorthUSD:                          KnownBalance(USDFromCents(145000025)),
			KnownNetWorthUSD:                     USDFromCents(145000025),
			UmbrellaCoverageUSD:                  USDFromCents(100000000),
			PortableUmbrellaCoverageUSD:          USDFromCents(100000000),
			EmployerSponsoredUmbrellaCoverageUSD: USDFromCents(0),
			RecommendedCoverageUSD:               KnownBalance(USDFromCents(200000000)),
			RawNetWorthGapUSD:                    KnownBalance(USDFromCents(45000025)),
			RecommendedGapUSD:                    KnownBalance(USDFromCents(100000000)),
			CoverageRatioBps:                     &ratio,
			Diagnostics:                          []RiskDiagnostic{},
		},
		LifeAndExpiry: LifeCoverageDiagnostic{
			Status:                     RiskStatusReady,
			IncomeSource:               "explicit_household_income",
			AnnualIncomeUSD:            KnownBalance(USDFromCents(18000000)),
			IncomeReplacementMultiple:  10,
			TermExpiryWarningMonths:    24,
			ExpiryCutoffDate:           "2028-06-15",
			PortableLifeCoverageUSD:    USDFromCents(100000000),
			TotalLifeCoverageUSD:       USDFromCents(180000000),
			TargetLifeCoverageUSD:      KnownBalance(USDFromCents(180000000)),
			TotalLifeCoverageGapUSD:    KnownBalance(USDFromCents(0)),
			PortableLifeCoverageGapUSD: KnownBalance(USDFromCents(80000000)),
			TermPolicies: []LifePolicyExpiryDetail{{
				PolicyID:          "term-port",
				Carrier:           "Acme Life",
				InsuredEntityID:   "alex",
				EmployerSponsored: false,
				CoverageAmountUSD: USDFromCents(100000000),
				TermEndDate:       "2028-06-15",
				Status:            "expiring_soon",
				DaysRemaining:     731,
			}},
			ByInsured: []InsuredLifeCoverageDetail{{
				InsuredEntityID:         "alex",
				AnnualIncomeUSD:         USDFromCents(18000000),
				TargetLifeCoverageUSD:   USDFromCents(180000000),
				PortableLifeCoverageUSD: USDFromCents(100000000),
				TotalLifeCoverageUSD:    USDFromCents(180000000),
			}},
			Diagnostics: []RiskDiagnostic{},
		},
		Concentration: ConcentrationDiagnostic{
			Status:                          RiskStatusReady,
			SingleStockThresholdBps:         1000,
			EmployerEquityThresholdBps:      1500,
			TotalBrokerageAssetsUSD:         KnownBalance(USDFromCents(80000000)),
			KnownBrokerageAssetsUSD:         USDFromCents(80000000),
			TotalEmployerGrantExposureUSD:   KnownBalance(USDFromCents(22000000)),
			TotalPortfolioDenominatorUSD:    KnownBalance(USDFromCents(102000000)),
			TotalEmployerEquityUSD:          KnownBalance(USDFromCents(32000000)),
			EmployerEquityConcentrationBps:  &bps,
			BreachesEmployerEquityThreshold: true,
			SettledGrantSharesExcluded:      WholeShares(1000),
			Positions: []ConcentrationPosition{{
				Symbol:                       "ACME",
				BrokerageValueUSD:            USDFromCents(10000000),
				GrantValueUSD:                USDFromCents(22000000),
				CombinedValueUSD:             USDFromCents(32000000),
				ConcentrationBps:             &bps,
				IsEmployerEquity:             true,
				IsDiversified:                false,
				BreachesSingleStockThreshold: true,
			}},
			Diagnostics: []RiskDiagnostic{},
		},
		JobLossRunway: JobLossRunwayDiagnostic{
			Status:                         RiskStatusReady,
			TargetRunwayMonths:             6,
			LiquidCashUSD:                  KnownBalance(USDFromCents(2999999)),
			BaselineMonthlySpendUSD:        KnownBalance(USDFromCents(500000)),
			ReducedMonthlySpendUSD:         KnownBalance(USDFromCents(400000)),
			ReductionBasis:                 "discretionary_categories",
			BaselineFullMonths:             &fullMonths,
			BaselineRunwayMonthsHundredths: &hundredths,
			TargetBaselineFundUSD:          KnownBalance(USDFromCents(3000000)),
			BaselineShortfallUSD:           KnownBalance(USDFromCents(1)),
			MeetsBaselineTarget:            &meets,
			LapsedEmployerSponsoredPolicies: []LapsedEmployerPolicy{{
				PolicyID:          "term-emp",
				Kind:              InsurancePolicyTermLife,
				Carrier:           "Group Life",
				InsuredEntityID:   "alex",
				CoverageAmountUSD: USDFromCents(80000000),
			}},
			LapsedEmployerLifeCoverageUSD: USDFromCents(80000000),
			Diagnostics:                   []RiskDiagnostic{},
		},
		Diagnostics: []RiskDiagnostic{{
			Domain:     RiskDomainConcentration,
			Severity:   RiskSeverityAction,
			Code:       "single_stock_concentration_breach",
			SubjectRef: "symbol:ACME",
			Message:    "breach",
		}},
	}

	raw, err := json.Marshal(orig)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	var decoded AssessHouseholdRiskResult
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}
	if !reflect.DeepEqual(decoded, orig) {
		t.Fatalf("round-trip mismatch:\ngot:  %+v\nwant: %+v", decoded, orig)
	}
}

func seedCaseR3Household(t *testing.T, h *Household, includeQuote bool) {
	t.Helper()
	ctx := t.Context()

	_, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{
		Account: InvestmentAccount{
			ID:          "taxable-main",
			Name:        "Taxable Brokerage",
			Owners:      []string{"Alex"},
			Institution: "Vanguard",
			Kind:        "brokerage",
			AsOf:        "2026-06-15",
			Balance:     KnownBalance(USDFromCents(80_000_000)), // $800,000.00
			Holdings: []InvestmentHolding{
				{Name: "Acme Corp", Symbol: "ACME", Value: USDFromCents(10_000_000)},           // $100,000.00
				{Name: "Vanguard Total Stock", Symbol: "VTI", Value: USDFromCents(70_000_000)}, // $700,000.00
			},
		},
	})
	if err != nil {
		t.Fatalf("SaveInvestmentAccount: %v", err)
	}

	// RSU: 1,000 vested 2025-06-01 (<= asOf, excluded) + 1,000 unvested 2027-06-01 (> asOf, included = $150,000.00).
	_, err = h.SaveEquityGrant(ctx, SaveEquityGrantRequest{
		Grant: EquityGrant{
			ID:          "acme-rsu",
			Kind:        "rsu",
			Symbol:      "ACME",
			Owner:       "Alex",
			Employer:    "Acme Corp",
			GrantDate:   "2024-06-01",
			TotalShares: WholeShares(2000),
			VestingSchedule: []EquityVestTranche{
				{ID: "tr-1", VestDate: "2025-06-01", Shares: WholeShares(1000)},
				{ID: "tr-2", VestDate: "2027-06-01", Shares: WholeShares(1000)},
			},
		},
	})
	if err != nil {
		t.Fatalf("SaveEquityGrant(acme-rsu): %v", err)
	}

	// In-the-money ISO: 1,000 shares @ $80.00 strike -> 1000 * ($150 - $80) = $70,000.00.
	strike80 := mustUnitPrice(t, "80.00")
	_, err = h.SaveEquityGrant(ctx, SaveEquityGrantRequest{
		Grant: EquityGrant{
			ID:             "acme-iso",
			Kind:           "iso",
			Symbol:         "ACME",
			Owner:          "Alex",
			Employer:       "Acme Corp",
			GrantDate:      "2024-06-01",
			TotalShares:    WholeShares(1000),
			StrikePrice:    &strike80,
			ExpirationDate: "2034-06-01",
		},
	})
	if err != nil {
		t.Fatalf("SaveEquityGrant(acme-iso): %v", err)
	}

	// Underwater ISO: 500 shares @ $250.00 strike -> max(0, $150 - $250) = $0.00.
	strike250 := mustUnitPrice(t, "250.00")
	_, err = h.SaveEquityGrant(ctx, SaveEquityGrantRequest{
		Grant: EquityGrant{
			ID:             "acme-iso-uw",
			Kind:           "iso",
			Symbol:         "ACME",
			Owner:          "Alex",
			Employer:       "Acme Corp",
			GrantDate:      "2025-01-15",
			TotalShares:    WholeShares(500),
			StrikePrice:    &strike250,
			ExpirationDate: "2035-01-15",
		},
	})
	if err != nil {
		t.Fatalf("SaveEquityGrant(acme-iso-uw): %v", err)
	}

	if includeQuote {
		_, err = h.SaveQuotes(ctx, []QuoteObservation{{
			Symbol: "ACME",
			Price:  mustUnitPrice(t, "150.00"),
			AsOf:   time.Date(2026, 6, 15, 20, 0, 0, 0, time.UTC),
			Source: "synthetic-test",
		}})
		if err != nil {
			t.Fatalf("SaveQuotes: %v", err)
		}
	}
}

func TestHouseholdRiskConcentrationCaseR3MemoryAndSQLite(t *testing.T) {
	const asOf = "2026-06-15"
	req := AssessHouseholdRiskRequest{
		AsOf:                      asOf,
		ExcludeDiversifiedSymbols: []string{"vti"},
	}

	results := map[string]ConcentrationDiagnostic{}
	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			h, st := openConcentrationTestHousehold(t, backend)
			seedCaseR3Household(t, h, true)

			got, diags := runConcentrationView(t, st, asOf, req)
			results[backend] = got

			if got.Status != RiskStatusReady {
				t.Fatalf("status = %q, want %q", got.Status, RiskStatusReady)
			}
			if got.TotalBrokerageAssetsUSD != KnownBalance(USDFromCents(80_000_000)) {
				t.Fatalf("totalBrokerageAssetsUsd = %+v, want $800,000.00", got.TotalBrokerageAssetsUSD)
			}
			if got.TotalEmployerGrantExposureUSD != KnownBalance(USDFromCents(22_000_000)) {
				t.Fatalf("totalEmployerGrantExposureUsd = %+v, want $220,000.00", got.TotalEmployerGrantExposureUSD)
			}
			if got.TotalPortfolioDenominatorUSD != KnownBalance(USDFromCents(102_000_000)) {
				t.Fatalf("totalPortfolioDenominatorUsd = %+v, want $1,020,000.00", got.TotalPortfolioDenominatorUSD)
			}
			if got.TotalEmployerEquityUSD != KnownBalance(USDFromCents(32_000_000)) {
				t.Fatalf("totalEmployerEquityUsd = %+v, want $320,000.00", got.TotalEmployerEquityUSD)
			}
			if got.EmployerEquityConcentrationBps == nil || *got.EmployerEquityConcentrationBps != 3137 {
				t.Fatalf("employerEquityConcentrationBps = %v, want 3137", got.EmployerEquityConcentrationBps)
			}
			if !got.BreachesEmployerEquityThreshold {
				t.Fatalf("breachesEmployerEquityThreshold = false, want true")
			}
			if got.SettledGrantSharesExcluded != WholeShares(1000) {
				t.Fatalf("settledGrantSharesExcluded = %s, want 1000", got.SettledGrantSharesExcluded)
			}

			if len(got.Positions) != 2 {
				t.Fatalf("len(positions) = %d, want 2 (%+v)", len(got.Positions), got.Positions)
			}
			// Sorted descending by combinedValueUsd: VTI ($700k, 6863 bps) then ACME ($320k, 3137 bps).
			vti := got.Positions[0]
			if vti.Symbol != "VTI" || vti.BrokerageValueUSD.Cents() != 70_000_000 || vti.GrantValueUSD.Cents() != 0 ||
				vti.CombinedValueUSD.Cents() != 70_000_000 || vti.ConcentrationBps == nil || *vti.ConcentrationBps != 6863 ||
				vti.IsEmployerEquity || !vti.IsDiversified || vti.BreachesSingleStockThreshold {
				t.Fatalf("unexpected VTI position: %+v", vti)
			}
			acme := got.Positions[1]
			if acme.Symbol != "ACME" || acme.BrokerageValueUSD.Cents() != 10_000_000 || acme.GrantValueUSD.Cents() != 22_000_000 ||
				acme.CombinedValueUSD.Cents() != 32_000_000 || acme.ConcentrationBps == nil || *acme.ConcentrationBps != 3137 ||
				!acme.IsEmployerEquity || acme.IsDiversified || !acme.BreachesSingleStockThreshold {
				t.Fatalf("unexpected ACME position: %+v", acme)
			}
			if *acme.ConcentrationBps+*vti.ConcentrationBps != 10000 {
				t.Fatalf("bps sum = %d, want 10000", *acme.ConcentrationBps+*vti.ConcentrationBps)
			}

			if !reflect.DeepEqual(got.Diagnostics, diags) {
				t.Fatalf("returned diags != diag.Diagnostics")
			}
			wantCodes := []string{"employer_equity_concentration_breach", "single_stock_concentration_breach"}
			if len(diags) != len(wantCodes) {
				t.Fatalf("diagnostics = %+v, want %v", diags, wantCodes)
			}
			for i, code := range wantCodes {
				if diags[i].Code != code {
					t.Fatalf("diags[%d].Code = %q, want %q", i, diags[i].Code, code)
				}
			}
		})
	}

	if len(results) == 2 && !reflect.DeepEqual(results["memory"], results["sqlite"]) {
		t.Fatalf("memory and sqlite Case R-3 results diverged:\nmemory: %+v\nsqlite: %+v", results["memory"], results["sqlite"])
	}
}

func TestHouseholdRiskConcentrationAdjacent1BpsBoundaries(t *testing.T) {
	const asOf = "2026-06-15"

	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			// Single-stock boundary: $10,000.00 (1000 bps, clean) vs $10,005.00 (1000.5 -> 1001 bps, breach) in $100,000.00 portfolio.
			t.Run("single_stock_1000_vs_1001_bps", func(t *testing.T) {
				hClean, stClean := openConcentrationTestHousehold(t, backend)
				_, err := hClean.SaveInvestmentAccount(t.Context(), SaveInvestmentAccountRequest{
					Account: InvestmentAccount{
						ID:          "brok-1",
						Name:        "Brokerage",
						Owners:      []string{"Alex"},
						Institution: "Fidelity",
						Kind:        "brokerage",
						AsOf:        asOf,
						Balance:     KnownBalance(USDFromCents(10_000_000)), // $100,000.00
						Holdings: []InvestmentHolding{
							{Name: "Single Corp", Symbol: "SING", Value: USDFromCents(1_000_000)}, // $10,000.00 = 1000 bps
							{Name: "Index ETF", Symbol: "VTI", Value: USDFromCents(9_000_000)},    // $90,000.00
						},
					},
				})
				if err != nil {
					t.Fatal(err)
				}
				cleanDiag, _ := runConcentrationView(t, stClean, asOf, AssessHouseholdRiskRequest{
					AsOf:                      asOf,
					ExcludeDiversifiedSymbols: []string{"VTI"},
				})
				if cleanDiag.Status != RiskStatusReady {
					t.Fatalf("clean status = %q, want ready", cleanDiag.Status)
				}
				if len(cleanDiag.Diagnostics) != 0 {
					t.Fatalf("expected 0 diagnostics at exact 1000 bps, got %+v", cleanDiag.Diagnostics)
				}
				if got := findConcentrationPosition(t, cleanDiag.Positions, "SING"); *got.ConcentrationBps != 1000 || got.BreachesSingleStockThreshold {
					t.Fatalf("SING at $10,000.00 = %+v, want 1000 bps clean", got)
				}

				hBreach, stBreach := openConcentrationTestHousehold(t, backend)
				_, err = hBreach.SaveInvestmentAccount(t.Context(), SaveInvestmentAccountRequest{
					Account: InvestmentAccount{
						ID:          "brok-1",
						Name:        "Brokerage",
						Owners:      []string{"Alex"},
						Institution: "Fidelity",
						Kind:        "brokerage",
						AsOf:        asOf,
						Balance:     KnownBalance(USDFromCents(10_000_000)), // $100,000.00
						Holdings: []InvestmentHolding{
							{Name: "Single Corp", Symbol: "SING", Value: USDFromCents(1_000_500)}, // $10,005.00 = 1000.5 -> 1001 bps
							{Name: "Index ETF", Symbol: "VTI", Value: USDFromCents(8_999_500)},    // $89,995.00
						},
					},
				})
				if err != nil {
					t.Fatal(err)
				}
				breachDiag, _ := runConcentrationView(t, stBreach, asOf, AssessHouseholdRiskRequest{
					AsOf:                      asOf,
					ExcludeDiversifiedSymbols: []string{"VTI"},
				})
				if got := findConcentrationPosition(t, breachDiag.Positions, "SING"); *got.ConcentrationBps != 1001 || !got.BreachesSingleStockThreshold {
					t.Fatalf("SING at $10,005.00 = %+v, want 1001 bps breach", got)
				}
				if len(breachDiag.Diagnostics) != 1 || breachDiag.Diagnostics[0].Code != "single_stock_concentration_breach" {
					t.Fatalf("breach diagnostics = %+v, want single_stock_concentration_breach", breachDiag.Diagnostics)
				}
			})

			// Employer-equity boundary: $15,000.00 (1500 bps, clean) vs $15,005.00 (1501 bps, breach) in $100,000.00 portfolio.
			t.Run("employer_equity_1500_vs_1501_bps", func(t *testing.T) {
				singleThreshold := 2000 // isolate employer-equity threshold (default 1500)
				hClean, stClean := openConcentrationTestHousehold(t, backend)
				_, err := hClean.SaveInvestmentAccount(t.Context(), SaveInvestmentAccountRequest{
					Account: InvestmentAccount{
						ID:          "brok-emp",
						Name:        "Brokerage",
						Owners:      []string{"Alex"},
						Institution: "Fidelity",
						Kind:        "brokerage",
						AsOf:        asOf,
						Balance:     KnownBalance(USDFromCents(10_000_000)),
						Holdings: []InvestmentHolding{
							{Name: "Employer Corp", Symbol: "EMP", Value: USDFromCents(1_500_000)},
							{Name: "Index ETF", Symbol: "VTI", Value: USDFromCents(8_500_000)},
						},
					},
				})
				if err != nil {
					t.Fatal(err)
				}
				cleanDiag, _ := runConcentrationView(t, stClean, asOf, AssessHouseholdRiskRequest{
					AsOf:                      asOf,
					EmployerSymbols:           []string{"EMP"},
					ExcludeDiversifiedSymbols: []string{"VTI"},
					SingleStockThresholdBps:   &singleThreshold,
				})
				if *cleanDiag.EmployerEquityConcentrationBps != 1500 || cleanDiag.BreachesEmployerEquityThreshold {
					t.Fatalf("employer at $15,000.00 = (%v, %v), want 1500 clean", cleanDiag.EmployerEquityConcentrationBps, cleanDiag.BreachesEmployerEquityThreshold)
				}

				hBreach, stBreach := openConcentrationTestHousehold(t, backend)
				_, err = hBreach.SaveInvestmentAccount(t.Context(), SaveInvestmentAccountRequest{
					Account: InvestmentAccount{
						ID:          "brok-emp",
						Name:        "Brokerage",
						Owners:      []string{"Alex"},
						Institution: "Fidelity",
						Kind:        "brokerage",
						AsOf:        asOf,
						Balance:     KnownBalance(USDFromCents(10_000_000)),
						Holdings: []InvestmentHolding{
							{Name: "Employer Corp", Symbol: "EMP", Value: USDFromCents(1_500_500)},
							{Name: "Index ETF", Symbol: "VTI", Value: USDFromCents(8_499_500)},
						},
					},
				})
				if err != nil {
					t.Fatal(err)
				}
				breachDiag, _ := runConcentrationView(t, stBreach, asOf, AssessHouseholdRiskRequest{
					AsOf:                      asOf,
					EmployerSymbols:           []string{"EMP"},
					ExcludeDiversifiedSymbols: []string{"VTI"},
					SingleStockThresholdBps:   &singleThreshold,
				})
				if *breachDiag.EmployerEquityConcentrationBps != 1501 || !breachDiag.BreachesEmployerEquityThreshold {
					t.Fatalf("employer at $15,005.00 = (%v, %v), want 1501 breach", breachDiag.EmployerEquityConcentrationBps, breachDiag.BreachesEmployerEquityThreshold)
				}
				if len(breachDiag.Diagnostics) != 1 || breachDiag.Diagnostics[0].Code != "employer_equity_concentration_breach" {
					t.Fatalf("diagnostics = %+v, want employer_equity_concentration_breach", breachDiag.Diagnostics)
				}
			})
		})
	}
}

func TestHouseholdRiskConcentrationDiagnosticsAndEdgeCases(t *testing.T) {
	const asOf = "2026-06-15"

	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			t.Run("missing_equity_grant_quote_never_zero", func(t *testing.T) {
				h, st := openConcentrationTestHousehold(t, backend)
				seedCaseR3Household(t, h, false) // omit ACME quote

				// Also save a future quote on 2026-06-16 to prove QuotesAsOf does not peek into the future.
				_, err := h.SaveQuotes(t.Context(), []QuoteObservation{{
					Symbol: "ACME",
					Price:  mustUnitPrice(t, "155.00"),
					AsOf:   time.Date(2026, 6, 16, 20, 0, 0, 0, time.UTC),
					Source: "synthetic-test",
				}})
				if err != nil {
					t.Fatal(err)
				}

				got, diags := runConcentrationView(t, st, asOf, AssessHouseholdRiskRequest{
					AsOf:                      asOf,
					ExcludeDiversifiedSymbols: []string{"VTI"},
				})
				if got.Status != RiskStatusIncomplete {
					t.Fatalf("status = %q, want incomplete", got.Status)
				}
				if _, known := got.TotalEmployerGrantExposureUSD.Value(); known {
					t.Fatalf("totalEmployerGrantExposureUsd must be unknown when quote missing, got %+v", got.TotalEmployerGrantExposureUSD)
				}
				if _, known := got.TotalPortfolioDenominatorUSD.Value(); known {
					t.Fatalf("totalPortfolioDenominatorUsd must be unknown when quote missing, got %+v", got.TotalPortfolioDenominatorUSD)
				}
				if got.EmployerEquityConcentrationBps != nil {
					t.Fatalf("employerEquityConcentrationBps = %v, want nil", got.EmployerEquityConcentrationBps)
				}
				if !reflect.DeepEqual(got.MissingQuoteSymbols, []string{"ACME"}) {
					t.Fatalf("missingQuoteSymbols = %v, want [ACME]", got.MissingQuoteSymbols)
				}
				for _, pos := range got.Positions {
					if pos.Symbol == "ACME" {
						t.Fatalf("ACME with missing quote must not be valued at $0.00 in positions: %+v", pos)
					}
					if pos.ConcentrationBps != nil {
						t.Fatalf("position %s bps must be nil when denominator unknown, got %v", pos.Symbol, *pos.ConcentrationBps)
					}
				}
				if len(diags) != 1 || diags[0].Code != "missing_equity_grant_quote" || diags[0].SubjectRef != "symbol:ACME" {
					t.Fatalf("diags = %+v, want missing_equity_grant_quote for symbol:ACME", diags)
				}

				// Supplying req.SymbolPrices overrides missing quote and resolves Case R-3 cleanly.
				resolved, _ := runConcentrationView(t, st, asOf, AssessHouseholdRiskRequest{
					AsOf:                      asOf,
					ExcludeDiversifiedSymbols: []string{"VTI"},
					SymbolPrices:              map[string]UnitPrice{"acme": mustUnitPrice(t, "150.00")},
				})
				if resolved.Status != RiskStatusReady || *resolved.EmployerEquityConcentrationBps != 3137 {
					t.Fatalf("SymbolPrices override failed: status=%q bps=%v", resolved.Status, resolved.EmployerEquityConcentrationBps)
				}
			})

			t.Run("missing_investment_balances_and_unitemized_accounts", func(t *testing.T) {
				h, st := openConcentrationTestHousehold(t, backend)
				ctx := t.Context()

				// Account 1: known positive balance with unitemized holdings -> informational diagnostic.
				_, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{
					Account: InvestmentAccount{
						ID:          "ira-unitemized",
						Name:        "Traditional IRA",
						Owners:      []string{"Alex"},
						Institution: "Schwab",
						Kind:        "traditional-ira",
						AsOf:        asOf,
						Balance:     KnownBalance(USDFromCents(20_000_000)), // $200,000.00
					},
				})
				if err != nil {
					t.Fatal(err)
				}
				// Verify informational diagnostic alone leaves status=ready.
				readyDiag, _ := runConcentrationView(t, st, asOf, AssessHouseholdRiskRequest{AsOf: asOf})
				if readyDiag.Status != RiskStatusReady {
					t.Fatalf("unitemized-only status = %q, want ready", readyDiag.Status)
				}
				if !reflect.DeepEqual(readyDiag.UnitemizedAccountIDs, []string{"ira-unitemized"}) {
					t.Fatalf("unitemizedAccountIds = %v, want [ira-unitemized]", readyDiag.UnitemizedAccountIDs)
				}
				if len(readyDiag.Diagnostics) != 1 || readyDiag.Diagnostics[0].Code != "unitemized_investment_accounts" || readyDiag.Diagnostics[0].Severity != RiskSeverityInfo {
					t.Fatalf("unitemized diagnostics = %+v", readyDiag.Diagnostics)
				}

				// Account 2: unknown balance with AsOf set.
				_, err = h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{
					Account: InvestmentAccount{
						ID:          "brokerage-unknown-dated",
						Name:        "Unknown Dated Brokerage",
						Owners:      []string{"Alex"},
						Institution: "Fidelity",
						Kind:        "brokerage",
						AsOf:        asOf,
						Balance:     Balance{},
					},
				})
				if err != nil {
					t.Fatal(err)
				}
				// Account 3: unknown balance with empty AsOf.
				_, err = h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{
					Account: InvestmentAccount{
						ID:          "brokerage-unknown-undated",
						Name:        "Unknown Undated Brokerage",
						Owners:      []string{"Alex"},
						Institution: "Fidelity",
						Kind:        "brokerage",
						Balance:     Balance{},
					},
				})
				if err != nil {
					t.Fatal(err)
				}

				incDiag, _ := runConcentrationView(t, st, asOf, AssessHouseholdRiskRequest{AsOf: asOf})
				if incDiag.Status != RiskStatusIncomplete {
					t.Fatalf("status = %q, want incomplete", incDiag.Status)
				}
				if _, known := incDiag.TotalBrokerageAssetsUSD.Value(); known {
					t.Fatalf("totalBrokerageAssetsUsd must be unknown, got %+v", incDiag.TotalBrokerageAssetsUSD)
				}
				if incDiag.KnownBrokerageAssetsUSD != USDFromCents(20_000_000) {
					t.Fatalf("knownBrokerageAssetsUsd = %s, want $200,000.00", incDiag.KnownBrokerageAssetsUSD)
				}
				wantMissing := []string{"brokerage-unknown-dated", "brokerage-unknown-undated"}
				if !reflect.DeepEqual(incDiag.MissingBalanceAccountIDs, wantMissing) {
					t.Fatalf("missingBalanceAccountIds = %v, want %v", incDiag.MissingBalanceAccountIDs, wantMissing)
				}
				if len(incDiag.Diagnostics) != 3 {
					t.Fatalf("expected 3 diagnostics (2 missing + 1 unitemized), got %+v", incDiag.Diagnostics)
				}
			})

			t.Run("underwater_iso_observable_zero_espp_excluded_and_tie_break", func(t *testing.T) {
				h, st := openConcentrationTestHousehold(t, backend)
				ctx := t.Context()

				// Two holdings with identical value ($50,000.00 each) to verify deterministic ascending symbol tie-break.
				_, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{
					Account: InvestmentAccount{
						ID:          "brok-tie",
						Name:        "Tie Brokerage",
						Owners:      []string{"Alex"},
						Institution: "Vanguard",
						Kind:        "brokerage",
						AsOf:        asOf,
						Balance:     KnownBalance(USDFromCents(10_000_000)),
						Holdings: []InvestmentHolding{
							{Name: "Zeta", Symbol: "ZETA", Value: USDFromCents(5_000_000)},
							{Name: "Alpha", Symbol: "ALPH", Value: USDFromCents(5_000_000)},
						},
					},
				})
				if err != nil {
					t.Fatal(err)
				}

				// Underwater ISO on UWCO with no brokerage holdings -> observable $0.00 and 0 bps.
				strike250 := mustUnitPrice(t, "250.00")
				_, err = h.SaveEquityGrant(ctx, SaveEquityGrantRequest{
					Grant: EquityGrant{
						ID:             "uw-iso",
						Kind:           "iso",
						Symbol:         "UWCO",
						Owner:          "Alex",
						GrantDate:      "2025-01-01",
						TotalShares:    WholeShares(500),
						StrikePrice:    &strike250,
						ExpirationDate: "2035-01-01",
					},
				})
				if err != nil {
					t.Fatal(err)
				}

				// Expired ISO (expirationDate < asOf) -> ignored without requiring quote.
				strike10 := mustUnitPrice(t, "10.00")
				_, err = h.SaveEquityGrant(ctx, SaveEquityGrantRequest{
					Grant: EquityGrant{
						ID:             "exp-iso",
						Kind:           "iso",
						Symbol:         "EXPD",
						Owner:          "Alex",
						GrantDate:      "2016-01-01",
						TotalShares:    WholeShares(1000),
						StrikePrice:    &strike10,
						ExpirationDate: "2026-06-14",
					},
				})
				if err != nil {
					t.Fatal(err)
				}

				// Purchased ESPP (purchaseDate <= asOf) -> excluded from grant add-on, counted in settledGrantSharesExcluded.
				fmv := mustUnitPrice(t, "100.00")
				purchasePx := mustUnitPrice(t, "85.00")
				disc := 1500
				lookback := true
				_, err = h.SaveEquityGrant(ctx, SaveEquityGrantRequest{
					Grant: EquityGrant{
						ID:            "espp-1",
						Kind:          "espp",
						Symbol:        "UWCO",
						Owner:         "Alex",
						GrantDate:     "2025-07-01",
						PurchaseDate:  "2025-12-31",
						TotalShares:   WholeShares(250),
						OfferingFMV:   &fmv,
						PurchaseFMV:   &fmv,
						PurchasePrice: &purchasePx,
						DiscountBps:   &disc,
						Lookback:      &lookback,
					},
				})
				if err != nil {
					t.Fatal(err)
				}

				got, _ := runConcentrationView(t, st, asOf, AssessHouseholdRiskRequest{
					AsOf:                      asOf,
					ExcludeDiversifiedSymbols: []string{"ALPH", "ZETA"},
					SymbolPrices:              map[string]UnitPrice{"UWCO": mustUnitPrice(t, "150.00")},
				})
				if got.Status != RiskStatusReady {
					t.Fatalf("status = %q, want ready", got.Status)
				}
				if got.SettledGrantSharesExcluded != WholeShares(250) {
					t.Fatalf("settledGrantSharesExcluded = %s, want 250", got.SettledGrantSharesExcluded)
				}
				if got.TotalEmployerGrantExposureUSD != KnownBalance(USDFromCents(0)) {
					t.Fatalf("totalEmployerGrantExposureUsd = %+v, want known $0.00", got.TotalEmployerGrantExposureUSD)
				}
				if len(got.Positions) != 3 {
					t.Fatalf("len(positions) = %d, want 3 (%+v)", len(got.Positions), got.Positions)
				}
				// Order: ALPH ($50k), ZETA ($50k), UWCO ($0).
				if got.Positions[0].Symbol != "ALPH" || got.Positions[1].Symbol != "ZETA" || got.Positions[2].Symbol != "UWCO" {
					t.Fatalf("position order = [%s %s %s], want [ALPH ZETA UWCO]",
						got.Positions[0].Symbol, got.Positions[1].Symbol, got.Positions[2].Symbol)
				}
				uw := got.Positions[2]
				if uw.GrantValueUSD != USDFromCents(0) || uw.CombinedValueUSD != USDFromCents(0) ||
					uw.ConcentrationBps == nil || *uw.ConcentrationBps != 0 || !uw.IsEmployerEquity {
					t.Fatalf("underwater ISO position = %+v, want observable $0.00 and 0 bps", uw)
				}
			})

			t.Run("empty_household_not_applicable", func(t *testing.T) {
				_, st := openConcentrationTestHousehold(t, backend)
				got, diags := runConcentrationView(t, st, asOf, AssessHouseholdRiskRequest{AsOf: asOf})
				if got.Status != RiskStatusNotApplicable {
					t.Fatalf("status = %q, want not_applicable", got.Status)
				}
				if got.TotalPortfolioDenominatorUSD != KnownBalance(USDFromCents(0)) {
					t.Fatalf("denominator = %+v, want known $0.00", got.TotalPortfolioDenominatorUSD)
				}
				if got.EmployerEquityConcentrationBps != nil {
					t.Fatalf("employerEquityConcentrationBps = %v, want nil", got.EmployerEquityConcentrationBps)
				}
				if got.Positions == nil || len(got.Positions) != 0 {
					t.Fatalf("positions = %#v, want empty non-nil slice", got.Positions)
				}
				if diags == nil || len(diags) != 0 {
					t.Fatalf("diags = %#v, want empty non-nil slice", diags)
				}
			})
		})
	}
}

func findConcentrationPosition(t *testing.T, positions []ConcentrationPosition, symbol string) ConcentrationPosition {
	t.Helper()
	for _, p := range positions {
		if p.Symbol == symbol {
			return p
		}
	}
	t.Fatalf("symbol %q not found in positions %+v", symbol, positions)
	return ConcentrationPosition{}
}
