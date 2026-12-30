package planning

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math/big"
	"slices"
	"strings"
	"time"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/budget"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
)

const (
	strategyDiagNoActiveMandate        = "no_active_mandate"
	strategyMissingHouseholdCash       = "household_cash"
	strategyMissingMonthlySavingsCap   = "monthly_savings_capacity"
	strategyMissingLoanPrincipalPrefix = "loan_principal:"
	strategySourceCashTaxFeedback      = "cash_tax_feedback"
	strategyMandateStatusNoActive      = "no_active_mandate"
)

// strategyExtraResourceDebit represents an injected resource debit from
// another constraint subsystem (for example, joint federal ordinary cash-tax
// feedback from taxPaidFromResourceRef computed by strategy_tax_bucket_eval.go).
type strategyExtraResourceDebit struct {
	ResourceRef   string
	Timing        StrategyEffectTiming
	Amount        USD
	EffectiveDate string
	ActionID      string
	Source        string
}

type strategyHydratedGoal struct {
	goal                   HouseholdGoal
	revision               Revision
	assessed               bool
	nominalTargetCents     int64
	baselineProjectedCents int64
	baselineShortfallCents int64
	baselineFundedCents    int64
	monthsToTarget         int
	baseSources            []GoalCompoundingSource
	primaryReturnBps       int
	occurrences            []GoalOccurrence
	missingInputs          []string
}

// strategyResourceSnapshot holds read-only household state hydrated once
// inside a single h.db.View transaction for joint strategy constraint
// evaluation across resource conservation, portfolio mandate bounds, and C10
// goal contention.
type strategyResourceSnapshot struct {
	asOf                    string
	cashHorizonThroughMonth string
	cashHorizonEndDate      string

	observedLiquidCash Balance
	troughCash         Balance
	deployableCash     Balance

	mandatePresent  bool
	mandateRevision Revision
	mandate         HouseholdMandate
	reserveFloor    Balance
	reserveTarget   Balance

	baselinePlanPresent    bool
	baselinePlanRevision   Revision
	monthlySavingsCapacity Balance

	activeLoanPrincipals map[string]USD

	portfolioDenominatorKnown bool
	portfolioTotalCents       int64
	portfolioSymbolCents      map[string]int64
	portfolioAllocKnown       bool
	portfolioAllocTotalCents  int64
	portfolioClassCents       map[string]int64
	portfolioDiagnostics      []string

	goals              []strategyHydratedGoal
	totalGoalShortfall Balance
	goalShortfalls     map[string]Balance

	boundRevisions        []BaselineBoundRevision
	baselineMissingInputs []string
}

// strategyResourceEvalInput supplies one CompositeStrategy, its resolved
// action catalog, plain-data caller resourceLimits, optional injected extra
// resource debits (such as cash-tax feedback), and allocation-band breach
// severity policy.
type strategyResourceEvalInput struct {
	Strategy                     CompositeStrategy
	ActionByID                   map[string]CandidateFinancialAction
	ResourceLimits               []StrategyResourceLimit
	ExtraResourceDebits          []strategyExtraResourceDebit
	AllocationBandBreachSeverity StrategyAllocationBandBreachSeverity
}

// strategyResourceEvalOutput returns deterministic violations, warnings,
// missing inputs, exact-cent resource ledgers, post-strategy mandate
// compliance, C10 goal impacts, and cash-flow aggregates for one strategy.
type strategyResourceEvalOutput struct {
	Violations          []ConstraintViolation
	Warnings            []ConstraintViolation
	MissingInputs       []string
	ResourceAllocations []ResourceAllocationEntry
	MandateCompliance   MandateComplianceDelta
	GoalImpacts         []GoalImpactSummary
	CashFlowSummary     StrategyCashFlowSummary
}

func strategyEffectiveCashHorizonThroughMonth(asOf, cashHorizonThroughMonth string) (string, error) {
	asOfDate, err := parseStrictISODate(asOf)
	if err != nil {
		return "", contractjson.At("asOf", err)
	}
	if cashHorizonThroughMonth != "" {
		if err := validateStrategyYearMonth(cashHorizonThroughMonth); err != nil {
			return "", contractjson.At("cashHorizonThroughMonth", err)
		}
		if cashHorizonThroughMonth < asOf[:7] {
			return "", contractjson.At("cashHorizonThroughMonth", errors.New("cashHorizonThroughMonth must be on or after asOf month"))
		}
		return cashHorizonThroughMonth, nil
	}
	firstOfAsOfMonth := time.Date(asOfDate.Year(), asOfDate.Month(), 1, 0, 0, 0, 0, time.UTC)
	return firstOfAsOfMonth.AddDate(0, 1, 0).Format("2006-01"), nil
}

// hydrateStrategyResourceSnapshotTx hydrates all read-only household state
// needed for generic resource conservation, portfolio mandate bounds, and C10
// goal contention inside one existing household.Reader transaction.
func hydrateStrategyResourceSnapshotTx(
	ctx context.Context,
	tx household.Reader,
	dbPath string,
	asOf string,
	baselinePlanID string,
	cashHorizonThroughMonth string,
) (*strategyResourceSnapshot, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if tx == nil {
		return nil, contractjson.Invalid(errors.New("household reader is required"))
	}
	if err := validateStrategyCivilDate(asOf); err != nil {
		return nil, contractjson.At("asOf", err)
	}
	if baselinePlanID != "" {
		if err := ValidateBaselinePlanID(baselinePlanID); err != nil {
			return nil, contractjson.At("baselinePlanId", err)
		}
	}
	throughMonth, err := strategyEffectiveCashHorizonThroughMonth(asOf, cashHorizonThroughMonth)
	if err != nil {
		return nil, err
	}
	horizonEndDate, err := civilMonthEndDate(throughMonth)
	if err != nil {
		return nil, err
	}

	snap := &strategyResourceSnapshot{
		asOf:                    asOf,
		cashHorizonThroughMonth: throughMonth,
		cashHorizonEndDate:      horizonEndDate,
		activeLoanPrincipals:    make(map[string]USD),
		portfolioSymbolCents:    make(map[string]int64),
		portfolioClassCents:     make(map[string]int64),
		portfolioDiagnostics:    []string{},
		goals:                   []strategyHydratedGoal{},
		goalShortfalls:          make(map[string]Balance),
		boundRevisions:          []BaselineBoundRevision{},
		baselineMissingInputs:   []string{},
	}

	// 1. Active HouseholdMandate via readActiveMandateTx.
	mandateEnv, hasMandate, err := readActiveMandateTx(tx)
	if err != nil {
		return nil, err
	}
	var reserveFloorUSD USD
	if hasMandate && mandateEnv != nil {
		snap.mandatePresent = true
		snap.mandateRevision = mandateEnv.Revision
		snap.mandate = mandateEnv.Payload
		reserveFloorUSD = mandateEnv.Payload.CashReserveFloor
		snap.reserveFloor = KnownBalance(mandateEnv.Payload.CashReserveFloor)
		snap.reserveTarget = KnownBalance(mandateEnv.Payload.CashReserveTarget)
		snap.boundRevisions = append(snap.boundRevisions, BaselineBoundRevision{
			Domain:   "household_mandate",
			ID:       HouseholdMandateDefaultID,
			Revision: mandateEnv.Revision,
			AsOf:     mandateEnv.EffectiveAt,
		})
	} else {
		snap.reserveFloor = KnownBalance(USDFromCents(0))
		snap.reserveTarget = KnownBalance(USDFromCents(0))
	}

	// 2. Budget records, CashCalendar, HouseholdDeadlines, and active LenderLoans.
	budgetPlan, err := budget.Records(ctx, tx)
	if err != nil {
		return nil, err
	}
	if err := hydrateStrategyCashAndDeadlinesTx(ctx, tx, budgetPlan, reserveFloorUSD, snap); err != nil {
		return nil, err
	}
	for _, loan := range budgetPlan.LenderLoans {
		if loan.Archived || loan.Date > asOf {
			continue
		}
		_, remainingDebt, err := lenderPrincipalAsOf(budgetPlan, loan, asOf)
		if err != nil {
			return nil, err
		}
		if remainingDebt.Cents() < 0 {
			remainingDebt = USDFromCents(0)
		}
		snap.activeLoanPrincipals[loan.ID] = remainingDebt
		if loan.Revision != "" {
			snap.boundRevisions = append(snap.boundRevisions, BaselineBoundRevision{
				Domain:   "lender_loan",
				ID:       loan.ID,
				Revision: Revision(loan.Revision),
				AsOf:     loan.Date,
			})
		}
	}

	// 3. BaselineFinancialPlan and monthly savings capacity.
	if err := hydrateStrategyBaselinePlanTx(ctx, tx, dbPath, asOf, baselinePlanID, snap); err != nil {
		return nil, err
	}

	// 4. Baseline portfolio holdings for single-stock concentration and allocation targets.
	if err := hydrateStrategyPortfolioTx(tx, asOf, snap); err != nil {
		return nil, err
	}

	// 5. C10 active HouseholdGoals and baseline shortfalls.
	if err := hydrateStrategyGoalsTx(ctx, tx, dbPath, asOf, baselinePlanID, snap); err != nil {
		return nil, err
	}

	// Deterministic ordering for bound revisions and missing inputs.
	slices.SortFunc(snap.boundRevisions, func(a, b BaselineBoundRevision) int {
		if c := cmp.Compare(a.Domain, b.Domain); c != 0 {
			return c
		}
		if c := cmp.Compare(a.ID, b.ID); c != 0 {
			return c
		}
		return cmp.Compare(string(a.Revision), string(b.Revision))
	})
	snap.baselineMissingInputs = nonNilSortedStrings(snap.baselineMissingInputs)
	snap.portfolioDiagnostics = nonNilSortedStrings(snap.portfolioDiagnostics)

	return snap, nil
}

