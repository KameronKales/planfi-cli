package planning

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/specialist"
)

// CheckPaycheckPace evaluates a U.S. W-2 household's mid-year federal tax
// withholding drift, IRC §6654 safe harbor, Form W-4 Step 4(c) per-paycheck
// adjustments, 401(k) §402(g)/§414(v)/§603 pacing and employer match
// forfeiture, and IRC §223/Form 8889 HSA pacing in exact integer cents.
//
// When req.RequiredTaxTreatments declares any out-of-scope tax regime,
// CheckPaycheckPace fails closed with Status == "unsupported", exact RFC 6901
// pointers in UnsupportedElections, and nil numeric summaries.
func CheckPaycheckPace(ctx context.Context, req PaycheckPaceRequest) (PaycheckPaceResult, error) {
	var empty PaycheckPaceResult
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return empty, err
		}
	}
	if req.UseTaxYearPosition {
		return empty, contractjson.At("useTaxYearPosition", errors.New("useTaxYearPosition requires a Household; use (*Household).CheckPaycheckPace"))
	}
	return checkPaycheckPaceCore(ctx, req, nil)
}

func checkPaycheckPaceCore(ctx context.Context, req PaycheckPaceRequest, extraWarnings []PaycheckWarning) (PaycheckPaceResult, error) {
	var empty PaycheckPaceResult
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return empty, err
		}
	}

	limits, err := specialist.ResolvePaycheckLimits2026()
	if err != nil {
		return empty, fmt.Errorf("resolve 2026 paycheck limits: %w", err)
	}

	taxYear, err := validatePaycheckPaceRequest(req, limits)
	if err != nil {
		return empty, err
	}

	if res, unsupported := evaluatePaycheckPaceUnsupported(req, taxYear, limits.RulesVersion); unsupported {
		return res, nil
	}

	taxRules, err := specialist.ResolveTaxRulesYear(taxYear, req.FilingStatus, 0)
	if err != nil {
		return empty, fmt.Errorf("resolve %d federal tax rules: %w", taxYear, err)
	}

	hsaEval, err := evaluatePaycheckHSA(req, limits)
	if err != nil {
		return empty, err
	}

	warnings := make([]PaycheckWarning, 0, len(hsaEval.warnings)+len(req.Earners)+len(extraWarnings))
	warnings = append(warnings, hsaEval.warnings...)
	warnings = append(warnings, extraWarnings...)

	earnerResults := make([]PaycheckEarnerResult, len(req.Earners))
	earnerGrossCents := make([]int64, len(req.Earners))

	var (
		totalGrossW2     int64
		totalTaxableW2   int64
		totalMedicareW2  int64
		totalIncomeTaxWH int64
		totalAddMedWH    int64
		eligibleSeniors  int
	)

	if req.SpouseAge != nil && *req.SpouseAge >= 65 {
		eligibleSeniors++
	}

	for i, earner := range req.Earners {
		if earner.Age >= 65 {
			eligibleSeniors++
		}

		var (
			k401Res               *Paycheck401kResult
			taxExcludedPreTax401k int64
		)
		if earner.K401 != nil {
			k401Eval, err := evaluatePaycheck401k(earner, limits)
			if err != nil {
				return empty, fmt.Errorf("evaluate 401(k) for earner %q: %w", earner.ID, err)
			}
			resCopy := k401Eval.result
			k401Res = &resCopy
			taxExcludedPreTax401k = k401Eval.taxExcludedPreTaxCents
			warnings = append(warnings, k401Eval.warnings...)
		} else if earner.PriorEmployer != nil && (earner.PriorEmployer.YTDPreTax401k.Cents() > 0 || earner.PriorEmployer.YTDRoth401k.Cents() > 0) {
			baseLimit, catchupLimit := paycheck401kLimitsForAge(earner.Age, limits)
			totalLimit, ok := addCheckedInt64(baseLimit, catchupLimit)
			if !ok {
				return empty, errors.New("401(k) elective limit overflows int64 cents")
			}
			priorPreTax := earner.PriorEmployer.YTDPreTax401k.Cents()
			priorRoth := earner.PriorEmployer.YTDRoth401k.Cents()
			priorCombined, ok := addCheckedInt64(priorPreTax, priorRoth)
			if !ok {
				return empty, errors.New("prior-employer 401(k) YTD deferrals overflow int64 cents")
			}
			taxExcludedPreTax401k = min(priorPreTax, totalLimit)
			if priorCombined > totalLimit {
				excess := priorCombined - totalLimit
				warnings = append(warnings, PaycheckWarning{
					Code:     PaycheckWarningProjected402gExcessDeferral,
					Severity: PaycheckWarningSeverityHigh,
					EarnerID: earner.ID,
					Message:  fmt.Sprintf("Projected combined 401(k) deferrals ($%s) exceed the $%s IRC §402(g)/§414(v) limit by $%s.", USDFromCents(priorCombined).String(), USDFromCents(totalLimit).String(), USDFromCents(excess).String()),
				})
			}
		}

		var (
			hsaRes           *PaycheckHSAResult
			allowedEmpHSA    int64
			priorEmpAllowedH int64
			currEmpAllowedH  int64
		)
		if hsaEval.earnerResults[i] != nil {
			hsaRes = hsaEval.earnerResults[i]
			allowedEmpHSA = hsaRes.AllowedEmployeeDeduction.Cents()
			if earner.PriorEmployer != nil {
				priorEmpAllowedH = min(earner.PriorEmployer.YTDHSAEmployee.Cents(), allowedEmpHSA)
			}
			currEmpAllowedH = allowedEmpHSA - priorEmpAllowedH
		}

		// Current-employer projected gross wages: YTD gross + remaining regular
		// paychecks + expected supplemental pay (ytdSupplementalPay is already
		// part of ytdGross and is tracked for the $1M 37% supplemental tier).
		remGross, ok := mulCheckedInt64(int64(earner.RemainingPayPeriods), earner.GrossPerPaycheck.Cents())
		if !ok {
			return empty, errors.New("remaining gross wages overflow int64 cents")
		}
		currEmpRegGross, ok := addCheckedInt64(earner.YTDGross.Cents(), remGross)
		if !ok {
			return empty, errors.New("current-employer regular gross wages overflow int64 cents")
		}
		currEmpGross, ok := addCheckedInt64(currEmpRegGross, earner.ExpectedSupplementalPay.Cents())
		if !ok {
			return empty, errors.New("current-employer projected gross wages overflow int64 cents")
		}

		var (
			priorEmpGross  int64
			priorEmpSec125 int64
			priorEmpFedWH  int64
		)
		if earner.PriorEmployer != nil {
			priorEmpGross = earner.PriorEmployer.YTDGross.Cents()
			priorEmpSec125 = earner.PriorEmployer.YTDPreTaxSection125.Cents()
			priorEmpFedWH = earner.PriorEmployer.YTDFederalWithholding.Cents()
		}

		earnerGross, ok := addCheckedInt64(currEmpGross, priorEmpGross)
		if !ok {
			return empty, errors.New("earner projected gross wages overflow int64 cents")
		}
		earnerGrossCents[i] = earnerGross

		// Section 125 pre-tax deductions (health/dental/FSA premiums).
		remSec125, ok := mulCheckedInt64(int64(earner.RemainingPayPeriods), earner.PreTaxSection125PerPaycheck.Cents())
		if !ok {
			return empty, errors.New("remaining Section 125 deductions overflow int64 cents")
		}
		currEmpSec125, ok := addCheckedInt64(earner.YTDPreTaxSection125.Cents(), remSec125)
		if !ok {
			return empty, errors.New("current-employer Section 125 deductions overflow int64 cents")
		}
		totalSec125, ok := addCheckedInt64(currEmpSec125, priorEmpSec125)
		if !ok {
			return empty, errors.New("total Section 125 deductions overflow int64 cents")
		}

		// W-2 Medicare wages exclude Section 125 and allowable payroll HSA,
		// but do NOT exclude pre-tax 401(k) deferrals (IRC §3121(v)(1)(A)).
		medicareExcl, ok := addCheckedInt64(totalSec125, allowedEmpHSA)
		if !ok {
			return empty, errors.New("Medicare wage exclusions overflow int64 cents")
		}
		earnerMedicareWages := int64(0)
		if earnerGross > medicareExcl {
			earnerMedicareWages = earnerGross - medicareExcl
		}

		// W-2 federal taxable wages exclude allowable pre-tax 401(k), Section
		// 125, and allowable payroll HSA.
		taxableExcl, ok := addCheckedInt64(medicareExcl, taxExcludedPreTax401k)
		if !ok {
			return empty, errors.New("W-2 taxable wage exclusions overflow int64 cents")
		}
		earnerTaxableW2 := int64(0)
		if earnerGross > taxableExcl {
			earnerTaxableW2 = earnerGross - taxableExcl
		}

		// Supplemental withholding: explicit override or statutory 22%/37%.
		var suppWH int64
		if earner.ExpectedSupplementalWithholding != nil {
			suppWH = earner.ExpectedSupplementalWithholding.Cents()
		} else if earner.ExpectedSupplementalPay.Cents() > 0 {
			suppWH, err = taxRules.SupplementalWithholdingCents(
				earner.YTDSupplementalPay.Cents(),
				earner.ExpectedSupplementalPay.Cents(),
			)
			if err != nil {
				return empty, fmt.Errorf("compute supplemental withholding for earner %q: %w", earner.ID, err)
			}
		}

		// Regular + prior-employer + supplemental federal income tax withholding.
		remFedWH, ok := mulCheckedInt64(int64(earner.RemainingPayPeriods), earner.CurrentFederalWithholdingPerPaycheck.Cents())
		if !ok {
			return empty, errors.New("remaining federal withholding overflows int64 cents")
		}
		currEmpFedWH, ok := addCheckedInt64(earner.YTDFederalWithholding.Cents(), remFedWH)
		if !ok {
			return empty, errors.New("current-employer federal withholding overflows int64 cents")
		}
		earnerRegFedWH, ok := addCheckedInt64(currEmpFedWH, priorEmpFedWH)
		if !ok {
			return empty, errors.New("earner regular federal withholding overflows int64 cents")
		}
		earnerIncomeWH, ok := addCheckedInt64(earnerRegFedWH, suppWH)
		if !ok {
			return empty, errors.New("earner projected income tax withholding overflows int64 cents")
		}

		// Per-employer Additional Medicare Tax withholding (IRC §3102(f)(1):
		// 0.9% above $200,000 per employer regardless of filing status).
		currEmpMedExcl, ok := addCheckedInt64(currEmpSec125, currEmpAllowedH)
		if !ok {
			return empty, errors.New("current-employer Medicare wage exclusions overflow int64 cents")
		}
		currEmpMedicareWages := int64(0)
		if currEmpGross > currEmpMedExcl {
			currEmpMedicareWages = currEmpGross - currEmpMedExcl
		}
		currAddMedWH, err := specialist.EmployerAdditionalMedicareWithholdingCents(currEmpMedicareWages)
		if err != nil {
			return empty, fmt.Errorf("compute current-employer Additional Medicare withholding for earner %q: %w", earner.ID, err)
		}

		var priorAddMedWH int64
		if earner.PriorEmployer != nil {
			if earner.PriorEmployer.YTDAdditionalMedicareWithholding != nil {
				priorAddMedWH = earner.PriorEmployer.YTDAdditionalMedicareWithholding.Cents()
			} else {
				priorEmpMedExcl, ok := addCheckedInt64(priorEmpSec125, priorEmpAllowedH)
				if !ok {
					return empty, errors.New("prior-employer Medicare wage exclusions overflow int64 cents")
				}
				priorEmpMedicareWages := int64(0)
				if priorEmpGross > priorEmpMedExcl {
					priorEmpMedicareWages = priorEmpGross - priorEmpMedExcl
				}
				priorAddMedWH, err = specialist.EmployerAdditionalMedicareWithholdingCents(priorEmpMedicareWages)
				if err != nil {
					return empty, fmt.Errorf("compute prior-employer Additional Medicare withholding for earner %q: %w", earner.ID, err)
				}
			}
		}

		earnerAddMedWH, ok := addCheckedInt64(currAddMedWH, priorAddMedWH)
		if !ok {
			return empty, errors.New("earner Additional Medicare withholding overflows int64 cents")
		}

		earnerResults[i] = PaycheckEarnerResult{
			ID:                                     earner.ID,
			Age:                                    earner.Age,
			RemainingPayPeriods:                    earner.RemainingPayPeriods,
			ProjectedGrossWages:                    USDFromCents(earnerGross),
			ProjectedTaxableW2Wages:                USDFromCents(earnerTaxableW2),
			ProjectedMedicareWages:                 USDFromCents(earnerMedicareWages),
			ProjectedIncomeTaxWithholding:          USDFromCents(earnerIncomeWH),
			ProjectedSupplementalWithholding:       USDFromCents(suppWH),
			ProjectedAdditionalMedicareWithholding: USDFromCents(earnerAddMedWH),
			K401:                                   k401Res,
			HSA:                                    hsaRes,
		}

		if totalGrossW2, ok = addCheckedInt64(totalGrossW2, earnerGross); !ok {
			return empty, errors.New("household projected gross wages overflow int64 cents")
		}
		if totalTaxableW2, ok = addCheckedInt64(totalTaxableW2, earnerTaxableW2); !ok {
			return empty, errors.New("household projected taxable W-2 wages overflow int64 cents")
		}
		if totalMedicareW2, ok = addCheckedInt64(totalMedicareW2, earnerMedicareWages); !ok {
			return empty, errors.New("household projected Medicare wages overflow int64 cents")
		}
		if totalIncomeTaxWH, ok = addCheckedInt64(totalIncomeTaxWH, earnerIncomeWH); !ok {
			return empty, errors.New("household projected income tax withholding overflows int64 cents")
		}
		if totalAddMedWH, ok = addCheckedInt64(totalAddMedWH, earnerAddMedWH); !ok {
			return empty, errors.New("household projected Additional Medicare withholding overflows int64 cents")
		}
	}

	// Household AGI: signed W-2 taxable wages + other ordinary income + LTCG,
	// reduced by above-the-line deductions (IRC §62 / Form 1040 Line 11). Keep
	// nonnegative income/MAGI bases for specialist tax helpers that require them.
	grossOrdinary, ok := addCheckedInt64(totalTaxableW2, req.OtherOrdinaryIncome.Cents())
	if !ok {
		return empty, errors.New("household gross ordinary income overflows int64 cents")
	}
	aboveTheLine := req.AboveTheLineDeductions.Cents()
	ltcgGross := req.LongTermCapitalGains.Cents()

	totalGrossIncome, ok := addCheckedInt64(grossOrdinary, ltcgGross)
	if !ok {
		return empty, errors.New("household total gross income overflows int64 cents")
	}
	agi, ok := subCheckedInt64(totalGrossIncome, aboveTheLine)
	if !ok {
		return empty, errors.New("household AGI overflows int64 cents")
	}
	agiNonNeg := max(int64(0), agi)

	var adjOrdinary, adjLTCG int64
	if grossOrdinary > aboveTheLine {
		adjOrdinary = grossOrdinary - aboveTheLine
		adjLTCG = ltcgGross
	} else {
		remATL := aboveTheLine - grossOrdinary
		if ltcgGross > remATL {
			adjLTCG = ltcgGross - remATL
		}
	}

	// Deductions: SALT cap + itemized vs standard + aged + OBBBA senior + IRC §68.
	saltCap, err := taxRules.EffectiveSALTCapCents(agiNonNeg)
	if err != nil {
		return empty, fmt.Errorf("compute effective SALT cap: %w", err)
	}
	deductibleSALT := min(req.StateAndLocalTaxesPaid.Cents(), saltCap)
	grossItemized, ok := addCheckedInt64(deductibleSALT, req.OtherItemizedDeductions.Cents())
	if !ok {
		return empty, errors.New("gross itemized deductions overflow int64 cents")
	}
	dedRes, err := taxRules.DeductionWithSeniorAndItemizedCents(agiNonNeg, agiNonNeg, eligibleSeniors, grossItemized, 0)
	if err != nil {
		return empty, fmt.Errorf("compute federal deductions: %w", err)
	}

	ordTaxable, ltcgTaxable, err := taxRules.DeductionSplitCents(adjOrdinary, adjLTCG, dedRes.TotalDeductionCents)
	if err != nil {
		return empty, fmt.Errorf("split taxable income: %w", err)
	}

	// Ordinary income tax, stacked LTCG tax, NIIT, and Additional Medicare Tax.
	ordTax, err := taxRules.OrdinaryTaxCents(ordTaxable)
	if err != nil {
		return empty, fmt.Errorf("compute ordinary income tax: %w", err)
	}
	ltcgTax, err := taxRules.LTCGTaxCents(ordTaxable, ltcgTaxable)
	if err != nil {
		return empty, fmt.Errorf("compute LTCG tax: %w", err)
	}
	nii, ok := addCheckedInt64(ltcgGross, req.OtherNetInvestmentIncome.Cents())
	if !ok {
		return empty, errors.New("net investment income overflows int64 cents")
	}
	niitTax, err := taxRules.NIITTaxCents(agiNonNeg, nii)
	if err != nil {
		return empty, fmt.Errorf("compute NIIT: %w", err)
	}
	addMedTax, err := specialist.AdditionalMedicareTaxCents(totalMedicareW2, req.FilingStatus)
	if err != nil {
		return empty, fmt.Errorf("compute Additional Medicare Tax: %w", err)
	}

	// Nonrefundable credits reduce regular income + LTCG tax down to $0 (IRC §26(a)),
	// before adding Chapter 2A NIIT and Chapter 21 Additional Medicare Tax.
	regularTax, ok := addCheckedInt64(ordTax, ltcgTax)
	if !ok {
		return empty, errors.New("regular income tax overflows int64 cents")
	}
	taxAfterNonrefundable := int64(0)
	if regularTax > req.NonrefundableTaxCredits.Cents() {
		taxAfterNonrefundable = regularTax - req.NonrefundableTaxCredits.Cents()
	}
	totalTaxBeforeRefundable, ok := addCheckedInt64(taxAfterNonrefundable, niitTax)
	if !ok {
		return empty, errors.New("federal tax with NIIT overflows int64 cents")
	}
	totalTaxBeforeRefundable, ok = addCheckedInt64(totalTaxBeforeRefundable, addMedTax)
	if !ok {
		return empty, errors.New("federal tax with Additional Medicare Tax overflows int64 cents")
	}

	// Refundable credits reduce IRC §6654(f)(3) current-year tax (Form 2210 Line 4)
	// down to $0; any excess refundable credit increases total refundable payments.
	refundableCredits := req.RefundableTaxCredits.Cents()
	var projectedTotalFederalTax, excessRefundableCredits int64
	if totalTaxBeforeRefundable >= refundableCredits {
		projectedTotalFederalTax = totalTaxBeforeRefundable - refundableCredits
	} else {
		excessRefundableCredits = refundableCredits - totalTaxBeforeRefundable
	}

	totalWithholding, ok := addCheckedInt64(totalIncomeTaxWH, totalAddMedWH)
	if !ok {
		return empty, errors.New("projected total withholding overflows int64 cents")
	}
	estimatedPayments := req.EstimatedTaxPaymentsMade.Cents()
	totalPaymentsBeforeExcess, ok := addCheckedInt64(totalWithholding, estimatedPayments)
	if !ok {
		return empty, errors.New("projected total payments overflow int64 cents")
	}
	totalPayments, ok := addCheckedInt64(totalPaymentsBeforeExcess, excessRefundableCredits)
	if !ok {
		return empty, errors.New("projected total payments with refundable credits overflow int64 cents")
	}

	balanceDue, ok := subCheckedInt64(projectedTotalFederalTax, totalPayments)
	if !ok {
		return empty, errors.New("projected balance due overflows int64 cents")
	}
	var overwithholding int64
	if balanceDue < 0 {
		if balanceDue == math.MinInt64 {
			return empty, errors.New("projected overwithholding overflows int64 cents")
		}
		overwithholding = -balanceDue
	}
	netAddMedDrift, ok := subCheckedInt64(addMedTax, totalAddMedWH)
	if !ok {
		return empty, errors.New("net Additional Medicare drift overflows int64 cents")
	}

	// IRC §6654 safe harbor evaluation.
	shInput := specialist.SafeHarborInputCents{
		FilingStatus:                   req.FilingStatus,
		ProjectedTotalFederalTaxCents:  projectedTotalFederalTax,
		ProjectedTotalWithholdingCents: totalWithholding,
		EstimatedTaxPaymentsMadeCents:  estimatedPayments,
	}
	if req.PriorYear != nil && req.PriorYear.ReturnFiled {
		shInput.PriorYearReturnFiled = true
		shInput.PriorYearTotalTaxCents = req.PriorYear.TotalTax.Cents()
		shInput.PriorYearAGICents = req.PriorYear.AGI.Cents()
	}
	shRes, err := specialist.EvaluateSafeHarborCents(shInput)
	if err != nil {
		return empty, fmt.Errorf("evaluate IRC §6654 safe harbor: %w", err)
	}

	// Select recommended W-4 Step 4(c) adjustment earner: highest projected
	// annual gross among earners with remainingPayPeriods > 0, tie-breaking by
	// input order.
	recommendedIdx := -1
	var bestGross int64
	for i, earner := range req.Earners {
		if earner.RemainingPayPeriods <= 0 {
			continue
		}
		if recommendedIdx == -1 || earnerGrossCents[i] > bestGross {
			recommendedIdx = i
			bestGross = earnerGrossCents[i]
		}
	}

	recommendedEarnerID := ""
	if recommendedIdx >= 0 {
		recommendedEarnerID = req.Earners[recommendedIdx].ID
		earnerResults[recommendedIdx].RecommendedW4AdjustmentEarner = true
	}

	for i, earner := range req.Earners {
		if earner.RemainingPayPeriods <= 0 {
			continue
		}
		if i == recommendedIdx {
			n := int64(earner.RemainingPayPeriods)
			shDelta := USDFromCents(ceilDivInt64(shRes.ExtraWithholdingForSafeHarborCents, n))
			zbDelta := USDFromCents(ceilDivInt64(shRes.ExtraWithholdingForZeroBalanceCents, n))
			earnerResults[i].W4Step4cExtraPerPaycheckForSafeHarbor = &shDelta
			earnerResults[i].W4Step4cExtraPerPaycheckForZeroBalance = &zbDelta
		} else {
			zero := USDFromCents(0)
			zeroCopy := USDFromCents(0)
			earnerResults[i].W4Step4cExtraPerPaycheckForSafeHarbor = &zero
			earnerResults[i].W4Step4cExtraPerPaycheckForZeroBalance = &zeroCopy
		}
	}

	if recommendedIdx == -1 && (shRes.ExtraWithholdingForSafeHarborCents > 0 || shRes.ExtraWithholdingForZeroBalanceCents > 0) {
		var msg string
		if !shRes.SafeHarborMet {
			annualSafeHarborGap := int64(0)
			if shRes.RequiredAnnualPaymentCents > totalPaymentsBeforeExcess {
				annualSafeHarborGap = shRes.RequiredAnnualPaymentCents - totalPaymentsBeforeExcess
			}
			msg = fmt.Sprintf(
				"No earner has remaining pay periods to adjust Form W-4 Step 4(c) withholding; an estimated tax payment of $%s closes the required annual payment gap (or $%s for zero balance due), though unlike Section 31 withholding a late Q4 estimated payment does not qualify for the < $1,000.00 withholding exception or cure earlier quarterly installment underpayments.",
				USDFromCents(annualSafeHarborGap).String(),
				USDFromCents(shRes.ExtraWithholdingForZeroBalanceCents).String(),
			)
		} else {
			msg = fmt.Sprintf(
				"No earner has remaining pay periods to adjust Form W-4 Step 4(c) withholding; IRC §6654 safe harbor is already met, with $%s projected balance due remaining.",
				USDFromCents(shRes.ExtraWithholdingForZeroBalanceCents).String(),
			)
		}
		warnings = append(warnings, PaycheckWarning{
			Code:     PaycheckWarningNoRemainingPayPeriodsWithholding,
			Severity: PaycheckWarningSeverityWarning,
			Message:  msg,
		})
	}

	sortPaycheckWarnings(warnings)

	safeHarborSummary := &PaycheckSafeHarborSummary{
		SafeHarborMet:                        shRes.SafeHarborMet,
		BindingMethod:                        shRes.BindingMethod,
		CurrentYear90Target:                  USDFromCents(shRes.CurrentYear90TargetCents),
		RequiredAnnualPayment:                USDFromCents(shRes.RequiredAnnualPaymentCents),
		TaxMinusWithholding:                  USDFromCents(shRes.TaxMinusWithholdingCents),
		SafeHarborShortfall:                  USDFromCents(shRes.SafeHarborShortfallCents),
		SafeHarborSurplus:                    USDFromCents(shRes.SafeHarborSurplusCents),
		ExtraWithholdingNeededForSafeHarbor:  USDFromCents(shRes.ExtraWithholdingForSafeHarborCents),
		ExtraWithholdingNeededForZeroBalance: USDFromCents(shRes.ExtraWithholdingForZeroBalanceCents),
		RecommendedW4AdjustmentEarnerID:      recommendedEarnerID,
	}
	if shRes.HasPriorYearTarget {
		priorTarget := USDFromCents(shRes.PriorYearTargetCents)
		priorThreshold := USDFromCents(shRes.PriorYearHighIncomeThresholdCents)
		priorPctBps := shRes.PriorYearPctBps
		safeHarborSummary.PriorYearTarget = &priorTarget
		safeHarborSummary.PriorYearHighIncomeThreshold = &priorThreshold
		safeHarborSummary.PriorYearPctBps = &priorPctBps
	}

	return PaycheckPaceResult{
		Status:       PaycheckPaceStatusComplete,
		TaxYear:      taxYear,
		FilingStatus: req.FilingStatus,
		RulesVersion: limits.RulesVersion,
		FederalTax: &PaycheckTaxSummary{
			ProjectedGrossW2Wages:                  USDFromCents(totalGrossW2),
			ProjectedTaxableW2Wages:                USDFromCents(totalTaxableW2),
			ProjectedMedicareWages:                 USDFromCents(totalMedicareW2),
			ProjectedAGI:                           USDFromCents(agi),
			DeductionMethod:                        dedRes.Method,
			StandardPlusAgedDeduction:              USDFromCents(dedRes.StandardPlusAgedCents),
			SeniorEnhancedDeduction:                USDFromCents(dedRes.SeniorEnhancedDeductionCents),
			Section68Reduction:                     USDFromCents(dedRes.Section68ReductionCents),
			TotalDeductionApplied:                  USDFromCents(dedRes.TotalDeductionCents),
			OrdinaryTaxableIncome:                  USDFromCents(ordTaxable),
			LTCGTaxableIncome:                      USDFromCents(ltcgTaxable),
			OrdinaryIncomeTax:                      USDFromCents(ordTax),
			LTCGTax:                                USDFromCents(ltcgTax),
			NIITTax:                                USDFromCents(niitTax),
			AdditionalMedicareTax:                  USDFromCents(addMedTax),
			ProjectedTotalFederalTax:               USDFromCents(projectedTotalFederalTax),
			ProjectedIncomeTaxWithholding:          USDFromCents(totalIncomeTaxWH),
			ProjectedAdditionalMedicareWithholding: USDFromCents(totalAddMedWH),
			ProjectedTotalWithholding:              USDFromCents(totalWithholding),
			EstimatedTaxPaymentsMade:               USDFromCents(estimatedPayments),
			ProjectedTotalPayments:                 USDFromCents(totalPayments),
			ProjectedBalanceDue:                    USDFromCents(balanceDue),
			ProjectedOverwithholding:               USDFromCents(overwithholding),
			NetAdditionalMedicareDrift:             USDFromCents(netAddMedDrift),
		},
		SafeHarbor:           safeHarborSummary,
		Earners:              earnerResults,
		HouseholdHSA:         hsaEval.household,
		Warnings:             warnings,
		Exclusions:           paycheckPaceCanonicalExclusions(),
		Assumptions:          paycheckPaceAssumptions(taxYear, limits),
		UnsupportedElections: []PaycheckUnsupportedElection{},
		MandateGuidance:      buildPaycheckMandateGuidance(req, earnerResults, balanceDue),
	}, nil
}

