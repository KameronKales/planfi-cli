package planning

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/budget"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/storage"
)

// EvaluateGoalFeasibility deterministically evaluates competing household goals
// against a maintained BaselineFinancialPlan inside ONE read-only snapshot
// transaction, computing exact-cent funding progress, projected balances,
// minimal incremental contributions, shared funding-source 10,000-bps caps,
// priority-ordered monthly savings capacity contention, dependency shortfalls,
// optional what-if life-event shock diffs, and optional assumption sensitivity
// diffs without mutating stored household data or fabricating missing inputs.
func (h *Household) EvaluateGoalFeasibility(ctx context.Context, req EvaluateGoalFeasibilityRequest) (GoalFeasibilityResult, error) {
	if err := ctx.Err(); err != nil {
		return GoalFeasibilityResult{}, err
	}
	canon, err := req.Canonical()
	if err != nil {
		return GoalFeasibilityResult{}, err
	}
	return transaction(ctx, h.db.View, func(tx household.Reader) (GoalFeasibilityResult, error) {
		return evaluateGoalFeasibilityTx(ctx, tx, h.path, canon)
	})
}

type resolvedGoalSource struct {
	spec             GoalFundingSource
	effectiveBps     int
	balanceKnown     bool
	openingBalance   USD
	balanceMissing   string
	baseReturnKnown  bool
	baseReturnBps    int
	returnMissing    string
	plannedCents     int64
	isManualOverride bool
}

type preparedGoal struct {
	goal                HouseholdGoal
	effectiveTargetDate string
	horizonKnown        bool
	horizonMonths       int
	maxDelayMonths      int
	sources             []resolvedGoalSource
	primaryIdx          int
	totalPlannedCents   int64
}

type goalFeasibilityPassResult struct {
	summary            GoalBaselineSummary
	goals              []GoalFeasibilityItem
	conflicts          []GoalConflict
	missingInputs      []string
	availByMonth       map[int]int64
	baseAvailKnown     bool
	baseAvailCents     int64
	peakShockShortfall int64
}

