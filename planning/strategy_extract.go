package planning

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
)

// ExtractCandidateActions maps existing OpportunityBrief and
// EvaluateGoalFeasibility signals into canonical CandidateFinancialAction/v1
// records inside ONE read-only h.db.View snapshot transaction with zero
// parallel domain calculations and zero storage writes.
func (h *Household) ExtractCandidateActions(ctx context.Context, req ExtractCandidateActionsRequest) (ExtractCandidateActionsResult, error) {
	if err := ctx.Err(); err != nil {
		return ExtractCandidateActionsResult{}, err
	}
	canon, err := req.Canonical()
	if err != nil {
		return ExtractCandidateActionsResult{}, err
	}
	return transaction(ctx, h.db.View, func(tx household.Reader) (ExtractCandidateActionsResult, error) {
		return extractCandidateActionsTx(ctx, tx, h.path, canon)
	})
}

func extractCandidateActionsTx(
	ctx context.Context,
	tx household.Reader,
	dbPath string,
	req ExtractCandidateActionsRequest,
) (ExtractCandidateActionsResult, error) {
	if err := ctx.Err(); err != nil {
		return ExtractCandidateActionsResult{}, err
	}
	if tx == nil {
		return ExtractCandidateActionsResult{}, contractjson.Invalid(errors.New("household reader is required"))
	}
	canon, err := req.Canonical()
	if err != nil {
		return ExtractCandidateActionsResult{}, err
	}

	state, err := stateSummaryTx(tx)
	if err != nil {
		return ExtractCandidateActionsResult{}, err
	}

	asOfDate, err := parseStrictISODate(canon.AsOf)
	if err != nil {
		return ExtractCandidateActionsResult{}, contractjson.At("asOf", err)
	}
	asOfYear := asOfDate.Year()
	remainingMonthsInYear := max(1, 12-int(asOfDate.Month())+1)
	yearEndDate := fmt.Sprintf("%04d-12-31", asOfYear)

	briefReq := buildOpportunityBriefRequestFromExtract(canon)
	brief, err := opportunityBriefWithPathTx(ctx, tx, dbPath, briefReq)
	if err != nil {
		return ExtractCandidateActionsResult{}, err
	}

	// Reuse EvaluateGoalFeasibility inside the exact same read-only tx so goal
	// shortfall actions carry engine-computed incremental monthly / lump-sum
	// requirements and funding source references without duplicating math.
	goalRes, hasGoalRes, err := extractGoalFeasibilitySnapshotTx(ctx, tx, dbPath, canon)
	if err != nil {
		return ExtractCandidateActionsResult{}, err
	}

	usedIDs := make(map[string]struct{}, len(brief.Opportunities)+8)
	actions := make([]CandidateFinancialAction, 0, len(brief.Opportunities)+4)
	extractedGoalShortfalls := make(map[string]struct{})

	if hasGoalRes {
		for _, g := range goalRes.Goals {
			shortfall, ok := g.ExpectedShortfall.Value()
			if !ok || shortfall.Cents() <= 0 {
				continue
			}
			act, err := mapGoalFeasibilityItemToAction(g, goalRes, canon.AsOf, state.Digest, usedIDs)
			if err != nil {
				return ExtractCandidateActionsResult{}, err
			}
			actions = append(actions, act)
			extractedGoalShortfalls[g.GoalID] = struct{}{}
		}
	}

	for _, item := range brief.Opportunities {
		if item.Kind == "goal_funding_shortfall" {
			if goalID, ok := strings.CutPrefix(item.ID, "goal_feasibility:shortfall:"); ok {
				if _, already := extractedGoalShortfalls[goalID]; already {
					continue
				}
			}
		}
		act, err := mapOpportunityItemToAction(item, canon, asOfYear, remainingMonthsInYear, yearEndDate, state.Digest, usedIDs)
		if err != nil {
			return ExtractCandidateActionsResult{}, err
		}
		actions = append(actions, act)
	}

	canonActions, err := ValidateCandidateActionCatalog(actions)
	if err != nil {
		return ExtractCandidateActionsResult{}, err
	}
	if canonActions == nil {
		canonActions = []CandidateFinancialAction{}
	}

	missingSet := make(map[string]struct{})
	if hasGoalRes {
		for _, m := range goalRes.MissingInputs {
			missingSet[m] = struct{}{}
		}
	}

	diagnostics := make([]OpportunityDiagnostic, 0)
	seenDiag := make(map[string]struct{})
	partial := false
	for _, sec := range brief.Sections {
		if sec.Status == "incomplete" || sec.Status == "insufficient_input" || sec.Status == "unsupported" {
			partial = true
		}
		for _, d := range sec.Diagnostics {
			key := sec.Section + "\x00" + d.Code + "\x00" + d.Message
			if _, dup := seenDiag[key]; dup {
				continue
			}
			seenDiag[key] = struct{}{}
			diagnostics = append(diagnostics, d)
			if sec.Status == "incomplete" || sec.Status == "insufficient_input" {
				missingSet[sec.Section+":"+d.Code] = struct{}{}
			}
		}
	}
	if hasGoalRes && goalRes.Completeness != BaselineCompletenessComplete {
		partial = true
	}

	missingInputs := make([]string, 0, len(missingSet))
	for m := range missingSet {
		missingInputs = append(missingInputs, m)
	}
	slices.Sort(missingInputs)

	slices.SortFunc(diagnostics, func(a, b OpportunityDiagnostic) int {
		if c := cmp.Compare(a.Code, b.Code); c != 0 {
			return c
		}
		return cmp.Compare(a.Message, b.Message)
	})

	completeness := StrategyCompletenessComplete
	if partial || len(missingInputs) > 0 {
		completeness = StrategyCompletenessPartial
	}

	sections := brief.Sections
	if sections == nil {
		sections = []OpportunitySectionSummary{}
	}

	return ExtractCandidateActionsResult{
		AsOf:                 canon.AsOf,
		HouseholdStateDigest: state.Digest,
		Completeness:         completeness,
		Actions:              canonActions,
		SourceSections:       sections,
		MissingInputs:        missingInputs,
		Diagnostics:          diagnostics,
	}, nil
}

