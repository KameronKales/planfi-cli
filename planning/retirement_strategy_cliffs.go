package planning

import (
	"fmt"

	"github.com/KameronKales/planfi-cli/internal/specialist"
)

// lookupYearIRMAA prices Step 2 Medicare Part B + Part D IRMAA surcharges for
// calendarYear from the 2-year lookback MAGI stored in magiHistory[y-2].
func lookupYearIRMAA(v validatedRetirementStrategy, calendarYear int, magiHistory map[int]int64) (yearIRMAALookup, error) {
	enrollees := activeMedicareEnrolleeCount(v.medicare, calendarYear)
	if enrollees == 0 {
		return yearIRMAALookup{ruleBasis: specialist.IRMAABasisNotApplicable}, nil
	}
	lookbackYear := calendarYear - 2
	lookbackMagi, ok := magiHistory[lookbackYear]
	if !ok {
		return yearIRMAALookup{}, fmt.Errorf("missing 2-year lookback MAGI for income year %d", lookbackYear)
	}
	res, err := specialist.MedicareIRMAACents(
		calendarYear,
		v.filingStatus,
		lookbackMagi,
		enrollees,
		v.inflationBps,
		v.healthcareInflationBps,
		v.irmaaIndexing,
	)
	if err != nil {
		return yearIRMAALookup{}, err
	}
	u := USDFromCents(lookbackMagi)
	return yearIRMAALookup{
		lookbackYear: lookbackYear,
		lookbackMAGI: &u,
		tier:         res.Tier,
		surcharge:    res.AnnualSurchargeCents,
		ruleBasis:    res.RuleBasis,
	}, nil
}

type yearACAContext struct {
	active          bool
	calendarYear    int
	state           string
	householdSize   int
	inflationBps    int
	benchmarkCents  int64
	enrollmentCents int64
	fourHundredFPL  int64
	ruleBasis       string
}

func resolveYearACAContext(v validatedRetirementStrategy, calendarYear, yearIdx int) (yearACAContext, error) {
	if v.aca == nil || calendarYear < v.aca.startYear || calendarYear > v.aca.endYear {
		return yearACAContext{
			active:    false,
			ruleBasis: specialist.TaxRuleBasisNotApplicable,
		}, nil
	}
	benchmarkCents, err := specialist.ScaleCentsHalfUp(v.aca.annualBenchmarkCents, v.healthcareInflationBps, yearIdx)
	if err != nil {
		return yearACAContext{}, err
	}
	enrollmentCents, err := specialist.ScaleCentsHalfUp(v.aca.annualEnrollmentCents, v.healthcareInflationBps, yearIdx)
	if err != nil {
		return yearACAContext{}, err
	}
	fourHundredFPL, basis, err := specialist.Marketplace400FPLCents(calendarYear, v.aca.state, v.aca.householdSize, v.inflationBps)
	if err != nil {
		return yearACAContext{}, err
	}
	return yearACAContext{
		active:          true,
		calendarYear:    calendarYear,
		state:           v.aca.state,
		householdSize:   v.aca.householdSize,
		inflationBps:    v.inflationBps,
		benchmarkCents:  benchmarkCents,
		enrollmentCents: enrollmentCents,
		fourHundredFPL:  fourHundredFPL,
		ruleBasis:       basis,
	}, nil
}

func (a yearACAContext) evaluate(magi int64) (acaGross, acaCredit, acaNet int64, cliffCrossed bool, ruleBasis string, err error) {
	if !a.active {
		return 0, 0, 0, false, specialist.TaxRuleBasisNotApplicable, nil
	}
	ptc, err := specialist.MarketplacePTCCents(
		a.calendarYear,
		a.state,
		a.householdSize,
		a.inflationBps,
		magi,
		a.benchmarkCents,
		a.enrollmentCents,
	)
	if err != nil {
		return 0, 0, 0, false, "", err
	}
	return a.enrollmentCents, ptc.AnnualCreditCents, ptc.AnnualNetPremiumCents, ptc.CliffCrossed, ptc.RuleBasis, nil
}

