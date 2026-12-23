package planning

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"testing"
)

func assertGoalInvalidPointer(t *testing.T, err error, wantPointer string) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected ErrInvalidInput at %q, got nil", wantPointer)
	}
	if !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput, got %T: %v", err, err)
	}
	ptr, ok := InputPointer(err)
	if !ok || ptr != wantPointer {
		t.Fatalf("expected pointer %q (ok=true), got %q (ok=%v); err=%v", wantPointer, ptr, ok, err)
	}
}

func sampleHouseholdGoal() HouseholdGoal {
	minAmt := USDFromCents(10_500_000)
	contrib529 := USDFromCents(20_000)
	retBps := 600
	return HouseholdGoal{
		ID:                "goal-education",
		Name:              "  Maya College 529  ",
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
			MinAcceptableAmount: &minAmt,
			TimingFlexibility:   GoalTimingFlexibilityFixed,
			MaxDelayMonths:      0,
		},
		OwnerEntityIDs:       []string{"sam", "pat"},
		BeneficiaryEntityIDs: []string{"child-maya"},
		FundingSources: []GoalFundingSource{
			{
				SourceKind:                 GoalFundingSourceInvestmentAccount,
				SourceRef:                  "edu-529-maya",
				AllocationBps:              10000,
				ExpectedAnnualReturnBps:    &retBps,
				PlannedMonthlyContribution: &contrib529,
			},
			{
				SourceKind:              GoalFundingSourceInvestmentAccount,
				SourceRef:               "brok-joint",
				AllocationBps:           4000,
				ExpectedAnnualReturnBps: &retBps,
			},
		},
		DependsOnGoalIDs: []string{"goal-emergency"},
		Notes:            "  Synthetic education goal note.\n\tKeep 529 as primary.  ",
	}
}

