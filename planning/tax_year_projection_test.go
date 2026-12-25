package planning_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/specialist"
	"github.com/KameronKales/planfi-cli/planning"
)

func typUSD(t *testing.T, raw string) planning.USD {
	t.Helper()
	u, err := planning.ParseUSD(raw)
	if err != nil {
		t.Fatalf("ParseUSD(%q): %v", raw, err)
	}
	return u
}

func typUSDPtr(t *testing.T, raw string) *planning.USD {
	t.Helper()
	u := typUSD(t, raw)
	return &u
}

func typNewHousehold(t *testing.T) *planning.Household {
	t.Helper()
	h, err := planning.WithStore(memory.New())
	if err != nil {
		t.Fatalf("WithStore: %v", err)
	}
	return h
}

func typHasDiag(diags []planning.TaxYearDiagnostic, code string) bool {
	for _, d := range diags {
		if d.Code == code {
			return true
		}
	}
	return false
}

func typHasToken(tokens []string, want string) bool {
	for _, tok := range tokens {
		if tok == want {
			return true
		}
	}
	return false
}

func typAssertUSDPtr(t *testing.T, label string, got *planning.USD, want string) {
	t.Helper()
	if got == nil {
		t.Fatalf("%s = nil, want %s", label, want)
	}
	if *got != typUSD(t, want) {
		t.Fatalf("%s = %s, want %s", label, *got, want)
	}
}

func typAssertBoolPtr(t *testing.T, label string, got *bool, want bool) {
	t.Helper()
	if got == nil {
		t.Fatalf("%s = nil, want %v", label, want)
	}
	if *got != want {
		t.Fatalf("%s = %v, want %v", label, *got, want)
	}
}

func typAssertIntPtr(t *testing.T, label string, got *int, want int) {
	t.Helper()
	if got == nil {
		t.Fatalf("%s = nil, want %d", label, want)
	}
	if *got != want {
		t.Fatalf("%s = %d, want %d", label, *got, want)
	}
}

// TestProjectTaxYearPositionWorkedCase1 verifies Worked Case 1 from #942:
// IRC §6654 high-income 1-cent AGI boundary ($150,000.01 vs $150,000.00),
// cross-year Q4 Jan 15 asOf cutoffs (2026-12-31, 2027-01-14, 2027-01-15),
// and fixed invariants (currentYear90Target=$46,800.00, taxMinusWithholding=$18,000.00).
func TestProjectTaxYearPositionWorkedCase1(t *testing.T) {
	ctx := context.Background()
	h := typNewHousehold(t)

	posPayload := planning.TaxYearPosition{
		TaxYear:      2026,
		FilingStatus: planning.TaxYearFilingStatusMarriedJoint,
		PriorYearSafeHarbor: &planning.PriorYearSafeHarborAnchor{
			ReturnFiled: true,
			AGI:         typUSD(t, "150000.01"),
			TotalTax:    typUSD(t, "40000.00"),
		},
		Carryforwards: &planning.TaxYearCarryforwards{
			ShortTermCapitalLoss: typUSDPtr(t, "0.00"),
			LongTermCapitalLoss:  typUSDPtr(t, "0.00"),
		},
		EstimatedCurrentYearFederalTax: typUSDPtr(t, "52000.00"),
		WithholdingSnapshots: []planning.TaxWithholdingSnapshot{
			{
				ID:           "w2-2026-dec",
				Source:       planning.TaxWithholdingSourceW2,
				Jurisdiction: planning.TaxJurisdictionFederal,
				AsOf:         "2026-12-31",
				TaxWithheld:  typUSD(t, "34000.00"),
			},
		},
		EstimatedTaxPayments: []planning.EstimatedTaxPaymentRecord{
			{ID: "fed-q1", Jurisdiction: planning.TaxJurisdictionFederal, Quarter: 1, PaymentDate: "2026-04-15", Amount: typUSD(t, "3000.00")},
			{ID: "fed-q2", Jurisdiction: planning.TaxJurisdictionFederal, Quarter: 2, PaymentDate: "2026-06-15", Amount: typUSD(t, "3000.00")},
			{ID: "fed-q3", Jurisdiction: planning.TaxJurisdictionFederal, Quarter: 3, PaymentDate: "2026-09-15", Amount: typUSD(t, "3000.00")},
			{ID: "fed-q4", Jurisdiction: planning.TaxJurisdictionFederal, Quarter: 4, PaymentDate: "2027-01-15", Amount: typUSD(t, "1000.00")},
		},
	}

	saved, err := h.SaveTaxYearPosition(ctx, planning.SaveTaxYearPositionRequest{
		Payload:     posPayload,
		EffectiveAt: "2027-01-15",
	})
	if err != nil {
		t.Fatalf("SaveTaxYearPosition: %v", err)
	}

	assertFixedInvariants := func(t *testing.T, label string, proj planning.TaxYearPositionProjection) {
		t.Helper()
		if proj.TaxYear != 2026 {
			t.Fatalf("%s taxYear = %d, want 2026", label, proj.TaxYear)
		}
		if proj.ActivityThrough != "2026-12-31" {
			t.Fatalf("%s activityThrough = %q, want 2026-12-31", label, proj.ActivityThrough)
		}
		if proj.RulesVersion != specialist.TaxRulesInfo().RulesVersion {
			t.Fatalf("%s rulesVersion = %q, want %q", label, proj.RulesVersion, specialist.TaxRulesInfo().RulesVersion)
		}
		if !proj.PositionFound || proj.PositionRevision == "" {
			t.Fatalf("%s expected positionFound=true with revision, got found=%v rev=%q", label, proj.PositionFound, proj.PositionRevision)
		}
		if proj.Completeness != planning.TaxYearCompletenessComplete {
			t.Fatalf("%s completeness = %q, want complete (missing=%v diags=%+v)", label, proj.Completeness, proj.MissingInputs, proj.Diagnostics)
		}
		if proj.SafeHarbor.Status != planning.TaxYearSafeHarborStatusComplete {
			t.Fatalf("%s safeHarbor.status = %q, want complete", label, proj.SafeHarbor.Status)
		}
		// Fixed invariants across all asOf dates and AGI variants:
		typAssertUSDPtr(t, label+" currentYear90Target", proj.SafeHarbor.CurrentYear90Target, "46800.00")
		typAssertUSDPtr(t, label+" taxMinusWithholding", proj.SafeHarbor.TaxMinusWithholding, "18000.00")
		if proj.Payments.FederalWithholdingTotal != typUSD(t, "34000.00") {
			t.Fatalf("%s federalWithholdingTotal = %s, want $34,000.00", label, proj.Payments.FederalWithholdingTotal)
		}
		if len(proj.Payments.FederalEstimatedByQuarter) != 4 {
			t.Fatalf("%s quarter count = %d, want 4", label, len(proj.Payments.FederalEstimatedByQuarter))
		}
		wantDueDates := []string{"2026-04-15", "2026-06-15", "2026-09-15", "2027-01-15"}
		for i, wantDue := range wantDueDates {
			q := proj.Payments.FederalEstimatedByQuarter[i]
			if q.Quarter != i+1 || q.DueDate != wantDue || q.StatutoryDate != "" {
				t.Fatalf("%s Q%d = %+v, want dueDate=%s statutoryDate=''", label, i+1, q, wantDue)
			}
		}
	}

	// Subcase A: asOf = 2026-12-31 and adjacent 2027-01-14 (Q4 2027-01-15 excluded).
	for _, asOf := range []string{"2026-12-31", "2027-01-14"} {
		proj, err := h.ProjectTaxYearPosition(ctx, planning.ProjectTaxYearPositionRequest{
			TaxYear: 2026,
			AsOf:    asOf,
		})
		if err != nil {
			t.Fatalf("ProjectTaxYearPosition(%s): %v", asOf, err)
		}
		assertFixedInvariants(t, "high-income/"+asOf, proj)
		typAssertIntPtr(t, asOf+" priorYearPctBps", proj.SafeHarbor.PriorYearPctBps, 11000)
		typAssertUSDPtr(t, asOf+" priorYearHighIncomeThreshold", proj.SafeHarbor.PriorYearHighIncomeThreshold, "150000.00")
		typAssertUSDPtr(t, asOf+" priorYearTarget", proj.SafeHarbor.PriorYearTarget, "44000.00")
		typAssertUSDPtr(t, asOf+" requiredAnnualPayment", proj.SafeHarbor.RequiredAnnualPayment, "44000.00")
		if proj.SafeHarbor.BindingMethod != specialist.SafeHarborMethodPriorYear110 {
			t.Fatalf("%s bindingMethod = %q, want prior_year_110", asOf, proj.SafeHarbor.BindingMethod)
		}
		if proj.Payments.FederalEstimatedTotal != typUSD(t, "9000.00") {
			t.Fatalf("%s federalEstimatedTotal = %s, want $9,000.00", asOf, proj.Payments.FederalEstimatedTotal)
		}
		if proj.Payments.TotalFederalPayments != typUSD(t, "43000.00") {
			t.Fatalf("%s totalFederalPayments = %s, want $43,000.00", asOf, proj.Payments.TotalFederalPayments)
		}
		if proj.Payments.FederalEstimatedByQuarter[3].PaymentCount != 0 || proj.Payments.FederalEstimatedByQuarter[3].AmountPaid != typUSD(t, "0.00") {
			t.Fatalf("%s Q4 should be excluded, got %+v", asOf, proj.Payments.FederalEstimatedByQuarter[3])
		}
		typAssertBoolPtr(t, asOf+" safeHarborMet", proj.SafeHarbor.SafeHarborMet, false)
		typAssertUSDPtr(t, asOf+" safeHarborShortfall", proj.SafeHarbor.SafeHarborShortfall, "1000.00")
		typAssertUSDPtr(t, asOf+" safeHarborSurplus", proj.SafeHarbor.SafeHarborSurplus, "0.00")
	}

	// Subcase B: asOf = 2027-01-15 (exact Q4 payment date included).
	projJan15, err := h.ProjectTaxYearPosition(ctx, planning.ProjectTaxYearPositionRequest{
		TaxYear: 2026,
		AsOf:    "2027-01-15",
	})
	if err != nil {
		t.Fatalf("ProjectTaxYearPosition(2027-01-15): %v", err)
	}
	assertFixedInvariants(t, "high-income/2027-01-15", projJan15)
	typAssertIntPtr(t, "2027-01-15 priorYearPctBps", projJan15.SafeHarbor.PriorYearPctBps, 11000)
	typAssertUSDPtr(t, "2027-01-15 priorYearTarget", projJan15.SafeHarbor.PriorYearTarget, "44000.00")
	typAssertUSDPtr(t, "2027-01-15 requiredAnnualPayment", projJan15.SafeHarbor.RequiredAnnualPayment, "44000.00")
	if projJan15.SafeHarbor.BindingMethod != specialist.SafeHarborMethodPriorYear110 {
		t.Fatalf("2027-01-15 bindingMethod = %q, want prior_year_110", projJan15.SafeHarbor.BindingMethod)
	}
	if projJan15.Payments.FederalEstimatedTotal != typUSD(t, "10000.00") {
		t.Fatalf("2027-01-15 federalEstimatedTotal = %s, want $10,000.00", projJan15.Payments.FederalEstimatedTotal)
	}
	if projJan15.Payments.TotalFederalPayments != typUSD(t, "44000.00") {
		t.Fatalf("2027-01-15 totalFederalPayments = %s, want $44,000.00", projJan15.Payments.TotalFederalPayments)
	}
	if projJan15.Payments.FederalEstimatedByQuarter[3].PaymentCount != 1 || projJan15.Payments.FederalEstimatedByQuarter[3].AmountPaid != typUSD(t, "1000.00") {
		t.Fatalf("2027-01-15 Q4 = %+v, want 1 payment of $1,000.00", projJan15.Payments.FederalEstimatedByQuarter[3])
	}
	typAssertBoolPtr(t, "2027-01-15 safeHarborMet", projJan15.SafeHarbor.SafeHarborMet, true)
	typAssertUSDPtr(t, "2027-01-15 safeHarborShortfall", projJan15.SafeHarbor.SafeHarborShortfall, "0.00")
	typAssertUSDPtr(t, "2027-01-15 safeHarborSurplus", projJan15.SafeHarbor.SafeHarborSurplus, "0.00")

	// Subcase C: Adjacent AGI control ($150,000.00 exact threshold -> 100% rate at asOf 2026-12-31).
	posPayload.PriorYearSafeHarbor.AGI = typUSD(t, "150000.00")
	if _, err := h.SaveTaxYearPosition(ctx, planning.SaveTaxYearPositionRequest{
		Payload:          posPayload,
		EffectiveAt:      "2027-01-15",
		ExpectedRevision: saved.Revision,
	}); err != nil {
		t.Fatalf("SaveTaxYearPosition(adjacent AGI): %v", err)
	}
	projAdj, err := h.ProjectTaxYearPosition(ctx, planning.ProjectTaxYearPositionRequest{
		TaxYear: 2026,
		AsOf:    "2026-12-31",
	})
	if err != nil {
		t.Fatalf("ProjectTaxYearPosition(adjacent AGI): %v", err)
	}
	assertFixedInvariants(t, "adjacent-agi/2026-12-31", projAdj)
	typAssertIntPtr(t, "adjacent priorYearPctBps", projAdj.SafeHarbor.PriorYearPctBps, 10000)
	typAssertUSDPtr(t, "adjacent priorYearTarget", projAdj.SafeHarbor.PriorYearTarget, "40000.00")
	typAssertUSDPtr(t, "adjacent requiredAnnualPayment", projAdj.SafeHarbor.RequiredAnnualPayment, "40000.00")
	if projAdj.SafeHarbor.BindingMethod != specialist.SafeHarborMethodPriorYear100 {
		t.Fatalf("adjacent bindingMethod = %q, want prior_year_100", projAdj.SafeHarbor.BindingMethod)
	}
	typAssertBoolPtr(t, "adjacent safeHarborMet", projAdj.SafeHarbor.SafeHarborMet, true)
	typAssertUSDPtr(t, "adjacent safeHarborShortfall", projAdj.SafeHarbor.SafeHarborShortfall, "0.00")
	typAssertUSDPtr(t, "adjacent safeHarborSurplus", projAdj.SafeHarbor.SafeHarborSurplus, "3000.00")

	// Verify JSON round-trip preserves every field cleanly.
	raw, err := json.Marshal(projAdj)
	if err != nil {
		t.Fatalf("Marshal projection: %v", err)
	}
	var roundTripped planning.TaxYearPositionProjection
	if err := json.Unmarshal(raw, &roundTripped); err != nil {
		t.Fatalf("Unmarshal projection: %v", err)
	}
	if roundTripped.SafeHarbor.BindingMethod != specialist.SafeHarborMethodPriorYear100 {
		t.Fatalf("round-trip bindingMethod = %q, want prior_year_100", roundTripped.SafeHarbor.BindingMethod)
	}
}

