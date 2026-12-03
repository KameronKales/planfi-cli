package validation

import (
	"fmt"
	"math"
	"time"

	"github.com/KameronKales/planfi-cli/internal/retirement"
)

func validateWorkplaceRothHistory(a, roth map[string]any, path string, birth time.Time, firstYear int) error {
	path += ".designatedRoth"
	basis, known := roth["openingBasis"].(float64)
	layers, history := roth["inPlanRollovers"].([]any)
	beneficiary, _ := roth["beneficiary"].(map[string]any)
	if history && !known && !(beneficiary["receipt"] != nil && len(layers) == 0) {
		return invalid(path+".openingBasis", "enter the documented investment in the contract, including the outstanding in-plan rollover basis")
	}
	first, _ := roth["firstContributionYear"].(float64)
	prev, total := 0, 0.
	for i, item := range layers {
		layer := item.(map[string]any)
		year := int(layer["year"].(float64))
		if year < 2010 || year < int(first) || year >= firstYear || year <= prev {
			return invalid(fmt.Sprintf("%s.inPlanRollovers[%d].year", path, i), "enter outstanding opening vintages in chronological order, one per tax year, from this plan’s participation start through the last statement")
		}
		prev = year
		total += math.Round(layer["taxableBasis"].(float64)*100) + math.Round(layer["nontaxableBasis"].(float64)*100)
	}
	if total > math.Round(basis*100) {
		return invalid(path+".inPlanRollovers", "remaining rollover basis cannot exceed the documented total opening basis")
	}
	start, _ := roth["disabilityDate"].(string)
	end, _ := roth["disabilityEndDate"].(string)
	for _, v := range []struct{ k, s string }{{"disabilityDate", start}, {"disabilityEndDate", end}} {
		if v.s != "" {
			when, err := time.Parse(time.DateOnly, v.s)
			if err != nil || when.Before(birth) || (v.k == "disabilityEndDate" && (start == "" || end <= start)) {
				return invalid(path+"."+v.k, "enter the documented §72(m)(7) disability date, with the recovery date after the start")
			}
		}
	}
	if service, ok := roth["publicSafetyServiceAtSeparation"].(map[string]any); ok {
		y, _ := a["separationYear"].(float64)
		if date, ok := a["retirementDate"].(string); ok {
			when, err := time.Parse(time.DateOnly, date)
			if err != nil {
				return invalid(path+".publicSafetyServiceAtSeparation", "supply a valid separation date")
			}
			y = float64(when.Year())
		}
		if y == 0 || service["yearsOfService"].(float64) > y-float64(birth.Year()) {
			return invalid(path+".publicSafetyServiceAtSeparation", "identify actual separation from this eligible employer and plausible completed plan service")
		}
	}
	return nil
}

func validateWorkplaceCashPayout(a, roth, event, payout map[string]any, path string, birth time.Time, payment time.Time) error {
	if roth == nil {
		return invalid(path, "identify the plan’s designated Roth portion")
	}
	if v, _ := event["rothWithdrawal"].(float64); v > 0 {
		return invalid(path, "combine this month’s Roth cash in one payout")
	}
	first, ok := roth["firstContributionYear"].(float64)
	if !ok || first > float64(payment.Year()) {
		return invalid(path, "supply the documented first designated Roth contribution year on or before the payment")
	}
	beneficiaryCfg, _ := roth["beneficiary"].(map[string]any)
	if _, ok := roth["openingBasis"].(float64); !ok && beneficiaryCfg["receipt"] == nil {
		return invalid(path, "supply the documented opening after-tax basis, including explicit zero")
	}
	date := payment.Format(time.DateOnly)
	separation, _ := a["retirementDate"].(string)
	current := a["employment"] == "current" && (separation == "" || separation > date)
	start, _ := roth["disabilityDate"].(string)
	end, _ := roth["disabilityEndDate"].(string)
	disabled := retirement.WorkplaceDisability(payment, start, end)
	mature := !payment.Before(retirement.Age59AndHalf(birth))
	beneficiary := roth["beneficiary"] != nil
	access := payout["planAccess"].(string)
	if (access == "beneficiary") != beneficiary {
		return invalid(path+".planAccess", "select beneficiary access only on the separately titled inherited asset")
	}
	switch access {
	case "separation":
		if current {
			return invalid(path+".planAccess", "the payout must follow separation from this sponsor")
		}
	case "age_59_half":
		if !mature {
			return invalid(path+".planAccess", "participant has not reached age 59½")
		}
	case "disability":
		if !disabled {
			return invalid(path+".planAccess", "identify an active documented total and permanent disability period")
		}
	case "hardship":
		if !current {
			return invalid(path+".planAccess", "use the former employer’s separation route after employment ends")
		}
	}
	if current && !beneficiary && a["allowInService"] != true {
		return invalid(path+".planAccess", "confirm the current plan permits the elected in-service distribution")
	}
	if !mature && !disabled && !beneficiary && !current && a["separationYear"] == nil && separation == "" {
		return invalid(path, "enter this sponsor’s separation year to determine the employer-plan early-distribution exception")
	}
	layers, known := roth["inPlanRollovers"].([]any)
	if !mature && !disabled && !beneficiary && !known {
		return invalid(path, "supply prior in-plan rollover history, including an empty list when none, before pricing an early payment")
	}
	_, source := payout["rolloverSource"].(string)
	if len(layers) > 0 && !source && !beneficiary {
		return invalid(path+".rolloverSource", "identify pooled versus separately maintained rollover-account source")
	}
	if payout["rolloverSource"] == "separate_rollover_account" && len(layers) == 0 {
		return invalid(path+".rolloverSource", "identify the outstanding directly rolled in-plan vintages")
	}
	if relief, ok := payout["penaltyException"].(map[string]any); ok {
		if beneficiary || disabled || mature || relief["amount"].(float64) > payout["amount"].(float64) {
			return invalid(path+".penaltyException", "document an eligible early participant amount within this payment; age, death or disability already exempts the entire distribution")
		}
	}
	return validateWorkplacePayoutException(a, payout, path, payment)
}
