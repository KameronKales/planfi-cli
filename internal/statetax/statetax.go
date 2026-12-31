// Package statetax provides immutable, versioned U.S. state income tax
// schedules and checked integer-cent tax evaluation for PlanFi planning
// operations. It has no CLI or household storage dependencies.
package statetax

import (
	"errors"
	"fmt"
	"math"
	"math/big"
	"slices"
)

const (
	// RulesVersion2026 identifies the first reviewed 2026 state income tax
	// rules edition (full-year FL and MA ordinary + 4% surtax).
	RulesVersion2026 = "us-state-income-2026.1"

	// ElectionFullYearMAOrdinaryFullyTaxable confirms full-year sole-state
	// Massachusetts residency for the filing unit, 5% ordinary income before
	// the 4% surtax, zero unrecovered MA-taxed IRA contributions for the
	// converting owner, dollar-for-dollar conversion inclusion in MA taxable
	// income, no unused deductions/low-income relief/credits altering modeled
	// liability, and baseline MA tax funded separately.
	ElectionFullYearMAOrdinaryFullyTaxable = "full_year_ma_ordinary_fully_taxable"

	// ElectionFullYearFL confirms full-year sole-state Florida residency with
	// no state personal income tax.
	ElectionFullYearFL = "full_year_fl"

	// ElectionOther explicitly declares a known state tax situation outside
	// supported full-year elections (such as part-year residency, unrecovered
	// MA basis, or local income tax) so callers fail closed as unsupported.
	ElectionOther = "other"

	// MA2026SurtaxThresholdCents is the 2026 Massachusetts 4% surtax threshold
	// ($1,107,750.00 in integer cents) per M.G.L. c. 62 §4(d) and MA DOR 2026
	// inflation adjustment.
	MA2026SurtaxThresholdCents int64 = 110_775_000
)

var (
	// ErrMalformedStateCode indicates a state code is not two uppercase ASCII letters.
	ErrMalformedStateCode = errors.New("stateCode must be a two-letter uppercase state code")
	// ErrUnknownElection indicates a stateTaxElection token is unrecognized.
	ErrUnknownElection = errors.New("unknown stateTaxElection")
	// ErrUnsupportedState indicates a well-formed state code has no modeled schedule.
	ErrUnsupportedState = errors.New("state income tax is not supported for this state")
	// ErrUnsupportedYear indicates the tax year has no modeled state schedule.
	ErrUnsupportedYear = errors.New("state income tax is not supported for this tax year")
	// ErrUnsupportedStatus indicates the filing status has no modeled state schedule.
	ErrUnsupportedStatus = errors.New("state income tax is not supported for this filing status")
	// ErrUnsupportedElection indicates the election is outside supported scope.
	ErrUnsupportedElection = errors.New("state tax election is outside supported scope")
	// ErrNegativeAmount indicates a negative cent amount was supplied.
	ErrNegativeAmount = errors.New("amount must be nonnegative")
	// ErrOverflow indicates integer-cent arithmetic exceeded signed 64-bit bounds.
	ErrOverflow = errors.New("integer cent overflow")
)

var (
	bigZero        = big.NewInt(0)
	bigTwo         = big.NewInt(2)
	bigTenThousand = big.NewInt(10_000)
	bigMaxInt64    = big.NewInt(math.MaxInt64)
	bigMinInt64    = big.NewInt(math.MinInt64)
)

// Source records a primary statutory or revenue-department authority for a
// state income tax schedule.
type Source struct {
	Citation string
	URL      string
}

// Bracket defines one progressive taxable-income band in integer cents and
// integer basis points (100 bps = 1%).
type Bracket struct {
	UpToCents int64
	OpenEnded bool
	RateBps   int
}

// Surcharge defines an additional flat tax rate in basis points applied to
// taxable income strictly above ThresholdCents.
type Surcharge struct {
	ThresholdCents int64
	RateBps        int
}

// Schedule is an immutable, versioned state income tax schedule for one
// (year, stateCode, filingStatus) tuple.
type Schedule struct {
	Year                          int
	StateCode                     string
	FilingStatus                  string
	RulesVersion                  string
	SupportedElection             string
	RequiresBaselineTaxableIncome bool
	Brackets                      []Bracket
	Surcharges                    []Surcharge
	Sources                       []Source
}

type scheduleKey struct {
	year         int
	stateCode    string
	filingStatus string
}

