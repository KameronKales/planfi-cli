package planning

import (
	"encoding/json"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/internal/storage"
)

func openUmbrellaLifeTestHousehold(t *testing.T, backend string) (*Household, household.Store) {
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
		path := filepath.Join(t.TempDir(), "umbrella_life.sqlite")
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

type umbrellaLifeViewSnapshot struct {
	PolicySummary RiskPolicyInventorySummary `json:"policySummary"`
	Umbrella      UmbrellaRiskDiagnostic     `json:"umbrella"`
	UmbrellaDiags []RiskDiagnostic           `json:"umbrellaDiags"`
	Life          LifeCoverageDiagnostic     `json:"life"`
	LifeDiags     []RiskDiagnostic           `json:"lifeDiags"`
}

func runUmbrellaLifeView(
	t *testing.T,
	st household.Store,
	asOf string,
	req AssessHouseholdRiskRequest,
) umbrellaLifeViewSnapshot {
	t.Helper()
	ctx := t.Context()
	var out umbrellaLifeViewSnapshot
	err := st.View(ctx, func(tx household.Reader) error {
		allAsOf, active, summary, err := loadRiskPoliciesAsOfTx(tx, asOf)
		if err != nil {
			return err
		}
		currencyReport, budgetPlan, err := buildRiskCurrencyReportTx(ctx, tx, asOf)
		if err != nil {
			return err
		}
		umb, umbDiags, err := assessHouseholdUmbrella(tx, asOf, req, active, currencyReport)
		if err != nil {
			return err
		}
		life, lifeDiags, err := assessHouseholdLifeAndExpiry(asOf, req, allAsOf, budgetPlan)
		if err != nil {
			return err
		}
		out = umbrellaLifeViewSnapshot{
			PolicySummary: summary,
			Umbrella:      umb,
			UmbrellaDiags: umbDiags,
			Life:          life,
			LifeDiags:     lifeDiags,
		}
		return nil
	})
	if err != nil {
		t.Fatalf("runUmbrellaLifeView(%s): %v", asOf, err)
	}
	return out
}

func mustSaveRiskPerson(t *testing.T, h *Household, id, name string) {
	t.Helper()
	if _, err := h.SaveHouseholdEntity(t.Context(), SaveHouseholdEntityRequest{
		Payload: HouseholdEntity{
			ID:          id,
			Kind:        HouseholdEntityPerson,
			DisplayName: name,
		},
		EffectiveAt: "2020-01-01",
	}); err != nil {
		t.Fatalf("SaveHouseholdEntity(%s): %v", id, err)
	}
}

func riskDiagCodes(diags []RiskDiagnostic) []string {
	out := make([]string, len(diags))
	for i, d := range diags {
		out[i] = d.Code
	}
	return out
}

func assertKnownUSD(t *testing.T, label string, b Balance, wantCents int64) {
	t.Helper()
	v, ok := b.Value()
	if !ok {
		t.Fatalf("%s = unknown, want known %s", label, USDFromCents(wantCents).String())
	}
	if v.Cents() != wantCents {
		t.Fatalf("%s = %s (%d cents), want %s (%d cents)", label, v.String(), v.Cents(), USDFromCents(wantCents).String(), wantCents)
	}
}

func assertUnknownBalance(t *testing.T, label string, b Balance) {
	t.Helper()
	if v, ok := b.Value(); ok {
		t.Fatalf("%s = known %s, want unknown", label, v.String())
	}
}

func riskIntPtr(v int) *int {
	return &v
}

func TestHouseholdRiskCalendarAndStepMath(t *testing.T) {
	t.Parallel()

	dateCases := []struct {
		asOf   string
		months int
		want   string
	}{
		{"2026-06-15", 24, "2028-06-15"},
		{"2024-02-29", 24, "2026-02-28"},
		{"2024-02-29", 48, "2028-02-29"},
		{"2026-01-31", 1, "2026-02-28"},
		{"2026-03-31", 1, "2026-04-30"},
		{"2026-12-31", 2, "2027-02-28"},
		{"2026-06-15", 120, "2036-06-15"},
	}
	for _, tc := range dateCases {
		got, err := addCalendarMonthsClamped(tc.asOf, tc.months)
		if err != nil {
			t.Fatalf("addCalendarMonthsClamped(%s, %d): %v", tc.asOf, tc.months, err)
		}
		if got != tc.want {
			t.Fatalf("addCalendarMonthsClamped(%s, %d) = %s, want %s", tc.asOf, tc.months, got, tc.want)
		}
	}

	dayCases := []struct {
		from, to string
		want     int
	}{
		{"2026-06-15", "2026-06-14", -1},
		{"2026-06-15", "2026-06-15", 0},
		{"2026-06-15", "2028-06-15", 731},
		{"2026-06-15", "2028-06-16", 732},
		{"2024-02-29", "2026-02-28", 730},
		{"2024-02-29", "2026-03-01", 731},
		{"1900-01-01", "2199-12-31", 109572},
	}
	for _, tc := range dayCases {
		got, err := civilDaysBetween(tc.from, tc.to)
		if err != nil {
			t.Fatalf("civilDaysBetween(%s, %s): %v", tc.from, tc.to, err)
		}
		if got != tc.want {
			t.Fatalf("civilDaysBetween(%s, %s) = %d, want %d", tc.from, tc.to, got, tc.want)
		}
	}

	stepCases := []struct {
		amount, step, want int64
	}{
		{0, 100_000_000, 0},
		{1, 100_000_000, 100_000_000},
		{100_000_000, 100_000_000, 100_000_000},
		{100_000_001, 100_000_000, 200_000_000},
		{145_000_025, 100_000_000, 200_000_000},
		{145_000_025, 50_000_000, 150_000_000},
	}
	for _, tc := range stepCases {
		got, err := ceilCentsToStep(tc.amount, tc.step)
		if err != nil {
			t.Fatalf("ceilCentsToStep(%d, %d): %v", tc.amount, tc.step, err)
		}
		if got != tc.want {
			t.Fatalf("ceilCentsToStep(%d, %d) = %d, want %d", tc.amount, tc.step, got, tc.want)
		}
	}
}

func TestHouseholdRiskPolicySummaryBiTemporal(t *testing.T) {
	t.Parallel()

	backends := []string{"memory", "sqlite"}
	var snapshots [][]byte

	for _, backend := range backends {
		t.Run(backend, func(t *testing.T) {
			h, st := openUmbrellaLifeTestHousehold(t, backend)
			ctx := t.Context()

			mustSaveRiskPerson(t, h, "alex", "Alex Rivera")

			// Recurring expense linked to one portable policy.
			if _, err := h.SaveEntry(ctx, Entry{
				ID:        "term-prem",
				Name:      "Term Life Premium",
				Kind:      "expense",
				Amount:    USDFromCents(240_000), // $2,400.00/yr
				Frequency: Annual,
				StartDate: "2025-01-01",
			}, ""); err != nil {
				t.Fatalf("SaveEntry(term-prem): %v", err)
			}

			// 1. Active portable linked policy ($2,400.00/yr), updated later on 2026-07-01 to $2,600.00/yr.
			envPort, err := h.SaveInsurancePolicy(ctx, SaveInsurancePolicyRequest{
				Payload: InsurancePolicy{
					ID:                "term-port",
					Kind:              InsurancePolicyTermLife,
					Carrier:           "Acme Life",
					PolicyNumber:      "TL-1001",
					EmployerSponsored: false,
					InsuredEntityID:   "alex",
					OwnerEntityID:     "alex",
					LinkedExpenseID:   "term-prem",
					CoverageAmount:    USDFromCents(100_000_000),
					Deductible:        USDFromCents(0),
					AnnualPremium:     USDFromCents(240_000),
					RenewalDate:       "2026-01-01",
					TermEndDate:       "2030-06-15",
				},
				EffectiveAt: "2026-01-01",
			})
			if err != nil {
				t.Fatalf("SaveInsurancePolicy(term-port): %v", err)
			}
			updatedPort := envPort.Payload
			updatedPort.AnnualPremium = USDFromCents(260_000)
			if _, err := h.SaveInsurancePolicy(ctx, SaveInsurancePolicyRequest{
				Payload:          updatedPort,
				EffectiveAt:      "2026-07-01",
				ExpectedRevision: envPort.Revision,
			}); err != nil {
				t.Fatalf("SaveInsurancePolicy(term-port update): %v", err)
			}

			// 2. Active portable unlinked policy ($650.25/yr).
			if _, err := h.SaveInsurancePolicy(ctx, SaveInsurancePolicyRequest{
				Payload: InsurancePolicy{
					ID:                "umb-port",
					Kind:              InsurancePolicyUmbrella,
					Carrier:           "Beacon Mutual",
					PolicyNumber:      "UM-2001",
					EmployerSponsored: false,
					InsuredEntityID:   "alex",
					OwnerEntityID:     "alex",
					CoverageAmount:    USDFromCents(100_000_000),
					Deductible:        USDFromCents(0),
					AnnualPremium:     USDFromCents(65_025),
					RenewalDate:       "2026-01-01",
				},
				EffectiveAt: "2026-01-01",
			}); err != nil {
				t.Fatalf("SaveInsurancePolicy(umb-port): %v", err)
			}

			// 3. Active employer-sponsored unlinked policy ($120.50/yr employee contribution).
			if _, err := h.SaveInsurancePolicy(ctx, SaveInsurancePolicyRequest{
				Payload: InsurancePolicy{
					ID:                "ltd-emp",
					Kind:              InsurancePolicyDisability,
					Carrier:           "Employer Group",
					PolicyNumber:      "LTD-3001",
					EmployerSponsored: true,
					InsuredEntityID:   "alex",
					OwnerEntityID:     "alex",
					CoverageAmount:    USDFromCents(9_600_000),
					Deductible:        USDFromCents(0),
					AnnualPremium:     USDFromCents(12_050),
					RenewalDate:       "2026-01-01",
				},
				EffectiveAt: "2026-01-01",
			}); err != nil {
				t.Fatalf("SaveInsurancePolicy(ltd-emp): %v", err)
			}

			// 4. Expired term-life policy (termEndDate 2026-06-14 < 2026-06-15).
			if _, err := h.SaveInsurancePolicy(ctx, SaveInsurancePolicyRequest{
				Payload: InsurancePolicy{
					ID:                "term-exp",
					Kind:              InsurancePolicyTermLife,
					Carrier:           "Legacy Term",
					PolicyNumber:      "TL-0999",
					EmployerSponsored: false,
					InsuredEntityID:   "alex",
					OwnerEntityID:     "alex",
					CoverageAmount:    USDFromCents(50_000_000),
					Deductible:        USDFromCents(0),
					AnnualPremium:     USDFromCents(99_900),
					RenewalDate:       "2025-06-14",
					TermEndDate:       "2026-06-14",
				},
				EffectiveAt: "2025-06-14",
			}); err != nil {
				t.Fatalf("SaveInsurancePolicy(term-exp): %v", err)
			}

			// 5. Future-effective policy (2026-06-16 > 2026-06-15) must be invisible as of 2026-06-15.
			if _, err := h.SaveInsurancePolicy(ctx, SaveInsurancePolicyRequest{
				Payload: InsurancePolicy{
					ID:                "auto-future",
					Kind:              InsurancePolicyAuto,
					Carrier:           "Future Auto",
					PolicyNumber:      "AU-4001",
					EmployerSponsored: false,
					InsuredEntityID:   "alex",
					OwnerEntityID:     "alex",
					CoverageAmount:    USDFromCents(50_000_000),
					Deductible:        USDFromCents(100_000),
					AnnualPremium:     USDFromCents(180_000),
					RenewalDate:       "2026-06-16",
				},
				EffectiveAt: "2026-06-16",
			}); err != nil {
				t.Fatalf("SaveInsurancePolicy(auto-future): %v", err)
			}

			// 6. Policy archived on 2026-06-10 (tombstoned <= 2026-06-15) must be excluded.
			envArchBefore, err := h.SaveInsurancePolicy(ctx, SaveInsurancePolicyRequest{
				Payload: InsurancePolicy{
					ID:                "home-arch-before",
					Kind:              InsurancePolicyHome,
					Carrier:           "Old Home",
					PolicyNumber:      "HM-5001",
					EmployerSponsored: false,
					InsuredEntityID:   "alex",
					OwnerEntityID:     "alex",
					CoverageAmount:    USDFromCents(45_000_000),
					Deductible:        USDFromCents(250_000),
					AnnualPremium:     USDFromCents(200_000),
					RenewalDate:       "2026-01-01",
				},
				EffectiveAt: "2026-01-01",
			})
			if err != nil {
				t.Fatalf("SaveInsurancePolicy(home-arch-before): %v", err)
			}
			if _, err := h.ArchiveInsurancePolicy(ctx, ArchiveInsurancePolicyRequest{
				ID:               "home-arch-before",
				EffectiveAt:      "2026-06-10",
				ExpectedRevision: envArchBefore.Revision,
			}); err != nil {
				t.Fatalf("ArchiveInsurancePolicy(home-arch-before): %v", err)
			}

			// 7. Policy archived AFTER asOf (2026-06-20 > 2026-06-15) MUST still appear as of 2026-06-15.
			envArchAfter, err := h.SaveInsurancePolicy(ctx, SaveInsurancePolicyRequest{
				Payload: InsurancePolicy{
					ID:                "home-arch-after",
					Kind:              InsurancePolicyHome,
					Carrier:           "Current Home",
					PolicyNumber:      "HM-5002",
					EmployerSponsored: false,
					InsuredEntityID:   "alex",
					OwnerEntityID:     "alex",
					CoverageAmount:    USDFromCents(50_000_000),
					Deductible:        USDFromCents(250_000),
					AnnualPremium:     USDFromCents(150_000),
					RenewalDate:       "2026-01-01",
				},
				EffectiveAt: "2026-01-01",
			})
			if err != nil {
				t.Fatalf("SaveInsurancePolicy(home-arch-after): %v", err)
			}
			if _, err := h.ArchiveInsurancePolicy(ctx, ArchiveInsurancePolicyRequest{
				ID:               "home-arch-after",
				EffectiveAt:      "2026-06-20",
				ExpectedRevision: envArchAfter.Revision,
			}); err != nil {
				t.Fatalf("ArchiveInsurancePolicy(home-arch-after): %v", err)
			}

			var summaryJune15, summaryJuly01 RiskPolicyInventorySummary
			var activeIDsJune15 []string
			if err := st.View(ctx, func(tx household.Reader) error {
				_, active, sum, err := loadRiskPoliciesAsOfTx(tx, "2026-06-15")
				if err != nil {
					return err
				}
				summaryJune15 = sum
				for _, p := range active {
					activeIDsJune15 = append(activeIDsJune15, p.ID)
				}
				_, _, sum2, err := loadRiskPoliciesAsOfTx(tx, "2026-07-01")
				if err != nil {
					return err
				}
				summaryJuly01 = sum2
				return nil
			}); err != nil {
				t.Fatalf("View: %v", err)
			}

			// As of 2026-06-15: active = [home-arch-after, ltd-emp, term-port (rev1 $2,400), umb-port]; expired = [term-exp].
			wantIDs := []string{"home-arch-after", "ltd-emp", "term-port", "umb-port"}
			if !reflect.DeepEqual(activeIDsJune15, wantIDs) {
				t.Fatalf("activeIDsJune15 = %v, want %v", activeIDsJune15, wantIDs)
			}
			wantJune15 := RiskPolicyInventorySummary{
				ActivePolicyCount:                4,
				PortablePolicyCount:              3,
				EmployerSponsoredPolicyCount:     1,
				ExpiredPolicyCount:               1,
				TotalAnnualPremiumUSD:            USDFromCents(240_000 + 65_025 + 12_050 + 150_000), // $4,670.75
				LinkedAnnualPremiumUSD:           USDFromCents(240_000),                             // $2,400.00
				UnlinkedPortableAnnualPremiumUSD: USDFromCents(65_025 + 150_000),                    // $2,150.25
			}
			if !reflect.DeepEqual(summaryJune15, wantJune15) {
				t.Fatalf("summaryJune15 = %+v, want %+v", summaryJune15, wantJune15)
			}

			// As of 2026-07-01: home-arch-after tombstoned, auto-future active ($1,800), term-port rev2 ($2,600).
			wantJuly01 := RiskPolicyInventorySummary{
				ActivePolicyCount:                4,
				PortablePolicyCount:              3,
				EmployerSponsoredPolicyCount:     1,
				ExpiredPolicyCount:               1,
				TotalAnnualPremiumUSD:            USDFromCents(260_000 + 65_025 + 12_050 + 180_000), // $5,170.75
				LinkedAnnualPremiumUSD:           USDFromCents(260_000),                             // $2,600.00
				UnlinkedPortableAnnualPremiumUSD: USDFromCents(65_025 + 180_000),                    // $2,450.25
			}
			if !reflect.DeepEqual(summaryJuly01, wantJuly01) {
				t.Fatalf("summaryJuly01 = %+v, want %+v", summaryJuly01, wantJuly01)
			}

			raw, err := json.Marshal([]RiskPolicyInventorySummary{summaryJune15, summaryJuly01})
			if err != nil {
				t.Fatal(err)
			}
			snapshots = append(snapshots, raw)
		})
	}

	if len(snapshots) == 2 && string(snapshots[0]) != string(snapshots[1]) {
		t.Fatalf("memory vs sqlite mismatch:\nmemory: %s\nsqlite: %s", snapshots[0], snapshots[1])
	}
}

func TestHouseholdRiskUmbrellaCaseR1(t *testing.T) {
	t.Parallel()

	const asOf = "2026-06-15"
	backends := []string{"memory", "sqlite"}
	var parityJSON [][]byte

	for _, backend := range backends {
		t.Run(backend, func(t *testing.T) {
			h, st := openUmbrellaLifeTestHousehold(t, backend)
			ctx := t.Context()

			mustSaveRiskPerson(t, h, "alex", "Alex Rivera")

			// Case R-1 canonical setup:
			// Opening cash $50,000.25 + Brokerage $1,200,000.00 + OtherAsset $100,000.00 - Mortgage $400,000.00
			// = $950,000.25 known financial net worth; plus RealEstateProperty main-home (purchasePrice $450,000.00).
			if _, err := h.SetOpeningCash(ctx, "2026-06-01", USDFromCents(5_000_025), ""); err != nil {
				t.Fatalf("SetOpeningCash: %v", err)
			}
			if _, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{
				Account: InvestmentAccount{
					ID:          "taxable",
					Name:        "Taxable Brokerage",
					Owners:      []string{"Alex Rivera"},
					Institution: "Vanguard",
					Kind:        "brokerage",
					Balance:     KnownBalance(USDFromCents(120_000_000)),
					AsOf:        "2026-06-10",
				},
			}); err != nil {
				t.Fatalf("SaveInvestmentAccount: %v", err)
			}
			if _, err := h.SaveOtherAsset(ctx, SaveOtherAssetRequest{
				Payload: OtherAsset{
					ID:           "private-eq",
					Kind:         OtherAssetPrivateBusiness,
					Name:         "Private Equity Stake",
					ValuationUSD: usdPtr(10_000_000),
					ValuedAsOf:   "2026-06-01",
				},
				EffectiveAt: "2026-06-01",
			}); err != nil {
				t.Fatalf("SaveOtherAsset: %v", err)
			}
			if _, err := h.SaveLenderLoan(ctx, LenderLoan{
				ID:        "home-mortgage",
				Date:      "2022-05-01",
				Principal: USDFromCents(40_000_000),
			}); err != nil {
				t.Fatalf("SaveLenderLoan: %v", err)
			}
			if _, err := h.SaveRealEstateProperty(ctx, SaveRealEstatePropertyRequest{
				Property: RealEstateProperty{
					ID:                        "main-home",
					Name:                      "Main Residence",
					Kind:                      "primary_residence",
					Owner:                     "Alex Rivera",
					PurchaseDate:              "2022-05-01",
					PurchasePrice:             USDFromCents(45_000_000), // MUST NEVER be substituted
					PrimaryResidenceStartDate: "2022-05-01",
					PrimaryResidenceEndDate:   "2052-05-01",
					LenderLoanID:              "home-mortgage",
				},
			}); err != nil {
				t.Fatalf("SaveRealEstateProperty: %v", err)
			}

			umbEnv, err := h.SaveInsurancePolicy(ctx, SaveInsurancePolicyRequest{
				Payload: InsurancePolicy{
					ID:                "umb-1",
					Kind:              InsurancePolicyUmbrella,
					Carrier:           "Beacon Mutual",
					PolicyNumber:      "UM-1001",
					EmployerSponsored: false,
					InsuredEntityID:   "alex",
					OwnerEntityID:     "alex",
					CoverageAmount:    USDFromCents(100_000_000), // $1,000,000.00
					Deductible:        USDFromCents(0),
					AnnualPremium:     USDFromCents(45_000),
					RenewalDate:       "2026-01-01",
				},
				EffectiveAt: "2026-01-01",
			})
			if err != nil {
				t.Fatalf("SaveInsurancePolicy(umb-1): %v", err)
			}

			// R-1(a): Omit RealEstateMarketValues -> status=incomplete, knownNetWorthUsd=$950,000.25, never purchasePrice.
			snapA := runUmbrellaLifeView(t, st, asOf, AssessHouseholdRiskRequest{AsOf: asOf})
			uA := snapA.Umbrella
			if uA.Status != RiskStatusIncomplete {
				t.Fatalf("R-1(a) status = %q, want %q", uA.Status, RiskStatusIncomplete)
			}
			assertUnknownBalance(t, "R-1(a) netWorthUsd", uA.NetWorthUSD)
			if uA.KnownNetWorthUSD.Cents() != 95_000_025 {
				t.Fatalf("R-1(a) knownNetWorthUsd = %s, want $950,000.25", uA.KnownNetWorthUSD.String())
			}
			if !reflect.DeepEqual(uA.UnvaluedPropertyIDs, []string{"main-home"}) {
				t.Fatalf("R-1(a) unvaluedPropertyIds = %v, want [main-home]", uA.UnvaluedPropertyIDs)
			}
			if !reflect.DeepEqual(riskDiagCodes(uA.Diagnostics), []string{"missing_real_estate_valuation"}) {
				t.Fatalf("R-1(a) diag codes = %v, want [missing_real_estate_valuation]", riskDiagCodes(uA.Diagnostics))
			}
			if uA.Diagnostics[0].SubjectRef != "property:main-home" {
				t.Fatalf("R-1(a) subjectRef = %q, want property:main-home", uA.Diagnostics[0].SubjectRef)
			}
			assertUnknownBalance(t, "R-1(a) recommendedCoverageUsd", uA.RecommendedCoverageUSD)
			assertUnknownBalance(t, "R-1(a) rawNetWorthGapUsd", uA.RawNetWorthGapUSD)
			assertUnknownBalance(t, "R-1(a) recommendedGapUsd", uA.RecommendedGapUSD)
			if uA.CoverageRatioBps != nil {
				t.Fatalf("R-1(a) coverageRatioBps = %d, want nil", *uA.CoverageRatioBps)
			}
			if uA.UmbrellaCoverageUSD.Cents() != 100_000_000 || uA.PortableUmbrellaCoverageUSD.Cents() != 100_000_000 || uA.EmployerSponsoredUmbrellaCoverageUSD.Cents() != 0 {
				t.Fatalf("R-1(a) umbrella coverage split = total:%s port:%s emp:%s", uA.UmbrellaCoverageUSD, uA.PortableUmbrellaCoverageUSD, uA.EmployerSponsoredUmbrellaCoverageUSD)
			}

			// R-1(b): Supply main-home = $500,000.00 -> netWorth=$1,450,000.25, rawGap=$450,000.25, rec=$2M, recGap=$1M, 6897 bps.
			reqB := AssessHouseholdRiskRequest{
				AsOf:                   asOf,
				RealEstateMarketValues: map[string]USD{"main-home": USDFromCents(50_000_000)},
			}
			snapB := runUmbrellaLifeView(t, st, asOf, reqB)
			uB := snapB.Umbrella
			if uB.Status != RiskStatusReady {
				t.Fatalf("R-1(b) status = %q, want %q", uB.Status, RiskStatusReady)
			}
			assertKnownUSD(t, "R-1(b) netWorthUsd", uB.NetWorthUSD, 145_000_025)
			if uB.KnownNetWorthUSD.Cents() != 145_000_025 {
				t.Fatalf("R-1(b) knownNetWorthUsd = %s, want $1,450,000.25", uB.KnownNetWorthUSD)
			}
			assertKnownUSD(t, "R-1(b) rawNetWorthGapUsd", uB.RawNetWorthGapUSD, 45_000_025)
			assertKnownUSD(t, "R-1(b) recommendedCoverageUsd", uB.RecommendedCoverageUSD, 200_000_000)
			assertKnownUSD(t, "R-1(b) recommendedGapUsd", uB.RecommendedGapUSD, 100_000_000)
			if uB.CoverageRatioBps == nil || *uB.CoverageRatioBps != 6897 {
				t.Fatalf("R-1(b) coverageRatioBps = %v, want 6897", uB.CoverageRatioBps)
			}
			if !reflect.DeepEqual(riskDiagCodes(uB.Diagnostics), []string{"umbrella_liability_gap"}) {
				t.Fatalf("R-1(b) diag codes = %v, want [umbrella_liability_gap]", riskDiagCodes(uB.Diagnostics))
			}

			// R-1(c1): Upgrade umb-1 to $1,450,000.25 -> rawGap=$0.00, recommendedGap=$549,999.75, 10000 bps.
			pC1 := umbEnv.Payload
			pC1.CoverageAmount = USDFromCents(145_000_025)
			umbEnv, err = h.SaveInsurancePolicy(ctx, SaveInsurancePolicyRequest{
				Payload:          pC1,
				EffectiveAt:      "2026-06-15",
				ExpectedRevision: umbEnv.Revision,
			})
			if err != nil {
				t.Fatalf("SaveInsurancePolicy(c1): %v", err)
			}
			snapC1 := runUmbrellaLifeView(t, st, asOf, reqB)
			uC1 := snapC1.Umbrella
			assertKnownUSD(t, "R-1(c1) rawNetWorthGapUsd", uC1.RawNetWorthGapUSD, 0)
			assertKnownUSD(t, "R-1(c1) recommendedGapUsd", uC1.RecommendedGapUSD, 54_999_975)
			if uC1.CoverageRatioBps == nil || *uC1.CoverageRatioBps != 10000 {
				t.Fatalf("R-1(c1) coverageRatioBps = %v, want 10000", uC1.CoverageRatioBps)
			}
			if !reflect.DeepEqual(riskDiagCodes(uC1.Diagnostics), []string{"umbrella_liability_gap"}) {
				t.Fatalf("R-1(c1) diag codes = %v, want [umbrella_liability_gap]", riskDiagCodes(uC1.Diagnostics))
			}

			// R-1(c2): Upgrade umb-1 to $2,000,000.00 -> both gaps $0.00, 13793 bps, zero diagnostics.
			pC2 := umbEnv.Payload
			pC2.CoverageAmount = USDFromCents(200_000_000)
			if _, err := h.SaveInsurancePolicy(ctx, SaveInsurancePolicyRequest{
				Payload:          pC2,
				EffectiveAt:      "2026-06-15",
				ExpectedRevision: umbEnv.Revision,
			}); err != nil {
				t.Fatalf("SaveInsurancePolicy(c2): %v", err)
			}
			snapC2 := runUmbrellaLifeView(t, st, asOf, reqB)
			uC2 := snapC2.Umbrella
			assertKnownUSD(t, "R-1(c2) rawNetWorthGapUsd", uC2.RawNetWorthGapUSD, 0)
			assertKnownUSD(t, "R-1(c2) recommendedGapUsd", uC2.RecommendedGapUSD, 0)
			if uC2.CoverageRatioBps == nil || *uC2.CoverageRatioBps != 13793 {
				t.Fatalf("R-1(c2) coverageRatioBps = %v, want 13793", uC2.CoverageRatioBps)
			}
			if len(uC2.Diagnostics) != 0 {
				t.Fatalf("R-1(c2) diagnostics = %+v, want empty", uC2.Diagnostics)
			}

			raw, err := json.Marshal([]UmbrellaRiskDiagnostic{uA, uB, uC1, uC2})
			if err != nil {
				t.Fatal(err)
			}
			parityJSON = append(parityJSON, raw)
		})
	}

	if len(parityJSON) == 2 && string(parityJSON[0]) != string(parityJSON[1]) {
		t.Fatalf("memory vs sqlite R-1 mismatch:\nmemory: %s\nsqlite: %s", parityJSON[0], parityJSON[1])
	}
}