func buildOpportunityBriefRequestFromExtract(req ExtractCandidateActionsRequest) OpportunityBriefRequest {
	cashCal := req.CashCalendar
	if cashCal == nil && req.CashHorizonThroughMonth != "" {
		cashCal = &CashCalendarBriefOptions{
			ThroughMonth: req.CashHorizonThroughMonth,
		}
	}
	goalIn := req.GoalFeasibility
	if goalIn == nil && req.BaselinePlanID != "" {
		goalIn = &GoalFeasibilityBriefInput{
			PlanID: req.BaselinePlanID,
		}
	}
	return OpportunityBriefRequest{
		AsOf:                req.AsOf,
		Scenario:            req.Scenario,
		AlertMaterialityUSD: req.AlertMaterialityUSD,
		CashCalendar:        cashCal,
		RothConversion:      req.RothConversion,
		DebtPayoff:          req.DebtPayoff,
		MortgageRefinance:   req.MortgageRefinance,
		RMD:                 req.RMD,
		HouseholdRisk:       req.HouseholdRisk,
		GoalFeasibility:     goalIn,
	}
}

func extractGoalFeasibilitySnapshotTx(
	ctx context.Context,
	tx household.Reader,
	dbPath string,
	req ExtractCandidateActionsRequest,
) (GoalFeasibilityResult, bool, error) {
	if req.GoalFeasibility != nil {
		goalReq := req.GoalFeasibility.toEvaluateGoalFeasibilityRequest(req.AsOf)
		if goalReq.PlanID == "" && req.BaselinePlanID != "" {
			goalReq.PlanID = req.BaselinePlanID
		}
		res, err := evaluateGoalFeasibilityTx(ctx, tx, dbPath, goalReq)
		if err != nil {
			return GoalFeasibilityResult{}, false, wrapSubRequestError("goalFeasibility", err)
		}
		return res, true, nil
	}
	if req.BaselinePlanID != "" {
		res, err := evaluateGoalFeasibilityTx(ctx, tx, dbPath, EvaluateGoalFeasibilityRequest{
			AsOf:   req.AsOf,
			PlanID: req.BaselinePlanID,
		})
		if err != nil {
			return GoalFeasibilityResult{}, false, wrapSubRequestError("baselinePlanId", err)
		}
		return res, true, nil
	}

	activeGoals, err := listHouseholdGoalsTx(tx, ListHouseholdGoalsRequest{
		AsOf:   req.AsOf,
		Status: GoalStatusActive,
	})
	if err != nil || len(activeGoals) == 0 {
		return GoalFeasibilityResult{}, false, err
	}
	plansAsOf, err := listBaselinePlansAsOfTx(tx, req.AsOf)
	if err != nil {
		return GoalFeasibilityResult{}, false, err
	}
	if _, planErr := selectDefaultOrSoleBaselinePlan(plansAsOf, req.AsOf); planErr != nil {
		return GoalFeasibilityResult{}, false, nil
	}
	res, err := evaluateGoalFeasibilityTx(ctx, tx, dbPath, EvaluateGoalFeasibilityRequest{
		AsOf: req.AsOf,
	})
	if err != nil {
		return GoalFeasibilityResult{}, false, err
	}
	return res, true, nil
}

