package planning

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
)

const (
	strategyFeasibilityBothFeasible         = "both_feasible"
	strategyFeasibilityFeasibleVsInfeasible = "feasible_vs_infeasible"
	strategyFeasibilityInfeasibleVsFeasible = "infeasible_vs_feasible"
	strategyFeasibilityBothInfeasible       = "both_infeasible"

	strategyCaveatNWExcludesUnquantified  = "net_worth_impact_excludes_unquantified_actions"
	strategyCaveatNWAdjustedForTaxStack   = "net_worth_impact_adjusted_for_tax_interaction"
	strategyCaveatPartialMissingInputs    = "partial_evaluation_missing_inputs"
	strategyCaveatPartialUnsupportedElect = "partial_evaluation_unsupported_elections"
)

// EvaluateCompositeStrategies evaluates one or more competing multi-domain
// CompositeStrategy bundles inside ONE read-only h.db.View snapshot
// transaction against identical starting balances, revisions, and
// HouseholdState.Digest with zero storage writes (INV-0009-01, INV-0009-02,
// INV-0009-03, INV-0009-05, INV-0009-06).
//
// Joint federal ordinary cash-tax debits (taxPaidFromResourceRef) are computed
// first by evaluateStrategyTaxAndBuckets and fed directly into
// evaluateStrategyResourceConstraints so single-dollar resource conservation
// catches tax-stacking cash shortfalls. The result surfaces explicit
// RankingBasis without any "recommended" label and preserves caller strategy
// order alongside deterministic 1-based Rank.
func (h *Household) EvaluateCompositeStrategies(
	ctx context.Context,
	req EvaluateCompositeStrategiesRequest,
) (EvaluateCompositeStrategiesResult, error) {
	if err := ctx.Err(); err != nil {
		return EvaluateCompositeStrategiesResult{}, err
	}
	canon, err := req.Canonical()
	if err != nil {
		return EvaluateCompositeStrategiesResult{}, err
	}
	return transaction(ctx, h.db.View, func(tx household.Reader) (EvaluateCompositeStrategiesResult, error) {
		return evaluateCompositeStrategiesTx(ctx, tx, h.path, canon)
	})
}

