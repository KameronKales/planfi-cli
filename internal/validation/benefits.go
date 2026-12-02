package validation

import "fmt"

// Resolve ownership on the normalized copy. Portable input keeps the caller's
// supplied fields; repeats and saved forecasts resolve against the same plan.
func resolveBenefitOwners(plan map[string]any, path string) error {
	earners, _ := plan["earners"].([]any)
	if income, ok := plan["guaranteedIncome"].(map[string]any); ok {
		owner, assigned := income["earnerIndex"].(float64)
		if survivor, ok := income["survivorEarnerIndex"].(float64); ok {
			if income["mode"] != "pension" || !assigned || survivor == owner || survivor >= float64(len(earners)) {
				return invalid(childPath(path, "guaranteedIncome.survivorEarnerIndex"), "identify a different household earner as the survivor of an assigned pension")
			}
		} else if assigned && income["mode"] == "pension" && income["survivorPct"].(float64) > 0 {
			return invalid(childPath(path, "guaranteedIncome.survivorEarnerIndex"), "identify the survivor for the elected pension percentage")
		}
		if assigned && owner >= float64(len(earners)) {
			return invalid(childPath(path, "guaranteedIncome.earnerIndex"), "does not identify an earner in this plan")
		}
	}
	events, _ := plan["lifeEvents"].([]any)
	for i, raw := range events {
		event := raw.(map[string]any)
		params, _ := event["parameters"].(map[string]any)
		if e, ok := params["ssSurvivorElection"].(map[string]any); ok {
			field := childPath(path, fmt.Sprintf("lifeEvents[%d].parameters.ssSurvivorElection", i))
			index := e["earnerIndex"].(float64)
			owner := event["earnerIndex"].(float64)
			if event["type"] != "earner_death" || owner < 0 || owner != float64(int(owner)) || owner >= float64(len(earners)) || owner == index || index >= float64(len(earners)) {
				return invalid(field+".earnerIndex", "identify a living recipient distinct from the modeled deceased earner")
			}
			if _, both := params["ssSurvivorAnnualBenefit"]; both {
				return invalid(field, "choose the full entitlement or the annual supplement")
			}
		}
	}
	benefits, _ := plan["socialSecurity"].([]any)
	for i, item := range benefits {
		b := item.(map[string]any)
		field := fmt.Sprintf("%s[%d]", childPath(path, "socialSecurity"), i)
		if claim, ok := b["claimAge"].(float64); ok && b["startAge"].(float64) < claim {
			return invalid(field+".startAge", "payments cannot start before the specified claimAge")
		}
		if owner, ok := b["earnerIndex"].(float64); ok {
			if owner >= float64(len(earners)) {
				return invalid(field+".earnerIndex", "does not identify an earner in this plan")
			}
			continue
		}
		if len(earners) == 0 {
			continue
		}
		owner := -1
		if len(earners) == 1 {
			owner = 0
		} else if name, ok := b["name"].(string); ok && name != "" {
			for j, item := range earners {
				if item.(map[string]any)["name"] == name {
					if owner >= 0 {
						return invalid(field+".earnerIndex", "duplicate earner names; supply earnerIndex")
					}
					owner = j
				}
			}
		}
		if owner < 0 && len(earners) == 2 {
			if spouse, ok := b["isSpouse"].(bool); ok {
				owner = 0
				if spouse {
					owner = 1
				}
			}
		}
		if owner < 0 {
			return invalid(field+".earnerIndex", "identify the benefit owner by earnerIndex or a unique matching earner name")
		}
		b["earnerIndex"] = float64(owner)
	}
	return nil
}
