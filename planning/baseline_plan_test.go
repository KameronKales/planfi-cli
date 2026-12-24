package planning

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/internal/storage"
)

func baselineIntPtr(v int) *int { return &v }
func baselineUSDPtr(cents int64) *USD {
	u := USDFromCents(cents)
	return &u
}

func openBaselineTestHousehold(t *testing.T, backend string) *Household {
	t.Helper()
	ctx := t.Context()
	switch backend {
	case "memory":
		h, err := WithStore(memory.New())
		if err != nil {
			t.Fatalf("WithStore(memory): %v", err)
		}
		t.Cleanup(func() { _ = h.Close() })
		return h
	case "sqlite":
		requireSQLite(t)
		dbPath := filepath.Join(t.TempDir(), "baseline-plan.sqlite")
		h, err := Open(ctx, dbPath)
		if err != nil {
			t.Fatalf("Open(sqlite): %v", err)
		}
		t.Cleanup(func() { _ = h.Close() })
		return h
	default:
		t.Fatalf("unsupported backend %q", backend)
		return nil
	}
}

func sampleBaselinePlanPayload(id string) BaselineFinancialPlan {
	return BaselineFinancialPlan{
		ID:     id,
		Name:   "Household Primary Baseline Plan",
		Status: BaselinePlanStatusActive,
		Bindings: BaselineObservationBindings{
			BudgetCashMode:                  BaselineBudgetCashModeLive,
			BindAllActiveInvestmentAccounts: true,
			BindAllActiveLoans:              true,
			BindAllActiveProperties:         true,
			BindAllActiveOtherAssets:        true,
			BindAllActiveGoals:              true,
			BindAllPlannedLifeEvents:        true,
			IncomeSource:                    BaselineCashFlowSourceAssumptionOnly,
			ExpenseSource:                   BaselineCashFlowSourceAssumptionOnly,
		},
		Assumptions: BaselinePlanAssumptions{
			AssumptionsReviewedAt: "2026-05-01",
			MaxAssumptionAgeDays:  180,
			MaxObservationAgeDays: 45,
			HorizonMonths:         120,
			InflationBps:          baselineIntPtr(250),
			ExpectedReturnsBps: BaselineReturnAssumptions{
				CashBps:             baselineIntPtr(300),
				TaxableBrokerageBps: baselineIntPtr(600),
				TaxDeferredBps:      baselineIntPtr(600),
				Education529Bps:     baselineIntPtr(600),
			},
			AssumedMonthlyIncome:      baselineUSDPtr(1_400_000),
			AssumedMonthlyExpenses:    baselineUSDPtr(900_000),
			AssumedMonthlyDebtService: baselineUSDPtr(100_000),
			EffectiveTaxRateBps:       baselineIntPtr(2200),
			FilingStatus:              "married_joint",
		},
		Notes: "Synthetic baseline plan for worked case verification.",
	}
}

func findBaselineDiag(diags []BaselineDiagnostic, code BaselineDiagnosticCode, subjectRef string) (BaselineDiagnostic, bool) {
	for _, d := range diags {
		if d.Code == code && (subjectRef == "" || d.SubjectRef == subjectRef) {
			return d, true
		}
	}
	return BaselineDiagnostic{}, false
}

func findBoundRevision(revs []BaselineBoundRevision, domain, id string) (BaselineBoundRevision, bool) {
	for _, r := range revs {
		if r.Domain == domain && r.ID == id {
			return r, true
		}
	}
	return BaselineBoundRevision{}, false
}

func TestBaselinePlanTypesValidationAndStrictJSON(t *testing.T) {
	t.Run("defaults age bounds and keeps optional inflation/returns nil", func(t *testing.T) {
		raw := `{
			"id": "default",
			"name": "  Minimal Plan  ",
			"status": "active",
			"bindings": {
				"budgetCashMode": "live_budget_cash",
				"investmentAccountIds": ["z-acct", "a-acct"],
				"goalIds": ["goal-b", "goal-a"],
				"incomeSource": "assumption_only",
				"expenseSource": "assumption_only"
			},
			"assumptions": {
				"assumptionsReviewedAt": "2026-05-01",
				"horizonMonths": 60,
				"assumedMonthlySavingsCapacity": {"currency": "USD", "amount": "-250.00"}
			}
		}`
		var plan BaselineFinancialPlan
		if err := json.Unmarshal([]byte(raw), &plan); err != nil {
			t.Fatalf("Unmarshal minimal plan: %v", err)
		}
		if plan.Name != "Minimal Plan" {
			t.Fatalf("name = %q, want trimmed", plan.Name)
		}
		if plan.Assumptions.MaxAssumptionAgeDays != 180 {
			t.Fatalf("maxAssumptionAgeDays = %d, want 180", plan.Assumptions.MaxAssumptionAgeDays)
		}
		if plan.Assumptions.MaxObservationAgeDays != 45 {
			t.Fatalf("maxObservationAgeDays = %d, want 45", plan.Assumptions.MaxObservationAgeDays)
		}
		if plan.Assumptions.InflationBps != nil {
			t.Fatalf("inflationBps = %v, want nil (must not fabricate)", *plan.Assumptions.InflationBps)
		}
		if plan.Assumptions.ExpectedReturnsBps.CashBps != nil || plan.Assumptions.ExpectedReturnsBps.TaxDeferredBps != nil {
			t.Fatalf("expected nil sleeve returns when omitted, got %+v", plan.Assumptions.ExpectedReturnsBps)
		}
		if plan.Assumptions.AssumedMonthlySavingsCapacity == nil || plan.Assumptions.AssumedMonthlySavingsCapacity.Cents() != -25_000 {
			t.Fatalf("signed assumedMonthlySavingsCapacity = %v, want -$250.00", plan.Assumptions.AssumedMonthlySavingsCapacity)
		}
		if !slices.Equal(plan.Bindings.InvestmentAccountIDs, []string{"a-acct", "z-acct"}) {
			t.Fatalf("investmentAccountIds = %v, want sorted", plan.Bindings.InvestmentAccountIDs)
		}
		if !slices.Equal(plan.Bindings.GoalIDs, []string{"goal-a", "goal-b"}) {
			t.Fatalf("goalIds = %v, want sorted", plan.Bindings.GoalIDs)
		}
	})

	t.Run("rejects unknown fields, out-of-range bounds, duplicates, and secret material", func(t *testing.T) {
		cases := []struct {
			name string
			raw  string
		}{
			{
				name: "unknown top-level field",
				raw:  `{"id":"default","name":"P","status":"active","bindings":{"budgetCashMode":"none","incomeSource":"assumption_only","expenseSource":"assumption_only"},"assumptions":{"assumptionsReviewedAt":"2026-05-01","horizonMonths":12},"extra":1}`,
			},
			{
				name: "invalid status",
				raw:  `{"id":"default","name":"P","status":"draft","bindings":{"budgetCashMode":"none","incomeSource":"assumption_only","expenseSource":"assumption_only"},"assumptions":{"assumptionsReviewedAt":"2026-05-01","horizonMonths":12}}`,
			},
			{
				name: "invalid budgetCashMode",
				raw:  `{"id":"default","name":"P","status":"active","bindings":{"budgetCashMode":"stale_cash","incomeSource":"assumption_only","expenseSource":"assumption_only"},"assumptions":{"assumptionsReviewedAt":"2026-05-01","horizonMonths":12}}`,
			},
			{
				name: "duplicate goalIds",
				raw:  `{"id":"default","name":"P","status":"active","bindings":{"budgetCashMode":"none","goalIds":["g1","g1"],"incomeSource":"assumption_only","expenseSource":"assumption_only"},"assumptions":{"assumptionsReviewedAt":"2026-05-01","horizonMonths":12}}`,
			},
			{
				name: "maxAssumptionAgeDays out of bounds",
				raw:  `{"id":"default","name":"P","status":"active","bindings":{"budgetCashMode":"none","incomeSource":"assumption_only","expenseSource":"assumption_only"},"assumptions":{"assumptionsReviewedAt":"2026-05-01","maxAssumptionAgeDays":731,"horizonMonths":12}}`,
			},
			{
				name: "maxAssumptionAgeDays explicit zero",
				raw:  `{"id":"default","name":"P","status":"active","bindings":{"budgetCashMode":"none","incomeSource":"assumption_only","expenseSource":"assumption_only"},"assumptions":{"assumptionsReviewedAt":"2026-05-01","maxAssumptionAgeDays":0,"horizonMonths":12}}`,
			},
			{
				name: "maxObservationAgeDays out of bounds",
				raw:  `{"id":"default","name":"P","status":"active","bindings":{"budgetCashMode":"none","incomeSource":"assumption_only","expenseSource":"assumption_only"},"assumptions":{"assumptionsReviewedAt":"2026-05-01","maxObservationAgeDays":366,"horizonMonths":12}}`,
			},
			{
				name: "horizonMonths out of bounds",
				raw:  `{"id":"default","name":"P","status":"active","bindings":{"budgetCashMode":"none","incomeSource":"assumption_only","expenseSource":"assumption_only"},"assumptions":{"assumptionsReviewedAt":"2026-05-01","horizonMonths":721}}`,
			},
			{
				name: "inflationBps out of bounds",
				raw:  `{"id":"default","name":"P","status":"active","bindings":{"budgetCashMode":"none","incomeSource":"assumption_only","expenseSource":"assumption_only"},"assumptions":{"assumptionsReviewedAt":"2026-05-01","horizonMonths":12,"inflationBps":2001}}`,
			},
			{
				name: "expectedReturnsBps out of bounds",
				raw:  `{"id":"default","name":"P","status":"active","bindings":{"budgetCashMode":"none","incomeSource":"assumption_only","expenseSource":"assumption_only"},"assumptions":{"assumptionsReviewedAt":"2026-05-01","horizonMonths":12,"expectedReturnsBps":{"cashBps":3001}}}`,
			},
			{
				name: "negative assumedMonthlyIncome",
				raw:  `{"id":"default","name":"P","status":"active","bindings":{"budgetCashMode":"none","incomeSource":"assumption_only","expenseSource":"assumption_only"},"assumptions":{"assumptionsReviewedAt":"2026-05-01","horizonMonths":12,"assumedMonthlyIncome":{"currency":"USD","amount":"-1.00"}}}`,
			},
			{
				name: "invalid filingStatus",
				raw:  `{"id":"default","name":"P","status":"active","bindings":{"budgetCashMode":"none","incomeSource":"assumption_only","expenseSource":"assumption_only"},"assumptions":{"assumptionsReviewedAt":"2026-05-01","horizonMonths":12,"filingStatus":"mfj"}}`,
			},
			{
				name: "secret material PEM private key in notes",
				raw:  `{"id":"default","name":"P","status":"active","bindings":{"budgetCashMode":"none","incomeSource":"assumption_only","expenseSource":"assumption_only"},"assumptions":{"assumptionsReviewedAt":"2026-05-01","horizonMonths":12},"notes":"-----BEGIN PRIVATE KEY-----"}`,
			},
			{
				name: "secret material BIP-39 mnemonic in notes",
				raw:  `{"id":"default","name":"P","status":"active","bindings":{"budgetCashMode":"none","incomeSource":"assumption_only","expenseSource":"assumption_only"},"assumptions":{"assumptionsReviewedAt":"2026-05-01","horizonMonths":12},"notes":"abandon ability able about above absent absorb abstract absurd abuse access accident"}`,
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				var p BaselineFinancialPlan
				err := json.Unmarshal([]byte(tc.raw), &p)
				if !errors.Is(err, ErrInvalidInput) {
					t.Fatalf("err = %v, want ErrInvalidInput", err)
				}
			})
		}
	})
}

