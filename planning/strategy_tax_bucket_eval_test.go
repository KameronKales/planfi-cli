package planning

import (
	"context"
	"encoding/json"
	"slices"
	"testing"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/internal/specialist"
)

const testTaxBucketDigest = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

func makeTestTaxBucketAction(id, kind string, buckets []ActionBucketEffect, tax *ActionTaxEffects) CandidateFinancialAction {
	act := CandidateFinancialAction{
		ID:               id,
		Kind:             kind,
		SourceOp:         "caller_supplied",
		Title:            "Action " + id,
		Summary:          "Synthetic strategy action " + id,
		AffectedAccounts: []string{},
		AffectedEntities: []string{},
		ResourceEffects:  []ActionResourceEffect{},
		BucketEffects:    buckets,
		TaxEffects:       tax,
		Horizon: ActionHorizon{
			StartDate:     "2026-06-15",
			HorizonMonths: 12,
		},
		GoalIDs:          []string{},
		EvidenceRefs:     []string{},
		DependsOn:        []string{},
		IncompatibleWith: []string{},
		Authorization: ActionAuthorizationSpec{
			Requirement: StrategyAuthExplicitHumanApproval,
		},
		Provenance: ActionEngineProvenance{
			HouseholdStateDigest: testTaxBucketDigest,
			AsOf:                 "2026-06-15",
			Caveats:              []string{},
		},
	}
	canon, err := act.Canonical()
	if err != nil {
		panic(err)
	}
	return canon
}

func hydrateTaxBucketSnapshotForTest(t *testing.T, h *Household, asOf string) *strategyTaxBucketSnapshot {
	t.Helper()
	var snap *strategyTaxBucketSnapshot
	err := h.db.View(context.Background(), func(tx household.Reader) error {
		var hErr error
		snap, hErr = hydrateStrategyTaxBucketSnapshotTx(context.Background(), tx, asOf)
		return hErr
	})
	if err != nil {
		t.Fatalf("hydrateStrategyTaxBucketSnapshotTx(%s): %v", asOf, err)
	}
	return snap
}

func taxBucketUSDPtr(cents int64) *USD {
	u := USDFromCents(cents)
	return &u
}

func openTaxBucketMemoryHousehold(t *testing.T) *Household {
	t.Helper()
	return openTestHousehold(t, memory.New())
}

