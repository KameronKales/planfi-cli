package specialist

import (
	"fmt"
	"math"
	"time"
)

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
	cents := func(amount float64) float64 { return math.Round(amount * 100) }
	lifetime := cents(number(get(tax_limits_SECURE_2_0_529_TO_ROTH, "lifetimeCap")))
	prior := cents(getNumber("priorLifetimeRollovers", 0))
	room := lifetime - prior
	income := cents(getNumber("beneficiaryEarnedIncome", 7500))
	other := cents(getNumber("beneficiaryRothContributionsThisYear", 0)) +
		cents(getNumber("beneficiaryTraditionalContributionsThisYear", 0)) + cents(getNumber("priorRolloversThisYear", 0))
	recent := cents(getNumber("recentContributions5yr", 0)) + cents(getNumber("recentContributionEarnings5yr", 0))
	eligibleAssets := max(0, cents(getNumber("leftover529Balance", 0))-recent)
	available := min(room, eligibleAssets)
	age := getNumber("accountOpenYears", 15)
	beneficiaryAge := getNumber("beneficiaryAge", 25)
	years := int(getNumber("rollYears", 10))
	toRetirement := int(getNumber("yearsToRetirement", 40))
	growth := getNumber("rothGrowthRate", 0.05)
	annual := func(offset int) float64 {
		limit := cents(number(ctx.tax_limits_getIRALimit(beneficiaryAge + float64(offset))))
		if offset == 0 {
			return max(0, min(income, limit)-other)
		}
		return min(income, limit)
	}
	mature := func(offset int) bool { return age+float64(offset) >= 15 }
	if first := get(input, "firstTransferDate"); !nullish(first) {
		opened, _ := time.Parse(time.DateOnly, text(get(input, "accountOpenedOn")))
		start, _ := time.Parse(time.DateOnly, text(first))
		mature = func(offset int) bool { return !start.AddDate(offset, 0, 0).Before(opened.AddDate(15, 0, 0)) }
	}
	perYear := arrayOf()
	var total, atRetirement, firstAmount float64
	var yearsToExhaust, lastTransferYear int
	for i := 0; i < years && total < available; i++ {
		var amount float64
		if mature(i) {
			amount = min(annual(i), available-total)
		}
		if i == 0 {
			firstAmount = amount
		}
		perYear.items = append(perYear.items, amount/100)
		total += amount
		if amount > 0 {
			lastTransferYear = i + 1
			if i <= toRetirement {
				atRetirement += amount / 100 * math.Pow(1+growth, float64(toRetirement-i))
			}
		}
		if total == available {
			yearsToExhaust = i + 1
		}
	}
	return objectOf(
		entry{"annualRolloverLimit", annual(0) / 100}, entry{"eligibleNow", mature(0)},
		entry{"availableNow", firstAmount / 100}, entry{"perYearRollover", perYear},
		entry{"lastTransferYear", float64(lastTransferYear)}, entry{"yearsToExhaust", float64(yearsToExhaust)},
		entry{"totalRolledOver", total / 100}, entry{"lifetimeRoomAtStart", room / 100},
		entry{"lifetimeCapRemaining", (room - total) / 100}, entry{"blockedByLifetimeCap", eligibleAssets > room},
		entry{"blockedBySeasoning", recent > 0}, entry{"earnedIncomeConstrained", income < cents(number(ctx.tax_limits_getIRALimit(beneficiaryAge)))},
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