func mapGoalFeasibilityItemToAction(
	g GoalFeasibilityItem,
	goalRes GoalFeasibilityResult,
	asOf string,
	digest string,
	usedIDs map[string]struct{},
) (CandidateFinancialAction, error) {
	id := allocateStrategyActionID("goal:"+g.GoalID, usedIDs)
	kind := descriptiveKindForGoalCategory(g.Category)

	affectedAccounts := make([]string, 0, len(g.SourceProjections))
	for _, sp := range g.SourceProjections {
		if sp.SourceRef == HouseholdGoalBudgetCashRef {
			affectedAccounts = append(affectedAccounts, StrategyResourceHouseholdCash)
		} else if ValidateStrategyID(sp.SourceRef) == nil {
			affectedAccounts = append(affectedAccounts, sp.SourceRef)
		}
	}

	resourceEffects := make([]ActionResourceEffect, 0, 1)
	if incMonthly, ok := g.RequiredIncrementalMonthly.Value(); ok && incMonthly.Cents() > 0 {
		resourceEffects = append(resourceEffects, ActionResourceEffect{
			ResourceRef:   StrategyResourceMonthlySavingsCapacity,
			Amount:        incMonthly,
			Timing:        StrategyTimingMonthly,
			Direction:     StrategyDirectionDebit,
			EffectiveDate: asOf,
		})
	} else if lump, ok := g.RequiredImmediateLumpSum.Value(); ok && lump.Cents() > 0 {
		resourceEffects = append(resourceEffects, ActionResourceEffect{
			ResourceRef:   StrategyResourceHouseholdCash,
			Amount:        lump,
			Timing:        StrategyTimingUpfront,
			Direction:     StrategyDirectionDebit,
			EffectiveDate: asOf,
		})
	}

	horizonMonths := 12
	if g.MonthsToTarget != nil {
		horizonMonths = clampInt(*g.MonthsToTarget, StrategyMinHorizonMonths, StrategyMaxHorizonMonths)
	}

	caveats := make([]string, 0, 4)
	if g.Status == GoalFeasibilityStatusAtRisk {
		caveats = append(caveats, "goal_at_risk_flexible")
	}
	if g.ResolutionOptions.CanCloseWithSpareCapacity {
		caveats = append(caveats, "can_close_with_spare_capacity")
	}
	if goalRes.BaselineSummary.AssumptionsStale {
		caveats = append(caveats, "assumptions_stale")
	}
	if len(g.MissingInputs) > 0 {
		caveats = append(caveats, "goal_inputs_partial")
	}

	shortfall, _ := g.ExpectedShortfall.Value()
	summary := fmt.Sprintf("Fund %s (%s %s) to close %s expected shortfall.", g.Name, g.Priority, g.Category, formatBriefUSD(shortfall))
	if incMonthly, ok := g.RequiredIncrementalMonthly.Value(); ok && incMonthly.Cents() > 0 {
		summary = fmt.Sprintf("Fund %s (%s %s) with +%s/mo incremental savings to close %s expected shortfall.", g.Name, g.Priority, g.Category, formatBriefUSD(incMonthly), formatBriefUSD(shortfall))
	} else if lump, ok := g.RequiredImmediateLumpSum.Value(); ok && lump.Cents() > 0 {
		summary = fmt.Sprintf("Fund %s (%s %s) with %s upfront cash to close %s expected shortfall.", g.Name, g.Priority, g.Category, formatBriefUSD(lump), formatBriefUSD(shortfall))
	}

	action := CandidateFinancialAction{
		ID:               id,
		Kind:             kind,
		SourceOp:         "evaluate-goal-feasibility",
		SourceItemID:     fmt.Sprintf("goal_feasibility:shortfall:%s", g.GoalID),
		Title:            sanitizeStrategyText("Fund goal: "+g.Name, StrategyMaxTitleBytes),
		Summary:          sanitizeStrategyText(summary, StrategyMaxSummaryBytes),
		AffectedAccounts: affectedAccounts,
		AffectedEntities: []string{},
		ResourceEffects:  resourceEffects,
		BucketEffects:    []ActionBucketEffect{},
		CashFlowImpact:   ActionCashFlowImpact{},
		Horizon: ActionHorizon{
			StartDate:     asOf,
			HorizonMonths: horizonMonths,
		},
		ExpectedNetWorthDelta: Balance{},
		GoalIDs:               []string{g.GoalID},
		EvidenceRefs:          []string{},
		DependsOn:             []string{},
		IncompatibleWith:      []string{},
		Authorization: ActionAuthorizationSpec{
			Requirement: StrategyAuthExplicitHumanApproval,
		},
		Provenance: ActionEngineProvenance{
			HouseholdStateDigest: digest,
			AsOf:                 asOf,
			AssumptionsDigest:    optionalValidDigest(goalRes.BaselineSummary.AssumptionsDigest),
			Caveats:              caveats,
		},
	}
	return action.Canonical()
}

