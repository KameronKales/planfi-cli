package validation

import "fmt"

// Each month records the spouse's own eligibility and actual first-day HDHP
// coverage. If both qualify and either has family coverage, IRS treats both as
// having family coverage for that month.
func validateSpousalHSA(cfg map[string]any, path string) (map[string][12]string, error) {
	election, _ := cfg["spousalHsaAllocation"].(map[string]any)
	if election == nil {
		return nil, nil
	}
	field := path + ".spousalHsaAllocation"
	if election["year"] != float64(2026) || cfg["firstCalendarYear"] != float64(2026) {
		return nil, invalid(field+".year", "the spousal HSA allocation uses 2026 limits and requires a 2026 opening year")
	}
	spouses := election["spouses"].([]any)
	if len(spouses) != 2 {
		return nil, invalid(field+".spouses", "identify exactly two married spouses with separately owned HSAs")
	}
	hsaOwners := map[string]bool{}
	for _, raw := range cfg["accounts"].([]any) {
		account := raw.(map[string]any)
		if account["kind"] == "hsa" {
			hsaOwners[account["ownerId"].(string)] = true
		}
	}
	result := map[string][12]string{}
	for index, raw := range spouses {
		spouse := raw.(map[string]any)
		owner := spouse["ownerId"].(string)
		p := fmt.Sprintf("%s.spouses[%d]", field, index)
		if _, exists := result[owner]; exists || !hsaOwners[owner] {
			return nil, invalid(p+".ownerId", "use a distinct spouse with a named HSA in householdBenefits.accounts")
		}
		var months [12]string
		for i, item := range spouse["coverage"].([]any) {
			period := item.(map[string]any)
			start, end := int(period["startMonth"].(float64)), int(period["endMonth"].(float64))
			if start > end {
				return nil, invalid(fmt.Sprintf("%s.coverage[%d].endMonth", p, i), "end month must be on or after start month")
			}
			for m := start; m <= end; m++ {
				if months[m-1] != "" {
					return nil, invalid(fmt.Sprintf("%s.coverage[%d]", p, i), "coverage periods overlap in month %d", m)
				}
				months[m-1] = period["coverage"].(string)
			}
		}
		for i, state := range months {
			if state == "" {
				return nil, invalid(p+".coverage", "declare first-day coverage for month %d, including months of Medicare or other ineligibility", i+1)
			}
		}
		result[owner] = months
	}
	return result, nil
}

func checkHSACoverageSummary(account map[string]any, months [12]string, field string) error {
	eligible := 0
	for _, coverage := range months {
		if coverage == "self" || coverage == "family" {
			eligible++
			if legacy := account["hsaCoverage"]; legacy != nil && legacy != coverage {
				return invalid(field+".hsaCoverage", "omit the single coverage summary when the spouse's monthly coverage differs")
			}
		}
	}
	if legacy := account["eligibleMonths"]; legacy != nil && legacy.(float64) != float64(eligible) {
		return invalid(field+".eligibleMonths", "match the spouse's %d eligible months or omit the redundant summary", eligible)
	}
	return nil
}
