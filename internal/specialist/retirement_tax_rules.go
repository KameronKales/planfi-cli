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
	TaxRuleBasisStatutoryScheduled = "statutory_scheduled"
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
	retirementTaxBaseYear      = 2026
	obbbaLastActiveYear        = 2028
	saltOBBBALastScheduledYear = 2029
	saltOBBBASunsetYear        = 2030
	saltOBBBAScheduledRateBps  = 100
	irmaaLastEnactedYear       = 2027

	ltcgRate15Bps = 1500
	ltcgRate20Bps = 2000
)

var (
	bigOne        = big.NewInt(1)
	bigFifty      = big.NewInt(50)
	bigEightyFive = big.NewInt(85)
	bigLTCG15Bps  = big.NewInt(ltcgRate15Bps)
	bigLTCG20Bps  = big.NewInt(ltcgRate20Bps)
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

// TaxRulesYear holds the canonical resolved federal tax parameters and brackets
// in exact integer cents for a single calendar year (>= 2026) and canonical
// filing status (single, married_joint, married_separate, head_of_household).
type TaxRulesYear struct {
	CalendarYear  int
	FilingStatus  string
	InflationBps  int
	BracketsBasis string // "statutory" (2026) or "projected_indexed" (2027+)
	SALTBasis     string // "statutory" (2026), "statutory_scheduled" (2027-2029), or "statutory_sunset" (2030+)

	// Ordinary income brackets and standard deduction (inflation-indexed 2027+).
	OrdinaryBrackets       []TaxBracketCents
	StandardDeductionCents int64

	// Preferential LTCG 0%/15%/20% thresholds (inflation-indexed 2027+).
	LTCGZeroBracketTopCents    int64
	LTCGFifteenBracketTopCents int64

	// Net Investment Income Tax (IRC §1411, statutorily unindexed).
	NIITThresholdCents int64
	NIITRateBps        int

	// Ordinary-income capital loss cap (IRC §1211(b), statutorily unindexed).
	CapitalLossCapCents int64

	// Alternative Minimum Tax (IRC §55; exemption, phaseout start, and 28%
	// breakpoint inflation-indexed 2027+; rates statutorily unindexed).
	AMTExemptionCents     int64
	AMTPhaseoutStartCents int64
	AMTPhaseoutRateBps    int
	AMT28BreakpointCents  int64
	AMTLowerRateBps       int
	AMTUpperRateBps       int

	// State and Local Tax deduction cap (IRC §164(b)(7) OBBBA 1% scheduled
	// progression 2027-2029 and 2030+ sunset; rate and floor unindexed).
	SALTCapCents               int64
	SALTPhaseoutThresholdCents int64
	SALTPhaseoutRateBps        int
	SALTPhaseoutFloorCents     int64

	// Real estate, mortgage, and supplemental withholding (statutorily unindexed).
	MortgageAcquisitionDebtLimitCents     int64
	Section121ExclusionCapCents           int64
	Unrecaptured1250MaxRateBps            int
	SupplementalWithholdingThresholdCents int64
	SupplementalWithholdingLowerRateBps   int
	SupplementalWithholdingUpperRateBps   int
}

// ResolveTaxRulesYear resolves canonical federal tax parameters and progressive
// brackets in exact integer cents for calendarYear (>= 2026), filingStatus
// ("single", "married_joint", "married_separate", or "head_of_household"), and
// annual inflationBps (>= 0).
func ResolveTaxRulesYear(calendarYear int, filingStatus string, inflationBps int) (TaxRulesYear, error) {
	if calendarYear < retirementTaxBaseYear {
		return TaxRulesYear{}, fmt.Errorf("calendar year must be >= %d: %d", retirementTaxBaseYear, calendarYear)
	}
	if inflationBps < 0 {
		return TaxRulesYear{}, fmt.Errorf("inflation basis points must be nonnegative: %d", inflationBps)
	}
	qual, err := canonicalFilingQualifier(filingStatus)
	if err != nil {
		return TaxRulesYear{}, err
	}

	years := calendarYear - retirementTaxBaseYear
	bracketsBasis := TaxRuleBasisStatutory
	if calendarYear > retirementTaxBaseYear {
		bracketsBasis = TaxRuleBasisProjectedIndexed
	}

	// Ordinary income brackets from tax-rules-2026.json (inflation-indexed 2027+).
	rawBrackets := get(federal_tax_BRACKETS_2026, filingStatus)
	if nullish(rawBrackets) {
		return TaxRulesYear{}, fmt.Errorf("missing 2026 ordinary brackets for %q", filingStatus)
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
			return TaxRulesYear{}, fmt.Errorf("scale ordinary bracket: %w", scaleErr)
		}
		brackets = append(brackets, TaxBracketCents{UpToCents: scaledUpTo, RateBps: rateBps})
	}

	// Standard deduction (inflation-indexed 2027+).
	stdCents, err := scaledTaxFigureDollarsCents("standard_deduction", retirementTaxBaseYear, qual, inflationBps, years)
	if err != nil {
		return TaxRulesYear{}, err
	}

	// LTCG 0% and 15% bracket tops (inflation-indexed 2027+).
	ltcg0Cents, err := scaledTaxFigureDollarsCents("ltcg_0_bracket_top", retirementTaxBaseYear, qual, inflationBps, years)
	if err != nil {
		return TaxRulesYear{}, err
	}
	ltcg15Cents, err := scaledTaxFigureDollarsCents("ltcg_15_bracket_top", retirementTaxBaseYear, qual, inflationBps, years)
	if err != nil {
		return TaxRulesYear{}, err
	}

	// NIIT threshold and rate (IRC §1411, statutorily unindexed).
	niitThresholdCents, err := taxFigureDollarsCents("niit_threshold", retirementTaxBaseYear, qual)
	if err != nil {
		return TaxRulesYear{}, err
	}
	niitRateBps, err := taxFigurePercentBps("niit_rate", retirementTaxBaseYear, "")
	if err != nil {
		return TaxRulesYear{}, err
	}

	// Capital loss cap against ordinary income (IRC §1211(b), statutorily unindexed).
	capitalLossCapCents, err := taxFigureDollarsCents("capital_loss_ordinary_limit", retirementTaxBaseYear, qual)
	if err != nil {
		return TaxRulesYear{}, err
	}

	// AMT thresholds (inflation-indexed 2027+) and rates (unindexed).
	amtExemptionCents, err := scaledTaxFigureDollarsCents("amt_exemption", retirementTaxBaseYear, qual, inflationBps, years)
	if err != nil {
		return TaxRulesYear{}, err
	}
	amtPhaseoutStartCents, err := scaledTaxFigureDollarsCents("amt_phaseout_start", retirementTaxBaseYear, qual, inflationBps, years)
	if err != nil {
		return TaxRulesYear{}, err
	}
	amtPhaseoutRateBps, err := taxFigurePercentBps("amt_phaseout_rate", retirementTaxBaseYear, "")
	if err != nil {
		return TaxRulesYear{}, err
	}
	amt28BreakpointCents, err := scaledTaxFigureDollarsCents("amt_28_breakpoint", retirementTaxBaseYear, qual, inflationBps, years)
	if err != nil {
		return TaxRulesYear{}, err
	}
	amtLowerRateBps, err := taxFigurePercentBps("amt_rate_low", retirementTaxBaseYear, "")
	if err != nil {
		return TaxRulesYear{}, err
	}
	amtUpperRateBps, err := taxFigurePercentBps("amt_rate_high", retirementTaxBaseYear, "")
	if err != nil {
		return TaxRulesYear{}, err
	}

	// OBBBA SALT cap & phaseout (IRC §164(b)(7)):
	//   2026: enacted ($40,400/$20,200 cap, $505,000/$252,500 threshold)
	//   2027-2029: statutory_scheduled (+100 bps/yr via ScaleDollarsHalfUp)
	//   2030+: statutory_sunset (salt_cap["2030"], phaseout disabled)
	saltPhaseoutRateBps, err := taxFigurePercentBps("salt_phaseout_rate", retirementTaxBaseYear, "")
	if err != nil {
		return TaxRulesYear{}, err
	}
	saltPhaseoutFloorCents, err := taxFigureDollarsCents("salt_phaseout_floor", retirementTaxBaseYear, qual)
	if err != nil {
		return TaxRulesYear{}, err
	}
	var saltBasis string
	var saltCapCents, saltPhaseoutThresholdCents int64
	switch {
	case calendarYear == retirementTaxBaseYear:
		saltBasis = TaxRuleBasisStatutory
		if saltCapCents, err = taxFigureDollarsCents("salt_cap", retirementTaxBaseYear, qual); err != nil {
			return TaxRulesYear{}, err
		}
		if saltPhaseoutThresholdCents, err = taxFigureDollarsCents("salt_phaseout_threshold", retirementTaxBaseYear, qual); err != nil {
			return TaxRulesYear{}, err
		}
	case calendarYear <= saltOBBBALastScheduledYear:
		saltBasis = TaxRuleBasisStatutoryScheduled
		if saltCapCents, err = scaledTaxFigureDollarsCents("salt_cap", retirementTaxBaseYear, qual, saltOBBBAScheduledRateBps, years); err != nil {
			return TaxRulesYear{}, err
		}
		if saltPhaseoutThresholdCents, err = scaledTaxFigureDollarsCents("salt_phaseout_threshold", retirementTaxBaseYear, qual, saltOBBBAScheduledRateBps, years); err != nil {
			return TaxRulesYear{}, err
		}
	default:
		saltBasis = TaxRuleBasisStatutorySunset
		if saltCapCents, err = taxFigureDollarsCents("salt_cap", saltOBBBASunsetYear, qual); err != nil {
			return TaxRulesYear{}, err
		}
		saltPhaseoutThresholdCents = 0
	}

	// Statutorily unindexed mortgage, IRC §121, unrecaptured §1250, and supplemental withholding rules.
	mortgageLimitCents, err := taxFigureDollarsCents("mortgage_acquisition_debt_limit", retirementTaxBaseYear, qual)
	if err != nil {
		return TaxRulesYear{}, err
	}
	section121CapCents, err := taxFigureDollarsCents("section_121_exclusion_cap", retirementTaxBaseYear, qual)
	if err != nil {
		return TaxRulesYear{}, err
	}
	unrecaptured1250MaxRateBps, err := taxFigurePercentBps("unrecaptured_1250_max_rate", retirementTaxBaseYear, "")
	if err != nil {
		return TaxRulesYear{}, err
	}
	suppThresholdCents, err := taxFigureDollarsCents("supplemental_withholding_threshold", retirementTaxBaseYear, "")
	if err != nil {
		return TaxRulesYear{}, err
	}
	suppLowRateBps, err := taxFigurePercentBps("supplemental_withholding_rate_low", retirementTaxBaseYear, "")
	if err != nil {
		return TaxRulesYear{}, err
	}
	suppHighRateBps, err := taxFigurePercentBps("supplemental_withholding_rate_high", retirementTaxBaseYear, "")
	if err != nil {
		return TaxRulesYear{}, err
	}

	return TaxRulesYear{
		CalendarYear:                          calendarYear,
		FilingStatus:                          filingStatus,
		InflationBps:                          inflationBps,
		BracketsBasis:                         bracketsBasis,
		SALTBasis:                             saltBasis,
		OrdinaryBrackets:                      brackets,
		StandardDeductionCents:                stdCents,
		LTCGZeroBracketTopCents:               ltcg0Cents,
		LTCGFifteenBracketTopCents:            ltcg15Cents,
		NIITThresholdCents:                    niitThresholdCents,
		NIITRateBps:                           niitRateBps,
		CapitalLossCapCents:                   capitalLossCapCents,
		AMTExemptionCents:                     amtExemptionCents,
		AMTPhaseoutStartCents:                 amtPhaseoutStartCents,
		AMTPhaseoutRateBps:                    amtPhaseoutRateBps,
		AMT28BreakpointCents:                  amt28BreakpointCents,
		AMTLowerRateBps:                       amtLowerRateBps,
		AMTUpperRateBps:                       amtUpperRateBps,
		SALTCapCents:                          saltCapCents,
		SALTPhaseoutThresholdCents:            saltPhaseoutThresholdCents,
		SALTPhaseoutRateBps:                   saltPhaseoutRateBps,
		SALTPhaseoutFloorCents:                saltPhaseoutFloorCents,
		MortgageAcquisitionDebtLimitCents:     mortgageLimitCents,
		Section121ExclusionCapCents:           section121CapCents,
		Unrecaptured1250MaxRateBps:            unrecaptured1250MaxRateBps,
		SupplementalWithholdingThresholdCents: suppThresholdCents,
		SupplementalWithholdingLowerRateBps:   suppLowRateBps,
		SupplementalWithholdingUpperRateBps:   suppHighRateBps,
	}, nil
}

