package planning

import (
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/retirement"
	"github.com/KameronKales/planfi-cli/internal/specialist"
)

const (
	charitableUnsupportedCodeSSFilingStatus    = "social_security_filing_status_unsupported"
	charitableUnsupportedCodeIRMAAFilingStatus = "medicare_irmaa_filing_status_unsupported"
)

var charitableUnsupportedTreatmentMessages = map[string]string{
	"state_tax":                       "State and local income or charitable tax deductions and credits are outside the federal-only charitable giving comparison scope.",
	"private_foundation":              "Private foundation contributions (30%/20% AGI ceilings) are outside the public-charity charitable giving comparison scope.",
	"short_term_appreciated_property": "Short-term appreciated property (cost-basis deduction rules) is outside the long-term appreciated property comparison scope.",
	"post_70_5_deduction_offset":      "Post-age-70½ deductible Traditional IRA contribution QCD anti-abuse offsets (IRC §408(d)(8)(A)) are outside the charitable giving comparison scope.",
	"split_interest_qcd":              "One-time split-interest QCD elections (CRTs/CGAs under SECURE 2.0 §307) are outside the charitable giving comparison scope.",
}

type charitableParsedIRA struct {
	id              string
	ownerKey        string
	ownerBirthYear  int
	startAge        int
	age70Half       time.Time
	hasSoleSpouse   bool
	spouseBirthYear int
	priorBalance    int64
	annualReturnBps int
}

type charitableIRAOwnerGroup struct {
	ownerKey   string
	age70Half  time.Time
	iraIndices []int
}

type charitableYearTaxBreakdown struct {
	ded            specialist.DeductionWithSeniorAndItemizedResultCents
	ordTax         int64
	ltcgTax        int64
	nii            int64
	niitTax        int64
	totalFedTax    int64
	irmaaSurcharge int64
	irmaaBasis     string
}

func validateCharitableRequiredTaxTreatments(treatments []string) error {
	seen := make(map[string]struct{}, len(treatments))
	for i, tok := range treatments {
		if _, ok := charitableUnsupportedTreatmentMessages[tok]; !ok {
			return contractjson.At("requiredTaxTreatments", contractjson.At(strconv.Itoa(i), fmt.Errorf("unknown required tax treatment %q", tok)))
		}
		if _, dup := seen[tok]; dup {
			return contractjson.At("requiredTaxTreatments", contractjson.At(strconv.Itoa(i), fmt.Errorf("duplicate required tax treatment %q", tok)))
		}
		seen[tok] = struct{}{}
	}
	return nil
}

func resolveYearMedicareEnrollees(req CharitableGivingComparisonRequest, premiumYear int) (int, error) {
	if req.MedicareEnrollees != nil {
		return *req.MedicareEnrollees, nil
	}
	if len(req.TaxpayerBirthDates) == 0 {
		return 0, nil
	}
	return specialist.EligibleSeniorCount(premiumYear, req.TaxpayerBirthDates)
}

func detectCharitableUnsupportedElections(
	req CharitableGivingComparisonRequest,
	yearCtxs []charitableYearContext,
) []CharitableUnsupportedElection {
	unsupported := make([]CharitableUnsupportedElection, 0)
	for i, tok := range req.RequiredTaxTreatments {
		unsupported = append(unsupported, CharitableUnsupportedElection{
			Code:    tok,
			Pointer: fmt.Sprintf("/requiredTaxTreatments/%d", i),
			Message: charitableUnsupportedTreatmentMessages[tok],
		})
	}

	if req.FilingStatus == "married_separate" || req.FilingStatus == "head_of_household" {
		if req.SocialSecurityBenefits.Cents() > 0 {
			unsupported = append(unsupported, CharitableUnsupportedElection{
				Code:    charitableUnsupportedCodeSSFilingStatus,
				Pointer: "/socialSecurityBenefits",
				Message: fmt.Sprintf("IRC §86 Social Security taxability tables cover single and married_joint only; %s is outside the supported scope.", req.FilingStatus),
			})
		}
		hasMedicareEnrollees := false
		for _, yc := range yearCtxs {
			if yc.medicareEnrollees > 0 {
				hasMedicareEnrollees = true
				break
			}
		}
		if hasMedicareEnrollees {
			ptr := "/taxpayerBirthDates"
			if req.MedicareEnrollees != nil {
				ptr = "/medicareEnrollees"
			}
			unsupported = append(unsupported, CharitableUnsupportedElection{
				Code:    charitableUnsupportedCodeIRMAAFilingStatus,
				Pointer: ptr,
				Message: fmt.Sprintf("Medicare Part B+D IRMAA tables cover single and married_joint only; %s is outside the supported scope.", req.FilingStatus),
			})
		}
	}

	return unsupported
}