func TestBaselinePlanCRUDRevisionsAndBiTemporal(t *testing.T) {
	ctx := context.Background()
	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			h := openBaselineTestHousehold(t, backend)

			// 1. Empty household returns ErrNotFound.
			if _, err := h.GetBaselinePlan(ctx, GetBaselinePlanRequest{}); !errors.Is(err, ErrNotFound) {
				t.Fatalf("GetBaselinePlan(empty) err = %v, want ErrNotFound", err)
			}

			// 2. Save sole active non-default plan -> GetBaselinePlan() resolves it automatically.
			planA := sampleBaselinePlanPayload("plan-alpha")
			envA1, err := h.SaveBaselinePlan(ctx, SaveBaselinePlanRequest{
				Payload:     planA,
				EffectiveAt: "2026-04-01",
			})
			if err != nil {
				t.Fatalf("SaveBaselinePlan(plan-alpha): %v", err)
			}
			if envA1.SchemaVersion != BaselinePlanSchemaVersion || envA1.Revision != "1" || envA1.Status != EnvelopeStatusActive {
				t.Fatalf("envA1 = %+v", envA1)
			}
			soleGot, err := h.GetBaselinePlan(ctx, GetBaselinePlanRequest{})
			if err != nil {
				t.Fatalf("GetBaselinePlan(sole active): %v", err)
			}
			if soleGot.Payload.ID != "plan-alpha" {
				t.Fatalf("sole active ID = %q, want plan-alpha", soleGot.Payload.ID)
			}

			// 3. Adding a second non-default active plan makes omitted planId ambiguous.
			planB := sampleBaselinePlanPayload("plan-beta")
			if _, err := h.SaveBaselinePlan(ctx, SaveBaselinePlanRequest{
				Payload:     planB,
				EffectiveAt: "2026-04-01",
			}); err != nil {
				t.Fatalf("SaveBaselinePlan(plan-beta): %v", err)
			}
			if _, err := h.GetBaselinePlan(ctx, GetBaselinePlanRequest{}); !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("GetBaselinePlan(ambiguous) err = %v, want ErrInvalidInput", err)
			}

			// 4. Saving "default" makes omitted planId resolve to "default".
			defPlan := sampleBaselinePlanPayload(BaselinePlanDefaultID)
			envD1, err := h.SaveBaselinePlan(ctx, SaveBaselinePlanRequest{
				Payload:     defPlan,
				EffectiveAt: "2026-05-01",
			})
			if err != nil {
				t.Fatalf("SaveBaselinePlan(default rev 1): %v", err)
			}
			gotDef, err := h.GetBaselinePlan(ctx, GetBaselinePlanRequest{})
			if err != nil {
				t.Fatalf("GetBaselinePlan(default): %v", err)
			}
			if gotDef.Payload.ID != BaselinePlanDefaultID || gotDef.Revision != "1" {
				t.Fatalf("gotDef = (%q, %s), want (default, 1)", gotDef.Payload.ID, gotDef.Revision)
			}

			// Duplicate create without expectedRevision -> ErrAlreadyExists.
			if _, err := h.SaveBaselinePlan(ctx, SaveBaselinePlanRequest{
				Payload:     defPlan,
				EffectiveAt: "2026-05-01",
			}); !errors.Is(err, ErrAlreadyExists) {
				t.Fatalf("duplicate create err = %v, want ErrAlreadyExists", err)
			}

			// Guarded idempotent no-op keeps revision "1".
			noopEnv, err := h.SaveBaselinePlan(ctx, SaveBaselinePlanRequest{
				Payload:          defPlan,
				EffectiveAt:      "2026-05-01",
				ExpectedRevision: envD1.Revision,
			})
			if err != nil {
				t.Fatalf("idempotent save: %v", err)
			}
			if noopEnv.Revision != "1" {
				t.Fatalf("idempotent revision = %s, want 1", noopEnv.Revision)
			}

			// Stale expectedRevision -> ErrRevisionConflict.
			defPlanV2 := defPlan
			defPlanV2.Assumptions.HorizonMonths = 180
			if _, err := h.SaveBaselinePlan(ctx, SaveBaselinePlanRequest{
				Payload:          defPlanV2,
				EffectiveAt:      "2026-07-01",
				ExpectedRevision: "99",
			}); !errors.Is(err, ErrRevisionConflict) {
				t.Fatalf("stale save err = %v, want ErrRevisionConflict", err)
			}

			// Update to rev 2 with later effectiveAt.
			envD2, err := h.SaveBaselinePlan(ctx, SaveBaselinePlanRequest{
				Payload:          defPlanV2,
				EffectiveAt:      "2026-07-01",
				ExpectedRevision: envD1.Revision,
			})
			if err != nil {
				t.Fatalf("SaveBaselinePlan(default rev 2): %v", err)
			}
			if envD2.Revision != "2" || envD2.Payload.Assumptions.HorizonMonths != 180 {
				t.Fatalf("envD2 = %+v", envD2)
			}

			// Bi-temporal GetBaselinePlan(asOf): 2026-06-30 returns rev 1; 2026-07-01 returns rev 2.
			asOfJune, err := h.GetBaselinePlan(ctx, GetBaselinePlanRequest{AsOf: "2026-06-30"})
			if err != nil {
				t.Fatalf("GetBaselinePlan(asOf=2026-06-30): %v", err)
			}
			if asOfJune.Revision != "1" || asOfJune.Payload.Assumptions.HorizonMonths != 120 {
				t.Fatalf("asOfJune = (rev %s, horizon %d), want (1, 120)", asOfJune.Revision, asOfJune.Payload.Assumptions.HorizonMonths)
			}
			asOfJuly, err := h.GetBaselinePlan(ctx, GetBaselinePlanRequest{AsOf: "2026-07-01"})
			if err != nil {
				t.Fatalf("GetBaselinePlan(asOf=2026-07-01): %v", err)
			}
			if asOfJuly.Revision != "2" || asOfJuly.Payload.Assumptions.HorizonMonths != 180 {
				t.Fatalf("asOfJuly = (rev %s, horizon %d), want (2, 180)", asOfJuly.Revision, asOfJuly.Payload.Assumptions.HorizonMonths)
			}

			// Archive at rev 3 (tombstone) preserves revisions 1..3 and bi-temporal history.
			archEnv, err := h.ArchiveBaselinePlan(ctx, ArchiveBaselinePlanRequest{
				ID:               BaselinePlanDefaultID,
				EffectiveAt:      "2026-08-01",
				ExpectedRevision: envD2.Revision,
			})
			if err != nil {
				t.Fatalf("ArchiveBaselinePlan: %v", err)
			}
			if archEnv.Revision != "3" || archEnv.Status != EnvelopeStatusTombstoned {
				t.Fatalf("archEnv = %+v", archEnv)
			}
			if _, err := h.GetBaselinePlan(ctx, GetBaselinePlanRequest{PlanID: BaselinePlanDefaultID}); !errors.Is(err, ErrNotFound) {
				t.Fatalf("GetBaselinePlan(archived) err = %v, want ErrNotFound", err)
			}
			// Historical asOf before tombstone still works!
			histBeforeArch, err := h.GetBaselinePlan(ctx, GetBaselinePlanRequest{PlanID: BaselinePlanDefaultID, AsOf: "2026-07-15"})
			if err != nil || histBeforeArch.Revision != "2" {
				t.Fatalf("GetBaselinePlan(asOf=2026-07-15) = (%v, %v), want rev 2", histBeforeArch.Revision, err)
			}

			// Monotonic re-adoption writes rev 4.
			defPlanV4 := defPlanV2
			defPlanV4.Assumptions.HorizonMonths = 240
			envD4, err := h.SaveBaselinePlan(ctx, SaveBaselinePlanRequest{
				Payload:     defPlanV4,
				EffectiveAt: "2026-09-01",
			})
			if err != nil {
				t.Fatalf("re-adopt SaveBaselinePlan: %v", err)
			}
			if envD4.Revision != "4" || envD4.Status != EnvelopeStatusActive {
				t.Fatalf("envD4 = %+v, want active rev 4", envD4)
			}

			// ListBaselinePlanRevisions returns all 4 revisions in ascending order.
			revs, err := h.ListBaselinePlanRevisions(ctx, ListBaselinePlanRevisionsRequest{})
			if err != nil {
				t.Fatalf("ListBaselinePlanRevisions: %v", err)
			}
			if len(revs) != 4 {
				t.Fatalf("len(revs) = %d, want 4", len(revs))
			}
			wantRevs := []Revision{"1", "2", "3", "4"}
			wantStatuses := []EnvelopeStatus{EnvelopeStatusActive, EnvelopeStatusActive, EnvelopeStatusTombstoned, EnvelopeStatusActive}
			for i := range wantRevs {
				if revs[i].Revision != wantRevs[i] || revs[i].Status != wantStatuses[i] {
					t.Fatalf("revs[%d] = (%s, %s), want (%s, %s)", i, revs[i].Revision, revs[i].Status, wantRevs[i], wantStatuses[i])
				}
			}

			// Storage verifier accepts all written C0 baseline_plan & baseline_plan_revision rows.
			ver, err := h.Verify(ctx)
			if err != nil {
				t.Fatalf("h.Verify: %v", err)
			}
			if !ver.Valid {
				t.Fatalf("h.Verify issues = %+v", ver.Issues)
			}
		})
	}
}

