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

	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/specialist"
)

// CompareRetirementStrategy compares 1 to 8 multi-year retirement drawdown
// strategies against either a saved household scenario (resolving live linked
// Budget cash via ExtractScenario in a single read-only transaction with zero
// store mutations or revision bumps) or inline household inputs.
func (h *Household) CompareRetirementStrategy(ctx context.Context, req RetirementStrategyRequest) (RetirementStrategyResult, error) {
	var empty RetirementStrategyResult
	if err := ctx.Err(); err != nil {
		return empty, err
	}
	if req.Scenario != "" && req.Household != nil {
		return empty, contractjson.At("scenario", errors.New("supply either scenario or household, not both"))
	}
	if req.Scenario == "" {
		return CompareRetirementStrategy(ctx, req)
	}
	if err := validScenarioID(req.Scenario); err != nil {
		return empty, contractjson.At("scenario", err)
	}

	plan, err := h.ExtractScenario(ctx, req.Scenario)
	if err != nil {
		return empty, err
	}

	resolved, scenarioInsufficient, incompleteHousehold, err := resolveRetirementStrategyFromPlan(req, plan)
	if err != nil {
		return empty, err
	}

	if !incompleteHousehold && len(scenarioInsufficient) == 0 {
		res, err := compareRetirementStrategyWithStatusPointer(ctx, resolved, "/scenario")
		if err != nil {
			return empty, remapRetirementScenarioError(err)
		}
		return res, nil
	}

	if !incompleteHousehold {
		v, unsupportedIssues, insufficientIssues, err := validateRetirementStrategyRequest(resolved, "/scenario")
		if err != nil {
			return empty, remapRetirementScenarioError(err)
		}
		base := buildRetirementStrategyBaseResult(v.firstCalendarYear, v.years, v.strategies[0].id, v.terminalTaxRates)
		if len(unsupportedIssues) > 0 {
			base.Status = "unsupported"
			base.Issues = unsupportedIssues
			return base, nil
		}
		allInsufficient := make([]RetirementStrategyIssue, 0, len(scenarioInsufficient)+len(insufficientIssues))
		allInsufficient = append(allInsufficient, scenarioInsufficient...)
		allInsufficient = append(allInsufficient, insufficientIssues...)
		base.Status = "insufficient_input"
		base.Issues = allInsufficient
		return base, nil
	}

	return validateIncompleteScenarioRetirementStrategy(resolved, plan, scenarioInsufficient)
}