func evaluateGoalFeasibilityTx(
	ctx context.Context,
	tx household.Reader,
	dbPath string,
	req EvaluateGoalFeasibilityRequest,
) (GoalFeasibilityResult, error) {
	if err := ctx.Err(); err != nil {
		return GoalFeasibilityResult{}, err
	}
	if tx == nil {
		return GoalFeasibilityResult{}, contractjson.Invalid(errors.New("household reader is required"))
	}
	canon, err := req.Canonical()
	if err != nil {
		return GoalFeasibilityResult{}, err
	}

	baseline, err := evaluateBaselinePlanTx(ctx, tx, dbPath, EvaluateBaselinePlanRequest{
		PlanID:                 canon.PlanID,
		AsOf:                   canon.AsOf,
		RealEstateMarketValues: canon.RealEstateMarketValues,
		SymbolPrices:           canon.SymbolPrices,
	})
	if err != nil {
		return GoalFeasibilityResult{}, err
	}
	plan := baseline.Plan.Payload

	fullBS, err := householdBalanceSheetAsOfTx(ctx, tx, canon.AsOf, canon.RealEstateMarketValues)
	if err != nil {
		return GoalFeasibilityResult{}, err
	}
	budgetPlan, err := budget.Records(ctx, tx)
	if err != nil {
		return GoalFeasibilityResult{}, err
	}

	invKindByID := map[string]string{}
	if err := scanInvestmentAccounts(tx, func(current InvestmentAccountDetail) error {
		history, err := readValuations(tx, current.Account.ID)
		if err != nil {
			return err
		}
		if d, ok := valuationAsOf(history, canon.AsOf); ok {
			if !d.Account.Archived {
				invKindByID[d.Account.ID] = d.Account.Kind
			}
			return nil
		}
		if !current.Account.Archived {
			invKindByID[current.Account.ID] = current.Account.Kind
		}
		return nil
	}); err != nil {
		return GoalFeasibilityResult{}, err
	}

	allGoalsAsOf, err := listHouseholdGoalsTx(tx, ListHouseholdGoalsRequest{AsOf: canon.AsOf})
	if err != nil {
		return GoalFeasibilityResult{}, err
	}
	goalsByID := make(map[string]HouseholdGoal, len(allGoalsAsOf))
	for _, env := range allGoalsAsOf {
		goalsByID[env.Payload.ID] = env.Payload
	}

	selectedGoals := make([]HouseholdGoal, 0)
	if len(canon.GoalIDs) > 0 {
		for _, id := range canon.GoalIDs {
			g, ok := goalsByID[id]
			if !ok {
				return GoalFeasibilityResult{}, errNotFound(fmt.Sprintf("household goal %q not found as of %s", id, canon.AsOf))
			}
			selectedGoals = append(selectedGoals, g)
		}
	} else {
		for _, id := range baseline.BoundGoalIDs {
			if g, ok := goalsByID[id]; ok && g.Status == GoalStatusActive {
				selectedGoals = append(selectedGoals, g)
			}
		}
	}

	if err := ValidateHouseholdGoalDependencyDAG(selectedGoals); err != nil {
		return GoalFeasibilityResult{}, err
	}
	orderedGoals := SortHouseholdGoalsByPriority(selectedGoals)

	// Lazily load real-estate property loan links and envelope report only if referenced.
	var (
		propLoanByID map[string]string
		loadedProps  bool
		envRep       EnvelopeReport
		envRepLoaded bool
		envRepFailed bool
	)
	loadEnvelopeReport := func() (EnvelopeReport, bool) {
		if !envRepLoaded {
			envRepLoaded = true
			rep, repErr := envelopeReport(ctx, budgetPlan, canon.AsOf)
			if repErr != nil {
				envRepFailed = true
			} else {
				envRep = rep
			}
		}
		return envRep, !envRepFailed
	}
	loadPropertyLoanID := func(propID string) (string, error) {
		if !loadedProps {
			loadedProps = true
			propLoanByID = map[string]string{}
			recs, pErr := realEstatePropertiesAsOfTx(tx, storage.AsOfQuery{EffectiveDate: canon.AsOf}, nil, RealEstatePropertyFilter{})
			if pErr != nil {
				return "", pErr
			}
			for _, rec := range recs {
				if !rec.Property.Archived && rec.Property.PurchaseDate <= canon.AsOf {
					propLoanByID[rec.Property.ID] = rec.Property.LenderLoanID
				}
			}
		}
		return propLoanByID[propID], nil
	}

	// Pre-index balance sheet accounts for O(1) lookup.
	bsInvestments := map[string]MonthlyCloseBalanceSheetAccount{}
	bsRealEstate := map[string]MonthlyCloseBalanceSheetAccount{}
	bsOtherAssets := map[string]MonthlyCloseBalanceSheetAccount{}
	bsLoans := map[string]MonthlyCloseBalanceSheetAccount{}
	for _, acct := range fullBS.Accounts {
		switch acct.Sleeve {
		case BalanceSheetSleeveInvestments:
			bsInvestments[acct.ID] = acct
		case BalanceSheetSleeveRealEstate:
			bsRealEstate[acct.ID] = acct
		case BalanceSheetSleeveOtherAssets:
			bsOtherAssets[acct.ID] = acct
		case BalanceSheetSleeveDebt:
			if acct.Source == "lender-loan" {
				bsLoans[acct.ID] = acct
			}
		}
	}

	resolveBudgetCash := func() (USD, bool) {
		if plan.Bindings.BudgetCashMode == BaselineBudgetCashModeLatestMonthlyClose {
			var sumCents int64
			found := false
			for _, acct := range baseline.ObservedBalanceSheet.Accounts {
				if acct.Sleeve != BalanceSheetSleeveCash || acct.Source == "lender-escrow" {
					continue
				}
				v, ok := acct.Value.Value()
				if !ok {
					return USD{}, false
				}
				var addErr error
				sumCents, addErr = checkedAdd64(sumCents, v.Cents())
				if addErr != nil {
					return USD{}, false
				}
				found = true
			}
			if !found {
				return USD{}, false
			}
			return USDFromCents(sumCents), true
		}
		for _, acct := range fullBS.Accounts {
			if acct.Sleeve == BalanceSheetSleeveCash && acct.Source == "budget-opening" && acct.ID == HouseholdGoalBudgetCashRef {
				if v, ok := acct.Value.Value(); ok {
					return v, true
				}
				return USD{}, false
			}
		}
		// Fallback to non-card bank register balances when budget-opening is absent.
		var sumCents int64
		found := false
		for _, acct := range fullBS.Accounts {
			if acct.Sleeve != BalanceSheetSleeveCash || acct.Source != "bank-register" {
				continue
			}
			v, ok := acct.Value.Value()
			if !ok {
				return USD{}, false
			}
			var addErr error
			sumCents, addErr = checkedAdd64(sumCents, v.Cents())
			if addErr != nil {
				return USD{}, false
			}
			found = true
		}
		if !found {
			return USD{}, false
		}
		return USDFromCents(sumCents), true
	}

	resolveSourceBalance := func(src GoalFundingSource) (USD, bool, string, error) {
		switch src.SourceKind {
		case GoalFundingSourceBudgetCash:
			if v, ok := resolveBudgetCash(); ok {
				return v, true, "", nil
			}
			return USD{}, false, "missing_observation:budget_cash:" + src.SourceRef, nil
		case GoalFundingSourceInvestmentAccount:
			acct, ok := bsInvestments[src.SourceRef]
			if !ok {
				return USD{}, false, "missing_observation:investment_account:" + src.SourceRef, nil
			}
			v, known := acct.Value.Value()
			if !known {
				return USD{}, false, "missing_observation:investment_account:" + src.SourceRef, nil
			}
			return v, true, "", nil
		case GoalFundingSourceEnvelope:
			rep, ok := loadEnvelopeReport()
			if !ok {
				return USD{}, false, "missing_observation:envelope:" + src.SourceRef, nil
			}
			for _, cat := range rep.Categories {
				if cat.Category == src.SourceRef {
					return cat.Balance, true, "", nil
				}
			}
			return USDFromCents(0), true, "", nil
		case GoalFundingSourceSinkingFundBill:
			var bill *budget.SavedEntry
			for i := range budgetPlan.Entries {
				if budgetPlan.Entries[i].ID == src.SourceRef {
					bill = &budgetPlan.Entries[i]
					break
				}
			}
			if bill == nil {
				return USD{}, false, "missing_observation:sinking_fund_bill:" + src.SourceRef, nil
			}
			if bill.Category == "" {
				return USDFromCents(0), true, "", nil
			}
			rep, ok := loadEnvelopeReport()
			if !ok {
				return USD{}, false, "missing_observation:sinking_fund_bill:" + src.SourceRef, nil
			}
			for _, cat := range rep.Categories {
				if cat.Category == bill.Category {
					return cat.Balance, true, "", nil
				}
			}
			return USDFromCents(0), true, "", nil
		case GoalFundingSourceRealEstateEquity:
			acct, ok := bsRealEstate[src.SourceRef]
			if !ok {
				return USD{}, false, "missing_observation:real_estate_equity:" + src.SourceRef, nil
			}
			marketVal, known := acct.Value.Value()
			if !known {
				return USD{}, false, "missing_observation:real_estate_equity:" + src.SourceRef, nil
			}
			loanID, err := loadPropertyLoanID(src.SourceRef)
			if err != nil {
				return USD{}, false, "", err
			}
			equityCents := marketVal.Cents()
			if loanID != "" {
				if loanAcct, hasLoan := bsLoans[loanID]; hasLoan {
					debtVal, debtKnown := loanAcct.Value.Value()
					if !debtKnown {
						return USD{}, false, "missing_observation:lender-loan:" + loanID, nil
					}
					equityCents, err = checkedSub64(equityCents, debtVal.Cents())
					if err != nil {
						return USD{}, false, "", err
					}
				}
			}
			return USDFromCents(equityCents), true, "", nil
		case GoalFundingSourceOtherAsset:
			acct, ok := bsOtherAssets[src.SourceRef]
			if !ok {
				return USD{}, false, "missing_observation:other_asset:" + src.SourceRef, nil
			}
			v, known := acct.Value.Value()
			if !known {
				return USD{}, false, "missing_observation:other_asset:" + src.SourceRef, nil
			}
			return v, true, "", nil
		case GoalFundingSourceDedicatedCashOverride:
			if src.OverrideBalance == nil {
				return USD{}, false, "missing_observation:dedicated_cash_override:" + src.SourceRef, nil
			}
			return *src.OverrideBalance, true, "", nil
		default:
			return USD{}, false, "missing_observation:" + src.ResourceKey(), nil
		}
	}

	resolveSourceReturn := func(src GoalFundingSource) (int, bool, string) {
		if src.ExpectedAnnualReturnBps != nil {
			return *src.ExpectedAnnualReturnBps, true, ""
		}
		switch src.SourceKind {
		case GoalFundingSourceBudgetCash, GoalFundingSourceEnvelope, GoalFundingSourceSinkingFundBill, GoalFundingSourceDedicatedCashOverride:
			if plan.Assumptions.ExpectedReturnsBps.CashBps != nil {
				return *plan.Assumptions.ExpectedReturnsBps.CashBps, true, ""
			}
			return 0, false, "missing_assumption:expectedReturnsBps.cashBps"
		case GoalFundingSourceRealEstateEquity:
			if plan.Assumptions.ExpectedReturnsBps.RealEstateAppreciationBps != nil {
				return *plan.Assumptions.ExpectedReturnsBps.RealEstateAppreciationBps, true, ""
			}
			return 0, false, "missing_assumption:expectedReturnsBps.realEstateAppreciationBps"
		case GoalFundingSourceInvestmentAccount:
			kind := "brokerage"
			if k, ok := invKindByID[src.SourceRef]; ok && k != "" {
				kind = k
			}
			field, ptr := plan.Assumptions.ExpectedReturnsBps.ReturnForInvestmentAccountKind(kind)
			if ptr != nil {
				return *ptr, true, ""
			}
			return 0, false, "missing_assumption:" + field
		default:
			return 0, false, "missing_assumption:" + src.ResourceKey() + ":expectedAnnualReturnBps"
		}
	}

	// Enforce priority-ordered shared funding-source 10,000-bps caps once across orderedGoals.
	remainingBps := map[string]int{}
	requestedBps := map[string]int{}
	resourceGoals := map[string][]string{}

	prepared := make([]preparedGoal, len(orderedGoals))
	maxEvalHorizon := plan.Assumptions.HorizonMonths
	for i, g := range orderedGoals {
		effectiveTargetDate := g.EffectiveTargetDate()
		horizonKnown := false
		horizonMonths := 0
		if effectiveTargetDate != "" {
			n, err := GoalHorizonMonths(canon.AsOf, effectiveTargetDate)
			if err != nil {
				return GoalFeasibilityResult{}, err
			}
			horizonKnown = true
			horizonMonths = n
		} else if g.Category == GoalCategoryEmergencyReserve {
			horizonKnown = true
			horizonMonths = 0
		}

		maxDelay := 0
		if g.Flexibility.TimingFlexibility != GoalTimingFlexibilityFixed {
			maxDelay = g.Flexibility.MaxDelayMonths
			if g.TargetDate == "" && g.TargetDateRange != nil && g.TargetDateRange.Latest != "" {
				latestMonths, err := GoalHorizonMonths(canon.AsOf, g.TargetDateRange.Latest)
				if err != nil {
					return GoalFeasibilityResult{}, err
				}
				rangeDelay := max(0, latestMonths-horizonMonths)
				if maxDelay == 0 || rangeDelay < maxDelay {
					maxDelay = rangeDelay
				}
			}
		}

		if horizonKnown {
			endMonth := horizonMonths + maxDelay
			if g.Cadence == GoalCadenceRecurring && g.Recurrence != nil {
				step := GoalRecurrenceStepMonths(g.Recurrence.Frequency)
				endMonth = horizonMonths + maxDelay + (g.Recurrence.OccurrenceCount-1)*step
			}
			if endMonth > maxEvalHorizon {
				maxEvalHorizon = endMonth
			}
		}

		var sources []resolvedGoalSource
		var totalPlanned int64
		if len(g.FundingSources) > 0 {
			sources = make([]resolvedGoalSource, len(g.FundingSources))
			for j, src := range g.FundingSources {
				key := src.ResourceKey()
				rem, seen := remainingBps[key]
				if !seen {
					rem = HouseholdGoalMaxAllocationBps
				}
				eff := min(src.AllocationBps, rem)
				remainingBps[key] = rem - eff
				requestedBps[key] += src.AllocationBps
				resourceGoals[key] = append(resourceGoals[key], g.ID)

				fullBal, balKnown, balMissing, err := resolveSourceBalance(src)
				if err != nil {
					return GoalFeasibilityResult{}, err
				}
				var opening USD
				if balKnown {
					opening, err = AllocateGoalSourceBalance(fullBal, eff)
					if err != nil {
						return GoalFeasibilityResult{}, err
					}
				}
				retBps, retKnown, retMissing := resolveSourceReturn(src)
				var plannedCents int64
				if src.PlannedMonthlyContribution != nil {
					plannedCents = src.PlannedMonthlyContribution.Cents()
					totalPlanned, err = checkedAdd64(totalPlanned, plannedCents)
					if err != nil {
						return GoalFeasibilityResult{}, err
					}
				}
				sources[j] = resolvedGoalSource{
					spec:            src,
					effectiveBps:    eff,
					balanceKnown:    balKnown,
					openingBalance:  opening,
					balanceMissing:  balMissing,
					baseReturnKnown: retKnown,
					baseReturnBps:   retBps,
					returnMissing:   retMissing,
					plannedCents:    plannedCents,
				}
			}
		} else if g.ManualProgressOverride != nil {
			balKnown := false
			var opening USD
			balMissing := ""
			if v, ok := g.ManualProgressOverride.Amount.Value(); ok {
				balKnown = true
				opening = v
			} else {
				balMissing = "missing_input:goal:" + g.ID + ":manualProgressOverride"
			}
			retBps := 0
			retKnown := false
			retMissing := "missing_assumption:expectedReturnsBps.cashBps"
			if plan.Assumptions.ExpectedReturnsBps.CashBps != nil {
				retBps = *plan.Assumptions.ExpectedReturnsBps.CashBps
				retKnown = true
				retMissing = ""
			}
			sources = []resolvedGoalSource{
				{
					spec: GoalFundingSource{
						SourceKind:    "manual_progress_override",
						SourceRef:     g.ID,
						AllocationBps: HouseholdGoalMaxAllocationBps,
					},
					effectiveBps:     HouseholdGoalMaxAllocationBps,
					balanceKnown:     balKnown,
					openingBalance:   opening,
					balanceMissing:   balMissing,
					baseReturnKnown:  retKnown,
					baseReturnBps:    retBps,
					returnMissing:    retMissing,
					isManualOverride: true,
				},
			}
		}

		primaryIdx := PrimaryGoalFundingSourceIndex(g.FundingSources)
		if primaryIdx < 0 && len(sources) > 0 {
			primaryIdx = 0
		}

		prepared[i] = preparedGoal{
			goal:                g,
			effectiveTargetDate: effectiveTargetDate,
			horizonKnown:        horizonKnown,
			horizonMonths:       horizonMonths,
			maxDelayMonths:      maxDelay,
			sources:             sources,
			primaryIdx:          primaryIdx,
			totalPlannedCents:   totalPlanned,
		}
	}

	// Build shared-source overallocation conflicts once (invariant across passes).
	overallocKeys := make([]string, 0)
	for key, reqBps := range requestedBps {
		if reqBps > HouseholdGoalMaxAllocationBps {
			overallocKeys = append(overallocKeys, key)
		}
	}
	slices.Sort(overallocKeys)
	sharedConflicts := make([]GoalConflict, 0, len(overallocKeys))
	for _, key := range overallocKeys {
		reqBps := requestedBps[key]
		excess := reqBps - HouseholdGoalMaxAllocationBps
		gIDs := slices.Clone(resourceGoals[key])
		sharedConflicts = append(sharedConflicts, GoalConflict{
			Kind:         GoalConflictOverallocatedFundingSource,
			Severity:     GoalConflictSeverityWarning,
			ResourceKey:  key,
			GoalIDs:      gIDs,
			AllocatedBps: reqBps,
			ExcessBps:    excess,
			Message:      fmt.Sprintf("funding source %s is allocated %d bps across %d goals (%d bps over 10000 bps cap); lower-priority allocations are capped in priority order", key, reqBps, len(gIDs), excess),
		})
	}

	composeHorizon := maxEvalHorizon
	if composeHorizon < 1 {
		composeHorizon = 1
	}
	if composeHorizon > HouseholdLifeEventMaxHorizonMonths {
		composeHorizon = HouseholdLifeEventMaxHorizonMonths
	}

	// Compose base active life events.
	baseEventIDs := canon.IncludeLifeEventIDs
	if len(baseEventIDs) == 0 {
		baseEventIDs = baseline.BoundLifeEventIDs
	}
	var baseLifeComp ComposeLifeEventsResult
	if len(baseEventIDs) > 0 {
		baseLifeComp, err = composeLifeEventsTx(tx, ComposeLifeEventsRequest{
			AsOf:          canon.AsOf,
			EventIDs:      baseEventIDs,
			HorizonMonths: composeHorizon,
		})
		if err != nil {
			return GoalFeasibilityResult{}, err
		}
	}

	// Run base pass.
	basePass, err := runGoalFeasibilityPass(
		canon.AsOf,
		baseline,
		prepared,
		goalsByID,
		sharedConflicts,
		baseLifeComp,
		nil,
	)
	if err != nil {
		return GoalFeasibilityResult{}, err
	}

	missingSet := make(map[string]struct{}, len(baseline.MissingInputs)+len(basePass.missingInputs))
	for _, m := range baseline.MissingInputs {
		missingSet[m] = struct{}{}
	}
	for _, m := range basePass.missingInputs {
		missingSet[m] = struct{}{}
	}

	// Optional what-if hypothetical life-event pass.
	var lifeEventImpact *GoalLifeEventImpact
	if len(canon.HypotheticalLifeEventIDs) > 0 {
		combinedSet := make(map[string]struct{}, len(baseEventIDs)+len(canon.HypotheticalLifeEventIDs))
		for _, id := range baseEventIDs {
			combinedSet[id] = struct{}{}
		}
		for _, id := range canon.HypotheticalLifeEventIDs {
			combinedSet[id] = struct{}{}
		}
		combinedIDs := sortedBaselineStringSet(combinedSet)
		hypLifeComp, err := composeLifeEventsTx(tx, ComposeLifeEventsRequest{
			AsOf:          canon.AsOf,
			EventIDs:      combinedIDs,
			HorizonMonths: composeHorizon,
		})
		if err != nil {
			return GoalFeasibilityResult{}, err
		}
		shockPass, err := runGoalFeasibilityPass(
			canon.AsOf,
			baseline,
			prepared,
			goalsByID,
			sharedConflicts,
			hypLifeComp,
			nil,
		)
		if err != nil {
			return GoalFeasibilityResult{}, err
		}
		impactMissing := make(map[string]struct{}, len(hypLifeComp.MissingInputs)+len(shockPass.missingInputs))
		for _, m := range hypLifeComp.MissingInputs {
			impactMissing[m] = struct{}{}
			missingSet[m] = struct{}{}
		}
		for _, m := range shockPass.missingInputs {
			impactMissing[m] = struct{}{}
		}
		impactMissingSlice := sortedBaselineStringSet(impactMissing)
		impactComp := BaselineCompletenessComplete
		if len(impactMissingSlice) > 0 {
			impactComp = BaselineCompletenessPartial
		}

		capBefore, capAfter, capDelta := compareMonthlyCapacity(basePass, shockPass)
		shifts, err := diffGoalFeasibilityItems(basePass.goals, shockPass.goals)
		if err != nil {
			return GoalFeasibilityResult{}, err
		}
		lifeEventImpact = &GoalLifeEventImpact{
			HypotheticalLifeEventIDs:       slices.Clone(canon.HypotheticalLifeEventIDs),
			Completeness:                   impactComp,
			MissingInputs:                  impactMissingSlice,
			MonthlyCapacityBefore:          capBefore,
			MonthlyCapacityAfter:           capAfter,
			MonthlyCapacityDelta:           capDelta,
			MonthlyCapacityShortfallBefore: basePass.summary.MonthlyCapacityShortfall,
			MonthlyCapacityShortfallAfter:  shockPass.summary.MonthlyCapacityShortfall,
			TotalRequiredMonthlyBefore:     basePass.summary.TotalRequiredMonthly,
			TotalRequiredMonthlyAfter:      shockPass.summary.TotalRequiredMonthly,
			GoalShifts:                     shifts,
			PostShockGoals:                 shockPass.goals,
			PostShockConflicts:             shockPass.conflicts,
		}
	}

	// Optional what-if assumption sensitivity pass.
	var sensitivity *GoalSensitivityResult
	if canon.AssumptionSensitivity != nil {
		sensPass, err := runGoalFeasibilityPass(
			canon.AsOf,
			baseline,
			prepared,
			goalsByID,
			sharedConflicts,
			baseLifeComp,
			canon.AssumptionSensitivity,
		)
		if err != nil {
			return GoalFeasibilityResult{}, err
		}
		capBefore, capAfter, capDelta := compareMonthlyCapacity(basePass, sensPass)
		shifts, err := diffGoalFeasibilityItems(basePass.goals, sensPass.goals)
		if err != nil {
			return GoalFeasibilityResult{}, err
		}
		sensitivity = &GoalSensitivityResult{
			Spec:                           *canon.AssumptionSensitivity,
			MonthlyCapacityBefore:          capBefore,
			MonthlyCapacityAfter:           capAfter,
			MonthlyCapacityDelta:           capDelta,
			MonthlyCapacityShortfallBefore: basePass.summary.MonthlyCapacityShortfall,
			MonthlyCapacityShortfallAfter:  sensPass.summary.MonthlyCapacityShortfall,
			TotalRequiredMonthlyBefore:     basePass.summary.TotalRequiredMonthly,
			TotalRequiredMonthlyAfter:      sensPass.summary.TotalRequiredMonthly,
			GoalShifts:                     shifts,
			RevisedGoals:                   sensPass.goals,
			RevisedConflicts:               sensPass.conflicts,
		}
	}

	allMissing := sortedBaselineStringSet(missingSet)
	completeness := BaselineCompletenessComplete
	if len(allMissing) > 0 {
		completeness = BaselineCompletenessPartial
	}

	return GoalFeasibilityResult{
		AsOf:                 canon.AsOf,
		PlanID:               plan.ID,
		PlanRevision:         baseline.Plan.Revision,
		HouseholdStateDigest: baseline.Receipt.HouseholdStateDigest,
		Completeness:         completeness,
		MissingInputs:        allMissing,
		BaselineSummary:      basePass.summary,
		Goals:                basePass.goals,
		Conflicts:            basePass.conflicts,
		LifeEventImpact:      lifeEventImpact,
		Sensitivity:          sensitivity,
	}, nil
}

