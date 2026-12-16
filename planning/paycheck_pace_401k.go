package planning

import (
	"errors"
	"fmt"
	"math"
	"math/big"

	"github.com/KameronKales/planfi-cli/internal/specialist"
)

type paycheck401kEvaluation struct {
	result                 Paycheck401kResult
	taxExcludedPreTaxCents int64
	warnings               []PaycheckWarning
}

// paycheck401kLimitsForAge resolves the statutory 2026 base elective deferral
// limit ($24,500.00) and age-based catch-up limit ($0, $8,000.00, or $11,250.00
// for ages 60-63 under SECURE 2.0 §109) in exact integer cents.
func paycheck401kLimitsForAge(age int, limits specialist.PaycheckLimits2026) (baseLimit, catchupLimit int64) {
	baseLimit = limits.ElectiveDeferral401kCents
	switch {
	case age >= 60 && age <= 63:
		catchupLimit = limits.SuperCatchup401k60To63Cents
	case age >= 50:
		catchupLimit = limits.Catchup401k50PlusCents
	default:
		catchupLimit = 0
	}
	return baseLimit, catchupLimit
}

// evaluatePaycheck401k runs the exact-cent per-paycheck 401(k) §402(g)/§414(v)/
// §603/employer-match simulation for one earner with k401 != nil.
func evaluatePaycheck401k(earner PaycheckEarnerInput, limits specialist.PaycheckLimits2026) (paycheck401kEvaluation, error) {
	var empty paycheck401kEvaluation
	if earner.K401 == nil {
		return empty, errors.New("k401 input is required")
	}
	k := earner.K401
	var warnings []PaycheckWarning

	baseLimit, catchupLimit := paycheck401kLimitsForAge(earner.Age, limits)
	planOffersRoth := true
	if k.PlanOffersRoth != nil {
		planOffersRoth = *k.PlanOffersRoth
	}
	mandatoryRothCatchup := earner.Age >= 50 &&
		k.PriorYearEmployerFICAWages != nil &&
		k.PriorYearEmployerFICAWages.Cents() > limits.RothCatchupFICAWageThresholdCents

	effectiveCatchupLimit := catchupLimit
	if mandatoryRothCatchup && !planOffersRoth {
		effectiveCatchupLimit = 0
		warnings = append(warnings, PaycheckWarning{
			Code:     PaycheckWarningMandatoryRothCatchupPlanLacks,
			Severity: PaycheckWarningSeverityWarning,
			EarnerID: earner.ID,
			Message:  fmt.Sprintf("SECURE 2.0 §603 requires Roth catch-up contributions (prior-year employer FICA wages exceed $%s), but planOffersRoth is false; effective 401(k) catch-up limit drops to $0.00.", USDFromCents(limits.RothCatchupFICAWageThresholdCents).String()),
		})
	}

	totalElectiveLimit, ok := addCheckedInt64(baseLimit, effectiveCatchupLimit)
	if !ok {
		return empty, errors.New("401(k) elective limit overflows int64 cents")
	}

	var priorPreTax, priorRoth int64
	if earner.PriorEmployer != nil {
		priorPreTax = earner.PriorEmployer.YTDPreTax401k.Cents()
		priorRoth = earner.PriorEmployer.YTDRoth401k.Cents()
	}
	priorEmpYTD, ok := addCheckedInt64(priorPreTax, priorRoth)
	if !ok {
		return empty, errors.New("prior-employer 401(k) YTD deferrals overflow int64 cents")
	}

	currYTDPreTax := k.YTDPreTaxDeferral.Cents()
	currYTDRoth := k.YTDRothDeferral.Cents()
	currEmpYTD, ok := addCheckedInt64(currYTDPreTax, currYTDRoth)
	if !ok {
		return empty, errors.New("current-employer 401(k) YTD deferrals overflow int64 cents")
	}
	combinedYTD, ok := addCheckedInt64(priorEmpYTD, currEmpYTD)
	if !ok {
		return empty, errors.New("combined 401(k) YTD deferrals overflow int64 cents")
	}

	remainingIRSRoom := int64(0)
	if totalElectiveLimit > combinedYTD {
		remainingIRSRoom = totalElectiveLimit - combinedYTD
	}

	currPerPayPreTax := k.CurrentPreTaxPerPaycheck.Cents()
	currPerPayRoth := k.CurrentRothPerPaycheck.Cents()
	currPerPayTotal, ok := addCheckedInt64(currPerPayPreTax, currPerPayRoth)
	if !ok {
		return empty, errors.New("per-paycheck 401(k) deferrals overflow int64 cents")
	}

	cumPreTax, ok := addCheckedInt64(priorPreTax, currYTDPreTax)
	if !ok {
		return empty, errors.New("cumulative pre-tax 401(k) deferrals overflow int64 cents")
	}
	cumRoth, ok := addCheckedInt64(priorRoth, currYTDRoth)
	if !ok {
		return empty, errors.New("cumulative Roth 401(k) deferrals overflow int64 cents")
	}

	var reclassifiedToRoth int64
	if mandatoryRothCatchup && planOffersRoth && cumPreTax > baseLimit {
		ytdOverflow := min(currYTDPreTax, cumPreTax-baseLimit)
		cumPreTax -= ytdOverflow
		cumRoth, ok = addCheckedInt64(cumRoth, ytdOverflow)
		if !ok {
			return empty, errors.New("reclassified Roth 401(k) deferrals overflow int64 cents")
		}
		reclassifiedToRoth, ok = addCheckedInt64(reclassifiedToRoth, ytdOverflow)
		if !ok {
			return empty, errors.New("reclassified Roth catch-up total overflows int64 cents")
		}
	}

	periodDeferrals := make([]int64, earner.RemainingPayPeriods)
	cumCurrentEmp := currEmpYTD
	var irsCapOutPeriod, currEmpCapOutPeriod *int

	for p := 1; p <= earner.RemainingPayPeriods; p++ {
		prevCurr := cumCurrentEmp
		currEmpRoom := int64(0)
		if totalElectiveLimit > cumCurrentEmp {
			currEmpRoom = totalElectiveLimit - cumCurrentEmp
		}
		deferralP := min(currPerPayTotal, currEmpRoom)
		periodDeferrals[p-1] = deferralP

		var preTaxP, rothP int64
		switch {
		case deferralP == 0:
			preTaxP, rothP = 0, 0
		case deferralP == currPerPayTotal:
			preTaxP, rothP = currPerPayPreTax, currPerPayRoth
		default:
			var err error
			preTaxP, err = mulDivHalfAwayInt64(deferralP, currPerPayPreTax, currPerPayTotal)
			if err != nil {
				return empty, fmt.Errorf("split partial cap-out paycheck %d: %w", p, err)
			}
			rothP = deferralP - preTaxP
		}

		if mandatoryRothCatchup && planOffersRoth && preTaxP > 0 {
			preTaxRoom := int64(0)
			if baseLimit > cumPreTax {
				preTaxRoom = baseLimit - cumPreTax
			}
			if preTaxP > preTaxRoom {
				overflow := preTaxP - preTaxRoom
				preTaxP -= overflow
				rothP, ok = addCheckedInt64(rothP, overflow)
				if !ok {
					return empty, errors.New("reclassified period Roth deferral overflows int64 cents")
				}
				reclassifiedToRoth, ok = addCheckedInt64(reclassifiedToRoth, overflow)
				if !ok {
					return empty, errors.New("reclassified Roth catch-up total overflows int64 cents")
				}
			}
		}

		cumPreTax, ok = addCheckedInt64(cumPreTax, preTaxP)
		if !ok {
			return empty, errors.New("projected pre-tax 401(k) deferrals overflow int64 cents")
		}
		cumRoth, ok = addCheckedInt64(cumRoth, rothP)
		if !ok {
			return empty, errors.New("projected Roth 401(k) deferrals overflow int64 cents")
		}
		cumCurrentEmp, ok = addCheckedInt64(cumCurrentEmp, deferralP)
		if !ok {
			return empty, errors.New("projected current-employer 401(k) deferrals overflow int64 cents")
		}

		prevCombined, ok := addCheckedInt64(priorEmpYTD, prevCurr)
		if !ok {
			return empty, errors.New("previous combined 401(k) deferrals overflow int64 cents")
		}
		currCombined, ok := addCheckedInt64(priorEmpYTD, cumCurrentEmp)
		if !ok {
			return empty, errors.New("current combined 401(k) deferrals overflow int64 cents")
		}
		if irsCapOutPeriod == nil && prevCombined < totalElectiveLimit && currCombined >= totalElectiveLimit {
			period := p
			irsCapOutPeriod = &period
		}
		if currEmpCapOutPeriod == nil && prevCurr < totalElectiveLimit && cumCurrentEmp >= totalElectiveLimit {
			period := p
			currEmpCapOutPeriod = &period
		}
	}

	projectedCombined, ok := addCheckedInt64(priorEmpYTD, cumCurrentEmp)
	if !ok {
		return empty, errors.New("projected combined 401(k) deferrals overflow int64 cents")
	}
	var projectedExcess, projectedUnfilled int64
	if projectedCombined > totalElectiveLimit {
		projectedExcess = projectedCombined - totalElectiveLimit
	} else {
		projectedUnfilled = totalElectiveLimit - projectedCombined
	}

	if reclassifiedToRoth > 0 {
		warnings = append(warnings, PaycheckWarning{
			Code:     PaycheckWarningMandatoryRothCatchupReclassified,
			Severity: PaycheckWarningSeverityWarning,
			EarnerID: earner.ID,
			Message:  fmt.Sprintf("SECURE 2.0 §603 reclassifies $%s of pre-tax 401(k) catch-up deferrals above $%s as Roth (post-tax) because prior-year employer FICA wages exceed $%s.", USDFromCents(reclassifiedToRoth).String(), USDFromCents(baseLimit).String(), USDFromCents(limits.RothCatchupFICAWageThresholdCents).String()),
		})
	}
	if earner.Age >= 50 && projectedCombined > baseLimit && k.PriorYearEmployerFICAWages == nil {
		warnings = append(warnings, PaycheckWarning{
			Code:     PaycheckWarningPriorYearFICAWagesNotProvided,
			Severity: PaycheckWarningSeverityWarning,
			EarnerID: earner.ID,
			Message:  fmt.Sprintf("Projected 401(k) deferrals ($%s) include age-50+ catch-up contributions, but priorYearEmployerFicaWages was omitted; SECURE 2.0 §603 mandatory Roth catch-up status (>$%s threshold) was not evaluated.", USDFromCents(projectedCombined).String(), USDFromCents(limits.RothCatchupFICAWageThresholdCents).String()),
		})
	}
	if projectedExcess > 0 {
		warnings = append(warnings, PaycheckWarning{
			Code:     PaycheckWarningProjected402gExcessDeferral,
			Severity: PaycheckWarningSeverityHigh,
			EarnerID: earner.ID,
			Message:  fmt.Sprintf("Projected combined 401(k) deferrals ($%s) exceed the $%s IRC §402(g)/§414(v) limit by $%s.", USDFromCents(projectedCombined).String(), USDFromCents(totalElectiveLimit).String(), USDFromCents(projectedExcess).String()),
		})
	}

	// IRC §415(c) annual additions cap at current employer.
	remGross, ok := mulCheckedInt64(int64(earner.RemainingPayPeriods), earner.GrossPerPaycheck.Cents())
	if !ok {
		return empty, errors.New("remaining gross wages overflow int64 cents")
	}
	annualRegGross, ok := addCheckedInt64(earner.YTDGross.Cents(), remGross)
	if !ok {
		return empty, errors.New("current-employer annual gross wages overflow int64 cents")
	}
	currentEmpAnnualGross, ok := addCheckedInt64(annualRegGross, earner.ExpectedSupplementalPay.Cents())
	if !ok {
		return empty, errors.New("current-employer total annual gross wages overflow int64 cents")
	}
	sec415cCap, ok := addCheckedInt64(min(currentEmpAnnualGross, limits.DefinedContributionAnnualAdditionsCents), effectiveCatchupLimit)
	if !ok {
		return empty, errors.New("IRC §415(c) annual additions cap overflows int64 cents")
	}

	remainingEmployee := cumCurrentEmp - currEmpYTD
	var currentPaceRemainingMatch int64
	var section415cCapReached bool

	if k.EmployerMatch != nil {
		var err error
		currentPaceRemainingMatch, section415cCapReached, err = simulatePaycheck401kMatch(
			earner, k, limits, sec415cCap, periodDeferrals, currEmpYTD, remainingEmployee,
		)
		if err != nil {
			return empty, err
		}
	} else {
		totalAdditions, ok := addCheckedInt64(currEmpYTD, k.YTDEmployerMatch.Cents())
		if !ok {
			return empty, errors.New("401(k) YTD annual additions overflow int64 cents")
		}
		totalAdditions, ok = addCheckedInt64(totalAdditions, remainingEmployee)
		if !ok {
			return empty, errors.New("401(k) projected annual additions overflow int64 cents")
		}
		section415cCapReached = totalAdditions > sec415cCap
	}

	if section415cCapReached {
		warnings = append(warnings, PaycheckWarning{
			Code:     PaycheckWarningSection415cCapReached,
			Severity: PaycheckWarningSeverityWarning,
			EarnerID: earner.ID,
			Message:  fmt.Sprintf("Current-employer 401(k) annual additions reached the $%s IRC §415(c) limit.", USDFromCents(sec415cCap).String()),
		})
	}

	// Match forfeiture diff when hasTrueUp == false.
	plannedRemainingDeferral := min(remainingEmployee, remainingIRSRoom)
	var projectedForfeitedMatch int64
	if k.EmployerMatch != nil && !k.EmployerMatch.HasTrueUp && earner.RemainingPayPeriods > 0 && plannedRemainingDeferral > 0 {
		n := int64(earner.RemainingPayPeriods)
		base := plannedRemainingDeferral / n
		rem := plannedRemainingDeferral % n
		evenDeferrals := make([]int64, earner.RemainingPayPeriods)
		for idx := 0; idx < earner.RemainingPayPeriods; idx++ {
			evenDeferrals[idx] = base
			if int64(idx) < rem {
				evenDeferrals[idx]++
			}
		}
		evenPaceRemainingMatch, _, err := simulatePaycheck401kMatch(
			earner, k, limits, sec415cCap, evenDeferrals, currEmpYTD, plannedRemainingDeferral,
		)
		if err != nil {
			return empty, err
		}
		if evenPaceRemainingMatch > currentPaceRemainingMatch {
			projectedForfeitedMatch = evenPaceRemainingMatch - currentPaceRemainingMatch
		}
		if projectedForfeitedMatch > 0 {
			warnings = append(warnings, PaycheckWarning{
				Code:     PaycheckWarningEarly401kCapOutMatchForfeiture,
				Severity: PaycheckWarningSeverityWarning,
				EarnerID: earner.ID,
				Message:  fmt.Sprintf("Capping out 401(k) deferrals early without an employer match true-up forfeits an estimated $%s in remaining employer match.", USDFromCents(projectedForfeitedMatch).String()),
			})
		}
	}

	// Tax-excluded pre-tax 401(k) deferral (IRC §402(g)(1) & §414(v)(7)).
	maxPreTaxAllowed := totalElectiveLimit
	if mandatoryRothCatchup {
		maxPreTaxAllowed = baseLimit
	}
	taxExcludedPreTax := min(cumPreTax, maxPreTaxAllowed)

	var recommendedPerPaycheck *USD
	var recommendedRemainderCents int64
	if earner.RemainingPayPeriods > 0 {
		n := int64(earner.RemainingPayPeriods)
		rec := USDFromCents(remainingIRSRoom / n)
		recommendedPerPaycheck = &rec
		recommendedRemainderCents = remainingIRSRoom % n
	}

	var minimumForFullMatch *USD
	if k.EmployerMatch != nil {
		var sum int64
		for _, tier := range k.EmployerMatch.Tiers {
			tierAmt, err := specialist.MulBpsHalfUp(earner.GrossPerPaycheck.Cents(), tier.UpToGrossPctBps)
			if err != nil {
				return empty, fmt.Errorf("compute minimum per-paycheck deferral for full match: %w", err)
			}
			sum, ok = addCheckedInt64(sum, tierAmt)
			if !ok {
				return empty, errors.New("minimum per-paycheck deferral for full match overflows int64 cents")
			}
		}
		v := USDFromCents(sum)
		minimumForFullMatch = &v
	}

	return paycheck401kEvaluation{
		result: Paycheck401kResult{
			BaseLimit:                            USDFromCents(baseLimit),
			CatchupLimit:                         USDFromCents(catchupLimit),
			EffectiveCatchupLimit:                USDFromCents(effectiveCatchupLimit),
			TotalElectiveLimit:                   USDFromCents(totalElectiveLimit),
			MandatoryRothCatchup:                 mandatoryRothCatchup,
			ReclassifiedToRothCatchup:            USDFromCents(reclassifiedToRoth),
			CombinedYTDDeferrals:                 USDFromCents(combinedYTD),
			ProjectedCurrentEmployerDeferrals:    USDFromCents(cumCurrentEmp),
			ProjectedCombinedDeferrals:           USDFromCents(projectedCombined),
			ProjectedCombinedPreTaxDeferrals:     USDFromCents(cumPreTax),
			ProjectedCombinedRothDeferrals:       USDFromCents(cumRoth),
			RemainingIRSRoom:                     USDFromCents(remainingIRSRoom),
			ProjectedUnfilledRoom:                USDFromCents(projectedUnfilled),
			ProjectedExcessDeferral:              USDFromCents(projectedExcess),
			IRSCapOutPayPeriod:                   irsCapOutPeriod,
			CurrentEmployerCapOutPayPeriod:       currEmpCapOutPeriod,
			RecommendedPerPaycheckToHitCap:       recommendedPerPaycheck,
			RecommendedPerPaycheckRemainderCents: recommendedRemainderCents,
			ProjectedRemainingEmployerMatch:      USDFromCents(currentPaceRemainingMatch),
			ProjectedForfeitedEmployerMatch:      USDFromCents(projectedForfeitedMatch),
			MinimumPerPaycheckForFullMatch:       minimumForFullMatch,
		},
		taxExcludedPreTaxCents: taxExcludedPreTax,
		warnings:               warnings,
	}, nil
}

