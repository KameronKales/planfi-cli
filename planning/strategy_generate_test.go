package planning

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
)

type strategyGenerateWriterSpy struct {
	inner     household.Store
	allowSeed bool
	writes    int
}

func (s *strategyGenerateWriterSpy) View(ctx context.Context, fn func(household.Reader) error) error {
	return s.inner.View(ctx, fn)
}

func (s *strategyGenerateWriterSpy) Update(ctx context.Context, fn func(household.Writer) error) error {
	if !s.allowSeed {
		s.writes++
		return errors.New("unexpected write during GenerateCandidateStrategies")
	}
	return s.inner.Update(ctx, fn)
}

func (s *strategyGenerateWriterSpy) Close() error { return s.inner.Close() }

func makeGenTestAction(
	id, digest string,
	cashCents int64,
	nwCents int64,
	opts ...func(*CandidateFinancialAction),
) CandidateFinancialAction {
	act := CandidateFinancialAction{
		ID:               id,
		Kind:             "custom_allocation",
		SourceOp:         "caller_supplied",
		Title:            "Action " + id,
		Summary:          "Synthetic generator candidate action " + id,
		AffectedAccounts: []string{"checking"},
		AffectedEntities: []string{"pat"},
		ResourceEffects:  []ActionResourceEffect{},
		BucketEffects:    []ActionBucketEffect{},
		Horizon: ActionHorizon{
			StartDate:     "2026-06-15",
			EndDate:       "2026-12-31",
			HorizonMonths: 12,
		},
		ExpectedNetWorthDelta: KnownBalance(USDFromCents(nwCents)),
		GoalIDs:               []string{},
		EvidenceRefs:          []string{},
		DependsOn:             []string{},
		IncompatibleWith:      []string{},
		Authorization: ActionAuthorizationSpec{
			Requirement: StrategyAuthExplicitHumanApproval,
		},
		Provenance: ActionEngineProvenance{
			HouseholdStateDigest: digest,
			AsOf:                 "2026-06-15",
			Caveats:              []string{},
		},
	}
	if cashCents > 0 {
		act.ResourceEffects = append(act.ResourceEffects, ActionResourceEffect{
			ResourceRef:   StrategyResourceHouseholdCash,
			Amount:        USDFromCents(cashCents),
			Timing:        StrategyTimingUpfront,
			Direction:     StrategyDirectionDebit,
			EffectiveDate: "2026-06-15",
		})
	}
	for _, opt := range opts {
		opt(&act)
	}
	return act
}

func seedGeneratorHousehold(t *testing.T, cashCents, billCents, floorCents, targetCents int64, includeTaxPos bool) (*Household, *strategyGenerateWriterSpy, string) {
	t.Helper()
	ctx := context.Background()
	spy := &strategyGenerateWriterSpy{inner: memory.New(), allowSeed: true}
	h, err := WithStore(spy)
	if err != nil {
		t.Fatalf("WithStore: %v", err)
	}
	t.Cleanup(func() { _ = h.Close() })

	if _, err := h.SetOpeningCash(ctx, "2026-06-15", USDFromCents(cashCents), ""); err != nil {
		t.Fatalf("SetOpeningCash: %v", err)
	}
	if billCents > 0 {
		if _, err := h.SaveEntry(ctx, Entry{
			ID:        "june-bill",
			Name:      "Scheduled June Bill",
			Kind:      Expense,
			Frequency: Once,
			StartDate: "2026-06-25",
			Amount:    USDFromCents(billCents),
		}, ""); err != nil {
			t.Fatalf("SaveEntry: %v", err)
		}
	}
	if floorCents > 0 || targetCents > 0 {
		if _, err := h.SaveHouseholdMandate(ctx, SaveHouseholdMandateRequest{
			EffectiveAt: "2026-01-01",
			Payload: HouseholdMandate{
				CashReserveFloor:            USDFromCents(floorCents),
				CashReserveTarget:           USDFromCents(targetCents),
				MonthlyInvestTarget:         USDFromCents(100000),
				AllocationTargets:           []MandateAllocationTarget{{AssetClass: "us_equity", TargetBps: 6000, BandBps: 500}, {AssetClass: "bonds", TargetBps: 4000, BandBps: 500}},
				MaxSingleStockBps:           1500,
				MinUmbrellaCoverageRatioBps: 10000,
				TaxPriorityOrder:            []string{"emergency_cash", "high_interest_debt", "hsa", "529"},
				AlertMaterialityUSD:         USDFromCents(10000),
				FamilyPriorities:            []string{"Preserve cash reserve floor"},
			},
		}); err != nil {
			t.Fatalf("SaveHouseholdMandate: %v", err)
		}
	}
	if includeTaxPos {
		if _, err := h.SaveTaxYearPosition(ctx, SaveTaxYearPositionRequest{
			EffectiveAt: "2026-01-01",
			Payload: TaxYearPosition{
				TaxYear:      2026,
				FilingStatus: TaxYearFilingStatusMarriedJoint,
			},
		}); err != nil {
			t.Fatalf("SaveTaxYearPosition: %v", err)
		}
	}
	state, err := h.StateSummary(ctx)
	if err != nil {
		t.Fatalf("StateSummary: %v", err)
	}
	return h, spy, state.Digest
}

