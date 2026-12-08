package planning

import (
	"context"
	"errors"
	"fmt"
	"math"
	"math/big"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/retirement"
	"github.com/KameronKales/planfi-cli/internal/specialist"
)

const (
	retirementStrategyMinYear            = 2026
	retirementStrategyMaxYear            = 2199
	retirementStrategyMaxYears           = 40
	retirementStrategyMaxStrategies      = 8
	retirementStrategyMaxPretaxAccounts  = 8
	retirementStrategyMaxInflationBps    = 1500
	retirementStrategyMinReturnBps       = -5000
	retirementStrategyMaxReturnBps       = 3000
	retirementStrategyMaxPretaxTermBps   = 5000
	retirementStrategyMaxTaxableTermBps  = 3000
	retirementStrategyMaxHouseholdSize   = 20
	retirementStrategyMaxIRMAATier       = 5
	retirementStrategyMinClaimAgeMonths  = 744
	retirementStrategyMaxClaimAgeMonths  = 840
	retirementStrategyWithholdPenaltyAge = 60
	retirementStrategyMinBirthYear       = 1900
	retirementStrategyMaxIRSRowAge       = 120
)

var retirementStrategyValidBracketRateBps = map[int]bool{
	1000: true,
	1200: true,
	2200: true,
	2400: true,
	3200: true,
	3500: true,
}

var retirementStrategyValidStates = map[string]bool{
	"AL": true, "AK": true, "AZ": true, "AR": true, "CA": true, "CO": true,
	"CT": true, "DE": true, "DC": true, "FL": true, "GA": true, "HI": true,
	"ID": true, "IL": true, "IN": true, "IA": true, "KS": true, "KY": true,
	"LA": true, "ME": true, "MD": true, "MA": true, "MI": true, "MN": true,
	"MS": true, "MO": true, "MT": true, "NE": true, "NV": true, "NH": true,
	"NJ": true, "NM": true, "NY": true, "NC": true, "ND": true, "OH": true,
	"OK": true, "OR": true, "PA": true, "RI": true, "SC": true, "SD": true,
	"TN": true, "TX": true, "UT": true, "VT": true, "VA": true, "WA": true,
	"WV": true, "WI": true, "WY": true,
}

// CompareRetirementStrategy compares 1 to 8 inline multi-year retirement
// drawdown strategies over 1 to 40 calendar years using checked integer-cent
// arithmetic, statutory vs inflation-indexed federal tax rules, IRS Pub. 590-B
// RMDs, IRC §86 Social Security taxation, 2-year Medicare IRMAA lookback,
// discontinuity-safe ACA 400% FPL Marketplace PTC/cliffs, and multi-year Roth
// conversion ladders.
func CompareRetirementStrategy(ctx context.Context, req RetirementStrategyRequest) (RetirementStrategyResult, error) {
	return compareRetirementStrategyWithStatusPointer(ctx, req, "/household/filingStatus")
}

func compareRetirementStrategyWithStatusPointer(ctx context.Context, req RetirementStrategyRequest, filingStatusPointer string) (RetirementStrategyResult, error) {
	var empty RetirementStrategyResult
	if err := ctx.Err(); err != nil {
		return empty, err
	}
	if req.Scenario != "" && req.Household != nil {
		return empty, contractjson.At("scenario", errors.New("supply either scenario or household, not both"))
	}
	if req.Scenario != "" {
		return empty, contractjson.At("scenario", errors.New("saved scenario requires a Household; use Household.CompareRetirementStrategy"))
	}
	if req.Household == nil {
		return empty, contractjson.At("household", errors.New("supply either household or scenario"))
	}

	v, unsupportedIssues, insufficientIssues, err := validateRetirementStrategyRequest(req, filingStatusPointer)
	if err != nil {
		return empty, err
	}

	statutoryYears := make([]int, 0, 1)
	projectedYears := make([]int, 0, v.years)
	for i := 0; i < v.years; i++ {
		y := v.firstCalendarYear + i
		if y == retirementStrategyMinYear {
			statutoryYears = append(statutoryYears, y)
		} else {
			projectedYears = append(projectedYears, y)
		}
	}

	baseResult := RetirementStrategyResult{
		RulesVersion:       specialist.TaxRulesInfo().RulesVersion,
		FirstCalendarYear:  v.firstCalendarYear,
		Years:              v.years,
		BaselineStrategyID: v.strategies[0].id,
		StatutoryTaxYears:  statutoryYears,
		ProjectedTaxYears:  projectedYears,
		TerminalTaxRates:   v.terminalTaxRates,
		Exclusions:         slices.Clone(retirementStrategyExclusions),
		Issues:             []RetirementStrategyIssue{},
		Strategies:         []RetirementStrategyOutcome{},
	}

	if len(unsupportedIssues) > 0 {
		baseResult.Status = "unsupported"
		baseResult.Issues = unsupportedIssues
		return baseResult, nil
	}
	if len(insufficientIssues) > 0 {
		baseResult.Status = "insufficient_input"
		baseResult.Issues = insufficientIssues
		return baseResult, nil
	}

	outcomes := make([]RetirementStrategyOutcome, len(v.strategies))
	for i, strat := range v.strategies {
		if err := ctx.Err(); err != nil {
			return empty, err
		}
		outcome, err := runRetirementStrategy(ctx, v, strat)
		if err != nil {
			return empty, err
		}
		outcomes[i] = outcome
	}

	baseline := outcomes[0].Summary
	for i := range outcomes {
		delta, err := retirementStrategyDeltaVsBaseline(outcomes[i].Summary, baseline)
		if err != nil {
			return empty, err
		}
		outcomes[i].DeltaVsBaseline = delta
	}

	baseResult.Status = "complete"
	baseResult.Strategies = outcomes
	return baseResult, nil
}

type validatedRetirementStrategy struct {
	firstCalendarYear          int
	years                      int
	inflationBps               int
	healthcareInflationBps     int
	irmaaIndexing              string
	terminalTaxRates           RetirementStrategyTerminalRates
	priorMagi                  map[int]int64
	filingStatus               string
	taxpayerBirthDates         []string
	baseAnnualSpendingCents    int64
	otherOrdinaryIncomeCents   int64
	otherOrdinaryIncomeIndexed bool
	taxExemptInterestCents     int64
	cashCents                  int64
	cashReturnBps              int
	taxableCents               int64
	taxableBasisCents          int64
	taxableReturnBps           int
	pretaxAccounts             []validatedPretaxAccount
	rothCents                  int64
	rothReturnBps              int
	socialSecurity             []validatedSocialSecurity
	medicare                   *validatedMedicareConfig
	aca                        *validatedACAConfig
	strategies                 []validatedStrategyConfig
}

type validatedPretaxAccount struct {
	id                  string
	birthYear           int
	openingBalanceCents int64
	annualReturnBps     int
	soleSpouseBirthYear *int
}

type validatedSocialSecurity struct {
	id             string
	isPIA          bool
	annualBenefit  int64
	startYear      int
	startMonth     int
	worker         claimWorker
	claimAgeMonths int
	colaBps        int
}

type validatedMedicareConfig struct {
	enrollees []RetirementStrategyMedicareEnrollee
}

type validatedACAConfig struct {
	startYear             int
	endYear               int
	state                 string
	householdSize         int
	annualBenchmarkCents  int64
	annualEnrollmentCents int64
}

type validatedStrategyConfig struct {
	id              string
	name            string
	withdrawalOrder string
	rothConversion  *validatedRothConfig
	ssOverrides     map[string]int
}

type validatedRothConfig struct {
	startYear            int
	endYear              int
	targetBracketRateBps *int
	maxAnnualCents       *int64
	avoidIrmaaTier       int
	avoidAcaCliff        bool
	conversionTaxSource  string
}

