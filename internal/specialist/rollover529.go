package specialist

import (
	"fmt"
	"math"
	"slices"
	"strconv"
	"time"
)

const (
	// Rollover529LifetimeCapCents is the enacted federal lifetime cap per
	// beneficiary ($35,000.00) under 26 U.S.C. §529(c)(3)(E)(ii)(II).
	Rollover529LifetimeCapCents int64 = 3500000
	// Rollover529MinAccountYears is the 15-year account age requirement under
	// 26 U.S.C. §529(c)(3)(E)(i).
	Rollover529MinAccountYears = 15
)

// Rollover529Anniversary returns the 15-year maturity anniversary date for a 529
// account opened on openedOn (Feb 29 normalizes to Mar 1 in a non-leap year).
func Rollover529Anniversary(openedOn time.Time) time.Time {
	return openedOn.AddDate(Rollover529MinAccountYears, 0, 0)
}

// Rollover529Mature reports whether a 529 account opened on openedOn has met
// the 15-year holding requirement on transferDate.
func Rollover529Mature(openedOn, transferDate time.Time) bool {
	return !transferDate.Before(Rollover529Anniversary(openedOn))
}

// IRAContributionLimitCents returns the enacted annual IRA contribution limit
// in whole cents (including age 50+ catch-up) for a supported tax year.
func IRAContributionLimitCents(taxYear, ageAtYearEnd int) (int64, bool) {
	if !slices.Contains(ruleInfo.SupportedTaxYears, taxYear) {
		return 0, false
	}
	baseRec := get(get(tax_figures_TAX_FIGURES, "ira_contribution_limit"), strconv.Itoa(taxYear))
	catchupRec := get(get(tax_figures_TAX_FIGURES, "ira_catchup"), strconv.Itoa(taxYear))
	if nullish(baseRec) || nullish(catchupRec) {
		return 0, false
	}
	baseCents := int64(math.Round(number(get(baseRec, "value")) * 100))
	var catchupCents int64
	if ageAtYearEnd >= 50 {
		catchupCents = int64(math.Round(number(get(catchupRec, "value")) * 100))
	}
	return baseCents + catchupCents, true
}

// Rollover529DecisionInput holds exact whole-cent inputs for a single SECURE 2.0
// 529-to-Roth IRA transfer decision on one transfer date.
type Rollover529DecisionInput struct {
	Mature                        bool
	AnnualIRALimitCents           int64
	SeasonedBalanceCents          int64
	BeneficiaryCompensationCents  int64
	TraditionalContributionsCents int64
	RothContributionsCents        int64
	PriorRolloversThisYearCents   int64
	PriorLifetimeRolloversCents   int64
}

// Rollover529Decision reports exact whole-cent room and transferable capacity
// for a single SECURE 2.0 529-to-Roth IRA transfer decision.
type Rollover529Decision struct {
	LifetimeRoomCents       int64
	AnnualRoomCents         int64
	TransferableCents       int64
	EarnedIncomeConstrained bool
}

// EvaluateRollover529Decision computes single-decision lifetime room, annual
// room, and transferable 529-to-Roth IRA capacity in exact integer cents.
func EvaluateRollover529Decision(in Rollover529DecisionInput) Rollover529Decision {
	lifetimeRoom := max(int64(0), Rollover529LifetimeCapCents-in.PriorLifetimeRolloversCents)
	otherContributions := in.TraditionalContributionsCents + in.RothContributionsCents + in.PriorRolloversThisYearCents
	annualRoom := max(int64(0), min(in.AnnualIRALimitCents, in.BeneficiaryCompensationCents)-otherContributions)
	var transferable int64
	if in.Mature {
		transferable = min(max(int64(0), in.SeasonedBalanceCents), min(lifetimeRoom, annualRoom))
	}
	return Rollover529Decision{
		LifetimeRoomCents:       lifetimeRoom,
		AnnualRoomCents:         annualRoom,
		TransferableCents:       transferable,
		EarnedIncomeConstrained: in.BeneficiaryCompensationCents < in.AnnualIRALimitCents,
	}
}

