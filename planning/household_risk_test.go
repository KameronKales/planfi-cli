package planning

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/household/memory"
)

type countingRiskStore struct {
	household.Store
	views   atomic.Int64
	updates atomic.Int64
}

func (c *countingRiskStore) View(ctx context.Context, fn func(household.Reader) error) error {
	c.views.Add(1)
	return c.Store.View(ctx, fn)
}

func (c *countingRiskStore) Update(ctx context.Context, fn func(household.Writer) error) error {
	c.updates.Add(1)
	return c.Store.Update(ctx, fn)
}

func assertBoolPtr(t *testing.T, label string, got *bool, want bool) {
	t.Helper()
	if got == nil {
		t.Fatalf("%s = nil, want %v", label, want)
	}
	if *got != want {
		t.Fatalf("%s = %v, want %v", label, *got, want)
	}
}

func assertIntPtr(t *testing.T, label string, got *int, want int) {
	t.Helper()
	if got == nil {
		t.Fatalf("%s = nil, want %d", label, want)
	}
	if *got != want {
		t.Fatalf("%s = %d, want %d", label, *got, want)
	}
}

func seedCaseR4BaseHousehold(t *testing.T, h *Household) {
	t.Helper()
	ctx := t.Context()

	mustSaveRiskPerson(t, h, "alex", "Alex Rivera")
	mustSaveRiskPerson(t, h, "sam", "Sam Rivera")

	// Recurring expenses: $3,000/mo + $800/mo + $2,400/yr + $600/mo + $1,200/qtr = $60,000/yr -> $5,000.00/mo.
	entries := []Entry{
		{ID: "housing", Name: "Housing", Kind: Expense, Amount: USDFromCents(300_000), Frequency: Monthly, StartDate: "2025-01-01"},
		{ID: "groceries", Name: "Groceries", Kind: Expense, Amount: USDFromCents(80_000), Frequency: Monthly, StartDate: "2025-01-01"},
		{ID: "term-prem", Name: "Term Life Premium", Kind: Expense, Amount: USDFromCents(240_000), Frequency: Annual, StartDate: "2025-01-01"},
		{ID: "dining", Name: "Dining", Kind: Expense, Category: "dining", Amount: USDFromCents(60_000), Frequency: Monthly, StartDate: "2025-01-01"},
		{ID: "travel", Name: "Travel", Kind: Expense, Category: "travel", Amount: USDFromCents(120_000), Frequency: Quarterly, StartDate: "2025-01-01"},
		// Non-recurring, future, and ended expenses must be excluded as of 2026-06-15.
		{ID: "one-off-repair", Name: "One-off Repair", Kind: Expense, Amount: USDFromCents(500_000), Frequency: Once, StartDate: "2026-06-15"},
		{ID: "future-club", Name: "Future Club", Kind: Expense, Amount: USDFromCents(50_000), Frequency: Monthly, StartDate: "2026-06-16"},
		{ID: "ended-lease", Name: "Ended Lease", Kind: Expense, Amount: USDFromCents(45_000), Frequency: Monthly, StartDate: "2024-01-01", EndDate: "2026-06-14"},
		// Income entry must be ignored by expense baseline.
		{ID: "salary", Name: "Salary", Kind: Income, Amount: USDFromCents(1_500_000), Frequency: Monthly, StartDate: "2025-01-01"},
	}
	for _, e := range entries {
		if _, err := h.SaveEntry(ctx, e, ""); err != nil {
			t.Fatalf("SaveEntry(%s): %v", e.ID, err)
		}
	}

	// Volatile brokerage account must NOT count as liquid deposit cash.
	if _, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{
		Account: InvestmentAccount{
			ID:          "taxable-r4",
			Name:        "Taxable Brokerage",
			Owners:      []string{"Alex"},
			Institution: "Vanguard",
			Kind:        "brokerage",
			AsOf:        "2026-06-15",
			Balance:     KnownBalance(USDFromCents(50_000_000)), // $500,000.00
			Holdings:    []InvestmentHolding{{Name: "Total Stock", Symbol: "VTI", Value: USDFromCents(50_000_000)}},
		},
	}); err != nil {
		t.Fatalf("SaveInvestmentAccount: %v", err)
	}

	ben := &PolicyBeneficiaries{Primary: []PolicyBeneficiaryShare{{EntityID: "sam", Bps: 10000}}}

	policies := []InsurancePolicy{
		{
			ID:                "term-port",
			Kind:              InsurancePolicyTermLife,
			Carrier:           "Acme Life",
			PolicyNumber:      "TP-4001",
			EmployerSponsored: false,
			InsuredEntityID:   "alex",
			OwnerEntityID:     "alex",
			LinkedExpenseID:   "term-prem",
			CoverageAmount:    USDFromCents(100_000_000), // $1,000,000.00
			Deductible:        USDFromCents(0),
			AnnualPremium:     USDFromCents(240_000), // $2,400.00/yr linked to term-prem (must NOT double-count)
			RenewalDate:       "2026-01-01",
			TermEndDate:       "2028-06-15",
			Beneficiaries:     ben,
		},
		{
			ID:                "term-emp",
			Kind:              InsurancePolicyTermLife,
			Carrier:           "Employer Group Life",
			PolicyNumber:      "GE-4002",
			EmployerSponsored: true,
			InsuredEntityID:   "alex",
			OwnerEntityID:     "alex",
			CoverageAmount:    USDFromCents(80_000_000), // $800,000.00
			Deductible:        USDFromCents(0),
			AnnualPremium:     USDFromCents(0),
			RenewalDate:       "2026-01-01",
			TermEndDate:       "2035-12-31",
			Beneficiaries:     ben,
		},
		{
			ID:                "ltd-emp",
			Kind:              InsurancePolicyDisability,
			Carrier:           "Employer Group LTD",
			PolicyNumber:      "LD-4003",
			EmployerSponsored: true,
			InsuredEntityID:   "alex",
			OwnerEntityID:     "alex",
			CoverageAmount:    USDFromCents(9_600_000), // $96,000.00/yr
			Deductible:        USDFromCents(0),
			AnnualPremium:     USDFromCents(0),
			RenewalDate:       "2026-01-01",
		},
		{
			ID:                "term-exp-emp",
			Kind:              InsurancePolicyTermLife,
			Carrier:           "Expired Group Life",
			PolicyNumber:      "EX-4004",
			EmployerSponsored: true,
			InsuredEntityID:   "alex",
			OwnerEntityID:     "alex",
			CoverageAmount:    USDFromCents(50_000_000), // expired < asOf, must be excluded from lapsedEmployerSponsoredPolicies
			Deductible:        USDFromCents(0),
			AnnualPremium:     USDFromCents(0),
			RenewalDate:       "2025-06-14",
			TermEndDate:       "2026-06-14",
			Beneficiaries:     ben,
		},
	}
	for _, p := range policies {
		if _, err := h.SaveInsurancePolicy(ctx, SaveInsurancePolicyRequest{
			Payload:     p,
			EffectiveAt: "2025-01-01",
		}); err != nil {
			t.Fatalf("SaveInsurancePolicy(%s): %v", p.ID, err)
		}
	}
}