func validateRetirementStrategyRequest(req RetirementStrategyRequest, filingStatusPointer string) (validatedRetirementStrategy, []RetirementStrategyIssue, []RetirementStrategyIssue, error) {
	var v validatedRetirementStrategy
	var unsupported []RetirementStrategyIssue
	var insufficient []RetirementStrategyIssue

	if req.FirstCalendarYear == nil {
		return v, nil, nil, contractjson.At("firstCalendarYear", errors.New("firstCalendarYear is required"))
	}
	firstYear := *req.FirstCalendarYear
	if firstYear < retirementStrategyMinYear || firstYear > retirementStrategyMaxYear {
		return v, nil, nil, contractjson.At("firstCalendarYear", fmt.Errorf("firstCalendarYear must be in [%d, %d]", retirementStrategyMinYear, retirementStrategyMaxYear))
	}
	v.firstCalendarYear = firstYear

	if req.Years == nil {
		return v, nil, nil, contractjson.At("years", errors.New("years is required"))
	}
	years := *req.Years
	if years < 1 || years > retirementStrategyMaxYears {
		return v, nil, nil, contractjson.At("years", fmt.Errorf("years must be in [1, %d]", retirementStrategyMaxYears))
	}
	v.years = years
	lastYear := firstYear + years - 1

	if req.InflationBps != nil {
		if *req.InflationBps < 0 || *req.InflationBps > retirementStrategyMaxInflationBps {
			return v, nil, nil, contractjson.At("inflationBps", fmt.Errorf("inflationBps must be in [0, %d]", retirementStrategyMaxInflationBps))
		}
		v.inflationBps = *req.InflationBps
	}

	v.healthcareInflationBps = v.inflationBps
	if req.HealthcareInflationBps != nil {
		if *req.HealthcareInflationBps < 0 || *req.HealthcareInflationBps > retirementStrategyMaxInflationBps {
			return v, nil, nil, contractjson.At("healthcareInflationBps", fmt.Errorf("healthcareInflationBps must be in [0, %d]", retirementStrategyMaxInflationBps))
		}
		v.healthcareInflationBps = *req.HealthcareInflationBps
	}

	switch req.IRMAAIndexing {
	case "", specialist.IRMAAIndexingProjected:
		v.irmaaIndexing = specialist.IRMAAIndexingProjected
	case specialist.IRMAAIndexingFrozen:
		v.irmaaIndexing = specialist.IRMAAIndexingFrozen
	default:
		return v, nil, nil, contractjson.At("irmaaIndexing", errors.New("irmaaIndexing must be projected_indexed or frozen_2027"))
	}

	v.terminalTaxRates = RetirementStrategyTerminalRates{
		PretaxRateBps:      retirementStrategyDefaultPretaxTerminalBps,
		TaxableGainRateBps: retirementStrategyDefaultTaxableTerminalBps,
	}
	if req.TerminalTaxRates != nil {
		if req.TerminalTaxRates.PretaxRateBps < 0 || req.TerminalTaxRates.PretaxRateBps > retirementStrategyMaxPretaxTermBps {
			return v, nil, nil, contractjson.At("terminalTaxRates", contractjson.At("pretaxRateBps", fmt.Errorf("pretaxRateBps must be in [0, %d]", retirementStrategyMaxPretaxTermBps)))
		}
		if req.TerminalTaxRates.TaxableGainRateBps < 0 || req.TerminalTaxRates.TaxableGainRateBps > retirementStrategyMaxTaxableTermBps {
			return v, nil, nil, contractjson.At("terminalTaxRates", contractjson.At("taxableGainRateBps", fmt.Errorf("taxableGainRateBps must be in [0, %d]", retirementStrategyMaxTaxableTermBps)))
		}
		v.terminalTaxRates = *req.TerminalTaxRates
	}

	v.priorMagi = make(map[int]int64, len(req.PriorMAGI))
	for i, pm := range req.PriorMAGI {
		if pm.IncomeYear < retirementStrategyMinBirthYear || pm.IncomeYear > retirementStrategyMaxYear {
			return v, nil, nil, contractjson.At("priorMagi", contractjson.At(strconv.Itoa(i), contractjson.At("incomeYear", fmt.Errorf("incomeYear must be in [%d, %d]", retirementStrategyMinBirthYear, retirementStrategyMaxYear))))
		}
		if pm.MAGI.Cents() < 0 {
			return v, nil, nil, contractjson.At("priorMagi", contractjson.At(strconv.Itoa(i), contractjson.At("magi", errors.New("magi must be nonnegative"))))
		}
		if _, dup := v.priorMagi[pm.IncomeYear]; dup {
			return v, nil, nil, contractjson.At("priorMagi", contractjson.At(strconv.Itoa(i), contractjson.At("incomeYear", fmt.Errorf("duplicate priorMagi incomeYear %d", pm.IncomeYear))))
		}
		v.priorMagi[pm.IncomeYear] = pm.MAGI.Cents()
	}

	if len(req.RequiredTaxTreatments) > 0 {
		seenTreatment := make(map[string]bool, len(req.RequiredTaxTreatments))
		for i, tok := range req.RequiredTaxTreatments {
			msg, ok := retirementStrategyExclusionMessages[tok]
			if !ok {
				return v, nil, nil, contractjson.At("requiredTaxTreatments", contractjson.At(strconv.Itoa(i), fmt.Errorf("unknown required tax treatment %q", tok)))
			}
			if seenTreatment[tok] {
				return v, nil, nil, contractjson.At("requiredTaxTreatments", contractjson.At(strconv.Itoa(i), fmt.Errorf("duplicate required tax treatment %q", tok)))
			}
			seenTreatment[tok] = true
			unsupported = append(unsupported, RetirementStrategyIssue{
				Code:    tok,
				Pointer: fmt.Sprintf("/requiredTaxTreatments/%d", i),
				Message: msg,
			})
		}
	}

	// Validate household.
	hh := req.Household
	filingSupported := false
	switch hh.FilingStatus {
	case "single", "married_joint":
		v.filingStatus = hh.FilingStatus
		filingSupported = true
	case "married_separate", "head_of_household", "qualifying_surviving_spouse":
		v.filingStatus = hh.FilingStatus
		unsupported = append(unsupported, RetirementStrategyIssue{
			Code:    "unsupported_filing_status",
			Pointer: filingStatusPointer,
			Message: fmt.Sprintf("Filing status %q is not supported; compare-retirement-strategy currently supports single and married_joint only.", hh.FilingStatus),
		})
	default:
		return v, nil, nil, contractjson.At("household", contractjson.At("filingStatus", fmt.Errorf("invalid filingStatus %q", hh.FilingStatus)))
	}

	if len(hh.TaxpayerBirthDates) == 0 {
		return v, nil, nil, contractjson.At("household", contractjson.At("taxpayerBirthDates", errors.New("taxpayerBirthDates is required")))
	}
	if filingSupported {
		expected := 1
		if hh.FilingStatus == "married_joint" {
			expected = 2
		}
		if len(hh.TaxpayerBirthDates) != expected {
			return v, nil, nil, contractjson.At("household", contractjson.At("taxpayerBirthDates", fmt.Errorf("expected %d taxpayerBirthDates for %s", expected, hh.FilingStatus)))
		}
	}
	v.taxpayerBirthDates = make([]string, len(hh.TaxpayerBirthDates))
	for i, bd := range hh.TaxpayerBirthDates {
		t, ok := parseStrictRetirementDate(bd)
		if !ok || t.Year() < retirementStrategyMinBirthYear || t.Year() > firstYear {
			return v, nil, nil, contractjson.At("household", contractjson.At("taxpayerBirthDates", contractjson.At(strconv.Itoa(i), errors.New("expected Gregorian date YYYY-MM-DD on or before firstCalendarYear"))))
		}
		v.taxpayerBirthDates[i] = bd
	}

	if hh.BaseAnnualSpending.Cents() < 0 {
		return v, nil, nil, contractjson.At("household", contractjson.At("baseAnnualSpending", errors.New("baseAnnualSpending must be nonnegative")))
	}
	v.baseAnnualSpendingCents = hh.BaseAnnualSpending.Cents()

	if hh.OtherOrdinaryIncome != nil {
		if hh.OtherOrdinaryIncome.Cents() < 0 {
			return v, nil, nil, contractjson.At("household", contractjson.At("otherOrdinaryIncome", errors.New("otherOrdinaryIncome must be nonnegative")))
		}
		v.otherOrdinaryIncomeCents = hh.OtherOrdinaryIncome.Cents()
	}
	v.otherOrdinaryIncomeIndexed = hh.OtherOrdinaryIncomeIndexed

	if hh.TaxExemptInterest != nil {
		if hh.TaxExemptInterest.Cents() < 0 {
			return v, nil, nil, contractjson.At("household", contractjson.At("taxExemptInterest", errors.New("taxExemptInterest must be nonnegative")))
		}
		v.taxExemptInterestCents = hh.TaxExemptInterest.Cents()
	}

	if hh.Cash != nil {
		if hh.Cash.Cents() < 0 {
			return v, nil, nil, contractjson.At("household", contractjson.At("cash", errors.New("cash must be nonnegative")))
		}
		v.cashCents = hh.Cash.Cents()
	}
	if err := validateReturnBps(hh.CashReturnBps); err != nil {
		return v, nil, nil, contractjson.At("household", contractjson.At("cashReturnBps", err))
	}
	v.cashReturnBps = hh.CashReturnBps

	if hh.Taxable != nil {
		if hh.Taxable.Cents() < 0 {
			return v, nil, nil, contractjson.At("household", contractjson.At("taxable", errors.New("taxable must be nonnegative")))
		}
		v.taxableCents = hh.Taxable.Cents()
	}
	if err := validateReturnBps(hh.TaxableReturnBps); err != nil {
		return v, nil, nil, contractjson.At("household", contractjson.At("taxableReturnBps", err))
	}
	v.taxableReturnBps = hh.TaxableReturnBps

	effectiveBasis := hh.TaxableBasis
	basisErr := func(err error) error {
		return contractjson.At("household", contractjson.At("taxableBasis", err))
	}
	if req.TaxableBasis != nil {
		effectiveBasis = req.TaxableBasis
		basisErr = func(err error) error {
			return contractjson.At("taxableBasis", err)
		}
	}
	if v.taxableCents > 0 {
		if effectiveBasis == nil {
			return v, nil, nil, basisErr(errors.New("taxableBasis is required when taxable balance is positive"))
		}
		if effectiveBasis.Cents() < 0 {
			return v, nil, nil, basisErr(errors.New("taxableBasis must be nonnegative"))
		}
		if effectiveBasis.Cents() > v.taxableCents {
			return v, nil, nil, basisErr(errors.New("taxableBasis cannot exceed taxable balance"))
		}
		v.taxableBasisCents = effectiveBasis.Cents()
	} else if effectiveBasis != nil {
		if effectiveBasis.Cents() < 0 {
			return v, nil, nil, basisErr(errors.New("taxableBasis must be nonnegative"))
		}
		if effectiveBasis.Cents() > 0 {
			return v, nil, nil, basisErr(errors.New("taxableBasis cannot exceed taxable balance"))
		}
	}

	if hh.Roth != nil {
		if hh.Roth.Cents() < 0 {
			return v, nil, nil, contractjson.At("household", contractjson.At("roth", errors.New("roth must be nonnegative")))
		}
		v.rothCents = hh.Roth.Cents()
	}
	if err := validateReturnBps(hh.RothReturnBps); err != nil {
		return v, nil, nil, contractjson.At("household", contractjson.At("rothReturnBps", err))
	}
	v.rothReturnBps = hh.RothReturnBps

	if len(hh.PretaxAccounts) > retirementStrategyMaxPretaxAccounts {
		return v, nil, nil, contractjson.At("household", contractjson.At("pretaxAccounts", fmt.Errorf("pretaxAccounts allows at most %d accounts", retirementStrategyMaxPretaxAccounts)))
	}
	seenPretax := make(map[string]bool, len(hh.PretaxAccounts))
	v.pretaxAccounts = make([]validatedPretaxAccount, len(hh.PretaxAccounts))
	for i, acc := range hh.PretaxAccounts {
		id := strings.TrimSpace(acc.ID)
		if id == "" {
			return v, nil, nil, contractjson.At("household", contractjson.At("pretaxAccounts", contractjson.At(strconv.Itoa(i), contractjson.At("id", errors.New("id must be nonblank")))))
		}
		if seenPretax[id] {
			return v, nil, nil, contractjson.At("household", contractjson.At("pretaxAccounts", contractjson.At(strconv.Itoa(i), contractjson.At("id", fmt.Errorf("duplicate pretax account id %q", id)))))
		}
		seenPretax[id] = true
		if acc.BirthYear < retirementStrategyMinBirthYear || acc.BirthYear > firstYear {
			return v, nil, nil, contractjson.At("household", contractjson.At("pretaxAccounts", contractjson.At(strconv.Itoa(i), contractjson.At("birthYear", fmt.Errorf("birthYear must be in [%d, %d]", retirementStrategyMinBirthYear, firstYear)))))
		}
		if lastYear-acc.BirthYear > retirementStrategyMaxIRSRowAge {
			return v, nil, nil, contractjson.At("household", contractjson.At("pretaxAccounts", contractjson.At(strconv.Itoa(i), contractjson.At("birthYear", fmt.Errorf("owner attained age exceeds IRS lifetime table maximum (%d)", retirementStrategyMaxIRSRowAge)))))
		}
		if acc.PriorDecemberBalance.Cents() < 0 {
			return v, nil, nil, contractjson.At("household", contractjson.At("pretaxAccounts", contractjson.At(strconv.Itoa(i), contractjson.At("priorDecemberBalance", errors.New("priorDecemberBalance must be nonnegative")))))
		}
		if err := validateReturnBps(acc.AnnualReturnBps); err != nil {
			return v, nil, nil, contractjson.At("household", contractjson.At("pretaxAccounts", contractjson.At(strconv.Itoa(i), contractjson.At("annualReturnBps", err))))
		}
		var spouseBirth *int
		if acc.SoleSpouseBirthYear != nil {
			sy := *acc.SoleSpouseBirthYear
			if sy < retirementStrategyMinBirthYear || sy > lastYear {
				return v, nil, nil, contractjson.At("household", contractjson.At("pretaxAccounts", contractjson.At(strconv.Itoa(i), contractjson.At("soleSpouseBirthYear", fmt.Errorf("soleSpouseBirthYear must be in [%d, %d]", retirementStrategyMinBirthYear, lastYear)))))
			}
			rmdStartAge := retirement.RMDStartAge(float64(acc.BirthYear))
			for y := firstYear; y <= lastYear; y++ {
				if y-acc.BirthYear >= rmdStartAge {
					sAge := y - sy
					if sAge < 0 || sAge > retirementStrategyMaxIRSRowAge {
						return v, nil, nil, contractjson.At("household", contractjson.At("pretaxAccounts", contractjson.At(strconv.Itoa(i), contractjson.At("soleSpouseBirthYear", errors.New("sole spouse attained age is outside IRS Table II bounds [0, 120]")))))
					}
				}
			}
			cp := sy
			spouseBirth = &cp
		}
		v.pretaxAccounts[i] = validatedPretaxAccount{
			id:                  id,
			birthYear:           acc.BirthYear,
			openingBalanceCents: acc.PriorDecemberBalance.Cents(),
			annualReturnBps:     acc.AnnualReturnBps,
			soleSpouseBirthYear: spouseBirth,
		}
	}

	seenSS := make(map[string]validatedSocialSecurity, len(hh.SocialSecurity))
	v.socialSecurity = make([]validatedSocialSecurity, len(hh.SocialSecurity))
	for i, ss := range hh.SocialSecurity {
		ssErr := func(field string, err error) error {
			e := err
			if field != "" {
				e = contractjson.At(field, e)
			}
			return contractjson.At("household", contractjson.At("socialSecurity", contractjson.At(strconv.Itoa(i), e)))
		}
		id := strings.TrimSpace(ss.ID)
		if id == "" {
			return v, nil, nil, ssErr("id", errors.New("id must be nonblank"))
		}
		if _, dup := seenSS[id]; dup {
			return v, nil, nil, ssErr("id", fmt.Errorf("duplicate socialSecurity id %q", id))
		}
		colaBps := v.inflationBps
		if ss.COLABps != nil {
			if *ss.COLABps < 0 || *ss.COLABps > retirementStrategyMaxInflationBps {
				return v, nil, nil, ssErr("colaBps", fmt.Errorf("colaBps must be in [0, %d]", retirementStrategyMaxInflationBps))
			}
			colaBps = *ss.COLABps
		}
		hasDirect := ss.AnnualBenefit != nil || ss.StartYear != nil || ss.StartMonth != nil
		hasPIA := ss.BirthDate != "" || ss.MonthlyPIA != nil || ss.ClaimAgeMonths != nil
		if hasDirect && hasPIA {
			return v, nil, nil, ssErr("", errors.New("supply either direct annualBenefit/startYear or PIA birthDate/monthlyPia/claimAgeMonths, not both"))
		}
		if !hasDirect && !hasPIA {
			return v, nil, nil, ssErr("", errors.New("supply either direct annualBenefit/startYear or PIA birthDate/monthlyPia/claimAgeMonths"))
		}
		var item validatedSocialSecurity
		if hasDirect {
			if ss.AnnualBenefit == nil {
				return v, nil, nil, ssErr("annualBenefit", errors.New("annualBenefit is required for direct Social Security entry"))
			}
			if ss.AnnualBenefit.Cents() < 0 {
				return v, nil, nil, ssErr("annualBenefit", errors.New("annualBenefit must be nonnegative"))
			}
			if ss.StartYear == nil {
				return v, nil, nil, ssErr("startYear", errors.New("startYear is required for direct Social Security entry"))
			}
			if *ss.StartYear < retirementStrategyMinBirthYear || *ss.StartYear > retirementStrategyMaxYear {
				return v, nil, nil, ssErr("startYear", fmt.Errorf("startYear must be in [%d, %d]", retirementStrategyMinBirthYear, retirementStrategyMaxYear))
			}
			startMonth := 1
			if ss.StartMonth != nil {
				if *ss.StartMonth < 1 || *ss.StartMonth > 12 {
					return v, nil, nil, ssErr("startMonth", errors.New("startMonth must be in [1, 12]"))
				}
				startMonth = *ss.StartMonth
			}
			item = validatedSocialSecurity{
				id:            id,
				isPIA:         false,
				annualBenefit: ss.AnnualBenefit.Cents(),
				startYear:     *ss.StartYear,
				startMonth:    startMonth,
				colaBps:       colaBps,
			}
		} else {
			birth, ok := parseStrictRetirementDate(ss.BirthDate)
			if !ok || birth.Year() < retirementStrategyMinBirthYear || birth.Year() > firstYear {
				return v, nil, nil, ssErr("birthDate", errors.New("expected Gregorian date YYYY-MM-DD on or before firstCalendarYear"))
			}
			if ss.MonthlyPIA == nil || ss.MonthlyPIA.Cents() < 0 || ss.MonthlyPIA.Cents()%10 != 0 {
				return v, nil, nil, ssErr("monthlyPia", errors.New("supply a nonnegative monthly statement PIA in whole dimes"))
			}
			if ss.ClaimAgeMonths == nil || *ss.ClaimAgeMonths < retirementStrategyMinClaimAgeMonths || *ss.ClaimAgeMonths > retirementStrategyMaxClaimAgeMonths {
				return v, nil, nil, ssErr("claimAgeMonths", fmt.Errorf("claimAgeMonths must be in [%d, %d]", retirementStrategyMinClaimAgeMonths, retirementStrategyMaxClaimAgeMonths))
			}
			worker := buildRetirementClaimWorker(birth, ss.MonthlyPIA.Cents())
			item = validatedSocialSecurity{
				id:             id,
				isPIA:          true,
				worker:         worker,
				claimAgeMonths: *ss.ClaimAgeMonths,
				colaBps:        colaBps,
			}
		}
		seenSS[id] = item
		v.socialSecurity[i] = item
	}

	// Effective Medicare config (top-level overrides household).
	effMedicare := hh.Medicare
	medFromRoot := false
	if req.Medicare != nil {
		effMedicare = req.Medicare
		medFromRoot = true
	}
	if effMedicare != nil {
		medErr := func(idx int, field string, err error) error {
			e := contractjson.At("enrollees", contractjson.At(strconv.Itoa(idx), contractjson.At(field, err)))
			if medFromRoot {
				return contractjson.At("medicare", e)
			}
			return contractjson.At("household", contractjson.At("medicare", e))
		}
		seenEnrollee := make(map[string]bool, len(effMedicare.Enrollees))
		enrollees := make([]RetirementStrategyMedicareEnrollee, len(effMedicare.Enrollees))
		for i, en := range effMedicare.Enrollees {
			pid := strings.TrimSpace(en.PersonID)
			if pid == "" {
				return v, nil, nil, medErr(i, "personId", errors.New("personId must be nonblank"))
			}
			if seenEnrollee[pid] {
				return v, nil, nil, medErr(i, "personId", fmt.Errorf("duplicate Medicare enrollee personId %q", pid))
			}
			seenEnrollee[pid] = true
			if en.StartYear < retirementStrategyMinBirthYear || en.StartYear > retirementStrategyMaxYear {
				return v, nil, nil, medErr(i, "startYear", fmt.Errorf("startYear must be in [%d, %d]", retirementStrategyMinBirthYear, retirementStrategyMaxYear))
			}
			enrollees[i] = RetirementStrategyMedicareEnrollee{PersonID: pid, StartYear: en.StartYear}
		}
		v.medicare = &validatedMedicareConfig{enrollees: enrollees}
	}

	// Effective ACA config (top-level overrides household).
	effACA := hh.ACA
	acaFromRoot := false
	if req.ACA != nil {
		effACA = req.ACA
		acaFromRoot = true
	}
	if effACA != nil {
		acaErr := func(field string, err error) error {
			e := contractjson.At(field, err)
			if acaFromRoot {
				return contractjson.At("aca", e)
			}
			return contractjson.At("household", contractjson.At("aca", e))
		}
		if effACA.StartYear < retirementStrategyMinYear || effACA.StartYear > retirementStrategyMaxYear {
			return v, nil, nil, acaErr("startYear", fmt.Errorf("startYear must be in [%d, %d]", retirementStrategyMinYear, retirementStrategyMaxYear))
		}
		if effACA.EndYear < effACA.StartYear || effACA.EndYear > retirementStrategyMaxYear {
			return v, nil, nil, acaErr("endYear", errors.New("endYear must be >= startYear"))
		}
		st := strings.TrimSpace(effACA.State)
		if !retirementStrategyValidStates[st] {
			return v, nil, nil, acaErr("state", fmt.Errorf("state %q must be a two-letter U.S. state or DC code", effACA.State))
		}
		if effACA.HouseholdSize < 1 || effACA.HouseholdSize > retirementStrategyMaxHouseholdSize {
			return v, nil, nil, acaErr("householdSize", fmt.Errorf("householdSize must be in [1, %d]", retirementStrategyMaxHouseholdSize))
		}
		if effACA.AnnualBenchmarkPremium.Cents() < 0 {
			return v, nil, nil, acaErr("annualBenchmarkPremium", errors.New("annualBenchmarkPremium must be nonnegative"))
		}
		if effACA.AnnualEnrollmentPremium.Cents() < 0 {
			return v, nil, nil, acaErr("annualEnrollmentPremium", errors.New("annualEnrollmentPremium must be nonnegative"))
		}
		v.aca = &validatedACAConfig{
			startYear:             effACA.StartYear,
			endYear:               effACA.EndYear,
			state:                 st,
			householdSize:         effACA.HouseholdSize,
			annualBenchmarkCents:  effACA.AnnualBenchmarkPremium.Cents(),
			annualEnrollmentCents: effACA.AnnualEnrollmentPremium.Cents(),
		}
	}

	// Validate strategies.
	if len(req.Strategies) == 0 || len(req.Strategies) > retirementStrategyMaxStrategies {
		return v, nil, nil, contractjson.At("strategies", fmt.Errorf("supply 1 to %d strategies", retirementStrategyMaxStrategies))
	}
	seenStrat := make(map[string]bool, len(req.Strategies))
	v.strategies = make([]validatedStrategyConfig, len(req.Strategies))
	for i, s := range req.Strategies {
		stratErr := func(field string, err error) error {
			e := err
			if field != "" {
				e = contractjson.At(field, e)
			}
			return contractjson.At("strategies", contractjson.At(strconv.Itoa(i), e))
		}
		id := strings.TrimSpace(s.ID)
		if id == "" {
			return v, nil, nil, stratErr("id", errors.New("strategy id must be nonblank"))
		}
		if seenStrat[id] {
			return v, nil, nil, stratErr("id", fmt.Errorf("duplicate strategy id %q", id))
		}
		seenStrat[id] = true

		switch s.WithdrawalOrder {
		case RetirementWithdrawalTaxableFirst, RetirementWithdrawalPretaxFirst, RetirementWithdrawalProRata:
		default:
			return v, nil, nil, stratErr("withdrawalOrder", errors.New("withdrawalOrder must be taxable_first, pretax_first, or pro_rata"))
		}

		var rothCfg *validatedRothConfig
		if s.RothConversion != nil {
			rc := s.RothConversion
			rcErr := func(field string, err error) error {
				return stratErr("rothConversion", contractjson.At(field, err))
			}
			convStart := firstYear
			convEnd := lastYear
			if rc.StartYear != nil {
				if *rc.StartYear < firstYear || *rc.StartYear > lastYear {
					return v, nil, nil, rcErr("startYear", fmt.Errorf("startYear must fall within [%d, %d]", firstYear, lastYear))
				}
				convStart = *rc.StartYear
			}
			if rc.EndYear != nil {
				if *rc.EndYear < firstYear || *rc.EndYear > lastYear {
					return v, nil, nil, rcErr("endYear", fmt.Errorf("endYear must fall within [%d, %d]", firstYear, lastYear))
				}
				convEnd = *rc.EndYear
			}
			if convStart > convEnd {
				return v, nil, nil, rcErr("endYear", errors.New("endYear must be >= startYear"))
			}
			var targetRate *int
			if rc.TargetBracketRateBps != nil {
				if !retirementStrategyValidBracketRateBps[*rc.TargetBracketRateBps] {
					return v, nil, nil, rcErr("targetBracketRateBps", errors.New("targetBracketRateBps must be one of 1000, 1200, 2200, 2400, 3200, 3500"))
				}
				cp := *rc.TargetBracketRateBps
				targetRate = &cp
			}
			var maxAnnual *int64
			if rc.MaxAnnualConversion != nil {
				if rc.MaxAnnualConversion.Cents() < 0 {
					return v, nil, nil, rcErr("maxAnnualConversion", errors.New("maxAnnualConversion must be nonnegative"))
				}
				cp := rc.MaxAnnualConversion.Cents()
				maxAnnual = &cp
			}
			if rc.AvoidIRMAATier < 0 || rc.AvoidIRMAATier > retirementStrategyMaxIRMAATier {
				return v, nil, nil, rcErr("avoidIrmaaTier", fmt.Errorf("avoidIrmaaTier must be in [0, %d]", retirementStrategyMaxIRMAATier))
			}
			taxSource := RetirementConversionTaxOutside
			switch rc.ConversionTaxSource {
			case "", RetirementConversionTaxOutside:
				taxSource = RetirementConversionTaxOutside
			case RetirementConversionTaxWithhold:
				taxSource = RetirementConversionTaxWithhold
			default:
				return v, nil, nil, rcErr("conversionTaxSource", errors.New("conversionTaxSource must be outside or withhold"))
			}
			if taxSource == RetirementConversionTaxWithhold {
				for _, acc := range v.pretaxAccounts {
					if acc.openingBalanceCents > 0 && convStart-acc.birthYear < retirementStrategyWithholdPenaltyAge {
						unsupported = append(unsupported, RetirementStrategyIssue{
							Code:    "early_withdrawal_penalty",
							Pointer: fmt.Sprintf("/strategies/%d/rothConversion/conversionTaxSource", i),
							Message: fmt.Sprintf("Withholding tax from a Roth conversion in %d when pretax owner %q is age %d (< 60) requires early withdrawal penalty modeling, which is excluded.", convStart, acc.id, convStart-acc.birthYear),
						})
						break
					}
				}
			}
			rothCfg = &validatedRothConfig{
				startYear:            convStart,
				endYear:              convEnd,
				targetBracketRateBps: targetRate,
				maxAnnualCents:       maxAnnual,
				avoidIrmaaTier:       rc.AvoidIRMAATier,
				avoidAcaCliff:        rc.AvoidACACliff,
				conversionTaxSource:  taxSource,
			}
		}

		overrides := make(map[string]int, len(s.SocialSecurityOverrides))
		for j, ov := range s.SocialSecurityOverrides {
			ovErr := func(field string, err error) error {
				return stratErr("socialSecurityOverrides", contractjson.At(strconv.Itoa(j), contractjson.At(field, err)))
			}
			bid := strings.TrimSpace(ov.BeneficiaryID)
			if bid == "" {
				return v, nil, nil, ovErr("beneficiaryId", errors.New("beneficiaryId must be nonblank"))
			}
			if _, dup := overrides[bid]; dup {
				return v, nil, nil, ovErr("beneficiaryId", fmt.Errorf("duplicate socialSecurityOverrides beneficiaryId %q", bid))
			}
			ssEntry, exists := seenSS[bid]
			if !exists {
				return v, nil, nil, ovErr("beneficiaryId", fmt.Errorf("unknown socialSecurity beneficiaryId %q", bid))
			}
			if !ssEntry.isPIA {
				return v, nil, nil, ovErr("beneficiaryId", fmt.Errorf("socialSecurityOverrides only applies to PIA-configured beneficiary %q", bid))
			}
			if ov.ClaimAgeMonths < retirementStrategyMinClaimAgeMonths || ov.ClaimAgeMonths > retirementStrategyMaxClaimAgeMonths {
				return v, nil, nil, ovErr("claimAgeMonths", fmt.Errorf("claimAgeMonths must be in [%d, %d]", retirementStrategyMinClaimAgeMonths, retirementStrategyMaxClaimAgeMonths))
			}
			overrides[bid] = ov.ClaimAgeMonths
		}

		v.strategies[i] = validatedStrategyConfig{
			id:              id,
			name:            s.Name,
			withdrawalOrder: s.WithdrawalOrder,
			rothConversion:  rothCfg,
			ssOverrides:     overrides,
		}
	}

	// Enforce priorMagi completeness for Medicare IRMAA 2-year lookback in years 0 and 1.
	if v.medicare != nil {
		checkEnd := min(firstYear+1, lastYear)
		for y := firstYear; y <= checkEnd; y++ {
			if activeMedicareEnrolleeCount(v.medicare, y) == 0 {
				continue
			}
			lookbackYear := y - 2
			if _, ok := v.priorMagi[lookbackYear]; !ok {
				insufficient = append(insufficient, RetirementStrategyIssue{
					Code:    "missing_prior_magi",
					Pointer: "/priorMagi",
					Message: fmt.Sprintf("Supply priorMagi for income year %d to price %d Medicare IRMAA lookback.", lookbackYear, y),
				})
			}
		}
	}

	return v, unsupported, insufficient, nil
}

