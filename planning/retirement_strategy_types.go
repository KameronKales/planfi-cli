package planning

import (
	"errors"
	"strings"

	"github.com/KameronKales/planfi-cli/internal/contractjson"
)

// Withdrawal order elections for CompareRetirementStrategy.
const (
	RetirementWithdrawalTaxableFirst = "taxable_first"
	RetirementWithdrawalPretaxFirst  = "pretax_first"
	RetirementWithdrawalProRata      = "pro_rata"
)

// Roth conversion tax payment elections for CompareRetirementStrategy.
const (
	RetirementConversionTaxOutside  = "outside"
	RetirementConversionTaxWithhold = "withhold"
)

// Roth conversion binding cap reason vocabulary for RetirementStrategyYearRow.
const (
	RetirementRothCapNone            = "none"
	RetirementRothCapBracket         = "bracket"
	RetirementRothCapIRMAA           = "irmaa"
	RetirementRothCapACA             = "aca"
	RetirementRothCapAnnualCap       = "annual_cap"
	RetirementRothCapAffordability   = "affordability"
	RetirementRothCapPretaxExhausted = "pretax_exhausted"
)

const (
	retirementStrategyDefaultPretaxTerminalBps  = 2200
	retirementStrategyDefaultTaxableTerminalBps = 0
)

var retirementStrategyExclusions = []string{
	"state_tax",
	"niit",
	"itemized_deductions",
	"irmaa_appeal",
	"early_withdrawal_penalty",
	"short_term_gains",
}

var retirementStrategyExclusionMessages = map[string]string{
	"state_tax":                "State and local income taxes are excluded from compare-retirement-strategy.",
	"niit":                     "Net Investment Income Tax (3.8% NIIT, IRC §1411) is excluded from compare-retirement-strategy.",
	"itemized_deductions":      "Itemized deductions are excluded; only the federal standard, age-65+ additional, and 2025-2028 OBBBA senior deductions are modeled.",
	"irmaa_appeal":             "Medicare IRMAA life-changing-event appeals (Form SSA-44) are excluded from compare-retirement-strategy.",
	"early_withdrawal_penalty": "Pre-59½ 10% early distribution penalties (IRC §72(t)) and non-qualified Roth earnings ordering are excluded from compare-retirement-strategy.",
	"short_term_gains":         "Short-term capital gains taxation is excluded; all realized taxable brokerage gains are treated as long-term capital gains (0%/15%/20%).",
}

// RetirementStrategyRequest compares 1 to 8 multi-year retirement drawdown
// strategies over a 1 to 40 calendar year horizon. Supply either Scenario (for
// saved household reads via (*Household).CompareRetirementStrategy) or Household
// (for standalone inline evaluation), never both.
type RetirementStrategyRequest struct {
	Scenario               string                            `json:"scenario,omitempty"`
	Household              *RetirementStrategyHousehold      `json:"household,omitempty"`
	TaxableBasis           *USD                              `json:"taxableBasis,omitempty"`
	FirstCalendarYear      *int                              `json:"firstCalendarYear,omitempty"`
	Years                  *int                              `json:"years,omitempty"`
	InflationBps           *int                              `json:"inflationBps,omitempty"`
	HealthcareInflationBps *int                              `json:"healthcareInflationBps,omitempty"`
	IRMAAIndexing          string                            `json:"irmaaIndexing,omitempty"`
	PriorMAGI              []RetirementStrategyPriorMAGI     `json:"priorMagi,omitempty"`
	Medicare               *RetirementStrategyMedicareConfig `json:"medicare,omitempty"`
	ACA                    *RetirementStrategyACAConfig      `json:"aca,omitempty"`
	TerminalTaxRates       *RetirementStrategyTerminalRates  `json:"terminalTaxRates,omitempty"`
	Strategies             []RetirementStrategyConfig        `json:"strategies"`
	RequiredTaxTreatments  []string                          `json:"requiredTaxTreatments,omitempty"`
}