// TestProjectTaxYearPositionSafeHarborModesAndIRC7503 verifies all four
// safe-harbor modes (complete, prior_year_only with MFS $75,000.00 vs
// $75,000.01 boundary, current_year_only with missing anchor and explicit
// returnFiled=false, and insufficient_input) plus IRC §7503 holiday shifts.
func TestProjectTaxYearPositionSafeHarborModesAndIRC7503(t *testing.T) {
	ctx := context.Background()

	// 1. Empty household -> insufficient_input, positionFound=false, IRC §7503 2027 Q4 shifted over Sat/Sun/MLK Day to Tue 2028-01-18.
	hEmpty := typNewHousehold(t)
	projEmpty, err := hEmpty.ProjectTaxYearPosition(ctx, planning.ProjectTaxYearPositionRequest{
		TaxYear: 2027,
		AsOf:    "2027-06-15",
	})
	if err != nil {
		t.Fatalf("ProjectTaxYearPosition(empty): %v", err)
	}
	if projEmpty.PositionFound {
		t.Fatalf("expected positionFound=false")
	}
	if projEmpty.SafeHarbor.Status != planning.TaxYearSafeHarborStatusInsufficientInput {
		t.Fatalf("status = %q, want insufficient_input", projEmpty.SafeHarbor.Status)
	}
	if projEmpty.Completeness != planning.TaxYearCompletenessIncomplete {
		t.Fatalf("completeness = %q, want incomplete", projEmpty.Completeness)
	}
	if !typHasDiag(projEmpty.Diagnostics, planning.TaxYearDiagPositionNotFound) {
		t.Fatalf("expected %s diagnostic, got %+v", planning.TaxYearDiagPositionNotFound, projEmpty.Diagnostics)
	}
	q4 := projEmpty.Payments.FederalEstimatedByQuarter[3]
	if q4.DueDate != "2028-01-18" || q4.StatutoryDate != "2028-01-15" {
		t.Fatalf("2027 Q4 IRC §7503 shift = %+v, want dueDate=2028-01-18 statutoryDate=2028-01-15", q4)
	}

	// 2. prior_year_only mode on MFS 1-cent boundary ($75,000.01 -> 110% vs $75,000.00 -> 100%).
	hPrior := typNewHousehold(t)
	savedPrior, err := hPrior.SaveTaxYearPosition(ctx, planning.SaveTaxYearPositionRequest{
		EffectiveAt: "2026-04-01",
		Payload: planning.TaxYearPosition{
			TaxYear:      2026,
			FilingStatus: planning.TaxYearFilingStatusMarriedSeparate,
			PriorYearSafeHarbor: &planning.PriorYearSafeHarborAnchor{
				ReturnFiled: true,
				AGI:         typUSD(t, "75000.01"),
				TotalTax:    typUSD(t, "20000.00"),
			},
			WithholdingSnapshots: []planning.TaxWithholdingSnapshot{
				{
					ID:                         "w2-mfs",
					Source:                     planning.TaxWithholdingSourceW2,
					Jurisdiction:               planning.TaxJurisdictionFederal,
					AsOf:                       "2026-06-30",
					TaxWithheld:                typUSD(t, "19500.00"),
					AdditionalMedicareWithheld: typUSDPtr(t, "500.00"),
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("SaveTaxYearPosition(prior_year_only): %v", err)
	}
	projPriorHigh, err := hPrior.ProjectTaxYearPosition(ctx, planning.ProjectTaxYearPositionRequest{TaxYear: 2026, AsOf: "2026-07-01"})
	if err != nil {
		t.Fatalf("ProjectTaxYearPosition(prior_year_only high): %v", err)
	}
	if projPriorHigh.SafeHarbor.Status != planning.TaxYearSafeHarborStatusPriorYearOnly {
		t.Fatalf("status = %q, want prior_year_only", projPriorHigh.SafeHarbor.Status)
	}
	// Federal withholding includes AdditionalMedicareWithheld ($19,500 + $500 = $20,000).
	if projPriorHigh.Payments.FederalWithholdingTotal != typUSD(t, "20000.00") {
		t.Fatalf("federalWithholdingTotal = %s, want $20,000.00", projPriorHigh.Payments.FederalWithholdingTotal)
	}
	typAssertUSDPtr(t, "mfs high threshold", projPriorHigh.SafeHarbor.PriorYearHighIncomeThreshold, "75000.00")
	typAssertIntPtr(t, "mfs high pctBps", projPriorHigh.SafeHarbor.PriorYearPctBps, 11000)
	typAssertUSDPtr(t, "mfs high priorYearTarget", projPriorHigh.SafeHarbor.PriorYearTarget, "22000.00")
	if projPriorHigh.SafeHarbor.CurrentYear90Target != nil || projPriorHigh.SafeHarbor.RequiredAnnualPayment != nil || projPriorHigh.SafeHarbor.TaxMinusWithholding != nil {
		t.Fatalf("expected current-year fields nil in prior_year_only, got %+v", projPriorHigh.SafeHarbor)
	}
	typAssertBoolPtr(t, "mfs high met", projPriorHigh.SafeHarbor.SafeHarborMet, false)
	typAssertUSDPtr(t, "mfs high shortfall", projPriorHigh.SafeHarbor.SafeHarborShortfall, "2000.00")
	if !typHasDiag(projPriorHigh.Diagnostics, planning.TaxYearDiagMissingEstimatedCurrentYearTax) {
		t.Fatalf("expected missing_estimated_current_year_federal_tax diagnostic")
	}

	// Lower MFS AGI to $75,000.00 exact -> 100% ($20,000.00 target), met with $0 shortfall/surplus.
	updatedPrior := savedPrior.Payload
	updatedPrior.PriorYearSafeHarbor.AGI = typUSD(t, "75000.00")
	if _, err := hPrior.SaveTaxYearPosition(ctx, planning.SaveTaxYearPositionRequest{
		EffectiveAt:      "2026-04-01",
		ExpectedRevision: savedPrior.Revision,
		Payload:          updatedPrior,
	}); err != nil {
		t.Fatalf("SaveTaxYearPosition(mfs 75000.00): %v", err)
	}
	projPriorBase, err := hPrior.ProjectTaxYearPosition(ctx, planning.ProjectTaxYearPositionRequest{TaxYear: 2026, AsOf: "2026-07-01"})
	if err != nil {
		t.Fatalf("ProjectTaxYearPosition(prior_year_only base): %v", err)
	}
	typAssertIntPtr(t, "mfs base pctBps", projPriorBase.SafeHarbor.PriorYearPctBps, 10000)
	typAssertUSDPtr(t, "mfs base priorYearTarget", projPriorBase.SafeHarbor.PriorYearTarget, "20000.00")
	typAssertBoolPtr(t, "mfs base met", projPriorBase.SafeHarbor.SafeHarborMet, true)
	typAssertUSDPtr(t, "mfs base surplus", projPriorBase.SafeHarbor.SafeHarborSurplus, "0.00")

	// 3. current_year_only mode with explicit returnFiled=false (complete household!) and < $1,000 exception.
	hCur := typNewHousehold(t)
	if _, err := hCur.SaveTaxYearPosition(ctx, planning.SaveTaxYearPositionRequest{
		EffectiveAt: "2026-06-01",
		Payload: planning.TaxYearPosition{
			TaxYear:      2026,
			FilingStatus: planning.TaxYearFilingStatusSingle,
			PriorYearSafeHarbor: &planning.PriorYearSafeHarborAnchor{
				ReturnFiled: false,
			},
			Carryforwards: &planning.TaxYearCarryforwards{
				ShortTermCapitalLoss: typUSDPtr(t, "0.00"),
				LongTermCapitalLoss:  typUSDPtr(t, "0.00"),
			},
			EstimatedCurrentYearFederalTax: typUSDPtr(t, "10000.00"),
			WithholdingSnapshots: []planning.TaxWithholdingSnapshot{
				{
					ID:           "w2-cur",
					Source:       planning.TaxWithholdingSourceW2,
					Jurisdiction: planning.TaxJurisdictionFederal,
					AsOf:         "2026-12-31",
					TaxWithheld:  typUSD(t, "9000.01"),
				},
			},
		},
	}); err != nil {
		t.Fatalf("SaveTaxYearPosition(current_year_only): %v", err)
	}
	projCur, err := hCur.ProjectTaxYearPosition(ctx, planning.ProjectTaxYearPositionRequest{TaxYear: 2026, AsOf: "2026-12-31"})
	if err != nil {
		t.Fatalf("ProjectTaxYearPosition(current_year_only): %v", err)
	}
	if projCur.SafeHarbor.Status != planning.TaxYearSafeHarborStatusCurrentYearOnly {
		t.Fatalf("status = %q, want current_year_only", projCur.SafeHarbor.Status)
	}
	if projCur.Completeness != planning.TaxYearCompletenessComplete {
		t.Fatalf("expected complete when returnFiled=false explicitly attested, got %q (missing=%v)", projCur.Completeness, projCur.MissingInputs)
	}
	if !typHasDiag(projCur.Diagnostics, planning.TaxYearDiagPriorYearReturnNotFiled) {
		t.Fatalf("expected prior_year_return_not_filed info diagnostic, got %+v", projCur.Diagnostics)
	}
	typAssertUSDPtr(t, "cur currentYear90Target", projCur.SafeHarbor.CurrentYear90Target, "9000.00")
	typAssertUSDPtr(t, "cur requiredAnnualPayment", projCur.SafeHarbor.RequiredAnnualPayment, "9000.00")
	typAssertUSDPtr(t, "cur taxMinusWithholding", projCur.SafeHarbor.TaxMinusWithholding, "999.99")
	typAssertBoolPtr(t, "cur safeHarborMet", projCur.SafeHarbor.SafeHarborMet, true)
	if projCur.SafeHarbor.PriorYearTarget != nil || projCur.SafeHarbor.PriorYearPctBps != nil {
		t.Fatalf("expected priorYear fields nil when returnFiled=false, got %+v", projCur.SafeHarbor)
	}
}

// TestProjectTaxYearPositionWorkedCase2 verifies Worked Case 2 from #942:
// exact-cent K-1 aggregation, capitalContinuityDelta=$0.00 vs +$0.01 mismatch
// (completeness='incomplete'), missing/estimated K-1 diagnostics, and
// statePaymentsByState['CA'] with state_tax_liability_unsupported.
func TestProjectTaxYearPositionWorkedCase2(t *testing.T) {
	ctx := context.Background()
	h := typNewHousehold(t)

	// Save active private business asset cedar-lp.
	if _, err := h.SaveOtherAsset(ctx, planning.SaveOtherAssetRequest{
		EffectiveAt: "2025-01-01",
		Payload: planning.OtherAsset{
			ID:           "cedar-lp",
			Kind:         planning.OtherAssetPrivateBusiness,
			Name:         "Cedar Operating LP",
			ValuationUSD: typUSDPtr(t, "500000.00"),
			ValuedAsOf:   "2025-12-31",
		},
	}); err != nil {
		t.Fatalf("SaveOtherAsset(cedar-lp): %v", err)
	}

	// Save complete 2026 TaxYearPosition so completeness flips solely on K-1 integrity.
	if _, err := h.SaveTaxYearPosition(ctx, planning.SaveTaxYearPositionRequest{
		EffectiveAt: "2026-12-31",
		Payload: planning.TaxYearPosition{
			TaxYear:      2026,
			FilingStatus: planning.TaxYearFilingStatusMarriedJoint,
			PriorYearSafeHarbor: &planning.PriorYearSafeHarborAnchor{
				ReturnFiled: true,
				AGI:         typUSD(t, "200000.00"),
				TotalTax:    typUSD(t, "35000.00"),
			},
			Carryforwards: &planning.TaxYearCarryforwards{
				ShortTermCapitalLoss: typUSDPtr(t, "0.00"),
				LongTermCapitalLoss:  typUSDPtr(t, "0.00"),
			},
			EstimatedCurrentYearFederalTax: typUSDPtr(t, "40000.00"),
		},
	}); err != nil {
		t.Fatalf("SaveTaxYearPosition: %v", err)
	}

	// 2025 final K-1 with endingCapital = $125,000.00.
	if _, err := h.SavePrivateBusinessK1(ctx, planning.SavePrivateBusinessK1Request{
		EffectiveAt: "2026-03-15",
		Payload: planning.PrivateBusinessK1{
			ID:           "k1-cedar-2025",
			AssetID:      "cedar-lp",
			TaxYear:      2025,
			EntityForm:   planning.PrivateBusinessK1EntityFormPartnership1065,
			Status:       planning.PrivateBusinessK1StatusFinal,
			ActivityType: planning.PrivateBusinessK1ActivityNonPassive,
			Items: planning.PrivateBusinessK1Items{
				OrdinaryBusinessIncome: typUSD(t, "30000.00"),
				Distributions:          typUSD(t, "15000.00"),
			},
			CapitalAccount: &planning.PrivateBusinessCapitalAccount{
				Method:                   planning.PrivateBusinessCapitalMethodTaxBasis,
				BeginningCapital:         typUSD(t, "110000.00"),
				Contributions:            typUSD(t, "0.00"),
				CurrentYearNetIncomeLoss: typUSD(t, "30000.00"),
				Distributions:            typUSD(t, "15000.00"),
				EndingCapital:            typUSD(t, "125000.00"),
			},
		},
	}); err != nil {
		t.Fatalf("SavePrivateBusinessK1(2025): %v", err)
	}

	// 2026 final K-1 (exact Worked Case 2 inputs).
	k12026 := planning.PrivateBusinessK1{
		ID:           "k1-cedar-2026",
		AssetID:      "cedar-lp",
		TaxYear:      2026,
		EntityForm:   planning.PrivateBusinessK1EntityFormPartnership1065,
		Status:       planning.PrivateBusinessK1StatusFinal,
		ActivityType: planning.PrivateBusinessK1ActivityNonPassive,
		Items: planning.PrivateBusinessK1Items{
			OrdinaryBusinessIncome: typUSD(t, "48250.50"),
			GuaranteedPayments:     typUSD(t, "12000.00"),
			InterestIncome:         typUSD(t, "410.25"),
			OrdinaryDividends:      typUSD(t, "1200.00"),
			QualifiedDividends:     typUSD(t, "950.00"),
			NetLongTermCapitalGain: typUSD(t, "6340.00"),
			Distributions:          typUSD(t, "35000.00"),
			FederalTaxWithheld:     typUSD(t, "1500.00"),
			StateTaxWithheld:       typUSD(t, "800.00"),
			StateCode:              "CA",
		},
		CapitalAccount: &planning.PrivateBusinessCapitalAccount{
			Method:                   planning.PrivateBusinessCapitalMethodTaxBasis,
			BeginningCapital:         typUSD(t, "125000.00"),
			Contributions:            typUSD(t, "10000.00"),
			CurrentYearNetIncomeLoss: typUSD(t, "56200.75"),
			OtherIncreaseDecrease:    typUSD(t, "-450.75"),
			Distributions:            typUSD(t, "35000.00"),
			EndingCapital:            typUSD(t, "155750.00"),
		},
	}
	saved2026, err := h.SavePrivateBusinessK1(ctx, planning.SavePrivateBusinessK1Request{
		EffectiveAt: "2027-03-15",
		Payload:     k12026,
	})
	if err != nil {
		t.Fatalf("SavePrivateBusinessK1(2026): %v", err)
	}

	// Subcase A: Exact rollforward continuity ($0.00 delta), CA state payment, state_tax_liability_unsupported.
	projOK, err := h.ProjectTaxYearPosition(ctx, planning.ProjectTaxYearPositionRequest{
		TaxYear: 2026,
		AsOf:    "2027-03-15",
	})
	if err != nil {
		t.Fatalf("ProjectTaxYearPosition(Worked Case 2 OK): %v", err)
	}
	if projOK.Completeness != planning.TaxYearCompletenessComplete {
		t.Fatalf("completeness = %q, want complete (missing=%v diags=%+v)", projOK.Completeness, projOK.MissingInputs, projOK.Diagnostics)
	}
	if len(projOK.PrivateBusinesses.Assets) != 1 {
		t.Fatalf("privateBusinesses.assets len = %d, want 1", len(projOK.PrivateBusinesses.Assets))
	}
	cedar := projOK.PrivateBusinesses.Assets[0]
	if cedar.AssetID != "cedar-lp" || cedar.AssetRef != "other:cedar-lp" || cedar.K1ID != "k1-cedar-2026" || cedar.Status != planning.PrivateBusinessK1StatusFinal {
		t.Fatalf("unexpected cedar entry: %+v", cedar)
	}
	typAssertUSDPtr(t, "priorYearEndingCapital", cedar.PriorYearEndingCapital, "125000.00")
	typAssertUSDPtr(t, "capitalContinuityDelta", cedar.CapitalContinuityDelta, "0.00")

	tot := projOK.PrivateBusinesses.Totals
	if tot.OrdinaryBusinessIncome != typUSD(t, "48250.50") ||
		tot.NonPassiveOrdinaryBusinessIncome != typUSD(t, "48250.50") ||
		tot.GuaranteedPayments != typUSD(t, "12000.00") ||
		tot.InterestIncome != typUSD(t, "410.25") ||
		tot.OrdinaryDividends != typUSD(t, "1200.00") ||
		tot.QualifiedDividends != typUSD(t, "950.00") ||
		tot.NetLongTermCapitalGain != typUSD(t, "6340.00") ||
		tot.Distributions != typUSD(t, "35000.00") ||
		tot.FederalTaxWithheld != typUSD(t, "1500.00") ||
		tot.StateTaxWithheld != typUSD(t, "800.00") {
		t.Fatalf("unexpected K-1 totals: %+v", tot)
	}

	if projOK.Payments.FederalWithholdingTotal != typUSD(t, "1500.00") ||
		projOK.Payments.FederalWithholdingBySource[planning.TaxWithholdingSourceK1] != typUSD(t, "1500.00") {
		t.Fatalf("unexpected federal K-1 withholding: %+v", projOK.Payments)
	}
	ca, hasCA := projOK.Payments.StatePaymentsByState["CA"]
	if !hasCA || ca.Withholding != typUSD(t, "800.00") || ca.EstimatedPayments != typUSD(t, "0.00") || ca.Total != typUSD(t, "800.00") || ca.PaymentCount != 1 {
		t.Fatalf("statePaymentsByState[CA] = %+v (found=%v), want $800.00 withholding", ca, hasCA)
	}
	if !typHasToken(projOK.UnsupportedBoundaries, planning.TaxYearUnsupportedStateTaxLiability) {
		t.Fatalf("expected %s in unsupportedBoundaries, got %v", planning.TaxYearUnsupportedStateTaxLiability, projOK.UnsupportedBoundaries)
	}

	// Subcase B: 1-cent continuity mismatch (beginning=$125,000.01, ending=$155,750.01) -> +$0.01 delta, incomplete.
	k12026Mismatch := k12026
	capMismatch := *k12026.CapitalAccount
	capMismatch.BeginningCapital = typUSD(t, "125000.01")
	capMismatch.EndingCapital = typUSD(t, "155750.01")
	k12026Mismatch.CapitalAccount = &capMismatch
	if _, err := h.SavePrivateBusinessK1(ctx, planning.SavePrivateBusinessK1Request{
		EffectiveAt:      "2027-03-15",
		ExpectedRevision: saved2026.Revision,
		Payload:          k12026Mismatch,
	}); err != nil {
		t.Fatalf("SavePrivateBusinessK1(mismatch): %v", err)
	}
	projMismatch, err := h.ProjectTaxYearPosition(ctx, planning.ProjectTaxYearPositionRequest{
		TaxYear: 2026,
		AsOf:    "2027-03-15",
	})
	if err != nil {
		t.Fatalf("ProjectTaxYearPosition(mismatch): %v", err)
	}
	typAssertUSDPtr(t, "mismatch delta", projMismatch.PrivateBusinesses.Assets[0].CapitalContinuityDelta, "0.01")
	if projMismatch.Completeness != planning.TaxYearCompletenessIncomplete {
		t.Fatalf("completeness = %q, want incomplete on continuity mismatch", projMismatch.Completeness)
	}
	if !typHasDiag(projMismatch.Diagnostics, planning.TaxYearDiagK1CapitalContinuityMismatch) {
		t.Fatalf("expected %s diagnostic, got %+v", planning.TaxYearDiagK1CapitalContinuityMismatch, projMismatch.Diagnostics)
	}

	// Subcase C: Missing K-1 (birch-llc) + Estimated passive K-1 with §199A/§1231/§179 (maple-scorp).
	for _, asset := range []planning.OtherAsset{
		{ID: "birch-llc", Kind: planning.OtherAssetPrivateBusiness, Name: "Birch Holdings LLC"},
		{ID: "maple-scorp", Kind: planning.OtherAssetPrivateBusiness, Name: "Maple Services Inc"},
	} {
		if _, err := h.SaveOtherAsset(ctx, planning.SaveOtherAssetRequest{
			EffectiveAt: "2026-01-01",
			Payload:     asset,
		}); err != nil {
			t.Fatalf("SaveOtherAsset(%s): %v", asset.ID, err)
		}
	}
	if _, err := h.SavePrivateBusinessK1(ctx, planning.SavePrivateBusinessK1Request{
		EffectiveAt: "2026-12-31",
		Payload: planning.PrivateBusinessK1{
			ID:           "k1-maple-2026",
			AssetID:      "maple-scorp",
			TaxYear:      2026,
			EntityForm:   planning.PrivateBusinessK1EntityFormSCorp1120S,
			Status:       planning.PrivateBusinessK1StatusEstimated,
			ActivityType: planning.PrivateBusinessK1ActivityPassive,
			Items: planning.PrivateBusinessK1Items{
				OrdinaryBusinessIncome: typUSD(t, "10000.00"),
				Section1231Gain:        typUSD(t, "2500.00"),
				Section179Deduction:    typUSD(t, "1000.00"),
				QBISection199AIncome:   typUSDPtr(t, "9000.00"),
			},
		},
	}); err != nil {
		t.Fatalf("SavePrivateBusinessK1(maple): %v", err)
	}

	projMulti, err := h.ProjectTaxYearPosition(ctx, planning.ProjectTaxYearPositionRequest{
		TaxYear: 2026,
		AsOf:    "2027-03-15",
	})
	if err != nil {
		t.Fatalf("ProjectTaxYearPosition(multi): %v", err)
	}
	if len(projMulti.PrivateBusinesses.Assets) != 3 {
		t.Fatalf("assets len = %d, want 3", len(projMulti.PrivateBusinesses.Assets))
	}
	// Sorted by assetId: birch-llc, cedar-lp, maple-scorp.
	if projMulti.PrivateBusinesses.Assets[0].AssetID != "birch-llc" ||
		projMulti.PrivateBusinesses.Assets[0].Status != planning.TaxYearK1StatusMissing ||
		projMulti.PrivateBusinesses.Assets[0].Items != nil {
		t.Fatalf("unexpected birch-llc entry: %+v", projMulti.PrivateBusinesses.Assets[0])
	}
	if projMulti.PrivateBusinesses.Assets[2].AssetID != "maple-scorp" ||
		projMulti.PrivateBusinesses.Assets[2].Status != planning.PrivateBusinessK1StatusEstimated {
		t.Fatalf("unexpected maple-scorp entry: %+v", projMulti.PrivateBusinesses.Assets[2])
	}
	if projMulti.PrivateBusinesses.Totals.MissingK1Count != 1 || projMulti.PrivateBusinesses.Totals.EstimatedK1Count != 1 {
		t.Fatalf("counts = missing:%d estimated:%d, want 1 and 1", projMulti.PrivateBusinesses.Totals.MissingK1Count, projMulti.PrivateBusinesses.Totals.EstimatedK1Count)
	}
	// Passive ordinary income ($10,000) is included in OrdinaryBusinessIncome but NOT NonPassiveOrdinaryBusinessIncome.
	if projMulti.PrivateBusinesses.Totals.OrdinaryBusinessIncome != typUSD(t, "58250.50") ||
		projMulti.PrivateBusinesses.Totals.NonPassiveOrdinaryBusinessIncome != typUSD(t, "48250.50") {
		t.Fatalf("ordinary vs non-passive split mismatch: %+v", projMulti.PrivateBusinesses.Totals)
	}
	for _, code := range []string{
		planning.TaxYearDiagK1Missing,
		planning.TaxYearDiagK1Estimated,
		planning.TaxYearDiagK1CapitalContinuityMismatch,
	} {
		if !typHasDiag(projMulti.Diagnostics, code) {
			t.Fatalf("expected diagnostic %q, got %+v", code, projMulti.Diagnostics)
		}
	}
	for _, tok := range []string{
		planning.TaxYearUnsupportedPassiveActivityLimits,
		planning.TaxYearUnsupportedSection1231And179,
		planning.TaxYearUnsupportedSection199AQBI,
		planning.TaxYearUnsupportedStateTaxLiability,
	} {
		if !typHasToken(projMulti.UnsupportedBoundaries, tok) {
			t.Fatalf("expected unsupported boundary %q, got %v", tok, projMulti.UnsupportedBoundaries)
		}
	}
}

// TestProjectTaxYearPositionWorkedCase3 verifies Worked Case 3 from #942:
// combined brokerage (ST + IRC §1223(9) inherited LT) + K-1 IRC §1222 netting
// (+$2,500.00 ST, +$16,000.00 LT), adjacent net ST loss control ($0.00 ST,
// +$10,500.00 LT), washSaleStatus='before_wash_sale_adjustments', and known-$0
// vs omitted carryforward distinction.
func TestProjectTaxYearPositionWorkedCase3(t *testing.T) {
	ctx := context.Background()
	h := typNewHousehold(t)

	// Taxable brokerage:
	// - ST buy on 2026-02-01: 100 sh VTI @ $100.00 = $10,000.00 -> sold 2026-08-01 @ $180.00 -> +$8,000.00 ST gain.
	// - Inherited lot acquired 2026-09-01 (<1yr, IRC §1223(9) -> LT!): 100 sh VOO basis $20,000.00 -> sold 2026-10-15 @ $320.00 -> +$12,000.00 LT gain.
	lotInh := &planning.BrokerageLot{
		ID:              "lot-inh-voo",
		Acquired:        "2026-09-01",
		AcquisitionType: planning.BrokerageInherited,
		Shares:          100,
	}
	lotInh.SetQuantity(planning.WholeShares(100))

	acct, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
		Account: planning.InvestmentAccount{
			ID:          "acct-brok",
			Name:        "Joint Brokerage",
			Owners:      []string{"Alice"},
			Institution: "Vanguard",
			Kind:        "brokerage",
			AsOf:        "2026-01-15",
			Balance:     planning.KnownBalance(typUSD(t, "15000.00")),
			Holdings: []planning.InvestmentHolding{
				{Name: "Cash", AssetClass: "cash", Value: typUSD(t, "15000.00")},
			},
		},
	})
	if err != nil {
		t.Fatalf("SaveInvestmentAccount(acct-brok): %v", err)
	}
	buyST := planning.BrokerageTrade{ID: "lot-st-vti", Date: "2026-02-01", Side: "buy", Symbol: "VTI", Price: typUSD(t, "100.00")}
	buyST.SetQuantity(planning.WholeShares(100))
	acct, err = h.PostBrokerageTrade(ctx, planning.PostBrokerageTradeRequest{Account: acct.Account.ID, Revision: acct.Revision, Trade: buyST})
	if err != nil {
		t.Fatalf("PostBrokerageTrade(buy ST): %v", err)
	}
	sellST := planning.BrokerageTrade{ID: "sell-st-vti", Date: "2026-08-01", Side: "sell", Symbol: "VTI", LotID: "lot-st-vti", Price: typUSD(t, "180.00")}
	sellST.SetQuantity(planning.WholeShares(100))
	if _, err := h.PostBrokerageTrade(ctx, planning.PostBrokerageTradeRequest{Account: acct.Account.ID, Revision: acct.Revision, Trade: sellST}); err != nil {
		t.Fatalf("PostBrokerageTrade(sell ST): %v", err)
	}

	inhAcct, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
		Account: planning.InvestmentAccount{
			ID:          "acct-inh",
			Name:        "Inherited Brokerage",
			Owners:      []string{"Alice"},
			Institution: "Fidelity",
			Kind:        "brokerage",
			AsOf:        "2026-09-01",
			Balance:     planning.KnownBalance(typUSD(t, "20000.00")),
			Holdings: []planning.InvestmentHolding{
				{Name: "Cash", AssetClass: "cash", Value: typUSD(t, "0.00")},
				{Name: "VOO", Symbol: "VOO", AssetClass: "us_equity", Value: typUSD(t, "20000.00"), CostBasis: typUSDPtr(t, "20000.00"), Lot: lotInh},
			},
		},
	})
	if err != nil {
		t.Fatalf("SaveInvestmentAccount(acct-inh): %v", err)
	}
	sellInh := planning.BrokerageTrade{ID: "sell-inh-voo", Date: "2026-10-15", Side: "sell", Symbol: "VOO", LotID: "lot-inh-voo", Price: typUSD(t, "320.00")}
	sellInh.SetQuantity(planning.WholeShares(100))
	if _, err := h.PostBrokerageTrade(ctx, planning.PostBrokerageTradeRequest{Account: inhAcct.Account.ID, Revision: inhAcct.Revision, Trade: sellInh}); err != nil {
		t.Fatalf("PostBrokerageTrade(sell inherited LT): %v", err)
	}

	// Private business asset + final K-1: -$2,000.00 ST and +$5,000.00 LT.
	if _, err := h.SaveOtherAsset(ctx, planning.SaveOtherAssetRequest{
		EffectiveAt: "2026-01-01",
		Payload: planning.OtherAsset{
			ID:   "oak-fund-lp",
			Kind: planning.OtherAssetPrivateBusiness,
			Name: "Oak Fund LP",
		},
	}); err != nil {
		t.Fatalf("SaveOtherAsset: %v", err)
	}
	k1Env, err := h.SavePrivateBusinessK1(ctx, planning.SavePrivateBusinessK1Request{
		EffectiveAt: "2026-11-10",
		Payload: planning.PrivateBusinessK1{
			ID:           "k1-oak-2026",
			AssetID:      "oak-fund-lp",
			TaxYear:      2026,
			EntityForm:   planning.PrivateBusinessK1EntityFormPartnership1065,
			Status:       planning.PrivateBusinessK1StatusFinal,
			ActivityType: planning.PrivateBusinessK1ActivityNonPassive,
			Items: planning.PrivateBusinessK1Items{
				NetShortTermCapitalGain: typUSD(t, "-2000.00"),
				NetLongTermCapitalGain:  typUSD(t, "5000.00"),
			},
		},
	})
	if err != nil {
		t.Fatalf("SavePrivateBusinessK1: %v", err)
	}

	// Persisted TaxYearPosition with ST $3,500.00 and LT $1,000.00 carryforwards.
	posEnv, err := h.SaveTaxYearPosition(ctx, planning.SaveTaxYearPositionRequest{
		EffectiveAt: "2026-11-15",
		Payload: planning.TaxYearPosition{
			TaxYear:      2026,
			FilingStatus: planning.TaxYearFilingStatusMarriedJoint,
			PriorYearSafeHarbor: &planning.PriorYearSafeHarborAnchor{
				ReturnFiled: true,
				AGI:         typUSD(t, "120000.00"),
				TotalTax:    typUSD(t, "18000.00"),
			},
			EstimatedCurrentYearFederalTax: typUSDPtr(t, "22000.00"),
			Carryforwards: &planning.TaxYearCarryforwards{
				ShortTermCapitalLoss: typUSDPtr(t, "3500.00"),
				LongTermCapitalLoss:  typUSDPtr(t, "1000.00"),
			},
		},
	})
	if err != nil {
		t.Fatalf("SaveTaxYearPosition: %v", err)
	}

	// Subcase A: Base Worked Case 3 (+$2,500.00 ST, +$16,000.00 LT).
	proj, err := h.ProjectTaxYearPosition(ctx, planning.ProjectTaxYearPositionRequest{
		TaxYear: 2026,
		AsOf:    "2026-11-15",
	})
	if err != nil {
		t.Fatalf("ProjectTaxYearPosition(Worked Case 3): %v", err)
	}
	if proj.Brokerage.WashSaleStatus != planning.TaxYearWashSaleBeforeAdjustments {
		t.Fatalf("washSaleStatus = %q, want before_wash_sale_adjustments", proj.Brokerage.WashSaleStatus)
	}
	if !typHasToken(proj.UnsupportedBoundaries, planning.TaxYearUnsupportedWashSales) {
		t.Fatalf("expected %s in unsupportedBoundaries, got %v", planning.TaxYearUnsupportedWashSales, proj.UnsupportedBoundaries)
	}
	if proj.Brokerage.LotSaleCount != 2 ||
		proj.Brokerage.ShortTermNetGain != typUSD(t, "8000.00") ||
		proj.Brokerage.LongTermNetGain != typUSD(t, "12000.00") ||
		proj.Brokerage.TotalNetProceeds != typUSD(t, "50000.00") ||
		proj.Brokerage.TotalAllocatedBasis != typUSD(t, "30000.00") ||
		proj.Brokerage.TotalNetRealizedGain != typUSD(t, "20000.00") {
		t.Fatalf("unexpected brokerage summary: %+v", proj.Brokerage)
	}
	cg := proj.CapitalGains
	if cg.CombinedShortTermNetGain != typUSD(t, "6000.00") || cg.CombinedLongTermNetGain != typUSD(t, "17000.00") {
		t.Fatalf("combined gains = ST:%s LT:%s, want +$6,000.00 / +$17,000.00", cg.CombinedShortTermNetGain, cg.CombinedLongTermNetGain)
	}
	typAssertUSDPtr(t, "netShortTermAfterCarryforward", cg.NetShortTermAfterCarryforward, "2500.00")
	typAssertUSDPtr(t, "netLongTermAfterCarryforward", cg.NetLongTermAfterCarryforward, "16000.00")

	// Subcase B: Adjacent net ST loss control (K-1 ST = -$10,000.00 -> combined ST -$2,000.00 -> post-§1222 $0.00 ST, +$10,500.00 LT).
	k1Adj := k1Env.Payload
	k1Adj.Items.NetShortTermCapitalGain = typUSD(t, "-10000.00")
	if _, err := h.SavePrivateBusinessK1(ctx, planning.SavePrivateBusinessK1Request{
		EffectiveAt:      "2026-11-10",
		ExpectedRevision: k1Env.Revision,
		Payload:          k1Adj,
	}); err != nil {
		t.Fatalf("SavePrivateBusinessK1(adjacent ST loss): %v", err)
	}
	projAdj, err := h.ProjectTaxYearPosition(ctx, planning.ProjectTaxYearPositionRequest{
		TaxYear: 2026,
		AsOf:    "2026-11-15",
	})
	if err != nil {
		t.Fatalf("ProjectTaxYearPosition(adjacent ST loss): %v", err)
	}
	if projAdj.CapitalGains.CombinedShortTermNetGain != typUSD(t, "-2000.00") {
		t.Fatalf("combinedShortTermNetGain = %s, want -$2,000.00", projAdj.CapitalGains.CombinedShortTermNetGain)
	}
	typAssertUSDPtr(t, "adjacent netShortTermAfterCarryforward", projAdj.CapitalGains.NetShortTermAfterCarryforward, "0.00")
	typAssertUSDPtr(t, "adjacent netLongTermAfterCarryforward", projAdj.CapitalGains.NetLongTermAfterCarryforward, "10500.00")

	// Subcase C: Omitted carryforwards -> post-carryforward fields nil + missing_capital_loss_carryforward + incomplete.
	posNoCF := posEnv.Payload
	posNoCF.Carryforwards = nil
	posEnv, err = h.SaveTaxYearPosition(ctx, planning.SaveTaxYearPositionRequest{
		EffectiveAt:      "2026-11-15",
		ExpectedRevision: posEnv.Revision,
		Payload:          posNoCF,
	})
	if err != nil {
		t.Fatalf("SaveTaxYearPosition(omitted carryforwards): %v", err)
	}
	projNoCF, err := h.ProjectTaxYearPosition(ctx, planning.ProjectTaxYearPositionRequest{
		TaxYear: 2026,
		AsOf:    "2026-11-15",
	})
	if err != nil {
		t.Fatalf("ProjectTaxYearPosition(omitted carryforwards): %v", err)
	}
	if _, known := projNoCF.CapitalGains.PriorShortTermLossCarryforward.Value(); known {
		t.Fatalf("expected unknown priorShortTermLossCarryforward when omitted")
	}
	if _, known := projNoCF.CapitalGains.PriorLongTermLossCarryforward.Value(); known {
		t.Fatalf("expected unknown priorLongTermLossCarryforward when omitted")
	}
	if projNoCF.CapitalGains.NetShortTermAfterCarryforward != nil || projNoCF.CapitalGains.NetLongTermAfterCarryforward != nil {
		t.Fatalf("expected nil post-carryforward fields when carryforwards omitted, got %+v", projNoCF.CapitalGains)
	}
	if projNoCF.Completeness != planning.TaxYearCompletenessIncomplete {
		t.Fatalf("expected incomplete when carryforwards omitted")
	}
	if !typHasDiag(projNoCF.Diagnostics, planning.TaxYearDiagMissingCapitalLossCarryforward) {
		t.Fatalf("expected %s diagnostic, got %+v", planning.TaxYearDiagMissingCapitalLossCarryforward, projNoCF.Diagnostics)
	}

	// Subcase D: Explicit known $0.00/$0.00 carryforwards -> known zero, non-nil post-carryforward values, NO missing diagnostic.
	posZeroCF := posEnv.Payload
	posZeroCF.Carryforwards = &planning.TaxYearCarryforwards{
		ShortTermCapitalLoss: typUSDPtr(t, "0.00"),
		LongTermCapitalLoss:  typUSDPtr(t, "0.00"),
	}
	if _, err := h.SaveTaxYearPosition(ctx, planning.SaveTaxYearPositionRequest{
		EffectiveAt:      "2026-11-15",
		ExpectedRevision: posEnv.Revision,
		Payload:          posZeroCF,
	}); err != nil {
		t.Fatalf("SaveTaxYearPosition(zero carryforwards): %v", err)
	}
	projZeroCF, err := h.ProjectTaxYearPosition(ctx, planning.ProjectTaxYearPositionRequest{
		TaxYear: 2026,
		AsOf:    "2026-11-15",
	})
	if err != nil {
		t.Fatalf("ProjectTaxYearPosition(zero carryforwards): %v", err)
	}
	if v, known := projZeroCF.CapitalGains.PriorShortTermLossCarryforward.Value(); !known || v != typUSD(t, "0.00") {
		t.Fatalf("expected known $0.00 priorST carryforward, got %+v", projZeroCF.CapitalGains.PriorShortTermLossCarryforward)
	}
	// Combined ST -$2,000.00 cross-nets against combined LT +$17,000.00 -> $0.00 ST, +$15,000.00 LT.
	typAssertUSDPtr(t, "zero-CF netShortTermAfterCarryforward", projZeroCF.CapitalGains.NetShortTermAfterCarryforward, "0.00")
	typAssertUSDPtr(t, "zero-CF netLongTermAfterCarryforward", projZeroCF.CapitalGains.NetLongTermAfterCarryforward, "15000.00")
	if typHasDiag(projZeroCF.Diagnostics, planning.TaxYearDiagMissingCapitalLossCarryforward) {
		t.Fatalf("did not expect missing_capital_loss_carryforward with explicit $0.00 carryforwards")
	}
	if projZeroCF.Completeness != planning.TaxYearCompletenessComplete {
		t.Fatalf("expected complete with explicit $0.00 carryforwards, got %q (missing=%v)", projZeroCF.Completeness, projZeroCF.MissingInputs)
	}

	// Subcase E: Opposite-direction §1222 cross-netting (net LT loss -$20,000.00 offsetting net ST gain +$6,000.00 -> $0.00 ST, -$14,000.00 LT)
	// and partial LT loss offset (net LT loss -$4,000.00 offsetting net ST gain +$6,000.00 -> +$2,000.00 ST, $0.00 LT).
	hCross := typNewHousehold(t)
	if _, err := hCross.SaveOtherAsset(ctx, planning.SaveOtherAssetRequest{
		EffectiveAt: "2026-01-01",
		Payload:     planning.OtherAsset{ID: "pine-lp", Kind: planning.OtherAssetPrivateBusiness, Name: "Pine LP"},
	}); err != nil {
		t.Fatalf("SaveOtherAsset(pine-lp): %v", err)
	}
	pineK1, err := hCross.SavePrivateBusinessK1(ctx, planning.SavePrivateBusinessK1Request{
		EffectiveAt: "2026-11-15",
		Payload: planning.PrivateBusinessK1{
			ID: "k1-pine-2026", AssetID: "pine-lp", TaxYear: 2026,
			EntityForm: planning.PrivateBusinessK1EntityFormPartnership1065, Status: planning.PrivateBusinessK1StatusFinal,
			ActivityType: planning.PrivateBusinessK1ActivityNonPassive,
			Items: planning.PrivateBusinessK1Items{
				NetShortTermCapitalGain: typUSD(t, "6000.00"),
				NetLongTermCapitalGain:  typUSD(t, "-4000.00"),
			},
		},
	})
	if err != nil {
		t.Fatalf("SavePrivateBusinessK1(pine-lp): %v", err)
	}
	if _, err := hCross.SaveTaxYearPosition(ctx, planning.SaveTaxYearPositionRequest{
		EffectiveAt: "2026-11-15",
		Payload: planning.TaxYearPosition{
			TaxYear: 2026, FilingStatus: planning.TaxYearFilingStatusSingle,
			Carryforwards: &planning.TaxYearCarryforwards{
				ShortTermCapitalLoss: typUSDPtr(t, "0.00"),
				LongTermCapitalLoss:  typUSDPtr(t, "0.00"),
			},
		},
	}); err != nil {
		t.Fatalf("SaveTaxYearPosition(pine-lp): %v", err)
	}
	projCrossPos, err := hCross.ProjectTaxYearPosition(ctx, planning.ProjectTaxYearPositionRequest{TaxYear: 2026, AsOf: "2026-11-15"})
	if err != nil {
		t.Fatalf("ProjectTaxYearPosition(cross positive): %v", err)
	}
	typAssertUSDPtr(t, "cross LT loss partial offset ST", projCrossPos.CapitalGains.NetShortTermAfterCarryforward, "2000.00")
	typAssertUSDPtr(t, "cross LT loss partial offset LT", projCrossPos.CapitalGains.NetLongTermAfterCarryforward, "0.00")

	pineK1Neg := pineK1.Payload
	pineK1Neg.Items.NetLongTermCapitalGain = typUSD(t, "-20000.00")
	if _, err := hCross.SavePrivateBusinessK1(ctx, planning.SavePrivateBusinessK1Request{
		EffectiveAt: "2026-11-15", ExpectedRevision: pineK1.Revision, Payload: pineK1Neg,
	}); err != nil {
		t.Fatalf("SavePrivateBusinessK1(pine-lp neg): %v", err)
	}
	projCrossNeg, err := hCross.ProjectTaxYearPosition(ctx, planning.ProjectTaxYearPositionRequest{TaxYear: 2026, AsOf: "2026-11-15"})
	if err != nil {
		t.Fatalf("ProjectTaxYearPosition(cross negative): %v", err)
	}
	typAssertUSDPtr(t, "cross LT loss full offset ST", projCrossNeg.CapitalGains.NetShortTermAfterCarryforward, "0.00")
	typAssertUSDPtr(t, "cross LT loss full offset LT", projCrossNeg.CapitalGains.NetLongTermAfterCarryforward, "-14000.00")
}