func validateReturnBps(bps int) error {
	if bps < retirementStrategyMinReturnBps || bps > retirementStrategyMaxReturnBps {
		return fmt.Errorf("annual return basis points must be in [%d, %d]", retirementStrategyMinReturnBps, retirementStrategyMaxReturnBps)
	}
	return nil
}

func parseStrictRetirementDate(s string) (time.Time, bool) {
	if len(s) != 10 {
		return time.Time{}, false
	}
	t, err := time.Parse("2006-01-02", s)
	if err != nil {
		return time.Time{}, false
	}
	return t, t.Format("2006-01-02") == s
}

func buildRetirementClaimWorker(birth time.Time, monthlyPIACents int64) claimWorker {
	attained := birth.AddDate(0, 0, -1)
	birthMonth := claimMonthIndex(birth)
	firstLegal := birthMonth + 62*12
	if birth.Day() > 2 {
		firstLegal++
	}
	return claimWorker{
		ageOrigin:     claimMonthIndex(attained),
		firstLegal:    firstLegal,
		retirementFRA: claimMonthIndex(retirement.FullRetirementMonth(birth)),
		pia:           monthlyPIACents / 10,
	}
}

func activeMedicareEnrolleeCount(mc *validatedMedicareConfig, calendarYear int) int {
	if mc == nil {
		return 0
	}
	count := 0
	for _, en := range mc.enrollees {
		if calendarYear >= en.StartYear {
			count++
		}
	}
	return count
}