func parseCharitableTraditionalIRAs(iras []CharitableTraditionalIRA, firstCalendarYear, years int) ([]charitableParsedIRA, error) {
	if len(iras) == 0 {
		return nil, nil
	}
	out := make([]charitableParsedIRA, len(iras))
	for i, ira := range iras {
		ownerBirth, ok := parseGregorianDate(ira.OwnerBirthDate)
		if !ok {
			return nil, contractjson.At("traditionalIras", contractjson.At(strconv.Itoa(i), contractjson.At("ownerBirthDate", errors.New("ownerBirthDate must be a valid YYYY-MM-DD date"))))
		}
		firstAge := firstCalendarYear - ownerBirth.Year()
		lastAge := firstAge + years - 1
		if firstAge < 0 || lastAge > 120 {
			return nil, contractjson.At("traditionalIras", contractjson.At(strconv.Itoa(i), contractjson.At("ownerBirthDate", errors.New("owner attained age must be between 0 and 120 throughout the comparison horizon"))))
		}
		parsed := charitableParsedIRA{
			id:              ira.ID,
			ownerKey:        ira.OwnerBirthDate,
			ownerBirthYear:  ownerBirth.Year(),
			startAge:        retirement.RMDStartAge(float64(ownerBirth.Year())),
			age70Half:       retirement.Age70AndHalf(ownerBirth),
			priorBalance:    ira.PriorDecemberBalance.Cents(),
			annualReturnBps: ira.AnnualReturnBps,
		}
		if ira.SoleSpouseBirthDate != "" {
			spouseBirth, ok := parseGregorianDate(ira.SoleSpouseBirthDate)
			if !ok {
				return nil, contractjson.At("traditionalIras", contractjson.At(strconv.Itoa(i), contractjson.At("soleSpouseBirthDate", errors.New("soleSpouseBirthDate must be a valid YYYY-MM-DD date"))))
			}
			spouseFirstAge := firstCalendarYear - spouseBirth.Year()
			spouseLastAge := spouseFirstAge + years - 1
			if spouseFirstAge < 0 || spouseLastAge > 120 {
				return nil, contractjson.At("traditionalIras", contractjson.At(strconv.Itoa(i), contractjson.At("soleSpouseBirthDate", errors.New("spouse attained age must be between 0 and 120 throughout the comparison horizon"))))
			}
			parsed.hasSoleSpouse = true
			parsed.spouseBirthYear = spouseBirth.Year()
		}
		out[i] = parsed
	}
	return out, nil
}

func computeIRAAnnualRMD(ira charitableParsedIRA, calendarYear int, priorBalance int64) (int64, error) {
	if priorBalance <= 0 {
		return 0, nil
	}
	ownerAge := calendarYear - ira.ownerBirthYear
	if ownerAge < ira.startAge {
		return 0, nil
	}
	spouseAge := 0
	if ira.hasSoleSpouse {
		spouseAge = calendarYear - ira.spouseBirthYear
	}
	_, divisorTenths, ok := specialist.RMDLifetimeDivisorTenths(ownerAge, ira.hasSoleSpouse, spouseAge)
	if !ok {
		return 0, fmt.Errorf("owner or spouse age is outside IRS lifetime table bounds for IRA %q in %d", ira.id, calendarYear)
	}
	return min(roundDivTenths(priorBalance, divisorTenths), priorBalance), nil
}