func TestJobLossRunwayCaseR4(t *testing.T) {
	t.Parallel()

	backends := []string{"memory", "sqlite"}
	var baselinePayloads map[string][]byte

	for _, backend := range backends {
		t.Run(backend, func(t *testing.T) {
			h, st := openUmbrellaLifeTestHousehold(t, backend)
			ctx := t.Context()
			seedCaseR4BaseHousehold(t, h)

			req := AssessHouseholdRiskRequest{
				AsOf:                    "2026-06-15",
				DiscretionaryCategories: []string{"dining", "travel"},
				TargetRunwayMonths:      riskIntPtr(6),
			}

			gotPayloads := make(map[string][]byte)

			// (d) Omitted liquid cash -> insufficient_input / missing_liquid_cash (brokerage $500k excluded).
			resOmitted, err := h.AssessHouseholdRisk(ctx, req)
			if err != nil {
				t.Fatalf("AssessHouseholdRisk(omitted cash): %v", err)
			}
			rOmitted := resOmitted.JobLossRunway
			if rOmitted.Status != RiskStatusInsufficientInput {
				t.Fatalf("omitted cash status = %q, want %q", rOmitted.Status, RiskStatusInsufficientInput)
			}
			if resOmitted.Complete {
				t.Fatalf("omitted cash Complete = true, want false")
			}
			assertUnknownBalance(t, "omitted liquidCashUsd", rOmitted.LiquidCashUSD)
			assertKnownUSD(t, "omitted baselineMonthlySpendUsd", rOmitted.BaselineMonthlySpendUSD, 500_000)
			assertKnownUSD(t, "omitted reducedMonthlySpendUsd", rOmitted.ReducedMonthlySpendUSD, 400_000)
			if rOmitted.ReductionBasis != runwayReductionBasisDiscretionaryCategories {
				t.Fatalf("reductionBasis = %q, want %q", rOmitted.ReductionBasis, runwayReductionBasisDiscretionaryCategories)
			}
			if rOmitted.BaselineFullMonths != nil || rOmitted.BaselineRunwayMonthsHundredths != nil || rOmitted.MeetsBaselineTarget != nil {
				t.Fatalf("expected nil baseline runway metrics when cash omitted: %+v", rOmitted)
			}
			if !slices.Contains(riskDiagCodes(rOmitted.Diagnostics), "missing_liquid_cash") {
				t.Fatalf("omitted cash diagnostics = %+v, want missing_liquid_cash", rOmitted.Diagnostics)
			}
			if slices.Contains(riskDiagCodes(rOmitted.Diagnostics), "unlinked_policy_premiums") {
				t.Fatalf("linked term-port must not emit unlinked_policy_premiums: %+v", rOmitted.Diagnostics)
			}
			assertCaseR4LapsedPolicies(t, rOmitted)
			raw, err := json.Marshal(rOmitted)
			if err != nil {
				t.Fatal(err)
			}
			gotPayloads["omitted"] = raw

			// (a) $29,999.99 DB-native opening cash -> exact 1-cent shortfall even though hundredths == 600.
			revCash, err := h.SetOpeningCash(ctx, "2026-06-01", USDFromCents(2_999_999), "")
			if err != nil {
				t.Fatalf("SetOpeningCash($29,999.99): %v", err)
			}
			resShort, err := h.AssessHouseholdRisk(ctx, req)
			if err != nil {
				t.Fatalf("AssessHouseholdRisk($29,999.99): %v", err)
			}
			rShort := resShort.JobLossRunway
			if rShort.Status != RiskStatusReady {
				t.Fatalf("$29,999.99 status = %q, want ready", rShort.Status)
			}
			assertKnownUSD(t, "short liquidCashUsd", rShort.LiquidCashUSD, 2_999_999)
			assertKnownUSD(t, "short baselineMonthlySpendUsd", rShort.BaselineMonthlySpendUSD, 500_000)
			assertKnownUSD(t, "short reducedMonthlySpendUsd", rShort.ReducedMonthlySpendUSD, 400_000)
			assertIntPtr(t, "short baselineFullMonths", rShort.BaselineFullMonths, 5)
			assertIntPtr(t, "short baselineRunwayMonthsHundredths", rShort.BaselineRunwayMonthsHundredths, 600)
			assertKnownUSD(t, "short targetBaselineFundUsd", rShort.TargetBaselineFundUSD, 3_000_000)
			assertKnownUSD(t, "short baselineShortfallUsd", rShort.BaselineShortfallUSD, 1)
			assertBoolPtr(t, "short meetsBaselineTarget", rShort.MeetsBaselineTarget, false)
			assertIntPtr(t, "short reducedFullMonths", rShort.ReducedFullMonths, 7)
			assertIntPtr(t, "short reducedRunwayMonthsHundredths", rShort.ReducedRunwayMonthsHundredths, 750)
			assertKnownUSD(t, "short targetReducedFundUsd", rShort.TargetReducedFundUSD, 2_400_000)
			assertKnownUSD(t, "short reducedShortfallUsd", rShort.ReducedShortfallUSD, 0)
			assertBoolPtr(t, "short meetsReducedTarget", rShort.MeetsReducedTarget, true)
			if !slices.Contains(riskDiagCodes(rShort.Diagnostics), "emergency_runway_shortfall") {
				t.Fatalf("$29,999.99 diagnostics = %+v, want emergency_runway_shortfall", rShort.Diagnostics)
			}
			assertCaseR4LapsedPolicies(t, rShort)

			// Direct assessHouseholdJobLossRunway helper parity inside st.View.
			var directRunway JobLossRunwayDiagnostic
			if err := st.View(ctx, func(tx household.Reader) error {
				_, active, _, err := loadRiskPoliciesAsOfTx(tx, req.AsOf)
				if err != nil {
					return err
				}
				currRep, _, err := buildRiskCurrencyReportTx(ctx, tx, req.AsOf)
				if err != nil {
					return err
				}
				directRunway, _, err = assessHouseholdJobLossRunway(tx, req.AsOf, req, active, currRep)
				return err
			}); err != nil {
				t.Fatalf("direct assessHouseholdJobLossRunway: %v", err)
			}
			if !reflect.DeepEqual(directRunway, rShort) {
				t.Fatalf("direct assessHouseholdJobLossRunway mismatch:\ngot:  %+v\nwant: %+v", directRunway, rShort)
			}

			raw, err = json.Marshal(rShort)
			if err != nil {
				t.Fatal(err)
			}
			gotPayloads["short"] = raw

			// (b) $30,000.00 DB-native opening cash -> shortfall clears.
			revCash, err = h.SetOpeningCash(ctx, "2026-06-01", USDFromCents(3_000_000), revCash)
			if err != nil {
				t.Fatalf("SetOpeningCash($30,000.00): %v", err)
			}
			resClean, err := h.AssessHouseholdRisk(ctx, req)
			if err != nil {
				t.Fatalf("AssessHouseholdRisk($30,000.00): %v", err)
			}
			rClean := resClean.JobLossRunway
			if rClean.Status != RiskStatusReady {
				t.Fatalf("$30,000.00 status = %q, want ready", rClean.Status)
			}
			assertKnownUSD(t, "clean liquidCashUsd", rClean.LiquidCashUSD, 3_000_000)
			assertIntPtr(t, "clean baselineFullMonths", rClean.BaselineFullMonths, 6)
			assertIntPtr(t, "clean baselineRunwayMonthsHundredths", rClean.BaselineRunwayMonthsHundredths, 600)
			assertKnownUSD(t, "clean baselineShortfallUsd", rClean.BaselineShortfallUSD, 0)
			assertBoolPtr(t, "clean meetsBaselineTarget", rClean.MeetsBaselineTarget, true)
			assertIntPtr(t, "clean reducedFullMonths", rClean.ReducedFullMonths, 7)
			assertIntPtr(t, "clean reducedRunwayMonthsHundredths", rClean.ReducedRunwayMonthsHundredths, 750)
			assertKnownUSD(t, "clean reducedShortfallUsd", rClean.ReducedShortfallUSD, 0)
			assertBoolPtr(t, "clean meetsReducedTarget", rClean.MeetsReducedTarget, true)
			if slices.Contains(riskDiagCodes(rClean.Diagnostics), "emergency_runway_shortfall") {
				t.Fatalf("$30,000.00 must clear emergency_runway_shortfall: %+v", rClean.Diagnostics)
			}
			assertCaseR4LapsedPolicies(t, rClean)
			raw, err = json.Marshal(rClean)
			if err != nil {
				t.Fatal(err)
			}
			gotPayloads["clean"] = raw

			// (c) Explicit known $0.00 cash -> 0 months runway and $30,000.00 baseline / $24,000.00 reduced shortfall.
			if _, err := h.SetOpeningCash(ctx, "2026-06-01", USDFromCents(0), revCash); err != nil {
				t.Fatalf("SetOpeningCash($0.00): %v", err)
			}
			resZero, err := h.AssessHouseholdRisk(ctx, req)
			if err != nil {
				t.Fatalf("AssessHouseholdRisk($0.00): %v", err)
			}
			rZero := resZero.JobLossRunway
			if rZero.Status != RiskStatusReady {
				t.Fatalf("$0.00 status = %q, want ready", rZero.Status)
			}
			assertKnownUSD(t, "zero liquidCashUsd", rZero.LiquidCashUSD, 0)
			assertIntPtr(t, "zero baselineFullMonths", rZero.BaselineFullMonths, 0)
			assertIntPtr(t, "zero baselineRunwayMonthsHundredths", rZero.BaselineRunwayMonthsHundredths, 0)
			assertKnownUSD(t, "zero baselineShortfallUsd", rZero.BaselineShortfallUSD, 3_000_000)
			assertBoolPtr(t, "zero meetsBaselineTarget", rZero.MeetsBaselineTarget, false)
			assertIntPtr(t, "zero reducedFullMonths", rZero.ReducedFullMonths, 0)
			assertIntPtr(t, "zero reducedRunwayMonthsHundredths", rZero.ReducedRunwayMonthsHundredths, 0)
			assertKnownUSD(t, "zero reducedShortfallUsd", rZero.ReducedShortfallUSD, 2_400_000)
			assertBoolPtr(t, "zero meetsReducedTarget", rZero.MeetsReducedTarget, false)
			if !slices.Contains(riskDiagCodes(rZero.Diagnostics), "emergency_runway_shortfall") {
				t.Fatalf("$0.00 diagnostics = %+v, want emergency_runway_shortfall", rZero.Diagnostics)
			}
			assertCaseR4LapsedPolicies(t, rZero)
			raw, err = json.Marshal(rZero)
			if err != nil {
				t.Fatal(err)
			}
			gotPayloads["zero"] = raw

			if baselinePayloads == nil {
				baselinePayloads = gotPayloads
			} else {
				for k, want := range baselinePayloads {
					if !bytes.Equal(gotPayloads[k], want) {
						t.Fatalf("backend %s mismatch on %s:\ngot:  %s\nwant: %s", backend, k, gotPayloads[k], want)
					}
				}
			}
		})
	}
}

