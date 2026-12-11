package planning

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/big"
	"strconv"
	"strings"
	"time"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/invest"
	"github.com/KameronKales/planfi-cli/internal/specialist"
)

const (
	hsaStrategySupportedYear          = 2026
	hsaRateMillionthsScale            = 1_000_000
	hsaMaxPayrollFICAMillion          = 76_500  // 0.0765
	hsaMaxMedicalGrowthMill           = 250_000 // 0.25
	hsaPre65PenaltyMillionths         = 200_000 // 20% IRC §223(f)(4)
	hsaTestingPeriodPenaltyMillionths = 100_000 // 10% IRC §223(b)(8)(B)(i)(II)
	hsaMedicareRetroLookbackMonths    = 6       // 42 C.F.R. §406.6(d)
	hsaDefaultMedicareAge             = 65
	hsaCatchUpAge                     = 55
)

var (
	hsaBigMillion = big.NewInt(hsaRateMillionthsScale)
	hsaBigTwo     = big.NewInt(2)
)

var hsaStrategyExclusions = []string{
	"state_tax",
	"niit",
	"spousal_hsa_allocation",
	"last_month_rule",
	"medicare_retroactive_lookback",
	"contribution_limit_indexing",
	"itemized_medical_deduction",
}

var hsaStrategyExclusionMessages = map[string]string{
	"state_tax":                     "State and local income or capital-gains taxes are excluded from compare-hsa-strategy.",
	"niit":                          "Net Investment Income Tax (3.8% NIIT, IRC §1411) is excluded from compare-hsa-strategy.",
	"spousal_hsa_allocation":        "Split spousal family HSA contribution caps and separate spouse catch-up contributions are excluded from compare-hsa-strategy.",
	"last_month_rule":               "The IRC §223(b)(8) last-month full-contribution rule and 12-month testing period are excluded unless lastMonthRule is supplied; compare-hsa-strategy defaults to monthly proration.",
	"medicare_retroactive_lookback": "Automatic 6-month retroactive Medicare Part A lookback is excluded unless medicarePartAEffectiveMonth is supplied; otherwise supply firstYearEligibleMonths or adjust medicareEnrollmentAge explicitly.",
	"contribution_limit_indexing":   "Future-year statutory HSA limit inflation indexing is excluded; annual caps remain pinned to the reviewed 2026 IRS edition.",
	"itemized_medical_deduction":    "IRC §213 itemized medical expense deductions above 7.5% of AGI are excluded from compare-hsa-strategy.",
}

var hsaValidUSStates = map[string]bool{
	"AL": true, "AK": true, "AZ": true, "AR": true, "CA": true,
	"CO": true, "CT": true, "DE": true, "DC": true, "FL": true,
	"GA": true, "HI": true, "ID": true, "IL": true, "IN": true,
	"IA": true, "KS": true, "KY": true, "LA": true, "ME": true,
	"MD": true, "MA": true, "MI": true, "MN": true, "MS": true,
	"MO": true, "MT": true, "NE": true, "NV": true, "NH": true,
	"NJ": true, "NM": true, "NY": true, "NC": true, "ND": true,
	"OH": true, "OK": true, "OR": true, "PA": true, "RI": true,
	"SC": true, "SD": true, "TN": true, "TX": true, "UT": true,
	"VT": true, "VA": true, "WA": true, "WV": true, "WI": true,
	"WY": true,
}

// HSALastMonthRuleInput opts into the IRC §223(b)(8) last-month
// full-contribution rule and 12-month testing period (December 1 of Year 1
// through December 31 of Year 2).
type HSALastMonthRuleInput struct {
	EligibleDec1           bool `json:"eligibleDec1"`
	SatisfiesTestingPeriod bool `json:"satisfiesTestingPeriod"`
}

func (l *HSALastMonthRuleInput) UnmarshalJSON(raw []byte) error {
	type wire HSALastMonthRuleInput
	return contractjson.Object(raw, (*wire)(l))
}

// HSAStrategySpouseInput supplies the second spouse's HSA parameters under
// family HDHP coverage so Form 8889 joint family limit splitting and separate
// age-55+ catch-up contributions are enforced per spouse's own HSA.
type HSAStrategySpouseInput struct {
	OwnerAge                    int                    `json:"ownerAge"`
	FirstYearEligibleMonths     *int                   `json:"firstYearEligibleMonths,omitempty"`
	MedicareEnrollmentAge       *int                   `json:"medicareEnrollmentAge,omitempty"`
	MedicarePartAEffectiveMonth *int                   `json:"medicarePartAEffectiveMonth,omitempty"`
	LastMonthRule               *HSALastMonthRuleInput `json:"lastMonthRule,omitempty"`
	OpeningHSABalance           *USD                   `json:"openingHsaBalance,omitempty"`
	AnnualEmployerContribution  *USD                   `json:"annualEmployerContribution,omitempty"`
	AnnualEmployeeContribution  *USD                   `json:"annualEmployeeContribution,omitempty"`
	ContributionChannel         string                 `json:"contributionChannel,omitempty"`
	PayrollFICARate             *float64               `json:"payrollFicaRate,omitempty"` // allow-float64: payroll FICA tax rate fraction in [0, 0.0765] on the 0.000001 grid
	PrimaryFamilyLimitShare     *USD                   `json:"primaryFamilyLimitShare,omitempty"`
}

func (s *HSAStrategySpouseInput) UnmarshalJSON(raw []byte) error {
	var wire struct {
		OwnerAge                    int                    `json:"ownerAge"`
		FirstYearEligibleMonths     *int                   `json:"firstYearEligibleMonths,omitempty"`
		MedicareEnrollmentAge       *int                   `json:"medicareEnrollmentAge,omitempty"`
		MedicarePartAEffectiveMonth *int                   `json:"medicarePartAEffectiveMonth,omitempty"`
		LastMonthRule               *HSALastMonthRuleInput `json:"lastMonthRule,omitempty"`
		OpeningHSABalance           *USD                   `json:"openingHsaBalance,omitempty"`
		AnnualEmployerContribution  *USD                   `json:"annualEmployerContribution,omitempty"`
		AnnualEmployeeContribution  *USD                   `json:"annualEmployeeContribution,omitempty"`
		ContributionChannel         *string                `json:"contributionChannel,omitempty"`
		PayrollFICARate             *wireHSARate           `json:"payrollFicaRate,omitempty"`
		PrimaryFamilyLimitShare     *USD                   `json:"primaryFamilyLimitShare,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	var channel string
	if wire.ContributionChannel != nil {
		if strings.TrimSpace(*wire.ContributionChannel) == "" {
			return contractjson.At("contributionChannel", errors.New("contributionChannel must be payroll_section_125 or direct_form_8889"))
		}
		channel = *wire.ContributionChannel
	}
	var fica *float64
	if wire.PayrollFICARate != nil {
		f := float64(*wire.PayrollFICARate)
		fica = &f
	}
	*s = HSAStrategySpouseInput{
		OwnerAge:                    wire.OwnerAge,
		FirstYearEligibleMonths:     wire.FirstYearEligibleMonths,
		MedicareEnrollmentAge:       wire.MedicareEnrollmentAge,
		MedicarePartAEffectiveMonth: wire.MedicarePartAEffectiveMonth,
		LastMonthRule:               wire.LastMonthRule,
		OpeningHSABalance:           wire.OpeningHSABalance,
		AnnualEmployerContribution:  wire.AnnualEmployerContribution,
		AnnualEmployeeContribution:  wire.AnnualEmployeeContribution,
		ContributionChannel:         channel,
		PayrollFICARate:             fica,
		PrimaryFamilyLimitShare:     wire.PrimaryFamilyLimitShare,
	}
	return nil
}

// HSAStrategyComparisonRequest compares paying current qualified medical expenses
// from an HSA today (spend_now) against paying out-of-pocket and investing the
// HSA for tax-free compounding and deferred reimbursement (invest_and_defer).
// Callers may pass standalone inline values or read saved household state via
// Scenario and/or HSAAccountID with (*Household).CompareHSAStrategy.
type HSAStrategyComparisonRequest struct {
	Scenario                       string                  `json:"scenario,omitempty"`
	HSAAccountID                   string                  `json:"hsaAccountId,omitempty"`
	StartYear                      *int                    `json:"startYear,omitempty"`
	OwnerAge                       *int                    `json:"ownerAge,omitempty"`
	HorizonYears                   int                     `json:"horizonYears"`
	State                          string                  `json:"state,omitempty"`
	Coverage                       string                  `json:"coverage,omitempty"`
	FirstYearEligibleMonths        *int                    `json:"firstYearEligibleMonths,omitempty"`
	MedicareEnrollmentAge          *int                    `json:"medicareEnrollmentAge,omitempty"`
	MedicarePartAEffectiveMonth    *int                    `json:"medicarePartAEffectiveMonth,omitempty"`
	LastMonthRule                  *HSALastMonthRuleInput  `json:"lastMonthRule,omitempty"`
	OpeningHSABalance              *USD                    `json:"openingHsaBalance,omitempty"`
	ExistingUnreimbursedReceipts   *USD                    `json:"existingUnreimbursedReceipts,omitempty"`
	AnnualEmployerContribution     *USD                    `json:"annualEmployerContribution,omitempty"`
	AnnualEmployeeContribution     *USD                    `json:"annualEmployeeContribution,omitempty"`
	ContributionChannel            string                  `json:"contributionChannel,omitempty"`
	PayrollFICARate                *float64                `json:"payrollFicaRate,omitempty"` // allow-float64: payroll FICA tax rate fraction in [0, 0.0765] on the 0.000001 grid
	AnnualQualifiedMedicalExpenses *USD                    `json:"annualQualifiedMedicalExpenses,omitempty"`
	AnnualMedicalExpenseGrowthRate *float64                `json:"annualMedicalExpenseGrowthRate,omitempty"` // allow-float64: annual medical expense growth fraction in [0, 0.25] on the 0.000001 grid
	HSAAnnualReturn                *float64                `json:"hsaAnnualReturn,omitempty"`                // allow-float64: expected annual HSA investment return fraction in [0, 1] on the 0.000001 grid
	AlternativeAnnualReturn        float64                 `json:"alternativeAnnualReturn"`                  // allow-float64: expected annual alternative account total return fraction in [0, 1] on the 0.000001 grid
	AlternativeAnnualYieldRate     float64                 `json:"alternativeAnnualYieldRate"`               // allow-float64: expected annual taxable yield fraction in [0, alternativeAnnualReturn] on the 0.000001 grid
	AlternativeYieldTaxKind        string                  `json:"alternativeYieldTaxKind"`
	CurrentOrdinaryMarginalRate    *float64                `json:"currentOrdinaryMarginalRate,omitempty"` // allow-float64: current federal ordinary marginal tax rate fraction in [0, 1] on the 0.000001 grid
	LongTermCapitalGainsRate       float64                 `json:"longTermCapitalGainsRate"`              // allow-float64: federal long-term capital gains and qualified dividend rate fraction in [0, 1] on the 0.000001 grid
	HorizonOrdinaryMarginalRate    *float64                `json:"horizonOrdinaryMarginalRate,omitempty"` // allow-float64: horizon federal ordinary marginal tax rate fraction in [0, 1] on the 0.000001 grid
	TerminalWithdrawalKind         string                  `json:"terminalWithdrawalKind"`
	RequiredTaxTreatments          []string                `json:"requiredTaxTreatments,omitempty"`
	Spouse                         *HSAStrategySpouseInput `json:"spouse,omitempty"`
}

type wireHSARate float64

func (r *wireHSARate) UnmarshalJSON(raw []byte) error {
	millionths, err := parseAPRMillionths(string(raw))
	if err != nil {
		return errors.New("supply rate as a JSON number from 0 through 1 in increments of 0.000001")
	}
	*r = wireHSARate(float64(millionths) / hsaRateMillionthsScale)
	return nil
}

// UnmarshalJSON strictly decodes the request object, rejecting unknown fields,
// duplicate keys, nulls, empty optional string elections, and off-grid rates
// with RFC 6901 error pointers.
func (r *HSAStrategyComparisonRequest) UnmarshalJSON(raw []byte) error {
	var wire struct {
		Scenario                       *string                 `json:"scenario,omitempty"`
		HSAAccountID                   *string                 `json:"hsaAccountId,omitempty"`
		StartYear                      *int                    `json:"startYear,omitempty"`
		OwnerAge                       *int                    `json:"ownerAge,omitempty"`
		HorizonYears                   int                     `json:"horizonYears"`
		State                          *string                 `json:"state,omitempty"`
		Coverage                       *string                 `json:"coverage,omitempty"`
		FirstYearEligibleMonths        *int                    `json:"firstYearEligibleMonths,omitempty"`
		MedicareEnrollmentAge          *int                    `json:"medicareEnrollmentAge,omitempty"`
		MedicarePartAEffectiveMonth    *int                    `json:"medicarePartAEffectiveMonth,omitempty"`
		LastMonthRule                  *HSALastMonthRuleInput  `json:"lastMonthRule,omitempty"`
		OpeningHSABalance              *USD                    `json:"openingHsaBalance,omitempty"`
		ExistingUnreimbursedReceipts   *USD                    `json:"existingUnreimbursedReceipts,omitempty"`
		AnnualEmployerContribution     *USD                    `json:"annualEmployerContribution,omitempty"`
		AnnualEmployeeContribution     *USD                    `json:"annualEmployeeContribution,omitempty"`
		ContributionChannel            *string                 `json:"contributionChannel,omitempty"`
		PayrollFICARate                *wireHSARate            `json:"payrollFicaRate,omitempty"`
		AnnualQualifiedMedicalExpenses *USD                    `json:"annualQualifiedMedicalExpenses,omitempty"`
		AnnualMedicalExpenseGrowthRate *wireHSARate            `json:"annualMedicalExpenseGrowthRate,omitempty"`
		HSAAnnualReturn                *wireHSARate            `json:"hsaAnnualReturn,omitempty"`
		AlternativeAnnualReturn        wireHSARate             `json:"alternativeAnnualReturn"`
		AlternativeAnnualYieldRate     wireHSARate             `json:"alternativeAnnualYieldRate"`
		AlternativeYieldTaxKind        string                  `json:"alternativeYieldTaxKind"`
		CurrentOrdinaryMarginalRate    *wireHSARate            `json:"currentOrdinaryMarginalRate,omitempty"`
		LongTermCapitalGainsRate       wireHSARate             `json:"longTermCapitalGainsRate"`
		HorizonOrdinaryMarginalRate    *wireHSARate            `json:"horizonOrdinaryMarginalRate,omitempty"`
		TerminalWithdrawalKind         string                  `json:"terminalWithdrawalKind"`
		RequiredTaxTreatments          []string                `json:"requiredTaxTreatments,omitempty"`
		Spouse                         *HSAStrategySpouseInput `json:"spouse,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	nonEmptyOpt := func(field string, v *string, msg string) (string, error) {
		if v == nil {
			return "", nil
		}
		if strings.TrimSpace(*v) == "" {
			return "", contractjson.At(field, errors.New(msg))
		}
		return *v, nil
	}
	scenario, err := nonEmptyOpt("scenario", wire.Scenario, "scenario must be nonblank")
	if err != nil {
		return err
	}
	hsaAccountID, err := nonEmptyOpt("hsaAccountId", wire.HSAAccountID, "hsaAccountId must be nonblank")
	if err != nil {
		return err
	}
	state, err := nonEmptyOpt("state", wire.State, "state must be a 2-letter uppercase U.S. postal code")
	if err != nil {
		return err
	}
	coverage, err := nonEmptyOpt("coverage", wire.Coverage, "coverage must be self_only or family")
	if err != nil {
		return err
	}
	channel, err := nonEmptyOpt("contributionChannel", wire.ContributionChannel, "contributionChannel must be payroll_section_125 or direct_form_8889")
	if err != nil {
		return err
	}
	ratePtr := func(v *wireHSARate) *float64 {
		if v == nil {
			return nil
		}
		f := float64(*v)
		return &f
	}
	*r = HSAStrategyComparisonRequest{
		Scenario:                       scenario,
		HSAAccountID:                   hsaAccountID,
		StartYear:                      wire.StartYear,
		OwnerAge:                       wire.OwnerAge,
		HorizonYears:                   wire.HorizonYears,
		State:                          state,
		Coverage:                       coverage,
		FirstYearEligibleMonths:        wire.FirstYearEligibleMonths,
		MedicareEnrollmentAge:          wire.MedicareEnrollmentAge,
		MedicarePartAEffectiveMonth:    wire.MedicarePartAEffectiveMonth,
		LastMonthRule:                  wire.LastMonthRule,
		OpeningHSABalance:              wire.OpeningHSABalance,
		ExistingUnreimbursedReceipts:   wire.ExistingUnreimbursedReceipts,
		AnnualEmployerContribution:     wire.AnnualEmployerContribution,
		AnnualEmployeeContribution:     wire.AnnualEmployeeContribution,
		ContributionChannel:            channel,
		PayrollFICARate:                ratePtr(wire.PayrollFICARate),
		AnnualQualifiedMedicalExpenses: wire.AnnualQualifiedMedicalExpenses,
		AnnualMedicalExpenseGrowthRate: ratePtr(wire.AnnualMedicalExpenseGrowthRate),
		HSAAnnualReturn:                ratePtr(wire.HSAAnnualReturn),
		AlternativeAnnualReturn:        float64(wire.AlternativeAnnualReturn),
		AlternativeAnnualYieldRate:     float64(wire.AlternativeAnnualYieldRate),
		AlternativeYieldTaxKind:        wire.AlternativeYieldTaxKind,
		CurrentOrdinaryMarginalRate:    ratePtr(wire.CurrentOrdinaryMarginalRate),
		LongTermCapitalGainsRate:       float64(wire.LongTermCapitalGainsRate),
		HorizonOrdinaryMarginalRate:    ratePtr(wire.HorizonOrdinaryMarginalRate),
		TerminalWithdrawalKind:         wire.TerminalWithdrawalKind,
		RequiredTaxTreatments:          wire.RequiredTaxTreatments,
		Spouse:                         wire.Spouse,
	}
	return nil
}