func TestStrategyStatutoryLimits(t *testing.T) {
	ctx := context.Background()

	t.Run("case_2a_ira_combined_cap_and_observed_flow_ytd", func(t *testing.T) {
		h := openTaxBucketMemoryHousehold(t)

		// Seed Pat's Traditional IRA with an observed $3,600.00 YTD contribution flow.
		if _, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{
			Account: InvestmentAccount{
				ID:          "trad-ira-pat",
				Name:        "Pat Traditional IRA",
				Owners:      []string{"pat"},
				Institution: "Example Custody",
				Kind:        "traditional-ira",
				AsOf:        "2026-07-01",
				Balance:     KnownBalance(USDFromCents(5000000)),
			},
		}); err != nil {
			t.Fatalf("SaveInvestmentAccount: %v", err)
		}
		if _, err := h.SaveInvestmentFlow(ctx, InvestmentFlow{
			ID:        "flow-ira-pat-2026-q1",
			Date:      "2026-03-15",
			ToAccount: "trad-ira-pat",
			Amount:    USDFromCents(360000),
		}); err != nil {
			t.Fatalf("SaveInvestmentFlow: %v", err)
		}

		snap := hydrateTaxBucketSnapshotForTest(t, h, "2026-07-01")
		if snap.taxRulesVersion != "2026.7" {
			t.Fatalf("taxRulesVersion = %q, want 2026.7", snap.taxRulesVersion)
		}

		actTrad1 := makeTestTaxBucketAction("act-trad-1", "ira_contribution", []ActionBucketEffect{{
			BucketRef:       "ira:2026:pat",
			TaxYear:         2026,
			Amount:          USDFromCents(300000),
			EffectiveDate:   "2026-07-01",
			StatutoryRuleID: StatutoryRuleIRAContributionLimit,
			SubjectEntityID: "pat",
		}}, &ActionTaxEffects{
			TaxYear:          2026,
			EligibilityFlags: []string{TaxEligibilityFlagTraditionalIRANondeductible},
		})
		actTrad2Exact := makeTestTaxBucketAction("act-trad-2", "ira_contribution", []ActionBucketEffect{{
			BucketRef:       "ira:2026:pat",
			TaxYear:         2026,
			Amount:          USDFromCents(200000),
			EffectiveDate:   "2026-07-01",
			StatutoryRuleID: StatutoryRuleIRAContributionLimit,
			SubjectEntityID: "pat",
		}}, &ActionTaxEffects{
			TaxYear:          2026,
			EligibilityFlags: []string{TaxEligibilityFlagTraditionalIRANondeductible},
		})
		actTrad2Over := makeTestTaxBucketAction("act-trad-2-over", "ira_contribution", []ActionBucketEffect{{
			BucketRef:       "ira:2026:pat",
			TaxYear:         2026,
			Amount:          USDFromCents(200001),
			EffectiveDate:   "2026-07-01",
			StatutoryRuleID: StatutoryRuleIRAContributionLimit,
			SubjectEntityID: "pat",
		}}, &ActionTaxEffects{
			TaxYear:          2026,
			EligibilityFlags: []string{TaxEligibilityFlagTraditionalIRANondeductible},
		})

		// Observed InvestmentFlow YTD ($3,600) + $3,000 + $2,000 = $8,600.00 (exact age-52 cap).
		resExact, err := evaluateStrategyTaxAndBuckets(snap, strategyTaxBucketEvalInput{
			Strategy:           CompositeStrategy{ID: "s-ira-ok", Name: "IRA Exact", ActionIDs: []string{"act-trad-1", "act-trad-2"}},
			ActionByID:         map[string]CandidateFinancialAction{"act-trad-1": actTrad1, "act-trad-2": actTrad2Exact},
			TaxpayerBirthDates: map[string]string{"pat": "1974-03-10"},
		})
		if err != nil {
			t.Fatalf("evaluateStrategyTaxAndBuckets(exact): %v", err)
		}
		if len(resExact.Violations) != 0 || len(resExact.MissingInputs) != 0 || len(resExact.UnsupportedElections) != 0 {
			t.Fatalf("expected clean exact IRA evaluation, got violations=%+v missing=%v unsupported=%v", resExact.Violations, resExact.MissingInputs, resExact.UnsupportedElections)
		}
		if len(resExact.BucketLedgers) != 1 {
			t.Fatalf("expected 1 bucket ledger, got %d", len(resExact.BucketLedgers))
		}
		l := resExact.BucketLedgers[0]
		if lim, ok := l.Limit.Value(); !ok || lim.Cents() != 860000 {
			t.Fatalf("limit = %v, want $8,600.00", l.Limit)
		}
		if ytd, ok := l.YTDUsed.Value(); !ok || ytd.Cents() != 360000 {
			t.Fatalf("ytdUsed = %v, want $3,600.00", l.YTDUsed)
		}
		if proj, ok := l.ProjectedTotal.Value(); !ok || proj.Cents() != 860000 {
			t.Fatalf("projectedTotal = %v, want $8,600.00", l.ProjectedTotal)
		}
		if rem, ok := l.RemainingHeadroom.Value(); !ok || rem.Cents() != 0 {
			t.Fatalf("remainingHeadroom = %v, want $0.00", l.RemainingHeadroom)
		}
		if l.Exceeded || l.Completeness != StrategySubCompletenessComplete {
			t.Fatalf("unexpected ledger status: exceeded=%v completeness=%q", l.Exceeded, l.Completeness)
		}

		// Caller ytdBuckets override must NOT double-count against observed InvestmentFlow ($3,600).
		resCallerOverride, err := evaluateStrategyTaxAndBuckets(snap, strategyTaxBucketEvalInput{
			Strategy:           CompositeStrategy{ID: "s-ira-override", Name: "IRA Caller YTD", ActionIDs: []string{"act-trad-1", "act-trad-2"}},
			ActionByID:         map[string]CandidateFinancialAction{"act-trad-1": actTrad1, "act-trad-2": actTrad2Exact},
			TaxpayerBirthDates: map[string]string{"pat": "1974-03-10"},
			YTDBuckets: []StrategyYTDBucketInput{{
				BucketRef:       "ira:2026:pat",
				TaxYear:         2026,
				StatutoryRuleID: StatutoryRuleIRAContributionLimit,
				SubjectEntityID: "pat",
				EmployeeYTD:     USDFromCents(360000),
			}},
		})
		if err != nil {
			t.Fatalf("evaluateStrategyTaxAndBuckets(override): %v", err)
		}
		if len(resCallerOverride.Violations) != 0 || resCallerOverride.BucketLedgers[0].YTDUsed.value.Cents() != 360000 {
			t.Fatalf("expected caller YTD override without double-counting, got violations=%+v ytd=%v", resCallerOverride.Violations, resCallerOverride.BucketLedgers[0].YTDUsed)
		}

		// Neighboring $8,600.01 fails closed with $0.01 excess.
		resOver, err := evaluateStrategyTaxAndBuckets(snap, strategyTaxBucketEvalInput{
			Strategy:           CompositeStrategy{ID: "s-ira-over", Name: "IRA Over 1c", ActionIDs: []string{"act-trad-1", "act-trad-2-over"}},
			ActionByID:         map[string]CandidateFinancialAction{"act-trad-1": actTrad1, "act-trad-2-over": actTrad2Over},
			TaxpayerBirthDates: map[string]string{"pat": "1974-03-10"},
		})
		if err != nil {
			t.Fatalf("evaluateStrategyTaxAndBuckets(over): %v", err)
		}
		if len(resOver.Violations) != 1 || resOver.Violations[0].Code != StrategyViolationContributionLimitExceeded {
			t.Fatalf("expected contribution_limit_exceeded violation, got %+v", resOver.Violations)
		}
		v := resOver.Violations[0]
		if v.ExcessAmount == nil || v.ExcessAmount.Cents() != 1 {
			t.Fatalf("excessAmount = %v, want $0.01", v.ExcessAmount)
		}
		if !resOver.BucketLedgers[0].Exceeded {
			t.Fatalf("expected ledger Exceeded=true")
		}
	})

	t.Run("case_2b_hsa_family_employee_plus_employer_ytd_and_nil_fail_closed", func(t *testing.T) {
		h := openTaxBucketMemoryHousehold(t)
		snap := hydrateTaxBucketSnapshotForTest(t, h, "2026-07-01")

		actExact := makeTestTaxBucketAction("act-hsa-ok", "hsa_contribution", []ActionBucketEffect{{
			BucketRef:       "hsa:2026:pat",
			TaxYear:         2026,
			Amount:          USDFromCents(325000),
			EffectiveDate:   "2026-07-01",
			StatutoryRuleID: StatutoryRuleHSAContributionLimit,
			SubjectEntityID: "pat",
		}}, nil)
		actOver := makeTestTaxBucketAction("act-hsa-over", "hsa_contribution", []ActionBucketEffect{{
			BucketRef:       "hsa:2026:pat",
			TaxYear:         2026,
			Amount:          USDFromCents(325001),
			EffectiveDate:   "2026-07-01",
			StatutoryRuleID: StatutoryRuleHSAContributionLimit,
			SubjectEntityID: "pat",
		}}, nil)

		// Family ($8,750), age 42: employeeYtd $3,000 + employerYtd $2,500 = $5,500 -> headroom $3,250.00.
		resExact, err := evaluateStrategyTaxAndBuckets(snap, strategyTaxBucketEvalInput{
			Strategy:           CompositeStrategy{ID: "s-hsa-ok", Name: "HSA Exact", ActionIDs: []string{"act-hsa-ok"}},
			ActionByID:         map[string]CandidateFinancialAction{"act-hsa-ok": actExact},
			TaxpayerBirthDates: map[string]string{"pat": "1984-06-01"},
			HSACoverageTier:    map[string]string{"pat": StrategyHSACoverageFamily},
			YTDBuckets: []StrategyYTDBucketInput{{
				BucketRef:       "hsa:2026:pat",
				TaxYear:         2026,
				StatutoryRuleID: StatutoryRuleHSAContributionLimit,
				SubjectEntityID: "pat",
				EmployeeYTD:     USDFromCents(300000),
				EmployerYTD:     taxBucketUSDPtr(250000),
			}},
		})
		if err != nil {
			t.Fatalf("evaluateStrategyTaxAndBuckets(hsa exact): %v", err)
		}
		if len(resExact.Violations) != 0 || len(resExact.MissingInputs) != 0 {
			t.Fatalf("expected clean HSA exact, got violations=%+v missing=%v", resExact.Violations, resExact.MissingInputs)
		}
		l := resExact.BucketLedgers[0]
		if l.Limit.value.Cents() != 875000 || l.YTDUsed.value.Cents() != 550000 || l.ProjectedTotal.value.Cents() != 875000 || l.RemainingHeadroom.value.Cents() != 0 {
			t.Fatalf("unexpected HSA ledger: %+v", l)
		}

		// Neighboring $3,250.01 fails by $0.01.
		resOver, err := evaluateStrategyTaxAndBuckets(snap, strategyTaxBucketEvalInput{
			Strategy:           CompositeStrategy{ID: "s-hsa-over", Name: "HSA Over 1c", ActionIDs: []string{"act-hsa-over"}},
			ActionByID:         map[string]CandidateFinancialAction{"act-hsa-over": actOver},
			TaxpayerBirthDates: map[string]string{"pat": "1984-06-01"},
			HSACoverageTier:    map[string]string{"pat": StrategyHSACoverageFamily},
			YTDBuckets: []StrategyYTDBucketInput{{
				BucketRef:       "hsa:2026:pat",
				TaxYear:         2026,
				StatutoryRuleID: StatutoryRuleHSAContributionLimit,
				SubjectEntityID: "pat",
				EmployeeYTD:     USDFromCents(300000),
				EmployerYTD:     taxBucketUSDPtr(250000),
			}},
		})
		if err != nil {
			t.Fatalf("evaluateStrategyTaxAndBuckets(hsa over): %v", err)
		}
		if len(resOver.Violations) != 1 || resOver.Violations[0].Code != StrategyViolationContributionLimitExceeded || resOver.Violations[0].ExcessAmount.Cents() != 1 {
			t.Fatalf("expected $0.01 HSA violation, got %+v", resOver.Violations)
		}

		// Explicit known $0.00 employerYtd stays complete (zero observable).
		resZeroEmp, err := evaluateStrategyTaxAndBuckets(snap, strategyTaxBucketEvalInput{
			Strategy:           CompositeStrategy{ID: "s-hsa-zero-emp", Name: "HSA Known Zero Emp", ActionIDs: []string{"act-hsa-ok"}},
			ActionByID:         map[string]CandidateFinancialAction{"act-hsa-ok": actExact},
			TaxpayerBirthDates: map[string]string{"pat": "1971-05-01"}, // age 55 -> self_only $4,400 + $1,000 = $5,400
			HSACoverageTier:    map[string]string{"pat": StrategyHSACoverageSelfOnly},
			YTDBuckets: []StrategyYTDBucketInput{{
				BucketRef:       "hsa:2026:pat",
				TaxYear:         2026,
				StatutoryRuleID: StatutoryRuleHSAContributionLimit,
				SubjectEntityID: "pat",
				EmployeeYTD:     USDFromCents(215000),
				EmployerYTD:     taxBucketUSDPtr(0),
			}},
		})
		if err != nil {
			t.Fatalf("evaluateStrategyTaxAndBuckets(hsa zero emp): %v", err)
		}
		if len(resZeroEmp.MissingInputs) != 0 || len(resZeroEmp.Violations) != 0 || resZeroEmp.BucketLedgers[0].Limit.value.Cents() != 540000 {
			t.Fatalf("expected complete age-55 self_only HSA ($5,400) with known $0 employerYtd, got missing=%v violations=%+v ledger=%+v", resZeroEmp.MissingInputs, resZeroEmp.Violations, resZeroEmp.BucketLedgers[0])
		}

		// Omitting employerYtd (nil) fails closed with missingInputs ["hsa_employer_ytd:pat"] and unknown YTDUsed.
		resNilEmp, err := evaluateStrategyTaxAndBuckets(snap, strategyTaxBucketEvalInput{
			Strategy:           CompositeStrategy{ID: "s-hsa-nil-emp", Name: "HSA Nil Emp", ActionIDs: []string{"act-hsa-ok"}},
			ActionByID:         map[string]CandidateFinancialAction{"act-hsa-ok": actExact},
			TaxpayerBirthDates: map[string]string{"pat": "1984-06-01"},
			HSACoverageTier:    map[string]string{"pat": StrategyHSACoverageFamily},
			YTDBuckets: []StrategyYTDBucketInput{{
				BucketRef:       "hsa:2026:pat",
				TaxYear:         2026,
				StatutoryRuleID: StatutoryRuleHSAContributionLimit,
				SubjectEntityID: "pat",
				EmployeeYTD:     USDFromCents(300000),
				EmployerYTD:     nil,
			}},
		})
		if err != nil {
			t.Fatalf("evaluateStrategyTaxAndBuckets(hsa nil emp): %v", err)
		}
		if !slices.Equal(resNilEmp.MissingInputs, []string{"hsa_employer_ytd:pat"}) {
			t.Fatalf("missingInputs = %v, want [hsa_employer_ytd:pat]", resNilEmp.MissingInputs)
		}
		if _, known := resNilEmp.BucketLedgers[0].YTDUsed.Value(); known {
			t.Fatalf("expected unknown YTDUsed when employerYtd is nil, got %+v", resNilEmp.BucketLedgers[0].YTDUsed)
		}
		if resNilEmp.BucketLedgers[0].Completeness != StrategySubCompletenessIncomplete {
			t.Fatalf("completeness = %q, want incomplete", resNilEmp.BucketLedgers[0].Completeness)
		}
	})

	t.Run("case_2c_401k_super_catchup_never_stacks_and_415c_72000", func(t *testing.T) {
		h := openTaxBucketMemoryHousehold(t)
		snap := hydrateTaxBucketSnapshotForTest(t, h, "2026-07-01")

		// Age 61 (born 1965): $24,500 + $11,250 = $35,750.00 (never stacks with $8,000 to $43,750).
		actSuperOK := makeTestTaxBucketAction("act-401k-ok", "retirement_401k_contribution", []ActionBucketEffect{{
			BucketRef:       "401k:2026:sam",
			TaxYear:         2026,
			Amount:          USDFromCents(1575000),
			EffectiveDate:   "2026-07-01",
			StatutoryRuleID: StatutoryRuleElectiveDeferral401k,
			SubjectEntityID: "sam",
		}}, nil)
		actSuperOver := makeTestTaxBucketAction("act-401k-over", "retirement_401k_contribution", []ActionBucketEffect{{
			BucketRef:       "401k:2026:sam",
			TaxYear:         2026,
			Amount:          USDFromCents(1575001),
			EffectiveDate:   "2026-07-01",
			StatutoryRuleID: StatutoryRuleElectiveDeferral401k,
			SubjectEntityID: "sam",
		}}, nil)

		resSuperOK, err := evaluateStrategyTaxAndBuckets(snap, strategyTaxBucketEvalInput{
			Strategy:           CompositeStrategy{ID: "s-401k-61-ok", Name: "401k Age 61 Exact", ActionIDs: []string{"act-401k-ok"}},
			ActionByID:         map[string]CandidateFinancialAction{"act-401k-ok": actSuperOK},
			TaxpayerBirthDates: map[string]string{"sam": "1965-04-10"},
			YTDBuckets: []StrategyYTDBucketInput{{
				BucketRef:        "401k:2026:sam",
				TaxYear:          2026,
				StatutoryRuleID:  StatutoryRuleElectiveDeferral401k,
				SubjectEntityID:  "sam",
				EmployeeYTD:      USDFromCents(1200000),
				PriorEmployerYTD: USDFromCents(800000),
			}},
		})
		if err != nil {
			t.Fatalf("evaluateStrategyTaxAndBuckets(super ok): %v", err)
		}
		if len(resSuperOK.Violations) != 0 || resSuperOK.BucketLedgers[0].Limit.value.Cents() != 3575000 || resSuperOK.BucketLedgers[0].RemainingHeadroom.value.Cents() != 0 {
			t.Fatalf("expected $35,750 exact super catch-up, got violations=%+v ledger=%+v", resSuperOK.Violations, resSuperOK.BucketLedgers[0])
		}

		resSuperOver, err := evaluateStrategyTaxAndBuckets(snap, strategyTaxBucketEvalInput{
			Strategy:           CompositeStrategy{ID: "s-401k-61-over", Name: "401k Age 61 Over 1c", ActionIDs: []string{"act-401k-over"}},
			ActionByID:         map[string]CandidateFinancialAction{"act-401k-over": actSuperOver},
			TaxpayerBirthDates: map[string]string{"sam": "1965-04-10"},
			YTDBuckets: []StrategyYTDBucketInput{{
				BucketRef:        "401k:2026:sam",
				TaxYear:          2026,
				StatutoryRuleID:  StatutoryRuleElectiveDeferral401k,
				SubjectEntityID:  "sam",
				EmployeeYTD:      USDFromCents(1200000),
				PriorEmployerYTD: USDFromCents(800000),
			}},
		})
		if err != nil {
			t.Fatalf("evaluateStrategyTaxAndBuckets(super over): %v", err)
		}
		if len(resSuperOver.Violations) != 1 || resSuperOver.Violations[0].Code != StrategyViolationContributionLimitExceeded || resSuperOver.Violations[0].ExcessAmount.Cents() != 1 {
			t.Fatalf("expected $0.01 super catch-up excess, got %+v", resSuperOver.Violations)
		}

		// SECURE 2.0 §603: pretax_401k_catchup_contribution with age >= 50 and priorYearEmployerFICAWages > $150,000 blocks pre-tax catch-up above $24,500.
		actPretaxCatchup := makeTestTaxBucketAction("act-401k-pretax-cu", "retirement_401k_contribution", []ActionBucketEffect{{
			BucketRef:       "401k:2026:sam",
			TaxYear:         2026,
			Amount:          USDFromCents(300000),
			EffectiveDate:   "2026-07-01",
			StatutoryRuleID: StatutoryRuleElectiveDeferral401k,
			SubjectEntityID: "sam",
		}}, &ActionTaxEffects{
			TaxYear:          2026,
			EligibilityFlags: []string{TaxEligibilityFlagPretax401kCatchup},
		})
		resHighFICA, err := evaluateStrategyTaxAndBuckets(snap, strategyTaxBucketEvalInput{
			Strategy:                   CompositeStrategy{ID: "s-401k-603", Name: "401k High FICA", ActionIDs: []string{"act-401k-pretax-cu"}},
			ActionByID:                 map[string]CandidateFinancialAction{"act-401k-pretax-cu": actPretaxCatchup},
			TaxpayerBirthDates:         map[string]string{"sam": "1970-02-01"},
			PriorYearEmployerFICAWages: map[string]USD{"sam": USDFromCents(16000000)},
			YTDBuckets: []StrategyYTDBucketInput{{
				BucketRef:       "401k:2026:sam",
				TaxYear:         2026,
				StatutoryRuleID: StatutoryRuleElectiveDeferral401k,
				SubjectEntityID: "sam",
				EmployeeYTD:     USDFromCents(2450000),
			}},
		})
		if err != nil {
			t.Fatalf("evaluateStrategyTaxAndBuckets(high FICA): %v", err)
		}
		if len(resHighFICA.Violations) != 1 || resHighFICA.Violations[0].Code != StrategyViolationContributionLimitExceeded || resHighFICA.Violations[0].ExcessAmount.Cents() != 300000 {
			t.Fatalf("expected SECURE 2.0 §603 pre-tax catch-up block ($3,000 excess), got %+v", resHighFICA.Violations)
		}

		// §415(c) defined_contribution_annual_additions ($72,000): YTD $20k elective + $35k after-tax + $12k employer = $67k;
		// adding $4,500 elective + $500 after-tax = $72,000 passes; $500.01 fails by $0.01.
		actElective := makeTestTaxBucketAction("act-415c-elective", "retirement_401k_contribution", []ActionBucketEffect{{
			BucketRef:       "415c:2026:alex",
			TaxYear:         2026,
			Amount:          USDFromCents(450000),
			EffectiveDate:   "2026-07-01",
			StatutoryRuleID: StatutoryRuleDefinedContributionAnnualAdditions,
			SubjectEntityID: "alex",
		}}, nil)
		actAfterTaxOK := makeTestTaxBucketAction("act-415c-aftertax-ok", "retirement_401k_contribution", []ActionBucketEffect{{
			BucketRef:       "415c:2026:alex",
			TaxYear:         2026,
			Amount:          USDFromCents(50000),
			EffectiveDate:   "2026-07-01",
			StatutoryRuleID: StatutoryRuleDefinedContributionAnnualAdditions,
			SubjectEntityID: "alex",
		}}, nil)
		actAfterTaxOver := makeTestTaxBucketAction("act-415c-aftertax-over", "retirement_401k_contribution", []ActionBucketEffect{{
			BucketRef:       "415c:2026:alex",
			TaxYear:         2026,
			Amount:          USDFromCents(50001),
			EffectiveDate:   "2026-07-01",
			StatutoryRuleID: StatutoryRuleDefinedContributionAnnualAdditions,
			SubjectEntityID: "alex",
		}}, nil)

		ytd415c := []StrategyYTDBucketInput{{
			BucketRef:       "415c:2026:alex",
			TaxYear:         2026,
			StatutoryRuleID: StatutoryRuleDefinedContributionAnnualAdditions,
			SubjectEntityID: "alex",
			EmployeeYTD:     USDFromCents(5500000),
			EmployerYTD:     taxBucketUSDPtr(1200000),
		}}
		res415OK, err := evaluateStrategyTaxAndBuckets(snap, strategyTaxBucketEvalInput{
			Strategy:   CompositeStrategy{ID: "s-415c-ok", Name: "415c Exact", ActionIDs: []string{"act-415c-elective", "act-415c-aftertax-ok"}},
			ActionByID: map[string]CandidateFinancialAction{"act-415c-elective": actElective, "act-415c-aftertax-ok": actAfterTaxOK},
			YTDBuckets: ytd415c,
		})
		if err != nil {
			t.Fatalf("evaluateStrategyTaxAndBuckets(415c ok): %v", err)
		}
		if len(res415OK.Violations) != 0 || res415OK.BucketLedgers[0].Limit.value.Cents() != 7200000 || res415OK.BucketLedgers[0].ProjectedTotal.value.Cents() != 7200000 {
			t.Fatalf("expected exact $72,000 §415(c) cap, got violations=%+v ledger=%+v", res415OK.Violations, res415OK.BucketLedgers[0])
		}

		res415Over, err := evaluateStrategyTaxAndBuckets(snap, strategyTaxBucketEvalInput{
			Strategy:   CompositeStrategy{ID: "s-415c-over", Name: "415c Over 1c", ActionIDs: []string{"act-415c-elective", "act-415c-aftertax-over"}},
			ActionByID: map[string]CandidateFinancialAction{"act-415c-elective": actElective, "act-415c-aftertax-over": actAfterTaxOver},
			YTDBuckets: ytd415c,
		})
		if err != nil {
			t.Fatalf("evaluateStrategyTaxAndBuckets(415c over): %v", err)
		}
		if len(res415Over.Violations) != 1 || res415Over.Violations[0].Code != StrategyViolationContributionLimitExceeded || res415Over.Violations[0].ExcessAmount.Cents() != 1 {
			t.Fatalf("expected $0.01 §415(c) violation, got %+v", res415Over.Violations)
		}
	})

	t.Run("gift_exclusion_19000_and_qcd_111000_age_70_5_boundary", func(t *testing.T) {
		h := openTaxBucketMemoryHousehold(t)
		snap := hydrateTaxBucketSnapshotForTest(t, h, "2026-07-01")

		// Gift exclusion: $19,000 per donor-beneficiary pair.
		actGift1 := makeTestTaxBucketAction("act-gift-c1", "charitable_gift", []ActionBucketEffect{{
			BucketRef:           "gift:2026:pat:child-1",
			TaxYear:             2026,
			Amount:              USDFromCents(1900000),
			EffectiveDate:       "2026-07-01",
			StatutoryRuleID:     StatutoryRuleAnnualGiftExclusion,
			SubjectEntityID:     "pat",
			BeneficiaryEntityID: "child-1",
		}}, nil)
		actGift2Over := makeTestTaxBucketAction("act-gift-c2", "charitable_gift", []ActionBucketEffect{{
			BucketRef:           "gift:2026:pat:child-2",
			TaxYear:             2026,
			Amount:              USDFromCents(1900001),
			EffectiveDate:       "2026-07-01",
			StatutoryRuleID:     StatutoryRuleAnnualGiftExclusion,
			SubjectEntityID:     "pat",
			BeneficiaryEntityID: "child-2",
		}}, nil)
		resGift, err := evaluateStrategyTaxAndBuckets(snap, strategyTaxBucketEvalInput{
			Strategy:   CompositeStrategy{ID: "s-gift", Name: "Gifts", ActionIDs: []string{"act-gift-c1", "act-gift-c2"}},
			ActionByID: map[string]CandidateFinancialAction{"act-gift-c1": actGift1, "act-gift-c2": actGift2Over},
		})
		if err != nil {
			t.Fatalf("evaluateStrategyTaxAndBuckets(gift): %v", err)
		}
		if len(resGift.Violations) != 1 || resGift.Violations[0].BucketRef != "gift:2026:pat:child-2" || resGift.Violations[0].ExcessAmount.Cents() != 1 {
			t.Fatalf("expected only child-2 gift violation ($0.01), got %+v", resGift.Violations)
		}

		// QCD $111,000: born 1955-12-31 -> attains age 70.5 on 2026-06-30.
		actQCDOK := makeTestTaxBucketAction("act-qcd-ok", "qcd_distribution", []ActionBucketEffect{{
			BucketRef:       "qcd:2026:senior",
			TaxYear:         2026,
			Amount:          USDFromCents(11100000),
			EffectiveDate:   "2026-06-30",
			StatutoryRuleID: StatutoryRuleQCDAnnualLimit,
			SubjectEntityID: "senior",
		}}, nil)
		actQCDEarly := makeTestTaxBucketAction("act-qcd-early", "qcd_distribution", []ActionBucketEffect{{
			BucketRef:       "qcd:2026:senior",
			TaxYear:         2026,
			Amount:          USDFromCents(100000),
			EffectiveDate:   "2026-06-29",
			StatutoryRuleID: StatutoryRuleQCDAnnualLimit,
			SubjectEntityID: "senior",
		}}, nil)
		resQCDOK, err := evaluateStrategyTaxAndBuckets(snap, strategyTaxBucketEvalInput{
			Strategy:           CompositeStrategy{ID: "s-qcd-ok", Name: "QCD On 70.5", ActionIDs: []string{"act-qcd-ok"}},
			ActionByID:         map[string]CandidateFinancialAction{"act-qcd-ok": actQCDOK},
			TaxpayerBirthDates: map[string]string{"senior": "1955-12-31"},
		})
		if err != nil {
			t.Fatalf("evaluateStrategyTaxAndBuckets(qcd ok): %v", err)
		}
		if len(resQCDOK.Violations) != 0 || resQCDOK.BucketLedgers[0].Limit.value.Cents() != 11100000 {
			t.Fatalf("expected $111,000 QCD cap on 2026-06-30, got violations=%+v ledger=%+v", resQCDOK.Violations, resQCDOK.BucketLedgers[0])
		}
		resQCDEarly, err := evaluateStrategyTaxAndBuckets(snap, strategyTaxBucketEvalInput{
			Strategy:           CompositeStrategy{ID: "s-qcd-early", Name: "QCD Before 70.5", ActionIDs: []string{"act-qcd-early"}},
			ActionByID:         map[string]CandidateFinancialAction{"act-qcd-early": actQCDEarly},
			TaxpayerBirthDates: map[string]string{"senior": "1955-12-31"},
		})
		if err != nil {
			t.Fatalf("evaluateStrategyTaxAndBuckets(qcd early): %v", err)
		}
		if len(resQCDEarly.Violations) != 1 || resQCDEarly.Violations[0].Code != StrategyViolationContributionLimitExceeded || resQCDEarly.BucketLedgers[0].Limit.value.Cents() != 0 {
			t.Fatalf("expected $0 cap violation before age 70.5, got violations=%+v ledger=%+v", resQCDEarly.Violations, resQCDEarly.BucketLedgers[0])
		}
	})

	t.Run("case_6a_time_bounded_bucket_limits_and_kind_invariance", func(t *testing.T) {
		h := openTaxBucketMemoryHousehold(t)
		snap := hydrateTaxBucketSnapshotForTest(t, h, "2026-08-15")

		q3Limits := []StrategyBucketLimit{{
			BucketRef: "q3-cap",
			TaxYear:   2026,
			MaxTotal:  USDFromCents(299999),
			StartDate: "2026-07-01",
			EndDate:   "2026-09-30",
		}}

		// Identical $3,000.00 on 2026-08-15 under two completely different descriptive kinds.
		actKindA := makeTestTaxBucketAction("act-q3", "hsa_contribution", []ActionBucketEffect{{
			BucketRef:     "q3-cap",
			TaxYear:       2026,
			Amount:        USDFromCents(300000),
			EffectiveDate: "2026-08-15",
		}}, nil)
		actKindB := makeTestTaxBucketAction("act-q3", "advisor_custom_allocation", []ActionBucketEffect{{
			BucketRef:     "q3-cap",
			TaxYear:       2026,
			Amount:        USDFromCents(300000),
			EffectiveDate: "2026-08-15",
		}}, nil)

		resA, err := evaluateStrategyTaxAndBuckets(snap, strategyTaxBucketEvalInput{
			Strategy:     CompositeStrategy{ID: "s-q3", Name: "Q3 Cap", ActionIDs: []string{"act-q3"}},
			ActionByID:   map[string]CandidateFinancialAction{"act-q3": actKindA},
			BucketLimits: q3Limits,
		})
		if err != nil {
			t.Fatalf("evaluateStrategyTaxAndBuckets(kind A): %v", err)
		}
		resB, err := evaluateStrategyTaxAndBuckets(snap, strategyTaxBucketEvalInput{
			Strategy:     CompositeStrategy{ID: "s-q3", Name: "Q3 Cap", ActionIDs: []string{"act-q3"}},
			ActionByID:   map[string]CandidateFinancialAction{"act-q3": actKindB},
			BucketLimits: q3Limits,
		})
		if err != nil {
			t.Fatalf("evaluateStrategyTaxAndBuckets(kind B): %v", err)
		}
		if len(resA.Violations) != 1 || resA.Violations[0].Code != StrategyViolationBucketLimitExceeded || resA.Violations[0].ExcessAmount.Cents() != 1 {
			t.Fatalf("expected bucket_limit_exceeded ($0.01) on 2026-08-15, got %+v", resA.Violations)
		}
		rawA, _ := json.Marshal(resA)
		rawB, _ := json.Marshal(resB)
		if string(rawA) != string(rawB) {
			t.Fatalf("INV-0009-01 violated: changing action.Kind altered output\nA: %s\nB: %s", rawA, rawB)
		}

		// Moving effectiveDate to 2026-10-01 (outside [2026-07-01, 2026-09-30]) flips to feasible.
		actOct := makeTestTaxBucketAction("act-q3", "advisor_custom_allocation", []ActionBucketEffect{{
			BucketRef:     "q3-cap",
			TaxYear:       2026,
			Amount:        USDFromCents(300000),
			EffectiveDate: "2026-10-01",
		}}, nil)
		resOct, err := evaluateStrategyTaxAndBuckets(snap, strategyTaxBucketEvalInput{
			Strategy:     CompositeStrategy{ID: "s-q3-oct", Name: "Q3 Cap Oct", ActionIDs: []string{"act-q3"}},
			ActionByID:   map[string]CandidateFinancialAction{"act-q3": actOct},
			BucketLimits: q3Limits,
		})
		if err != nil {
			t.Fatalf("evaluateStrategyTaxAndBuckets(2026-10-01): %v", err)
		}
		if len(resOct.Violations) != 0 {
			t.Fatalf("expected feasible on 2026-10-01 outside Q3 window, got %+v", resOct.Violations)
		}
	})

	t.Run("observed_payroll_and_investment_flow_deduplication", func(t *testing.T) {
		h := openTaxBucketMemoryHousehold(t)

		if _, err := h.SaveHouseholdEntity(ctx, SaveHouseholdEntityRequest{
			EffectiveAt: "2026-01-01",
			Payload:     HouseholdEntity{ID: "pat", Kind: HouseholdEntityPerson, DisplayName: "Pat Example"},
		}); err != nil {
			t.Fatalf("SaveHouseholdEntity: %v", err)
		}
		if _, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{
			Account: InvestmentAccount{
				ID:          "401k-pat",
				Name:        "Pat 401k",
				Owners:      []string{"Pat Example"},
				Institution: "Example Plan",
				Kind:        "401k",
				AsOf:        "2026-06-30",
				Balance:     KnownBalance(USDFromCents(5000000)),
			},
		}); err != nil {
			t.Fatalf("SaveInvestmentAccount: %v", err)
		}
		// Paired payroll deposit ($1,000 on 2026-06-08) + separate unmatched flow ($500 on 2026-06-20).
		if _, err := h.SaveInvestmentFlow(ctx, InvestmentFlow{
			ID: "flow-401k-pay1", Date: "2026-06-08", ToAccount: "401k-pat", Amount: USDFromCents(100000),
		}); err != nil {
			t.Fatalf("SaveInvestmentFlow(pay1): %v", err)
		}
		if _, err := h.SaveInvestmentFlow(ctx, InvestmentFlow{
			ID: "flow-401k-extra", Date: "2026-06-20", ToAccount: "401k-pat", Amount: USDFromCents(50000),
		}); err != nil {
			t.Fatalf("SaveInvestmentFlow(extra): %v", err)
		}
		// Seed A1 payroll source + posted payroll record matching the $1,000 flow (2026-06-05 -> within 7d).
		if _, err := h.SaveDataSource(ctx, SaveDataSourceRequest{
			EffectiveAt: "2026-01-01",
			Payload: DataSource{
				ID:               "src-payroll",
				Name:             "Employer Payroll",
				Kind:             DataSourceKindManual,
				ProviderLabel:    "payroll-adapter",
				SupportedDomains: []DataSourceDomain{DataSourceDomainPayroll},
				ValuationPolicy:  ValuationPolicyObserved,
				Bindings: []AccountSourceBinding{{
					TargetRef:         "entity:pat",
					ExternalAccountID: "emp-pat",
					SupportedDomains:  []DataSourceDomain{DataSourceDomainPayroll},
					DomainAuthority:   map[DataSourceDomain]int{DataSourceDomainPayroll: 90},
				}},
			},
		}); err != nil {
			t.Fatalf("SaveDataSource: %v", err)
		}
		if _, err := h.IngestNormalizedBatch(ctx, IngestNormalizedBatchRequest{
			SourceID: "src-payroll",
			PayrollObservations: []NormalizedPayrollObservation{{
				ExternalRecordID: "pay-2026-06-05",
				TargetRef:        "entity:pat",
				EffectiveDate:    "2026-06-05",
				Employer:         "Example Corp",
				GrossPay:         USDFromCents(500000),
				NetPay:           USDFromCents(400000),
				PreTaxRetirement: taxBucketUSDPtr(100000),
				ObservedAt:       "2026-06-05T12:00:00Z",
			}},
		}); err != nil {
			t.Fatalf("IngestNormalizedBatch: %v", err)
		}

		snap := hydrateTaxBucketSnapshotForTest(t, h, "2026-06-30")
		k := strategyStatutoryBucketKey{ruleID: StatutoryRuleElectiveDeferral401k, taxYear: 2026, subjectID: "pat"}
		if got := snap.observedEmployeeYTDCents[k]; got != 150000 {
			t.Fatalf("deduplicated observed 401k YTD = %d cents, want 150000 ($1,500.00)", got)
		}
	})
}