// DefaultMortgageAcquisitionDebtLimitCents returns the IRC §163(h)(3)(F)(i)(II)
// default qualified residence acquisition indebtedness limit ($750,000.00,
// statutorily unindexed) for calendarYear (>= 2026).
func DefaultMortgageAcquisitionDebtLimitCents(calendarYear int) (int64, error) {
	rules, err := ResolveTaxRulesYear(calendarYear, "single", 0)
	if err != nil {
		return 0, err
	}
	return rules.MortgageAcquisitionDebtLimitCents, nil
}

// BracketTopCents returns the finite upper bound in cents of the ordinary
// income tax bracket matching targetRateBps (e.g. 1000, 1200, 2200, 2400, 3200, 3500).
// Returns (0, false) for the open-ended top bracket or unknown rates.
func (r TaxRulesYear) BracketTopCents(targetRateBps int) (int64, bool) {
	for _, b := range r.OrdinaryBrackets {
		if b.RateBps == targetRateBps && !b.OpenEnded {
			return b.UpToCents, true
		}
	}
	return 0, false
}

// NextOrdinaryBracketCeilingCents returns the first finite federal ordinary
// income bracket upper bound at or above taxableCents, or (0, false) if
// already in the open-ended top bracket.
func (r TaxRulesYear) NextOrdinaryBracketCeilingCents(taxableCents int64) (ceilingCents int64, hasNext bool) {
	for _, b := range r.OrdinaryBrackets {
		if b.OpenEnded {
			return 0, false
		}
		if taxableCents <= b.UpToCents {
			return b.UpToCents, true
		}
	}
	return 0, false
}