func TestHouseholdRiskUmbrellaBoundariesAndIncompleteInputs(t *testing.T) {
	t.Parallel()

	const asOf = "2026-06-15"

	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			h, st := openUmbrellaLifeTestHousehold(t, backend)
			ctx := t.Context()

			mustSaveRiskPerson(t, h, "alex", "Alex Rivera")

			// 1. Completely empty household -> status=incomplete, missing_net_worth_inputs.
			emptySnap := runUmbrellaLifeView(t, st, asOf, AssessHouseholdRiskRequest{AsOf: asOf})
			if emptySnap.Umbrella.Status != RiskStatusIncomplete {
				t.Fatalf("empty household status = %q, want incomplete", emptySnap.Umbrella.Status)
			}
			assertUnknownBalance(t, "empty netWorthUsd", emptySnap.Umbrella.NetWorthUSD)
			if !reflect.DeepEqual(riskDiagCodes(emptySnap.Umbrella.Diagnostics), []string{"missing_net_worth_inputs"}) {
				t.Fatalf("empty household diags = %v", riskDiagCodes(emptySnap.Umbrella.Diagnostics))
			}

			// 2. Negative net worth ($50k cash - $100k debt = -$50k) with NO umbrella -> status=not_applicable.
			if _, err := h.SetOpeningCash(ctx, "2026-06-01", USDFromCents(5_000_000), ""); err != nil {
				t.Fatalf("SetOpeningCash: %v", err)
			}
			if _, err := h.SaveLenderLoan(ctx, LenderLoan{
				ID:        "student-loan",
				Date:      "2024-01-01",
				Principal: USDFromCents(10_000_000),
			}); err != nil {
				t.Fatalf("SaveLenderLoan: %v", err)
			}
			negNoUmb := runUmbrellaLifeView(t, st, asOf, AssessHouseholdRiskRequest{AsOf: asOf})
			if negNoUmb.Umbrella.Status != RiskStatusNotApplicable {
				t.Fatalf("negative net worth without umbrella status = %q, want not_applicable", negNoUmb.Umbrella.Status)
			}
			assertKnownUSD(t, "negative netWorthUsd", negNoUmb.Umbrella.NetWorthUSD, -5_000_000)
			assertKnownUSD(t, "negative recommendedCoverageUsd", negNoUmb.Umbrella.RecommendedCoverageUSD, 0)
			assertKnownUSD(t, "negative rawNetWorthGapUsd", negNoUmb.Umbrella.RawNetWorthGapUSD, 0)
			assertKnownUSD(t, "negative recommendedGapUsd", negNoUmb.Umbrella.RecommendedGapUSD, 0)
			if negNoUmb.Umbrella.CoverageRatioBps != nil {
				t.Fatalf("negative net worth coverageRatioBps = %d, want nil", *negNoUmb.Umbrella.CoverageRatioBps)
			}
			if len(negNoUmb.Umbrella.Diagnostics) != 0 {
				t.Fatalf("negative net worth diagnostics = %+v, want empty", negNoUmb.Umbrella.Diagnostics)
			}

			// 3. Zero net worth via NetWorthOverrideUSD = $0.00 without umbrella -> status=not_applicable.
			zeroOverride := runUmbrellaLifeView(t, st, asOf, AssessHouseholdRiskRequest{
				AsOf:                asOf,
				NetWorthOverrideUSD: usdPtr(0),
			})
			if zeroOverride.Umbrella.Status != RiskStatusNotApplicable {
				t.Fatalf("zero override without umbrella status = %q, want not_applicable", zeroOverride.Umbrella.Status)
			}

			// 4. Positive net worth override ($1,000,000.01) with NO umbrella -> missing_umbrella_policy + umbrella_liability_gap, rec=$2M.
			posNoUmb := runUmbrellaLifeView(t, st, asOf, AssessHouseholdRiskRequest{
				AsOf:                asOf,
				NetWorthOverrideUSD: usdPtr(100_000_001),
			})
			if posNoUmb.Umbrella.Status != RiskStatusReady {
				t.Fatalf("positive no-umbrella status = %q, want ready", posNoUmb.Umbrella.Status)
			}
			assertKnownUSD(t, "posNoUmb recommendedCoverageUsd", posNoUmb.Umbrella.RecommendedCoverageUSD, 200_000_000)
			assertKnownUSD(t, "posNoUmb rawNetWorthGapUsd", posNoUmb.Umbrella.RawNetWorthGapUSD, 100_000_001)
			assertKnownUSD(t, "posNoUmb recommendedGapUsd", posNoUmb.Umbrella.RecommendedGapUSD, 200_000_000)
			if posNoUmb.Umbrella.CoverageRatioBps == nil || *posNoUmb.Umbrella.CoverageRatioBps != 0 {
				t.Fatalf("posNoUmb coverageRatioBps = %v, want 0", posNoUmb.Umbrella.CoverageRatioBps)
			}
			if !reflect.DeepEqual(riskDiagCodes(posNoUmb.Umbrella.Diagnostics), []string{"missing_umbrella_policy", "umbrella_liability_gap"}) {
				t.Fatalf("posNoUmb diags = %v, want [missing_umbrella_policy umbrella_liability_gap]", riskDiagCodes(posNoUmb.Umbrella.Diagnostics))
			}

			// 5. Add active portable + employer-sponsored umbrella policies and one expired umbrella policy.
			if _, err := h.SaveInsurancePolicy(ctx, SaveInsurancePolicyRequest{
				Payload: InsurancePolicy{
					ID:                "umb-port",
					Kind:              InsurancePolicyUmbrella,
					Carrier:           "Beacon",
					PolicyNumber:      "UP-1",
					EmployerSponsored: false,
					InsuredEntityID:   "alex",
					OwnerEntityID:     "alex",
					CoverageAmount:    USDFromCents(50_000_000),
					Deductible:        USDFromCents(0),
					AnnualPremium:     USDFromCents(30_000),
					RenewalDate:       "2026-01-01",
				},
				EffectiveAt: "2026-01-01",
			}); err != nil {
				t.Fatal(err)
			}
			if _, err := h.SaveInsurancePolicy(ctx, SaveInsurancePolicyRequest{
				Payload: InsurancePolicy{
					ID:                "umb-emp",
					Kind:              InsurancePolicyUmbrella,
					Carrier:           "Group Excess",
					PolicyNumber:      "UE-1",
					EmployerSponsored: true,
					InsuredEntityID:   "alex",
					OwnerEntityID:     "alex",
					CoverageAmount:    USDFromCents(50_000_000),
					Deductible:        USDFromCents(0),
					AnnualPremium:     USDFromCents(0),
					RenewalDate:       "2026-01-01",
				},
				EffectiveAt: "2026-01-01",
			}); err != nil {
				t.Fatal(err)
			}
			if _, err := h.SaveInsurancePolicy(ctx, SaveInsurancePolicyRequest{
				Payload: InsurancePolicy{
					ID:                "umb-exp",
					Kind:              InsurancePolicyUmbrella,
					Carrier:           "Expired Excess",
					PolicyNumber:      "UX-1",
					EmployerSponsored: false,
					InsuredEntityID:   "alex",
					OwnerEntityID:     "alex",
					CoverageAmount:    USDFromCents(500_000_000),
					Deductible:        USDFromCents(0),
					AnnualPremium:     USDFromCents(90_000),
					RenewalDate:       "2025-06-14",
					TermEndDate:       "2026-06-14",
				},
				EffectiveAt: "2025-06-14",
			}); err != nil {
				t.Fatal(err)
			}

			// Negative net worth WITH active umbrella -> status=ready (not not_applicable).
			negWithUmb := runUmbrellaLifeView(t, st, asOf, AssessHouseholdRiskRequest{AsOf: asOf})
			if negWithUmb.Umbrella.Status != RiskStatusReady {
				t.Fatalf("negative net worth with umbrella status = %q, want ready", negWithUmb.Umbrella.Status)
			}
			if negWithUmb.Umbrella.UmbrellaCoverageUSD.Cents() != 100_000_000 ||
				negWithUmb.Umbrella.PortableUmbrellaCoverageUSD.Cents() != 50_000_000 ||
				negWithUmb.Umbrella.EmployerSponsoredUmbrellaCoverageUSD.Cents() != 50_000_000 {
				t.Fatalf("umbrella split mismatch: %+v", negWithUmb.Umbrella)
			}

			// 6. Missing FX rate (EUR account without EUR->USD rate) & unvalued OtherAsset -> incomplete + missing_net_worth_inputs.
			if _, err := h.SaveCurrencyBudgetRecords(ctx, SaveCurrencyBudgetRecordsRequest{
				Accounts: []CurrencyAccount{{
					ID:      "eur-checking",
					Date:    "2026-01-01",
					Opening: CurrencyAmount{Currency: "EUR", Amount: "100000.00"},
				}},
			}); err != nil {
				t.Fatalf("SaveCurrencyBudgetRecords: %v", err)
			}
			if _, err := h.SaveOtherAsset(ctx, SaveOtherAssetRequest{
				Payload: OtherAsset{
					ID:   "unvalued-art",
					Kind: OtherAssetCollectible,
					Name: "Unvalued Art",
				},
				EffectiveAt: "2026-01-01",
			}); err != nil {
				t.Fatalf("SaveOtherAsset: %v", err)
			}
			missingFXSnap := runUmbrellaLifeView(t, st, asOf, AssessHouseholdRiskRequest{AsOf: asOf})
			if missingFXSnap.Umbrella.Status != RiskStatusIncomplete {
				t.Fatalf("missing FX status = %q, want incomplete", missingFXSnap.Umbrella.Status)
			}
			assertUnknownBalance(t, "missing FX netWorthUsd", missingFXSnap.Umbrella.NetWorthUSD)
			if len(missingFXSnap.Umbrella.Diagnostics) != 2 {
				t.Fatalf("missing FX diags = %+v, want 2 missing_net_worth_inputs", missingFXSnap.Umbrella.Diagnostics)
			}
			for _, d := range missingFXSnap.Umbrella.Diagnostics {
				if d.Code != "missing_net_worth_inputs" {
					t.Fatalf("unexpected diagnostic code %q", d.Code)
				}
			}

			// Supplying EUR->USD FX rate AND valuing the other asset resolves completeness even if ReportingCurrency is EUR.
			if _, err := h.SetReportingCurrency(ctx, ReportingCurrency{Currency: "EUR"}); err != nil {
				t.Fatalf("SetReportingCurrency(EUR): %v", err)
			}
			if _, err := h.SaveExchangeRates(ctx, SaveExchangeRatesRequest{
				Rates: []StatementQuote{{
					Date:          "2026-06-15",
					BaseCurrency:  "EUR",
					QuoteCurrency: "USD",
					Rate:          "1.10",
					Source:        "ecb",
				}},
			}); err != nil {
				t.Fatalf("SaveExchangeRates: %v", err)
			}
			artEnv, err := h.GetOtherAsset(ctx, "unvalued-art")
			if err != nil {
				t.Fatalf("GetOtherAsset: %v", err)
			}
			artPayload := artEnv.Payload
			artPayload.ValuationUSD = usdPtr(4_000_000) // $40,000.00
			artPayload.ValuedAsOf = "2026-06-10"
			if _, err := h.SaveOtherAsset(ctx, SaveOtherAssetRequest{
				Payload:          artPayload,
				EffectiveAt:      "2026-06-10",
				ExpectedRevision: artEnv.Revision,
			}); err != nil {
				t.Fatalf("SaveOtherAsset(valued): %v", err)
			}

			// Net worth in USD: $50,000 cash - $100,000 loan + EUR 100,000 * 1.10 ($110,000) + $40,000 art = $100,000.00.
			// Future-purchased real estate properties (purchaseDate > asOf) must NOT require RealEstateMarketValues.
			if _, err := h.SaveRealEstateProperty(ctx, SaveRealEstatePropertyRequest{
				Property: RealEstateProperty{
					ID:                        "future-home",
					Name:                      "Future Purchase",
					Kind:                      "primary_residence",
					Owner:                     "Alex Rivera",
					PurchaseDate:              "2026-06-16",
					PurchasePrice:             USDFromCents(60_000_000),
					PrimaryResidenceStartDate: "2026-06-16",
					PrimaryResidenceEndDate:   "2056-06-16",
				},
			}); err != nil {
				t.Fatalf("SaveRealEstateProperty(future-home): %v", err)
			}

			fxResolved := runUmbrellaLifeView(t, st, asOf, AssessHouseholdRiskRequest{
				AsOf:                   asOf,
				UmbrellaMinCoverageUSD: usdPtr(50_000_000), // $500,000.00 custom min
				UmbrellaStepUSD:        usdPtr(50_000_000), // $500,000.00 custom step
			})
			if fxResolved.Umbrella.Status != RiskStatusReady {
				t.Fatalf("fxResolved status = %q, want ready (diags=%+v)", fxResolved.Umbrella.Status, fxResolved.Umbrella.Diagnostics)
			}
			assertKnownUSD(t, "fxResolved netWorthUsd", fxResolved.Umbrella.NetWorthUSD, 10_000_000)
			assertKnownUSD(t, "fxResolved recommendedCoverageUsd", fxResolved.Umbrella.RecommendedCoverageUSD, 50_000_000)
			assertKnownUSD(t, "fxResolved recommendedGapUsd", fxResolved.Umbrella.RecommendedGapUSD, 0)
			if len(fxResolved.Umbrella.Diagnostics) != 0 {
				t.Fatalf("fxResolved diagnostics = %+v, want empty", fxResolved.Umbrella.Diagnostics)
			}

			// Archived real estate property is excluded as of its archive effective date (today).
			soldRec, err := h.SaveRealEstateProperty(ctx, SaveRealEstatePropertyRequest{
				Property: RealEstateProperty{
					ID:                        "sold-home",
					Name:                      "Sold Residence",
					Kind:                      "primary_residence",
					Owner:                     "Alex Rivera",
					PurchaseDate:              "2020-01-01",
					PurchasePrice:             USDFromCents(30_000_000),
					PrimaryResidenceStartDate: "2020-01-01",
					PrimaryResidenceEndDate:   "2025-01-01",
				},
			})
			if err != nil {
				t.Fatalf("SaveRealEstateProperty(sold-home): %v", err)
			}
			if _, err := h.ArchiveRealEstateProperty(ctx, "sold-home", soldRec.Revision); err != nil {
				t.Fatalf("ArchiveRealEstateProperty(sold-home): %v", err)
			}
			archiveAsOf := max("2026-12-31", time.Now().UTC().Format(time.DateOnly))
			postArch := runUmbrellaLifeView(t, st, archiveAsOf, AssessHouseholdRiskRequest{
				AsOf:                   archiveAsOf,
				RealEstateMarketValues: map[string]USD{"future-home": USDFromCents(60_000_000)},
			})
			if slices.Contains(postArch.Umbrella.UnvaluedPropertyIDs, "sold-home") {
				t.Fatalf("archived property sold-home should be excluded as of %s, unvalued=%v", archiveAsOf, postArch.Umbrella.UnvaluedPropertyIDs)
			}
		})
	}
}

