package specialist

import (
	"errors"
	"fmt"
	"math"
	"math/big"
	"strconv"
	"strings"
	"time"
)

// Rule basis tags for multi-year retirement tax, Social Security, IRMAA, and ACA resolution.
const (
	TaxRuleBasisStatutory          = "statutory"
	TaxRuleBasisProjectedIndexed   = "projected_indexed"
	TaxRuleBasisStatutoryActive    = "statutory_active"
	TaxRuleBasisStatutorySunset    = "statutory_sunset"
	TaxRuleBasisStatutoryUnindexed = "statutory_unindexed"
	TaxRuleBasisNotApplicable      = "not_applicable"

	IRMAABasisCMS2026          = "CMS_2026"
	IRMAABasisCMS2027          = "CMS_2027"
	IRMAABasisProjectedIndexed = "projected_indexed"
	IRMAABasisFrozenCMS2027    = "frozen_CMS_2027"
	IRMAABasisNotApplicable    = "not_applicable"

	IRMAAIndexingProjected = "projected_indexed"
	IRMAAIndexingFrozen    = "frozen_2027"
)

const (
	retirementTaxBaseYear = 2026
	obbbaLastActiveYear   = 2028
	irmaaLastEnactedYear  = 2027

	ltcgRate15Bps = 1500
	ltcgRate20Bps = 2000
)

var (
	bigOne       = big.NewInt(1)
	bigTen       = big.NewInt(10)
	bigSeventeen = big.NewInt(17)
	bigThirty4   = big.NewInt(34)
	bigForty     = big.NewInt(40)
	bigLTCG15Bps = big.NewInt(ltcgRate15Bps)
	bigLTCG20Bps = big.NewInt(ltcgRate20Bps)
)

// ScaleCentsHalfUp scales baseCents by (1 + bps/10000)^years using exact math/big
// arithmetic with half-away-from-zero rounding (half-up for nonnegative values)
// and int64 overflow checking. Returns baseCents unchanged when years == 0 or bps == 0.
func ScaleCentsHalfUp(baseCents int64, bps, years int) (int64, error) {
	if years < 0 {
		return 0, fmt.Errorf("years must be nonnegative: %d", years)
	}
	if bps < -10000 {
		return 0, fmt.Errorf("basis points must be >= -10000: %d", bps)
	}
	if years == 0 || bps == 0 || baseCents == 0 {
		return baseCents, nil
	}
	factor := big.NewInt(10000 + int64(bps))
	exp := big.NewInt(int64(years))
	numFactor := new(big.Int).Exp(factor, exp, nil)
	den := new(big.Int).Exp(bigTenThousand, exp, nil)
	num := new(big.Int).Mul(big.NewInt(baseCents), numFactor)
	return checkedRoundDivHalfAwayInt64(num, den)
}

// ScaleDollarsHalfUp scales dollar-denominated thresholds stored in cents by
// (1 + bps/10000)^years, rounding to whole dollars (half-away-from-zero / half-up
// for nonnegative values) and returning exact integer cents. Returns baseCents
// unchanged when years == 0 or bps == 0.
func ScaleDollarsHalfUp(baseCents int64, bps, years int) (int64, error) {
	if years < 0 {
		return 0, fmt.Errorf("years must be nonnegative: %d", years)
	}
	if bps < -10000 {
		return 0, fmt.Errorf("basis points must be >= -10000: %d", bps)
	}
	if years == 0 || bps == 0 || baseCents == 0 {
		return baseCents, nil
	}
	factor := big.NewInt(10000 + int64(bps))
	exp := big.NewInt(int64(years))
	numFactor := new(big.Int).Exp(factor, exp, nil)
	den := new(big.Int).Exp(bigTenThousand, exp, nil)
	denDollars := new(big.Int).Mul(den, bigHundred)
	num := new(big.Int).Mul(big.NewInt(baseCents), numFactor)
	dollars, err := checkedRoundDivHalfAwayInt64(num, denDollars)
	if err != nil {
		return 0, err
	}
	return checkedMulInt64(dollars, 100)
}

// MulBpsHalfUp returns roundHalfAwayFromZero(amountCents * bps / 10000) with
// checked int64 overflow detection.
func MulBpsHalfUp(amountCents int64, bps int) (int64, error) {
	if amountCents == 0 || bps == 0 {
		return 0, nil
	}
	num := new(big.Int).Mul(big.NewInt(amountCents), big.NewInt(int64(bps)))
	return checkedRoundDivHalfAwayInt64(num, bigTenThousand)
}

// TaxBracketCents describes a single progressive ordinary income tax bracket in
// exact integer cents. OpenEnded is true on the unbounded top bracket.
type TaxBracketCents struct {
	UpToCents int64
	OpenEnded bool
	RateBps   int
}

// FederalRetirementTaxRules holds resolved federal ordinary brackets, LTCG
// brackets, and standard/aged/OBBBA senior deduction rules in exact integer
// cents for a single calendar year (>= 2026).
type FederalRetirementTaxRules struct {
	CalendarYear                int
	FilingStatus                string
	InflationBps                int
	BracketsBasis               string // "statutory" (2026) or "projected_indexed" (2027+)
	SeniorDeductionBasis        string // "statutory_active" (2026-2028) or "statutory_sunset" (2029+)
	OrdinaryBrackets            []TaxBracketCents
	StandardDeductionCents      int64
	AdditionalAgedPerFilerCents int64
	OBBBAEnhancedPerFilerCents  int64 // $6,000.00 in 2026-2028 (unindexed), $0.00 in 2029+
	OBBBAPhaseoutStartCents     int64 // $75,000.00 single / $150,000.00 MFJ in 2026-2028 (unindexed)
	OBBBAPhaseoutRateBps        int   // 600 (6%) in 2026-2028
	LTCGZeroBracketTopCents     int64
	LTCGFifteenBracketTopCents  int64
}