func computeBaselineRMDSchedule(iras []charitableParsedIRA, firstCalendarYear, years int) ([]int64, error) {
	rmds := make([]int64, years)
	if len(iras) == 0 {
		return rmds, nil
	}
	balances := make([]int64, len(iras))
	for i, ira := range iras {
		balances[i] = ira.priorBalance
	}
	for t := 0; t < years; t++ {
		calYear := firstCalendarYear + t
		var yearTotal int64
		for i, ira := range iras {
			rmd, err := computeIRAAnnualRMD(ira, calYear, balances[i])
			if err != nil {
				return nil, err
			}
			var ok bool
			yearTotal, ok = addCheckedInt64(yearTotal, rmd)
			if !ok {
				return nil, errors.New("projected RMD exceeds supported USD range")
			}
			endBal, ok := roundApplyBps(balances[i]-rmd, ira.annualReturnBps)
			if !ok {
				return nil, errors.New("projected IRA balance exceeds supported USD range")
			}
			balances[i] = endBal
		}
		rmds[t] = yearTotal
	}
	return rmds, nil
}

func computeCharitableYearAGI(yc charitableYearContext, nonSSOrdCents int64) (taxableSS, totalOrdGross, agi, magi int64, err error) {
	if yc.ssBenefitsCents > 0 {
		ssRes, ssErr := specialist.TaxableSocialSecurityCents(nonSSOrdCents, yc.ltcgCents, 0, yc.ssBenefitsCents, yc.rules.FilingStatus)
		if ssErr != nil {
			return 0, 0, 0, 0, ssErr
		}
		taxableSS = ssRes.TaxableCents
	}
	var ok bool
	totalOrdGross, ok = addCheckedInt64(nonSSOrdCents, taxableSS)
	if !ok {
		return 0, 0, 0, 0, errors.New("ordinary income exceeds supported USD range")
	}
	agi, ok = addCheckedInt64(totalOrdGross, yc.ltcgCents)
	if !ok {
		return 0, 0, 0, 0, errors.New("AGI exceeds supported USD range")
	}
	return taxableSS, totalOrdGross, agi, agi, nil
}

func computeCharitableYearIRMAA(
	yc charitableYearContext,
	magiCents int64,
	healthcareInflationBps int,
	irmaaIndexing string,
) (surchargeCents int64, basis string, err error) {
	if yc.medicareEnrollees <= 0 {
		return 0, specialist.IRMAABasisNotApplicable, nil
	}
	res, err := specialist.MedicareIRMAACents(
		yc.calendarYear+2,
		yc.rules.FilingStatus,
		magiCents,
		yc.medicareEnrollees,
		yc.rules.InflationBps,
		healthcareInflationBps,
		irmaaIndexing,
	)
	if err != nil {
		return 0, "", err
	}
	return res.AnnualSurchargeCents, res.RuleBasis, nil
}