// evaluateCompositeStrategiesTx executes multi-strategy evaluation inside an
// existing read-only household.Reader snapshot transaction so downstream
// callers (staleness re-evaluation, bounded candidate generation) reuse the
// exact same single-snapshot evaluation logic verbatim.
func evaluateCompositeStrategiesTx(
	ctx context.Context,
	tx household.Reader,
	dbPath string,
	req EvaluateCompositeStrategiesRequest,
) (EvaluateCompositeStrategiesResult, error) {
	if err := ctx.Err(); err != nil {
		return EvaluateCompositeStrategiesResult{}, err
	}
	if tx == nil {
		return EvaluateCompositeStrategiesResult{}, contractjson.Invalid(errors.New("household reader is required"))
	}
	canon, err := req.Canonical()
	if err != nil {
		return EvaluateCompositeStrategiesResult{}, err
	}
	effectiveThroughMonth, err := strategyEffectiveCashHorizonThroughMonth(canon.AsOf, canon.CashHorizonThroughMonth)
	if err != nil {
		return EvaluateCompositeStrategiesResult{}, err
	}

	state, err := stateSummaryTx(tx)
	if err != nil {
		return EvaluateCompositeStrategiesResult{}, err
	}

	// (a) Optionally merge extractCandidateActionsTx in the exact same snapshot
	// and validate all merged actions and strategy actionIds.
	mergedActions := slices.Clone(canon.Actions)
	var extractMissing []string
	if canon.IncludeBaselineOpportunityActions {
		extractRes, err := extractCandidateActionsTx(ctx, tx, dbPath, ExtractCandidateActionsRequest{
			AsOf:                    canon.AsOf,
			BaselinePlanID:          canon.BaselinePlanID,
			CashHorizonThroughMonth: effectiveThroughMonth,
		})
		if err != nil {
			return EvaluateCompositeStrategiesResult{}, err
		}
		extractMissing = extractRes.MissingInputs
		existingIDs := make(map[string]struct{}, len(mergedActions))
		for _, act := range mergedActions {
			existingIDs[act.ID] = struct{}{}
		}
		for _, extAct := range extractRes.Actions {
			if _, exists := existingIDs[extAct.ID]; exists {
				continue
			}
			existingIDs[extAct.ID] = struct{}{}
			mergedActions = append(mergedActions, extAct)
		}
		mergedActions, err = ValidateCandidateActionCatalog(mergedActions)
		if err != nil {
			return EvaluateCompositeStrategiesResult{}, contractjson.At("actions", err)
		}
	}

	actionByID := make(map[string]CandidateFinancialAction, len(mergedActions))
	for _, act := range mergedActions {
		actionByID[act.ID] = act
	}
	for i, st := range canon.Strategies {
		for j, aid := range st.ActionIDs {
			if _, ok := actionByID[aid]; !ok {
				return EvaluateCompositeStrategiesResult{}, contractjson.At(
					"strategies",
					contractjson.At(strconv.Itoa(i), contractjson.At("actionIds", contractjson.At(strconv.Itoa(j), fmt.Errorf("action id %q is not in actions catalog", aid)))),
				)
			}
		}
	}

	// Hydrate resource/mandate/goal and statutory/tax snapshots once from tx.
	resSnap, err := hydrateStrategyResourceSnapshotTx(ctx, tx, dbPath, canon.AsOf, canon.BaselinePlanID, effectiveThroughMonth)
	if err != nil {
		return EvaluateCompositeStrategiesResult{}, err
	}
	taxSnap, err := hydrateStrategyTaxBucketSnapshotTx(ctx, tx, canon.AsOf)
	if err != nil {
		return EvaluateCompositeStrategiesResult{}, err
	}

	// (b) Compute canonical baseline snapshot summary shared by all strategies.
	baseline, err := buildStrategyBaselineSummary(resSnap, taxSnap, canon, extractMissing)
	if err != nil {
		return EvaluateCompositeStrategiesResult{}, err
	}

	// (c) Evaluate every strategy identically in caller order: run
	// evaluateStrategyTaxAndBuckets first and feed its CashTaxDebits into
	// evaluateStrategyResourceConstraints.
	evaluations := make([]StrategyEvaluation, len(canon.Strategies))
	goalShortfallReductions := make([]Balance, len(canon.Strategies))
	effectiveMonthlyCashDeltas := make([]Balance, len(canon.Strategies))
	effectiveJointTaxDeltas := make([]Balance, len(canon.Strategies))

	for i, strategy := range canon.Strategies {
		eval, goalReduction, monthlyDelta, jointTax, err := evaluateSingleCompositeStrategy(
			resSnap,
			taxSnap,
			canon,
			effectiveThroughMonth,
			strategy,
			actionByID,
		)
		if err != nil {
			return EvaluateCompositeStrategiesResult{}, err
		}
		evaluations[i] = eval
		goalShortfallReductions[i] = goalReduction
		effectiveMonthlyCashDeltas[i] = monthlyDelta
		effectiveJointTaxDeltas[i] = jointTax
	}

	// (d) Compute exact-cent pairwise tradeoffs and deterministic 1-based Rank
	// according to DefaultStrategyRankingBasis while preserving caller order.
	for i := range evaluations {
		alternatives := make([]StrategyPairwiseTradeoff, 0, max(0, len(evaluations)-1))
		for j := range evaluations {
			if i == j {
				continue
			}
			pair, err := computeStrategyPairwiseTradeoff(
				evaluations[i],
				goalShortfallReductions[i],
				effectiveMonthlyCashDeltas[i],
				effectiveJointTaxDeltas[i],
				evaluations[j],
				goalShortfallReductions[j],
				effectiveMonthlyCashDeltas[j],
				effectiveJointTaxDeltas[j],
			)
			if err != nil {
				return EvaluateCompositeStrategiesResult{}, err
			}
			alternatives = append(alternatives, pair)
		}
		evaluations[i].TradeoffsVsAlternatives = alternatives
	}

	assignStrategyRanks(evaluations, goalShortfallReductions)

	rankingBasis := DefaultStrategyRankingBasis()

	// (e) Emit tamper-evident StrategyEvaluationReceipt/v1 cryptographically
	// binding actionCatalogDigest, per-strategy strategyDigests, full
	// evaluationContext, boundRevisions, householdStateDigest, and
	// integrityDigest (INV-0009-04).
	receipt, err := buildStrategyEvaluationReceipt(
		canon,
		effectiveThroughMonth,
		state.Digest,
		resSnap,
		taxSnap,
		mergedActions,
		actionByID,
		evaluations,
	)
	if err != nil {
		return EvaluateCompositeStrategiesResult{}, err
	}

	// (f) Opt-in (default false) C6 DecisionRecord draft construction for
	// feasible strategies. Drafts are strictly Status == "proposed" with empty
	// ApprovedBy and confer zero execution or standing authorization (INV-0009-06).
	if canon.IncludeDecisionDrafts {
		for i := range evaluations {
			if !evaluations[i].Feasible {
				continue
			}
			draft, err := buildStrategyDecisionRecordDraft(evaluations[i], evaluations, receipt, rankingBasis)
			if err != nil {
				return EvaluateCompositeStrategiesResult{}, err
			}
			evaluations[i].DecisionRecordDraft = draft
		}
	}

	return EvaluateCompositeStrategiesResult{
		AsOf:                 canon.AsOf,
		HouseholdStateDigest: state.Digest,
		TaxRulesVersion:      taxSnap.taxRulesVersion,
		MandateRevision:      resSnap.mandateRevision,
		BaselinePlanRevision: resSnap.baselinePlanRevision,
		RankingBasis:         rankingBasis,
		Baseline:             baseline,
		Evaluations:          evaluations,
		Receipt:              receipt,
	}, nil
}