// HSAStrategyIssue identifies an unsupported statutory election, excluded tax
// treatment, or missing material input that prevents a complete comparison.
type HSAStrategyIssue struct {
	Code    string `json:"code"`
	Pointer string `json:"pointer"`
	Message string `json:"message"`
}

// HSAContributionSummary aggregates allowed statutory HSA contributions,
// capped excess contributions, and upfront federal income and FICA tax savings.
type HSAContributionSummary struct {
	TotalAllowedEmployer   USD  `json:"totalAllowedEmployer"`
	TotalAllowedEmployee   USD  `json:"totalAllowedEmployee"`
	TotalCappedExcess      USD  `json:"totalCappedExcess"`
	FederalIncomeTaxSaved  USD  `json:"federalIncomeTaxSaved"`
	PayrollFICATaxSaved    USD  `json:"payrollFicaTaxSaved"`
	TotalUpfrontTaxSaved   USD  `json:"totalUpfrontTaxSaved"`
	TestingPeriodRecapture *USD `json:"testingPeriodRecapture,omitempty"`
	TestingPeriodIncomeTax *USD `json:"testingPeriodIncomeTax,omitempty"`
	TestingPeriodPenalty   *USD `json:"testingPeriodPenalty,omitempty"`
}

// HSAStrategyOutcome reports terminal balances, cumulative taxable yield drag,
// nominal unreimbursed QME shoebox receipts, and terminal after-tax wealth for
// one strategy (spend_now or invest_and_defer).
type HSAStrategyOutcome struct {
	HSAClosingBalance         USD `json:"hsaClosingBalance"`
	SideAccountClosingBalance USD `json:"sideAccountClosingBalance"`
	SideAccountCostBasis      USD `json:"sideAccountCostBasis"`
	CumulativeYieldTaxPaid    USD `json:"cumulativeYieldTaxPaid"`
	SideAccountTerminalTax    USD `json:"sideAccountTerminalTax"`
	UnreimbursedReceipts      USD `json:"unreimbursedReceipts"`
	HSAQualifiedPortion       USD `json:"hsaQualifiedPortion"`
	HSANonQualifiedPortion    USD `json:"hsaNonQualifiedPortion"`
	HSATerminalIncomeTax      USD `json:"hsaTerminalIncomeTax"`
	HSATerminalPenalty        USD `json:"hsaTerminalPenalty"`
	TerminalAfterTaxWealth    USD `json:"terminalAfterTaxWealth"`
}

// HSAStrategyYearRow records one annual step of statutory limits, contributions,
// QME funding, balances, and after-tax wealth under both strategies.
type HSAStrategyYearRow struct {
	Year                         int     `json:"year"`
	CalendarYear                 int     `json:"calendarYear"`
	OwnerAge                     int     `json:"ownerAge"`
	QualifiedMedicalExpense      USD     `json:"qualifiedMedicalExpense"`
	StatutoryLimit               Balance `json:"statutoryLimit"`
	AllowedEmployerContribution  USD     `json:"allowedEmployerContribution"`
	AllowedEmployeeContribution  USD     `json:"allowedEmployeeContribution"`
	ExcessContributionCapped     USD     `json:"excessContributionCapped"`
	TestingPeriodRecapture       *USD    `json:"testingPeriodRecapture,omitempty"`
	TestingPeriodIncomeTax       *USD    `json:"testingPeriodIncomeTax,omitempty"`
	TestingPeriodPenalty         *USD    `json:"testingPeriodPenalty,omitempty"`
	SpendNowHSADraw              USD     `json:"spendNowHsaDraw"`
	SpendNowOutOfPocketSpillover USD     `json:"spendNowOutOfPocketSpillover"`
	SpendNowHSABalance           USD     `json:"spendNowHsaBalance"`
	SpendNowSideBalance          USD     `json:"spendNowSideBalance"`
	SpendNowAfterTaxWealth       USD     `json:"spendNowAfterTaxWealth"`
	InvestAndDeferHSABalance     USD     `json:"investAndDeferHsaBalance"`
	InvestAndDeferShoebox        USD     `json:"investAndDeferShoebox"`
	InvestAndDeferAfterTaxWealth USD     `json:"investAndDeferAfterTaxWealth"`
	NetAdvantage                 USD     `json:"netAdvantage"`
}

// HSAStrategyComparisonResult reports either a completed spend_now vs.
// invest_and_defer comparison or an explicit non-complete status
// (unsupported or insufficient_input) without emitting comparative outputs.
type HSAStrategyComparisonResult struct {
	Status                              string                  `json:"status"`
	StartYear                           int                     `json:"startYear"`
	HorizonYears                        int                     `json:"horizonYears"`
	HorizonOwnerAge                     int                     `json:"horizonOwnerAge"`
	MedicareEnrollmentAge               int                     `json:"medicareEnrollmentAge"`
	TerminalWithdrawalKind              string                  `json:"terminalWithdrawalKind"`
	RulesVersion                        string                  `json:"rulesVersion"`
	Issues                              []HSAStrategyIssue      `json:"issues"`
	Exclusions                          []string                `json:"exclusions"`
	TotalQualifiedMedicalExpenses       *USD                    `json:"totalQualifiedMedicalExpenses,omitempty"`
	Contributions                       *HSAContributionSummary `json:"contributions,omitempty"`
	SpendNow                            *HSAStrategyOutcome     `json:"spendNow,omitempty"`
	InvestAndDefer                      *HSAStrategyOutcome     `json:"investAndDefer,omitempty"`
	NetAdvantage                        *USD                    `json:"netAdvantage,omitempty"`
	BreakEvenYear                       *int                    `json:"breakEvenYear,omitempty"`
	QualifiedMedicalNetAdvantage        *USD                    `json:"qualifiedMedicalNetAdvantage,omitempty"`
	ShoeboxThenNonQualifiedNetAdvantage *Balance                `json:"shoeboxThenNonQualifiedNetAdvantage,omitempty"`
	Years                               []HSAStrategyYearRow    `json:"years"`
}

// MarshalJSON ensures complete results always emit breakEvenYear (including JSON
// null) and all comparative summary fields, while non-complete statuses omit all
// comparative fields and emit empty years.
func (r HSAStrategyComparisonResult) MarshalJSON() ([]byte, error) {
	issues := r.Issues
	if issues == nil {
		issues = []HSAStrategyIssue{}
	}
	exclusions := r.Exclusions
	if exclusions == nil {
		exclusions = []string{}
	}
	years := r.Years
	if years == nil {
		years = []HSAStrategyYearRow{}
	}
	if r.Status == "complete" {
		type completeWire struct {
			Status                              string                  `json:"status"`
			StartYear                           int                     `json:"startYear"`
			HorizonYears                        int                     `json:"horizonYears"`
			HorizonOwnerAge                     int                     `json:"horizonOwnerAge"`
			MedicareEnrollmentAge               int                     `json:"medicareEnrollmentAge"`
			TerminalWithdrawalKind              string                  `json:"terminalWithdrawalKind"`
			RulesVersion                        string                  `json:"rulesVersion"`
			Issues                              []HSAStrategyIssue      `json:"issues"`
			Exclusions                          []string                `json:"exclusions"`
			TotalQualifiedMedicalExpenses       *USD                    `json:"totalQualifiedMedicalExpenses"`
			Contributions                       *HSAContributionSummary `json:"contributions"`
			SpendNow                            *HSAStrategyOutcome     `json:"spendNow"`
			InvestAndDefer                      *HSAStrategyOutcome     `json:"investAndDefer"`
			NetAdvantage                        *USD                    `json:"netAdvantage"`
			BreakEvenYear                       *int                    `json:"breakEvenYear"`
			QualifiedMedicalNetAdvantage        *USD                    `json:"qualifiedMedicalNetAdvantage"`
			ShoeboxThenNonQualifiedNetAdvantage *Balance                `json:"shoeboxThenNonQualifiedNetAdvantage"`
			Years                               []HSAStrategyYearRow    `json:"years"`
		}
		return json.Marshal(completeWire{
			Status:                              r.Status,
			StartYear:                           r.StartYear,
			HorizonYears:                        r.HorizonYears,
			HorizonOwnerAge:                     r.HorizonOwnerAge,
			MedicareEnrollmentAge:               r.MedicareEnrollmentAge,
			TerminalWithdrawalKind:              r.TerminalWithdrawalKind,
			RulesVersion:                        r.RulesVersion,
			Issues:                              issues,
			Exclusions:                          exclusions,
			TotalQualifiedMedicalExpenses:       r.TotalQualifiedMedicalExpenses,
			Contributions:                       r.Contributions,
			SpendNow:                            r.SpendNow,
			InvestAndDefer:                      r.InvestAndDefer,
			NetAdvantage:                        r.NetAdvantage,
			BreakEvenYear:                       r.BreakEvenYear,
			QualifiedMedicalNetAdvantage:        r.QualifiedMedicalNetAdvantage,
			ShoeboxThenNonQualifiedNetAdvantage: r.ShoeboxThenNonQualifiedNetAdvantage,
			Years:                               years,
		})
	}
	type nonCompleteWire struct {
		Status                 string               `json:"status"`
		StartYear              int                  `json:"startYear"`
		HorizonYears           int                  `json:"horizonYears"`
		HorizonOwnerAge        int                  `json:"horizonOwnerAge"`
		MedicareEnrollmentAge  int                  `json:"medicareEnrollmentAge"`
		TerminalWithdrawalKind string               `json:"terminalWithdrawalKind"`
		RulesVersion           string               `json:"rulesVersion"`
		Issues                 []HSAStrategyIssue   `json:"issues"`
		Exclusions             []string             `json:"exclusions"`
		Years                  []HSAStrategyYearRow `json:"years"`
	}
	return json.Marshal(nonCompleteWire{
		Status:                 r.Status,
		StartYear:              r.StartYear,
		HorizonYears:           r.HorizonYears,
		HorizonOwnerAge:        r.HorizonOwnerAge,
		MedicareEnrollmentAge:  r.MedicareEnrollmentAge,
		TerminalWithdrawalKind: r.TerminalWithdrawalKind,
		RulesVersion:           r.RulesVersion,
		Issues:                 issues,
		Exclusions:             exclusions,
		Years:                  []HSAStrategyYearRow{},
	})
}

