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

func dispatchForecastOp(ctx context.Context, path, op, source string, raw []byte) (result any, failure error, handled bool) {
	switch op {
	case "forecast", "forecast-summary", "validate-forecast":
		document, requestedMonths, err := planwire.Unwrap(raw)
		if err != nil {
			return nil, locateForecastSyntax(raw, source, err), true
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