func buildStrategyBaselineSummary(
	resSnap *strategyResourceSnapshot,
	taxSnap *strategyTaxBucketSnapshot,
	canon EvaluateCompositeStrategiesRequest,
	extractMissing []string,
) (StrategyBaselineSummary, error) {
	baseline := resSnap.baselineSummary()

	baselineTax, err := taxSnap.baselineFederalOrdinaryTax(canon.FilingStatus, canon.BaselineTaxableOrdinaryIncome)
	if err != nil {
		return StrategyBaselineSummary{}, err
	}
	baseline.BaselineFederalOrdinaryTax = baselineTax

	missing := slices.Clone(baseline.MissingInputs)
	if _, ok := baseline.TroughCash.Value(); !ok {
		missing = append(missing, strategyMissingHouseholdCash)
	}
	if resSnap.baselinePlanPresent {
		if _, ok := baseline.MonthlySavingsCapacity.Value(); !ok {
			missing = append(missing, strategyMissingMonthlySavingsCap)
		}
	}
	if canon.BaselineTaxableOrdinaryIncome != nil {
		if status, _ := taxSnap.resolveFilingStatus(canon.FilingStatus, taxSnap.asOfYear); status == "" {
			missing = append(missing, strategyMissingTaxFilingStatus)
		}
	}
	for _, hg := range resSnap.goals {
		if !hg.assessed {
			missing = append(missing, hg.missingInputs...)
		}
	}
	if len(extractMissing) > 0 {
		missing = append(missing, extractMissing...)
	}
	baseline.MissingInputs = nonNilSortedStrings(missing)
	return baseline, nil
}

