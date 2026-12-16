package planning

import (
	"errors"
	"fmt"
	"strconv"

	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/specialist"
)

const (
	paycheckHSACatchupAge = 55
	paycheckHSA24ths      = 24
)

// paycheckHSAEvaluation captures the household and per-earner IRC §223 HSA
// evaluation results and deterministic warnings.
type paycheckHSAEvaluation struct {
	earnerResults []*PaycheckHSAResult
	household     *PaycheckHouseholdHSASummary
	warnings      []PaycheckWarning
}

// evaluatePaycheckHSA evaluates IRC §223 HSA contribution caps, whole-cent
// floor monthly proration, lastMonthRule testing-period overrides, separate
// non-transferable age-55+ catch-ups, employer/prior-employer contribution
// accounting, and MFJ Form 8889 24ths-of-cents shared family allocation across
// all earners in req.
func evaluatePaycheckHSA(req PaycheckPaceRequest, limits specialist.PaycheckLimits2026) (paycheckHSAEvaluation, error) {
	var empty paycheckHSAEvaluation

	hasHSA := false
	for i, earner := range req.Earners {
		if earner.HSA == nil {
			if earner.PriorEmployer != nil && (earner.PriorEmployer.YTDHSAEmployee.Cents() > 0 || earner.PriorEmployer.YTDHSAEmployer.Cents() > 0) {
				return empty, contractjson.At("earners", contractjson.At(strconv.Itoa(i), contractjson.At("hsa", errors.New("hsa coverage and eligibleMonths are required when priorEmployer declares HSA contributions"))))
			}
			continue
		}
		hasHSA = true
		if err := validatePaycheckHSAInput(i, earner.HSA); err != nil {
			return empty, err
		}
		if earner.RemainingPayPeriods < 0 || earner.RemainingPayPeriods > paycheckMaxRemainingPayPeriods {
			return empty, contractjson.At("earners", contractjson.At(strconv.Itoa(i), contractjson.At("remainingPayPeriods", fmt.Errorf("remainingPayPeriods must be between 0 and %d", paycheckMaxRemainingPayPeriods))))
		}
		if earner.PriorEmployer != nil {
			if earner.PriorEmployer.YTDHSAEmployee.Cents() < 0 {
				return empty, contractjson.At("earners", contractjson.At(strconv.Itoa(i), contractjson.At("priorEmployer", contractjson.At("ytdHsaEmployee", errors.New("ytdHsaEmployee must be nonnegative")))))
			}
			if earner.PriorEmployer.YTDHSAEmployer.Cents() < 0 {
				return empty, contractjson.At("earners", contractjson.At(strconv.Itoa(i), contractjson.At("priorEmployer", contractjson.At("ytdHsaEmployer", errors.New("ytdHsaEmployer must be nonnegative")))))
			}
		}
	}

	if req.PrimarySpouseHSAFamilyShare != nil {
		if err := validatePrimarySpouseHSAFamilyShare(req, limits); err != nil {
			return empty, err
		}
	}

	earnerResults := make([]*PaycheckHSAResult, len(req.Earners))
	if !hasHSA {
		return paycheckHSAEvaluation{earnerResults: earnerResults}, nil
	}

	var warnings []PaycheckWarning
	effectiveMonths := make([]int, len(req.Earners))
	for i, earner := range req.Earners {
		if earner.HSA == nil {
			continue
		}
		m := earner.HSA.EligibleMonths
		if earner.HSA.LastMonthRule {
			m = paycheckMaxHSAMonths
			warnings = append(warnings, PaycheckWarning{
				Code:     PaycheckWarningHSALastMonthTestingPeriod,
				Severity: PaycheckWarningSeverityInfo,
				EarnerID: earner.ID,
				Message:  fmt.Sprintf("IRC §223(b)(8) last-month rule treats HSA eligibility as 12 months (from %d eligible month(s)); you must remain HDHP-eligible through December 31 of the following tax year to satisfy the testing period.", earner.HSA.EligibleMonths),
			})
		}
		effectiveMonths[i] = m
	}

	sharedFamilyCapApplied := req.FilingStatus == "married_joint" &&
		len(req.Earners) == 2 &&
		req.Earners[0].HSA != nil && req.Earners[1].HSA != nil &&
		req.Earners[0].HSA.EligibleMonths > 0 && req.Earners[1].HSA.EligibleMonths > 0 &&
		(req.Earners[0].HSA.Coverage == PaycheckHSACoverageFamily || req.Earners[1].HSA.Coverage == PaycheckHSACoverageFamily)

	effectiveCoverage := make([]string, len(req.Earners))
	baseLimitCents := make([]int64, len(req.Earners))

	if sharedFamilyCapApplied {
		effectiveCoverage[0] = PaycheckHSACoverageFamily
		effectiveCoverage[1] = PaycheckHSACoverageFamily
		for i := 0; i < 2; i++ {
			if req.Earners[i].HSA.Coverage == PaycheckHSACoverageSelfOnly {
				warnings = append(warnings, PaycheckWarning{
					Code:     PaycheckWarningHSAMFJFamilyCoverageElevation,
					Severity: PaycheckWarningSeverityWarning,
					EarnerID: req.Earners[i].ID,
					Message:  "IRC §223(b)(5)(A) treats both married-filing-jointly spouses as having family HDHP coverage sharing one family HSA base limit because the other spouse has family coverage.",
				})
			}
		}

		m0, m1 := effectiveMonths[0], effectiveMonths[1]
		jointMonths := min(m0, m1)
		solo0 := m0 - jointMonths
		solo1 := m1 - jointMonths

		shared24, ok := mulCheckedInt64(2*int64(jointMonths), limits.HSAFamilyLimitCents)
		if !ok {
			return empty, errors.New("shared family HSA cap calculation overflows int64")
		}
		solo0_24, ok := mulCheckedInt64(2*int64(solo0), limits.HSAFamilyLimitCents)
		if !ok {
			return empty, errors.New("primary spouse solo family HSA cap calculation overflows int64")
		}
		solo1_24, ok := mulCheckedInt64(2*int64(solo1), limits.HSAFamilyLimitCents)
		if !ok {
			return empty, errors.New("secondary spouse solo family HSA cap calculation overflows int64")
		}

		first24 := shared24 / 2
		if req.PrimarySpouseHSAFamilyShare != nil {
			first24, ok = mulCheckedInt64(req.PrimarySpouseHSAFamilyShare.Cents(), paycheckHSA24ths)
			if !ok {
				return empty, errors.New("primarySpouseHsaFamilyShare 24ths scaling overflows int64")
			}
		}

		base0Num, ok := addCheckedInt64(solo0_24, first24)
		if !ok {
			return empty, errors.New("primary spouse HSA base limit overflows int64")
		}
		base1Num, ok := addCheckedInt64(solo1_24, shared24-first24)
		if !ok {
			return empty, errors.New("secondary spouse HSA base limit overflows int64")
		}
		baseLimitCents[0] = base0Num / paycheckHSA24ths
		baseLimitCents[1] = base1Num / paycheckHSA24ths
	} else {
		for i, earner := range req.Earners {
			if earner.HSA == nil {
				continue
			}
			effectiveCoverage[i] = earner.HSA.Coverage
			annualBase := limits.HSASelfOnlyLimitCents
			if effectiveCoverage[i] == PaycheckHSACoverageFamily {
				annualBase = limits.HSAFamilyLimitCents
			}
			num, ok := mulCheckedInt64(annualBase, int64(effectiveMonths[i]))
			if !ok {
				return empty, errors.New("HSA prorated base limit overflows int64")
			}
			baseLimitCents[i] = num / paycheckMaxHSAMonths
		}
	}

	var combinedLimit, combinedProjected, combinedExcess int64

	for i, earner := range req.Earners {
		if earner.HSA == nil {
			continue
		}
		h := earner.HSA
		effMonths := effectiveMonths[i]

		var catchupCents int64
		if earner.Age >= paycheckHSACatchupAge {
			num, ok := mulCheckedInt64(limits.HSACatchup55PlusCents, int64(effMonths))
			if !ok {
				return empty, errors.New("HSA prorated age-55+ catch-up limit overflows int64")
			}
			catchupCents = num / paycheckMaxHSAMonths
		}

		totalLimitCents, ok := addCheckedInt64(baseLimitCents[i], catchupCents)
		if !ok {
			return empty, errors.New("HSA total limit overflows int64 cents")
		}

		var priorEmp, priorEr int64
		if earner.PriorEmployer != nil {
			priorEmp = earner.PriorEmployer.YTDHSAEmployee.Cents()
			priorEr = earner.PriorEmployer.YTDHSAEmployer.Cents()
		}

		remEmp, ok := mulCheckedInt64(int64(earner.RemainingPayPeriods), h.CurrentEmployeePerPaycheck.Cents())
		if !ok {
			return empty, errors.New("remaining employee HSA contributions overflow int64 cents")
		}
		remEr, ok := mulCheckedInt64(int64(earner.RemainingPayPeriods), h.CurrentEmployerPerPaycheck.Cents())
		if !ok {
			return empty, errors.New("remaining employer HSA contributions overflow int64 cents")
		}

		ytdPlusPriorEmp, ok := addCheckedInt64(h.YTDEmployee.Cents(), priorEmp)
		if !ok {
			return empty, errors.New("YTD employee HSA contributions overflow int64 cents")
		}
		projEmp, ok := addCheckedInt64(ytdPlusPriorEmp, remEmp)
		if !ok {
			return empty, errors.New("projected employee HSA contributions overflow int64 cents")
		}

		ytdPlusPriorEr, ok := addCheckedInt64(h.YTDEmployer.Cents(), priorEr)
		if !ok {
			return empty, errors.New("YTD employer HSA contributions overflow int64 cents")
		}
		projEr, ok := addCheckedInt64(ytdPlusPriorEr, remEr)
		if !ok {
			return empty, errors.New("projected employer HSA contributions overflow int64 cents")
		}

		projTotal, ok := addCheckedInt64(projEmp, projEr)
		if !ok {
			return empty, errors.New("projected total HSA contributions overflow int64 cents")
		}

		empCapAfterEmployer := int64(0)
		if totalLimitCents > projEr {
			empCapAfterEmployer = totalLimitCents - projEr
		}
		allowedEmpDeduction := min(projEmp, empCapAfterEmployer)

		committedBeforeRemEmp, ok := addCheckedInt64(ytdPlusPriorEmp, projEr)
		if !ok {
			return empty, errors.New("committed HSA contributions overflow int64 cents")
		}
		remainingEmpRoom := int64(0)
		if totalLimitCents > committedBeforeRemEmp {
			remainingEmpRoom = totalLimitCents - committedBeforeRemEmp
		}

		var projUnfilled, projExcess int64
		if projTotal > totalLimitCents {
			projExcess = projTotal - totalLimitCents
			warnings = append(warnings, PaycheckWarning{
				Code:     PaycheckWarningProjectedHSAExcessContribution,
				Severity: PaycheckWarningSeverityHigh,
				EarnerID: earner.ID,
				Message:  fmt.Sprintf("Projected HSA contributions ($%s) exceed the $%s IRC §223 limit by $%s; excess contributions are not excluded from wages and risk a 6%% excise tax under IRC §4973.", USDFromCents(projTotal).String(), USDFromCents(totalLimitCents).String(), USDFromCents(projExcess).String()),
			})
		} else {
			projUnfilled = totalLimitCents - projTotal
		}

		var recommendedPerPay *USD
		var recommendedRem int64
		if earner.RemainingPayPeriods > 0 {
			n := int64(earner.RemainingPayPeriods)
			rec := USDFromCents(remainingEmpRoom / n)
			recommendedPerPay = &rec
			recommendedRem = remainingEmpRoom % n
		}

		earnerResults[i] = &PaycheckHSAResult{
			EffectiveCoverage:                 effectiveCoverage[i],
			EffectiveMonths:                   effMonths,
			BaseLimit:                         USDFromCents(baseLimitCents[i]),
			CatchupLimit:                      USDFromCents(catchupCents),
			TotalLimit:                        USDFromCents(totalLimitCents),
			ProjectedTotalEmployee:            USDFromCents(projEmp),
			ProjectedTotalEmployer:            USDFromCents(projEr),
			ProjectedTotalContributions:       USDFromCents(projTotal),
			AllowedEmployeeDeduction:          USDFromCents(allowedEmpDeduction),
			RemainingEmployeeRoom:             USDFromCents(remainingEmpRoom),
			ProjectedUnfilledRoom:             USDFromCents(projUnfilled),
			ProjectedExcessContribution:       USDFromCents(projExcess),
			RecommendedEmployeePerPaycheck:    recommendedPerPay,
			RecommendedEmployeeRemainderCents: recommendedRem,
		}

		combinedLimit, ok = addCheckedInt64(combinedLimit, totalLimitCents)
		if !ok {
			return empty, errors.New("household combined HSA limit overflows int64 cents")
		}
		combinedProjected, ok = addCheckedInt64(combinedProjected, projTotal)
		if !ok {
			return empty, errors.New("household combined projected HSA contributions overflow int64 cents")
		}
		combinedExcess, ok = addCheckedInt64(combinedExcess, projExcess)
		if !ok {
			return empty, errors.New("household combined HSA excess contributions overflow int64 cents")
		}
	}

	sortPaycheckWarnings(warnings)

	return paycheckHSAEvaluation{
		earnerResults: earnerResults,
		household: &PaycheckHouseholdHSASummary{
			SharedFamilyCapApplied:         sharedFamilyCapApplied,
			CombinedLimit:                  USDFromCents(combinedLimit),
			CombinedProjectedContributions: USDFromCents(combinedProjected),
			CombinedExcessContributions:    USDFromCents(combinedExcess),
		},
		warnings: warnings,
	}, nil
}