func resolveRetirementStrategyFromPlan(req RetirementStrategyRequest, plan Plan) (RetirementStrategyRequest, []RetirementStrategyIssue, bool, error) {
	resolved := req
	resolved.Scenario = ""
	hh := &RetirementStrategyHousehold{}
	resolved.Household = hh

	var insufficient []RetirementStrategyIssue
	incompleteHousehold := false

	// Resolve horizon years (top-level override takes precedence over plan.Years).
	if resolved.Years == nil {
		if math.IsNaN(plan.Years) || math.IsInf(plan.Years, 0) {
			return resolved, nil, false, contractjson.At("scenario", fmt.Errorf("saved scenario %q has non-finite years", req.Scenario))
		}
		y := int(plan.Years)
		if y < 1 || y > retirementStrategyMaxYears {
			return resolved, nil, false, contractjson.At("years", fmt.Errorf("saved scenario %q has years=%d outside [1, %d]; supply a years override", req.Scenario, y, retirementStrategyMaxYears))
		}
		resolved.Years = &y
	}

	// Resolve inflationBps (top-level override takes precedence over plan.InflationRate).
	if resolved.InflationBps == nil && plan.InflationRate != nil {
		bps, err := retirementRateToBps(*plan.InflationRate)
		if err != nil {
			return resolved, nil, false, contractjson.At("scenario", fmt.Errorf("saved scenario %q has invalid inflationRate: %w", req.Scenario, err))
		}
		if bps < 0 || bps > retirementStrategyMaxInflationBps {
			return resolved, nil, false, contractjson.At("inflationBps", fmt.Errorf("saved scenario %q has inflationRate=%d bps outside [0, %d]; supply an inflationBps override", req.Scenario, bps, retirementStrategyMaxInflationBps))
		}
		resolved.InflationBps = &bps
	}

	// Map Cash (reflecting live linked Budget cash resolved by ExtractScenario).
	if plan.Cash != nil {
		cash := plan.Cash.InitialValue
		hh.Cash = &cash
		bps, err := retirementRateToBps(plan.Cash.AnnualAppreciationRate)
		if err != nil {
			return resolved, nil, false, contractjson.At("scenario", fmt.Errorf("saved scenario %q has invalid cash.annualAppreciationRate: %w", req.Scenario, err))
		}
		hh.CashReturnBps = bps
	} else {
		zero := USD{}
		hh.Cash = &zero
		hh.CashReturnBps = 0
	}

	// Map Stocks -> taxable + taxableReturnBps, requiring req.TaxableBasis when stocks > $0.00.
	taxable := plan.Stocks.InitialValue
	hh.Taxable = &taxable
	stocksBps, err := retirementRateToBps(plan.Stocks.AnnualAppreciationRate)
	if err != nil {
		return resolved, nil, false, contractjson.At("scenario", fmt.Errorf("saved scenario %q has invalid stocks.annualAppreciationRate: %w", req.Scenario, err))
	}
	hh.TaxableReturnBps = stocksBps

	if req.TaxableBasis != nil {
		basis := *req.TaxableBasis
		hh.TaxableBasis = &basis
	} else if taxable.Cents() == 0 {
		zero := USD{}
		hh.TaxableBasis = &zero
	} else if taxable.Cents() > 0 {
		insufficient = append(insufficient, RetirementStrategyIssue{
			Code:    "missing_taxable_basis",
			Pointer: "/taxableBasis",
			Message: fmt.Sprintf("Supply taxableBasis because saved scenario %q has a positive taxable stocks balance (%s).", req.Scenario, taxable.String()),
		})
		zero := USD{}
		hh.TaxableBasis = &zero
	}

	// Map DesiredAnnualSpend -> baseAnnualSpending.
	if plan.DesiredAnnualSpend == nil {
		insufficient = append(insufficient, RetirementStrategyIssue{
			Code:    "missing_desired_annual_spend",
			Pointer: "/scenario",
			Message: fmt.Sprintf("Saved scenario %q is missing desiredAnnualSpend required for retirement strategy comparison.", req.Scenario),
		})
	} else {
		hh.BaseAnnualSpending = *plan.DesiredAnnualSpend
	}

	// Map HouseholdRMD.
	if plan.HouseholdRMD == nil {
		insufficient = append(insufficient, RetirementStrategyIssue{
			Code:    "missing_household_rmd",
			Pointer: "/scenario",
			Message: fmt.Sprintf("Saved scenario %q is missing householdRmd assumptions required for retirement strategy comparison.", req.Scenario),
		})
		incompleteHousehold = true
		return resolved, insufficient, incompleteHousehold, nil
	}

	rmd := plan.HouseholdRMD

	// Resolve firstCalendarYear (top-level override takes precedence over householdRmd.firstCalendarYear).
	planFirstYear := int(rmd.FirstCalendarYear)
	if resolved.FirstCalendarYear == nil {
		if planFirstYear < retirementStrategyMinYear || planFirstYear > retirementStrategyMaxYear {
			return resolved, nil, false, contractjson.At("firstCalendarYear", fmt.Errorf("saved scenario %q has householdRmd.firstCalendarYear=%d outside [%d, %d]; supply a firstCalendarYear override", req.Scenario, planFirstYear, retirementStrategyMinYear, retirementStrategyMaxYear))
		}
		fy := planFirstYear
		resolved.FirstCalendarYear = &fy
	}
	if planFirstYear == 0 && resolved.FirstCalendarYear != nil {
		planFirstYear = *resolved.FirstCalendarYear
	}

	// Map filingStatus.
	filingStatus := strings.TrimSpace(string(rmd.FilingStatus))
	if filingStatus == "" {
		insufficient = append(insufficient, RetirementStrategyIssue{
			Code:    "missing_filing_status",
			Pointer: "/scenario",
			Message: fmt.Sprintf("Saved scenario %q is missing householdRmd.filingStatus.", req.Scenario),
		})
		incompleteHousehold = true
	} else {
		hh.FilingStatus = filingStatus
	}

	// Map otherOrdinaryIncome and optional taxExemptInterest.
	otherOrd := rmd.OtherOrdinaryIncome
	hh.OtherOrdinaryIncome = &otherOrd
	if rmd.IncomeTaxFunding != nil && rmd.IncomeTaxFunding.SocialSecurityTax != nil {
		te := rmd.IncomeTaxFunding.SocialSecurityTax.AnnualTaxExemptInterest
		hh.TaxExemptInterest = &te
	}

	// Map seniorDeductions.taxpayerBirthDates.
	if rmd.SeniorDeductions == nil || len(rmd.SeniorDeductions.TaxpayerBirthDates) == 0 {
		insufficient = append(insufficient, RetirementStrategyIssue{
			Code:    "missing_taxpayer_birth_dates",
			Pointer: "/scenario",
			Message: fmt.Sprintf("Saved scenario %q is missing householdRmd.seniorDeductions.taxpayerBirthDates required for age-based deductions and tax rules.", req.Scenario),
		})
		incompleteHousehold = true
	} else {
		dates := slices.Clone(rmd.SeniorDeductions.TaxpayerBirthDates)
		expectedDates := 0
		switch filingStatus {
		case "single":
			expectedDates = 1
		case "married_joint":
			expectedDates = 2
		}
		if expectedDates > 0 && len(dates) < expectedDates {
			insufficient = append(insufficient, RetirementStrategyIssue{
				Code:    "missing_taxpayer_birth_dates",
				Pointer: "/scenario",
				Message: fmt.Sprintf("Saved scenario %q supplies %d taxpayerBirthDates in householdRmd.seniorDeductions, but %s requires %d.", req.Scenario, len(dates), filingStatus, expectedDates),
			})
			incompleteHousehold = true
		} else {
			hh.TaxpayerBirthDates = dates
		}
	}

	// Map pretax accounts from householdRmd.accounts[].
	pretaxAccounts, err := mapPlanPretaxAccounts(req.Scenario, rmd.Accounts)
	if err != nil {
		return resolved, nil, false, err
	}
	hh.PretaxAccounts = pretaxAccounts

	// Map Roth balance and weighted return from householdRmd.rothAccounts[].
	rothTotal, rothReturnBps, err := mapPlanRothAccounts(req.Scenario, rmd.RothAccounts)
	if err != nil {
		return resolved, nil, false, err
	}
	hh.Roth = &rothTotal
	hh.RothReturnBps = rothReturnBps

	// Map medicareSurcharges (enrollees when req.Medicare == nil, and historicalIncome -> priorMagi).
	if rmd.MedicareSurcharges != nil {
		if req.Medicare == nil {
			medCfg, err := mapPlanMedicareConfig(req.Scenario, rmd.MedicareSurcharges)
			if err != nil {
				return resolved, nil, false, err
			}
			hh.Medicare = medCfg
		}
		mergedPrior, err := mergePlanPriorMAGI(req.Scenario, req.PriorMAGI, rmd.MedicareSurcharges.HistoricalIncome)
		if err != nil {
			return resolved, nil, false, err
		}
		resolved.PriorMAGI = mergedPrior
	}

	// Map marketplaceCoverage when req.ACA == nil.
	if req.ACA == nil && rmd.MarketplaceCoverage != nil && rmd.MarketplaceCoverage.Eligibility != HouseholdRMDMarketplaceCoverageEligibilityKindNoFederalCredit {
		acaCfg, err := mapPlanACAConfig(req.Scenario, rmd.MarketplaceCoverage)
		if err != nil {
			return resolved, nil, false, err
		}
		hh.ACA = acaCfg
	}

	// Map SocialSecurity entries.
	ssEntries, ssInsufficient, err := mapPlanSocialSecurity(req.Scenario, plan, planFirstYear, hh.TaxpayerBirthDates)
	if err != nil {
		return resolved, nil, false, err
	}
	hh.SocialSecurity = ssEntries
	insufficient = append(insufficient, ssInsufficient...)

	return resolved, insufficient, incompleteHousehold, nil
}