func evaluateSingleCompositeStrategy(
	resSnap *strategyResourceSnapshot,
	taxSnap *strategyTaxBucketSnapshot,
	canon EvaluateCompositeStrategiesRequest,
	effectiveThroughMonth string,
	strategy CompositeStrategy,
	actionByID map[string]CandidateFinancialAction,
) (
	eval StrategyEvaluation,
	totalGoalShortfallReduction Balance,
	effectiveMonthlyCashDelta Balance,
	effectiveJointTax Balance,
	err error,
) {
	// Step 1: Evaluate statutory buckets, custom bucketLimits, and joint federal
	// ordinary tax stacking first so cash-tax debits feed into resource conservation.
	taxOut, err := evaluateStrategyTaxAndBuckets(taxSnap, strategyTaxBucketEvalInput{
		Strategy:                      strategy,
		ActionByID:                    actionByID,
		FilingStatus:                  canon.FilingStatus,
		BaselineTaxableOrdinaryIncome: canon.BaselineTaxableOrdinaryIncome,
		TaxpayerBirthDates:            canon.TaxpayerBirthDates,
		PriorYearEmployerFICAWages:    canon.PriorYearEmployerFICAWages,
		HSACoverageTier:               canon.HSACoverageTier,
		YTDBuckets:                    canon.YTDBuckets,
		BucketLimits:                  canon.BucketLimits,
		RequiredTaxTreatments:         canon.RequiredTaxTreatments,
	})
	if err != nil {
		return StrategyEvaluation{}, Balance{}, Balance{}, Balance{}, err
	}

	// Step 2: Feed taxPaidFromResourceRef debits into generic resource ledger,
	// action DAG, portfolio mandate, and C10 goal contention evaluation.
	resOut, err := evaluateStrategyResourceConstraints(resSnap, strategyResourceEvalInput{
		Strategy:                     strategy,
		ActionByID:                   actionByID,
		ResourceLimits:               canon.ResourceLimits,
		ExtraResourceDebits:          taxOut.CashTaxDebits,
		AllocationBandBreachSeverity: canon.AllocationBandBreachSeverity,
	})
	if err != nil {
		return StrategyEvaluation{}, Balance{}, Balance{}, Balance{}, err
	}

	cashFlow := resOut.CashFlowSummary
	if taxOut.CashTaxSufficiencyIncomplete {
		// Fail closed: do not claim a complete CashTaxOutflow when LTCG or
		// missing tax inputs made cash-tax sufficiency incomplete.
		cashFlow.CashTaxOutflow = Balance{}
	}

	violations := make([]ConstraintViolation, 0, len(resOut.Violations)+len(taxOut.Violations))
	violations = append(violations, resOut.Violations...)
	violations = append(violations, taxOut.Violations...)
	sortConstraintViolations(violations)

	warnings := make([]ConstraintViolation, len(resOut.Warnings))
	copy(warnings, resOut.Warnings)
	sortConstraintViolations(warnings)

	missingInputs := make([]string, 0, len(resOut.MissingInputs)+len(taxOut.MissingInputs))
	missingInputs = append(missingInputs, resOut.MissingInputs...)
	missingInputs = append(missingInputs, taxOut.MissingInputs...)
	missingInputs = nonNilSortedStrings(missingInputs)

	unsupportedElections := nonNilSortedStrings(taxOut.UnsupportedElections)

	feasible := len(violations) == 0

	completeness := StrategyCompletenessComplete
	if len(missingInputs) > 0 ||
		len(unsupportedElections) > 0 ||
		taxOut.CashTaxSufficiencyIncomplete ||
		taxOut.TaxSummary.Completeness == StrategySubCompletenessIncomplete ||
		resOut.MandateCompliance.Status == MandateStatusIncomplete {
		completeness = StrategyCompletenessPartial
	}
	if completeness == StrategyCompletenessComplete {
		for _, bl := range taxOut.BucketLedgers {
			if bl.Completeness == StrategySubCompletenessIncomplete {
				completeness = StrategyCompletenessPartial
				break
			}
		}
	}

	// Aggregate exact-cent expected net-worth impact without branching on action.Kind.
	netWorthImpact, nwExcludesUnquantified, nwAdjustedForTax, err := computeStrategyNetWorthImpact(strategy.ActionIDs, actionByID, taxOut.TaxSummary)
	if err != nil {
		return StrategyEvaluation{}, Balance{}, Balance{}, Balance{}, err
	}

	// Aggregate exact-cent total goal shortfall reduction across assessed goals.
	totalGoalShortfallReduction, err = computeStrategyGoalShortfallReduction(resOut.GoalImpacts)
	if err != nil {
		return StrategyEvaluation{}, Balance{}, Balance{}, Balance{}, err
	}

	effectiveMonthlyCashDelta, err = computeEffectiveMonthlyCashFlowDelta(strategy.ActionIDs, cashFlow, resOut.ResourceAllocations)
	if err != nil {
		return StrategyEvaluation{}, Balance{}, Balance{}, Balance{}, err
	}
	effectiveJointTax = computeEffectiveJointTaxDelta(taxOut.TaxSummary)

	assumptions := collectStrategyAssumptions(
		strategy.ActionIDs,
		actionByID,
		taxSnap.taxRulesVersion,
		canon.AllocationBandBreachSeverity,
		effectiveThroughMonth,
		taxOut.TaxSummary,
		resOut.MandateCompliance,
		missingInputs,
		unsupportedElections,
		nwExcludesUnquantified,
		nwAdjustedForTax,
	)

	tradeoffsVsBaseline, err := computeStrategyBaselineTradeoff(
		cashFlow,
		effectiveMonthlyCashDelta,
		netWorthImpact,
		totalGoalShortfallReduction,
		effectiveJointTax,
		len(violations),
		len(warnings),
	)
	if err != nil {
		return StrategyEvaluation{}, Balance{}, Balance{}, Balance{}, err
	}

	actionIDs := slices.Clone(strategy.ActionIDs)
	if actionIDs == nil {
		actionIDs = []string{}
	}
	resourceAllocations := resOut.ResourceAllocations
	if resourceAllocations == nil {
		resourceAllocations = []ResourceAllocationEntry{}
	}
	bucketLedgers := taxOut.BucketLedgers
	if bucketLedgers == nil {
		bucketLedgers = []BucketLedgerEntry{}
	}
	goalImpacts := resOut.GoalImpacts
	if goalImpacts == nil {
		goalImpacts = []GoalImpactSummary{}
	}

	eval = StrategyEvaluation{
		StrategyID:                strategy.ID,
		StrategyName:              strategy.Name,
		ActionIDs:                 actionIDs,
		Feasible:                  feasible,
		Completeness:              completeness,
		Violations:                violations,
		Warnings:                  warnings,
		MissingInputs:             missingInputs,
		UnsupportedElections:      unsupportedElections,
		ResourceAllocations:       resourceAllocations,
		BucketLedgers:             bucketLedgers,
		CashFlowSummary:           cashFlow,
		NetWorthImpact:            netWorthImpact,
		TaxSummary:                taxOut.TaxSummary,
		MandateCompliance:         resOut.MandateCompliance,
		GoalImpacts:               goalImpacts,
		AssumptionsAndUncertainty: assumptions,
		TradeoffsVsBaseline:       tradeoffsVsBaseline,
		TradeoffsVsAlternatives:   []StrategyPairwiseTradeoff{},
	}
	return eval, totalGoalShortfallReduction, effectiveMonthlyCashDelta, effectiveJointTax, nil
}

