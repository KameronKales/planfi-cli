package planning_test

import (
	"encoding/json"
	"math"
	"reflect"
	"slices"
	"testing"

	"github.com/KameronKales/planfi-cli/internal/statetax"
	"github.com/KameronKales/planfi-cli/planning"
)

func strPtr(s string) *string { return &s }

func rothUSDPtr(t *testing.T, s string) *planning.USD {
	t.Helper()
	v := usd(t, s)
	return &v
}

func baselineRothStatePlan(t *testing.T) planning.Plan {
	t.Helper()
	plan := loadExamplePlan(t, "baseline-income-tax.json")
	plan.HouseholdRMD.Conversions = nil
	return plan
}

func TestCompareRothConversionsStateAC1CombinedCost(t *testing.T) {
	plan := baselineRothStatePlan(t)

	// MA B = $50,000.00, C = $100.00
	maRes, err := planning.CompareRothConversions(t.Context(), planning.RothConversionComparisonRequest{
		Plan:                       plan,
		SourceID:                   "traditional",
		DestinationID:              "roth",
		Month:                      1,
		Amounts:                    []planning.USD{usd(t, "100.00")},
		StateCode:                  strPtr("MA"),
		StateTaxElection:           strPtr(statetax.ElectionFullYearMAOrdinaryFullyTaxable),
		StateBaselineTaxableIncome: rothUSDPtr(t, "50000.00"),
		RequiredTaxTreatments:      []string{"state_tax"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if maRes.Status != "complete" || maRes.StateCode != "MA" || maRes.StateRulesVersion != statetax.RulesVersion2026 {
		t.Fatalf("unexpected MA header: status=%q state=%q ver=%q issues=%+v", maRes.Status, maRes.StateCode, maRes.StateRulesVersion, maRes.Issues)
	}
	if slices.Contains(maRes.Exclusions, "state_tax") {
		t.Fatalf("expected state_tax removed from MA exclusions, got %v", maRes.Exclusions)
	}
	ma0 := findCandidate(t, maRes, "0.00")
	if ma0.StateIncomeTax == nil || ma0.StateIncomeTax.String() != "2500.00" ||
		ma0.DeltaStateIncomeTax == nil || ma0.DeltaStateIncomeTax.String() != "0.00" ||
		ma0.CashAtMonth12.String() != "6546.00" {
		t.Fatalf("unexpected MA $0 candidate: %+v", ma0)
	}
	ma100 := findCandidate(t, maRes, "100.00")
	if ma100.Status != "evaluated" ||
		ma100.StateIncomeTax == nil || ma100.StateIncomeTax.String() != "2505.00" ||
		ma100.DeltaStateIncomeTax == nil || ma100.DeltaStateIncomeTax.String() != "5.00" ||
		ma100.DeltaFederalIncomeTax == nil || ma100.DeltaFederalIncomeTax.String() != "12.00" ||
		ma100.CashAtMonth12 == nil || ma100.CashAtMonth12.String() != "6529.00" ||
		ma100.CashAtHorizon == nil || ma100.CashAtHorizon.String() != "6529.00" {
		t.Fatalf("unexpected MA $100 candidate: %+v", ma100)
	}

	// FL full_year_fl -> two explicit zeros and December cash $6,534.00
	flRes, err := planning.CompareRothConversions(t.Context(), planning.RothConversionComparisonRequest{
		Plan:                  plan,
		SourceID:              "traditional",
		DestinationID:         "roth",
		Month:                 1,
		Amounts:               []planning.USD{usd(t, "100.00")},
		StateCode:             strPtr("FL"),
		StateTaxElection:      strPtr(statetax.ElectionFullYearFL),
		RequiredTaxTreatments: []string{"state_tax"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if flRes.Status != "complete" || flRes.StateCode != "FL" || flRes.StateRulesVersion != statetax.RulesVersion2026 {
		t.Fatalf("unexpected FL header: status=%q state=%q ver=%q", flRes.Status, flRes.StateCode, flRes.StateRulesVersion)
	}
	if slices.Contains(flRes.Exclusions, "state_tax") {
		t.Fatalf("expected state_tax removed from FL exclusions, got %v", flRes.Exclusions)
	}
	fl0 := findCandidate(t, flRes, "0.00")
	fl100 := findCandidate(t, flRes, "100.00")
	if fl0.StateIncomeTax == nil || fl0.StateIncomeTax.String() != "0.00" ||
		fl0.DeltaStateIncomeTax == nil || fl0.DeltaStateIncomeTax.String() != "0.00" ||
		fl100.StateIncomeTax == nil || fl100.StateIncomeTax.String() != "0.00" ||
		fl100.DeltaStateIncomeTax == nil || fl100.DeltaStateIncomeTax.String() != "0.00" ||
		fl100.CashAtMonth12.String() != "6534.00" {
		t.Fatalf("unexpected FL candidates: base=%+v c100=%+v", fl0, fl100)
	}
}

func TestCompareRothConversionsStateAC2FundingBoundaryAndCashGrowth(t *testing.T) {
	// Opening cash $17.00 -> MA max is $100.04 (fed $12.00 + state $5.00); $100.05 is cash_limited.
	plan17 := baselineRothStatePlan(t)
	plan17.Cash.InitialValue = usd(t, "17.00")
	res17, err := planning.CompareRothConversions(t.Context(), planning.RothConversionComparisonRequest{
		Plan:                       plan17,
		SourceID:                   "traditional",
		DestinationID:              "roth",
		Month:                      1,
		Amounts:                    []planning.USD{usd(t, "100.00"), usd(t, "100.04"), usd(t, "100.05")},
		StateCode:                  strPtr("MA"),
		StateTaxElection:           strPtr(statetax.ElectionFullYearMAOrdinaryFullyTaxable),
		StateBaselineTaxableIncome: rothUSDPtr(t, "50000.00"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if res17.Status != "complete" {
		t.Fatalf("expected complete at $17.00 cash, got %+v", res17)
	}
	th := findThreshold(t, res17, "ordinary_bracket")
	if th.Status != "cash_limited" || th.MaxConversion == nil || th.MaxConversion.String() != "100.04" {
		t.Fatalf("expected cash_limited maxConversion=100.04, got %+v", th)
	}
	c10004 := findCandidate(t, res17, "100.04")
	if c10004.Status != "evaluated" || c10004.DeltaFederalIncomeTax.String() != "12.00" || c10004.DeltaStateIncomeTax.String() != "5.00" {
		t.Fatalf("unexpected $100.04 candidate: %+v", c10004)
	}
	c10005 := findCandidate(t, res17, "100.05")
	if c10005.Status != "cash_limited" ||
		c10005.OrdinaryTaxableIncome != nil || c10005.FederalIncomeTax != nil || c10005.DeltaFederalIncomeTax != nil ||
		c10005.StateIncomeTax != nil || c10005.DeltaStateIncomeTax != nil ||
		c10005.CashAtMonth12 != nil || c10005.CashAtHorizon != nil {
		t.Fatalf("expected unexecutable $100.05 candidate with absent projections, got %+v", c10005)
	}

	// Opening cash $16.99 -> even $100.00 is cash_limited.
	plan1699 := baselineRothStatePlan(t)
	plan1699.Cash.InitialValue = usd(t, "16.99")
	res1699, err := planning.CompareRothConversions(t.Context(), planning.RothConversionComparisonRequest{
		Plan:                       plan1699,
		SourceID:                   "traditional",
		DestinationID:              "roth",
		Month:                      1,
		Amounts:                    []planning.USD{usd(t, "100.00")},
		StateCode:                  strPtr("MA"),
		StateTaxElection:           strPtr(statetax.ElectionFullYearMAOrdinaryFullyTaxable),
		StateBaselineTaxableIncome: rothUSDPtr(t, "50000.00"),
	})
	if err != nil {
		t.Fatal(err)
	}
	c100 := findCandidate(t, res1699, "100.00")
	if c100.Status != "cash_limited" || c100.StateIncomeTax != nil || c100.DeltaStateIncomeTax != nil || c100.CashAtMonth12 != nil {
		t.Fatalf("expected $100.00 cash_limited at $16.99 cash with absent projections, got %+v", c100)
	}

	// Positive cash growth (12% annual) + 36-month horizon (via Medicare lookback)
	// proves the $5.00 incremental state tax is debited in conversion month 1,
	// not merely subtracted from the final displayed balance.
	growthPlan := loadExamplePlan(t, "medicare-premium-lookback.json")
	growthPlan.HouseholdRMD.Conversions = nil
	growthPlan.Cash.InitialValue = usd(t, "25000.00")
	growthPlan.Cash.AnnualAppreciationRate = 0.12
	growthPlan.HouseholdRMD.SeniorDeductions = &planning.SeniorDeductions{TaxpayerBirthDates: []string{"1961-01-02"}}
	growthPlan.HouseholdRMD.IncomeTaxFunding = &planning.IncomeTaxFunding{
		IncomeBasis:              planning.IncomeBasisGross,
		AnnualFederalWithholding: usd(t, "0.00"),
	}
	flGrowth, err := planning.CompareRothConversions(t.Context(), planning.RothConversionComparisonRequest{
		Plan:             growthPlan,
		SourceID:         "traditional",
		DestinationID:    "roth",
		Month:            1,
		Amounts:          []planning.USD{usd(t, "100.00")},
		StateCode:        strPtr("FL"),
		StateTaxElection: strPtr(statetax.ElectionFullYearFL),
	})
	if err != nil {
		t.Fatal(err)
	}
	maGrowth, err := planning.CompareRothConversions(t.Context(), planning.RothConversionComparisonRequest{
		Plan:                       growthPlan,
		SourceID:                   "traditional",
		DestinationID:              "roth",
		Month:                      1,
		Amounts:                    []planning.USD{usd(t, "100.00")},
		StateCode:                  strPtr("MA"),
		StateTaxElection:           strPtr(statetax.ElectionFullYearMAOrdinaryFullyTaxable),
		StateBaselineTaxableIncome: rothUSDPtr(t, "50000.00"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if maGrowth.Months != 36 || flGrowth.Months != 36 {
		t.Fatalf("expected 36-month horizon, got MA=%d FL=%d", maGrowth.Months, flGrowth.Months)
	}
	flG100 := findCandidate(t, flGrowth, "100.00")
	maG100 := findCandidate(t, maGrowth, "100.00")
	diff12 := flG100.CashAtMonth12.Cents() - maG100.CashAtMonth12.Cents()
	diff36 := flG100.CashAtHorizon.Cents() - maG100.CashAtHorizon.Cents()
	// $5.00 debited in month 1 foregoes 11 months of 12% growth (~$5.55) by month 12
	// and 35 months of 12% growth (~$6.96) by month 36; a naive final-balance subtraction
	// would yield exactly 500 cents ($5.00) at both horizons.
	if diff12 < 550 || diff12 > 560 {
		t.Fatalf("expected month-12 cash impact ~555 cents from month-1 state debit with 12%% growth, got %d (FL=%s MA=%s)",
			diff12, flG100.CashAtMonth12, maG100.CashAtMonth12)
	}
	if diff36 < 690 || diff36 > 705 {
		t.Fatalf("expected month-36 cash impact ~696 cents from month-1 state debit with 12%% growth, got %d (FL=%s MA=%s)",
			diff36, flG100.CashAtHorizon, maG100.CashAtHorizon)
	}
}

func TestCompareRothConversionsStateAC3SurtaxRoundingAndOverflow(t *testing.T) {
	for _, status := range []planning.FilingStatus{planning.FilingStatusSingle, planning.FilingStatusMarriedJoint} {
		plan := baselineRothStatePlan(t)
		plan.Cash.InitialValue = usd(t, "50000.00")
		plan.HouseholdRMD.FilingStatus = status
		if status == planning.FilingStatusMarriedJoint {
			plan.HouseholdRMD.SeniorDeductions = &planning.SeniorDeductions{
				TaxpayerBirthDates: []string{"1961-01-02", "1961-06-15"},
			}
		}

		// B = H - $100 = $1,107,650.00
		resBelow, err := planning.CompareRothConversions(t.Context(), planning.RothConversionComparisonRequest{
			Plan:          plan,
			SourceID:      "traditional",
			DestinationID: "roth",
			Month:         1,
			Amounts: []planning.USD{
				usd(t, "99.99"),
				usd(t, "100.00"),
				usd(t, "100.01"),
				usd(t, "100.25"),
				usd(t, "200.00"),
			},
			StateCode:                  strPtr("MA"),
			StateTaxElection:           strPtr(statetax.ElectionFullYearMAOrdinaryFullyTaxable),
			StateBaselineTaxableIncome: rothUSDPtr(t, "1107650.00"),
		})
		if err != nil {
			t.Fatalf("[%s] B=H-$100: %v", status, err)
		}
		wantDeltas := map[string]string{
			"99.99":  "5.00",
			"100.00": "5.00",
			"100.01": "5.00",
			"100.25": "5.02",
			"200.00": "14.00",
		}
		for amt, want := range wantDeltas {
			c := findCandidate(t, resBelow, amt)
			if c.DeltaStateIncomeTax == nil || c.DeltaStateIncomeTax.String() != want {
				t.Fatalf("[%s] B=H-$100 C=%s: got delta=%v, want %s", status, amt, c.DeltaStateIncomeTax, want)
			}
		}

		// B = H = $1,107,750.00, C = $200.00 -> delta $18.00
		resAt, err := planning.CompareRothConversions(t.Context(), planning.RothConversionComparisonRequest{
			Plan:                       plan,
			SourceID:                   "traditional",
			DestinationID:              "roth",
			Month:                      1,
			Amounts:                    []planning.USD{usd(t, "200.00")},
			StateCode:                  strPtr("MA"),
			StateTaxElection:           strPtr(statetax.ElectionFullYearMAOrdinaryFullyTaxable),
			StateBaselineTaxableIncome: rothUSDPtr(t, "1107750.00"),
		})
		if err != nil {
			t.Fatalf("[%s] B=H: %v", status, err)
		}
		if c := findCandidate(t, resAt, "200.00"); c.DeltaStateIncomeTax == nil || c.DeltaStateIncomeTax.String() != "18.00" {
			t.Fatalf("[%s] B=H C=$200: got %+v, want delta 18.00", status, c)
		}

		// Half-cent tie: B = $50,000.09, C = $0.01 -> $2,500.00 to $2,500.01 (delta $0.01)
		resHalf, err := planning.CompareRothConversions(t.Context(), planning.RothConversionComparisonRequest{
			Plan:                       plan,
			SourceID:                   "traditional",
			DestinationID:              "roth",
			Month:                      1,
			Amounts:                    []planning.USD{usd(t, "0.01")},
			StateCode:                  strPtr("MA"),
			StateTaxElection:           strPtr(statetax.ElectionFullYearMAOrdinaryFullyTaxable),
			StateBaselineTaxableIncome: rothUSDPtr(t, "50000.09"),
		})
		if err != nil {
			t.Fatalf("[%s] half-cent: %v", status, err)
		}
		h0 := findCandidate(t, resHalf, "0.00")
		h1 := findCandidate(t, resHalf, "0.01")
		if h0.StateIncomeTax.String() != "2500.00" || h1.StateIncomeTax.String() != "2500.01" || h1.DeltaStateIncomeTax.String() != "0.01" {
			t.Fatalf("[%s] half-cent mismatch: base=%+v c01=%+v", status, h0, h1)
		}
	}

	// Checked overflow guard through public API: B = MaxInt64 - 50 with $100k source must fail cleanly.
	plan := baselineRothStatePlan(t)
	overflowBase := planning.USDFromCents(math.MaxInt64 - 50)
	_, err := planning.CompareRothConversions(t.Context(), planning.RothConversionComparisonRequest{
		Plan:                       plan,
		SourceID:                   "traditional",
		DestinationID:              "roth",
		Month:                      1,
		StateCode:                  strPtr("MA"),
		StateTaxElection:           strPtr(statetax.ElectionFullYearMAOrdinaryFullyTaxable),
		StateBaselineTaxableIncome: &overflowBase,
	})
	if err == nil {
		t.Fatal("expected overflow error for MaxInt64-50 baseline + source IRA balance")
	}
	if ptr, ok := planning.InputPointer(err); !ok || ptr != "/stateBaselineTaxableIncome" {
		t.Fatalf("expected invalid_input pointer /stateBaselineTaxableIncome, got ok=%v ptr=%q err=%v", ok, ptr, err)
	}
}

func TestCompareRothConversionsStateAC4ContractCompletenessAndV1Compat(t *testing.T) {
	plan := baselineRothStatePlan(t)

	// 1. Missing MA base -> insufficient_input at /stateBaselineTaxableIncome
	missingBase, err := planning.CompareRothConversions(t.Context(), planning.RothConversionComparisonRequest{
		Plan:             plan,
		SourceID:         "traditional",
		DestinationID:    "roth",
		Month:            1,
		StateCode:        strPtr("MA"),
		StateTaxElection: strPtr(statetax.ElectionFullYearMAOrdinaryFullyTaxable),
	})
	if err != nil {
		t.Fatal(err)
	}
	if missingBase.Status != "insufficient_input" || missingBase.StateCode != "" || missingBase.StateRulesVersion != "" ||
		len(missingBase.Thresholds) != 0 || len(missingBase.Candidates) != 0 ||
		!slices.Contains(missingBase.Exclusions, "state_tax") ||
		len(missingBase.Issues) != 1 || missingBase.Issues[0].Code != "missing_state_taxable_income" ||
		missingBase.Issues[0].Pointer != "/stateBaselineTaxableIncome" {
		t.Fatalf("unexpected missing MA base result: %+v", missingBase)
	}

	// 2. Explicit $0.00 MA base -> complete
	zeroBase, err := planning.CompareRothConversions(t.Context(), planning.RothConversionComparisonRequest{
		Plan:                       plan,
		SourceID:                   "traditional",
		DestinationID:              "roth",
		Month:                      1,
		Amounts:                    []planning.USD{usd(t, "100.00")},
		StateCode:                  strPtr("MA"),
		StateTaxElection:           strPtr(statetax.ElectionFullYearMAOrdinaryFullyTaxable),
		StateBaselineTaxableIncome: rothUSDPtr(t, "0.00"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if zeroBase.Status != "complete" || findCandidate(t, zeroBase, "0.00").StateIncomeTax.String() != "0.00" ||
		findCandidate(t, zeroBase, "100.00").DeltaStateIncomeTax.String() != "5.00" {
		t.Fatalf("unexpected explicit $0.00 MA base result: %+v", zeroBase)
	}

	// 3. Missing election for FL -> insufficient_input at /stateTaxElection
	missingFL, err := planning.CompareRothConversions(t.Context(), planning.RothConversionComparisonRequest{
		Plan:          plan,
		SourceID:      "traditional",
		DestinationID: "roth",
		Month:         1,
		StateCode:     strPtr("FL"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if missingFL.Status != "insufficient_input" || len(missingFL.Issues) != 1 ||
		missingFL.Issues[0].Code != "missing_state_tax_election" || missingFL.Issues[0].Pointer != "/stateTaxElection" {
		t.Fatalf("unexpected missing FL election result: %+v", missingFL)
	}

	// 4. election = "other" -> unsupported/state_tax at /stateTaxElection
	otherRes, err := planning.CompareRothConversions(t.Context(), planning.RothConversionComparisonRequest{
		Plan:             plan,
		SourceID:         "traditional",
		DestinationID:    "roth",
		Month:            1,
		StateCode:        strPtr("MA"),
		StateTaxElection: strPtr(statetax.ElectionOther),
	})
	if err != nil {
		t.Fatal(err)
	}
	if otherRes.Status != "unsupported" || otherRes.StateCode != "" || otherRes.StateRulesVersion != "" ||
		!slices.Contains(otherRes.Exclusions, "state_tax") ||
		len(otherRes.Issues) != 1 || otherRes.Issues[0].Code != "state_tax" || otherRes.Issues[0].Pointer != "/stateTaxElection" {
		t.Fatalf("unexpected other election result: %+v", otherRes)
	}

	// 5. Unmodeled state "CA" -> unsupported/state_tax at /stateCode
	caRes, err := planning.CompareRothConversions(t.Context(), planning.RothConversionComparisonRequest{
		Plan:          plan,
		SourceID:      "traditional",
		DestinationID: "roth",
		Month:         1,
		StateCode:     strPtr("CA"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if caRes.Status != "unsupported" || !slices.Contains(caRes.Exclusions, "state_tax") ||
		len(caRes.Issues) != 1 || caRes.Issues[0].Code != "state_tax" || caRes.Issues[0].Pointer != "/stateCode" {
		t.Fatalf("unexpected CA result: %+v", caRes)
	}

	// 6. Tax year 2027 with MA -> unsupported_tax_year and state_tax remains in exclusions
	plan2027 := baselineRothStatePlan(t)
	plan2027.HouseholdRMD.FirstCalendarYear = 2027
	res2027, err := planning.CompareRothConversions(t.Context(), planning.RothConversionComparisonRequest{
		Plan:                       plan2027,
		SourceID:                   "traditional",
		DestinationID:              "roth",
		Month:                      1,
		StateCode:                  strPtr("MA"),
		StateTaxElection:           strPtr(statetax.ElectionFullYearMAOrdinaryFullyTaxable),
		StateBaselineTaxableIncome: rothUSDPtr(t, "50000.00"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if res2027.Status != "unsupported" || !slices.Contains(res2027.Exclusions, "state_tax") ||
		res2027.StateCode != "" || res2027.StateRulesVersion != "" ||
		len(res2027.Issues) != 1 || res2027.Issues[0].Code != "unsupported_tax_year" {
		t.Fatalf("unexpected 2027 MA result: %+v", res2027)
	}

	// 7. Conflicting legacy plan-level state election -> unsupported/state_tax at legacy pointer
	planConflict := baselineRothStatePlan(t)
	planConflict.TaxSettings = &planning.TaxSettings{StateCode: strPtr("FL")}
	conflictRes, err := planning.CompareRothConversions(t.Context(), planning.RothConversionComparisonRequest{
		Plan:                       planConflict,
		SourceID:                   "traditional",
		DestinationID:              "roth",
		Month:                      1,
		StateCode:                  strPtr("MA"),
		StateTaxElection:           strPtr(statetax.ElectionFullYearMAOrdinaryFullyTaxable),
		StateBaselineTaxableIncome: rothUSDPtr(t, "50000.00"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if conflictRes.Status != "unsupported" || !slices.Contains(conflictRes.Exclusions, "state_tax") ||
		len(conflictRes.Issues) != 1 || conflictRes.Issues[0].Code != "state_tax" ||
		conflictRes.Issues[0].Pointer != "/plan/taxSettings/stateCode" {
		t.Fatalf("unexpected conflicting legacy plan state result: %+v", conflictRes)
	}

	// 8. requiredTaxTreatments: ["state_tax", "niit"] with complete MA -> only niit fails at /requiredTaxTreatments/1
	niitRes, err := planning.CompareRothConversions(t.Context(), planning.RothConversionComparisonRequest{
		Plan:                       plan,
		SourceID:                   "traditional",
		DestinationID:              "roth",
		Month:                      1,
		StateCode:                  strPtr("MA"),
		StateTaxElection:           strPtr(statetax.ElectionFullYearMAOrdinaryFullyTaxable),
		StateBaselineTaxableIncome: rothUSDPtr(t, "50000.00"),
		RequiredTaxTreatments:      []string{"state_tax", "niit"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if niitRes.Status != "unsupported" || len(niitRes.Issues) != 1 ||
		niitRes.Issues[0].Code != "niit" || niitRes.Issues[0].Pointer != "/requiredTaxTreatments/1" ||
		len(niitRes.Thresholds) != 0 || len(niitRes.Candidates) != 0 {
		t.Fatalf("unexpected requiredTaxTreatments [state_tax, niit] result: %+v", niitRes)
	}

	// 9. Omitted state inputs preserve v1 payload and standalone state_tax requirement
	v1Req := planning.RothConversionComparisonRequest{
		Plan:                  plan,
		SourceID:              "traditional",
		DestinationID:         "roth",
		Month:                 1,
		RequiredTaxTreatments: []string{"state_tax"},
	}
	v1Unsupported, err := planning.CompareRothConversions(t.Context(), v1Req)
	if err != nil {
		t.Fatal(err)
	}
	if v1Unsupported.Status != "unsupported" || len(v1Unsupported.Issues) != 1 ||
		v1Unsupported.Issues[0].Code != "state_tax" || v1Unsupported.Issues[0].Pointer != "/requiredTaxTreatments/0" {
		t.Fatalf("standalone state_tax requirement changed: %+v", v1Unsupported)
	}

	// 10. Malformed inputs return invalid_input with RFC 6901 pointer
	negBase := planning.USDFromCents(-1)
	malformed := []struct {
		name string
		req  planning.RothConversionComparisonRequest
		ptr  string
	}{
		{"lowercase stateCode", planning.RothConversionComparisonRequest{Plan: plan, SourceID: "traditional", DestinationID: "roth", Month: 1, StateCode: strPtr("ma")}, "/stateCode"},
		{"long stateCode", planning.RothConversionComparisonRequest{Plan: plan, SourceID: "traditional", DestinationID: "roth", Month: 1, StateCode: strPtr("MASS")}, "/stateCode"},
		{"unknown election", planning.RothConversionComparisonRequest{Plan: plan, SourceID: "traditional", DestinationID: "roth", Month: 1, StateCode: strPtr("MA"), StateTaxElection: strPtr("bogus")}, "/stateTaxElection"},
		{"mismatched election", planning.RothConversionComparisonRequest{Plan: plan, SourceID: "traditional", DestinationID: "roth", Month: 1, StateCode: strPtr("MA"), StateTaxElection: strPtr(statetax.ElectionFullYearFL)}, "/stateTaxElection"},
		{"election without stateCode", planning.RothConversionComparisonRequest{Plan: plan, SourceID: "traditional", DestinationID: "roth", Month: 1, StateTaxElection: strPtr(statetax.ElectionFullYearFL)}, "/stateTaxElection"},
		{"base without stateCode", planning.RothConversionComparisonRequest{Plan: plan, SourceID: "traditional", DestinationID: "roth", Month: 1, StateBaselineTaxableIncome: rothUSDPtr(t, "50000.00")}, "/stateBaselineTaxableIncome"},
		{"negative base", planning.RothConversionComparisonRequest{Plan: plan, SourceID: "traditional", DestinationID: "roth", Month: 1, StateCode: strPtr("MA"), StateTaxElection: strPtr(statetax.ElectionFullYearMAOrdinaryFullyTaxable), StateBaselineTaxableIncome: &negBase}, "/stateBaselineTaxableIncome"},
		{"FL with base", planning.RothConversionComparisonRequest{Plan: plan, SourceID: "traditional", DestinationID: "roth", Month: 1, StateCode: strPtr("FL"), StateTaxElection: strPtr(statetax.ElectionFullYearFL), StateBaselineTaxableIncome: rothUSDPtr(t, "0.00")}, "/stateBaselineTaxableIncome"},
	}
	for _, tc := range malformed {
		_, err := planning.CompareRothConversions(t.Context(), tc.req)
		if err == nil {
			t.Errorf("%s: expected error, got nil", tc.name)
			continue
		}
		if ptr, ok := planning.InputPointer(err); !ok || ptr != tc.ptr {
			t.Errorf("%s: expected pointer %s, got ok=%v ptr=%q err=%v", tc.name, tc.ptr, ok, ptr, err)
		}
	}
}

func TestCompareRothConversionsStateAC5SavedSQLiteReplayAndNonMutation(t *testing.T) {
	h := openRothTestHousehold(t, "sqlite", "roth-state-ac5.sqlite")
	plan := baselineRothStatePlan(t)
	if _, err := h.SetOpeningCash(t.Context(), "2026-01-01", usd(t, "10000.00"), ""); err != nil {
		t.Fatal(err)
	}
	info, err := h.CreateScenario(t.Context(), "ma-baseline", plan)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.UseBudgetCash(t.Context(), planning.BudgetCashRequest{
		Scenario: "ma-baseline",
		Revision: info.Revision,
		Action:   planning.LinkBudgetCash,
		Month:    "opening",
	}); err != nil {
		t.Fatal(err)
	}
	beforeScen, err := h.GetScenario(t.Context(), "ma-baseline")
	if err != nil {
		t.Fatal(err)
	}
	beforeBudget, err := h.MonthlyBudget(t.Context(), "2026-01")
	if err != nil {
		t.Fatal(err)
	}

	inlineRes, err := planning.CompareRothConversions(t.Context(), planning.RothConversionComparisonRequest{
		Plan:                       plan,
		SourceID:                   "traditional",
		DestinationID:              "roth",
		Month:                      1,
		Amounts:                    []planning.USD{usd(t, "100.00")},
		StateCode:                  strPtr("MA"),
		StateTaxElection:           strPtr(statetax.ElectionFullYearMAOrdinaryFullyTaxable),
		StateBaselineTaxableIncome: rothUSDPtr(t, "50000.00"),
	})
	if err != nil {
		t.Fatal(err)
	}

	savedReq := planning.RothConversionComparisonRequest{
		Scenario:                   "ma-baseline",
		SourceID:                   "traditional",
		DestinationID:              "roth",
		Month:                      1,
		Amounts:                    []planning.USD{usd(t, "100.00")},
		StateCode:                  strPtr("MA"),
		StateTaxElection:           strPtr(statetax.ElectionFullYearMAOrdinaryFullyTaxable),
		StateBaselineTaxableIncome: rothUSDPtr(t, "50000.00"),
	}
	savedRes1, err := h.CompareRothConversions(t.Context(), savedReq)
	if err != nil {
		t.Fatal(err)
	}
	savedRes2, err := h.CompareRothConversions(t.Context(), savedReq)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(inlineRes, savedRes1) || !reflect.DeepEqual(savedRes1, savedRes2) {
		t.Fatalf("saved SQLite replay mismatch:\ninline=%+v\nsaved1=%+v\nsaved2=%+v", inlineRes, savedRes1, savedRes2)
	}

	afterScen, err := h.GetScenario(t.Context(), "ma-baseline")
	if err != nil {
		t.Fatal(err)
	}
	afterBudget, err := h.MonthlyBudget(t.Context(), "2026-01")
	if err != nil {
		t.Fatal(err)
	}
	beforeDoc, _ := json.Marshal(beforeScen.Plan)
	afterDoc, _ := json.Marshal(afterScen.Plan)
	if beforeScen.Revision != afterScen.Revision || string(beforeDoc) != string(afterDoc) {
		t.Fatalf("scenario mutated on read: rev %q->%q", beforeScen.Revision, afterScen.Revision)
	}
	if !reflect.DeepEqual(beforeBudget, afterBudget) {
		t.Fatalf("budget month mutated on read: before=%+v after=%+v", beforeBudget, afterBudget)
	}
}