func runGoalFeasibilityPass(
	asOf string,
	baseline BaselinePlanEvaluationResult,
	prepared []preparedGoal,
	allGoalsByID map[string]HouseholdGoal,
	sharedConflicts []GoalConflict,
	lifeComp ComposeLifeEventsResult,
	sens *GoalSensitivitySpec,
) (goalFeasibilityPassResult, error) {
	plan := baseline.Plan.Payload
	returnDeltaBps := 0
	inflationDeltaBps := 0
	var savingsDeltaCents int64
	if sens != nil {
		if sens.ReturnDeltaBps != nil {
			returnDeltaBps = *sens.ReturnDeltaBps
		}
		if sens.InflationDeltaBps != nil {
			inflationDeltaBps = *sens.InflationDeltaBps
		}
		if sens.MonthlySavingsDelta != nil {
			if v, ok := sens.MonthlySavingsDelta.Value(); ok {
				savingsDeltaCents = v.Cents()
			}
		}
	}

	passMissing := map[string]struct{}{}
	for _, m := range lifeComp.MissingInputs {
		passMissing[m] = struct{}{}
	}

	baseAvailVal, baseAvailKnown := baseline.CashFlow.AvailableMonthlySavingsCapacity.Amount.Value()
	var baseAvailCents int64
	if baseAvailKnown {
		var err error
		baseAvailCents, err = checkedAdd64(baseAvailVal.Cents(), savingsDeltaCents)
		if err != nil {
			return goalFeasibilityPassResult{}, err
		}
	}

	// Build monthly capacity deltas from composed life events.
	netDeltaByMonth := map[int]int64{}
	maxShockMonth := 0
	for _, imp := range lifeComp.MonthlyImpacts {
		if imp.MonthOffset < 1 {
			continue
		}
		netDeltaByMonth[imp.MonthOffset] = imp.NetMonthlyCapacityDelta.Cents()
		if imp.MonthOffset > maxShockMonth {
			maxShockMonth = imp.MonthOffset
		}
	}

	// Determine contribution end month for each prepared goal and total planned monthly.
	contribEndMonth := make([]int, len(prepared))
	var totalPlannedCents int64
	maxGoalContribEnd := 0
	for i, pg := range prepared {
		var err error
		totalPlannedCents, err = checkedAdd64(totalPlannedCents, pg.totalPlannedCents)
		if err != nil {
			return goalFeasibilityPassResult{}, err
		}
		if !pg.horizonKnown {
			continue
		}
		endM := pg.horizonMonths
		if pg.goal.Cadence == GoalCadenceRecurring && pg.goal.Recurrence != nil {
			step := GoalRecurrenceStepMonths(pg.goal.Recurrence.Frequency)
			endM = pg.horizonMonths + (pg.goal.Recurrence.OccurrenceCount-1)*step
		}
		contribEndMonth[i] = endM
		if endM > maxGoalContribEnd {
			maxGoalContribEnd = endM
		}
	}

	// Simulate month-by-month priority crowding whenever available capacity < planned monthly.
	simHorizon := maxShockMonth
	if baseAvailKnown && baseAvailCents < totalPlannedCents && maxGoalContribEnd > simHorizon {
		simHorizon = maxGoalContribEnd
	}
	availByMonth := map[int]int64{}
	crowdedSchedule := make([][][]USD, len(prepared))
	crowdedGoalSet := map[string]struct{}{}
	var peakShockShortfallCents int64

	if baseAvailKnown && simHorizon > 0 {
		for t := 1; t <= simHorizon; t++ {
			delta := netDeltaByMonth[t]
			availT, err := checkedAdd64(baseAvailCents, delta)
			if err != nil {
				return goalFeasibilityPassResult{}, err
			}
			availByMonth[t] = availT

			var plannedT int64
			for i, pg := range prepared {
				if contribEndMonth[i] >= t && pg.totalPlannedCents > 0 {
					plannedT, err = checkedAdd64(plannedT, pg.totalPlannedCents)
					if err != nil {
						return goalFeasibilityPassResult{}, err
					}
				}
			}
			if availT >= plannedT {
				continue
			}

			shortfallT, err := checkedSub64(plannedT, availT)
			if err != nil {
				return goalFeasibilityPassResult{}, err
			}
			if shortfallT > peakShockShortfallCents {
				peakShockShortfallCents = shortfallT
			}

			rem := availT
			if rem < 0 {
				rem = 0
			}
			for i, pg := range prepared {
				if contribEndMonth[i] < t || pg.totalPlannedCents == 0 {
					continue
				}
				for j, src := range pg.sources {
					if src.plannedCents == 0 {
						continue
					}
					alloc := min(rem, src.plannedCents)
					rem -= alloc
					if alloc < src.plannedCents {
						crowdedGoalSet[pg.goal.ID] = struct{}{}
						if crowdedSchedule[i] == nil {
							crowdedSchedule[i] = make([][]USD, len(pg.sources))
						}
						if crowdedSchedule[i][j] == nil {
							schedLen := max(contribEndMonth[i], maxShockMonth)
							sched := make([]USD, schedLen)
							plannedUSD := USDFromCents(src.plannedCents)
							for m := range sched {
								sched[m] = plannedUSD
							}
							crowdedSchedule[i][j] = sched
						}
						if t-1 < len(crowdedSchedule[i][j]) {
							crowdedSchedule[i][j][t-1] = USDFromCents(alloc)
						}
					}
				}
			}
		}
	}

	// Pass 1: Evaluate each goal's target, projection, shortfall, minimal deltaC, and delay option.
	type goalEvalState struct {
		item           GoalFeasibilityItem
		assessed       bool
		shortfallCents int64
		projectedCents int64
		currentCents   int64
		nominalCents   int64
		reqIncKnown    bool
		reqIncCents    int64
		minDelay       *int
	}
	states := make([]goalEvalState, len(prepared))

	for i, pg := range prepared {
		g := pg.goal
		gMissing := map[string]struct{}{}

		// 1a. Target amount check.
		targetVal, targetKnown := g.TargetAmount.Value()
		if !targetKnown {
			gMissing["missing_input:goal:"+g.ID+":targetAmount"] = struct{}{}
		}

		// 1b. Horizon check.
		var monthsPtr *int
		if !pg.horizonKnown {
			gMissing["missing_input:goal:"+g.ID+":targetDate"] = struct{}{}
		} else {
			m := pg.horizonMonths
			monthsPtr = &m
		}

		// 1c. Inflation check for real_today.
		var effectiveInflationBps int
		inflationOK := true
		if g.TargetAmountBasis == GoalTargetBasisRealToday {
			if plan.Assumptions.InflationBps == nil {
				inflationOK = false
				gMissing["missing_assumption:inflationBps"] = struct{}{}
			} else {
				effectiveInflationBps = *plan.Assumptions.InflationBps + inflationDeltaBps
			}
		}

		// Compute nominal target if all target inputs are known.
		nominalKnown := false
		var nominalTarget USD
		var baseOccurrences []GoalOccurrence
		var firstOccNominal USD
		if targetKnown && pg.horizonKnown && inflationOK {
			switch g.Cadence {
			case GoalCadenceOneTime:
				if g.TargetAmountBasis == GoalTargetBasisRealToday {
					infTargetDate := pg.effectiveTargetDate
					if infTargetDate == "" {
						infTargetDate = asOf
					}
					nt, err := CompoundGoalInflationTarget(targetVal, g.InflationReferenceDate, infTargetDate, effectiveInflationBps)
					if err != nil {
						return goalFeasibilityPassResult{}, err
					}
					nominalTarget = nt
				} else {
					nominalTarget = targetVal
				}
				nominalKnown = true
			case GoalCadenceRecurring:
				firstAmt := targetVal
				if g.TargetAmountBasis == GoalTargetBasisRealToday {
					infTargetDate := pg.effectiveTargetDate
					if infTargetDate == "" {
						infTargetDate = asOf
					}
					nt, err := CompoundGoalInflationTarget(targetVal, g.InflationReferenceDate, infTargetDate, effectiveInflationBps)
					if err != nil {
						return goalFeasibilityPassResult{}, err
					}
					firstAmt = nt
				}
				firstOccNominal = firstAmt
				effRecInflation := g.Recurrence.AnnualInflationBps + inflationDeltaBps
				occs, totalNom, err := generateGoalOccurrencesWithInflation(
					firstAmt,
					pg.horizonMonths,
					g.Recurrence.Frequency,
					g.Recurrence.OccurrenceCount,
					effRecInflation,
				)
				if err != nil {
					return goalFeasibilityPassResult{}, err
				}
				baseOccurrences = occs
				nominalTarget = totalNom
				nominalKnown = true
			}
		}

		// 1d. Source balance and return checks.
		needCompounding := pg.horizonKnown && (pg.horizonMonths > 0 || (g.Cadence == GoalCadenceRecurring && contribEndMonth[i] > 0))
		allSourcesBalKnown := true
		var currentCents int64
		for _, src := range pg.sources {
			if !src.balanceKnown {
				allSourcesBalKnown = false
				gMissing[src.balanceMissing] = struct{}{}
			} else {
				var err error
				currentCents, err = checkedAdd64(currentCents, src.openingBalance.Cents())
				if err != nil {
					return goalFeasibilityPassResult{}, err
				}
			}
			if needCompounding && !src.baseReturnKnown {
				gMissing[src.returnMissing] = struct{}{}
			}
		}

		resOpts := GoalResolutionOptions{
			AmountFlexibility:             g.Flexibility.AmountFlexibility,
			MinAcceptableAmount:           cloneOtherAssetUSD(g.Flexibility.MinAcceptableAmount),
			TimingFlexibility:             g.Flexibility.TimingFlexibility,
			MaxDelayMonths:                pg.maxDelayMonths,
			AllocatedSpareCapacityMonthly: Balance{},
		}

		if len(gMissing) > 0 {
			missingList := sortedBaselineStringSet(gMissing)
			for _, m := range missingList {
				passMissing[m] = struct{}{}
			}
			var nomBal Balance
			if nominalKnown {
				nomBal = KnownBalance(nominalTarget)
			}
			var curBal Balance
			if allSourcesBalKnown && (len(pg.sources) > 0 || g.ManualProgressOverride == nil) {
				curBal = KnownBalance(USDFromCents(currentCents))
			}
			states[i] = goalEvalState{
				assessed: false,
				item: GoalFeasibilityItem{
					GoalID:                     g.ID,
					Name:                       g.Name,
					Category:                   g.Category,
					Priority:                   g.Priority,
					PriorityRank:               g.PriorityRank,
					Cadence:                    g.Cadence,
					Status:                     GoalFeasibilityStatusUnassessed,
					MonthsToTarget:             monthsPtr,
					NominalTarget:              nomBal,
					CurrentFunded:              curBal,
					ProjectedFunded:            Balance{},
					ExpectedShortfall:          Balance{},
					RequiredImmediateLumpSum:   Balance{},
					RequiredIncrementalMonthly: Balance{},
					SourceProjections:          []GoalSourceProjection{},
					ResolutionOptions:          resOpts,
					MissingInputs:              missingList,
				},
			}
			continue
		}

		// Build compounding sources for this goal.
		compSources := make([]GoalCompoundingSource, len(pg.sources))
		for j, src := range pg.sources {
			effRate := src.baseReturnBps
			if needCompounding {
				effRate += returnDeltaBps
			}
			var sched []USD
			if crowdedSchedule[i] != nil && j < len(crowdedSchedule[i]) {
				sched = crowdedSchedule[i][j]
			}
			compSources[j] = GoalCompoundingSource{
				OpeningBalance:       src.openingBalance,
				MonthlyContribution:  USDFromCents(src.plannedCents),
				MonthlyContributions: sched,
				AnnualReturnBps:      effRate,
			}
		}

		var (
			projectedCents int64
			shortfallCents int64
			sourceProjs    []GoalSourceProjection
			recurringOccs  []GoalRecurringLedgerEntry
			reqLumpBal     Balance
			reqIncBal      Balance
			reqIncKnown    bool
			reqIncCents    int64
			minDelay       *int
		)

		switch g.Cadence {
		case GoalCadenceOneTime:
			proj, err := ProjectOneTimeGoal(compSources, pg.horizonMonths)
			if err != nil {
				return goalFeasibilityPassResult{}, err
			}
			projectedCents = proj.ProjectedFunded.Cents()
			if nominalTarget.Cents() > projectedCents {
				shortfallCents, err = checkedSub64(nominalTarget.Cents(), projectedCents)
				if err != nil {
					return goalFeasibilityPassResult{}, err
				}
			}
			sourceProjs = make([]GoalSourceProjection, len(pg.sources))
			for j, src := range pg.sources {
				p := proj.Sources[j]
				p.SourceKind = src.spec.SourceKind
				p.SourceRef = src.spec.SourceRef
				p.RequestedAllocationBps = src.spec.AllocationBps
				p.EffectiveAllocationBps = src.effectiveBps
				p.PlannedMonthlyContribution = cloneOtherAssetUSD(src.spec.PlannedMonthlyContribution)
				if needCompounding || src.baseReturnKnown {
					r := compSources[j].AnnualReturnBps
					p.AnnualReturnBps = &r
				}
				sourceProjs[j] = p
			}

			if pg.horizonMonths == 0 {
				reqLumpBal = KnownBalance(USDFromCents(shortfallCents))
				reqIncBal = Balance{}
			} else if shortfallCents == 0 {
				reqLumpBal = KnownBalance(USDFromCents(0))
				reqIncBal = KnownBalance(USDFromCents(0))
				reqIncKnown = true
				reqIncCents = 0
			} else if pg.primaryIdx >= 0 && pg.primaryIdx < len(compSources) {
				deltaUSD, err := MinimalIncrementalMonthlyOneTime(compSources, pg.primaryIdx, pg.horizonMonths, nominalTarget)
				if err != nil {
					return goalFeasibilityPassResult{}, err
				}
				reqLumpBal = Balance{}
				reqIncBal = KnownBalance(deltaUSD)
				reqIncKnown = true
				reqIncCents = deltaUSD.Cents()
			} else {
				reqLumpBal = Balance{}
				reqIncBal = Balance{}
			}

			if shortfallCents > 0 && pg.maxDelayMonths > 0 {
				var baseInfMonths int
				if g.TargetAmountBasis == GoalTargetBasisRealToday {
					infTargetDate := pg.effectiveTargetDate
					if infTargetDate == "" {
						infTargetDate = asOf
					}
					var err error
					baseInfMonths, err = GoalHorizonMonths(g.InflationReferenceDate, infTargetDate)
					if err != nil {
						return goalFeasibilityPassResult{}, err
					}
				}
				for d := 1; d <= pg.maxDelayMonths; d++ {
					targetAtD := nominalTarget
					if g.TargetAmountBasis == GoalTargetBasisRealToday {
						var err error
						targetAtD, err = CompoundGoalInflationMonths(targetVal, baseInfMonths+d, effectiveInflationBps)
						if err != nil {
							return goalFeasibilityPassResult{}, err
						}
					}
					pDelay, err := ProjectOneTimeGoal(compSources, pg.horizonMonths+d)
					if err != nil {
						return goalFeasibilityPassResult{}, err
					}
					if pDelay.ProjectedFunded.Cents() >= targetAtD.Cents() {
						delayVal := d
						minDelay = &delayVal
						break
					}
				}
			}

		case GoalCadenceRecurring:
			ledger, err := ProjectRecurringGoal(compSources, baseOccurrences)
			if err != nil {
				return goalFeasibilityPassResult{}, err
			}
			projectedCents = ledger.TotalFunded.Cents()
			shortfallCents = ledger.ExpectedShortfall.Cents()
			recurringOccs = ledger.Occurrences

			sourceProjs, err = buildRecurringSourceProjections(pg.sources, compSources, ledger, needCompounding)
			if err != nil {
				return goalFeasibilityPassResult{}, err
			}

			if shortfallCents == 0 {
				reqLumpBal = KnownBalance(USDFromCents(0))
				reqIncBal = KnownBalance(USDFromCents(0))
				reqIncKnown = true
				reqIncCents = 0
			} else {
				var month0Gap int64
				for _, occ := range ledger.Occurrences {
					if occ.Month == 0 {
						month0Gap, err = checkedAdd64(month0Gap, occ.Shortfall.Cents())
						if err != nil {
							return goalFeasibilityPassResult{}, err
						}
					}
				}
				if month0Gap > 0 || ledger.LastMonth <= 0 {
					reqLumpBal = KnownBalance(USDFromCents(month0Gap))
					reqIncBal = Balance{}
				} else if pg.primaryIdx >= 0 && pg.primaryIdx < len(compSources) {
					deltaUSD, err := MinimalIncrementalMonthlyRecurring(compSources, pg.primaryIdx, baseOccurrences)
					if err != nil {
						return goalFeasibilityPassResult{}, err
					}
					reqLumpBal = Balance{}
					reqIncBal = KnownBalance(deltaUSD)
					reqIncKnown = true
					reqIncCents = deltaUSD.Cents()
				} else {
					reqLumpBal = Balance{}
					reqIncBal = Balance{}
				}
			}

			if shortfallCents > 0 && pg.maxDelayMonths > 0 {
				effRecInflation := g.Recurrence.AnnualInflationBps + inflationDeltaBps
				for d := 1; d <= pg.maxDelayMonths; d++ {
					firstAmtD := firstOccNominal
					if g.TargetAmountBasis == GoalTargetBasisRealToday {
						var err error
						firstAmtD, err = CompoundGoalInflationMonths(firstOccNominal, d, effectiveInflationBps)
						if err != nil {
							return goalFeasibilityPassResult{}, err
						}
					}
					shiftedOccs, _, err := generateGoalOccurrencesWithInflation(
						firstAmtD,
						pg.horizonMonths+d,
						g.Recurrence.Frequency,
						g.Recurrence.OccurrenceCount,
						effRecInflation,
					)
					if err != nil {
						return goalFeasibilityPassResult{}, err
					}
					pDelay, err := ProjectRecurringGoal(compSources, shiftedOccs)
					if err != nil {
						return goalFeasibilityPassResult{}, err
					}
					if pDelay.ExpectedShortfall.Cents() == 0 {
						delayVal := d
						minDelay = &delayVal
						break
					}
				}
			}
		}

		if g.Flexibility.AmountFlexibility != GoalAmountFlexibilityFixed &&
			g.Flexibility.MinAcceptableAmount != nil &&
			projectedCents >= g.Flexibility.MinAcceptableAmount.Cents() {
			resOpts.MeetsMinAcceptableAmount = true
		}
		resOpts.MinDelayMonthsToFund = minDelay

		states[i] = goalEvalState{
			assessed:       true,
			shortfallCents: shortfallCents,
			projectedCents: projectedCents,
			currentCents:   currentCents,
			nominalCents:   nominalTarget.Cents(),
			reqIncKnown:    reqIncKnown,
			reqIncCents:    reqIncCents,
			minDelay:       minDelay,
			item: GoalFeasibilityItem{
				GoalID:                     g.ID,
				Name:                       g.Name,
				Category:                   g.Category,
				Priority:                   g.Priority,
				PriorityRank:               g.PriorityRank,
				Cadence:                    g.Cadence,
				MonthsToTarget:             monthsPtr,
				NominalTarget:              KnownBalance(nominalTarget),
				CurrentFunded:              KnownBalance(USDFromCents(currentCents)),
				ProjectedFunded:            KnownBalance(USDFromCents(projectedCents)),
				ExpectedShortfall:          KnownBalance(USDFromCents(shortfallCents)),
				RequiredImmediateLumpSum:   reqLumpBal,
				RequiredIncrementalMonthly: reqIncBal,
				SourceProjections:          sourceProjs,
				RecurringOccurrences:       recurringOccs,
				ResolutionOptions:          resOpts,
				MissingInputs:              []string{},
			},
		}
	}

	// Pass 2: Allocate remaining monthly savings capacity headroom in priority order
	// and compute totalRequiredMonthly.
	var totalRequiredCents = totalPlannedCents
	var remainingHeadroomCents int64
	if baseAvailKnown {
		if baseAvailCents > totalPlannedCents {
			var err error
			remainingHeadroomCents, err = checkedSub64(baseAvailCents, totalPlannedCents)
			if err != nil {
				return goalFeasibilityPassResult{}, err
			}
		}
	}

	reqDeficitGoalSet := map[string]struct{}{}
	for i := range states {
		st := &states[i]
		if !st.assessed || !st.reqIncKnown {
			continue
		}
		var err error
		totalRequiredCents, err = checkedAdd64(totalRequiredCents, st.reqIncCents)
		if err != nil {
			return goalFeasibilityPassResult{}, err
		}
		if st.reqIncCents <= 0 {
			if baseAvailKnown {
				st.item.ResolutionOptions.AllocatedSpareCapacityMonthly = KnownBalance(USDFromCents(0))
			}
			continue
		}
		reqDeficitGoalSet[st.item.GoalID] = struct{}{}
		if baseAvailKnown {
			if st.reqIncCents <= remainingHeadroomCents {
				st.item.ResolutionOptions.CanCloseWithSpareCapacity = true
				st.item.ResolutionOptions.AllocatedSpareCapacityMonthly = KnownBalance(USDFromCents(st.reqIncCents))
				remainingHeadroomCents -= st.reqIncCents
			} else {
				st.item.ResolutionOptions.CanCloseWithSpareCapacity = false
				st.item.ResolutionOptions.AllocatedSpareCapacityMonthly = KnownBalance(USDFromCents(remainingHeadroomCents))
				remainingHeadroomCents = 0
			}
		}
	}

	// Pass 3: Detect dependency_shortfall conflicts across evaluated goals.
	stateByID := make(map[string]*goalEvalState, len(states))
	for i := range states {
		stateByID[states[i].item.GoalID] = &states[i]
	}
	depConflicts := make([]GoalConflict, 0)
	blockedByDep := map[string]bool{}
	for _, pg := range prepared {
		g := pg.goal
		for _, depID := range g.DependsOnGoalIDs {
			depState, inSet := stateByID[depID]
			if inSet {
				if !depState.assessed || depState.shortfallCents > 0 {
					blockedByDep[g.ID] = true
					reason := "is unassessed"
					if depState.assessed {
						reason = fmt.Sprintf("has expected shortfall %s", USDFromCents(depState.shortfallCents))
					}
					depConflicts = append(depConflicts, GoalConflict{
						Kind:        GoalConflictDependencyShortfall,
						Severity:    GoalConflictSeverityWarning,
						ResourceKey: "goal:" + g.ID + ":" + depID,
						GoalIDs:     []string{g.ID, depID},
						Message:     fmt.Sprintf("goal %q depends on prerequisite goal %q which %s", g.ID, depID, reason),
					})
				}
				continue
			}
			// Prerequisite is outside the evaluated goal subset.
			if depGoal, exists := allGoalsByID[depID]; exists {
				if depGoal.Status == GoalStatusCompleted {
					continue
				}
				blockedByDep[g.ID] = true
				depConflicts = append(depConflicts, GoalConflict{
					Kind:        GoalConflictDependencyShortfall,
					Severity:    GoalConflictSeverityWarning,
					ResourceKey: "goal:" + g.ID + ":" + depID,
					GoalIDs:     []string{g.ID, depID},
					Message:     fmt.Sprintf("goal %q depends on prerequisite goal %q which is not completed and not evaluated", g.ID, depID),
				})
			} else {
				blockedByDep[g.ID] = true
				passMissing["missing_observation:household-goal:"+depID] = struct{}{}
				depConflicts = append(depConflicts, GoalConflict{
					Kind:        GoalConflictDependencyShortfall,
					Severity:    GoalConflictSeverityWarning,
					ResourceKey: "goal:" + g.ID + ":" + depID,
					GoalIDs:     []string{g.ID, depID},
					Message:     fmt.Sprintf("goal %q depends on prerequisite goal %q which was not found as of %s", g.ID, depID, asOf),
				})
			}
		}
	}

	// Pass 4: Final 5-state classification per goal.
	items := make([]GoalFeasibilityItem, len(states))
	for i := range states {
		st := &states[i]
		if !st.assessed {
			items[i] = st.item
			continue
		}
		switch {
		case st.shortfallCents == 0 && st.currentCents >= st.nominalCents && !blockedByDep[st.item.GoalID]:
			st.item.Status = GoalFeasibilityStatusFunded
		case st.shortfallCents == 0 && st.currentCents >= st.nominalCents && blockedByDep[st.item.GoalID]:
			st.item.Status = GoalFeasibilityStatusAtRisk
		case st.shortfallCents == 0:
			st.item.Status = GoalFeasibilityStatusOnTrack
		case st.item.ResolutionOptions.MeetsMinAcceptableAmount ||
			st.item.ResolutionOptions.MinDelayMonthsToFund != nil ||
			st.item.ResolutionOptions.CanCloseWithSpareCapacity:
			st.item.Status = GoalFeasibilityStatusAtRisk
		default:
			st.item.Status = GoalFeasibilityStatusShortfall
		}
		items[i] = st.item
	}

	// Pass 5: Build conflicts and GoalBaselineSummary.
	conflicts := make([]GoalConflict, 0, len(sharedConflicts)+len(depConflicts)+1)
	conflicts = append(conflicts, sharedConflicts...)
	conflicts = append(conflicts, depConflicts...)

	var (
		capAvailBal     Balance
		capShortfallBal Balance
	)
	if baseAvailKnown {
		capAvailBal = KnownBalance(USDFromCents(baseAvailCents))
		var steadyDeficitCents int64
		if totalRequiredCents > baseAvailCents {
			var err error
			steadyDeficitCents, err = checkedSub64(totalRequiredCents, baseAvailCents)
			if err != nil {
				return goalFeasibilityPassResult{}, err
			}
		}
		overallShortfallCents := max(peakShockShortfallCents, steadyDeficitCents)
		capShortfallBal = KnownBalance(USDFromCents(overallShortfallCents))
		if overallShortfallCents > 0 {
			affected := make([]string, 0)
			for _, pg := range prepared {
				id := pg.goal.ID
				_, crowded := crowdedGoalSet[id]
				_, reqDef := reqDeficitGoalSet[id]
				if crowded || (steadyDeficitCents > 0 && reqDef) {
					affected = append(affected, id)
				}
			}
			shortfallBalCopy := capShortfallBal
			msg := fmt.Sprintf("monthly goal savings requirements exceed available household savings capacity by %s/mo", USDFromCents(overallShortfallCents))
			if peakShockShortfallCents > 0 && peakShockShortfallCents >= steadyDeficitCents {
				msg = fmt.Sprintf("life-event capacity shock reduces available monthly savings capacity below planned goal contributions by %s/mo", USDFromCents(overallShortfallCents))
			}
			conflicts = append(conflicts, GoalConflict{
				Kind:                     GoalConflictSavingsCapacityDeficit,
				Severity:                 GoalConflictSeverityError,
				ResourceKey:              GoalConflictResourceSavingsCapacity,
				GoalIDs:                  affected,
				MonthlyCapacityShortfall: &shortfallBalCopy,
				Message:                  msg,
			})
		}
	}

	slices.SortFunc(conflicts, compareGoalConflicts)

	diags := slices.Clone(baseline.Diagnostics)
	if diags == nil {
		diags = []BaselineDiagnostic{}
	}
	summary := GoalBaselineSummary{
		AvailableMonthlySavingsCapacity: capAvailBal,
		TotalPlannedMonthly:             USDFromCents(totalPlannedCents),
		TotalRequiredMonthly:            USDFromCents(totalRequiredCents),
		MonthlyCapacityShortfall:        capShortfallBal,
		AssumptionsStale:                baseline.AssumptionsStale,
		AssumptionsDigest:               baseline.Receipt.AssumptionsDigest,
		Diagnostics:                     diags,
	}

	return goalFeasibilityPassResult{
		summary:            summary,
		goals:              items,
		conflicts:          conflicts,
		missingInputs:      sortedBaselineStringSet(passMissing),
		availByMonth:       availByMonth,
		baseAvailKnown:     baseAvailKnown,
		baseAvailCents:     baseAvailCents,
		peakShockShortfall: peakShockShortfallCents,
	}, nil
}

