package engine

import (
	"encoding/json"
	"fmt"

	"github.com/KameronKales/planfi-cli/internal/specialist"
)

// RoutineNames lists the standalone calculations used by the planner UI.
func RoutineNames() []string { return specialist.RoutineNames() }

// Routine evaluates a financial routine against a JSON array of positional arguments.
func Routine(name string, raw json.RawMessage, history History) (any, error) {
	var args []any
	if err := json.Unmarshal(raw, &args); err != nil {
		return nil, fmt.Errorf("routine arguments: %w", err)
	}
	if args == nil {
		return nil, fmt.Errorf("routine arguments must be an array")
	}
	return specialist.Routine(name, args, history.SpecialistMarket())
}
