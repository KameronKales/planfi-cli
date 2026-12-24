package planning

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"
)

func findGoalItem(t *testing.T, items []GoalFeasibilityItem, goalID string) GoalFeasibilityItem {
	t.Helper()
	for _, item := range items {
		if item.GoalID == goalID {
			return item
		}
	}
	t.Fatalf("goal %q not found in result", goalID)
	return GoalFeasibilityItem{}
}

func findGoalShift(t *testing.T, shifts []GoalFeasibilityShift, goalID string) GoalFeasibilityShift {
	t.Helper()
	for _, s := range shifts {
		if s.GoalID == goalID {
			return s
		}
	}
	t.Fatalf("shift for goal %q not found", goalID)
	return GoalFeasibilityShift{}
}

func findGoalConflict(conflicts []GoalConflict, kind GoalConflictKind, resourceKey string) (GoalConflict, bool) {
	for _, c := range conflicts {
		if c.Kind == kind && (resourceKey == "" || c.ResourceKey == resourceKey) {
			return c, true
		}
	}
	return GoalConflict{}, false
}

func assertKnownCents(t *testing.T, label string, bal Balance, wantCents int64) {
	t.Helper()
	v, ok := bal.Value()
	if !ok {
		t.Fatalf("%s: got unknown balance, want %s (%d cents)", label, USDFromCents(wantCents), wantCents)
	}
	if v.Cents() != wantCents {
		t.Fatalf("%s: got %s (%d cents), want %s (%d cents)", label, v, v.Cents(), USDFromCents(wantCents), wantCents)
	}
}

func assertGoalUnknownBalance(t *testing.T, label string, bal Balance) {
	t.Helper()
	if v, ok := bal.Value(); ok {
		t.Fatalf("%s: got known balance %s, want unknown", label, v)
	}
}

type seededCase1Revs struct {
	cashRev    Revision
	inv401kRev Revision
}

// seedGoalFeasibilityCase1Household creates the exact synthetic competing-goals
// household from C10 Section 4 Worked Case 1 (asOf 2026-06-30).
func seedGoalFeasibilityCase1Household(t *testing.T, h *Household) seededCase1Revs {
	t.Helper()
	ctx := context.Background()

	// Entities: pat, sam, child-maya.
	for _, ent := range []HouseholdEntity{
		{ID: "pat", Kind: HouseholdEntityPerson, DisplayName: "Pat"},
		{ID: "sam", Kind: HouseholdEntityPerson, DisplayName: "Sam"},
		{ID: "child-maya", Kind: HouseholdEntityPerson, DisplayName: "Maya"},
	} {
		if _, err := h.SaveHouseholdEntity(ctx, SaveHouseholdEntityRequest{
			Payload:     ent,
			EffectiveAt: "2026-01-01",
		}); err != nil {
			t.Fatalf("SaveHouseholdEntity(%s): %v", ent.ID, err)
		}
	}

	// Observed household cash: $25,000.00.
	cashRev, err := h.SetOpeningCash(ctx, "2026-06-30", USDFromCents(2_500_000), "")
	if err != nil {
		t.Fatalf("SetOpeningCash: %v", err)
	}

	// Observed investment accounts: brok-joint ($100k), edu-529-maya ($30k), 401k-pat ($200k).
	var inv401kRev Revision
	for _, acct := range []InvestmentAccount{
		{
			ID: "brok-joint", Name: "Joint Brokerage", Owners: []string{"pat", "sam"}, Institution: "Vanguard", Kind: "brokerage", AsOf: "2026-06-30",
			Balance: KnownBalance(USDFromCents(10_000_000)),
		},
		{
			ID: "edu-529-maya", Name: "Maya 529 Plan", Owners: []string{"pat"}, Institution: "Vanguard", Kind: "529", AsOf: "2026-06-30",
			Balance: KnownBalance(USDFromCents(3_000_000)),
		},
		{
			ID: "401k-pat", Name: "Pat 401(k)", Owners: []string{"pat"}, Institution: "Vanguard", Kind: "401k", AsOf: "2026-06-30",
			Balance: KnownBalance(USDFromCents(20_000_000)),
		},
	} {
		d, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{Account: acct})
		if err != nil {
			t.Fatalf("SaveInvestmentAccount(%s): %v", acct.ID, err)
		}
		if acct.ID == "401k-pat" {
			inv401kRev = d.Revision
		}
	}

	// 4 Competing Goals in Worked Case 1.
	goals := []HouseholdGoal{
		{
			ID:                "goal-emergency",
			Name:              "Emergency Reserve",
			Category:          GoalCategoryEmergencyReserve,
			Status:            GoalStatusActive,
			Priority:          GoalPriorityEssential,
			PriorityRank:      1,
			Cadence:           GoalCadenceOneTime,
			TargetAmount:      KnownBalance(USDFromCents(3_000_000)),
			TargetAmountBasis: GoalTargetBasisNominal,
			Flexibility: GoalFlexibility{
				AmountFlexibility: GoalAmountFlexibilityFixed,
				TimingFlexibility: GoalTimingFlexibilityFixed,
			},
			OwnerEntityIDs: []string{"pat", "sam"},
			FundingSources: []GoalFundingSource{
				{
					SourceKind:                 GoalFundingSourceBudgetCash,
					SourceRef:                  HouseholdGoalBudgetCashRef,
					AllocationBps:              10000,
					PlannedMonthlyContribution: baselineUSDPtr(0),
				},
			},
		},
		{
			ID:                "goal-retirement",
			Name:              "Core Retirement Nest Egg",
			Category:          GoalCategoryRetirement,
			Status:            GoalStatusActive,
			Priority:          GoalPriorityEssential,
			PriorityRank:      2,
			Cadence:           GoalCadenceOneTime,
			TargetAmount:      KnownBalance(USDFromCents(60_000_000)),
			TargetAmountBasis: GoalTargetBasisNominal,
			TargetDate:        "2036-06-30",
			Flexibility: GoalFlexibility{
				AmountFlexibility: GoalAmountFlexibilityFixed,
				TimingFlexibility: GoalTimingFlexibilityFlexibleYears,
				MaxDelayMonths:    24,
			},
			OwnerEntityIDs: []string{"pat", "sam"},
			FundingSources: []GoalFundingSource{
				{
					SourceKind:                 GoalFundingSourceInvestmentAccount,
					SourceRef:                  "401k-pat",
					AllocationBps:              10000,
					PlannedMonthlyContribution: baselineUSDPtr(150_000),
				},
			},
		},
		{
			ID:                "goal-education",
			Name:              "Maya College Fund",
			Category:          GoalCategoryEducation,
			Status:            GoalStatusActive,
			Priority:          GoalPriorityImportant,
			PriorityRank:      1,
			Cadence:           GoalCadenceOneTime,
			TargetAmount:      KnownBalance(USDFromCents(11_500_000)),
			TargetAmountBasis: GoalTargetBasisNominal,
			TargetDate:        "2031-06-30",
			Flexibility: GoalFlexibility{
				AmountFlexibility:   GoalAmountFlexibilityFlexible,
				MinAcceptableAmount: baselineUSDPtr(10_500_000),
				TimingFlexibility:   GoalTimingFlexibilityFixed,
			},
			OwnerEntityIDs:       []string{"pat", "sam"},
			BeneficiaryEntityIDs: []string{"child-maya"},
			FundingSources: []GoalFundingSource{
				{
					SourceKind:                 GoalFundingSourceInvestmentAccount,
					SourceRef:                  "edu-529-maya",
					AllocationBps:              10000,
					PlannedMonthlyContribution: baselineUSDPtr(20_000),
				},
				{
					SourceKind:                 GoalFundingSourceInvestmentAccount,
					SourceRef:                  "brok-joint",
					AllocationBps:              4000,
					PlannedMonthlyContribution: baselineUSDPtr(0),
				},
			},
		},
		{
			ID:                "goal-home-down-payment",
			Name:              "Home Down Payment",
			Category:          GoalCategoryHomePurchase,
			Status:            GoalStatusActive,
			Priority:          GoalPriorityImportant,
			PriorityRank:      2,
			Cadence:           GoalCadenceOneTime,
			TargetAmount:      KnownBalance(USDFromCents(12_000_000)),
			TargetAmountBasis: GoalTargetBasisNominal,
			TargetDate:        "2028-06-30",
			Flexibility: GoalFlexibility{
				AmountFlexibility: GoalAmountFlexibilityFixed,
				TimingFlexibility: GoalTimingFlexibilityFlexibleMonths,
				MaxDelayMonths:    12,
			},
			OwnerEntityIDs: []string{"pat", "sam"},
			FundingSources: []GoalFundingSource{
				{
					SourceKind:                 GoalFundingSourceInvestmentAccount,
					SourceRef:                  "brok-joint",
					AllocationBps:              8000,
					PlannedMonthlyContribution: baselineUSDPtr(180_000),
				},
			},
		},
	}
	for _, g := range goals {
		if _, err := h.SaveHouseholdGoal(ctx, SaveHouseholdGoalRequest{
			Payload:     g,
			EffectiveAt: "2026-05-01",
		}); err != nil {
			t.Fatalf("SaveHouseholdGoal(%s): %v", g.ID, err)
		}
	}

	// Maintained baseline plan "default".
	if _, err := h.SaveBaselinePlan(ctx, SaveBaselinePlanRequest{
		Payload:     sampleBaselinePlanPayload("default"),
		EffectiveAt: "2026-05-01",
	}); err != nil {
		t.Fatalf("SaveBaselinePlan(default): %v", err)
	}
	return seededCase1Revs{cashRev: cashRev, inv401kRev: inv401kRev}
}