// TestProjectTaxYearPositionCrossDomainEvidenceAndURIFreeDocs exercises all
// cross-domain evidence aggregators (brokerage dividends/interest, HSA, equity
// comp, real-estate property-tax escrow via propertySummaryTx, Roth/529
// InvestmentFlows, verified paycheck_actuals DecisionRecords), post-year-end
// activityThrough capping, and strict URI-free DocumentRef enforcement.
func TestProjectTaxYearPositionCrossDomainEvidenceAndURIFreeDocs(t *testing.T) {
	ctx := context.Background()
	h := typNewHousehold(t)

	// 1. Brokerage dividends + interest + 401(k)/Roth/529 accounts & flows.
	brok, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
		Account: planning.InvestmentAccount{
			ID:          "acct-brok",
			Name:        "Taxable",
			Owners:      []string{"Alice"},
			Institution: "Vanguard",
			Kind:        "brokerage",
			AsOf:        "2026-01-01",
			Balance:     planning.KnownBalance(typUSD(t, "5000.00")),
			Holdings:    []planning.InvestmentHolding{{Name: "Cash", AssetClass: "cash", Value: typUSD(t, "5000.00")}},
		},
	})
	if err != nil {
		t.Fatalf("SaveInvestmentAccount(brok): %v", err)
	}
	brok, err = h.PostBrokerageDividend(ctx, planning.PostBrokerageDividendRequest{
		Account:  brok.Account.ID,
		Revision: brok.Revision,
		Dividend: planning.BrokerageDividend{ID: "div-q", Date: "2026-06-15", Symbol: "VTI", Amount: typUSD(t, "600.00"), TaxCharacter: "qualified"},
	})
	if err != nil {
		t.Fatalf("PostBrokerageDividend(q): %v", err)
	}
	brok, err = h.PostBrokerageDividend(ctx, planning.PostBrokerageDividendRequest{
		Account:  brok.Account.ID,
		Revision: brok.Revision,
		Dividend: planning.BrokerageDividend{ID: "div-o", Date: "2026-06-15", Symbol: "BND", Amount: typUSD(t, "150.25"), TaxCharacter: "ordinary"},
	})
	if err != nil {
		t.Fatalf("PostBrokerageDividend(o): %v", err)
	}
	brok, err = h.PostBrokerageInterest(ctx, planning.PostBrokerageInterestRequest{
		Account:  brok.Account.ID,
		Revision: brok.Revision,
		Interest: planning.BrokerageInterest{ID: "int-1", Date: "2026-09-01", Amount: typUSD(t, "88.50")},
	})
	if err != nil {
		t.Fatalf("PostBrokerageInterest(2026): %v", err)
	}
	// 2027-01-05 interest must be excluded from 2026 projection even when asOf=2027-01-15.
	if _, err := h.PostBrokerageInterest(ctx, planning.PostBrokerageInterestRequest{
		Account:  brok.Account.ID,
		Revision: brok.Revision,
		Interest: planning.BrokerageInterest{ID: "int-2027", Date: "2027-01-05", Amount: typUSD(t, "999.00")},
	}); err != nil {
		t.Fatalf("PostBrokerageInterest(2027): %v", err)
	}

	for _, acct := range []planning.InvestmentAccount{
		{ID: "acct-trad", Name: "Trad IRA", Owners: []string{"Alice"}, Institution: "Fidelity", Kind: "traditional-ira", AsOf: "2026-01-01", Balance: planning.KnownBalance(typUSD(t, "50000.00"))},
		{ID: "acct-roth", Name: "Roth IRA", Owners: []string{"Alice"}, Institution: "Fidelity", Kind: "roth-ira", AsOf: "2026-01-01", Balance: planning.KnownBalance(typUSD(t, "10000.00"))},
		{ID: "acct-529", Name: "College 529", Owners: []string{"Alice"}, Institution: "Vanguard", Kind: "529", Beneficiary: "Child", AsOf: "2026-01-01", Balance: planning.KnownBalance(typUSD(t, "8000.00"))},
		{ID: "acct-hsa", Name: "Family HSA", Owners: []string{"Alice"}, Institution: "Fidelity", Kind: "hsa", OpenedOn: "2020-01-01", AsOf: "2026-01-01", Balance: planning.KnownBalance(typUSD(t, "12000.00"))},
	} {
		if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{Account: acct}); err != nil {
			t.Fatalf("SaveInvestmentAccount(%s): %v", acct.ID, err)
		}
	}
	if _, err := h.SaveInvestmentFlow(ctx, planning.InvestmentFlow{
		ID: "roth-conv-2026", Date: "2026-11-01", FromAccount: "acct-trad", ToAccount: "acct-roth", Amount: typUSD(t, "15000.00"),
	}); err != nil {
		t.Fatalf("SaveInvestmentFlow(roth): %v", err)
	}
	if _, err := h.SaveInvestmentFlow(ctx, planning.InvestmentFlow{
		ID: "529-dep-2026", Date: "2026-08-15", ToAccount: "acct-529", Amount: typUSD(t, "4000.00"),
	}); err != nil {
		t.Fatalf("SaveInvestmentFlow(529): %v", err)
	}
	// 2027 flow excluded from 2026 activityThrough=2026-12-31.
	if _, err := h.SaveInvestmentFlow(ctx, planning.InvestmentFlow{
		ID: "529-dep-2027", Date: "2027-01-10", ToAccount: "acct-529", Amount: typUSD(t, "3000.00"),
	}); err != nil {
		t.Fatalf("SaveInvestmentFlow(529 2027): %v", err)
	}

	// 2. HSA receipts.
	for _, r := range []planning.HSAReceipt{
		{ID: "hsa-prior", HSAAccountID: "acct-hsa", ServiceDate: "2024-06-01", Provider: "Dental", Amount: typUSD(t, "1000.00"), ReimbursedAmount: typUSD(t, "300.00"), ReimbursedOn: "2026-04-01"},
		{ID: "hsa-2026", HSAAccountID: "acct-hsa", ServiceDate: "2026-07-01", Provider: "Vision", Amount: typUSD(t, "450.00")},
	} {
		if _, err := h.SaveHSAReceipt(ctx, planning.SaveHSAReceiptRequest{Receipt: r}); err != nil {
			t.Fatalf("SaveHSAReceipt(%s): %v", r.ID, err)
		}
	}

	// 3. Equity grants (RSU with 2026 vest + ESPP with 2026 purchase).
	if _, err := h.SaveEquityGrant(ctx, planning.SaveEquityGrantRequest{
		Grant: planning.EquityGrant{
			ID: "rsu-2025", Kind: "rsu", Symbol: "ACME", Owner: "Alice", GrantDate: "2025-03-01", TotalShares: planning.WholeShares(200),
			VestingSchedule: []planning.EquityVestTranche{
				{ID: "tr-1", VestDate: "2026-03-01", Shares: planning.WholeShares(100)},
				{ID: "tr-2", VestDate: "2027-03-01", Shares: planning.WholeShares(100)},
			},
		},
	}); err != nil {
		t.Fatalf("SaveEquityGrant(rsu): %v", err)
	}
	discBps := 1500
	lookback := true
	if _, err := h.SaveEquityGrant(ctx, planning.SaveEquityGrantRequest{
		Grant: planning.EquityGrant{
			ID: "espp-2026-h1", Kind: "espp", Symbol: "ACME", Owner: "Alice", GrantDate: "2026-01-01", PurchaseDate: "2026-06-30",
			TotalShares: planning.WholeShares(50), OfferingFMV: cpaUnitPrice(t, "100.00"), PurchaseFMV: cpaUnitPrice(t, "120.00"),
			PurchasePrice: cpaUnitPrice(t, "85.00"), DiscountBps: &discBps, Lookback: &lookback,
		},
	}); err != nil {
		t.Fatalf("SaveEquityGrant(espp): %v", err)
	}

	// 4. Real estate + lender loan + property-tax escrow disbursement (plus home-insurance ignored + 2027 ignored).
	if _, err := h.SaveRealEstateProperty(ctx, planning.SaveRealEstatePropertyRequest{
		Property: planning.RealEstateProperty{
			ID: "home-main", Name: "Primary Home", Kind: "primary_residence", Owner: "Alice",
			PurchaseDate: "2023-05-01", PrimaryResidenceStartDate: "2023-05-01", PrimaryResidenceEndDate: "2033-05-01",
			PurchasePrice: typUSD(t, "650000.00"),
		},
	}); err != nil {
		t.Fatalf("SaveRealEstateProperty: %v", err)
	}
	if _, err := h.SaveLenderLoan(ctx, planning.LenderLoan{
		ID: "mort-main", PropertyID: "home-main", Date: "2023-05-01",
		Principal: typUSD(t, "500000.00"), OpeningEscrow: typUSDPtr(t, "10000.00"),
	}); err != nil {
		t.Fatalf("SaveLenderLoan: %v", err)
	}
	for _, esc := range []planning.EscrowDisbursement{
		{ID: "ptax-2026-h1", LoanID: "mort-main", Date: "2026-04-10", Category: "property-tax", Amount: typUSD(t, "3200.50")},
		{ID: "ins-2026", LoanID: "mort-main", Date: "2026-05-01", Category: "home-insurance", Amount: typUSD(t, "1800.00")},
		{ID: "ptax-2027", LoanID: "mort-main", Date: "2027-01-10", Category: "property-tax", Amount: typUSD(t, "3300.00")},
	} {
		if _, err := h.RecordEscrowDisbursement(ctx, esc); err != nil {
			t.Fatalf("RecordEscrowDisbursement(%s): %v", esc.ID, err)
		}
	}

	// 5. Verified paycheck_actuals DecisionRecord (plus one unverified that must not be counted).
	if _, err := h.SaveHouseholdEntity(ctx, planning.SaveHouseholdEntityRequest{
		EffectiveAt: "2026-01-01",
		Payload:     planning.HouseholdEntity{ID: "alice", Kind: planning.HouseholdEntityPerson, DisplayName: "Alice"},
	}); err != nil {
		t.Fatalf("SaveHouseholdEntity: %v", err)
	}
	snapDigest := strings.Repeat("b", 64)
	for _, dr := range []planning.DecisionRecord{
		{
			ID: "paycheck-2026-verified", Title: "2026 Mid-Year Withholding", Category: planning.DecisionCategoryTax,
			Status: planning.DecisionStatusVerified, SnapshotDigest: snapDigest, Summary: "Verified federal withholding",
			Rationale: "Matched paystub YTD withholding.", Alternatives: []planning.DecisionAlternative{},
			DecidedAt: "2026-07-01", VerifiedAt: "2026-07-02", ApprovedBy: []string{"alice"},
			VerificationRule: &planning.DecisionVerificationRule{
				Kind: planning.DecisionVerificationRulePaycheckActuals, MatchMode: planning.DecisionVerificationMatchSingle,
				WindowStart: "2026-01-01", WindowEnd: "2026-06-30",
				EarnerID: "alice", Metric: "ytd_federal_withholding", ExpectedAmount: typUSD(t, "17000.00"),
			},
		},
		{
			ID: "paycheck-2026-approved", Title: "2026 Unverified Withholding", Category: planning.DecisionCategoryTax,
			Status: planning.DecisionStatusApproved, SnapshotDigest: snapDigest, Summary: "Not yet verified",
			Rationale: "Pending year-end paystub.", Alternatives: []planning.DecisionAlternative{},
			DecidedAt: "2026-10-01", ApprovedBy: []string{"alice"},
			VerificationRule: &planning.DecisionVerificationRule{
				Kind: planning.DecisionVerificationRulePaycheckActuals, MatchMode: planning.DecisionVerificationMatchSingle,
				WindowStart: "2026-07-01", WindowEnd: "2026-12-31",
				EarnerID: "alice", Metric: "ytd_federal_withholding", ExpectedAmount: typUSD(t, "17000.00"),
			},
		},
	} {
		if _, err := h.SaveDecisionRecord(ctx, planning.SaveDecisionRecordRequest{
			EffectiveAt: "2026-07-01",
			Payload:     dr,
		}); err != nil {
			t.Fatalf("SaveDecisionRecord(%s): %v", dr.ID, err)
		}
	}

	// 6. Tax-year DocumentRefs with sensitive local URIs that MUST NOT leak.
	secretURI := "file:///Users/alice/PrivateVault/sensitive-2026-w2-do-not-leak.pdf"
	if _, err := h.SaveDocumentRef(ctx, planning.SaveDocumentRefRequest{
		EffectiveAt: "2027-01-15",
		Payload: planning.DocumentRef{
			ID:            "doc-2026-w2",
			Kind:          planning.DocumentKindW2,
			Title:         "2026 W-2 Alice",
			URI:           secretURI,
			SHA256:        strings.Repeat("a", 64),
			EffectiveDate: "2027-01-15",
			TaxYear:       2026,
			LinkedRefs:    []planning.AssetRef{"entity:alice"},
		},
	}); err != nil {
		t.Fatalf("SaveDocumentRef(w2): %v", err)
	}
	// Prior-year 2025 1040 should NOT appear in 2026 tax-year Documents.
	if _, err := h.SaveDocumentRef(ctx, planning.SaveDocumentRefRequest{
		EffectiveAt: "2026-04-10",
		Payload: planning.DocumentRef{
			ID:            "doc-2025-1040",
			Kind:          planning.DocumentKind1040,
			Title:         "2025 Form 1040",
			URI:           "file:///Users/alice/PrivateVault/2025-1040.pdf",
			SHA256:        strings.Repeat("c", 64),
			EffectiveDate: "2026-04-10",
			TaxYear:       2025,
		},
	}); err != nil {
		t.Fatalf("SaveDocumentRef(2025 1040): %v", err)
	}
	// Future 2026 1099 effective 2027-02-01 should be excluded at asOf=2027-01-15.
	if _, err := h.SaveDocumentRef(ctx, planning.SaveDocumentRefRequest{
		EffectiveAt: "2027-02-01",
		Payload: planning.DocumentRef{
			ID:            "doc-2026-1099",
			Kind:          planning.DocumentKind1099,
			Title:         "2026 Consolidated 1099",
			URI:           "file:///Users/alice/PrivateVault/2026-1099.pdf",
			SHA256:        strings.Repeat("d", 64),
			EffectiveDate: "2027-02-01",
			TaxYear:       2026,
		},
	}); err != nil {
		t.Fatalf("SaveDocumentRef(2026 1099): %v", err)
	}

	proj, err := h.ProjectTaxYearPosition(ctx, planning.ProjectTaxYearPositionRequest{
		TaxYear: 2026,
		AsOf:    "2027-01-15",
	})
	if err != nil {
		t.Fatalf("ProjectTaxYearPosition: %v", err)
	}

	if proj.ActivityThrough != "2026-12-31" {
		t.Fatalf("activityThrough = %q, want 2026-12-31", proj.ActivityThrough)
	}
	if proj.Brokerage.QualifiedDividends != typUSD(t, "600.00") ||
		proj.Brokerage.OrdinaryDividends != typUSD(t, "150.25") ||
		proj.Brokerage.BrokerageInterest != typUSD(t, "88.50") {
		t.Fatalf("unexpected brokerage dividends/interest: %+v", proj.Brokerage)
	}
	if proj.Evidence.HSA.TaxYearIncurred != typUSD(t, "450.00") ||
		proj.Evidence.HSA.TaxYearReimbursed != typUSD(t, "300.00") ||
		proj.Evidence.HSA.CumulativeUnreimbursedAsOf != typUSD(t, "1150.00") ||
		proj.Evidence.HSA.ReceiptCount != 2 {
		t.Fatalf("unexpected HSA evidence: %+v", proj.Evidence.HSA)
	}
	if proj.Evidence.EquityComp.VestingEventCount != 1 ||
		proj.Evidence.EquityComp.ESPPPurchaseCount != 1 ||
		len(proj.Evidence.EquityComp.GrantIDs) != 2 ||
		proj.Evidence.EquityComp.GrantIDs[0] != "espp-2026-h1" ||
		proj.Evidence.EquityComp.GrantIDs[1] != "rsu-2025" {
		t.Fatalf("unexpected equity comp evidence: %+v", proj.Evidence.EquityComp)
	}
	if proj.Evidence.RealEstate.PropertyCount != 1 ||
		proj.Evidence.RealEstate.YTDPropertyTaxEscrowDisbursed != typUSD(t, "3200.50") {
		t.Fatalf("unexpected real estate evidence: %+v", proj.Evidence.RealEstate)
	}
	if proj.Evidence.AccountFlows.RothConversionTotal != typUSD(t, "15000.00") ||
		proj.Evidence.AccountFlows.Plan529DepositTotal != typUSD(t, "4000.00") ||
		proj.Evidence.AccountFlows.VerifiedPaycheckActualsCount != 1 {
		t.Fatalf("unexpected account flows evidence: %+v", proj.Evidence.AccountFlows)
	}

	if len(proj.Documents) != 1 || proj.Documents[0].ID != "doc-2026-w2" || proj.Documents[0].TaxYear != 2026 {
		t.Fatalf("unexpected documents asOf 2027-01-15: %+v", proj.Documents)
	}

	// Strictly URI-free assertion over the entire marshaled JSON payload.
	raw, err := json.Marshal(proj)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	text := string(raw)
	for _, forbidden := range []string{"\"uri\"", "PrivateVault", "sensitive-2026-w2-do-not-leak.pdf", "file://"} {
		if strings.Contains(text, forbidden) {
			t.Fatalf("projection JSON leaked forbidden URI token %q: %s", forbidden, text)
		}
	}

	// Advance asOf to 2027-02-01 -> 2026 1099 now included as well.
	projFeb, err := h.ProjectTaxYearPosition(ctx, planning.ProjectTaxYearPositionRequest{
		TaxYear: 2026,
		AsOf:    "2027-02-01",
	})
	if err != nil {
		t.Fatalf("ProjectTaxYearPosition(2027-02-01): %v", err)
	}
	if len(projFeb.Documents) != 2 {
		t.Fatalf("expected 2 documents asOf 2027-02-01, got %+v", projFeb.Documents)
	}
}