func TestHouseholdGoalTypes(t *testing.T) {
	t.Parallel()

	t.Run("constants and enum validation", func(t *testing.T) {
		if HouseholdGoalSchemaVersion != 1 {
			t.Fatalf("HouseholdGoalSchemaVersion = %d, want 1", HouseholdGoalSchemaVersion)
		}
		categories := []HouseholdGoalCategory{
			GoalCategoryRetirement,
			GoalCategoryEducation,
			GoalCategoryHomePurchase,
			GoalCategoryEmergencyReserve,
			GoalCategoryGiftsMultigenerational,
			GoalCategoryDebtRepayment,
			GoalCategoryFamilySupport,
			GoalCategoryDiscretionary,
		}
		for _, c := range categories {
			if !c.IsValid() || c.String() == "" {
				t.Fatalf("expected category %q valid", c)
			}
		}
		if HouseholdGoalCategory("vacation").IsValid() {
			t.Fatal("expected unknown category invalid")
		}

		statuses := []HouseholdGoalStatus{
			GoalStatusActive,
			GoalStatusCompleted,
			GoalStatusDeferred,
			GoalStatusCanceled,
			GoalStatusSuperseded,
		}
		for _, s := range statuses {
			if !s.IsValid() || s.String() == "" {
				t.Fatalf("expected status %q valid", s)
			}
		}
		if HouseholdGoalStatus("paused").IsValid() {
			t.Fatal("expected unknown status invalid")
		}

		if GoalPriorityEssential.TierRank() != 1 || GoalPriorityImportant.TierRank() != 2 || GoalPriorityAspirational.TierRank() != 3 {
			t.Fatal("unexpected priority tier ranks")
		}
		if HouseholdGoalPriority("low").IsValid() || HouseholdGoalPriority("low").TierRank() != 4 {
			t.Fatal("expected unknown priority invalid")
		}

		if !GoalCadenceOneTime.IsValid() || !GoalCadenceRecurring.IsValid() || HouseholdGoalCadence("weekly").IsValid() {
			t.Fatal("unexpected cadence validation")
		}
		if GoalRecurrenceStepMonths(GoalRecurrenceMonthly) != 1 ||
			GoalRecurrenceStepMonths(GoalRecurrenceQuarterly) != 3 ||
			GoalRecurrenceStepMonths(GoalRecurrenceAnnual) != 12 ||
			GoalRecurrenceStepMonths("weekly") != 0 {
			t.Fatal("unexpected recurrence step months")
		}
	})

	t.Run("canonicalization, deep copy, and JSON round-trip", func(t *testing.T) {
		g := sampleHouseholdGoal()
		canon, err := g.Canonical()
		if err != nil {
			t.Fatalf("Canonical failed: %v", err)
		}
		if canon.Name != "Maya College 529" {
			t.Fatalf("got trimmed name %q", canon.Name)
		}
		if canon.Notes != "Synthetic education goal note.\n\tKeep 529 as primary." {
			t.Fatalf("got trimmed notes %q", canon.Notes)
		}
		if !slices.Equal(canon.OwnerEntityIDs, []string{"pat", "sam"}) {
			t.Fatalf("ownerEntityIds not sorted: %v", canon.OwnerEntityIDs)
		}
		if len(canon.FundingSources) != 2 || canon.FundingSources[0].SourceRef != "brok-joint" || canon.FundingSources[1].SourceRef != "edu-529-maya" {
			t.Fatalf("fundingSources not sorted by (sourceKind, sourceRef): %+v", canon.FundingSources)
		}

		// Mutate caller memory to verify Canonical did not alias slices/pointers.
		g.OwnerEntityIDs[0] = "mutated"
		*g.Flexibility.MinAcceptableAmount = USDFromCents(1)
		*g.FundingSources[0].PlannedMonthlyContribution = USDFromCents(999)
		*g.FundingSources[0].ExpectedAnnualReturnBps = -100
		if canon.OwnerEntityIDs[0] != "pat" || canon.Flexibility.MinAcceptableAmount.Cents() != 10_500_000 ||
			canon.FundingSources[1].PlannedMonthlyContribution.Cents() != 20_000 ||
			*canon.FundingSources[1].ExpectedAnnualReturnBps != 600 {
			t.Fatal("Canonical aliased caller memory")
		}

		raw, err := json.Marshal(canon)
		if err != nil {
			t.Fatalf("Marshal failed: %v", err)
		}
		var rt HouseholdGoal
		if err := json.Unmarshal(raw, &rt); err != nil {
			t.Fatalf("Unmarshal failed: %v", err)
		}
		if err := rt.Validate(); err != nil {
			t.Fatalf("round-trip Validate failed: %v", err)
		}
		if rt.ID != canon.ID || rt.Name != canon.Name || len(rt.FundingSources) != 2 {
			t.Fatalf("round-trip mismatch: %+v", rt)
		}
	})

	t.Run("Balance unknown non-fabrication and observable zero", func(t *testing.T) {
		rawUnknown := `{
			"id": "goal-tbd",
			"name": "Open-Ended Sabbatical",
			"category": "discretionary",
			"status": "active",
			"priority": "aspirational",
			"cadence": "one_time",
			"targetAmount": {"status": "unknown"},
			"flexibility": {"amountFlexibility": "discretionary", "timingFlexibility": "flexible_years", "maxDelayMonths": 24}
		}`
		var g HouseholdGoal
		if err := json.Unmarshal([]byte(rawUnknown), &g); err != nil {
			t.Fatalf("Unmarshal unknown targetAmount failed: %v", err)
		}
		canon, err := g.Canonical()
		if err != nil {
			t.Fatalf("Canonical failed: %v", err)
		}
		if _, ok := canon.TargetAmount.Value(); ok {
			t.Fatal("expected TargetAmount.Value() known=false, got true")
		}
		if canon.TargetAmountBasis != GoalTargetBasisNominal {
			t.Fatalf("expected default targetAmountBasis=nominal, got %q", canon.TargetAmountBasis)
		}
		if canon.OwnerEntityIDs == nil || canon.BeneficiaryEntityIDs == nil || canon.FundingSources == nil || canon.DependsOnGoalIDs == nil {
			t.Fatal("expected non-nil empty slices on canonical HouseholdGoal")
		}
		encoded, err := json.Marshal(canon)
		if err != nil {
			t.Fatalf("Marshal failed: %v", err)
		}
		if !strings.Contains(string(encoded), `"targetAmount":{"status":"unknown"}`) {
			t.Fatalf("expected unknown status preserved in JSON, got %s", encoded)
		}
		if !strings.Contains(string(encoded), `"fundingSources":[]`) {
			t.Fatalf("expected non-null empty array for fundingSources, got %s", encoded)
		}

		// Explicit known $0.00 must stay known=true with amount 0.00.
		zeroGoal := canon
		zeroGoal.TargetAmount = KnownBalance(USDFromCents(0))
		zeroCanon, err := zeroGoal.Canonical()
		if err != nil {
			t.Fatalf("Canonical known $0.00 failed: %v", err)
		}
		amt, ok := zeroCanon.TargetAmount.Value()
		if !ok || amt.Cents() != 0 {
			t.Fatalf("expected known $0.00, got (%v, %v)", amt, ok)
		}
	})

	t.Run("all 8 categories, 5 statuses, recurring, real_today, targetDateRange, manualProgress, dedicated_cash_override", func(t *testing.T) {
		overrideBal := USDFromCents(1_500_000)
		g := HouseholdGoal{
			ID:                     "goal_tuition:2030.v1",
			Name:                   "College Tuition 4-Year",
			Category:               GoalCategoryEducation,
			Status:                 GoalStatusSuperseded,
			SupersededByGoalID:     "goal-tuition-2031",
			Priority:               GoalPriorityEssential,
			PriorityRank:           1000,
			Cadence:                GoalCadenceRecurring,
			Recurrence:             &GoalRecurrence{Frequency: GoalRecurrenceAnnual, OccurrenceCount: 4, AnnualInflationBps: 400},
			TargetAmount:           KnownBalance(USDFromCents(2_500_000)),
			TargetAmountBasis:      GoalTargetBasisRealToday,
			InflationReferenceDate: "2026-06-30",
			TargetDate:             "2030-06-30",
			TargetDateRange:        &GoalDateRange{Earliest: "2030-01-01", Latest: "2030-12-31"},
			Flexibility: GoalFlexibility{
				AmountFlexibility: GoalAmountFlexibilityFixed,
				TimingFlexibility: GoalTimingFlexibilityFlexibleMonths,
				MaxDelayMonths:    6,
			},
			FundingSources: []GoalFundingSource{
				{
					SourceKind:      GoalFundingSourceDedicatedCashOverride,
					SourceRef:       "college-reserve-override",
					AllocationBps:   10000,
					OverrideBalance: &overrideBal,
				},
				{
					SourceKind:    GoalFundingSourceBudgetCash,
					SourceRef:     HouseholdGoalBudgetCashRef,
					AllocationBps: 5000,
				},
			},
			ManualProgressOverride: &GoalManualProgress{
				Amount: KnownBalance(USDFromCents(1_250_000)),
				AsOf:   "2026-06-30",
			},
			LinkedScenarioID:        "scen-base",
			LinkedSinkingFundBillID: "bill-tuition",
		}
		canon, err := g.Canonical()
		if err != nil {
			t.Fatalf("expected complex valid goal, got %v", err)
		}
		if canon.FundingSources[0].SourceKind != GoalFundingSourceBudgetCash || canon.FundingSources[1].SourceKind != GoalFundingSourceDedicatedCashOverride {
			t.Fatalf("unexpected funding source sort order: %+v", canon.FundingSources)
		}
	})

	t.Run("fundingSource allocationBps defaults to 10000 when omitted in JSON and rejects 0", func(t *testing.T) {
		var s GoalFundingSource
		if err := json.Unmarshal([]byte(`{"sourceKind":"budget_cash","sourceRef":"household-cash"}`), &s); err != nil {
			t.Fatalf("Unmarshal default allocationBps failed: %v", err)
		}
		if s.AllocationBps != 10000 {
			t.Fatalf("AllocationBps = %d, want 10000", s.AllocationBps)
		}
		if err := s.Validate(); err != nil {
			t.Fatalf("Validate failed: %v", err)
		}

		var zeroAlloc GoalFundingSource
		assertGoalInvalidPointer(t, json.Unmarshal([]byte(`{"sourceKind":"budget_cash","sourceRef":"household-cash","allocationBps":0}`), &zeroAlloc), "/allocationBps")
		if zeroAlloc.SourceKind != "" {
			t.Fatalf("failed Unmarshal mutated receiver: %+v", zeroAlloc)
		}
		assertGoalInvalidPointer(t, GoalFundingSource{
			SourceKind:    GoalFundingSourceBudgetCash,
			SourceRef:     HouseholdGoalBudgetCashRef,
			AllocationBps: 0,
		}.Validate(), "/allocationBps")
	})

	t.Run("Go-constructed goal with nil slices marshals empty arrays and round-trips without Canonical", func(t *testing.T) {
		g := HouseholdGoal{
			ID:           "goal-nil-lists",
			Name:         "Emergency Reserve",
			Category:     GoalCategoryEmergencyReserve,
			Status:       GoalStatusActive,
			Priority:     GoalPriorityEssential,
			Cadence:      GoalCadenceOneTime,
			TargetAmount: KnownBalance(USDFromCents(2_500_000)),
			Flexibility: GoalFlexibility{
				AmountFlexibility: GoalAmountFlexibilityFixed,
				TimingFlexibility: GoalTimingFlexibilityFixed,
			},
			// All four list fields intentionally left nil.
		}
		if err := g.Validate(); err != nil {
			t.Fatalf("Validate failed on Go-constructed goal with nil slices: %v", err)
		}
		raw, err := json.Marshal(g)
		if err != nil {
			t.Fatalf("json.Marshal failed: %v", err)
		}
		encoded := string(raw)
		for _, want := range []string{
			`"ownerEntityIds":[]`,
			`"beneficiaryEntityIds":[]`,
			`"fundingSources":[]`,
			`"dependsOnGoalIds":[]`,
		} {
			if !strings.Contains(encoded, want) {
				t.Fatalf("expected %s in encoded goal JSON, got %s", want, encoded)
			}
		}
		if strings.Contains(encoded, ":null") {
			t.Fatalf("encoded valid goal contains null: %s", encoded)
		}
		var rt HouseholdGoal
		if err := json.Unmarshal(raw, &rt); err != nil {
			t.Fatalf("json.Unmarshal round-trip failed: %v", err)
		}
		if rt.OwnerEntityIDs == nil || rt.BeneficiaryEntityIDs == nil || rt.FundingSources == nil || rt.DependsOnGoalIDs == nil {
			t.Fatalf("expected non-nil empty slices after round-trip: %+v", rt)
		}

		// Also verify via SaveHouseholdGoalRequest without prior Canonical().
		req := SaveHouseholdGoalRequest{
			Payload:     g,
			EffectiveAt: "2026-06-30",
		}
		reqRaw, err := json.Marshal(req)
		if err != nil {
			t.Fatalf("json.Marshal SaveHouseholdGoalRequest failed: %v", err)
		}
		var rtReq SaveHouseholdGoalRequest
		if err := json.Unmarshal(reqRaw, &rtReq); err != nil {
			t.Fatalf("json.Unmarshal SaveHouseholdGoalRequest round-trip failed: %v", err)
		}
		if rtReq.Payload.ID != g.ID || rtReq.Payload.FundingSources == nil {
			t.Fatalf("unexpected SaveHouseholdGoalRequest round-trip: %+v", rtReq)
		}
	})

	t.Run("targetAmount $1B ceiling vs plannedMonthlyContribution nonnegative USD adjacent-cent boundaries", func(t *testing.T) {
		atOneBillion := USDFromCents(HouseholdGoalMaxUSDCents)
		overOneBillion := USDFromCents(HouseholdGoalMaxUSDCents + 1)
		maxUSD := USDFromCents(math.MaxInt64)
		negOneCent := USDFromCents(-1)
		zeroUSD := USDFromCents(0)

		// targetAmount: $0.00 and $1,000,000,000.00 succeed; -$0.01 and $1,000,000,000.01 fail.
		gAtCap := sampleHouseholdGoal()
		gAtCap.TargetAmount = KnownBalance(atOneBillion)
		if err := gAtCap.Validate(); err != nil {
			t.Fatalf("targetAmount=$1,000,000,000.00 should pass: %v", err)
		}
		gOverCap := sampleHouseholdGoal()
		gOverCap.TargetAmount = KnownBalance(overOneBillion)
		assertGoalInvalidPointer(t, gOverCap.Validate(), "/targetAmount")
		rawOverCap, err := json.Marshal(gOverCap)
		if err != nil {
			t.Fatalf("marshal over-cap goal failed: %v", err)
		}
		var decodedOverCap HouseholdGoal
		assertGoalInvalidPointer(t, json.Unmarshal(rawOverCap, &decodedOverCap), "/targetAmount")

		// plannedMonthlyContribution on budget_cash: -$0.01 fails; $0.00, $1B, $1B+$0.01, MaxInt64 succeed.
		for _, tc := range []struct {
			name string
			amt  USD
		}{
			{"zero", zeroUSD},
			{"at_1B", atOneBillion},
			{"over_1B_by_1c", overOneBillion},
			{"max_int64", maxUSD},
		} {
			t.Run("plannedMonthlyContribution_"+tc.name, func(t *testing.T) {
				amt := tc.amt
				g := sampleHouseholdGoal()
				g.FundingSources = []GoalFundingSource{
					{
						SourceKind:                 GoalFundingSourceBudgetCash,
						SourceRef:                  HouseholdGoalBudgetCashRef,
						AllocationBps:              10000,
						PlannedMonthlyContribution: &amt,
					},
				}
				if err := g.Validate(); err != nil {
					t.Fatalf("Validate failed for plannedMonthlyContribution=%s: %v", amt, err)
				}
				raw, err := json.Marshal(g)
				if err != nil {
					t.Fatalf("Marshal failed: %v", err)
				}
				var rt HouseholdGoal
				if err := json.Unmarshal(raw, &rt); err != nil {
					t.Fatalf("Unmarshal failed for plannedMonthlyContribution=%s: %v", amt, err)
				}
				if rt.FundingSources[0].PlannedMonthlyContribution.Cents() != amt.Cents() {
					t.Fatalf("got %d cents, want %d cents", rt.FundingSources[0].PlannedMonthlyContribution.Cents(), amt.Cents())
				}
			})
		}

		gNegContrib := sampleHouseholdGoal()
		gNegContrib.FundingSources = []GoalFundingSource{
			{
				SourceKind:                 GoalFundingSourceBudgetCash,
				SourceRef:                  HouseholdGoalBudgetCashRef,
				AllocationBps:              10000,
				PlannedMonthlyContribution: &negOneCent,
			},
		}
		assertGoalInvalidPointer(t, gNegContrib.Validate(), "/fundingSources/0/plannedMonthlyContribution")
		rawNegContrib, err := json.Marshal(gNegContrib)
		if err != nil {
			t.Fatalf("Marshal neg contrib failed: %v", err)
		}
		var rtNegContrib HouseholdGoal
		assertGoalInvalidPointer(t, json.Unmarshal(rawNegContrib, &rtNegContrib), "/fundingSources/0/plannedMonthlyContribution")
	})

	t.Run("validation errors and exact RFC 6901 pointers", func(t *testing.T) {
		negUSD := USDFromCents(-1)
		overTargetUSD := USDFromCents(12_000_000)
		badRet := 3001
		zeroUSD := USDFromCents(0)

		cases := []struct {
			name    string
			mutate  func(*HouseholdGoal)
			wantPtr string
		}{
			{"invalid id", func(g *HouseholdGoal) { g.ID = "-bad" }, "/id"},
			{"blank name", func(g *HouseholdGoal) { g.Name = "   " }, "/name"},
			{"name too long", func(g *HouseholdGoal) { g.Name = strings.Repeat("a", 161) }, "/name"},
			{"invalid category", func(g *HouseholdGoal) { g.Category = "yacht" }, "/category"},
			{"invalid status", func(g *HouseholdGoal) { g.Status = "archived" }, "/status"},
			{"supersededByGoalId when active", func(g *HouseholdGoal) { g.SupersededByGoalID = "goal-other" }, "/supersededByGoalId"},
			{"self supersededByGoalId", func(g *HouseholdGoal) { g.Status = GoalStatusSuperseded; g.SupersededByGoalID = g.ID }, "/supersededByGoalId"},
			{"invalid priority", func(g *HouseholdGoal) { g.Priority = "urgent" }, "/priority"},
			{"priorityRank negative", func(g *HouseholdGoal) { g.PriorityRank = -1 }, "/priorityRank"},
			{"priorityRank > 1000", func(g *HouseholdGoal) { g.PriorityRank = 1001 }, "/priorityRank"},
			{"invalid cadence", func(g *HouseholdGoal) { g.Cadence = "annual" }, "/cadence"},
			{"recurring missing recurrence", func(g *HouseholdGoal) { g.Cadence = GoalCadenceRecurring; g.Recurrence = nil }, "/recurrence"},
			{"one_time with recurrence", func(g *HouseholdGoal) {
				g.Recurrence = &GoalRecurrence{Frequency: GoalRecurrenceAnnual, OccurrenceCount: 4}
			}, "/recurrence"},
			{"recurrence bad frequency", func(g *HouseholdGoal) {
				g.Cadence = GoalCadenceRecurring
				g.Recurrence = &GoalRecurrence{Frequency: "weekly", OccurrenceCount: 4}
			}, "/recurrence/frequency"},
			{"recurrence count 0", func(g *HouseholdGoal) {
				g.Cadence = GoalCadenceRecurring
				g.Recurrence = &GoalRecurrence{Frequency: GoalRecurrenceAnnual, OccurrenceCount: 0}
			}, "/recurrence/occurrenceCount"},
			{"recurrence inflation out of range", func(g *HouseholdGoal) {
				g.Cadence = GoalCadenceRecurring
				g.Recurrence = &GoalRecurrence{Frequency: GoalRecurrenceAnnual, OccurrenceCount: 4, AnnualInflationBps: 2001}
			}, "/recurrence/annualInflationBps"},
			{"negative targetAmount", func(g *HouseholdGoal) { g.TargetAmount = KnownBalance(negUSD) }, "/targetAmount"},
			{"targetAmount over max", func(g *HouseholdGoal) { g.TargetAmount = KnownBalance(USDFromCents(HouseholdGoalMaxUSDCents + 1)) }, "/targetAmount"},
			{"invalid targetAmountBasis", func(g *HouseholdGoal) { g.TargetAmountBasis = "real" }, "/targetAmountBasis"},
			{"real_today missing inflationReferenceDate", func(g *HouseholdGoal) { g.TargetAmountBasis = GoalTargetBasisRealToday; g.InflationReferenceDate = "" }, "/inflationReferenceDate"},
			{"nominal with inflationReferenceDate", func(g *HouseholdGoal) { g.InflationReferenceDate = "2026-06-30" }, "/inflationReferenceDate"},
			{"targetDate bad year", func(g *HouseholdGoal) { g.TargetDate = "2200-01-01" }, "/targetDate"},
			{"targetDateRange inverted", func(g *HouseholdGoal) {
				g.TargetDate = ""
				g.TargetDateRange = &GoalDateRange{Earliest: "2032-01-01", Latest: "2031-01-01"}
			}, "/targetDateRange/latest"},
			{"targetDate outside range", func(g *HouseholdGoal) {
				g.TargetDate = "2033-01-01"
				g.TargetDateRange = &GoalDateRange{Earliest: "2030-01-01", Latest: "2032-01-01"}
			}, "/targetDate"},
			{"minAcceptableAmount > targetAmount", func(g *HouseholdGoal) { g.Flexibility.MinAcceptableAmount = &overTargetUSD }, "/flexibility/minAcceptableAmount"},
			{"fixed timing with maxDelayMonths > 0", func(g *HouseholdGoal) {
				g.Flexibility.TimingFlexibility = GoalTimingFlexibilityFixed
				g.Flexibility.MaxDelayMonths = 3
			}, "/flexibility/maxDelayMonths"},
			{"maxDelayMonths > 360", func(g *HouseholdGoal) {
				g.Flexibility.TimingFlexibility = GoalTimingFlexibilityFlexibleYears
				g.Flexibility.MaxDelayMonths = 361
			}, "/flexibility/maxDelayMonths"},
			{"duplicate ownerEntityId", func(g *HouseholdGoal) { g.OwnerEntityIDs = []string{"pat", "pat"} }, "/ownerEntityIds/1"},
			{"invalid budget_cash sourceRef", func(g *HouseholdGoal) {
				g.FundingSources = []GoalFundingSource{{SourceKind: GoalFundingSourceBudgetCash, SourceRef: "checking", AllocationBps: 10000}}
			}, "/fundingSources/0/sourceRef"},
			{"dedicated_cash_override missing overrideBalance", func(g *HouseholdGoal) {
				g.FundingSources = []GoalFundingSource{{SourceKind: GoalFundingSourceDedicatedCashOverride, SourceRef: "vault", AllocationBps: 10000}}
			}, "/fundingSources/0/overrideBalance"},
			{"non-override with overrideBalance", func(g *HouseholdGoal) {
				g.FundingSources = []GoalFundingSource{{SourceKind: GoalFundingSourceBudgetCash, SourceRef: HouseholdGoalBudgetCashRef, AllocationBps: 10000, OverrideBalance: &zeroUSD}}
			}, "/fundingSources/0/overrideBalance"},
			{"duplicate funding source", func(g *HouseholdGoal) {
				g.FundingSources = []GoalFundingSource{{SourceKind: GoalFundingSourceInvestmentAccount, SourceRef: "acct-1", AllocationBps: 5000}, {SourceKind: GoalFundingSourceInvestmentAccount, SourceRef: "acct-1", AllocationBps: 5000}}
			}, "/fundingSources/1/sourceRef"},
			{"funding source return out of range", func(g *HouseholdGoal) { g.FundingSources[0].ExpectedAnnualReturnBps = &badRet }, "/fundingSources/0/expectedAnnualReturnBps"},
			{"funding sources > 32", func(g *HouseholdGoal) {
				srcs := make([]GoalFundingSource, 33)
				for i := range srcs {
					srcs[i] = GoalFundingSource{SourceKind: GoalFundingSourceInvestmentAccount, SourceRef: fmt.Sprintf("acct-%02d", i), AllocationBps: 10000}
				}
				g.FundingSources = srcs
			}, "/fundingSources"},
			{"self dependency", func(g *HouseholdGoal) { g.DependsOnGoalIDs = []string{g.ID} }, "/dependsOnGoalIds/0"},
			{"duplicate dependency", func(g *HouseholdGoal) { g.DependsOnGoalIDs = []string{"goal-a", "goal-a"} }, "/dependsOnGoalIds/1"},
			{"manual progress invalid date", func(g *HouseholdGoal) {
				g.ManualProgressOverride = &GoalManualProgress{Amount: KnownBalance(zeroUSD), AsOf: "2026-02-30"}
			}, "/manualProgressOverride/asOf"},
			{"notes too long", func(g *HouseholdGoal) { g.Notes = strings.Repeat("x", 1025) }, "/notes"},
			{"notes secret label", func(g *HouseholdGoal) { g.Notes = "seed phrase: abandon ability able" }, "/notes"},
			{"notes BIP-39 phrase", func(g *HouseholdGoal) {
				g.Notes = "abandon ability able about above absent absorb abstract absurd abuse access accident"
			}, "/notes"},
			{"name secret hex key", func(g *HouseholdGoal) {
				g.Name = "Key 0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
			}, "/name"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				g := sampleHouseholdGoal()
				tc.mutate(&g)
				err := g.Validate()
				assertGoalInvalidPointer(t, err, tc.wantPtr)
				if strings.Contains(tc.name, "secret") || strings.Contains(tc.name, "BIP-39") {
					if strings.Contains(err.Error(), "abandon") || strings.Contains(err.Error(), "0123456789abcdef") {
						t.Fatalf("secret material echoed in error: %v", err)
					}
				}
			})
		}
	})

	t.Run("strict JSON rejection: unknown fields, duplicate keys, nulls, null elements", func(t *testing.T) {
		badJSON := []struct {
			name    string
			raw     string
			wantPtr string
		}{
			{
				name:    "unknown field on HouseholdGoal",
				raw:     `{"id":"g1","name":"Test","category":"retirement","status":"active","priority":"essential","cadence":"one_time","targetAmount":{"status":"unknown"},"flexibility":{"amountFlexibility":"fixed","timingFlexibility":"fixed"},"extra":1}`,
				wantPtr: "/extra",
			},
			{
				name:    "duplicate key on HouseholdGoal",
				raw:     `{"id":"g1","id":"g2","name":"Test","category":"retirement","status":"active","priority":"essential","cadence":"one_time","targetAmount":{"status":"unknown"},"flexibility":{"amountFlexibility":"fixed","timingFlexibility":"fixed"}}`,
				wantPtr: "/id",
			},
			{
				name:    "null optional field",
				raw:     `{"id":"g1","name":"Test","category":"retirement","status":"active","priority":"essential","cadence":"one_time","targetAmount":{"status":"unknown"},"targetDate":null,"flexibility":{"amountFlexibility":"fixed","timingFlexibility":"fixed"}}`,
				wantPtr: "/targetDate",
			},
			{
				name:    "null element in ownerEntityIds",
				raw:     `{"id":"g1","name":"Test","category":"retirement","status":"active","priority":"essential","cadence":"one_time","targetAmount":{"status":"unknown"},"flexibility":{"amountFlexibility":"fixed","timingFlexibility":"fixed"},"ownerEntityIds":["pat",null]}`,
				wantPtr: "/ownerEntityIds/1",
			},
			{
				name:    "null element in fundingSources",
				raw:     `{"id":"g1","name":"Test","category":"retirement","status":"active","priority":"essential","cadence":"one_time","targetAmount":{"status":"unknown"},"flexibility":{"amountFlexibility":"fixed","timingFlexibility":"fixed"},"fundingSources":[null]}`,
				wantPtr: "/fundingSources/0",
			},
			{
				name:    "blank targetDate string",
				raw:     `{"id":"g1","name":"Test","category":"retirement","status":"active","priority":"essential","cadence":"one_time","targetAmount":{"status":"unknown"},"targetDate":"  ","flexibility":{"amountFlexibility":"fixed","timingFlexibility":"fixed"}}`,
				wantPtr: "/targetDate",
			},
			{
				name:    "self dependency rejected at decode",
				raw:     `{"id":"g1","name":"Test","category":"retirement","status":"active","priority":"essential","cadence":"one_time","targetAmount":{"status":"unknown"},"flexibility":{"amountFlexibility":"fixed","timingFlexibility":"fixed"},"dependsOnGoalIds":["g1"]}`,
				wantPtr: "/dependsOnGoalIds/0",
			},
			{
				name:    "invalid targetDate rejected at decode",
				raw:     `{"id":"g1","name":"Test","category":"retirement","status":"active","priority":"essential","cadence":"one_time","targetAmount":{"status":"unknown"},"targetDate":"2026-02-30","flexibility":{"amountFlexibility":"fixed","timingFlexibility":"fixed"}}`,
				wantPtr: "/targetDate",
			},
			{
				name:    "invalid category enum rejected at decode",
				raw:     `{"id":"g1","name":"Test","category":"yacht","status":"active","priority":"essential","cadence":"one_time","targetAmount":{"status":"unknown"},"flexibility":{"amountFlexibility":"fixed","timingFlexibility":"fixed"}}`,
				wantPtr: "/category",
			},
			{
				name:    "secret-bearing notes rejected at decode",
				raw:     `{"id":"g1","name":"Test","category":"retirement","status":"active","priority":"essential","cadence":"one_time","targetAmount":{"status":"unknown"},"flexibility":{"amountFlexibility":"fixed","timingFlexibility":"fixed"},"notes":"seed phrase: abandon ability able"}`,
				wantPtr: "/notes",
			},
			{
				name:    "invalid recurrence rejected at decode",
				raw:     `{"id":"g1","name":"Test","category":"retirement","status":"active","priority":"essential","cadence":"recurring","recurrence":{"frequency":"weekly","occurrenceCount":4},"targetAmount":{"status":"unknown"},"flexibility":{"amountFlexibility":"fixed","timingFlexibility":"fixed"}}`,
				wantPtr: "/recurrence/frequency",
			},
			{
				name:    "inverted targetDateRange rejected at decode",
				raw:     `{"id":"g1","name":"Test","category":"retirement","status":"active","priority":"essential","cadence":"one_time","targetAmount":{"status":"unknown"},"targetDateRange":{"earliest":"2032-01-01","latest":"2031-01-01"},"flexibility":{"amountFlexibility":"fixed","timingFlexibility":"fixed"}}`,
				wantPtr: "/targetDateRange/latest",
			},
			{
				name:    "invalid manualProgressOverride date rejected at decode",
				raw:     `{"id":"g1","name":"Test","category":"retirement","status":"active","priority":"essential","cadence":"one_time","targetAmount":{"status":"unknown"},"flexibility":{"amountFlexibility":"fixed","timingFlexibility":"fixed"},"manualProgressOverride":{"amount":{"status":"known","value":{"currency":"USD","amount":"100.00"}},"asOf":"2026-02-30"}}`,
				wantPtr: "/manualProgressOverride/asOf",
			},
		}
		for _, tc := range badJSON {
			t.Run(tc.name, func(t *testing.T) {
				g := HouseholdGoal{ID: "sentinel-unchanged"}
				err := json.Unmarshal([]byte(tc.raw), &g)
				assertGoalInvalidPointer(t, err, tc.wantPtr)
				if g.ID != "sentinel-unchanged" {
					t.Fatalf("failed Unmarshal mutated receiver: got ID %q", g.ID)
				}
			})
		}
	})

	t.Run("SaveHouseholdGoalRequest and sibling request decode validation", func(t *testing.T) {
		badSaveReqs := []struct {
			name    string
			raw     string
			wantPtr string
		}{
			{
				name:    "nested payload self dependency",
				raw:     `{"payload":{"id":"g1","name":"Test","category":"retirement","status":"active","priority":"essential","cadence":"one_time","targetAmount":{"status":"unknown"},"flexibility":{"amountFlexibility":"fixed","timingFlexibility":"fixed"},"dependsOnGoalIds":["g1"]},"effectiveAt":"2026-06-30"}`,
				wantPtr: "/payload/dependsOnGoalIds/0",
			},
			{
				name:    "nested payload invalid date",
				raw:     `{"payload":{"id":"g1","name":"Test","category":"retirement","status":"active","priority":"essential","cadence":"one_time","targetAmount":{"status":"unknown"},"targetDate":"2200-01-01","flexibility":{"amountFlexibility":"fixed","timingFlexibility":"fixed"}},"effectiveAt":"2026-06-30"}`,
				wantPtr: "/payload/targetDate",
			},
			{
				name:    "nested payload invalid enum",
				raw:     `{"payload":{"id":"g1","name":"Test","category":"retirement","status":"paused","priority":"essential","cadence":"one_time","targetAmount":{"status":"unknown"},"flexibility":{"amountFlexibility":"fixed","timingFlexibility":"fixed"}},"effectiveAt":"2026-06-30"}`,
				wantPtr: "/payload/status",
			},
			{
				name:    "nested payload secret notes",
				raw:     `{"payload":{"id":"g1","name":"Test","category":"retirement","status":"active","priority":"essential","cadence":"one_time","targetAmount":{"status":"unknown"},"flexibility":{"amountFlexibility":"fixed","timingFlexibility":"fixed"},"notes":"seed phrase: abandon ability able"},"effectiveAt":"2026-06-30"}`,
				wantPtr: "/payload/notes",
			},
			{
				name:    "invalid effectiveAt on SaveHouseholdGoalRequest",
				raw:     `{"payload":{"id":"g1","name":"Test","category":"retirement","status":"active","priority":"essential","cadence":"one_time","targetAmount":{"status":"unknown"},"flexibility":{"amountFlexibility":"fixed","timingFlexibility":"fixed"}},"effectiveAt":"2026-02-30"}`,
				wantPtr: "/effectiveAt",
			},
		}
		for _, tc := range badSaveReqs {
			t.Run(tc.name, func(t *testing.T) {
				req := SaveHouseholdGoalRequest{EffectiveAt: "sentinel"}
				err := json.Unmarshal([]byte(tc.raw), &req)
				assertGoalInvalidPointer(t, err, tc.wantPtr)
				if req.EffectiveAt != "sentinel" {
					t.Fatalf("failed SaveHouseholdGoalRequest Unmarshal mutated receiver: %+v", req)
				}
			})
		}

		var getReq GetHouseholdGoalRequest
		assertGoalInvalidPointer(t, json.Unmarshal([]byte(`{"id":"-bad"}`), &getReq), "/id")
		assertGoalInvalidPointer(t, json.Unmarshal([]byte(`{"id":"g1","asOf":"2026-02-30"}`), &getReq), "/asOf")

		var listReq ListHouseholdGoalsRequest
		assertGoalInvalidPointer(t, json.Unmarshal([]byte(`{"category":"bad"}`), &listReq), "/category")
		assertGoalInvalidPointer(t, json.Unmarshal([]byte(`{"status":"bad"}`), &listReq), "/status")
		assertGoalInvalidPointer(t, json.Unmarshal([]byte(`{"priority":"bad"}`), &listReq), "/priority")

		var archReq ArchiveHouseholdGoalRequest
		assertGoalInvalidPointer(t, json.Unmarshal([]byte(`{"id":"g1","effectiveAt":"2026-06-30","expectedRevision":"0"}`), &archReq), "/expectedRevision")
	})

	t.Run("Save, Get, List, Archive request structs strict decoding and validation", func(t *testing.T) {
		g := sampleHouseholdGoal()
		saveReq := SaveHouseholdGoalRequest{
			Payload:       g,
			EffectiveAt:   "2026-06-30",
			ActorEntityID: "pat",
		}
		saveCanon, err := saveReq.Canonical()
		if err != nil {
			t.Fatalf("SaveHouseholdGoalRequest.Canonical failed: %v", err)
		}
		rawSave, err := json.Marshal(saveCanon)
		if err != nil {
			t.Fatalf("Marshal saveReq failed: %v", err)
		}
		var rtSave SaveHouseholdGoalRequest
		if err := json.Unmarshal(rawSave, &rtSave); err != nil {
			t.Fatalf("Unmarshal saveReq failed: %v", err)
		}
		if err := rtSave.Validate(); err != nil {
			t.Fatalf("rtSave.Validate failed: %v", err)
		}

		// GetHouseholdGoalRequest
		var getReq GetHouseholdGoalRequest
		if err := json.Unmarshal([]byte(`{"id":"goal-education","asOf":"2026-06-30"}`), &getReq); err != nil {
			t.Fatalf("Unmarshal getReq failed: %v", err)
		}
		if err := getReq.Validate(); err != nil {
			t.Fatalf("getReq.Validate failed: %v", err)
		}
		assertGoalInvalidPointer(t, json.Unmarshal([]byte(`{"id":"goal-education","asOf":""}`), &getReq), "/asOf")

		// ListHouseholdGoalsRequest
		var listReq ListHouseholdGoalsRequest
		if err := json.Unmarshal([]byte(`{"asOf":"2026-06-30","category":"education","status":"active","priority":"important","entityId":"pat","includeArchived":true}`), &listReq); err != nil {
			t.Fatalf("Unmarshal listReq failed: %v", err)
		}
		if err := listReq.Validate(); err != nil {
			t.Fatalf("listReq.Validate failed: %v", err)
		}
		if !listReq.IncludeArchived {
			t.Fatal("expected IncludeArchived=true")
		}
		assertGoalInvalidPointer(t, json.Unmarshal([]byte(`{"includeArchived":null}`), &listReq), "/includeArchived")
		assertGoalInvalidPointer(t, ListHouseholdGoalsRequest{Category: "bad"}.Validate(), "/category")
		assertGoalInvalidPointer(t, ListHouseholdGoalsRequest{Status: "bad"}.Validate(), "/status")
		assertGoalInvalidPointer(t, ListHouseholdGoalsRequest{Priority: "bad"}.Validate(), "/priority")

		// ArchiveHouseholdGoalRequest
		var archReq ArchiveHouseholdGoalRequest
		if err := json.Unmarshal([]byte(`{"id":"goal-education","effectiveAt":"2026-07-01","expectedRevision":"1","actorEntityId":"pat"}`), &archReq); err != nil {
			t.Fatalf("Unmarshal archReq failed: %v", err)
		}
		if err := archReq.Validate(); err != nil {
			t.Fatalf("archReq.Validate failed: %v", err)
		}
		assertGoalInvalidPointer(t, ArchiveHouseholdGoalRequest{ID: "goal-education", EffectiveAt: "2026-07-01", ExpectedRevision: "0"}.Validate(), "/expectedRevision")
	})
}