// DeductionSplitCents applies deductionCents to ordinaryGrossCents first, with
// any unused deduction offsetting ltcgGrossCents (IRS Schedule D Tax Worksheet /
// Form 1040 QDCGTW), rejecting negative monetary inputs.
func (r TaxRulesYear) DeductionSplitCents(ordinaryGrossCents, ltcgGrossCents, deductionCents int64) (ordTaxableCents, ltcgTaxableCents int64, err error) {
	if ordinaryGrossCents < 0 {
		return 0, 0, fmt.Errorf("ordinary gross income must be nonnegative: %d", ordinaryGrossCents)
	}
	if ltcgGrossCents < 0 {
		return 0, 0, fmt.Errorf("LTCG gross income must be nonnegative: %d", ltcgGrossCents)
	}
	if deductionCents < 0 {
		return 0, 0, fmt.Errorf("deduction must be nonnegative: %d", deductionCents)
	}
	var unusedDed int64
	if ordinaryGrossCents > deductionCents {
		ordTaxableCents = ordinaryGrossCents - deductionCents
	} else {
		unusedDed = deductionCents - ordinaryGrossCents
	}
	if ltcgGrossCents > unusedDed {
		ltcgTaxableCents = ltcgGrossCents - unusedDed
	}
	return ordTaxableCents, ltcgTaxableCents, nil
}