func mapOpportunityItemToAction(
	item OpportunityItem,
	req ExtractCandidateActionsRequest,
	asOfYear int,
	remainingMonthsInYear int,
	yearEndDate string,
	digest string,
	usedIDs map[string]struct{},
) (CandidateFinancialAction, error) {
	id := allocateStrategyActionID("opp:"+item.ID, usedIDs)
	sourceOp := sanitizeStrategyKind(item.DetailOp)
	if sourceOp == "" {
		sourceOp = "household-opportunity-brief"
	}

	kind := sanitizeStrategyKind(item.Kind)
	affectedAccounts := []string{}
	resourceEffects := []ActionResourceEffect{}
	bucketEffects := []ActionBucketEffect{}
	var taxEffects *ActionTaxEffects
	goalIDs := []string{}
	expectedNW := Balance{}
	authReq := StrategyAuthInformationalOnly
	horizon := ActionHorizon{
		StartDate:     req.AsOf,
		HorizonMonths: 12,
	}
	if item.Date != "" && validateStrategyCivilDate(item.Date) == nil && item.Date >= req.AsOf {
		horizon.EndDate = item.Date
	}

	metricVal, metricKnown := item.Metric.Value.Value()

	switch item.Kind {
	case "cash_reserve_breach", "risk_emergency_runway_shortfall":
		kind = "reserve_replenishment"
		authReq = StrategyAuthExplicitHumanApproval
		affectedAccounts = []string{StrategyResourceHouseholdCash}
		horizon.HorizonMonths = 1
		if metricKnown && metricVal.Cents() > 0 {
			effDate := req.AsOf
			if item.Date != "" && validateStrategyCivilDate(item.Date) == nil {
				effDate = item.Date
			}
			resourceEffects = append(resourceEffects, ActionResourceEffect{
				ResourceRef:   StrategyResourceHouseholdCash,
				Amount:        metricVal,
				Timing:        StrategyTimingUpfront,
				Direction:     StrategyDirectionDebit,
				EffectiveDate: effDate,
			})
		}

	case "roth_conversion_headroom":
		kind = "roth_conversion"
		authReq = StrategyAuthExplicitHumanApproval
		horizon.HorizonMonths = remainingMonthsInYear
		horizon.EndDate = yearEndDate
		// Item ID format: roth_conversion:headroom:<year>:<sourceID>:<destinationID>
		parts := strings.Split(item.ID, ":")
		if len(parts) >= 5 {
			for _, acct := range []string{parts[3], parts[4]} {
				if ValidateStrategyID(acct) == nil {
					affectedAccounts = append(affectedAccounts, acct)
				}
			}
		}
		if metricKnown && metricVal.Cents() > 0 {
			taxEffects = &ActionTaxEffects{
				TaxYear:                asOfYear,
				OrdinaryIncomeDelta:    KnownBalance(metricVal),
				TaxPaidFromResourceRef: StrategyResourceHouseholdCash,
			}
		}

	case "debt_avalanche_savings":
		kind = "debt_extra_payment"
		authReq = StrategyAuthExplicitHumanApproval
		expectedNW = item.Metric.Value
		if req.DebtPayoff != nil {
			if req.DebtPayoff.ExtraMonthlyPayment.Cents() > 0 {
				resourceEffects = append(resourceEffects, ActionResourceEffect{
					ResourceRef:   StrategyResourceMonthlySavingsCapacity,
					Amount:        req.DebtPayoff.ExtraMonthlyPayment,
					Timing:        StrategyTimingMonthly,
					Direction:     StrategyDirectionDebit,
					EffectiveDate: req.AsOf,
				})
			}
			for _, sel := range req.DebtPayoff.SavedLoans {
				if ValidateStrategyID(sel.LoanID) == nil {
					affectedAccounts = append(affectedAccounts, sel.LoanID)
				}
			}
		}

	case "mortgage_refinance_savings":
		kind = "mortgage_refinance"
		authReq = StrategyAuthExplicitHumanApproval
		expectedNW = item.Metric.Value
		if req.MortgageRefinance != nil {
			horizon.HorizonMonths = clampInt(req.MortgageRefinance.HorizonMonths, StrategyMinHorizonMonths, StrategyMaxHorizonMonths)
			loanID := req.MortgageRefinance.LoanID
			if loanID == "" {
				if idPart, ok := strings.CutPrefix(item.ID, "mortgage_refinance:"); ok && idPart != "" && idPart != "inline" {
					loanID = idPart
				}
			}
			if loanID != "" && ValidateStrategyID(loanID) == nil {
				affectedAccounts = append(affectedAccounts, loanID)
			}
			if req.MortgageRefinance.ClosingCostMode == MortgageClosingCostModeUpfrontCash {
				upfrontCash := req.MortgageRefinance.ClosingCosts
				if req.MortgageRefinance.DiscountPoints != nil && req.MortgageRefinance.DiscountPoints.Cents() > 0 {
					var addErr error
					upfrontCash, addErr = addMoney(upfrontCash, *req.MortgageRefinance.DiscountPoints)
					if addErr != nil {
						return CandidateFinancialAction{}, addErr
					}
				}
				if upfrontCash.Cents() > 0 {
					resourceEffects = append(resourceEffects, ActionResourceEffect{
						ResourceRef:   StrategyResourceHouseholdCash,
						Amount:        upfrontCash,
						Timing:        StrategyTimingUpfront,
						Direction:     StrategyDirectionDebit,
						EffectiveDate: req.AsOf,
					})
					affectedAccounts = append(affectedAccounts, StrategyResourceHouseholdCash)
				}
			}
		}

	case "rmd_distribution_due":
		kind = "qcd_distribution"
		authReq = StrategyAuthExplicitHumanApproval
		horizon.HorizonMonths = remainingMonthsInYear
		horizon.EndDate = yearEndDate
		// Item ID format: rmd_qcd:rmd:<year>:<accountID>
		parts := strings.Split(item.ID, ":")
		if len(parts) >= 4 && ValidateStrategyID(parts[3]) == nil {
			affectedAccounts = append(affectedAccounts, parts[3])
		}
		if metricKnown && metricVal.Cents() > 0 {
			taxEffects = &ActionTaxEffects{
				TaxYear:             asOfYear,
				OrdinaryIncomeDelta: KnownBalance(metricVal),
			}
		}

	case "tlh_harvest_candidate":
		kind = "tax_loss_harvest"
		authReq = StrategyAuthExplicitHumanApproval
		horizon.HorizonMonths = remainingMonthsInYear
		horizon.EndDate = yearEndDate
		// Item ID format: tax_loss_harvesting:lot:<accountID>:<lotID>
		parts := strings.Split(item.ID, ":")
		if len(parts) >= 4 && ValidateStrategyID(parts[2]) == nil {
			affectedAccounts = append(affectedAccounts, parts[2])
		}
		taxEffects = &ActionTaxEffects{
			TaxYear: asOfYear,
		}

	case "education_529_roth_rollover":
		kind = "education_529_contribution"
		authReq = StrategyAuthExplicitHumanApproval
		if item.Metric.Kind == "rollover_net_advantage" {
			expectedNW = item.Metric.Value
		}

	case "hsa_invest_and_defer":
		kind = "hsa_contribution"
		authReq = StrategyAuthExplicitHumanApproval
		expectedNW = item.Metric.Value

	case "goal_funding_shortfall":
		kind = "goal_funding"
		authReq = StrategyAuthExplicitHumanApproval
		if goalID, ok := strings.CutPrefix(item.ID, "goal_feasibility:shortfall:"); ok && ValidateStrategyID(goalID) == nil {
			goalIDs = []string{goalID}
		}
		if metricKnown && metricVal.Cents() > 0 {
			resourceEffects = append(resourceEffects, ActionResourceEffect{
				ResourceRef:   StrategyResourceHouseholdCash,
				Amount:        metricVal,
				Timing:        StrategyTimingUpfront,
				Direction:     StrategyDirectionDebit,
				EffectiveDate: req.AsOf,
			})
		}

	case "healthcare_bridge_cash_shortfall":
		kind = "reserve_replenishment"
		authReq = StrategyAuthExplicitHumanApproval
		affectedAccounts = []string{StrategyResourceHouseholdCash}
		if metricKnown && metricVal.Cents() > 0 {
			resourceEffects = append(resourceEffects, ActionResourceEffect{
				ResourceRef:   StrategyResourceHouseholdCash,
				Amount:        metricVal,
				Timing:        StrategyTimingUpfront,
				Direction:     StrategyDirectionDebit,
				EffectiveDate: req.AsOf,
			})
		}
	}

	caveats := make([]string, 0, len(item.Caveats))
	for _, c := range item.Caveats {
		sanitized := sanitizeStrategyText(c, StrategyMaxCaveatBytes)
		if sanitized != "" {
			caveats = append(caveats, sanitized)
		}
	}

	action := CandidateFinancialAction{
		ID:                    id,
		Kind:                  kind,
		SourceOp:              sourceOp,
		SourceItemID:          sanitizeStrategyText(item.ID, StrategyMaxRefBytes),
		Title:                 sanitizeStrategyText(item.Title, StrategyMaxTitleBytes),
		Summary:               sanitizeStrategyText(item.Summary, StrategyMaxSummaryBytes),
		AffectedAccounts:      affectedAccounts,
		AffectedEntities:      []string{},
		ResourceEffects:       resourceEffects,
		BucketEffects:         bucketEffects,
		TaxEffects:            taxEffects,
		CashFlowImpact:        ActionCashFlowImpact{},
		Horizon:               horizon,
		ExpectedNetWorthDelta: expectedNW,
		GoalIDs:               goalIDs,
		EvidenceRefs:          []string{},
		DependsOn:             []string{},
		IncompatibleWith:      []string{},
		Authorization: ActionAuthorizationSpec{
			Requirement: authReq,
		},
		Provenance: ActionEngineProvenance{
			HouseholdStateDigest: digest,
			AsOf:                 req.AsOf,
			Caveats:              caveats,
		},
	}
	return action.Canonical()
}

