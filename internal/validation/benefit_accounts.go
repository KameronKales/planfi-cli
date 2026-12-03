package validation

import (
	"fmt"
	"strings"
	"time"

	"github.com/KameronKales/planfi-cli/internal/retirement"
)

// Cross-field checks run on the normalized model, before saving or projecting it.
func validateBenefitAccounts(cfg, plan map[string]any, path string) error {
	if err := validateBeneficiaryPlanIdentities(cfg, plan, path); err != nil {
		return err
	}
	if err := validateWorkplaceStateTax(cfg, plan, path); err != nil {
		return err
	}
	spousalCoverage, err := validateSpousalHSA(cfg, path)
	if err != nil {
		return err
	}
	year := cfg["firstCalendarYear"].(float64)
	iras, _ := plan["householdRmd"].(map[string]any)
	if iras == nil && cfg["ordinaryMarginalRate"] == nil {
		return invalid(path+".ordinaryMarginalRate", "supply the household's assumed incremental ordinary tax rate, or model the filing unit in householdRmd")
	}
	ids := map[string]bool{}
	if iras != nil {
		if cfg["ordinaryMarginalRate"] != nil {
			return invalid(path+".ordinaryMarginalRate", "omit the flat rate when householdRmd supplies the household's progressive tax assumptions")
		}
		if year != iras["firstCalendarYear"] {
			return invalid(path+".firstCalendarYear", "match the householdRmd opening year")
		}
		for _, key := range []string{"accounts", "rothAccounts"} {
			accounts, _ := iras[key].([]any)
			for _, raw := range accounts {
				if id, ok := raw.(map[string]any)["id"].(string); ok {
					ids[id] = true
				}
			}
		}
	}
	accounts := cfg["accounts"].([]any)
	if len(accounts) == 0 {
		return invalid(path+".accounts", "supply one or more distinct workplace or HSA accounts")
	}
	births := map[string]string{}
	for i, raw := range accounts {
		a := raw.(map[string]any)
		id, owner, kind := a["id"].(string), a["ownerId"].(string), a["kind"].(string)
		field := fmt.Sprintf("%s.accounts[%d]", path, i)
		if strings.TrimSpace(id) != id || ids[id] {
			return invalid(field+".id", "use a distinct account ID across the benefit and IRA accounts")
		}
		ids[id] = true
		if strings.TrimSpace(owner) != owner {
			return invalid(field+".ownerId", "supply an owner ID without surrounding whitespace")
		}
		birth, err := time.Parse(time.DateOnly, a["birthDate"].(string))
		if err != nil || birth.Year() > int(year) {
			return invalid(field+".birthDate", "supply a valid household member's birth date on or before the opening year")
		}
		if prior := births[owner]; prior != "" && prior != a["birthDate"] {
			return invalid(field+".birthDate", "use one birth date for all accounts held by this owner")
		}
		births[owner] = a["birthDate"].(string)
		roth, _ := a["designatedRoth"].(map[string]any)
		if roth != nil {
			if kind != "401k" {
				return invalid(field+".designatedRoth", "a designated Roth portion requires a workplace 401(k)")
			}
			opening := roth["openingBalance"].(float64)
			if opening > a["openingBalance"].(float64) {
				return invalid(field+".designatedRoth.openingBalance", "the Roth portion cannot exceed the combined statement balance")
			}
			if first, ok := roth["firstContributionYear"].(float64); ok && (first < 2006 || (roth["beneficiary"] == nil && first < float64(birth.Year())) || (opening > 0 && first >= year)) {
				return invalid(field+".designatedRoth.firstContributionYear", "use the actual first designated Roth contribution year for this workplace plan, in 2006 or later and before the statement closes for an existing balance")
			}
			if err := validateWorkplaceRothHistory(a, roth, field, birth, int(year)); err != nil {
				return err
			}
			if err := validateWorkplaceBeneficiary(a, roth, field, int(year)); err != nil {
				return err
			}
		}
		exclude := []string{"hsaCoverage", "eligibleMonths"}
		if kind == "hsa" {
			if months, ok := spousalCoverage[owner]; ok {
				if err := checkHSACoverageSummary(a, months, field); err != nil {
					return err
				}
			}
			if plan["hsaRetirement"] != nil {
				return invalid(field+".kind", "choose either named householdBenefits HSA balances or the aggregate hsaRetirement balance for this scenario")
			}
			exclude = []string{"employment", "separationYear", "retirementDate", "allowInService", "stillWorkingDeferral", "moreThanFivePercentOwner", "compensation"}
		} else {
			employer, _ := a["employer"].(string)
			if strings.TrimSpace(employer) == "" {
				return invalid(field+".employer", "identify the plan sponsor")
			}
			if a["employment"] == nil {
				return invalid(field+".employment", "identify whether the sponsor is the current or former employer")
			}
			if a["stillWorkingDeferral"] == true && (a["employment"] != "current" || a["moreThanFivePercentOwner"] == nil) {
				return invalid(field+".stillWorkingDeferral", "a current sponsored plan and an explicit moreThanFivePercentOwner election are required")
			}
			if raw, ok := a["retirementDate"].(string); ok {
				retired, err := time.Parse(time.DateOnly, raw)
				if err != nil || a["employment"] != "current" || retired.Year() < int(year) {
					return invalid(field+".retirementDate", "use an actual or planned retirement date on or after the opening year of this current employer plan")
				}
			}
			if separation, ok := a["separationYear"].(float64); ok && (a["employment"] != "former" || separation > year || separation < float64(birth.Year())) {
				return invalid(field+".separationYear", "use the actual separation year of a former employer, on or before the plan starts")
			}
		}
		for _, key := range exclude {
			if a[key] != nil {
				return invalid(field+"."+key, "this election does not apply to a %s account", kind)
			}
		}
		seen := map[[2]float64]bool{}
		events, _ := a["events"].([]any)
		for j, rawEvent := range events {
			e := rawEvent.(map[string]any)
			p := fmt.Sprintf("%s.events[%d]", field, j)
			key := [2]float64{e["year"].(float64), e["month"].(float64)}
			if key[0] < year || seen[key] {
				return invalid(p, "combine elections in a single row per month on or after the opening year")
			}
			seen[key] = true
			var total float64
			for _, name := range []string{"employee", "employer", "qualifiedWithdrawal", "otherWithdrawal", "rothEmployee", "rothWithdrawal"} {
				v, _ := e[name].(float64)
				total += v
			}
			if payout, ok := e["rothCashPayout"].(map[string]any); ok {
				total += payout["amount"].(float64)
				payment := time.Date(int(key[0]), time.Month(key[1])+1, 0, 0, 0, 0, 0, time.UTC)
				if err := validateWorkplaceCashPayout(a, roth, e, payout, p+".rothCashPayout", birth, payment); err != nil {
					return err
				}
			}
			if total == 0 {
				return invalid(p, "enter a positive contribution, reimbursement or distribution")
			}
			employee, _ := e["employee"].(float64)
			employer, _ := e["employer"].(float64)
			rothEmployee, _ := e["rothEmployee"].(float64)
			rothWithdrawal, _ := e["rothWithdrawal"].(float64)
			if rothEmployee > 0 || rothWithdrawal > 0 {
				if roth == nil {
					return invalid(p, "a Roth workplace election requires a separately identified designatedRoth amount")
				}
				if rothWithdrawal > 0 {
					first, _ := roth["firstContributionYear"].(float64)
					payment := time.Date(int(key[0]), time.Month(key[1])+1, 0, 0, 0, 0, 0, time.UTC)
					if !retirement.QualifiedWorkplaceRothByAge(birth, payment, int(first)) {
						return invalid(p+".rothWithdrawal", "this age-based qualified workplace Roth payout requires age 59½ and five taxable years from the plan’s documented first contribution; use rothCashPayout to model an actual nonqualified, disability or beneficiary payment")
					}
					if a["employment"] == "current" && a["allowInService"] != true {
						separation, _ := a["retirementDate"].(string)
						if separation == "" || payment.Format(time.DateOnly) < separation {
							return invalid(p+".rothWithdrawal", "a payment while still working needs the current plan’s in-service permission")
						}
					}
				}
				if first, ok := roth["firstContributionYear"].(float64); ok && key[0] < first {
					return invalid(p, "a Roth event cannot precede the plan’s first designated Roth contribution year")
				}
			}
			if employee+employer+rothEmployee > 0 {
				if kind == "401k" && (a["employment"] != "current" || a["compensation"] == nil) {
					return invalid(p, "a payroll contribution needs a current employer and annual eligible compensation")
				}
				if kind == "hsa" && spousalCoverage != nil && key[0] == year {
					if _, ok := spousalCoverage[owner]; !ok {
						return invalid(p, "a deposit in the spousal HSA allocation year must belong to one of the two identified spouses")
					}
				} else if kind == "hsa" && (a["hsaCoverage"] == nil || a["eligibleMonths"] == nil) {
					return invalid(p, "an HSA deposit needs explicit coverage and eligible months")
				}
				if err := checkBenefitFundingRoute(plan, owner, kind, p); err != nil {
					return err
				}
			}
			if q, _ := e["qualifiedWithdrawal"].(float64); q > 0 && kind != "hsa" {
				return invalid(p+".qualifiedWithdrawal", "only an HSA can reimburse a qualified medical expense")
			}
		}
	}
	return validateWorkplaceExceptionTotals(accounts, path)
}

func checkBenefitFundingRoute(plan map[string]any, owner, kind, path string) error {
	members, _ := plan["earners"].([]any)
	for _, raw := range members {
		member := raw.(map[string]any)
		id, _ := member["id"].(string)
		name, _ := member["name"].(string)
		if id != owner && name != owner {
			continue
		}
		accounts, _ := member["taxAdvantagedAccounts"].(map[string]any)
		if (kind == "401k" && accounts["has401k"] == true) || (kind == "hsa" && accounts["hasHSA"] == true) {
			return invalid(path, "choose one contribution source for this owner's %s: householdBenefits events or the earner's aggregate contribution", kind)
		}
	}
	return nil
}