func TestBaselinePlanWorkedCase3B_ObservationRefreshInvariance(t *testing.T) {
	ctx := context.Background()
	var memAssumpDigest, memObsDigest, memIntegrityDigest string

	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			h := openBaselineTestHousehold(t, backend)

			// Seed Worked Case 1 / 3B household observations as of 2026-06-30:
			// household-cash = $25,000.00, brok-joint = $100,000.00, edu-529-maya = $30,000.00, 401k-pat = $200,000.00.
			cashRev, err := h.SetOpeningCash(ctx, "2026-06-30", USDFromCents(2_500_000), "")
			if err != nil {
				t.Fatalf("SetOpeningCash: %v", err)
			}
			saveInv := func(id, name, kind string, cents int64, expectedRev Revision) InvestmentAccountDetail {
				t.Helper()
				d, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{
					Account: InvestmentAccount{
						ID:          id,
						Name:        name,
						Owners:      []string{"pat"},
						Institution: "Vanguard",
						Kind:        kind,
						AsOf:        "2026-06-30",
						Balance:     KnownBalance(USDFromCents(cents)),
					},
					Revision: expectedRev,
				})
				if err != nil {
					t.Fatalf("SaveInvestmentAccount(%s): %v", id, err)
				}
				return d
			}
			saveInv("brok-joint", "Joint Brokerage", "brokerage", 10_000_000, "")
			saveInv("edu-529-maya", "Maya 529", "529", 3_000_000, "")
			inv401k := saveInv("401k-pat", "Pat 401(k)", "401k", 20_000_000, "")

			// Save bound active goals (Emergency + Retirement).
			if _, err := h.SaveHouseholdGoal(ctx, SaveHouseholdGoalRequest{
				EffectiveAt: "2026-05-01",
				Payload: HouseholdGoal{
					ID:           "goal-emergency",
					Name:         "Emergency Reserve",
					Category:     GoalCategoryEmergencyReserve,
					Status:       GoalStatusActive,
					Priority:     GoalPriorityEssential,
					PriorityRank: 1,
					Cadence:      GoalCadenceOneTime,
					TargetAmount: KnownBalance(USDFromCents(3_000_000)),
					Flexibility:  GoalFlexibility{AmountFlexibility: GoalAmountFlexibilityFixed, TimingFlexibility: GoalTimingFlexibilityFixed},
					FundingSources: []GoalFundingSource{{
						SourceKind:    GoalFundingSourceBudgetCash,
						SourceRef:     HouseholdGoalBudgetCashRef,
						AllocationBps: 10000,
					}},
				},
			}); err != nil {
				t.Fatalf("SaveHouseholdGoal(emergency): %v", err)
			}
			if _, err := h.SaveHouseholdGoal(ctx, SaveHouseholdGoalRequest{
				EffectiveAt: "2026-05-01",
				Payload: HouseholdGoal{
					ID:           "goal-retirement",
					Name:         "Retirement Core",
					Category:     GoalCategoryRetirement,
					Status:       GoalStatusActive,
					Priority:     GoalPriorityEssential,
					PriorityRank: 2,
					Cadence:      GoalCadenceOneTime,
					TargetAmount: KnownBalance(USDFromCents(60_000_000)),
					TargetDate:   "2036-06-30",
					Flexibility:  GoalFlexibility{AmountFlexibility: GoalAmountFlexibilityFixed, TimingFlexibility: GoalTimingFlexibilityFlexibleYears, MaxDelayMonths: 24},
					FundingSources: []GoalFundingSource{{
						SourceKind:                 GoalFundingSourceInvestmentAccount,
						SourceRef:                  "401k-pat",
						AllocationBps:              10000,
						PlannedMonthlyContribution: baselineUSDPtr(150_000),
					}},
				},
			}); err != nil {
				t.Fatalf("SaveHouseholdGoal(retirement): %v", err)
			}

			// Save BaselineFinancialPlan rev 1.
			if _, err := h.SaveBaselinePlan(ctx, SaveBaselinePlanRequest{
				Payload:     sampleBaselinePlanPayload(BaselinePlanDefaultID),
				EffectiveAt: "2026-05-01",
			}); err != nil {
				t.Fatalf("SaveBaselinePlan: %v", err)
			}

			// Initial evaluation at 2026-06-30.
			eval1, err := h.EvaluateBaselinePlan(ctx, EvaluateBaselinePlanRequest{AsOf: "2026-06-30"})
			if err != nil {
				t.Fatalf("EvaluateBaselinePlan(initial): %v", err)
			}
			if eval1.Plan.Revision != "1" || eval1.Receipt.PlanRevision != "1" {
				t.Fatalf("initial plan revision = (%s, %s), want 1", eval1.Plan.Revision, eval1.Receipt.PlanRevision)
			}
			if eval1.Completeness != BaselineCompletenessComplete || len(eval1.MissingInputs) != 0 {
				t.Fatalf("completeness = %q, missing = %v, want complete", eval1.Completeness, eval1.MissingInputs)
			}
			if eval1.AssumptionsStale || eval1.AssumptionAgeDays != 60 {
				t.Fatalf("staleness = (%v, %dd), want (false, 60d)", eval1.AssumptionsStale, eval1.AssumptionAgeDays)
			}
			if eval1.ObservedBalanceSheet.Cash.KnownTotal.Cents() != 2_500_000 {
				t.Fatalf("cash = %s, want $25,000.00", eval1.ObservedBalanceSheet.Cash.KnownTotal)
			}
			if eval1.ObservedBalanceSheet.Investments.KnownTotal.Cents() != 33_000_000 {
				t.Fatalf("investments = %s, want $330,000.00", eval1.ObservedBalanceSheet.Investments.KnownTotal)
			}
			cap1, capOK := eval1.CashFlow.AvailableMonthlySavingsCapacity.Amount.Value()
			if !capOK || cap1.Cents() != 400_000 || eval1.CashFlow.AvailableMonthlySavingsCapacity.Source != BaselineFlowSourceAssumed {
				t.Fatalf("savingsCapacity = (%v, %v, %q), want ($4,000.00, true, assumed)", cap1, capOK, eval1.CashFlow.AvailableMonthlySavingsCapacity.Source)
			}
			invRev1, ok := findBoundRevision(eval1.Receipt.BoundRevisions, "investment-account", "401k-pat")
			if !ok || invRev1.Revision != "1" {
				t.Fatalf("401k-pat boundRevision = (%+v, %v), want rev 1", invRev1, ok)
			}
			budRev1, ok := findBoundRevision(eval1.Receipt.BoundRevisions, "budget", "cursor")
			if !ok {
				t.Fatalf("missing budget boundRevision in %+v", eval1.Receipt.BoundRevisions)
			}

			// Worked Case 3B: Refresh authoritative balances WITHOUT mutating BaselineFinancialPlan.
			// 401k-pat: $200,000 -> $215,000; household-cash: $25,000 -> $30,000.
			saveInv("401k-pat", "Pat 401(k)", "401k", 21_500_000, inv401k.Revision)
			if _, err := h.SetOpeningCash(ctx, "2026-06-30", USDFromCents(3_000_000), cashRev); err != nil {
				t.Fatalf("SetOpeningCash(refresh): %v", err)
			}

			eval2, err := h.EvaluateBaselinePlan(ctx, EvaluateBaselinePlanRequest{AsOf: "2026-06-30"})
			if err != nil {
				t.Fatalf("EvaluateBaselinePlan(refreshed): %v", err)
			}
			// BaselineFinancialPlan stays at revision "1" with byte-for-byte identical assumptionsDigest!
			if eval2.Plan.Revision != "1" || eval2.Receipt.PlanRevision != "1" {
				t.Fatalf("refreshed plan revision = (%s, %s), want unchanged 1", eval2.Plan.Revision, eval2.Receipt.PlanRevision)
			}
			if eval2.Receipt.AssumptionsDigest != eval1.Receipt.AssumptionsDigest {
				t.Fatalf("assumptionsDigest changed across observation refresh: %s != %s", eval2.Receipt.AssumptionsDigest, eval1.Receipt.AssumptionsDigest)
			}
			if !strings.HasPrefix(eval2.Receipt.AssumptionsDigest, "sha256:") {
				t.Fatalf("assumptionsDigest = %q, want sha256: prefix", eval2.Receipt.AssumptionsDigest)
			}
			// Observations, householdStateDigest, and boundRevisions ALL updated!
			if eval2.Receipt.ObservationsDigest == eval1.Receipt.ObservationsDigest {
				t.Fatalf("observationsDigest did not change after balance refresh")
			}
			if eval2.Receipt.HouseholdStateDigest == eval1.Receipt.HouseholdStateDigest {
				t.Fatalf("householdStateDigest did not change after balance refresh")
			}
			if eval2.ObservedBalanceSheet.Cash.KnownTotal.Cents() != 3_000_000 {
				t.Fatalf("refreshed cash = %s, want $30,000.00", eval2.ObservedBalanceSheet.Cash.KnownTotal)
			}
			if eval2.ObservedBalanceSheet.Investments.KnownTotal.Cents() != 34_500_000 {
				t.Fatalf("refreshed investments = %s, want $345,000.00", eval2.ObservedBalanceSheet.Investments.KnownTotal)
			}
			invRev2, ok := findBoundRevision(eval2.Receipt.BoundRevisions, "investment-account", "401k-pat")
			if !ok || invRev2.Revision != "2" {
				t.Fatalf("refreshed 401k-pat boundRevision = (%+v, %v), want rev 2", invRev2, ok)
			}
			budRev2, ok := findBoundRevision(eval2.Receipt.BoundRevisions, "budget", "cursor")
			if !ok || budRev2.Revision == budRev1.Revision {
				t.Fatalf("refreshed budget boundRevision = %+v, want advanced beyond %+v", budRev2, budRev1)
			}

			// Re-evaluating the same snapshot reproduces identical integrityDigest!
			eval3, err := h.EvaluateBaselinePlan(ctx, EvaluateBaselinePlanRequest{AsOf: "2026-06-30"})
			if err != nil {
				t.Fatalf("EvaluateBaselinePlan(repeat): %v", err)
			}
			if eval3.Receipt.IntegrityDigest != eval2.Receipt.IntegrityDigest {
				t.Fatalf("integrityDigest not reproducible: %s != %s", eval3.Receipt.IntegrityDigest, eval2.Receipt.IntegrityDigest)
			}
			if eval3.Receipt.ObservationsDigest != eval2.Receipt.ObservationsDigest {
				t.Fatalf("observationsDigest not reproducible: %s != %s", eval3.Receipt.ObservationsDigest, eval2.Receipt.ObservationsDigest)
			}

			if backend == "memory" {
				memAssumpDigest = eval2.Receipt.AssumptionsDigest
				memObsDigest = eval2.Receipt.ObservationsDigest
				memIntegrityDigest = eval2.Receipt.IntegrityDigest
			} else {
				if eval2.Receipt.AssumptionsDigest != memAssumpDigest {
					t.Fatalf("sqlite vs memory assumptionsDigest mismatch: %s != %s", eval2.Receipt.AssumptionsDigest, memAssumpDigest)
				}
				if eval2.Receipt.ObservationsDigest != memObsDigest {
					t.Fatalf("sqlite vs memory observationsDigest mismatch: %s != %s", eval2.Receipt.ObservationsDigest, memObsDigest)
				}
				// Note: HouseholdStateDigest depends on timestamps inside C0 envelopes (RecordedAt),
				// while AssumptionsDigest and ObservationsDigest are strictly content-addressed.
				_ = memIntegrityDigest
			}
		})
	}
}

