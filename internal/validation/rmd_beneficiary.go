package validation

import (
	"strings"
	"time"
)

func validateRMDBeneficiary(account map[string]any, firstYear int, path string) error {
	b, ok := account["beneficiary"].(map[string]any)
	if !ok {
		return nil
	}
	field := childPath(path, "beneficiary")
	if b["designation"] == "not_sole_spouse" {
		for _, k := range []string{"spouseId", "spouseBirthDate", "throughYear"} {
			if b[k] != nil {
				return invalid(childPath(field, k), "remove this field for a not_sole_spouse designation")
			}
		}
		return nil
	}
	owner, _ := account["ownerId"].(string)
	if owner == "" || strings.TrimSpace(owner) != owner {
		return invalid(childPath(path, "ownerId"), "supply a nonblank owner ID without surrounding spaces for a sole spouse designation")
	}
	spouse, _ := b["spouseId"].(string)
	if spouse == "" || strings.TrimSpace(spouse) != spouse || spouse == owner {
		return invalid(childPath(field, "spouseId"), "supply a different, nonblank spouse ID without surrounding spaces")
	}
	date, _ := b["spouseBirthDate"].(string)
	birth, err := time.Parse(time.DateOnly, date)
	if err != nil || birth.Year() < 1 || birth.Year() > firstYear {
		return invalid(childPath(field, "spouseBirthDate"), "supply a valid YYYY-MM-DD birth date on or before the determination year")
	}
	if through, ok := b["throughYear"].(float64); ok && int(through) < firstYear {
		return invalid(childPath(field, "throughYear"), "the last eligible year must be on or after the first determination year")
	}
	return nil
}

// Death of the spouse keeps the existing designation effective for that year.
// The caller may specify an earlier end for a separate designation change.
func validateRMDEvents(account, plan map[string]any, firstYear int, path string) error {
	b, ok := account["beneficiary"].(map[string]any)
	if !ok || b["designation"] != "sole_spouse" {
		return nil
	}
	earners, _ := plan["earners"].([]any)
	events, _ := plan["lifeEvents"].([]any)
	for i, item := range events {
		e := item.(map[string]any)
		if e["type"] != "earner_death" {
			continue
		}
		index := e["earnerIndex"].(float64)
		if index < 0 || index != float64(int(index)) || int(index) >= len(earners) {
			return invalid(path+".beneficiary", "identify the person in lifeEvents[%d] before applying a living-owner designation", i)
		}
		person := earners[int(index)].(map[string]any)
		if person["id"] == account["ownerId"] || person["name"] == account["ownerId"] || (account["sourceEarnerId"] != nil && person["id"] == account["sourceEarnerId"]) {
			return invalid(path+".beneficiary", "lifeEvents[%d] models the owner's death; inherited accounts are outside this living-owner projection", i)
		}
		if person["id"] != b["spouseId"] && person["name"] != b["spouseId"] {
			continue
		}
		year := firstYear + int(e["year"].(float64))
		if until, ok := b["throughYear"].(float64); !ok || int(until) > year {
			return invalid(path+".beneficiary.throughYear", "enter the spouse's year of death (%d), or an earlier last eligible year for a separate designation change", year)
		}
	}
	return nil
}