type pretaxAccountState struct {
	id                  string
	birthYear           int
	balance             int64
	annualReturnBps     int
	soleSpouseBirthYear *int
}

type yearIRMAALookup struct {
	lookbackYear int
	lookbackMAGI *USD
	tier         int
	surcharge    int64
	ruleBasis    string
}

type withdrawalSplit struct {
	cashDraw     int64
	taxableDraw  int64
	basisPortion int64
	realizedLTCG int64
	pretaxDraw   int64
	rothDraw     int64
}

type spendingEval struct {
	draw          withdrawalSplit
	ssTaxable     int64
	ordGross      int64
	magi          int64
	tax           specialist.FederalTaxBreakdownCents
	acaGross      int64
	acaCredit     int64
	acaNet        int64
	acaCliffCross bool
	acaRuleBasis  string
	netProceeds   int64
}

func runRetirementStrategy(ctx context.Context, v validatedRetirementStrategy, strat validatedStrategyConfig) (RetirementStrategyOutcome, error) {
	cash := v.cashCents
	taxable := v.taxableCents
	taxableBasis := v.taxableBasisCents
	roth := v.rothCents
	pretax := make([]pretaxAccountState, len(v.pretaxAccounts))
	for i, acc := range v.pretaxAccounts {
		pretax[i] = pretaxAccountState{
			id:                  acc.id,
			birthYear:           acc.birthYear,
			balance:             acc.openingBalanceCents,
			annualReturnBps:     acc.annualReturnBps,
			soleSpouseBirthYear: acc.soleSpouseBirthYear,
		}
	}

	magiHistory := make(map[int]int64, len(v.priorMagi)+v.years)
	for y, m := range v.priorMagi {
		magiHistory[y] = m
	}

	rows := make([]RetirementStrategyYearRow, 0, v.years)
	var (
		totSpendingTarget int64
		totSpendingFunded int64
		totShortfall      int64
		firstShortfallYr  *int
		totFedTax         int64
		totIRMAA          int64
		totACANet         int64
		totRMD            int64
		totRothConv       int64
		totSSGross        int64
		totSSTaxable      int64
		irmaaCliffYears   int
		acaCliffYears     int
	)

	for yearIdx := 0; yearIdx < v.years; yearIdx++ {
		if err := ctx.Err(); err != nil {
			return RetirementStrategyOutcome{}, err
		}
		y := v.firstCalendarYear + yearIdx

		taxRules, err := specialist.ResolveFederalRetirementTaxRules(y, v.filingStatus, v.inflationBps)
		if err != nil {
			return RetirementStrategyOutcome{}, err
		}
		eligibleSeniors, err := specialist.EligibleSeniorCount(y, v.taxpayerBirthDates)
		if err != nil {
			return RetirementStrategyOutcome{}, err
		}

		// Step 1: Exogenous cash flows & targets.
		spendingTarget, err := specialist.ScaleCentsHalfUp(v.baseAnnualSpendingCents, v.inflationBps, yearIdx)
		if err != nil {
			return RetirementStrategyOutcome{}, err
		}
		otherOrd := v.otherOrdinaryIncomeCents
		if v.otherOrdinaryIncomeIndexed {
			otherOrd, err = specialist.ScaleCentsHalfUp(otherOrd, v.inflationBps, yearIdx)
			if err != nil {
				return RetirementStrategyOutcome{}, err
			}
		}
		taxExempt := v.taxExemptInterestCents
		ssGross, err := strategyYearSocialSecurityCents(v.socialSecurity, strat.ssOverrides, y, yearIdx)
		if err != nil {
			return RetirementStrategyOutcome{}, err
		}

		// Step 2: Lookback Medicare IRMAA (2-year MAGI lookback).
		irmaa, err := lookupYearIRMAA(v, y, magiHistory)
		if err != nil {
			return RetirementStrategyOutcome{}, err
		}

		// Step 3: Mandatory per-owner RMDs from opening balances.
		rmdTotal, err := distributeYearRMDs(pretax, y)
		if err != nil {
			return RetirementStrategyOutcome{}, err
		}

		// Step 4: Spending & coupled federal tax + ACA settlement via
		// discontinuity-safe two-interval binary search.
		acaCtx, err := resolveYearACAContext(v, y, yearIdx)
		if err != nil {
			return RetirementStrategyOutcome{}, err
		}
		inflows, err := rsAdd3(otherOrd, ssGross, rmdTotal)
		if err != nil {
			return RetirementStrategyOutcome{}, err
		}
		cashTarget, err := rsAdd(spendingTarget, irmaa.surcharge)
		if err != nil {
			return RetirementStrategyOutcome{}, err
		}
		availPretax, err := sumPretaxBalances(pretax)
		if err != nil {
			return RetirementStrategyOutcome{}, err
		}
		totalAvail, err := rsAdd4(cash, taxable, availPretax, roth)
		if err != nil {
			return RetirementStrategyOutcome{}, err
		}

		evalAt := func(w int64) (spendingEval, error) {
			return evaluateYearWithdrawal(
				w, strat.withdrawalOrder,
				cash, taxable, taxableBasis, availPretax, roth,
				inflows, otherOrd, rmdTotal, ssGross, taxExempt,
				v.filingStatus, eligibleSeniors, taxRules, acaCtx,
			)
		}

		chosenEval, err := solveYearSpendingTwoInterval(totalAvail, cashTarget, acaCtx, evalAt)
		if err != nil {
			return RetirementStrategyOutcome{}, err
		}

		// Commit Step 4 withdrawals.
		cash -= chosenEval.draw.cashDraw
		taxable -= chosenEval.draw.taxableDraw
		taxableBasis -= chosenEval.draw.basisPortion
		if taxable == 0 {
			taxableBasis = 0
		}
		deductPretaxSequential(pretax, chosenEval.draw.pretaxDraw)
		roth -= chosenEval.draw.rothDraw

		var spendingFunded, spendingShortfall, surplus int64
		if chosenEval.netProceeds >= cashTarget {
			spendingFunded = spendingTarget
			spendingShortfall = 0
			surplus = chosenEval.netProceeds - cashTarget
		} else {
			gap, err := rsSub(cashTarget, chosenEval.netProceeds)
			if err != nil {
				return RetirementStrategyOutcome{}, err
			}
			spendingShortfall = min(spendingTarget, gap)
			spendingFunded = spendingTarget - spendingShortfall
			surplus = 0
		}

		// Step 5: Multi-year Roth conversion ladder (outer integer-cent binary
		// search with bracket, IRMAA y+2 lookback, ACA 400% FPL, annual cap,
		// and outside/withhold affordability guardrails).
		remPretax, err := sumPretaxBalances(pretax)
		if err != nil {
			return RetirementStrategyOutcome{}, err
		}
		rothStep, err := solveYearRothConversion(
			v, strat.rothConversion, y, taxRules, eligibleSeniors, acaCtx,
			otherOrd, rmdTotal, ssGross, taxExempt,
			chosenEval, surplus, cash, taxable, taxableBasis, remPretax,
		)
		if err != nil {
			return RetirementStrategyOutcome{}, err
		}
		if rothStep.grossConversion > 0 {
			deductPretaxSequential(pretax, rothStep.grossConversion)
			roth, err = rsAdd(roth, rothStep.netToRoth)
			if err != nil {
				return RetirementStrategyOutcome{}, err
			}
			cash -= rothStep.extraCashDraw
			taxable -= rothStep.extraTaxableDraw
			taxableBasis -= rothStep.extraTaxableBasis
			if taxable == 0 {
				taxableBasis = 0
			}
			surplus = rothStep.newSurplus
			chosenEval = rothStep.finalEval
		}

		// Step 6: Record MAGI, reinvest surplus, and apply year-end returns.
		magiHistory[y] = chosenEval.magi
		if surplus > 0 {
			taxable, err = rsAdd(taxable, surplus)
			if err != nil {
				return RetirementStrategyOutcome{}, err
			}
			taxableBasis, err = rsAdd(taxableBasis, surplus)
			if err != nil {
				return RetirementStrategyOutcome{}, err
			}
		}

		cash, err = rsApplyReturn(cash, v.cashReturnBps)
		if err != nil {
			return RetirementStrategyOutcome{}, err
		}
		taxable, err = rsApplyReturn(taxable, v.taxableReturnBps)
		if err != nil {
			return RetirementStrategyOutcome{}, err
		}
		for i := range pretax {
			pretax[i].balance, err = rsApplyReturn(pretax[i].balance, pretax[i].annualReturnBps)
			if err != nil {
				return RetirementStrategyOutcome{}, err
			}
		}
		roth, err = rsApplyReturn(roth, v.rothReturnBps)
		if err != nil {
			return RetirementStrategyOutcome{}, err
		}

		endingPretax, err := sumPretaxBalances(pretax)
		if err != nil {
			return RetirementStrategyOutcome{}, err
		}

		row := RetirementStrategyYearRow{
			CalendarYear: y,
			TaxRuleBasis: RetirementStrategyTaxRuleBasis{
				FederalBrackets: taxRules.BracketsBasis,
				SeniorDeduction: taxRules.SeniorDeductionBasis,
				SocialSecurity:  specialist.TaxRuleBasisStatutoryUnindexed,
				IRMAA:           irmaa.ruleBasis,
				ACA:             chosenEval.acaRuleBasis,
			},
			SpendingTarget:             USDFromCents(spendingTarget),
			SpendingFunded:             USDFromCents(spendingFunded),
			SpendingShortfall:          USDFromCents(spendingShortfall),
			OtherOrdinaryIncome:        USDFromCents(otherOrd),
			SocialSecurityGross:        USDFromCents(ssGross),
			SocialSecurityTaxable:      USDFromCents(chosenEval.ssTaxable),
			RMDTotal:                   USDFromCents(rmdTotal),
			CashWithdrawal:             USDFromCents(chosenEval.draw.cashDraw),
			TaxableWithdrawal:          USDFromCents(chosenEval.draw.taxableDraw),
			RealizedLTCG:               USDFromCents(chosenEval.draw.realizedLTCG),
			PretaxVoluntaryWithdrawal:  USDFromCents(chosenEval.draw.pretaxDraw),
			RothWithdrawal:             USDFromCents(chosenEval.draw.rothDraw),
			RothConversion:             USDFromCents(rothStep.grossConversion),
			RothConversionCapReason:    rothStep.capReason,
			MAGI:                       USDFromCents(chosenEval.magi),
			StandardAndSeniorDeduction: USDFromCents(chosenEval.tax.DeductionCents),
			OrdinaryTaxableIncome:      USDFromCents(chosenEval.tax.OrdinaryTaxableCents),
			LTCGTaxableIncome:          USDFromCents(chosenEval.tax.LTCGTaxableCents),
			FederalOrdinaryTax:         USDFromCents(chosenEval.tax.OrdinaryTaxCents),
			FederalLTCGTax:             USDFromCents(chosenEval.tax.LTCGTaxCents),
			FederalTotalTax:            USDFromCents(chosenEval.tax.TotalTaxCents),
			IRMAALookbackYear:          irmaa.lookbackYear,
			IRMAALookbackMAGI:          irmaa.lookbackMAGI,
			IRMAATier:                  irmaa.tier,
			IRMAASurcharge:             USDFromCents(irmaa.surcharge),
			ACAGrossPremium:            USDFromCents(chosenEval.acaGross),
			ACACredit:                  USDFromCents(chosenEval.acaCredit),
			ACANetPremium:              USDFromCents(chosenEval.acaNet),
			ACACliffCrossed:            chosenEval.acaCliffCross,
			SurplusReinvested:          USDFromCents(surplus),
			EndingCash:                 USDFromCents(cash),
			EndingTaxable:              USDFromCents(taxable),
			EndingTaxableBasis:         USDFromCents(taxableBasis),
			EndingPretax:               USDFromCents(endingPretax),
			EndingRoth:                 USDFromCents(roth),
		}
		rows = append(rows, row)

		if totSpendingTarget, err = rsAdd(totSpendingTarget, spendingTarget); err != nil {
			return RetirementStrategyOutcome{}, err
		}
		if totSpendingFunded, err = rsAdd(totSpendingFunded, spendingFunded); err != nil {
			return RetirementStrategyOutcome{}, err
		}
		if totShortfall, err = rsAdd(totShortfall, spendingShortfall); err != nil {
			return RetirementStrategyOutcome{}, err
		}
		if spendingShortfall > 0 && firstShortfallYr == nil {
			yr := y
			firstShortfallYr = &yr
		}
		if totFedTax, err = rsAdd(totFedTax, chosenEval.tax.TotalTaxCents); err != nil {
			return RetirementStrategyOutcome{}, err
		}
		if totIRMAA, err = rsAdd(totIRMAA, irmaa.surcharge); err != nil {
			return RetirementStrategyOutcome{}, err
		}
		if totACANet, err = rsAdd(totACANet, chosenEval.acaNet); err != nil {
			return RetirementStrategyOutcome{}, err
		}
		if totRMD, err = rsAdd(totRMD, rmdTotal); err != nil {
			return RetirementStrategyOutcome{}, err
		}
		if totRothConv, err = rsAdd(totRothConv, rothStep.grossConversion); err != nil {
			return RetirementStrategyOutcome{}, err
		}
		if totSSGross, err = rsAdd(totSSGross, ssGross); err != nil {
			return RetirementStrategyOutcome{}, err
		}
		if totSSTaxable, err = rsAdd(totSSTaxable, chosenEval.ssTaxable); err != nil {
			return RetirementStrategyOutcome{}, err
		}
		if irmaa.tier > 0 {
			irmaaCliffYears++
		}
		if chosenEval.acaCliffCross {
			acaCliffYears++
		}
	}

	// Step 7: Terminal after-tax wealth (nominal & real).
	endingPretax, err := sumPretaxBalances(pretax)
	if err != nil {
		return RetirementStrategyOutcome{}, err
	}
	endingGross, err := rsAdd4(cash, taxable, endingPretax, roth)
	if err != nil {
		return RetirementStrategyOutcome{}, err
	}
	unrealizedGain := max(int64(0), taxable-taxableBasis)
	taxableTermTax, err := specialist.MulBpsHalfUp(unrealizedGain, v.terminalTaxRates.TaxableGainRateBps)
	if err != nil {
		return RetirementStrategyOutcome{}, err
	}
	pretaxTermTax, err := specialist.MulBpsHalfUp(endingPretax, v.terminalTaxRates.PretaxRateBps)
	if err != nil {
		return RetirementStrategyOutcome{}, err
	}
	endingAfterTax, err := rsAdd4(cash, roth, taxable-taxableTermTax, endingPretax-pretaxTermTax)
	if err != nil {
		return RetirementStrategyOutcome{}, err
	}
	endingAfterTaxReal, err := rsDeflateReal(endingAfterTax, v.inflationBps, v.years)
	if err != nil {
		return RetirementStrategyOutcome{}, err
	}

	summary := RetirementStrategySummary{
		TotalSpendingTarget:        USDFromCents(totSpendingTarget),
		TotalSpendingFunded:        USDFromCents(totSpendingFunded),
		TotalSpendingShortfall:     USDFromCents(totShortfall),
		FirstShortfallYear:         firstShortfallYr,
		TotalFederalIncomeTax:      USDFromCents(totFedTax),
		TotalIRMAASurcharge:        USDFromCents(totIRMAA),
		TotalACANetPremium:         USDFromCents(totACANet),
		TotalRMD:                   USDFromCents(totRMD),
		TotalRothConversions:       USDFromCents(totRothConv),
		TotalSocialSecurityGross:   USDFromCents(totSSGross),
		TotalSocialSecurityTaxable: USDFromCents(totSSTaxable),
		IRMAACliffYears:            irmaaCliffYears,
		ACACliffYears:              acaCliffYears,
		EndingCash:                 USDFromCents(cash),
		EndingTaxable:              USDFromCents(taxable),
		EndingTaxableBasis:         USDFromCents(taxableBasis),
		EndingPretax:               USDFromCents(endingPretax),
		EndingRoth:                 USDFromCents(roth),
		EndingGrossWealth:          USDFromCents(endingGross),
		EndingAfterTaxWealth:       USDFromCents(endingAfterTax),
		EndingAfterTaxWealthReal:   USDFromCents(endingAfterTaxReal),
	}

	return RetirementStrategyOutcome{
		ID:              strat.id,
		Name:            strat.name,
		WithdrawalOrder: strat.withdrawalOrder,
		Summary:         summary,
		Years:           rows,
	}, nil
}