func TestGoalFeasibilityTypesStrictJSON(t *testing.T) {
	t.Parallel()

	t.Run("decodes valid request and canonicalizes sorted IDs", func(t *testing.T) {
		raw := `{
			"asOf": "2026-06-30",
			"planId": "default",
			"goalIds": ["goal-retirement", "goal-emergency"],
			"includeLifeEventIds": ["ev-b", "ev-a"],
			"hypotheticalLifeEventIds": ["ev-z", "ev-m"],
			"assumptionSensitivity": {
				"returnDeltaBps": -200,
				"inflationDeltaBps": 50,
				"monthlySavingsDelta": {"status": "known", "value": {"currency": "USD", "amount": "-250.00"}}
			}
		}`
		var req EvaluateGoalFeasibilityRequest
		if err := json.Unmarshal([]byte(raw), &req); err != nil {
			t.Fatalf("Unmarshal valid request: %v", err)
		}
		if !slices.Equal(req.GoalIDs, []string{"goal-emergency", "goal-retirement"}) {
			t.Fatalf("goalIds = %v, want sorted", req.GoalIDs)
		}
		if !slices.Equal(req.IncludeLifeEventIDs, []string{"ev-a", "ev-b"}) {
			t.Fatalf("includeLifeEventIds = %v, want sorted", req.IncludeLifeEventIDs)
		}
		if !slices.Equal(req.HypotheticalLifeEventIDs, []string{"ev-m", "ev-z"}) {
			t.Fatalf("hypotheticalLifeEventIds = %v, want sorted", req.HypotheticalLifeEventIDs)
		}
		if req.AssumptionSensitivity == nil || *req.AssumptionSensitivity.ReturnDeltaBps != -200 || *req.AssumptionSensitivity.InflationDeltaBps != 50 {
			t.Fatalf("unexpected assumptionSensitivity: %+v", req.AssumptionSensitivity)
		}
		assertKnownCents(t, "monthlySavingsDelta", *req.AssumptionSensitivity.MonthlySavingsDelta, -25_000)
	})

	t.Run("rejects unknown fields, duplicates, blanks, and out-of-range sensitivity", func(t *testing.T) {
		cases := []struct {
			name string
			raw  string
		}{
			{name: "unknown top-level field", raw: `{"asOf":"2026-06-30","extra":true}`},
			{name: "missing asOf", raw: `{}`},
			{name: "invalid asOf date", raw: `{"asOf":"2026-02-30"}`},
			{name: "blank planId", raw: `{"asOf":"2026-06-30","planId":"   "}`},
			{name: "duplicate goalIds", raw: `{"asOf":"2026-06-30","goalIds":["g1","g1"]}`},
			{name: "duplicate hypotheticalLifeEventIds", raw: `{"asOf":"2026-06-30","hypotheticalLifeEventIds":["ev1","ev1"]}`},
			{name: "unknown sensitivity field", raw: `{"asOf":"2026-06-30","assumptionSensitivity":{"bad":1}}`},
			{name: "returnDeltaBps out of range", raw: `{"asOf":"2026-06-30","assumptionSensitivity":{"returnDeltaBps":-5001}}`},
			{name: "inflationDeltaBps out of range", raw: `{"asOf":"2026-06-30","assumptionSensitivity":{"inflationDeltaBps":2501}}`},
			{name: "unknown monthlySavingsDelta", raw: `{"asOf":"2026-06-30","assumptionSensitivity":{"monthlySavingsDelta":{"status":"unknown"}}}`},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				var req EvaluateGoalFeasibilityRequest
				if err := json.Unmarshal([]byte(tc.raw), &req); !errors.Is(err, ErrInvalidInput) {
					t.Fatalf("err = %v, want ErrInvalidInput", err)
				}
			})
		}
	})
}

func TestGoalFeasibilityWorkedCases1And1A(t *testing.T) {
	ctx := context.Background()
	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			h := openBaselineTestHousehold(t, backend)
			revs := seedGoalFeasibilityCase1Household(t, h)

			res, err := h.EvaluateGoalFeasibility(ctx, EvaluateGoalFeasibilityRequest{
				AsOf: "2026-06-30",
			})
			if err != nil {
				t.Fatalf("EvaluateGoalFeasibility(Case 1): %v", err)
			}

			if res.PlanID != "default" || res.PlanRevision != "1" {
				t.Fatalf("plan = (%q, %q), want (default, 1)", res.PlanID, res.PlanRevision)
			}
			if res.Completeness != BaselineCompletenessComplete || len(res.MissingInputs) != 0 {
				t.Fatalf("completeness=%q missing=%v, want complete/empty", res.Completeness, res.MissingInputs)
			}
			if res.BaselineSummary.AssumptionsStale {
				t.Fatal("expected assumptionsStale=false on 2026-06-30")
			}

			// Household capacity totals (Case 1).
			assertKnownCents(t, "availableMonthlySavingsCapacity", res.BaselineSummary.AvailableMonthlySavingsCapacity, 400_000)
			if res.BaselineSummary.TotalPlannedMonthly.Cents() != 350_000 {
				t.Fatalf("totalPlannedMonthly = %s, want 3500.00", res.BaselineSummary.TotalPlannedMonthly)
			}
			if res.BaselineSummary.TotalRequiredMonthly.Cents() != 385_422 {
				t.Fatalf("totalRequiredMonthly = %s, want 3854.22", res.BaselineSummary.TotalRequiredMonthly)
			}
			assertKnownCents(t, "monthlyCapacityShortfall", res.BaselineSummary.MonthlyCapacityShortfall, 0)

			// Priority ordering check.
			gotOrder := make([]string, len(res.Goals))
			for i, g := range res.Goals {
				gotOrder[i] = g.GoalID
			}
			wantOrder := []string{"goal-emergency", "goal-retirement", "goal-education", "goal-home-down-payment"}
			if !slices.Equal(gotOrder, wantOrder) {
				t.Fatalf("goal order = %v, want %v", gotOrder, wantOrder)
			}

			// 1. goal-emergency.
			emerg := res.Goals[0]
			if emerg.Status != GoalFeasibilityStatusShortfall {
				t.Fatalf("goal-emergency status = %q, want shortfall", emerg.Status)
			}
			if emerg.MonthsToTarget == nil || *emerg.MonthsToTarget != 0 {
				t.Fatalf("goal-emergency monthsToTarget = %v, want 0", emerg.MonthsToTarget)
			}
			assertKnownCents(t, "emerg.nominalTarget", emerg.NominalTarget, 3_000_000)
			assertKnownCents(t, "emerg.currentFunded", emerg.CurrentFunded, 2_500_000)
			assertKnownCents(t, "emerg.projectedFunded", emerg.ProjectedFunded, 2_500_000)
			assertKnownCents(t, "emerg.expectedShortfall", emerg.ExpectedShortfall, 500_000)
			assertKnownCents(t, "emerg.requiredImmediateLumpSum", emerg.RequiredImmediateLumpSum, 500_000)
			assertGoalUnknownBalance(t, "emerg.requiredIncrementalMonthly", emerg.RequiredIncrementalMonthly)

			// 2. goal-retirement.
			ret := res.Goals[1]
			if ret.Status != GoalFeasibilityStatusOnTrack {
				t.Fatalf("goal-retirement status = %q, want on_track", ret.Status)
			}
			if ret.MonthsToTarget == nil || *ret.MonthsToTarget != 120 {
				t.Fatalf("goal-retirement monthsToTarget = %v, want 120", ret.MonthsToTarget)
			}
			assertKnownCents(t, "ret.currentFunded", ret.CurrentFunded, 20_000_000)
			assertKnownCents(t, "ret.projectedFunded", ret.ProjectedFunded, 60_969_839)
			assertKnownCents(t, "ret.expectedShortfall", ret.ExpectedShortfall, 0)
			assertKnownCents(t, "ret.requiredIncrementalMonthly", ret.RequiredIncrementalMonthly, 0)

			// 3. goal-education.
			edu := res.Goals[2]
			if edu.Status != GoalFeasibilityStatusAtRisk {
				t.Fatalf("goal-education status = %q, want at_risk", edu.Status)
			}
			assertKnownCents(t, "edu.currentFunded", edu.CurrentFunded, 7_000_000)
			assertKnownCents(t, "edu.projectedFunded", edu.ProjectedFunded, 10_837_356)
			assertKnownCents(t, "edu.expectedShortfall", edu.ExpectedShortfall, 662_644)
			assertKnownCents(t, "edu.requiredIncrementalMonthly", edu.RequiredIncrementalMonthly, 9_498)
			if !edu.ResolutionOptions.MeetsMinAcceptableAmount || !edu.ResolutionOptions.CanCloseWithSpareCapacity {
				t.Fatalf("edu resolution options = %+v, want MeetsMinAcceptableAmount=true & CanCloseWithSpareCapacity=true", edu.ResolutionOptions)
			}
			assertKnownCents(t, "edu.allocatedSpareCapacity", edu.ResolutionOptions.AllocatedSpareCapacityMonthly, 9_498)
			if len(edu.SourceProjections) != 2 {
				t.Fatalf("edu sourceProjections len = %d, want 2", len(edu.SourceProjections))
			}
			// Canonical fundingSources order: brok-joint, edu-529-maya.
			if edu.SourceProjections[0].SourceRef != "brok-joint" || edu.SourceProjections[0].EndingBalance.Cents() != 5_395_402 {
				t.Fatalf("edu brok projection = %+v, want 53954.02", edu.SourceProjections[0])
			}
			if edu.SourceProjections[1].SourceRef != "edu-529-maya" || edu.SourceProjections[1].EndingBalance.Cents() != 5_441_954 {
				t.Fatalf("edu 529 projection = %+v, want 54419.54", edu.SourceProjections[1])
			}

			// 4. goal-home-down-payment (brok-joint capped 8000 -> 6000 bps).
			home := res.Goals[3]
			if home.Status != GoalFeasibilityStatusAtRisk {
				t.Fatalf("goal-home status = %q, want at_risk", home.Status)
			}
			if len(home.SourceProjections) != 1 || home.SourceProjections[0].RequestedAllocationBps != 8000 || home.SourceProjections[0].EffectiveAllocationBps != 6000 {
				t.Fatalf("home source cap = %+v, want requested 8000 -> effective 6000", home.SourceProjections)
			}
			assertKnownCents(t, "home.currentFunded", home.CurrentFunded, 6_000_000)
			assertKnownCents(t, "home.projectedFunded", home.ProjectedFunded, 11_340_708)
			assertKnownCents(t, "home.expectedShortfall", home.ExpectedShortfall, 659_292)
			assertKnownCents(t, "home.requiredIncrementalMonthly", home.RequiredIncrementalMonthly, 25_924)
			if home.ResolutionOptions.MinDelayMonthsToFund == nil || *home.ResolutionOptions.MinDelayMonthsToFund != 3 {
				t.Fatalf("home minDelayMonthsToFund = %v, want 3", home.ResolutionOptions.MinDelayMonthsToFund)
			}
			if !home.ResolutionOptions.CanCloseWithSpareCapacity {
				t.Fatalf("home CanCloseWithSpareCapacity = false, want true")
			}

			// Shared-source overallocation conflict, zero savings_capacity_deficit.
			ov, ok := findGoalConflict(res.Conflicts, GoalConflictOverallocatedFundingSource, "investment_account:brok-joint")
			if !ok {
				t.Fatalf("missing overallocated_funding_source conflict on brok-joint: %+v", res.Conflicts)
			}
			if ov.AllocatedBps != 12000 || ov.ExcessBps != 2000 {
				t.Fatalf("brok-joint conflict bps = (%d, %d), want (12000, 2000)", ov.AllocatedBps, ov.ExcessBps)
			}
			if !slices.Equal(ov.GoalIDs, []string{"goal-education", "goal-home-down-payment"}) {
				t.Fatalf("brok-joint conflict goalIds = %v", ov.GoalIDs)
			}
			if _, hasCapDef := findGoalConflict(res.Conflicts, GoalConflictSavingsCapacityDeficit, ""); hasCapDef {
				t.Fatalf("unexpected savings_capacity_deficit in Case 1: %+v", res.Conflicts)
			}

			// Worked Case 1A: Exact 1-cent boundary ($29,999.99 -> shortfall $0.01; $30,000.00 -> funded).
			cashRev2, err := h.SetOpeningCash(ctx, "2026-06-30", USDFromCents(2_999_999), revs.cashRev)
			if err != nil {
				t.Fatalf("SetOpeningCash(29999.99): %v", err)
			}
			res1aLow, err := h.EvaluateGoalFeasibility(ctx, EvaluateGoalFeasibilityRequest{AsOf: "2026-06-30"})
			if err != nil {
				t.Fatalf("EvaluateGoalFeasibility(Case 1A low): %v", err)
			}
			emergLow := findGoalItem(t, res1aLow.Goals, "goal-emergency")
			assertKnownCents(t, "1A low nominalTarget", emergLow.NominalTarget, 3_000_000)
			assertKnownCents(t, "1A low shortfall", emergLow.ExpectedShortfall, 1)
			assertKnownCents(t, "1A low lumpSum", emergLow.RequiredImmediateLumpSum, 1)
			if emergLow.Status != GoalFeasibilityStatusShortfall {
				t.Fatalf("1A low status = %q, want shortfall", emergLow.Status)
			}

			if _, err := h.SetOpeningCash(ctx, "2026-06-30", USDFromCents(3_000_000), cashRev2); err != nil {
				t.Fatalf("SetOpeningCash(30000.00): %v", err)
			}
			res1aExact, err := h.EvaluateGoalFeasibility(ctx, EvaluateGoalFeasibilityRequest{AsOf: "2026-06-30"})
			if err != nil {
				t.Fatalf("EvaluateGoalFeasibility(Case 1A exact): %v", err)
			}
			emergExact := findGoalItem(t, res1aExact.Goals, "goal-emergency")
			assertKnownCents(t, "1A exact nominalTarget", emergExact.NominalTarget, 3_000_000)
			assertKnownCents(t, "1A exact shortfall", emergExact.ExpectedShortfall, 0)
			assertKnownCents(t, "1A exact lumpSum", emergExact.RequiredImmediateLumpSum, 0)
			if emergExact.Status != GoalFeasibilityStatusFunded {
				t.Fatalf("1A exact status = %q, want funded", emergExact.Status)
			}
		})
	}
}