func mapPlanPretaxAccounts(scenario string, accounts []HouseholdIRA) ([]RetirementStrategyPretaxAccount, error) {
	if len(accounts) == 0 {
		return nil, nil
	}
	usedIDs := make(map[string]bool, len(accounts))
	for _, acc := range accounts {
		if acc.ID != nil {
			if trimmed := strings.TrimSpace(*acc.ID); trimmed != "" {
				usedIDs[trimmed] = true
			}
		}
	}

	out := make([]RetirementStrategyPretaxAccount, 0, len(accounts))
	fallbackSeq := 1
	for i, acc := range accounts {
		id := ""
		if acc.ID != nil {
			id = strings.TrimSpace(*acc.ID)
		}
		if id == "" {
			for {
				candidate := fmt.Sprintf("ira-%d", fallbackSeq)
				fallbackSeq++
				if !usedIDs[candidate] {
					id = candidate
					usedIDs[candidate] = true
					break
				}
			}
		}
		retBps, err := retirementRateToBps(acc.AnnualReturn)
		if err != nil {
			return nil, contractjson.At("scenario", fmt.Errorf("saved scenario %q has invalid householdRmd.accounts[%d].annualReturn: %w", scenario, i, err))
		}
		var soleSpouseBirthYear *int
		if acc.Beneficiary != nil && acc.Beneficiary.Designation == RMDBeneficiaryDesignationSoleSpouse && acc.Beneficiary.SpouseBirthDate != nil {
			dt, ok := parseStrictRetirementDate(strings.TrimSpace(*acc.Beneficiary.SpouseBirthDate))
			if !ok {
				return nil, contractjson.At("scenario", fmt.Errorf("saved scenario %q has invalid householdRmd.accounts[%d].beneficiary.spouseBirthDate %q", scenario, i, *acc.Beneficiary.SpouseBirthDate))
			}
			sy := dt.Year()
			soleSpouseBirthYear = &sy
		}
		out = append(out, RetirementStrategyPretaxAccount{
			ID:                   id,
			BirthYear:            int(acc.BirthYear),
			PriorDecemberBalance: acc.PriorDecemberBalance,
			AnnualReturnBps:      retBps,
			SoleSpouseBirthYear:  soleSpouseBirthYear,
		})
	}
	return out, nil
}

func mapPlanRothAccounts(scenario string, accounts []HouseholdRothIRA) (USD, int, error) {
	if len(accounts) == 0 {
		return USD{}, 0, nil
	}
	var totalCents int64
	weightedNum := new(big.Int)
	var sumBps int64
	for i, acc := range accounts {
		bal := acc.OpeningBalance.Cents()
		if bal < 0 {
			return USD{}, 0, contractjson.At("scenario", fmt.Errorf("saved scenario %q has negative householdRmd.rothAccounts[%d].openingBalance", scenario, i))
		}
		bps, err := retirementRateToBps(acc.AnnualReturn)
		if err != nil {
			return USD{}, 0, contractjson.At("scenario", fmt.Errorf("saved scenario %q has invalid householdRmd.rothAccounts[%d].annualReturn: %w", scenario, i, err))
		}
		if err := validateReturnBps(bps); err != nil {
			return USD{}, 0, contractjson.At("scenario", fmt.Errorf("saved scenario %q has householdRmd.rothAccounts[%d].annualReturn out of bounds: %w", scenario, i, err))
		}
		nextTotal, err := rsAdd(totalCents, bal)
		if err != nil {
			return USD{}, 0, contractjson.At("scenario", fmt.Errorf("saved scenario %q Roth balance overflow: %w", scenario, err))
		}
		totalCents = nextTotal
		term := new(big.Int).Mul(big.NewInt(bal), big.NewInt(int64(bps)))
		weightedNum.Add(weightedNum, term)
		sumBps += int64(bps)
	}

	var rothReturnBps int
	if totalCents > 0 {
		rothReturnBps = int(roundDivBigHalfAwayFromZero(weightedNum, big.NewInt(totalCents)))
	} else {
		rothReturnBps = int(roundDivBigHalfAwayFromZero(big.NewInt(sumBps), big.NewInt(int64(len(accounts)))))
	}
	return USDFromCents(totalCents), rothReturnBps, nil
}

