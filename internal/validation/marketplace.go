package validation

import (
	"strings"
	"time"
)

func validateMarketplace(rmd, plan map[string]any, path string, allowFinancialOmission bool) error {
	cfg, _ := rmd["marketplaceCoverage"].(map[string]any)
	if cfg == nil {
		return nil
	}
	path += ".marketplaceCoverage"
	start, e1 := time.Parse("2006-01", cfg["startMonth"].(string))
	end, e2 := time.Parse("2006-01", cfg["endMonth"].(string))
	policy, _ := cfg["futureRulesPolicy"].(string)
	firstYear, _ := rmd["firstCalendarYear"].(float64)
	if policy == "freeze_2026" {
		if e1 != nil || e2 != nil || start.Year() < 2026 || firstYear < 2026 || start.After(end) {
			return invalid(path+".startMonth", "supply an ordered YYYY-MM coverage window starting in 2026 or later with firstCalendarYear >= 2026")
		}
	} else {
		if e1 != nil || e2 != nil || start.Year() != 2026 || end.Year() != 2026 || firstYear != float64(2026) || start.After(end) {
			return invalid(path+".startMonth", "supply an ordered YYYY-MM coverage window in the supported 2026 federal edition with firstCalendarYear 2026, or set futureRulesPolicy to freeze_2026 for 2027+ coverage")
		}
	}
	if infl, ok := cfg["annualPremiumInflationBps"].(float64); ok {
		if float64(int(infl)) != infl || infl < 0 || infl > 2500 {
			return invalid(path+".annualPremiumInflationBps", "annualPremiumInflationBps must be a whole integer between 0 and 2500")
		}
	}
	if v, ok := cfg["medicareStartMonth"].(string); ok {
		if _, err := time.Parse("2006-01", v); err != nil {
			return invalid(path+".medicareStartMonth", "use YYYY-MM for the first Medicare month")
		}
	}
	if size := cfg["householdSize"].(float64); float64(int(size)) != size {
		return invalid(path+".householdSize", "household size must be a whole number")
	}
	state := cfg["state"].(string)
	if len(state) != 2 || !strings.Contains(" AL AK AZ AR CA CO CT DE DC FL GA HI ID IL IN IA KS KY LA ME MD MA MI MN MS MO MT NE NV NH NJ NM NY NC ND OH OK OR PA RI SC SD TN TX UT VT VA WA WV WI WY ", " "+state+" ") {
		return invalid(path+".state", "supply a two-letter state or DC for the applicable federal poverty guideline")
	}
	topFunding := rmd["incomeTaxFunding"]
	overrides, _ := rmd["annualTaxAssumptions"].([]any)
	fundingByYear := map[int]any{}
	for _, raw := range overrides {
		row := raw.(map[string]any)
		if yr, ok := row["year"].(float64); ok && row["incomeTaxFunding"] != nil {
			fundingByYear[int(yr)] = row["incomeTaxFunding"]
		}
	}
	if allowFinancialOmission {
		return nil
	}
	social, _ := plan["socialSecurity"].([]any)
	events, _ := plan["lifeEvents"].([]any)
	hasBenefits := len(social) > 0
	for _, raw := range events {
		e := raw.(map[string]any)
		params, _ := e["parameters"].(map[string]any)
		amount, _ := params["ssSurvivorAnnualBenefit"].(float64)
		election, _ := params["ssSurvivorElection"].(map[string]any)
		entitlement, _ := election["monthlyEntitlement"].(float64)
		hasBenefits = hasBenefits || (e["type"] == "earner_death" && (amount > 0 || entitlement > 0))
	}
	for y := start.Year(); y <= end.Year(); y++ {
		funding := topFunding
		if override, ok := fundingByYear[y]; ok {
			funding = override
		}
		if funding == nil {
			return invalid(path, "supply householdRmd.incomeTaxFunding for the coverage year's gross household income ledger")
		}
		if hasBenefits && funding.(map[string]any)["socialSecurityTax"] == nil {
			return invalid(path, "elect incomeTaxFunding.socialSecurityTax to include the full modeled Social Security benefit in ACA MAGI")
		}
	}
	return nil
}
