package cli

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/planwire"
	"github.com/KameronKales/planfi-cli/planning"
)

type comparePlansRequest struct {
	Options     planning.DecisionOptions `json:"options,omitempty"`
	Baseline    planning.Plan            `json:"baseline"`
	Alternative planning.Plan            `json:"alternative"`
}

func init() {
	registerOperation(operation[planning.Education529ComparisonRequest, planning.Education529ComparisonResult]("forecast", "compare-529-funding", "Project 529 education funding (with statutory K-12 annual and $10,000 lifetime student-loan caps) and compare a SECURE 2.0 Roth IRA rollover against a full non-qualified liquidation, inline or from a saved household 529 account.", "read"))
	registerOperation(operation[planning.Education529SuperfundingRequest, planning.Education529SuperfundingResult]("forecast", "plan-529-superfunding", "Evaluate a Form 709 5-year IRC §529(c)(2)(B) superfunding election (single donor or gift-splitting married couple), remaining annual gift exclusions for years 1-5, and IRC §529(c)(4)(C) estate inclusion schedule on donor death.", "none"))
	registerOperation(operation[planning.HealthcareBridgeRequest, planning.HealthcareBridgeResult]("forecast", "compare-healthcare-bridge", "Compare pre-65 ACA Marketplace versus COBRA-first healthcare bridges, pre-reconciliation cash sufficiency, and MAGI subsidy cliff and phase-out surtax sensitivity, inline or from a saved household scenario.", "read"))
	registerOperation(operation[planning.HSAStrategyComparisonRequest, planning.HSAStrategyComparisonResult]("forecast", "compare-hsa-strategy", "Compare paying qualified medical expenses from an HSA today versus paying out-of-pocket and investing the HSA for deferred reimbursement, inline or from a saved household.", "read"))
	registerOperation(operation[planning.InheritedIRARequest, planning.InheritedIRAResult]("forecast", "compare-inherited-ira", "Compare inherited Traditional and Roth IRA minimum_only, level_10_year, and lump_sum_year_10 distribution schedules under final Treas. Reg. §1.401(a)(9)-5, inline or from a saved household IRA.", "read"))
	registerOperation(operation[comparePlansRequest, planning.DecisionComparison]("forecast", "compare-plans", "Compare two supplied plans and their historical retirement outcomes.", "none"))
	registerOperation(operation[planning.RetirementStrategyRequest, planning.RetirementStrategyResult]("forecast", "compare-retirement-strategy", "Compare multi-year tax-aware retirement drawdown strategies, withdrawal ordering, Roth conversion ladders, RMDs, Social Security taxation, and IRMAA/ACA cliffs, inline or from a saved household scenario.", "read"))
	registerOperation(operation[planning.RothConversionComparisonRequest, planning.RothConversionComparisonResult]("forecast", "compare-roth-conversions", "Compare single-year Roth conversion candidates against federal ordinary brackets, optional 2026 FL/MA state income tax, Marketplace 400% FPL cliff, and Medicare IRMAA tiers.", "read"))
	registerOperation(operation[planning.Plan, []planning.MonthBalance]("forecast", "forecast", "Project a supplied plan with bundled data.", "none"))
	registerOperation(operation[planning.Plan, planning.ForecastSummary]("forecast", "forecast-summary", "Summarize funding and liquidity for a supplied plan.", "none"))
	registerOperation(operation[planning.RMDScheduleRequest, planning.RMDScheduleResult]("forecast", "compare-rmd-schedule", "Compare annual RMDs with and without dated Qualified Charitable Distributions using inline accounts or saved household accounts and scenarios.", "read"))
	registerOperation(operation[planning.SocialSecurityClaimingRequest, planning.SocialSecurityClaimingResult]("forecast", "compare-social-security-claiming", "Compare single-worker, one-earner, and two-earner married Social Security lifetime benefits, spousal/survivor income and discounted payments by claiming date using inline inputs or a saved scenario.", "read"))
	registerOperation(operation[planning.SeededSpendingRequest, planning.SeededSpendingResult]("forecast", "simulate-spending-paths", "Sample repeatable paired monthly real returns and measure unpaid retirement spending.", "none"))
	registerOperation(operation[planning.PathSeverityRequest, planning.PathSeverityResult]("forecast", "assess-spending-paths", "Compare funding and unpaid spending across equally weighted real return paths.", "none"))
	registerOperation(operation[planning.BacktestRequest, planning.BacktestSummary]("forecast", "backtest", "Test retirement spending against historical monthly real returns using typed USD inputs.", "none"))
	registerOperation(operation[planning.CalculateRequest, planning.CalculateResult]("forecast", "calculate", "Validate and run a named PlanFi specialist calculator offline.", "none"))
	registerOperation(operation[planning.InvestmentTargetRequest, planning.InvestmentTargetResult]("forecast", "investment-target", "Find the minimum monthly deposit for an investment goal.", "none"))
	registerOperation(operation[planning.ForecastReceipt, []planning.MonthBalance]("forecast", "replay-forecast", "Verify captured inputs and reproduce their monthly balances.", "none"))
	registerOperation(operation[planning.Plan, forecastValidation]("forecast", "validate-forecast", "Check a supplied plan and projection horizon without calculating balances.", "none"))
	registerOperationDispatcher(dispatchForecastOp)
}