func assertCaseR4LapsedPolicies(t *testing.T, r JobLossRunwayDiagnostic) {
	t.Helper()
	if len(r.LapsedEmployerSponsoredPolicies) != 2 {
		t.Fatalf("lapsedEmployerSponsoredPolicies len = %d, want 2 (%+v)", len(r.LapsedEmployerSponsoredPolicies), r.LapsedEmployerSponsoredPolicies)
	}
	if r.LapsedEmployerSponsoredPolicies[0].PolicyID != "ltd-emp" || r.LapsedEmployerSponsoredPolicies[1].PolicyID != "term-emp" {
		t.Fatalf("lapsedEmployerSponsoredPolicies order = %+v, want [ltd-emp, term-emp]", r.LapsedEmployerSponsoredPolicies)
	}
	if r.LapsedEmployerLifeCoverageUSD.Cents() != 80_000_000 {
		t.Fatalf("lapsedEmployerLifeCoverageUsd = %s, want $800,000.00", r.LapsedEmployerLifeCoverageUSD.String())
	}
	if r.LapsedEmployerDisabilityAnnualBenefitUSD.Cents() != 9_600_000 {
		t.Fatalf("lapsedEmployerDisabilityAnnualBenefitUsd = %s, want $96,000.00", r.LapsedEmployerDisabilityAnnualBenefitUSD.String())
	}
}