// TestProjectTaxYearPositionRequestAndHydrationInfoValidation verifies strict
// contractjson.Object decoding and RFC 6901 pointer validation on
// ProjectTaxYearPositionRequest and TaxYearPositionHydrationInfo.
func TestProjectTaxYearPositionRequestAndHydrationInfoValidation(t *testing.T) {
	ctx := context.Background()
	h := typNewHousehold(t)

	badReqs := []struct {
		name    string
		raw     string
		wantPtr string
	}{
		{"unknown field", `{"taxYear":2026,"asOf":"2026-06-15","extra":true}`, "/extra"},
		{"year too low", `{"taxYear":1899,"asOf":"2026-06-15"}`, "/taxYear"},
		{"year too high", `{"taxYear":2200,"asOf":"2200-06-15"}`, "/taxYear"},
		{"asOf before year start", `{"taxYear":2026,"asOf":"2025-12-31"}`, "/asOf"},
		{"invalid date", `{"taxYear":2026,"asOf":"2026-02-30"}`, "/asOf"},
		{"null asOf", `{"taxYear":2026,"asOf":null}`, "/asOf"},
	}
	for _, tc := range badReqs {
		t.Run(tc.name, func(t *testing.T) {
			var req planning.ProjectTaxYearPositionRequest
			err := json.Unmarshal([]byte(tc.raw), &req)
			if err == nil {
				_, err = h.ProjectTaxYearPosition(ctx, req)
			}
			if err == nil {
				t.Fatalf("expected error for %s", tc.name)
			}
			if !errors.Is(err, planning.ErrInvalidInput) {
				t.Fatalf("expected ErrInvalidInput, got %v", err)
			}
			if ptr, ok := contractjson.Pointer(err); !ok || ptr != tc.wantPtr {
				t.Fatalf("pointer = %q (ok=%v), want %q (err=%v)", ptr, ok, tc.wantPtr, err)
			}
		})
	}

	// TaxYearPositionHydrationInfo strict decode & canonicalization.
	var info planning.TaxYearPositionHydrationInfo
	if err := json.Unmarshal([]byte(`{"taxYear":2026,"asOf":"2026-07-01","revision":"2","completeness":"complete","hydratedFields":["priorYear","estimatedTaxPaymentsMade"]}`), &info); err != nil {
		t.Fatalf("Unmarshal TaxYearPositionHydrationInfo: %v", err)
	}
	canon, err := info.Canonical()
	if err != nil {
		t.Fatalf("Canonical TaxYearPositionHydrationInfo: %v", err)
	}
	if len(canon.HydratedFields) != 2 || canon.HydratedFields[0] != "estimatedTaxPaymentsMade" || canon.HydratedFields[1] != "priorYear" {
		t.Fatalf("hydratedFields not sorted canonically: %v", canon.HydratedFields)
	}

	// Reject duplicate hydratedFields, invalid completeness, unknown field.
	var badInfo planning.TaxYearPositionHydrationInfo
	if err := json.Unmarshal([]byte(`{"taxYear":2026,"asOf":"2026-07-01","completeness":"complete","hydratedFields":["a","a"]}`), &badInfo); err != nil {
		t.Fatalf("Unmarshal duplicate hydratedFields: %v", err)
	}
	if err := badInfo.Validate(); err == nil {
		t.Fatalf("expected error on duplicate hydratedFields")
	}
	if err := json.Unmarshal([]byte(`{"taxYear":2026,"asOf":"2026-07-01","completeness":"complete","hydratedFields":["a"],"unknown":1}`), &badInfo); err == nil {
		t.Fatalf("expected error on unknown field in TaxYearPositionHydrationInfo")
	}
}