// FederalTaxBreakdownCents reports deduction, taxable income split, and federal
// ordinary + LTCG tax in exact integer cents per the IRS Schedule D Tax Worksheet.
type FederalTaxBreakdownCents struct {
	DeductionCents       int64
	OrdinaryTaxableCents int64
	LTCGTaxableCents     int64
	OrdinaryTaxCents     int64
	LTCGTaxCents         int64
	TotalTaxCents        int64
}

// ResolveFederalRetirementTaxRules resolves 2026 statutory or 2027+
// projected_indexed federal ordinary brackets, standard/aged/OBBBA deductions,
// and LTCG 0%/15%/20% thresholds from the embedded tax-rules-2026.json tables.
func ResolveFederalRetirementTaxRules(calendarYear int, filingStatus string, inflationBps int) (FederalRetirementTaxRules, error) {
	if calendarYear < retirementTaxBaseYear {
		return FederalRetirementTaxRules{}, fmt.Errorf("calendar year must be >= %d: %d", retirementTaxBaseYear, calendarYear)
	}
	if inflationBps < 0 {
		return FederalRetirementTaxRules{}, fmt.Errorf("inflation basis points must be nonnegative: %d", inflationBps)
	}
	qual, err := retirementFilingQualifier(filingStatus)
	if err != nil {
		return FederalRetirementTaxRules{}, err
	}

	years := calendarYear - retirementTaxBaseYear
	bracketsBasis := TaxRuleBasisStatutory
	if calendarYear > retirementTaxBaseYear {
		bracketsBasis = TaxRuleBasisProjectedIndexed
	}
	seniorBasis := TaxRuleBasisStatutoryActive
	if calendarYear > obbbaLastActiveYear {
		seniorBasis = TaxRuleBasisStatutorySunset
	}

	// Ordinary income brackets from federal_tax_BRACKETS_2026.
	rawBrackets := get(federal_tax_BRACKETS_2026, filingStatus)
	if nullish(rawBrackets) {
		return FederalRetirementTaxRules{}, fmt.Errorf("missing 2026 ordinary brackets for %q", filingStatus)
	}
	bracketRows := elements(rawBrackets)
	brackets := make([]TaxBracketCents, 0, len(bracketRows))
	for _, row := range bracketRows {
		rateBps := int(math.Round(number(get(row, "rate")) * 10000))
		upTo := number(get(row, "upTo"))
		if math.IsInf(upTo, 1) {
			brackets = append(brackets, TaxBracketCents{OpenEnded: true, RateBps: rateBps})
			continue
		}
		scaledUpTo, scaleErr := ScaleDollarsHalfUp(dollarsToCents(upTo), inflationBps, years)
		if scaleErr != nil {
			return FederalRetirementTaxRules{}, fmt.Errorf("scale ordinary bracket: %w", scaleErr)
		}
		brackets = append(brackets, TaxBracketCents{UpToCents: scaledUpTo, RateBps: rateBps})
	}

	// Standard deduction from federal_tax_STANDARD_DEDUCTION_2026.
	rawStd := get(federal_tax_STANDARD_DEDUCTION_2026, filingStatus)
	if nullish(rawStd) {
		return FederalRetirementTaxRules{}, fmt.Errorf("missing 2026 standard deduction for %q", filingStatus)
	}
	stdCents, err := ScaleDollarsHalfUp(dollarsToCents(number(rawStd)), inflationBps, years)
	if err != nil {
		return FederalRetirementTaxRules{}, fmt.Errorf("scale standard deduction: %w", err)
	}

	// Additional aged (65+) standard deduction from tax_figures_TAX_FIGURES.
	rawAged, err := taxFigureValue("additional_aged_standard_deduction", retirementTaxBaseYear, qual)
	if err != nil {
		return FederalRetirementTaxRules{}, err
	}
	agedCents, err := ScaleDollarsHalfUp(dollarsToCents(rawAged), inflationBps, years)
	if err != nil {
		return FederalRetirementTaxRules{}, fmt.Errorf("scale additional aged deduction: %w", err)
	}

	// OBBBA enhanced senior deduction (Pub. L. 119-21 §70103): unindexed 2026-2028, sunsets 2029+.
	var obbbaPerFiler, obbbaStart int64
	var obbbaRateBps int
	if calendarYear <= obbbaLastActiveYear {
		rawEnhanced, err := taxFigureValue("enhanced_senior_deduction", retirementTaxBaseYear, "")
		if err != nil {
			return FederalRetirementTaxRules{}, err
		}
		rawStart, err := taxFigureValue("senior_deduction_phaseout_start", retirementTaxBaseYear, qual)
		if err != nil {
			return FederalRetirementTaxRules{}, err
		}
		rawRate, err := taxFigureValue("senior_deduction_phaseout_rate", retirementTaxBaseYear, "")
		if err != nil {
			return FederalRetirementTaxRules{}, err
		}
		obbbaPerFiler = dollarsToCents(rawEnhanced)
		obbbaStart = dollarsToCents(rawStart)
		obbbaRateBps = int(math.Round(rawRate * 10000))
	}

	// LTCG 0% and 15% bracket tops from tax_figures_TAX_FIGURES.
	rawLTCG0, err := taxFigureValue("ltcg_0_bracket_top", retirementTaxBaseYear, qual)
	if err != nil {
		return FederalRetirementTaxRules{}, err
	}
	ltcg0Cents, err := ScaleDollarsHalfUp(dollarsToCents(rawLTCG0), inflationBps, years)
	if err != nil {
		return FederalRetirementTaxRules{}, fmt.Errorf("scale LTCG 0%% bracket top: %w", err)
	}
	rawLTCG15, err := taxFigureValue("ltcg_15_bracket_top", retirementTaxBaseYear, qual)
	if err != nil {
		return FederalRetirementTaxRules{}, err
	}
	ltcg15Cents, err := ScaleDollarsHalfUp(dollarsToCents(rawLTCG15), inflationBps, years)
	if err != nil {
		return FederalRetirementTaxRules{}, fmt.Errorf("scale LTCG 15%% bracket top: %w", err)
	}

	return FederalRetirementTaxRules{
		CalendarYear:                calendarYear,
		FilingStatus:                filingStatus,
		InflationBps:                inflationBps,
		BracketsBasis:               bracketsBasis,
		SeniorDeductionBasis:        seniorBasis,
		OrdinaryBrackets:            brackets,
		StandardDeductionCents:      stdCents,
		AdditionalAgedPerFilerCents: agedCents,
		OBBBAEnhancedPerFilerCents:  obbbaPerFiler,
		OBBBAPhaseoutStartCents:     obbbaStart,
		OBBBAPhaseoutRateBps:        obbbaRateBps,
		LTCGZeroBracketTopCents:     ltcg0Cents,
		LTCGFifteenBracketTopCents:  ltcg15Cents,
	}, nil
}