func buildRecurringSourceProjections(
	resolved []resolvedGoalSource,
	compSources []GoalCompoundingSource,
	ledger GoalRecurringProjection,
	needCompounding bool,
) ([]GoalSourceProjection, error) {
	// Replay per-source contributions and interest accurately alongside occurrence debits
	// so TotalContributions, TotalInterest, and EndingBalance match ProjectRecurringGoal exactly.
	bals := make([]int64, len(compSources))
	totalContribs := make([]int64, len(compSources))
	totalInterest := make([]int64, len(compSources))
	for i, src := range compSources {
		bals[i] = src.OpeningBalance.Cents()
	}
	occByMonth := map[int][]GoalRecurringLedgerEntry{}
	for _, occ := range ledger.Occurrences {
		occByMonth[occ.Month] = append(occByMonth[occ.Month], occ)
	}
	debitMonth := func(month int) {
		for _, occ := range occByMonth[month] {
			rem := occ.Due.Cents()
			for i := range bals {
				if rem == 0 {
					break
				}
				if bals[i] <= 0 {
					continue
				}
				take := min(bals[i], rem)
				bals[i] -= take
				rem -= take
			}
		}
	}
	debitMonth(0)
	for t := 1; t <= ledger.LastMonth; t++ {
		for i, src := range compSources {
			interest, err := mulDivHalfToEven(bals[i], int64(src.AnnualReturnBps), goalMonthlyRateDenominator)
			if err != nil {
				return nil, err
			}
			contrib := src.contributionAt(t)
			bals[i], err = checkedAdd64(bals[i], interest)
			if err != nil {
				return nil, err
			}
			bals[i], err = checkedAdd64(bals[i], contrib)
			if err != nil {
				return nil, err
			}
			totalInterest[i], err = checkedAdd64(totalInterest[i], interest)
			if err != nil {
				return nil, err
			}
			totalContribs[i], err = checkedAdd64(totalContribs[i], contrib)
			if err != nil {
				return nil, err
			}
		}
		debitMonth(t)
	}

	out := make([]GoalSourceProjection, len(resolved))
	for i, src := range resolved {
		proj := GoalSourceProjection{
			SourceKind:                 src.spec.SourceKind,
			SourceRef:                  src.spec.SourceRef,
			RequestedAllocationBps:     src.spec.AllocationBps,
			EffectiveAllocationBps:     src.effectiveBps,
			PlannedMonthlyContribution: cloneOtherAssetUSD(src.spec.PlannedMonthlyContribution),
			OpeningBalance:             src.openingBalance,
			TotalContributions:         USDFromCents(totalContribs[i]),
			TotalInterest:              USDFromCents(totalInterest[i]),
			EndingBalance:              USDFromCents(bals[i]),
		}
		if needCompounding || src.baseReturnKnown {
			r := compSources[i].AnnualReturnBps
			proj.AnnualReturnBps = &r
		}
		out[i] = proj
	}
	return out, nil
}