func hydrateStrategyCashAndDeadlinesTx(
	ctx context.Context,
	tx household.Reader,
	budgetPlan budget.Plan,
	reserveFloor USD,
	snap *strategyResourceSnapshot,
) error {
	cal, err := calendarFor(ctx, budgetPlan, snap.asOf[:7], snap.cashHorizonThroughMonth, reserveFloor)
	if err != nil {
		return err
	}

	includeStatutory := false
	dlRes, err := householdDeadlinesTx(ctx, tx, HouseholdDeadlinesRequest{
		From:                     snap.asOf,
		Through:                  snap.cashHorizonEndDate,
		AsOf:                     snap.asOf,
		Categories:               []string{DeadlineCategoryEstimatedTax, DeadlineCategoryInsuranceRenewal},
		IncludeStatutoryDefaults: &includeStatutory,
	})
	if err != nil {
		return err
	}

	// Collect non-budget obligated cash outflows from HouseholdDeadlines so
	// budget bills already reflected in CashCalendar are never double-counted.
	deadlineOutflowsByDate := make(map[string]int64)
	for _, item := range dlRes.Deadlines {
		if item.DueDate < snap.asOf || item.DueDate > snap.cashHorizonEndDate {
			continue
		}
		var outflowCents int64
		switch item.Category {
		case DeadlineCategoryEstimatedTax:
			if item.PaymentStatus == "paid" {
				continue
			}
			if item.RemainingAmount != nil {
				outflowCents = item.RemainingAmount.Cents()
			} else if amt, ok := item.Amount.Value(); ok {
				outflowCents = amt.Cents()
			}
		case DeadlineCategoryInsuranceRenewal:
			// Only policy_renewal carries an annual premium outflow; term_expiry
			// carries CoverageAmount and is not a cash debit.
			if item.Subtype != "policy_renewal" {
				continue
			}
			if amt, ok := item.Amount.Value(); ok {
				outflowCents = amt.Cents()
			}
		default:
			continue
		}
		if outflowCents <= 0 {
			continue
		}
		next, err := checkedAdd64(deadlineOutflowsByDate[item.DueDate], outflowCents)
		if err != nil {
			return err
		}
		deadlineOutflowsByDate[item.DueDate] = next
	}

	var (
		hasCalendarCash  bool
		observedCents    int64
		troughCents      int64
		cumExtraOutflows int64
	)

	for _, day := range cal.Days {
		if day.Date < snap.asOf || day.Date > snap.cashHorizonEndDate {
			continue
		}
		if extra := deadlineOutflowsByDate[day.Date]; extra > 0 {
			cumExtraOutflows, err = checkedAdd64(cumExtraOutflows, extra)
			if err != nil {
				return err
			}
		}
		closing, known := day.Closing.Value()
		if !known {
			continue
		}
		if !hasCalendarCash {
			if day.Date == snap.asOf && budgetPlan.Balance != nil && budgetPlan.Balance.Date == snap.asOf {
				if openVal, openKnown := day.Opening.Value(); openKnown {
					observedCents = openVal.Cents()
				} else {
					observedCents = closing.Cents()
				}
			} else {
				observedCents = closing.Cents()
			}
		}
		effectiveClose, err := checkedSub64(closing.Cents(), cumExtraOutflows)
		if err != nil {
			return err
		}
		if !hasCalendarCash || effectiveClose < troughCents {
			troughCents = effectiveClose
		}
		hasCalendarCash = true
	}

	if hasCalendarCash {
		snap.observedLiquidCash = KnownBalance(USDFromCents(observedCents))
		snap.troughCash = KnownBalance(USDFromCents(troughCents))
	} else {
		// Fall back to household liquid deposit cash (e.g., bank register balances
		// when Budget opening cash is not configured).
		currencyReport, _, err := buildRiskCurrencyReportTx(ctx, tx, snap.asOf)
		if err != nil {
			return err
		}
		liquidCents, known, _, err := resolveRiskLiquidDepositCash(currencyReport, budgetPlan)
		if err != nil {
			return err
		}
		if known {
			snap.observedLiquidCash = KnownBalance(USDFromCents(liquidCents))
			running := liquidCents
			minCash := liquidCents
			for _, day := range cal.Days {
				if day.Date < snap.asOf || day.Date > snap.cashHorizonEndDate {
					continue
				}
				running, err = checkedAdd64(running, day.NetChange.Cents())
				if err != nil {
					return err
				}
				if extra := deadlineOutflowsByDate[day.Date]; extra > 0 {
					running, err = checkedSub64(running, extra)
					if err != nil {
						return err
					}
				}
				if running < minCash {
					minCash = running
				}
			}
			snap.troughCash = KnownBalance(USDFromCents(minCash))
		}
	}

	if trough, ok := snap.troughCash.Value(); ok {
		floorCents := int64(0)
		if snap.mandatePresent {
			floorCents = snap.mandate.CashReserveFloor.Cents()
		}
		deployableCents, err := checkedSub64(trough.Cents(), floorCents)
		if err != nil {
			return err
		}
		if deployableCents < 0 {
			deployableCents = 0
		}
		snap.deployableCash = KnownBalance(USDFromCents(deployableCents))
	}
	return nil
}

func hydrateStrategyBaselinePlanTx(
	ctx context.Context,
	tx household.Reader,
	dbPath string,
	asOf string,
	baselinePlanID string,
	snap *strategyResourceSnapshot,
) error {
	var (
		res BaselinePlanEvaluationResult
		ok  bool
		err error
	)
	if baselinePlanID != "" {
		res, err = evaluateBaselinePlanTx(ctx, tx, dbPath, EvaluateBaselinePlanRequest{
			AsOf:   asOf,
			PlanID: baselinePlanID,
		})
		if err != nil {
			return err
		}
		ok = true
	} else {
		plansAsOf, err := listBaselinePlansAsOfTx(tx, asOf)
		if err != nil {
			return err
		}
		if _, planErr := selectDefaultOrSoleBaselinePlan(plansAsOf, asOf); planErr == nil {
			res, err = evaluateBaselinePlanTx(ctx, tx, dbPath, EvaluateBaselinePlanRequest{
				AsOf: asOf,
			})
			if err != nil {
				return err
			}
			ok = true
		}
	}
	if !ok {
		return nil
	}
	snap.baselinePlanPresent = true
	snap.baselinePlanRevision = res.Plan.Revision
	snap.monthlySavingsCapacity = res.CashFlow.AvailableMonthlySavingsCapacity.Amount
	snap.boundRevisions = append(snap.boundRevisions, BaselineBoundRevision{
		Domain:   "baseline_plan",
		ID:       res.Plan.Payload.ID,
		Revision: res.Plan.Revision,
		AsOf:     res.Plan.EffectiveAt,
	})
	return nil
}