func computeCharitableYearTaxes(
	yc charitableYearContext,
	totalOrdGross,
	agi,
	magi,
	charitableAllowed,
	nonItemizerCash int64,
	healthcareInflationBps int,
	irmaaIndexing string,
) (charitableYearTaxBreakdown, error) {
	saltCap, err := yc.rules.EffectiveSALTCapCents(magi)
	if err != nil {
		return charitableYearTaxBreakdown{}, err
	}
	deductibleSALT := min(yc.saltPaidCents, saltCap)
	grossItemized, ok := addCheckedInt64(deductibleSALT, yc.otherItemizedCents)
	if !ok {
		return charitableYearTaxBreakdown{}, errors.New("itemized deductions exceed supported USD range")
	}
	grossItemized, ok = addCheckedInt64(grossItemized, charitableAllowed)
	if !ok {
		return charitableYearTaxBreakdown{}, errors.New("itemized deductions exceed supported USD range")
	}
	ded, err := yc.rules.DeductionWithSeniorAndItemizedCents(agi, magi, yc.eligibleSeniors, grossItemized, nonItemizerCash)
	if err != nil {
		return charitableYearTaxBreakdown{}, err
	}
	ordTaxable, ltcgTaxable, err := yc.rules.DeductionSplitCents(totalOrdGross, yc.ltcgCents, ded.TotalDeductionCents)
	if err != nil {
		return charitableYearTaxBreakdown{}, err
	}
	ordTax, err := yc.rules.OrdinaryTaxCents(ordTaxable)
	if err != nil {
		return charitableYearTaxBreakdown{}, err
	}
	ltcgTax, err := yc.rules.LTCGTaxCents(ordTaxable, ltcgTaxable)
	if err != nil {
		return charitableYearTaxBreakdown{}, err
	}
	nii, ok := addCheckedInt64(yc.ltcgCents, yc.otherNIICents)
	if !ok {
		return charitableYearTaxBreakdown{}, errors.New("net investment income exceeds supported USD range")
	}
	niitTax, err := yc.rules.NIITTaxCents(magi, nii)
	if err != nil {
		return charitableYearTaxBreakdown{}, err
	}
	totalFedTax, ok := addCheckedInt64(ordTax, ltcgTax)
	if !ok {
		return charitableYearTaxBreakdown{}, errors.New("federal tax exceeds supported USD range")
	}
	totalFedTax, ok = addCheckedInt64(totalFedTax, niitTax)
	if !ok {
		return charitableYearTaxBreakdown{}, errors.New("federal tax exceeds supported USD range")
	}
	irmaaSurcharge, irmaaBasis, err := computeCharitableYearIRMAA(yc, magi, healthcareInflationBps, irmaaIndexing)
	if err != nil {
		return charitableYearTaxBreakdown{}, err
	}
	return charitableYearTaxBreakdown{
		ded:            ded,
		ordTax:         ordTax,
		ltcgTax:        ltcgTax,
		nii:            nii,
		niitTax:        niitTax,
		totalFedTax:    totalFedTax,
		irmaaSurcharge: irmaaSurcharge,
		irmaaBasis:     irmaaBasis,
	}, nil
}

func computeAvoidedEmbeddedIRATaxCents(
	rules specialist.TaxRulesYear,
	ordinaryGrossCents int64,
	ltcgGrossCents int64,
	totalDeductionCents int64,
	strategyOrdTaxCents int64,
	beyondRMDCents int64,
) (int64, error) {
	if beyondRMDCents <= 0 {
		return 0, nil
	}
	ordWithDraw, ok := addCheckedInt64(ordinaryGrossCents, beyondRMDCents)
	if !ok {
		return 0, errors.New("embedded IRA tax comparison exceeds supported USD range")
	}
	ordTaxableWithDraw, _, err := rules.DeductionSplitCents(ordWithDraw, ltcgGrossCents, totalDeductionCents)
	if err != nil {
		return 0, err
	}
	ordTaxWithDraw, err := rules.OrdinaryTaxCents(ordTaxableWithDraw)
	if err != nil {
		return 0, err
	}
	return ordTaxWithDraw - strategyOrdTaxCents, nil
}

func groupIRAsByOwner(iras []charitableParsedIRA) []charitableIRAOwnerGroup {
	indexByKey := make(map[string]int, len(iras))
	groups := make([]charitableIRAOwnerGroup, 0, len(iras))
	for i, ira := range iras {
		if idx, exists := indexByKey[ira.ownerKey]; exists {
			groups[idx].iraIndices = append(groups[idx].iraIndices, i)
			continue
		}
		indexByKey[ira.ownerKey] = len(groups)
		groups = append(groups, charitableIRAOwnerGroup{
			ownerKey:   ira.ownerKey,
			age70Half:  ira.age70Half,
			iraIndices: []int{i},
		})
	}
	return groups
}