// CompareHSAStrategy evaluates a standalone inline HSA spend_now vs.
// invest_and_defer comparison without opening a household store.
func CompareHSAStrategy(ctx context.Context, req HSAStrategyComparisonRequest) (HSAStrategyComparisonResult, error) {
	if err := ctx.Err(); err != nil {
		return HSAStrategyComparisonResult{}, err
	}
	if req.Scenario != "" {
		return HSAStrategyComparisonResult{}, contractjson.At("scenario", errors.New("saved scenario requires a Household; use (*Household).CompareHSAStrategy"))
	}
	if req.HSAAccountID != "" {
		return HSAStrategyComparisonResult{}, contractjson.At("hsaAccountId", errors.New("saved HSA account requires a Household; use (*Household).CompareHSAStrategy"))
	}
	return evaluateHSAStrategy(ctx, req, false, nil)
}

// CompareHSAStrategy evaluates a read-only HSA spend_now vs. invest_and_defer
// comparison using either standalone inline inputs, a saved inventory HSA
// account (hsaAccountId), or a saved household scenario (scenario, optionally
// disambiguated by hsaAccountId) in a single read transaction.
func (h *Household) CompareHSAStrategy(ctx context.Context, req HSAStrategyComparisonRequest) (HSAStrategyComparisonResult, error) {
	if err := ctx.Err(); err != nil {
		return HSAStrategyComparisonResult{}, err
	}
	if req.Scenario == "" && req.HSAAccountID == "" {
		return evaluateHSAStrategy(ctx, req, false, nil)
	}
	return transaction(ctx, h.db.View, func(tx household.Reader) (HSAStrategyComparisonResult, error) {
		return compareHSAStrategyTx(ctx, tx, req)
	})
}

func compareHSAStrategyTx(ctx context.Context, tx household.Reader, req HSAStrategyComparisonRequest) (HSAStrategyComparisonResult, error) {
	if err := ctx.Err(); err != nil {
		return HSAStrategyComparisonResult{}, err
	}
	if req.Scenario == "" && req.HSAAccountID == "" {
		return evaluateHSAStrategy(ctx, req, false, nil)
	}
	if req.Scenario != "" {
		if err := validScenarioID(req.Scenario); err != nil {
			return HSAStrategyComparisonResult{}, contractjson.At("scenario", err)
		}
		if req.HSAAccountID != "" && !inventoryLabel(req.HSAAccountID) {
			return HSAStrategyComparisonResult{}, contractjson.At("hsaAccountId", errors.New("supply a nonempty HSA account ID without surrounding whitespace or control characters"))
		}
		s, err := invest.EffectiveScenario(tx, req.Scenario, time.Now().UTC())
		if err != nil {
			if errors.Is(err, household.ErrNotFound) {
				return HSAStrategyComparisonResult{}, &locatedError{pointer: "/scenario", cause: err}
			}
			return HSAStrategyComparisonResult{}, err
		}
		plan, err := decodeStoredPlan(s.Input)
		if err != nil {
			return HSAStrategyComparisonResult{}, err
		}
		resolved, scenarioUnsupported, err := resolveHSARequestFromPlan(req, plan)
		if err != nil {
			return HSAStrategyComparisonResult{}, err
		}
		return evaluateHSAStrategy(ctx, resolved, false, scenarioUnsupported)
	}

	// Saved inventory HSA account mode (hsaAccountId != "" && scenario == "").
	if req.OpeningHSABalance != nil {
		return HSAStrategyComparisonResult{}, contractjson.At("openingHsaBalance", errors.New("supply either hsaAccountId or openingHsaBalance, not both"))
	}
	if !inventoryLabel(req.HSAAccountID) {
		return HSAStrategyComparisonResult{}, contractjson.At("hsaAccountId", errors.New("supply a nonempty HSA account ID without surrounding whitespace or control characters"))
	}
	detail, err := readInvestmentAccount(tx, req.HSAAccountID)
	if errors.Is(err, household.ErrNotFound) {
		return HSAStrategyComparisonResult{}, &locatedError{
			pointer: "/hsaAccountId",
			cause:   fmt.Errorf("hsa account %q: %w", req.HSAAccountID, household.ErrNotFound),
		}
	}
	if err != nil {
		return HSAStrategyComparisonResult{}, err
	}
	if detail.Account.Archived {
		return HSAStrategyComparisonResult{}, contractjson.At("hsaAccountId", fmt.Errorf("HSA account %q is archived", req.HSAAccountID))
	}
	if detail.Account.Kind != "hsa" {
		return HSAStrategyComparisonResult{}, contractjson.At("hsaAccountId", fmt.Errorf("investment account %q has kind %q; supply an account with kind \"hsa\"", req.HSAAccountID, detail.Account.Kind))
	}
	unknownSavedBalance := false
	if bal, known := detail.Account.Balance.Value(); known {
		if bal.Cents() < 0 {
			return HSAStrategyComparisonResult{}, contractjson.At("hsaAccountId", errors.New("saved HSA account balance must be nonnegative"))
		}
		req.OpeningHSABalance = &bal
	} else {
		unknownSavedBalance = true
		zero := USD{}
		req.OpeningHSABalance = &zero
	}
	if req.ExistingUnreimbursedReceipts == nil {
		receiptTotal, err := sumUnreimbursedHSAReceipts(tx, detail.Account)
		if err != nil {
			return HSAStrategyComparisonResult{}, err
		}
		req.ExistingUnreimbursedReceipts = &receiptTotal
	}
	req.HSAAccountID = ""
	return evaluateHSAStrategy(ctx, req, unknownSavedBalance, nil)
}

func spousalCoverageFamilyMonths(periods []HSACoveragePeriod) (int, bool) {
	var cov [12]string
	for _, p := range periods {
		start := int(p.StartMonth)
		end := int(p.EndMonth)
		if start < 1 || end > 12 || start > end {
			return 0, false
		}
		for m := start; m <= end; m++ {
			cov[m-1] = string(p.Coverage)
		}
	}
	months := 0
	ended := false
	for m := 0; m < 12; m++ {
		switch cov[m] {
		case "family":
			if ended {
				return 0, false
			}
			months++
		case "", "none", "ineligible", "medicare":
			ended = true
		default:
			// Mixed self-only and family coverage cannot be reduced to firstYearEligibleMonths.
			return 0, false
		}
	}
	return months, true
}

func sumBenefitAccountEvents(acct BenefitAccount, year int) (USD, USD, error) {
	var empSum, eeSum USD
	for _, ev := range acct.Events {
		if int(ev.Year) != year {
			continue
		}
		if ev.Employer != nil {
			var err error
			empSum, err = addMoney(empSum, *ev.Employer)
			if err != nil {
				return USD{}, USD{}, err
			}
		}
		if ev.Employee != nil {
			var err error
			eeSum, err = addMoney(eeSum, *ev.Employee)
			if err != nil {
				return USD{}, USD{}, err
			}
		}
	}
	return empSum, eeSum, nil
}

func benefitAccountAge(acct BenefitAccount, startYear int) (int, error) {
	if !validBankDate(acct.BirthDate) {
		return 0, fmt.Errorf("saved HSA account %q has invalid birthDate %q", acct.ID, acct.BirthDate)
	}
	birthYear, err := strconv.Atoi(acct.BirthDate[:4])
	if err != nil {
		return 0, fmt.Errorf("saved HSA account %q has invalid birthDate %q", acct.ID, acct.BirthDate)
	}
	return startYear - birthYear, nil
}