func TestGoalFeasibilityWorkedCases2And2B(t *testing.T) {
	ctx := context.Background()
	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			h := openBaselineTestHousehold(t, backend)
			_ = seedGoalFeasibilityCase1Household(t, h)

			incDelta := KnownBalance(USDFromCents(-300_000))
			expDelta := KnownBalance(USDFromCents(50_000))
			if _, err := h.SaveLifeEvent(ctx, SaveLifeEventRequest{
				Payload: HouseholdLifeEvent{
					ID:        "ev-parental-leave",
					Name:      "Six-Month Parental Leave",
					Kind:      LifeEventKindParentalLeave,
					Status:    LifeEventStatusHypothetical,
					EventDate: "2026-07-01",
					EndDate:   "2026-12-31",
					Impacts: LifeEventFinancialImpacts{
						MonthlyIncomeDelta:  &incDelta,
						MonthlyExpenseDelta: &expDelta,
						TaxTreatment:        LifeEventTaxNotApplicable,
					},
				},
				EffectiveAt: "2026-05-01",
			}); err != nil {
				t.Fatalf("SaveLifeEvent(ev-parental-leave): %v", err)
			}

			res, err := h.EvaluateGoalFeasibility(ctx, EvaluateGoalFeasibilityRequest{
				AsOf:                     "2026-06-30",
				HypotheticalLifeEventIDs: []string{"ev-parental-leave"},
			})
			if err != nil {
				t.Fatalf("EvaluateGoalFeasibility(Case 2): %v", err)
			}

			// Base evaluation must remain untouched (Case 1 numbers).
			baseRet := findGoalItem(t, res.Goals, "goal-retirement")
			assertKnownCents(t, "base ret projected", baseRet.ProjectedFunded, 60_969_839)
			if baseRet.Status != GoalFeasibilityStatusOnTrack {
				t.Fatalf("base ret status = %q, want on_track", baseRet.Status)
			}

			// Verify LifeEventImpact (Case 2 exact-cent figures).
			imp := res.LifeEventImpact
			if imp == nil {
				t.Fatal("expected non-nil LifeEventImpact")
			}
			if imp.Completeness != BaselineCompletenessComplete || len(imp.MissingInputs) != 0 {
				t.Fatalf("impact completeness=%q missing=%v, want complete/empty", imp.Completeness, imp.MissingInputs)
			}
			assertKnownCents(t, "capBefore", imp.MonthlyCapacityBefore, 400_000)
			assertKnownCents(t, "capAfter", imp.MonthlyCapacityAfter, 50_000)
			assertKnownCents(t, "capDelta", imp.MonthlyCapacityDelta, -350_000)
			assertKnownCents(t, "shortfallAfter", imp.MonthlyCapacityShortfallAfter, 300_000)

			capConflict, ok := findGoalConflict(imp.PostShockConflicts, GoalConflictSavingsCapacityDeficit, GoalConflictResourceSavingsCapacity)
			if !ok || capConflict.MonthlyCapacityShortfall == nil {
				t.Fatalf("missing savings_capacity_deficit in PostShockConflicts: %+v", imp.PostShockConflicts)
			}
			assertKnownCents(t, "shock conflict shortfall", *capConflict.MonthlyCapacityShortfall, 300_000)

			// 1. goal-emergency: invariant.
			sEmerg := findGoalShift(t, imp.GoalShifts, "goal-emergency")
			if sEmerg.StatusBefore != GoalFeasibilityStatusShortfall || sEmerg.StatusAfter != GoalFeasibilityStatusShortfall {
				t.Fatalf("emerg shift status = %q -> %q, want shortfall -> shortfall", sEmerg.StatusBefore, sEmerg.StatusAfter)
			}
			assertKnownCents(t, "emerg shortfall delta", sEmerg.ShortfallDelta, 0)

			// 2. goal-retirement: $598,970.48, shortfall $1,029.52, deltaC $6.29, on_track -> at_risk, +1m delay.
			postRet := findGoalItem(t, imp.PostShockGoals, "goal-retirement")
			assertKnownCents(t, "post ret projected", postRet.ProjectedFunded, 59_897_048)
			assertKnownCents(t, "post ret shortfall", postRet.ExpectedShortfall, 102_952)
			assertKnownCents(t, "post ret deltaC", postRet.RequiredIncrementalMonthly, 629)
			if postRet.Status != GoalFeasibilityStatusAtRisk {
				t.Fatalf("post ret status = %q, want at_risk", postRet.Status)
			}
			if postRet.ResolutionOptions.MinDelayMonthsToFund == nil || *postRet.ResolutionOptions.MinDelayMonthsToFund != 1 {
				t.Fatalf("post ret minDelay = %v, want 1", postRet.ResolutionOptions.MinDelayMonthsToFund)
			}
			sRet := findGoalShift(t, imp.GoalShifts, "goal-retirement")
			if sRet.StatusBefore != GoalFeasibilityStatusOnTrack || sRet.StatusAfter != GoalFeasibilityStatusAtRisk {
				t.Fatalf("ret shift status = %q -> %q", sRet.StatusBefore, sRet.StatusAfter)
			}
			assertKnownCents(t, "ret shortfall delta", sRet.ShortfallDelta, 102_952)
			assertKnownCents(t, "ret deltaC delta", sRet.RequiredIncrementalMonthlyDelta, 629)

			// 3. goal-education: $106,782.84 (529=$52,828.82, brok=$53,954.02), shortfall $8,217.16 (+$1,590.72), deltaC $117.78 (+$22.80).
			postEdu := findGoalItem(t, imp.PostShockGoals, "goal-education")
			assertKnownCents(t, "post edu projected", postEdu.ProjectedFunded, 10_678_284)
			assertKnownCents(t, "post edu shortfall", postEdu.ExpectedShortfall, 821_716)
			assertKnownCents(t, "post edu deltaC", postEdu.RequiredIncrementalMonthly, 11_778)
			if postEdu.Status != GoalFeasibilityStatusAtRisk {
				t.Fatalf("post edu status = %q, want at_risk", postEdu.Status)
			}
			if postEdu.SourceProjections[0].EndingBalance.Cents() != 5_395_402 || postEdu.SourceProjections[1].EndingBalance.Cents() != 5_282_882 {
				t.Fatalf("post edu sources = %+v, want brok=53954.02 529=52828.82", postEdu.SourceProjections)
			}
			sEdu := findGoalShift(t, imp.GoalShifts, "goal-education")
			assertKnownCents(t, "edu shortfall delta", sEdu.ShortfallDelta, 159_072)
			assertKnownCents(t, "edu deltaC delta", sEdu.RequiredIncrementalMonthlyDelta, 2_280)

			// 4. goal-home-down-payment: $101,444.00, shortfall $18,556.00 (+$11,963.08), deltaC $729.64 (+$470.40), +8m delay.
			postHome := findGoalItem(t, imp.PostShockGoals, "goal-home-down-payment")
			assertKnownCents(t, "post home projected", postHome.ProjectedFunded, 10_144_400)
			assertKnownCents(t, "post home shortfall", postHome.ExpectedShortfall, 1_855_600)
			assertKnownCents(t, "post home deltaC", postHome.RequiredIncrementalMonthly, 72_964)
			if postHome.Status != GoalFeasibilityStatusAtRisk {
				t.Fatalf("post home status = %q, want at_risk", postHome.Status)
			}
			if postHome.ResolutionOptions.MinDelayMonthsToFund == nil || *postHome.ResolutionOptions.MinDelayMonthsToFund != 8 {
				t.Fatalf("post home minDelay = %v, want 8", postHome.ResolutionOptions.MinDelayMonthsToFund)
			}
			sHome := findGoalShift(t, imp.GoalShifts, "goal-home-down-payment")
			assertKnownCents(t, "home shortfall delta", sHome.ShortfallDelta, 1_196_308)
			assertKnownCents(t, "home deltaC delta", sHome.RequiredIncrementalMonthlyDelta, 47_040)

			// Worked Case 2B: property_sale with capital_gain & nil oneTimeTaxImpact -> non-fabrication.
			saleCash := KnownBalance(USDFromCents(8_000_000))
			if _, err := h.SaveLifeEvent(ctx, SaveLifeEventRequest{
				Payload: HouseholdLifeEvent{
					ID:        "ev-prop-sale",
					Name:      "Sell Rental Condo",
					Kind:      LifeEventKindPropertySale,
					Status:    LifeEventStatusHypothetical,
					EventDate: "2027-06-30",
					Impacts: LifeEventFinancialImpacts{
						OneTimeCashFlow: &saleCash,
						TaxTreatment:    LifeEventTaxCapitalGain,
					},
				},
				EffectiveAt: "2026-05-01",
			}); err != nil {
				t.Fatalf("SaveLifeEvent(ev-prop-sale): %v", err)
			}

			res2B, err := h.EvaluateGoalFeasibility(ctx, EvaluateGoalFeasibilityRequest{
				AsOf:                     "2026-06-30",
				HypotheticalLifeEventIDs: []string{"ev-prop-sale"},
			})
			if err != nil {
				t.Fatalf("EvaluateGoalFeasibility(Case 2B): %v", err)
			}
			if res2B.Completeness != BaselineCompletenessPartial {
				t.Fatalf("Case 2B completeness = %q, want partial", res2B.Completeness)
			}
			if !slices.Contains(res2B.MissingInputs, "life_event_tax_impact:ev-prop-sale") {
				t.Fatalf("Case 2B missingInputs = %v, want life_event_tax_impact:ev-prop-sale", res2B.MissingInputs)
			}
			if res2B.LifeEventImpact == nil || res2B.LifeEventImpact.Completeness != BaselineCompletenessPartial || !slices.Contains(res2B.LifeEventImpact.MissingInputs, "life_event_tax_impact:ev-prop-sale") {
				t.Fatalf("Case 2B lifeEventImpact missing tax non-fabrication: %+v", res2B.LifeEventImpact)
			}
		})
	}
}

