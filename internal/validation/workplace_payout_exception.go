package validation

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"time"
)

// Notices 2025-67 and 2026-66 publish these indexed limits. Later
// editions can be supplied from a dated administrator or statutory record.
func workplaceIndexedExceptionLimit(code string, year int) float64 {
	switch code {
	case "22":
		switch year {
		case 2026:
			return 10500
		case 2027:
			return 10900
		}
	case "qualified_long_term_care":
		switch year {
		case 2026:
			return 2600
		case 2027:
			return 2700
		}
	}
	return 0
}

// These elections describe an actual participant cash distribution. The
// household supplies the amount eligible on its records, after outside-plan
// activity. Qualification for plan access is checked separately.
func validateWorkplacePayoutException(a, payout map[string]any, path string, payment time.Time) error {
	gross := payout["amount"].(float64)
	levy, hasLevy := payout["directLevyPayment"].(float64)
	if hasLevy && (levy <= 0 || levy > gross) {
		return invalid(path+".directLevyPayment", "enter the positive part of this gross distribution paid directly to the IRS")
	}
	ex, _ := payout["penaltyException"].(map[string]any)
	if ex == nil {
		return nil
	}
	path += ".penaltyException"
	code := ex["code"].(string)
	amount := ex["amount"].(float64)
	if code == "10" && (!hasLevy || amount > levy) {
		return invalid(path, "the levy exception requires a documented directLevyPayment covering the exception amount")
	}
	// Medical expenses and a direct levy have a dollar amount supplied from
	// the tax return or levy. Do not claim another election's evidence here.
	if code == "05" || code == "10" {
		_, recapture := ex["eligibleRecaptureAmount"]
		if len(ex) != 2 && !(code == "10" && len(ex) == 3 && recapture) {
			return invalid(path, "supply only the code and documented eligible amount for medical expenses or a direct levy")
		}
		return nil
	}
	eligible, ok := ex["eligibleGross"].(float64)
	if ex["eligibilityConfirmed"] != true || !ok || eligible < amount || eligible > gross {
		return invalid(path, "confirm eligibility and enter the gross qualifying portion of this payment after outside distributions, between the exempt taxable amount and the gross payout")
	}
	dateText, dated := ex["evidenceDate"].(string)
	date, err := time.Parse(time.DateOnly, dateText)
	if !dated || err != nil || date.After(payment) {
		return invalid(path+".evidenceDate", "record the qualifying event or determination date on or before the payment")
	}
	if (code == "19" || code == "22") && !payment.Before(date.AddDate(1, 0, 0)) {
		return invalid(path+".evidenceDate", "birth, adoption and domestic-abuse distributions must fall within the one-year period beginning on the event date")
	}
	eventID, identified := ex["eventId"].(string)
	if (code == "19" || code == "qualified_disaster_full_current_year") != identified || identified && strings.TrimSpace(eventID) == "" {
		return invalid(path+".eventId", "identify each child or qualified disaster with a short private label for the plan")
	}
	vested, known := ex["vestedBalance"].(float64)
	if (code == "22" || code == "23" || code == "qualified_long_term_care") != known {
		return invalid(path+".vestedBalance", "supply the vested plan value for a domestic-abuse, emergency or long-term-care distribution")
	}
	indexed := code == "22" || code == "qualified_long_term_care"
	limit := workplaceIndexedExceptionLimit(code, payment.Year())
	manual, supplied := ex["indexedDollarLimit"].(float64)
	if supplied != (indexed && limit == 0) || supplied && manual <= 0 {
		return invalid(path+".indexedDollarLimit", "use the built-in 2026 or 2027 limit, or enter the published indexed limit for an unlisted payment year")
	}
	if supplied {
		limit = manual
	}
	if _, present := ex["interveningRepaymentOrContributionsConfirmed"]; present && code != "23" {
		return invalid(path+".interveningRepaymentOrContributionsConfirmed", "this evidence applies to a repeat emergency personal expense distribution")
	}
	var cap float64
	switch code {
	case "02":
		sep, _ := a["retirementDate"].(string)
		if sep > dateText || sep == "" && a["employment"] == "current" {
			return invalid(path+".evidenceDate", "the employer-plan series of substantially equal payments must begin after separation")
		}
		if year, ok := a["separationYear"].(float64); ok && float64(date.Year()) < year {
			return invalid(path+".evidenceDate", "the payment series must begin after separation from this employer")
		}
		return nil
	case "19":
		cap = 5000
	case "22":
		cap = math.Min(vested/2, limit)
	case "23":
		cap = math.Min(1000, math.Max(0, vested-1000))
	case "qualified_long_term_care":
		if payment.Before(time.Date(2025, 12, 30, 0, 0, 0, 0, time.UTC)) {
			return invalid(path, "qualified long-term-care distributions apply after December 29, 2025, under the plan's effective terms")
		}
		cap = math.Min(vested/10, limit)
	case "qualified_disaster_full_current_year":
		cap = 22000
	default: // The dated record establishes active duty or physician certification.
		return nil
	}
	if math.Round(eligible*100) > math.Floor(cap*100+0.0000001) {
		return invalid(path+".eligibleGross", "the qualifying portion exceeds the applicable plan or statutory dollar limit")
	}
	return nil
}