func TestJobLossRunwayEdgeCases(t *testing.T) {
	t.Parallel()

	t.Run("sum_then_divide_and_reduction_precedence", func(t *testing.T) {
		h, _ := openUmbrellaLifeTestHousehold(t, "memory")
		ctx := t.Context()

		// Three $100/yr expenses: sum-then-divide = $300/12 = $25.00/mo (not $8.33*3 = $24.99/mo).
		// Plus one $50/wk expense: $2,600/yr. Total = $2,900/yr -> round(290000/12) = 24167 cents ($241.67/mo).
		for _, e := range []Entry{
			{ID: "ann-1", Name: "Ann 1", Kind: Expense, Amount: USDFromCents(10_000), Frequency: Annual, StartDate: "2026-01-01"},
			{ID: "ann-2", Name: "Ann 2", Kind: Expense, Amount: USDFromCents(10_000), Frequency: Annual, StartDate: "2026-01-01"},
			{ID: "ann-3", Name: "Ann 3", Kind: Expense, Amount: USDFromCents(10_000), Frequency: Annual, StartDate: "2026-01-01"},
			{ID: "wk-1", Name: "Weekly", Kind: Expense, Category: "dining", Amount: USDFromCents(5_000), Frequency: Weekly, StartDate: "2026-01-01"},
		} {
			if _, err := h.SaveEntry(ctx, e, ""); err != nil {
				t.Fatalf("SaveEntry(%s): %v", e.ID, err)
			}
		}
		cash := USDFromCents(100_000) // $1,000.00

		// 1. Default uniform cut (2000 bps = 20% -> 80% of 24167 = round(19333.6) = 19334 cents).
		resUniform, err := h.AssessHouseholdRisk(ctx, AssessHouseholdRiskRequest{
			AsOf:                  "2026-06-15",
			LiquidCashOverrideUSD: &cash,
		})
		if err != nil {
			t.Fatal(err)
		}
		r := resUniform.JobLossRunway
		assertKnownUSD(t, "sum-then-divide baseline", r.BaselineMonthlySpendUSD, 24_167)
		assertKnownUSD(t, "uniform reduced", r.ReducedMonthlySpendUSD, 19_334)
		if r.ReductionBasis != runwayReductionBasisUniformCut {
			t.Fatalf("reductionBasis = %q, want %q", r.ReductionBasis, runwayReductionBasisUniformCut)
		}

		// 2. Partial discretionary cut (5000 bps = 50% on dining $2,600/yr):
		// reduced annualized = $300 + $1,300 = $1,600 -> round(160000/12) = 13333 cents.
		resPartial, err := h.AssessHouseholdRisk(ctx, AssessHouseholdRiskRequest{
			AsOf:                    "2026-06-15",
			LiquidCashOverrideUSD:   &cash,
			DiscretionaryCategories: []string{"dining"},
			DiscretionaryCutBps:     riskIntPtr(5000),
		})
		if err != nil {
			t.Fatal(err)
		}
		assertKnownUSD(t, "partial discretionary reduced", resPartial.JobLossRunway.ReducedMonthlySpendUSD, 13_333)
		if resPartial.JobLossRunway.ReductionBasis != runwayReductionBasisDiscretionaryCategories {
			t.Fatalf("reductionBasis = %q, want %q", resPartial.JobLossRunway.ReductionBasis, runwayReductionBasisDiscretionaryCategories)
		}

		// 3. Explicit ReducedMonthlySpendUSD override takes top precedence.
		explicitRed := USDFromCents(15_000)
		resExplicit, err := h.AssessHouseholdRisk(ctx, AssessHouseholdRiskRequest{
			AsOf:                   "2026-06-15",
			LiquidCashOverrideUSD:  &cash,
			ReducedMonthlySpendUSD: &explicitRed,
		})
		if err != nil {
			t.Fatal(err)
		}
		assertKnownUSD(t, "explicit reduced", resExplicit.JobLossRunway.ReducedMonthlySpendUSD, 15_000)
		if resExplicit.JobLossRunway.ReductionBasis != runwayReductionBasisExplicit {
			t.Fatalf("reductionBasis = %q, want %q", resExplicit.JobLossRunway.ReductionBasis, runwayReductionBasisExplicit)
		}
	})

	t.Run("zero_reduced_monthly_spend_and_missing_spend_and_unlinked_premiums", func(t *testing.T) {
		h, _ := openUmbrellaLifeTestHousehold(t, "memory")
		ctx := t.Context()

		mustSaveRiskPerson(t, h, "alex", "Alex Rivera")
		// Unlinked portable policy with annualPremium > 0 emits informational unlinked_policy_premiums.
		if _, err := h.SaveInsurancePolicy(ctx, SaveInsurancePolicyRequest{
			Payload: InsurancePolicy{
				ID:                "umb-unlinked",
				Kind:              InsurancePolicyUmbrella,
				Carrier:           "SafeCo",
				PolicyNumber:      "UM-1",
				EmployerSponsored: false,
				InsuredEntityID:   "alex",
				OwnerEntityID:     "alex",
				CoverageAmount:    USDFromCents(100_000_000),
				Deductible:        USDFromCents(0),
				AnnualPremium:     USDFromCents(45_000), // $450.00/yr unlinked
				RenewalDate:       "2026-01-01",
			},
			EffectiveAt: "2026-01-01",
		}); err != nil {
			t.Fatal(err)
		}

		// Missing monthly spending -> insufficient_input + missing_monthly_spending + unlinked_policy_premiums.
		cash := USDFromCents(1_000_000)
		resMissing, err := h.AssessHouseholdRisk(ctx, AssessHouseholdRiskRequest{
			AsOf:                  "2026-06-15",
			LiquidCashOverrideUSD: &cash,
		})
		if err != nil {
			t.Fatal(err)
		}
		if resMissing.JobLossRunway.Status != RiskStatusInsufficientInput {
			t.Fatalf("missing spend status = %q, want insufficient_input", resMissing.JobLossRunway.Status)
		}
		codes := riskDiagCodes(resMissing.JobLossRunway.Diagnostics)
		if !slices.Contains(codes, "missing_monthly_spending") || !slices.Contains(codes, "unlinked_policy_premiums") {
			t.Fatalf("missing spend diagnostics = %+v", resMissing.JobLossRunway.Diagnostics)
		}

		// Add single expense in discretionary category "dining"; 100% cut -> reduced spend == $0.00.
		if _, err := h.SaveEntry(ctx, Entry{
			ID: "dining-only", Name: "Dining", Kind: Expense, Category: "dining",
			Amount: USDFromCents(100_000), Frequency: Monthly, StartDate: "2026-01-01",
		}, ""); err != nil {
			t.Fatal(err)
		}
		resZeroRed, err := h.AssessHouseholdRisk(ctx, AssessHouseholdRiskRequest{
			AsOf:                    "2026-06-15",
			LiquidCashOverrideUSD:   &cash,
			DiscretionaryCategories: []string{"dining"},
		})
		if err != nil {
			t.Fatal(err)
		}
		zr := resZeroRed.JobLossRunway
		if zr.Status != RiskStatusReady {
			t.Fatalf("zero reduced spend status = %q, want ready", zr.Status)
		}
		assertKnownUSD(t, "zero reducedMonthlySpendUsd", zr.ReducedMonthlySpendUSD, 0)
		if zr.ReducedFullMonths != nil || zr.ReducedRunwayMonthsHundredths != nil || zr.MeetsReducedTarget != nil {
			t.Fatalf("expected nil reduced runway pointers when reduced spend is $0.00: %+v", zr)
		}
		assertUnknownBalance(t, "zero targetReducedFundUsd", zr.TargetReducedFundUSD)
		assertUnknownBalance(t, "zero reducedShortfallUsd", zr.ReducedShortfallUSD)
		assertIntPtr(t, "baselineFullMonths", zr.BaselineFullMonths, 10)
		if !slices.Contains(riskDiagCodes(zr.Diagnostics), "zero_reduced_monthly_spend") {
			t.Fatalf("expected zero_reduced_monthly_spend diagnostic: %+v", zr.Diagnostics)
		}
	})

	t.Run("native_budget_fx_and_credit_card_exclusion_and_negative_cash", func(t *testing.T) {
		h, _ := openUmbrellaLifeTestHousehold(t, "memory")
		ctx := t.Context()

		// Opening cash $10,000.00 + EUR native-budget account €5,000.00 @ 1.20 USD/EUR ($6,000.00) = $16,000.00.
		if _, err := h.SetOpeningCash(ctx, "2026-06-01", USDFromCents(1_000_000), ""); err != nil {
			t.Fatal(err)
		}
		// Credit card posting on card-1 must NOT reduce liquid deposit cash.
		if _, err := h.ImportBankStatement(ctx, BankStatementRequest{
			BankID:      "CARD",
			AccountID:   "4242",
			Destination: "card-1",
			Statement: "OFXHEADER:100\nDATA:OFXSGML\n<OFX><CREDITCARDMSGSRSV1><CCSTMTTRNRS><CCSTMTRS><CURDEF>USD" +
				"<CCACCTFROM><ACCTID>4242</CCACCTFROM>" +
				"<BANKTRANLIST><STMTTRN><TRNTYPE>DEBIT<DTPOSTED>20260605<TRNAMT>-400.00<FITID>cc-1<NAME>Store</STMTTRN></BANKTRANLIST>" +
				"<LEDGERBAL><BALAMT>-400.00<DTASOF>20260610</LEDGERBAL></CCSTMTRS></CCSTMTTRNRS></CREDITCARDMSGSRSV1></OFX>",
		}); err != nil {
			t.Fatalf("ImportBankStatement(card-1): %v", err)
		}
		if _, err := h.SaveCurrencyBudgetRecords(ctx, SaveCurrencyBudgetRecordsRequest{
			Accounts: []CurrencyAccount{{
				ID:      "eur-savings",
				Date:    "2026-06-01",
				Opening: CurrencyAmount{Currency: "EUR", Amount: "5000.00"},
			}},
		}); err != nil {
			t.Fatalf("SaveCurrencyBudgetRecords: %v", err)
		}
		spend := USDFromCents(400_000) // $4,000/mo

		// Before saving FX rate, EUR native-budget lacks USD conversion -> missing_liquid_cash.
		resMissingFX, err := h.AssessHouseholdRisk(ctx, AssessHouseholdRiskRequest{
			AsOf:                    "2026-06-15",
			BaselineMonthlySpendUSD: &spend,
		})
		if err != nil {
			t.Fatal(err)
		}
		if resMissingFX.JobLossRunway.Status != RiskStatusInsufficientInput {
			t.Fatalf("missing FX status = %q, want insufficient_input", resMissingFX.JobLossRunway.Status)
		}
		if !slices.Contains(riskDiagCodes(resMissingFX.JobLossRunway.Diagnostics), "missing_liquid_cash") {
			t.Fatalf("missing FX diagnostics = %+v, want missing_liquid_cash", resMissingFX.JobLossRunway.Diagnostics)
		}

		// Save EUR/USD closing FX rate = 1.20 -> $10,000 + $6,000 = $16,000.00 (card -$400 excluded).
		if _, err := h.SaveExchangeRates(ctx, SaveExchangeRatesRequest{
			Rates: []StatementQuote{{
				BaseCurrency:  "EUR",
				QuoteCurrency: "USD",
				Date:          "2026-06-15",
				Rate:          "1.20",
				Source:        "ecb",
			}},
		}); err != nil {
			t.Fatalf("SaveExchangeRates: %v", err)
		}
		resWithFX, err := h.AssessHouseholdRisk(ctx, AssessHouseholdRiskRequest{
			AsOf:                    "2026-06-15",
			BaselineMonthlySpendUSD: &spend,
		})
		if err != nil {
			t.Fatal(err)
		}
		if resWithFX.JobLossRunway.Status != RiskStatusReady {
			t.Fatalf("with FX status = %q, want ready", resWithFX.JobLossRunway.Status)
		}
		assertKnownUSD(t, "USD+EUR liquid cash", resWithFX.JobLossRunway.LiquidCashUSD, 1_600_000)
		assertIntPtr(t, "USD+EUR baselineFullMonths", resWithFX.JobLossRunway.BaselineFullMonths, 4)

		// Negative (overdrawn) cash yields 0 months and full target + overdraft shortfall.
		hNeg, _ := openUmbrellaLifeTestHousehold(t, "memory")
		if _, err := hNeg.SetOpeningCash(ctx, "2026-06-01", USDFromCents(-50_000), ""); err != nil {
			t.Fatal(err)
		}
		resNeg, err := hNeg.AssessHouseholdRisk(ctx, AssessHouseholdRiskRequest{
			AsOf:                    "2026-06-15",
			BaselineMonthlySpendUSD: &spend,
			TargetRunwayMonths:      riskIntPtr(6),
		})
		if err != nil {
			t.Fatal(err)
		}
		assertKnownUSD(t, "negative liquidCashUsd", resNeg.JobLossRunway.LiquidCashUSD, -50_000)
		assertIntPtr(t, "negative fullMonths", resNeg.JobLossRunway.BaselineFullMonths, 0)
		assertIntPtr(t, "negative hundredths", resNeg.JobLossRunway.BaselineRunwayMonthsHundredths, 0)
		assertKnownUSD(t, "negative shortfall", resNeg.JobLossRunway.BaselineShortfallUSD, 2_450_000)
		assertBoolPtr(t, "negative meetsBaselineTarget", resNeg.JobLossRunway.MeetsBaselineTarget, false)
	})

	t.Run("deposit_bank_register_and_transfer_in_transit", func(t *testing.T) {
		h, _ := openUmbrellaLifeTestHousehold(t, "memory")
		ctx := t.Context()

		checking := readTransitStatement[BankStatementRequest](t, "owned-transfer-checking")
		savings := readTransitStatement[BankStatementRequest](t, "owned-transfer-savings")
		for _, req := range []BankStatementRequest{checking, savings} {
			if _, err := h.ImportBankStatement(ctx, req); err != nil {
				t.Fatalf("ImportBankStatement(%s): %v", req.Destination, err)
			}
		}
		for _, acct := range []struct {
			id    string
			cents int64
		}{{checking.Destination, 100_000}, {savings.Destination, 25_000}} {
			bal := USDFromCents(acct.cents)
			if _, err := h.FinishBankReconciliation(ctx, BankReconciliationRequest{
				Destination: acct.id,
				Date:        "2024-02-01",
				BankClose:   &bal,
				Opening:     &DatedCash{Date: "2024-02-01", Amount: bal},
			}); err != nil {
				t.Fatalf("FinishBankReconciliation(%s): %v", acct.id, err)
			}
		}
		spend := USDFromCents(25_000) // $250/mo
		// On 2024-02-07: checking=$700 + savings=$250 + transfer-in-transit=$300 = $1,250.00 -> 5 full months.
		res, err := h.AssessHouseholdRisk(ctx, AssessHouseholdRiskRequest{
			AsOf:                    "2024-02-07",
			BaselineMonthlySpendUSD: &spend,
			TargetRunwayMonths:      riskIntPtr(5),
		})
		if err != nil {
			t.Fatalf("AssessHouseholdRisk(transit): %v", err)
		}
		if res.JobLossRunway.Status != RiskStatusReady {
			t.Fatalf("transit status = %q, want ready", res.JobLossRunway.Status)
		}
		assertKnownUSD(t, "transit liquidCashUsd", res.JobLossRunway.LiquidCashUSD, 125_000)
		assertIntPtr(t, "transit baselineFullMonths", res.JobLossRunway.BaselineFullMonths, 5)
		assertBoolPtr(t, "transit meetsBaselineTarget", res.JobLossRunway.MeetsBaselineTarget, true)
	})
}

