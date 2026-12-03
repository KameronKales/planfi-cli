package validation

import (
	"fmt"
	"strings"
	"time"

	"github.com/KameronKales/planfi-cli/internal/retirement"
)

func validateWorkplaceBeneficiary(a, roth map[string]any, field string, firstYear int) error {
	b, ok := roth["beneficiary"].(map[string]any)
	if !ok {
		return nil
	}
	rpath := field + ".designatedRoth"
	path := rpath + ".beneficiary"
	if a["openingBalance"] != roth["openingBalance"] {
		return invalid(rpath+".openingBalance", "use a separate inherited designated Roth asset; report other plan sources independently")
	}
	if (b["receipt"] == nil && roth["openingBasis"] == nil) || roth["firstContributionYear"] == nil {
		return invalid(rpath, "a beneficiary account needs documented remaining Roth basis and the participant's first workplace Roth contribution year, including an actual zero basis")
	}
	if a["employment"] != "former" {
		return invalid(field+".employment", "use former for a retained inherited account; this is the deceased participant's plan")
	}
	for _, key := range []string{"allowInService", "compensation", "separationYear", "stillWorkingDeferral", "moreThanFivePercentOwner", "retirementDate"} {
		if a[key] != nil {
			return invalid(field+"."+key, "a beneficiary is receiving an inherited plan interest; participant employment elections do not apply")
		}
	}
	participant := b["participantId"].(string)
	if strings.TrimSpace(participant) != participant || participant == "" || participant == a["ownerId"] {
		return invalid(path+".participantId", "identify the deceased participant separately from the named recipient")
	}
	parse := func(key string) time.Time { date, _ := time.Parse(time.DateOnly, fmt.Sprint(b[key])); return date }
	c := retirement.WorkplaceBeneficiaryCalendar{ParticipantBirth: parse("participantBirthDate"), Death: parse("deathDate"), RequiredBeginningDate: parse("requiredBeginningDate"), PlanAtDeath: b["planAtDeath"].(string), RecipientClass: b["recipientClass"].(string), Election: b["election"].(string)}
	c.RecipientBirth, _ = time.Parse(time.DateOnly, a["birthDate"].(string))
	if err := validateAdministratorSchedule(a, b, &c, path, firstYear); err != nil {
		return err
	}
	if c.ParticipantBirth.IsZero() || !c.ParticipantBirth.Before(c.Death) && !c.Death.IsZero() {
		return invalid(path+".participantBirthDate", "enter a valid participant birth date before death")
	}
	if c.Death.IsZero() || c.Death.Year() < 2020 && c.Election != "administrator_schedule" || (b["receipt"] == nil && c.Death.Year() >= firstYear) {
		return invalid(path+".deathDate", "use the actual death date and dated receipt for an interest transferred within the forecast; an opening direct interest requires a post-2019 death before the opening year")
	}
	schedule, _ := b["administratorSchedule"].(map[string]any)
	fiduciary := c.RecipientClass == "estate" || c.RecipientClass == "trust" || schedule["taxRecipient"] == "fiduciary"
	if fiduciary && !c.RecipientBirth.Equal(c.ParticipantBirth) {
		return invalid(field+".birthDate", "for a fiduciary tax recipient, use the participant birth date as a reference; an entity has no age")
	}
	if !fiduciary && c.Election != "administrator_schedule" && c.RecipientBirth.After(c.Death) {
		return invalid(field+".birthDate", "this direct beneficiary must be alive when the participant died")
	}
	first, _ := roth["firstContributionYear"].(float64)
	if int(first) < c.ParticipantBirth.Year() || int(first) > c.Death.Year() {
		return invalid(rpath+".firstContributionYear", "supply the deceased participant's own first plan contribution year, on or before death")
	}
	earliest := time.Date(c.ApplicableAgeYear()+1, time.April, 1, 0, 0, 0, 0, time.UTC)
	if b["requiredBeginningDate"] != nil {
		if c.RequiredBeginningDate.IsZero() || c.RequiredBeginningDate.Before(earliest) || c.RequiredBeginningDate.Month() != time.April || c.RequiredBeginningDate.Day() != 1 {
			return invalid(path+".requiredBeginningDate", "enter the plan-confirmed April 1 required beginning date on or after the participant's applicable age year")
		}
		if c.PlanAtDeath == "all_roth" && c.Death.Year() >= 2024 {
			return invalid(path+".requiredBeginningDate", "an entirely designated Roth interest is deemed pre-RBD for this death; omit the participant's RBD")
		}
		if c.PlanAtDeath != "all_roth" && (c.PlanAtDeath == "mixed_after_rbd") == c.Death.Before(c.RequiredBeginningDate) {
			return invalid(path+".requiredBeginningDate", "the stated death date and required beginning date must match the plan-wide RBD condition")
		}
	}
	if c.PlanAtDeath == "mixed_after_rbd" && c.Death.Before(earliest) {
		return invalid(path+".planAtDeath", "the participant died before their earliest possible required beginning date")
	}
	if c.PlanAtDeath == "all_roth" && c.Death.Year() < 2024 && !c.Death.Before(earliest) && c.RequiredBeginningDate.IsZero() {
		return invalid(path+".requiredBeginningDate", "supply the actual plan RBD for a pre-2024 death which could have occurred on or after the RBD")
	}
	if err := validateBeneficiaryElection(c, path); err != nil {
		return err
	}
	receiptDate, err := validateInheritedWorkplaceReceipt(a, roth, b, c, field, firstYear)
	if err != nil {
		return err
	}
	deadline := c.DeadlineYear()
	if deadline != 0 && firstYear > deadline && a["openingBalance"].(float64) > 0 {
		return invalid(path+".deathDate", "the inherited payout deadline was December 31, %d; supply a timely opening statement or resolve the overdue balance with the plan", deadline)
	}
	minimums, _ := b["planAllocatedMinimums"].([]any)
	seen := map[int]bool{}
	for i, raw := range minimums {
		y := int(raw.(map[string]any)["year"].(float64))
		if y < firstYear || (!receiptDate.IsZero() && y < receiptDate.Year()) || !c.HasAnnualMinimum(y) || (!c.UsesPlanMinimum() && y != receiptDate.Year()) || seen[y] {
			return invalid(fmt.Sprintf("%s.planAllocatedMinimums[%d].year", path, i), "supply one administrator-confirmed allocation per applicable projected annual-minimum year")
		}
		seen[y] = true
	}
	events, _ := a["events"].([]any)
	for i, raw := range events {
		e := raw.(map[string]any)
		for _, key := range []string{"employee", "employer", "rothEmployee", "rothWithdrawal", "otherWithdrawal", "qualifiedWithdrawal"} {
			if n, _ := e[key].(float64); n > 0 {
				return invalid(fmt.Sprintf("%s.events[%d].%s", field, i, key), "a retained beneficiary account permits only an inherited Roth cash payout")
			}
		}
		if p, ok := e["rothCashPayout"].(map[string]any); ok && p["planAccess"] != "beneficiary" {
			return invalid(fmt.Sprintf("%s.events[%d].rothCashPayout.planAccess", field, i), "identify a distribution after the participant's death with beneficiary access")
		}
	}
	return nil
}