func TestGenerateCandidateStrategies(t *testing.T) {
	ctx := context.Background()

	t.Run("determinism_pruning_custom_strategies_and_writer_spy", func(t *testing.T) {
		// Opening cash $25,000 - $2,000 bill = $23,000 trough - $15,000 floor = $8,000 deployableCash.
		h, spy, digest := seedGeneratorHousehold(t, 2500000, 200000, 1500000, 2000000, false)
		spy.allowSeed = false

		// Pool of 4 actions (2^4 - 1 = 15 total subsets):
		// - act-a ($5,000 cash, +$850 NW)
		// - act-b ($3,000 cash, +$450 NW) -> compatible with act-a ($8,000 exact floor!)
		// - act-c ($4,500 cash, +$950 NW, incompatibleWith: [act-b])
		// - act-d ($1,000 cash, +$200 NW, dependsOn: [act-a])
		//
		// Let's independently derive every subset of size 1..4:
		// Size 1:
		//   [a]       ($5,000 <= $8,000) -> SURVIVES
		//   [b]       ($3,000 <= $8,000) -> SURVIVES
		//   [c]       ($4,500 <= $8,000) -> SURVIVES
		//   [d]       missing dep [a]    -> PRUNED (1)
		// Size 2:
		//   [a,b]     ($8,000 <= $8,000) -> SURVIVES (+$1,300 NW)
		//   [a,c]     ($9,500 >  $8,000) -> PRUNED (2)
		//   [a,d]     ($6,000 <= $8,000) -> SURVIVES (+$1,050 NW)
		//   [b,c]     incompatibleWith   -> PRUNED (3)
		//   [b,d]     missing dep [a]    -> PRUNED (4)
		//   [c,d]     missing dep [a]    -> PRUNED (5)
		// Size 3:
		//   [a,b,c]   incompatibleWith   -> PRUNED (6)
		//   [a,b,d]   ($9,000 >  $8,000) -> PRUNED (7)
		//   [a,c,d]   ($10,500 > $8,000) -> PRUNED (8)
		//   [b,c,d]   incompatibleWith   -> PRUNED (9)
		// Size 4:
		//   [a,b,c,d] incompatibleWith   -> PRUNED (10)
		//
		// Exact summary: candidatePoolCount=4, totalPossibleSubsets=15,
		// combinationsEvaluated=5, prunedInfeasibleCount=10, truncatedByBounds=false.
		actions := []CandidateFinancialAction{
			makeGenTestAction("act-a", digest, 500000, 85000),
			makeGenTestAction("act-b", digest, 300000, 45000),
			makeGenTestAction("act-c", digest, 450000, 95000, func(a *CandidateFinancialAction) {
				a.IncompatibleWith = []string{"act-b"}
			}),
			makeGenTestAction("act-d", digest, 100000, 20000, func(a *CandidateFinancialAction) {
				a.DependsOn = []string{"act-a"}
			}),
		}

		// Caller also supplies an over-budget custom strategy [act-a, act-c] ($9,500 > $8,000)
		// to verify custom strategies are NEVER silently dropped and are evaluated verbatim.
		customStrategies := []CompositeStrategy{
			{
				ID:        "custom-over-budget",
				Name:      "Caller over-budget debt plus HSA",
				ActionIDs: []string{"act-a", "act-c"},
			},
		}

		req := GenerateCandidateStrategiesRequest{
			AsOf:                    "2026-06-15",
			CashHorizonThroughMonth: "2026-07",
			CustomActions:           actions,
			CustomStrategies:        customStrategies,
			IncludeDecisionDrafts:   false,
		}

		res1, err := h.GenerateCandidateStrategies(ctx, req)
		if err != nil {
			t.Fatalf("GenerateCandidateStrategies run 1: %v", err)
		}
		res2, err := h.GenerateCandidateStrategies(ctx, req)
		if err != nil {
			t.Fatalf("GenerateCandidateStrategies run 2: %v", err)
		}

		raw1, err := json.Marshal(res1)
		if err != nil {
			t.Fatal(err)
		}
		raw2, err := json.Marshal(res2)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(raw1, raw2) {
			t.Fatalf("INV-0009-07 determinism violation: repeated runs differed:\nrun1=%s\nrun2=%s", raw1, raw2)
		}

		// Unconditional optimalityClaim and explicit rankingBasis without "recommended".
		if res1.OptimalityClaim != StrategyGenerateOptimalityClaim {
			t.Fatalf("optimalityClaim = %q, want %q", res1.OptimalityClaim, StrategyGenerateOptimalityClaim)
		}
		if !slices.Equal(res1.RankingBasis, DefaultStrategyRankingBasis()) {
			t.Fatalf("rankingBasis = %v, want %v", res1.RankingBasis, DefaultStrategyRankingBasis())
		}
		if strings.Contains(string(raw1), `"recommended"`) {
			t.Fatalf("response unexpectedly contains forbidden recommended label: %s", raw1)
		}

		// Exact searchSpaceSummary verification.
		wantSummary := StrategySearchSpaceSummary{
			CandidatePoolCount:    4,
			TotalPossibleSubsets:  15,
			CombinationsEvaluated: 5,
			PrunedInfeasibleCount: 10,
			TruncatedByBounds:     false,
		}
		if res1.SearchSpaceSummary != wantSummary {
			t.Fatalf("searchSpaceSummary = %+v, want %+v", res1.SearchSpaceSummary, wantSummary)
		}

		// 5 generated + 1 custom = 6 evaluations, ranked 1..6.
		if len(res1.GeneratedStrategies) != 5 {
			t.Fatalf("generatedStrategies len = %d, want 5", len(res1.GeneratedStrategies))
		}
		if len(res1.Evaluations) != 6 {
			t.Fatalf("evaluations len = %d, want 6", len(res1.Evaluations))
		}
		// Rank #1 must be [act-a, act-b] (+$1,300.00 NW, feasible at exact $8,000.00 floor).
		if !res1.Evaluations[0].Feasible || !slices.Equal(res1.Evaluations[0].ActionIDs, []string{"act-a", "act-b"}) {
			t.Fatalf("rank #1 = feasible:%v actions:%v, want feasible [act-a act-b]",
				res1.Evaluations[0].Feasible, res1.Evaluations[0].ActionIDs)
		}
		if nw, ok := res1.Evaluations[0].NetWorthImpact.Value(); !ok || nw.Cents() != 130000 {
			t.Fatalf("rank #1 netWorthImpact = %+v, want $1,300.00", res1.Evaluations[0].NetWorthImpact)
		}
		// Rank #2 must be [act-a, act-d] (+$1,050.00 NW, feasible $6,000.00).
		if !slices.Equal(res1.Evaluations[1].ActionIDs, []string{"act-a", "act-d"}) {
			t.Fatalf("rank #2 actions = %v, want [act-a act-d]", res1.Evaluations[1].ActionIDs)
		}
		// Rank #6 must be caller's custom-over-budget strategy (infeasible by $1,500.00).
		lastEval := res1.Evaluations[5]
		if lastEval.StrategyID != "custom-over-budget" || lastEval.Feasible || lastEval.Rank != 6 {
			t.Fatalf("rank #6 = id:%q feasible:%v rank:%d, want custom-over-budget infeasible rank 6",
				lastEval.StrategyID, lastEval.Feasible, lastEval.Rank)
		}
		// Default includeDecisionDrafts=false omits drafts.
		for _, ev := range res1.Evaluations {
			if ev.DecisionRecordDraft != nil {
				t.Fatalf("unexpected decisionRecordDraft when includeDecisionDrafts=false on %s", ev.StrategyID)
			}
		}

		// Verify verbatim parity with EvaluateCompositeStrategies on the exact same strategy list.
		allStrategies := make([]CompositeStrategy, 0, len(res1.Evaluations))
		stratByID := make(map[string]CompositeStrategy, len(res1.GeneratedStrategies)+len(customStrategies))
		for _, gs := range res1.GeneratedStrategies {
			stratByID[gs.ID] = gs
		}
		for _, cs := range customStrategies {
			stratByID[cs.ID] = cs
		}
		for _, ev := range res1.Evaluations {
			allStrategies = append(allStrategies, stratByID[ev.StrategyID])
		}
		directEval, err := h.EvaluateCompositeStrategies(ctx, EvaluateCompositeStrategiesRequest{
			AsOf:                    "2026-06-15",
			CashHorizonThroughMonth: "2026-07",
			Actions:                 res1.CandidateActions,
			Strategies:              allStrategies,
		})
		if err != nil {
			t.Fatalf("direct EvaluateCompositeStrategies: %v", err)
		}
		genEvalBytes, _ := json.Marshal(res1.Evaluations)
		directEvalBytes, _ := json.Marshal(directEval.Evaluations)
		if !bytes.Equal(genEvalBytes, directEvalBytes) {
			t.Fatalf("generator evaluations diverged from EvaluateCompositeStrategies verbatim output")
		}
		if res1.Receipt == nil || res1.Receipt.IntegrityDigest != directEval.Receipt.IntegrityDigest {
			t.Fatalf("generator receipt digest = %v, want %s", res1.Receipt, directEval.Receipt.IntegrityDigest)
		}

		// Receipt round-trips cleanly through CheckStrategyStaleness as fresh.
		reevalTrue := true
		topStrat := stratByID[res1.Evaluations[0].StrategyID]
		staleRes, err := h.CheckStrategyStaleness(ctx, CheckStrategyStalenessRequest{
			AsOf:                  "2026-06-15",
			Receipt:               *res1.Receipt,
			StrategyID:            topStrat.ID,
			ReevaluateFeasibility: &reevalTrue,
			Actions:               res1.CandidateActions,
			Strategy:              &topStrat,
		})
		if err != nil {
			t.Fatalf("CheckStrategyStaleness on generator receipt: %v", err)
		}
		if staleRes.Status != StrategyStalenessFresh || !staleRes.Reevaluated {
			t.Fatalf("staleness = status:%s reevaluated:%v reasons:%v, want fresh+reevaluated",
				staleRes.Status, staleRes.Reevaluated, staleRes.Reasons)
		}

		// Writer-spy zero-writes verification.
		if spy.writes != 0 {
			t.Fatalf("INV-0009-06 violation: writer-spy recorded %d writes, want 0", spy.writes)
		}
		stateAfter, err := h.StateSummary(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if stateAfter.Digest != digest {
			t.Fatalf("HouseholdState.Digest mutated: %s -> %s", digest, stateAfter.Digest)
		}
	})

	t.Run("tight_bounds_truncation_and_256_ceiling", func(t *testing.T) {
		// High deployable cash so no subsets are cash-pruned; test all 4 truncation bounds.
		h, spy, digest := seedGeneratorHousehold(t, 50000000, 0, 1000000, 1000000, false)
		spy.allowSeed = false

		// 10 independent actions.
		actions := make([]CandidateFinancialAction, 10)
		for i := range actions {
			actions[i] = makeGenTestAction(fmt.Sprintf("act-%02d", i+1), digest, 10000, int64((i+1)*1000))
		}

		// (a) Tight maxCandidateActions=3 (truncates 10->3), maxActionsPerStrategy=2 (truncates k=3),
		// maxEvaluatedCombinations=4, maxGeneratedStrategies=2.
		resTight, err := h.GenerateCandidateStrategies(ctx, GenerateCandidateStrategiesRequest{
			AsOf:                     "2026-06-15",
			CashHorizonThroughMonth:  "2026-06",
			CustomActions:            actions,
			MaxCandidateActions:      3,
			MaxActionsPerStrategy:    2,
			MaxEvaluatedCombinations: 4,
			MaxGeneratedStrategies:   2,
		})
		if err != nil {
			t.Fatalf("tight bounds GenerateCandidateStrategies: %v", err)
		}
		if resTight.SearchSpaceSummary.CandidatePoolCount != 3 ||
			resTight.SearchSpaceSummary.TotalPossibleSubsets != 7 ||
			resTight.SearchSpaceSummary.CombinationsEvaluated != 4 ||
			resTight.SearchSpaceSummary.PrunedInfeasibleCount != 0 ||
			!resTight.SearchSpaceSummary.TruncatedByBounds {
			t.Fatalf("unexpected tight searchSpaceSummary: %+v", resTight.SearchSpaceSummary)
		}
		if len(resTight.GeneratedStrategies) != 2 || len(resTight.Evaluations) != 2 {
			t.Fatalf("tight generated/evaluations len = %d/%d, want 2/2", len(resTight.GeneratedStrategies), len(resTight.Evaluations))
		}

		// (b) 10 actions with maxCandidateActions=10, maxActionsPerStrategy=6, default 256 ceiling:
		// Total subsets of k=1..6 out of 10 is C(10,1)+...+C(10,6) = 847 > 256,
		// so hard engine ceiling stops at exactly 256 evaluated combinations and returns top 12.
		resCeil, err := h.GenerateCandidateStrategies(ctx, GenerateCandidateStrategiesRequest{
			AsOf:                    "2026-06-15",
			CashHorizonThroughMonth: "2026-06",
			CustomActions:           actions,
			MaxCandidateActions:     10,
			MaxActionsPerStrategy:   6,
		})
		if err != nil {
			t.Fatalf("256 ceiling GenerateCandidateStrategies: %v", err)
		}
		if resCeil.SearchSpaceSummary.CandidatePoolCount != 10 ||
			resCeil.SearchSpaceSummary.TotalPossibleSubsets != 1023 ||
			resCeil.SearchSpaceSummary.CombinationsEvaluated != 256 ||
			!resCeil.SearchSpaceSummary.TruncatedByBounds {
			t.Fatalf("unexpected 256 ceiling searchSpaceSummary: %+v", resCeil.SearchSpaceSummary)
		}
		if len(resCeil.GeneratedStrategies) != StrategyGenerateDefaultMaxGeneratedStrategies {
			t.Fatalf("generatedStrategies len = %d, want %d", len(resCeil.GeneratedStrategies), StrategyGenerateDefaultMaxGeneratedStrategies)
		}
		if spy.writes != 0 {
			t.Fatalf("writer-spy recorded %d writes, want 0", spy.writes)
		}
	})

	t.Run("extracts_household_opportunities_and_evaluates_with_tax_stacking", func(t *testing.T) {
		// Seed a household with a live TaxYearPosition (so extractCandidateActionsTx
		// extracts opp:tax_year_position:missing_anchors:2026 inside the same view
		// snapshot) AND custom tax-stacking actions (Case 3: base $201,400 MFJ,
		// $5,700 deployable cash).
		h, spy, digest := seedGeneratorHousehold(t, 570000, 0, 0, 0, true)
		spy.allowSeed = false

		rothAct := makeGenTestAction("act-roth", digest, 0, 100000, func(a *CandidateFinancialAction) {
			a.Kind = "roth_conversion"
			a.TaxEffects = &ActionTaxEffects{
				TaxYear:                2026,
				OrdinaryIncomeDelta:    KnownBalance(USDFromCents(1000000)),
				TaxPaidFromResourceRef: StrategyResourceHouseholdCash,
			}
		})
		nsoAct := makeGenTestAction("act-nso", digest, 0, 150000, func(a *CandidateFinancialAction) {
			a.Kind = "custom_action"
			a.TaxEffects = &ActionTaxEffects{
				TaxYear:                2026,
				OrdinaryIncomeDelta:    KnownBalance(USDFromCents(1500000)),
				TaxPaidFromResourceRef: StrategyResourceHouseholdCash,
			}
		})
		baseIncome := USDFromCents(20140000)
		res, err := h.GenerateCandidateStrategies(ctx, GenerateCandidateStrategiesRequest{
			AsOf:                          "2026-06-15",
			CashHorizonThroughMonth:       "2026-06",
			BaselineTaxableOrdinaryIncome: &baseIncome,
			CustomActions:                 []CandidateFinancialAction{rothAct, nsoAct},
			IncludeDecisionDrafts:         true,
		})
		if err != nil {
			t.Fatalf("tax stacking GenerateCandidateStrategies: %v", err)
		}
		// 1 extracted action (opp:tax_year_position:missing_anchors:2026) + 2 custom actions
		// = 3 pool actions -> 2^3 - 1 = 7 subsets survive upfront cash pre-prune; then
		// evaluateCompositeStrategiesTx catches the $5,800 joint cash-tax outflow > $5,700
		// deployable cash on both bundles containing [act-nso, act-roth]!
		if res.SearchSpaceSummary.CandidatePoolCount != 3 || res.SearchSpaceSummary.CombinationsEvaluated != 7 {
			t.Fatalf("searchSpaceSummary = %+v, want pool=3 evaluated=7", res.SearchSpaceSummary)
		}
		var sawExtractedAction bool
		for _, act := range res.CandidateActions {
			if act.ID == "opp:tax_year_position:missing_anchors:2026" {
				sawExtractedAction = true
			}
		}
		if !sawExtractedAction {
			t.Fatalf("expected extracted opportunity action in candidateActions, got %+v", res.CandidateActions)
		}
		var infeasibleStackedCount, feasibleDraftCount int
		for _, ev := range res.Evaluations {
			hasRoth := slices.Contains(ev.ActionIDs, "act-roth")
			hasNSO := slices.Contains(ev.ActionIDs, "act-nso")
			if hasRoth && hasNSO {
				if ev.Feasible {
					t.Fatalf("expected stacked %v to be infeasible due to $5,800 cash-tax > $5,700 cash", ev.ActionIDs)
				}
				if inter, ok := ev.TaxSummary.TaxInteractionDelta.Value(); !ok || inter.Cents() != 20000 {
					t.Fatalf("stacked %v taxInteractionDelta = %+v, want +$200.00", ev.ActionIDs, ev.TaxSummary.TaxInteractionDelta)
				}
				infeasibleStackedCount++
			} else if ev.Feasible && ev.DecisionRecordDraft != nil {
				feasibleDraftCount++
			}
		}
		if infeasibleStackedCount != 2 {
			t.Fatalf("infeasibleStackedCount = %d, want 2", infeasibleStackedCount)
		}
		if feasibleDraftCount != 5 {
			t.Fatalf("feasibleDraftCount = %d, want 5", feasibleDraftCount)
		}
		if spy.writes != 0 {
			t.Fatalf("writer-spy recorded %d writes, want 0", spy.writes)
		}
	})

	t.Run("empty_household_returns_empty_evaluations_and_nil_receipt", func(t *testing.T) {
		h, spy, digest := seedGeneratorHousehold(t, 1000000, 0, 0, 0, false)
		spy.allowSeed = false

		res, err := h.GenerateCandidateStrategies(ctx, GenerateCandidateStrategiesRequest{
			AsOf:                    "2026-06-15",
			CashHorizonThroughMonth: "2026-06",
		})
		if err != nil {
			t.Fatalf("empty GenerateCandidateStrategies: %v", err)
		}
		if res.HouseholdStateDigest != digest ||
			res.OptimalityClaim != StrategyGenerateOptimalityClaim ||
			res.SearchSpaceSummary != (StrategySearchSpaceSummary{}) ||
			len(res.CandidateActions) != 0 ||
			len(res.GeneratedStrategies) != 0 ||
			len(res.Evaluations) != 0 ||
			res.Receipt != nil {
			t.Fatalf("unexpected empty result: %+v", res)
		}
		if spy.writes != 0 {
			t.Fatalf("writer-spy recorded %d writes, want 0", spy.writes)
		}
	})

	t.Run("over_limit_bounds_and_invalid_inputs_return_exact_rfc6901_pointers", func(t *testing.T) {
		h, _, _ := seedGeneratorHousehold(t, 1000000, 0, 0, 0, false)

		for _, tc := range []struct {
			name        string
			rawJSON     string
			wantPointer string
		}{
			{
				name:        "maxCandidateActions exceeds 12",
				rawJSON:     `{"asOf":"2026-06-15","maxCandidateActions":13}`,
				wantPointer: "/maxCandidateActions",
			},
			{
				name:        "maxCandidateActions zero",
				rawJSON:     `{"asOf":"2026-06-15","maxCandidateActions":0}`,
				wantPointer: "/maxCandidateActions",
			},
			{
				name:        "maxActionsPerStrategy exceeds 6",
				rawJSON:     `{"asOf":"2026-06-15","maxActionsPerStrategy":7}`,
				wantPointer: "/maxActionsPerStrategy",
			},
			{
				name:        "maxGeneratedStrategies exceeds 32",
				rawJSON:     `{"asOf":"2026-06-15","maxGeneratedStrategies":33}`,
				wantPointer: "/maxGeneratedStrategies",
			},
			{
				name:        "maxEvaluatedCombinations exceeds 256",
				rawJSON:     `{"asOf":"2026-06-15","maxEvaluatedCombinations":257}`,
				wantPointer: "/maxEvaluatedCombinations",
			},
			{
				name:        "maxEvaluatedCombinations negative",
				rawJSON:     `{"asOf":"2026-06-15","maxEvaluatedCombinations":-1}`,
				wantPointer: "/maxEvaluatedCombinations",
			},
			{
				name:        "unknown field rejected",
				rawJSON:     `{"asOf":"2026-06-15","optimalityClaim":"global_optimum"}`,
				wantPointer: "/optimalityClaim",
			},
			{
				name:        "invalid asOf rejected",
				rawJSON:     `{"asOf":"2026-13-40"}`,
				wantPointer: "/asOf",
			},
		} {
			var req GenerateCandidateStrategiesRequest
			err := json.Unmarshal([]byte(tc.rawJSON), &req)
			if err == nil {
				_, err = h.GenerateCandidateStrategies(ctx, req)
			}
			if err == nil {
				t.Fatalf("%s: expected error, got nil", tc.name)
			}
			gotPtr, _ := contractjson.Pointer(err)
			if gotPtr != tc.wantPointer {
				t.Errorf("%s: error.pointer = %q, want %q (err=%v)", tc.name, gotPtr, tc.wantPointer, err)
			}
		}

		// Custom strategy referencing missing action ID fails with RFC 6901 pointer.
		_, err := h.GenerateCandidateStrategies(ctx, GenerateCandidateStrategiesRequest{
			AsOf: "2026-06-15",
			CustomStrategies: []CompositeStrategy{
				{ID: "bad-custom", Name: "Missing action ref", ActionIDs: []string{"nonexistent-act"}},
			},
		})
		if err == nil {
			t.Fatal("expected error for unknown actionId in customStrategies")
		}
		if got, _ := contractjson.Pointer(err); got != "/customStrategies/0/actionIds/0" {
			t.Fatalf("customStrategies unknown action pointer = %q, want /customStrategies/0/actionIds/0 (err=%v)", got, err)
		}
	})
}
