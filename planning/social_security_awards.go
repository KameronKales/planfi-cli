package planning

import (
	"context"
	"errors"
	"fmt"
	"math"
	"math/big"
	"slices"
	"strconv"

	"github.com/KameronKales/planfi-cli/internal/contractjson"
)

// scaledDimes rounds a nonnegative rate down to whole dimes. Splitting the
// quotient from the remainder avoids overflowing the numerator product.
func scaledDimes(dimes int64, numerator, denominator int) int64 {
	n, d := int64(numerator), int64(denominator)
	return (dimes/d)*n + (dimes%d)*n/d
}

// The early own and spouse formulas in RS 00615.101 and .201 compute the
// reduced rate directly. This dime-down equals subtracting the separately
// dime-up money amount of reduction for these dime-denominated inputs.
func earlyClaimDimes(base int64, months, firstDenominator int) int64 {
	if months <= 0 {
		return base
	}
	if months <= 36 {
		return scaledDimes(base, firstDenominator-months, firstDenominator)
	}
	return scaledDimes(base, 240-36*240/firstDenominator-(months-36), 240)
}
func (w claimWorker) ownRate(claim, month int) (own, credits int64) {
	if claim < w.retirementFRA {
		return earlyClaimDimes(w.pia, w.retirementFRA-claim, 180), 0
	}
	// Credits earned in the filing year normally take effect the following
	// January. All earned credits take effect in the month of attaining 70.
	creditEnd := claim
	if month < w.ageOrigin+840 {
		creditEnd = min(claim, month-month%12)
	}
	credits = scaledDimes(w.pia, max(0, creditEnd-w.retirementFRA), 150)
	return w.pia + credits, credits
}

// survivorRate computes the surviving spouse's monthly survivor entitlement
// rate in whole dimes before subtracting own entitlement and before final
// dollar-down payment rounding (POMS RS 00615.301, .320, and .704).
func (w claimWorker) survivorRate(claim int, survivor claimWorker) int64 {
	var base, ribLim int64
	hasRIBLim := false
	if w.death <= claim {
		// Pre-claim worker death: PIA when death < retirement FRA, or PIA plus
		// DRCs accrued through the month before death (capped at age 70).
		drcEnd := min(w.death, w.ageOrigin+840)
		base = w.pia + scaledDimes(w.pia, max(0, drcEnd-w.retirementFRA), 150)
	} else if claim < w.retirementFRA {
		// Deceased claimed early RIB: unreduced widow(er)'s base is 100% of PIA,
		// capped by RIB-LIM = max(deceased reduced RIB, 82.5% of PIA).
		base = w.pia
		own, _ := w.ownRate(claim, w.death)
		ribLim = max(own, scaledDimes(w.pia, 33, 40))
		hasRIBLim = true
	} else {
		// The survivor immediately receives all the deceased's earned credits.
		base = w.pia + scaledDimes(w.pia, claim-w.retirementFRA, 150)
	}
	rate := base
	if w.death < survivor.survivorFRA {
		// Statutory linear reduction from 100% at survivor FRA down to 71.5%
		// at age 60y0m (total reduction 28.5% = 57/200 over survivorFRA - 60y0m).
		totalMonths := survivor.survivorFRA - (survivor.ageOrigin + 720)
		rf := survivor.survivorFRA - w.death
		rate = scaledDimes(base, 200*totalMonths-57*rf, 200*totalMonths)
	}
	if hasRIBLim {
		rate = min(rate, ribLim)
	}
	return rate
}
func payableDimes(rate int64) int64 {
	if rate < 10 {
		return rate
	}
	return rate - rate%10
}
func monthlyClaimPayment(i, month int, w []claimWorker, claims []int) (SocialSecurityClaimingPayment, error) {
	var pay SocialSecurityClaimingPayment
	self := w[i]
	if month >= self.death {
		return pay, nil
	}
	var own, credits, spouse, survivor int64
	if month >= claims[i] {
		own, credits = self.ownRate(claims[i], month)
	}
	if len(w) == 2 {
		other := w[1-i]
		if month >= other.death {
			survivor = max(0, other.survivorRate(claims[1-i], self)-own)
		} else if month >= claims[i] && month >= claims[1-i] {
			start := max(claims[0], claims[1])
			base := max(0, other.pia/2-self.pia)
			spouse = max(0, earlyClaimDimes(base, self.retirementFRA-start, 144)-credits)
		}
	}
	own, spouse, survivor = payableDimes(own), payableDimes(spouse), payableDimes(survivor)
	total := own + spouse + survivor
	if total > math.MaxInt64/10 {
		return pay, contractjson.At("spouses", errors.New("monthly benefit exceeds signed 64-bit cents"))
	}
	return SocialSecurityClaimingPayment{USDFromCents(own * 10), USDFromCents(spouse * 10), USDFromCents(survivor * 10), USDFromCents(total * 10)}, nil
}

