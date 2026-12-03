package validation

import (
	"math"
	"time"

	"github.com/KameronKales/planfi-cli/internal/retirement"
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
	grace := cfg["claimStatus"] == "initial_grace_year"
	if !grace && cfg["claimStatus"] != "prior_entitlement_no_grace_months" {
		return invalid(path+".claimStatus", "select initial_grace_year for this worker’s first grace year, or supply benefits paid for another special monthly rule")
	}
	months, specified := cfg["monthlyCountableEarnings"].([]any)
	work, hasWork := cfg["monthlyWork"].([]any)
	if grace != (cfg["earningsSource"] == "monthly_grace_year_work") {
		return invalid(path+".earningsSource", "use monthly_grace_year_work with initial_grace_year")
	}
	if grace && (len(work) != 12 || specified) || !grace && hasWork {
		return invalid(path+".monthlyWork", "supply exactly twelve wage, net self-employment and substantial-service records only with initial_grace_year, without a duplicate monthlyCountableEarnings record")
	}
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
		claimMonth := retirement.RetirementEntitlementMonth(birth, start)
		if adjustment, ok := cfg["reductionFactorAdjustment"].(map[string]any); ok {
			if err := validateReductionFactor(adjustment, path+".reductionFactorAdjustment", birth, claimMonth, start, b["monthlyAmount"].(float64)); err != nil {
				return err
			}
		}
		if grace {
			fra := retirement.FullRetirementMonth(birth)
			if fra.Format("2006-01") <= "2026-01" || !claimMonth.Before(fra) {
				return invalid(path+".claimStatus", "the initial grace year requires entitlement before the full retirement age month during the 2026 earnings test")
			}
			if start < 62 || claimMonth.Year() > 2026 || math.Abs(12*start-math.Round(12*start)) > 1e-7 || len(history) > 0 {
				return invalid(path+".claimStatus", "supply a fixed monthly retirement benefit whose claiming age identifies an entitlement month on or before December 2026")
			}
		} else if start < 62 || start > age || claimMonth.Year() >= 2026 || len(history) > 0 {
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

func validateReductionFactor(cfg map[string]any, path string, birth, claim time.Time, start, award float64) error {
	fra := retirement.FullRetirementMonth(birth)
	original := retirement.MonthsBetween(claim, fra)
	if fra.Year() < 2026 || original < 1 || original > 60 || math.Abs(start*12-math.Round(start*12)) > 1e-7 {
		return invalid(path, "supply a worker's own early retirement award with a whole-month claiming age and FRA in or after 2026")
	}
	piaCents := int64(math.Round(cfg["primaryInsuranceAmount"].(float64) * 100))
	if piaCents%10 != 0 || award != float64(retirement.ReducedRetirementDollars(piaCents, original)) {
		return invalid(path+".primaryInsuranceAmount", "supply the dime-rounded current PIA whose original claim-to-FRA reduction gives the worker's stated whole-dollar monthly award, before premiums, taxes and work deductions")
	}
	jan := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	if cfg["priorCreditingMonths"].(float64) > float64(max(0, retirement.MonthsBetween(claim, jan))) {
		return invalid(path+".priorCreditingMonths", "credits cannot exceed months of entitlement before January 2026")
	}
	if cfg["post2026CreditingMonths"].(float64) > float64(max(0, retirement.MonthsBetween(jan.AddDate(1, 0, 0), fra))) {
		return invalid(path+".post2026CreditingMonths", "enter only crediting months between the end of the modeled earnings-test year and the FRA month")
	}
	return nil
}