// EligibleSeniorCount counts taxpayers who attain age 65 for calendarYear under
// IRS Pub. 501's day-before-birthday rule (birthDate <= fmt.Sprintf("%04d-01-01", calendarYear-64)).
// Each birthDate must be a valid Gregorian YYYY-MM-DD date.
func EligibleSeniorCount(calendarYear int, birthDates []string) (int, error) {
	if calendarYear < retirementTaxBaseYear {
		return 0, fmt.Errorf("calendar year must be >= %d: %d", retirementTaxBaseYear, calendarYear)
	}
	cutoff := fmt.Sprintf("%04d-01-01", calendarYear-64)
	eligible := 0
	for _, bd := range birthDates {
		if !isStrictISODate(bd) {
			return 0, fmt.Errorf("invalid taxpayer birth date %q: expected YYYY-MM-DD", bd)
		}
		if bd <= cutoff {
			eligible++
		}
	}
	return eligible, nil
}

// DeductionCents computes the total federal standard, age-65+ additional, and
// OBBBA enhanced senior deduction (with 6% phase-out above $75k/$150k in
// 2026-2028 and sunset to $0.00 in 2029+) in exact integer cents.
func (r FederalRetirementTaxRules) DeductionCents(eligibleSeniors int, magiCents int64) (int64, error) {
	maxFilers, err := maxFilersForStatus(r.FilingStatus)
	if err != nil {
		return 0, err
	}
	if eligibleSeniors < 0 || eligibleSeniors > maxFilers {
		return 0, fmt.Errorf("eligible senior count %d out of range [0, %d] for %s", eligibleSeniors, maxFilers, r.FilingStatus)
	}
	if magiCents < 0 {
		return 0, fmt.Errorf("MAGI must be nonnegative: %d", magiCents)
	}

	total := r.StandardDeductionCents
	if eligibleSeniors == 0 {
		return total, nil
	}

	agedTotal, err := checkedMulInt64(int64(eligibleSeniors), r.AdditionalAgedPerFilerCents)
	if err != nil {
		return 0, err
	}
	total, err = checkedAddInt64(total, agedTotal)
	if err != nil {
		return 0, err
	}

	if r.OBBBAEnhancedPerFilerCents > 0 {
		perFiler := r.OBBBAEnhancedPerFilerCents
		if magiCents > r.OBBBAPhaseoutStartCents {
			excess := magiCents - r.OBBBAPhaseoutStartCents
			reduction, err := MulBpsHalfUp(excess, r.OBBBAPhaseoutRateBps)
			if err != nil {
				return 0, err
			}
			if reduction >= perFiler {
				perFiler = 0
			} else {
				perFiler -= reduction
			}
		}
		if perFiler > 0 {
			obbbaTotal, err := checkedMulInt64(int64(eligibleSeniors), perFiler)
			if err != nil {
				return 0, err
			}
			total, err = checkedAddInt64(total, obbbaTotal)
			if err != nil {
				return 0, err
			}
		}
	}

	return total, nil
}

// DeductionForBirthDatesCents validates birthDates against the filing unit,
// counts age-65+ eligible filers under IRS Pub. 501, and computes DeductionCents.
func (r FederalRetirementTaxRules) DeductionForBirthDatesCents(birthDates []string, magiCents int64) (int64, error) {
	expectedFilers, err := maxFilersForStatus(r.FilingStatus)
	if err != nil {
		return 0, err
	}
	if len(birthDates) != expectedFilers {
		return 0, fmt.Errorf("expected %d taxpayer birth date(s) for %s, got %d", expectedFilers, r.FilingStatus, len(birthDates))
	}
	eligible, err := EligibleSeniorCount(r.CalendarYear, birthDates)
	if err != nil {
		return 0, err
	}
	return r.DeductionCents(eligible, magiCents)
}

