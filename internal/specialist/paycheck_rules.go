package specialist

import (
	"fmt"
)

// Canonical IRC §6654 safe-harbor binding methods and statutory constants.
const (
	SafeHarborMethodBelow1000     = "below_1000_threshold"
	SafeHarborMethodCurrentYear90 = "current_year_90"
	SafeHarborMethodPriorYear100  = "prior_year_100"
	SafeHarborMethodPriorYear110  = "prior_year_110"

	// SafeHarborBelowThresholdCents is the IRC §6654(e)(1) $1,000.00 threshold
	// tested strictly against tax minus Section 31 withholding (Form 2210 Part I).
	SafeHarborBelowThresholdCents int64 = 100000
	// SafeHarborBelowMaxGapCents is $999.99, the maximum Section 31 gap that
	// satisfies IRC §6654(e)(1) (< $1,000.00).
	SafeHarborBelowMaxGapCents int64 = 99999

	// IRC §6654(d)(1)(C)(i) prior-year AGI thresholds for the 110% safe harbor.
	SafeHarborHighIncomeThresholdMFSCents   int64 = 7500000
	SafeHarborHighIncomeThresholdOtherCents int64 = 15000000

	// IRC §6654(d)(1)(B) & (C)(i) required annual payment basis points.
	SafeHarborCurrentYearRateBps         = 9000
	SafeHarborPriorYearBaseRateBps       = 10000
	SafeHarborPriorYearHighIncomeRateBps = 11000
)

// PaycheckLimits2026 holds the resolved 2026 statutory paycheck, 401(k), HSA,
// and Additional Medicare Tax parameters in exact integer cents and basis points.
type PaycheckLimits2026 struct {
	RulesVersion string
	TaxYear      int

	// 401(k) elective deferral, catch-up, §603 Roth catch-up, §401(a)(17), and §415(c) limits.
	ElectiveDeferral401kCents               int64
	Catchup401k50PlusCents                  int64
	SuperCatchup401k60To63Cents             int64
	RothCatchupFICAWageThresholdCents       int64
	QualifiedPlanCompensationLimitCents     int64
	DefinedContributionAnnualAdditionsCents int64

	// HSA contribution and age-55+ catch-up limits (IRS Rev. Proc. 2025-19, IRC §223(b)(3)).
	HSASelfOnlyLimitCents int64
	HSAFamilyLimitCents   int64
	HSACatchup55PlusCents int64

	// Additional Medicare Tax (IRC §3101(b)(2) and §3102(f)(1)).
	AdditionalMedicareTaxRateBps                        int
	AdditionalMedicareThresholdSingleCents              int64
	AdditionalMedicareThresholdMFJCents                 int64
	AdditionalMedicareThresholdMFSCents                 int64
	AdditionalMedicareThresholdHOHCents                 int64
	EmployerAdditionalMedicareWithholdingThresholdCents int64
}

// AdditionalMedicareThresholdForStatusCents returns the IRC §3101(b)(2)
// Additional Medicare Tax threshold in cents for a canonical filing status.
func (l PaycheckLimits2026) AdditionalMedicareThresholdForStatusCents(filingStatus string) (int64, error) {
	qual, err := canonicalFilingQualifier(filingStatus)
	if err != nil {
		return 0, err
	}
	switch qual {
	case "single":
		return l.AdditionalMedicareThresholdSingleCents, nil
	case "mfj":
		return l.AdditionalMedicareThresholdMFJCents, nil
	case "mfs":
		return l.AdditionalMedicareThresholdMFSCents, nil
	case "hoh":
		return l.AdditionalMedicareThresholdHOHCents, nil
	default:
		return 0, fmt.Errorf("unsupported federal filing status %q", filingStatus)
	}
}