func TestGoalPriority(t *testing.T) {
	t.Parallel()

	goals := []HouseholdGoal{
		{ID: "goal-tbd-b", Priority: GoalPriorityAspirational, PriorityRank: 0},
		{ID: "goal-home-down-payment", Priority: GoalPriorityImportant, PriorityRank: 2, TargetDate: "2028-06-30"},
		{ID: "goal-unranked-range", Priority: GoalPriorityImportant, PriorityRank: 0, TargetDateRange: &GoalDateRange{Earliest: "2027-01-01", Latest: "2029-01-01"}},
		{ID: "goal-unranked-later", Priority: GoalPriorityImportant, PriorityRank: 0, TargetDate: "2028-01-01"},
		{ID: "goal-unranked-tbd", Priority: GoalPriorityImportant, PriorityRank: 0},
		{ID: "goal-education", Priority: GoalPriorityImportant, PriorityRank: 1, TargetDate: "2031-06-30"},
		{ID: "goal-retirement", Priority: GoalPriorityEssential, PriorityRank: 2, TargetDate: "2036-06-30"},
		{ID: "goal-emergency", Priority: GoalPriorityEssential, PriorityRank: 1},
		{ID: "goal-tbd-a", Priority: GoalPriorityAspirational, PriorityRank: 0},
	}

	sorted := SortHouseholdGoalsByPriority(goals)
	gotIDs := make([]string, len(sorted))
	for i, g := range sorted {
		gotIDs[i] = g.ID
	}
	wantIDs := []string{
		"goal-emergency",         // essential, rank 1
		"goal-retirement",        // essential, rank 2
		"goal-education",         // important, rank 1
		"goal-home-down-payment", // important, rank 2
		"goal-unranked-range",    // important, rank 0 (MaxInt), earliest 2027-01-01
		"goal-unranked-later",    // important, rank 0 (MaxInt), targetDate 2028-01-01
		"goal-unranked-tbd",      // important, rank 0 (MaxInt), "" last
		"goal-tbd-a",             // aspirational, rank 0, "", idAsc a < b
		"goal-tbd-b",             // aspirational, rank 0, "", idAsc
	}
	if !slices.Equal(gotIDs, wantIDs) {
		t.Fatalf("priority sort order:\ngot:  %v\nwant: %v", gotIDs, wantIDs)
	}
	// Verify input slice was not mutated.
	if goals[0].ID != "goal-tbd-b" {
		t.Fatal("SortHouseholdGoalsByPriority mutated caller slice")
	}

	// PrimaryGoalFundingSourceIndex tie-break and highest contribution selection.
	c200 := USDFromCents(20_000)
	c0 := USDFromCents(0)
	sources := []GoalFundingSource{
		{SourceKind: GoalFundingSourceInvestmentAccount, SourceRef: "brok-joint", AllocationBps: 4000, PlannedMonthlyContribution: &c0},
		{SourceKind: GoalFundingSourceInvestmentAccount, SourceRef: "edu-529-maya", AllocationBps: 10000, PlannedMonthlyContribution: &c200},
	}
	if idx := PrimaryGoalFundingSourceIndex(sources); idx != 1 {
		t.Fatalf("PrimaryGoalFundingSourceIndex = %d, want 1", idx)
	}
	tieSources := []GoalFundingSource{
		{SourceKind: GoalFundingSourceInvestmentAccount, SourceRef: "a", AllocationBps: 10000},
		{SourceKind: GoalFundingSourceInvestmentAccount, SourceRef: "b", AllocationBps: 10000},
	}
	if idx := PrimaryGoalFundingSourceIndex(tieSources); idx != 0 {
		t.Fatalf("PrimaryGoalFundingSourceIndex tie = %d, want 0", idx)
	}
	if idx := PrimaryGoalFundingSourceIndex(nil); idx != -1 {
		t.Fatalf("PrimaryGoalFundingSourceIndex empty = %d, want -1", idx)
	}
}