// evaluateYearWithdrawal evaluates Step 4 withdrawals coupled with IRC §86
// Social Security taxation, federal ordinary/LTCG tax, and ACA Marketplace PTC.
func evaluateYearWithdrawal(
	w int64,
	order string,
	availCash, availTaxable, availBasis, availPretax, availRoth int64,
	inflows, otherOrd, rmdTotal, ssGross, taxExempt int64,
	filingStatus string,
	eligibleSeniors int,
	taxRules specialist.FederalRetirementTaxRules,
	aca yearACAContext,
) (spendingEval, error) {
	ev, err := evaluateCoreWithdrawal(
		w, order,
		availCash, availTaxable, availBasis, availPretax, availRoth,
		inflows, otherOrd, rmdTotal, ssGross, taxExempt,
		filingStatus, eligibleSeniors, taxRules,
	)
	if err != nil {
		return spendingEval{}, err
	}
	if !aca.active {
		return ev, nil
	}
	acaGross, acaCredit, acaNet, acaCliff, acaBasis, err := aca.evaluate(ev.magi)
	if err != nil {
		return spendingEval{}, err
	}
	netProceeds, err := rsSub(ev.netProceeds, acaNet)
	if err != nil {
		return spendingEval{}, err
	}
	ev.acaGross = acaGross
	ev.acaCredit = acaCredit
	ev.acaNet = acaNet
	ev.acaCliffCross = acaCliff
	ev.acaRuleBasis = acaBasis
	ev.netProceeds = netProceeds
	return ev, nil
}

// solveYearSpendingTwoInterval solves Step 4 spending + federal tax + ACA net
// premium using a discontinuity-safe two-interval binary search across the ACA
// 400% FPL subsidy cliff:
//
//  1. Interval A: [0, W_max_at_400fpl] where MAGI <= 400% FPL (subsidized).
//     If feasible, return the exact cent-minimal W in this interval.
//  2. Interval B: [W_max_at_400fpl + 1, totalAvail] where MAGI > 400% FPL
//     (unsubsidized). If netProceeds(totalAvail) < cashTarget, draw all assets.
func solveYearSpendingTwoInterval(
	totalAvail, cashTarget int64,
	aca yearACAContext,
	evalAt func(int64) (spendingEval, error),
) (spendingEval, error) {
	if !aca.active {
		return solveCoreYearSpending(totalAvail, cashTarget, evalAt)
	}

	ev0, err := evalAt(0)
	if err != nil {
		return spendingEval{}, err
	}
	if ev0.netProceeds >= cashTarget || totalAvail == 0 {
		return ev0, nil
	}

	// If W=0 already exceeds 400% FPL, the entire domain is unsubsidized and monotonic.
	if ev0.magi > aca.fourHundredFPL {
		return solveCoreYearSpending(totalAvail, cashTarget, evalAt)
	}

	evMax, err := evalAt(totalAvail)
	if err != nil {
		return spendingEval{}, err
	}
	// If even drawing all assets stays <= 400% FPL, there is no cliff crossing.
	if evMax.magi <= aca.fourHundredFPL {
		if evMax.netProceeds < cashTarget {
			return evMax, nil
		}
		return binarySearchSpendingMin(1, totalAvail, cashTarget, evalAt)
	}

	// Find W_max_at_400fpl = largest W in [0, totalAvail] with MAGI(W) <= 400% FPL.
	lo, hi := int64(0), totalAvail
	for lo < hi {
		mid := lo + (hi-lo+1)/2
		ev, err := evalAt(mid)
		if err != nil {
			return spendingEval{}, err
		}
		if ev.magi <= aca.fourHundredFPL {
			lo = mid
		} else {
			hi = mid - 1
		}
	}
	wMaxSub := lo

	// Interval A: [0, wMaxSub] (subsidized).
	evSubMax, err := evalAt(wMaxSub)
	if err != nil {
		return spendingEval{}, err
	}
	if evSubMax.netProceeds >= cashTarget {
		if wMaxSub == 0 {
			return evSubMax, nil
		}
		return binarySearchSpendingMin(1, wMaxSub, cashTarget, evalAt)
	}

	// Interval B: [wMaxSub + 1, totalAvail] (unsubsidized).
	if evMax.netProceeds < cashTarget {
		return evMax, nil
	}
	return binarySearchSpendingMin(wMaxSub+1, totalAvail, cashTarget, evalAt)
}

func binarySearchSpendingMin(lo, hi, cashTarget int64, evalAt func(int64) (spendingEval, error)) (spendingEval, error) {
	for lo < hi {
		mid := lo + (hi-lo)/2
		ev, err := evalAt(mid)
		if err != nil {
			return spendingEval{}, err
		}
		if ev.netProceeds >= cashTarget {
			hi = mid
		} else {
			lo = mid + 1
		}
	}
	return evalAt(lo)
}