// CheckPaycheckPace evaluates a U.S. W-2 household's mid-year paycheck pace
// against the household's optional active HouseholdMandate and optional opt-in
// TaxYearPosition projection inside a single read-only view transaction.
//
// When AlertMaterialityUSD and/or TaxPriorityOrder are omitted in req and an
// active HouseholdMandate exists, CheckPaycheckPace hydrates the omitted fields
// from the active mandate, populates MandateGuidance, and records MandateApplied
// provenance. When req.UseTaxYearPosition is true, CheckPaycheckPace projects
// TaxYearPositionProjection as of req.AsOf inside the same read-only snapshot,
// hydrates omitted/zero safe-harbor, estimated-payment, deduction/credit, and
// investment-income fields without NIIT double-counting, and records
// TaxYearPositionApplied provenance. Explicit request overrides always take
// 100% precedence. When req.UseTaxYearPosition is false (default), behavior is
// byte-identical to pre-existing mandate-only hydration.
func (h *Household) CheckPaycheckPace(ctx context.Context, req PaycheckPaceRequest) (PaycheckPaceResult, error) {
	var empty PaycheckPaceResult
	if h == nil || h.db == nil {
		return empty, contractjson.Invalid(errors.New("household store is required"))
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return empty, err
		}
	}

	limits, err := specialist.ResolvePaycheckLimits2026()
	if err != nil {
		return empty, fmt.Errorf("resolve 2026 paycheck limits: %w", err)
	}
	taxYear, err := validatePaycheckPaceRequest(req, limits)
	if err != nil {
		return empty, err
	}
	if res, unsupported := evaluatePaycheckPaceUnsupported(req, taxYear, limits.RulesVersion); unsupported {
		return res, nil
	}

	effectiveReq := req
	needMandate := req.AlertMaterialityUSD == nil || req.TaxPriorityOrder == nil
	needTaxYear := req.UseTaxYearPosition

	type hydrationSnapshot struct {
		mandateEnv *VersionedEnvelope[HouseholdMandate]
		taxProj    TaxYearPositionProjection
		hasTaxProj bool
	}
	var snap hydrationSnapshot
	if needMandate || needTaxYear {
		snap, err = transaction(ctx, h.db.View, func(tx household.Reader) (hydrationSnapshot, error) {
			var out hydrationSnapshot
			if needMandate {
				env, ok, err := readActiveMandateTx(tx)
				if err != nil {
					return hydrationSnapshot{}, err
				}
				if ok {
					out.mandateEnv = env
				}
			}
			if needTaxYear {
				proj, err := projectTaxYearPositionTx(ctx, tx, taxYear, req.AsOf)
				if err != nil {
					return hydrationSnapshot{}, err
				}
				out.taxProj = proj
				out.hasTaxProj = true
			}
			return out, nil
		})
		if err != nil {
			return empty, err
		}
	}

	var mandateApplied *MandateHydrationInfo
	if snap.mandateEnv != nil {
		hydratedFields := make([]string, 0, 2)
		if effectiveReq.AlertMaterialityUSD == nil {
			mat := snap.mandateEnv.Payload.AlertMaterialityUSD
			effectiveReq.AlertMaterialityUSD = &mat
			hydratedFields = append(hydratedFields, "alertMaterialityUsd")
		}
		if effectiveReq.TaxPriorityOrder == nil {
			effectiveReq.TaxPriorityOrder = slices.Clone(snap.mandateEnv.Payload.TaxPriorityOrder)
			hydratedFields = append(hydratedFields, "taxPriorityOrder")
		}
		if len(hydratedFields) > 0 {
			slices.Sort(hydratedFields)
			mandateApplied = &MandateHydrationInfo{
				Revision:       snap.mandateEnv.Revision,
				EffectiveAt:    snap.mandateEnv.EffectiveAt,
				HydratedFields: hydratedFields,
			}
		}
	}

	var (
		taxYearApplied *TaxYearPositionHydrationInfo
		extraWarnings  []PaycheckWarning
	)
	if snap.hasTaxProj {
		taxYearApplied, extraWarnings, err = hydratePaycheckPaceFromTaxYearPosition(&effectiveReq, snap.taxProj)
		if err != nil {
			return empty, err
		}
	}

	res, err := checkPaycheckPaceCore(ctx, effectiveReq, extraWarnings)
	if err != nil {
		return empty, err
	}
	res.MandateApplied = mandateApplied
	res.TaxYearPositionApplied = taxYearApplied
	return res, nil
}