func compareGoalConflicts(a, b GoalConflict) int {
	kindRank := func(k GoalConflictKind) int {
		switch k {
		case GoalConflictOverallocatedFundingSource:
			return 1
		case GoalConflictSavingsCapacityDeficit:
			return 2
		case GoalConflictDependencyShortfall:
			return 3
		default:
			return 4
		}
	}
	if c := cmp.Compare(kindRank(a.Kind), kindRank(b.Kind)); c != 0 {
		return c
	}
	if c := strings.Compare(a.ResourceKey, b.ResourceKey); c != 0 {
		return c
	}
	return strings.Compare(a.Message, b.Message)
}

func compareMonthlyCapacity(before, after goalFeasibilityPassResult) (Balance, Balance, Balance) {
	if !before.baseAvailKnown || !after.baseAvailKnown {
		return before.summary.AvailableMonthlySavingsCapacity, after.summary.AvailableMonthlySavingsCapacity, Balance{}
	}
	monthsSet := map[int]struct{}{}
	for m := range before.availByMonth {
		monthsSet[m] = struct{}{}
	}
	for m := range after.availByMonth {
		monthsSet[m] = struct{}{}
	}
	months := make([]int, 0, len(monthsSet))
	for m := range monthsSet {
		months = append(months, m)
	}
	slices.Sort(months)

	getAvail := func(p goalFeasibilityPassResult, m int) int64 {
		if v, ok := p.availByMonth[m]; ok {
			return v
		}
		return p.baseAvailCents
	}

	var (
		hasDrop     bool
		dropBefore  int64
		dropAfter   int64
		hasIncrease bool
		incBefore   int64
		incAfter    int64
		maxIncDelta int64
	)
	for _, m := range months {
		b := getAvail(before, m)
		a := getAvail(after, m)
		if a < b {
			if !hasDrop || a < dropAfter {
				hasDrop = true
				dropBefore = b
				dropAfter = a
			}
		} else if a > b {
			d := a - b
			if !hasIncrease || d > maxIncDelta {
				hasIncrease = true
				incBefore = b
				incAfter = a
				maxIncDelta = d
			}
		}
	}

	var bVal, aVal int64
	switch {
	case hasDrop:
		bVal, aVal = dropBefore, dropAfter
	case hasIncrease:
		bVal, aVal = incBefore, incAfter
	default:
		bVal, aVal = before.baseAvailCents, after.baseAvailCents
	}
	delta, err := checkedSub64(aVal, bVal)
	if err != nil {
		return KnownBalance(USDFromCents(bVal)), KnownBalance(USDFromCents(aVal)), Balance{}
	}
	return KnownBalance(USDFromCents(bVal)), KnownBalance(USDFromCents(aVal)), KnownBalance(USDFromCents(delta))
}