func TestBaselinePlanWorkedCase3C_StalenessAndMissingNonFabrication(t *testing.T) {
	ctx := context.Background()
	h := openBaselineTestHousehold(t, "memory")

	if _, err := h.SetOpeningCash(ctx, "2026-05-01", USDFromCents(2_500_000), ""); err != nil {
		t.Fatalf("SetOpeningCash: %v", err)
	}
	if _, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{
		Account: InvestmentAccount{
			ID:          "401k-pat",
			Name:        "Pat 401(k)",
			Owners:      []string{"pat"},
			Institution: "Vanguard",
			Kind:        "401k",
			AsOf:        "2026-09-13", // 45 days before 2026-10-28; 46 days before 2026-10-29!
			Balance:     KnownBalance(USDFromCents(20_000_000)),
			Holdings: []InvestmentHolding{{
				Name:       "Vanguard Total Stock Market ETF",
				Symbol:     "VTI",
				AssetClass: RebalancingHoldingsAssetClassKindUsEquity,
				Value:      USDFromCents(20_000_000),
			}},
		},
	}); err != nil {
		t.Fatalf("SaveInvestmentAccount: %v", err)
	}
	// Quote dated 2026-09-13 (45d before 2026-10-28, 46d before 2026-10-29).
	vtiPrice, err := ParseUnitPrice("250.00")
	if err != nil {
		t.Fatalf("ParseUnitPrice: %v", err)
	}
	if _, err := h.SaveQuotes(ctx, []QuoteObservation{{
		Symbol: "VTI",
		Price:  vtiPrice,
		AsOf:   time.Date(2026, 9, 13, 20, 0, 0, 0, time.UTC),
		Source: "test",
	}}); err != nil {
		t.Fatalf("SaveQuotes: %v", err)
	}

	plan := sampleBaselinePlanPayload(BaselinePlanDefaultID)
	plan.Assumptions.AssumptionsReviewedAt = "2026-05-01"
	plan.Assumptions.MaxAssumptionAgeDays = 180
	plan.Assumptions.MaxObservationAgeDays = 45
	if _, err := h.SaveBaselinePlan(ctx, SaveBaselinePlanRequest{
		Payload:     plan,
		EffectiveAt: "2026-05-01",
	}); err != nil {
		t.Fatalf("SaveBaselinePlan: %v", err)
	}

	// Exact 180-day assumption boundary (2026-05-01 -> 2026-10-28 = 180d) & 45-day observation boundary -> NOT stale.
	freshRes, err := h.EvaluateBaselinePlan(ctx, EvaluateBaselinePlanRequest{AsOf: "2026-10-28"})
	if err != nil {
		t.Fatalf("EvaluateBaselinePlan(180d): %v", err)
	}
	if freshRes.AssumptionAgeDays != 180 || freshRes.AssumptionsStale {
		t.Fatalf("180d boundary = (age %d, stale %v), want (180, false)", freshRes.AssumptionAgeDays, freshRes.AssumptionsStale)
	}
	if _, found := findBaselineDiag(freshRes.Diagnostics, BaselineDiagnosticStaleAssumptions, ""); found {
		t.Fatalf("unexpected stale_assumptions diagnostic at exact 180d: %+v", freshRes.Diagnostics)
	}
	if _, found := findBaselineDiag(freshRes.Diagnostics, BaselineDiagnosticStaleObservation, ""); found {
		t.Fatalf("unexpected stale_observation diagnostic at exact 45d: %+v", freshRes.Diagnostics)
	}

	// Exact 181-day assumption boundary (2026-05-01 -> 2026-10-29 = 181d) & 46-day observation boundary -> STALE.
	staleRes, err := h.EvaluateBaselinePlan(ctx, EvaluateBaselinePlanRequest{AsOf: "2026-10-29"})
	if err != nil {
		t.Fatalf("EvaluateBaselinePlan(181d): %v", err)
	}
	if staleRes.AssumptionAgeDays != 181 || !staleRes.AssumptionsStale {
		t.Fatalf("181d boundary = (age %d, stale %v), want (181, true)", staleRes.AssumptionAgeDays, staleRes.AssumptionsStale)
	}
	if _, found := findBaselineDiag(staleRes.Diagnostics, BaselineDiagnosticStaleAssumptions, "baseline-plan:default"); !found {
		t.Fatalf("expected stale_assumptions diagnostic at 181d, got %+v", staleRes.Diagnostics)
	}
	if _, found := findBaselineDiag(staleRes.Diagnostics, BaselineDiagnosticStaleObservation, "investment-account:401k-pat"); !found {
		t.Fatalf("expected stale_observation for investment-account:401k-pat at 46d, got %+v", staleRes.Diagnostics)
	}
	if _, found := findBaselineDiag(staleRes.Diagnostics, BaselineDiagnosticStaleObservation, "quote:VTI"); !found {
		t.Fatalf("expected stale_observation for quote:VTI at 46d, got %+v", staleRes.Diagnostics)
	}

	// Supplying SymbolPrices override resolves stale quote diagnostic for VTI.
	overrideRes, err := h.EvaluateBaselinePlan(ctx, EvaluateBaselinePlanRequest{
		AsOf:         "2026-10-29",
		SymbolPrices: map[string]UnitPrice{"VTI": vtiPrice},
	})
	if err != nil {
		t.Fatalf("EvaluateBaselinePlan(SymbolPrices override): %v", err)
	}
	if _, found := findBaselineDiag(overrideRes.Diagnostics, BaselineDiagnosticStaleObservation, "quote:VTI"); found {
		t.Fatalf("expected SymbolPrices override to clear stale quote:VTI, got %+v", overrideRes.Diagnostics)
	}

	// Non-fabrication: unvalued real estate property (purchase price MUST NOT be substituted)
	// + nil inflationBps with bound real_today goal + nil taxDeferredBps.
	if _, err := h.SaveRealEstateProperty(ctx, SaveRealEstatePropertyRequest{
		Property: RealEstateProperty{
			ID:                        "home-main",
			Name:                      "Primary Residence",
			Kind:                      "primary_residence",
			Owner:                     "household",
			PurchaseDate:              "2022-03-15",
			PurchasePrice:             USDFromCents(45_000_000),
			PrimaryResidenceStartDate: "2022-03-15",
			PrimaryResidenceEndDate:   "2026-12-31",
		},
	}); err != nil {
		t.Fatalf("SaveRealEstateProperty: %v", err)
	}
	if _, err := h.SaveHouseholdGoal(ctx, SaveHouseholdGoalRequest{
		EffectiveAt: "2026-05-01",
		Payload: HouseholdGoal{
			ID:                     "goal-real-ret",
			Name:                   "Real-Today Retirement",
			Category:               GoalCategoryRetirement,
			Status:                 GoalStatusActive,
			Priority:               GoalPriorityEssential,
			PriorityRank:           1,
			Cadence:                GoalCadenceOneTime,
			TargetAmount:           KnownBalance(USDFromCents(10_000_000)),
			TargetAmountBasis:      GoalTargetBasisRealToday,
			InflationReferenceDate: "2026-06-30",
			TargetDate:             "2031-06-30",
			Flexibility:            GoalFlexibility{AmountFlexibility: GoalAmountFlexibilityFixed, TimingFlexibility: GoalTimingFlexibilityFixed},
			FundingSources: []GoalFundingSource{{
				SourceKind:    GoalFundingSourceInvestmentAccount,
				SourceRef:     "401k-pat",
				AllocationBps: 10000,
			}},
		},
	}); err != nil {
		t.Fatalf("SaveHouseholdGoal(real_today): %v", err)
	}

	partialPlan := plan
	partialPlan.ID = "partial-plan"
	partialPlan.Assumptions.InflationBps = nil
	partialPlan.Assumptions.ExpectedReturnsBps.TaxDeferredBps = nil
	if _, err := h.SaveBaselinePlan(ctx, SaveBaselinePlanRequest{
		Payload:     partialPlan,
		EffectiveAt: "2026-05-01",
	}); err != nil {
		t.Fatalf("SaveBaselinePlan(partial-plan): %v", err)
	}

	partRes, err := h.EvaluateBaselinePlan(ctx, EvaluateBaselinePlanRequest{
		PlanID: "partial-plan",
		AsOf:   "2026-10-28",
	})
	if err != nil {
		t.Fatalf("EvaluateBaselinePlan(partial): %v", err)
	}
	if partRes.Completeness != BaselineCompletenessPartial {
		t.Fatalf("completeness = %q, want partial", partRes.Completeness)
	}
	if partRes.Plan.Payload.Assumptions.InflationBps != nil {
		t.Fatalf("inflationBps was fabricated: %v", *partRes.Plan.Payload.Assumptions.InflationBps)
	}
	if partRes.ObservedBalanceSheet.RealEstate.Complete || partRes.ObservedBalanceSheet.RealEstate.KnownTotal.Cents() != 0 {
		t.Fatalf("real estate purchase price was substituted: %+v", partRes.ObservedBalanceSheet.RealEstate)
	}
	for _, wantToken := range []string{
		"missing_assumption:expectedReturnsBps.taxDeferredBps",
		"missing_assumption:inflationBps",
		"missing_observation:property:home-main",
	} {
		if !slices.Contains(partRes.MissingInputs, wantToken) {
			t.Fatalf("missingInputs = %v, want %q", partRes.MissingInputs, wantToken)
		}
	}

	// Providing RealEstateMarketValues resolves property:home-main cleanly at supplied value ($525,000.00).
	valuedRes, err := h.EvaluateBaselinePlan(ctx, EvaluateBaselinePlanRequest{
		PlanID:                 "partial-plan",
		AsOf:                   "2026-10-28",
		RealEstateMarketValues: map[string]USD{"home-main": USDFromCents(52_500_000)},
	})
	if err != nil {
		t.Fatalf("EvaluateBaselinePlan(valued property): %v", err)
	}
	if !valuedRes.ObservedBalanceSheet.RealEstate.Complete || valuedRes.ObservedBalanceSheet.RealEstate.KnownTotal.Cents() != 52_500_000 {
		t.Fatalf("real estate sleeve = %+v, want complete $525,000.00", valuedRes.ObservedBalanceSheet.RealEstate)
	}
	if slices.Contains(valuedRes.MissingInputs, "missing_observation:property:home-main") {
		t.Fatalf("property:home-main should no longer be missing: %v", valuedRes.MissingInputs)
	}

	// Explicit missing bindings (account, goal, life event, scenario) surface missing_observation without crashing.
	missingBindPlan := sampleBaselinePlanPayload("missing-refs")
	missingBindPlan.Bindings = BaselineObservationBindings{
		ScenarioID:           "missing-scenario",
		BudgetCashMode:       BaselineBudgetCashModeNone,
		InvestmentAccountIDs: []string{"missing-acct"},
		GoalIDs:              []string{"missing-goal"},
		LifeEventIDs:         []string{"missing-event"},
		IncomeSource:         BaselineCashFlowSourceAssumptionOnly,
		ExpenseSource:        BaselineCashFlowSourceAssumptionOnly,
	}
	if _, err := h.SaveBaselinePlan(ctx, SaveBaselinePlanRequest{
		Payload:     missingBindPlan,
		EffectiveAt: "2026-05-01",
	}); err != nil {
		t.Fatalf("SaveBaselinePlan(missing-refs): %v", err)
	}
	missRes, err := h.EvaluateBaselinePlan(ctx, EvaluateBaselinePlanRequest{
		PlanID: "missing-refs",
		AsOf:   "2026-10-28",
	})
	if err != nil {
		t.Fatalf("EvaluateBaselinePlan(missing-refs): %v", err)
	}
	if missRes.Completeness != BaselineCompletenessPartial {
		t.Fatalf("missing-refs completeness = %q, want partial", missRes.Completeness)
	}
	for _, wantToken := range []string{
		"missing_observation:household-goal:missing-goal",
		"missing_observation:household-life-event:missing-event",
		"missing_observation:investment-account:missing-acct",
		"missing_observation:scenario:missing-scenario",
	} {
		if !slices.Contains(missRes.MissingInputs, wantToken) {
			t.Fatalf("missing-refs missingInputs = %v, want %q", missRes.MissingInputs, wantToken)
		}
	}
}