func strategyYearSocialSecurityCents(streams []validatedSocialSecurity, overrides map[string]int, calendarYear, yearIdx int) (int64, error) {
	var total int64
	for _, s := range streams {
		var annual int64
		if !s.isPIA {
			if calendarYear < s.startYear {
				continue
			}
			scaled, err := specialist.ScaleCentsHalfUp(s.annualBenefit, s.colaBps, yearIdx)
			if err != nil {
				return 0, err
			}
			if calendarYear == s.startYear && s.startMonth > 1 {
				months := int64(13 - s.startMonth)
				annual, err = rsRoundDivHalfUp(new(big.Int).Mul(big.NewInt(scaled), big.NewInt(months)), big.NewInt(12))
				if err != nil {
					return 0, err
				}
			} else {
				annual = scaled
			}
		} else {
			claimAge := s.claimAgeMonths
			if ov, ok := overrides[s.id]; ok {
				claimAge = ov
			}
			claimMonth := max(s.worker.firstLegal, s.worker.ageOrigin+claimAge)
			var baseAnnual int64
			for m := 0; m < 12; m++ {
				monthIdx := calendarYear*12 + m
				if monthIdx < claimMonth {
					continue
				}
				own, _ := s.worker.ownRate(claimMonth, monthIdx)
				payDimes := payableDimes(own)
				if payDimes > math.MaxInt64/10 {
					return 0, errors.New("Social Security monthly benefit exceeds signed 64-bit cents")
				}
				var err error
				baseAnnual, err = rsAdd(baseAnnual, payDimes*10)
				if err != nil {
					return 0, err
				}
			}
			var err error
			annual, err = specialist.ScaleCentsHalfUp(baseAnnual, s.colaBps, yearIdx)
			if err != nil {
				return 0, err
			}
		}
		var err error
		total, err = rsAdd(total, annual)
		if err != nil {
			return 0, err
		}
	}
	return total, nil
}

