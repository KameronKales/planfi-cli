package specialist

import (
	"fmt"
	"math"
	"math/big"
)

var (
	bigZero        = big.NewInt(0)
	bigTwo         = big.NewInt(2)
	bigFour        = big.NewInt(4)
	bigTwelve      = big.NewInt(12)
	bigHundred     = big.NewInt(100)
	bigTenThousand = big.NewInt(10000)
)

// MarketplacePovertyLineCents returns the 2025 HHS Federal Poverty Level
// governing 2026 ACA Marketplace coverage in exact integer cents.
func MarketplacePovertyLineCents(state string, people int) int64 {
	return int64(math.Round(marketplacePovertyLine(state, people) * 100))
}

// MarketplaceContributionRateBps computes the Form 8962 Worksheet 2 floored
// FPL percentage and IRS Rev. Proc. 2025-25 applicable percentage in basis
// points (1 bp = 0.01%). Exact integer-cent boundary checks (< 100% FPL and
// > 400% FPL) run before flooring so one cent over 400% FPL is ineligible.
func MarketplaceContributionRateBps(magiCents, fplCents int64) (fplPercentWhole int, rateBps int, eligible bool) {
	if fplCents <= 0 || magiCents < 0 {
		return 0, 0, false
	}
	magi := big.NewInt(magiCents)
	fpl := big.NewInt(fplCents)
	wholeBig := new(big.Int).Quo(new(big.Int).Mul(magi, bigHundred), fpl)
	whole := int(wholeBig.Int64())

	if magi.Cmp(fpl) < 0 {
		return whole, 0, false
	}
	fourFpl := new(big.Int).Mul(fpl, bigFour)
	if magi.Cmp(fourFpl) > 0 {
		return whole, 0, false
	}
	rateVal := marketplaceContributionRate(float64(whole))
	if nullish(rateVal) {
		return whole, 0, false
	}
	return whole, int(math.Round(number(rateVal) * 10000)), true
}

// MarketplaceThresholdRateBps returns the 2026 IRS Rev. Proc. 2025-25
// applicable percentage in basis points for an integer FPL percentage in
// [100, 400].
func MarketplaceThresholdRateBps(fplPercent int) (int, bool) {
	rateVal := marketplaceContributionRate(float64(fplPercent))
	if nullish(rateVal) {
		return 0, false
	}
	return int(math.Round(number(rateVal) * 10000)), true
}

// AnnualRequiredContributionCents returns roundHalfAwayFromZero(magiCents * rateBps / 10000).
func AnnualRequiredContributionCents(magiCents int64, rateBps int) int64 {
	num := new(big.Int).Mul(big.NewInt(magiCents), big.NewInt(int64(rateBps)))
	return roundDivHalfAwayInt64(num, bigTenThousand)
}

// InstallmentCents splits an annual cent total into exact calendar-month
// installments (month 1..12) using the same cumulative half-away-from-zero
// difference rule as household_rmd.go so twelve months sum exactly to annualCents.
func InstallmentCents(annualCents int64, month int) int64 {
	a := big.NewInt(annualCents)
	cur := roundDivHalfAwayInt64(new(big.Int).Mul(a, big.NewInt(int64(month))), bigTwelve)
	prev := roundDivHalfAwayInt64(new(big.Int).Mul(a, big.NewInt(int64(month-1))), bigTwelve)
	return cur - prev
}

// FederalOrdinaryTax2026Cents computes 2026 federal ordinary income tax
// (IRS Rev. Proc. 2025-32 standard deduction + brackets) in exact integer cents
// using the embedded 2026 tax tables without duplicating bracket data.
func FederalOrdinaryTax2026Cents(ordinaryIncomeCents int64, filingStatus string) (int64, error) {
	if ordinaryIncomeCents < 0 {
		return 0, fmt.Errorf("ordinary income must be nonnegative: %d", ordinaryIncomeCents)
	}
	stdVal := get(federal_tax_STANDARD_DEDUCTION_2026, filingStatus)
	bracketsVal := get(federal_tax_BRACKETS_2026, filingStatus)
	if nullish(stdVal) || nullish(bracketsVal) {
		return 0, fmt.Errorf("unsupported 2026 federal filing status %q", filingStatus)
	}
	stdCents := int64(math.Round(number(stdVal) * 100))
	if ordinaryIncomeCents <= stdCents {
		return 0, nil
	}
	taxableCents := ordinaryIncomeCents - stdCents

	var prevCapCents int64
	totalTenThousandths := new(big.Int)
	for _, row := range elements(bracketsVal) {
		rateBps := int64(math.Round(number(get(row, "rate")) * 10000))
		upTo := number(get(row, "upTo"))
		if math.IsInf(upTo, 1) {
			slice := taxableCents - prevCapCents
			if slice > 0 {
				totalTenThousandths.Add(totalTenThousandths, new(big.Int).Mul(big.NewInt(slice), big.NewInt(rateBps)))
			}
			break
		}
		capCents := int64(math.Round(upTo * 100))
		if taxableCents <= prevCapCents {
			break
		}
		hi := taxableCents
		if capCents < hi {
			hi = capCents
		}
		slice := hi - prevCapCents
		if slice > 0 {
			totalTenThousandths.Add(totalTenThousandths, new(big.Int).Mul(big.NewInt(slice), big.NewInt(rateBps)))
		}
		prevCapCents = capCents
	}
	return roundDivHalfAwayInt64(totalTenThousandths, bigTenThousand), nil
}

// InflatedMonthlyPremiumCents compounds a 2026-base monthly premium in exact
// integer cents to the target calendar year using exact big.Int rational
// compounding: roundHalfAwayFromZero(baseCents * (10000 + inflationBps)^(year - 2026) / 10000^(year - 2026)).
func InflatedMonthlyPremiumCents(baseCents int64, inflationBps, year int) (int64, error) {
	if baseCents < 0 {
		return 0, fmt.Errorf("monthly premium must be nonnegative: %d", baseCents)
	}
	if inflationBps < 0 {
		return 0, fmt.Errorf("annualPremiumInflationBps must be nonnegative: %d", inflationBps)
	}
	if year <= 2026 || inflationBps == 0 || baseCents == 0 {
		return baseCents, nil
	}
	exp := big.NewInt(int64(year - 2026))
	numPow := new(big.Int).Exp(big.NewInt(int64(10000+inflationBps)), exp, nil)
	denPow := new(big.Int).Exp(bigTenThousand, exp, nil)
	num := new(big.Int).Mul(big.NewInt(baseCents), numPow)
	return roundDivHalfAwayCheckedInt64(num, denPow)
}

func roundDivHalfAwayInt64(num, den *big.Int) int64 {
	v, err := roundDivHalfAwayCheckedInt64(num, den)
	if err != nil {
		panic(err)
	}
	return v
}

func roundDivHalfAwayCheckedInt64(num, den *big.Int) (int64, error) {
	if den.Sign() == 0 {
		return 0, fmt.Errorf("division by zero")
	}
	neg := (num.Sign() < 0) != (den.Sign() < 0)
	absNum := new(big.Int).Abs(num)
	absDen := new(big.Int).Abs(den)
	q, r := new(big.Int).QuoRem(absNum, absDen, new(big.Int))
	twiceR := new(big.Int).Mul(r, bigTwo)
	if twiceR.Cmp(absDen) >= 0 {
		q.Add(q, big.NewInt(1))
	}
	if neg {
		q.Neg(q)
	}
	if !q.IsInt64() {
		return 0, fmt.Errorf("healthcare bridge calculation overflowed int64")
	}
	return q.Int64(), nil
}
