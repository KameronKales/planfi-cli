package specialist

import (
	"fmt"
	"math"
	"math/big"
)

// FederalTLHTaxParams2026 holds cent-exact 2026 federal tax parameters loaded
// directly from the embedded tax-rules-2026.json dataset.
type FederalTLHTaxParams2026 struct {
	StandardDeductionCents int64
	CapitalLossCapCents    int64
	LTCG0TopCents          int64
	LTCG15TopCents         int64
	NIITThresholdCents     int64
	NIITRateBps            int64 // 380 for 3.8%
	OrdinaryBrackets       []FederalBracket2026
}

// FederalBracket2026 represents one progressive ordinary income tax bracket.
// UpToCents == 0 indicates the top unbounded bracket (37%).
type FederalBracket2026 struct {
	UpToCents int64
	RateBps   int64
}

func tlhFilingStatusQualifier(filingStatus string) (string, error) {
	switch filingStatus {
	case "single":
		return "single", nil
	case "married_joint":
		return "mfj", nil
	case "head_of_household":
		return "hoh", nil
	case "married_separate":
		return "mfs", nil
	default:
		return "", fmt.Errorf("unsupported filing status %q", filingStatus)
	}
}

func readTaxFigureDollarsCents(param string, year int, qualifier string) (int64, error) {
	fig, err := TaxFigure(param, year, qualifier, nil)
	if err != nil {
		return 0, err
	}
	val, ok := fig["value"].(float64)
	if !ok || math.IsNaN(val) || math.IsInf(val, 0) || val < 0 {
		return 0, fmt.Errorf("invalid %s (%s) figure for %d", param, qualifier, year)
	}
	return int64(math.Round(val * 100)), nil
}

// LoadFederalTLHTaxParams2026 loads 2026 federal ordinary brackets, standard
// deduction, LTCG thresholds, NIIT threshold/rate, and IRC §1211(b) capital
// loss ordinary-income cap from tax-rules-2026.json in exact integer cents.
func LoadFederalTLHTaxParams2026(filingStatus string) (FederalTLHTaxParams2026, error) {
	var out FederalTLHTaxParams2026
	qual, err := tlhFilingStatusQualifier(filingStatus)
	if err != nil {
		return out, err
	}
	if out.StandardDeductionCents, err = readTaxFigureDollarsCents("standard_deduction", 2026, qual); err != nil {
		return out, err
	}
	if out.CapitalLossCapCents, err = readTaxFigureDollarsCents("capital_loss_ordinary_limit", 2026, qual); err != nil {
		return out, err
	}
	if out.LTCG0TopCents, err = readTaxFigureDollarsCents("ltcg_0_bracket_top", 2026, qual); err != nil {
		return out, err
	}
	if out.LTCG15TopCents, err = readTaxFigureDollarsCents("ltcg_15_bracket_top", 2026, qual); err != nil {
		return out, err
	}
	if out.NIITThresholdCents, err = readTaxFigureDollarsCents("niit_threshold", 2026, qual); err != nil {
		return out, err
	}
	niitFig, err := TaxFigure("niit_rate", 2026, "", nil)
	if err != nil {
		return out, err
	}
	niitPct, ok := niitFig["value"].(float64)
	if !ok || math.IsNaN(niitPct) || math.IsInf(niitPct, 0) || niitPct < 0 {
		return out, fmt.Errorf("invalid niit_rate for 2026")
	}
	out.NIITRateBps = int64(math.Round(niitPct * 100))

	// Load ordinary brackets from embedded 2026 table; per IRC §1(j)(2)(D) and
	// IRS Rev. Proc. 2025-32, 2026 MFS brackets are exactly half of MFJ.
	bracketKey := filingStatus
	halve := false
	if filingStatus == "married_separate" {
		bracketKey = "married_joint"
		halve = true
	}
	bracketsVal := get(federal_tax_BRACKETS_2026, bracketKey)
	if nullish(bracketsVal) {
		return out, fmt.Errorf("missing 2026 ordinary brackets for %q", filingStatus)
	}
	for _, row := range elements(bracketsVal) {
		rateBps := int64(math.Round(number(get(row, "rate")) * 10000))
		upTo := number(get(row, "upTo"))
		var capCents int64
		if !math.IsInf(upTo, 1) {
			capCents = int64(math.Round(upTo * 100))
			if halve {
				capCents /= 2
			}
		}
		out.OrdinaryBrackets = append(out.OrdinaryBrackets, FederalBracket2026{
			UpToCents: capCents,
			RateBps:   rateBps,
		})
	}
	return out, nil
}

