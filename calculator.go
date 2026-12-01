package engine

import (
	"encoding/json"

	"github.com/KameronKales/planfi-cli/internal/planwire"
	"github.com/KameronKales/planfi-cli/internal/specialist"
	"github.com/KameronKales/planfi-cli/internal/validation"
)

// Calculate validates the caller's JSON before applying declared defaults
// and dispatching to the financial calculation.
func (h History) Calculate(name string, raw json.RawMessage) (any, error) {
	raw, err := planwire.CalculatorPlan(name, raw, planwire.ToEngine)
	if err != nil {
		return nil, err
	}
	normalized, err := validation.Parse(name, raw)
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
		return specialist.CalculateWithMarket(name, normalized, h.SpecialistMarket())
	}
}