type rothConversionOutcome struct {
	grossConversion   int64
	netToRoth         int64
	capReason         string
	extraCashDraw     int64
	extraTaxableDraw  int64
	extraTaxableBasis int64
	extraRealizedLTCG int64
	newSurplus        int64
	finalEval         spendingEval
}

type rothTaxACAEval struct {
	extraBasis    int64
	extraLTCG     int64
	ssTaxable     int64
	ordGross      int64
	magi          int64
	tax           specialist.FederalTaxBreakdownCents
	acaGross      int64
	acaCredit     int64
	acaNet        int64
	acaCliffCross bool
	acaRuleBasis  string
	extraCost     int64
}

type rothCandidateEval struct {
	feasible          bool
	affordable        bool
	acaOK             bool
	irmaaOK           bool
	bracketOK         bool
	netToRoth         int64
	extraCashDraw     int64
	extraTaxableDraw  int64
	extraTaxableBasis int64
	extraRealizedLTCG int64
	newSurplus        int64
	state             rothTaxACAEval
}

// solveYearRothConversion runs Step 5: outer integer-cent binary search for the
// maximum multi-year Roth conversion satisfying targetBracketRateBps,
// avoidIrmaaTier (y+2 lookback), avoidAcaCliff, maxAnnualConversion, and
// outside/withhold tax payment affordability.
func solveYearRothConversion(
	v validatedRetirementStrategy,
	rc *validatedRothConfig,
	calendarYear int,
	taxRules specialist.FederalRetirementTaxRules,
	eligibleSeniors int,
	aca yearACAContext,
	otherOrd, rmdTotal, ssGross, taxExempt int64,
	chosenEval spendingEval,
	baseSurplus int64,
	remCash, remTaxable, remTaxableBasis, remPretax int64,
) (rothConversionOutcome, error) {
	noop := rothConversionOutcome{
		grossConversion: 0,
		netToRoth:       0,
		capReason:       RetirementRothCapNone,
		newSurplus:      baseSurplus,
		finalEval:       chosenEval,
	}
	if rc == nil || calendarYear < rc.startYear || calendarYear > rc.endYear || remPretax <= 0 {
		return noop, nil
	}

	var (
		hasBracketCap bool
		bracketTop    int64
	)
	if rc.targetBracketRateBps != nil {
		top, ok := taxRules.BracketTopCents(*rc.targetBracketRateBps)
		if !ok {
			return rothConversionOutcome{}, fmt.Errorf("no finite ordinary tax bracket top for %d bps", *rc.targetBracketRateBps)
		}
		hasBracketCap = true
		bracketTop = top
	}

	var (
		hasIRMAACap  bool
		irmaaCeiling int64
	)
	if rc.avoidIrmaaTier > 0 && activeMedicareEnrolleeCount(v.medicare, calendarYear+2) > 0 {
		ceil, _, err := specialist.MedicareIRMAASafeCeilingCents(
			calendarYear+2,
			v.filingStatus,
			rc.avoidIrmaaTier,
			v.inflationBps,
			v.irmaaIndexing,
		)
		if err != nil {
			return rothConversionOutcome{}, err
		}
		hasIRMAACap = true
		irmaaCeiling = ceil
	}

	hasACACap := rc.avoidAcaCliff && aca.active
	acaCeiling := aca.fourHundredFPL

	hasAnnualCap := rc.maxAnnualCents != nil
	upperC := remPretax
	if hasAnnualCap && *rc.maxAnnualCents < upperC {
		upperC = *rc.maxAnnualCents
	}

	baseCost, err := rsAdd(chosenEval.tax.TotalTaxCents, chosenEval.acaNet)
	if err != nil {
		return rothConversionOutcome{}, err
	}
	availCashAndSurplus, err := rsAdd(baseSurplus, remCash)
	if err != nil {
		return rothConversionOutcome{}, err
	}

	evalTaxACA := func(c, extraT int64) (rothTaxACAEval, error) {
		var extraBasis, extraLTCG int64
		if extraT > 0 && remTaxable > 0 {
			bp, err := rsProportionalBasis(extraT, remTaxableBasis, remTaxable)
			if err != nil {
				return rothTaxACAEval{}, err
			}
			extraBasis = bp
			extraLTCG = extraT - bp
		}
		totalLTCG, err := rsAdd(chosenEval.draw.realizedLTCG, extraLTCG)
		if err != nil {
			return rothTaxACAEval{}, err
		}
		nonSSOrd, err := rsAdd4(otherOrd, rmdTotal, chosenEval.draw.pretaxDraw, c)
		if err != nil {
			return rothTaxACAEval{}, err
		}
		ssTaxRes, err := specialist.TaxableSocialSecurityCents(nonSSOrd, totalLTCG, taxExempt, ssGross, v.filingStatus)
		if err != nil {
			return rothTaxACAEval{}, err
		}
		ordGross, err := rsAdd(nonSSOrd, ssTaxRes.TaxableCents)
		if err != nil {
			return rothTaxACAEval{}, err
		}
		magi, err := rsAdd3(ordGross, totalLTCG, taxExempt)
		if err != nil {
			return rothTaxACAEval{}, err
		}
		taxBreakdown, err := taxRules.FederalTaxCents(ordGross, totalLTCG, eligibleSeniors, magi)
		if err != nil {
			return rothTaxACAEval{}, err
		}
		acaGross, acaCredit, acaNet, acaCliff, acaBasis, err := aca.evaluate(magi)
		if err != nil {
			return rothTaxACAEval{}, err
		}
		newCost, err := rsAdd(taxBreakdown.TotalTaxCents, acaNet)
		if err != nil {
			return rothTaxACAEval{}, err
		}
		extraCost, err := rsSub(newCost, baseCost)
		if err != nil {
			return rothTaxACAEval{}, err
		}
		return rothTaxACAEval{
			extraBasis:    extraBasis,
			extraLTCG:     extraLTCG,
			ssTaxable:     ssTaxRes.TaxableCents,
			ordGross:      ordGross,
			magi:          magi,
			tax:           taxBreakdown,
			acaGross:      acaGross,
			acaCredit:     acaCredit,
			acaNet:        acaNet,
			acaCliffCross: acaCliff,
			acaRuleBasis:  acaBasis,
			extraCost:     extraCost,
		}, nil
	}

	solveTaxableFunding := func(c int64, e0 rothTaxACAEval) (extraT int64, ev rothTaxACAEval, ok bool, err error) {
		if remTaxable <= 0 {
			return 0, e0, false, nil
		}
		covers := func(t int64, st rothTaxACAEval) (bool, error) {
			funded, addErr := rsAdd(availCashAndSurplus, t)
			if addErr != nil {
				return false, addErr
			}
			return funded >= st.extraCost, nil
		}
		binSearchT := func(lo, hi int64) (int64, rothTaxACAEval, error) {
			for lo < hi {
				mid := lo + (hi-lo)/2
				st, evalErr := evalTaxACA(c, mid)
				if evalErr != nil {
					return 0, rothTaxACAEval{}, evalErr
				}
				cov, covErr := covers(mid, st)
				if covErr != nil {
					return 0, rothTaxACAEval{}, covErr
				}
				if cov {
					hi = mid
				} else {
					lo = mid + 1
				}
			}
			st, evalErr := evalTaxACA(c, lo)
			return lo, st, evalErr
		}

		eMax, err := evalTaxACA(c, remTaxable)
		if err != nil {
			return 0, rothTaxACAEval{}, false, err
		}

		if !aca.active || e0.magi > aca.fourHundredFPL || eMax.magi <= aca.fourHundredFPL {
			covMax, err := covers(remTaxable, eMax)
			if err != nil {
				return 0, rothTaxACAEval{}, false, err
			}
			if !covMax {
				return 0, e0, false, nil
			}
			t, st, err := binSearchT(1, remTaxable)
			if err != nil {
				return 0, rothTaxACAEval{}, false, err
			}
			return t, st, true, nil
		}

		// Two-interval discontinuity-safe search across 400% FPL for taxable liquidation T.
		lo, hi := int64(0), remTaxable
		for lo < hi {
			mid := lo + (hi-lo+1)/2
			st, err := evalTaxACA(c, mid)
			if err != nil {
				return 0, rothTaxACAEval{}, false, err
			}
			if st.magi <= aca.fourHundredFPL {
				lo = mid
			} else {
				hi = mid - 1
			}
		}
		tMaxSub := lo
		if tMaxSub >= 1 {
			eSubMax, err := evalTaxACA(c, tMaxSub)
			if err != nil {
				return 0, rothTaxACAEval{}, false, err
			}
			covSub, err := covers(tMaxSub, eSubMax)
			if err != nil {
				return 0, rothTaxACAEval{}, false, err
			}
			if covSub {
				t, st, err := binSearchT(1, tMaxSub)
				if err != nil {
					return 0, rothTaxACAEval{}, false, err
				}
				return t, st, true, nil
			}
		}

		// Interval B: [tMaxSub + 1, remTaxable].
		covMax, err := covers(remTaxable, eMax)
		if err != nil {
			return 0, rothTaxACAEval{}, false, err
		}
		if !covMax {
			return 0, e0, false, nil
		}
		t, st, err := binSearchT(tMaxSub+1, remTaxable)
		if err != nil {
			return 0, rothTaxACAEval{}, false, err
		}
		return t, st, true, nil
	}

	evalCandidate := func(c int64) (rothCandidateEval, error) {
		e0, err := evalTaxACA(c, 0)
		if err != nil {
			return rothCandidateEval{}, err
		}
		var out rothCandidateEval
		if rc.conversionTaxSource == RetirementConversionTaxWithhold {
			out.state = e0
			out.affordable = e0.extraCost <= c
			if out.affordable {
				if e0.extraCost >= 0 {
					out.netToRoth = c - e0.extraCost
					out.newSurplus = baseSurplus
				} else {
					out.netToRoth = c
					ns, err := rsSub(baseSurplus, e0.extraCost)
					if err != nil {
						return rothCandidateEval{}, err
					}
					out.newSurplus = ns
				}
			}
		} else {
			if e0.extraCost <= availCashAndSurplus {
				out.state = e0
				out.affordable = true
				out.netToRoth = c
				if e0.extraCost <= baseSurplus {
					ns, err := rsSub(baseSurplus, e0.extraCost)
					if err != nil {
						return rothCandidateEval{}, err
					}
					out.newSurplus = ns
				} else {
					out.extraCashDraw = e0.extraCost - baseSurplus
					out.newSurplus = 0
				}
			} else {
				extraT, eT, ok, err := solveTaxableFunding(c, e0)
				if err != nil {
					return rothCandidateEval{}, err
				}
				if ok {
					out.state = eT
					out.affordable = true
					out.netToRoth = c
					out.extraCashDraw = remCash
					out.extraTaxableDraw = extraT
					out.extraTaxableBasis = eT.extraBasis
					out.extraRealizedLTCG = eT.extraLTCG
					funded, err := rsAdd(availCashAndSurplus, extraT)
					if err != nil {
						return rothCandidateEval{}, err
					}
					ns, err := rsSub(funded, eT.extraCost)
					if err != nil {
						return rothCandidateEval{}, err
					}
					out.newSurplus = ns
				} else {
					out.state = e0
					out.affordable = false
				}
			}
		}

		out.acaOK = !hasACACap || out.state.magi <= acaCeiling
		out.irmaaOK = !hasIRMAACap || out.state.magi <= irmaaCeiling
		out.bracketOK = !hasBracketCap || out.state.tax.OrdinaryTaxableCents <= bracketTop
		out.feasible = out.affordable && out.acaOK && out.irmaaOK && out.bracketOK
		return out, nil
	}

	var (
		bestC    int64
		bestEval rothCandidateEval
	)

	if upperC > 0 {
		if rc.conversionTaxSource == RetirementConversionTaxOutside {
			ev1, err := evalCandidate(1)
			if err != nil {
				return rothConversionOutcome{}, err
			}
			if ev1.feasible {
				evHi, err := evalCandidate(upperC)
				if err != nil {
					return rothConversionOutcome{}, err
				}
				if evHi.feasible {
					bestC = upperC
					bestEval = evHi
				} else {
					lo, hi := int64(1), upperC-1
					bestC = 1
					bestEval = ev1
					for lo < hi {
						mid := lo + (hi-lo+1)/2
						ev, err := evalCandidate(mid)
						if err != nil {
							return rothConversionOutcome{}, err
						}
						if ev.feasible {
							lo = mid
							bestC = mid
							bestEval = ev
						} else {
							hi = mid - 1
						}
					}
				}
			}
		} else {
			// Withhold mode: upper-bound constraints (bracket/IRMAA/ACA) are monotonically
			// decreasing in C, while netToRoth = C - extraCost(C) is increasing within each
			// continuous ACA interval. Find max C satisfying upper bounds first.
			upperBoundsOK := func(c int64) (rothCandidateEval, bool, error) {
				ev, err := evalCandidate(c)
				if err != nil {
					return rothCandidateEval{}, false, err
				}
				return ev, ev.acaOK && ev.irmaaOK && ev.bracketOK, nil
			}
			var cCap int64
			var evCap rothCandidateEval
			ev1, ok1, err := upperBoundsOK(1)
			if err != nil {
				return rothConversionOutcome{}, err
			}
			if ok1 {
				evHi, okHi, err := upperBoundsOK(upperC)
				if err != nil {
					return rothConversionOutcome{}, err
				}
				if okHi {
					cCap = upperC
					evCap = evHi
				} else {
					lo, hi := int64(1), upperC-1
					cCap = 1
					evCap = ev1
					for lo < hi {
						mid := lo + (hi-lo+1)/2
						ev, ok, err := upperBoundsOK(mid)
						if err != nil {
							return rothConversionOutcome{}, err
						}
						if ok {
							lo = mid
							cCap = mid
							evCap = ev
						} else {
							hi = mid - 1
						}
					}
				}
			}
			if cCap > 0 {
				if evCap.feasible {
					bestC = cCap
					bestEval = evCap
				} else if aca.active && !hasACACap && evCap.state.magi > aca.fourHundredFPL {
					// Crossing 400% FPL made withhold unaffordable; check subsidized sub-interval.
					lo, hi := int64(0), cCap
					for lo < hi {
						mid := lo + (hi-lo+1)/2
						st, err := evalTaxACA(mid, 0)
						if err != nil {
							return rothConversionOutcome{}, err
						}
						if st.magi <= aca.fourHundredFPL {
							lo = mid
						} else {
							hi = mid - 1
						}
					}
					if lo > 0 {
						evSub, err := evalCandidate(lo)
						if err != nil {
							return rothConversionOutcome{}, err
						}
						if evSub.feasible {
							bestC = lo
							bestEval = evSub
						}
					}
				}
			}
		}
	}

	// Determine the tightest binding cap reason.
	capReason := RetirementRothCapNone
	if bestC == remPretax {
		capReason = RetirementRothCapPretaxExhausted
	} else {
		nextC := bestC + 1
		if hasAnnualCap && nextC > *rc.maxAnnualCents {
			capReason = RetirementRothCapAnnualCap
		} else {
			evNext, err := evalCandidate(nextC)
			if err != nil {
				return rothConversionOutcome{}, err
			}
			switch {
			case !evNext.acaOK:
				capReason = RetirementRothCapACA
			case !evNext.irmaaOK:
				capReason = RetirementRothCapIRMAA
			case !evNext.bracketOK:
				capReason = RetirementRothCapBracket
			case !evNext.affordable:
				capReason = RetirementRothCapAffordability
			}
		}
	}

	if bestC == 0 {
		noop.capReason = capReason
		return noop, nil
	}

	finalEval := chosenEval
	var addErr error
	if finalEval.draw.cashDraw, addErr = rsAdd(finalEval.draw.cashDraw, bestEval.extraCashDraw); addErr != nil {
		return rothConversionOutcome{}, addErr
	}
	if finalEval.draw.taxableDraw, addErr = rsAdd(finalEval.draw.taxableDraw, bestEval.extraTaxableDraw); addErr != nil {
		return rothConversionOutcome{}, addErr
	}
	if finalEval.draw.basisPortion, addErr = rsAdd(finalEval.draw.basisPortion, bestEval.extraTaxableBasis); addErr != nil {
		return rothConversionOutcome{}, addErr
	}
	if finalEval.draw.realizedLTCG, addErr = rsAdd(finalEval.draw.realizedLTCG, bestEval.extraRealizedLTCG); addErr != nil {
		return rothConversionOutcome{}, addErr
	}
	finalEval.ssTaxable = bestEval.state.ssTaxable
	finalEval.ordGross = bestEval.state.ordGross
	finalEval.magi = bestEval.state.magi
	finalEval.tax = bestEval.state.tax
	finalEval.acaGross = bestEval.state.acaGross
	finalEval.acaCredit = bestEval.state.acaCredit
	finalEval.acaNet = bestEval.state.acaNet
	finalEval.acaCliffCross = bestEval.state.acaCliffCross
	finalEval.acaRuleBasis = bestEval.state.acaRuleBasis

	return rothConversionOutcome{
		grossConversion:   bestC,
		netToRoth:         bestEval.netToRoth,
		capReason:         capReason,
		extraCashDraw:     bestEval.extraCashDraw,
		extraTaxableDraw:  bestEval.extraTaxableDraw,
		extraTaxableBasis: bestEval.extraTaxableBasis,
		extraRealizedLTCG: bestEval.extraRealizedLTCG,
		newSurplus:        bestEval.newSurplus,
		finalEval:         finalEval,
	}, nil
}