// ComputeProgressiveOrdinaryTaxCents computes progressive federal ordinary tax
// on taxableOrdinaryCents (>= 0) using exact integer-cent big.Int arithmetic.
func ComputeProgressiveOrdinaryTaxCents(taxableOrdinaryCents int64, brackets []FederalBracket2026) int64 {
	if taxableOrdinaryCents <= 0 {
		return 0
	}
	var prevCap int64
	totalTenThousandths := new(big.Int)
	for _, b := range brackets {
		if b.UpToCents == 0 {
			slice := taxableOrdinaryCents - prevCap
			if slice > 0 {
				totalTenThousandths.Add(totalTenThousandths, new(big.Int).Mul(big.NewInt(slice), big.NewInt(b.RateBps)))
			}
			break
		}
		if taxableOrdinaryCents <= prevCap {
			break
		}
		hi := min(taxableOrdinaryCents, b.UpToCents)
		if slice := hi - prevCap; slice > 0 {
			totalTenThousandths.Add(totalTenThousandths, new(big.Int).Mul(big.NewInt(slice), big.NewInt(b.RateBps)))
		}
		prevCap = b.UpToCents
	}
	return roundDivHalfAwayInt64(totalTenThousandths, bigTenThousand)
}

// ComputeStackedLTCGTaxCents computes federal preferential long-term capital
// gains tax on netLTCGCents (>= 0) stacked on top of taxableOrdinaryCents (>= 0).
func ComputeStackedLTCGTaxCents(taxableOrdinaryCents, netLTCGCents, top0Cents, top15Cents int64) int64 {
	if netLTCGCents <= 0 {
		return 0
	}
	if taxableOrdinaryCents < 0 {
		taxableOrdinaryCents = 0
	}
	start := taxableOrdinaryCents
	end := taxableOrdinaryCents + netLTCGCents
	totalTenThousandths := new(big.Int)

	// 15% band: [max(start, top0), min(end, top15)]
	band15Lo := max(start, top0Cents)
	band15Hi := min(end, top15Cents)
	if band15Hi > band15Lo {
		totalTenThousandths.Add(totalTenThousandths, new(big.Int).Mul(big.NewInt(band15Hi-band15Lo), big.NewInt(1500)))
	}
	// 20% band: [max(start, top15), end]
	band20Lo := max(start, top15Cents)
	if end > band20Lo {
		totalTenThousandths.Add(totalTenThousandths, new(big.Int).Mul(big.NewInt(end-band20Lo), big.NewInt(2000)))
	}
	return roundDivHalfAwayInt64(totalTenThousandths, bigTenThousand)
}

// ComputeNIITCents computes IRC §1411 3.8% Net Investment Income Tax in exact integer cents.
func ComputeNIITCents(magiCents, niiCents, thresholdCents, rateBps int64) int64 {
	if magiCents <= thresholdCents || niiCents <= 0 || rateBps <= 0 {
		return 0
	}
	base := min(niiCents, magiCents-thresholdCents)
	if base <= 0 {
		return 0
	}
	return roundDivHalfAwayInt64(new(big.Int).Mul(big.NewInt(base), big.NewInt(rateBps)), bigTenThousand)
}