func mapPlanMedicareConfig(scenario string, policy *MedicareSurchargePolicy) (*RetirementStrategyMedicareConfig, error) {
	enrollees := make([]RetirementStrategyMedicareEnrollee, 0, len(policy.People))
	for i, p := range policy.People {
		hasStart := false
		earliestYear := 0
		if p.PartB != nil {
			y, _, ok := parseRetirementYearMonth(p.PartB.StartMonth)
			if !ok {
				return nil, contractjson.At("scenario", fmt.Errorf("saved scenario %q has invalid medicareSurcharges.people[%d].partB.startMonth %q", scenario, i, p.PartB.StartMonth))
			}
			earliestYear = y
			hasStart = true
		}
		if p.PartD != nil {
			y, _, ok := parseRetirementYearMonth(p.PartD.StartMonth)
			if !ok {
				return nil, contractjson.At("scenario", fmt.Errorf("saved scenario %q has invalid medicareSurcharges.people[%d].partD.startMonth %q", scenario, i, p.PartD.StartMonth))
			}
			if !hasStart || y < earliestYear {
				earliestYear = y
				hasStart = true
			}
		}
		if !hasStart {
			continue
		}
		enrollees = append(enrollees, RetirementStrategyMedicareEnrollee{
			PersonID:  strings.TrimSpace(p.PersonID),
			StartYear: earliestYear,
		})
	}
	if len(enrollees) == 0 {
		return nil, nil
	}
	return &RetirementStrategyMedicareConfig{Enrollees: enrollees}, nil
}

func mergePlanPriorMAGI(scenario string, overrides []RetirementStrategyPriorMAGI, historical []MedicareHistoricalIncome) ([]RetirementStrategyPriorMAGI, error) {
	if len(historical) == 0 {
		return overrides, nil
	}
	// Preserve caller overrides at indices 0..len(overrides)-1 so any validation
	// error on caller-supplied entries reports the exact /priorMagi/<i> pointer.
	overrideYears := make(map[int]bool, len(overrides))
	out := make([]RetirementStrategyPriorMAGI, 0, len(overrides)+len(historical))
	for _, ov := range overrides {
		overrideYears[ov.IncomeYear] = true
		out = append(out, ov)
	}
	seenHistorical := make(map[int]bool, len(historical))
	for i, hi := range historical {
		year := int(hi.IncomeYear)
		if year < retirementStrategyMinBirthYear || year > retirementStrategyMaxYear {
			return nil, contractjson.At("scenario", fmt.Errorf("saved scenario %q has medicareSurcharges.historicalIncome[%d].incomeYear=%d outside [%d, %d]", scenario, i, year, retirementStrategyMinBirthYear, retirementStrategyMaxYear))
		}
		if hi.MAGI.Cents() < 0 {
			return nil, contractjson.At("scenario", fmt.Errorf("saved scenario %q has negative medicareSurcharges.historicalIncome[%d].magi", scenario, i))
		}
		if seenHistorical[year] {
			return nil, contractjson.At("scenario", fmt.Errorf("saved scenario %q has duplicate medicareSurcharges.historicalIncome incomeYear %d", scenario, year))
		}
		seenHistorical[year] = true
		if overrideYears[year] {
			continue
		}
		out = append(out, RetirementStrategyPriorMAGI{
			IncomeYear: year,
			MAGI:       hi.MAGI,
		})
	}
	return out, nil
}

func mapPlanACAConfig(scenario string, mc *MarketplaceCoverage) (*RetirementStrategyACAConfig, error) {
	startYear, _, ok := parseRetirementYearMonth(mc.StartMonth)
	if !ok {
		return nil, contractjson.At("scenario", fmt.Errorf("saved scenario %q has invalid marketplaceCoverage.startMonth %q", scenario, mc.StartMonth))
	}
	endYear, _, ok := parseRetirementYearMonth(mc.EndMonth)
	if !ok {
		return nil, contractjson.At("scenario", fmt.Errorf("saved scenario %q has invalid marketplaceCoverage.endMonth %q", scenario, mc.EndMonth))
	}
	if math.IsNaN(mc.HouseholdSize) || math.IsInf(mc.HouseholdSize, 0) || math.Trunc(mc.HouseholdSize) != mc.HouseholdSize {
		return nil, contractjson.At("scenario", fmt.Errorf("saved scenario %q has non-integer marketplaceCoverage.householdSize", scenario))
	}
	if mc.MonthlyBenchmarkPremium.Cents() < 0 {
		return nil, contractjson.At("scenario", fmt.Errorf("saved scenario %q has negative marketplaceCoverage.monthlyBenchmarkPremium", scenario))
	}
	if mc.MonthlyEnrollmentPremium.Cents() < 0 {
		return nil, contractjson.At("scenario", fmt.Errorf("saved scenario %q has negative marketplaceCoverage.monthlyEnrollmentPremium", scenario))
	}
	benchAnnual, err := mulCentsInt64(mc.MonthlyBenchmarkPremium.Cents(), 12)
	if err != nil {
		return nil, contractjson.At("scenario", fmt.Errorf("saved scenario %q marketplaceCoverage.monthlyBenchmarkPremium overflow: %w", scenario, err))
	}
	enrollAnnual, err := mulCentsInt64(mc.MonthlyEnrollmentPremium.Cents(), 12)
	if err != nil {
		return nil, contractjson.At("scenario", fmt.Errorf("saved scenario %q marketplaceCoverage.monthlyEnrollmentPremium overflow: %w", scenario, err))
	}
	return &RetirementStrategyACAConfig{
		StartYear:               startYear,
		EndYear:                 endYear,
		State:                   strings.TrimSpace(mc.State),
		HouseholdSize:           int(mc.HouseholdSize),
		AnnualBenchmarkPremium:  USDFromCents(benchAnnual),
		AnnualEnrollmentPremium: USDFromCents(enrollAnnual),
	}, nil
}

