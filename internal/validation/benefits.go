package validation

import (
	"errors"
	"fmt"
)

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
	var names []string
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
		if names == nil {
			names = make([]string, len(earners))
			for j, earner := range earners {
				names[j], _ = earner.(map[string]any)["name"].(string)
			}
		}
		name, _ := b["name"].(string)
		var isSpouse *bool
		if spouse, ok := b["isSpouse"].(bool); ok {
			isSpouse = &spouse
		}
		owner, err := ImplicitBenefitOwner(names, name, isSpouse)
		if err != nil {
			return invalid(field+".earnerIndex", "%s", err)
		}
		b["earnerIndex"] = float64(owner)
	}
	return nil
}

// ImplicitBenefitOwner identifies the forecast recipient when a benefit omits earnerIndex.
func ImplicitBenefitOwner(earnerNames []string, benefitName string, isSpouse *bool) (int, error) {
	if len(earnerNames) == 1 {
		return 0, nil
	}
	owner := -1
	if benefitName != "" {
		for i, name := range earnerNames {
			if name == benefitName {
				if owner >= 0 {
					return -1, errors.New("duplicate earner names; supply earnerIndex")
				}
				owner = i
			}
		}
	}
	if owner >= 0 {
		return owner, nil
	}
	if len(earnerNames) == 2 && isSpouse != nil {
		if *isSpouse {
			return 1, nil
		}
		return 0, nil
	}
	return -1, errors.New("identify the benefit owner by earnerIndex or a unique matching earner name")
}