// ResolvePaycheckLimits2026 resolves all 2026 paycheck statutory limits from the
// embedded tax-rules-2026.json registry in exact integer cents and basis points.
func ResolvePaycheckLimits2026() (PaycheckLimits2026, error) {
	elective401k, err := taxFigureDollarsCents("elective_deferral_401k", retirementTaxBaseYear, "")
	if err != nil {
		return PaycheckLimits2026{}, err
	}
	catchup401k, err := taxFigureDollarsCents("catchup_401k", retirementTaxBaseYear, "")
	if err != nil {
		return PaycheckLimits2026{}, err
	}
	superCatchup401k, err := taxFigureDollarsCents("super_catchup_401k_60_63", retirementTaxBaseYear, "")
	if err != nil {
		return PaycheckLimits2026{}, err
	}
	rothCatchupThreshold, err := taxFigureDollarsCents("roth_catchup_fica_wage_threshold", retirementTaxBaseYear, "")
	if err != nil {
		return PaycheckLimits2026{}, err
	}
	qualifiedCompLimit, err := taxFigureDollarsCents("qualified_plan_compensation_limit", retirementTaxBaseYear, "")
	if err != nil {
		return PaycheckLimits2026{}, err
	}
	dcAnnualAdditions, err := taxFigureDollarsCents("defined_contribution_annual_additions", retirementTaxBaseYear, "")
	if err != nil {
		return PaycheckLimits2026{}, err
	}

	hsaSelfOnly, err := taxFigureDollarsCents("hsa_contribution_limit", retirementTaxBaseYear, "self_only")
	if err != nil {
		return PaycheckLimits2026{}, err
	}
	hsaFamily, err := taxFigureDollarsCents("hsa_contribution_limit", retirementTaxBaseYear, "family")
	if err != nil {
		return PaycheckLimits2026{}, err
	}
	hsaCatchup, err := taxFigureDollarsCents("hsa_catchup", retirementTaxBaseYear, "")
	if err != nil {
		return PaycheckLimits2026{}, err
	}

	addMedRateBps, err := taxFigurePercentBps("additional_medicare_tax_rate", retirementTaxBaseYear, "")
	if err != nil {
		return PaycheckLimits2026{}, err
	}
	addMedSingle, err := taxFigureDollarsCents("additional_medicare_tax_threshold", retirementTaxBaseYear, "single")
	if err != nil {
		return PaycheckLimits2026{}, err
	}
	addMedMFJ, err := taxFigureDollarsCents("additional_medicare_tax_threshold", retirementTaxBaseYear, "mfj")
	if err != nil {
		return PaycheckLimits2026{}, err
	}
	addMedMFS, err := taxFigureDollarsCents("additional_medicare_tax_threshold", retirementTaxBaseYear, "mfs")
	if err != nil {
		return PaycheckLimits2026{}, err
	}
	addMedHOH, err := taxFigureDollarsCents("additional_medicare_tax_threshold", retirementTaxBaseYear, "hoh")
	if err != nil {
		return PaycheckLimits2026{}, err
	}

	return PaycheckLimits2026{
		RulesVersion:                                        TaxRulesInfo().RulesVersion,
		TaxYear:                                             retirementTaxBaseYear,
		ElectiveDeferral401kCents:                           elective401k,
		Catchup401k50PlusCents:                              catchup401k,
		SuperCatchup401k60To63Cents:                         superCatchup401k,
		RothCatchupFICAWageThresholdCents:                   rothCatchupThreshold,
		QualifiedPlanCompensationLimitCents:                 qualifiedCompLimit,
		DefinedContributionAnnualAdditionsCents:             dcAnnualAdditions,
		HSASelfOnlyLimitCents:                               hsaSelfOnly,
		HSAFamilyLimitCents:                                 hsaFamily,
		HSACatchup55PlusCents:                               hsaCatchup,
		AdditionalMedicareTaxRateBps:                        addMedRateBps,
		AdditionalMedicareThresholdSingleCents:              addMedSingle,
		AdditionalMedicareThresholdMFJCents:                 addMedMFJ,
		AdditionalMedicareThresholdMFSCents:                 addMedMFS,
		AdditionalMedicareThresholdHOHCents:                 addMedHOH,
		EmployerAdditionalMedicareWithholdingThresholdCents: addMedSingle,
	}, nil
}

// AdditionalMedicareTaxCents computes household Additional Medicare Tax
// liability (0.9% over filing-status threshold, IRC §3101(b)(2)) in exact
// integer cents using half-away-from-zero rounding.
func AdditionalMedicareTaxCents(medicareWagesCents int64, filingStatus string) (int64, error) {
	if medicareWagesCents < 0 {
		return 0, fmt.Errorf("medicare wages must be nonnegative: %d", medicareWagesCents)
	}
	qual, err := canonicalFilingQualifier(filingStatus)
	if err != nil {
		return 0, err
	}
	thresholdCents, err := taxFigureDollarsCents("additional_medicare_tax_threshold", retirementTaxBaseYear, qual)
	if err != nil {
		return 0, err
	}
	rateBps, err := taxFigurePercentBps("additional_medicare_tax_rate", retirementTaxBaseYear, "")
	if err != nil {
		return 0, err
	}
	if medicareWagesCents <= thresholdCents {
		return 0, nil
	}
	excessCents, err := checkedSubInt64(medicareWagesCents, thresholdCents)
	if err != nil {
		return 0, err
	}
	return MulBpsHalfUp(excessCents, rateBps)
}