func hydrateStrategyPortfolioTx(
	tx household.Reader,
	asOf string,
	snap *strategyResourceSnapshot,
) error {
	conc, concDiags, err := assessHouseholdConcentration(tx, asOf, AssessHouseholdRiskRequest{
		AsOf: asOf,
	})
	if err != nil {
		return err
	}
	switch conc.Status {
	case RiskStatusReady:
		denom, ok := conc.TotalPortfolioDenominatorUSD.Value()
		if ok {
			snap.portfolioDenominatorKnown = true
			snap.portfolioTotalCents = denom.Cents()
			for _, pos := range conc.Positions {
				if pos.Symbol == "" {
					continue
				}
				snap.portfolioSymbolCents[pos.Symbol] = pos.CombinedValueUSD.Cents()
			}
		}
	case RiskStatusNotApplicable:
		snap.portfolioDenominatorKnown = true
		snap.portfolioTotalCents = 0
	default:
		snap.portfolioDenominatorKnown = false
		for _, d := range concDiags {
			snap.portfolioDiagnostics = append(snap.portfolioDiagnostics, d.Code)
		}
	}

	// Scan active investment accounts for exact asset-class totals matching
	// evaluateMandateAllocationRule semantics.
	var (
		allocTotalCents int64
		allocIncomplete bool
	)
	err = scanInvestmentAccounts(tx, func(current InvestmentAccountDetail) error {
		revisions, err := readValuations(tx, current.Account.ID)
		if err != nil {
			return err
		}
		d, found := valuationAsOf(revisions, asOf)
		if !found {
			if !current.Account.Archived && current.Account.AsOf == "" {
				allocIncomplete = true
				snap.portfolioDiagnostics = append(snap.portfolioDiagnostics, "missing_balance")
			}
			return nil
		}
		if d.Account.Archived {
			return nil
		}
		if d.Revision != "" {
			snap.boundRevisions = append(snap.boundRevisions, BaselineBoundRevision{
				Domain:   "investment_account",
				ID:       d.Account.ID,
				Revision: d.Revision,
				AsOf:     d.Account.AsOf,
			})
		}
		balance, known := d.Account.Balance.Value()
		if !known {
			allocIncomplete = true
			snap.portfolioDiagnostics = append(snap.portfolioDiagnostics, "missing_balance")
			return nil
		}
		if balance.Cents() > 0 && d.HoldingsStatus == "unitemized" {
			allocIncomplete = true
			snap.portfolioDiagnostics = append(snap.portfolioDiagnostics, "unitemized_investment_accounts")
			return nil
		}
		if balance != d.ItemizedValue {
			allocIncomplete = true
			snap.portfolioDiagnostics = append(snap.portfolioDiagnostics, "unitemized_investment_accounts")
			return nil
		}
		for _, h := range d.Account.Holdings {
			if h.Value.Cents() == 0 {
				continue
			}
			cls := string(h.AssetClass)
			if cls == "" || !validAssetClass(cls) {
				allocIncomplete = true
				snap.portfolioDiagnostics = append(snap.portfolioDiagnostics, "missing_asset_class")
				continue
			}
			snap.portfolioClassCents[cls], err = checkedAdd64(snap.portfolioClassCents[cls], h.Value.Cents())
			if err != nil {
				return err
			}
			allocTotalCents, err = checkedAdd64(allocTotalCents, h.Value.Cents())
			if err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	snap.portfolioAllocKnown = !allocIncomplete
	snap.portfolioAllocTotalCents = allocTotalCents
	return nil
}

func hydrateStrategyGoalsTx(
	ctx context.Context,
	tx household.Reader,
	dbPath string,
	asOf string,
	baselinePlanID string,
	snap *strategyResourceSnapshot,
) error {
	activeGoalEnvs, err := listHouseholdGoalsTx(tx, ListHouseholdGoalsRequest{
		AsOf:   asOf,
		Status: GoalStatusActive,
	})
	if err != nil {
		return err
	}
	if len(activeGoalEnvs) == 0 {
		snap.totalGoalShortfall = KnownBalance(USDFromCents(0))
		return nil
	}

	goalEnvByID := make(map[string]VersionedEnvelope[HouseholdGoal], len(activeGoalEnvs))
	for _, env := range activeGoalEnvs {
		goalEnvByID[env.Payload.ID] = env
		snap.boundRevisions = append(snap.boundRevisions, BaselineBoundRevision{
			Domain:   "household_goal",
			ID:       env.Payload.ID,
			Revision: env.Revision,
			AsOf:     env.EffectiveAt,
		})
	}

	var (
		totalShortfallCents int64
		allAssessed         = true
	)

	if snap.baselinePlanPresent {
		goalRes, err := evaluateGoalFeasibilityTx(ctx, tx, dbPath, EvaluateGoalFeasibilityRequest{
			AsOf:   asOf,
			PlanID: baselinePlanID,
		})
		if err != nil {
			return err
		}
		for _, item := range goalRes.Goals {
			env, ok := goalEnvByID[item.GoalID]
			if !ok {
				continue
			}
			hg := strategyHydratedGoal{
				goal:          env.Payload,
				revision:      env.Revision,
				missingInputs: nonNilSortedStrings(item.MissingInputs),
			}
			if item.MonthsToTarget != nil {
				hg.monthsToTarget = *item.MonthsToTarget
			}
			baseSources := make([]GoalCompoundingSource, 0, len(item.SourceProjections))
			primaryReturnBps := 0
			for idx, sp := range item.SourceProjections {
				retBps := 0
				if sp.AnnualReturnBps != nil {
					retBps = *sp.AnnualReturnBps
				}
				if idx == 0 {
					primaryReturnBps = retBps
				}
				var monthly USD
				if sp.PlannedMonthlyContribution != nil {
					monthly = *sp.PlannedMonthlyContribution
				}
				baseSources = append(baseSources, GoalCompoundingSource{
					OpeningBalance:      sp.OpeningBalance,
					MonthlyContribution: monthly,
					AnnualReturnBps:     retBps,
				})
			}
			hg.baseSources = baseSources
			hg.primaryReturnBps = primaryReturnBps
			if len(item.RecurringOccurrences) > 0 {
				occs := make([]GoalOccurrence, len(item.RecurringOccurrences))
				for i, entry := range item.RecurringOccurrences {
					occs[i] = GoalOccurrence{
						Index:  entry.Index,
						Month:  entry.Month,
						Amount: entry.Due,
					}
				}
				hg.occurrences = occs
			}

			nom, nomOK := item.NominalTarget.Value()
			proj, projOK := item.ProjectedFunded.Value()
			sf, sfOK := item.ExpectedShortfall.Value()
			if item.Status != GoalFeasibilityStatusUnassessed && nomOK && projOK && sfOK {
				hg.assessed = true
				hg.nominalTargetCents = nom.Cents()
				hg.baselineProjectedCents = proj.Cents()
				hg.baselineShortfallCents = sf.Cents()
				if len(item.RecurringOccurrences) > 0 {
					var paidSum int64
					for _, entry := range item.RecurringOccurrences {
						paidSum, err = checkedAdd64(paidSum, entry.Paid.Cents())
						if err != nil {
							return err
						}
					}
					hg.baselineFundedCents = paidSum
				} else {
					hg.baselineFundedCents = proj.Cents()
				}
				snap.goalShortfalls[item.GoalID] = KnownBalance(sf)
				totalShortfallCents, err = checkedAdd64(totalShortfallCents, sf.Cents())
				if err != nil {
					return err
				}
			} else {
				allAssessed = false
				snap.goalShortfalls[item.GoalID] = Balance{}
			}
			snap.goals = append(snap.goals, hg)
		}
	} else {
		// Standalone C10 goal hydration without a BaselineFinancialPlan:
		// evaluate nominal one-time goals directly via planning/goal_compounding.go
		// when TargetAmount, TargetDate, and progress are explicitly known.
		for _, env := range activeGoalEnvs {
			g := env.Payload
			hg := strategyHydratedGoal{
				goal:     g,
				revision: env.Revision,
			}
			targetVal, targetOK := g.TargetAmount.Value()
			if g.Cadence == GoalCadenceOneTime && g.TargetAmountBasis == GoalTargetBasisNominal && targetOK && g.TargetDate != "" && len(g.FundingSources) == 0 {
				months, err := GoalHorizonMonths(asOf, g.TargetDate)
				if err != nil {
					return err
				}
				var opening USD
				if g.ManualProgressOverride != nil {
					if v, ok := g.ManualProgressOverride.Amount.Value(); ok {
						opening = v
					}
				}
				baseSources := []GoalCompoundingSource{{
					OpeningBalance:  opening,
					AnnualReturnBps: 0,
				}}
				proj, err := ProjectOneTimeGoal(baseSources, months)
				if err != nil {
					return err
				}
				shortfall := max(int64(0), targetVal.Cents()-proj.ProjectedFunded.Cents())
				hg.assessed = true
				hg.monthsToTarget = months
				hg.nominalTargetCents = targetVal.Cents()
				hg.baselineProjectedCents = proj.ProjectedFunded.Cents()
				hg.baselineFundedCents = proj.ProjectedFunded.Cents()
				hg.baselineShortfallCents = shortfall
				hg.baseSources = baseSources
				snap.goalShortfalls[g.ID] = KnownBalance(USDFromCents(shortfall))
				totalShortfallCents, err = checkedAdd64(totalShortfallCents, shortfall)
				if err != nil {
					return err
				}
			} else {
				allAssessed = false
				hg.missingInputs = []string{"baseline_plan"}
				snap.goalShortfalls[g.ID] = Balance{}
			}
			snap.goals = append(snap.goals, hg)
		}
	}

	slices.SortFunc(snap.goals, func(a, b strategyHydratedGoal) int {
		if c := cmp.Compare(a.goal.Priority.TierRank(), b.goal.Priority.TierRank()); c != 0 {
			return c
		}
		if c := cmp.Compare(a.goal.PriorityRank, b.goal.PriorityRank); c != 0 {
			return c
		}
		return cmp.Compare(a.goal.ID, b.goal.ID)
	})
	if allAssessed {
		snap.totalGoalShortfall = KnownBalance(USDFromCents(totalShortfallCents))
	}
	return nil
}

func (s *strategyResourceSnapshot) baselineSummary() StrategyBaselineSummary {
	mandateStatus := strategyMandateStatusNoActive
	if s.mandatePresent {
		mandateStatus = MandateStatusPass
		if trough, ok := s.troughCash.Value(); ok {
			switch {
			case trough.Cents() < s.mandate.CashReserveFloor.Cents():
				mandateStatus = MandateStatusBreach
			case trough.Cents() < s.mandate.CashReserveTarget.Cents():
				mandateStatus = MandateStatusWarn
			}
		} else {
			mandateStatus = MandateStatusIncomplete
		}
	}
	shortfalls := make(map[string]Balance, len(s.goalShortfalls))
	for k, v := range s.goalShortfalls {
		shortfalls[k] = v
	}
	if len(shortfalls) == 0 {
		shortfalls = nil
	}
	return StrategyBaselineSummary{
		ObservedLiquidCash:     s.observedLiquidCash,
		TroughCash:             s.troughCash,
		DeployableCash:         s.deployableCash,
		ReserveFloor:           s.reserveFloor,
		ReserveTarget:          s.reserveTarget,
		MonthlySavingsCapacity: s.monthlySavingsCapacity,
		MandatePresent:         s.mandatePresent,
		MandateStatus:          mandateStatus,
		TotalGoalShortfall:     s.totalGoalShortfall,
		GoalShortfalls:         shortfalls,
		MissingInputs:          nonNilSortedStrings(s.baselineMissingInputs),
	}
}

// evaluateStrategyActionDAG verifies action graph integrity for one
// CompositeStrategy: missing dependsOn prerequisites, symmetric
// incompatibleWith pairs, and dependency cycles. Pure and kind-invariant.
func evaluateStrategyActionDAG(
	strategy CompositeStrategy,
	actionByID map[string]CandidateFinancialAction,
) ([]ConstraintViolation, error) {
	selected := make(map[string]CandidateFinancialAction, len(strategy.ActionIDs))
	sortedIDs := make([]string, 0, len(strategy.ActionIDs))
	for _, id := range strategy.ActionIDs {
		act, ok := actionByID[id]
		if !ok {
			return nil, contractjson.Invalid(fmt.Errorf("strategy %q references unknown action id %q", strategy.ID, id))
		}
		if _, dup := selected[id]; dup {
			continue
		}
		selected[id] = act
		sortedIDs = append(sortedIDs, id)
	}
	slices.Sort(sortedIDs)

	violations := make([]ConstraintViolation, 0)

	// 1. Missing dependencies.
	for _, id := range sortedIDs {
		act := selected[id]
		deps := slices.Clone(act.DependsOn)
		slices.Sort(deps)
		deps = slices.Compact(deps)
		for _, depID := range deps {
			if _, present := selected[depID]; !present {
				violations = append(violations, ConstraintViolation{
					Code:       StrategyViolationMissingActionDependency,
					Severity:   StrategyViolationSeverityBlocking,
					Constraint: "action_dag",
					ActionIDs:  []string{id, depID},
					Message:    fmt.Sprintf("action %q requires prerequisite action %q which is not included in strategy %q", id, depID, strategy.ID),
				})
			}
		}
	}

	// 2. Symmetric mutually exclusive pairs.
	for i := 0; i < len(sortedIDs); i++ {
		a := selected[sortedIDs[i]]
		for j := i + 1; j < len(sortedIDs); j++ {
			b := selected[sortedIDs[j]]
			if AreActionsIncompatible(a, b) {
				violations = append(violations, ConstraintViolation{
					Code:       StrategyViolationMutuallyExclusiveActions,
					Severity:   StrategyViolationSeverityBlocking,
					Constraint: "action_dag",
					ActionIDs:  []string{a.ID, b.ID},
					Message:    fmt.Sprintf("actions %q and %q are mutually exclusive", a.ID, b.ID),
				})
			}
		}
	}

	// 3. Dependency cycles (3-color DFS across in-strategy dependsOn edges).
	const (
		visitUnvisited = 0
		visitVisiting  = 1
		visitVisited   = 2
	)
	state := make(map[string]int, len(sortedIDs))
	stack := make([]string, 0, len(sortedIDs))
	stackPos := make(map[string]int, len(sortedIDs))
	emittedCycles := make(map[string]struct{})

	var dfs func(id string)
	dfs = func(id string) {
		state[id] = visitVisiting
		stackPos[id] = len(stack)
		stack = append(stack, id)

		deps := slices.Clone(selected[id].DependsOn)
		slices.Sort(deps)
		deps = slices.Compact(deps)
		for _, depID := range deps {
			if _, ok := selected[depID]; !ok {
				continue
			}
			switch state[depID] {
			case visitVisiting:
				start := stackPos[depID]
				cycleNodes := slices.Clone(stack[start:])
				slices.Sort(cycleNodes)
				cycleNodes = slices.Compact(cycleNodes)
				key := strings.Join(cycleNodes, "\x00")
				if _, dup := emittedCycles[key]; !dup {
					emittedCycles[key] = struct{}{}
					violations = append(violations, ConstraintViolation{
						Code:       StrategyViolationActionDependencyCycle,
						Severity:   StrategyViolationSeverityBlocking,
						Constraint: "action_dag",
						ActionIDs:  cycleNodes,
						Message:    fmt.Sprintf("action dependency cycle detected involving %s", strings.Join(cycleNodes, ", ")),
					})
				}
			case visitUnvisited:
				dfs(depID)
			}
		}

		stack = stack[:len(stack)-1]
		delete(stackPos, id)
		state[id] = visitVisited
	}

	for _, id := range sortedIDs {
		if state[id] == visitUnvisited {
			dfs(id)
		}
	}

	return violations, nil
}

// evaluateStrategyResourceConstraints evaluates Action DAG integrity,
// single-dollar generic resource conservation (including cash-tax feedback and
// time-bounded caller resourceLimits), portfolio mandate bounds
// (MaxSingleStockBps & AllocationTargets via exact integer cross-
// multiplication), and C10 goal priority contention without ever inspecting
// action.Kind (INV-0009-01, INV-0009-02).
func evaluateStrategyResourceConstraints(
	snap *strategyResourceSnapshot,
	in strategyResourceEvalInput,
) (strategyResourceEvalOutput, error) {
	if snap == nil {
		return strategyResourceEvalOutput{}, contractjson.Invalid(errors.New("strategy resource snapshot is required"))
	}
	allocSeverity := in.AllocationBandBreachSeverity
	if allocSeverity == "" {
		allocSeverity = StrategyAllocationBreachBlockingOnWorsen
	} else if !allocSeverity.IsValid() {
		return strategyResourceEvalOutput{}, contractjson.At("allocationBandBreachSeverity", errors.New("allocationBandBreachSeverity must be blocking_on_worsen, warning_only, or always_blocking"))
	}

	canonLimits := make([]StrategyResourceLimit, len(in.ResourceLimits))
	for i, lim := range in.ResourceLimits {
		cl, err := lim.Canonical()
		if err != nil {
			return strategyResourceEvalOutput{}, contractjson.At("resourceLimits", err)
		}
		canonLimits[i] = cl
	}

	selectedActions := make([]CandidateFinancialAction, 0, len(in.Strategy.ActionIDs))
	seenActions := make(map[string]struct{}, len(in.Strategy.ActionIDs))
	for _, id := range in.Strategy.ActionIDs {
		act, ok := in.ActionByID[id]
		if !ok {
			return strategyResourceEvalOutput{}, contractjson.Invalid(fmt.Errorf("strategy %q references unknown action id %q", in.Strategy.ID, id))
		}
		if _, dup := seenActions[id]; dup {
			continue
		}
		seenActions[id] = struct{}{}
		selectedActions = append(selectedActions, act)
	}
	slices.SortFunc(selectedActions, func(a, b CandidateFinancialAction) int {
		return cmp.Compare(a.ID, b.ID)
	})

	out := strategyResourceEvalOutput{
		Violations:          []ConstraintViolation{},
		Warnings:            []ConstraintViolation{},
		MissingInputs:       []string{},
		ResourceAllocations: []ResourceAllocationEntry{},
		GoalImpacts:         []GoalImpactSummary{},
	}

	// 1. Action DAG integrity.
	dagViolations, err := evaluateStrategyActionDAG(in.Strategy, in.ActionByID)
	if err != nil {
		return strategyResourceEvalOutput{}, err
	}
	out.Violations = append(out.Violations, dagViolations...)

	// 2. Single-dollar generic resource ledger (+ cash mandate compliance).
	mandate := MandateComplianceDelta{
		MandatePresent:               snap.mandatePresent,
		MandateRevision:              snap.mandateRevision,
		CashReserveFloor:             snap.reserveFloor,
		CashReserveTarget:            snap.reserveTarget,
		ProjectedTroughCash:          snap.troughCash,
		AllocationBandBreachSeverity: allocSeverity,
		Diagnostics:                  []string{},
	}
	if snap.mandatePresent {
		mandate.MaxSingleStockBps = snap.mandate.MaxSingleStockBps
	} else {
		mandate.Status = strategyMandateStatusNoActive
		mandate.Diagnostics = append(mandate.Diagnostics, strategyDiagNoActiveMandate)
	}

	if err := evaluateStrategyResourceLedger(snap, selectedActions, canonLimits, in.ExtraResourceDebits, &mandate, &out); err != nil {
		return strategyResourceEvalOutput{}, err
	}

	// 3. Portfolio mandate bounds (MaxSingleStockBps + AllocationTargets).
	anyBlockingAllocBreach, portfolioIncomplete, err := evaluateStrategyPortfolioMandate(snap, selectedActions, allocSeverity, &mandate, &out)
	if err != nil {
		return strategyResourceEvalOutput{}, err
	}

	// Finalize MandateCompliance.Status cleanly across cash + portfolio checks.
	if snap.mandatePresent {
		_, troughKnown := snap.troughCash.Value()
		switch {
		case mandate.BreachesCashFloor || mandate.BreachesSingleStock || anyBlockingAllocBreach:
			mandate.Status = MandateStatusBreach
		case mandate.BelowCashTarget || mandate.BreachesAllocationBand:
			mandate.Status = MandateStatusWarn
		case portfolioIncomplete || (!troughKnown && hasHouseholdCashActivity(selectedActions, in.ExtraResourceDebits)):
			mandate.Status = MandateStatusIncomplete
		default:
			mandate.Status = MandateStatusPass
		}
	}
	mandate.Diagnostics = nonNilSortedStrings(mandate.Diagnostics)
	if len(mandate.Diagnostics) == 0 {
		mandate.Diagnostics = nil
	}
	mandate.BreachedSymbols = nonNilSortedStrings(mandate.BreachedSymbols)
	if len(mandate.BreachedSymbols) == 0 {
		mandate.BreachedSymbols = nil
	}
	mandate.BreachedAssetClasses = nonNilSortedStrings(mandate.BreachedAssetClasses)
	if len(mandate.BreachedAssetClasses) == 0 {
		mandate.BreachedAssetClasses = nil
	}
	out.MandateCompliance = mandate

	// 4. C10 goal contention and priority inversion.
	if err := evaluateStrategyGoalContention(snap, selectedActions, &out); err != nil {
		return strategyResourceEvalOutput{}, err
	}

	// Deterministic sorting & deduplication.
	sortConstraintViolations(out.Violations)
	sortConstraintViolations(out.Warnings)
	out.MissingInputs = nonNilSortedStrings(out.MissingInputs)
	slices.SortFunc(out.ResourceAllocations, compareResourceAllocationEntries)

	return out, nil
}

type strategyDatedResourceEvent struct {
	resourceRef   string
	timing        StrategyEffectTiming
	direction     StrategyEffectDirection
	amountCents   int64
	effectiveDate string
	actionID      string
	source        string
}

func hasHouseholdCashActivity(actions []CandidateFinancialAction, extras []strategyExtraResourceDebit) bool {
	for _, a := range actions {
		for _, eff := range a.ResourceEffects {
			if eff.ResourceRef == StrategyResourceHouseholdCash && eff.Timing == StrategyTimingUpfront {
				return true
			}
		}
	}
	for _, ex := range extras {
		timing := ex.Timing
		if timing == "" {
			timing = StrategyTimingUpfront
		}
		if ex.ResourceRef == StrategyResourceHouseholdCash && timing == StrategyTimingUpfront && ex.Amount.Cents() > 0 {
			return true
		}
	}
	return false
}

func evaluateStrategyResourceLedger(
	snap *strategyResourceSnapshot,
	actions []CandidateFinancialAction,
	callerLimits []StrategyResourceLimit,
	extraDebits []strategyExtraResourceDebit,
	mandate *MandateComplianceDelta,
	out *strategyResourceEvalOutput,
) error {
	events := make([]strategyDatedResourceEvent, 0, len(actions)*2+len(extraDebits))
	var (
		cashTaxOutflowCents int64
		hasCashTaxOutflow   bool
		monthlyDeltaKnown   bool
		monthlyDeltaCents   int64
		oneTimeDeltaKnown   bool
		oneTimeDeltaCents   int64
	)

	for _, act := range actions {
		if md, ok := act.CashFlowImpact.MonthlyDelta.Value(); ok {
			monthlyDeltaKnown = true
			var err error
			monthlyDeltaCents, err = checkedAdd64(monthlyDeltaCents, md.Cents())
			if err != nil {
				return err
			}
		}
		if od, ok := act.CashFlowImpact.OneTimeDelta.Value(); ok {
			oneTimeDeltaKnown = true
			var err error
			oneTimeDeltaCents, err = checkedAdd64(oneTimeDeltaCents, od.Cents())
			if err != nil {
				return err
			}
		}
		for _, eff := range act.ResourceEffects {
			effDate := eff.EffectiveDate
			if effDate == "" {
				effDate = act.Horizon.StartDate
			}
			if effDate == "" {
				effDate = snap.asOf
			}
			events = append(events, strategyDatedResourceEvent{
				resourceRef:   eff.ResourceRef,
				timing:        eff.Timing,
				direction:     eff.Direction,
				amountCents:   eff.Amount.Cents(),
				effectiveDate: effDate,
				actionID:      act.ID,
			})
		}
	}

	for _, ex := range extraDebits {
		if ex.Amount.Cents() <= 0 {
			continue
		}
		timing := ex.Timing
		if timing == "" {
			timing = StrategyTimingUpfront
		}
		effDate := ex.EffectiveDate
		if effDate == "" {
			effDate = snap.asOf
		}
		actID := ex.ActionID
		if actID == "" {
			actID = "tax-stacking"
		}
		src := ex.Source
		if src == "" {
			src = strategySourceCashTaxFeedback
		}
		events = append(events, strategyDatedResourceEvent{
			resourceRef:   ex.ResourceRef,
			timing:        timing,
			direction:     StrategyDirectionDebit,
			amountCents:   ex.Amount.Cents(),
			effectiveDate: effDate,
			actionID:      actID,
			source:        src,
		})
		if ex.ResourceRef == StrategyResourceHouseholdCash && timing == StrategyTimingUpfront && src == strategySourceCashTaxFeedback {
			hasCashTaxOutflow = true
			var err error
			cashTaxOutflowCents, err = checkedAdd64(cashTaxOutflowCents, ex.Amount.Cents())
			if err != nil {
				return err
			}
		}
	}

	// Track which (resourceRef, timing) pairs are covered by built-in or caller limits.
	type resKey struct {
		ref    string
		timing StrategyEffectTiming
	}
	covered := make(map[resKey]bool)

	// (a) Built-in "household-cash" (upfront).
	cashEvents := filterResourceEvents(events, StrategyResourceHouseholdCash, StrategyTimingUpfront, "", "")
	if len(cashEvents) > 0 {
		covered[resKey{StrategyResourceHouseholdCash, StrategyTimingUpfront}] = true
		entry, debitActionIDs, err := aggregateResourceEvents(StrategyResourceHouseholdCash, StrategyTimingUpfront, "", "", cashEvents)
		if err != nil {
			return err
		}
		out.CashFlowSummary.UpfrontCashDebit = entry.TotalDebits
		out.CashFlowSummary.UpfrontCashCredit = entry.TotalCredits
		out.CashFlowSummary.NetUpfrontCashOutflow = entry.NetAllocated

		troughVal, troughOK := snap.troughCash.Value()
		deployVal, deployOK := snap.deployableCash.Value()
		if !troughOK || !deployOK {
			out.MissingInputs = append(out.MissingInputs, strategyMissingHouseholdCash)
			entry.Available = Balance{}
			entry.Remaining = Balance{}
			entry.Overallocated = false
		} else {
			postTroughCents, err := checkedSub64(troughVal.Cents(), entry.NetAllocated.Cents())
			if err != nil {
				return err
			}
			mandate.ProjectedTroughCash = KnownBalance(USDFromCents(postTroughCents))

			remainingCents, err := checkedSub64(deployVal.Cents(), entry.NetAllocated.Cents())
			if err != nil {
				return err
			}
			entry.Available = KnownBalance(deployVal)
			entry.Remaining = KnownBalance(USDFromCents(remainingCents))
			entry.Overallocated = entry.NetAllocated.Cents() > deployVal.Cents()

			if entry.Overallocated {
				deficitCents, err := checkedSub64(entry.NetAllocated.Cents(), deployVal.Cents())
				if err != nil {
					return err
				}
				deficitUSD := USDFromCents(deficitCents)
				limitUSD := deployVal
				reqUSD := entry.NetAllocated
				out.Violations = append(out.Violations, ConstraintViolation{
					Code:            StrategyViolationResourceOverallocated,
					Severity:        StrategyViolationSeverityBlocking,
					Constraint:      "resource_ledger",
					ResourceRef:     StrategyResourceHouseholdCash,
					ActionIDs:       debitActionIDs,
					ExcessAmount:    &deficitUSD,
					LimitAmount:     &limitUSD,
					RequestedAmount: &reqUSD,
					Message: fmt.Sprintf(
						"net upfront %s allocation (%s) exceeds deployable cash (%s) by %s",
						StrategyResourceHouseholdCash, reqUSD.String(), limitUSD.String(), deficitUSD.String(),
					),
				})
			}

			if snap.mandatePresent {
				floorCents := snap.mandate.CashReserveFloor.Cents()
				targetCents := snap.mandate.CashReserveTarget.Cents()
				switch {
				case postTroughCents < floorCents:
					mandate.BreachesCashFloor = true
					mandate.BelowCashTarget = true
					breachCents, err := checkedSub64(floorCents, postTroughCents)
					if err != nil {
						return err
					}
					breachUSD := USDFromCents(breachCents)
					floorUSD := snap.mandate.CashReserveFloor
					reqUSD := entry.NetAllocated
					// Only block when strategy net debits cash (or makes a floor breach).
					if entry.NetAllocated.Cents() > 0 {
						out.Violations = append(out.Violations, ConstraintViolation{
							Code:            StrategyViolationMandateCashReserveBreach,
							Severity:        StrategyViolationSeverityBlocking,
							Constraint:      "mandate_cash_reserve",
							ResourceRef:     StrategyResourceHouseholdCash,
							ActionIDs:       debitActionIDs,
							ExcessAmount:    &breachUSD,
							LimitAmount:     &floorUSD,
							RequestedAmount: &reqUSD,
							Message: fmt.Sprintf(
								"projected trough cash (%s) breaches HouseholdMandate cashReserveFloor (%s) by %s",
								USDFromCents(postTroughCents).String(), floorUSD.String(), breachUSD.String(),
							),
						})
					}
				case postTroughCents < targetCents:
					mandate.BelowCashTarget = true
					gapCents, err := checkedSub64(targetCents, postTroughCents)
					if err != nil {
						return err
					}
					gapUSD := USDFromCents(gapCents)
					targetUSD := snap.mandate.CashReserveTarget
					reqUSD := entry.NetAllocated
					out.Warnings = append(out.Warnings, ConstraintViolation{
						Code:            StrategyViolationMandateCashReserveBelowTgt,
						Severity:        StrategyViolationSeverityWarning,
						Constraint:      "mandate_cash_reserve",
						ResourceRef:     StrategyResourceHouseholdCash,
						ActionIDs:       debitActionIDs,
						ExcessAmount:    &gapUSD,
						LimitAmount:     &targetUSD,
						RequestedAmount: &reqUSD,
						Message: fmt.Sprintf(
							"projected trough cash (%s) meets reserve floor (%s) but is %s below cashReserveTarget (%s)",
							USDFromCents(postTroughCents).String(), snap.mandate.CashReserveFloor.String(), gapUSD.String(), targetUSD.String(),
						),
					})
				}
			}
		}
		out.ResourceAllocations = append(out.ResourceAllocations, entry)
	} else if snap.mandatePresent {
		// Even with zero upfront cash effects, accurately reflect baseline cash target status.
		if troughVal, ok := snap.troughCash.Value(); ok {
			if troughVal.Cents() < snap.mandate.CashReserveFloor.Cents() {
				mandate.BreachesCashFloor = true
				mandate.BelowCashTarget = true
			} else if troughVal.Cents() < snap.mandate.CashReserveTarget.Cents() {
				mandate.BelowCashTarget = true
			}
		}
	}

	// (b) Built-in "monthly-savings-capacity" (monthly).
	monthlyEvents := filterResourceEvents(events, StrategyResourceMonthlySavingsCapacity, StrategyTimingMonthly, "", "")
	if len(monthlyEvents) > 0 {
		covered[resKey{StrategyResourceMonthlySavingsCapacity, StrategyTimingMonthly}] = true
		entry, debitActionIDs, err := aggregateResourceEvents(StrategyResourceMonthlySavingsCapacity, StrategyTimingMonthly, "", "", monthlyEvents)
		if err != nil {
			return err
		}
		out.CashFlowSummary.MonthlyOutflow = entry.NetAllocated
		if capVal, ok := snap.monthlySavingsCapacity.Value(); ok {
			remainingCents, err := checkedSub64(capVal.Cents(), entry.NetAllocated.Cents())
			if err != nil {
				return err
			}
			entry.Available = KnownBalance(capVal)
			entry.Remaining = KnownBalance(USDFromCents(remainingCents))
			entry.Overallocated = entry.NetAllocated.Cents() > 0 && entry.NetAllocated.Cents() > capVal.Cents()
			if entry.Overallocated {
				excessCents, err := checkedSub64(entry.NetAllocated.Cents(), capVal.Cents())
				if err != nil {
					return err
				}
				excessUSD := USDFromCents(excessCents)
				limitUSD := capVal
				reqUSD := entry.NetAllocated
				out.Violations = append(out.Violations, ConstraintViolation{
					Code:            StrategyViolationMonthlySavingsCapacity,
					Severity:        StrategyViolationSeverityBlocking,
					Constraint:      "monthly_savings_capacity",
					ResourceRef:     StrategyResourceMonthlySavingsCapacity,
					ActionIDs:       debitActionIDs,
					ExcessAmount:    &excessUSD,
					LimitAmount:     &limitUSD,
					RequestedAmount: &reqUSD,
					Message: fmt.Sprintf(
						"net monthly allocation (%s) exceeds available monthly savings capacity (%s) by %s",
						reqUSD.String(), limitUSD.String(), excessUSD.String(),
					),
				})
			}
		} else {
			out.MissingInputs = append(out.MissingInputs, strategyMissingMonthlySavingsCap)
			entry.Available = Balance{}
			entry.Remaining = Balance{}
			entry.Overallocated = false
		}
		out.ResourceAllocations = append(out.ResourceAllocations, entry)
	}

	// (c) Built-in "loan-principal:<loanId>" (upfront).
	loanRefsSet := make(map[string]struct{})
	for _, ev := range events {
		if strings.HasPrefix(ev.resourceRef, StrategyResourceLoanPrincipalPrefix) && ev.timing == StrategyTimingUpfront {
			loanRefsSet[ev.resourceRef] = struct{}{}
		}
	}
	loanRefs := make([]string, 0, len(loanRefsSet))
	for ref := range loanRefsSet {
		loanRefs = append(loanRefs, ref)
	}
	slices.Sort(loanRefs)
	for _, ref := range loanRefs {
		covered[resKey{ref, StrategyTimingUpfront}] = true
		loanID := strings.TrimPrefix(ref, StrategyResourceLoanPrincipalPrefix)
		loanEvents := filterResourceEvents(events, ref, StrategyTimingUpfront, "", "")
		entry, debitActionIDs, err := aggregateResourceEvents(ref, StrategyTimingUpfront, "", "", loanEvents)
		if err != nil {
			return err
		}
		principal, ok := snap.activeLoanPrincipals[loanID]
		if !ok {
			out.MissingInputs = append(out.MissingInputs, strategyMissingLoanPrincipalPrefix+loanID)
			entry.Available = Balance{}
			entry.Remaining = Balance{}
			entry.Overallocated = false
		} else {
			remainingCents, err := checkedSub64(principal.Cents(), entry.NetAllocated.Cents())
			if err != nil {
				return err
			}
			entry.Available = KnownBalance(principal)
			entry.Remaining = KnownBalance(USDFromCents(remainingCents))
			entry.Overallocated = entry.NetAllocated.Cents() > principal.Cents()
			if entry.Overallocated {
				excessCents, err := checkedSub64(entry.NetAllocated.Cents(), principal.Cents())
				if err != nil {
					return err
				}
				excessUSD := USDFromCents(excessCents)
				limitUSD := principal
				reqUSD := entry.NetAllocated
				out.Violations = append(out.Violations,
					ConstraintViolation{
						Code:            StrategyViolationResourceOverallocated,
						Severity:        StrategyViolationSeverityBlocking,
						Constraint:      "resource_ledger",
						ResourceRef:     ref,
						ActionIDs:       debitActionIDs,
						ExcessAmount:    &excessUSD,
						LimitAmount:     &limitUSD,
						RequestedAmount: &reqUSD,
						Message: fmt.Sprintf(
							"net allocation (%s) on %s exceeds remaining loan principal (%s) by %s",
							reqUSD.String(), ref, limitUSD.String(), excessUSD.String(),
						),
					},
					ConstraintViolation{
						Code:            StrategyViolationDebtOverpayment,
						Severity:        StrategyViolationSeverityBlocking,
						Constraint:      "loan_principal",
						ResourceRef:     ref,
						ActionIDs:       debitActionIDs,
						ExcessAmount:    &excessUSD,
						LimitAmount:     &limitUSD,
						RequestedAmount: &reqUSD,
						Message: fmt.Sprintf(
							"loan %q principal paydown (%s) exceeds remaining principal balance (%s) by %s",
							loanID, reqUSD.String(), limitUSD.String(), excessUSD.String(),
						),
					},
				)
			}
		}
		out.ResourceAllocations = append(out.ResourceAllocations, entry)
	}

	// (d) Caller-supplied plain-data resourceLimits (enforced independently with
	// inclusive [startDate, endDate] date windows).
	sortedLimits := slices.Clone(callerLimits)
	slices.SortFunc(sortedLimits, compareStrategyResourceLimits)
	for _, lim := range sortedLimits {
		covered[resKey{lim.ResourceRef, lim.Timing}] = true
		matched := filterResourceEvents(events, lim.ResourceRef, lim.Timing, lim.StartDate, lim.EndDate)
		entry, debitActionIDs, err := aggregateResourceEvents(lim.ResourceRef, lim.Timing, lim.StartDate, lim.EndDate, matched)
		if err != nil {
			return err
		}
		remainingCents, err := checkedSub64(lim.MaxDebit.Cents(), entry.NetAllocated.Cents())
		if err != nil {
			return err
		}
		entry.Available = KnownBalance(lim.MaxDebit)
		entry.Remaining = KnownBalance(USDFromCents(remainingCents))
		entry.Overallocated = entry.NetAllocated.Cents() > lim.MaxDebit.Cents()
		if entry.Overallocated {
			excessCents, err := checkedSub64(entry.NetAllocated.Cents(), lim.MaxDebit.Cents())
			if err != nil {
				return err
			}
			excessUSD := USDFromCents(excessCents)
			limitUSD := lim.MaxDebit
			reqUSD := entry.NetAllocated
			windowDesc := ""
			if lim.StartDate != "" || lim.EndDate != "" {
				windowDesc = fmt.Sprintf(" in window [%s..%s]", lim.StartDate, lim.EndDate)
			}
			out.Violations = append(out.Violations, ConstraintViolation{
				Code:            StrategyViolationResourceOverallocated,
				Severity:        StrategyViolationSeverityBlocking,
				Constraint:      "resource_limit",
				ResourceRef:     lim.ResourceRef,
				ActionIDs:       debitActionIDs,
				ExcessAmount:    &excessUSD,
				LimitAmount:     &limitUSD,
				RequestedAmount: &reqUSD,
				Message: fmt.Sprintf(
					"net %s allocation (%s) on %s%s exceeds caller resourceLimit (%s) by %s",
					lim.Timing, reqUSD.String(), lim.ResourceRef, windowDesc, limitUSD.String(), excessUSD.String(),
				),
			})
		}
		out.ResourceAllocations = append(out.ResourceAllocations, entry)
	}

	// (e) Any remaining custom resourceRefs with no built-in or caller cap are
	// still surfaced transparently in ResourceAllocations with unknown Available.
	extraKeysSet := make(map[resKey]struct{})
	for _, ev := range events {
		k := resKey{ev.resourceRef, ev.timing}
		if !covered[k] {
			extraKeysSet[k] = struct{}{}
		}
	}
	extraKeys := make([]resKey, 0, len(extraKeysSet))
	for k := range extraKeysSet {
		extraKeys = append(extraKeys, k)
	}
	slices.SortFunc(extraKeys, func(a, b resKey) int {
		if c := cmp.Compare(a.ref, b.ref); c != 0 {
			return c
		}
		return cmp.Compare(string(a.timing), string(b.timing))
	})
	for _, k := range extraKeys {
		matched := filterResourceEvents(events, k.ref, k.timing, "", "")
		entry, _, err := aggregateResourceEvents(k.ref, k.timing, "", "", matched)
		if err != nil {
			return err
		}
		entry.Available = Balance{}
		entry.Remaining = Balance{}
		entry.Overallocated = false
		out.ResourceAllocations = append(out.ResourceAllocations, entry)
	}

	if hasCashTaxOutflow {
		out.CashFlowSummary.CashTaxOutflow = KnownBalance(USDFromCents(cashTaxOutflowCents))
	} else {
		out.CashFlowSummary.CashTaxOutflow = KnownBalance(USDFromCents(0))
	}
	if monthlyDeltaKnown {
		out.CashFlowSummary.MonthlyDelta = KnownBalance(USDFromCents(monthlyDeltaCents))
	}
	if oneTimeDeltaKnown {
		out.CashFlowSummary.OneTimeDelta = KnownBalance(USDFromCents(oneTimeDeltaCents))
	}
	return nil
}

func filterResourceEvents(
	events []strategyDatedResourceEvent,
	resourceRef string,
	timing StrategyEffectTiming,
	startDate string,
	endDate string,
) []strategyDatedResourceEvent {
	out := make([]strategyDatedResourceEvent, 0)
	for _, ev := range events {
		if ev.resourceRef != resourceRef || ev.timing != timing {
			continue
		}
		if startDate != "" && ev.effectiveDate < startDate {
			continue
		}
		if endDate != "" && ev.effectiveDate > endDate {
			continue
		}
		out = append(out, ev)
	}
	return out
}

func aggregateResourceEvents(
	resourceRef string,
	timing StrategyEffectTiming,
	windowStart string,
	windowEnd string,
	events []strategyDatedResourceEvent,
) (ResourceAllocationEntry, []string, error) {
	var (
		totalDebits  int64
		totalCredits int64
	)
	shares := make([]ResourceAllocationActionShare, 0, len(events))
	debitIDSet := make(map[string]struct{})
	for _, ev := range events {
		var err error
		if ev.direction == StrategyDirectionDebit {
			totalDebits, err = checkedAdd64(totalDebits, ev.amountCents)
			if err != nil {
				return ResourceAllocationEntry{}, nil, err
			}
			if ev.actionID != "" {
				debitIDSet[ev.actionID] = struct{}{}
			}
		} else {
			totalCredits, err = checkedAdd64(totalCredits, ev.amountCents)
			if err != nil {
				return ResourceAllocationEntry{}, nil, err
			}
		}
		shares = append(shares, ResourceAllocationActionShare{
			ActionID:  ev.actionID,
			Direction: ev.direction,
			Amount:    USDFromCents(ev.amountCents),
			Source:    ev.source,
		})
	}
	slices.SortFunc(shares, func(a, b ResourceAllocationActionShare) int {
		if c := cmp.Compare(a.ActionID, b.ActionID); c != 0 {
			return c
		}
		if c := cmp.Compare(string(a.Direction), string(b.Direction)); c != 0 {
			return c
		}
		if c := cmp.Compare(a.Source, b.Source); c != 0 {
			return c
		}
		return cmp.Compare(a.Amount.Cents(), b.Amount.Cents())
	})
	netAllocated, err := checkedSub64(totalDebits, totalCredits)
	if err != nil {
		return ResourceAllocationEntry{}, nil, err
	}
	debitActionIDs := make([]string, 0, len(debitIDSet))
	for id := range debitIDSet {
		debitActionIDs = append(debitActionIDs, id)
	}
	slices.Sort(debitActionIDs)

	return ResourceAllocationEntry{
		ResourceRef:  resourceRef,
		Timing:       timing,
		WindowStart:  windowStart,
		WindowEnd:    windowEnd,
		TotalDebits:  USDFromCents(totalDebits),
		TotalCredits: USDFromCents(totalCredits),
		NetAllocated: USDFromCents(netAllocated),
		Allocations:  shares,
	}, debitActionIDs, nil
}

// evaluateStrategyPortfolioMandate enforces HouseholdMandate.MaxSingleStockBps
// and HouseholdMandate.AllocationTargets using exact math/big integer
// cross-multiplication (zero float64).
func evaluateStrategyPortfolioMandate(
	snap *strategyResourceSnapshot,
	actions []CandidateFinancialAction,
	allocSeverity StrategyAllocationBandBreachSeverity,
	mandate *MandateComplianceDelta,
	out *strategyResourceEvalOutput,
) (anyBlockingAllocBreach bool, incomplete bool, err error) {
	if !snap.mandatePresent {
		return false, false, nil
	}

	var (
		hasPortfolioEffects bool
		symbolDeltas        = make(map[string]int64)
		symbolActions       = make(map[string]map[string]struct{})
		classDeltas         = make(map[string]int64)
		classActions        = make(map[string]map[string]struct{})
		totalDeltaCents     int64
		allPortfolioActs    = make(map[string]struct{})
	)

	for _, act := range actions {
		for _, pe := range act.PortfolioEffects {
			hasPortfolioEffects = true
			allPortfolioActs[act.ID] = struct{}{}
			delta := pe.AmountDelta.Cents()
			totalDeltaCents, err = checkedAdd64(totalDeltaCents, delta)
			if err != nil {
				return false, false, err
			}
			classDeltas[pe.AssetClass], err = checkedAdd64(classDeltas[pe.AssetClass], delta)
			if err != nil {
				return false, false, err
			}
			if classActions[pe.AssetClass] == nil {
				classActions[pe.AssetClass] = make(map[string]struct{})
			}
			classActions[pe.AssetClass][act.ID] = struct{}{}

			if pe.Symbol != "" {
				sym := normalizeConcentrationSymbol(pe.Symbol)
				symbolDeltas[sym], err = checkedAdd64(symbolDeltas[sym], delta)
				if err != nil {
					return false, false, err
				}
				if symbolActions[sym] == nil {
					symbolActions[sym] = make(map[string]struct{})
				}
				symbolActions[sym][act.ID] = struct{}{}
			}
		}
	}

	allPortfolioActionIDs := sortedStringSetKeys(allPortfolioActs)

	// (a) Single-stock concentration check via exact integer cross-multiplication:
	//     (postSymCents * 10000) > (maxSingleStockBps * postTotalCents).
	if snap.mandate.MaxSingleStockBps > 0 && hasPortfolioEffects {
		if !snap.portfolioDenominatorKnown {
			incomplete = true
			mandate.Diagnostics = append(mandate.Diagnostics, snap.portfolioDiagnostics...)
			out.MissingInputs = append(out.MissingInputs, "portfolio_valuation")
		} else {
			postTotalCents, err := checkedAdd64(snap.portfolioTotalCents, totalDeltaCents)
			if err != nil {
				return false, false, err
			}
			if postTotalCents <= 0 {
				mandate.Diagnostics = append(mandate.Diagnostics, "portfolio_total_non_positive")
			} else {
				symSet := make(map[string]struct{}, len(snap.portfolioSymbolCents)+len(symbolDeltas))
				for sym := range snap.portfolioSymbolCents {
					symSet[sym] = struct{}{}
				}
				for sym := range symbolDeltas {
					symSet[sym] = struct{}{}
				}
				symbols := sortedStringSetKeys(symSet)
				for _, sym := range symbols {
					preSymCents := snap.portfolioSymbolCents[sym]
					postSymCents, err := checkedAdd64(preSymCents, symbolDeltas[sym])
					if err != nil {
						return false, false, err
					}
					if postSymCents <= 0 {
						continue
					}
					preBreach := exceedsMaxSingleStockBps(preSymCents, snap.portfolioTotalCents, snap.mandate.MaxSingleStockBps)
					postBreach := exceedsMaxSingleStockBps(postSymCents, postTotalCents, snap.mandate.MaxSingleStockBps)
					if !postBreach {
						continue
					}
					worsened := singleStockConcentrationWorsened(preSymCents, snap.portfolioTotalCents, postSymCents, postTotalCents)
					mandate.BreachesSingleStock = true
					mandate.BreachedSymbols = append(mandate.BreachedSymbols, sym)
					maxAllowedCents := floorMulDivBps(postTotalCents, snap.mandate.MaxSingleStockBps)
					excessCents, err := checkedSub64(postSymCents, maxAllowedCents)
					if err != nil {
						return false, false, err
					}
					if excessCents < 1 {
						excessCents = 1
					}
					excessUSD := USDFromCents(excessCents)
					limitUSD := USDFromCents(maxAllowedCents)
					reqUSD := USDFromCents(postSymCents)
					actIDs := sortedStringSetKeys(symbolActions[sym])
					if len(actIDs) == 0 {
						actIDs = allPortfolioActionIDs
					}
					finding := ConstraintViolation{
						Code:            StrategyViolationMandateSingleStockBreach,
						Severity:        StrategyViolationSeverityBlocking,
						Constraint:      "mandate_single_stock",
						ResourceRef:     "symbol:" + sym,
						ActionIDs:       actIDs,
						ExcessAmount:    &excessUSD,
						LimitAmount:     &limitUSD,
						RequestedAmount: &reqUSD,
						Message: fmt.Sprintf(
							"post-strategy %s position (%s of %s portfolio) breaches HouseholdMandate maxSingleStockBps (%d bps; max allowed %s) by %s",
							sym, reqUSD.String(), USDFromCents(postTotalCents).String(), snap.mandate.MaxSingleStockBps, limitUSD.String(), excessUSD.String(),
						),
					}
					if !preBreach || worsened {
						out.Violations = append(out.Violations, finding)
					} else {
						finding.Severity = StrategyViolationSeverityWarning
						out.Warnings = append(out.Warnings, finding)
					}
				}
			}
		}
	}

	// (b) AllocationTargets band checks via exact integer cross-multiplication
	// under allocationBandBreachSeverity (blocking_on_worsen, warning_only, always_blocking).
	if len(snap.mandate.AllocationTargets) > 0 && (hasPortfolioEffects || allocSeverity == StrategyAllocationBreachAlwaysBlocking) {
		if !snap.portfolioAllocKnown {
			if hasPortfolioEffects {
				incomplete = true
				mandate.Diagnostics = append(mandate.Diagnostics, snap.portfolioDiagnostics...)
				out.MissingInputs = append(out.MissingInputs, "portfolio_allocation")
			}
		} else {
			postAllocTotalCents, err := checkedAdd64(snap.portfolioAllocTotalCents, totalDeltaCents)
			if err != nil {
				return false, false, err
			}
			if postAllocTotalCents > 0 {
				targetByClass := make(map[string]MandateAllocationTarget, len(snap.mandate.AllocationTargets))
				classSet := make(map[string]struct{}, len(snap.mandate.AllocationTargets)+len(snap.portfolioClassCents)+len(classDeltas))
				for _, t := range snap.mandate.AllocationTargets {
					targetByClass[t.AssetClass] = t
					classSet[t.AssetClass] = struct{}{}
				}
				for cls, v := range snap.portfolioClassCents {
					if v > 0 {
						classSet[cls] = struct{}{}
					}
				}
				for cls := range classDeltas {
					classSet[cls] = struct{}{}
				}
				classes := sortedStringSetKeys(classSet)

				for _, cls := range classes {
					t := targetByClass[cls]
					preObs := snap.portfolioClassCents[cls]
					postObs, err := checkedAdd64(preObs, classDeltas[cls])
					if err != nil {
						return false, false, err
					}
					if postObs < 0 {
						mandate.Diagnostics = append(mandate.Diagnostics, "negative_post_strategy_asset_class:"+cls)
						postObs = 0
					}
					preBreach := snap.portfolioAllocTotalCents > 0 && breachesAllocationBandExact(preObs, snap.portfolioAllocTotalCents, t.TargetBps, t.BandBps)
					postBreach := breachesAllocationBandExact(postObs, postAllocTotalCents, t.TargetBps, t.BandBps)
					if !postBreach {
						continue
					}
					worsened := allocationDriftWorsenedExact(preObs, snap.portfolioAllocTotalCents, postObs, postAllocTotalCents, t.TargetBps)

					var severity StrategyViolationSeverity
					switch allocSeverity {
					case StrategyAllocationBreachWarningOnly:
						severity = StrategyViolationSeverityWarning
					case StrategyAllocationBreachAlwaysBlocking:
						severity = StrategyViolationSeverityBlocking
					default: // StrategyAllocationBreachBlockingOnWorsen
						if !preBreach || worsened {
							severity = StrategyViolationSeverityBlocking
						} else {
							severity = StrategyViolationSeverityWarning
						}
					}

					// If there were no portfolio effects and severity is warning, skip
					// noise unless we're in always_blocking or actually modified portfolio.
					if !hasPortfolioEffects && severity == StrategyViolationSeverityWarning {
						continue
					}

					mandate.BreachesAllocationBand = true
					mandate.BreachedAssetClasses = append(mandate.BreachedAssetClasses, cls)
					excessCents, limitCents := allocationBandExcessCents(postObs, postAllocTotalCents, t.TargetBps, t.BandBps)
					excessUSD := USDFromCents(excessCents)
					limitUSD := USDFromCents(limitCents)
					reqUSD := USDFromCents(postObs)
					actIDs := sortedStringSetKeys(classActions[cls])
					if len(actIDs) == 0 {
						actIDs = allPortfolioActionIDs
					}

					finding := ConstraintViolation{
						Code:            StrategyViolationMandateAllocationBandBreach,
						Severity:        severity,
						Constraint:      "mandate_allocation_band",
						ResourceRef:     "asset_class:" + cls,
						ActionIDs:       actIDs,
						ExcessAmount:    &excessUSD,
						LimitAmount:     &limitUSD,
						RequestedAmount: &reqUSD,
						Message: fmt.Sprintf(
							"post-strategy %s allocation (%s of %s portfolio) breaches HouseholdMandate target %d bps (±%d bps) by %s (policy=%s)",
							cls, reqUSD.String(), USDFromCents(postAllocTotalCents).String(), t.TargetBps, t.BandBps, excessUSD.String(), allocSeverity,
						),
					}
					if severity == StrategyViolationSeverityBlocking {
						anyBlockingAllocBreach = true
						out.Violations = append(out.Violations, finding)
					} else {
						out.Warnings = append(out.Warnings, finding)
					}
				}
			}
		}
	}

	return anyBlockingAllocBreach, incomplete, nil
}

// exceedsMaxSingleStockBps tests exact integer cross-multiplication:
// symCents * 10000 > maxSingleStockBps * totalPortfolioCents.
func exceedsMaxSingleStockBps(symCents, totalPortfolioCents int64, maxSingleStockBps int) bool {
	if symCents <= 0 || totalPortfolioCents <= 0 || maxSingleStockBps <= 0 {
		return false
	}
	lhs := new(big.Int).Mul(big.NewInt(symCents), big.NewInt(goalBasisPointsDenominator))
	rhs := new(big.Int).Mul(big.NewInt(int64(maxSingleStockBps)), big.NewInt(totalPortfolioCents))
	return lhs.Cmp(rhs) > 0
}

// singleStockConcentrationWorsened tests exact integer cross-multiplication:
// postSym / postTotal > preSym / preTotal  <=>  postSym * preTotal > preSym * postTotal.
func singleStockConcentrationWorsened(preSym, preTotal, postSym, postTotal int64) bool {
	if postSym <= 0 || postTotal <= 0 {
		return false
	}
	if preTotal <= 0 {
		return postSym > 0
	}
	lhs := new(big.Int).Mul(big.NewInt(postSym), big.NewInt(preTotal))
	rhs := new(big.Int).Mul(big.NewInt(preSym), big.NewInt(postTotal))
	return lhs.Cmp(rhs) > 0
}

// floorMulDivBps returns floor(totalCents * bps / 10000) in exact big.Int math.
func floorMulDivBps(totalCents int64, bps int) int64 {
	if totalCents <= 0 || bps <= 0 {
		return 0
	}
	num := new(big.Int).Mul(big.NewInt(totalCents), big.NewInt(int64(bps)))
	q := new(big.Int).Quo(num, big.NewInt(goalBasisPointsDenominator))
	return q.Int64()
}

// ceilMulDivBps returns ceil(totalCents * bps / 10000) in exact big.Int math.
func ceilMulDivBps(totalCents int64, bps int) int64 {
	if totalCents <= 0 || bps <= 0 {
		return 0
	}
	den := big.NewInt(goalBasisPointsDenominator)
	num := new(big.Int).Mul(big.NewInt(totalCents), big.NewInt(int64(bps)))
	q, rem := new(big.Int).QuoRem(num, den, new(big.Int))
	if rem.Sign() > 0 {
		q.Add(q, bigOne)
	}
	return q.Int64()
}

// allocationDriftNumerator returns |obs * 10000 - total * targetBps| in exact big.Int.
func allocationDriftNumerator(obsCents, totalCents int64, targetBps int) *big.Int {
	obsScaled := new(big.Int).Mul(big.NewInt(obsCents), big.NewInt(goalBasisPointsDenominator))
	tgtScaled := new(big.Int).Mul(big.NewInt(totalCents), big.NewInt(int64(targetBps)))
	d := new(big.Int).Sub(obsScaled, tgtScaled)
	return d.Abs(d)
}

// breachesAllocationBandExact tests |obs * 10000 - total * targetBps| > total * bandBps.
func breachesAllocationBandExact(obsCents, totalCents int64, targetBps, bandBps int) bool {
	if totalCents <= 0 {
		return false
	}
	drift := allocationDriftNumerator(obsCents, totalCents, targetBps)
	band := new(big.Int).Mul(big.NewInt(totalCents), big.NewInt(int64(bandBps)))
	return drift.Cmp(band) > 0
}

// allocationDriftWorsenedExact tests whether relative distance from targetBps
// strictly increased: D(post)/postTot > D(pre)/preTot <=> D(post)*preTot > D(pre)*postTot.
func allocationDriftWorsenedExact(preObs, preTotal, postObs, postTotal int64, targetBps int) bool {
	if postTotal <= 0 {
		return false
	}
	if preTotal <= 0 {
		return true
	}
	dPre := allocationDriftNumerator(preObs, preTotal, targetBps)
	dPost := allocationDriftNumerator(postObs, postTotal, targetBps)
	lhs := new(big.Int).Mul(dPost, big.NewInt(preTotal))
	rhs := new(big.Int).Mul(dPre, big.NewInt(postTotal))
	return lhs.Cmp(rhs) > 0
}

// allocationBandExcessCents returns exact positive cent distance outside the
// allowed [targetBps - bandBps, targetBps + bandBps] band and the breached
// boundary amount in cents.
func allocationBandExcessCents(obsCents, totalCents int64, targetBps, bandBps int) (excessCents int64, boundCents int64) {
	upperBps := min(int(goalBasisPointsDenominator), targetBps+bandBps)
	lowerBps := max(0, targetBps-bandBps)
	obsScaled := new(big.Int).Mul(big.NewInt(obsCents), big.NewInt(goalBasisPointsDenominator))
	upperScaled := new(big.Int).Mul(big.NewInt(totalCents), big.NewInt(int64(upperBps)))
	if obsScaled.Cmp(upperScaled) > 0 {
		bound := floorMulDivBps(totalCents, upperBps)
		excess := obsCents - bound
		if excess < 1 {
			excess = 1
		}
		return excess, bound
	}
	bound := ceilMulDivBps(totalCents, lowerBps)
	excess := bound - obsCents
	if excess < 1 {
		excess = 1
	}
	return excess, bound
}

// evaluateStrategyGoalContention reuses planning/goal_compounding.go
// (ProjectOneTimeGoal / ProjectRecurringGoal) to compute exact-cent post-
// strategy goal shortfalls and flags goal_priority_inversion warnings when
// non-essential (discretionary/aspirational/important) goals draw capital
// while any essential goal remains short. Never inspects action.Kind.
func evaluateStrategyGoalContention(
	snap *strategyResourceSnapshot,
	actions []CandidateFinancialAction,
	out *strategyResourceEvalOutput,
) error {
	if len(snap.goals) == 0 {
		return nil
	}

	type goalCapitalContribution struct {
		upfrontCents   int64
		monthlyByMonth []int64
		hasMonthly     bool
		actionIDs      map[string]struct{}
	}
	goalContribs := make(map[string]*goalCapitalContribution, len(snap.goals))
	getContrib := func(goalID string) *goalCapitalContribution {
		c, ok := goalContribs[goalID]
		if !ok {
			c = &goalCapitalContribution{actionIDs: make(map[string]struct{})}
			goalContribs[goalID] = c
		}
		return c
	}

	// Attribute each action's capital debits across its bound goalIds without
	// double-counting any cent and without branching on action.Kind.
	for _, act := range actions {
		if len(act.GoalIDs) == 0 {
			continue
		}
		var (
			actUpfront       int64
			actMonthly       int64
			hasNonLoanDebits bool
		)
		for _, eff := range act.ResourceEffects {
			if eff.Direction == StrategyDirectionDebit && !strings.HasPrefix(eff.ResourceRef, StrategyResourceLoanPrincipalPrefix) {
				hasNonLoanDebits = true
				break
			}
		}
		for _, eff := range act.ResourceEffects {
			if eff.Direction != StrategyDirectionDebit {
				continue
			}
			// loan-principal:* tracks remaining principal paydown capacity rather
			// than a separate cash pool; skip it when the action also debits a
			// funding resource so goal funding is never double-counted.
			if hasNonLoanDebits && strings.HasPrefix(eff.ResourceRef, StrategyResourceLoanPrincipalPrefix) {
				continue
			}
			var err error
			if eff.Timing == StrategyTimingUpfront {
				actUpfront, err = checkedAdd64(actUpfront, eff.Amount.Cents())
			} else {
				actMonthly, err = checkedAdd64(actMonthly, eff.Amount.Cents())
			}
			if err != nil {
				return err
			}
		}

		n := int64(len(act.GoalIDs))
		upfrontBase, upfrontRem := actUpfront/n, actUpfront%n
		monthlyBase, monthlyRem := actMonthly/n, actMonthly%n

		for i, gid := range act.GoalIDs {
			c := getContrib(gid)
			c.actionIDs[act.ID] = struct{}{}
			uShare := upfrontBase
			if int64(i) < upfrontRem {
				uShare++
			}
			mShare := monthlyBase
			if int64(i) < monthlyRem {
				mShare++
			}
			var err error
			c.upfrontCents, err = checkedAdd64(c.upfrontCents, uShare)
			if err != nil {
				return err
			}
			if mShare > 0 {
				c.hasMonthly = true
				months := act.Horizon.HorizonMonths
				if months <= 0 {
					months = 1
				}
				if len(c.monthlyByMonth) < months {
					grown := make([]int64, months)
					copy(grown, c.monthlyByMonth)
					c.monthlyByMonth = grown
				}
				for m := 0; m < months; m++ {
					c.monthlyByMonth[m], err = checkedAdd64(c.monthlyByMonth[m], mShare)
					if err != nil {
						return err
					}
				}
			}
		}
	}

	impacts := make([]GoalImpactSummary, 0, len(snap.goals))
	shortEssentialGoalIDs := make([]string, 0)
	fundedDiscretionaryIndices := make([]int, 0)
	fundedDiscretionaryGoalIDs := make([]string, 0)
	fundedDiscretionaryActions := make(map[string]struct{})

	for _, hg := range snap.goals {
		c := goalContribs[hg.goal.ID]
		var (
			upfrontCents   int64
			monthlyByMonth []int64
			hasMonthly     bool
			actIDs         = []string{}
		)
		if c != nil {
			upfrontCents = c.upfrontCents
			monthlyByMonth = c.monthlyByMonth
			hasMonthly = c.hasMonthly
			actIDs = sortedStringSetKeys(c.actionIDs)
		}

		impact := GoalImpactSummary{
			GoalID:    hg.goal.ID,
			Name:      hg.goal.Name,
			Priority:  hg.goal.Priority,
			ActionIDs: actIDs,
		}

		if hg.assessed {
			impact.ShortfallBefore = KnownBalance(USDFromCents(hg.baselineShortfallCents))
			postShortfallCents := hg.baselineShortfallCents
			fundedDeltaCents := int64(0)

			if upfrontCents > 0 || hasMonthly {
				addedSrc := GoalCompoundingSource{
					OpeningBalance:  USDFromCents(upfrontCents),
					AnnualReturnBps: hg.primaryReturnBps,
				}
				if hasMonthly && len(monthlyByMonth) > 0 {
					sched := make([]USD, len(monthlyByMonth))
					for m, mc := range monthlyByMonth {
						sched[m] = USDFromCents(mc)
					}
					addedSrc.MonthlyContributions = sched
				}
				postSources := make([]GoalCompoundingSource, 0, len(hg.baseSources)+1)
				postSources = append(postSources, hg.baseSources...)
				postSources = append(postSources, addedSrc)

				if hg.goal.Cadence == GoalCadenceRecurring && len(hg.occurrences) > 0 {
					postRec, err := ProjectRecurringGoal(postSources, hg.occurrences)
					if err != nil {
						return err
					}
					postShortfallCents = postRec.ExpectedShortfall.Cents()
					fundedDeltaCents, err = checkedSub64(postRec.TotalFunded.Cents(), hg.baselineFundedCents)
					if err != nil {
						return err
					}
				} else {
					postOne, err := ProjectOneTimeGoal(postSources, hg.monthsToTarget)
					if err != nil {
						return err
					}
					rem := hg.nominalTargetCents - postOne.ProjectedFunded.Cents()
					if rem < 0 {
						rem = 0
					}
					postShortfallCents = rem
					fundedDeltaCents, err = checkedSub64(postOne.ProjectedFunded.Cents(), hg.baselineProjectedCents)
					if err != nil {
						return err
					}
				}
			}

			reductionCents := hg.baselineShortfallCents - postShortfallCents
			if reductionCents < 0 {
				reductionCents = 0
			}
			impact.ShortfallAfter = KnownBalance(USDFromCents(postShortfallCents))
			impact.ShortfallReduction = KnownBalance(USDFromCents(reductionCents))
			impact.FundedDelta = KnownBalance(USDFromCents(fundedDeltaCents))

			if hg.goal.Priority == GoalPriorityEssential && postShortfallCents > 0 {
				shortEssentialGoalIDs = append(shortEssentialGoalIDs, hg.goal.ID)
			}
		}

		drawsCapital := upfrontCents > 0 || hasMonthly
		if drawsCapital && hg.goal.Priority != GoalPriorityEssential {
			fundedDiscretionaryIndices = append(fundedDiscretionaryIndices, len(impacts))
			fundedDiscretionaryGoalIDs = append(fundedDiscretionaryGoalIDs, hg.goal.ID)
			for _, aid := range actIDs {
				fundedDiscretionaryActions[aid] = struct{}{}
			}
		}

		impacts = append(impacts, impact)
	}

	if len(shortEssentialGoalIDs) > 0 && len(fundedDiscretionaryIndices) > 0 {
		for _, idx := range fundedDiscretionaryIndices {
			impacts[idx].PriorityInversion = true
		}
		allGoalIDs := make([]string, 0, len(shortEssentialGoalIDs)+len(fundedDiscretionaryGoalIDs))
		allGoalIDs = append(allGoalIDs, shortEssentialGoalIDs...)
		allGoalIDs = append(allGoalIDs, fundedDiscretionaryGoalIDs...)
		allGoalIDs = nonNilSortedStrings(allGoalIDs)
		slices.Sort(shortEssentialGoalIDs)
		slices.Sort(fundedDiscretionaryGoalIDs)

		out.Warnings = append(out.Warnings, ConstraintViolation{
			Code:       StrategyViolationGoalPriorityInversion,
			Severity:   StrategyViolationSeverityWarning,
			Constraint: "goal_priority_contention",
			GoalIDs:    allGoalIDs,
			ActionIDs:  sortedStringSetKeys(fundedDiscretionaryActions),
			Message: fmt.Sprintf(
				"strategy allocates capital to non-essential goal(s) (%s) while essential goal(s) (%s) remain short",
				strings.Join(fundedDiscretionaryGoalIDs, ", "),
				strings.Join(shortEssentialGoalIDs, ", "),
			),
		})
	}

	out.GoalImpacts = impacts
	return nil
}

func sortedStringSetKeys(m map[string]struct{}) []string {
	if len(m) == 0 {
		return []string{}
	}
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return slices.Clip(out)
}

func compareStrategyResourceLimits(a, b StrategyResourceLimit) int {
	if c := cmp.Compare(a.ResourceRef, b.ResourceRef); c != 0 {
		return c
	}
	if c := cmp.Compare(string(a.Timing), string(b.Timing)); c != 0 {
		return c
	}
	if c := cmp.Compare(a.StartDate, b.StartDate); c != 0 {
		return c
	}
	if c := cmp.Compare(a.EndDate, b.EndDate); c != 0 {
		return c
	}
	return cmp.Compare(a.MaxDebit.Cents(), b.MaxDebit.Cents())
}

func compareResourceAllocationEntries(a, b ResourceAllocationEntry) int {
	if c := cmp.Compare(a.ResourceRef, b.ResourceRef); c != 0 {
		return c
	}
	if c := cmp.Compare(string(a.Timing), string(b.Timing)); c != 0 {
		return c
	}
	if c := cmp.Compare(a.WindowStart, b.WindowStart); c != 0 {
		return c
	}
	return cmp.Compare(a.WindowEnd, b.WindowEnd)
}

func sortConstraintViolations(vs []ConstraintViolation) {
	slices.SortFunc(vs, func(a, b ConstraintViolation) int {
		if c := cmp.Compare(a.Code, b.Code); c != 0 {
			return c
		}
		if c := cmp.Compare(a.Constraint, b.Constraint); c != 0 {
			return c
		}
		if c := cmp.Compare(a.ResourceRef, b.ResourceRef); c != 0 {
			return c
		}
		if c := cmp.Compare(a.BucketRef, b.BucketRef); c != 0 {
			return c
		}
		if c := cmp.Compare(strings.Join(a.ActionIDs, ","), strings.Join(b.ActionIDs, ",")); c != 0 {
			return c
		}
		if c := cmp.Compare(strings.Join(a.GoalIDs, ","), strings.Join(b.GoalIDs, ",")); c != 0 {
			return c
		}
		return cmp.Compare(a.Message, b.Message)
	})
}
