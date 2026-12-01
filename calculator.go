package engine

import (
	"encoding/json"
	"maps"

	"github.com/KameronKales/planfi-cli/internal/planwire"
	"github.com/KameronKales/planfi-cli/internal/specialist"
	"github.com/KameronKales/planfi-cli/internal/validation"
)

// Calculate validates the caller's JSON before applying declared defaults
// and dispatching to the financial calculation.
func (h History) Calculate(name string, raw json.RawMessage) (any, error) {
	enteredSalary := false
	raw, err := planwire.CalculatorPlan(name, raw, func(plan []byte) (json.RawMessage, error) {
		numeric, err := planwire.ToEngine(plan)
		if err != nil {
			return nil, err
		}
		var fields struct {
			AnnualSalary json.RawMessage `json:"annualSalary"`
		}
		if err := json.Unmarshal(plan, &fields); err != nil {
			return nil, err
		}
		enteredSalary = fields.AnnualSalary != nil
		return numeric, nil
	})
	if err != nil {
		return nil, err
	}
	rules := specialist.TaxRulesInfo()
	normalized, err := validation.ParseCalculator(name, raw, rules.SupportedTaxYears)
	if err != nil {
		return nil, err
	}
	switch name {
	case "mortgage-prepay":
		var input MortgageInput
		if err := json.Unmarshal(raw, &input); err != nil {
			return nil, err
		}
		return MortgagePrepay(input), nil
	case "debt-payoff":
		var input DebtPayoffInput
		if err := json.Unmarshal(raw, &input); err != nil {
			return nil, err
		}
		return DebtPayoff(input), nil
	default:
		result, err := specialist.CalculateWithMarket(name, normalized, h.SpecialistMarket(), enteredSalary)
		if err != nil {
			return nil, err
		}
		meta := calculatorRuleMetadata(name, normalized.(map[string]any), rules)
		if len(meta) > 0 {
			object := result.(map[string]any)
			if existing, ok := object["meta"].(map[string]any); ok {
				maps.Copy(existing, meta)
			} else {
				object["meta"] = meta
			}
		}
		return result, nil
	}
}

// The state bracket estimates and healthcare assumptions are independent of
// the reviewed federal tax year. Composite results can use both data sources.
func calculatorRuleMetadata(name string, input map[string]any, rules specialist.RuleInfo) map[string]any {
	meta := map[string]any{}
	field := validation.CalculatorTaxYearField(name)
	fixedFederal := name == "rent-vs-buy" || name == "disability-income" || name == "comprehensive-plan" || name == "goal-solver"
	if field != "" || fixedFederal {
		year := rules.DefaultTaxYear
		if v, supplied := input[field].(float64); supplied {
			year = int(v)
		}
		meta["tax_year"] = year
		meta["rules_version"] = rules.RulesVersion
	}
	switch name {
	case "state-tax", "multi-state-tax", "relocation", "cash-flow", "comprehensive-plan", "goal-solver":
		meta["state_rules_version"] = "state-estimates-v1"
	}
	switch name {
	case "state-tax":
		meta["year_basis"] = "fixed_schedule"
	case "social-security-optimizer":
		meta["year_basis"] = "eligibility_year"
		meta["rules_version"] = "social-security-estimates-v1"
	case "healthcare-calculator":
		meta["year_basis"] = "mixed_schedule"
		meta["rules_version"] = "healthcare-estimates-v1"
	}
	return meta
}