func TestHouseholdRiskLifeAndExpiryCaseR2(t *testing.T) {
	t.Parallel()

	const asOf = "2026-06-15"
	backends := []string{"memory", "sqlite"}
	var parityJSON [][]byte

	for _, backend := range backends {
		t.Run(backend, func(t *testing.T) {
			h, st := openUmbrellaLifeTestHousehold(t, backend)
			ctx := t.Context()

			mustSaveRiskPerson(t, h, "alex", "Alex Rivera")
			mustSaveRiskPerson(t, h, "jordan", "Jordan Rivera")

			benef := &PolicyBeneficiaries{
				Primary: []PolicyBeneficiaryShare{{EntityID: "jordan", Bps: 10000}},
			}

			// Case R-2 setup:
			// term-port: $1,000,000.00, portable, expires 2028-06-15 (exact 24m boundary).
			termPortEnv, err := h.SaveInsurancePolicy(ctx, SaveInsurancePolicyRequest{
				Payload: InsurancePolicy{
					ID:                "term-port",
					Kind:              InsurancePolicyTermLife,
					Carrier:           "Acme Term",
					PolicyNumber:      "TP-100",
					EmployerSponsored: false,
					InsuredEntityID:   "alex",
					OwnerEntityID:     "alex",
					CoverageAmount:    USDFromCents(100_000_000),
					Deductible:        USDFromCents(0),
					AnnualPremium:     USDFromCents(120_000),
					RenewalDate:       "2026-06-15",
					TermEndDate:       "2028-06-15",
					Beneficiaries:     benef,
				},
				EffectiveAt: "2020-01-01",
			})
			if err != nil {
				t.Fatalf("SaveInsurancePolicy(term-port): %v", err)
			}

			// term-emp: $800,000.00, employerSponsored, $0.00 premium, expires 2035-12-31.
			if _, err := h.SaveInsurancePolicy(ctx, SaveInsurancePolicyRequest{
				Payload: InsurancePolicy{
					ID:                "term-emp",
					Kind:              InsurancePolicyTermLife,
					Carrier:           "Employer Group Life",
					PolicyNumber:      "TE-200",
					EmployerSponsored: true,
					InsuredEntityID:   "alex",
					OwnerEntityID:     "alex",
					CoverageAmount:    USDFromCents(80_000_000),
					Deductible:        USDFromCents(0),
					AnnualPremium:     USDFromCents(0),
					RenewalDate:       "2026-01-01",
					TermEndDate:       "2035-12-31",
					Beneficiaries:     benef,
				},
				EffectiveAt: "2020-01-01",
			}); err != nil {
				t.Fatalf("SaveInsurancePolicy(term-emp): %v", err)
			}

			// term-exp: $500,000.00, expired 2026-06-14 (< 2026-06-15) -> excluded from active coverage.
			if _, err := h.SaveInsurancePolicy(ctx, SaveInsurancePolicyRequest{
				Payload: InsurancePolicy{
					ID:                "term-exp",
					Kind:              InsurancePolicyTermLife,
					Carrier:           "Expired Life",
					PolicyNumber:      "TX-300",
					EmployerSponsored: false,
					InsuredEntityID:   "alex",
					OwnerEntityID:     "alex",
					CoverageAmount:    USDFromCents(50_000_000),
					Deductible:        USDFromCents(0),
					AnnualPremium:     USDFromCents(80_000),
					RenewalDate:       "2025-06-14",
					TermEndDate:       "2026-06-14",
				},
				EffectiveAt: "2020-01-01",
			}); err != nil {
				t.Fatalf("SaveInsurancePolicy(term-exp): %v", err)
			}

			req := AssessHouseholdRiskRequest{
				AsOf:                     asOf,
				AnnualHouseholdIncomeUSD: usdPtr(18_000_000), // $180,000.00
			}
			snap1 := runUmbrellaLifeView(t, st, asOf, req)
			l1 := snap1.Life
			if l1.Status != RiskStatusReady {
				t.Fatalf("R-2 status = %q, want ready", l1.Status)
			}
			if l1.IncomeSource != lifeIncomeSourceExplicitHousehold {
				t.Fatalf("R-2 incomeSource = %q, want %q", l1.IncomeSource, lifeIncomeSourceExplicitHousehold)
			}
			assertKnownUSD(t, "R-2 annualIncomeUsd", l1.AnnualIncomeUSD, 18_000_000)
			if l1.IncomeReplacementMultiple != 10 || l1.TermExpiryWarningMonths != 24 || l1.ExpiryCutoffDate != "2028-06-15" {
				t.Fatalf("R-2 parameters mismatch: multiple=%d warningMonths=%d cutoff=%s", l1.IncomeReplacementMultiple, l1.TermExpiryWarningMonths, l1.ExpiryCutoffDate)
			}
			if l1.PortableLifeCoverageUSD.Cents() != 100_000_000 {
				t.Fatalf("R-2 portable = %s, want $1,000,000.00", l1.PortableLifeCoverageUSD)
			}
			if l1.EmployerSponsoredLifeCoverageUSD.Cents() != 80_000_000 {
				t.Fatalf("R-2 employer = %s, want $800,000.00", l1.EmployerSponsoredLifeCoverageUSD)
			}
			if l1.TotalLifeCoverageUSD.Cents() != 180_000_000 {
				t.Fatalf("R-2 total = %s, want $1,800,000.00", l1.TotalLifeCoverageUSD)
			}
			assertKnownUSD(t, "R-2 targetLifeCoverageUsd", l1.TargetLifeCoverageUSD, 180_000_000)
			assertKnownUSD(t, "R-2 totalLifeCoverageGapUsd", l1.TotalLifeCoverageGapUSD, 0)
			assertKnownUSD(t, "R-2 portableLifeCoverageGapUsd", l1.PortableLifeCoverageGapUSD, 80_000_000)

			// Verify TermPolicies classification and exact daysRemaining.
			wantTerms := []LifePolicyExpiryDetail{
				{
					PolicyID:          "term-exp",
					Carrier:           "Expired Life",
					InsuredEntityID:   "alex",
					EmployerSponsored: false,
					CoverageAmountUSD: USDFromCents(50_000_000),
					TermEndDate:       "2026-06-14",
					Status:            lifePolicyStatusExpired,
					DaysRemaining:     -1,
				},
				{
					PolicyID:          "term-port",
					Carrier:           "Acme Term",
					InsuredEntityID:   "alex",
					EmployerSponsored: false,
					CoverageAmountUSD: USDFromCents(100_000_000),
					TermEndDate:       "2028-06-15",
					Status:            lifePolicyStatusExpiringSoon,
					DaysRemaining:     731,
				},
				{
					PolicyID:          "term-emp",
					Carrier:           "Employer Group Life",
					InsuredEntityID:   "alex",
					EmployerSponsored: true,
					CoverageAmountUSD: USDFromCents(80_000_000),
					TermEndDate:       "2035-12-31",
					Status:            lifePolicyStatusActive,
					DaysRemaining:     3486,
				},
			}
			if !reflect.DeepEqual(l1.TermPolicies, wantTerms) {
				t.Fatalf("R-2 TermPolicies =\n%+v\nwant\n%+v", l1.TermPolicies, wantTerms)
			}
			// Must emit employer_dependent_life_coverage + term_life_expiring_soon (and NOT life_coverage_gap or missing_life_beneficiaries for expired term-exp).
			wantCodes1 := []string{"employer_dependent_life_coverage", "term_life_expiring_soon"}
			if !reflect.DeepEqual(riskDiagCodes(l1.Diagnostics), wantCodes1) {
				t.Fatalf("R-2 diag codes = %v, want %v", riskDiagCodes(l1.Diagnostics), wantCodes1)
			}

			// Shift term-port termEndDate by +1 day to 2028-06-16 -> term_life_expiring_soon clears!
			pNext := termPortEnv.Payload
			pNext.TermEndDate = "2028-06-16"
			if _, err := h.SaveInsurancePolicy(ctx, SaveInsurancePolicyRequest{
				Payload:          pNext,
				EffectiveAt:      "2026-06-15",
				ExpectedRevision: termPortEnv.Revision,
			}); err != nil {
				t.Fatalf("SaveInsurancePolicy(2028-06-16): %v", err)
			}
			snap2 := runUmbrellaLifeView(t, st, asOf, req)
			l2 := snap2.Life
			if !reflect.DeepEqual(riskDiagCodes(l2.Diagnostics), []string{"employer_dependent_life_coverage"}) {
				t.Fatalf("R-2 (2028-06-16) diag codes = %v, want [employer_dependent_life_coverage]", riskDiagCodes(l2.Diagnostics))
			}
			var foundPort2 *LifePolicyExpiryDetail
			for i := range l2.TermPolicies {
				if l2.TermPolicies[i].PolicyID == "term-port" {
					foundPort2 = &l2.TermPolicies[i]
				}
			}
			if foundPort2 == nil || foundPort2.Status != lifePolicyStatusActive || foundPort2.DaysRemaining != 732 {
				t.Fatalf("R-2 (2028-06-16) term-port = %+v, want active / 732 days", foundPort2)
			}

			// Same-day expiry (termEndDate == asOf) is still active (daysRemaining == 0) and expiring_soon.
			if _, err := h.SaveInsurancePolicy(ctx, SaveInsurancePolicyRequest{
				Payload: InsurancePolicy{
					ID:                "term-today",
					Kind:              InsurancePolicyTermLife,
					Carrier:           "SameDay Life",
					PolicyNumber:      "TD-1",
					EmployerSponsored: false,
					InsuredEntityID:   "alex",
					OwnerEntityID:     "alex",
					CoverageAmount:    USDFromCents(20_000_000),
					Deductible:        USDFromCents(0),
					AnnualPremium:     USDFromCents(50_000),
					RenewalDate:       "2025-06-15",
					TermEndDate:       "2026-06-15",
					Beneficiaries:     benef,
				},
				EffectiveAt: "2026-06-15",
			}); err != nil {
				t.Fatalf("SaveInsurancePolicy(term-today): %v", err)
			}
			sameDaySnap := runUmbrellaLifeView(t, st, asOf, req).Life
			if sameDaySnap.PortableLifeCoverageUSD.Cents() != 120_000_000 {
				t.Fatalf("same-day termEndDate == asOf should be included in active portable life coverage, got %s", sameDaySnap.PortableLifeCoverageUSD)
			}
			var foundToday *LifePolicyExpiryDetail
			for i := range sameDaySnap.TermPolicies {
				if sameDaySnap.TermPolicies[i].PolicyID == "term-today" {
					foundToday = &sameDaySnap.TermPolicies[i]
				}
			}
			if foundToday == nil || foundToday.Status != lifePolicyStatusExpiringSoon || foundToday.DaysRemaining != 0 {
				t.Fatalf("term-today = %+v, want (expiring_soon, 0)", foundToday)
			}

			// Leap-day clamp test: asOf = 2024-02-29 + 24 months = 2026-02-28 (NOT 2026-03-01).
			if _, err := h.SaveInsurancePolicy(ctx, SaveInsurancePolicyRequest{
				Payload: InsurancePolicy{
					ID:                "leap-in",
					Kind:              InsurancePolicyTermLife,
					Carrier:           "Leap Life",
					PolicyNumber:      "LP-1",
					EmployerSponsored: false,
					InsuredEntityID:   "alex",
					OwnerEntityID:     "alex",
					CoverageAmount:    USDFromCents(100_000_000),
					Deductible:        USDFromCents(0),
					AnnualPremium:     USDFromCents(100_000),
					RenewalDate:       "2024-02-28",
					TermEndDate:       "2026-02-28",
					Beneficiaries:     benef,
				},
				EffectiveAt: "2024-01-01",
			}); err != nil {
				t.Fatalf("SaveInsurancePolicy(leap-in): %v", err)
			}
			if _, err := h.SaveInsurancePolicy(ctx, SaveInsurancePolicyRequest{
				Payload: InsurancePolicy{
					ID:                "leap-out",
					Kind:              InsurancePolicyTermLife,
					Carrier:           "Leap Life",
					PolicyNumber:      "LP-2",
					EmployerSponsored: false,
					InsuredEntityID:   "alex",
					OwnerEntityID:     "alex",
					CoverageAmount:    USDFromCents(100_000_000),
					Deductible:        USDFromCents(0),
					AnnualPremium:     USDFromCents(100_000),
					RenewalDate:       "2024-03-01",
					TermEndDate:       "2026-03-01",
					Beneficiaries:     benef,
				},
				EffectiveAt: "2024-01-01",
			}); err != nil {
				t.Fatalf("SaveInsurancePolicy(leap-out): %v", err)
			}

			leapSnap := runUmbrellaLifeView(t, st, "2024-02-29", AssessHouseholdRiskRequest{
				AsOf:                     "2024-02-29",
				AnnualHouseholdIncomeUSD: usdPtr(18_000_000),
			})
			ll := leapSnap.Life
			if ll.ExpiryCutoffDate != "2026-02-28" {
				t.Fatalf("leap ExpiryCutoffDate = %q, want 2026-02-28", ll.ExpiryCutoffDate)
			}
			statusByID := map[string]string{}
			daysByID := map[string]int{}
			for _, tp := range ll.TermPolicies {
				statusByID[tp.PolicyID] = tp.Status
				daysByID[tp.PolicyID] = tp.DaysRemaining
			}
			if statusByID["leap-in"] != lifePolicyStatusExpiringSoon || daysByID["leap-in"] != 730 {
				t.Fatalf("leap-in = (%q, %d), want (expiring_soon, 730)", statusByID["leap-in"], daysByID["leap-in"])
			}
			if statusByID["leap-out"] != lifePolicyStatusActive || daysByID["leap-out"] != 731 {
				t.Fatalf("leap-out = (%q, %d), want (active, 731)", statusByID["leap-out"], daysByID["leap-out"])
			}
			var expiringSubjects []string
			for _, d := range ll.Diagnostics {
				if d.Code == "term_life_expiring_soon" {
					expiringSubjects = append(expiringSubjects, d.SubjectRef)
				}
			}
			if !reflect.DeepEqual(expiringSubjects, []string{"policy:leap-in"}) {
				t.Fatalf("leap expiring subjects = %v, want [policy:leap-in]", expiringSubjects)
			}

			raw, err := json.Marshal([]LifeCoverageDiagnostic{l1, l2, ll})
			if err != nil {
				t.Fatal(err)
			}
			parityJSON = append(parityJSON, raw)
		})
	}

	if len(parityJSON) == 2 && string(parityJSON[0]) != string(parityJSON[1]) {
		t.Fatalf("memory vs sqlite R-2 mismatch:\nmemory: %s\nsqlite: %s", parityJSON[0], parityJSON[1])
	}
}

