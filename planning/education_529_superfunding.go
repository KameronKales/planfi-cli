package planning

import (
	"context"
	"errors"
	"fmt"
	"math"
	"math/big"
	"slices"
	"strconv"

	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/specialist"
)

const (
	education529SuperfundingMaxBeneficiaries = 50
)

// Education529SuperfundingRequest models a Form 709 5-year 529 superfunding
// election under IRC §529(c)(2)(B), IRC §2503(b), and optional IRC §2513
// spousal gift-splitting in exact integer cents.
type Education529SuperfundingRequest struct {
	TaxYear                        int      `json:"taxYear"`
	GiftSplitting                  bool     `json:"giftSplitting,omitempty"`
	ContributionPerBeneficiary     USD      `json:"contributionPerBeneficiary"`
	BeneficiaryCount               int      `json:"beneficiaryCount,omitempty"`
	OtherAnnualGiftsPerBeneficiary *USD     `json:"otherAnnualGiftsPerBeneficiary,omitempty"`
	RequiredTreatments             []string `json:"requiredTreatments,omitempty"`
}

// UnmarshalJSON strictly decodes Education529SuperfundingRequest, rejecting
// unknown fields, duplicate keys, nulls, missing required fields, and explicit
// non-positive beneficiaryCount values with RFC 6901 pointers.
func (r *Education529SuperfundingRequest) UnmarshalJSON(raw []byte) error {
	var wire struct {
		TaxYear                        *int     `json:"taxYear"`
		GiftSplitting                  bool     `json:"giftSplitting,omitempty"`
		ContributionPerBeneficiary     USD      `json:"contributionPerBeneficiary"`
		BeneficiaryCount               *int     `json:"beneficiaryCount,omitempty"`
		OtherAnnualGiftsPerBeneficiary *USD     `json:"otherAnnualGiftsPerBeneficiary,omitempty"`
		RequiredTreatments             []string `json:"requiredTreatments,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	if wire.TaxYear == nil {
		return contractjson.At("taxYear", errors.New("taxYear is required"))
	}
	beneficiaryCount := 1
	if wire.BeneficiaryCount != nil {
		if *wire.BeneficiaryCount < 1 || *wire.BeneficiaryCount > education529SuperfundingMaxBeneficiaries {
			return contractjson.At("beneficiaryCount", fmt.Errorf("beneficiaryCount must be between 1 and %d", education529SuperfundingMaxBeneficiaries))
		}
		beneficiaryCount = *wire.BeneficiaryCount
	}
	*r = Education529SuperfundingRequest{
		TaxYear:                        *wire.TaxYear,
		GiftSplitting:                  wire.GiftSplitting,
		ContributionPerBeneficiary:     wire.ContributionPerBeneficiary,
		BeneficiaryCount:               beneficiaryCount,
		OtherAnnualGiftsPerBeneficiary: wire.OtherAnnualGiftsPerBeneficiary,
		RequiredTreatments:             wire.RequiredTreatments,
	}
	return nil
}

// Education529SuperfundingResult reports cent-exact Form 709 5-year 529
// superfunding gift-tax allocations, remaining annual gift exclusions for
// years 1-5, and the IRC §529(c)(2)(B) / §529(c)(4)(C) estate inclusion
// schedule if a donor dies during years 1-5.
type Education529SuperfundingResult struct {
	Status                             string                            `json:"status"`
	TaxYear                            int                               `json:"taxYear"`
	RulesVersion                       string                            `json:"rulesVersion"`
	GiftSplitting                      bool                              `json:"giftSplitting"`
	DonorCount                         int                               `json:"donorCount"`
	BeneficiaryCount                   int                               `json:"beneficiaryCount"`
	ElectionApplied                    bool                              `json:"electionApplied"`
	Form709Required                    bool                              `json:"form709Required"`
	Issues                             []Education529Issue               `json:"issues"`
	Exclusions                         []string                          `json:"exclusions"`
	AnnualExclusionPerDonor            Balance                           `json:"annualExclusionPerDonor"`
	AnnualExclusionPerBeneficiary      Balance                           `json:"annualExclusionPerBeneficiary"`
	FiveYearMaxPerDonor                Balance                           `json:"fiveYearMaxPerDonor"`
	FiveYearMaxPerBeneficiary          Balance                           `json:"fiveYearMaxPerBeneficiary"`
	ContributionPerBeneficiary         USD                               `json:"contributionPerBeneficiary"`
	TotalContribution                  USD                               `json:"totalContribution"`
	ElectedAmountPerBeneficiary        Balance                           `json:"electedAmountPerBeneficiary"`
	ImmediateYear1ExcessPerBeneficiary Balance                           `json:"immediateYear1ExcessPerBeneficiary"`
	TotalTaxableGiftPerBeneficiary     Balance                           `json:"totalTaxableGiftPerBeneficiary"`
	TotalTaxableGift                   Balance                           `json:"totalTaxableGift"`
	AnnualSchedule                     []Education529SuperfundingYearRow `json:"annualSchedule"`
	EstateInclusionSchedule            []Education529EstateInclusionRow  `json:"estateInclusionSchedule"`
}

// Education529SuperfundingYearRow records one calendar year (years 1-5) of
// Form 709 reported 529 gifts, remaining annual gift exclusion, and any
// taxable gift consuming the unified lifetime exemption.
type Education529SuperfundingYearRow struct {
	YearNumber                             int    `json:"yearNumber"`
	TaxYear                                int    `json:"taxYear"`
	ExclusionBasis                         string `json:"exclusionBasis"` // "statutory" | "projected_flat"
	AnnualExclusionPerBeneficiary          USD    `json:"annualExclusionPerBeneficiary"`
	AllocatedElected529GiftPerBeneficiary  USD    `json:"allocatedElected529GiftPerBeneficiary"`
	ImmediateExcess529GiftPerBeneficiary   USD    `json:"immediateExcess529GiftPerBeneficiary"`
	Reported529GiftPerBeneficiary          USD    `json:"reported529GiftPerBeneficiary"`
	OtherGiftsPerBeneficiary               USD    `json:"otherGiftsPerBeneficiary"`
	TotalGiftsPerBeneficiary               USD    `json:"totalGiftsPerBeneficiary"`
	RemainingAnnualExclusionPerBeneficiary USD    `json:"remainingAnnualExclusionPerBeneficiary"`
	TaxableGiftPerBeneficiary              USD    `json:"taxableGiftPerBeneficiary"`
}

// Education529EstateInclusionRow records the IRC §529(c)(4)(C) gross estate
// pull-back if a donor dies during calendar year yearNumber (years 1-5) of a
// 5-year IRC §529(c)(2)(B) superfunding election.
type Education529EstateInclusionRow struct {
	YearNumber                            int `json:"yearNumber"`
	DeathTaxYear                          int `json:"deathTaxYear"`
	RemainingPostDeathYears               int `json:"remainingPostDeathYears"`
	CompletedGiftPerBeneficiary           USD `json:"completedGiftPerBeneficiary"`
	EstateInclusionPerDonorPerBeneficiary USD `json:"estateInclusionPerDonorPerBeneficiary"`
	CombinedEstateInclusionPerBeneficiary USD `json:"combinedEstateInclusionPerBeneficiary"`
	TotalEstateInclusionPerDonor          USD `json:"totalEstateInclusionPerDonor"`
	TotalCombinedEstateInclusion          USD `json:"totalCombinedEstateInclusion"`
}

var education529SuperfundingExclusions = []string{
	"state_gift_tax",
	"gst_tax_allocation",
	"prior_five_year_election",
	"non_us_spouse_gift_split",
}

var education529SuperfundingExclusionMessages = map[string]string{
	"state_gift_tax":           "State gift/estate taxes and state 529 contribution deductions are excluded from plan-529-superfunding.",
	"gst_tax_allocation":       "Generation-Skipping Transfer (GST) tax exemption allocation on Form 709 Schedule D is excluded from plan-529-superfunding.",
	"prior_five_year_election": "Overlapping active IRC §529(c)(2)(B) 5-year elections from prior calendar years are excluded from plan-529-superfunding.",
	"non_us_spouse_gift_split": "IRC §2513 gift-splitting requires both spouses to be U.S. citizens or residents; non-resident alien spouses are excluded from plan-529-superfunding.",
}

// Plan529Superfunding evaluates a Form 709 5-year 529 superfunding election
// (single donor vs. IRC §2513 gift-splitting married couple) in exact integer
// cents using the embedded annual_gift_exclusion tax rules without reading or
// writing household state.
func Plan529Superfunding(ctx context.Context, req Education529SuperfundingRequest) (Education529SuperfundingResult, error) {
	var empty Education529SuperfundingResult
	if err := ctx.Err(); err != nil {
		return empty, err
	}
	if req.TaxYear < 1997 || req.TaxYear > 2200 {
		return empty, contractjson.At("taxYear", errors.New("taxYear must be between 1997 and 2200"))
	}
	if req.ContributionPerBeneficiary.Cents() < 0 {
		return empty, contractjson.At("contributionPerBeneficiary", errors.New("contributionPerBeneficiary must be nonnegative"))
	}
	beneficiaries := req.BeneficiaryCount
	if beneficiaries == 0 {
		beneficiaries = 1
	}
	if beneficiaries < 1 || beneficiaries > education529SuperfundingMaxBeneficiaries {
		return empty, contractjson.At("beneficiaryCount", fmt.Errorf("beneficiaryCount must be between 1 and %d", education529SuperfundingMaxBeneficiaries))
	}
	var otherGiftsCents int64
	if req.OtherAnnualGiftsPerBeneficiary != nil {
		if req.OtherAnnualGiftsPerBeneficiary.Cents() < 0 {
			return empty, contractjson.At("otherAnnualGiftsPerBeneficiary", errors.New("otherAnnualGiftsPerBeneficiary must be nonnegative"))
		}
		otherGiftsCents = req.OtherAnnualGiftsPerBeneficiary.Cents()
	}
	for i, treatment := range req.RequiredTreatments {
		if _, ok := education529SuperfundingExclusionMessages[treatment]; !ok {
			return empty, contractjson.At("requiredTreatments", contractjson.At(strconv.Itoa(i), fmt.Errorf("unknown required treatment %q", treatment)))
		}
	}

	contribCents := req.ContributionPerBeneficiary.Cents()
	totalContribCents, err := checkedMul64(contribCents, int64(beneficiaries))
	if err != nil {
		return empty, contractjson.At("contributionPerBeneficiary", err)
	}

	donorCount := 1
	if req.GiftSplitting {
		donorCount = 2
	}
	rulesVersion := specialist.TaxRulesInfo().RulesVersion
	issues := []Education529Issue{}
	addIssue := func(code, pointer, message string) {
		issues = append(issues, Education529Issue{
			Code:    code,
			Pointer: pointer,
			Message: message,
		})
	}
	for i, treatment := range req.RequiredTreatments {
		addIssue("unsupported_treatment", fmt.Sprintf("/requiredTreatments/%d", i), education529SuperfundingExclusionMessages[treatment])
	}

	annualExclPerDonor, ok := specialist.AnnualGiftExclusionCents(req.TaxYear)
	if !ok {
		addIssue("unsupported_year", "/taxYear", fmt.Sprintf("Tax year %d is outside the supported federal gift-tax exclusion rules edition.", req.TaxYear))
		sortEducation529Issues(issues)
		return Education529SuperfundingResult{
			Status:                     "unsupported",
			TaxYear:                    req.TaxYear,
			RulesVersion:               rulesVersion,
			GiftSplitting:              req.GiftSplitting,
			DonorCount:                 donorCount,
			BeneficiaryCount:           beneficiaries,
			Issues:                     issues,
			Exclusions:                 slices.Clone(education529SuperfundingExclusions),
			ContributionPerBeneficiary: USDFromCents(contribCents),
			TotalContribution:          USDFromCents(totalContribCents),
			AnnualSchedule:             []Education529SuperfundingYearRow{},
			EstateInclusionSchedule:    []Education529EstateInclusionRow{},
		}, nil
	}

	annualExclPerBeneficiary := annualExclPerDonor * int64(donorCount)
	fiveYearMaxPerDonor := annualExclPerDonor * specialist.Superfunding529ElectionYears
	fiveYearMaxPerBeneficiary := annualExclPerBeneficiary * specialist.Superfunding529ElectionYears

	// IRC §529(c)(2)(B): 5-year ratable election applies when the 529
	// contribution exceeds the annual gift tax exclusion. Up to 5x the annual
	// exclusion is spread ratably across years 1-5; any amount above 5x is
	// reported immediately as a Year 1 gift on Form 709.
	electionApplied := contribCents > annualExclPerBeneficiary
	var electedCents, immediateExcessCents int64
	var allocatedElected [specialist.Superfunding529ElectionYears]int64
	if electionApplied {
		electedCents = min(contribCents, fiveYearMaxPerBeneficiary)
		immediateExcessCents = contribCents - electedCents
		base := electedCents / specialist.Superfunding529ElectionYears
		rem := electedCents % specialist.Superfunding529ElectionYears
		for i := range specialist.Superfunding529ElectionYears {
			allocatedElected[i] = base
			if int64(i) < rem {
				allocatedElected[i]++
			}
		}
	}

	annualSchedule := make([]Education529SuperfundingYearRow, 0, specialist.Superfunding529ElectionYears)
	var totalTaxablePerBeneficiary int64
	year1Taxable := false
	for i := range specialist.Superfunding529ElectionYears {
		yearNum := i + 1
		basis := "projected_flat"
		if i == 0 {
			basis = "statutory"
		}
		var immExcess, reported529 int64
		if electionApplied {
			if i == 0 {
				immExcess = immediateExcessCents
			}
			reported529, err = checkedAdd64(allocatedElected[i], immExcess)
			if err != nil {
				return empty, err
			}
		} else if i == 0 {
			reported529 = contribCents
		}
		totalGifts, err := checkedAdd64(reported529, otherGiftsCents)
		if err != nil {
			return empty, err
		}
		var remExcl, taxable int64
		if totalGifts <= annualExclPerBeneficiary {
			remExcl = annualExclPerBeneficiary - totalGifts
		} else {
			taxable = totalGifts - annualExclPerBeneficiary
			if i == 0 {
				year1Taxable = true
			}
		}
		totalTaxablePerBeneficiary, err = checkedAdd64(totalTaxablePerBeneficiary, taxable)
		if err != nil {
			return empty, err
		}
		annualSchedule = append(annualSchedule, Education529SuperfundingYearRow{
			YearNumber:                             yearNum,
			TaxYear:                                req.TaxYear + i,
			ExclusionBasis:                         basis,
			AnnualExclusionPerBeneficiary:          USDFromCents(annualExclPerBeneficiary),
			AllocatedElected529GiftPerBeneficiary:  USDFromCents(allocatedElected[i]),
			ImmediateExcess529GiftPerBeneficiary:   USDFromCents(immExcess),
			Reported529GiftPerBeneficiary:          USDFromCents(reported529),
			OtherGiftsPerBeneficiary:               USDFromCents(otherGiftsCents),
			TotalGiftsPerBeneficiary:               USDFromCents(totalGifts),
			RemainingAnnualExclusionPerBeneficiary: USDFromCents(remExcl),
			TaxableGiftPerBeneficiary:              USDFromCents(taxable),
		})
	}

	totalTaxableGift, err := checkedMul64(totalTaxablePerBeneficiary, int64(beneficiaries))
	if err != nil {
		return empty, err
	}

	// IRC §529(c)(4)(C): if a donor dies before the close of the 5-year period,
	// the portion of the elected contribution properly allocable to calendar
	// years after the year of death is included in the deceased donor's gross
	// estate. Completed gifts (years 1..deathYear plus any Year 1 excess above
	// 5x) remain outside the estate.
	estateSchedule := make([]Education529EstateInclusionRow, 0, specialist.Superfunding529ElectionYears)
	for i := range specialist.Superfunding529ElectionYears {
		yearNum := i + 1
		remainingYears := specialist.Superfunding529ElectionYears - yearNum
		var combinedInclusion int64
		if electionApplied {
			for j := i + 1; j < specialist.Superfunding529ElectionYears; j++ {
				combinedInclusion += allocatedElected[j]
			}
		}
		completedGift := contribCents - combinedInclusion
		perDonorInclusion := combinedInclusion
		if donorCount == 2 && combinedInclusion > 0 {
			perDonorInclusion, err = roundHalfAwayFromZero(big.NewInt(combinedInclusion), big.NewInt(2))
			if err != nil {
				return empty, err
			}
		}
		totalPerDonor, err := checkedMul64(perDonorInclusion, int64(beneficiaries))
		if err != nil {
			return empty, err
		}
		totalCombined, err := checkedMul64(combinedInclusion, int64(beneficiaries))
		if err != nil {
			return empty, err
		}
		estateSchedule = append(estateSchedule, Education529EstateInclusionRow{
			YearNumber:                            yearNum,
			DeathTaxYear:                          req.TaxYear + i,
			RemainingPostDeathYears:               remainingYears,
			CompletedGiftPerBeneficiary:           USDFromCents(completedGift),
			EstateInclusionPerDonorPerBeneficiary: USDFromCents(perDonorInclusion),
			CombinedEstateInclusionPerBeneficiary: USDFromCents(combinedInclusion),
			TotalEstateInclusionPerDonor:          USDFromCents(totalPerDonor),
			TotalCombinedEstateInclusion:          USDFromCents(totalCombined),
		})
	}

	form709Required := electionApplied || year1Taxable || (req.GiftSplitting && (contribCents > 0 || otherGiftsCents > 0))
	status := "complete"
	if len(issues) > 0 {
		status = "unsupported"
		sortEducation529Issues(issues)
	}

	return Education529SuperfundingResult{
		Status:                             status,
		TaxYear:                            req.TaxYear,
		RulesVersion:                       rulesVersion,
		GiftSplitting:                      req.GiftSplitting,
		DonorCount:                         donorCount,
		BeneficiaryCount:                   beneficiaries,
		ElectionApplied:                    electionApplied,
		Form709Required:                    form709Required,
		Issues:                             issues,
		Exclusions:                         slices.Clone(education529SuperfundingExclusions),
		AnnualExclusionPerDonor:            knownUSD(annualExclPerDonor),
		AnnualExclusionPerBeneficiary:      knownUSD(annualExclPerBeneficiary),
		FiveYearMaxPerDonor:                knownUSD(fiveYearMaxPerDonor),
		FiveYearMaxPerBeneficiary:          knownUSD(fiveYearMaxPerBeneficiary),
		ContributionPerBeneficiary:         USDFromCents(contribCents),
		TotalContribution:                  USDFromCents(totalContribCents),
		ElectedAmountPerBeneficiary:        knownUSD(electedCents),
		ImmediateYear1ExcessPerBeneficiary: knownUSD(immediateExcessCents),
		TotalTaxableGiftPerBeneficiary:     knownUSD(totalTaxablePerBeneficiary),
		TotalTaxableGift:                   knownUSD(totalTaxableGift),
		AnnualSchedule:                     annualSchedule,
		EstateInclusionSchedule:            estateSchedule,
	}, nil
}

func checkedMul64(a, b int64) (int64, error) {
	if a == 0 || b == 0 {
		return 0, nil
	}
	res := new(big.Int).Mul(big.NewInt(a), big.NewInt(b))
	if !res.IsInt64() {
		return 0, contractjson.Invalid(errors.New("arithmetic overflow"))
	}
	if res.Int64() == math.MinInt64 && a == -1 && b == math.MinInt64 {
		return 0, contractjson.Invalid(errors.New("arithmetic overflow"))
	}
	return res.Int64(), nil
}