// RetirementStrategyHousehold supplies inline household balances, spending,
// income, Social Security, and optional Medicare/ACA coverage inputs.
type RetirementStrategyHousehold struct {
	FilingStatus               string                             `json:"filingStatus"`
	TaxpayerBirthDates         []string                           `json:"taxpayerBirthDates"`
	BaseAnnualSpending         USD                                `json:"baseAnnualSpending"`
	OtherOrdinaryIncome        *USD                               `json:"otherOrdinaryIncome,omitempty"`
	OtherOrdinaryIncomeIndexed bool                               `json:"otherOrdinaryIncomeIndexed,omitempty"`
	TaxExemptInterest          *USD                               `json:"taxExemptInterest,omitempty"`
	Cash                       *USD                               `json:"cash,omitempty"`
	CashReturnBps              int                                `json:"cashReturnBps,omitempty"`
	Taxable                    *USD                               `json:"taxable,omitempty"`
	TaxableBasis               *USD                               `json:"taxableBasis,omitempty"`
	TaxableReturnBps           int                                `json:"taxableReturnBps,omitempty"`
	PretaxAccounts             []RetirementStrategyPretaxAccount  `json:"pretaxAccounts,omitempty"`
	Roth                       *USD                               `json:"roth,omitempty"`
	RothReturnBps              int                                `json:"rothReturnBps,omitempty"`
	SocialSecurity             []RetirementStrategySocialSecurity `json:"socialSecurity,omitempty"`
	Medicare                   *RetirementStrategyMedicareConfig  `json:"medicare,omitempty"`
	ACA                        *RetirementStrategyACAConfig       `json:"aca,omitempty"`
}

// RetirementStrategyPretaxAccount describes one fully pretax retirement account
// subject to per-owner IRS Pub. 590-B Table II/III RMDs.
type RetirementStrategyPretaxAccount struct {
	ID                   string `json:"id"`
	BirthYear            int    `json:"birthYear"`
	PriorDecemberBalance USD    `json:"priorDecemberBalance"`
	AnnualReturnBps      int    `json:"annualReturnBps,omitempty"`
	SoleSpouseBirthYear  *int   `json:"soleSpouseBirthYear,omitempty"`
}

// RetirementStrategySocialSecurity describes one Social Security benefit stream,
// specified either directly (annualBenefit + startYear) or via SSA Title II PIA
// parameters (birthDate + monthlyPia + claimAgeMonths).
type RetirementStrategySocialSecurity struct {
	ID             string `json:"id"`
	AnnualBenefit  *USD   `json:"annualBenefit,omitempty"`
	StartYear      *int   `json:"startYear,omitempty"`
	StartMonth     *int   `json:"startMonth,omitempty"`
	BirthDate      string `json:"birthDate,omitempty"`
	MonthlyPIA     *USD   `json:"monthlyPia,omitempty"`
	ClaimAgeMonths *int   `json:"claimAgeMonths,omitempty"`
	COLABps        *int   `json:"colaBps,omitempty"`
}

// RetirementStrategyMedicareConfig defines Medicare enrollees subject to the
// 2-year MAGI lookback IRMAA surcharge schedule.
type RetirementStrategyMedicareConfig struct {
	Enrollees []RetirementStrategyMedicareEnrollee `json:"enrollees"`
}

// RetirementStrategyMedicareEnrollee identifies one Medicare enrollee and the
// first calendar year their coverage is active.
type RetirementStrategyMedicareEnrollee struct {
	PersonID  string `json:"personId"`
	StartYear int    `json:"startYear"`
}

// RetirementStrategyACAConfig defines pre-Medicare ACA Marketplace coverage and
// quoted annual premiums used to model Form 8962 PTC and the 400% FPL cliff.
type RetirementStrategyACAConfig struct {
	StartYear               int    `json:"startYear"`
	EndYear                 int    `json:"endYear"`
	State                   string `json:"state"`
	HouseholdSize           int    `json:"householdSize"`
	AnnualBenchmarkPremium  USD    `json:"annualBenchmarkPremium"`
	AnnualEnrollmentPremium USD    `json:"annualEnrollmentPremium"`
}