func seedUnifiedR1ThroughR4Household(t *testing.T, h *Household) {
	t.Helper()
	ctx := t.Context()

	mustSaveRiskPerson(t, h, "alex", "Alex Rivera")
	mustSaveRiskPerson(t, h, "sam", "Sam Rivera")

	// Cash: $29,999.99 (Case R-4 1-cent boundary).
	if _, err := h.SetOpeningCash(ctx, "2026-06-01", USDFromCents(2_999_999), ""); err != nil {
		t.Fatalf("SetOpeningCash: %v", err)
	}

	// Recurring expenses ($5,000.00/mo baseline, $4,000.00/mo reduced) + recurring income ($180,000.00/yr).
	for _, e := range []Entry{
		{ID: "housing", Name: "Housing", Kind: Expense, Amount: USDFromCents(300_000), Frequency: Monthly, StartDate: "2025-01-01"},
		{ID: "groceries", Name: "Groceries", Kind: Expense, Amount: USDFromCents(80_000), Frequency: Monthly, StartDate: "2025-01-01"},
		{ID: "term-prem", Name: "Term Life Premium", Kind: Expense, Amount: USDFromCents(240_000), Frequency: Annual, StartDate: "2025-01-01"},
		{ID: "dining", Name: "Dining", Kind: Expense, Category: "dining", Amount: USDFromCents(60_000), Frequency: Monthly, StartDate: "2025-01-01"},
		{ID: "travel", Name: "Travel", Kind: Expense, Category: "travel", Amount: USDFromCents(120_000), Frequency: Quarterly, StartDate: "2025-01-01"},
		{ID: "salary", Name: "Salary", Kind: Income, Amount: USDFromCents(1_500_000), Frequency: Monthly, StartDate: "2025-01-01"},
	} {
		if _, err := h.SaveEntry(ctx, e, ""); err != nil {
			t.Fatalf("SaveEntry(%s): %v", e.ID, err)
		}
	}

	// Case R-3 Brokerage ($800,000.00: ACME $100k, VTI $700k) + EquityGrants (unsettled $220k) + Quote ACME $150.
	if _, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{
		Account: InvestmentAccount{
			ID:          "taxable-main",
			Name:        "Taxable Brokerage",
			Owners:      []string{"Alex"},
			Institution: "Vanguard",
			Kind:        "brokerage",
			AsOf:        "2026-06-15",
			Balance:     KnownBalance(USDFromCents(80_000_000)),
			Holdings: []InvestmentHolding{
				{Name: "Acme Corp", Symbol: "ACME", Value: USDFromCents(10_000_000)},
				{Name: "Vanguard Total Stock", Symbol: "VTI", Value: USDFromCents(70_000_000)},
			},
		},
	}); err != nil {
		t.Fatalf("SaveInvestmentAccount: %v", err)
	}
	if _, err := h.SaveEquityGrant(ctx, SaveEquityGrantRequest{
		Grant: EquityGrant{
			ID: "acme-rsu", Kind: "rsu", Symbol: "ACME", Owner: "Alex", GrantDate: "2024-06-01",
			TotalShares: WholeShares(2000),
			VestingSchedule: []EquityVestTranche{
				{ID: "t1", VestDate: "2025-06-01", Shares: WholeShares(1000)},
				{ID: "t2", VestDate: "2027-06-01", Shares: WholeShares(1000)},
			},
		},
	}); err != nil {
		t.Fatalf("SaveEquityGrant(acme-rsu): %v", err)
	}
	strike80 := mustUnitPrice(t, "80.00")
	if _, err := h.SaveEquityGrant(ctx, SaveEquityGrantRequest{
		Grant: EquityGrant{
			ID: "acme-iso", Kind: "iso", Symbol: "ACME", Owner: "Alex", GrantDate: "2024-06-01",
			ExpirationDate: "2034-06-01", TotalShares: WholeShares(1000), StrikePrice: &strike80,
		},
	}); err != nil {
		t.Fatalf("SaveEquityGrant(acme-iso): %v", err)
	}
	strike250 := mustUnitPrice(t, "250.00")
	if _, err := h.SaveEquityGrant(ctx, SaveEquityGrantRequest{
		Grant: EquityGrant{
			ID: "acme-iso-uw", Kind: "iso", Symbol: "ACME", Owner: "Alex", GrantDate: "2024-06-01",
			ExpirationDate: "2034-06-01", TotalShares: WholeShares(500), StrikePrice: &strike250,
		},
	}); err != nil {
		t.Fatalf("SaveEquityGrant(acme-iso-uw): %v", err)
	}
	if _, err := h.SaveQuotes(ctx, []QuoteObservation{{
		Symbol: "ACME", AsOf: time.Date(2026, 6, 15, 0, 0, 0, 0, time.UTC), Price: mustUnitPrice(t, "150.00"), Source: "test",
	}}); err != nil {
		t.Fatalf("SaveQuotes: %v", err)
	}

	// Case R-1 OtherAsset ($100,000.00), RealEstateProperty main-home (purchasePrice $450k), Mortgage ($400,000.00).
	val100k := USDFromCents(10_000_000)
	if _, err := h.SaveOtherAsset(ctx, SaveOtherAssetRequest{
		Payload: OtherAsset{
			ID: "art-1", Name: "Fine Art", Kind: OtherAssetCollectible,
			ValuationUSD: &val100k, ValuedAsOf: "2026-06-01",
		},
		EffectiveAt: "2026-06-01",
	}); err != nil {
		t.Fatalf("SaveOtherAsset: %v", err)
	}
	if _, err := h.SaveRealEstateProperty(ctx, SaveRealEstatePropertyRequest{
		Property: RealEstateProperty{
			ID: "main-home", Name: "Main Home", Kind: "primary_residence", Owner: "Alex",
			PurchaseDate: "2020-01-01", PurchasePrice: USDFromCents(45_000_000),
			PrimaryResidenceStartDate: "2020-01-01", PrimaryResidenceEndDate: "2050-01-01",
		},
	}); err != nil {
		t.Fatalf("SaveRealEstateProperty: %v", err)
	}
	if _, err := h.SaveLenderLoan(ctx, LenderLoan{
		ID: "mort-1", Date: "2026-06-01",
		Principal: USDFromCents(40_000_000),
	}); err != nil {
		t.Fatalf("SaveLenderLoan: %v", err)
	}

	// Policies covering R-1 (umbrella $1M), R-2 (term-port, term-emp, term-exp), R-4 (ltd-emp).
	ben := &PolicyBeneficiaries{Primary: []PolicyBeneficiaryShare{{EntityID: "sam", Bps: 10000}}}
	for _, p := range []InsurancePolicy{
		{
			ID: "umb-1", Kind: InsurancePolicyUmbrella, Carrier: "SafeCo", PolicyNumber: "UM-9001",
			EmployerSponsored: false, InsuredEntityID: "alex", OwnerEntityID: "alex",
			CoverageAmount: USDFromCents(100_000_000), Deductible: USDFromCents(0), AnnualPremium: USDFromCents(0),
			RenewalDate: "2026-01-01",
		},
		{
			ID: "term-port", Kind: InsurancePolicyTermLife, Carrier: "Acme Life", PolicyNumber: "TL-9002",
			EmployerSponsored: false, InsuredEntityID: "alex", OwnerEntityID: "alex",
			LinkedExpenseID: "term-prem", CoverageAmount: USDFromCents(100_000_000),
			Deductible: USDFromCents(0), AnnualPremium: USDFromCents(240_000),
			RenewalDate: "2026-01-01", TermEndDate: "2028-06-15", Beneficiaries: ben,
		},
		{
			ID: "term-emp", Kind: InsurancePolicyTermLife, Carrier: "Group Life", PolicyNumber: "GE-9003",
			EmployerSponsored: true, InsuredEntityID: "alex", OwnerEntityID: "alex",
			CoverageAmount: USDFromCents(80_000_000), Deductible: USDFromCents(0), AnnualPremium: USDFromCents(0),
			RenewalDate: "2026-01-01", TermEndDate: "2035-12-31", Beneficiaries: ben,
		},
		{
			ID: "term-exp", Kind: InsurancePolicyTermLife, Carrier: "Old Life", PolicyNumber: "EX-9004",
			EmployerSponsored: false, InsuredEntityID: "alex", OwnerEntityID: "alex",
			CoverageAmount: USDFromCents(50_000_000), Deductible: USDFromCents(0), AnnualPremium: USDFromCents(0),
			RenewalDate: "2025-06-14", TermEndDate: "2026-06-14", Beneficiaries: ben,
		},
		{
			ID: "ltd-emp", Kind: InsurancePolicyDisability, Carrier: "Group LTD", PolicyNumber: "LD-9005",
			EmployerSponsored: true, InsuredEntityID: "alex", OwnerEntityID: "alex",
			CoverageAmount: USDFromCents(9_600_000), Deductible: USDFromCents(0), AnnualPremium: USDFromCents(0),
			RenewalDate: "2026-01-01",
		},
	} {
		if _, err := h.SaveInsurancePolicy(ctx, SaveInsurancePolicyRequest{
			Payload: p, EffectiveAt: "2025-01-01",
		}); err != nil {
			t.Fatalf("SaveInsurancePolicy(%s): %v", p.ID, err)
		}
	}
}