func TestGoalCycle(t *testing.T) {
	t.Parallel()

	t.Run("acyclic diamond DAG and external dependencies pass", func(t *testing.T) {
		goals := []HouseholdGoal{
			{ID: "goal-d", DependsOnGoalIDs: []string{"goal-b", "goal-c"}},
			{ID: "goal-b", DependsOnGoalIDs: []string{"goal-a"}},
			{ID: "goal-c", DependsOnGoalIDs: []string{"goal-a", "goal-external"}},
			{ID: "goal-a"},
		}
		if cycle, found := DetectHouseholdGoalDependencyCycle(goals); found {
			t.Fatalf("unexpected cycle %v in acyclic DAG", cycle)
		}
		if err := ValidateHouseholdGoalDependencyDAG(goals); err != nil {
			t.Fatalf("ValidateHouseholdGoalDependencyDAG failed on acyclic DAG: %v", err)
		}
	})

	t.Run("direct self-loop detected", func(t *testing.T) {
		goals := []HouseholdGoal{
			{ID: "goal-a", DependsOnGoalIDs: []string{"goal-a"}},
		}
		cycle, found := DetectHouseholdGoalDependencyCycle(goals)
		if !found || !slices.Equal(cycle, []string{"goal-a", "goal-a"}) {
			t.Fatalf("got cycle (%v, %v), want ([goal-a goal-a], true)", cycle, found)
		}
		assertGoalInvalidPointer(t, ValidateHouseholdGoalDependencyDAG(goals), "/dependsOnGoalIds")
	})

	t.Run("2-node cycle detected deterministically", func(t *testing.T) {
		goals := []HouseholdGoal{
			{ID: "goal-b", DependsOnGoalIDs: []string{"goal-a"}},
			{ID: "goal-a", DependsOnGoalIDs: []string{"goal-b"}},
		}
		cycle, found := DetectHouseholdGoalDependencyCycle(goals)
		if !found || !slices.Equal(cycle, []string{"goal-a", "goal-b", "goal-a"}) {
			t.Fatalf("got cycle (%v, %v), want ([goal-a goal-b goal-a], true)", cycle, found)
		}
		assertGoalInvalidPointer(t, ValidateHouseholdGoalDependencyDAG(goals), "/dependsOnGoalIds")
	})

	t.Run("3-node multi-hop cycle in disconnected subgraph detected", func(t *testing.T) {
		goals := []HouseholdGoal{
			{ID: "goal-ok-1"},
			{ID: "goal-ok-2", DependsOnGoalIDs: []string{"goal-ok-1"}},
			{ID: "goal-z", DependsOnGoalIDs: []string{"goal-x"}},
			{ID: "goal-y", DependsOnGoalIDs: []string{"goal-z"}},
			{ID: "goal-x", DependsOnGoalIDs: []string{"goal-y"}},
		}
		cycle, found := DetectHouseholdGoalDependencyCycle(goals)
		if !found || !slices.Equal(cycle, []string{"goal-x", "goal-y", "goal-z", "goal-x"}) {
			t.Fatalf("got cycle (%v, %v), want ([goal-x goal-y goal-z goal-x], true)", cycle, found)
		}
		assertGoalInvalidPointer(t, ValidateHouseholdGoalDependencyDAG(goals), "/dependsOnGoalIds")
	})
}