func hydratePaycheckPaceFromTaxYearPosition(
	req *PaycheckPaceRequest,
	proj TaxYearPositionProjection,
) (*TaxYearPositionHydrationInfo, []PaycheckWarning, error) {
	hydratedFields := make([]string, 0, 10)
	warnings := make([]PaycheckWarning, 0, 2)

	// 1. Prior-year IRC §6654 safe-harbor anchor (explicit caller PriorYear wins).
	if req.PriorYear == nil && proj.SafeHarbor.PriorYearSafeHarbor != nil {
		req.PriorYear = &PaycheckPriorYearInput{
			ReturnFiled: proj.SafeHarbor.PriorYearSafeHarbor.ReturnFiled,
			TotalTax:    proj.SafeHarbor.PriorYearSafeHarbor.TotalTax,
			AGI:         proj.SafeHarbor.PriorYearSafeHarbor.AGI,
		}
		hydratedFields = append(hydratedFields, "priorYear")
	}

	// 2. Federal estimated tax payments made as of asOf (paymentDate <= asOf).
	if req.EstimatedTaxPaymentsMade.Cents() == 0 && proj.Payments.FederalEstimatedTotal.Cents() > 0 {
		req.EstimatedTaxPaymentsMade = proj.Payments.FederalEstimatedTotal
		hydratedFields = append(hydratedFields, "estimatedTaxPaymentsMade")
	}

	// 3. Attested deductions and credits (never double-counting real-estate
	// property-tax escrow disbursements into SALT).
	if d := proj.DeductionsAndCredits; d != nil {
		if req.AboveTheLineDeductions.Cents() == 0 && d.AboveTheLineDeductions != nil && d.AboveTheLineDeductions.Cents() > 0 {
			req.AboveTheLineDeductions = *d.AboveTheLineDeductions
			hydratedFields = append(hydratedFields, "aboveTheLineDeductions")
		}
		if req.StateAndLocalTaxesPaid.Cents() == 0 && d.StateAndLocalTaxesPaid != nil && d.StateAndLocalTaxesPaid.Cents() > 0 {
			req.StateAndLocalTaxesPaid = *d.StateAndLocalTaxesPaid
			hydratedFields = append(hydratedFields, "stateAndLocalTaxesPaid")
		}
		if req.OtherItemizedDeductions.Cents() == 0 && d.OtherItemizedDeductions != nil && d.OtherItemizedDeductions.Cents() > 0 {
			req.OtherItemizedDeductions = *d.OtherItemizedDeductions
			hydratedFields = append(hydratedFields, "otherItemizedDeductions")
		}
		if req.NonrefundableTaxCredits.Cents() == 0 && d.NonrefundableTaxCredits != nil && d.NonrefundableTaxCredits.Cents() > 0 {
			req.NonrefundableTaxCredits = *d.NonrefundableTaxCredits
			hydratedFields = append(hydratedFields, "nonrefundableTaxCredits")
		}
		if req.RefundableTaxCredits.Cents() == 0 && d.RefundableTaxCredits != nil && d.RefundableTaxCredits.Cents() > 0 {
			req.RefundableTaxCredits = *d.RefundableTaxCredits
			hydratedFields = append(hydratedFields, "refundableTaxCredits")
		}
	}

	// 4. Detect K-1 complex items (passive, rental, IRC §1231, §179, §199A QBI,
	// or negative non-passive business loss) and emit an explicit warning rather
	// than silently approximating Form 8582 or Form 8995.
	hasComplexK1 := slices.Contains(proj.UnsupportedBoundaries, TaxYearUnsupportedPassiveActivityLimits) ||
		slices.Contains(proj.UnsupportedBoundaries, TaxYearUnsupportedSection1231And179) ||
		slices.Contains(proj.UnsupportedBoundaries, TaxYearUnsupportedSection199AQBI)
	for _, entry := range proj.PrivateBusinesses.Assets {
		if entry.ActivityType == PrivateBusinessK1ActivityPassive {
			hasComplexK1 = true
		}
		if entry.Items != nil {
			if entry.Items.NetRentalRealEstateIncome.Cents() != 0 ||
				entry.Items.OtherNetRentalIncome.Cents() != 0 ||
				entry.Items.Section1231Gain.Cents() != 0 ||
				entry.Items.Section179Deduction.Cents() > 0 ||
				(entry.Items.QBISection199AIncome != nil && entry.Items.QBISection199AIncome.Cents() != 0) ||
				(entry.ActivityType == PrivateBusinessK1ActivityNonPassive && entry.Items.OrdinaryBusinessIncome.Cents() < 0) {
				hasComplexK1 = true
			}
		}
	}
	nonPassiveK1Cents, err := checkedAdd64(
		proj.PrivateBusinesses.Totals.NonPassiveOrdinaryBusinessIncome.Cents(),
		proj.PrivateBusinesses.Totals.GuaranteedPayments.Cents(),
	)
	if err != nil {
		return nil, nil, err
	}
	if nonPassiveK1Cents < 0 {
		hasComplexK1 = true
		nonPassiveK1Cents = 0
	}
	if hasComplexK1 {
		warnings = append(warnings, PaycheckWarning{
			Code:     PaycheckWarningTaxYearK1ComplexItemsExcluded,
			Severity: PaycheckWarningSeverityWarning,
			Message:  "Persisted Schedule K-1 contains passive, rental, IRC §1231, §179, §199A QBI, or negative business loss items excluded from paycheck-pace hydration rather than silently approximated under Form 8582 or Form 8995.",
		})
	}

	// 5. Capital gains, dividends, interest, and non-passive K-1 ordinary income.
	// Strictly exclude ltcgGross and qualifiedDividends from
	// OtherNetInvestmentIncome because checkPaycheckPaceCore computes
	// nii = ltcgGross + otherNetInvestmentIncome (zero NIIT double-counting).
	cg := proj.CapitalGains
	if cg.NetShortTermAfterCarryforward != nil && cg.NetLongTermAfterCarryforward != nil {
		netST := cg.NetShortTermAfterCarryforward.Cents()
		netLT := cg.NetLongTermAfterCarryforward.Cents()
		if netST < 0 || netLT < 0 {
			warnings = append(warnings, PaycheckWarning{
				Code:     PaycheckWarningTaxYearNetCapitalLossPresent,
				Severity: PaycheckWarningSeverityWarning,
				Message:  "Persisted tax-year position has a post-IRC §1222 net capital loss; capital gains and investment income were not hydrated into paycheck pace to avoid silently approximating IRC §1211(b) loss caps or Form 8960 NIIT reductions.",
			})
		} else {
			totalQualDiv, err := checkedAdd64(
				proj.Brokerage.QualifiedDividends.Cents(),
				proj.PrivateBusinesses.Totals.QualifiedDividends.Cents(),
			)
			if err != nil {
				return nil, nil, err
			}
			k1NonQualDiv, err := checkedSub64(
				proj.PrivateBusinesses.Totals.OrdinaryDividends.Cents(),
				proj.PrivateBusinesses.Totals.QualifiedDividends.Cents(),
			)
			if err != nil {
				return nil, nil, err
			}
			if k1NonQualDiv < 0 {
				k1NonQualDiv = 0
			}
			brokNonQualDiv, err := checkedAdd64(
				proj.Brokerage.OrdinaryDividends.Cents(),
				proj.Brokerage.UnknownDividends.Cents(),
			)
			if err != nil {
				return nil, nil, err
			}
			totalNonQualDiv, err := checkedAdd64(brokNonQualDiv, k1NonQualDiv)
			if err != nil {
				return nil, nil, err
			}
			totalInterest, err := checkedAdd64(
				proj.Brokerage.BrokerageInterest.Cents(),
				proj.PrivateBusinesses.Totals.InterestIncome.Cents(),
			)
			if err != nil {
				return nil, nil, err
			}

			ltcgHydrate, err := checkedAdd64(max(int64(0), netLT), totalQualDiv)
			if err != nil {
				return nil, nil, err
			}
			otherNIIHydrate, err := checkedAdd64(max(int64(0), netST), totalInterest)
			if err != nil {
				return nil, nil, err
			}
			otherNIIHydrate, err = checkedAdd64(otherNIIHydrate, totalNonQualDiv)
			if err != nil {
				return nil, nil, err
			}
			otherOrdHydrate, err := checkedAdd64(otherNIIHydrate, nonPassiveK1Cents)
			if err != nil {
				return nil, nil, err
			}

			if req.LongTermCapitalGains.Cents() == 0 && ltcgHydrate > 0 {
				req.LongTermCapitalGains = USDFromCents(ltcgHydrate)
				hydratedFields = append(hydratedFields, "longTermCapitalGains")
			}
			if req.OtherOrdinaryIncome.Cents() == 0 && otherOrdHydrate > 0 {
				req.OtherOrdinaryIncome = USDFromCents(otherOrdHydrate)
				hydratedFields = append(hydratedFields, "otherOrdinaryIncome")
			}
			if req.OtherNetInvestmentIncome.Cents() == 0 && otherNIIHydrate > 0 {
				req.OtherNetInvestmentIncome = USDFromCents(otherNIIHydrate)
				hydratedFields = append(hydratedFields, "otherNetInvestmentIncome")
			}
		}
	} else if combined, err := checkedAdd64(cg.CombinedShortTermNetGain.Cents(), cg.CombinedLongTermNetGain.Cents()); err == nil && combined < 0 {
		warnings = append(warnings, PaycheckWarning{
			Code:     PaycheckWarningTaxYearNetCapitalLossPresent,
			Severity: PaycheckWarningSeverityWarning,
			Message:  "Persisted tax-year position has a combined YTD net capital loss with omitted prior-year carryforwards; capital gains and investment income were not hydrated into paycheck pace to avoid silently approximating IRC §1211(b) loss caps or Form 8960 NIIT reductions.",
		})
	}

	if len(hydratedFields) == 0 {
		return nil, warnings, nil
	}
	applied, err := (TaxYearPositionHydrationInfo{
		TaxYear:        proj.TaxYear,
		AsOf:           proj.AsOf,
		Revision:       proj.PositionRevision,
		Completeness:   proj.Completeness,
		HydratedFields: hydratedFields,
	}).Canonical()
	if err != nil {
		return nil, nil, err
	}
	return &applied, warnings, nil
}