func computeStrategyNetWorthImpact(
	actionIDs []string,
	actionByID map[string]CandidateFinancialAction,
	taxSummary TaxInteractionSummary,
) (impact Balance, excludesUnquantified bool, adjustedForTaxInteraction bool, err error) {
	if len(actionIDs) == 0 {
		return KnownBalance(USDFromCents(0)), false, false, nil
	}
	var (
		sumCents     int64
		knownCount   int
		unknownCount int
	)
	for _, id := range actionIDs {
		act := actionByID[id]
		val, ok := act.ExpectedNetWorthDelta.Value()
		if !ok {
			unknownCount++
			continue
		}
		knownCount++
		sumCents, err = checkedAdd64(sumCents, val.Cents())
		if err != nil {
			return Balance{}, false, false, err
		}
	}
	if knownCount == 0 {
		return Balance{}, false, false, nil
	}
	if taxInter, ok := taxSummary.TaxInteractionDelta.Value(); ok && taxInter.Cents() != 0 {
		sumCents, err = checkedSub64(sumCents, taxInter.Cents())
		if err != nil {
			return Balance{}, false, false, err
		}
		adjustedForTaxInteraction = true
	}
	return KnownBalance(USDFromCents(sumCents)), unknownCount > 0, adjustedForTaxInteraction, nil
}