func resolveHSARequestFromPlan(req HSAStrategyComparisonRequest, plan Plan) (HSAStrategyComparisonRequest, []HSAStrategyIssue, error) {
	resolved := req
	resolved.Scenario = ""
	resolved.HSAAccountID = ""

	if plan.HouseholdBenefits != nil {
		var matches []BenefitAccount
		for _, acct := range plan.HouseholdBenefits.Accounts {
			if acct.Kind == HouseholdBenefitsAccountsKindKindHSA {
				matches = append(matches, acct)
			}
		}
		if len(matches) == 0 {
			return resolved, nil, contractjson.At("scenario", fmt.Errorf("saved scenario %q does not contain an HSA account under householdBenefits", req.Scenario))
		}
		if resolved.StartYear == nil {
			y := int(plan.HouseholdBenefits.FirstCalendarYear)
			resolved.StartYear = &y
		}
		if resolved.CurrentOrdinaryMarginalRate == nil && plan.HouseholdBenefits.OrdinaryMarginalRate != nil {
			r := *plan.HouseholdBenefits.OrdinaryMarginalRate
			resolved.CurrentOrdinaryMarginalRate = &r
		}
		if resolved.State == "" {
			if plan.HouseholdBenefits.StateTax != nil && plan.HouseholdBenefits.StateTax.OpeningState != "" {
				resolved.State = string(plan.HouseholdBenefits.StateTax.OpeningState)
			} else if plan.HouseholdCashFlow != nil && plan.HouseholdCashFlow.StateCode != nil && *plan.HouseholdCashFlow.StateCode != "" {
				resolved.State = *plan.HouseholdCashFlow.StateCode
			}
		}

		// Handle saved spousalHsaAllocation explicitly so a single owner is never silently
		// granted the full family limit ($8,750).
		if alloc := plan.HouseholdBenefits.SpousalHSAAllocation; alloc != nil {
			failClosed := func(msg string) (HSAStrategyComparisonRequest, []HSAStrategyIssue, error) {
				acct := matches[0]
				if resolved.OwnerAge == nil {
					if age, err := benefitAccountAge(acct, *resolved.StartYear); err == nil && age >= 18 && age <= 100 {
						resolved.OwnerAge = &age
					} else {
						age := 40
						resolved.OwnerAge = &age
					}
				}
				if resolved.OpeningHSABalance == nil {
					bal := acct.OpeningBalance
					resolved.OpeningHSABalance = &bal
				}
				if resolved.HSAAnnualReturn == nil {
					ret := acct.AnnualReturn
					resolved.HSAAnnualReturn = &ret
				}
				if resolved.AnnualEmployerContribution == nil {
					zero := USD{}
					resolved.AnnualEmployerContribution = &zero
				}
				if resolved.AnnualEmployeeContribution == nil {
					zero := USD{}
					resolved.AnnualEmployeeContribution = &zero
				}
				if resolved.CurrentOrdinaryMarginalRate == nil {
					zeroRate := 0.0
					resolved.CurrentOrdinaryMarginalRate = &zeroRate
				}
				if resolved.AnnualQualifiedMedicalExpenses == nil {
					zero := USD{}
					resolved.AnnualQualifiedMedicalExpenses = &zero
				}
				return resolved, []HSAStrategyIssue{{
					Code:    "spousal_hsa_allocation",
					Pointer: "/scenario",
					Message: msg,
				}}, nil
			}
			if req.HSAAccountID != "" {
				return failClosed(fmt.Sprintf("saved scenario %q defines spousalHsaAllocation; omit hsaAccountId to evaluate both spouses together rather than applying the full family cap to one account", req.Scenario))
			}
			if req.Spouse != nil {
				return failClosed(fmt.Sprintf("saved scenario %q already defines spousalHsaAllocation; omit inline spouse or evaluate standalone", req.Scenario))
			}
			if len(alloc.Spouses) != 2 || int(alloc.Year) != *resolved.StartYear {
				return failClosed(fmt.Sprintf("saved scenario %q has spousalHsaAllocation for year %d that cannot be mapped to startYear %d", req.Scenario, alloc.Year, *resolved.StartYear))
			}
			byOwner := map[string][]BenefitAccount{}
			for _, acct := range matches {
				byOwner[acct.OwnerID] = append(byOwner[acct.OwnerID], acct)
			}
			firstOwner, secondOwner := alloc.Spouses[0].OwnerID, alloc.Spouses[1].OwnerID
			if len(matches) != 2 || firstOwner == "" || secondOwner == "" || firstOwner == secondOwner || len(byOwner[firstOwner]) != 1 || len(byOwner[secondOwner]) != 1 {
				return failClosed(fmt.Sprintf("saved scenario %q spousalHsaAllocation requires exactly one HSA account per spouse", req.Scenario))
			}
			acct0, acct1 := byOwner[firstOwner][0], byOwner[secondOwner][0]
			m0, ok0 := spousalCoverageFamilyMonths(alloc.Spouses[0].Coverage)
			m1, ok1 := spousalCoverageFamilyMonths(alloc.Spouses[1].Coverage)
			if !ok0 || !ok1 {
				return failClosed(fmt.Sprintf("saved scenario %q spousalHsaAllocation contains non-contiguous or mixed self/family coverage periods that require explicit monthly modeling", req.Scenario))
			}
			if resolved.HSAAnnualReturn == nil && acct0.AnnualReturn != acct1.AnnualReturn {
				return failClosed(fmt.Sprintf("saved scenario %q spousal HSA accounts have different annualReturn values (%.6f vs %.6f); supply hsaAnnualReturn explicitly or evaluate separately", req.Scenario, acct0.AnnualReturn, acct1.AnnualReturn))
			}
			age0, err := benefitAccountAge(acct0, *resolved.StartYear)
			if err != nil {
				return resolved, nil, contractjson.At("scenario", err)
			}
			age1, err := benefitAccountAge(acct1, *resolved.StartYear)
			if err != nil {
				return resolved, nil, contractjson.At("scenario", err)
			}
			emp0, ee0, err := sumBenefitAccountEvents(acct0, *resolved.StartYear)
			if err != nil {
				return resolved, nil, contractjson.At("scenario", err)
			}
			emp1, ee1, err := sumBenefitAccountEvents(acct1, *resolved.StartYear)
			if err != nil {
				return resolved, nil, contractjson.At("scenario", err)
			}
			if resolved.OwnerAge == nil {
				resolved.OwnerAge = &age0
			}
			if resolved.OpeningHSABalance == nil {
				bal0 := acct0.OpeningBalance
				resolved.OpeningHSABalance = &bal0
			}
			if resolved.HSAAnnualReturn == nil {
				ret0 := acct0.AnnualReturn
				resolved.HSAAnnualReturn = &ret0
			}
			if resolved.Coverage == "" {
				resolved.Coverage = "family"
			}
			if resolved.FirstYearEligibleMonths == nil {
				resolved.FirstYearEligibleMonths = &m0
			}
			if resolved.AnnualEmployerContribution == nil {
				resolved.AnnualEmployerContribution = &emp0
			}
			if resolved.AnnualEmployeeContribution == nil {
				resolved.AnnualEmployeeContribution = &ee0
			}
			bal1 := acct1.OpeningBalance
			spouseInput := &HSAStrategySpouseInput{
				OwnerAge:                   age1,
				FirstYearEligibleMonths:    &m1,
				OpeningHSABalance:          &bal1,
				AnnualEmployerContribution: &emp1,
				AnnualEmployeeContribution: &ee1,
				PrimaryFamilyLimitShare:    alloc.FirstSpouseFamilyShare,
			}
			if resolved.ContributionChannel != "" {
				spouseInput.ContributionChannel = resolved.ContributionChannel
			}
			if resolved.PayrollFICARate != nil {
				rateCopy := *resolved.PayrollFICARate
				spouseInput.PayrollFICARate = &rateCopy
			}
			resolved.Spouse = spouseInput
			return resolved, nil, nil
		}

		var chosen BenefitAccount
		if req.HSAAccountID != "" {
			found := false
			for _, acct := range matches {
				if acct.ID == req.HSAAccountID {
					chosen = acct
					found = true
					break
				}
			}
			if !found {
				return resolved, nil, contractjson.At("hsaAccountId", fmt.Errorf("saved scenario %q has no HSA account with id %q", req.Scenario, req.HSAAccountID))
			}
		} else if len(matches) == 1 {
			chosen = matches[0]
		} else {
			return resolved, nil, contractjson.At("hsaAccountId", fmt.Errorf("saved scenario %q contains %d HSA accounts; supply hsaAccountId to select one", req.Scenario, len(matches)))
		}

		if resolved.OwnerAge == nil {
			age, err := benefitAccountAge(chosen, *resolved.StartYear)
			if err != nil {
				return resolved, nil, contractjson.At("scenario", err)
			}
			resolved.OwnerAge = &age
		}
		if resolved.OpeningHSABalance == nil {
			bal := chosen.OpeningBalance
			resolved.OpeningHSABalance = &bal
		}
		if resolved.HSAAnnualReturn == nil {
			ret := chosen.AnnualReturn
			resolved.HSAAnnualReturn = &ret
		}
		if resolved.Coverage == "" && chosen.HSACoverage != nil {
			switch *chosen.HSACoverage {
			case HouseholdBenefitsAccountsHSACoverageKindSelf:
				resolved.Coverage = "self_only"
			case HouseholdBenefitsAccountsHSACoverageKindFamily:
				resolved.Coverage = "family"
			}
		}
		if resolved.FirstYearEligibleMonths == nil && chosen.EligibleMonths != nil {
			m := int(*chosen.EligibleMonths)
			resolved.FirstYearEligibleMonths = &m
		}
		if resolved.AnnualEmployerContribution == nil || resolved.AnnualEmployeeContribution == nil {
			empSum, eeSum, err := sumBenefitAccountEvents(chosen, *resolved.StartYear)
			if err != nil {
				return resolved, nil, contractjson.At("scenario", err)
			}
			if resolved.AnnualEmployerContribution == nil {
				resolved.AnnualEmployerContribution = &empSum
			}
			if resolved.AnnualEmployeeContribution == nil {
				resolved.AnnualEmployeeContribution = &eeSum
			}
		}
		return resolved, nil, nil
	}

	if plan.HSARetirement != nil {
		if req.HSAAccountID != "" {
			return resolved, nil, contractjson.At("hsaAccountId", fmt.Errorf("saved scenario %q uses aggregate hsaRetirement without named HSA account IDs", req.Scenario))
		}
		hr := plan.HSARetirement
		if resolved.StartYear == nil && hr.TaxYear != nil && math.Trunc(*hr.TaxYear) == *hr.TaxYear {
			y := int(*hr.TaxYear)
			resolved.StartYear = &y
		}
		if resolved.OwnerAge == nil {
			age := int(hr.CurrentAge)
			resolved.OwnerAge = &age
		}
		if resolved.OpeningHSABalance == nil && hr.CurrentHSABalance != nil {
			bal := *hr.CurrentHSABalance
			resolved.OpeningHSABalance = &bal
		}
		if resolved.HSAAnnualReturn == nil && hr.ExpectedReturn != nil {
			ret := *hr.ExpectedReturn
			resolved.HSAAnnualReturn = &ret
		}
		if resolved.Coverage == "" && hr.CoverageType != nil {
			switch string(*hr.CoverageType) {
			case "individual", "self_only", "self":
				resolved.Coverage = "self_only"
			case "family":
				resolved.Coverage = "family"
			}
		}
		if resolved.AnnualQualifiedMedicalExpenses == nil && hr.AnnualQualifiedMedicalSpend != nil {
			qme := *hr.AnnualQualifiedMedicalSpend
			resolved.AnnualQualifiedMedicalExpenses = &qme
		}
		if resolved.CurrentOrdinaryMarginalRate == nil && hr.MarginalRateOverride != nil {
			r := *hr.MarginalRateOverride
			resolved.CurrentOrdinaryMarginalRate = &r
		}
		if resolved.MedicareEnrollmentAge == nil && hr.MedicareEnrollmentAge != nil {
			m := int(*hr.MedicareEnrollmentAge)
			resolved.MedicareEnrollmentAge = &m
		}
		if resolved.AnnualEmployerContribution == nil {
			zero := USD{}
			resolved.AnnualEmployerContribution = &zero
		}
		if resolved.AnnualEmployeeContribution == nil {
			if hr.AnnualContribution != nil {
				c := *hr.AnnualContribution
				resolved.AnnualEmployeeContribution = &c
			} else {
				zero := USD{}
				resolved.AnnualEmployeeContribution = &zero
			}
		}
		if resolved.State == "" && plan.HouseholdCashFlow != nil && plan.HouseholdCashFlow.StateCode != nil && *plan.HouseholdCashFlow.StateCode != "" {
			resolved.State = *plan.HouseholdCashFlow.StateCode
		}
		return resolved, nil, nil
	}

	return resolved, nil, contractjson.At("scenario", fmt.Errorf("saved scenario %q does not contain an HSA account under householdBenefits or hsaRetirement", req.Scenario))
}

type validatedHSAStrategySpouse struct {
	ownerAge                     int
	medicareEnrollmentAge        int
	medicarePartAEffectiveMonth  *int
	medicareRetroStartMonthIdx   *int
	lastMonthRule                *HSALastMonthRuleInput
	firstYearEligibleMonths      *int
	openingHSACents              int64
	annualEmployerCents          int64
	annualEmployeeCents          int64
	contributionChannel          string
	hasPayrollFICA               bool
	payrollFICAMillionths        int64
	hasPrimaryFamilyLimitShare   bool
	primaryFamilyLimitShareCents int64
}

type validatedHSAStrategy struct {
	startYear                   int
	ownerAge                    int
	horizonYears                int
	medicareEnrollmentAge       int
	medicarePartAEffectiveMonth *int
	medicareRetroStartMonthIdx  *int
	lastMonthRule               *HSALastMonthRuleInput
	state                       string
	coverage                    string
	firstYearEligibleMonths     *int
	openingHSACents             int64
	existingReceiptsCents       int64
	annualEmployerCents         int64
	annualEmployeeCents         int64
	contributionChannel         string
	hasPayrollFICA              bool
	payrollFICAMillionths       int64
	annualQMECents              int64
	qmeGrowthMillionths         int64
	hsaReturnMillionths         int64
	altReturnMillionths         int64
	altYieldMillionths          int64
	altYieldTaxKind             string
	currOrdMillionths           int64
	ltcgMillionths              int64
	hasHorizonOrd               bool
	horizonOrdMillionths        int64
	terminalWithdrawalKind      string
	requiredTaxTreatments       []string
	unknownSavedBalance         bool
	spouse                      *validatedHSAStrategySpouse
}

// hsaMedicareRetroStartMonthIdx computes the 1-based month index (January of
// startYear = 1) when Medicare Part A coverage starts retroactively under
// 42 C.F.R. §406.6(d): up to 6 months before medicarePartAEffectiveMonth,
// clamped at the age-65 month (January of the calendar year owner turns 65).
func hsaMedicareRetroStartMonthIdx(ownerAge, medicareEnrollmentAge, effectiveMonth int) int {
	enrollMonthIdx := (medicareEnrollmentAge-ownerAge)*12 + effectiveMonth
	age65MonthIdx := (hsaDefaultMedicareAge-ownerAge)*12 + 1
	return max(enrollMonthIdx-hsaMedicareRetroLookbackMonths, age65MonthIdx)
}

// hsaYearEligibleMonthsWithLookback returns the pre-Medicare eligible month
// count (0..12) in 1-based simulation year t given retroStartMonthIdx.
func hsaYearEligibleMonthsWithLookback(t, retroStartMonthIdx int) int {
	yearStartIdx := (t-1)*12 + 1
	yearEndIdx := t * 12
	if retroStartMonthIdx <= yearStartIdx {
		return 0
	}
	if retroStartMonthIdx > yearEndIdx {
		return 12
	}
	return retroStartMonthIdx - yearStartIdx
}

func hsaYearRegularEligMonths(t, age, medicareAge int, firstYearMonths, retroStartIdx *int) int {
	if retroStartIdx != nil {
		medElig := hsaYearEligibleMonthsWithLookback(t, *retroStartIdx)
		if t == 1 && firstYearMonths != nil {
			return min(*firstYearMonths, medElig)
		}
		return medElig
	}
	if t == 1 && firstYearMonths != nil {
		return *firstYearMonths
	}
	if age < medicareAge {
		return 12
	}
	return 0
}

// computeDualSpouseLimits evaluates Form 8889 lines 3, 6, and 7 in 24ths of
// cents matching internal/specialist/spousal_hsa.go.
func computeDualSpouseLimits(age1, age2, elig1, elig2 int, familyLimitCents, catchUpCents int64, hasPrimaryShare bool, primaryShareCents int64) (limit1, limit2, sharedCents int64) {
	var personal1, personal2, shared int64
	for month := 1; month <= 12; month++ {
		e1 := month <= elig1
		e2 := month <= elig2
		joint := e1 && e2
		if joint {
			shared += 2 * familyLimitCents
		}
		if e1 {
			if age1 >= hsaCatchUpAge {
				personal1 += 2 * catchUpCents
			}
			if !joint {
				personal1 += 2 * familyLimitCents
			}
		}
		if e2 {
			if age2 >= hsaCatchUpAge {
				personal2 += 2 * catchUpCents
			}
			if !joint {
				personal2 += 2 * familyLimitCents
			}
		}
	}
	sharedCents = shared / 24
	first := shared / 2
	if hasPrimaryShare {
		first = min(primaryShareCents, sharedCents) * 24
	}
	limit1 = (personal1 + first) / 24
	limit2 = (personal2 + shared - first) / 24
	return limit1, limit2, sharedCents
}

