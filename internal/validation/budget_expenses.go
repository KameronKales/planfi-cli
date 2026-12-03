package validation

import (
	"fmt"
	"time"
)

// A live election is household-specific. A frozen schedule can be replayed without a store.
func validateBudgetExpenses(plan map[string]any, path string) error {
	links, live := plan["budgetExpenseLinks"].(map[string]any)
	schedule, frozen := plan["budgetExpenseSchedule"].(map[string]any)
	if !live && !frozen {
		return nil
	}
	if live && frozen {
		return invalid(path, "use live Budget expense links or a frozen schedule, not both")
	}
	key, cfg, list := "budgetExpenseLinks", links, "entries"
	if frozen {
		key, cfg, list = "budgetExpenseSchedule", schedule, "bills"
	}
	path = childPath(path, key)
	first, err := time.Parse("2006-01", cfg["firstMonth"].(string))
	if err != nil || first.Year() < 1900 || first.Year() > 2199 {
		return invalid(path+".firstMonth", "use a forecast starting month YYYY-MM from 1900 through 2199")
	}
	for _, panel := range []string{"householdRmd", "householdBenefits"} {
		if p, ok := plan[panel].(map[string]any); ok && p["firstCalendarYear"] != nil && (first.Month() != time.January || int(p["firstCalendarYear"].(float64)) != first.Year()) {
			return invalid(path+".firstMonth", "align Budget expenses with January of the modeled household tax year")
		}
	}
	rows := cfg[list].([]any)
	if len(rows) == 0 {
		return invalid(path+"."+list, "select at least one recurring expense")
	}
	type window struct{ lo, hi string }
	seen := map[string][]window{}
	for i, item := range rows {
		row := item.(map[string]any)
		p := fmt.Sprintf("%s.%s[%d]", path, list, i)
		id, lo, hi := row["entryId"].(string), row["fromDate"].(string), row["throughDate"].(string)
		from, e1 := time.Parse(time.DateOnly, lo)
		through, e2 := time.Parse(time.DateOnly, hi)
		if id == "" || e1 != nil || e2 != nil || from.Before(first) || through.Before(from) || through.Year() > 2199 {
			return invalid(p, "supply an entry ID and inclusive dates on or after the first forecast month")
		}
		for _, w := range seen[id] {
			if lo <= w.hi && hi >= w.lo {
				return invalid(p, "overlapping elections for the same Budget entry")
			}
		}
		seen[id] = append(seen[id], window{lo, hi})
		if frozen {
			if row["revision"] == "" || row["name"] == "" {
				return invalid(p, "frozen bills require the source name and revision")
			}
			for j, payment := range row["occurrences"].([]any) {
				day := payment.(map[string]any)["date"].(string)
				if _, err := time.Parse(time.DateOnly, day); err != nil || day < lo || day > hi {
					return invalid(fmt.Sprintf("%s.occurrences[%d].date", p, j), "occurrence falls outside the selected interval")
				}
			}
		}
	}
	return nil
}