func dispatchForecastOp(ctx context.Context, path, op string, raw []byte) (result any, failure error, handled bool) {
	switch op {
	case "forecast", "forecast-summary", "validate-forecast":
		document, requestedMonths, err := planwire.Unwrap(raw)
		if err != nil {
			return nil, locateForecastSyntax(raw, requestSource(ctx), err), true
		}
		months := 12
		if requestedMonths != nil {
			defer func() {
				if _, ok := planning.InputPointer(failure); ok {
					failure = contractjson.At("plan", failure)
				}
			}()
			months = *requestedMonths
		}
		if op == "validate-forecast" {
			var plan planning.Plan
			if err := json.Unmarshal(document, &plan); err != nil {
				return nil, err, true
			}
			return forecastValidation{Valid: true, Months: months, Notes: planning.ForecastNotes(plan)}, nil, true
		}
		rows, err := planning.ForecastDocument(ctx, document, months)
		if err == nil && op == "forecast-summary" {
			summary, sumErr := planning.SummarizeForecast(rows)
			return summary, sumErr, true
		}
		return rows, err, true
	case "compare-retirement-strategy":
		var q planning.RetirementStrategyRequest
		if err := json.Unmarshal(raw, &q); err != nil {
			return nil, contractjson.Invalid(err), true
		}
		if q.Scenario != "" {
			res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) {
				return h.CompareRetirementStrategy(ctx, q)
			})
			return res, err, true
		}
		res, err := planning.CompareRetirementStrategy(ctx, q)
		return res, err, true
	case "compare-inherited-ira":
		var q planning.InheritedIRARequest
		if err := json.Unmarshal(raw, &q); err != nil {
			return nil, contractjson.Invalid(err), true
		}
		if q.AccountID != "" {
			res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) {
				return h.CompareInheritedIRA(ctx, q)
			})
			return res, err, true
		}
		res, err := planning.CompareInheritedIRA(ctx, q)
		return res, err, true
	case "compare-rmd-schedule":
		var q planning.RMDScheduleRequest
		if err := json.Unmarshal(raw, &q); err != nil {
			return nil, contractjson.Invalid(err), true
		}
		if q.ScenarioID != "" || len(q.AccountIDs) > 0 || q.OwnerID != "" || q.IncludeSavedQCDs != nil {
			res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) {
				return h.CompareRMDSchedule(ctx, q)
			})
			return res, err, true
		}
		res, err := planning.CompareRMDSchedule(ctx, q)
		return res, err, true
	case "compare-529-funding":
		var q planning.Education529ComparisonRequest
		if err := json.Unmarshal(raw, &q); err != nil {
			return nil, contractjson.Invalid(err), true
		}
		if q.AccountID != "" {
			res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) {
				return h.Compare529Funding(ctx, q)
			})
			return res, err, true
		}
		res, err := planning.Compare529Funding(ctx, q)
		return res, err, true
	case "plan-529-superfunding":
		var q planning.Education529SuperfundingRequest
		if err := json.Unmarshal(raw, &q); err != nil {
			return nil, contractjson.Invalid(err), true
		}
		res, err := planning.Plan529Superfunding(ctx, q)
		return res, err, true
	case "compare-healthcare-bridge":
		var q planning.HealthcareBridgeRequest
		if err := json.Unmarshal(raw, &q); err != nil {
			return nil, contractjson.Invalid(err), true
		}
		if q.Scenario != "" {
			res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.CompareHealthcareBridge(ctx, q) })
			return res, err, true
		}
		res, err := planning.CompareHealthcareBridge(ctx, q)
		return res, err, true
	case "compare-hsa-strategy":
		var q planning.HSAStrategyComparisonRequest
		if err := json.Unmarshal(raw, &q); err != nil {
			return nil, contractjson.Invalid(err), true
		}
		if q.Scenario != "" || q.HSAAccountID != "" {
			res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.CompareHSAStrategy(ctx, q) })
			return res, err, true
		}
		res, err := planning.CompareHSAStrategy(ctx, q)
		return res, err, true
	case "compare-roth-conversions":
		var q planning.RothConversionComparisonRequest
		if err := json.Unmarshal(raw, &q); err != nil {
			return nil, contractjson.Invalid(err), true
		}
		if q.Scenario != "" {
			res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.CompareRothConversions(ctx, q) })
			return res, err, true
		}
		res, err := planning.CompareRothConversions(ctx, q)
		return res, err, true
	case "compare-social-security-claiming":
		var q planning.SocialSecurityClaimingRequest
		if err := json.Unmarshal(raw, &q); err != nil {
			return nil, contractjson.Invalid(err), true
		}
		if q.Scenario != "" {
			res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.CompareSocialSecurityClaiming(ctx, q) })
			return res, err, true
		}
		res, err := planning.CompareSocialSecurityClaiming(ctx, q)
		return res, err, true
	case "compare-plans":
		var q comparePlansRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := planning.ComparePlansWithOptions(ctx, q.Baseline, q.Alternative, q.Options)
		return res, err, true
	case "replay-forecast":
		var receipt planning.ForecastReceipt
		if err := json.Unmarshal(raw, &receipt); err != nil {
			if errors.Is(err, planning.ErrIncompatibleReceipt) {
				return nil, err, true
			}
			return nil, contractjson.Invalid(err), true
		}
		res, err := planning.ReplayForecast(ctx, receipt)
		return res, err, true
	case "simulate-spending-paths":
		var q planning.SeededSpendingRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := planning.SimulateSpendingPaths(ctx, q)
		return res, err, true
	case "assess-spending-paths":
		var q planning.PathSeverityRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := planning.AssessSpendingPaths(ctx, q)
		return res, err, true
	case "backtest":
		var q planning.BacktestRequest
		if err := json.Unmarshal(raw, &q); err != nil {
			return nil, contractjson.Invalid(err), true
		}
		res, err := planning.Backtest(ctx, q)
		return res, err, true
	case "calculate":
		var q planning.CalculateRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := planning.Calculate(ctx, q)
		return res, err, true
	case "investment-target":
		var q planning.InvestmentTargetRequest
		if err := json.Unmarshal(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := planning.InvestmentTarget(ctx, q)
		return res, err, true
	default:
		return nil, nil, false
	}
}