func TestGoalFeasibilityWorkedCases3A3B3C(t *testing.T) {
	ctx := context.Background()
	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			h := openBaselineTestHousehold(t, backend)
			revs := seedGoalFeasibilityCase1Household(t, h)

			// Worked Case 3A: Return sensitivity -200 bps (600 -> 400 bps).
			res3A, err := h.EvaluateGoalFeasibility(ctx, EvaluateGoalFeasibilityRequest{
				AsOf: "2026-06-30",
				AssumptionSensitivity: &GoalSensitivitySpec{
					ReturnDeltaBps: baselineIntPtr(-200),
				},
			})
			if err != nil {
				t.Fatalf("EvaluateGoalFeasibility(Case 3A): %v", err)
			}
			sens := res3A.Sensitivity
			if sens == nil {
				t.Fatal("expected non-nil Sensitivity")
			}

			// goal-emergency: invariant.
			sEmerg := findGoalItem(t, sens.RevisedGoals, "goal-emergency")
			assertKnownCents(t, "3A emerg shortfall", sEmerg.ExpectedShortfall, 500_000)
			if sEmerg.Status != GoalFeasibilityStatusShortfall {
				t.Fatalf("3A emerg status = %q, want shortfall", sEmerg.Status)
			}

			// goal-retirement: $519,041.25, shortfall $80,958.75, deltaC $549.81, +24m < $600k -> flips on_track -> shortfall.
			sRet := findGoalItem(t, sens.RevisedGoals, "goal-retirement")
			assertKnownCents(t, "3A ret projected", sRet.ProjectedFunded, 51_904_125)
			assertKnownCents(t, "3A ret shortfall", sRet.ExpectedShortfall, 8_095_875)
			assertKnownCents(t, "3A ret deltaC", sRet.RequiredIncrementalMonthly, 54_981)
			if sRet.ResolutionOptions.MinDelayMonthsToFund != nil {
				t.Fatalf("3A ret minDelay = %d, want nil (+24m only reaches $599,610.23 < $600,000.00)", *sRet.ResolutionOptions.MinDelayMonthsToFund)
			}
			if sRet.ResolutionOptions.CanCloseWithSpareCapacity {
				t.Fatal("3A ret CanCloseWithSpareCapacity = true, want false ($549.81 > $500.00)")
			}
			if sRet.Status != GoalFeasibilityStatusShortfall {
				t.Fatalf("3A ret status = %q, want shortfall", sRet.Status)
			}

			// goal-education: $98,729.54 (529=$49,889.68, brok=$48,839.86), shortfall $16,270.46 (+$9,644.02), deltaC $245.42 (+$150.44) -> flips at_risk -> shortfall.
			sEdu := findGoalItem(t, sens.RevisedGoals, "goal-education")
			assertKnownCents(t, "3A edu projected", sEdu.ProjectedFunded, 9_872_954)
			assertKnownCents(t, "3A edu shortfall", sEdu.ExpectedShortfall, 1_627_046)
			assertKnownCents(t, "3A edu deltaC", sEdu.RequiredIncrementalMonthly, 24_542)
			if sEdu.SourceProjections[0].EndingBalance.Cents() != 4_883_986 || sEdu.SourceProjections[1].EndingBalance.Cents() != 4_988_968 {
				t.Fatalf("3A edu sources = %+v, want brok=48839.86 529=49889.68", sEdu.SourceProjections)
			}
			if sEdu.ResolutionOptions.MeetsMinAcceptableAmount || sEdu.ResolutionOptions.CanCloseWithSpareCapacity {
				t.Fatalf("3A edu resolution options = %+v, want all false", sEdu.ResolutionOptions)
			}
			if sEdu.Status != GoalFeasibilityStatusShortfall {
				t.Fatalf("3A edu status = %q, want shortfall", sEdu.Status)
			}
			eduShift := findGoalShift(t, sens.GoalShifts, "goal-education")
			assertKnownCents(t, "3A edu shortfall delta", eduShift.ShortfallDelta, 964_402)
			assertKnownCents(t, "3A edu deltaC delta", eduShift.RequiredIncrementalMonthlyDelta, 15_044)

			// goal-home-down-payment: $109,885.81, shortfall $10,114.19 (+$3,521.27), deltaC $405.50 (+$146.26), stays at_risk via +5m delay.
			sHome := findGoalItem(t, sens.RevisedGoals, "goal-home-down-payment")
			assertKnownCents(t, "3A home projected", sHome.ProjectedFunded, 10_988_581)
			assertKnownCents(t, "3A home shortfall", sHome.ExpectedShortfall, 1_011_419)
			assertKnownCents(t, "3A home deltaC", sHome.RequiredIncrementalMonthly, 40_550)
			if sHome.ResolutionOptions.CanCloseWithSpareCapacity {
				t.Fatal("3A home CanCloseWithSpareCapacity = true, want false ($0 spare left)")
			}
			if sHome.ResolutionOptions.MinDelayMonthsToFund == nil || *sHome.ResolutionOptions.MinDelayMonthsToFund != 5 {
				t.Fatalf("3A home minDelay = %v, want 5", sHome.ResolutionOptions.MinDelayMonthsToFund)
			}
			if sHome.Status != GoalFeasibilityStatusAtRisk {
				t.Fatalf("3A home status = %q, want at_risk", sHome.Status)
			}
			homeShift := findGoalShift(t, sens.GoalShifts, "goal-home-down-payment")
			assertKnownCents(t, "3A home shortfall delta", homeShift.ShortfallDelta, 352_127)
			assertKnownCents(t, "3A home deltaC delta", homeShift.RequiredIncrementalMonthlyDelta, 14_626)

			// Household capacity deficit: $4,700.73 > $4,000.00 -> $700.73/mo deficit.
			if sens.TotalRequiredMonthlyAfter.Cents() != 470_073 {
				t.Fatalf("3A totalRequiredMonthlyAfter = %s, want 4700.73", sens.TotalRequiredMonthlyAfter)
			}
			assertKnownCents(t, "3A monthlyCapacityShortfallAfter", sens.MonthlyCapacityShortfallAfter, 70_073)
			defConflict, ok := findGoalConflict(sens.RevisedConflicts, GoalConflictSavingsCapacityDeficit, GoalConflictResourceSavingsCapacity)
			if !ok || defConflict.MonthlyCapacityShortfall == nil {
				t.Fatalf("3A missing savings_capacity_deficit conflict: %+v", sens.RevisedConflicts)
			}
			assertKnownCents(t, "3A conflict shortfall", *defConflict.MonthlyCapacityShortfall, 70_073)

			// Worked Case 3B: Observation refresh without mutating assumptions.
			digestBefore := res3A.BaselineSummary.AssumptionsDigest
			if digestBefore == "" {
				t.Fatal("expected non-empty assumptionsDigest")
			}
			if _, err := h.SetOpeningCash(ctx, "2026-06-30", USDFromCents(3_000_000), revs.cashRev); err != nil {
				t.Fatalf("refresh cash: %v", err)
			}
			if _, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{
				Account: InvestmentAccount{
					ID: "401k-pat", Name: "Pat 401(k)", Owners: []string{"pat"}, Institution: "Vanguard", Kind: "401k", AsOf: "2026-06-30",
					Balance: KnownBalance(USDFromCents(21_500_000)),
				},
				Revision: revs.inv401kRev,
			}); err != nil {
				t.Fatalf("refresh 401k-pat: %v", err)
			}
			res3B, err := h.EvaluateGoalFeasibility(ctx, EvaluateGoalFeasibilityRequest{AsOf: "2026-06-30"})
			if err != nil {
				t.Fatalf("EvaluateGoalFeasibility(Case 3B): %v", err)
			}
			if res3B.PlanRevision != "1" {
				t.Fatalf("3B planRevision = %q, want 1", res3B.PlanRevision)
			}
			if res3B.BaselineSummary.AssumptionsDigest != digestBefore {
				t.Fatalf("3B assumptionsDigest drifted: %q != %q", res3B.BaselineSummary.AssumptionsDigest, digestBefore)
			}
			ret3B := findGoalItem(t, res3B.Goals, "goal-retirement")
			assertKnownCents(t, "3B ret projected", ret3B.ProjectedFunded, 63_698_936)
			emerg3B := findGoalItem(t, res3B.Goals, "goal-emergency")
			if emerg3B.Status != GoalFeasibilityStatusFunded {
				t.Fatalf("3B emerg status = %q, want funded", emerg3B.Status)
			}

			// Worked Case 3C: Staleness boundary (180 fresh vs 181 stale), real_today inflation ($113,300.10), and missing inputs.
			resFresh, err := h.EvaluateGoalFeasibility(ctx, EvaluateGoalFeasibilityRequest{AsOf: "2026-10-28"})
			if err != nil {
				t.Fatalf("3C fresh(180d): %v", err)
			}
			if resFresh.BaselineSummary.AssumptionsStale {
				t.Fatal("expected assumptionsStale=false at exact 180-day boundary 2026-10-28")
			}
			resStale, err := h.EvaluateGoalFeasibility(ctx, EvaluateGoalFeasibilityRequest{AsOf: "2026-10-29"})
			if err != nil {
				t.Fatalf("3C stale(181d): %v", err)
			}
			if !resStale.BaselineSummary.AssumptionsStale {
				t.Fatal("expected assumptionsStale=true at 181-day boundary 2026-10-29")
			}
			if _, hasStale := findBaselineDiag(resStale.BaselineSummary.Diagnostics, BaselineDiagnosticStaleAssumptions, "baseline-plan:default"); !hasStale {
				t.Fatalf("expected stale_assumptions diagnostic, got %+v", resStale.BaselineSummary.Diagnostics)
			}

			// Add real_today goal ($100,000.00 over 60m at 250 bps -> $113,300.10), unknown-target goal, and missing-date goal.
			for _, g := range []HouseholdGoal{
				{
					ID:                     "goal-real-today",
					Name:                   "Real Today Sabbatical",
					Category:               GoalCategoryDiscretionary,
					Status:                 GoalStatusActive,
					Priority:               GoalPriorityAspirational,
					Cadence:                GoalCadenceOneTime,
					TargetAmount:           KnownBalance(USDFromCents(10_000_000)),
					TargetAmountBasis:      GoalTargetBasisRealToday,
					InflationReferenceDate: "2026-06-30",
					TargetDate:             "2031-06-30",
					Flexibility:            GoalFlexibility{AmountFlexibility: GoalAmountFlexibilityFixed, TimingFlexibility: GoalTimingFlexibilityFixed},
					FundingSources: []GoalFundingSource{
						{SourceKind: GoalFundingSourceDedicatedCashOverride, SourceRef: "sabbatical-cash", AllocationBps: 10000, OverrideBalance: baselineUSDPtr(5_000_000)},
					},
				},
				{
					ID:                "goal-unknown-target",
					Name:              "TBD Philanthropy",
					Category:          GoalCategoryGiftsMultigenerational,
					Status:            GoalStatusActive,
					Priority:          GoalPriorityAspirational,
					Cadence:           GoalCadenceOneTime,
					TargetAmount:      Balance{}, // unknown
					TargetAmountBasis: GoalTargetBasisNominal,
					TargetDate:        "2032-06-30",
					Flexibility:       GoalFlexibility{AmountFlexibility: GoalAmountFlexibilityFixed, TimingFlexibility: GoalTimingFlexibilityFixed},
				},
				{
					ID:                "goal-missing-date",
					Name:              "TBD Cabin Date",
					Category:          GoalCategoryDiscretionary,
					Status:            GoalStatusActive,
					Priority:          GoalPriorityAspirational,
					Cadence:           GoalCadenceOneTime,
					TargetAmount:      KnownBalance(USDFromCents(5_000_000)),
					TargetAmountBasis: GoalTargetBasisNominal,
					// TargetDate omitted on non-emergency goal
					Flexibility: GoalFlexibility{AmountFlexibility: GoalAmountFlexibilityFixed, TimingFlexibility: GoalTimingFlexibilityFixed},
				},
			} {
				if _, err := h.SaveHouseholdGoal(ctx, SaveHouseholdGoalRequest{Payload: g, EffectiveAt: "2026-05-01"}); err != nil {
					t.Fatalf("SaveHouseholdGoal(%s): %v", g.ID, err)
				}
			}

			res3C, err := h.EvaluateGoalFeasibility(ctx, EvaluateGoalFeasibilityRequest{AsOf: "2026-06-30"})
			if err != nil {
				t.Fatalf("EvaluateGoalFeasibility(Case 3C): %v", err)
			}
			if res3C.Completeness != BaselineCompletenessPartial {
				t.Fatalf("3C completeness = %q, want partial", res3C.Completeness)
			}
			realGoal := findGoalItem(t, res3C.Goals, "goal-real-today")
			assertKnownCents(t, "3C real_today nominalTarget", realGoal.NominalTarget, 11_330_010)
			if realGoal.Status == GoalFeasibilityStatusUnassessed {
				t.Fatalf("3C real_today unexpectedly unassessed: %+v", realGoal.MissingInputs)
			}

			unkGoal := findGoalItem(t, res3C.Goals, "goal-unknown-target")
			if unkGoal.Status != GoalFeasibilityStatusUnassessed || !slices.Contains(unkGoal.MissingInputs, "missing_input:goal:goal-unknown-target:targetAmount") {
				t.Fatalf("unknown target goal = (%q, %v)", unkGoal.Status, unkGoal.MissingInputs)
			}
			assertGoalUnknownBalance(t, "unknown target nominalTarget", unkGoal.NominalTarget)
			assertGoalUnknownBalance(t, "unknown target expectedShortfall", unkGoal.ExpectedShortfall)

			noDateGoal := findGoalItem(t, res3C.Goals, "goal-missing-date")
			if noDateGoal.Status != GoalFeasibilityStatusUnassessed || !slices.Contains(noDateGoal.MissingInputs, "missing_input:goal:goal-missing-date:targetDate") {
				t.Fatalf("missing date goal = (%q, %v)", noDateGoal.Status, noDateGoal.MissingInputs)
			}
			if noDateGoal.MonthsToTarget != nil {
				t.Fatalf("missing date goal fabricated monthsToTarget = %d", *noDateGoal.MonthsToTarget)
			}

			// Save a baseline plan with nil inflationBps and nil cashBps -> real_today goal becomes unassessed.
			noInfPlan := sampleBaselinePlanPayload("no-inflation")
			noInfPlan.Assumptions.InflationBps = nil
			noInfPlan.Assumptions.ExpectedReturnsBps.CashBps = nil
			if _, err := h.SaveBaselinePlan(ctx, SaveBaselinePlanRequest{Payload: noInfPlan, EffectiveAt: "2026-05-01"}); err != nil {
				t.Fatalf("SaveBaselinePlan(no-inflation): %v", err)
			}
			resNoInf, err := h.EvaluateGoalFeasibility(ctx, EvaluateGoalFeasibilityRequest{
				AsOf:    "2026-06-30",
				PlanID:  "no-inflation",
				GoalIDs: []string{"goal-real-today"},
			})
			if err != nil {
				t.Fatalf("EvaluateGoalFeasibility(no-inflation): %v", err)
			}
			if resNoInf.Completeness != BaselineCompletenessPartial {
				t.Fatalf("no-inflation completeness = %q, want partial", resNoInf.Completeness)
			}
			rgNoInf := findGoalItem(t, resNoInf.Goals, "goal-real-today")
			if rgNoInf.Status != GoalFeasibilityStatusUnassessed {
				t.Fatalf("real_today without inflationBps status = %q, want unassessed", rgNoInf.Status)
			}
			if !slices.Contains(rgNoInf.MissingInputs, "missing_assumption:inflationBps") || !slices.Contains(rgNoInf.MissingInputs, "missing_assumption:expectedReturnsBps.cashBps") {
				t.Fatalf("expected missing inflationBps & cashBps, got %v", rgNoInf.MissingInputs)
			}
		})
	}
}