func simulatePaycheck401kMatch(
	earner PaycheckEarnerInput,
	k *Paycheck401kInput,
	limits specialist.PaycheckLimits2026,
	sec415cCap int64,
	periodDeferrals []int64,
	currEmpYTD int64,
	totalRemainingEmployee int64,
) (totalMatch int64, section415cCapReached bool, err error) {
	ytdAdditions, ok := addCheckedInt64(currEmpYTD, k.YTDEmployerMatch.Cents())
	if !ok {
		return 0, false, errors.New("401(k) YTD annual additions overflow int64 cents")
	}
	additionsBeforeMatch, ok := addCheckedInt64(ytdAdditions, totalRemainingEmployee)
	if !ok {
		return 0, false, errors.New("401(k) annual additions before match overflow int64 cents")
	}

	matchRoom415c := int64(0)
	if sec415cCap > additionsBeforeMatch {
		matchRoom415c = sec415cCap - additionsBeforeMatch
	}
	if additionsBeforeMatch > sec415cCap {
		section415cCapReached = true
	}

	grossPerPay := earner.GrossPerPaycheck.Cents()
	ytdGross := earner.YTDGross.Cents()
	compLimit := limits.QualifiedPlanCompensationLimitCents

	for p := 1; p <= len(periodDeferrals); p++ {
		elapsedGross, ok := mulCheckedInt64(int64(p-1), grossPerPay)
		if !ok {
			return 0, false, errors.New("elapsed gross compensation overflows int64 cents")
		}
		priorComp, ok := addCheckedInt64(ytdGross, elapsedGross)
		if !ok {
			return 0, false, errors.New("cumulative current-employer compensation overflows int64 cents")
		}
		compRoom := int64(0)
		if compLimit > priorComp {
			compRoom = compLimit - priorComp
		}
		matchableComp := min(grossPerPay, compRoom)

		remDef := periodDeferrals[p-1]
		var matchP int64
		for _, tier := range k.EmployerMatch.Tiers {
			if remDef <= 0 || matchableComp <= 0 {
				break
			}
			tierCap, mulErr := specialist.MulBpsHalfUp(matchableComp, tier.UpToGrossPctBps)
			if mulErr != nil {
				return 0, false, fmt.Errorf("compute employer match tier cap: %w", mulErr)
			}
			matched := min(remDef, tierCap)
			tierMatch, mulErr := specialist.MulBpsHalfUp(matched, tier.MatchRateBps)
			if mulErr != nil {
				return 0, false, fmt.Errorf("compute employer match tier amount: %w", mulErr)
			}
			matchP, ok = addCheckedInt64(matchP, tierMatch)
			if !ok {
				return 0, false, errors.New("period employer match overflows int64 cents")
			}
			remDef -= matched
		}

		if matchP > matchRoom415c {
			matchP = matchRoom415c
			section415cCapReached = true
		}
		matchRoom415c -= matchP
		totalMatch, ok = addCheckedInt64(totalMatch, matchP)
		if !ok {
			return 0, false, errors.New("total projected employer match overflows int64 cents")
		}
	}

	return totalMatch, section415cCapReached, nil
}

