package validation

import (
	"fmt"
	"slices"
	"time"
)

// The election concerns a documented distribution in a living owner's personal
// Roth IRA. The household supplies the qualifying expense after other relief.
func validateRothExceptions(pool map[string]any, where string, firstYear int, roth map[string]string, order []any) error {
	items, _ := pool["exceptions"].([]any)
	priorHome, hasHome := pool["priorFirstHomeDistributions"].(float64)
	if (pool["penaltyException"] == "documented") != (len(items) > 0) {
		return invalid(where+".exceptions", "choose documented and supply at least one dated, qualified dollar amount, or choose none and omit exceptions")
	}
	if hasHome && priorHome > 10000 {
		return invalid(where+".priorFirstHomeDistributions", "the per-person lifetime maximum is $10,000 across all IRAs")
	}
	home := false
	seen := map[string]bool{}
	eventPrior := map[string]float64{}
	eventDates := map[string]string{}
	var emergencyYears []int
	for i, item := range items {
		e := item.(map[string]any)
		path := fmt.Sprintf("%s.exceptions[%d]", where, i)
		year, month := int(e["year"].(float64)), int(e["month"].(float64))
		code := e["code"].(string)
		if year < firstYear {
			return invalid(path+".year", "exception must fall in or after the forecast opening year")
		}
		account, hasAccount := e["accountId"].(string)
		if hasAccount && (roth[account] != pool["ownerId"] || !slices.ContainsFunc(order, func(s any) bool { return s.(map[string]any)["accountId"] == account })) {
			return invalid(path+".accountId", "select a Roth IRA in this owner's spending order")
		}
		if (code == "22" || code == "23") && !hasAccount {
			return invalid(path+".accountId", "identify the distributing IRA to calculate its balance limit")
		}
		if code == "22" && year != 2026 {
			return invalid(path+".year", "the reviewed indexed domestic-abuse limit covers 2026")
		}
		when := time.Date(year, time.Month(month), 1, 0, 0, 0, 0, time.UTC)
		date, hasDate := e["eventDate"].(string)
		requiresDate := code == "19" || code == "20" || code == "22"
		if hasDate != requiresDate {
			return invalid(path+".eventDate", "supply the birth, adoption, certification or abuse date for code 19, 20 or 22 only")
		}
		if hasDate {
			start, err := time.Parse(time.DateOnly, date)
			if err != nil || when.Before(start) || (code != "20" && !when.Before(start.AddDate(1, 0, 0))) {
				return invalid(path+".eventDate", "event must precede or coincide with the first-of-month draw; birth, adoption and abuse use a one-year window")
			}
		}
		id, hasID := e["eventId"].(string)
		prior, hasPrior := e["priorEventDistributions"].(float64)
		requiresHistory := code == "19" || code == "22"
		if hasID != requiresHistory || hasPrior != requiresHistory {
			return invalid(path, "supply eventId and priorEventDistributions, including explicit zero, for code 19 or 22 only")
		}
		if requiresHistory {
			key := code + "/" + id
			limit := 5000.
			if code == "22" {
				limit = 10500
				if global, known := eventPrior["22"]; known && global != prior {
					return invalid(path+".priorEventDistributions", "supply the owner’s total prior domestic-abuse distributions across plans consistently")
				}
				eventPrior["22"] = prior
			}
			p, existing := eventPrior[key]
			if prior > limit || existing && (p != prior || eventDates[key] != date) {
				return invalid(path+".priorEventDistributions", "supply one consistent event date and prior usage within the statutory limit")
			}
			eventPrior[key], eventDates[key] = prior, date
		}
		if code == "09" {
			home = true
		}
		key := fmt.Sprintf("%d/%d/%s/%s", year, month, code, id)
		if code == "22" {
			key = fmt.Sprintf("%d/%d/%s", year, month, code)
		}
		if seen[key] {
			return invalid(path, "combine this owner's expenses for the same code, event and month into one election")
		}
		seen[key] = true
		if code == "23" {
			for _, previous := range emergencyYears {
				if year >= previous-3 && year <= previous+3 {
					return invalid(path+".year", "only one emergency distribution per year; another in the next three years requires repayments or new contributions outside this model")
				}
			}
			emergencyYears = append(emergencyYears, year)
		}
	}
	if home != hasHome {
		return invalid(where+".priorFirstHomeDistributions", "code 09 requires total lifetime first-home distributions across all IRAs, including explicit zero; omit otherwise")
	}
	return nil
}
