package planning

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math"
	"math/big"
	"slices"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/budget"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
)

const (
	// ReductionBasis values on JobLossRunwayDiagnostic.ReductionBasis.
	runwayReductionBasisExplicit                = "explicit_reduced_spend"
	runwayReductionBasisDiscretionaryCategories = "discretionary_categories"
	runwayReductionBasisUniformCut              = "uniform_discretionary_cut"
)

// assessHouseholdJobLossRunway evaluates liquid deposit cash emergency runway
// under baseline and reduced-discretionary monthly spending plus active
// employer-sponsored policies that lapse on job loss, inside a single read-only
// transaction as of asOf.
func assessHouseholdJobLossRunway(
	tx household.Reader,
	asOf string,
	req AssessHouseholdRiskRequest,
	activePolicies []InsurancePolicy,
	currencyReport HouseholdCurrencyReport,
) (JobLossRunwayDiagnostic, []RiskDiagnostic, error) {
	if err := validateInsurancePolicyCivilDate("asOf", asOf); err != nil {
		return JobLossRunwayDiagnostic{}, nil, contractjson.At("asOf", err)
	}
	budgetPlan, err := budget.Records(context.Background(), tx)
	if err != nil {
		return JobLossRunwayDiagnostic{}, nil, err
	}
	return assessHouseholdJobLossRunwayPlan(asOf, req, activePolicies, currencyReport, budgetPlan)
}