// mulDivHalfAwayInt64 computes roundHalfAwayFromZero(a * b / den) for
// nonnegative integers using exact math/big arithmetic.
func mulDivHalfAwayInt64(a, b, den int64) (int64, error) {
	if den <= 0 {
		return 0, fmt.Errorf("denominator must be positive: %d", den)
	}
	if a == 0 || b == 0 {
		return 0, nil
	}
	num := new(big.Int).Mul(big.NewInt(a), big.NewInt(b))
	denBig := big.NewInt(den)
	q, r := new(big.Int).QuoRem(num, denBig, new(big.Int))
	absR := new(big.Int).Abs(r)
	twiceR := new(big.Int).Lsh(absR, 1)
	if twiceR.Cmp(denBig) >= 0 {
		if num.Sign() < 0 {
			q.Sub(q, big.NewInt(1))
		} else {
			q.Add(q, big.NewInt(1))
		}
	}
	if !q.IsInt64() {
		return 0, errors.New("rounded quotient overflows int64")
	}
	return q.Int64(), nil
}

func mulCheckedInt64(a, b int64) (int64, bool) {
	if a == 0 || b == 0 {
		return 0, true
	}
	if a == math.MinInt64 && b == -1 || b == math.MinInt64 && a == -1 {
		return 0, false
	}
	prod := a * b
	if prod/b != a {
		return 0, false
	}
	return prod, true
}
