package planwire

import (
	"bytes"
	"encoding/json"
	"fmt"
)

// Calculators whose schema is, or contains, a full Invest plan. Other
// calculators retain their own input units and shapes.
var calculatorPlanFields = map[string]string{
	"NetWorthInputSchema":          "",
	"insurance-needs":              "",
	"protection-estate-calculator": "",
	"comprehensive-plan":           "model",
	"goal-solver":                  "input",
}

// HasCalculatorPlan reports whether the named schema contains a full Invest plan.
func HasCalculatorPlan(name string) bool {
	_, ok := calculatorPlanFields[name]
	return ok
}

// CalculatorPlan transforms just the embedded plan and retains specialist options.
func CalculatorPlan(name string, raw json.RawMessage, convert func([]byte) (json.RawMessage, error)) (json.RawMessage, error) {
	field, containsPlan := calculatorPlanFields[name]
	if !containsPlan {
		return raw, nil
	}
	if field == "" {
		return convert(raw)
	}
	// Read keys before decoding the wrapper into a map so a repeated plan or
	// option cannot silently replace an earlier JSON member.
	if _, err := readValue(json.NewDecoder(bytes.NewReader(raw)), 0); err != nil {
		return nil, err
	}
	var document map[string]json.RawMessage
	if err := json.Unmarshal(raw, &document); err != nil {
		return nil, err
	}
	plan, err := convert(document[field])
	if err != nil {
		return nil, fmt.Errorf("%s: %w", field, err)
	}
	document[field] = plan
	return json.Marshal(document)
}