func computeStrategyGoalShortfallReduction(impacts []GoalImpactSummary) (Balance, error) {
	if len(impacts) == 0 {
		return KnownBalance(USDFromCents(0)), nil
	}
	var (
		sumCents int64
		anyKnown bool
	)
	for _, gi := range impacts {
		red, ok := gi.ShortfallReduction.Value()
		if !ok {
			continue
		}
		anyKnown = true
		var err error
		sumCents, err = checkedAdd64(sumCents, red.Cents())
		if err != nil {
			return Balance{}, err
		}
	}
	if !anyKnown {
		return Balance{}, nil
	}
	return KnownBalance(USDFromCents(sumCents)), nil
}

func computeEffectiveMonthlyCashFlowDelta(
	actionIDs []string,
	cf StrategyCashFlowSummary,
	resourceAllocations []ResourceAllocationEntry,
) (Balance, error) {
	if len(actionIDs) == 0 {
		return KnownBalance(USDFromCents(0)), nil
	}
	if md, ok := cf.MonthlyDelta.Value(); ok {
		return KnownBalance(md), nil
	}
	if hasMonthlySavingsResourceEvents(resourceAllocations) {
		deltaCents, err := checkedSub64(0, cf.MonthlyOutflow.Cents())
		if err != nil {
			return Balance{}, err
		}
		return KnownBalance(USDFromCents(deltaCents)), nil
	}
	return Balance{}, nil
}

func hasMonthlySavingsResourceEvents(allocations []ResourceAllocationEntry) bool {
	for _, entry := range allocations {
		if entry.ResourceRef == StrategyResourceMonthlySavingsCapacity &&
			entry.Timing == StrategyTimingMonthly &&
			entry.WindowStart == "" &&
			entry.WindowEnd == "" &&
			len(entry.Allocations) > 0 {
			return true
		}
	}
	return false
}

func computeEffectiveJointTaxDelta(ts TaxInteractionSummary) Balance {
	if j, ok := ts.JointIncrementalTax.Value(); ok {
		return KnownBalance(j)
	}
	if ts.Completeness == StrategySubCompletenessNotApplicable {
		return KnownBalance(USDFromCents(0))
	}
	return Balance{}
}

func collectStrategyAssumptions(
	actionIDs []string,
	actionByID map[string]CandidateFinancialAction,
	taxRulesVersion string,
	allocSeverity StrategyAllocationBandBreachSeverity,
	effectiveThroughMonth string,
	taxSummary TaxInteractionSummary,
	mandate MandateComplianceDelta,
	missingInputs []string,
	unsupportedElections []string,
	nwExcludesUnquantified bool,
	nwAdjustedForTax bool,
) []string {
	out := make([]string, 0, 12)
	if taxRulesVersion != "" {
		out = append(out, "tax_rules_version:"+taxRulesVersion)
	}
	if allocSeverity != "" {
		out = append(out, "allocation_band_breach_severity:"+string(allocSeverity))
	}
	if effectiveThroughMonth != "" {
		out = append(out, "cash_horizon_through:"+effectiveThroughMonth)
	}
	if len(taxSummary.ExcludedTaxRegimes) > 0 {
		out = append(out, "excluded_tax_regimes:"+strings.Join(taxSummary.ExcludedTaxRegimes, ","))
	}
	for _, id := range actionIDs {
		act := actionByID[id]
		out = append(out, act.Provenance.Caveats...)
	}
	out = append(out, taxSummary.Caveats...)
	out = append(out, mandate.Diagnostics...)
	if nwExcludesUnquantified {
		out = append(out, strategyCaveatNWExcludesUnquantified)
	}
	if nwAdjustedForTax {
		out = append(out, strategyCaveatNWAdjustedForTaxStack)
	}
	if len(missingInputs) > 0 {
		out = append(out, strategyCaveatPartialMissingInputs)
	}
	if len(unsupportedElections) > 0 {
		out = append(out, strategyCaveatPartialUnsupportedElect)
	}
	return nonNilSortedStrings(out)
}