func buildPaycheckMandateGuidance(
	req PaycheckPaceRequest,
	earnerResults []PaycheckEarnerResult,
	balanceDueCents int64,
) *PaycheckMandateGuidance {
	if req.AlertMaterialityUSD == nil && len(req.TaxPriorityOrder) == 0 {
		return nil
	}

	guidance := &PaycheckMandateGuidance{
		PrioritizedPayrollBuckets: []string{},
	}

	if req.AlertMaterialityUSD != nil {
		mat := *req.AlertMaterialityUSD
		guidance.AlertMaterialityUSD = &mat
		guidance.WithholdingDriftMaterial = balanceDueCents != 0 && isMaterialMandateVariance(balanceDueCents, mat.Cents())
	} else {
		guidance.WithholdingDriftMaterial = balanceDueCents != 0
	}

	if len(req.TaxPriorityOrder) > 0 {
		has401kMatch := false
		hasHSA := false
		has401kMax := false
		for i, earner := range req.Earners {
			if earner.K401 != nil {
				has401kMax = true
				if earner.K401.EmployerMatch != nil {
					has401kMatch = true
				}
			}
			if i < len(earnerResults) && earnerResults[i].HSA != nil && earnerResults[i].HSA.TotalLimit.Cents() > 0 {
				hasHSA = true
			}
		}
		buckets := make([]string, 0, 3)
		for _, tok := range req.TaxPriorityOrder {
			switch tok {
			case TaxPriority401kMatch:
				if has401kMatch {
					buckets = append(buckets, tok)
				}
			case TaxPriorityHSA:
				if hasHSA {
					buckets = append(buckets, tok)
				}
			case TaxPriority401kMax:
				if has401kMax {
					buckets = append(buckets, tok)
				}
			}
		}
		guidance.PrioritizedPayrollBuckets = buckets
	}

	return guidance
}