// RetirementStrategyPriorMAGI supplies historical calendar-year MAGI for
// 2-year Medicare IRMAA lookback in years 0 and 1 of the projection.
type RetirementStrategyPriorMAGI struct {
	IncomeYear int `json:"incomeYear"`
	MAGI       USD `json:"magi"`
}

// RetirementStrategyTerminalRates defines assumed terminal embedded tax rates
// (in basis points) applied to ending pretax balances and unrealized taxable
// brokerage gains when computing endingAfterTaxWealth.
type RetirementStrategyTerminalRates struct {
	PretaxRateBps      int `json:"pretaxRateBps"`
	TaxableGainRateBps int `json:"taxableGainRateBps"`
}

// RetirementStrategyConfig defines one candidate retirement drawdown strategy
// to compare against strategies[0] (the baseline).
type RetirementStrategyConfig struct {
	ID                      string                         `json:"id"`
	Name                    string                         `json:"name,omitempty"`
	WithdrawalOrder         string                         `json:"withdrawalOrder"`
	RothConversion          *RetirementStrategyRothConfig  `json:"rothConversion,omitempty"`
	SocialSecurityOverrides []RetirementStrategySSOverride `json:"socialSecurityOverrides,omitempty"`
}

// RetirementStrategyRothConfig configures an optional multi-year bracket-filling
// Roth conversion ladder and its IRMAA/ACA/annual-cap guardrails.
type RetirementStrategyRothConfig struct {
	StartYear            *int   `json:"startYear,omitempty"`
	EndYear              *int   `json:"endYear,omitempty"`
	TargetBracketRateBps *int   `json:"targetBracketRateBps,omitempty"`
	MaxAnnualConversion  *USD   `json:"maxAnnualConversion,omitempty"`
	AvoidIRMAATier       int    `json:"avoidIrmaaTier,omitempty"`
	AvoidACACliff        bool   `json:"avoidAcaCliff,omitempty"`
	ConversionTaxSource  string `json:"conversionTaxSource,omitempty"`
}

// RetirementStrategySSOverride overrides claimAgeMonths for a PIA-configured
// Social Security beneficiary within a single strategy.
type RetirementStrategySSOverride struct {
	BeneficiaryID  string `json:"beneficiaryId"`
	ClaimAgeMonths int    `json:"claimAgeMonths"`
}

