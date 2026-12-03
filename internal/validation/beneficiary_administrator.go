package validation

import (
	"strings"
	"time"

	"github.com/KameronKales/planfi-cli/internal/retirement"
)

// A documented fiduciary determination supplies the classification; PlanFi
// does not infer trust look-through status, disability or who owes trust tax.
func validateAdministratorSchedule(a, b map[string]any, c *retirement.WorkplaceBeneficiaryCalendar, path string, firstYear int) error {
	s, exists := b["administratorSchedule"].(map[string]any)
	isAdministrator := c.RecipientClass == "trust" || c.RecipientClass == "successor"
	if !isAdministrator {
		if exists || c.Election == "administrator_schedule" {
			return invalid(path+".administratorSchedule", "only a trust or successor uses an administrator schedule; select the direct beneficiary's own election")
		}
		return nil
	}
	if c.Election != "administrator_schedule" || !exists {
		return invalid(path+".administratorSchedule", "enter the plan administrator's payout rule and tax recipient for this trust or successor")
	}
	sp := path + ".administratorSchedule"
	// The receiving fiduciary has no age. A successor who is an individual
	// must be alive at succession but need not have been born at the original death.
	if c.RecipientClass == "trust" && s["taxRecipient"] != "fiduciary" {
		return invalid(sp+".taxRecipient", "model retained trust income in a separate fiduciary scenario; individual pass-through allocations require separate tax inputs")
	}
	if s["taxRecipient"] == "fiduciary" && !c.RecipientBirth.Equal(c.ParticipantBirth) {
		return invalid(sp+".taxRecipient", "for a fiduciary, repeat the participant birth date in the account reference field; the trust or estate has no age")
	}
	priorID, _ := s["priorBeneficiaryId"].(string)
	priorDeath, _ := time.Parse(time.DateOnly, stringField(s, "priorBeneficiaryDeathDate"))
	if c.RecipientClass == "successor" {
		if priorID == "" || strings.TrimSpace(priorID) != priorID || priorID == a["ownerId"] || priorID == b["participantId"] {
			return invalid(sp+".priorBeneficiaryId", "identify the deceased prior beneficiary separately from the original participant and successor")
		}
		if priorDeath.IsZero() || priorDeath.Before(c.Death) {
			return invalid(sp+".priorBeneficiaryDeathDate", "enter the prior beneficiary's actual death date on or after the original participant's death")
		}
		if s["taxRecipient"] == "individual" && c.RecipientBirth.After(priorDeath) {
			return invalid(sp+".priorBeneficiaryDeathDate", "the individual successor must have been born by succession")
		}
		if receipt, ok := b["receipt"].(map[string]any); ok {
			arrival, _ := time.Parse(time.DateOnly, stringField(receipt, "date"))
			if !arrival.IsZero() && arrival.Before(priorDeath) {
				return invalid(path+".receipt.date", "the successor cannot receive the interest before the prior beneficiary died")
			}
		} else if priorDeath.Year() >= firstYear {
			return invalid(sp+".priorBeneficiaryDeathDate", "use a dated receipt for succession in or after the opening year; the successor cannot already hold the opening balance")
		}
	} else if s["priorBeneficiaryId"] != nil || s["priorBeneficiaryDeathDate"] != nil {
		return invalid(sp+".priorBeneficiaryId", "for a trust succeeding another beneficiary use successor with a fiduciary tax recipient")
	}
	return validateConfirmedDeadline(s, c, priorDeath, sp)
}

func stringField(m map[string]any, key string) string {
	v, _ := m[key].(string)
	return v
}

func validateConfirmedDeadline(s map[string]any, c *retirement.WorkplaceBeneficiaryCalendar, priorDeath time.Time, path string) error {
	rule := stringField(s, "rule")
	year := c.Death.Year()
	trigger, _ := time.Parse(time.DateOnly, stringField(s, "triggerDate"))
	if s["triggerDate"] != nil && trigger.IsZero() {
		return invalid(path+".triggerDate", "enter the actual dated event which set the inherited deadline")
	}
	var statutoryMax int
	switch rule {
	case "life_expectancy", "spouse_substitution_life_expectancy":
		if s["deadlineYear"] != nil || s["triggerDate"] != nil {
			return invalid(path+".deadlineYear", "a documented life-only schedule uses annual allocations without a terminal date; select the applicable dated rule if a final deadline also applies")
		}
		if rule == "spouse_substitution_life_expectancy" {
			if c.RecipientClass != "successor" || c.AfterRBD() {
				return invalid(path+".rule", "the plan must confirm that the sole spouse died before distributions commenced and the participant died before the RBD")
			}
		} else if c.RecipientClass == "successor" && priorDeath.Year() >= 2020 {
			return invalid(path+".rule", "enter the continuing or successor final deadline for a post-2019 succession, or the documented sole-spouse substitution if applicable")
		}
		return nil
	case "original_five_year":
		if c.AfterRBD() {
			return invalid(path+".rule", "the original five-year rule requires death before the plan RBD")
		}
		statutoryMax = year + 5
		if year < 2020 && statutoryMax >= 2020 {
			statutoryMax++
		} // CARES Act excluded 2020.
	case "original_ten_year":
		if year < 2020 {
			return invalid(path+".rule", "the original SECURE Act ten-year deadline requires a post-2019 participant death; record the plan's actual grandfathered or successor rule")
		}
		statutoryMax = year + 10
	case "spouse_substitution_five_year":
		if c.RecipientClass != "successor" || c.AfterRBD() {
			return invalid(path+".rule", "the plan must confirm the original sole spouse died before commencement and that the five-year rule applies upon substitution")
		}
		statutoryMax = priorDeath.Year() + 5
		if priorDeath.Year() < 2020 && statutoryMax >= 2020 {
			statutoryMax++
		}
	case "eligible_death_ten_year", "child_majority_ten_year":
		if trigger.IsZero() || trigger.Before(c.Death) {
			return invalid(path+".triggerDate", "supply the dated eligible-beneficiary death or child's age-21 date used by the administrator")
		}
		if rule == "eligible_death_ten_year" && (trigger.Year() < 2020 || (!priorDeath.IsZero() && trigger.After(priorDeath))) {
			return invalid(path+".triggerDate", "use the 2020-or-later death that started the existing window, on or before the most recent prior beneficiary's death")
		}
		if rule == "child_majority_ten_year" && (year < 2020 || !trigger.Before(c.Death.AddDate(21, 0, 1)) || (!priorDeath.IsZero() && trigger.After(priorDeath))) {
			return invalid(path+".triggerDate", "use the original participant's minor child's actual 21st birthday while alive, within 21 years of the participant's post-2019 death")
		}
		statutoryMax = trigger.Year() + 10
	default:
		return invalid(path+".rule", "supply the plan-confirmed life or fixed-deadline rule")
	}
	if !trigger.IsZero() && rule != "child_majority_ten_year" && rule != "eligible_death_ten_year" {
		return invalid(path+".triggerDate", "this rule is already anchored to a supplied death date")
	}
	deadline, ok := s["deadlineYear"].(float64)
	if !ok || int(deadline) < year || int(deadline) > statutoryMax || !priorDeath.IsZero() && int(deadline) < priorDeath.Year() || !trigger.IsZero() && int(deadline) < trigger.Year() {
		return invalid(path+".deadlineYear", "enter the plan-confirmed final year, no later than %d under this original rule; succession does not restart the period", statutoryMax)
	}
	c.AdministratorDeadline = int(deadline)
	return nil
}