func paycheckPaceAssumptions(taxYear int, limits specialist.PaycheckLimits2026) []string {
	return []string{
		fmt.Sprintf("Uses %d U.S. federal statutory tax brackets, standard/aged/OBBBA senior deductions, SALT cap, IRC §68 reduction, LTCG stacking, NIIT (3.8%%), and IRS Notice 2025-67 / Rev. Proc. 2025-19 401(k)/HSA limits (rulesVersion %s).", taxYear, limits.RulesVersion),
		"Excludes allowable pre-tax 401(k) deferrals, Section 125 pre-tax deductions, and allowable payroll employee HSA contributions from W-2 federal taxable wages; excludes Section 125 and allowable payroll HSA (not pre-tax 401(k)) from Medicare wages per IRC §3121.",
		fmt.Sprintf("Models per-employer mandatory Additional Medicare Tax withholding at 0.9%% above $%s per employer (IRC §3102(f)(1)) unless an explicit prior-employer withholding override is supplied, and reconciles against household filing-status liability on Form 8959.", USDFromCents(limits.EmployerAdditionalMedicareWithholdingThresholdCents).String()),
		"Evaluates IRC §6654 safe harbor using Section 31 withholding only for the < $1,000.00 exception (IRC §6654(e)(1)) and total payments for 90% current-year vs 100%/110% prior-year targets ($75,000.00 MFS / $150,000.00 other high-income AGI threshold).",
		"Rounds Form W-4 Step 4(c) per-paycheck extra withholding up (exact ceiling) on the highest-gross earner with remaining pay periods, and rounds recommended 401(k)/HSA per-paycheck deferrals down (exact floor) so remaining paychecks never exceed annual caps.",
	}
}

func ceilDivInt64(amount, n int64) int64 {
	if amount <= 0 || n <= 0 {
		return 0
	}
	q := amount / n
	if amount%n != 0 {
		q++
	}
	return q
}

func subCheckedInt64(a, b int64) (int64, bool) {
	if b > 0 && a < math.MinInt64+b {
		return 0, false
	}
	if b < 0 && a > math.MaxInt64+b {
		return 0, false
	}
	return a - b, true
}