func mapPlanSocialSecurity(scenario string, plan Plan, planFirstYear int, taxpayerBirthDates []string) ([]RetirementStrategySocialSecurity, []RetirementStrategyIssue, error) {
	if len(plan.SocialSecurity) == 0 {
		return nil, nil, nil
	}
	var out []RetirementStrategySocialSecurity
	var insufficient []RetirementStrategyIssue
	usedIDs := make(map[string]bool, len(plan.SocialSecurity))

	for i, ss := range plan.SocialSecurity {
		if ss.MonthlyAmount.Cents() < 0 {
			return nil, nil, contractjson.At("scenario", fmt.Errorf("saved scenario %q has negative socialSecurity[%d].monthlyAmount", scenario, i))
		}
		if math.IsNaN(ss.StartAge) || math.IsInf(ss.StartAge, 0) {
			return nil, nil, contractjson.At("scenario", fmt.Errorf("saved scenario %q has non-finite socialSecurity[%d].startAge", scenario, i))
		}
		annualCents, err := mulCentsInt64(ss.MonthlyAmount.Cents(), 12)
		if err != nil {
			return nil, nil, contractjson.At("scenario", fmt.Errorf("saved scenario %q socialSecurity[%d].monthlyAmount overflow: %w", scenario, i, err))
		}

		startYear, ok := derivePlanSocialSecurityStartYear(ss, plan, planFirstYear, taxpayerBirthDates)
		if !ok {
			if annualCents == 0 {
				continue
			}
			insufficient = append(insufficient, RetirementStrategyIssue{
				Code:    "missing_social_security_birth_year",
				Pointer: "/scenario",
				Message: fmt.Sprintf("Saved scenario %q socialSecurity[%d] is missing birthYear required to derive startYear.", scenario, i),
			})
			continue
		}

		baseID := fmt.Sprintf("ss-%d", i+1)
		if ss.Name != nil && strings.TrimSpace(*ss.Name) != "" {
			baseID = strings.TrimSpace(*ss.Name)
		}
		id := baseID
		for suffix := 2; usedIDs[id]; suffix++ {
			id = fmt.Sprintf("%s-%d", baseID, suffix)
		}
		usedIDs[id] = true

		annualUSD := USDFromCents(annualCents)
		sy := startYear
		out = append(out, RetirementStrategySocialSecurity{
			ID:            id,
			AnnualBenefit: &annualUSD,
			StartYear:     &sy,
		})
	}
	return out, insufficient, nil
}

func derivePlanSocialSecurityStartYear(ss SocialSecurity, plan Plan, planFirstYear int, taxpayerBirthDates []string) (int, bool) {
	if ss.BirthYear != nil {
		return int(*ss.BirthYear) + int(math.Floor(ss.StartAge)), true
	}
	if ss.EarnerIndex != nil {
		idx := int(*ss.EarnerIndex)
		if idx >= 0 && idx < len(plan.Earners) && planFirstYear > 0 {
			earnerAge := plan.Earners[idx].Age
			if !math.IsNaN(earnerAge) && !math.IsInf(earnerAge, 0) {
				return planFirstYear + int(math.Floor(ss.StartAge-earnerAge)), true
			}
		}
	}
	if len(plan.SocialSecurity) == 1 && plan.Age != nil && planFirstYear > 0 {
		age := *plan.Age
		if !math.IsNaN(age) && !math.IsInf(age, 0) {
			return planFirstYear + int(math.Floor(ss.StartAge-age)), true
		}
	}
	if len(taxpayerBirthDates) == 1 {
		if dt, ok := parseStrictRetirementDate(taxpayerBirthDates[0]); ok {
			return dt.Year() + int(math.Floor(ss.StartAge)), true
		}
	}
	return 0, false
}