// UnmarshalJSON strictly decodes RetirementStrategyRequest, rejecting unknown
// fields, duplicate keys, nulls, and blank optional string fields.
func (r *RetirementStrategyRequest) UnmarshalJSON(raw []byte) error {
	var wire struct {
		Scenario               *string                           `json:"scenario,omitempty"`
		Household              *RetirementStrategyHousehold      `json:"household,omitempty"`
		TaxableBasis           *USD                              `json:"taxableBasis,omitempty"`
		FirstCalendarYear      *int                              `json:"firstCalendarYear,omitempty"`
		Years                  *int                              `json:"years,omitempty"`
		InflationBps           *int                              `json:"inflationBps,omitempty"`
		HealthcareInflationBps *int                              `json:"healthcareInflationBps,omitempty"`
		IRMAAIndexing          *string                           `json:"irmaaIndexing,omitempty"`
		PriorMAGI              []RetirementStrategyPriorMAGI     `json:"priorMagi,omitempty"`
		Medicare               *RetirementStrategyMedicareConfig `json:"medicare,omitempty"`
		ACA                    *RetirementStrategyACAConfig      `json:"aca,omitempty"`
		TerminalTaxRates       *RetirementStrategyTerminalRates  `json:"terminalTaxRates,omitempty"`
		Strategies             []RetirementStrategyConfig        `json:"strategies"`
		RequiredTaxTreatments  []string                          `json:"requiredTaxTreatments,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	hasScenario := wire.Scenario != nil
	if hasScenario && strings.TrimSpace(*wire.Scenario) == "" {
		return contractjson.At("scenario", errors.New("scenario must be nonblank"))
	}
	if hasScenario && wire.Household != nil {
		return contractjson.At("scenario", errors.New("supply either scenario or household, not both"))
	}
	if !hasScenario && wire.Household == nil {
		return contractjson.At("household", errors.New("supply either household or scenario"))
	}
	scenario := ""
	if wire.Scenario != nil {
		scenario = *wire.Scenario
	}
	irmaaIndexing := ""
	if wire.IRMAAIndexing != nil {
		if strings.TrimSpace(*wire.IRMAAIndexing) == "" {
			return contractjson.At("irmaaIndexing", errors.New("irmaaIndexing must be projected_indexed or frozen_2027"))
		}
		irmaaIndexing = *wire.IRMAAIndexing
	}
	*r = RetirementStrategyRequest{
		Scenario:               scenario,
		Household:              wire.Household,
		TaxableBasis:           wire.TaxableBasis,
		FirstCalendarYear:      wire.FirstCalendarYear,
		Years:                  wire.Years,
		InflationBps:           wire.InflationBps,
		HealthcareInflationBps: wire.HealthcareInflationBps,
		IRMAAIndexing:          irmaaIndexing,
		PriorMAGI:              wire.PriorMAGI,
		Medicare:               wire.Medicare,
		ACA:                    wire.ACA,
		TerminalTaxRates:       wire.TerminalTaxRates,
		Strategies:             wire.Strategies,
		RequiredTaxTreatments:  wire.RequiredTaxTreatments,
	}
	return nil
}

// UnmarshalJSON strictly decodes RetirementStrategyHousehold.
func (h *RetirementStrategyHousehold) UnmarshalJSON(raw []byte) error {
	type wire RetirementStrategyHousehold
	return contractjson.Object(raw, (*wire)(h))
}

// UnmarshalJSON strictly decodes RetirementStrategyPretaxAccount.
func (a *RetirementStrategyPretaxAccount) UnmarshalJSON(raw []byte) error {
	type wire RetirementStrategyPretaxAccount
	return contractjson.Object(raw, (*wire)(a))
}

// UnmarshalJSON strictly decodes RetirementStrategySocialSecurity.
func (s *RetirementStrategySocialSecurity) UnmarshalJSON(raw []byte) error {
	var wire struct {
		ID             string  `json:"id"`
		AnnualBenefit  *USD    `json:"annualBenefit,omitempty"`
		StartYear      *int    `json:"startYear,omitempty"`
		StartMonth     *int    `json:"startMonth,omitempty"`
		BirthDate      *string `json:"birthDate,omitempty"`
		MonthlyPIA     *USD    `json:"monthlyPia,omitempty"`
		ClaimAgeMonths *int    `json:"claimAgeMonths,omitempty"`
		COLABps        *int    `json:"colaBps,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	birthDate := ""
	if wire.BirthDate != nil {
		if strings.TrimSpace(*wire.BirthDate) == "" {
			return contractjson.At("birthDate", errors.New("expected Gregorian date YYYY-MM-DD"))
		}
		birthDate = *wire.BirthDate
	}
	*s = RetirementStrategySocialSecurity{
		ID:             wire.ID,
		AnnualBenefit:  wire.AnnualBenefit,
		StartYear:      wire.StartYear,
		StartMonth:     wire.StartMonth,
		BirthDate:      birthDate,
		MonthlyPIA:     wire.MonthlyPIA,
		ClaimAgeMonths: wire.ClaimAgeMonths,
		COLABps:        wire.COLABps,
	}
	return nil
}

// UnmarshalJSON strictly decodes RetirementStrategyMedicareConfig.
func (m *RetirementStrategyMedicareConfig) UnmarshalJSON(raw []byte) error {
	type wire RetirementStrategyMedicareConfig
	return contractjson.Object(raw, (*wire)(m))
}

// UnmarshalJSON strictly decodes RetirementStrategyMedicareEnrollee.
func (e *RetirementStrategyMedicareEnrollee) UnmarshalJSON(raw []byte) error {
	type wire RetirementStrategyMedicareEnrollee
	return contractjson.Object(raw, (*wire)(e))
}

// UnmarshalJSON strictly decodes RetirementStrategyACAConfig.
func (a *RetirementStrategyACAConfig) UnmarshalJSON(raw []byte) error {
	type wire RetirementStrategyACAConfig
	return contractjson.Object(raw, (*wire)(a))
}

// UnmarshalJSON strictly decodes RetirementStrategyPriorMAGI.
func (p *RetirementStrategyPriorMAGI) UnmarshalJSON(raw []byte) error {
	type wire RetirementStrategyPriorMAGI
	return contractjson.Object(raw, (*wire)(p))
}

// UnmarshalJSON strictly decodes RetirementStrategyTerminalRates, applying
// documented defaults (pretaxRateBps: 2200, taxableGainRateBps: 0) for omitted
// optional keys.
func (t *RetirementStrategyTerminalRates) UnmarshalJSON(raw []byte) error {
	var wire struct {
		PretaxRateBps      *int `json:"pretaxRateBps,omitempty"`
		TaxableGainRateBps *int `json:"taxableGainRateBps,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	pretax := retirementStrategyDefaultPretaxTerminalBps
	if wire.PretaxRateBps != nil {
		pretax = *wire.PretaxRateBps
	}
	taxableGain := retirementStrategyDefaultTaxableTerminalBps
	if wire.TaxableGainRateBps != nil {
		taxableGain = *wire.TaxableGainRateBps
	}
	*t = RetirementStrategyTerminalRates{
		PretaxRateBps:      pretax,
		TaxableGainRateBps: taxableGain,
	}
	return nil
}

// UnmarshalJSON strictly decodes RetirementStrategyConfig.
func (c *RetirementStrategyConfig) UnmarshalJSON(raw []byte) error {
	type wire RetirementStrategyConfig
	return contractjson.Object(raw, (*wire)(c))
}

// UnmarshalJSON strictly decodes RetirementStrategyRothConfig.
func (c *RetirementStrategyRothConfig) UnmarshalJSON(raw []byte) error {
	var wire struct {
		StartYear            *int    `json:"startYear,omitempty"`
		EndYear              *int    `json:"endYear,omitempty"`
		TargetBracketRateBps *int    `json:"targetBracketRateBps,omitempty"`
		MaxAnnualConversion  *USD    `json:"maxAnnualConversion,omitempty"`
		AvoidIRMAATier       int     `json:"avoidIrmaaTier,omitempty"`
		AvoidACACliff        bool    `json:"avoidAcaCliff,omitempty"`
		ConversionTaxSource  *string `json:"conversionTaxSource,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	taxSource := ""
	if wire.ConversionTaxSource != nil {
		if strings.TrimSpace(*wire.ConversionTaxSource) == "" {
			return contractjson.At("conversionTaxSource", errors.New("conversionTaxSource must be outside or withhold"))
		}
		taxSource = *wire.ConversionTaxSource
	}
	*c = RetirementStrategyRothConfig{
		StartYear:            wire.StartYear,
		EndYear:              wire.EndYear,
		TargetBracketRateBps: wire.TargetBracketRateBps,
		MaxAnnualConversion:  wire.MaxAnnualConversion,
		AvoidIRMAATier:       wire.AvoidIRMAATier,
		AvoidACACliff:        wire.AvoidACACliff,
		ConversionTaxSource:  taxSource,
	}
	return nil
}

// UnmarshalJSON strictly decodes RetirementStrategySSOverride.
func (o *RetirementStrategySSOverride) UnmarshalJSON(raw []byte) error {
	type wire RetirementStrategySSOverride
	return contractjson.Object(raw, (*wire)(o))
}

// RetirementStrategyResult reports the multi-year drawdown comparison across
// strategies, statutory vs projected tax years, exclusions, and any blocking
// unsupported or insufficient_input issues.
type RetirementStrategyResult struct {
	Status             string                          `json:"status"`
	RulesVersion       string                          `json:"rulesVersion"`
	FirstCalendarYear  int                             `json:"firstCalendarYear,omitempty"`
	Years              int                             `json:"years,omitempty"`
	BaselineStrategyID string                          `json:"baselineStrategyId,omitempty"`
	StatutoryTaxYears  []int                           `json:"statutoryTaxYears"`
	ProjectedTaxYears  []int                           `json:"projectedTaxYears"`
	TerminalTaxRates   RetirementStrategyTerminalRates `json:"terminalTaxRates"`
	Exclusions         []string                        `json:"exclusions"`
	Issues             []RetirementStrategyIssue       `json:"issues"`
	Strategies         []RetirementStrategyOutcome     `json:"strategies"`
}

// RetirementStrategyIssue identifies an unsupported tax treatment, filing
// status, or missing required input blocking a complete comparison.
type RetirementStrategyIssue struct {
	Code    string `json:"code"`
	Pointer string `json:"pointer"`
	Message string `json:"message"`
}

// RetirementStrategyOutcome reports the lifetime summary, delta vs baseline,
// and ascending calendar-year ledger rows for one strategy.
type RetirementStrategyOutcome struct {
	ID              string                      `json:"id"`
	Name            string                      `json:"name,omitempty"`
	WithdrawalOrder string                      `json:"withdrawalOrder"`
	Summary         RetirementStrategySummary   `json:"summary"`
	DeltaVsBaseline RetirementStrategyDelta     `json:"deltaVsBaseline"`
	Years           []RetirementStrategyYearRow `json:"years"`
}

// RetirementStrategySummary aggregates lifetime totals, shortfall status, and
// nominal/real terminal wealth for one strategy.
type RetirementStrategySummary struct {
	TotalSpendingTarget        USD  `json:"totalSpendingTarget"`
	TotalSpendingFunded        USD  `json:"totalSpendingFunded"`
	TotalSpendingShortfall     USD  `json:"totalSpendingShortfall"`
	FirstShortfallYear         *int `json:"firstShortfallYear,omitempty"`
	TotalFederalIncomeTax      USD  `json:"totalFederalIncomeTax"`
	TotalIRMAASurcharge        USD  `json:"totalIrmaaSurcharge"`
	TotalACANetPremium         USD  `json:"totalAcaNetPremium"`
	TotalRMD                   USD  `json:"totalRmd"`
	TotalRothConversions       USD  `json:"totalRothConversions"`
	TotalSocialSecurityGross   USD  `json:"totalSocialSecurityGross"`
	TotalSocialSecurityTaxable USD  `json:"totalSocialSecurityTaxable"`
	IRMAACliffYears            int  `json:"irmaaCliffYears"`
	ACACliffYears              int  `json:"acaCliffYears"`
	EndingCash                 USD  `json:"endingCash"`
	EndingTaxable              USD  `json:"endingTaxable"`
	EndingTaxableBasis         USD  `json:"endingTaxableBasis"`
	EndingPretax               USD  `json:"endingPretax"`
	EndingRoth                 USD  `json:"endingRoth"`
	EndingGrossWealth          USD  `json:"endingGrossWealth"`
	EndingAfterTaxWealth       USD  `json:"endingAfterTaxWealth"`
	EndingAfterTaxWealthReal   USD  `json:"endingAfterTaxWealthReal"`
}

// RetirementStrategyDelta reports signed differences (strategy minus baseline)
// for key lifetime metrics.
type RetirementStrategyDelta struct {
	SpendingShortfall    USD `json:"spendingShortfall"`
	FederalIncomeTax     USD `json:"federalIncomeTax"`
	IRMAASurcharge       USD `json:"irmaaSurcharge"`
	ACANetPremium        USD `json:"acaNetPremium"`
	EndingGrossWealth    USD `json:"endingGrossWealth"`
	EndingAfterTaxWealth USD `json:"endingAfterTaxWealth"`
}

// RetirementStrategyTaxRuleBasis tags whether each tax and cliff component in
// a calendar year uses enacted statutory tables or projected inflation indexing.
type RetirementStrategyTaxRuleBasis struct {
	FederalBrackets string `json:"federalBrackets"`
	SeniorDeduction string `json:"seniorDeduction"`
	SocialSecurity  string `json:"socialSecurity"`
	IRMAA           string `json:"irmaa"`
	ACA             string `json:"aca"`
}

// RetirementStrategyYearRow records the complete integer-cent cash flow, tax,
// Social Security, RMD, IRMAA/ACA, and ending balance ledger for one calendar year.
type RetirementStrategyYearRow struct {
	CalendarYear               int                            `json:"calendarYear"`
	TaxRuleBasis               RetirementStrategyTaxRuleBasis `json:"taxRuleBasis"`
	SpendingTarget             USD                            `json:"spendingTarget"`
	SpendingFunded             USD                            `json:"spendingFunded"`
	SpendingShortfall          USD                            `json:"spendingShortfall"`
	OtherOrdinaryIncome        USD                            `json:"otherOrdinaryIncome"`
	SocialSecurityGross        USD                            `json:"socialSecurityGross"`
	SocialSecurityTaxable      USD                            `json:"socialSecurityTaxable"`
	RMDTotal                   USD                            `json:"rmdTotal"`
	CashWithdrawal             USD                            `json:"cashWithdrawal"`
	TaxableWithdrawal          USD                            `json:"taxableWithdrawal"`
	RealizedLTCG               USD                            `json:"realizedLtcg"`
	PretaxVoluntaryWithdrawal  USD                            `json:"pretaxVoluntaryWithdrawal"`
	RothWithdrawal             USD                            `json:"rothWithdrawal"`
	RothConversion             USD                            `json:"rothConversion"`
	RothConversionCapReason    string                         `json:"rothConversionCapReason"`
	MAGI                       USD                            `json:"magi"`
	StandardAndSeniorDeduction USD                            `json:"standardAndSeniorDeduction"`
	OrdinaryTaxableIncome      USD                            `json:"ordinaryTaxableIncome"`
	LTCGTaxableIncome          USD                            `json:"ltcgTaxableIncome"`
	FederalOrdinaryTax         USD                            `json:"federalOrdinaryTax"`
	FederalLTCGTax             USD                            `json:"federalLtcgTax"`
	FederalTotalTax            USD                            `json:"federalTotalTax"`
	IRMAALookbackYear          int                            `json:"irmaaLookbackYear,omitempty"`
	IRMAALookbackMAGI          *USD                           `json:"irmaaLookbackMagi,omitempty"`
	IRMAATier                  int                            `json:"irmaaTier"`
	IRMAASurcharge             USD                            `json:"irmaaSurcharge"`
	ACAGrossPremium            USD                            `json:"acaGrossPremium"`
	ACACredit                  USD                            `json:"acaCredit"`
	ACANetPremium              USD                            `json:"acaNetPremium"`
	ACACliffCrossed            bool                           `json:"acaCliffCrossed"`
	SurplusReinvested          USD                            `json:"surplusReinvested"`
	EndingCash                 USD                            `json:"endingCash"`
	EndingTaxable              USD                            `json:"endingTaxable"`
	EndingTaxableBasis         USD                            `json:"endingTaxableBasis"`
	EndingPretax               USD                            `json:"endingPretax"`
	EndingRoth                 USD                            `json:"endingRoth"`
}