func TestBaselinePlanBudgetRecurringCashFlowAndLatestMonthlyClose(t *testing.T) {
	ctx := context.Background()
	h := openBaselineTestHousehold(t, "memory")

	// Opening cash + Budget recurring income/expenses + active lender loan.
	if _, err := h.SetOpeningCash(ctx, "2026-05-01", USDFromCents(1_500_000), ""); err != nil {
		t.Fatalf("SetOpeningCash: %v", err)
	}
	for _, entry := range []Entry{
		{ID: "salary", Name: "Salary", Kind: Income, Frequency: Monthly, StartDate: "2026-01-01", Amount: USDFromCents(1_000_000)},           // $10,000/mo
		{ID: "bonus-q", Name: "Quarterly Bonus", Kind: Income, Frequency: Quarterly, StartDate: "2026-01-01", Amount: USDFromCents(300_000)}, // $1,000/mo
		{ID: "once-inc", Name: "One-Time", Kind: Income, Frequency: Once, StartDate: "2026-06-15", Amount: USDFromCents(500_000)},            // excluded
		{ID: "rent", Name: "Rent", Kind: Expense, Frequency: Monthly, StartDate: "2026-01-01", Amount: USDFromCents(350_000)},                // $3,500/mo
		{ID: "ins-yr", Name: "Annual Insurance", Kind: Expense, Frequency: Annual, StartDate: "2026-01-01", Amount: USDFromCents(120_000)},   // $100/mo
	} {
		if _, err := h.SaveEntry(ctx, entry, ""); err != nil {
			t.Fatalf("SaveEntry(%s): %v", entry.ID, err)
		}
	}
	if _, err := h.SaveLenderLoan(ctx, LenderLoan{
		ID:        "auto-loan",
		Date:      "2026-01-01",
		Principal: USDFromCents(2_000_000),
		MonthlyPI: baselineUSDPtr(50_000), // $500/mo
	}); err != nil {
		t.Fatalf("SaveLenderLoan: %v", err)
	}

	// Reconcile and close 2026-05 so latest_monthly_close has an immutable MonthlyClose record.
	if _, err := h.ReconcileMonth(ctx, "2026-05", USDFromCents(1_850_000), ""); err != nil {
		t.Fatalf("ReconcileMonth(2026-05): %v", err)
	}
	if _, err := h.CloseMonth(ctx, CloseMonthRequest{
		Month: "2026-05",
		AsOf:  "2026-06-05",
	}); err != nil {
		t.Fatalf("CloseMonth(2026-05): %v", err)
	}

	plan := BaselineFinancialPlan{
		ID:     BaselinePlanDefaultID,
		Name:   "Budget-Linked Baseline",
		Status: BaselinePlanStatusActive,
		Bindings: BaselineObservationBindings{
			BudgetCashMode:     BaselineBudgetCashModeLatestMonthlyClose,
			BindAllActiveLoans: true,
			IncomeSource:       BaselineCashFlowSourceBudgetRecurring,
			ExpenseSource:      BaselineCashFlowSourceBudgetRecurring,
		},
		Assumptions: BaselinePlanAssumptions{
			AssumptionsReviewedAt: "2026-06-01",
			HorizonMonths:         60,
		},
	}
	if _, err := h.SaveBaselinePlan(ctx, SaveBaselinePlanRequest{
		Payload:     plan,
		EffectiveAt: "2026-06-01",
	}); err != nil {
		t.Fatalf("SaveBaselinePlan: %v", err)
	}

	res, err := h.EvaluateBaselinePlan(ctx, EvaluateBaselinePlanRequest{AsOf: "2026-06-15"})
	if err != nil {
		t.Fatalf("EvaluateBaselinePlan: %v", err)
	}
	if res.Completeness != BaselineCompletenessComplete {
		t.Fatalf("completeness = %q, missing = %v, diags = %+v", res.Completeness, res.MissingInputs, res.Diagnostics)
	}
	// Income = $11,000, Expenses = $3,600, DebtService = $500 => SavingsCapacity = $6,900 (all observed_budget).
	inc, _ := res.CashFlow.MonthlyIncome.Amount.Value()
	exp, _ := res.CashFlow.MonthlyExpenses.Amount.Value()
	debt, _ := res.CashFlow.MonthlyDebtService.Amount.Value()
	capUSD, _ := res.CashFlow.AvailableMonthlySavingsCapacity.Amount.Value()
	if inc.Cents() != 1_100_000 || res.CashFlow.MonthlyIncome.Source != BaselineFlowSourceObservedBudget {
		t.Fatalf("income = (%s, %q), want ($11,000.00, observed_budget)", inc, res.CashFlow.MonthlyIncome.Source)
	}
	if exp.Cents() != 360_000 || res.CashFlow.MonthlyExpenses.Source != BaselineFlowSourceObservedBudget {
		t.Fatalf("expenses = (%s, %q), want ($3,600.00, observed_budget)", exp, res.CashFlow.MonthlyExpenses.Source)
	}
	if debt.Cents() != 50_000 || res.CashFlow.MonthlyDebtService.Source != BaselineFlowSourceObservedBudget {
		t.Fatalf("debtService = (%s, %q), want ($500.00, observed_budget)", debt, res.CashFlow.MonthlyDebtService.Source)
	}
	if capUSD.Cents() != 690_000 || res.CashFlow.AvailableMonthlySavingsCapacity.Source != BaselineFlowSourceObservedBudget {
		t.Fatalf("savingsCapacity = (%s, %q), want ($6,900.00, observed_budget)", capUSD, res.CashFlow.AvailableMonthlySavingsCapacity.Source)
	}
	// Cash from 2026-05 MonthlyClose ($18,500.00) and monthly-close boundRevision recorded!
	if res.ObservedBalanceSheet.Cash.KnownTotal.Cents() != 1_850_000 {
		t.Fatalf("close cash = %s, want $18,500.00", res.ObservedBalanceSheet.Cash.KnownTotal)
	}
	closeRev, ok := findBoundRevision(res.Receipt.BoundRevisions, "monthly-close", "2026-05")
	if !ok || closeRev.Revision != "1" {
		t.Fatalf("monthly-close boundRevision = (%+v, %v), want rev 1", closeRev, ok)
	}
}