func TestAssessHouseholdRiskUnifiedR1ThroughR4AndSnapshot(t *testing.T) {
	t.Parallel()

	backends := []string{"memory", "sqlite"}
	var baselineIncomplete []byte
	var baselineComplete []byte

	for _, backend := range backends {
		t.Run(backend, func(t *testing.T) {
			rawH, rawSt := openUmbrellaLifeTestHousehold(t, backend)
			_ = rawH
			counted := &countingRiskStore{Store: rawSt}
			h, err := WithStore(counted)
			if err != nil {
				t.Fatal(err)
			}
			ctx := t.Context()

			seedUnifiedR1ThroughR4Household(t, h)

			stateBefore, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatalf("StateSummary before: %v", err)
			}

			// Invalid request fails before opening any transaction.
			viewsBefore := counted.views.Load()
			updatesBefore := counted.updates.Load()
			if _, err := h.AssessHouseholdRisk(ctx, AssessHouseholdRiskRequest{AsOf: "2026-02-30"}); !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("invalid asOf err = %v, want ErrInvalidInput", err)
			}
			if counted.views.Load() != viewsBefore || counted.updates.Load() != updatesBefore {
				t.Fatalf("invalid request opened store transaction")
			}

			// 1. Omitting RealEstateMarketValues -> Complete=false (umbrella incomplete), 1 single View tx, 0 updates.
			reqIncomplete := AssessHouseholdRiskRequest{
				AsOf:                      "2026-06-15",
				ExcludeDiversifiedSymbols: []string{"VTI"},
				DiscretionaryCategories:   []string{"dining", "travel"},
				TargetRunwayMonths:        riskIntPtr(6),
			}
			viewsBefore = counted.views.Load()
			updatesBefore = counted.updates.Load()
			resInc, err := h.AssessHouseholdRisk(ctx, reqIncomplete)
			if err != nil {
				t.Fatalf("AssessHouseholdRisk(incomplete): %v", err)
			}
			if gotViews := counted.views.Load() - viewsBefore; gotViews != 1 {
				t.Fatalf("AssessHouseholdRisk opened %d View transactions, want exactly 1", gotViews)
			}
			if gotUpdates := counted.updates.Load() - updatesBefore; gotUpdates != 0 {
				t.Fatalf("AssessHouseholdRisk opened %d Update transactions, want 0", gotUpdates)
			}
			if resInc.Complete {
				t.Fatalf("incomplete result Complete = true, want false")
			}
			if resInc.Umbrella.Status != RiskStatusIncomplete {
				t.Fatalf("umbrella.status = %q, want incomplete", resInc.Umbrella.Status)
			}
			// Financial net worth without main-home: $29,999.99 + $800,000 + $100,000 - $400,000 = $529,999.99.
			if resInc.Umbrella.KnownNetWorthUSD.Cents() != 52_999_999 {
				t.Fatalf("knownNetWorthUsd = %s, want $529,999.99", resInc.Umbrella.KnownNetWorthUSD.String())
			}
			assertUnknownBalance(t, "incomplete netWorthUsd", resInc.Umbrella.NetWorthUSD)

			// 2. Supplying RealEstateMarketValues -> Complete=true across all 4 sub-diagnostics in 1 single View tx.
			reqComplete := reqIncomplete
			reqComplete.RealEstateMarketValues = map[string]USD{"main-home": USDFromCents(50_000_000)}
			viewsBefore = counted.views.Load()
			updatesBefore = counted.updates.Load()
			res, err := h.AssessHouseholdRisk(ctx, reqComplete)
			if err != nil {
				t.Fatalf("AssessHouseholdRisk(complete): %v", err)
			}
			if gotViews := counted.views.Load() - viewsBefore; gotViews != 1 {
				t.Fatalf("AssessHouseholdRisk(complete) opened %d View transactions, want 1", gotViews)
			}
			if gotUpdates := counted.updates.Load() - updatesBefore; gotUpdates != 0 {
				t.Fatalf("AssessHouseholdRisk(complete) opened %d Update transactions, want 0", gotUpdates)
			}
			if !res.Complete {
				t.Fatalf("complete result Complete = false, want true (statuses: umb=%s life=%s conc=%s run=%s)",
					res.Umbrella.Status, res.LifeAndExpiry.Status, res.Concentration.Status, res.JobLossRunway.Status)
			}

			// Policy summary: 4 active (2 portable: umb-1, term-port; 2 employer: term-emp, ltd-emp), 1 expired (term-exp).
			if res.PolicySummary.ActivePolicyCount != 4 || res.PolicySummary.PortablePolicyCount != 2 ||
				res.PolicySummary.EmployerSponsoredPolicyCount != 2 || res.PolicySummary.ExpiredPolicyCount != 1 {
				t.Fatalf("unexpected policySummary: %+v", res.PolicySummary)
			}

			// R-1 Umbrella: net worth = $529,999.99 + $500,000.00 = $1,029,999.99; umbrella = $1,000,000.00;
			// rawGap = $29,999.99; recommended = $2,000,000.00; recGap = $1,000,000.00; ratio = round(100000000*10000/102999999) = 9709 bps.
			assertKnownUSD(t, "netWorthUsd", res.Umbrella.NetWorthUSD, 102_999_999)
			assertKnownUSD(t, "rawNetWorthGapUsd", res.Umbrella.RawNetWorthGapUSD, 2_999_999)
			assertKnownUSD(t, "recommendedCoverageUsd", res.Umbrella.RecommendedCoverageUSD, 200_000_000)
			assertKnownUSD(t, "recommendedGapUsd", res.Umbrella.RecommendedGapUSD, 100_000_000)
			assertIntPtr(t, "coverageRatioBps", res.Umbrella.CoverageRatioBps, 9709)

			// R-2 Life & Expiry: $180k income * 10 = $1.8M target, portable $1M, emp $800k -> totalGap $0, portableGap $800k.
			assertKnownUSD(t, "totalLifeCoverageGapUsd", res.LifeAndExpiry.TotalLifeCoverageGapUSD, 0)
			assertKnownUSD(t, "portableLifeCoverageGapUsd", res.LifeAndExpiry.PortableLifeCoverageGapUSD, 80_000_000)

			// R-3 Concentration: ACME 3137 bps (breaches both), VTI 6863 bps (diversified), settled excluded 1000.
			assertKnownUSD(t, "denominator", res.Concentration.TotalPortfolioDenominatorUSD, 102_000_000)
			assertIntPtr(t, "employerEquityBps", res.Concentration.EmployerEquityConcentrationBps, 3137)
			if !res.Concentration.BreachesEmployerEquityThreshold {
				t.Fatalf("expected employer equity breach")
			}
			if res.Concentration.SettledGrantSharesExcluded.String() != "1000" {
				t.Fatalf("settledGrantSharesExcluded = %s, want 1000", res.Concentration.SettledGrantSharesExcluded.String())
			}

			// R-4 Runway: $29,999.99 cash, $5,000/mo baseline -> 5 full months, 600 hundredths, $0.01 shortfall, meets=false.
			assertIntPtr(t, "baselineFullMonths", res.JobLossRunway.BaselineFullMonths, 5)
			assertIntPtr(t, "baselineHundredths", res.JobLossRunway.BaselineRunwayMonthsHundredths, 600)
			assertKnownUSD(t, "baselineShortfallUsd", res.JobLossRunway.BaselineShortfallUSD, 1)
			assertBoolPtr(t, "meetsBaselineTarget", res.JobLossRunway.MeetsBaselineTarget, false)
			assertIntPtr(t, "reducedFullMonths", res.JobLossRunway.ReducedFullMonths, 7)
			assertIntPtr(t, "reducedHundredths", res.JobLossRunway.ReducedRunwayMonthsHundredths, 750)
			assertBoolPtr(t, "meetsReducedTarget", res.JobLossRunway.MeetsReducedTarget, true)
			assertCaseR4LapsedPolicies(t, res.JobLossRunway)

			// Diagnostics strictly sorted by (domain, code, subjectRef) and equal to union of sub-diagnostics.
			expectedDiags := make([]RiskDiagnostic, 0)
			expectedDiags = append(expectedDiags, res.Umbrella.Diagnostics...)
			expectedDiags = append(expectedDiags, res.LifeAndExpiry.Diagnostics...)
			expectedDiags = append(expectedDiags, res.Concentration.Diagnostics...)
			expectedDiags = append(expectedDiags, res.JobLossRunway.Diagnostics...)
			sortRiskDiagnostics(expectedDiags)
			if !reflect.DeepEqual(res.Diagnostics, expectedDiags) {
				t.Fatalf("top-level Diagnostics mismatch:\ngot:  %+v\nwant: %+v", res.Diagnostics, expectedDiags)
			}
			for i := 1; i < len(res.Diagnostics); i++ {
				prev, cur := res.Diagnostics[i-1], res.Diagnostics[i]
				if prev.Domain > cur.Domain ||
					(prev.Domain == cur.Domain && prev.Code > cur.Code) ||
					(prev.Domain == cur.Domain && prev.Code == cur.Code && prev.SubjectRef > cur.SubjectRef) {
					t.Fatalf("top-level Diagnostics not sorted at %d: %+v > %+v", i, prev, cur)
				}
			}

			// Internal assessHouseholdRiskTx helper produces identical result inside an external View.
			var txRes AssessHouseholdRiskResult
			if err := rawSt.View(ctx, func(tx household.Reader) error {
				var err error
				txRes, err = assessHouseholdRiskTx(ctx, tx, reqComplete)
				return err
			}); err != nil {
				t.Fatalf("assessHouseholdRiskTx: %v", err)
			}
			if !reflect.DeepEqual(txRes, res) {
				t.Fatalf("assessHouseholdRiskTx mismatch:\ngot:  %+v\nwant: %+v", txRes, res)
			}

			// Zero store mutations verified by StateSummary digest parity.
			stateAfter, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatalf("StateSummary after: %v", err)
			}
			if !reflect.DeepEqual(stateAfter, stateBefore) {
				t.Fatalf("StateSummary changed after read-only AssessHouseholdRisk:\nbefore: %+v\nafter:  %+v", stateBefore, stateAfter)
			}

			rawInc, err := json.Marshal(resInc)
			if err != nil {
				t.Fatal(err)
			}
			rawComp, err := json.Marshal(res)
			if err != nil {
				t.Fatal(err)
			}
			if baselineIncomplete == nil {
				baselineIncomplete = rawInc
				baselineComplete = rawComp
			} else {
				if !bytes.Equal(rawInc, baselineIncomplete) {
					t.Fatalf("backend %s incomplete result diverged:\ngot:  %s\nwant: %s", backend, rawInc, baselineIncomplete)
				}
				if !bytes.Equal(rawComp, baselineComplete) {
					t.Fatalf("backend %s complete result diverged:\ngot:  %s\nwant: %s", backend, rawComp, baselineComplete)
				}
			}
		})
	}
}

func TestAssessHouseholdRiskCompleteWithNotApplicable(t *testing.T) {
	t.Parallel()

	st := memory.New()
	h, err := WithStore(st)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = h.Close() })
	ctx := t.Context()

	// Opening cash $30,000.00, no brokerage/grants -> concentration is not_applicable,
	// while umbrella, life (with income), and runway (with spend) are ready -> Complete MUST be true.
	if _, err := h.SetOpeningCash(ctx, "2026-06-01", USDFromCents(3_000_000), ""); err != nil {
		t.Fatal(err)
	}
	inc := USDFromCents(10_000_000)
	spend := USDFromCents(500_000)
	res, err := h.AssessHouseholdRisk(ctx, AssessHouseholdRiskRequest{
		AsOf:                     "2026-06-15",
		AnnualHouseholdIncomeUSD: &inc,
		BaselineMonthlySpendUSD:  &spend,
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Concentration.Status != RiskStatusNotApplicable {
		t.Fatalf("concentration status = %q, want not_applicable", res.Concentration.Status)
	}
	if !res.Complete {
		t.Fatalf("Complete = false when sub-diagnostics are ready/not_applicable, want true")
	}
}