func descriptiveKindForGoalCategory(cat HouseholdGoalCategory) string {
	switch cat {
	case GoalCategoryEducation:
		return "education_529_contribution"
	case GoalCategoryEmergencyReserve:
		return "reserve_replenishment"
	case GoalCategoryDebtRepayment:
		return "debt_extra_payment"
	case GoalCategoryRetirement:
		return "retirement_goal_funding"
	default:
		return "goal_funding"
	}
}

func allocateStrategyActionID(raw string, used map[string]struct{}) string {
	var b strings.Builder
	b.Grow(len(raw))
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '.' || c == '_' || c == ':' || c == '-' {
			b.WriteByte(c)
		} else {
			b.WriteByte('-')
		}
	}
	candidate := b.String()
	if candidate == "" || !isASCIIAlphaNum(candidate[0]) {
		candidate = "act-" + candidate
	}
	if len(candidate) > StrategyMaxIDBytes {
		sum := sha256.Sum256([]byte(raw))
		suffix := "-" + hex.EncodeToString(sum[:4])
		candidate = candidate[:StrategyMaxIDBytes-len(suffix)] + suffix
	}
	if _, dup := used[candidate]; !dup {
		used[candidate] = struct{}{}
		return candidate
	}
	for n := 2; ; n++ {
		suffix := fmt.Sprintf("-%d", n)
		base := candidate
		if len(base)+len(suffix) > StrategyMaxIDBytes {
			base = base[:StrategyMaxIDBytes-len(suffix)]
		}
		next := base + suffix
		if _, dup := used[next]; !dup {
			used[next] = struct{}{}
			return next
		}
	}
}

