package validation

import (
	"fmt"
	"strings"
)

// Every profile represents a separate insured person's death. A shared loan can
// therefore be selected under either person, but only once in each estimate.
func validateSurvivorPayoffs(plan map[string]any, path string) error {
	needs, _ := plan["insuranceNeeds"].(map[string]any)
	profiles, _ := needs["earners"].([]any)
	earners, _ := plan["earners"].([]any)
	debts, _ := plan["debts"].([]any)
	properties, _ := plan["realEstate"].([]any)
	for i, profile := range profiles {
		config := profile.(map[string]any)
		names, _ := config["debtPayoffs"].([]any)
		if len(names) == 0 {
			continue
		}
		field := childPath(path, fmt.Sprintf("insuranceNeeds.earners[%d].debtPayoffs", i))
		if i >= max(1, len(earners)) {
			return invalid(field, "select payoffs for an insured earner in the plan")
		}
		seen := make(map[string]bool, len(names))
		for j, item := range names {
			name := item.(string)
			at := fmt.Sprintf("%s[%d]", field, j)
			if strings.TrimSpace(name) == "" || seen[name] {
				return invalid(at, "select each named debt once")
			}
			seen[name] = true
			match := 0
			for _, debt := range debts {
				if debt.(map[string]any)["name"] == name {
					match++
				}
			}
			if match != 1 {
				return invalid(at, "choose a unique, exact name from plan.debts")
			}
			if config["mortgagePayoffShare"].(float64) > 0 {
				for _, property := range properties {
					p := property.(map[string]any)
					if mortgage, ok := p["mortgage"].(map[string]any); ok && p["name"] == name && mortgage["principal"].(float64) > 0 {
						return invalid(at, "this name also identifies a property mortgage in the payoff; identify distinct obligations separately")
					}
				}
			}
		}
	}
	return nil
}