type claimingBaseline struct {
	ready bool
	cents []int64
	pv    []big.Float
}

func (b *claimingBaseline) populate(ctx context.Context, w []claimWorker, origin, lastDeath int, weights claimingDiscounts) error {
	if b.ready {
		return nil
	}
	baseClaims := make([]int, len(w))
	for i := range w {
		baseClaims[i] = w[i].firstLegal
	}
	months := lastDeath - origin
	var lifetime int64
	var pv, discounted big.Float
	if weights != nil {
		b.pv = make([]big.Float, months)
		pv.SetPrec(claimingPVPrecision)
		discounted.SetPrec(claimingPVPrecision)
	} else {
		b.cents = make([]int64, months)
	}
	for month := origin; month < lastDeath; month++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		var monthly int64
		for i := range w {
			pay, err := monthlyClaimPayment(i, month, w, baseClaims)
			if err != nil {
				return err
			}
			if pay.Total.cents > math.MaxInt64-lifetime {
				return contractjson.At("spouses", errors.New("lifetime benefits exceed signed 64-bit cents"))
			}
			lifetime += pay.Total.cents
			monthly += pay.Total.cents
		}
		idx := month - origin
		if weights != nil {
			discounted.SetInt64(monthly)
			discounted.Mul(&discounted, &weights[idx])
			pv.Add(&pv, &discounted)
			b.pv[idx].SetPrec(claimingPVPrecision).Set(&pv)
		} else {
			b.cents[idx] = lifetime
		}
	}
	b.ready = true
	return nil
}