func sanitizeStrategyKind(raw string) string {
	lower := strings.ToLower(strings.TrimSpace(raw))
	var b strings.Builder
	b.Grow(len(lower))
	for i := 0; i < len(lower); i++ {
		c := lower[i]
		if (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '.' || c == '_' || c == '-' {
			b.WriteByte(c)
		} else {
			b.WriteByte('_')
		}
	}
	out := b.String()
	for len(out) > 0 && !((out[0] >= 'a' && out[0] <= 'z') || (out[0] >= '0' && out[0] <= '9')) {
		out = out[1:]
	}
	if len(out) > StrategyMaxIDBytes {
		out = out[:StrategyMaxIDBytes]
	}
	return out
}

func sanitizeStrategyText(raw string, maxBytes int) string {
	var b strings.Builder
	b.Grow(len(raw))
	for _, r := range raw {
		if unicode.IsControl(r) {
			b.WriteByte(' ')
		} else {
			b.WriteRune(r)
		}
	}
	s := strings.TrimSpace(b.String())
	if len(s) <= maxBytes {
		return s
	}
	// Truncate cleanly at a UTF-8 rune boundary.
	out := s[:maxBytes]
	for len(out) > 0 && !utf8.ValidString(out) {
		out = out[:len(out)-1]
	}
	return strings.TrimSpace(out)
}

func isASCIIAlphaNum(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func optionalValidDigest(d string) string {
	if d == "" {
		return ""
	}
	if validateStrategyOptionalDigest("assumptionsDigest", d) == nil {
		return d
	}
	return ""
}
