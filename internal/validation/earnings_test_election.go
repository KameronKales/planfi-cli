package validation

import (
	"math"
	"time"
)

func validateEarningsTest(rmd, plan map[string]any, path string) error {
	cfg, _ := rmd["retirementEarningsTest"].(map[string]any)
	if cfg == nil {
		return nil
	}
	path += ".retirementEarningsTest"
	if cfg["year"] != float64(2026) || rmd["firstCalendarYear"] != cfg["year"] {
		return invalid(path+".year", "use 2026 and firstCalendarYear 2026 for the published earnings limits")
	}
	if cfg["benefitBasis"] != "gross_entitlement" {
		return invalid(path+".benefitBasis", "omit the earnings-test election for a monthly benefit already adjusted for work")
	}
	if cfg["claimStatus"] != "prior_entitlement_no_grace_months" {
		return invalid(path+".claimStatus", "the special monthly retirement rule is outside this annual-test projection; supply estimated benefits paid without this election")
	}
	months, specified := cfg["monthlyCountableEarnings"].([]any)
	if (cfg["earningsSource"] == "monthly_countable_earnings" && len(months) != 12) || (cfg["earningsSource"] == "modeled_payroll" && specified) {
		return invalid(path+".monthlyCountableEarnings", "supply all twelve months of this worker's wages and net self-employment earnings only with monthly_countable_earnings")
	}
	people, _ := plan["earners"].([]any)
	idx := cfg["earnerIndex"].(float64)
	if idx != math.Trunc(idx) || idx < 0 || idx >= float64(len(people)) {
		return invalid(path+".earnerIndex", "identify a modeled worker who owns a retirement benefit")
	}
	age := people[int(idx)].(map[string]any)["age"].(float64)
	birth, err := time.Parse(time.DateOnly, cfg["birthDate"].(string))
	ageReached := 2026 - float64(birth.Year())
	if err != nil || age > ageReached || age < ageReached-1 {
		return invalid(path+".birthDate", "provide an ISO date of birth consistent with the selected worker's modeled age")
	}
	matches := 0
	benefits, _ := plan["socialSecurity"].([]any)
	for _, raw := range benefits {
		b := raw.(map[string]any)
		if b["isSpouse"] == true {
			return invalid(path, "auxiliary benefit withholding is outside the worker-only annual test")
		}
		if b["earnerIndex"] == nil {
			return invalid(path+".earnerIndex", "assign each Social Security benefit to its earnerIndex when electing a worker-specific test")
		}
		if b["earnerIndex"] != idx {
			continue
		}
		matches++
		history, _ := b["earningsHistory"].([]any)
		start := b["startAge"].(float64)
		claimMonth := time.Date(birth.Year(), birth.Month(), 1, 0, 0, 0, 0, time.UTC).AddDate(0, int(math.Round(12*start)), 0)
		if start == 62 && birth.Day() > 2 {
			claimMonth = claimMonth.AddDate(0, 1, 0)
		}
		if start < 62 || start > age || claimMonth.Year() >= 2026 || len(history) > 0 {
			return invalid(path+".claimStatus", "supply this worker's previously claimed fixed monthly gross entitlement with a startAge already reached before the election year")
		}
	}
	if matches != 1 {
		return invalid(path+".earnerIndex", "link exactly one own retirement benefit to the elected worker using socialSecurity[].earnerIndex")
	}
	events, _ := plan["lifeEvents"].([]any)
	for _, raw := range events {
		e := raw.(map[string]any)
		when := e["year"].(float64)
		if cfg["earningsSource"] == "modeled_payroll" && e["earnerIndex"] == idx && when > 0 && when < 1 {
			switch e["type"] {
			case "earner_disability", "quit_job", "part_time", "career_break", "return_to_work", "salary_change":
				return invalid(path+".earningsSource", "supply monthly_countable_earnings for a midyear pay change")
			}
		}
		if e["type"] == "earner_death" && e["year"].(float64) < 1 {
			return invalid(path, "a death in the election year requires separate survivor and benefit withholding estimates")
		}
	}
	funding, _ := rmd["incomeTaxFunding"].(map[string]any)
	overrides, _ := rmd["annualTaxAssumptions"].([]any)
	for _, raw := range overrides {
		y := raw.(map[string]any)
		if f, ok := y["incomeTaxFunding"].(map[string]any); ok && y["year"] == cfg["year"] {
			funding = f
		}
	}
	if funding["socialSecurityTax"] == nil {
		return invalid(path, "elect incomeTaxFunding.socialSecurityTax for the election year to post benefits paid to cash and federal tax")
	}
	return nil
}