// validateIncompleteScenarioRetirementStrategy validates caller-supplied request
// fields when a saved scenario is missing structural prerequisites (such as
// householdRmd or seniorDeductions.taxpayerBirthDates), ensuring invalid caller
// arguments still fail with ErrInvalidInput and unsupported elections still
// surface before insufficient_input.
func validateIncompleteScenarioRetirementStrategy(req RetirementStrategyRequest, plan Plan, scenarioInsufficient []RetirementStrategyIssue) (RetirementStrategyResult, error) {
	var empty RetirementStrategyResult
	var unsupported []RetirementStrategyIssue
	insufficient := slices.Clone(scenarioInsufficient)

	firstYear := 0
	if req.FirstCalendarYear != nil {
		if *req.FirstCalendarYear < retirementStrategyMinYear || *req.FirstCalendarYear > retirementStrategyMaxYear {
			return empty, contractjson.At("firstCalendarYear", fmt.Errorf("firstCalendarYear must be in [%d, %d]", retirementStrategyMinYear, retirementStrategyMaxYear))
		}
		firstYear = *req.FirstCalendarYear
	}

	years := 0
	if req.Years != nil {
		if *req.Years < 1 || *req.Years > retirementStrategyMaxYears {
			return empty, contractjson.At("years", fmt.Errorf("years must be in [1, %d]", retirementStrategyMaxYears))
		}
		years = *req.Years
	}

	if req.InflationBps != nil {
		if *req.InflationBps < 0 || *req.InflationBps > retirementStrategyMaxInflationBps {
			return empty, contractjson.At("inflationBps", fmt.Errorf("inflationBps must be in [0, %d]", retirementStrategyMaxInflationBps))
		}
	}
	if req.HealthcareInflationBps != nil {
		if *req.HealthcareInflationBps < 0 || *req.HealthcareInflationBps > retirementStrategyMaxInflationBps {
			return empty, contractjson.At("healthcareInflationBps", fmt.Errorf("healthcareInflationBps must be in [0, %d]", retirementStrategyMaxInflationBps))
		}
	}

	switch req.IRMAAIndexing {
	case "", specialist.IRMAAIndexingProjected, specialist.IRMAAIndexingFrozen:
	default:
		return empty, contractjson.At("irmaaIndexing", errors.New("irmaaIndexing must be projected_indexed or frozen_2027"))
	}

	termRates := RetirementStrategyTerminalRates{
		PretaxRateBps:      retirementStrategyDefaultPretaxTerminalBps,
		TaxableGainRateBps: retirementStrategyDefaultTaxableTerminalBps,
	}
	if req.TerminalTaxRates != nil {
		if req.TerminalTaxRates.PretaxRateBps < 0 || req.TerminalTaxRates.PretaxRateBps > retirementStrategyMaxPretaxTermBps {
			return empty, contractjson.At("terminalTaxRates", contractjson.At("pretaxRateBps", fmt.Errorf("pretaxRateBps must be in [0, %d]", retirementStrategyMaxPretaxTermBps)))
		}
		if req.TerminalTaxRates.TaxableGainRateBps < 0 || req.TerminalTaxRates.TaxableGainRateBps > retirementStrategyMaxTaxableTermBps {
			return empty, contractjson.At("terminalTaxRates", contractjson.At("taxableGainRateBps", fmt.Errorf("taxableGainRateBps must be in [0, %d]", retirementStrategyMaxTaxableTermBps)))
		}
		termRates = *req.TerminalTaxRates
	}

	if req.TaxableBasis != nil {
		if req.TaxableBasis.Cents() < 0 {
			return empty, contractjson.At("taxableBasis", errors.New("taxableBasis must be nonnegative"))
		}
		if req.TaxableBasis.Cents() > plan.Stocks.InitialValue.Cents() {
			return empty, contractjson.At("taxableBasis", errors.New("taxableBasis cannot exceed taxable balance"))
		}
	}

	priorMagi := make(map[int]int64, len(req.PriorMAGI))
	for i, pm := range req.PriorMAGI {
		if pm.IncomeYear < retirementStrategyMinBirthYear || pm.IncomeYear > retirementStrategyMaxYear {
			return empty, contractjson.At("priorMagi", contractjson.At(strconv.Itoa(i), contractjson.At("incomeYear", fmt.Errorf("incomeYear must be in [%d, %d]", retirementStrategyMinBirthYear, retirementStrategyMaxYear))))
		}
		if pm.MAGI.Cents() < 0 {
			return empty, contractjson.At("priorMagi", contractjson.At(strconv.Itoa(i), contractjson.At("magi", errors.New("magi must be nonnegative"))))
		}
		if _, dup := priorMagi[pm.IncomeYear]; dup {
			return empty, contractjson.At("priorMagi", contractjson.At(strconv.Itoa(i), contractjson.At("incomeYear", fmt.Errorf("duplicate priorMagi incomeYear %d", pm.IncomeYear))))
		}
		priorMagi[pm.IncomeYear] = pm.MAGI.Cents()
	}

	if len(req.RequiredTaxTreatments) > 0 {
		seen := make(map[string]bool, len(req.RequiredTaxTreatments))
		for i, tok := range req.RequiredTaxTreatments {
			msg, ok := retirementStrategyExclusionMessages[tok]
			if !ok {
				return empty, contractjson.At("requiredTaxTreatments", contractjson.At(strconv.Itoa(i), fmt.Errorf("unknown required tax treatment %q", tok)))
			}
			if seen[tok] {
				return empty, contractjson.At("requiredTaxTreatments", contractjson.At(strconv.Itoa(i), fmt.Errorf("duplicate required tax treatment %q", tok)))
			}
			seen[tok] = true
			unsupported = append(unsupported, RetirementStrategyIssue{
				Code:    tok,
				Pointer: fmt.Sprintf("/requiredTaxTreatments/%d", i),
				Message: msg,
			})
		}
	}

	if plan.HouseholdRMD != nil {
		fs := strings.TrimSpace(string(plan.HouseholdRMD.FilingStatus))
		switch fs {
		case "", "single", "married_joint":
		case "married_separate", "head_of_household", "qualifying_surviving_spouse":
			unsupported = append(unsupported, RetirementStrategyIssue{
				Code:    "unsupported_filing_status",
				Pointer: "/scenario",
				Message: fmt.Sprintf("Filing status %q is not supported; compare-retirement-strategy currently supports single and married_joint only.", fs),
			})
		default:
			return empty, contractjson.At("scenario", fmt.Errorf("invalid filingStatus %q", fs))
		}
	}

	var effMedicare *validatedMedicareConfig
	medCfg := req.Medicare
	medFromRoot := medCfg != nil
	if medCfg == nil && req.Household != nil {
		medCfg = req.Household.Medicare
	}
	if medCfg != nil {
		medErr := func(idx int, field string, err error) error {
			e := contractjson.At("enrollees", contractjson.At(strconv.Itoa(idx), contractjson.At(field, err)))
			if medFromRoot {
				return contractjson.At("medicare", e)
			}
			return contractjson.At("scenario", e)
		}
		seenEnrollee := make(map[string]bool, len(medCfg.Enrollees))
		enrollees := make([]RetirementStrategyMedicareEnrollee, len(medCfg.Enrollees))
		for i, en := range medCfg.Enrollees {
			pid := strings.TrimSpace(en.PersonID)
			if pid == "" {
				return empty, medErr(i, "personId", errors.New("personId must be nonblank"))
			}
			if seenEnrollee[pid] {
				return empty, medErr(i, "personId", fmt.Errorf("duplicate Medicare enrollee personId %q", pid))
			}
			seenEnrollee[pid] = true
			if en.StartYear < retirementStrategyMinBirthYear || en.StartYear > retirementStrategyMaxYear {
				return empty, medErr(i, "startYear", fmt.Errorf("startYear must be in [%d, %d]", retirementStrategyMinBirthYear, retirementStrategyMaxYear))
			}
			enrollees[i] = RetirementStrategyMedicareEnrollee{PersonID: pid, StartYear: en.StartYear}
		}
		effMedicare = &validatedMedicareConfig{enrollees: enrollees}
	}

	acaCfg := req.ACA
	acaFromRoot := acaCfg != nil
	if acaCfg == nil && req.Household != nil {
		acaCfg = req.Household.ACA
	}
	if acaCfg != nil {
		acaErr := func(field string, err error) error {
			e := contractjson.At(field, err)
			if acaFromRoot {
				return contractjson.At("aca", e)
			}
			return contractjson.At("scenario", e)
		}
		if acaCfg.StartYear < retirementStrategyMinYear || acaCfg.StartYear > retirementStrategyMaxYear {
			return empty, acaErr("startYear", fmt.Errorf("startYear must be in [%d, %d]", retirementStrategyMinYear, retirementStrategyMaxYear))
		}
		if acaCfg.EndYear < acaCfg.StartYear || acaCfg.EndYear > retirementStrategyMaxYear {
			return empty, acaErr("endYear", errors.New("endYear must be >= startYear"))
		}
		if !retirementStrategyValidStates[strings.TrimSpace(acaCfg.State)] {
			return empty, acaErr("state", fmt.Errorf("state %q must be a two-letter U.S. state or DC code", acaCfg.State))
		}
		if acaCfg.HouseholdSize < 1 || acaCfg.HouseholdSize > retirementStrategyMaxHouseholdSize {
			return empty, acaErr("householdSize", fmt.Errorf("householdSize must be in [1, %d]", retirementStrategyMaxHouseholdSize))
		}
		if acaCfg.AnnualBenchmarkPremium.Cents() < 0 {
			return empty, acaErr("annualBenchmarkPremium", errors.New("annualBenchmarkPremium must be nonnegative"))
		}
		if acaCfg.AnnualEnrollmentPremium.Cents() < 0 {
			return empty, acaErr("annualEnrollmentPremium", errors.New("annualEnrollmentPremium must be nonnegative"))
		}
	}

	if len(req.Strategies) == 0 || len(req.Strategies) > retirementStrategyMaxStrategies {
		return empty, contractjson.At("strategies", fmt.Errorf("supply 1 to %d strategies", retirementStrategyMaxStrategies))
	}
	seenStrat := make(map[string]bool, len(req.Strategies))
	baselineID := ""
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
			return empty, stratErr("id", errors.New("strategy id must be nonblank"))
		}
		if seenStrat[id] {
			return empty, stratErr("id", fmt.Errorf("duplicate strategy id %q", id))
		}
		seenStrat[id] = true
		if i == 0 {
			baselineID = id
		}
		switch s.WithdrawalOrder {
		case RetirementWithdrawalTaxableFirst, RetirementWithdrawalPretaxFirst, RetirementWithdrawalProRata:
		default:
			return empty, stratErr("withdrawalOrder", errors.New("withdrawalOrder must be taxable_first, pretax_first, or pro_rata"))
		}
		if s.RothConversion != nil {
			rc := s.RothConversion
			rcErr := func(field string, err error) error {
				return stratErr("rothConversion", contractjson.At(field, err))
			}
			if rc.TargetBracketRateBps != nil && !retirementStrategyValidBracketRateBps[*rc.TargetBracketRateBps] {
				return empty, rcErr("targetBracketRateBps", errors.New("targetBracketRateBps must be one of 1000, 1200, 2200, 2400, 3200, 3500"))
			}
			if rc.MaxAnnualConversion != nil && rc.MaxAnnualConversion.Cents() < 0 {
				return empty, rcErr("maxAnnualConversion", errors.New("maxAnnualConversion must be nonnegative"))
			}
			if rc.AvoidIRMAATier < 0 || rc.AvoidIRMAATier > retirementStrategyMaxIRMAATier {
				return empty, rcErr("avoidIrmaaTier", fmt.Errorf("avoidIrmaaTier must be in [0, %d]", retirementStrategyMaxIRMAATier))
			}
			switch rc.ConversionTaxSource {
			case "", RetirementConversionTaxOutside, RetirementConversionTaxWithhold:
			default:
				return empty, rcErr("conversionTaxSource", errors.New("conversionTaxSource must be outside or withhold"))
			}
		}
	}

	// If horizon and Medicare config are known, also surface any missing priorMagi lookback years.
	if effMedicare != nil && firstYear > 0 && years > 0 {
		lastYear := firstYear + years - 1
		checkEnd := min(firstYear+1, lastYear)
		for y := firstYear; y <= checkEnd; y++ {
			if activeMedicareEnrolleeCount(effMedicare, y) == 0 {
				continue
			}
			lookbackYear := y - 2
			if _, ok := priorMagi[lookbackYear]; !ok {
				insufficient = append(insufficient, RetirementStrategyIssue{
					Code:    "missing_prior_magi",
					Pointer: "/priorMagi",
					Message: fmt.Sprintf("Supply priorMagi for income year %d to price %d Medicare IRMAA lookback.", lookbackYear, y),
				})
			}
		}
	}

	base := buildRetirementStrategyBaseResult(firstYear, years, baselineID, termRates)
	if len(unsupported) > 0 {
		base.Status = "unsupported"
		base.Issues = unsupported
		return base, nil
	}
	base.Status = "insufficient_input"
	base.Issues = insufficient
	return base, nil
}