// rollover529 models direct transfers of currently seasoned dollars. Slot zero
// is the first transfer decision, so waiting reduces the time in the Roth.
func (ctx *evaluation) rollover529(input value) value {
	getNumber := func(name string, fallback float64) float64 {
		v := get(input, name)
		if nullish(v) {
			return fallback
		}
		return number(v)
	}
	// Dollar inputs are quoted in USD; cap calculations in cents avoid a
	// floating-point penny remaining after near-exhaustion.
	cents := func(amount float64) int64 { return int64(math.Round(amount * 100)) }
	prior := cents(getNumber("priorLifetimeRollovers", 0))
	income := cents(getNumber("beneficiaryEarnedIncome", 7500))
	rothThisYear := cents(getNumber("beneficiaryRothContributionsThisYear", 0))
	tradThisYear := cents(getNumber("beneficiaryTraditionalContributionsThisYear", 0))
	priorThisYear := cents(getNumber("priorRolloversThisYear", 0))
	recent := cents(getNumber("recentContributions5yr", 0)) + cents(getNumber("recentContributionEarnings5yr", 0))
	eligibleAssets := max(int64(0), cents(getNumber("leftover529Balance", 0))-recent)
	age := getNumber("accountOpenYears", 15)
	beneficiaryAge := getNumber("beneficiaryAge", 25)
	years := int(getNumber("rollYears", 10))
	toRetirement := int(getNumber("yearsToRetirement", 40))
	growth := getNumber("rothGrowthRate", 0.05)

	iraLimitCents := func(offset int) int64 {
		return cents(number(ctx.tax_limits_getIRALimit(beneficiaryAge + float64(offset))))
	}
	mature := func(offset int) bool { return age+float64(offset) >= float64(Rollover529MinAccountYears) }
	if first := get(input, "firstTransferDate"); !nullish(first) {
		opened, _ := time.Parse(time.DateOnly, text(get(input, "accountOpenedOn")))
		start, _ := time.Parse(time.DateOnly, text(first))
		mature = func(offset int) bool { return Rollover529Mature(opened, start.AddDate(offset, 0, 0)) }
	}

	slot0 := EvaluateRollover529Decision(Rollover529DecisionInput{
		Mature:                        mature(0),
		AnnualIRALimitCents:           iraLimitCents(0),
		SeasonedBalanceCents:          eligibleAssets,
		BeneficiaryCompensationCents:  income,
		TraditionalContributionsCents: tradThisYear,
		RothContributionsCents:        rothThisYear,
		PriorRolloversThisYearCents:   priorThisYear,
		PriorLifetimeRolloversCents:   prior,
	})
	room := slot0.LifetimeRoomCents
	available := min(room, eligibleAssets)

	perYear := arrayOf()
	var total, firstAmount int64
	var atRetirement float64
	var yearsToExhaust, lastTransferYear int
	for i := 0; i < years && total < available; i++ {
		decision := slot0
		if i > 0 {
			decision = EvaluateRollover529Decision(Rollover529DecisionInput{
				Mature:                       mature(i),
				AnnualIRALimitCents:          iraLimitCents(i),
				SeasonedBalanceCents:         eligibleAssets - total,
				BeneficiaryCompensationCents: income,
				PriorLifetimeRolloversCents:  prior + total,
			})
		}
		amount := decision.TransferableCents
		if i == 0 {
			firstAmount = amount
		}
		perYear.items = append(perYear.items, float64(amount)/100)
		total += amount
		if amount > 0 {
			lastTransferYear = i + 1
			if i <= toRetirement {
				atRetirement += float64(amount) / 100 * math.Pow(1+growth, float64(toRetirement-i))
			}
		}
		if total == available {
			yearsToExhaust = i + 1
		}
	}
	return objectOf(
		entry{"annualRolloverLimit", float64(slot0.AnnualRoomCents) / 100}, entry{"eligibleNow", mature(0)},
		entry{"availableNow", float64(firstAmount) / 100}, entry{"perYearRollover", perYear},
		entry{"lastTransferYear", float64(lastTransferYear)}, entry{"yearsToExhaust", float64(yearsToExhaust)},
		entry{"totalRolledOver", float64(total) / 100}, entry{"lifetimeRoomAtStart", float64(room) / 100},
		entry{"lifetimeCapRemaining", float64(room-total) / 100}, entry{"blockedByLifetimeCap", eligibleAssets > room},
		entry{"blockedBySeasoning", recent > 0}, entry{"earnedIncomeConstrained", slot0.EarnedIncomeConstrained},
		entry{"projectedRothValueAtRetirement", atRetirement},
		entry{"projectionAssumptions", "Requires a direct transfer to the same beneficiary’s Roth IRA and provider-confirmed seasoned funds. If unspecified, the illustration assumes 15 completed account years, $7,500 compensation, beneficiary age 25 and no prior transfers or other IRA contributions. First slot is the proposed transfer now. Later slots are annual anniversaries using the selected tax year's limits and constant compensation. Current-year IRA contributions and prior current-year transfers reduce only the first slot. Only the currently seasoned balance is projected."},
	)
}

// Exact transfer amounts can include a beneficiary's final cent of lifetime room.
func format529Transfer(amount value) string {
	cents := int64(math.Round(number(amount) * 100))
	dollars := concat("$", method(float64(cents/100), "toLocaleString"))
	if cents%100 == 0 {
		return dollars
	}
	return fmt.Sprintf("%s.%02d", dollars, cents%100)
}