func diffBalance(before, after Balance) (Balance, error) {
	bVal, bOK := before.Value()
	aVal, aOK := after.Value()
	if !bOK || !aOK {
		return Balance{}, nil
	}
	d, err := checkedSub64(aVal.Cents(), bVal.Cents())
	if err != nil {
		return Balance{}, err
	}
	return KnownBalance(USDFromCents(d)), nil
}

func diffGoalFeasibilityItems(before, after []GoalFeasibilityItem) ([]GoalFeasibilityShift, error) {
	afterByID := make(map[string]GoalFeasibilityItem, len(after))
	for _, item := range after {
		afterByID[item.GoalID] = item
	}
	shifts := make([]GoalFeasibilityShift, 0, len(before))
	for _, b := range before {
		a, ok := afterByID[b.GoalID]
		if !ok {
			continue
		}
		sfDelta, err := diffBalance(b.ExpectedShortfall, a.ExpectedShortfall)
		if err != nil {
			return nil, err
		}
		incDelta, err := diffBalance(b.RequiredIncrementalMonthly, a.RequiredIncrementalMonthly)
		if err != nil {
			return nil, err
		}
		shifts = append(shifts, GoalFeasibilityShift{
			GoalID:                           b.GoalID,
			StatusBefore:                     b.Status,
			StatusAfter:                      a.Status,
			ProjectedFundedBefore:            b.ProjectedFunded,
			ProjectedFundedAfter:             a.ProjectedFunded,
			ShortfallBefore:                  b.ExpectedShortfall,
			ShortfallAfter:                   a.ExpectedShortfall,
			ShortfallDelta:                   sfDelta,
			RequiredIncrementalMonthlyBefore: b.RequiredIncrementalMonthly,
			RequiredIncrementalMonthlyAfter:  a.RequiredIncrementalMonthly,
			RequiredIncrementalMonthlyDelta:  incDelta,
			MinDelayMonthsToFundBefore:       cloneIntPtr(b.ResolutionOptions.MinDelayMonthsToFund),
			MinDelayMonthsToFundAfter:        cloneIntPtr(a.ResolutionOptions.MinDelayMonthsToFund),
		})
	}
	return shifts, nil
}