var ma2026Sources = []Source{
	{
		Citation: "Massachusetts Department of Revenue, Tax Rates (5% Part B ordinary income)",
		URL:      "https://www.mass.gov/info-details/tax-rates",
	},
	{
		Citation: "M.G.L. c. 62 §4(d) (4% surtax on taxable income above indexed threshold)",
		URL:      "https://malegislature.gov/Laws/GeneralLaws/PartI/TitleIX/Chapter62/Section4",
	},
	{
		Citation: "Massachusetts Department of Revenue, 2026 4% Surtax Threshold ($1,107,750)",
		URL:      "https://www.mass.gov/info-details/massachusetts-4-surtax-on-taxable-income",
	},
	{
		Citation: "Massachusetts Department of Revenue, Tax Treatment of Non-Government Pensions and IRA Conversions",
		URL:      "https://www.mass.gov/info-details/tax-treatment-of-non-government-pensions",
	},
	{
		Citation: "Massachusetts Department of Revenue, No Tax Status and Limited Income Credit",
		URL:      "https://www.mass.gov/info-details/no-tax-status-and-limited-income-credit",
	},
}

var fl2026Sources = []Source{
	{
		Citation: "Florida Department of Revenue FAQ 1466 (No individual personal income tax)",
		URL:      "https://floridarevenue.com/faq/Pages/FAQDetails.aspx?FAQID=1466",
	},
}

var schedules = map[scheduleKey]Schedule{
	{year: 2026, stateCode: "MA", filingStatus: "single"}: {
		Year:                          2026,
		StateCode:                     "MA",
		FilingStatus:                  "single",
		RulesVersion:                  RulesVersion2026,
		SupportedElection:             ElectionFullYearMAOrdinaryFullyTaxable,
		RequiresBaselineTaxableIncome: true,
		Brackets: []Bracket{
			{OpenEnded: true, RateBps: 500},
		},
		Surcharges: []Surcharge{
			{ThresholdCents: MA2026SurtaxThresholdCents, RateBps: 400},
		},
		Sources: ma2026Sources,
	},
	{year: 2026, stateCode: "MA", filingStatus: "married_joint"}: {
		Year:                          2026,
		StateCode:                     "MA",
		FilingStatus:                  "married_joint",
		RulesVersion:                  RulesVersion2026,
		SupportedElection:             ElectionFullYearMAOrdinaryFullyTaxable,
		RequiresBaselineTaxableIncome: true,
		Brackets: []Bracket{
			{OpenEnded: true, RateBps: 500},
		},
		Surcharges: []Surcharge{
			{ThresholdCents: MA2026SurtaxThresholdCents, RateBps: 400},
		},
		Sources: ma2026Sources,
	},
	{year: 2026, stateCode: "FL", filingStatus: "single"}: {
		Year:                          2026,
		StateCode:                     "FL",
		FilingStatus:                  "single",
		RulesVersion:                  RulesVersion2026,
		SupportedElection:             ElectionFullYearFL,
		RequiresBaselineTaxableIncome: false,
		Sources:                       fl2026Sources,
	},
	{year: 2026, stateCode: "FL", filingStatus: "married_joint"}: {
		Year:                          2026,
		StateCode:                     "FL",
		FilingStatus:                  "married_joint",
		RulesVersion:                  RulesVersion2026,
		SupportedElection:             ElectionFullYearFL,
		RequiresBaselineTaxableIncome: false,
		Sources:                       fl2026Sources,
	},
}

// ValidStateCodeFormat reports whether code consists of exactly two uppercase
// ASCII letters (for example "MA", "FL", "CA").
func ValidStateCodeFormat(code string) bool {
	return len(code) == 2 && code[0] >= 'A' && code[0] <= 'Z' && code[1] >= 'A' && code[1] <= 'Z'
}

// IsKnownElection reports whether election is a recognized stateTaxElection token.
func IsKnownElection(election string) bool {
	switch election {
	case ElectionFullYearMAOrdinaryFullyTaxable, ElectionFullYearFL, ElectionOther:
		return true
	default:
		return false
	}
}

// ElectionMatchesState reports whether a known election token is syntactically
// compatible with stateCode. ElectionOther is valid for any well-formed state
// code and fails closed as unsupported during domain evaluation.
func ElectionMatchesState(stateCode, election string) bool {
	switch election {
	case ElectionOther:
		return ValidStateCodeFormat(stateCode)
	case ElectionFullYearMAOrdinaryFullyTaxable:
		return stateCode == "MA"
	case ElectionFullYearFL:
		return stateCode == "FL"
	default:
		return false
	}
}

// SupportedState reports whether stateCode has a modeled schedule in any
// supported tax year (currently 2026 FL and MA).
func SupportedState(stateCode string) bool {
	return stateCode == "MA" || stateCode == "FL"
}

