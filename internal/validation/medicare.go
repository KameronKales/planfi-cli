package validation

import (
	"fmt"
	"strings"
	"time"
)

func validateMedicareSurcharges(rmd map[string]any, path string, allowFinancialOmission bool) error {
	cfg, _ := rmd["medicareSurcharges"].(map[string]any)
	if cfg == nil {
		if len(rmd["accounts"].([]any)) == 0 && rmd["marketplaceCoverage"] == nil && rmd["retirementEarningsTest"] == nil {
			return invalid(path+".accounts", "supply at least one traditional account or elect Medicare surcharge, Marketplace coverage or retirement earnings-test modeling")
		}
		return nil
	}
	path += ".medicareSurcharges"
	first := int(rmd["firstCalendarYear"].(float64))
	seen := map[int]bool{}
	for _, key := range []string{"historicalIncome", "additionalIncome"} {
		rows, _ := cfg[key].([]any)
		for i, raw := range rows {
			year := int(raw.(map[string]any)["incomeYear"].(float64))
			if seen[year] || (key == "historicalIncome" && (year < first-2 || year >= first)) || (key == "additionalIncome" && year < first) {
				return invalid(fmt.Sprintf("%s.%s[%d].incomeYear", path, key, i), "use unique years, historical MAGI in the two years before the forecast, and additional MAGI in modeled years")
			}
			seen[year] = true
		}
	}
	people := cfg["people"].([]any)
	if len(people) == 0 {
		return invalid(path+".people", "identify at least one Medicare beneficiary")
	}
	ids := map[string]bool{}
	for i, raw := range people {
		p := raw.(map[string]any)
		field := fmt.Sprintf("%s.people[%d]", path, i)
		id := p["personId"].(string)
		if strings.TrimSpace(id) != id || ids[id] {
			return invalid(field+".personId", "supply a distinct beneficiary ID without surrounding whitespace")
		}
		ids[id] = true
		for _, part := range []string{"partB", "partD"} {
			window, _ := p[part].(map[string]any)
			if window == nil {
				continue
			}
			start, err := time.Parse("2006-01", window["startMonth"].(string))
			if err != nil || start.Year() < first || start.Year() > 2100 {
				return invalid(field+"."+part+".startMonth", "use YYYY-MM within the modeled calendar years")
			}
			end, err := time.Parse("2006-01", window["endMonth"].(string))
			if err != nil || end.Before(start) || end.Year() > 2100 {
				return invalid(field+"."+part+".endMonth", "use YYYY-MM on or after the first covered month, through 2100")
			}
			if !allowFinancialOmission {
				for year := start.Year(); year <= end.Year(); year++ {
					if year > 2027 && cfg["futureTable"] != "freeze_2027" {
						return invalid(path+".futureTable", "the bundled Medicare premium tables cover 2026 and 2027; elect freeze_2027 for coverage in %d", year)
					}
					if year-2 < first && !seen[year-2] {
						return invalid(path+".historicalIncome", "provide actual household MAGI and filing status for %d to price %d coverage", year-2, year)
					}
				}
			}
		}
	}
	return nil
}