// BracketTopCents returns the finite upper bound in cents of the ordinary
// income tax bracket matching targetRateBps (e.g. 1000, 1200, 2200, 2400, 3200, 3500).
// Returns (0, false) for the open-ended top bracket or unknown rates.
func (r FederalRetirementTaxRules) BracketTopCents(targetRateBps int) (int64, bool) {
	for _, b := range r.OrdinaryBrackets {
		if b.RateBps == targetRateBps && !b.OpenEnded {
			return b.UpToCents, true
		}
	}
	return 0, false
}

// OrdinaryTaxCents computes progressive federal ordinary income tax on
// ordinaryTaxableCents in exact integer cents using math/big accumulation and
// a single half-away-from-zero round.
func (r FederalRetirementTaxRules) OrdinaryTaxCents(ordinaryTaxableCents int64) (int64, error) {
	if ordinaryTaxableCents < 0 {
		return 0, fmt.Errorf("ordinary taxable income must be nonnegative: %d", ordinaryTaxableCents)
	}
	if ordinaryTaxableCents == 0 {
		return 0, nil
	}
	var prevCap int64
	totalTenThousandths := new(big.Int)
	for _, b := range r.OrdinaryBrackets {
		if b.OpenEnded {
			slice := ordinaryTaxableCents - prevCap
			if slice > 0 {
				totalTenThousandths.Add(totalTenThousandths, new(big.Int).Mul(big.NewInt(slice), big.NewInt(int64(b.RateBps))))
			}
			break
		}
		if ordinaryTaxableCents <= prevCap {
			break
		}
		hi := ordinaryTaxableCents
		if b.UpToCents < hi {
			hi = b.UpToCents
		}
		slice := hi - prevCap
		if slice > 0 {
			totalTenThousandths.Add(totalTenThousandths, new(big.Int).Mul(big.NewInt(slice), big.NewInt(int64(b.RateBps))))
		}
		prevCap = b.UpToCents
	}
	return checkedRoundDivHalfAwayInt64(totalTenThousandths, bigTenThousand)
}

// LTCGTaxCents computes federal long-term capital gains tax (0%/15%/20%) stacked
// on top of ordinaryTaxableCents per the IRS Schedule D Tax Worksheet.
func (r FederalRetirementTaxRules) LTCGTaxCents(ordinaryTaxableCents, ltcgTaxableCents int64) (int64, error) {
	if ordinaryTaxableCents < 0 {
		return 0, fmt.Errorf("ordinary taxable income must be nonnegative: %d", ordinaryTaxableCents)
	}
	if ltcgTaxableCents < 0 {
		return 0, fmt.Errorf("LTCG taxable income must be nonnegative: %d", ltcgTaxableCents)
	}
	if ltcgTaxableCents == 0 {
		return 0, nil
	}

	ordBig := big.NewInt(ordinaryTaxableCents)
	totalBig := new(big.Int).Add(ordBig, big.NewInt(ltcgTaxableCents))
	top0 := big.NewInt(r.LTCGZeroBracketTopCents)
	top15 := big.NewInt(r.LTCGFifteenBracketTopCents)

	totalTenThousandths := new(big.Int)

	// 15% slice: [max(ord, top0), min(total, top15)]
	lo15 := maxBig(ordBig, top0)
	hi15 := minBig(totalBig, top15)
	if hi15.Cmp(lo15) > 0 {
		band15 := new(big.Int).Sub(hi15, lo15)
		totalTenThousandths.Add(totalTenThousandths, new(big.Int).Mul(band15, bigLTCG15Bps))
	}

	// 20% slice: [max(ord, top15), total]
	lo20 := maxBig(ordBig, top15)
	if totalBig.Cmp(lo20) > 0 {
		band20 := new(big.Int).Sub(totalBig, lo20)
		totalTenThousandths.Add(totalTenThousandths, new(big.Int).Mul(band20, bigLTCG20Bps))
	}

	return checkedRoundDivHalfAwayInt64(totalTenThousandths, bigTenThousand)
}

// FederalTaxCents applies deductions to ordinary income first with any unused
// deduction offsetting LTCG (IRS Schedule D Tax Worksheet), returning the exact
// ordinary, LTCG, and combined federal tax breakdown in cents.
func (r FederalRetirementTaxRules) FederalTaxCents(ordinaryGrossCents, ltcgGrossCents int64, eligibleSeniors int, magiCents int64) (FederalTaxBreakdownCents, error) {
	if ordinaryGrossCents < 0 {
		return FederalTaxBreakdownCents{}, fmt.Errorf("ordinary gross income must be nonnegative: %d", ordinaryGrossCents)
	}
	if ltcgGrossCents < 0 {
		return FederalTaxBreakdownCents{}, fmt.Errorf("LTCG gross income must be nonnegative: %d", ltcgGrossCents)
	}
	dedCents, err := r.DeductionCents(eligibleSeniors, magiCents)
	if err != nil {
		return FederalTaxBreakdownCents{}, err
	}

	var ordTaxable, unusedDed int64
	if ordinaryGrossCents > dedCents {
		ordTaxable = ordinaryGrossCents - dedCents
	} else {
		unusedDed = dedCents - ordinaryGrossCents
	}
	var ltcgTaxable int64
	if ltcgGrossCents > unusedDed {
		ltcgTaxable = ltcgGrossCents - unusedDed
	}

	ordTax, err := r.OrdinaryTaxCents(ordTaxable)
	if err != nil {
		return FederalTaxBreakdownCents{}, err
	}
	ltcgTax, err := r.LTCGTaxCents(ordTaxable, ltcgTaxable)
	if err != nil {
		return FederalTaxBreakdownCents{}, err
	}
	totalTax, err := checkedAddInt64(ordTax, ltcgTax)
	if err != nil {
		return FederalTaxBreakdownCents{}, err
	}
	return FederalTaxBreakdownCents{
		DeductionCents:       dedCents,
		OrdinaryTaxableCents: ordTaxable,
		LTCGTaxableCents:     ltcgTaxable,
		OrdinaryTaxCents:     ordTax,
		LTCGTaxCents:         ltcgTax,
		TotalTaxCents:        totalTax,
	}, nil
}