func evaluateCharitableQCDStrategy(
	req CharitableGivingComparisonRequest,
	yearCtxs []charitableYearContext,
	iras []charitableParsedIRA,
) (CharitableStrategyResult, error) {
	if len(iras) == 0 {
		return ineligibleCharitableStrategy(CharitableStrategyQCD, CharitableIneligibleNoTraditionalIRA), nil
	}

	ownerGroups := groupIRAsByOwner(iras)
	lastYearEnd := time.Date(yearCtxs[len(yearCtxs)-1].calendarYear, time.December, 31, 0, 0, 0, 0, time.UTC)
	anyOwnerEligibleInHorizon := false
	for _, g := range ownerGroups {
		if !g.age70Half.After(lastYearEnd) {
			anyOwnerEligibleInHorizon = true
			break
		}
	}
	if !anyOwnerEligibleInHorizon {
		return ineligibleCharitableStrategy(CharitableStrategyQCD, CharitableIneligibleOwnerUnder70Half), nil
	}

	maxFilers, _ := charitableMaxFilersForStatus(req.FilingStatus)
	includeRmd := req.IncludeRMDInOrdinaryIncome != nil && *req.IncludeRMDInOrdinaryIncome

	balances := make([]int64, len(iras))
	for i, ira := range iras {
		balances[i] = ira.priorBalance
	}

	var cashCF, propCF []charitableCarryforwardVintage
	if req.PriorCashCarryforward.Cents() > 0 {
		cashCF = append(cashCF, charitableCarryforwardVintage{
			originYear: req.FirstCalendarYear - 1,
			remaining:  req.PriorCashCarryforward.Cents(),
		})
	}
	if req.PriorLTCGLotCarryforward.Cents() > 0 {
		propCF = append(propCF, charitableCarryforwardVintage{
			originYear: req.FirstCalendarYear - 1,
			remaining:  req.PriorLTCGLotCarryforward.Cents(),
		})
	}

	rows := make([]CharitableStrategyYearRow, len(yearCtxs))
	var (
		totalGiving                  int64
		totalCashGiven               int64
		totalQCDGiven                int64
		totalCurrentTaxSavings       int64
		totalIRMAASavings            int64
		totalAvoidedEmbeddedIRA      int64
		totalFloorDisallowed         int64
		totalFloorPermanentlyLost    int64
		totalSection68Reduction      int64
		totalCFConsumedWithoutBenefi int64
	)

	for i := range yearCtxs {
		yc := yearCtxs[i]
		target := yc.annualTargetCents

		cashCF = pruneExpiredCarryforwards(cashCF, yc.calendarYear, yc.rules.CharitableCarryforwardYears, false)
		propCF = pruneExpiredCarryforwards(propCF, yc.calendarYear, yc.rules.CharitableCarryforwardYears, false)

		yearEnd := time.Date(yc.calendarYear, time.December, 31, 0, 0, 0, 0, time.UTC)
		qcdAnnualLimit, err := yc.rules.QCDAnnualLimitCents()
		if err != nil {
			return CharitableStrategyResult{}, err
		}
		householdCapLeft := int64(maxFilers) * qcdAnnualLimit

		ownerRMD := make([]int64, len(ownerGroups))
		ownerCapLeft := make([]int64, len(ownerGroups))
		var totalYearRMD int64

		for gIdx, g := range ownerGroups {
			if !g.age70Half.After(yearEnd) {
				ownerCapLeft[gIdx] = qcdAnnualLimit
			}
			for _, iraIdx := range g.iraIndices {
				rmd, rmdErr := computeIRAAnnualRMD(iras[iraIdx], yc.calendarYear, balances[iraIdx])
				if rmdErr != nil {
					return CharitableStrategyResult{}, rmdErr
				}
				var ok bool
				ownerRMD[gIdx], ok = addCheckedInt64(ownerRMD[gIdx], rmd)
				if !ok {
					return CharitableStrategyResult{}, errors.New("projected RMD exceeds supported USD range")
				}
				totalYearRMD, ok = addCheckedInt64(totalYearRMD, rmd)
				if !ok {
					return CharitableStrategyResult{}, errors.New("projected RMD exceeds supported USD range")
				}
			}
		}

		qcdPaid := make([]int64, len(iras))
		ownerQCDPaid := make([]int64, len(ownerGroups))
		remainingTarget := target

		// Pass 1: Allocate QCDs to offset owner RMDs first (maximizing AGI reduction).
		for gIdx, g := range ownerGroups {
			if remainingTarget <= 0 || householdCapLeft <= 0 {
				break
			}
			if ownerCapLeft[gIdx] <= 0 || ownerRMD[gIdx] <= 0 {
				continue
			}
			want := min(remainingTarget, min(ownerRMD[gIdx], min(ownerCapLeft[gIdx], householdCapLeft)))
			for _, iraIdx := range g.iraIndices {
				if want <= 0 {
					break
				}
				avail := balances[iraIdx] - qcdPaid[iraIdx]
				take := min(want, avail)
				if take <= 0 {
					continue
				}
				qcdPaid[iraIdx] += take
				ownerQCDPaid[gIdx] += take
				ownerCapLeft[gIdx] -= take
				householdCapLeft -= take
				remainingTarget -= take
				want -= take
			}
		}

		// Pass 2: Allocate remaining target as beyond-RMD QCDs up to per-owner caps and IRA balances.
		for gIdx, g := range ownerGroups {
			if remainingTarget <= 0 || householdCapLeft <= 0 {
				break
			}
			if ownerCapLeft[gIdx] <= 0 {
				continue
			}
			want := min(remainingTarget, min(ownerCapLeft[gIdx], householdCapLeft))
			for _, iraIdx := range g.iraIndices {
				if want <= 0 {
					break
				}
				avail := balances[iraIdx] - qcdPaid[iraIdx]
				take := min(want, avail)
				if take <= 0 {
					continue
				}
				qcdPaid[iraIdx] += take
				ownerQCDPaid[gIdx] += take
				ownerCapLeft[gIdx] -= take
				householdCapLeft -= take
				remainingTarget -= take
				want -= take
			}
		}

		var (
			yearQCDApplied      int64
			yearQCDAppliedToRMD int64
			yearQCDBeyondRMD    int64
			yearTaxableRMD      int64
		)
		for gIdx, g := range ownerGroups {
			appliedToRmd := min(ownerQCDPaid[gIdx], ownerRMD[gIdx])
			beyondRmd := ownerQCDPaid[gIdx] - appliedToRmd
			taxableRmd := ownerRMD[gIdx] - appliedToRmd

			yearQCDApplied += ownerQCDPaid[gIdx]
			yearQCDAppliedToRMD += appliedToRmd
			yearQCDBeyondRMD += beyondRmd
			yearTaxableRMD += taxableRmd

			remTaxable := taxableRmd
			for _, iraIdx := range g.iraIndices {
				avail := balances[iraIdx] - qcdPaid[iraIdx]
				draw := min(remTaxable, avail)
				remTaxable -= draw
				endBal, ok := roundApplyBps(avail-draw, iras[iraIdx].annualReturnBps)
				if !ok {
					return CharitableStrategyResult{}, errors.New("projected IRA balance exceeds supported USD range")
				}
				balances[iraIdx] = endBal
			}
		}

		cashGift := target - yearQCDApplied
		nonItemizerCash := cashGift

		var stratNonSSOrd int64
		if includeRmd {
			if yc.ordinaryIncomeCents > yearQCDAppliedToRMD {
				stratNonSSOrd = yc.ordinaryIncomeCents - yearQCDAppliedToRMD
			}
		} else {
			var ok bool
			stratNonSSOrd, ok = addCheckedInt64(yc.ordinaryIncomeCents, yearTaxableRMD)
			if !ok {
				return CharitableStrategyResult{}, errors.New("ordinary income exceeds supported USD range")
			}
		}

		taxableSS, totalOrdGross, agi, magi, err := computeCharitableYearAGI(yc, stratNonSSOrd)
		if err != nil {
			return CharitableStrategyResult{}, err
		}

		priorCashTotal := sumCarryforwardPool(cashCF)
		priorPropTotal := sumCarryforwardPool(propCF)

		charAllow, err := yc.rules.CharitableItemizedAllowanceCents(
			agi,
			cashGift,
			0,
			priorCashTotal,
			priorPropTotal,
		)
		if err != nil {
			return CharitableStrategyResult{}, err
		}

		taxRes, err := computeCharitableYearTaxes(
			yc,
			totalOrdGross,
			agi,
			magi,
			charAllow.TotalAllowedCents,
			nonItemizerCash,
			req.HealthcareInflationBps,
			req.IRMAAIndexing,
		)
		if err != nil {
			return CharitableStrategyResult{}, err
		}

		var avoidedEmbeddedIRA int64
		if yearQCDBeyondRMD > 0 {
			avoidedEmbeddedIRA, err = computeAvoidedEmbeddedIRATaxCents(
				yc.rules,
				totalOrdGross,
				yc.ltcgCents,
				taxRes.ded.TotalDeductionCents,
				taxRes.ordTax,
				yearQCDBeyondRMD,
			)
			if err != nil {
				return CharitableStrategyResult{}, err
			}
		}

		cashCF = consumeCarryforwardFIFO(cashCF, charAllow.PriorCashCarryforwardUsedCents)
		propCF = consumeCarryforwardFIFO(propCF, charAllow.PriorPropertyCarryforwardUsedCents)

		priorConsumed := charAllow.PriorCashCarryforwardUsedCents + charAllow.PriorPropertyCarryforwardUsedCents
		var (
			agiFloorDisplayed         int64
			itemizedCharitableAllowed int64
			cfUsed                    int64
			cfConsumedWithoutBenefit  int64
		)
		if taxRes.ded.Method == "itemized" {
			itemizedCharitableAllowed = charAllow.TotalAllowedCents
			cfUsed = priorConsumed
			if cashGift > 0 {
				agiFloorDisplayed = charAllow.AGIFloorCents
			}
			totalFloorDisallowed += charAllow.FloorDisallowedCents
			totalFloorPermanentlyLost += charAllow.FloorPermanentlyLostCents
			totalSection68Reduction += taxRes.ded.Section68ReductionCents
		} else {
			cfConsumedWithoutBenefit = priorConsumed
			totalCFConsumedWithoutBenefi += cfConsumedWithoutBenefit
		}

		if charAllow.NewCashCarryforwardCents > 0 {
			cashCF = append(cashCF, charitableCarryforwardVintage{
				originYear: yc.calendarYear,
				remaining:  charAllow.NewCashCarryforwardCents,
			})
		}
		if charAllow.NewPropertyCarryforwardCents > 0 {
			propCF = append(propCF, charitableCarryforwardVintage{
				originYear: yc.calendarYear,
				remaining:  charAllow.NewPropertyCarryforwardCents,
			})
		}
		cfGenerated := charAllow.NewCashCarryforwardCents + charAllow.NewPropertyCarryforwardCents

		cashCF = pruneExpiredCarryforwards(cashCF, yc.calendarYear, yc.rules.CharitableCarryforwardYears, true)
		propCF = pruneExpiredCarryforwards(propCF, yc.calendarYear, yc.rules.CharitableCarryforwardYears, true)
		endingCF := sumCarryforwardPool(cashCF) + sumCarryforwardPool(propCF)

		yearCurrentTaxSavings := yc.baselineFederalTax - taxRes.totalFedTax
		yearIRMAASavings := yc.baselineIRMAASurcharge - taxRes.irmaaSurcharge

		totalGiving += target
		totalCashGiven += cashGift
		totalQCDGiven += yearQCDApplied
		totalCurrentTaxSavings += yearCurrentTaxSavings
		totalIRMAASavings += yearIRMAASavings
		totalAvoidedEmbeddedIRA += avoidedEmbeddedIRA

		rows[i] = CharitableStrategyYearRow{
			CalendarYear:                       yc.calendarYear,
			TotalGift:                          USDFromCents(target),
			CashGift:                           USDFromCents(cashGift),
			QCDApplied:                         USDFromCents(yearQCDApplied),
			QCDAppliedToRMD:                    USDFromCents(yearQCDAppliedToRMD),
			QCDBeyondRMD:                       USDFromCents(yearQCDBeyondRMD),
			RMDRequired:                        USDFromCents(totalYearRMD),
			AGI:                                USDFromCents(agi),
			TaxableSocialSecurity:              USDFromCents(taxableSS),
			DeductionMethod:                    taxRes.ded.Method,
			StandardPlusAgedDeduction:          USDFromCents(taxRes.ded.StandardPlusAgedCents),
			NonItemizerCashDeduction:           USDFromCents(taxRes.ded.NonItemizerCashDeductionCents),
			SeniorEnhancedDeduction:            USDFromCents(taxRes.ded.SeniorEnhancedDeductionCents),
			AGIFloorAmount:                     USDFromCents(agiFloorDisplayed),
			ItemizedCharitableAllowed:          USDFromCents(itemizedCharitableAllowed),
			Section68Reduction:                 USDFromCents(taxRes.ded.Section68ReductionCents),
			TotalDeductionApplied:              USDFromCents(taxRes.ded.TotalDeductionCents),
			FederalOrdinaryTax:                 USDFromCents(taxRes.ordTax),
			FederalLTCGTax:                     USDFromCents(taxRes.ltcgTax),
			NIITTax:                            USDFromCents(taxRes.niitTax),
			TotalFederalTax:                    USDFromCents(taxRes.totalFedTax),
			IRMAAPremiumYear:                   yc.calendarYear + 2,
			IRMAASurcharge:                     USDFromCents(taxRes.irmaaSurcharge),
			CurrentTaxSavings:                  USDFromCents(yearCurrentTaxSavings),
			IRMAASavings:                       USDFromCents(yearIRMAASavings),
			AvoidedEmbeddedIRATax:              USDFromCents(avoidedEmbeddedIRA),
			CarryforwardUsed:                   USDFromCents(cfUsed),
			CarryforwardConsumedWithoutBenefit: USDFromCents(cfConsumedWithoutBenefit),
			CarryforwardGenerated:              USDFromCents(cfGenerated),
			EndingCarryforward:                 USDFromCents(endingCF),
		}
	}

	if totalQCDGiven == 0 {
		return ineligibleCharitableStrategy(CharitableStrategyQCD, CharitableIneligibleNoTraditionalIRA), nil
	}

	totalBenefit := totalCurrentTaxSavings + totalIRMAASavings + totalAvoidedEmbeddedIRA
	netAfterTaxCost := totalGiving - totalBenefit
	effectiveRateBps, err := roundRatioBps(totalBenefit, totalGiving)
	if err != nil {
		return CharitableStrategyResult{}, err
	}

	return CharitableStrategyResult{
		Strategy:                           CharitableStrategyQCD,
		Eligible:                           true,
		TotalCharitableGiving:              USDFromCents(totalGiving),
		TotalCashGiven:                     USDFromCents(totalCashGiven),
		TotalAppreciatedFMVGiven:           USDFromCents(0),
		TotalQCDGiven:                      USDFromCents(totalQCDGiven),
		CurrentTaxSavings:                  USDFromCents(totalCurrentTaxSavings),
		IRMAASavings:                       USDFromCents(totalIRMAASavings),
		AvoidedCapitalGainsTax:             USDFromCents(0),
		AvoidedEmbeddedIRATax:              USDFromCents(totalAvoidedEmbeddedIRA),
		TotalTaxBenefit:                    USDFromCents(totalBenefit),
		NetAfterTaxCost:                    USDFromCents(netAfterTaxCost),
		EffectiveTaxSavingsRateBps:         effectiveRateBps,
		TotalFloorDisallowed:               USDFromCents(totalFloorDisallowed),
		TotalFloorPermanentlyLost:          USDFromCents(totalFloorPermanentlyLost),
		TotalSection68Reduction:            USDFromCents(totalSection68Reduction),
		CarryforwardConsumedWithoutBenefit: USDFromCents(totalCFConsumedWithoutBenefi),
		EndingCashCarryforward:             USDFromCents(sumCarryforwardPool(cashCF)),
		EndingLTCGLotCarryforward:          USDFromCents(sumCarryforwardPool(propCF)),
		Years:                              rows,
	}, nil
}