// OrdinaryTaxCents computes progressive federal ordinary income tax on
// ordinaryTaxableCents in exact integer cents using math/big accumulation and
// a single half-away-from-zero round.
func (r TaxRulesYear) OrdinaryTaxCents(ordinaryTaxableCents int64) (int64, error) {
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

// OrdinaryTaxIncrementalCents computes the exact incremental federal ordinary
// income tax caused by adding addedOrdinaryCents on top of
// baseOrdinaryTaxableCents, preserving OrdinaryTaxCents(base) +
// OrdinaryTaxIncrementalCents(base, added) == OrdinaryTaxCents(base + added).
func (r TaxRulesYear) OrdinaryTaxIncrementalCents(baseOrdinaryTaxableCents, addedOrdinaryCents int64) (int64, error) {
	if baseOrdinaryTaxableCents < 0 {
		return 0, fmt.Errorf("base ordinary taxable income must be nonnegative: %d", baseOrdinaryTaxableCents)
	}
	if addedOrdinaryCents < 0 {
		return 0, fmt.Errorf("added ordinary income must be nonnegative: %d", addedOrdinaryCents)
	}
	if addedOrdinaryCents == 0 {
		return 0, nil
	}
	totalTaxable, err := checkedAddInt64(baseOrdinaryTaxableCents, addedOrdinaryCents)
	if err != nil {
		return 0, err
	}
	taxBefore, err := r.OrdinaryTaxCents(baseOrdinaryTaxableCents)
	if err != nil {
		return 0, err
	}
	taxAfter, err := r.OrdinaryTaxCents(totalTaxable)
	if err != nil {
		return 0, err
	}
	return checkedSubInt64(taxAfter, taxBefore)
}

// LTCGTaxCents computes federal long-term capital gains tax (0%/15%/20%) stacked
// on top of ordinaryTaxableCents per the IRS Schedule D Tax Worksheet.
func (r TaxRulesYear) LTCGTaxCents(ordinaryTaxableCents, ltcgTaxableCents int64) (int64, error) {
	if ordinaryTaxableCents < 0 {
		return 0, fmt.Errorf("ordinary taxable income must be nonnegative: %d", ordinaryTaxableCents)
	}
	if ltcgTaxableCents < 0 {
		return 0, fmt.Errorf("LTCG taxable income must be nonnegative: %d", ltcgTaxableCents)
	}
	if ltcgTaxableCents == 0 {
		return 0, nil
	}
	totalTaxable, err := checkedAddInt64(ordinaryTaxableCents, ltcgTaxableCents)
	if err != nil {
		return 0, err
	}

	ordBig := big.NewInt(ordinaryTaxableCents)
	totalBig := big.NewInt(totalTaxable)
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

// NIITTaxCents computes IRC §1411 Net Investment Income Tax (3.8% of the lesser
// of niiCents or magiCents exceeding NIITThresholdCents) in exact integer cents.
func (r TaxRulesYear) NIITTaxCents(magiCents, niiCents int64) (int64, error) {
	if magiCents < 0 {
		return 0, fmt.Errorf("MAGI must be nonnegative: %d", magiCents)
	}
	if niiCents < 0 {
		return 0, fmt.Errorf("net investment income must be nonnegative: %d", niiCents)
	}
	if magiCents <= r.NIITThresholdCents || niiCents == 0 || r.NIITRateBps <= 0 {
		return 0, nil
	}
	excess, err := checkedSubInt64(magiCents, r.NIITThresholdCents)
	if err != nil {
		return 0, err
	}
	base := min(niiCents, excess)
	if base <= 0 {
		return 0, nil
	}
	return MulBpsHalfUp(base, r.NIITRateBps)
}

// Unrecaptured1250TaxCents computes federal tax on unrecaptured IRC §1250 gain
// stacked above ordinaryTaxableCents using ordinary marginal brackets capped at
// Unrecaptured1250MaxRateBps (25% per IRC §1(h)(1)(E)) with single final
// half-away-from-zero rounding.
func (r TaxRulesYear) Unrecaptured1250TaxCents(ordinaryTaxableCents, unrecaptured1250Cents int64) (int64, error) {
	if ordinaryTaxableCents < 0 {
		return 0, fmt.Errorf("ordinary taxable income must be nonnegative: %d", ordinaryTaxableCents)
	}
	if unrecaptured1250Cents < 0 {
		return 0, fmt.Errorf("unrecaptured section 1250 gain must be nonnegative: %d", unrecaptured1250Cents)
	}
	if unrecaptured1250Cents == 0 {
		return 0, nil
	}
	end, err := checkedAddInt64(ordinaryTaxableCents, unrecaptured1250Cents)
	if err != nil {
		return 0, err
	}
	var prevCap int64
	totalTenThousandths := new(big.Int)
	for _, b := range r.OrdinaryBrackets {
		rateBps := min(b.RateBps, r.Unrecaptured1250MaxRateBps)
		if b.OpenEnded {
			lo := max(ordinaryTaxableCents, prevCap)
			if end > lo {
				totalTenThousandths.Add(totalTenThousandths, new(big.Int).Mul(big.NewInt(end-lo), big.NewInt(int64(rateBps))))
			}
			break
		}
		if end <= prevCap {
			break
		}
		lo := max(ordinaryTaxableCents, prevCap)
		hi := min(end, b.UpToCents)
		if hi > lo {
			totalTenThousandths.Add(totalTenThousandths, new(big.Int).Mul(big.NewInt(hi-lo), big.NewInt(int64(rateBps))))
		}
		prevCap = b.UpToCents
	}
	return checkedRoundDivHalfAwayInt64(totalTenThousandths, bigTenThousand)
}

// TentativeMinimumTaxCents computes IRC §55 Alternative Minimum Tax exemption
// (after phaseout), taxable excess, and tentative minimum tax (26%/28% across
// AMT28BreakpointCents) in exact integer cents.
func (r TaxRulesYear) TentativeMinimumTaxCents(amtiCents int64) (exemptionCents, taxableExcessCents, tmtCents int64, err error) {
	if amtiCents < 0 {
		return 0, 0, 0, fmt.Errorf("AMTI must be nonnegative: %d", amtiCents)
	}
	exemptionCents = r.AMTExemptionCents
	if amtiCents > r.AMTPhaseoutStartCents {
		excess, subErr := checkedSubInt64(amtiCents, r.AMTPhaseoutStartCents)
		if subErr != nil {
			return 0, 0, 0, subErr
		}
		reduction, mulErr := MulBpsHalfUp(excess, r.AMTPhaseoutRateBps)
		if mulErr != nil {
			return 0, 0, 0, mulErr
		}
		if reduction >= exemptionCents {
			exemptionCents = 0
		} else {
			exemptionCents -= reduction
		}
	}
	if amtiCents > exemptionCents {
		taxableExcessCents, err = checkedSubInt64(amtiCents, exemptionCents)
		if err != nil {
			return 0, 0, 0, err
		}
	}
	if taxableExcessCents == 0 {
		return exemptionCents, 0, 0, nil
	}
	sliceLow := min(taxableExcessCents, r.AMT28BreakpointCents)
	sliceHigh := max(int64(0), taxableExcessCents-r.AMT28BreakpointCents)
	num := new(big.Int).Mul(big.NewInt(sliceLow), big.NewInt(int64(r.AMTLowerRateBps)))
	if sliceHigh > 0 {
		num.Add(num, new(big.Int).Mul(big.NewInt(sliceHigh), big.NewInt(int64(r.AMTUpperRateBps))))
	}
	tmtCents, err = checkedRoundDivHalfAwayInt64(num, bigTenThousand)
	if err != nil {
		return 0, 0, 0, err
	}
	return exemptionCents, taxableExcessCents, tmtCents, nil
}

// EffectiveSALTCapCents computes the effective IRC §164(b)(7) State and Local
// Tax deduction cap in exact integer cents after high-earner phaseout (or the
// statutory sunset cap in 2030+ independent of MAGI).
func (r TaxRulesYear) EffectiveSALTCapCents(magiCents int64) (int64, error) {
	if magiCents < 0 {
		return 0, fmt.Errorf("MAGI must be nonnegative: %d", magiCents)
	}
	if r.SALTBasis == TaxRuleBasisStatutorySunset || r.SALTPhaseoutRateBps <= 0 || magiCents <= r.SALTPhaseoutThresholdCents {
		return r.SALTCapCents, nil
	}
	excess, err := checkedSubInt64(magiCents, r.SALTPhaseoutThresholdCents)
	if err != nil {
		return 0, err
	}
	reduction, err := MulBpsHalfUp(excess, r.SALTPhaseoutRateBps)
	if err != nil {
		return 0, err
	}
	if reduction >= r.SALTCapCents || r.SALTCapCents-reduction <= r.SALTPhaseoutFloorCents {
		return r.SALTPhaseoutFloorCents, nil
	}
	return r.SALTCapCents - reduction, nil
}

// SupplementalWithholdingCents computes mandatory federal supplemental wage
// withholding under Treas. Reg. §31.3402(g)-1(a)(7) / IRS Pub. 15 (22% up to
// $1,000,000 cumulative annual supplemental wages, 37% above) in exact integer
// cents.
func (r TaxRulesYear) SupplementalWithholdingCents(priorSupplementalCents, currentSupplementalCents int64) (int64, error) {
	if priorSupplementalCents < 0 {
		return 0, fmt.Errorf("prior supplemental wages must be nonnegative: %d", priorSupplementalCents)
	}
	if currentSupplementalCents < 0 {
		return 0, fmt.Errorf("current supplemental wages must be nonnegative: %d", currentSupplementalCents)
	}
	if currentSupplementalCents == 0 {
		return 0, nil
	}
	endSupp, err := checkedAddInt64(priorSupplementalCents, currentSupplementalCents)
	if err != nil {
		return 0, err
	}
	var below int64
	if priorSupplementalCents < r.SupplementalWithholdingThresholdCents {
		below = min(endSupp, r.SupplementalWithholdingThresholdCents) - priorSupplementalCents
	}
	above := currentSupplementalCents - below
	num := new(big.Int).Mul(big.NewInt(below), big.NewInt(int64(r.SupplementalWithholdingLowerRateBps)))
	if above > 0 {
		num.Add(num, new(big.Int).Mul(big.NewInt(above), big.NewInt(int64(r.SupplementalWithholdingUpperRateBps))))
	}
	return checkedRoundDivHalfAwayInt64(num, bigTenThousand)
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
// Delegates core brackets, standard deduction, and LTCG resolution to
// ResolveTaxRulesYear while preserving the single/married_joint retirement contract.
func ResolveFederalRetirementTaxRules(calendarYear int, filingStatus string, inflationBps int) (FederalRetirementTaxRules, error) {
	qual, err := retirementFilingQualifier(filingStatus)
	if err != nil {
		return FederalRetirementTaxRules{}, err
	}
	base, err := ResolveTaxRulesYear(calendarYear, filingStatus, inflationBps)
	if err != nil {
		return FederalRetirementTaxRules{}, err
	}

	years := calendarYear - retirementTaxBaseYear
	seniorBasis := TaxRuleBasisStatutoryActive
	if calendarYear > obbbaLastActiveYear {
		seniorBasis = TaxRuleBasisStatutorySunset
	}

	// Additional aged (65+) standard deduction from tax_figures_TAX_FIGURES.
	agedCents, err := scaledTaxFigureDollarsCents("additional_aged_standard_deduction", retirementTaxBaseYear, qual, inflationBps, years)
	if err != nil {
		return FederalRetirementTaxRules{}, err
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

	return FederalRetirementTaxRules{
		CalendarYear:                base.CalendarYear,
		FilingStatus:                base.FilingStatus,
		InflationBps:                base.InflationBps,
		BracketsBasis:               base.BracketsBasis,
		SeniorDeductionBasis:        seniorBasis,
		OrdinaryBrackets:            base.OrdinaryBrackets,
		StandardDeductionCents:      base.StandardDeductionCents,
		AdditionalAgedPerFilerCents: agedCents,
		OBBBAEnhancedPerFilerCents:  obbbaPerFiler,
		OBBBAPhaseoutStartCents:     obbbaStart,
		OBBBAPhaseoutRateBps:        obbbaRateBps,
		LTCGZeroBracketTopCents:     base.LTCGZeroBracketTopCents,
		LTCGFifteenBracketTopCents:  base.LTCGFifteenBracketTopCents,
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

func (r FederalRetirementTaxRules) taxRulesYear() TaxRulesYear {
	return TaxRulesYear{
		CalendarYear:               r.CalendarYear,
		FilingStatus:               r.FilingStatus,
		InflationBps:               r.InflationBps,
		BracketsBasis:              r.BracketsBasis,
		OrdinaryBrackets:           r.OrdinaryBrackets,
		StandardDeductionCents:     r.StandardDeductionCents,
		LTCGZeroBracketTopCents:    r.LTCGZeroBracketTopCents,
		LTCGFifteenBracketTopCents: r.LTCGFifteenBracketTopCents,
	}
}

// BracketTopCents returns the finite upper bound in cents of the ordinary
// income tax bracket matching targetRateBps (e.g. 1000, 1200, 2200, 2400, 3200, 3500).
// Returns (0, false) for the open-ended top bracket or unknown rates.
func (r FederalRetirementTaxRules) BracketTopCents(targetRateBps int) (int64, bool) {
	return r.taxRulesYear().BracketTopCents(targetRateBps)
}

// OrdinaryTaxCents computes progressive federal ordinary income tax on
// ordinaryTaxableCents in exact integer cents using math/big accumulation and
// a single half-away-from-zero round.
func (r FederalRetirementTaxRules) OrdinaryTaxCents(ordinaryTaxableCents int64) (int64, error) {
	return r.taxRulesYear().OrdinaryTaxCents(ordinaryTaxableCents)
}

// LTCGTaxCents computes federal long-term capital gains tax (0%/15%/20%) stacked
// on top of ordinaryTaxableCents per the IRS Schedule D Tax Worksheet.
func (r FederalRetirementTaxRules) LTCGTaxCents(ordinaryTaxableCents, ltcgTaxableCents int64) (int64, error) {
	return r.taxRulesYear().LTCGTaxCents(ordinaryTaxableCents, ltcgTaxableCents)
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

	yr := r.taxRulesYear()
	ordTaxable, ltcgTaxable, err := yr.DeductionSplitCents(ordinaryGrossCents, ltcgGrossCents, dedCents)
	if err != nil {
		return FederalTaxBreakdownCents{}, err
	}

	ordTax, err := yr.OrdinaryTaxCents(ordTaxable)
	if err != nil {
		return FederalTaxBreakdownCents{}, err
	}
	ltcgTax, err := yr.LTCGTaxCents(ordTaxable, ltcgTaxable)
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
	// Provisional income uses integer-cent division for ssGross/2:
	//   provisional = otherOrdinary + realizedLTCG + taxExemptInterest + ssGross/2
	halfSS := new(big.Int).Quo(ssBig, bigTwo)
	provBig := new(big.Int).Add(nonSS, halfSS)
	if !provBig.IsInt64() {
		return SocialSecurityTaxabilityCents{}, errors.New("integer-cent calculation overflowed int64")
	}
	provisionalCents := provBig.Int64()

	if ssGrossCents == 0 {
		return SocialSecurityTaxabilityCents{
			TaxableCents:         0,
			ProvisionalCents:     provisionalCents,
			BaseThresholdCents:   firstCents,
			SecondThresholdCents: secondCents,
			RuleBasis:            TaxRuleBasisStatutoryUnindexed,
		}, nil
	}

	// Exact integer-cent computation in hundredths of a cent so there is one final round:
	//   lower = 50 * min(ssGross, max(0, min(prov, T2) - T1)) / 100
	//   upper = 85 * max(0, prov - T2) / 100
	//   cap   = 85 * ssGross / 100
	firstBig := big.NewInt(firstCents)
	secondBig := big.NewInt(secondCents)

	band1 := new(big.Int).Sub(minBig(provBig, secondBig), firstBig)
	if band1.Sign() < 0 {
		band1.SetInt64(0)
	}
	lower := minBig(ssBig, band1)

	above2 := new(big.Int).Sub(provBig, secondBig)
	if above2.Sign() < 0 {
		above2.SetInt64(0)
	}

	total100 := new(big.Int).Add(
		new(big.Int).Mul(bigFifty, lower),
		new(big.Int).Mul(bigEightyFive, above2),
	)
	cap100 := new(big.Int).Mul(bigEightyFive, ssBig)
	taxableCents, err := checkedRoundDivHalfAwayInt64(minBig(cap100, total100), bigHundred)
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

func canonicalFilingQualifier(filingStatus string) (string, error) {
	switch filingStatus {
	case "single":
		return "single", nil
	case "married_joint":
		return "mfj", nil
	case "married_separate":
		return "mfs", nil
	case "head_of_household":
		return "hoh", nil
	default:
		return "", fmt.Errorf("unsupported federal filing status %q", filingStatus)
	}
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

func taxFigureDollarsCents(parameter string, year int, qualifier string) (int64, error) {
	raw, err := taxFigureValue(parameter, year, qualifier)
	if err != nil {
		return 0, err
	}
	if math.IsNaN(raw) || math.IsInf(raw, 0) || raw < 0 {
		return 0, fmt.Errorf("invalid dollar figure %q (%d/%s): %v", parameter, year, qualifier, raw)
	}
	return dollarsToCents(raw), nil
}

func scaledTaxFigureDollarsCents(parameter string, year int, qualifier string, bps, scaleYears int) (int64, error) {
	baseCents, err := taxFigureDollarsCents(parameter, year, qualifier)
	if err != nil {
		return 0, err
	}
	scaled, err := ScaleDollarsHalfUp(baseCents, bps, scaleYears)
	if err != nil {
		return 0, fmt.Errorf("scale %s: %w", parameter, err)
	}
	return scaled, nil
}

func taxFigurePercentBps(parameter string, year int, qualifier string) (int, error) {
	raw, err := taxFigureValue(parameter, year, qualifier)
	if err != nil {
		return 0, err
	}
	if math.IsNaN(raw) || math.IsInf(raw, 0) || raw < 0 {
		return 0, fmt.Errorf("invalid percent figure %q (%d/%s): %v", parameter, year, qualifier, raw)
	}
	return int(math.Round(raw * 100)), nil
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

func checkedSubInt64(a, b int64) (int64, error) {
	if (b > 0 && a < math.MinInt64+b) || (b < 0 && a > math.MaxInt64+b) {
		return 0, errors.New("integer-cent subtraction overflowed int64")
	}
	return a - b, nil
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