func TestGoalFeasibilityWorkedCase4AndDependencies(t *testing.T) {
	ctx := context.Background()
	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			h := openBaselineTestHousehold(t, backend)

			// Seed Case 4 household: 529 opening $50,000.00, cash $25,000.00, baseline plan.
			cashRev, err := h.SetOpeningCash(ctx, "2026-06-30", USDFromCents(2_500_000), "")
			if err != nil {
				t.Fatalf("SetOpeningCash: %v", err)
			}
			if _, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{
				Account: InvestmentAccount{
					ID: "edu-529-tuition", Name: "College 529", Owners: []string{"pat"}, Institution: "Vanguard", Kind: "529", AsOf: "2026-06-30",
					Balance: KnownBalance(USDFromCents(5_000_000)),
				},
			}); err != nil {
				t.Fatalf("SaveInvestmentAccount(edu-529-tuition): %v", err)
			}

			// Goal A: emergency reserve with $5,000 shortfall.
			if _, err := h.SaveHouseholdGoal(ctx, SaveHouseholdGoalRequest{
				Payload: HouseholdGoal{
					ID:                "goal-emergency",
					Name:              "Emergency Reserve",
					Category:          GoalCategoryEmergencyReserve,
					Status:            GoalStatusActive,
					Priority:          GoalPriorityEssential,
					PriorityRank:      1,
					Cadence:           GoalCadenceOneTime,
					TargetAmount:      KnownBalance(USDFromCents(3_000_000)),
					TargetAmountBasis: GoalTargetBasisNominal,
					Flexibility:       GoalFlexibility{AmountFlexibility: GoalAmountFlexibilityFixed, TimingFlexibility: GoalTimingFlexibilityFixed},
					FundingSources: []GoalFundingSource{
						{SourceKind: GoalFundingSourceBudgetCash, SourceRef: HouseholdGoalBudgetCashRef, AllocationBps: 10000},
					},
				},
				EffectiveAt: "2026-05-01",
			}); err != nil {
				t.Fatalf("SaveHouseholdGoal(goal-emergency): %v", err)
			}

			// Goal B (Case 4): Recurring 4-year college tuition starting month 48 (2030-06-30) inflating +400 bps/yr.
			if _, err := h.SaveHouseholdGoal(ctx, SaveHouseholdGoalRequest{
				Payload: HouseholdGoal{
					ID:       "goal-tuition-4yr",
					Name:     "4-Year College Tuition",
					Category: GoalCategoryEducation,
					Status:   GoalStatusActive,
					Priority: GoalPriorityImportant,
					Cadence:  GoalCadenceRecurring,
					Recurrence: &GoalRecurrence{
						Frequency:          GoalRecurrenceAnnual,
						OccurrenceCount:    4,
						AnnualInflationBps: 400,
					},
					TargetAmount:      KnownBalance(USDFromCents(2_500_000)),
					TargetAmountBasis: GoalTargetBasisNominal,
					TargetDate:        "2030-06-30",
					Flexibility:       GoalFlexibility{AmountFlexibility: GoalAmountFlexibilityFixed, TimingFlexibility: GoalTimingFlexibilityFixed},
					FundingSources: []GoalFundingSource{
						{
							SourceKind:                 GoalFundingSourceInvestmentAccount,
							SourceRef:                  "edu-529-tuition",
							AllocationBps:              10000,
							PlannedMonthlyContribution: baselineUSDPtr(30_000),
						},
					},
				},
				EffectiveAt: "2026-05-01",
			}); err != nil {
				t.Fatalf("SaveHouseholdGoal(goal-tuition-4yr): %v", err)
			}

			// Goal C: Fully funded discretionary goal that depends on goal-emergency (dependency_shortfall).
			if _, err := h.SaveHouseholdGoal(ctx, SaveHouseholdGoalRequest{
				Payload: HouseholdGoal{
					ID:                "goal-kitchen-remodel",
					Name:              "Kitchen Remodel",
					Category:          GoalCategoryDiscretionary,
					Status:            GoalStatusActive,
					Priority:          GoalPriorityAspirational,
					Cadence:           GoalCadenceOneTime,
					TargetAmount:      KnownBalance(USDFromCents(2_000_000)),
					TargetAmountBasis: GoalTargetBasisNominal,
					TargetDate:        "2027-06-30",
					Flexibility:       GoalFlexibility{AmountFlexibility: GoalAmountFlexibilityFixed, TimingFlexibility: GoalTimingFlexibilityFixed},
					DependsOnGoalIDs:  []string{"goal-emergency"},
					FundingSources: []GoalFundingSource{
						{SourceKind: GoalFundingSourceDedicatedCashOverride, SourceRef: "remodel-fund", AllocationBps: 10000, OverrideBalance: baselineUSDPtr(2_000_000)},
					},
				},
				EffectiveAt: "2026-05-01",
			}); err != nil {
				t.Fatalf("SaveHouseholdGoal(goal-kitchen-remodel): %v", err)
			}

			plan := sampleBaselinePlanPayload("default")
			if _, err := h.SaveBaselinePlan(ctx, SaveBaselinePlanRequest{Payload: plan, EffectiveAt: "2026-05-01"}); err != nil {
				t.Fatalf("SaveBaselinePlan: %v", err)
			}

			res, err := h.EvaluateGoalFeasibility(ctx, EvaluateGoalFeasibilityRequest{AsOf: "2026-06-30"})
			if err != nil {
				t.Fatalf("EvaluateGoalFeasibility(Case 4): %v", err)
			}

			// Verify Case 4 recurring tuition exact-cent ledger.
			tuition := findGoalItem(t, res.Goals, "goal-tuition-4yr")
			assertKnownCents(t, "tuition nominalTarget", tuition.NominalTarget, 10_616_160)
			assertKnownCents(t, "tuition currentFunded", tuition.CurrentFunded, 5_000_000)
			assertKnownCents(t, "tuition projectedFunded", tuition.ProjectedFunded, 9_734_971)
			assertKnownCents(t, "tuition expectedShortfall", tuition.ExpectedShortfall, 881_189)
			assertKnownCents(t, "tuition deltaC", tuition.RequiredIncrementalMonthly, 8_467)
			if len(tuition.RecurringOccurrences) != 4 {
				t.Fatalf("tuition occurrences len = %d, want 4", len(tuition.RecurringOccurrences))
			}
			wantOcc := []struct {
				month    int
				due      int64
				paid     int64
				gap      int64
				remAfter int64
			}{
				{48, 2_500_000, 2_500_000, 0, 5_475_379},
				{60, 2_600_000, 2_600_000, 0, 3_583_156},
				{72, 2_704_000, 2_704_000, 0, 1_470_223},
				{84, 2_812_160, 1_930_971, 881_189, 0},
			}
			for i, w := range wantOcc {
				got := tuition.RecurringOccurrences[i]
				if got.Month != w.month || got.Due.Cents() != w.due || got.Paid.Cents() != w.paid || got.Shortfall.Cents() != w.gap || got.RemainingBalance.Cents() != w.remAfter {
					t.Fatalf("tuition occ[%d] = %+v, want %+v", i, got, w)
				}
			}

			// Verify dependency_shortfall conflict prevents kitchen remodel from being "funded".
			depConf, ok := findGoalConflict(res.Conflicts, GoalConflictDependencyShortfall, "goal:goal-kitchen-remodel:goal-emergency")
			if !ok {
				t.Fatalf("expected dependency_shortfall conflict, got %+v", res.Conflicts)
			}
			if !slices.Equal(depConf.GoalIDs, []string{"goal-kitchen-remodel", "goal-emergency"}) {
				t.Fatalf("dep conflict goalIds = %v", depConf.GoalIDs)
			}
			kitchen := findGoalItem(t, res.Goals, "goal-kitchen-remodel")
			if kitchen.Status == GoalFeasibilityStatusFunded {
				t.Fatal("kitchen remodel must NOT be funded while prerequisite goal-emergency has shortfall")
			}
			if kitchen.Status != GoalFeasibilityStatusAtRisk {
				t.Fatalf("kitchen remodel status = %q, want at_risk while dependency blocked", kitchen.Status)
			}

			// Fund goal-emergency -> dependency_shortfall clears and kitchen remodel becomes "funded"!
			if _, err := h.SetOpeningCash(ctx, "2026-06-30", USDFromCents(3_000_000), cashRev); err != nil {
				t.Fatalf("fund cash: %v", err)
			}
			resCleared, err := h.EvaluateGoalFeasibility(ctx, EvaluateGoalFeasibilityRequest{AsOf: "2026-06-30"})
			if err != nil {
				t.Fatalf("EvaluateGoalFeasibility(cleared): %v", err)
			}
			if _, stillBlocked := findGoalConflict(resCleared.Conflicts, GoalConflictDependencyShortfall, ""); stillBlocked {
				t.Fatalf("expected dependency_shortfall cleared, got %+v", resCleared.Conflicts)
			}
			kitchenCleared := findGoalItem(t, resCleared.Goals, "goal-kitchen-remodel")
			if kitchenCleared.Status != GoalFeasibilityStatusFunded {
				t.Fatalf("kitchen remodel cleared status = %q, want funded", kitchenCleared.Status)
			}
		})
	}
}