// An external certification can account for distributions outside the model,
// but never overrides conflicting elections already in this household plan.
func validateWorkplaceExceptionTotals(accounts []any, path string) error {
	type election struct {
		owner, code, event, plan string
		year                     int
	}
	type entry struct {
		key              election
		date, path, plan string
		amount, limit    int64
		repeatConfirmed  bool
	}
	var ledger []entry
	for i, raw := range accounts {
		account := raw.(map[string]any)
		events, _ := account["events"].([]any)
		for j, rawEvent := range events {
			e := rawEvent.(map[string]any)
			p, _ := e["rothCashPayout"].(map[string]any)
			ex, _ := p["penaltyException"].(map[string]any)
			if ex == nil {
				continue
			}
			code := ex["code"].(string)
			year := int(e["year"].(float64))
			id, _ := ex["eventId"].(string)
			key := election{owner: account["ownerId"].(string), code: code, event: id}
			var limit float64
			switch code {
			case "19":
				limit = 5000
			case "qualified_disaster_full_current_year":
				limit = 22000
			case "22", "qualified_long_term_care":
				if code == "qualified_long_term_care" {
					key.year = year
				}
				limit = workplaceIndexedExceptionLimit(code, year)
				if limit == 0 {
					limit = ex["indexedDollarLimit"].(float64)
				}
			case "23":
				key.year, limit = year, 1000
			default:
				continue
			}
			item := entry{
				key: key, plan: account["id"].(string),
				repeatConfirmed: ex["interveningRepaymentOrContributionsConfirmed"] == true,
				date:            fmt.Sprintf("%04d-%02d", year, int(e["month"].(float64))),
				path:            fmt.Sprintf("%s.accounts[%d].events[%d].rothCashPayout.penaltyException", path, i, j),
				amount:          int64(math.Round(ex["eligibleGross"].(float64) * 100)),
				limit:           int64(math.Round(limit * 100)),
			}
			ledger = append(ledger, item)
			if code == "22" || code == "qualified_long_term_care" {
				// The vested-value percentage constrains cumulative payments
				// under this plan as well as the participant's dollar cap.
				divisor := int64(2)
				if code == "qualified_long_term_care" {
					divisor = 10
				}
				item.key.plan = item.plan
				item.limit = int64(math.Round(ex["vestedBalance"].(float64)*100)) / divisor
				ledger = append(ledger, item)
			}
		}
	}
	sort.SliceStable(ledger, func(i, j int) bool { return ledger[i].date < ledger[j].date })
	totals := make(map[election]int64)
	lastEmergency := make(map[string]int)
	for _, item := range ledger {
		prior, used := totals[item.key]
		if used && item.key.code == "23" {
			return invalid(item.path, "one emergency personal expense distribution is permitted per person per calendar year")
		}
		if item.key.code == "23" {
			previous, exists := lastEmergency[item.plan]
			if exists && item.key.year <= previous+3 && !item.repeatConfirmed {
				return invalid(item.path+".interveningRepaymentOrContributionsConfirmed", "another emergency personal expense distribution in the following three calendar years requires evidence that repayment or subsequent contributions restored eligibility")
			}
			lastEmergency[item.plan] = item.key.year
		}
		if item.amount > item.limit-prior {
			return invalid(item.path+".eligibleGross", "the combined qualifying gross amount for this participant and election exceeds the statutory limit")
		}
		totals[item.key] = prior + item.amount
	}
	return nil
}