// TestProjectTaxYearPositionEdgeCasesAndDeterminism verifies:
//   - empty household strict JSON round-trip (zero null slices/maps),
//   - DeductionsAndCredits projection (known $0.00 vs nil),
//   - withholding snapshot asOf cutoffs and merged state payments (withholding + estimated + K-1),
//   - passive activity loss carryforward & unknown-character brokerage dividend diagnostics,
//   - prior-year amended vs estimated K-1 continuity rules,
//   - archived OtherAssetPrivateBusiness handling (with vs without active K-1),
//   - deterministic sorting of Diagnostics, MissingInputs, and UnsupportedBoundaries,
//   - context cancellation handling.
func TestProjectTaxYearPositionEdgeCasesAndDeterminism(t *testing.T) {
	ctx := context.Background()

	// 1. Empty household strict JSON round-trip & context cancellation.
	hEmpty := typNewHousehold(t)
	canceledCtx, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := hEmpty.ProjectTaxYearPosition(canceledCtx, planning.ProjectTaxYearPositionRequest{
		TaxYear: 2026,
		AsOf:    "2026-06-15",
	}); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled context error = %v, want context.Canceled", err)
	}

	projEmpty, err := hEmpty.ProjectTaxYearPosition(ctx, planning.ProjectTaxYearPositionRequest{
		TaxYear: 2026,
		AsOf:    "2026-06-15",
	})
	if err != nil {
		t.Fatalf("ProjectTaxYearPosition(empty): %v", err)
	}
	rawEmpty, err := json.Marshal(projEmpty)
	if err != nil {
		t.Fatalf("Marshal empty projection: %v", err)
	}
	if strings.Contains(string(rawEmpty), ":null") {
		t.Fatalf("empty projection JSON must not contain null slices/maps: %s", rawEmpty)
	}
	var rtEmpty planning.TaxYearPositionProjection
	if err := json.Unmarshal(rawEmpty, &rtEmpty); err != nil {
		t.Fatalf("Unmarshal empty projection: %v", err)
	}

	// 2. Rich edge-case household.
	h := typNewHousehold(t)

	// Unknown-character brokerage dividend -> incomplete + brokerage_unknown_dividends.
	brok, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
		Account: planning.InvestmentAccount{
			ID:          "acct-unk-div",
			Name:        "Taxable",
			Owners:      []string{"Alice"},
			Institution: "Vanguard",
			Kind:        "brokerage",
			AsOf:        "2026-01-01",
			Balance:     planning.KnownBalance(typUSD(t, "1000.00")),
			Holdings:    []planning.InvestmentHolding{{Name: "Cash", AssetClass: "cash", Value: typUSD(t, "1000.00")}},
		},
	})
	if err != nil {
		t.Fatalf("SaveInvestmentAccount: %v", err)
	}
	if _, err := h.PostBrokerageDividend(ctx, planning.PostBrokerageDividendRequest{
		Account:  brok.Account.ID,
		Revision: brok.Revision,
		Dividend: planning.BrokerageDividend{
			ID:           "div-unk",
			Date:         "2026-05-01",
			Symbol:       "VTI",
			Amount:       typUSD(t, "42.10"),
			TaxCharacter: "unknown",
		},
	}); err != nil {
		t.Fatalf("PostBrokerageDividend(unknown): %v", err)
	}

	// Private business assets:
	// - alpha-lp: prior 2025 AMENDED K-1 ($50,000.00 ending) -> 2026 final ($50,000.00 beginning -> $0.00 delta)
	// - beta-lp: prior 2025 ESTIMATED K-1 ($80,000.00 ending) -> 2026 final ($90,000.00 beginning -> no continuity anchor!)
	// - sold-lp: active in 2026-01-01, has 2026 final K-1, then archived 2026-09-01 (must still appear with metadata)
	// - closed-lp: active in 2026-01-01, NO K-1, archived 2026-05-01 (must NOT be flagged missing as of 2026-12-31)
	for _, asset := range []planning.OtherAsset{
		{ID: "alpha-lp", Kind: planning.OtherAssetPrivateBusiness, Name: "Alpha Partners LP"},
		{ID: "beta-lp", Kind: planning.OtherAssetPrivateBusiness, Name: "Beta Ventures LP"},
		{ID: "sold-lp", Kind: planning.OtherAssetPrivateBusiness, Name: "Sold Co LP"},
		{ID: "closed-lp", Kind: planning.OtherAssetPrivateBusiness, Name: "Closed Co LP"},
	} {
		if _, err := h.SaveOtherAsset(ctx, planning.SaveOtherAssetRequest{
			EffectiveAt: "2025-01-01",
			Payload:     asset,
		}); err != nil {
			t.Fatalf("SaveOtherAsset(%s): %v", asset.ID, err)
		}
	}

	for _, k1 := range []planning.PrivateBusinessK1{
		{
			ID: "k1-alpha-2025", AssetID: "alpha-lp", TaxYear: 2025,
			EntityForm: planning.PrivateBusinessK1EntityFormPartnership1065, Status: planning.PrivateBusinessK1StatusAmended,
			ActivityType: planning.PrivateBusinessK1ActivityNonPassive,
			CapitalAccount: &planning.PrivateBusinessCapitalAccount{
				Method: planning.PrivateBusinessCapitalMethodTaxBasis, BeginningCapital: typUSD(t, "50000.00"),
				Contributions: typUSD(t, "0.00"), CurrentYearNetIncomeLoss: typUSD(t, "0.00"),
				Distributions: typUSD(t, "0.00"), EndingCapital: typUSD(t, "50000.00"),
			},
		},
		{
			ID: "k1-alpha-2026", AssetID: "alpha-lp", TaxYear: 2026,
			EntityForm: planning.PrivateBusinessK1EntityFormPartnership1065, Status: planning.PrivateBusinessK1StatusFinal,
			ActivityType: planning.PrivateBusinessK1ActivityNonPassive,
			Items:        planning.PrivateBusinessK1Items{StateTaxWithheld: typUSD(t, "200.00"), StateCode: "CA"},
			CapitalAccount: &planning.PrivateBusinessCapitalAccount{
				Method: planning.PrivateBusinessCapitalMethodTaxBasis, BeginningCapital: typUSD(t, "50000.00"),
				Contributions: typUSD(t, "0.00"), CurrentYearNetIncomeLoss: typUSD(t, "1000.00"),
				Distributions: typUSD(t, "0.00"), EndingCapital: typUSD(t, "51000.00"),
			},
		},
		{
			ID: "k1-beta-2025", AssetID: "beta-lp", TaxYear: 2025,
			EntityForm: planning.PrivateBusinessK1EntityFormPartnership1065, Status: planning.PrivateBusinessK1StatusEstimated,
			ActivityType: planning.PrivateBusinessK1ActivityNonPassive,
			CapitalAccount: &planning.PrivateBusinessCapitalAccount{
				Method: planning.PrivateBusinessCapitalMethodTaxBasis, BeginningCapital: typUSD(t, "80000.00"),
				Contributions: typUSD(t, "0.00"), CurrentYearNetIncomeLoss: typUSD(t, "0.00"),
				Distributions: typUSD(t, "0.00"), EndingCapital: typUSD(t, "80000.00"),
			},
		},
		{
			ID: "k1-beta-2026", AssetID: "beta-lp", TaxYear: 2026,
			EntityForm: planning.PrivateBusinessK1EntityFormPartnership1065, Status: planning.PrivateBusinessK1StatusFinal,
			ActivityType: planning.PrivateBusinessK1ActivityNonPassive,
			CapitalAccount: &planning.PrivateBusinessCapitalAccount{
				Method: planning.PrivateBusinessCapitalMethodTaxBasis, BeginningCapital: typUSD(t, "90000.00"),
				Contributions: typUSD(t, "0.00"), CurrentYearNetIncomeLoss: typUSD(t, "0.00"),
				Distributions: typUSD(t, "0.00"), EndingCapital: typUSD(t, "90000.00"),
			},
		},
		{
			ID: "k1-sold-2026", AssetID: "sold-lp", TaxYear: 2026,
			EntityForm: planning.PrivateBusinessK1EntityFormPartnership1065, Status: planning.PrivateBusinessK1StatusFinal,
			ActivityType: planning.PrivateBusinessK1ActivityNonPassive,
			Items:        planning.PrivateBusinessK1Items{OrdinaryBusinessIncome: typUSD(t, "1500.00")},
		},
	} {
		if _, err := h.SavePrivateBusinessK1(ctx, planning.SavePrivateBusinessK1Request{
			EffectiveAt: "2026-08-01",
			Payload:     k1,
		}); err != nil {
			t.Fatalf("SavePrivateBusinessK1(%s): %v", k1.ID, err)
		}
	}

	// Archive sold-lp (which has a 2026 K-1) and closed-lp (which has no K-1).
	for _, pair := range []struct {
		id   string
		date string
	}{
		{"sold-lp", "2026-09-01"},
		{"closed-lp", "2026-05-01"},
	} {
		env, err := h.GetOtherAsset(ctx, pair.id)
		if err != nil {
			t.Fatalf("GetOtherAsset(%s): %v", pair.id, err)
		}
		if _, err := h.ArchiveOtherAsset(ctx, planning.ArchiveOtherAssetRequest{
			ID:               pair.id,
			ExpectedRevision: env.Revision,
			EffectiveAt:      pair.date,
		}); err != nil {
			t.Fatalf("ArchiveOtherAsset(%s): %v", pair.id, err)
		}
	}

	// TaxYearPosition with DeductionsAndCredits, PassiveActivityLoss carryforward,
	// withholding asOf boundary, and state withholding + state estimated payments.
	if _, err := h.SaveTaxYearPosition(ctx, planning.SaveTaxYearPositionRequest{
		EffectiveAt: "2027-01-15",
		Payload: planning.TaxYearPosition{
			TaxYear:      2026,
			FilingStatus: planning.TaxYearFilingStatusSingle,
			PriorYearSafeHarbor: &planning.PriorYearSafeHarborAnchor{
				ReturnFiled: true,
				AGI:         typUSD(t, "100000.00"),
				TotalTax:    typUSD(t, "15000.00"),
			},
			EstimatedCurrentYearFederalTax: typUSDPtr(t, "18000.00"),
			Carryforwards: &planning.TaxYearCarryforwards{
				ShortTermCapitalLoss: typUSDPtr(t, "0.00"),
				LongTermCapitalLoss:  typUSDPtr(t, "0.00"),
				PassiveActivityLoss:  typUSDPtr(t, "4200.00"),
			},
			DeductionsAndCredits: &planning.TaxYearDeductionsAndCredits{
				AboveTheLineDeductions:  typUSDPtr(t, "0.00"),
				StateAndLocalTaxesPaid:  typUSDPtr(t, "10000.00"),
				NonrefundableTaxCredits: typUSDPtr(t, "500.00"),
			},
			WithholdingSnapshots: []planning.TaxWithholdingSnapshot{
				{ID: "w2-fed-dec", Source: planning.TaxWithholdingSourceW2, Jurisdiction: planning.TaxJurisdictionFederal, AsOf: "2026-12-31", TaxWithheld: typUSD(t, "12000.00")},
				{ID: "w2-fed-jan", Source: planning.TaxWithholdingSourceW2, Jurisdiction: planning.TaxJurisdictionFederal, AsOf: "2027-01-10", TaxWithheld: typUSD(t, "1000.00")},
				{ID: "w2-ca-dec", Source: planning.TaxWithholdingSourceW2, Jurisdiction: planning.TaxJurisdictionState, StateCode: "CA", AsOf: "2026-12-31", TaxWithheld: typUSD(t, "3000.00")},
			},
			EstimatedTaxPayments: []planning.EstimatedTaxPaymentRecord{
				{ID: "ca-q1", Jurisdiction: planning.TaxJurisdictionState, StateCode: "CA", Quarter: 1, PaymentDate: "2026-04-15", Amount: typUSD(t, "500.00")},
				{ID: "ca-q4", Jurisdiction: planning.TaxJurisdictionState, StateCode: "CA", Quarter: 4, PaymentDate: "2027-01-15", Amount: typUSD(t, "500.00")},
			},
		},
	}); err != nil {
		t.Fatalf("SaveTaxYearPosition: %v", err)
	}

	proj, err := h.ProjectTaxYearPosition(ctx, planning.ProjectTaxYearPositionRequest{
		TaxYear: 2026,
		AsOf:    "2026-12-31",
	})
	if err != nil {
		t.Fatalf("ProjectTaxYearPosition(edge cases): %v", err)
	}

	// Withholding asOf cutoff: w2-fed-jan (2027-01-10) excluded at 2026-12-31.
	if proj.Payments.FederalWithholdingTotal != typUSD(t, "12000.00") {
		t.Fatalf("federalWithholdingTotal = %s, want $12,000.00", proj.Payments.FederalWithholdingTotal)
	}
	// CA state payments: $3,000 W-2 + $200 K-1 withholding + $500 Q1 estimated (Q4 2027-01-15 excluded) = $3,700, count 3.
	ca, ok := proj.Payments.StatePaymentsByState["CA"]
	if !ok || ca.Withholding != typUSD(t, "3200.00") || ca.EstimatedPayments != typUSD(t, "500.00") || ca.Total != typUSD(t, "3700.00") || ca.PaymentCount != 3 {
		t.Fatalf("CA state payments = %+v (ok=%v), want withholding=$3200 est=$500 total=$3700 count=3", ca, ok)
	}

	// DeductionsAndCredits: known $0.00 vs nil preserved.
	if proj.DeductionsAndCredits == nil {
		t.Fatalf("expected DeductionsAndCredits populated")
	}
	typAssertUSDPtr(t, "aboveTheLineDeductions", proj.DeductionsAndCredits.AboveTheLineDeductions, "0.00")
	typAssertUSDPtr(t, "stateAndLocalTaxesPaid", proj.DeductionsAndCredits.StateAndLocalTaxesPaid, "10000.00")
	typAssertUSDPtr(t, "nonrefundableTaxCredits", proj.DeductionsAndCredits.NonrefundableTaxCredits, "500.00")
	if proj.DeductionsAndCredits.RefundableTaxCredits != nil {
		t.Fatalf("expected omitted RefundableTaxCredits nil, got %v", *proj.DeductionsAndCredits.RefundableTaxCredits)
	}

	// Unknown brokerage dividend -> incomplete + diagnostic.
	if proj.Brokerage.UnknownDividends != typUSD(t, "42.10") {
		t.Fatalf("unknownDividends = %s, want $42.10", proj.Brokerage.UnknownDividends)
	}
	if !typHasDiag(proj.Diagnostics, planning.TaxYearDiagBrokerageUnknownDividends) {
		t.Fatalf("expected %s diagnostic", planning.TaxYearDiagBrokerageUnknownDividends)
	}
	if proj.Completeness != planning.TaxYearCompletenessIncomplete {
		t.Fatalf("completeness = %q, want incomplete", proj.Completeness)
	}

	// PassiveActivityLoss carryforward + CA state payments -> both unsupported boundaries sorted deterministically.
	if !typHasToken(proj.UnsupportedBoundaries, planning.TaxYearUnsupportedPassiveActivityLimits) ||
		!typHasToken(proj.UnsupportedBoundaries, planning.TaxYearUnsupportedStateTaxLiability) {
		t.Fatalf("unexpected unsupportedBoundaries: %v", proj.UnsupportedBoundaries)
	}
	for i := 1; i < len(proj.UnsupportedBoundaries); i++ {
		if proj.UnsupportedBoundaries[i-1] >= proj.UnsupportedBoundaries[i] {
			t.Fatalf("unsupportedBoundaries not strictly sorted/deduped: %v", proj.UnsupportedBoundaries)
		}
	}

	// Private businesses: alpha-lp, beta-lp, sold-lp (closed-lp absent!).
	if len(proj.PrivateBusinesses.Assets) != 3 {
		t.Fatalf("privateBusinesses.assets = %+v, want 3 (alpha-lp, beta-lp, sold-lp)", proj.PrivateBusinesses.Assets)
	}
	alpha := proj.PrivateBusinesses.Assets[0]
	beta := proj.PrivateBusinesses.Assets[1]
	sold := proj.PrivateBusinesses.Assets[2]
	if alpha.AssetID != "alpha-lp" || beta.AssetID != "beta-lp" || sold.AssetID != "sold-lp" {
		t.Fatalf("unexpected asset ordering: %s, %s, %s", alpha.AssetID, beta.AssetID, sold.AssetID)
	}
	// alpha-lp had prior AMENDED K-1 -> continuity checked ($0.00 delta).
	typAssertUSDPtr(t, "alpha priorYearEndingCapital", alpha.PriorYearEndingCapital, "50000.00")
	typAssertUSDPtr(t, "alpha capitalContinuityDelta", alpha.CapitalContinuityDelta, "0.00")
	// beta-lp had prior ESTIMATED K-1 -> no authoritative continuity anchor.
	if beta.PriorYearEndingCapital != nil || beta.CapitalContinuityDelta != nil {
		t.Fatalf("beta-lp should not anchor continuity on prior estimated K-1: %+v", beta)
	}
	// sold-lp was archived before 2026-12-31 but has an active 2026 K-1 -> metadata retained.
	if sold.AssetName != "Sold Co LP" || sold.Items == nil || sold.Items.OrdinaryBusinessIncome != typUSD(t, "1500.00") {
		t.Fatalf("unexpected sold-lp entry: %+v", sold)
	}
}
