package validation

import (
	"math"
	"time"
)

func validate529Rollover(raw, parsed map[string]any, path string) error {
	opened, hasOpen := parsed["accountOpenedOn"].(string)
	first, hasFirst := parsed["firstTransferDate"].(string)
	if hasOpen && !hasFirst {
		return invalid(childPath(path, "firstTransferDate"), "provide the first transfer date with the 529 opening date")
	}
	if hasFirst && !hasOpen {
		return invalid(childPath(path, "accountOpenedOn"), "provide the opening date with the first transfer date")
	}
	if hasOpen {
		start, err := time.Parse(time.DateOnly, opened)
		if err != nil {
			return invalid(childPath(path, "accountOpenedOn"), "expected a YYYY-MM-DD opening date")
		}
		when, err := time.Parse(time.DateOnly, first)
		year, stated := parsed["taxYear"].(float64)
		if !stated {
			year = 2026
		}
		if err != nil || when.Before(start) || when.Year() != int(year) {
			return invalid(childPath(path, "firstTransferDate"), "use a date on or after opening in the selected tax year")
		}
		age := when.Year() - start.Year()
		if when.Before(start.AddDate(age, 0, 0)) {
			age--
		}
		if supplied, ok := raw["accountOpenYears"].(float64); ok && math.Floor(supplied) != float64(age) {
			return invalid(childPath(path, "accountOpenYears"), "account age disagrees with the opening and transfer dates")
		}
		parsed["accountOpenYears"] = float64(age)
	}

	prior, _ := parsed["priorLifetimeRollovers"].(float64)
	thisYear, _ := parsed["priorRolloversThisYear"].(float64)
	if prior > 35000 {
		return invalid(childPath(path, "priorLifetimeRollovers"), "qualified prior 529 rollovers must not exceed the beneficiary's $35,000 lifetime cap")
	}
	if thisYear > prior {
		return invalid(childPath(path, "priorRolloversThisYear"), "current-year prior transfers must be included in priorLifetimeRollovers")
	}
	earnings, _ := parsed["recentContributionEarnings5yr"].(float64)
	recent, _ := parsed["recentContributions5yr"].(float64)
	if earnings < -recent {
		return invalid(childPath(path, "recentContributionEarnings5yr"), "recent contributions plus their earnings cannot be negative")
	}
	return nil
}