func TestStrategyTaxInteraction(t *testing.T) {
	ctx := context.Background()

	t.Run("case_3_mfj_non_additive_stacking_and_cash_tax_feedback_into_resource_ledger", func(t *testing.T) {
		h := openTaxBucketMemoryHousehold(t)

		// Persist active 2026 TaxYearPosition so filingStatus hydrates from store when omitted.
		if _, err := h.SaveTaxYearPosition(ctx, SaveTaxYearPositionRequest{
			EffectiveAt: "2026-09-15",
			Payload: TaxYearPosition{
				TaxYear:      2026,
				FilingStatus: "married_joint",
			},
		}); err != nil {
			t.Fatalf("SaveTaxYearPosition: %v", err)
		}

		snap := hydrateTaxBucketSnapshotForTest(t, h, "2026-09-15")
		if len(snap.boundRevisions) != 1 || snap.boundRevisions[0].Domain != "tax_year_position" {
			t.Fatalf("expected tax_year_position in boundRevisions, got %+v", snap.boundRevisions)
		}

		actRoth := makeTestTaxBucketAction("act-roth", "roth_conversion", nil, &ActionTaxEffects{
			TaxYear:                2026,
			OrdinaryIncomeDelta:    KnownBalance(USDFromCents(1000000)),
			TaxPaidFromResourceRef: StrategyResourceHouseholdCash,
		})
		actNSO := makeTestTaxBucketAction("act-nso", "custom_action", nil, &ActionTaxEffects{
			TaxYear:                2026,
			OrdinaryIncomeDelta:    KnownBalance(USDFromCents(1500000)),
			TaxPaidFromResourceRef: StrategyResourceHouseholdCash,
		})

		out, err := evaluateStrategyTaxAndBuckets(snap, strategyTaxBucketEvalInput{
			Strategy:                      CompositeStrategy{ID: "s-case3", Name: "Roth + NSO", ActionIDs: []string{"act-roth", "act-nso"}},
			ActionByID:                    map[string]CandidateFinancialAction{"act-roth": actRoth, "act-nso": actNSO},
			BaselineTaxableOrdinaryIncome: taxBucketUSDPtr(20140000), // $201,400.00
		})
		if err != nil {
			t.Fatalf("evaluateStrategyTaxAndBuckets(case 3): %v", err)
		}

		ts := out.TaxSummary
		if ts.FilingStatus != "married_joint" || ts.FilingStatusSource != strategyFilingStatusSourceTaxYearPosition {
			t.Fatalf("filingStatus = %q (%q), want married_joint (tax_year_position)", ts.FilingStatus, ts.FilingStatusSource)
		}
		if ts.Completeness != StrategySubCompletenessComplete {
			t.Fatalf("completeness = %q, want complete", ts.Completeness)
		}
		if ts.BaselineFederalOrdinaryTax.value.Cents() != 3373200 {
			t.Fatalf("baselineTax = %s, want $33,732.00", ts.BaselineFederalOrdinaryTax.value)
		}
		if ts.PostStrategyFederalOrdinaryTax.value.Cents() != 3953200 {
			t.Fatalf("postTax = %s, want $39,532.00", ts.PostStrategyFederalOrdinaryTax.value)
		}
		if ts.StandaloneTaxSum.value.Cents() != 560000 {
			t.Fatalf("standaloneTaxSum = %s, want $5,600.00", ts.StandaloneTaxSum.value)
		}
		if ts.JointIncrementalTax.value.Cents() != 580000 {
			t.Fatalf("jointIncrementalTax = %s, want $5,800.00", ts.JointIncrementalTax.value)
		}
		if ts.TaxInteractionDelta.value.Cents() != 20000 {
			t.Fatalf("taxInteractionDelta = %s, want +$200.00", ts.TaxInteractionDelta.value)
		}
		if got := ts.CashTaxDebitsByResource[StrategyResourceHouseholdCash]; got.Cents() != 580000 {
			t.Fatalf("cashTaxDebitsByResource[household-cash] = %s, want $5,800.00", got)
		}
		if len(out.CashTaxDebits) != 1 || out.CashTaxDebits[0].Amount.Cents() != 580000 || out.CashTaxDebits[0].Source != strategySourceCashTaxFeedback {
			t.Fatalf("unexpected CashTaxDebits: %+v", out.CashTaxDebits)
		}
		if !slices.Equal(ts.ExcludedTaxRegimes, DefaultExcludedTaxRegimes()) {
			t.Fatalf("excludedTaxRegimes = %v, want %v", ts.ExcludedTaxRegimes, DefaultExcludedTaxRegimes())
		}

		// Verify feeding CashTaxDebits into resource ledger with $5,700.00 deployable cash catches $100.00 deficit.
		resSnap := &strategyResourceSnapshot{
			asOf:               "2026-09-15",
			observedLiquidCash: KnownBalance(USDFromCents(570000)),
			troughCash:         KnownBalance(USDFromCents(570000)),
			deployableCash:     KnownBalance(USDFromCents(570000)),
		}
		resOut, err := evaluateStrategyResourceConstraints(resSnap, strategyResourceEvalInput{
			Strategy:            CompositeStrategy{ID: "s-case3", Name: "Roth + NSO", ActionIDs: []string{"act-roth", "act-nso"}},
			ActionByID:          map[string]CandidateFinancialAction{"act-roth": actRoth, "act-nso": actNSO},
			ExtraResourceDebits: out.CashTaxDebits,
		})
		if err != nil {
			t.Fatalf("evaluateStrategyResourceConstraints(case 3 feedback): %v", err)
		}
		if len(resOut.Violations) != 1 || resOut.Violations[0].Code != StrategyViolationResourceOverallocated || resOut.Violations[0].ExcessAmount.Cents() != 10000 {
			t.Fatalf("expected resource_overallocated deficit $100.00 from cash-tax feedback, got %+v", resOut.Violations)
		}
	})

	t.Run("case_3b_downward_bracket_crossing", func(t *testing.T) {
		h := openTaxBucketMemoryHousehold(t)
		snap := hydrateTaxBucketSnapshotForTest(t, h, "2026-09-15")

		actHSA := makeTestTaxBucketAction("act-hsa-ded", "hsa_contribution", nil, &ActionTaxEffects{
			TaxYear:             2026,
			OrdinaryIncomeDelta: KnownBalance(USDFromCents(-440000)),
		})
		out, err := evaluateStrategyTaxAndBuckets(snap, strategyTaxBucketEvalInput{
			Strategy:                      CompositeStrategy{ID: "s-3b", Name: "Downward Crossing", ActionIDs: []string{"act-hsa-ded"}},
			ActionByID:                    map[string]CandidateFinancialAction{"act-hsa-ded": actHSA},
			FilingStatus:                  "married_joint",
			BaselineTaxableOrdinaryIncome: taxBucketUSDPtr(21500000), // $215,000.00
		})
		if err != nil {
			t.Fatalf("evaluateStrategyTaxAndBuckets(3b): %v", err)
		}
		ts := out.TaxSummary
		if ts.BaselineFederalOrdinaryTax.value.Cents() != 3679600 ||
			ts.PostStrategyFederalOrdinaryTax.value.Cents() != 3575600 ||
			ts.JointIncrementalTax.value.Cents() != -104000 ||
			ts.StandaloneTaxSum.value.Cents() != -104000 ||
			ts.TaxInteractionDelta.value.Cents() != 0 {
			t.Fatalf("unexpected Case 3b tax summary: %+v", ts)
		}
		if len(out.CashTaxDebits) != 0 {
			t.Fatalf("expected 0 cash-tax debits for tax reduction, got %+v", out.CashTaxDebits)
		}
	})

	t.Run("case_3c_zero_floor_and_caveat_plus_half_away_rounding", func(t *testing.T) {
		h := openTaxBucketMemoryHousehold(t)
		snap := hydrateTaxBucketSnapshotForTest(t, h, "2026-09-15")

		actHSA := makeTestTaxBucketAction("act-hsa-ded", "hsa_contribution", nil, &ActionTaxEffects{
			TaxYear:             2026,
			OrdinaryIncomeDelta: KnownBalance(USDFromCents(-440000)),
		})
		out, err := evaluateStrategyTaxAndBuckets(snap, strategyTaxBucketEvalInput{
			Strategy:                      CompositeStrategy{ID: "s-3c", Name: "Zero Floor", ActionIDs: []string{"act-hsa-ded"}},
			ActionByID:                    map[string]CandidateFinancialAction{"act-hsa-ded": actHSA},
			FilingStatus:                  "married_joint",
			BaselineTaxableOrdinaryIncome: taxBucketUSDPtr(200000), // $2,000.00
		})
		if err != nil {
			t.Fatalf("evaluateStrategyTaxAndBuckets(3c): %v", err)
		}
		ts := out.TaxSummary
		if ts.PostStrategyTaxableOrdinaryIncome.value.Cents() != 0 ||
			ts.BaselineFederalOrdinaryTax.value.Cents() != 20000 ||
			ts.PostStrategyFederalOrdinaryTax.value.Cents() != 0 ||
			ts.JointIncrementalTax.value.Cents() != -20000 {
			t.Fatalf("unexpected Case 3c tax summary: %+v", ts)
		}
		if !slices.Contains(ts.Caveats, strategyCaveatOrdinaryIncomeFlooredAtZero) {
			t.Fatalf("expected %q caveat, got %v", strategyCaveatOrdinaryIncomeFlooredAtZero, ts.Caveats)
		}

		// Verify exact delegation to specialist.TaxRulesYear.OrdinaryTaxCents half-away-from-zero ($0.05 * 10% = $0.005 -> $0.01).
		rules, err := specialist.ResolveTaxRulesYear(2026, "married_joint", 0)
		if err != nil {
			t.Fatalf("ResolveTaxRulesYear: %v", err)
		}
		wantFiveCentTax, err := rules.OrdinaryTaxCents(5)
		if err != nil {
			t.Fatalf("OrdinaryTaxCents(5): %v", err)
		}
		actTiny := makeTestTaxBucketAction("act-tiny", "custom_action", nil, &ActionTaxEffects{
			TaxYear:             2026,
			OrdinaryIncomeDelta: KnownBalance(USDFromCents(5)),
		})
		outTiny, err := evaluateStrategyTaxAndBuckets(snap, strategyTaxBucketEvalInput{
			Strategy:                      CompositeStrategy{ID: "s-round", Name: "Half-Away Round", ActionIDs: []string{"act-tiny"}},
			ActionByID:                    map[string]CandidateFinancialAction{"act-tiny": actTiny},
			FilingStatus:                  "married_joint",
			BaselineTaxableOrdinaryIncome: taxBucketUSDPtr(0),
		})
		if err != nil {
			t.Fatalf("evaluateStrategyTaxAndBuckets(half-away): %v", err)
		}
		if outTiny.TaxSummary.JointIncrementalTax.value.Cents() != wantFiveCentTax || wantFiveCentTax != 1 {
			t.Fatalf("jointIncrementalTax = %d, want %d (1 cent half-away-from-zero)", outTiny.TaxSummary.JointIncrementalTax.value.Cents(), wantFiveCentTax)
		}
	})
}