// Lookup returns a cloned immutable Schedule for the requested tax year,
// two-letter uppercase state code, and filing status ("single" or
// "married_joint").
func Lookup(year int, stateCode, filingStatus string) (Schedule, error) {
	if !ValidStateCodeFormat(stateCode) {
		return Schedule{}, fmt.Errorf("%w: %q", ErrMalformedStateCode, stateCode)
	}
	if year != 2026 {
		return Schedule{}, fmt.Errorf("%w: %d", ErrUnsupportedYear, year)
	}
	if filingStatus != "single" && filingStatus != "married_joint" {
		return Schedule{}, fmt.Errorf("%w: %q", ErrUnsupportedStatus, filingStatus)
	}
	s, ok := schedules[scheduleKey{year: year, stateCode: stateCode, filingStatus: filingStatus}]
	if !ok {
		return Schedule{}, fmt.Errorf("%w: %s (%d)", ErrUnsupportedState, stateCode, year)
	}
	return Schedule{
		Year:                          s.Year,
		StateCode:                     s.StateCode,
		FilingStatus:                  s.FilingStatus,
		RulesVersion:                  s.RulesVersion,
		SupportedElection:             s.SupportedElection,
		RequiresBaselineTaxableIncome: s.RequiresBaselineTaxableIncome,
		Brackets:                      slices.Clone(s.Brackets),
		Surcharges:                    slices.Clone(s.Surcharges),
		Sources:                       slices.Clone(s.Sources),
	}, nil
}

// CheckedAddCents returns a + b for nonnegative integer cents, failing with
// ErrNegativeAmount or ErrOverflow rather than wrapping around.
func CheckedAddCents(a, b int64) (int64, error) {
	if a < 0 || b < 0 {
		return 0, ErrNegativeAmount
	}
	if a > math.MaxInt64-b {
		return 0, ErrOverflow
	}
	return a + b, nil
}

// AnnualTaxCents computes the annual modeled state income tax in exact integer
// cents using big.Int basis-point arithmetic, rounding the total annual
// liability once to the nearest cent with half ties rounded away from zero.
func (s Schedule) AnnualTaxCents(taxableCents int64) (int64, error) {
	if taxableCents < 0 {
		return 0, ErrNegativeAmount
	}
	if taxableCents == 0 || (len(s.Brackets) == 0 && len(s.Surcharges) == 0) {
		return 0, nil
	}

	totalTenThousandths := new(big.Int)
	var prev int64
	for _, b := range s.Brackets {
		if b.OpenEnded {
			if taxableCents > prev {
				slice := taxableCents - prev
				totalTenThousandths.Add(totalTenThousandths, new(big.Int).Mul(big.NewInt(slice), big.NewInt(int64(b.RateBps))))
			}
			break
		}
		if b.UpToCents <= prev {
			continue
		}
		if taxableCents <= prev {
			break
		}
		hi := min(taxableCents, b.UpToCents)
		slice := hi - prev
		totalTenThousandths.Add(totalTenThousandths, new(big.Int).Mul(big.NewInt(slice), big.NewInt(int64(b.RateBps))))
		prev = b.UpToCents
	}

	for _, sc := range s.Surcharges {
		if taxableCents > sc.ThresholdCents {
			excess := taxableCents - sc.ThresholdCents
			totalTenThousandths.Add(totalTenThousandths, new(big.Int).Mul(big.NewInt(excess), big.NewInt(int64(sc.RateBps))))
		}
	}

	return checkedRoundDivHalfAwayInt64(totalTenThousandths, bigTenThousand)
}

// ConversionTaxCents evaluates T(baselineCents + conversionCents) and
// delta = T(baselineCents + conversionCents) - T(baselineCents), rounding each
// annual liability once (half ties away from zero) before taking the difference.
func (s Schedule) ConversionTaxCents(baselineCents, conversionCents int64) (annualTaxCents, deltaTaxCents int64, err error) {
	if baselineCents < 0 || conversionCents < 0 {
		return 0, 0, ErrNegativeAmount
	}
	totalTaxableCents, err := CheckedAddCents(baselineCents, conversionCents)
	if err != nil {
		return 0, 0, err
	}
	baseTax, err := s.AnnualTaxCents(baselineCents)
	if err != nil {
		return 0, 0, err
	}
	if conversionCents == 0 {
		return baseTax, 0, nil
	}
	totalTax, err := s.AnnualTaxCents(totalTaxableCents)
	if err != nil {
		return 0, 0, err
	}
	return totalTax, totalTax - baseTax, nil
}

func checkedRoundDivHalfAwayInt64(num, den *big.Int) (int64, error) {
	if den.Sign() <= 0 {
		return 0, errors.New("denominator must be positive")
	}
	if num.Sign() == 0 {
		return 0, nil
	}
	neg := num.Sign() < 0
	absNum := new(big.Int).Abs(num)
	q, r := new(big.Int).QuoRem(absNum, den, new(big.Int))
	twoR := new(big.Int).Mul(r, bigTwo)
	if twoR.Cmp(den) >= 0 {
		q.Add(q, big.NewInt(1))
	}
	if neg {
		q.Neg(q)
	}
	if q.Cmp(bigMaxInt64) > 0 || q.Cmp(bigMinInt64) < 0 {
		return 0, ErrOverflow
	}
	if q.Cmp(bigZero) < 0 {
		return 0, ErrNegativeAmount
	}
	return q.Int64(), nil
}
