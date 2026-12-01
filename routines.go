package engine

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/KameronKales/planfi-cli/internal/planwire"
	"github.com/KameronKales/planfi-cli/internal/specialist"
)

// RoutineNames lists the standalone calculations used by the planner UI.
func RoutineNames() []string { return specialist.RoutineNames() }

func evaluateRoutine(name string, raw json.RawMessage, history History, enteredSalary bool) (any, error) {
	var args []any
	if err := json.Unmarshal(raw, &args); err != nil {
		return nil, fmt.Errorf("routine arguments: %w", err)
	}
	if args == nil {
		return nil, fmt.Errorf("routine arguments must be an array")
	}
	return specialist.Routine(name, args, history.SpecialistMarket(), enteredSalary)
}

// Routine arguments have their own positional schemas. These positions accept
// an Invest plan; several also support small standalone objects (e.g. age alone).
var routinePlanArgument = map[string]int{
	"cash-flow.planCashFlowArgs":                               0,
	"concentration-calculator.analyzeConcentration":            1,
	"education-account.projectPlanEducation":                   0,
	"estate-tax-calculator.analyzeEstateExposure":              0,
	"household-calculations.getEffectiveAge":                   0,
	"household-calculations.getEffectiveAnnualSalary":          0,
	"household-calculations.getEffectiveRetirementAge":         0,
	"household-calculations.usesFamilyPlanning":                0,
	"insights/calculations.computeDerivedMetrics":              1,
	"plan-chat/home-purchase.evaluateHomePurchase":             0,
	"retirement-account-defaults.retirementAccountDefaults":    0,
	"retirement-account-defaults.savedTraditionalOwners":       0,
	"smart-defaults.householdGrossIncome":                      0,
	"social-security-optimizer.optimizeClaiming":               0,
	"survivor-stress-test.runSurvivorStressTest":               0,
	"tax-advantaged-calculations.householdAnnualContributions": 0,
	"tax-advantaged-calculations.householdContributionSources": 0,
	"tax-advantaged-calculations.scaleInvestmentContributions": 0,
}

// Routine evaluates positional JSON arguments, converting complete Invest plans at the boundary.
func Routine(name string, raw json.RawMessage, h History) (any, error) {
	index, planArgument := routinePlanArgument[name]
	impactContext := strings.HasPrefix(name, "insights/impact-calculator.") && strings.HasSuffix(name, "Impact")
	if !planArgument && !impactContext {
		return evaluateRoutine(name, raw, h, false)
	}
	var args []json.RawMessage
	if err := json.Unmarshal(raw, &args); err != nil {
		return nil, err
	}
	if len(args) <= index {
		return evaluateRoutine(name, raw, h, false)
	}
	plan := args[index]
	var context map[string]json.RawMessage
	if impactContext {
		if err := json.Unmarshal(plan, &context); err != nil {
			return nil, err
		}
		plan = context["input"]
	}
	var shape struct{ Stocks, Years, AnnualSalary json.RawMessage }
	if len(plan) == 0 || json.Unmarshal(plan, &shape) != nil || shape.Stocks == nil || shape.Years == nil {
		return evaluateRoutine(name, raw, h, false)
	}
	doc, err := planwire.ToEngine(plan)
	if err != nil {
		return nil, err
	}
	if impactContext {
		context["input"] = doc
		doc, err = json.Marshal(context)
		if err != nil {
			return nil, err
		}
	}
	args[index] = doc
	raw, err = json.Marshal(args)
	if err != nil {
		return nil, err
	}
	result, err := evaluateRoutine(name, raw, h, shape.AnnualSalary != nil)
	if err != nil || name != "tax-advantaged-calculations.scaleInvestmentContributions" {
		return result, err
	}
	changed, err := json.Marshal(result)
	if err != nil {
		return nil, err
	}
	return planwire.FromEngine(changed)
}