func buildRetirementStrategyBaseResult(firstYear, years int, baselineID string, termRates RetirementStrategyTerminalRates) RetirementStrategyResult {
	statutoryYears := make([]int, 0, 1)
	projectedYears := make([]int, 0, years)
	if firstYear > 0 && years > 0 {
		for i := 0; i < years; i++ {
			y := firstYear + i
			if y == retirementStrategyMinYear {
				statutoryYears = append(statutoryYears, y)
			} else {
				projectedYears = append(projectedYears, y)
			}
		}
	}
	return RetirementStrategyResult{
		RulesVersion:       specialist.TaxRulesInfo().RulesVersion,
		FirstCalendarYear:  firstYear,
		Years:              years,
		BaselineStrategyID: baselineID,
		StatutoryTaxYears:  statutoryYears,
		ProjectedTaxYears:  projectedYears,
		TerminalTaxRates:   termRates,
		Exclusions:         slices.Clone(retirementStrategyExclusions),
		Issues:             []RetirementStrategyIssue{},
		Strategies:         []RetirementStrategyOutcome{},
	}
}

func remapRetirementScenarioError(err error) error {
	if err == nil {
		return nil
	}
	if ptr, ok := contractjson.Pointer(err); ok && (ptr == "/household" || strings.HasPrefix(ptr, "/household/")) {
		return contractjson.At("scenario", errors.New(err.Error()))
	}
	return err
}