func distributeYearRMDs(pretax []pretaxAccountState, calendarYear int) (int64, error) {
	var total int64
	for i := range pretax {
		a := &pretax[i]
		if a.balance == 0 {
			continue
		}
		ownerAge := calendarYear - a.birthYear
		if ownerAge < retirement.RMDStartAge(float64(a.birthYear)) {
			continue
		}
		hasSoleSpouse := a.soleSpouseBirthYear != nil
		spouseAge := 0
		if hasSoleSpouse {
			spouseAge = calendarYear - *a.soleSpouseBirthYear
		}
		_, divisorTenths, ok := specialist.RMDLifetimeDivisorTenths(ownerAge, hasSoleSpouse, spouseAge)
		if !ok {
			return 0, fmt.Errorf("RMD table lookup failed for account %q at age %d", a.id, ownerAge)
		}
		rmd := roundDivTenths(a.balance, divisorTenths)
		if rmd > a.balance {
			rmd = a.balance
		}
		a.balance -= rmd
		var err error
		total, err = rsAdd(total, rmd)
		if err != nil {
			return 0, err
		}
	}
	return total, nil
}

func splitRetirementWithdrawal(w int64, order string, availCash, availTaxable, availBasis, availPretax, availRoth int64) (withdrawalSplit, error) {
	var out withdrawalSplit
	out.cashDraw = min(w, availCash)
	rem := w - out.cashDraw
	if rem > 0 {
		switch order {
		case RetirementWithdrawalTaxableFirst:
			out.taxableDraw = min(rem, availTaxable)
			rem -= out.taxableDraw
			out.pretaxDraw = min(rem, availPretax)
			rem -= out.pretaxDraw
			out.rothDraw = min(rem, availRoth)
		case RetirementWithdrawalPretaxFirst:
			out.pretaxDraw = min(rem, availPretax)
			rem -= out.pretaxDraw
			out.taxableDraw = min(rem, availTaxable)
			rem -= out.taxableDraw
			out.rothDraw = min(rem, availRoth)
		case RetirementWithdrawalProRata:
			pool, err := rsAdd3(availTaxable, availPretax, availRoth)
			if err != nil {
				return out, err
			}
			if rem >= pool {
				out.taxableDraw = availTaxable
				out.pretaxDraw = availPretax
				out.rothDraw = availRoth
			} else if pool > 0 {
				out.taxableDraw = rsProRataFloor(rem, availTaxable, pool)
				out.pretaxDraw = rsProRataFloor(rem, availPretax, pool)
				out.rothDraw = rsProRataFloor(rem, availRoth, pool)
				leftover := rem - out.taxableDraw - out.pretaxDraw - out.rothDraw
				for leftover > 0 {
					if out.taxableDraw < availTaxable {
						out.taxableDraw++
						leftover--
					}
					if leftover > 0 && out.pretaxDraw < availPretax {
						out.pretaxDraw++
						leftover--
					}
					if leftover > 0 && out.rothDraw < availRoth {
						out.rothDraw++
						leftover--
					}
				}
			}
		}
	}
	if out.taxableDraw > 0 && availTaxable > 0 {
		bp, err := rsProportionalBasis(out.taxableDraw, availBasis, availTaxable)
		if err != nil {
			return out, err
		}
		out.basisPortion = bp
		out.realizedLTCG = out.taxableDraw - bp
	}
	return out, nil
}