func computeStrategyBaselineTradeoff(
	cf StrategyCashFlowSummary,
	monthlyCashDelta Balance,
	netWorthImpact Balance,
	goalShortfallReduction Balance,
	jointTax Balance,
	blockingViolations int,
	warnings int,
) (StrategyTradeoffDelta, error) {
	upfrontDeltaCents, err := checkedSub64(0, cf.NetUpfrontCashOutflow.Cents())
	if err != nil {
		return StrategyTradeoffDelta{}, err
	}
	upfrontDelta := USDFromCents(upfrontDeltaCents)
	delta := StrategyTradeoffDelta{
		UpfrontCashDelta:            upfrontDelta,
		MonthlyCashFlowDelta:        monthlyCashDelta,
		NetWorthDelta:               netWorthImpact,
		TotalGoalShortfallReduction: goalShortfallReduction,
		JointIncrementalTaxDelta:    jointTax,
		// The do-nothing baseline applies zero actions and therefore carries 0
		// strategy-introduced blocking violations and 0 strategy-introduced warnings,
		// so the delta vs baseline equals the strategy's own counts.
		BlockingViolationDelta: blockingViolations,
		WarningDelta:           warnings,
	}
	delta.Summary = formatStrategyTradeoffSummary("vs baseline", delta)
	return delta, nil
}

func computeStrategyPairwiseTradeoff(
	a StrategyEvaluation,
	aGoalRed Balance,
	aMonthly Balance,
	aJointTax Balance,
	b StrategyEvaluation,
	bGoalRed Balance,
	bMonthly Balance,
	bJointTax Balance,
) (StrategyPairwiseTradeoff, error) {
	// Upfront cash balance delta: (-a.NetUpfrontCashOutflow) - (-b.NetUpfrontCashOutflow)
	// == b.NetUpfrontCashOutflow - a.NetUpfrontCashOutflow.
	upfrontDeltaCents, err := checkedSub64(b.CashFlowSummary.NetUpfrontCashOutflow.Cents(), a.CashFlowSummary.NetUpfrontCashOutflow.Cents())
	if err != nil {
		return StrategyPairwiseTradeoff{}, err
	}
	monthlyDelta, err := subtractKnownBalances(aMonthly, bMonthly)
	if err != nil {
		return StrategyPairwiseTradeoff{}, err
	}
	netWorthDelta, err := subtractKnownBalances(a.NetWorthImpact, b.NetWorthImpact)
	if err != nil {
		return StrategyPairwiseTradeoff{}, err
	}
	goalRedDelta, err := subtractKnownBalances(aGoalRed, bGoalRed)
	if err != nil {
		return StrategyPairwiseTradeoff{}, err
	}
	taxDelta, err := subtractKnownBalances(aJointTax, bJointTax)
	if err != nil {
		return StrategyPairwiseTradeoff{}, err
	}

	var feasDiff string
	switch {
	case a.Feasible && b.Feasible:
		feasDiff = strategyFeasibilityBothFeasible
	case a.Feasible && !b.Feasible:
		feasDiff = strategyFeasibilityFeasibleVsInfeasible
	case !a.Feasible && b.Feasible:
		feasDiff = strategyFeasibilityInfeasibleVsFeasible
	default:
		feasDiff = strategyFeasibilityBothInfeasible
	}

	delta := StrategyTradeoffDelta{
		UpfrontCashDelta:            USDFromCents(upfrontDeltaCents),
		MonthlyCashFlowDelta:        monthlyDelta,
		NetWorthDelta:               netWorthDelta,
		TotalGoalShortfallReduction: goalRedDelta,
		JointIncrementalTaxDelta:    taxDelta,
		BlockingViolationDelta:      len(a.Violations) - len(b.Violations),
		WarningDelta:                len(a.Warnings) - len(b.Warnings),
	}
	delta.Summary = formatStrategyTradeoffSummary("vs "+b.StrategyID, delta)

	return StrategyPairwiseTradeoff{
		OtherStrategyID: b.StrategyID,
		FeasibilityDiff: feasDiff,
		Delta:           delta,
	}, nil
}