func validateHSAMedicareAndLastMonth(ownerAge, medicareAge, horizonYears int, firstYearMonths, partAEffectiveMonth *int, lastMonthRule *HSALastMonthRuleInput) (retroStartIdx *int, lmCopy *HSALastMonthRuleInput, err error) {
	if partAEffectiveMonth != nil {
		m := *partAEffectiveMonth
		if m < 1 || m > 12 {
			return nil, nil, contractjson.At("medicarePartAEffectiveMonth", errors.New("medicarePartAEffectiveMonth must be an integer from 1 to 12"))
		}
		idx := hsaMedicareRetroStartMonthIdx(ownerAge, medicareAge, m)
		retroStartIdx = &idx
		medEligYear1 := hsaYearEligibleMonthsWithLookback(1, idx)
		if firstYearMonths != nil && *firstYearMonths > medEligYear1 {
			return nil, nil, contractjson.At("firstYearEligibleMonths", fmt.Errorf("firstYearEligibleMonths (%d) exceeds %d eligible pre-Medicare months after 6-month retroactive Part A lookback", *firstYearMonths, medEligYear1))
		}
	}
	if lastMonthRule != nil {
		cp := *lastMonthRule
		lmCopy = &cp
		if cp.EligibleDec1 {
			var onMedicareDec1 bool
			if retroStartIdx != nil {
				onMedicareDec1 = *retroStartIdx <= 12
			} else {
				onMedicareDec1 = ownerAge >= medicareAge
			}
			if onMedicareDec1 {
				return nil, nil, contractjson.At("lastMonthRule", contractjson.At("eligibleDec1", errors.New("eligibleDec1 cannot be true when Medicare coverage begins on or before December of Year 1")))
			}
			if firstYearMonths != nil && *firstYearMonths == 0 {
				return nil, nil, contractjson.At("lastMonthRule", contractjson.At("eligibleDec1", errors.New("eligibleDec1 cannot be true when firstYearEligibleMonths is 0")))
			}
			var medEligYear2 int
			if retroStartIdx != nil {
				medEligYear2 = hsaYearEligibleMonthsWithLookback(2, *retroStartIdx)
			} else if ownerAge+1 < medicareAge {
				medEligYear2 = 12
			}
			if cp.SatisfiesTestingPeriod && medEligYear2 < 12 {
				return nil, nil, contractjson.At("lastMonthRule", contractjson.At("satisfiesTestingPeriod", errors.New("satisfiesTestingPeriod cannot be true when Medicare coverage begins before the end of the Year 2 testing period")))
			}
			if !cp.SatisfiesTestingPeriod && horizonYears < 2 {
				return nil, nil, contractjson.At("horizonYears", errors.New("horizonYears must be at least 2 when lastMonthRule.satisfiesTestingPeriod is false because IRC §223(b)(8)(B) recapture occurs in Year 2"))
			}
		}
	}
	return retroStartIdx, lmCopy, nil
}

func hsaRateToMillionths(val float64, maxMillionths int64, rangeDesc string) (int64, error) {
	if math.IsNaN(val) || math.IsInf(val, 0) || math.Signbit(val) || val < 0 || val > 1 {
		return 0, fmt.Errorf("supply rate as a finite fraction in %s on the 0.000001 grid", rangeDesc)
	}
	m, err := parseAPRMillionths(strconv.FormatFloat(val, 'f', -1, 64))
	if err != nil {
		return 0, fmt.Errorf("supply rate as a finite fraction in %s on the 0.000001 grid", rangeDesc)
	}
	if m < 0 || m > maxMillionths {
		return 0, fmt.Errorf("rate must lie within %s", rangeDesc)
	}
	return m, nil
}

func validateHSAStrategyRequest(req HSAStrategyComparisonRequest, unknownSavedBalance bool) (validatedHSAStrategy, error) {
	var v validatedHSAStrategy
	v.unknownSavedBalance = unknownSavedBalance

	if req.StartYear == nil {
		return v, contractjson.At("startYear", errors.New("missing required field \"startYear\""))
	}
	if *req.StartYear < 1900 || *req.StartYear > 2200 {
		return v, contractjson.At("startYear", errors.New("startYear must be an integer from 1900 to 2200"))
	}
	v.startYear = *req.StartYear

	if req.OwnerAge == nil {
		return v, contractjson.At("ownerAge", errors.New("missing required field \"ownerAge\""))
	}
	if *req.OwnerAge < 18 || *req.OwnerAge > 100 {
		return v, contractjson.At("ownerAge", errors.New("ownerAge must be an integer from 18 to 100"))
	}
	v.ownerAge = *req.OwnerAge

	if req.HorizonYears < 1 || req.HorizonYears > 50 {
		return v, contractjson.At("horizonYears", errors.New("horizonYears must be an integer from 1 to 50"))
	}
	v.horizonYears = req.HorizonYears

	if req.State != "" {
		if !hsaValidUSStates[req.State] {
			return v, contractjson.At("state", fmt.Errorf("state %q must be a 2-letter uppercase U.S. postal code", req.State))
		}
		v.state = req.State
	}

	if req.Coverage != "" {
		if req.Coverage != "self_only" && req.Coverage != "family" {
			return v, contractjson.At("coverage", errors.New("coverage must be self_only or family"))
		}
		v.coverage = req.Coverage
	}

	v.medicareEnrollmentAge = hsaDefaultMedicareAge
	if req.MedicareEnrollmentAge != nil {
		if *req.MedicareEnrollmentAge < 65 || *req.MedicareEnrollmentAge > 100 {
			return v, contractjson.At("medicareEnrollmentAge", errors.New("medicareEnrollmentAge must be an integer from 65 to 100"))
		}
		v.medicareEnrollmentAge = *req.MedicareEnrollmentAge
	}

	if req.FirstYearEligibleMonths != nil {
		m := *req.FirstYearEligibleMonths
		if m < 0 || m > 12 {
			return v, contractjson.At("firstYearEligibleMonths", errors.New("firstYearEligibleMonths must be an integer from 0 to 12"))
		}
		if m > 0 && v.ownerAge > v.medicareEnrollmentAge {
			return v, contractjson.At("firstYearEligibleMonths", errors.New("firstYearEligibleMonths must be 0 when ownerAge exceeds medicareEnrollmentAge"))
		}
		v.firstYearEligibleMonths = &m
	}

	if req.MedicarePartAEffectiveMonth != nil {
		m := *req.MedicarePartAEffectiveMonth
		v.medicarePartAEffectiveMonth = &m
	}
	retroIdx, lmRule, err := validateHSAMedicareAndLastMonth(v.ownerAge, v.medicareEnrollmentAge, v.horizonYears, v.firstYearEligibleMonths, v.medicarePartAEffectiveMonth, req.LastMonthRule)
	if err != nil {
		return v, err
	}
	v.medicareRetroStartMonthIdx = retroIdx
	v.lastMonthRule = lmRule

	if req.OpeningHSABalance == nil {
		return v, contractjson.At("openingHsaBalance", errors.New("missing required field \"openingHsaBalance\""))
	}
	if req.OpeningHSABalance.Cents() < 0 {
		return v, contractjson.At("openingHsaBalance", errors.New("openingHsaBalance must be nonnegative"))
	}
	v.openingHSACents = req.OpeningHSABalance.Cents()

	if req.ExistingUnreimbursedReceipts != nil {
		if req.ExistingUnreimbursedReceipts.Cents() < 0 {
			return v, contractjson.At("existingUnreimbursedReceipts", errors.New("existingUnreimbursedReceipts must be nonnegative"))
		}
		v.existingReceiptsCents = req.ExistingUnreimbursedReceipts.Cents()
	}

	if req.AnnualEmployerContribution == nil {
		return v, contractjson.At("annualEmployerContribution", errors.New("missing required field \"annualEmployerContribution\""))
	}
	if req.AnnualEmployerContribution.Cents() < 0 {
		return v, contractjson.At("annualEmployerContribution", errors.New("annualEmployerContribution must be nonnegative"))
	}
	v.annualEmployerCents = req.AnnualEmployerContribution.Cents()

	if req.AnnualEmployeeContribution == nil {
		return v, contractjson.At("annualEmployeeContribution", errors.New("missing required field \"annualEmployeeContribution\""))
	}
	if req.AnnualEmployeeContribution.Cents() < 0 {
		return v, contractjson.At("annualEmployeeContribution", errors.New("annualEmployeeContribution must be nonnegative"))
	}
	v.annualEmployeeCents = req.AnnualEmployeeContribution.Cents()

	if req.ContributionChannel != "" {
		if req.ContributionChannel != "payroll_section_125" && req.ContributionChannel != "direct_form_8889" {
			return v, contractjson.At("contributionChannel", errors.New("contributionChannel must be payroll_section_125 or direct_form_8889"))
		}
		v.contributionChannel = req.ContributionChannel
	}

	if req.PayrollFICARate != nil {
		m, err := hsaRateToMillionths(*req.PayrollFICARate, hsaMaxPayrollFICAMillion, "[0, 0.0765]")
		if err != nil {
			return v, contractjson.At("payrollFicaRate", err)
		}
		if v.contributionChannel == "direct_form_8889" && m > 0 {
			return v, contractjson.At("payrollFicaRate", errors.New("payrollFicaRate must be omitted or 0 when contributionChannel is direct_form_8889"))
		}
		v.hasPayrollFICA = true
		v.payrollFICAMillionths = m
	}

	if req.AnnualQualifiedMedicalExpenses == nil {
		return v, contractjson.At("annualQualifiedMedicalExpenses", errors.New("missing required field \"annualQualifiedMedicalExpenses\""))
	}
	if req.AnnualQualifiedMedicalExpenses.Cents() < 0 {
		return v, contractjson.At("annualQualifiedMedicalExpenses", errors.New("annualQualifiedMedicalExpenses must be nonnegative"))
	}
	v.annualQMECents = req.AnnualQualifiedMedicalExpenses.Cents()

	if req.AnnualMedicalExpenseGrowthRate != nil {
		m, err := hsaRateToMillionths(*req.AnnualMedicalExpenseGrowthRate, hsaMaxMedicalGrowthMill, "[0, 0.25]")
		if err != nil {
			return v, contractjson.At("annualMedicalExpenseGrowthRate", err)
		}
		v.qmeGrowthMillionths = m
	}

	if req.HSAAnnualReturn == nil {
		return v, contractjson.At("hsaAnnualReturn", errors.New("missing required field \"hsaAnnualReturn\""))
	}
	v.hsaReturnMillionths, err = hsaRateToMillionths(*req.HSAAnnualReturn, hsaRateMillionthsScale, "[0, 1]")
	if err != nil {
		return v, contractjson.At("hsaAnnualReturn", err)
	}

	v.altReturnMillionths, err = hsaRateToMillionths(req.AlternativeAnnualReturn, hsaRateMillionthsScale, "[0, 1]")
	if err != nil {
		return v, contractjson.At("alternativeAnnualReturn", err)
	}

	v.altYieldMillionths, err = hsaRateToMillionths(req.AlternativeAnnualYieldRate, hsaRateMillionthsScale, "[0, 1]")
	if err != nil {
		return v, contractjson.At("alternativeAnnualYieldRate", err)
	}
	if v.altYieldMillionths > v.altReturnMillionths {
		return v, contractjson.At("alternativeAnnualYieldRate", errors.New("alternativeAnnualYieldRate must not exceed alternativeAnnualReturn"))
	}

	if req.AlternativeYieldTaxKind != "qualified_dividend" && req.AlternativeYieldTaxKind != "ordinary_interest" {
		return v, contractjson.At("alternativeYieldTaxKind", errors.New("alternativeYieldTaxKind must be qualified_dividend or ordinary_interest"))
	}
	v.altYieldTaxKind = req.AlternativeYieldTaxKind

	if req.CurrentOrdinaryMarginalRate == nil {
		return v, contractjson.At("currentOrdinaryMarginalRate", errors.New("missing required field \"currentOrdinaryMarginalRate\""))
	}
	v.currOrdMillionths, err = hsaRateToMillionths(*req.CurrentOrdinaryMarginalRate, hsaRateMillionthsScale, "[0, 1]")
	if err != nil {
		return v, contractjson.At("currentOrdinaryMarginalRate", err)
	}

	v.ltcgMillionths, err = hsaRateToMillionths(req.LongTermCapitalGainsRate, hsaRateMillionthsScale, "[0, 1]")
	if err != nil {
		return v, contractjson.At("longTermCapitalGainsRate", err)
	}

	if req.HorizonOrdinaryMarginalRate != nil {
		m, err := hsaRateToMillionths(*req.HorizonOrdinaryMarginalRate, hsaRateMillionthsScale, "[0, 1]")
		if err != nil {
			return v, contractjson.At("horizonOrdinaryMarginalRate", err)
		}
		v.hasHorizonOrd = true
		v.horizonOrdMillionths = m
	}

	if req.TerminalWithdrawalKind != "qualified_medical" && req.TerminalWithdrawalKind != "shoebox_then_nonqualified" {
		return v, contractjson.At("terminalWithdrawalKind", errors.New("terminalWithdrawalKind must be qualified_medical or shoebox_then_nonqualified"))
	}
	v.terminalWithdrawalKind = req.TerminalWithdrawalKind

	if len(req.RequiredTaxTreatments) > 0 {
		seen := make(map[string]bool, len(req.RequiredTaxTreatments))
		v.requiredTaxTreatments = make([]string, 0, len(req.RequiredTaxTreatments))
		for i, code := range req.RequiredTaxTreatments {
			if _, ok := hsaStrategyExclusionMessages[code]; !ok {
				return v, contractjson.At("requiredTaxTreatments", contractjson.At(strconv.Itoa(i), fmt.Errorf("unknown required tax treatment %q", code)))
			}
			if seen[code] {
				return v, contractjson.At("requiredTaxTreatments", contractjson.At(strconv.Itoa(i), fmt.Errorf("duplicate required tax treatment %q", code)))
			}
			seen[code] = true
			v.requiredTaxTreatments = append(v.requiredTaxTreatments, code)
		}
	}

	if req.Spouse != nil {
		if v.coverage == "self_only" {
			return v, contractjson.At("coverage", errors.New("coverage must be family when spouse is supplied"))
		}
		sp := req.Spouse
		if sp.OwnerAge < 18 || sp.OwnerAge > 100 {
			return v, contractjson.At("spouse", contractjson.At("ownerAge", errors.New("ownerAge must be an integer from 18 to 100")))
		}
		vs := &validatedHSAStrategySpouse{
			ownerAge:              sp.OwnerAge,
			medicareEnrollmentAge: hsaDefaultMedicareAge,
		}
		if sp.MedicareEnrollmentAge != nil {
			if *sp.MedicareEnrollmentAge < 65 || *sp.MedicareEnrollmentAge > 100 {
				return v, contractjson.At("spouse", contractjson.At("medicareEnrollmentAge", errors.New("medicareEnrollmentAge must be an integer from 65 to 100")))
			}
			vs.medicareEnrollmentAge = *sp.MedicareEnrollmentAge
		}
		if sp.FirstYearEligibleMonths != nil {
			m := *sp.FirstYearEligibleMonths
			if m < 0 || m > 12 {
				return v, contractjson.At("spouse", contractjson.At("firstYearEligibleMonths", errors.New("firstYearEligibleMonths must be an integer from 0 to 12")))
			}
			if m > 0 && vs.ownerAge > vs.medicareEnrollmentAge {
				return v, contractjson.At("spouse", contractjson.At("firstYearEligibleMonths", errors.New("firstYearEligibleMonths must be 0 when ownerAge exceeds medicareEnrollmentAge")))
			}
			vs.firstYearEligibleMonths = &m
		}
		if sp.MedicarePartAEffectiveMonth != nil {
			m := *sp.MedicarePartAEffectiveMonth
			vs.medicarePartAEffectiveMonth = &m
		}
		spRetroIdx, spLMRule, err := validateHSAMedicareAndLastMonth(vs.ownerAge, vs.medicareEnrollmentAge, v.horizonYears, vs.firstYearEligibleMonths, vs.medicarePartAEffectiveMonth, sp.LastMonthRule)
		if err != nil {
			if ptr, ok := contractjson.Pointer(err); ok && ptr == "/horizonYears" {
				return v, err
			}
			return v, contractjson.At("spouse", err)
		}
		vs.medicareRetroStartMonthIdx = spRetroIdx
		vs.lastMonthRule = spLMRule
		if sp.OpeningHSABalance != nil {
			if sp.OpeningHSABalance.Cents() < 0 {
				return v, contractjson.At("spouse", contractjson.At("openingHsaBalance", errors.New("openingHsaBalance must be nonnegative")))
			}
			vs.openingHSACents = sp.OpeningHSABalance.Cents()
		}
		if sp.AnnualEmployerContribution != nil {
			if sp.AnnualEmployerContribution.Cents() < 0 {
				return v, contractjson.At("spouse", contractjson.At("annualEmployerContribution", errors.New("annualEmployerContribution must be nonnegative")))
			}
			vs.annualEmployerCents = sp.AnnualEmployerContribution.Cents()
		}
		if sp.AnnualEmployeeContribution != nil {
			if sp.AnnualEmployeeContribution.Cents() < 0 {
				return v, contractjson.At("spouse", contractjson.At("annualEmployeeContribution", errors.New("annualEmployeeContribution must be nonnegative")))
			}
			vs.annualEmployeeCents = sp.AnnualEmployeeContribution.Cents()
		}
		if sp.ContributionChannel != "" {
			if sp.ContributionChannel != "payroll_section_125" && sp.ContributionChannel != "direct_form_8889" {
				return v, contractjson.At("spouse", contractjson.At("contributionChannel", errors.New("contributionChannel must be payroll_section_125 or direct_form_8889")))
			}
			vs.contributionChannel = sp.ContributionChannel
		}
		if sp.PayrollFICARate != nil {
			m, err := hsaRateToMillionths(*sp.PayrollFICARate, hsaMaxPayrollFICAMillion, "[0, 0.0765]")
			if err != nil {
				return v, contractjson.At("spouse", contractjson.At("payrollFicaRate", err))
			}
			if vs.contributionChannel == "direct_form_8889" && m > 0 {
				return v, contractjson.At("spouse", contractjson.At("payrollFicaRate", errors.New("payrollFicaRate must be omitted or 0 when contributionChannel is direct_form_8889")))
			}
			vs.hasPayrollFICA = true
			vs.payrollFICAMillionths = m
		}
		if sp.PrimaryFamilyLimitShare != nil {
			if v.coverage != "family" {
				return v, contractjson.At("coverage", errors.New("coverage must be family when spouse.primaryFamilyLimitShare is supplied"))
			}
			if sp.PrimaryFamilyLimitShare.Cents() < 0 {
				return v, contractjson.At("spouse", contractjson.At("primaryFamilyLimitShare", errors.New("primaryFamilyLimitShare must be nonnegative")))
			}
			vs.hasPrimaryFamilyLimitShare = true
			vs.primaryFamilyLimitShareCents = sp.PrimaryFamilyLimitShare.Cents()
		}
		v.spouse = vs
	}

	return v, nil
}