func assessHouseholdJobLossRunwayPlan(
	asOf string,
	req AssessHouseholdRiskRequest,
	activePolicies []InsurancePolicy,
	currencyReport HouseholdCurrencyReport,
	budgetPlan budget.Plan,
) (JobLossRunwayDiagnostic, []RiskDiagnostic, error) {
	if err := validateInsurancePolicyCivilDate("asOf", asOf); err != nil {
		return JobLossRunwayDiagnostic{}, nil, contractjson.At("asOf", err)
	}
	if req.AsOf == "" {
		req.AsOf = asOf
	}
	canon, err := req.Canonical()
	if err != nil {
		return JobLossRunwayDiagnostic{}, nil, err
	}
	if canon.LiquidCashOverrideUSD == nil && currencyReport.Currency != "" && currencyReport.Currency != "USD" {
		return JobLossRunwayDiagnostic{}, nil, fmt.Errorf("job-loss runway diagnostic requires a USD currency report, got %q", currencyReport.Currency)
	}

	targetMonths := canon.effectiveTargetRunwayMonths()
	diags := make([]RiskDiagnostic, 0)

	// 1. Identify active employer-sponsored policies that lapse on job loss and
	// audit active portable policies with unlinked positive annual premiums.
	lapsedPolicies := make([]LapsedEmployerPolicy, 0)
	var (
		lapsedLifeCents       int64
		lapsedDisabilityCents int64
	)
	for _, p := range activePolicies {
		if isInsurancePolicyExpired(p, asOf) {
			continue
		}
		if p.EmployerSponsored {
			lapsedPolicies = append(lapsedPolicies, LapsedEmployerPolicy{
				PolicyID:          p.ID,
				Kind:              p.Kind,
				Carrier:           p.Carrier,
				InsuredEntityID:   p.InsuredEntityID,
				CoverageAmountUSD: p.CoverageAmount,
			})
			switch p.Kind {
			case InsurancePolicyTermLife, InsurancePolicyPermLife:
				lapsedLifeCents, err = checkedAdd64(lapsedLifeCents, p.CoverageAmount.Cents())
				if err != nil {
					return JobLossRunwayDiagnostic{}, nil, err
				}
			case InsurancePolicyDisability:
				lapsedDisabilityCents, err = checkedAdd64(lapsedDisabilityCents, p.CoverageAmount.Cents())
				if err != nil {
					return JobLossRunwayDiagnostic{}, nil, err
				}
			}
			continue
		}
		if p.LinkedExpenseID == "" && p.AnnualPremium.Cents() > 0 {
			diags = append(diags, RiskDiagnostic{
				Domain:     RiskDomainRunway,
				Severity:   RiskSeverityInfo,
				Code:       "unlinked_policy_premiums",
				SubjectRef: "policy:" + p.ID,
				Message:    fmt.Sprintf("active portable policy %q has %s/yr annual premium not linked to a recurring budget expense", p.ID, p.AnnualPremium.String()),
			})
		}
	}
	slices.SortFunc(lapsedPolicies, func(a, b LapsedEmployerPolicy) int {
		return cmp.Compare(a.PolicyID, b.PolicyID)
	})

	// 2. Resolve liquid deposit cash (strictly excluding volatile brokerage,
	// retirement, other assets, loans, and credit card registers).
	var (
		liquidCashCents int64
		liquidCashKnown bool
	)
	if canon.LiquidCashOverrideUSD != nil {
		liquidCashCents = canon.LiquidCashOverrideUSD.Cents()
		liquidCashKnown = true
	} else {
		var missingReason string
		liquidCashCents, liquidCashKnown, missingReason, err = resolveRiskLiquidDepositCash(currencyReport, budgetPlan)
		if err != nil {
			return JobLossRunwayDiagnostic{}, nil, err
		}
		if !liquidCashKnown {
			diags = append(diags, RiskDiagnostic{
				Domain:     RiskDomainRunway,
				Severity:   RiskSeverityWarning,
				Code:       "missing_liquid_cash",
				SubjectRef: "household",
				Message:    fmt.Sprintf("liquid deposit cash is unavailable as of %s (%s)", asOf, missingReason),
			})
		}
	}

	// 3. Resolve baseline monthly spend (never double-counting linked
	// InsurancePolicy.annualPremium) and reduced discretionary monthly spend.
	var (
		baselineMonthlyCents int64
		baselineSpendKnown   bool
		reducedMonthlyCents  int64
		reductionBasis       string
	)

	if canon.BaselineMonthlySpendUSD != nil {
		baselineMonthlyCents = canon.BaselineMonthlySpendUSD.Cents()
		baselineSpendKnown = true
		if canon.ReducedMonthlySpendUSD != nil {
			reductionBasis = runwayReductionBasisExplicit
			reducedMonthlyCents = canon.ReducedMonthlySpendUSD.Cents()
		} else {
			reductionBasis = runwayReductionBasisUniformCut
			reducedMonthlyCents, err = scaleByBps(baselineMonthlyCents, 10000-canon.effectiveDiscretionaryReductionBps())
			if err != nil {
				return JobLossRunwayDiagnostic{}, nil, err
			}
		}
	} else {
		discSet := make(map[string]bool, len(canon.DiscretionaryCategories))
		for _, cat := range canon.DiscretionaryCategories {
			discSet[cat] = true
		}
		var (
			sumAnnualizedCents int64
			nonDiscAnnualCents int64
			discAnnualCents    int64
			recurringCount     int
		)
		for _, entry := range budgetPlan.Entries {
			if entry.Kind != "expense" {
				continue
			}
			if entry.Start > asOf || (entry.End != "" && entry.End < asOf) {
				continue
			}
			annualized, ok, err := annualizeRiskRecurringExpenseCents(entry.Amount, entry.Frequency)
			if err != nil {
				return JobLossRunwayDiagnostic{}, nil, err
			}
			if !ok {
				continue
			}
			sumAnnualizedCents, err = checkedAdd64(sumAnnualizedCents, annualized)
			if err != nil {
				return JobLossRunwayDiagnostic{}, nil, err
			}
			if discSet[entry.Category] {
				discAnnualCents, err = checkedAdd64(discAnnualCents, annualized)
				if err != nil {
					return JobLossRunwayDiagnostic{}, nil, err
				}
			} else {
				nonDiscAnnualCents, err = checkedAdd64(nonDiscAnnualCents, annualized)
				if err != nil {
					return JobLossRunwayDiagnostic{}, nil, err
				}
			}
			recurringCount++
		}
		if recurringCount > 0 {
			monthly, err := roundHalfAwayFromZero(big.NewInt(sumAnnualizedCents), big.NewInt(12))
			if err != nil {
				return JobLossRunwayDiagnostic{}, nil, err
			}
			if monthly > 0 {
				baselineMonthlyCents = monthly
				baselineSpendKnown = true
			}
		}

		if baselineSpendKnown {
			switch {
			case canon.ReducedMonthlySpendUSD != nil:
				reductionBasis = runwayReductionBasisExplicit
				reducedMonthlyCents = canon.ReducedMonthlySpendUSD.Cents()
			case len(canon.DiscretionaryCategories) > 0:
				reductionBasis = runwayReductionBasisDiscretionaryCategories
				keepBps := int64(10000 - canon.effectiveDiscretionaryCutBps())
				// Exact sum-then-divide across annualized entries in one rounding step.
				nonDiscTerm := new(big.Int).Mul(big.NewInt(nonDiscAnnualCents), big.NewInt(10000))
				discTerm := new(big.Int).Mul(big.NewInt(discAnnualCents), big.NewInt(keepBps))
				reducedNum := new(big.Int).Add(nonDiscTerm, discTerm)
				reducedMonthlyCents, err = roundHalfAwayFromZero(reducedNum, big.NewInt(120000))
				if err != nil {
					return JobLossRunwayDiagnostic{}, nil, err
				}
			default:
				reductionBasis = runwayReductionBasisUniformCut
				reducedMonthlyCents, err = scaleByBps(baselineMonthlyCents, 10000-canon.effectiveDiscretionaryReductionBps())
				if err != nil {
					return JobLossRunwayDiagnostic{}, nil, err
				}
			}
		}
	}

	if !baselineSpendKnown {
		diags = append(diags, RiskDiagnostic{
			Domain:     RiskDomainRunway,
			Severity:   RiskSeverityWarning,
			Code:       "missing_monthly_spending",
			SubjectRef: "household",
			Message:    fmt.Sprintf("no baselineMonthlySpendUsd or active recurring budget expense entries exist as of %s to compute emergency runway", asOf),
		})
	}

	out := JobLossRunwayDiagnostic{
		TargetRunwayMonths:                       targetMonths,
		LapsedEmployerSponsoredPolicies:          lapsedPolicies,
		LapsedEmployerLifeCoverageUSD:            USDFromCents(lapsedLifeCents),
		LapsedEmployerDisabilityAnnualBenefitUSD: USDFromCents(lapsedDisabilityCents),
		Diagnostics:                              []RiskDiagnostic{},
	}

	if liquidCashKnown {
		out.LiquidCashUSD = KnownBalance(USDFromCents(liquidCashCents))
	}

	if baselineSpendKnown {
		out.BaselineMonthlySpendUSD = KnownBalance(USDFromCents(baselineMonthlyCents))
		out.ReducedMonthlySpendUSD = KnownBalance(USDFromCents(reducedMonthlyCents))
		out.ReductionBasis = reductionBasis

		targetBaselineCents, err := checkedMul64(baselineMonthlyCents, int64(targetMonths))
		if err != nil {
			return JobLossRunwayDiagnostic{}, nil, err
		}
		out.TargetBaselineFundUSD = KnownBalance(USDFromCents(targetBaselineCents))

		if reducedMonthlyCents > 0 {
			targetReducedCents, err := checkedMul64(reducedMonthlyCents, int64(targetMonths))
			if err != nil {
				return JobLossRunwayDiagnostic{}, nil, err
			}
			out.TargetReducedFundUSD = KnownBalance(USDFromCents(targetReducedCents))
		} else {
			diags = append(diags, RiskDiagnostic{
				Domain:     RiskDomainRunway,
				Severity:   RiskSeverityWarning,
				Code:       "zero_reduced_monthly_spend",
				SubjectRef: "household",
				Message:    fmt.Sprintf("reduced discretionary monthly spending is $0.00 under %s; reduced runway months cannot be computed", reductionBasis),
			})
		}
	}

	if !liquidCashKnown || !baselineSpendKnown {
		out.Status = RiskStatusInsufficientInput
	} else {
		out.Status = RiskStatusReady

		baseMetrics, err := computeRunwayMetrics(liquidCashCents, baselineMonthlyCents, targetMonths)
		if err != nil {
			return JobLossRunwayDiagnostic{}, nil, err
		}
		out.BaselineFullMonths = &baseMetrics.fullMonths
		out.BaselineRunwayMonthsHundredths = &baseMetrics.hundredths
		out.TargetBaselineFundUSD = KnownBalance(USDFromCents(baseMetrics.targetFundCents))
		out.BaselineShortfallUSD = KnownBalance(USDFromCents(baseMetrics.shortfallCents))
		out.MeetsBaselineTarget = &baseMetrics.meetsTarget

		if baseMetrics.shortfallCents > 0 {
			diags = append(diags, RiskDiagnostic{
				Domain:     RiskDomainRunway,
				Severity:   RiskSeverityAction,
				Code:       "emergency_runway_shortfall",
				SubjectRef: "household",
				Message: fmt.Sprintf(
					"liquid deposit cash (%s) is %s short of the %d-month baseline emergency fund target (%s); %d full baseline months covered",
					USDFromCents(liquidCashCents).String(),
					USDFromCents(baseMetrics.shortfallCents).String(),
					targetMonths,
					USDFromCents(baseMetrics.targetFundCents).String(),
					baseMetrics.fullMonths,
				),
			})
		}

		if reducedMonthlyCents > 0 {
			redMetrics, err := computeRunwayMetrics(liquidCashCents, reducedMonthlyCents, targetMonths)
			if err != nil {
				return JobLossRunwayDiagnostic{}, nil, err
			}
			out.ReducedFullMonths = &redMetrics.fullMonths
			out.ReducedRunwayMonthsHundredths = &redMetrics.hundredths
			out.TargetReducedFundUSD = KnownBalance(USDFromCents(redMetrics.targetFundCents))
			out.ReducedShortfallUSD = KnownBalance(USDFromCents(redMetrics.shortfallCents))
			out.MeetsReducedTarget = &redMetrics.meetsTarget
		}
	}

	sortRiskDiagnostics(diags)
	out.Diagnostics = slices.Clone(diags)
	if out.Diagnostics == nil {
		out.Diagnostics = []RiskDiagnostic{}
	}
	return out, diags, nil
}