func TestGoalFeasibilityMissingSourceAndRealEstateNonFabrication(t *testing.T) {
	ctx := context.Background()
	h := openBaselineTestHousehold(t, "memory")

	if _, err := h.SaveRealEstateProperty(ctx, SaveRealEstatePropertyRequest{
		Property: RealEstateProperty{
			ID:                        "home-primary",
			Name:                      "Primary Residence",
			Kind:                      "primary_residence",
			Owner:                     "pat",
			PurchaseDate:              "2020-01-01",
			PurchasePrice:             USDFromCents(40_000_000),
			PrimaryResidenceStartDate: "2020-01-01",
			PrimaryResidenceEndDate:   "2028-06-30",
		},
	}); err != nil {
		t.Fatalf("SaveRealEstateProperty: %v", err)
	}
	if _, err := h.SaveHouseholdGoal(ctx, SaveHouseholdGoalRequest{
		Payload: HouseholdGoal{
			ID:                "goal-downsize",
			Name:              "Downsize Equity Proceeds",
			Category:          GoalCategoryHomePurchase,
			Status:            GoalStatusActive,
			Priority:          GoalPriorityImportant,
			Cadence:           GoalCadenceOneTime,
			TargetAmount:      KnownBalance(USDFromCents(50_000_000)),
			TargetAmountBasis: GoalTargetBasisNominal,
			TargetDate:        "2028-06-30",
			Flexibility:       GoalFlexibility{AmountFlexibility: GoalAmountFlexibilityFixed, TimingFlexibility: GoalTimingFlexibilityFixed},
			FundingSources: []GoalFundingSource{
				{SourceKind: GoalFundingSourceRealEstateEquity, SourceRef: "home-primary", AllocationBps: 10000, ExpectedAnnualReturnBps: baselineIntPtr(300)},
			},
		},
		EffectiveAt: "2026-05-01",
	}); err != nil {
		t.Fatalf("SaveHouseholdGoal: %v", err)
	}
	plan := sampleBaselinePlanPayload("default")
	plan.Bindings.BudgetCashMode = BaselineBudgetCashModeNone
	if _, err := h.SaveBaselinePlan(ctx, SaveBaselinePlanRequest{Payload: plan, EffectiveAt: "2026-05-01"}); err != nil {
		t.Fatalf("SaveBaselinePlan: %v", err)
	}

	// Without realEstateMarketValues -> unassessed, NEVER substitutes purchasePrice!
	resMissing, err := h.EvaluateGoalFeasibility(ctx, EvaluateGoalFeasibilityRequest{AsOf: "2026-06-30"})
	if err != nil {
		t.Fatalf("EvaluateGoalFeasibility(missing RE value): %v", err)
	}
	if resMissing.Completeness != BaselineCompletenessPartial {
		t.Fatalf("completeness = %q, want partial", resMissing.Completeness)
	}
	gMissing := findGoalItem(t, resMissing.Goals, "goal-downsize")
	if gMissing.Status != GoalFeasibilityStatusUnassessed {
		t.Fatalf("status = %q, want unassessed", gMissing.Status)
	}
	if !slices.Contains(gMissing.MissingInputs, "missing_observation:real_estate_equity:home-primary") {
		t.Fatalf("missingInputs = %v", gMissing.MissingInputs)
	}

	// With explicit realEstateMarketValues -> assessed cleanly!
	resValued, err := h.EvaluateGoalFeasibility(ctx, EvaluateGoalFeasibilityRequest{
		AsOf:                   "2026-06-30",
		RealEstateMarketValues: map[string]USD{"home-primary": USDFromCents(55_000_000)},
	})
	if err != nil {
		t.Fatalf("EvaluateGoalFeasibility(valued RE): %v", err)
	}
	if resValued.Completeness != BaselineCompletenessComplete {
		t.Fatalf("completeness = %q, want complete (missing=%v)", resValued.Completeness, resValued.MissingInputs)
	}
	gValued := findGoalItem(t, resValued.Goals, "goal-downsize")
	if gValued.Status != GoalFeasibilityStatusFunded {
		t.Fatalf("status = %q, want funded", gValued.Status)
	}
	assertKnownCents(t, "currentFunded RE", gValued.CurrentFunded, 55_000_000)

	// Unknown goalId filter returns ErrNotFound.
	if _, err := h.EvaluateGoalFeasibility(ctx, EvaluateGoalFeasibilityRequest{
		AsOf:    "2026-06-30",
		GoalIDs: []string{"goal-does-not-exist"},
	}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown goalId err = %v, want ErrNotFound", err)
	}
}