func TestStrategyFailClosedGaps(t *testing.T) {
	h := openTaxBucketMemoryHousehold(t)
	snap := hydrateTaxBucketSnapshotForTest(t, h, "2026-07-01")

	t.Run("case_6b_ira_subtype_fail_closed_and_cap_enforcement", func(t *testing.T) {
		// Roth IRA <= $7,500: feasible (no cap breach), completeness incomplete, roth_ira_magi_phaseout_unsupported.
		actRothOK := makeTestTaxBucketAction("act-roth-ira", "ira_contribution", []ActionBucketEffect{{
			BucketRef:       "ira:2026:alex",
			TaxYear:         2026,
			Amount:          USDFromCents(500000),
			EffectiveDate:   "2026-07-01",
			StatutoryRuleID: StatutoryRuleIRAContributionLimit,
			SubjectEntityID: "alex",
		}}, &ActionTaxEffects{
			TaxYear:          2026,
			EligibilityFlags: []string{TaxEligibilityFlagRothIRAContribution},
		})
		resRothOK, err := evaluateStrategyTaxAndBuckets(snap, strategyTaxBucketEvalInput{
			Strategy:           CompositeStrategy{ID: "s-roth-ok", Name: "Roth IRA", ActionIDs: []string{"act-roth-ira"}},
			ActionByID:         map[string]CandidateFinancialAction{"act-roth-ira": actRothOK},
			TaxpayerBirthDates: map[string]string{"alex": "1990-01-01"},
		})
		if err != nil {
			t.Fatalf("evaluateStrategyTaxAndBuckets(roth ok): %v", err)
		}
		if len(resRothOK.Violations) != 0 {
			t.Fatalf("expected 0 cap violations for $5,000 <= $7,500, got %+v", resRothOK.Violations)
		}
		if !slices.Equal(resRothOK.UnsupportedElections, []string{strategyUnsupportedRothIRAMAGIPhaseout}) {
			t.Fatalf("unsupportedElections = %v, want [%s]", resRothOK.UnsupportedElections, strategyUnsupportedRothIRAMAGIPhaseout)
		}
		if resRothOK.BucketLedgers[0].Completeness != StrategySubCompletenessIncomplete {
			t.Fatalf("completeness = %q, want incomplete", resRothOK.BucketLedgers[0].Completeness)
		}

		// Roth IRA $7,500.01: STILL enforces dollar cap (contribution_limit_exceeded) alongside unsupportedElections.
		actRothOver := makeTestTaxBucketAction("act-roth-over", "ira_contribution", []ActionBucketEffect{{
			BucketRef:       "ira:2026:alex",
			TaxYear:         2026,
			Amount:          USDFromCents(750001),
			EffectiveDate:   "2026-07-01",
			StatutoryRuleID: StatutoryRuleIRAContributionLimit,
			SubjectEntityID: "alex",
		}}, &ActionTaxEffects{
			TaxYear:          2026,
			EligibilityFlags: []string{TaxEligibilityFlagRothIRAContribution},
		})
		resRothOver, err := evaluateStrategyTaxAndBuckets(snap, strategyTaxBucketEvalInput{
			Strategy:           CompositeStrategy{ID: "s-roth-over", Name: "Roth Over", ActionIDs: []string{"act-roth-over"}},
			ActionByID:         map[string]CandidateFinancialAction{"act-roth-over": actRothOver},
			TaxpayerBirthDates: map[string]string{"alex": "1990-01-01"},
		})
		if err != nil {
			t.Fatalf("evaluateStrategyTaxAndBuckets(roth over): %v", err)
		}
		if len(resRothOver.Violations) != 1 || resRothOver.Violations[0].Code != StrategyViolationContributionLimitExceeded || resRothOver.Violations[0].ExcessAmount.Cents() != 1 {
			t.Fatalf("expected $0.01 cap violation on over-cap Roth IRA, got %+v", resRothOver.Violations)
		}
		if !slices.Contains(resRothOver.UnsupportedElections, strategyUnsupportedRothIRAMAGIPhaseout) {
			t.Fatalf("expected %q in unsupportedElections, got %v", strategyUnsupportedRothIRAMAGIPhaseout, resRothOver.UnsupportedElections)
		}

		// Deductible Traditional IRA -> traditional_ira_deductibility_phaseout_unsupported.
		actDed := makeTestTaxBucketAction("act-trad-ded", "ira_contribution", []ActionBucketEffect{{
			BucketRef:       "ira:2026:alex",
			TaxYear:         2026,
			Amount:          USDFromCents(500000),
			EffectiveDate:   "2026-07-01",
			StatutoryRuleID: StatutoryRuleIRAContributionLimit,
			SubjectEntityID: "alex",
		}}, &ActionTaxEffects{
			TaxYear:          2026,
			EligibilityFlags: []string{TaxEligibilityFlagTraditionalIRADeductible},
		})
		resDed, err := evaluateStrategyTaxAndBuckets(snap, strategyTaxBucketEvalInput{
			Strategy:           CompositeStrategy{ID: "s-ded", Name: "Trad Ded", ActionIDs: []string{"act-trad-ded"}},
			ActionByID:         map[string]CandidateFinancialAction{"act-trad-ded": actDed},
			TaxpayerBirthDates: map[string]string{"alex": "1990-01-01"},
		})
		if err != nil {
			t.Fatalf("evaluateStrategyTaxAndBuckets(ded): %v", err)
		}
		if !slices.Equal(resDed.UnsupportedElections, []string{strategyUnsupportedTradIRADeductibility}) {
			t.Fatalf("unsupportedElections = %v, want [%s]", resDed.UnsupportedElections, strategyUnsupportedTradIRADeductibility)
		}

		// Unlabeled IRA -> missingInputs ["ira_contribution_subtype:<actionId>"].
		actUnlabeled := makeTestTaxBucketAction("act-ira-unlabeled", "ira_contribution", []ActionBucketEffect{{
			BucketRef:       "ira:2026:alex",
			TaxYear:         2026,
			Amount:          USDFromCents(500000),
			EffectiveDate:   "2026-07-01",
			StatutoryRuleID: StatutoryRuleIRAContributionLimit,
			SubjectEntityID: "alex",
		}}, nil)
		resUnlabeled, err := evaluateStrategyTaxAndBuckets(snap, strategyTaxBucketEvalInput{
			Strategy:           CompositeStrategy{ID: "s-unlabeled", Name: "Unlabeled IRA", ActionIDs: []string{"act-ira-unlabeled"}},
			ActionByID:         map[string]CandidateFinancialAction{"act-ira-unlabeled": actUnlabeled},
			TaxpayerBirthDates: map[string]string{"alex": "1990-01-01"},
		})
		if err != nil {
			t.Fatalf("evaluateStrategyTaxAndBuckets(unlabeled): %v", err)
		}
		if !slices.Equal(resUnlabeled.MissingInputs, []string{"ira_contribution_subtype:act-ira-unlabeled"}) {
			t.Fatalf("missingInputs = %v, want [ira_contribution_subtype:act-ira-unlabeled]", resUnlabeled.MissingInputs)
		}
	})

	t.Run("case_6c_ltcg_fail_closed_and_case_6d_missing_baseline_and_filing_status", func(t *testing.T) {
		actLTCG := makeTestTaxBucketAction("act-ltcg", "taxable_investment", nil, &ActionTaxEffects{
			TaxYear:                2026,
			LTCGDelta:              KnownBalance(USDFromCents(1000000)),
			TaxPaidFromResourceRef: StrategyResourceHouseholdCash,
		})
		resLTCG, err := evaluateStrategyTaxAndBuckets(snap, strategyTaxBucketEvalInput{
			Strategy:                      CompositeStrategy{ID: "s-ltcg", Name: "LTCG Sale", ActionIDs: []string{"act-ltcg"}},
			ActionByID:                    map[string]CandidateFinancialAction{"act-ltcg": actLTCG},
			FilingStatus:                  "married_joint",
			BaselineTaxableOrdinaryIncome: taxBucketUSDPtr(10000000),
		})
		if err != nil {
			t.Fatalf("evaluateStrategyTaxAndBuckets(ltcg): %v", err)
		}
		if resLTCG.TaxSummary.Completeness != StrategySubCompletenessIncomplete ||
			resLTCG.TaxSummary.LTCGDeltaTotal.value.Cents() != 1000000 ||
			!resLTCG.CashTaxSufficiencyIncomplete ||
			!slices.Equal(resLTCG.UnsupportedElections, []string{strategyUnsupportedFederalLTCGStacking}) {
			t.Fatalf("unexpected Case 6c output: summary=%+v unsupported=%v cashIncomplete=%v", resLTCG.TaxSummary, resLTCG.UnsupportedElections, resLTCG.CashTaxSufficiencyIncomplete)
		}

		// Case 6d + missing filingStatus (no request override and no active TaxYearPosition).
		actOrd := makeTestTaxBucketAction("act-ord", "roth_conversion", nil, &ActionTaxEffects{
			TaxYear:                2026,
			OrdinaryIncomeDelta:    KnownBalance(USDFromCents(1000000)),
			TaxPaidFromResourceRef: StrategyResourceHouseholdCash,
		})
		resMissingTax, err := evaluateStrategyTaxAndBuckets(snap, strategyTaxBucketEvalInput{
			Strategy:   CompositeStrategy{ID: "s-missing-tax", Name: "Missing Tax Inputs", ActionIDs: []string{"act-ord"}},
			ActionByID: map[string]CandidateFinancialAction{"act-ord": actOrd},
		})
		if err != nil {
			t.Fatalf("evaluateStrategyTaxAndBuckets(missing tax): %v", err)
		}
		wantMissing := []string{strategyMissingBaselineTaxableOrdinary, strategyMissingTaxFilingStatus}
		if !slices.Equal(resMissingTax.MissingInputs, wantMissing) || resMissingTax.TaxSummary.Completeness != StrategySubCompletenessIncomplete || !resMissingTax.CashTaxSufficiencyIncomplete {
			t.Fatalf("missingInputs = %v (want %v), completeness = %q, cashIncomplete = %v", resMissingTax.MissingInputs, wantMissing, resMissingTax.TaxSummary.Completeness, resMissingTax.CashTaxSufficiencyIncomplete)
		}
		if _, known := resMissingTax.TaxSummary.BaselineFederalOrdinaryTax.Value(); known {
			t.Fatalf("expected unknown BaselineFederalOrdinaryTax, never fabricated $0.00")
		}
	})

	t.Run("missing_birth_date_employer_ytd_hsa_tier_fica_unsupported_year_and_required_tax_treatments", func(t *testing.T) {
		act401k := makeTestTaxBucketAction("act-401k", "retirement_401k_contribution", []ActionBucketEffect{{
			BucketRef:       "401k:2026:pat",
			TaxYear:         2026,
			Amount:          USDFromCents(500000),
			EffectiveDate:   "2026-07-01",
			StatutoryRuleID: StatutoryRuleElectiveDeferral401k,
			SubjectEntityID: "pat",
		}}, &ActionTaxEffects{
			TaxYear:          2026,
			EligibilityFlags: []string{TaxEligibilityFlagPretax401kCatchup},
		})
		// Missing birth date on 401k.
		resNoBirth, err := evaluateStrategyTaxAndBuckets(snap, strategyTaxBucketEvalInput{
			Strategy:   CompositeStrategy{ID: "s-no-birth", Name: "No Birth", ActionIDs: []string{"act-401k"}},
			ActionByID: map[string]CandidateFinancialAction{"act-401k": act401k},
		})
		if err != nil {
			t.Fatalf("evaluateStrategyTaxAndBuckets(no birth): %v", err)
		}
		if !slices.Equal(resNoBirth.MissingInputs, []string{"taxpayer_birth_date:pat"}) {
			t.Fatalf("missingInputs = %v, want [taxpayer_birth_date:pat]", resNoBirth.MissingInputs)
		}
		if _, known := resNoBirth.BucketLedgers[0].Limit.Value(); known {
			t.Fatalf("expected unknown limit when birth date missing")
		}

		// Age >= 50 with pretax_401k_catchup_contribution and no priorYearEmployerFICAWages -> prior_year_fica_wages:pat.
		resNoFICA, err := evaluateStrategyTaxAndBuckets(snap, strategyTaxBucketEvalInput{
			Strategy:           CompositeStrategy{ID: "s-no-fica", Name: "No FICA", ActionIDs: []string{"act-401k"}},
			ActionByID:         map[string]CandidateFinancialAction{"act-401k": act401k},
			TaxpayerBirthDates: map[string]string{"pat": "1974-01-01"},
		})
		if err != nil {
			t.Fatalf("evaluateStrategyTaxAndBuckets(no FICA): %v", err)
		}
		if !slices.Equal(resNoFICA.MissingInputs, []string{"prior_year_fica_wages:pat"}) {
			t.Fatalf("missingInputs = %v, want [prior_year_fica_wages:pat]", resNoFICA.MissingInputs)
		}

		// Missing employer_401k_ytd (nil EmployerYTD on 415(c)) + missing HSA coverage tier/birth/employerYtd + unsupported tax year 2027.
		act415c := makeTestTaxBucketAction("act-415c", "retirement_401k_contribution", []ActionBucketEffect{{
			BucketRef:       "415c:2026:sam",
			TaxYear:         2026,
			Amount:          USDFromCents(100000),
			EffectiveDate:   "2026-07-01",
			StatutoryRuleID: StatutoryRuleDefinedContributionAnnualAdditions,
			SubjectEntityID: "sam",
		}}, nil)
		actHSA := makeTestTaxBucketAction("act-hsa", "hsa_contribution", []ActionBucketEffect{{
			BucketRef:       "hsa:2026:kim",
			TaxYear:         2026,
			Amount:          USDFromCents(100000),
			EffectiveDate:   "2026-07-01",
			StatutoryRuleID: StatutoryRuleHSAContributionLimit,
			SubjectEntityID: "kim",
		}}, nil)
		act2027 := makeTestTaxBucketAction("act-2027", "ira_contribution", []ActionBucketEffect{{
			BucketRef:       "ira:2027:pat",
			TaxYear:         2027,
			Amount:          USDFromCents(100000),
			EffectiveDate:   "2027-02-01",
			StatutoryRuleID: StatutoryRuleIRAContributionLimit,
			SubjectEntityID: "pat",
		}}, nil)

		resGaps, err := evaluateStrategyTaxAndBuckets(snap, strategyTaxBucketEvalInput{
			Strategy: CompositeStrategy{ID: "s-gaps", Name: "All Gaps", ActionIDs: []string{"act-415c", "act-hsa", "act-2027"}},
			ActionByID: map[string]CandidateFinancialAction{
				"act-415c": act415c,
				"act-hsa":  actHSA,
				"act-2027": act2027,
			},
			RequiredTaxTreatments: []string{
				StrategyTaxTreatmentAMT,
				StrategyTaxTreatmentIRMAA,
				StrategyTaxTreatmentNIIT,
				StrategyTaxTreatmentStateTax,
			},
		})
		if err != nil {
			t.Fatalf("evaluateStrategyTaxAndBuckets(all gaps): %v", err)
		}
		wantMissing := []string{
			"employer_401k_ytd:sam",
			"hsa_coverage_tier:kim",
			"hsa_employer_ytd:kim",
			"taxpayer_birth_date:kim",
		}
		if !slices.Equal(resGaps.MissingInputs, wantMissing) {
			t.Fatalf("missingInputs = %v, want %v", resGaps.MissingInputs, wantMissing)
		}
		wantUnsupported := []string{
			"required_tax_treatment_unsupported:amt",
			"required_tax_treatment_unsupported:irmaa",
			"required_tax_treatment_unsupported:niit",
			"required_tax_treatment_unsupported:state_tax",
			"unsupported_tax_year:2027",
		}
		if !slices.Equal(resGaps.UnsupportedElections, wantUnsupported) {
			t.Fatalf("unsupportedElections = %v, want %v", resGaps.UnsupportedElections, wantUnsupported)
		}
		if !slices.Equal(resGaps.TaxSummary.ExcludedTaxRegimes, DefaultExcludedTaxRegimes()) {
			t.Fatalf("excludedTaxRegimes = %v, want %v", resGaps.TaxSummary.ExcludedTaxRegimes, DefaultExcludedTaxRegimes())
		}
		if resGaps.TaxSummary.Completeness != StrategySubCompletenessIncomplete {
			t.Fatalf("taxSummary.completeness = %q, want incomplete when requiredTaxTreatments supplied", resGaps.TaxSummary.Completeness)
		}
	})
}