func subtractKnownBalances(a, b Balance) (Balance, error) {
	av, aOK := a.Value()
	bv, bOK := b.Value()
	if !aOK || !bOK {
		return Balance{}, nil
	}
	diff, err := checkedSub64(av.Cents(), bv.Cents())
	if err != nil {
		return Balance{}, err
	}
	return KnownBalance(USDFromCents(diff)), nil
}

func formatSignedUSD(u USD) string {
	if u.Cents() > 0 {
		return "+$" + u.String()
	}
	if u.Cents() < 0 {
		return "-$" + strings.TrimPrefix(u.String(), "-")
	}
	return "$0.00"
}

func formatStrategyTradeoffSummary(label string, d StrategyTradeoffDelta) string {
	parts := []string{
		fmt.Sprintf("upfrontCash %s", formatSignedUSD(d.UpfrontCashDelta)),
	}
	if v, ok := d.MonthlyCashFlowDelta.Value(); ok && v.Cents() != 0 {
		parts = append(parts, fmt.Sprintf("monthlyCashFlow %s", formatSignedUSD(v)))
	}
	if v, ok := d.NetWorthDelta.Value(); ok {
		parts = append(parts, fmt.Sprintf("netWorth %s", formatSignedUSD(v)))
	}
	if v, ok := d.TotalGoalShortfallReduction.Value(); ok && v.Cents() != 0 {
		parts = append(parts, fmt.Sprintf("goalShortfallReduction %s", formatSignedUSD(v)))
	}
	if v, ok := d.JointIncrementalTaxDelta.Value(); ok && v.Cents() != 0 {
		parts = append(parts, fmt.Sprintf("jointTax %s", formatSignedUSD(v)))
	}
	if d.BlockingViolationDelta != 0 {
		parts = append(parts, fmt.Sprintf("blockingViolations %+d", d.BlockingViolationDelta))
	}
	if d.WarningDelta != 0 {
		parts = append(parts, fmt.Sprintf("warnings %+d", d.WarningDelta))
	}
	return label + ": " + strings.Join(parts, ", ")
}

// assignStrategyRanks computes deterministic 1-based Rank values using
// DefaultStrategyRankingBasis [feasible_desc, blocking_violations_asc,
// goal_shortfall_reduction_desc, net_worth_impact_desc, strategy_id_asc]
// without reordering evaluations (caller evaluation order is preserved).
func assignStrategyRanks(evaluations []StrategyEvaluation, goalShortfallReductions []Balance) {
	order := make([]int, len(evaluations))
	for i := range evaluations {
		order[i] = i
	}
	slices.SortFunc(order, func(i, j int) int {
		a, b := evaluations[i], evaluations[j]
		// 1. feasible_desc
		if a.Feasible != b.Feasible {
			if a.Feasible {
				return -1
			}
			return 1
		}
		// 2. blocking_violations_asc
		if c := cmp.Compare(len(a.Violations), len(b.Violations)); c != 0 {
			return c
		}
		// 3. goal_shortfall_reduction_desc
		if c := compareBalanceDesc(goalShortfallReductions[i], goalShortfallReductions[j]); c != 0 {
			return c
		}
		// 4. net_worth_impact_desc
		if c := compareBalanceDesc(a.NetWorthImpact, b.NetWorthImpact); c != 0 {
			return c
		}
		// 5. strategy_id_asc
		return cmp.Compare(a.StrategyID, b.StrategyID)
	})
	for rankIdx, evalIdx := range order {
		evaluations[evalIdx].Rank = rankIdx + 1
	}
}

// compareBalanceDesc defines a strict weak ordering placing known balances
// ahead of unknown balances and higher cent amounts ahead of lower amounts.
func compareBalanceDesc(a, b Balance) int {
	av, aOK := a.Value()
	bv, bOK := b.Value()
	switch {
	case aOK && bOK:
		return cmp.Compare(bv.Cents(), av.Cents())
	case aOK && !bOK:
		return -1
	case !aOK && bOK:
		return 1
	default:
		return 0
	}
}