func loadHSAStatutoryLimitsCents(year int) (selfOnlyCents, familyCents, catchUpCents int64, err error) {
	readDollarFigure := func(param, qualifier string) (int64, error) {
		fig, err := specialist.TaxFigure(param, year, qualifier, nil)
		if err != nil {
			return 0, err
		}
		val, ok := fig["value"].(float64)
		if !ok || math.IsNaN(val) || math.IsInf(val, 0) || val < 0 {
			return 0, fmt.Errorf("invalid %s (%s) tax figure value for %d", param, qualifier, year)
		}
		return int64(math.Round(val * 100)), nil
	}
	selfOnlyCents, err = readDollarFigure("hsa_contribution_limit", "self_only")
	if err != nil {
		return 0, 0, 0, err
	}
	familyCents, err = readDollarFigure("hsa_contribution_limit", "family")
	if err != nil {
		return 0, 0, 0, err
	}
	catchUpCents, err = readDollarFigure("hsa_catchup", "")
	if err != nil {
		return 0, 0, 0, err
	}
	return selfOnlyCents, familyCents, catchUpCents, nil
}

// roundHalfUpRate computes roundHalfUp(cents * rateMillionths, 1_000_000) using
// exact big.Int arithmetic (num >= 0, rateMillionths >= 0).
func roundHalfUpRate(cents, rateMillionths int64) (int64, error) {
	if cents == 0 || rateMillionths == 0 {
		return 0, nil
	}
	num := new(big.Int).Mul(big.NewInt(cents), big.NewInt(rateMillionths))
	// (2*num + 1_000_000) / (2 * 1_000_000)
	twoNum := new(big.Int).Mul(num, hsaBigTwo)
	twoNum.Add(twoNum, hsaBigMillion)
	denom := new(big.Int).Mul(hsaBigTwo, hsaBigMillion)
	q := new(big.Int).Quo(twoNum, denom)
	if !q.IsInt64() {
		return 0, contractjson.Invalid(errors.New("projected HSA balance exceeds representable cent range"))
	}
	return q.Int64(), nil
}

func addCentsChecked(a, b int64) (int64, error) {
	sum := new(big.Int).Add(big.NewInt(a), big.NewInt(b))
	if !sum.IsInt64() {
		return 0, contractjson.Invalid(errors.New("projected HSA balance exceeds representable cent range"))
	}
	return sum.Int64(), nil
}

func subCentsChecked(a, b int64) (int64, error) {
	diff := new(big.Int).Sub(big.NewInt(a), big.NewInt(b))
	if !diff.IsInt64() {
		return 0, contractjson.Invalid(errors.New("projected HSA balance exceeds representable cent range"))
	}
	return diff.Int64(), nil
}

type hsaTerminalValuation struct {
	qualCents     int64
	nonQualCents  int64
	ordTaxCents   int64
	penaltyCents  int64
	afterTaxCents int64
}

func valueHSABalance(hsaCents, receiptsCents int64, age int, withdrawalKind string, horizonOrdMillionths int64) (hsaTerminalValuation, error) {
	if withdrawalKind == "qualified_medical" {
		return hsaTerminalValuation{
			qualCents:     hsaCents,
			nonQualCents:  0,
			ordTaxCents:   0,
			penaltyCents:  0,
			afterTaxCents: hsaCents,
		}, nil
	}
	qual := min(hsaCents, receiptsCents)
	nonQual := hsaCents - qual
	ordTax, err := roundHalfUpRate(nonQual, horizonOrdMillionths)
	if err != nil {
		return hsaTerminalValuation{}, err
	}
	var penalty int64
	if age < 65 {
		penalty, err = roundHalfUpRate(nonQual, hsaPre65PenaltyMillionths)
		if err != nil {
			return hsaTerminalValuation{}, err
		}
	}
	return hsaTerminalValuation{
		qualCents:     qual,
		nonQualCents:  nonQual,
		ordTaxCents:   ordTax,
		penaltyCents:  penalty,
		afterTaxCents: hsaCents - ordTax - penalty,
	}, nil
}