// EmployerAdditionalMedicareWithholdingCents computes a single employer's
// mandatory Additional Medicare Tax withholding (0.9% on Medicare wages over
// $200,000.00 regardless of filing status, IRC §3102(f)(1)) in exact integer cents.
func EmployerAdditionalMedicareWithholdingCents(employerMedicareWagesCents int64) (int64, error) {
	if employerMedicareWagesCents < 0 {
		return 0, fmt.Errorf("employer medicare wages must be nonnegative: %d", employerMedicareWagesCents)
	}
	thresholdCents, err := taxFigureDollarsCents("additional_medicare_tax_threshold", retirementTaxBaseYear, "single")
	if err != nil {
		return 0, err
	}
	rateBps, err := taxFigurePercentBps("additional_medicare_tax_rate", retirementTaxBaseYear, "")
	if err != nil {
		return 0, err
	}
	if employerMedicareWagesCents <= thresholdCents {
		return 0, nil
	}
	excessCents, err := checkedSubInt64(employerMedicareWagesCents, thresholdCents)
	if err != nil {
		return 0, err
	}
	return MulBpsHalfUp(excessCents, rateBps)
}

// SafeHarborInputCents holds the exact-cent inputs for IRC §6654 safe-harbor
// evaluation. ProjectedTotalWithholdingCents includes Section 31 withholding
// only (income, supplemental, and employer Additional Medicare withholding),
// excluding quarterly estimated tax payments per IRC §6654(e)(1).
type SafeHarborInputCents struct {
	FilingStatus                   string
	ProjectedTotalFederalTaxCents  int64
	ProjectedTotalWithholdingCents int64
	EstimatedTaxPaymentsMadeCents  int64
	PriorYearReturnFiled           bool
	PriorYearTotalTaxCents         int64
	PriorYearAGICents              int64
}

// SafeHarborResultCents captures the IRC §6654 safe-harbor targets, binding
// method, shortfall/surplus, and minimum extra Section 31 withholding needed.
type SafeHarborResultCents struct {
	SafeHarborMet                       bool
	BindingMethod                       string
	CurrentYear90TargetCents            int64
	HasPriorYearTarget                  bool
	PriorYearTargetCents                int64
	PriorYearHighIncomeThresholdCents   int64
	PriorYearPctBps                     int
	RequiredAnnualPaymentCents          int64
	TaxMinusWithholdingCents            int64
	SafeHarborShortfallCents            int64
	SafeHarborSurplusCents              int64
	ExtraWithholdingForSafeHarborCents  int64
	ExtraWithholdingForZeroBalanceCents int64
}