func evaluateCoreWithdrawal(
	w int64,
	order string,
	availCash, availTaxable, availBasis, availPretax, availRoth int64,
	inflows, otherOrd, rmdTotal, ssGross, taxExempt int64,
	filingStatus string,
	eligibleSeniors int,
	taxRules specialist.FederalRetirementTaxRules,
) (spendingEval, error) {
	draw, err := splitRetirementWithdrawal(w, order, availCash, availTaxable, availBasis, availPretax, availRoth)
	if err != nil {
		return spendingEval{}, err
	}
	nonSSOrd, err := rsAdd3(otherOrd, rmdTotal, draw.pretaxDraw)
	if err != nil {
		return spendingEval{}, err
	}
	ssTaxRes, err := specialist.TaxableSocialSecurityCents(nonSSOrd, draw.realizedLTCG, taxExempt, ssGross, filingStatus)
	if err != nil {
		return spendingEval{}, err
	}
	ordGross, err := rsAdd(nonSSOrd, ssTaxRes.TaxableCents)
	if err != nil {
		return spendingEval{}, err
	}
	magi, err := rsAdd3(ordGross, draw.realizedLTCG, taxExempt)
	if err != nil {
		return spendingEval{}, err
	}
	taxBreakdown, err := taxRules.FederalTaxCents(ordGross, draw.realizedLTCG, eligibleSeniors, magi)
	if err != nil {
		return spendingEval{}, err
	}
	grossCash, err := rsAdd(inflows, w)
	if err != nil {
		return spendingEval{}, err
	}
	netProceeds, err := rsSub(grossCash, taxBreakdown.TotalTaxCents)
	if err != nil {
		return spendingEval{}, err
	}
	return spendingEval{
		draw:         draw,
		ssTaxable:    ssTaxRes.TaxableCents,
		ordGross:     ordGross,
		magi:         magi,
		tax:          taxBreakdown,
		acaRuleBasis: specialist.TaxRuleBasisNotApplicable,
		netProceeds:  netProceeds,
	}, nil
}