// SocialSecurityTaxabilityCents holds the IRC §86 provisional-income Social
// Security taxability result in exact integer cents. Thresholds are statutorily
// unindexed across all calendar years.
type SocialSecurityTaxabilityCents struct {
	TaxableCents         int64
	ProvisionalCents     int64
	BaseThresholdCents   int64
	SecondThresholdCents int64
	RuleBasis            string // always "statutory_unindexed"
}

// TaxableSocialSecurityCents computes taxable Social Security benefits under
// IRC §86(c)(1)-(2) / IRS Pub. 915 Worksheet 1 using exact math/big rational
// arithmetic. Thresholds ($25k/$34k single, $32k/$44k MFJ) are read from the
// embedded ss_tax_torpedo tables and remain statutorily unindexed across all years.
func TaxableSocialSecurityCents(otherOrdinaryCents, realizedLTCGCents, taxExemptInterestCents, ssGrossCents int64, filingStatus string) (SocialSecurityTaxabilityCents, error) {
	if otherOrdinaryCents < 0 || realizedLTCGCents < 0 || taxExemptInterestCents < 0 || ssGrossCents < 0 {
		return SocialSecurityTaxabilityCents{}, errors.New("Social Security taxability inputs must be nonnegative")
	}
	if _, err := retirementFilingQualifier(filingStatus); err != nil {
		return SocialSecurityTaxabilityCents{}, err
	}

	rawFirst := get(ss_tax_torpedo_SS_BASE_THRESHOLD, filingStatus)
	rawSecond := get(ss_tax_torpedo_SS_SECOND_THRESHOLD, filingStatus)
	if nullish(rawFirst) || nullish(rawSecond) {
		return SocialSecurityTaxabilityCents{}, fmt.Errorf("missing IRC §86 thresholds for %q", filingStatus)
	}
	firstCents := dollarsToCents(number(rawFirst))
	secondCents := dollarsToCents(number(rawSecond))

	nonSS := new(big.Int).Add(big.NewInt(otherOrdinaryCents), big.NewInt(realizedLTCGCents))
	nonSS.Add(nonSS, big.NewInt(taxExemptInterestCents))

	ssBig := big.NewInt(ssGrossCents)
	// prov2 = 2 * (otherOrdinary + realizedLTCG + taxExemptInterest) + ssGross
	prov2 := new(big.Int).Add(new(big.Int).Mul(nonSS, bigTwo), ssBig)
	provisionalCents, err := checkedRoundDivHalfAwayInt64(prov2, bigTwo)
	if err != nil {
		return SocialSecurityTaxabilityCents{}, err
	}

	if ssGrossCents == 0 {
		return SocialSecurityTaxabilityCents{
			TaxableCents:         0,
			ProvisionalCents:     provisionalCents,
			BaseThresholdCents:   firstCents,
			SecondThresholdCents: secondCents,
			RuleBasis:            TaxRuleBasisStatutoryUnindexed,
		}, nil
	}

	// Exact rational computation in fortieths of a cent so there is one final round:
	//   lower  = 0.5 * min(ssGross, max(0, min(prov, T2) - T1))
	//          = 10 * min(2*ssGross, max(0, min(prov2, 2*T2) - 2*T1)) / 40
	//   upper  = 0.85 * max(0, prov - T2)
	//          = 17 * max(0, prov2 - 2*T2) / 40
	//   cap    = 0.85 * ssGross = 34 * ssGross / 40
	first2 := new(big.Int).Mul(big.NewInt(firstCents), bigTwo)
	second2 := new(big.Int).Mul(big.NewInt(secondCents), bigTwo)

	band1 := new(big.Int).Sub(minBig(prov2, second2), first2)
	if band1.Sign() < 0 {
		band1.SetInt64(0)
	}
	twoSS := new(big.Int).Mul(ssBig, bigTwo)
	lower4 := minBig(twoSS, band1)

	above2 := new(big.Int).Sub(prov2, second2)
	if above2.Sign() < 0 {
		above2.SetInt64(0)
	}

	total40 := new(big.Int).Add(
		new(big.Int).Mul(bigTen, lower4),
		new(big.Int).Mul(bigSeventeen, above2),
	)
	cap40 := new(big.Int).Mul(bigThirty4, ssBig)
	taxableCents, err := checkedRoundDivHalfAwayInt64(minBig(cap40, total40), bigForty)
	if err != nil {
		return SocialSecurityTaxabilityCents{}, err
	}

	return SocialSecurityTaxabilityCents{
		TaxableCents:         taxableCents,
		ProvisionalCents:     provisionalCents,
		BaseThresholdCents:   firstCents,
		SecondThresholdCents: secondCents,
		RuleBasis:            TaxRuleBasisStatutoryUnindexed,
	}, nil
}

