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
	firstYearFloat, _ := rmd["firstCalendarYear"].(float64)
	policy, _ := cfg["futureRulesPolicy"].(string)
	switch policy {
	case "":
		if e1 != nil || e2 != nil || start.Year() != 2026 || end.Year() != 2026 || firstYearFloat != float64(2026) || start.After(end) {
			return invalid(path+".startMonth", "supply an ordered YYYY-MM coverage window in the supported 2026 federal edition with firstCalendarYear 2026, or elect futureRulesPolicy \"freeze_2026\" for 2027+ coverage")
		}
	case "freeze_2026":
		if e1 != nil || e2 != nil || start.Year() < 2026 || end.Year() < start.Year() || end.Year() > 2100 || firstYearFloat < float64(2026) || start.After(end) {
			return invalid(path+".startMonth", "supply an ordered YYYY-MM coverage window starting in 2026 or later (through 2100) with firstCalendarYear >= 2026")
		}
	default:
		return invalid(path+".futureRulesPolicy", "futureRulesPolicy must be \"freeze_2026\" when provided")
	}
	if raw, ok := cfg["annualPremiumInflationBps"]; ok && raw != nil {
		bps, ok := raw.(float64)
		if !ok || float64(int(bps)) != bps || bps < 0 || bps > 2500 {
			return invalid(path+".annualPremiumInflationBps", "annualPremiumInflationBps must be a whole integer between 0 and 2500")
		}
	}
	var medicare time.Time
	hasMedicare := false
	if v, ok := cfg["medicareStartMonth"].(string); ok {
		parsed, err := time.Parse("2006-01", v)
		if err != nil {
			return invalid(path+".medicareStartMonth", "use YYYY-MM for the first Medicare month")
		}
		medicare = parsed
		hasMedicare = true
	}
	if size := cfg["householdSize"].(float64); float64(int(size)) != size {
		return invalid(path+".householdSize", "household size must be a whole number")
	}
	state := cfg["state"].(string)
	if len(state) != 2 || !strings.Contains(" AL AK AZ AR CA CO CT DE DC FL GA HI ID IL IN IA KS KY LA ME MD MA MI MN MS MO MT NE NV NH NJ NM NY NC ND OH OK OR PA RI SC SD TN TX UT VT VA WA WV WI WY ", " "+state+" ") {
		return invalid(path+".state", "supply a two-letter state or DC for the applicable federal poverty guideline")
	}
	if allowFinancialOmission {
		return nil
	}
	baseFunding := rmd["incomeTaxFunding"]
	overrideFunding := map[int]any{}
	overrides, _ := rmd["annualTaxAssumptions"].([]any)
	for _, raw := range overrides {
		row := raw.(map[string]any)
		if yr, ok := row["year"].(float64); ok && row["incomeTaxFunding"] != nil {
			overrideFunding[int(yr)] = row["incomeTaxFunding"]
		}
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
	checkEndYear := end.Year()
	if hasMedicare && medicare.After(start) && !medicare.After(end) {
		checkEndYear = medicare.AddDate(0, -1, 0).Year()
	}
	for year := start.Year(); year <= checkEndYear; year++ {
		funding := baseFunding
		if ov, ok := overrideFunding[year]; ok {
			funding = ov
		}
		if funding == nil {
			return invalid(path, "supply householdRmd.incomeTaxFunding for coverage year %d's gross household income ledger", year)
		}
		if hasBenefits && funding.(map[string]any)["socialSecurityTax"] == nil {
			return invalid(path, "elect incomeTaxFunding.socialSecurityTax for coverage year %d to include the full modeled Social Security benefit in ACA MAGI", year)
		}
	}
	return nil
}