type runwayMetrics struct {
	fullMonths      int
	hundredths      int
	targetFundCents int64
	shortfallCents  int64
	meetsTarget     bool
}

func computeRunwayMetrics(liquidCashCents, monthlySpendCents int64, targetMonths int) (runwayMetrics, error) {
	if monthlySpendCents <= 0 {
		return runwayMetrics{}, contractjson.Invalid(errors.New("monthly spend must be positive"))
	}
	targetFundCents, err := checkedMul64(monthlySpendCents, int64(targetMonths))
	if err != nil {
		return runwayMetrics{}, err
	}
	shortfallCents, err := checkedPositiveGapCents(targetFundCents, liquidCashCents)
	if err != nil {
		return runwayMetrics{}, err
	}
	var (
		fullMonths int
		hundredths int
	)
	if liquidCashCents > 0 {
		full64 := liquidCashCents / monthlySpendCents
		if full64 > int64(math.MaxInt) {
			return runwayMetrics{}, contractjson.Invalid(errors.New("runway months exceeds platform integer range"))
		}
		fullMonths = int(full64)

		num := new(big.Int).Mul(big.NewInt(liquidCashCents), big.NewInt(100))
		h64, err := roundHalfAwayFromZero(num, big.NewInt(monthlySpendCents))
		if err != nil {
			return runwayMetrics{}, err
		}
		if h64 > int64(math.MaxInt) {
			return runwayMetrics{}, contractjson.Invalid(errors.New("runway hundredths exceeds platform integer range"))
		}
		hundredths = int(h64)
	}
	return runwayMetrics{
		fullMonths:      fullMonths,
		hundredths:      hundredths,
		targetFundCents: targetFundCents,
		shortfallCents:  shortfallCents,
		// Strictly exact-cent evaluation; never derived from rounded hundredths.
		meetsTarget: shortfallCents == 0,
	}, nil
}