func validateBeneficiaryElection(c retirement.WorkplaceBeneficiaryCalendar, path string) error {
	near := !c.RecipientBirth.After(c.ParticipantBirth.AddDate(10, 0, 0))
	switch c.RecipientClass {
	case "trust", "successor":
		return nil // The administrator election and its dates were validated separately.
	case "individual":
		if near {
			return invalid(path+".recipientClass", "this recipient is not more than ten years younger; identify the appropriate eligible designated beneficiary class")
		}
		if c.Election != "ten_year" {
			return invalid(path+".election", "a designated individual outside the eligible classes has a ten-year final deadline")
		}
	case "estate":
		if (c.AfterRBD() && c.Election != "life_expectancy") || (!c.AfterRBD() && c.Election != "five_year") {
			return invalid(path+".election", "an estate uses five years before the participant's RBD, or the participant's remaining life expectancy after it")
		}
	default:
		if c.RecipientClass == "minor_child" && !c.Death.Before(c.RecipientBirth.AddDate(21, 0, 0)) {
			return invalid(path+".recipientClass", "the participant's own child must be under age 21 on the date of death")
		}
		if c.RecipientClass == "within_ten_years" && !near {
			return invalid(path+".recipientClass", "use actual birth dates: this person is more than ten years younger than the participant")
		}
		switch c.Election {
		case "life_expectancy":
		case "ten_year":
			if c.AfterRBD() {
				return invalid(path+".election", "after-RBD eligible beneficiaries continue annual life-expectancy payments; use voluntary cash elections for earlier depletion")
			}
		case "spouse_delay":
			if c.RecipientClass != "spouse" || c.AfterRBD() {
				return invalid(path+".election", "the sole surviving spouse's delayed commencement requires death before the RBD")
			}
		case "spouse_as_employee":
			if c.RecipientClass != "spouse" {
				return invalid(path+".election", "this plan-confirmed election is for the sole surviving spouse")
			}
		default:
			return invalid(path+".election", "identify the actual plan-confirmed eligible beneficiary payout election")
		}
	}
	return nil
}