func claimingRow(ctx context.Context, p SocialSecurityClaimPair, w []claimWorker, origin int, global []SocialSecurityClaimingReason, weights claimingDiscounts, baseline *claimingBaseline) (SocialSecurityClaimingRow, error) {
	claims := make([]int, len(w))
	claims[0] = max(w[0].firstLegal, w[0].ageOrigin+p.AAgeMonths)
	row := SocialSecurityClaimingRow{AAgeMonths: p.AAgeMonths, AClaimMonth: claimMonthName(claims[0]), Status: "complete"}
	if len(w) == 2 {
		claims[1] = max(w[1].firstLegal, w[1].ageOrigin+p.BAgeMonths)
		row.BAgeMonths = p.BAgeMonths
		row.BClaimMonth = claimMonthName(claims[1])
	}
	row.Reasons = append(row.Reasons, global...)
	var firstDeath, lastDeath int
	if len(w) == 1 {
		firstDeath, lastDeath = w[0].death, w[0].death
		if w[0].death <= origin {
			row.Reasons = append(row.Reasons, SocialSecurityClaimingReason{"death_before_claim", "/spouses/0/deathMonth", "The worker died on or before the first eligible retirement month."})
		}
	} else {
		firstDeath, lastDeath = min(w[0].death, w[1].death), max(w[0].death, w[1].death)
		for i, person := range w {
			if w[1-i].pia > 0 && person.death > firstDeath && firstDeath < person.ageOrigin+720 {
				row.Reasons = append(row.Reasons, SocialSecurityClaimingReason{"survivor_below_min_age", fmt.Sprintf("/spouses/%d/deathMonth", 1-i), "The surviving spouse is below age 60 at the first death."})
			}
		}
		if lastDeath <= origin {
			row.Reasons = append(row.Reasons, SocialSecurityClaimingReason{"death_before_eligibility", "/spouses/0/deathMonth", "Both spouses die before either reaches benefit eligibility."})
		}
	}
	if len(row.Reasons) > 0 {
		row.Status = "unsupported"
		return row, nil
	}
	if err := baseline.populate(ctx, w, origin, lastDeath, weights); err != nil {
		return row, err
	}
	var prior []SocialSecurityClaimingPayment
	var lifetime int64
	var pv, discounted big.Float
	pv.SetPrec(claimingPVPrecision)
	discounted.SetPrec(claimingPVPrecision)
	var fellBehind bool
	var breakEvenMonth *string
	for month := origin; month < lastDeath; month++ {
		if err := ctx.Err(); err != nil {
			return row, err
		}
		payments := make([]SocialSecurityClaimingPayment, len(w))
		var monthly int64
		for i := range w {
			pay, err := monthlyClaimPayment(i, month, w, claims)
			if err != nil {
				return row, err
			}
			payments[i] = pay
			if pay.Total.cents > math.MaxInt64-lifetime {
				return row, contractjson.At("spouses", errors.New("lifetime benefits exceed signed 64-bit cents"))
			}
			lifetime += pay.Total.cents
			monthly += pay.Total.cents
		}
		idx := month - origin
		if weights != nil {
			discounted.SetInt64(monthly)
			discounted.Mul(&discounted, &weights[idx])
			pv.Add(&pv, &discounted)
		}
		var cmp int
		if weights != nil {
			cmp = pv.Cmp(&baseline.pv[idx])
		} else if lifetime < baseline.cents[idx] {
			cmp = -1
		} else if lifetime > baseline.cents[idx] {
			cmp = 1
		}
		if cmp < 0 {
			fellBehind = true
		} else if fellBehind && breakEvenMonth == nil {
			date := claimMonthName(month)
			breakEvenMonth = &date
		}
		if month == origin || month == firstDeath || !slices.Equal(payments, prior) {
			date := claimMonthName(month)
			if len(row.Periods) > 0 {
				row.Periods[len(row.Periods)-1].EndMonth = date
			}
			row.Periods = append(row.Periods, SocialSecurityClaimingPeriod{StartMonth: date, Recipients: payments})
			prior = payments
		}
	}
	if !fellBehind {
		date := claimMonthName(origin)
		breakEvenMonth = &date
	}
	row.Periods[len(row.Periods)-1].EndMonth = claimMonthName(lastDeath)
	gross := USDFromCents(lifetime)
	present := gross
	if weights != nil {
		pv.Add(&pv, big.NewFloat(0.5))
		cents, _ := pv.Int(nil)
		if !cents.IsInt64() {
			return row, contractjson.At("spouses", errors.New("present value exceeds signed 64-bit cents"))
		}
		present = USDFromCents(cents.Int64())
	}
	row.LifetimeBenefits = &gross
	row.PresentValue = &present
	row.BreakEvenVsEarliestMonth = breakEvenMonth
	return row, nil
}

// Keep exact integer cents on input and enough precision to rank large
// discounted ledgers without float64's loss of whole cents above 2^53.
const claimingPVPrecision = 192

type claimingDiscounts []big.Float

func newClaimingDiscounts(rate float64, months int) claimingDiscounts {
	f := func() *big.Float { return new(big.Float).SetPrec(claimingPVPrecision) }
	annual, _ := new(big.Rat).SetString(strconv.FormatFloat(rate, 'g', -1, 64))
	annual.Add(annual, big.NewRat(1, 1))
	annualFactor := f().SetRat(annual)
	root := f().SetFloat64(math.Pow(1+rate, 1.0/12))
	// Newton's method for the twelfth root, seeded with binary64. Three
	// quadratic iterations exceed the 192-bit working precision.
	eleventh, next := f(), f()
	for range 3 {
		eleventh.SetInt64(1)
		for range 11 {
			eleventh.Mul(eleventh, root)
		}
		next.Quo(annualFactor, eleventh)
		eleventh.Mul(root, big.NewFloat(11))
		root.Add(next, eleventh).Quo(root, big.NewFloat(12))
	}
	weights := make(claimingDiscounts, months)
	weights[0].SetPrec(claimingPVPrecision).SetInt64(1)
	for i := 1; i < months; i++ {
		weights[i].SetPrec(claimingPVPrecision)
		if i%12 == 0 {
			weights[i].Quo(&weights[i-12], annualFactor)
		} else {
			weights[i].Quo(&weights[i-1], root)
		}
	}
	return weights
}