func resolveRiskLiquidDepositCash(
	currencyReport HouseholdCurrencyReport,
	budgetPlan budget.Plan,
) (totalCents int64, known bool, missingReason string, err error) {
	cards := make(map[string]bool)
	for _, r := range budgetPlan.BankPostings {
		if r.CreditCard {
			cards[r.Destination] = true
		}
	}

	var (
		liquidCount int
		unknownRef  string
		unknownWhy  string
	)
	for _, acct := range currencyReport.Accounts {
		switch acct.Source {
		case "budget-opening", "native-budget", "transfer-in-transit":
		case "bank-register":
			if cards[acct.ID] {
				continue
			}
		default:
			continue
		}
		liquidCount++
		if acct.Reported.Value == nil {
			if unknownRef == "" {
				unknownRef = acct.Source + ":" + acct.ID
				unknownWhy = acct.Reported.Reason
				if unknownWhy == "" {
					unknownWhy = "unknown-value"
				}
			}
			continue
		}
		minor, err := acct.Reported.Value.minor()
		if err != nil {
			return 0, false, "", err
		}
		totalCents, err = checkedAdd64(totalCents, minor)
		if err != nil {
			return 0, false, "", err
		}
	}
	if liquidCount == 0 {
		return 0, false, "no liquid deposit cash accounts observed", nil
	}
	if unknownRef != "" {
		return 0, false, fmt.Sprintf("%s is unavailable (%s)", unknownRef, unknownWhy), nil
	}
	return totalCents, true, "", nil
}

func annualizeRiskRecurringExpenseCents(amountCents int64, freq string) (int64, bool, error) {
	var mult int64
	switch Frequency(freq) {
	case Weekly:
		mult = 52
	case Monthly:
		mult = 12
	case Quarterly:
		mult = 4
	case Annual:
		mult = 1
	default:
		return 0, false, nil
	}
	annualized, err := checkedMul64(amountCents, mult)
	if err != nil {
		return 0, false, err
	}
	return annualized, true, nil
}