func TestGoalFeasibilityEdgeCasesAndJSONContract(t *testing.T) {
	ctx := context.Background()

	t.Run("targetDateRange delay clamps to latest when asOf is mid-range", func(t *testing.T) {
		h := openBaselineTestHousehold(t, "memory")
		if _, err := h.SaveHouseholdGoal(ctx, SaveHouseholdGoalRequest{
			Payload: HouseholdGoal{
				ID:                "goal-midrange",
				Name:              "Mid-Range Flexibility Goal",
				Category:          GoalCategoryDiscretionary,
				Status:            GoalStatusActive,
				Priority:          GoalPriorityImportant,
				Cadence:           GoalCadenceOneTime,
				TargetAmount:      KnownBalance(USDFromCents(1_500_000)),
				TargetAmountBasis: GoalTargetBasisNominal,
				TargetDateRange:   &GoalDateRange{Earliest: "2028-06-30", Latest: "2029-06-30"},
				Flexibility: GoalFlexibility{
					AmountFlexibility: GoalAmountFlexibilityFixed,
					TimingFlexibility: GoalTimingFlexibilityFlexibleMonths,
					MaxDelayMonths:    12,
				},
				FundingSources: []GoalFundingSource{
					{
						SourceKind:                 GoalFundingSourceDedicatedCashOverride,
						SourceRef:                  "midrange-cash",
						AllocationBps:              10000,
						OverrideBalance:            baselineUSDPtr(1_000_000),
						PlannedMonthlyContribution: baselineUSDPtr(50_000),
						ExpectedAnnualReturnBps:    baselineIntPtr(0),
					},
				},
			},
			EffectiveAt: "2026-05-01",
		}); err != nil {
			t.Fatalf("SaveHouseholdGoal: %v", err)
		}
		plan := sampleBaselinePlanPayload("default")
		plan.Bindings.BudgetCashMode = BaselineBudgetCashModeNone
		plan.Assumptions.AssumptionsReviewedAt = "2028-09-01"
		if _, err := h.SaveBaselinePlan(ctx, SaveBaselinePlanRequest{Payload: plan, EffectiveAt: "2026-05-01"}); err != nil {
			t.Fatalf("SaveBaselinePlan: %v", err)
		}

		// At asOf = 2028-09-30 (3 months past Earliest), remaining range to Latest (2029-06-30) is 9 months, not 12.
		res, err := h.EvaluateGoalFeasibility(ctx, EvaluateGoalFeasibilityRequest{AsOf: "2028-09-30"})
		if err != nil {
			t.Fatalf("EvaluateGoalFeasibility: %v", err)
		}
		item := findGoalItem(t, res.Goals, "goal-midrange")
		if item.MonthsToTarget == nil || *item.MonthsToTarget != 0 {
			t.Fatalf("monthsToTarget = %v, want 0", item.MonthsToTarget)
		}
		if item.ResolutionOptions.MaxDelayMonths != 9 {
			t.Fatalf("maxDelayMonths = %d, want 9 (clamped to Latest 2029-06-30)", item.ResolutionOptions.MaxDelayMonths)
		}
		// Needs $5,000 more at $500/mo = 10 months, which exceeds the 9 months left until Latest.
		if item.ResolutionOptions.MinDelayMonthsToFund != nil {
			t.Fatalf("minDelayMonthsToFund = %d, want nil (10m needed > 9m remaining to Latest)", *item.ResolutionOptions.MinDelayMonthsToFund)
		}
		if item.Status != GoalFeasibilityStatusShortfall {
			t.Fatalf("status = %q, want shortfall", item.Status)
		}
	})

	t.Run("recurring goal inflation sensitivity beyond storage bounds and monthlySavingsDelta", func(t *testing.T) {
		h := openBaselineTestHousehold(t, "memory")
		if _, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{
			Account: InvestmentAccount{
				ID: "edu-529", Name: "529", Owners: []string{"pat"}, Institution: "Vanguard", Kind: "529", AsOf: "2026-06-30",
				Balance: KnownBalance(USDFromCents(5_000_000)),
			},
		}); err != nil {
			t.Fatalf("SaveInvestmentAccount: %v", err)
		}
		if _, err := h.SaveHouseholdGoal(ctx, SaveHouseholdGoalRequest{
			Payload: HouseholdGoal{
				ID:       "goal-tuition-sens",
				Name:     "Tuition Sensitivity",
				Category: GoalCategoryEducation,
				Status:   GoalStatusActive,
				Priority: GoalPriorityImportant,
				Cadence:  GoalCadenceRecurring,
				Recurrence: &GoalRecurrence{
					Frequency:          GoalRecurrenceAnnual,
					OccurrenceCount:    4,
					AnnualInflationBps: 1800,
				},
				TargetAmount:      KnownBalance(USDFromCents(2_500_000)),
				TargetAmountBasis: GoalTargetBasisNominal,
				TargetDate:        "2030-06-30",
				Flexibility:       GoalFlexibility{AmountFlexibility: GoalAmountFlexibilityFixed, TimingFlexibility: GoalTimingFlexibilityFixed},
				FundingSources: []GoalFundingSource{
					{
						SourceKind:                 GoalFundingSourceInvestmentAccount,
						SourceRef:                  "edu-529",
						AllocationBps:              10000,
						PlannedMonthlyContribution: baselineUSDPtr(30_000),
					},
				},
			},
			EffectiveAt: "2026-05-01",
		}); err != nil {
			t.Fatalf("SaveHouseholdGoal: %v", err)
		}
		plan := sampleBaselinePlanPayload("default")
		plan.Bindings.BudgetCashMode = BaselineBudgetCashModeNone
		if _, err := h.SaveBaselinePlan(ctx, SaveBaselinePlanRequest{Payload: plan, EffectiveAt: "2026-05-01"}); err != nil {
			t.Fatalf("SaveBaselinePlan: %v", err)
		}

		// +500 bps sensitivity pushes effective recurring inflation to 2300 bps (> storage max 2000) without failing.
		savingsDelta := KnownBalance(USDFromCents(-100_000))
		res, err := h.EvaluateGoalFeasibility(ctx, EvaluateGoalFeasibilityRequest{
			AsOf: "2026-06-30",
			AssumptionSensitivity: &GoalSensitivitySpec{
				InflationDeltaBps:   baselineIntPtr(500),
				MonthlySavingsDelta: &savingsDelta,
			},
		})
		if err != nil {
			t.Fatalf("EvaluateGoalFeasibility(inflation+savings sensitivity): %v", err)
		}
		if res.Sensitivity == nil {
			t.Fatal("expected non-nil Sensitivity")
		}
		assertKnownCents(t, "sens capBefore", res.Sensitivity.MonthlyCapacityBefore, 400_000)
		assertKnownCents(t, "sens capAfter", res.Sensitivity.MonthlyCapacityAfter, 300_000)
		assertKnownCents(t, "sens capDelta", res.Sensitivity.MonthlyCapacityDelta, -100_000)
		baseItem := findGoalItem(t, res.Goals, "goal-tuition-sens")
		revItem := findGoalItem(t, res.Sensitivity.RevisedGoals, "goal-tuition-sens")
		baseNom, _ := baseItem.NominalTarget.Value()
		revNom, _ := revItem.NominalTarget.Value()
		if revNom.Cents() <= baseNom.Cents() {
			t.Fatalf("expected higher nominalTarget under +500 bps inflation: base=%s revised=%s", baseNom, revNom)
		}
	})

	t.Run("real estate equity subtracts linked lender loan and JSON has zero null arrays", func(t *testing.T) {
		h := openBaselineTestHousehold(t, "memory")
		if _, err := h.SaveLenderLoan(ctx, LenderLoan{
			ID:        "home-mortgage",
			Date:      "2026-06-30",
			Principal: USDFromCents(20_000_000),
			MonthlyPI: baselineUSDPtr(150_000),
		}); err != nil {
			t.Fatalf("SaveLenderLoan: %v", err)
		}
		if _, err := h.SaveRealEstateProperty(ctx, SaveRealEstatePropertyRequest{
			Property: RealEstateProperty{
				ID:                        "home-primary",
				Name:                      "Primary Residence",
				Kind:                      "primary_residence",
				Owner:                     "pat",
				PurchaseDate:              "2020-01-01",
				PurchasePrice:             USDFromCents(40_000_000),
				LenderLoanID:              "home-mortgage",
				PrimaryResidenceStartDate: "2020-01-01",
				PrimaryResidenceEndDate:   "2028-06-30",
			},
		}); err != nil {
			t.Fatalf("SaveRealEstateProperty: %v", err)
		}
		if _, err := h.SaveHouseholdGoal(ctx, SaveHouseholdGoalRequest{
			Payload: HouseholdGoal{
				ID:                "goal-equity",
				Name:              "Downsize Net Equity",
				Category:          GoalCategoryHomePurchase,
				Status:            GoalStatusActive,
				Priority:          GoalPriorityImportant,
				Cadence:           GoalCadenceOneTime,
				TargetAmount:      KnownBalance(USDFromCents(35_000_000)),
				TargetAmountBasis: GoalTargetBasisNominal,
				TargetDate:        "2026-06-30",
				Flexibility:       GoalFlexibility{AmountFlexibility: GoalAmountFlexibilityFixed, TimingFlexibility: GoalTimingFlexibilityFixed},
				FundingSources: []GoalFundingSource{
					{SourceKind: GoalFundingSourceRealEstateEquity, SourceRef: "home-primary", AllocationBps: 10000},
				},
			},
			EffectiveAt: "2026-05-01",
		}); err != nil {
			t.Fatalf("SaveHouseholdGoal: %v", err)
		}
		plan := sampleBaselinePlanPayload("default")
		plan.Bindings.BudgetCashMode = BaselineBudgetCashModeNone
		if _, err := h.SaveBaselinePlan(ctx, SaveBaselinePlanRequest{Payload: plan, EffectiveAt: "2026-05-01"}); err != nil {
			t.Fatalf("SaveBaselinePlan: %v", err)
		}

		res, err := h.EvaluateGoalFeasibility(ctx, EvaluateGoalFeasibilityRequest{
			AsOf:                   "2026-06-30",
			RealEstateMarketValues: map[string]USD{"home-primary": USDFromCents(55_000_000)},
		})
		if err != nil {
			t.Fatalf("EvaluateGoalFeasibility: %v", err)
		}
		g := findGoalItem(t, res.Goals, "goal-equity")
		// $550,000 market value - $200,000 mortgage = $350,000 exact equity -> funded.
		assertKnownCents(t, "net RE equity", g.CurrentFunded, 35_000_000)
		if g.Status != GoalFeasibilityStatusFunded {
			t.Fatalf("status = %q, want funded", g.Status)
		}

		// Verify strict JSON wire serialization produces [] rather than null for empty slices.
		raw, err := json.Marshal(res)
		if err != nil {
			t.Fatalf("json.Marshal(GoalFeasibilityResult): %v", err)
		}
		var doc map[string]any
		if err := json.Unmarshal(raw, &doc); err != nil {
			t.Fatalf("json.Unmarshal: %v", err)
		}
		for _, key := range []string{"missingInputs", "goals", "conflicts"} {
			if _, ok := doc[key].([]any); !ok {
				t.Fatalf("top-level %q serialized as %T (%v), want JSON array", key, doc[key], doc[key])
			}
		}
		summary := doc["baselineSummary"].(map[string]any)
		if _, ok := summary["diagnostics"].([]any); !ok {
			t.Fatalf("baselineSummary.diagnostics serialized as %T, want JSON array", summary["diagnostics"])
		}
	})
}