func solveCoreYearSpending(totalAvail, cashTarget int64, evalAt func(int64) (spendingEval, error)) (spendingEval, error) {
	ev0, err := evalAt(0)
	if err != nil {
		return spendingEval{}, err
	}
	if ev0.netProceeds >= cashTarget || totalAvail == 0 {
		return ev0, nil
	}
	evMax, err := evalAt(totalAvail)
	if err != nil {
		return spendingEval{}, err
	}
	if evMax.netProceeds < cashTarget {
		return evMax, nil
	}
	lo, hi := int64(1), totalAvail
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

func sumPretaxBalances(pretax []pretaxAccountState) (int64, error) {
	var total int64
	for _, a := range pretax {
		var err error
		total, err = rsAdd(total, a.balance)
		if err != nil {
			return 0, err
		}
	}
	return total, nil
}

func deductPretaxSequential(pretax []pretaxAccountState, amount int64) {
	rem := amount
	for i := range pretax {
		if rem <= 0 {
			break
		}
		d := min(rem, pretax[i].balance)
		pretax[i].balance -= d
		rem -= d
	}
}

func retirementStrategyDeltaVsBaseline(summary, baseline RetirementStrategySummary) (RetirementStrategyDelta, error) {
	shortfall, err := rsSub(summary.TotalSpendingShortfall.Cents(), baseline.TotalSpendingShortfall.Cents())
	if err != nil {
		return RetirementStrategyDelta{}, err
	}
	fedTax, err := rsSub(summary.TotalFederalIncomeTax.Cents(), baseline.TotalFederalIncomeTax.Cents())
	if err != nil {
		return RetirementStrategyDelta{}, err
	}
	irmaa, err := rsSub(summary.TotalIRMAASurcharge.Cents(), baseline.TotalIRMAASurcharge.Cents())
	if err != nil {
		return RetirementStrategyDelta{}, err
	}
	aca, err := rsSub(summary.TotalACANetPremium.Cents(), baseline.TotalACANetPremium.Cents())
	if err != nil {
		return RetirementStrategyDelta{}, err
	}
	gross, err := rsSub(summary.EndingGrossWealth.Cents(), baseline.EndingGrossWealth.Cents())
	if err != nil {
		return RetirementStrategyDelta{}, err
	}
	afterTax, err := rsSub(summary.EndingAfterTaxWealth.Cents(), baseline.EndingAfterTaxWealth.Cents())
	if err != nil {
		return RetirementStrategyDelta{}, err
	}
	return RetirementStrategyDelta{
		SpendingShortfall:    USDFromCents(shortfall),
		FederalIncomeTax:     USDFromCents(fedTax),
		IRMAASurcharge:       USDFromCents(irmaa),
		ACANetPremium:        USDFromCents(aca),
		EndingGrossWealth:    USDFromCents(gross),
		EndingAfterTaxWealth: USDFromCents(afterTax),
	}, nil
}

func rsAdd(a, b int64) (int64, error) {
	if (b > 0 && a > math.MaxInt64-b) || (b < 0 && a < math.MinInt64-b) {
		return 0, errors.New("retirement strategy integer-cent addition overflowed int64")
	}
	return a + b, nil
}

func rsAdd3(a, b, c int64) (int64, error) {
	ab, err := rsAdd(a, b)
	if err != nil {
		return 0, err
	}
	return rsAdd(ab, c)
}

func rsAdd4(a, b, c, d int64) (int64, error) {
	abc, err := rsAdd3(a, b, c)
	if err != nil {
		return 0, err
	}
	return rsAdd(abc, d)
}

func rsSub(a, b int64) (int64, error) {
	if (b < 0 && a > math.MaxInt64+b) || (b > 0 && a < math.MinInt64+b) {
		return 0, errors.New("retirement strategy integer-cent subtraction overflowed int64")
	}
	return a - b, nil
}

func rsRoundDivHalfUp(num, den *big.Int) (int64, error) {
	if den.Sign() == 0 {
		return 0, errors.New("division by zero")
	}
	neg := (num.Sign() < 0) != (den.Sign() < 0)
	absNum := new(big.Int).Abs(num)
	absDen := new(big.Int).Abs(den)
	q, r := new(big.Int).QuoRem(absNum, absDen, new(big.Int))
	if new(big.Int).Lsh(r, 1).Cmp(absDen) >= 0 {
		q.Add(q, big.NewInt(1))
	}
	if neg {
		q.Neg(q)
	}
	if !q.IsInt64() {
		return 0, errors.New("retirement strategy calculation overflowed int64")
	}
	return q.Int64(), nil
}

func rsProportionalBasis(draw, basis, balance int64) (int64, error) {
	if draw <= 0 || basis <= 0 || balance <= 0 {
		return 0, nil
	}
	num := new(big.Int).Mul(big.NewInt(draw), big.NewInt(basis))
	bp, err := rsRoundDivHalfUp(num, big.NewInt(balance))
	if err != nil {
		return 0, err
	}
	return min(bp, min(draw, basis)), nil
}

func rsProRataFloor(rem, bal, pool int64) int64 {
	if rem <= 0 || bal <= 0 || pool <= 0 {
		return 0
	}
	num := new(big.Int).Mul(big.NewInt(rem), big.NewInt(bal))
	return new(big.Int).Quo(num, big.NewInt(pool)).Int64()
}

func rsApplyReturn(balance int64, returnBps int) (int64, error) {
	res, ok := roundApplyBps(balance, returnBps)
	if !ok {
		return 0, errors.New("retirement strategy projected balance overflowed int64")
	}
	return res, nil
}

func rsDeflateReal(nominalCents int64, inflationBps, years int) (int64, error) {
	if nominalCents == 0 || inflationBps == 0 || years == 0 {
		return nominalCents, nil
	}
	base10k := big.NewInt(10000)
	exp := big.NewInt(int64(years))
	num := new(big.Int).Mul(big.NewInt(nominalCents), new(big.Int).Exp(base10k, exp, nil))
	den := new(big.Int).Exp(big.NewInt(10000+int64(inflationBps)), exp, nil)
	return rsRoundDivHalfUp(num, den)
}