func evaluateHSAStrategy(ctx context.Context, req HSAStrategyComparisonRequest, unknownSavedBalance bool, scenarioUnsupported []HSAStrategyIssue) (HSAStrategyComparisonResult, error) {
	if err := ctx.Err(); err != nil {
		return HSAStrategyComparisonResult{}, err
	}
	v, err := validateHSAStrategyRequest(req, unknownSavedBalance)
	if err != nil {
		return HSAStrategyComparisonResult{}, err
	}

	rulesInfo := specialist.TaxRulesInfo()
	hasLastMonthRule := v.lastMonthRule != nil || (v.spouse != nil && v.spouse.lastMonthRule != nil)
	hasMedicareLookback := v.medicarePartAEffectiveMonth != nil || (v.spouse != nil && v.spouse.medicarePartAEffectiveMonth != nil)
	exclusions := make([]string, 0, len(hsaStrategyExclusions))
	for _, code := range hsaStrategyExclusions {
		if code == "spousal_hsa_allocation" && v.spouse != nil {
			continue
		}
		if code == "last_month_rule" && hasLastMonthRule {
			continue
		}
		if code == "medicare_retroactive_lookback" && hasMedicareLookback {
			continue
		}
		exclusions = append(exclusions, code)
	}
	base := HSAStrategyComparisonResult{
		StartYear:              v.startYear,
		HorizonYears:           v.horizonYears,
		HorizonOwnerAge:        v.ownerAge + v.horizonYears - 1,
		MedicareEnrollmentAge:  v.medicareEnrollmentAge,
		TerminalWithdrawalKind: v.terminalWithdrawalKind,
		RulesVersion:           rulesInfo.RulesVersion,
		Issues:                 []HSAStrategyIssue{},
		Exclusions:             exclusions,
		Years:                  []HSAStrategyYearRow{},
	}

	// Precedence 1: unsupported (scenario spousal guard, startYear != 2026, CA/NJ state non-conformity, requiredTaxTreatments).
	var unsupported []HSAStrategyIssue
	unsupported = append(unsupported, scenarioUnsupported...)
	if v.startYear != hsaStrategySupportedYear {
		unsupported = append(unsupported, HSAStrategyIssue{
			Code:    "unsupported_tax_year",
			Pointer: "/startYear",
			Message: fmt.Sprintf("startYear %d is outside the reviewed %d statutory HSA rule edition", v.startYear, hsaStrategySupportedYear),
		})
	}
	if v.state == "CA" || v.state == "NJ" {
		unsupported = append(unsupported, HSAStrategyIssue{
			Code:    "state_hsa_nonconformity",
			Pointer: "/state",
			Message: fmt.Sprintf("state %s does not conform to federal HSA tax-free treatment; state HSA non-conformity is excluded from v1", v.state),
		})
	}
	for i, code := range v.requiredTaxTreatments {
		if v.spouse != nil && code == "spousal_hsa_allocation" {
			continue
		}
		if hasLastMonthRule && code == "last_month_rule" {
			continue
		}
		if hasMedicareLookback && code == "medicare_retroactive_lookback" {
			continue
		}
		unsupported = append(unsupported, HSAStrategyIssue{
			Code:    code,
			Pointer: fmt.Sprintf("/requiredTaxTreatments/%d", i),
			Message: hsaStrategyExclusionMessages[code],
		})
	}
	if v.spouse != nil && v.terminalWithdrawalKind == "shoebox_then_nonqualified" {
		for t := 1; t <= v.horizonYears; t++ {
			if (v.ownerAge+t-1 < 65) != (v.spouse.ownerAge+t-1 < 65) {
				unsupported = append(unsupported, HSAStrategyIssue{
					Code:    "spousal_age_65_penalty_mismatch",
					Pointer: "/terminalWithdrawalKind",
					Message: "shoebox_then_nonqualified is unsupported when spouses straddle age 65 because the IRC §223(f)(4) 20% non-qualified penalty waiver applies per HSA owner",
				})
				break
			}
		}
	}
	if len(unsupported) > 0 {
		base.Status = "unsupported"
		base.Issues = unsupported
		return base, nil
	}

	// Precedence 2: insufficient_input (unknown saved balance, missing material elections).
	var insufficient []HSAStrategyIssue
	if v.unknownSavedBalance {
		insufficient = append(insufficient, HSAStrategyIssue{
			Code:    "unknown_hsa_balance",
			Pointer: "/hsaAccountId",
			Message: "saved HSA account balance is unknown; record a statement balance or supply openingHsaBalance inline",
		})
	}
	anyContributions := v.annualEmployerCents > 0 || v.annualEmployeeCents > 0 ||
		(v.spouse != nil && (v.spouse.annualEmployerCents > 0 || v.spouse.annualEmployeeCents > 0))
	if anyContributions && v.coverage == "" {
		insufficient = append(insufficient, HSAStrategyIssue{
			Code:    "missing_coverage",
			Pointer: "/coverage",
			Message: "supply coverage (self_only or family) when annual HSA contributions are positive",
		})
	}
	if v.annualEmployeeCents > 0 && v.contributionChannel == "" {
		insufficient = append(insufficient, HSAStrategyIssue{
			Code:    "missing_contribution_channel",
			Pointer: "/contributionChannel",
			Message: "supply contributionChannel (payroll_section_125 or direct_form_8889) when annualEmployeeContribution is positive",
		})
	}
	if v.annualEmployeeCents > 0 && v.contributionChannel == "payroll_section_125" && !v.hasPayrollFICA {
		insufficient = append(insufficient, HSAStrategyIssue{
			Code:    "missing_payroll_fica_rate",
			Pointer: "/payrollFicaRate",
			Message: "supply payrollFicaRate when contributionChannel is payroll_section_125 and annualEmployeeContribution is positive",
		})
	}
	if v.spouse != nil && v.spouse.annualEmployeeCents > 0 && v.spouse.contributionChannel == "" {
		insufficient = append(insufficient, HSAStrategyIssue{
			Code:    "missing_contribution_channel",
			Pointer: "/spouse/contributionChannel",
			Message: "supply spouse.contributionChannel (payroll_section_125 or direct_form_8889) when spouse.annualEmployeeContribution is positive",
		})
	}
	if v.spouse != nil && v.spouse.annualEmployeeCents > 0 && v.spouse.contributionChannel == "payroll_section_125" && !v.spouse.hasPayrollFICA {
		insufficient = append(insufficient, HSAStrategyIssue{
			Code:    "missing_payroll_fica_rate",
			Pointer: "/spouse/payrollFicaRate",
			Message: "supply spouse.payrollFicaRate when spouse.contributionChannel is payroll_section_125 and spouse.annualEmployeeContribution is positive",
		})
	}
	if v.terminalWithdrawalKind == "shoebox_then_nonqualified" && !v.hasHorizonOrd {
		insufficient = append(insufficient, HSAStrategyIssue{
			Code:    "missing_horizon_ordinary_marginal_rate",
			Pointer: "/horizonOrdinaryMarginalRate",
			Message: "supply horizonOrdinaryMarginalRate when terminalWithdrawalKind is shoebox_then_nonqualified",
		})
	}
	if v.lastMonthRule != nil && v.lastMonthRule.EligibleDec1 && !v.lastMonthRule.SatisfiesTestingPeriod && v.firstYearEligibleMonths == nil {
		insufficient = append(insufficient, HSAStrategyIssue{
			Code:    "missing_first_year_eligible_months",
			Pointer: "/firstYearEligibleMonths",
			Message: "supply firstYearEligibleMonths to compute IRC §223(b)(8)(B) testing-period recapture when lastMonthRule.satisfiesTestingPeriod is false",
		})
	}
	if v.spouse != nil && v.spouse.lastMonthRule != nil && v.spouse.lastMonthRule.EligibleDec1 && !v.spouse.lastMonthRule.SatisfiesTestingPeriod && v.spouse.firstYearEligibleMonths == nil {
		insufficient = append(insufficient, HSAStrategyIssue{
			Code:    "missing_first_year_eligible_months",
			Pointer: "/spouse/firstYearEligibleMonths",
			Message: "supply spouse.firstYearEligibleMonths to compute IRC §223(b)(8)(B) testing-period recapture when spouse.lastMonthRule.satisfiesTestingPeriod is false",
		})
	}
	if len(insufficient) > 0 {
		base.Status = "insufficient_input"
		base.Issues = insufficient
		return base, nil
	}

	selfOnlyLimitCents, familyLimitCents, catchUpCents, err := loadHSAStatutoryLimitsCents(v.startYear)
	if err != nil {
		return HSAStrategyComparisonResult{}, err
	}

	spendHSACents := v.openingHSACents
	if v.spouse != nil {
		spendHSACents, err = addCentsChecked(spendHSACents, v.spouse.openingHSACents)
		if err != nil {
			return HSAStrategyComparisonResult{}, err
		}
	}
	deferHSACents := spendHSACents
	spendReceiptsCents := v.existingReceiptsCents
	deferReceiptsCents := v.existingReceiptsCents
	sideBalCents := int64(0)
	sideBasisCents := int64(0)
	cumYieldTaxCents := int64(0)

	var (
		totalQMECents         int64
		totalAllowedEmp       int64
		totalAllowedEE        int64
		totalCappedExcess     int64
		totalIncTaxSaved      int64
		totalFICASaved        int64
		year2RecaptureCents   int64
		totalRecaptureCents   int64
		totalRecaptureIncTax  int64
		totalRecapturePenalty int64
		curQMECents           int64
		breakEvenYear         *int
		lastSideLtcgCents     int64
		lastSpendVal          hsaTerminalValuation
		lastDeferVal          hsaTerminalValuation
		lastSpendSideAT       int64
	)

	rAppMillionths := v.altReturnMillionths - v.altYieldMillionths
	tauYieldMillionths := v.ltcgMillionths
	if v.altYieldTaxKind == "ordinary_interest" {
		tauYieldMillionths = v.currOrdMillionths
	}

	rows := make([]HSAStrategyYearRow, 0, v.horizonYears)
	for t := 1; t <= v.horizonYears; t++ {
		if err := ctx.Err(); err != nil {
			return HSAStrategyComparisonResult{}, err
		}
		calYear := v.startYear + t - 1
		age := v.ownerAge + t - 1

		// 1. QME M_t
		var qmeCents int64
		if t == 1 {
			qmeCents = v.annualQMECents
		} else {
			growth, err := roundHalfUpRate(curQMECents, v.qmeGrowthMillionths)
			if err != nil {
				return HSAStrategyComparisonResult{}, err
			}
			qmeCents, err = addCentsChecked(curQMECents, growth)
			if err != nil {
				return HSAStrategyComparisonResult{}, err
			}
		}
		curQMECents = qmeCents
		totalQMECents, err = addCentsChecked(totalQMECents, qmeCents)
		if err != nil {
			return HSAStrategyComparisonResult{}, err
		}

		// 2. Eligible months & statutory limit
		regularEligMonths := hsaYearRegularEligMonths(t, age, v.medicareEnrollmentAge, v.firstYearEligibleMonths, v.medicareRetroStartMonthIdx)
		eligMonths := regularEligMonths
		if t == 1 && v.lastMonthRule != nil && v.lastMonthRule.EligibleDec1 {
			eligMonths = 12
		}

		var statLimitObs Balance
		var limitCents int64
		var allowedEmp, allowedEE, plannedTotal, ficaSaved int64
		if v.spouse != nil {
			spouseAge := v.spouse.ownerAge + t - 1
			spouseRegularEligMonths := hsaYearRegularEligMonths(t, spouseAge, v.spouse.medicareEnrollmentAge, v.spouse.firstYearEligibleMonths, v.spouse.medicareRetroStartMonthIdx)
			spouseEligMonths := spouseRegularEligMonths
			if t == 1 && v.spouse.lastMonthRule != nil && v.spouse.lastMonthRule.EligibleDec1 {
				spouseEligMonths = 12
			}

			var limit1, limit2, sharedCents int64
			if v.coverage != "" {
				limit1, limit2, sharedCents = computeDualSpouseLimits(age, spouseAge, eligMonths, spouseEligMonths, familyLimitCents, catchUpCents, v.spouse.hasPrimaryFamilyLimitShare, v.spouse.primaryFamilyLimitShareCents)
				if v.spouse.hasPrimaryFamilyLimitShare && t == 1 && v.spouse.primaryFamilyLimitShareCents > sharedCents {
					return HSAStrategyComparisonResult{}, contractjson.At("spouse", contractjson.At("primaryFamilyLimitShare", fmt.Errorf("primaryFamilyLimitShare exceeds the $%.2f jointly allocable family limit for %d", float64(sharedCents)/100, calYear)))
				}
				limitCents = limit1 + limit2
				statLimitObs = KnownBalance(USDFromCents(limitCents))
			}

			var allowedEmp1, allowedEE1, allowedEmp2, allowedEE2 int64
			if v.coverage != "" {
				allowedEmp1 = min(v.annualEmployerCents, limit1)
				allowedEE1 = min(v.annualEmployeeCents, limit1-allowedEmp1)
				allowedEmp2 = min(v.spouse.annualEmployerCents, limit2)
				allowedEE2 = min(v.spouse.annualEmployeeCents, limit2-allowedEmp2)
				if t == 1 {
					regLimit1, regLimit2, _ := computeDualSpouseLimits(age, spouseAge, regularEligMonths, spouseRegularEligMonths, familyLimitCents, catchUpCents, v.spouse.hasPrimaryFamilyLimitShare, v.spouse.primaryFamilyLimitShareCents)
					if v.lastMonthRule != nil && v.lastMonthRule.EligibleDec1 && !v.lastMonthRule.SatisfiesTestingPeriod {
						year2RecaptureCents += max(int64(0), (allowedEmp1+allowedEE1)-regLimit1)
					}
					if v.spouse.lastMonthRule != nil && v.spouse.lastMonthRule.EligibleDec1 && !v.spouse.lastMonthRule.SatisfiesTestingPeriod {
						year2RecaptureCents += max(int64(0), (allowedEmp2+allowedEE2)-regLimit2)
					}
				}
			}
			allowedEmp = allowedEmp1 + allowedEmp2
			allowedEE = allowedEE1 + allowedEE2
			planned1, err := addCentsChecked(v.annualEmployerCents, v.annualEmployeeCents)
			if err != nil {
				return HSAStrategyComparisonResult{}, err
			}
			planned2, err := addCentsChecked(v.spouse.annualEmployerCents, v.spouse.annualEmployeeCents)
			if err != nil {
				return HSAStrategyComparisonResult{}, err
			}
			plannedTotal, err = addCentsChecked(planned1, planned2)
			if err != nil {
				return HSAStrategyComparisonResult{}, err
			}

			var fica1, fica2 int64
			if v.contributionChannel == "payroll_section_125" && v.hasPayrollFICA {
				fica1, err = roundHalfUpRate(allowedEE1, v.payrollFICAMillionths)
				if err != nil {
					return HSAStrategyComparisonResult{}, err
				}
			}
			if v.spouse.contributionChannel == "payroll_section_125" && v.spouse.hasPayrollFICA {
				fica2, err = roundHalfUpRate(allowedEE2, v.spouse.payrollFICAMillionths)
				if err != nil {
					return HSAStrategyComparisonResult{}, err
				}
			}
			ficaSaved, err = addCentsChecked(fica1, fica2)
			if err != nil {
				return HSAStrategyComparisonResult{}, err
			}
		} else {
			var baseLimit int64
			if v.coverage != "" {
				baseLimit = selfOnlyLimitCents
				if v.coverage == "family" {
					baseLimit = familyLimitCents
				}
				if age >= hsaCatchUpAge {
					baseLimit += catchUpCents
				}
				limitCents = (baseLimit * int64(eligMonths)) / 12
				statLimitObs = KnownBalance(USDFromCents(limitCents))
			}

			// 3. Contribution capping & tax savings
			if v.coverage != "" {
				allowedEmp = min(v.annualEmployerCents, limitCents)
				allowedEE = min(v.annualEmployeeCents, limitCents-allowedEmp)
				if t == 1 && v.lastMonthRule != nil && v.lastMonthRule.EligibleDec1 && !v.lastMonthRule.SatisfiesTestingPeriod {
					regularLimitCents := (baseLimit * int64(regularEligMonths)) / 12
					year2RecaptureCents = max(int64(0), (allowedEmp+allowedEE)-regularLimitCents)
				}
			}
			plannedTotal, err = addCentsChecked(v.annualEmployerCents, v.annualEmployeeCents)
			if err != nil {
				return HSAStrategyComparisonResult{}, err
			}
			if v.contributionChannel == "payroll_section_125" && v.hasPayrollFICA {
				ficaSaved, err = roundHalfUpRate(allowedEE, v.payrollFICAMillionths)
				if err != nil {
					return HSAStrategyComparisonResult{}, err
				}
			}
		}

		var rowRecapture, rowRecaptureTax, rowRecapturePenalty *USD
		if t == 2 && hasLastMonthRule {
			recapIncTax, err := roundHalfUpRate(year2RecaptureCents, v.currOrdMillionths)
			if err != nil {
				return HSAStrategyComparisonResult{}, err
			}
			recapPen, err := roundHalfUpRate(year2RecaptureCents, hsaTestingPeriodPenaltyMillionths)
			if err != nil {
				return HSAStrategyComparisonResult{}, err
			}
			totalRecaptureCents = year2RecaptureCents
			totalRecaptureIncTax = recapIncTax
			totalRecapturePenalty = recapPen
			rUSD := USDFromCents(year2RecaptureCents)
			tUSD := USDFromCents(recapIncTax)
			pUSD := USDFromCents(recapPen)
			rowRecapture = &rUSD
			rowRecaptureTax = &tUSD
			rowRecapturePenalty = &pUSD
		}
		allowedTotal := allowedEmp + allowedEE
		excessCapped := plannedTotal - allowedTotal

		incTaxSaved, err := roundHalfUpRate(allowedEE, v.currOrdMillionths)
		if err != nil {
			return HSAStrategyComparisonResult{}, err
		}

		totalAllowedEmp, err = addCentsChecked(totalAllowedEmp, allowedEmp)
		if err != nil {
			return HSAStrategyComparisonResult{}, err
		}
		totalAllowedEE, err = addCentsChecked(totalAllowedEE, allowedEE)
		if err != nil {
			return HSAStrategyComparisonResult{}, err
		}
		totalCappedExcess, err = addCentsChecked(totalCappedExcess, excessCapped)
		if err != nil {
			return HSAStrategyComparisonResult{}, err
		}
		totalIncTaxSaved, err = addCentsChecked(totalIncTaxSaved, incTaxSaved)
		if err != nil {
			return HSAStrategyComparisonResult{}, err
		}
		totalFICASaved, err = addCentsChecked(totalFICASaved, ficaSaved)
		if err != nil {
			return HSAStrategyComparisonResult{}, err
		}

		// 4. Beginning-of-year deposits & QME funding
		spendAvail, err := addCentsChecked(spendHSACents, allowedTotal)
		if err != nil {
			return HSAStrategyComparisonResult{}, err
		}
		deferAvail, err := addCentsChecked(deferHSACents, allowedTotal)
		if err != nil {
			return HSAStrategyComparisonResult{}, err
		}

		draw := min(spendAvail, qmeCents)
		spendInv := spendAvail - draw
		oopSpillover := qmeCents - draw
		spendReceiptsCents, err = addCentsChecked(spendReceiptsCents, oopSpillover)
		if err != nil {
			return HSAStrategyComparisonResult{}, err
		}
		sideInv, err := addCentsChecked(sideBalCents, draw)
		if err != nil {
			return HSAStrategyComparisonResult{}, err
		}
		sideBasisInv, err := addCentsChecked(sideBasisCents, draw)
		if err != nil {
			return HSAStrategyComparisonResult{}, err
		}

		deferInv := deferAvail
		deferReceiptsCents, err = addCentsChecked(deferReceiptsCents, qmeCents)
		if err != nil {
			return HSAStrategyComparisonResult{}, err
		}

		// 5. Full-year growth & taxable yield drag
		spendHSAGrowth, err := roundHalfUpRate(spendInv, v.hsaReturnMillionths)
		if err != nil {
			return HSAStrategyComparisonResult{}, err
		}
		spendHSACents, err = addCentsChecked(spendInv, spendHSAGrowth)
		if err != nil {
			return HSAStrategyComparisonResult{}, err
		}
		deferHSAGrowth, err := roundHalfUpRate(deferInv, v.hsaReturnMillionths)
		if err != nil {
			return HSAStrategyComparisonResult{}, err
		}
		deferHSACents, err = addCentsChecked(deferInv, deferHSAGrowth)
		if err != nil {
			return HSAStrategyComparisonResult{}, err
		}

		grossYield, err := roundHalfUpRate(sideInv, v.altYieldMillionths)
		if err != nil {
			return HSAStrategyComparisonResult{}, err
		}
		yieldTax, err := roundHalfUpRate(grossYield, tauYieldMillionths)
		if err != nil {
			return HSAStrategyComparisonResult{}, err
		}
		netYield := grossYield - yieldTax
		priceApp, err := roundHalfUpRate(sideInv, rAppMillionths)
		if err != nil {
			return HSAStrategyComparisonResult{}, err
		}
		sideBalCents, err = addCentsChecked(sideInv, netYield)
		if err != nil {
			return HSAStrategyComparisonResult{}, err
		}
		sideBalCents, err = addCentsChecked(sideBalCents, priceApp)
		if err != nil {
			return HSAStrategyComparisonResult{}, err
		}
		sideBasisCents, err = addCentsChecked(sideBasisInv, netYield)
		if err != nil {
			return HSAStrategyComparisonResult{}, err
		}
		cumYieldTaxCents, err = addCentsChecked(cumYieldTaxCents, yieldTax)
		if err != nil {
			return HSAStrategyComparisonResult{}, err
		}

		// 6. End-of-year after-tax valuation
		unrealizedGain := max(int64(0), sideBalCents-sideBasisCents)
		sideLtcg, err := roundHalfUpRate(unrealizedGain, v.ltcgMillionths)
		if err != nil {
			return HSAStrategyComparisonResult{}, err
		}
		sideAfterTax := sideBalCents - sideLtcg

		spendVal, err := valueHSABalance(spendHSACents, spendReceiptsCents, age, v.terminalWithdrawalKind, v.horizonOrdMillionths)
		if err != nil {
			return HSAStrategyComparisonResult{}, err
		}
		deferVal, err := valueHSABalance(deferHSACents, deferReceiptsCents, age, v.terminalWithdrawalKind, v.horizonOrdMillionths)
		if err != nil {
			return HSAStrategyComparisonResult{}, err
		}

		spendWealth, err := addCentsChecked(spendVal.afterTaxCents, sideAfterTax)
		if err != nil {
			return HSAStrategyComparisonResult{}, err
		}
		deferWealth := deferVal.afterTaxCents
		netAdv, err := subCentsChecked(deferWealth, spendWealth)
		if err != nil {
			return HSAStrategyComparisonResult{}, err
		}
		if breakEvenYear == nil && netAdv > 0 {
			yr := t
			breakEvenYear = &yr
		}

		lastSideLtcgCents = sideLtcg
		lastSpendVal = spendVal
		lastDeferVal = deferVal
		lastSpendSideAT = sideAfterTax

		rows = append(rows, HSAStrategyYearRow{
			Year:                         t,
			CalendarYear:                 calYear,
			OwnerAge:                     age,
			QualifiedMedicalExpense:      USDFromCents(qmeCents),
			StatutoryLimit:               statLimitObs,
			AllowedEmployerContribution:  USDFromCents(allowedEmp),
			AllowedEmployeeContribution:  USDFromCents(allowedEE),
			ExcessContributionCapped:     USDFromCents(excessCapped),
			TestingPeriodRecapture:       rowRecapture,
			TestingPeriodIncomeTax:       rowRecaptureTax,
			TestingPeriodPenalty:         rowRecapturePenalty,
			SpendNowHSADraw:              USDFromCents(draw),
			SpendNowOutOfPocketSpillover: USDFromCents(oopSpillover),
			SpendNowHSABalance:           USDFromCents(spendHSACents),
			SpendNowSideBalance:          USDFromCents(sideBalCents),
			SpendNowAfterTaxWealth:       USDFromCents(spendWealth),
			InvestAndDeferHSABalance:     USDFromCents(deferHSACents),
			InvestAndDeferShoebox:        USDFromCents(deferReceiptsCents),
			InvestAndDeferAfterTaxWealth: USDFromCents(deferWealth),
			NetAdvantage:                 USDFromCents(netAdv),
		})
	}

	horizonAge := v.ownerAge + v.horizonYears - 1
	totalUpfrontSaved, err := addCentsChecked(totalIncTaxSaved, totalFICASaved)
	if err != nil {
		return HSAStrategyComparisonResult{}, err
	}
	spendTerminalWealth, err := addCentsChecked(lastSpendVal.afterTaxCents, lastSpendSideAT)
	if err != nil {
		return HSAStrategyComparisonResult{}, err
	}
	deferTerminalWealth := lastDeferVal.afterTaxCents
	netAdvTerminal, err := subCentsChecked(deferTerminalWealth, spendTerminalWealth)
	if err != nil {
		return HSAStrategyComparisonResult{}, err
	}

	// Alternative exit valuations at horizon.
	qualSpendWealth, err := addCentsChecked(spendHSACents, lastSpendSideAT)
	if err != nil {
		return HSAStrategyComparisonResult{}, err
	}
	qualNetAdvCents, err := subCentsChecked(deferHSACents, qualSpendWealth)
	if err != nil {
		return HSAStrategyComparisonResult{}, err
	}

	var shoeboxAdvObs Balance
	straddles65AtHorizon := v.spouse != nil && (horizonAge < 65) != (v.spouse.ownerAge+v.horizonYears-1 < 65)
	if v.hasHorizonOrd && !straddles65AtHorizon {
		spNonQ, err := valueHSABalance(spendHSACents, spendReceiptsCents, horizonAge, "shoebox_then_nonqualified", v.horizonOrdMillionths)
		if err != nil {
			return HSAStrategyComparisonResult{}, err
		}
		dfNonQ, err := valueHSABalance(deferHSACents, deferReceiptsCents, horizonAge, "shoebox_then_nonqualified", v.horizonOrdMillionths)
		if err != nil {
			return HSAStrategyComparisonResult{}, err
		}
		spNonQWealth, err := addCentsChecked(spNonQ.afterTaxCents, lastSpendSideAT)
		if err != nil {
			return HSAStrategyComparisonResult{}, err
		}
		nonQAdv, err := subCentsChecked(dfNonQ.afterTaxCents, spNonQWealth)
		if err != nil {
			return HSAStrategyComparisonResult{}, err
		}
		shoeboxAdvObs = KnownBalance(USDFromCents(nonQAdv))
	}

	totalQMEUSD := USDFromCents(totalQMECents)
	netAdvUSD := USDFromCents(netAdvTerminal)
	qualNetAdvUSD := USDFromCents(qualNetAdvCents)

	base.Status = "complete"
	base.TotalQualifiedMedicalExpenses = &totalQMEUSD
	base.Contributions = &HSAContributionSummary{
		TotalAllowedEmployer:  USDFromCents(totalAllowedEmp),
		TotalAllowedEmployee:  USDFromCents(totalAllowedEE),
		TotalCappedExcess:     USDFromCents(totalCappedExcess),
		FederalIncomeTaxSaved: USDFromCents(totalIncTaxSaved),
		PayrollFICATaxSaved:   USDFromCents(totalFICASaved),
		TotalUpfrontTaxSaved:  USDFromCents(totalUpfrontSaved),
	}
	if hasLastMonthRule {
		rUSD := USDFromCents(totalRecaptureCents)
		tUSD := USDFromCents(totalRecaptureIncTax)
		pUSD := USDFromCents(totalRecapturePenalty)
		base.Contributions.TestingPeriodRecapture = &rUSD
		base.Contributions.TestingPeriodIncomeTax = &tUSD
		base.Contributions.TestingPeriodPenalty = &pUSD
	}
	base.SpendNow = &HSAStrategyOutcome{
		HSAClosingBalance:         USDFromCents(spendHSACents),
		SideAccountClosingBalance: USDFromCents(sideBalCents),
		SideAccountCostBasis:      USDFromCents(sideBasisCents),
		CumulativeYieldTaxPaid:    USDFromCents(cumYieldTaxCents),
		SideAccountTerminalTax:    USDFromCents(lastSideLtcgCents),
		UnreimbursedReceipts:      USDFromCents(spendReceiptsCents),
		HSAQualifiedPortion:       USDFromCents(lastSpendVal.qualCents),
		HSANonQualifiedPortion:    USDFromCents(lastSpendVal.nonQualCents),
		HSATerminalIncomeTax:      USDFromCents(lastSpendVal.ordTaxCents),
		HSATerminalPenalty:        USDFromCents(lastSpendVal.penaltyCents),
		TerminalAfterTaxWealth:    USDFromCents(spendTerminalWealth),
	}
	base.InvestAndDefer = &HSAStrategyOutcome{
		HSAClosingBalance:         USDFromCents(deferHSACents),
		SideAccountClosingBalance: USD{},
		SideAccountCostBasis:      USD{},
		CumulativeYieldTaxPaid:    USD{},
		SideAccountTerminalTax:    USD{},
		UnreimbursedReceipts:      USDFromCents(deferReceiptsCents),
		HSAQualifiedPortion:       USDFromCents(lastDeferVal.qualCents),
		HSANonQualifiedPortion:    USDFromCents(lastDeferVal.nonQualCents),
		HSATerminalIncomeTax:      USDFromCents(lastDeferVal.ordTaxCents),
		HSATerminalPenalty:        USDFromCents(lastDeferVal.penaltyCents),
		TerminalAfterTaxWealth:    USDFromCents(deferTerminalWealth),
	}
	base.NetAdvantage = &netAdvUSD
	base.BreakEvenYear = breakEvenYear
	base.QualifiedMedicalNetAdvantage = &qualNetAdvUSD
	base.ShoeboxThenNonQualifiedNetAdvantage = &shoeboxAdvObs
	base.Years = rows

	return base, nil
}