// EvaluateSafeHarborCents evaluates IRC §6654 federal estimated-tax safe harbor
// in exact integer cents, implementing:
//   - IRC §6654(e)(1) < $1,000.00 exception tested strictly on Section 31
//     withholding (excluding quarterly estimated tax payments);
//   - IRC §6654(d)(1)(B) & (C)(i) 90% current-year vs 100%/110% prior-year
//     required annual payment (with $75,000.00 MFS vs $150,000.00 other high-income
//     threshold); and
//   - minimum extra Section 31 withholding min(gapToRequired, gapToBelow1000)
//     to eliminate underpayment penalty risk.
func EvaluateSafeHarborCents(in SafeHarborInputCents) (SafeHarborResultCents, error) {
	if _, err := canonicalFilingQualifier(in.FilingStatus); err != nil {
		return SafeHarborResultCents{}, err
	}
	if in.ProjectedTotalFederalTaxCents < 0 {
		return SafeHarborResultCents{}, fmt.Errorf("projected total federal tax must be nonnegative: %d", in.ProjectedTotalFederalTaxCents)
	}
	if in.ProjectedTotalWithholdingCents < 0 {
		return SafeHarborResultCents{}, fmt.Errorf("projected total withholding must be nonnegative: %d", in.ProjectedTotalWithholdingCents)
	}
	if in.EstimatedTaxPaymentsMadeCents < 0 {
		return SafeHarborResultCents{}, fmt.Errorf("estimated tax payments made must be nonnegative: %d", in.EstimatedTaxPaymentsMadeCents)
	}
	if in.PriorYearReturnFiled {
		if in.PriorYearTotalTaxCents < 0 {
			return SafeHarborResultCents{}, fmt.Errorf("prior year total tax must be nonnegative: %d", in.PriorYearTotalTaxCents)
		}
		if in.PriorYearAGICents < 0 {
			return SafeHarborResultCents{}, fmt.Errorf("prior year AGI must be nonnegative: %d", in.PriorYearAGICents)
		}
	}

	currentYear90, err := MulBpsHalfUp(in.ProjectedTotalFederalTaxCents, SafeHarborCurrentYearRateBps)
	if err != nil {
		return SafeHarborResultCents{}, fmt.Errorf("compute 90%% current-year safe harbor: %w", err)
	}
	taxMinusWithholding, err := checkedSubInt64(in.ProjectedTotalFederalTaxCents, in.ProjectedTotalWithholdingCents)
	if err != nil {
		return SafeHarborResultCents{}, fmt.Errorf("compute tax minus withholding: %w", err)
	}
	totalPayments, err := checkedAddInt64(in.ProjectedTotalWithholdingCents, in.EstimatedTaxPaymentsMadeCents)
	if err != nil {
		return SafeHarborResultCents{}, fmt.Errorf("compute total payments: %w", err)
	}
	balanceDue, err := checkedSubInt64(in.ProjectedTotalFederalTaxCents, totalPayments)
	if err != nil {
		return SafeHarborResultCents{}, fmt.Errorf("compute projected balance due: %w", err)
	}
	extraForZeroBalance := int64(0)
	if balanceDue > 0 {
		extraForZeroBalance = balanceDue
	}

	res := SafeHarborResultCents{
		CurrentYear90TargetCents:            currentYear90,
		TaxMinusWithholdingCents:            taxMinusWithholding,
		ExtraWithholdingForZeroBalanceCents: extraForZeroBalance,
	}

	requiredAnnualPayment := currentYear90
	requiredMethod := SafeHarborMethodCurrentYear90

	if in.PriorYearReturnFiled {
		highIncomeThreshold := SafeHarborHighIncomeThresholdOtherCents
		if in.FilingStatus == "married_separate" {
			highIncomeThreshold = SafeHarborHighIncomeThresholdMFSCents
		}
		priorPctBps := SafeHarborPriorYearBaseRateBps
		if in.PriorYearAGICents > highIncomeThreshold {
			priorPctBps = SafeHarborPriorYearHighIncomeRateBps
		}
		priorTarget, err := MulBpsHalfUp(in.PriorYearTotalTaxCents, priorPctBps)
		if err != nil {
			return SafeHarborResultCents{}, fmt.Errorf("compute prior-year safe harbor target: %w", err)
		}
		res.HasPriorYearTarget = true
		res.PriorYearTargetCents = priorTarget
		res.PriorYearHighIncomeThresholdCents = highIncomeThreshold
		res.PriorYearPctBps = priorPctBps

		if priorTarget < requiredAnnualPayment {
			requiredAnnualPayment = priorTarget
			if priorPctBps == SafeHarborPriorYearHighIncomeRateBps {
				requiredMethod = SafeHarborMethodPriorYear110
			} else {
				requiredMethod = SafeHarborMethodPriorYear100
			}
		}
	}
	res.RequiredAnnualPaymentCents = requiredAnnualPayment

	// IRC §6654(e)(1): strictly less than $1,000.00 after Section 31 withholding only.
	below1000Met := taxMinusWithholding < SafeHarborBelowThresholdCents
	requiredMet := totalPayments >= requiredAnnualPayment

	if below1000Met || requiredMet {
		res.SafeHarborMet = true
		switch {
		case requiredMet && !below1000Met:
			surplus, err := checkedSubInt64(totalPayments, requiredAnnualPayment)
			if err != nil {
				return SafeHarborResultCents{}, err
			}
			res.BindingMethod = requiredMethod
			res.SafeHarborSurplusCents = surplus
		case below1000Met && !requiredMet:
			surplus, err := checkedSubInt64(SafeHarborBelowMaxGapCents, taxMinusWithholding)
			if err != nil {
				return SafeHarborResultCents{}, err
			}
			res.BindingMethod = SafeHarborMethodBelow1000
			res.SafeHarborSurplusCents = surplus
		default:
			requiredSurplus, err := checkedSubInt64(totalPayments, requiredAnnualPayment)
			if err != nil {
				return SafeHarborResultCents{}, err
			}
			below1000Surplus, err := checkedSubInt64(SafeHarborBelowMaxGapCents, taxMinusWithholding)
			if err != nil {
				return SafeHarborResultCents{}, err
			}
			if below1000Surplus > requiredSurplus {
				res.BindingMethod = SafeHarborMethodBelow1000
				res.SafeHarborSurplusCents = below1000Surplus
			} else {
				res.BindingMethod = requiredMethod
				res.SafeHarborSurplusCents = requiredSurplus
			}
		}
		return res, nil
	}

	gapToRequired, err := checkedSubInt64(requiredAnnualPayment, totalPayments)
	if err != nil {
		return SafeHarborResultCents{}, err
	}
	gapToBelow1000, err := checkedSubInt64(taxMinusWithholding, SafeHarborBelowMaxGapCents)
	if err != nil {
		return SafeHarborResultCents{}, err
	}

	if gapToBelow1000 < gapToRequired {
		res.BindingMethod = SafeHarborMethodBelow1000
		res.SafeHarborShortfallCents = gapToBelow1000
		res.ExtraWithholdingForSafeHarborCents = gapToBelow1000
	} else {
		res.BindingMethod = requiredMethod
		res.SafeHarborShortfallCents = gapToRequired
		res.ExtraWithholdingForSafeHarborCents = gapToRequired
	}
	return res, nil
}