// MedicareIRMAAResultCents holds the resolved Medicare Part B + Part D IRMAA
// tier and annual surcharge in exact integer cents.
type MedicareIRMAAResultCents struct {
	PremiumYear             int
	Tier                    int // 0..5
	Enrollees               int
	MonthlyPerEnrolleeCents int64  // combined Part B surcharge + Part D adjustment per enrollee/month
	AnnualSurchargeCents    int64  // 12 * Enrollees * MonthlyPerEnrolleeCents
	RuleBasis               string // "CMS_2026", "CMS_2027", "projected_indexed", "frozen_CMS_2027", or "not_applicable"
}

type irmaaTierCents struct {
	safeCeilingBeforeTier int64 // defined for tier indices 1..5
	monthlySurchargeCents int64 // per enrollee/month combined Part B surcharge + Part D adjustment
}

func resolveIRMAATable(premiumYear int, filingStatus string, inflationBps, healthcareInflationBps int, irmaaIndexing string) ([]irmaaTierCents, string, error) {
	if premiumYear < retirementTaxBaseYear {
		return nil, "", fmt.Errorf("Medicare premium year must be >= %d: %d", retirementTaxBaseYear, premiumYear)
	}
	if inflationBps < 0 {
		return nil, "", fmt.Errorf("inflation basis points must be nonnegative: %d", inflationBps)
	}
	if healthcareInflationBps < 0 {
		return nil, "", fmt.Errorf("healthcare inflation basis points must be nonnegative: %d", healthcareInflationBps)
	}
	qual, err := retirementFilingQualifier(filingStatus)
	if err != nil {
		return nil, "", err
	}

	mode := irmaaIndexing
	if mode == "" {
		mode = IRMAAIndexingProjected
	}
	if mode != IRMAAIndexingProjected && mode != IRMAAIndexingFrozen {
		return nil, "", fmt.Errorf("unsupported IRMAA indexing mode %q", irmaaIndexing)
	}

	tableYear := premiumYear
	scaleYears := 0
	var basis string
	switch {
	case premiumYear == retirementTaxBaseYear:
		basis = IRMAABasisCMS2026
	case premiumYear == irmaaLastEnactedYear:
		basis = IRMAABasisCMS2027
	case mode == IRMAAIndexingFrozen:
		tableYear = irmaaLastEnactedYear
		basis = IRMAABasisFrozenCMS2027
	default:
		tableYear = irmaaLastEnactedYear
		scaleYears = premiumYear - irmaaLastEnactedYear
		basis = IRMAABasisProjectedIndexed
	}

	yearKey := strconv.Itoa(tableYear)
	bRows := elements(get(get(get(tax_figures_TAX_FIGURES, "irmaa_part_b"), yearKey), qual))
	dRows := elements(get(get(get(tax_figures_TAX_FIGURES, "irmaa_part_d_adjustment"), yearKey), qual))
	if len(bRows) < 2 || len(bRows) != len(dRows) {
		return nil, "", fmt.Errorf("incomplete IRMAA tables for year %d (%s)", tableYear, qual)
	}

	basePartBCents := dollarsToCents(number(get(bRows[0], "value")))
	tiers := make([]irmaaTierCents, len(bRows))
	for i := range bRows {
		partBCents := dollarsToCents(number(get(bRows[i], "value")))
		partDCents := dollarsToCents(number(get(dRows[i], "value")))
		baseMonthly := (partBCents - basePartBCents) + partDCents
		monthlySurcharge, err := ScaleCentsHalfUp(baseMonthly, healthcareInflationBps, scaleYears)
		if err != nil {
			return nil, "", fmt.Errorf("scale IRMAA tier %d surcharge: %w", i, err)
		}

		var safeCeiling int64
		if i > 0 {
			lowCents := dollarsToCents(number(get(bRows[i], "low")))
			if i == len(bRows)-1 {
				// Top tier starts at its stated threshold ($500k/$750k); last safe MAGI is $0.01 below.
				scaledLow, err := ScaleDollarsHalfUp(lowCents, inflationBps, scaleYears)
				if err != nil {
					return nil, "", fmt.Errorf("scale IRMAA tier %d threshold: %w", i, err)
				}
				safeCeiling = scaledLow - 1
			} else {
				// Tiers 1-4 store low = published ceiling + $1.00; scale the published ceiling (low - $1.00).
				baseCeiling := lowCents - 100
				scaledCeiling, err := ScaleDollarsHalfUp(baseCeiling, inflationBps, scaleYears)
				if err != nil {
					return nil, "", fmt.Errorf("scale IRMAA tier %d threshold: %w", i, err)
				}
				safeCeiling = scaledCeiling
			}
		}

		tiers[i] = irmaaTierCents{
			safeCeilingBeforeTier: safeCeiling,
			monthlySurchargeCents: monthlySurcharge,
		}
	}
	return tiers, basis, nil
}