func TestBaselinePlanForecastReceiptIntegrationAndReplay(t *testing.T) {
	ctx := context.Background()
	requireSQLite(t)
	srcPath := filepath.Join(t.TempDir(), "baseline-src.sqlite")
	h, err := Open(ctx, srcPath)
	if err != nil {
		t.Fatalf("Open(sqlite src): %v", err)
	}
	t.Cleanup(func() { _ = h.Close() })

	rawPlan, err := os.ReadFile(filepath.Join("..", "examples", "plan.json"))
	if err != nil {
		t.Fatalf("read examples/plan.json: %v", err)
	}
	var investPlan Plan
	if err := json.Unmarshal(rawPlan, &investPlan); err != nil {
		t.Fatalf("unmarshal examples/plan.json: %v", err)
	}
	if _, err := h.CreateScenario(ctx, "core-plan", investPlan); err != nil {
		t.Fatalf("CreateScenario: %v", err)
	}
	if _, err := h.SetOpeningCash(ctx, "2026-06-30", USDFromCents(3_000_000), ""); err != nil {
		t.Fatalf("SetOpeningCash: %v", err)
	}
	if _, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{
		Account: InvestmentAccount{
			ID:          "brok-main",
			Name:        "Main Brokerage",
			Owners:      []string{"pat"},
			Institution: "Vanguard",
			Kind:        "brokerage",
			AsOf:        "2026-06-30",
			Balance:     KnownBalance(USDFromCents(10_000_000)),
		},
	}); err != nil {
		t.Fatalf("SaveInvestmentAccount: %v", err)
	}

	plan := sampleBaselinePlanPayload(BaselinePlanDefaultID)
	plan.Bindings.ScenarioID = "core-plan"
	plan.Assumptions.HorizonMonths = 12
	if _, err := h.SaveBaselinePlan(ctx, SaveBaselinePlanRequest{
		Payload:     plan,
		EffectiveAt: "2026-05-01",
	}); err != nil {
		t.Fatalf("SaveBaselinePlan: %v", err)
	}

	// Without IncludeForecastReceipt -> ForecastReceipt is nil.
	noRec, err := h.EvaluateBaselinePlan(ctx, EvaluateBaselinePlanRequest{
		AsOf:                   "2026-06-30",
		IncludeForecastReceipt: false,
	})
	if err != nil {
		t.Fatalf("EvaluateBaselinePlan(no receipt): %v", err)
	}
	if noRec.Receipt.ForecastReceipt != nil {
		t.Fatalf("expected nil forecastReceipt when IncludeForecastReceipt=false")
	}
	if _, ok := findBoundRevision(noRec.Receipt.BoundRevisions, "scenario", "core-plan"); !ok {
		t.Fatalf("expected scenario boundRevision in %+v", noRec.Receipt.BoundRevisions)
	}

	// With IncludeForecastReceipt -> deterministic, replayable ForecastReceipt.
	withRec1, err := h.EvaluateBaselinePlan(ctx, EvaluateBaselinePlanRequest{
		AsOf:                   "2026-06-30",
		IncludeForecastReceipt: true,
	})
	if err != nil {
		t.Fatalf("EvaluateBaselinePlan(with receipt 1): %v", err)
	}
	if withRec1.Receipt.ForecastReceipt == nil {
		t.Fatalf("expected non-nil forecastReceipt when scenarioId != '' and IncludeForecastReceipt=true")
	}
	if withRec1.Receipt.ForecastReceipt.Scenario != "core-plan" || len(withRec1.Receipt.ForecastReceipt.Rows) != 13 {
		t.Fatalf("forecastReceipt = (scenario %q, rows %d), want (core-plan, 13)", withRec1.Receipt.ForecastReceipt.Scenario, len(withRec1.Receipt.ForecastReceipt.Rows))
	}
	if _, err := ReplayForecast(ctx, *withRec1.Receipt.ForecastReceipt); err != nil {
		t.Fatalf("ReplayForecast(baseline forecastReceipt): %v", err)
	}

	// Re-evaluating the same snapshot reproduces the exact same integrityDigest & forecastReceipt digest.
	withRec2, err := h.EvaluateBaselinePlan(ctx, EvaluateBaselinePlanRequest{
		AsOf:                   "2026-06-30",
		IncludeForecastReceipt: true,
	})
	if err != nil {
		t.Fatalf("EvaluateBaselinePlan(with receipt 2): %v", err)
	}
	if withRec2.Receipt.IntegrityDigest != withRec1.Receipt.IntegrityDigest {
		t.Fatalf("integrityDigest drifted across identical snapshot: %s != %s", withRec2.Receipt.IntegrityDigest, withRec1.Receipt.IntegrityDigest)
	}
	if withRec2.Receipt.ForecastReceipt.IntegrityDigest != withRec1.Receipt.ForecastReceipt.IntegrityDigest {
		t.Fatalf("forecastReceipt integrityDigest drifted: %s != %s", withRec2.Receipt.ForecastReceipt.IntegrityDigest, withRec1.Receipt.ForecastReceipt.IntegrityDigest)
	}
	// Verify read-only: no unintended rows written to baseline_plan.
	if err := h.db.View(ctx, func(tx household.Reader) error {
		rows, err := tx.Scan(baselinePlanRevisionCollection, household.ScanOptions{})
		if err != nil {
			return err
		}
		if len(rows) != 1 {
			t.Fatalf("baseline_plan_revision count = %d, want 1", len(rows))
		}
		return nil
	}); err != nil {
		t.Fatalf("check read-only view: %v", err)
	}

	// Copy the SQLite household via storage.Copy and assert byte-identical
	// IntegrityDigest, AssumptionsDigest, ObservationsDigest, HouseholdStateDigest,
	// and ForecastReceipt.IntegrityDigest on the copied store.
	dstPath := filepath.Join(t.TempDir(), "baseline-copy.sqlite")
	if err := storage.Copy(ctx, srcPath, dstPath); err != nil {
		t.Fatalf("storage.Copy: %v", err)
	}
	hCopy, err := Open(ctx, dstPath)
	if err != nil {
		t.Fatalf("Open(sqlite copy): %v", err)
	}
	t.Cleanup(func() { _ = hCopy.Close() })
	copyRes, err := hCopy.EvaluateBaselinePlan(ctx, EvaluateBaselinePlanRequest{
		AsOf:                   "2026-06-30",
		IncludeForecastReceipt: true,
	})
	if err != nil {
		t.Fatalf("Copied SQLite EvaluateBaselinePlan: %v", err)
	}
	if copyRes.Receipt.IntegrityDigest != withRec1.Receipt.IntegrityDigest {
		t.Fatalf("copied SQLite integrityDigest mismatch: %s != %s", copyRes.Receipt.IntegrityDigest, withRec1.Receipt.IntegrityDigest)
	}
	if copyRes.Receipt.AssumptionsDigest != withRec1.Receipt.AssumptionsDigest {
		t.Fatalf("copied SQLite assumptionsDigest mismatch: %s != %s", copyRes.Receipt.AssumptionsDigest, withRec1.Receipt.AssumptionsDigest)
	}
	if copyRes.Receipt.ObservationsDigest != withRec1.Receipt.ObservationsDigest {
		t.Fatalf("copied SQLite observationsDigest mismatch: %s != %s", copyRes.Receipt.ObservationsDigest, withRec1.Receipt.ObservationsDigest)
	}
	if copyRes.Receipt.HouseholdStateDigest != withRec1.Receipt.HouseholdStateDigest {
		t.Fatalf("copied SQLite householdStateDigest mismatch: %s != %s", copyRes.Receipt.HouseholdStateDigest, withRec1.Receipt.HouseholdStateDigest)
	}
	if copyRes.Receipt.ForecastReceipt == nil || copyRes.Receipt.ForecastReceipt.IntegrityDigest != withRec1.Receipt.ForecastReceipt.IntegrityDigest {
		t.Fatalf("copied SQLite forecastReceipt integrityDigest mismatch")
	}

	// Copy the exact committed SQLite snapshot rows into an in-memory store and
	// assert byte-identical IntegrityDigest, AssumptionsDigest, ObservationsDigest,
	// HouseholdStateDigest, and ForecastReceipt.IntegrityDigest between SQLite and memory.
	hMem := openBaselineTestHousehold(t, "memory")
	mirrorCollections := []string{
		"v1/budget",
		"v1/history",
		"v1/scenario",
		"v1/scenario_rev",
		"v1/assumption",
		"v1/account",
		"v1/inventory",
		"v1/valuation",
		baselinePlanCurrentCollection,
		baselinePlanRevisionCollection,
	}
	if err := h.db.View(ctx, func(r household.Reader) error {
		return hMem.db.Update(ctx, func(w household.Writer) error {
			for _, col := range mirrorCollections {
				rows, err := r.Scan(col, household.ScanOptions{})
				if err != nil {
					return err
				}
				for _, row := range rows {
					if err := w.Put(household.Key{Collection: col, Parts: row.Parts}, row.Value); err != nil {
						return err
					}
				}
			}
			return nil
		})
	}); err != nil {
		t.Fatalf("mirror sqlite->memory: %v", err)
	}
	memRes, err := hMem.EvaluateBaselinePlan(ctx, EvaluateBaselinePlanRequest{
		AsOf:                   "2026-06-30",
		IncludeForecastReceipt: true,
	})
	if err != nil {
		t.Fatalf("Memory EvaluateBaselinePlan: %v", err)
	}
	if memRes.Receipt.IntegrityDigest != withRec1.Receipt.IntegrityDigest {
		t.Fatalf("memory vs sqlite integrityDigest mismatch: %s != %s", memRes.Receipt.IntegrityDigest, withRec1.Receipt.IntegrityDigest)
	}
	if memRes.Receipt.AssumptionsDigest != withRec1.Receipt.AssumptionsDigest {
		t.Fatalf("memory vs sqlite assumptionsDigest mismatch: %s != %s", memRes.Receipt.AssumptionsDigest, withRec1.Receipt.AssumptionsDigest)
	}
	if memRes.Receipt.ObservationsDigest != withRec1.Receipt.ObservationsDigest {
		t.Fatalf("memory vs sqlite observationsDigest mismatch: %s != %s", memRes.Receipt.ObservationsDigest, withRec1.Receipt.ObservationsDigest)
	}
	if memRes.Receipt.HouseholdStateDigest != withRec1.Receipt.HouseholdStateDigest {
		t.Fatalf("memory vs sqlite householdStateDigest mismatch: %s != %s", memRes.Receipt.HouseholdStateDigest, withRec1.Receipt.HouseholdStateDigest)
	}
	if memRes.Receipt.ForecastReceipt == nil || memRes.Receipt.ForecastReceipt.IntegrityDigest != withRec1.Receipt.ForecastReceipt.IntegrityDigest {
		t.Fatalf("memory vs sqlite forecastReceipt integrityDigest mismatch")
	}

	// Recording a newer valuation after 2026-06-30 must NOT leak into a historical
	// 2026-06-30 evaluation's observed balance sheet or forecastReceipt.
	invRev, err := h.InvestmentAccount(ctx, "brok-main")
	if err != nil {
		t.Fatalf("InvestmentAccount: %v", err)
	}
	if _, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{
		Account: InvestmentAccount{
			ID:          "brok-main",
			Name:        "Main Brokerage",
			Owners:      []string{"pat"},
			Institution: "Vanguard",
			Kind:        "brokerage",
			AsOf:        "2026-07-31",
			Balance:     KnownBalance(USDFromCents(25_000_000)),
		},
		Revision: invRev.Revision,
	}); err != nil {
		t.Fatalf("SaveInvestmentAccount(future): %v", err)
	}
	histRes, err := h.EvaluateBaselinePlan(ctx, EvaluateBaselinePlanRequest{
		AsOf:                   "2026-06-30",
		IncludeForecastReceipt: true,
	})
	if err != nil {
		t.Fatalf("EvaluateBaselinePlan(historical after future write): %v", err)
	}
	if histRes.ObservedBalanceSheet.Investments.KnownTotal.Cents() != 10_000_000 {
		t.Fatalf("historical investments = %s, want $100,000.00 (no future leakage)", histRes.ObservedBalanceSheet.Investments.KnownTotal)
	}
	if histRes.Receipt.ForecastReceipt == nil {
		t.Fatalf("expected non-nil historical forecastReceipt")
	}
	for _, src := range histRes.Receipt.ForecastReceipt.AccountSources {
		if src.AsOf > "2026-06-30" {
			t.Fatalf("future statement %s leaked into 2026-06-30 forecastReceipt", src.AsOf)
		}
	}
	if _, err := ReplayForecast(ctx, *histRes.Receipt.ForecastReceipt); err != nil {
		t.Fatalf("ReplayForecast(historical): %v", err)
	}
}