func TestHouseholdRiskLifeIncomePrecedenceBeneficiariesAndDisability(t *testing.T) {
	t.Parallel()

	const asOf = "2026-06-15"

	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			h, st := openUmbrellaLifeTestHousehold(t, backend)
			ctx := t.Context()

			mustSaveRiskPerson(t, h, "alex", "Alex Rivera")
			mustSaveRiskPerson(t, h, "jordan", "Jordan Rivera")

			// Active perm_life WITHOUT beneficiaries -> included in life total, NOT in TermPolicies, emits missing_life_beneficiaries.
			if _, err := h.SaveInsurancePolicy(ctx, SaveInsurancePolicyRequest{
				Payload: InsurancePolicy{
					ID:                "perm-alex",
					Kind:              InsurancePolicyPermLife,
					Carrier:           "Whole Mutual",
					PolicyNumber:      "PL-1",
					EmployerSponsored: false,
					InsuredEntityID:   "alex",
					OwnerEntityID:     "alex",
					CoverageAmount:    USDFromCents(25_000_000), // $250,000.00
					Deductible:        USDFromCents(0),
					AnnualPremium:     USDFromCents(400_000),
					RenewalDate:       "2026-01-01",
				},
				EffectiveAt: "2026-01-01",
			}); err != nil {
				t.Fatal(err)
			}

			// Employer-sponsored disability ($96,000/yr) on alex, no portable disability yet -> employer_dependent_disability_coverage.
			if _, err := h.SaveInsurancePolicy(ctx, SaveInsurancePolicyRequest{
				Payload: InsurancePolicy{
					ID:                "ltd-emp-alex",
					Kind:              InsurancePolicyDisability,
					Carrier:           "Employer LTD",
					PolicyNumber:      "LTD-1",
					EmployerSponsored: true,
					InsuredEntityID:   "alex",
					OwnerEntityID:     "alex",
					CoverageAmount:    USDFromCents(9_600_000),
					Deductible:        USDFromCents(0),
					AnnualPremium:     USDFromCents(0),
					RenewalDate:       "2026-01-01",
				},
				EffectiveAt: "2026-01-01",
			}); err != nil {
				t.Fatal(err)
			}

			// 1. No income anywhere & no TargetLifeCoverageUSD -> status=insufficient_input, missing_household_income.
			noInc := runUmbrellaLifeView(t, st, asOf, AssessHouseholdRiskRequest{AsOf: asOf}).Life
			if noInc.Status != RiskStatusInsufficientInput || noInc.IncomeSource != lifeIncomeSourceMissing {
				t.Fatalf("noInc = (%q, %q), want (insufficient_input, missing)", noInc.Status, noInc.IncomeSource)
			}
			assertUnknownBalance(t, "noInc annualIncomeUsd", noInc.AnnualIncomeUSD)
			assertUnknownBalance(t, "noInc targetLifeCoverageUsd", noInc.TargetLifeCoverageUSD)
			assertUnknownBalance(t, "noInc totalLifeCoverageGapUsd", noInc.TotalLifeCoverageGapUSD)
			assertUnknownBalance(t, "noInc portableLifeCoverageGapUsd", noInc.PortableLifeCoverageGapUSD)
			if len(noInc.TermPolicies) != 0 {
				t.Fatalf("perm_life must not appear in TermPolicies: %+v", noInc.TermPolicies)
			}
			wantNoIncCodes := []string{"employer_dependent_disability_coverage", "missing_household_income", "missing_life_beneficiaries"}
			if !reflect.DeepEqual(riskDiagCodes(noInc.Diagnostics), wantNoIncCodes) {
				t.Fatalf("noInc diag codes = %v, want %v", riskDiagCodes(noInc.Diagnostics), wantNoIncCodes)
			}

			// 2. Explicit TargetLifeCoverageUSD without income -> status=ready, life_coverage_gap emitted, NO missing_household_income.
			explicitTgt := runUmbrellaLifeView(t, st, asOf, AssessHouseholdRiskRequest{
				AsOf:                  asOf,
				TargetLifeCoverageUSD: usdPtr(100_000_000), // $1,000,000.00
			}).Life
			if explicitTgt.Status != RiskStatusReady || explicitTgt.IncomeSource != lifeIncomeSourceMissing {
				t.Fatalf("explicitTgt = (%q, %q), want (ready, missing)", explicitTgt.Status, explicitTgt.IncomeSource)
			}
			assertKnownUSD(t, "explicitTgt target", explicitTgt.TargetLifeCoverageUSD, 100_000_000)
			assertKnownUSD(t, "explicitTgt totalGap", explicitTgt.TotalLifeCoverageGapUSD, 75_000_000)
			assertKnownUSD(t, "explicitTgt portableGap", explicitTgt.PortableLifeCoverageGapUSD, 75_000_000)
			if slices.Contains(riskDiagCodes(explicitTgt.Diagnostics), "missing_household_income") {
				t.Fatalf("explicit target should not emit missing_household_income: %+v", explicitTgt.Diagnostics)
			}
			if !slices.Contains(riskDiagCodes(explicitTgt.Diagnostics), "life_coverage_gap") {
				t.Fatalf("explicit target should emit life_coverage_gap: %+v", explicitTgt.Diagnostics)
			}

			// 3. Add DB-native Budget recurring income entries across all frequencies + non-active/once/expense noise.
			entries := []Entry{
				{ID: "inc-weekly", Name: "Weekly", Kind: "income", Amount: USDFromCents(100_000), Frequency: Weekly, StartDate: "2026-01-01"},                       // $52,000
				{ID: "inc-monthly", Name: "Monthly", Kind: "income", Amount: USDFromCents(500_000), Frequency: Monthly, StartDate: "2026-01-01"},                    // $60,000
				{ID: "inc-quarterly", Name: "Quarterly", Kind: "income", Amount: USDFromCents(250_000), Frequency: Quarterly, StartDate: "2026-01-01"},              // $10,000
				{ID: "inc-annual", Name: "Annual", Kind: "income", Amount: USDFromCents(800_000), Frequency: Annual, StartDate: "2026-01-01"},                       // $8,000
				{ID: "inc-once", Name: "Bonus Once", Kind: "income", Amount: USDFromCents(5_000_000), Frequency: Once, StartDate: "2026-06-15"},                     // excluded
				{ID: "inc-future", Name: "Future", Kind: "income", Amount: USDFromCents(999_999), Frequency: Monthly, StartDate: "2026-06-16"},                      // excluded
				{ID: "inc-ended", Name: "Ended", Kind: "income", Amount: USDFromCents(999_999), Frequency: Monthly, StartDate: "2025-01-01", EndDate: "2026-06-14"}, // excluded
				{ID: "exp-rent", Name: "Rent", Kind: "expense", Amount: USDFromCents(300_000), Frequency: Monthly, StartDate: "2026-01-01"},                         // excluded
			}
			for _, e := range entries {
				if _, err := h.SaveEntry(ctx, e, ""); err != nil {
					t.Fatalf("SaveEntry(%s): %v", e.ID, err)
				}
			}

			// Expected DB recurring income: $52,000 + $60,000 + $10,000 + $8,000 = $130,000.00 (13,000,000 cents).
			budgetInc := runUmbrellaLifeView(t, st, asOf, AssessHouseholdRiskRequest{
				AsOf:                      asOf,
				IncomeReplacementMultiple: riskIntPtr(12),
			}).Life
			if budgetInc.Status != RiskStatusReady || budgetInc.IncomeSource != lifeIncomeSourceBudgetRecurring {
				t.Fatalf("budgetInc = (%q, %q), want (ready, budget_recurring_income)", budgetInc.Status, budgetInc.IncomeSource)
			}
			assertKnownUSD(t, "budgetInc annualIncomeUsd", budgetInc.AnnualIncomeUSD, 13_000_000)
			assertKnownUSD(t, "budgetInc targetLifeCoverageUsd", budgetInc.TargetLifeCoverageUSD, 156_000_000) // $1,560,000.00
			assertKnownUSD(t, "budgetInc totalLifeCoverageGapUsd", budgetInc.TotalLifeCoverageGapUSD, 131_000_000)

			// 4. InsuredAnnualIncomes overrides DB recurring income and populates sorted ByInsured.
			// Add portable disability on jordan to also verify clearing employer_dependent_disability_coverage.
			if _, err := h.SaveInsurancePolicy(ctx, SaveInsurancePolicyRequest{
				Payload: InsurancePolicy{
					ID:                "ltd-port-jordan",
					Kind:              InsurancePolicyDisability,
					Carrier:           "Own-Occ Mutual",
					PolicyNumber:      "LTD-2",
					EmployerSponsored: false,
					InsuredEntityID:   "jordan",
					OwnerEntityID:     "jordan",
					CoverageAmount:    USDFromCents(4_800_000),
					Deductible:        USDFromCents(0),
					AnnualPremium:     USDFromCents(180_000),
					RenewalDate:       "2026-01-01",
				},
				EffectiveAt: "2026-01-01",
			}); err != nil {
				t.Fatal(err)
			}
			if _, err := h.SaveInsurancePolicy(ctx, SaveInsurancePolicyRequest{
				Payload: InsurancePolicy{
					ID:                "term-jordan-emp",
					Kind:              InsurancePolicyTermLife,
					Carrier:           "Group Life",
					PolicyNumber:      "TL-J1",
					EmployerSponsored: true,
					InsuredEntityID:   "jordan",
					OwnerEntityID:     "jordan",
					CoverageAmount:    USDFromCents(50_000_000),
					Deductible:        USDFromCents(0),
					AnnualPremium:     USDFromCents(0),
					RenewalDate:       "2026-01-01",
					TermEndDate:       "2035-01-01",
					Beneficiaries: &PolicyBeneficiaries{
						Primary: []PolicyBeneficiaryShare{{EntityID: "alex", Bps: 10000}},
					},
				},
				EffectiveAt: "2026-01-01",
			}); err != nil {
				t.Fatal(err)
			}

			byIns := runUmbrellaLifeView(t, st, asOf, AssessHouseholdRiskRequest{
				AsOf: asOf,
				InsuredAnnualIncomes: map[string]USD{
					"jordan": USDFromCents(10_000_000), // $100,000.00 -> target $1,000,000.00
					"alex":   USDFromCents(15_000_000), // $150,000.00 -> target $1,500,000.00
				},
			}).Life
			if byIns.IncomeSource != lifeIncomeSourceInsuredMap {
				t.Fatalf("byIns incomeSource = %q, want %q", byIns.IncomeSource, lifeIncomeSourceInsuredMap)
			}
			assertKnownUSD(t, "byIns annualIncomeUsd", byIns.AnnualIncomeUSD, 25_000_000)
			if len(byIns.ByInsured) != 2 || byIns.ByInsured[0].InsuredEntityID != "alex" || byIns.ByInsured[1].InsuredEntityID != "jordan" {
				t.Fatalf("byIns sorted order mismatch: %+v", byIns.ByInsured)
			}
			wantAlex := InsuredLifeCoverageDetail{
				InsuredEntityID:                             "alex",
				AnnualIncomeUSD:                             USDFromCents(15_000_000),
				TargetLifeCoverageUSD:                       USDFromCents(150_000_000),
				PortableLifeCoverageUSD:                     USDFromCents(25_000_000),
				EmployerSponsoredLifeCoverageUSD:            USDFromCents(0),
				TotalLifeCoverageUSD:                        USDFromCents(25_000_000),
				TotalLifeCoverageGapUSD:                     USDFromCents(125_000_000),
				PortableLifeCoverageGapUSD:                  USDFromCents(125_000_000),
				PortableDisabilityAnnualBenefitUSD:          USDFromCents(0),
				EmployerSponsoredDisabilityAnnualBenefitUSD: USDFromCents(9_600_000),
				TotalDisabilityAnnualBenefitUSD:             USDFromCents(9_600_000),
			}
			wantJordan := InsuredLifeCoverageDetail{
				InsuredEntityID:                             "jordan",
				AnnualIncomeUSD:                             USDFromCents(10_000_000),
				TargetLifeCoverageUSD:                       USDFromCents(100_000_000),
				PortableLifeCoverageUSD:                     USDFromCents(0),
				EmployerSponsoredLifeCoverageUSD:            USDFromCents(50_000_000),
				TotalLifeCoverageUSD:                        USDFromCents(50_000_000),
				TotalLifeCoverageGapUSD:                     USDFromCents(50_000_000),
				PortableLifeCoverageGapUSD:                  USDFromCents(100_000_000),
				PortableDisabilityAnnualBenefitUSD:          USDFromCents(4_800_000),
				EmployerSponsoredDisabilityAnnualBenefitUSD: USDFromCents(0),
				TotalDisabilityAnnualBenefitUSD:             USDFromCents(4_800_000),
			}
			if !reflect.DeepEqual(byIns.ByInsured[0], wantAlex) {
				t.Fatalf("byIns[alex] = %+v, want %+v", byIns.ByInsured[0], wantAlex)
			}
			if !reflect.DeepEqual(byIns.ByInsured[1], wantJordan) {
				t.Fatalf("byIns[jordan] = %+v, want %+v", byIns.ByInsured[1], wantJordan)
			}
			// Portable disability > $0 clears employer_dependent_disability_coverage.
			if slices.Contains(riskDiagCodes(byIns.Diagnostics), "employer_dependent_disability_coverage") {
				t.Fatalf("portable disability present, should not emit employer_dependent_disability_coverage: %+v", byIns.Diagnostics)
			}

			// 5. Explicit AnnualHouseholdIncomeUSD takes highest precedence over DB recurring income.
			explicitInc := runUmbrellaLifeView(t, st, asOf, AssessHouseholdRiskRequest{
				AsOf:                     asOf,
				AnnualHouseholdIncomeUSD: usdPtr(20_000_000), // $200,000.00
			}).Life
			if explicitInc.IncomeSource != lifeIncomeSourceExplicitHousehold {
				t.Fatalf("explicitInc incomeSource = %q, want %q", explicitInc.IncomeSource, lifeIncomeSourceExplicitHousehold)
			}
			assertKnownUSD(t, "explicitInc annualIncomeUsd", explicitInc.AnnualIncomeUSD, 20_000_000)
			assertKnownUSD(t, "explicitInc targetLifeCoverageUsd", explicitInc.TargetLifeCoverageUSD, 200_000_000)
		})
	}
}