func validateBeneficiaryPlanIdentities(cfg, plan map[string]any, path string) error {
	accounts, _ := cfg["accounts"].([]any)
	for i, raw := range accounts {
		a := raw.(map[string]any)
		roth, _ := a["designatedRoth"].(map[string]any)
		b, _ := roth["beneficiary"].(map[string]any)
		if b == nil {
			continue
		}
		field := fmt.Sprintf("%s.accounts[%d].designatedRoth.beneficiary", path, i)
		schedule, _ := b["administratorSchedule"].(map[string]any)
		fiduciaryField := ""
		switch {
		case b["recipientClass"] == "estate":
			fiduciaryField = field + ".recipientClass"
		case schedule["taxRecipient"] == "fiduciary":
			fiduciaryField = field + ".administratorSchedule.taxRecipient"
		}
		if fiduciaryField != "" && plan["householdRmd"] != nil {
			return invalid(fiduciaryField, "use a fiduciary-specific marginal ordinary rate for an estate or trust; its retained income is outside an individual's householdRmd filing unit")
		}
		for j, rawOther := range accounts {
			if i == j {
				continue
			}
			other := rawOther.(map[string]any)
			if fiduciaryField != "" {
				otherRoth, _ := other["designatedRoth"].(map[string]any)
				otherBeneficiary, _ := otherRoth["beneficiary"].(map[string]any)
				otherSchedule, _ := otherBeneficiary["administratorSchedule"].(map[string]any)
				otherFiduciary := otherBeneficiary["recipientClass"] == "estate" || otherSchedule["taxRecipient"] == "fiduciary"
				if other["ownerId"] != a["ownerId"] || !otherFiduciary {
					return invalid(fiduciaryField, "keep this fiduciary's retained cash and tax in a separate projection from personal accounts or another tax recipient")
				}
			}
			if schedule["priorBeneficiaryId"] != nil && other["ownerId"] == schedule["priorBeneficiaryId"] {
				return invalid(field+".administratorSchedule.priorBeneficiaryId", "the deceased prior beneficiary cannot also hold a current benefit asset in this projection")
			}
			if other["ownerId"] == b["participantId"] {
				return invalid(field+".participantId", "a deceased participant cannot also be a current household benefit asset owner")
			}
		}
		if rmd, ok := plan["householdRmd"].(map[string]any); ok {
			for _, key := range []string{"accounts", "rothAccounts"} {
				iras, _ := rmd[key].([]any)
				for _, rawIRA := range iras {
					ira := rawIRA.(map[string]any)
					if schedule["priorBeneficiaryId"] != nil && ira["ownerId"] == schedule["priorBeneficiaryId"] {
						return invalid(field+".administratorSchedule.priorBeneficiaryId", "a deceased prior beneficiary cannot be a living owner in the personal filing unit")
					}
					if ira["ownerId"] == b["participantId"] {
						return invalid(field+".participantId", "a deceased participant cannot also be a living owner in householdRmd")
					}
				}
			}
		}
	}
	return nil
}