func TestBaselinePlanArchiveAndEvaluateRequestValidation(t *testing.T) {
	ctx := context.Background()
	h := openBaselineTestHousehold(t, "memory")

	// Strict JSON rejection on EvaluateBaselinePlanRequest and ArchiveBaselinePlanRequest.
	for _, raw := range []string{
		`{"asOf":"2026-06-30","unknownField":1}`,
		`{"asOf":"2026-06-30","planId":null}`,
		`{"asOf":"not-a-date"}`,
		`{"asOf":"1899-12-31"}`,
	} {
		var req EvaluateBaselinePlanRequest
		if err := json.Unmarshal([]byte(raw), &req); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("EvaluateBaselinePlanRequest(%s) err = %v, want ErrInvalidInput", raw, err)
		}
	}
	var archReq ArchiveBaselinePlanRequest
	if err := json.Unmarshal([]byte(`{"id":"default","effectiveAt":"2026-06-30","expectedRevision":"1","extra":true}`), &archReq); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("ArchiveBaselinePlanRequest unknown field err = %v, want ErrInvalidInput", err)
	}

	// Archive missing plan -> ErrNotFound.
	if _, err := h.ArchiveBaselinePlan(ctx, ArchiveBaselinePlanRequest{
		ID:               "missing-plan",
		EffectiveAt:      "2026-06-30",
		ExpectedRevision: "1",
	}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("ArchiveBaselinePlan(missing) err = %v, want ErrNotFound", err)
	}

	// Archive with stale expectedRevision -> ErrRevisionConflict.
	env1, err := h.SaveBaselinePlan(ctx, SaveBaselinePlanRequest{
		Payload:     sampleBaselinePlanPayload("default"),
		EffectiveAt: "2026-05-01",
	})
	if err != nil {
		t.Fatalf("SaveBaselinePlan: %v", err)
	}
	if _, err := h.ArchiveBaselinePlan(ctx, ArchiveBaselinePlanRequest{
		ID:               "default",
		EffectiveAt:      "2026-06-30",
		ExpectedRevision: "2",
	}); !errors.Is(err, ErrRevisionConflict) {
		t.Fatalf("ArchiveBaselinePlan(stale) err = %v, want ErrRevisionConflict", err)
	}

	// Archive with matching revision succeeds; second archive returns ErrNotFound.
	if _, err := h.ArchiveBaselinePlan(ctx, ArchiveBaselinePlanRequest{
		ID:               "default",
		EffectiveAt:      "2026-06-30",
		ExpectedRevision: env1.Revision,
	}); err != nil {
		t.Fatalf("ArchiveBaselinePlan: %v", err)
	}
	if _, err := h.ArchiveBaselinePlan(ctx, ArchiveBaselinePlanRequest{
		ID:               "default",
		EffectiveAt:      "2026-07-01",
		ExpectedRevision: "2",
	}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("ArchiveBaselinePlan(already archived) err = %v, want ErrNotFound", err)
	}
}