func retirementRateToBps(rate float64) (int, error) {
	if math.IsNaN(rate) || math.IsInf(rate, 0) {
		return 0, errors.New("rate must be finite")
	}
	scaled := math.Round(rate * 10000)
	if scaled < math.MinInt32 || scaled > math.MaxInt32 {
		return 0, errors.New("rate out of integer basis-point range")
	}
	return int(scaled), nil
}

func parseRetirementYearMonth(s string) (int, int, bool) {
	s = strings.TrimSpace(s)
	if len(s) != 7 || s[4] != '-' {
		return 0, 0, false
	}
	y, err1 := strconv.Atoi(s[:4])
	m, err2 := strconv.Atoi(s[5:7])
	if err1 != nil || err2 != nil || y < retirementStrategyMinBirthYear || y > retirementStrategyMaxYear || m < 1 || m > 12 {
		return 0, 0, false
	}
	return y, m, true
}

func mulCentsInt64(a, b int64) (int64, error) {
	p := new(big.Int).Mul(big.NewInt(a), big.NewInt(b))
	if !p.IsInt64() {
		return 0, errors.New("integer cent multiplication overflow")
	}
	return p.Int64(), nil
}

func roundDivBigHalfAwayFromZero(num, den *big.Int) int64 {
	if den.Sign() == 0 {
		return 0
	}
	neg := (num.Sign() < 0) != (den.Sign() < 0)
	absNum := new(big.Int).Abs(num)
	absDen := new(big.Int).Abs(den)
	q, r := new(big.Int).QuoRem(absNum, absDen, new(big.Int))
	twiceR := new(big.Int).Lsh(r, 1)
	if twiceR.Cmp(absDen) >= 0 {
		q.Add(q, big.NewInt(1))
	}
	if neg {
		q.Neg(q)
	}
	return q.Int64()
}