// MedicareIRMAACents resolves the Medicare IRMAA tier and annual surcharge in
// exact integer cents for premiumYear from the 2-year lookback MAGI.
// Supports CMS_2026, CMS_2027, 2028+ projected_indexed (inflationBps thresholds,
// healthcareInflationBps surcharges), and frozen_CMS_2027.
func MedicareIRMAACents(premiumYear int, filingStatus string, lookbackMagiCents int64, enrollees int, inflationBps, healthcareInflationBps int, irmaaIndexing string) (MedicareIRMAAResultCents, error) {
	if lookbackMagiCents < 0 {
		return MedicareIRMAAResultCents{}, fmt.Errorf("lookback MAGI must be nonnegative: %d", lookbackMagiCents)
	}
	if enrollees < 0 {
		return MedicareIRMAAResultCents{}, fmt.Errorf("Medicare enrollee count must be nonnegative: %d", enrollees)
	}
	tiers, basis, err := resolveIRMAATable(premiumYear, filingStatus, inflationBps, healthcareInflationBps, irmaaIndexing)
	if err != nil {
		return MedicareIRMAAResultCents{}, err
	}
	if enrollees == 0 {
		return MedicareIRMAAResultCents{
			PremiumYear: premiumYear,
			RuleBasis:   IRMAABasisNotApplicable,
		}, nil
	}

	tier := 0
	for i := 1; i < len(tiers); i++ {
		if lookbackMagiCents <= tiers[i].safeCeilingBeforeTier {
			break
		}
		tier = i
	}

	monthly := tiers[tier].monthlySurchargeCents
	enrolleeMonths, err := checkedMulInt64(12, int64(enrollees))
	if err != nil {
		return MedicareIRMAAResultCents{}, err
	}
	annual, err := checkedMulInt64(enrolleeMonths, monthly)
	if err != nil {
		return MedicareIRMAAResultCents{}, err
	}
	return MedicareIRMAAResultCents{
		PremiumYear:             premiumYear,
		Tier:                    tier,
		Enrollees:               enrollees,
		MonthlyPerEnrolleeCents: monthly,
		AnnualSurchargeCents:    annual,
		RuleBasis:               basis,
	}, nil
}

// MedicareIRMAASafeCeilingCents returns the maximum lookback MAGI (in cents)
// that stays strictly below avoidTier (1..5) for premiumYear, plus its rule basis
// tag. Matches tax_rules.go: low - $1.00 for tiers 1-4 and low - $0.01 for tier 5.
func MedicareIRMAASafeCeilingCents(premiumYear int, filingStatus string, avoidTier int, inflationBps int, irmaaIndexing string) (int64, string, error) {
	tiers, basis, err := resolveIRMAATable(premiumYear, filingStatus, inflationBps, 0, irmaaIndexing)
	if err != nil {
		return 0, "", err
	}
	if avoidTier < 1 || avoidTier >= len(tiers) {
		return 0, "", fmt.Errorf("avoidTier must be in [1, %d]: %d", len(tiers)-1, avoidTier)
	}
	return tiers[avoidTier].safeCeilingBeforeTier, basis, nil
}

// MarketplacePTCResultCents holds the ACA Marketplace Form 8962 Premium Tax
// Credit and 400% FPL cliff evaluation in exact integer cents.
type MarketplacePTCResultCents struct {
	CalendarYear                    int
	FPLCents                        int64
	FourHundredFPLCents             int64
	FPLPercentWhole                 int
	ApplicableRateBps               int
	Eligible                        bool
	CliffCrossed                    bool // true iff magiCents > FourHundredFPLCents
	AnnualRequiredContributionCents int64
	AnnualCreditCents               int64
	AnnualNetPremiumCents           int64
	RuleBasis                       string // "statutory" (2026) or "projected_indexed" (2027+)
}

// MarketplaceFPLCents resolves the Federal Poverty Level in exact integer cents
// for calendarYear (>= 2026), reusing healthcare_bridge.go's 2026 HHS baseline
// and scaling 2027+ by inflationBps via ScaleDollarsHalfUp.
func MarketplaceFPLCents(calendarYear int, state string, householdSize int, inflationBps int) (int64, string, error) {
	if calendarYear < retirementTaxBaseYear {
		return 0, "", fmt.Errorf("calendar year must be >= %d: %d", retirementTaxBaseYear, calendarYear)
	}
	if strings.TrimSpace(state) == "" {
		return 0, "", errors.New("state must be non-empty")
	}
	if householdSize < 1 {
		return 0, "", fmt.Errorf("household size must be >= 1: %d", householdSize)
	}
	if inflationBps < 0 {
		return 0, "", fmt.Errorf("inflation basis points must be nonnegative: %d", inflationBps)
	}
	baseFPL := MarketplacePovertyLineCents(state, householdSize)
	years := calendarYear - retirementTaxBaseYear
	fplCents, err := ScaleDollarsHalfUp(baseFPL, inflationBps, years)
	if err != nil {
		return 0, "", fmt.Errorf("scale FPL: %w", err)
	}
	basis := TaxRuleBasisStatutory
	if calendarYear > retirementTaxBaseYear {
		basis = TaxRuleBasisProjectedIndexed
	}
	return fplCents, basis, nil
}

// Marketplace400FPLCents resolves the exact 400% Federal Poverty Level cliff
// ceiling in cents for calendarYear (>= 2026) and its rule basis tag.
func Marketplace400FPLCents(calendarYear int, state string, householdSize int, inflationBps int) (int64, string, error) {
	fplCents, basis, err := MarketplaceFPLCents(calendarYear, state, householdSize, inflationBps)
	if err != nil {
		return 0, "", err
	}
	fourHundredFPL, err := checkedMulInt64(fplCents, 4)
	if err != nil {
		return 0, "", fmt.Errorf("400%% FPL overflow: %w", err)
	}
	return fourHundredFPL, basis, nil
}

// MarketplacePTCCents computes annual ACA Marketplace Form 8962 Premium Tax
// Credit and net premium in exact integer cents, reusing healthcare_bridge.go
// helpers with 2027+ FPL inflation indexing and an exact 400% FPL cliff cutoff.
func MarketplacePTCCents(calendarYear int, state string, householdSize int, inflationBps int, magiCents, annualBenchmarkPremiumCents, annualEnrollmentPremiumCents int64) (MarketplacePTCResultCents, error) {
	if magiCents < 0 {
		return MarketplacePTCResultCents{}, fmt.Errorf("MAGI must be nonnegative: %d", magiCents)
	}
	if annualBenchmarkPremiumCents < 0 {
		return MarketplacePTCResultCents{}, fmt.Errorf("annual benchmark premium must be nonnegative: %d", annualBenchmarkPremiumCents)
	}
	if annualEnrollmentPremiumCents < 0 {
		return MarketplacePTCResultCents{}, fmt.Errorf("annual enrollment premium must be nonnegative: %d", annualEnrollmentPremiumCents)
	}

	fplCents, basis, err := MarketplaceFPLCents(calendarYear, state, householdSize, inflationBps)
	if err != nil {
		return MarketplacePTCResultCents{}, err
	}
	fourHundredFPL, err := checkedMulInt64(fplCents, 4)
	if err != nil {
		return MarketplacePTCResultCents{}, fmt.Errorf("400%% FPL overflow: %w", err)
	}

	wholePct, rateBps, eligible := MarketplaceContributionRateBps(magiCents, fplCents)
	cliffCrossed := magiCents > fourHundredFPL

	var reqContrib, credit int64
	if eligible {
		reqContrib = AnnualRequiredContributionCents(magiCents, rateBps)
		if annualBenchmarkPremiumCents > reqContrib {
			credit = annualBenchmarkPremiumCents - reqContrib
			if credit > annualEnrollmentPremiumCents {
				credit = annualEnrollmentPremiumCents
			}
		}
	}
	netPremium := annualEnrollmentPremiumCents - credit

	return MarketplacePTCResultCents{
		CalendarYear:                    calendarYear,
		FPLCents:                        fplCents,
		FourHundredFPLCents:             fourHundredFPL,
		FPLPercentWhole:                 wholePct,
		ApplicableRateBps:               rateBps,
		Eligible:                        eligible,
		CliffCrossed:                    cliffCrossed,
		AnnualRequiredContributionCents: reqContrib,
		AnnualCreditCents:               credit,
		AnnualNetPremiumCents:           netPremium,
		RuleBasis:                       basis,
	}, nil
}

func retirementFilingQualifier(filingStatus string) (string, error) {
	switch filingStatus {
	case "single":
		return "single", nil
	case "married_joint":
		return "mfj", nil
	default:
		return "", fmt.Errorf("unsupported retirement tax filing status %q", filingStatus)
	}
}

func maxFilersForStatus(filingStatus string) (int, error) {
	switch filingStatus {
	case "single":
		return 1, nil
	case "married_joint":
		return 2, nil
	default:
		return 0, fmt.Errorf("unsupported retirement tax filing status %q", filingStatus)
	}
}

func taxFigureValue(parameter string, year int, qualifier string) (float64, error) {
	param := get(tax_figures_TAX_FIGURES, parameter)
	if nullish(param) {
		return 0, fmt.Errorf("missing embedded tax figure %q", parameter)
	}
	entry := get(param, strconv.Itoa(year))
	if nullish(entry) {
		return 0, fmt.Errorf("missing embedded tax figure %q for year %d", parameter, year)
	}
	if qualifier != "" {
		entry = get(entry, qualifier)
		if nullish(entry) {
			return 0, fmt.Errorf("missing embedded tax figure %q for year %d (%s)", parameter, year, qualifier)
		}
	}
	val := get(entry, "value")
	if nullish(val) {
		return 0, fmt.Errorf("missing value for embedded tax figure %q (%d/%s)", parameter, year, qualifier)
	}
	return number(val), nil
}

func dollarsToCents(dollars float64) int64 {
	return int64(math.Round(dollars * 100))
}

func isStrictISODate(s string) bool {
	if len(s) != 10 {
		return false
	}
	t, err := time.Parse("2006-01-02", s)
	if err != nil {
		return false
	}
	return t.Format("2006-01-02") == s
}

func checkedRoundDivHalfAwayInt64(num, den *big.Int) (int64, error) {
	if den.Sign() == 0 {
		return 0, errors.New("division by zero")
	}
	neg := (num.Sign() < 0) != (den.Sign() < 0)
	absNum := new(big.Int).Abs(num)
	absDen := new(big.Int).Abs(den)
	q, r := new(big.Int).QuoRem(absNum, absDen, new(big.Int))
	twiceR := new(big.Int).Mul(r, bigTwo)
	if twiceR.Cmp(absDen) >= 0 {
		q.Add(q, bigOne)
	}
	if neg {
		q.Neg(q)
	}
	if !q.IsInt64() {
		return 0, errors.New("integer-cent calculation overflowed int64")
	}
	return q.Int64(), nil
}

func checkedAddInt64(a, b int64) (int64, error) {
	if (b > 0 && a > math.MaxInt64-b) || (b < 0 && a < math.MinInt64-b) {
		return 0, errors.New("integer-cent addition overflowed int64")
	}
	return a + b, nil
}

func checkedMulInt64(a, b int64) (int64, error) {
	res := new(big.Int).Mul(big.NewInt(a), big.NewInt(b))
	if !res.IsInt64() {
		return 0, errors.New("integer-cent multiplication overflowed int64")
	}
	return res.Int64(), nil
}

func minBig(a, b *big.Int) *big.Int {
	if a.Cmp(b) <= 0 {
		return a
	}
	return b
}

func maxBig(a, b *big.Int) *big.Int {
	if a.Cmp(b) >= 0 {
		return a
	}
	return b
}
