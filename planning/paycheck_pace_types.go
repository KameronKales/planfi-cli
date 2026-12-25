package planning

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/specialist"
)

// Canonical status, filing status, HSA coverage, warning severity, warning code,
// and out-of-scope tax treatment constants for CheckPaycheckPace.
const (
	PaycheckPaceTaxYear2026 = 2026

	PaycheckPaceStatusComplete    = "complete"
	PaycheckPaceStatusUnsupported = "unsupported"

	PaycheckHSACoverageSelfOnly = "self_only"
	PaycheckHSACoverageFamily   = "family"

	PaycheckWarningSeverityHigh    = "high"
	PaycheckWarningSeverityWarning = "warning"
	PaycheckWarningSeverityInfo    = "info"

	PaycheckWarningEarly401kCapOutMatchForfeiture   = "early_401k_cap_out_match_forfeiture"
	PaycheckWarningMandatoryRothCatchupPlanLacks    = "mandatory_roth_catchup_plan_lacks_roth"
	PaycheckWarningMandatoryRothCatchupReclassified = "mandatory_roth_catchup_reclassification"
	PaycheckWarningPriorYearFICAWagesNotProvided    = "prior_year_fica_wages_not_provided"
	PaycheckWarningSection415cCapReached            = "section_415c_cap_reached"
	PaycheckWarningProjected402gExcessDeferral      = "projected_402g_excess_deferral"
	PaycheckWarningHSALastMonthTestingPeriod        = "hsa_last_month_testing_period"
	PaycheckWarningHSAMFJFamilyCoverageElevation    = "hsa_mfj_family_coverage_elevation"
	PaycheckWarningProjectedHSAExcessContribution   = "projected_hsa_excess_contribution"
	PaycheckWarningNoRemainingPayPeriodsWithholding = "no_remaining_pay_periods_for_withholding"
	PaycheckWarningTaxYearNetCapitalLossPresent     = "tax_year_net_capital_loss_present"
	PaycheckWarningTaxYearK1ComplexItemsExcluded    = "tax_year_k1_complex_items_excluded"

	PaycheckTreatmentStateTax               = "state_tax"
	PaycheckTreatmentAMT                    = "amt"
	PaycheckTreatmentSelfEmploymentTax      = "self_employment_tax"
	PaycheckTreatmentForeignEarnedIncome    = "foreign_earned_income"
	PaycheckTreatmentNonCalendarPayrollYear = "non_calendar_payroll_year"
	PaycheckTreatmentHSAMidYearCoverage     = "hsa_mid_year_coverage_change"

	paycheckMinAge                 = 0
	paycheckMaxAge                 = 120
	paycheckMaxRemainingPayPeriods = 53
	paycheckMaxHSAMonths           = 12
	paycheckMinMatchTiers          = 1
	paycheckMaxMatchTiers          = 3
	paycheckMinMatchRateBps        = 1
	paycheckMaxMatchRateBps        = 20000
	paycheckMinMatchGrossPctBps    = 1
	paycheckMaxMatchGrossPctBps    = 10000
)

var paycheckCanonicalExclusions = []string{
	PaycheckTreatmentStateTax,
	PaycheckTreatmentAMT,
	PaycheckTreatmentSelfEmploymentTax,
	PaycheckTreatmentForeignEarnedIncome,
	PaycheckTreatmentNonCalendarPayrollYear,
	PaycheckTreatmentHSAMidYearCoverage,
}

var paycheckUnsupportedTreatmentMessages = map[string]string{
	PaycheckTreatmentStateTax:               "State and local income tax withholding and liability are outside the federal-only paycheck pace scope.",
	PaycheckTreatmentAMT:                    "Alternative Minimum Tax (IRC §55) is outside the paycheck pace scope.",
	PaycheckTreatmentSelfEmploymentTax:      "Self-employment tax (Schedule SE / IRC §1401) is outside the W-2 paycheck pace scope.",
	PaycheckTreatmentForeignEarnedIncome:    "Foreign earned income exclusion and foreign tax credits (Form 2555 / IRC §911) are outside the paycheck pace scope.",
	PaycheckTreatmentNonCalendarPayrollYear: "Non-calendar fiscal payroll years are outside the calendar-year paycheck pace scope.",
	PaycheckTreatmentHSAMidYearCoverage:     "Mid-year HSA coverage switches between self-only and family HDHP tiers are outside the paycheck pace scope.",
}

// PaycheckPaceRequest captures household W-2 payroll actuals, remaining pay
// periods, 401(k)/HSA deferral settings, prior-employer YTD totals, and
// prior-year IRC §6654 safe-harbor inputs for a mid-year paycheck pace check.
type PaycheckPaceRequest struct {
	TaxYear                     int                     `json:"taxYear,omitempty"`
	FilingStatus                string                  `json:"filingStatus"`
	SpouseAge                   *int                    `json:"spouseAge,omitempty"`
	Earners                     []PaycheckEarnerInput   `json:"earners"`
	PrimarySpouseHSAFamilyShare *USD                    `json:"primarySpouseHsaFamilyShare,omitempty"`
	OtherOrdinaryIncome         USD                     `json:"otherOrdinaryIncome,omitempty"`
	LongTermCapitalGains        USD                     `json:"longTermCapitalGains,omitempty"`
	OtherNetInvestmentIncome    USD                     `json:"otherNetInvestmentIncome,omitempty"`
	AboveTheLineDeductions      USD                     `json:"aboveTheLineDeductions,omitempty"`
	StateAndLocalTaxesPaid      USD                     `json:"stateAndLocalTaxesPaid,omitempty"`
	OtherItemizedDeductions     USD                     `json:"otherItemizedDeductions,omitempty"`
	NonrefundableTaxCredits     USD                     `json:"nonrefundableTaxCredits,omitempty"`
	RefundableTaxCredits        USD                     `json:"refundableTaxCredits,omitempty"`
	EstimatedTaxPaymentsMade    USD                     `json:"estimatedTaxPaymentsMade,omitempty"`
	PriorYear                   *PaycheckPriorYearInput `json:"priorYear,omitempty"`
	RequiredTaxTreatments       []string                `json:"requiredTaxTreatments,omitempty"`
	AlertMaterialityUSD         *USD                    `json:"alertMaterialityUsd,omitempty"`
	TaxPriorityOrder            []string                `json:"taxPriorityOrder,omitempty"`
	UseTaxYearPosition          bool                    `json:"useTaxYearPosition,omitempty"`
	AsOf                        string                  `json:"asOf,omitempty"`
}

// UnmarshalJSON strictly decodes a PaycheckPaceRequest, rejecting unknown or
// duplicate fields, nulls, missing required fields, and explicit unsupported
// taxYear values with exact RFC 6901 JSON pointers.
func (r *PaycheckPaceRequest) UnmarshalJSON(raw []byte) error {
	var wire struct {
		TaxYear                     *int                    `json:"taxYear,omitempty"`
		FilingStatus                string                  `json:"filingStatus"`
		SpouseAge                   *int                    `json:"spouseAge,omitempty"`
		Earners                     []PaycheckEarnerInput   `json:"earners"`
		PrimarySpouseHSAFamilyShare *USD                    `json:"primarySpouseHsaFamilyShare,omitempty"`
		OtherOrdinaryIncome         USD                     `json:"otherOrdinaryIncome,omitempty"`
		LongTermCapitalGains        USD                     `json:"longTermCapitalGains,omitempty"`
		OtherNetInvestmentIncome    USD                     `json:"otherNetInvestmentIncome,omitempty"`
		AboveTheLineDeductions      USD                     `json:"aboveTheLineDeductions,omitempty"`
		StateAndLocalTaxesPaid      USD                     `json:"stateAndLocalTaxesPaid,omitempty"`
		OtherItemizedDeductions     USD                     `json:"otherItemizedDeductions,omitempty"`
		NonrefundableTaxCredits     USD                     `json:"nonrefundableTaxCredits,omitempty"`
		RefundableTaxCredits        USD                     `json:"refundableTaxCredits,omitempty"`
		EstimatedTaxPaymentsMade    USD                     `json:"estimatedTaxPaymentsMade,omitempty"`
		PriorYear                   *PaycheckPriorYearInput `json:"priorYear,omitempty"`
		RequiredTaxTreatments       []string                `json:"requiredTaxTreatments,omitempty"`
		AlertMaterialityUSD         *USD                    `json:"alertMaterialityUsd,omitempty"`
		TaxPriorityOrder            json.RawMessage         `json:"taxPriorityOrder,omitempty"`
		UseTaxYearPosition          bool                    `json:"useTaxYearPosition,omitempty"`
		AsOf                        *string                 `json:"asOf,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	taxYear := PaycheckPaceTaxYear2026
	if wire.TaxYear != nil {
		if *wire.TaxYear != PaycheckPaceTaxYear2026 {
			return contractjson.At("taxYear", fmt.Errorf("taxYear must be %d (got %d)", PaycheckPaceTaxYear2026, *wire.TaxYear))
		}
		taxYear = *wire.TaxYear
	}
	var taxPriorityOrder []string
	if len(wire.TaxPriorityOrder) > 0 {
		var err error
		taxPriorityOrder, err = decodeStrictStringSlice(wire.TaxPriorityOrder)
		if err != nil {
			return contractjson.At("taxPriorityOrder", err)
		}
	}
	asOf := ""
	if wire.AsOf != nil {
		if strings.TrimSpace(*wire.AsOf) == "" {
			return contractjson.At("asOf", errors.New("use YYYY-MM-DD format"))
		}
		asOf = *wire.AsOf
	}
	*r = PaycheckPaceRequest{
		TaxYear:                     taxYear,
		FilingStatus:                wire.FilingStatus,
		SpouseAge:                   wire.SpouseAge,
		Earners:                     wire.Earners,
		PrimarySpouseHSAFamilyShare: wire.PrimarySpouseHSAFamilyShare,
		OtherOrdinaryIncome:         wire.OtherOrdinaryIncome,
		LongTermCapitalGains:        wire.LongTermCapitalGains,
		OtherNetInvestmentIncome:    wire.OtherNetInvestmentIncome,
		AboveTheLineDeductions:      wire.AboveTheLineDeductions,
		StateAndLocalTaxesPaid:      wire.StateAndLocalTaxesPaid,
		OtherItemizedDeductions:     wire.OtherItemizedDeductions,
		NonrefundableTaxCredits:     wire.NonrefundableTaxCredits,
		RefundableTaxCredits:        wire.RefundableTaxCredits,
		EstimatedTaxPaymentsMade:    wire.EstimatedTaxPaymentsMade,
		PriorYear:                   wire.PriorYear,
		RequiredTaxTreatments:       wire.RequiredTaxTreatments,
		AlertMaterialityUSD:         wire.AlertMaterialityUSD,
		TaxPriorityOrder:            taxPriorityOrder,
		UseTaxYearPosition:          wire.UseTaxYearPosition,
		AsOf:                        asOf,
	}
	return nil
}

// PaycheckEarnerInput captures one W-2 earner's YTD payroll actuals, remaining
// pay schedule, optional 401(k)/HSA elections, and optional prior-employer YTD
// totals for the calendar year.
type PaycheckEarnerInput struct {
	ID                                   string                      `json:"id"`
	Age                                  int                         `json:"age"`
	RemainingPayPeriods                  int                         `json:"remainingPayPeriods"`
	GrossPerPaycheck                     USD                         `json:"grossPerPaycheck"`
	YTDGross                             USD                         `json:"ytdGross"`
	YTDFederalWithholding                USD                         `json:"ytdFederalWithholding"`
	CurrentFederalWithholdingPerPaycheck USD                         `json:"currentFederalWithholdingPerPaycheck"`
	YTDSupplementalPay                   USD                         `json:"ytdSupplementalPay,omitempty"`
	ExpectedSupplementalPay              USD                         `json:"expectedSupplementalPay,omitempty"`
	ExpectedSupplementalWithholding      *USD                        `json:"expectedSupplementalWithholding,omitempty"`
	YTDPreTaxSection125                  USD                         `json:"ytdPreTaxSection125,omitempty"`
	PreTaxSection125PerPaycheck          USD                         `json:"preTaxSection125PerPaycheck,omitempty"`
	K401                                 *Paycheck401kInput          `json:"k401,omitempty"`
	HSA                                  *PaycheckHSAInput           `json:"hsa,omitempty"`
	PriorEmployer                        *PaycheckPriorEmployerInput `json:"priorEmployer,omitempty"`
}

// UnmarshalJSON strictly decodes one PaycheckEarnerInput.
func (e *PaycheckEarnerInput) UnmarshalJSON(raw []byte) error {
	var wire struct {
		ID                                   string                      `json:"id"`
		Age                                  int                         `json:"age"`
		RemainingPayPeriods                  int                         `json:"remainingPayPeriods"`
		GrossPerPaycheck                     USD                         `json:"grossPerPaycheck"`
		YTDGross                             USD                         `json:"ytdGross"`
		YTDFederalWithholding                USD                         `json:"ytdFederalWithholding"`
		CurrentFederalWithholdingPerPaycheck USD                         `json:"currentFederalWithholdingPerPaycheck"`
		YTDSupplementalPay                   USD                         `json:"ytdSupplementalPay,omitempty"`
		ExpectedSupplementalPay              USD                         `json:"expectedSupplementalPay,omitempty"`
		ExpectedSupplementalWithholding      *USD                        `json:"expectedSupplementalWithholding,omitempty"`
		YTDPreTaxSection125                  USD                         `json:"ytdPreTaxSection125,omitempty"`
		PreTaxSection125PerPaycheck          USD                         `json:"preTaxSection125PerPaycheck,omitempty"`
		K401                                 *Paycheck401kInput          `json:"k401,omitempty"`
		HSA                                  *PaycheckHSAInput           `json:"hsa,omitempty"`
		PriorEmployer                        *PaycheckPriorEmployerInput `json:"priorEmployer,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	*e = PaycheckEarnerInput{
		ID:                                   wire.ID,
		Age:                                  wire.Age,
		RemainingPayPeriods:                  wire.RemainingPayPeriods,
		GrossPerPaycheck:                     wire.GrossPerPaycheck,
		YTDGross:                             wire.YTDGross,
		YTDFederalWithholding:                wire.YTDFederalWithholding,
		CurrentFederalWithholdingPerPaycheck: wire.CurrentFederalWithholdingPerPaycheck,
		YTDSupplementalPay:                   wire.YTDSupplementalPay,
		ExpectedSupplementalPay:              wire.ExpectedSupplementalPay,
		ExpectedSupplementalWithholding:      wire.ExpectedSupplementalWithholding,
		YTDPreTaxSection125:                  wire.YTDPreTaxSection125,
		PreTaxSection125PerPaycheck:          wire.PreTaxSection125PerPaycheck,
		K401:                                 wire.K401,
		HSA:                                  wire.HSA,
		PriorEmployer:                        wire.PriorEmployer,
	}
	return nil
}

// Paycheck401kInput captures current-employer 401(k) YTD deferrals, ongoing
// per-paycheck elections, SECURE 2.0 §603 Roth catch-up inputs, and optional
// tiered employer matching rules.
type Paycheck401kInput struct {
	YTDPreTaxDeferral          USD                     `json:"ytdPreTaxDeferral,omitempty"`
	YTDRothDeferral            USD                     `json:"ytdRothDeferral,omitempty"`
	YTDEmployerMatch           USD                     `json:"ytdEmployerMatch,omitempty"`
	CurrentPreTaxPerPaycheck   USD                     `json:"currentPreTaxPerPaycheck,omitempty"`
	CurrentRothPerPaycheck     USD                     `json:"currentRothPerPaycheck,omitempty"`
	PriorYearEmployerFICAWages *USD                    `json:"priorYearEmployerFicaWages,omitempty"`
	PlanOffersRoth             *bool                   `json:"planOffersRoth,omitempty"`
	EmployerMatch              *Paycheck401kMatchInput `json:"employerMatch,omitempty"`
}

// UnmarshalJSON strictly decodes a Paycheck401kInput.
func (k *Paycheck401kInput) UnmarshalJSON(raw []byte) error {
	var wire struct {
		YTDPreTaxDeferral          USD                     `json:"ytdPreTaxDeferral,omitempty"`
		YTDRothDeferral            USD                     `json:"ytdRothDeferral,omitempty"`
		YTDEmployerMatch           USD                     `json:"ytdEmployerMatch,omitempty"`
		CurrentPreTaxPerPaycheck   USD                     `json:"currentPreTaxPerPaycheck,omitempty"`
		CurrentRothPerPaycheck     USD                     `json:"currentRothPerPaycheck,omitempty"`
		PriorYearEmployerFICAWages *USD                    `json:"priorYearEmployerFicaWages,omitempty"`
		PlanOffersRoth             *bool                   `json:"planOffersRoth,omitempty"`
		EmployerMatch              *Paycheck401kMatchInput `json:"employerMatch,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	*k = Paycheck401kInput{
		YTDPreTaxDeferral:          wire.YTDPreTaxDeferral,
		YTDRothDeferral:            wire.YTDRothDeferral,
		YTDEmployerMatch:           wire.YTDEmployerMatch,
		CurrentPreTaxPerPaycheck:   wire.CurrentPreTaxPerPaycheck,
		CurrentRothPerPaycheck:     wire.CurrentRothPerPaycheck,
		PriorYearEmployerFICAWages: wire.PriorYearEmployerFICAWages,
		PlanOffersRoth:             wire.PlanOffersRoth,
		EmployerMatch:              wire.EmployerMatch,
	}
	return nil
}

// Paycheck401kMatchInput describes an employer's per-paycheck 401(k) matching
// tier schedule and whether the plan performs a year-end true-up.
type Paycheck401kMatchInput struct {
	Tiers     []Paycheck401kMatchTier `json:"tiers"`
	HasTrueUp bool                    `json:"hasTrueUp,omitempty"`
}

// UnmarshalJSON strictly decodes a Paycheck401kMatchInput.
func (m *Paycheck401kMatchInput) UnmarshalJSON(raw []byte) error {
	var wire struct {
		Tiers     []Paycheck401kMatchTier `json:"tiers"`
		HasTrueUp bool                    `json:"hasTrueUp,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	*m = Paycheck401kMatchInput{
		Tiers:     wire.Tiers,
		HasTrueUp: wire.HasTrueUp,
	}
	return nil
}

// Paycheck401kMatchTier defines one sequential employer matching tier:
// matchRateBps (e.g. 10000 for 100%, 5000 for 50%) applied to employee
// deferrals up to upToGrossPctBps (e.g. 400 for 4%) of matchable gross pay.
type Paycheck401kMatchTier struct {
	MatchRateBps    int `json:"matchRateBps"`
	UpToGrossPctBps int `json:"upToGrossPctBps"`
}

// UnmarshalJSON strictly decodes a Paycheck401kMatchTier.
func (t *Paycheck401kMatchTier) UnmarshalJSON(raw []byte) error {
	var wire struct {
		MatchRateBps    int `json:"matchRateBps"`
		UpToGrossPctBps int `json:"upToGrossPctBps"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	*t = Paycheck401kMatchTier{
		MatchRateBps:    wire.MatchRateBps,
		UpToGrossPctBps: wire.UpToGrossPctBps,
	}
	return nil
}

// PaycheckHSAInput captures an earner's IRC §223 HDHP coverage, eligible
// months, last-month rule election, and employee/employer HSA contributions.
type PaycheckHSAInput struct {
	Coverage                   string `json:"coverage"`
	EligibleMonths             int    `json:"eligibleMonths"`
	LastMonthRule              bool   `json:"lastMonthRule,omitempty"`
	YTDEmployee                USD    `json:"ytdEmployee,omitempty"`
	YTDEmployer                USD    `json:"ytdEmployer,omitempty"`
	CurrentEmployeePerPaycheck USD    `json:"currentEmployeePerPaycheck,omitempty"`
	CurrentEmployerPerPaycheck USD    `json:"currentEmployerPerPaycheck,omitempty"`
}

// UnmarshalJSON strictly decodes a PaycheckHSAInput.
func (h *PaycheckHSAInput) UnmarshalJSON(raw []byte) error {
	var wire struct {
		Coverage                   string `json:"coverage"`
		EligibleMonths             int    `json:"eligibleMonths"`
		LastMonthRule              bool   `json:"lastMonthRule,omitempty"`
		YTDEmployee                USD    `json:"ytdEmployee,omitempty"`
		YTDEmployer                USD    `json:"ytdEmployer,omitempty"`
		CurrentEmployeePerPaycheck USD    `json:"currentEmployeePerPaycheck,omitempty"`
		CurrentEmployerPerPaycheck USD    `json:"currentEmployerPerPaycheck,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	*h = PaycheckHSAInput{
		Coverage:                   wire.Coverage,
		EligibleMonths:             wire.EligibleMonths,
		LastMonthRule:              wire.LastMonthRule,
		YTDEmployee:                wire.YTDEmployee,
		YTDEmployer:                wire.YTDEmployer,
		CurrentEmployeePerPaycheck: wire.CurrentEmployeePerPaycheck,
		CurrentEmployerPerPaycheck: wire.CurrentEmployerPerPaycheck,
	}
	return nil
}

// PaycheckPriorEmployerInput captures calendar-year YTD wages, deferrals, and
// tax withholding from a prior W-2 employer after a mid-year job change.
type PaycheckPriorEmployerInput struct {
	YTDGross                         USD  `json:"ytdGross,omitempty"`
	YTDPreTax401k                    USD  `json:"ytdPreTax401k,omitempty"`
	YTDRoth401k                      USD  `json:"ytdRoth401k,omitempty"`
	YTDHSAEmployee                   USD  `json:"ytdHsaEmployee,omitempty"`
	YTDHSAEmployer                   USD  `json:"ytdHsaEmployer,omitempty"`
	YTDPreTaxSection125              USD  `json:"ytdPreTaxSection125,omitempty"`
	YTDFederalWithholding            USD  `json:"ytdFederalWithholding,omitempty"`
	YTDAdditionalMedicareWithholding *USD `json:"ytdAdditionalMedicareWithholding,omitempty"`
}

// UnmarshalJSON strictly decodes a PaycheckPriorEmployerInput.
func (p *PaycheckPriorEmployerInput) UnmarshalJSON(raw []byte) error {
	var wire struct {
		YTDGross                         USD  `json:"ytdGross,omitempty"`
		YTDPreTax401k                    USD  `json:"ytdPreTax401k,omitempty"`
		YTDRoth401k                      USD  `json:"ytdRoth401k,omitempty"`
		YTDHSAEmployee                   USD  `json:"ytdHsaEmployee,omitempty"`
		YTDHSAEmployer                   USD  `json:"ytdHsaEmployer,omitempty"`
		YTDPreTaxSection125              USD  `json:"ytdPreTaxSection125,omitempty"`
		YTDFederalWithholding            USD  `json:"ytdFederalWithholding,omitempty"`
		YTDAdditionalMedicareWithholding *USD `json:"ytdAdditionalMedicareWithholding,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	*p = PaycheckPriorEmployerInput{
		YTDGross:                         wire.YTDGross,
		YTDPreTax401k:                    wire.YTDPreTax401k,
		YTDRoth401k:                      wire.YTDRoth401k,
		YTDHSAEmployee:                   wire.YTDHSAEmployee,
		YTDHSAEmployer:                   wire.YTDHSAEmployer,
		YTDPreTaxSection125:              wire.YTDPreTaxSection125,
		YTDFederalWithholding:            wire.YTDFederalWithholding,
		YTDAdditionalMedicareWithholding: wire.YTDAdditionalMedicareWithholding,
	}
	return nil
}

// PaycheckPriorYearInput captures prior-year return figures used to evaluate
// the IRC §6654(d)(1)(B) & (C)(i) 100%/110% prior-year safe harbor.
type PaycheckPriorYearInput struct {
	ReturnFiled bool `json:"returnFiled"`
	TotalTax    USD  `json:"totalTax,omitempty"`
	AGI         USD  `json:"agi,omitempty"`
}

// UnmarshalJSON strictly decodes a PaycheckPriorYearInput.
func (p *PaycheckPriorYearInput) UnmarshalJSON(raw []byte) error {
	var wire struct {
		ReturnFiled bool `json:"returnFiled"`
		TotalTax    USD  `json:"totalTax,omitempty"`
		AGI         USD  `json:"agi,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	*p = PaycheckPriorYearInput{
		ReturnFiled: wire.ReturnFiled,
		TotalTax:    wire.TotalTax,
		AGI:         wire.AGI,
	}
	return nil
}

// PaycheckPaceResult reports the exact-cent household federal withholding,
// IRC §6654 safe-harbor, 401(k) pace/match, and HSA pace evaluation, or a
// fail-closed unsupported response when out-of-scope treatments are required.
type PaycheckPaceResult struct {
	Status                 string                        `json:"status"`
	TaxYear                int                           `json:"taxYear"`
	FilingStatus           string                        `json:"filingStatus"`
	RulesVersion           string                        `json:"rulesVersion"`
	FederalTax             *PaycheckTaxSummary           `json:"federalTax,omitempty"`
	SafeHarbor             *PaycheckSafeHarborSummary    `json:"safeHarbor,omitempty"`
	Earners                []PaycheckEarnerResult        `json:"earners,omitempty"`
	HouseholdHSA           *PaycheckHouseholdHSASummary  `json:"householdHsa,omitempty"`
	Warnings               []PaycheckWarning             `json:"warnings"`
	Exclusions             []string                      `json:"exclusions,omitempty"`
	Assumptions            []string                      `json:"assumptions,omitempty"`
	UnsupportedElections   []PaycheckUnsupportedElection `json:"unsupportedElections"`
	MandateGuidance        *PaycheckMandateGuidance      `json:"mandateGuidance,omitempty"`
	MandateApplied         *MandateHydrationInfo         `json:"mandateApplied,omitempty"`
	TaxYearPositionApplied *TaxYearPositionHydrationInfo `json:"taxYearPositionApplied,omitempty"`
}

// PaycheckMandateGuidance surfaces optional HouseholdMandate-informed
// materiality and payroll-bucket priority guidance alongside a completed
// paycheck pace evaluation without modifying statutory IRS calculations.
//
// WithholdingDriftMaterial is true when the absolute projected federal
// withholding drift (projectedBalanceDue / projectedOverwithholding) is
// nonzero and meets or exceeds alertMaterialityUsd (or any nonzero drift when
// alertMaterialityUsd is omitted). PrioritizedPayrollBuckets lists the
// applicable subset of 401k_match, hsa, and 401k_max in exact taxPriorityOrder.
type PaycheckMandateGuidance struct {
	AlertMaterialityUSD       *USD     `json:"alertMaterialityUsd,omitempty"`
	WithholdingDriftMaterial  bool     `json:"withholdingDriftMaterial"`
	PrioritizedPayrollBuckets []string `json:"prioritizedPayrollBuckets"`
}

// PaycheckTaxSummary reports projected full-year federal income, LTCG, NIIT,
// Additional Medicare Tax, creditable withholding, and balance due/refund.
type PaycheckTaxSummary struct {
	ProjectedGrossW2Wages                  USD    `json:"projectedGrossW2Wages"`
	ProjectedTaxableW2Wages                USD    `json:"projectedTaxableW2Wages"`
	ProjectedMedicareWages                 USD    `json:"projectedMedicareWages"`
	ProjectedAGI                           USD    `json:"projectedAgi"`
	DeductionMethod                        string `json:"deductionMethod"`
	StandardPlusAgedDeduction              USD    `json:"standardPlusAgedDeduction"`
	SeniorEnhancedDeduction                USD    `json:"seniorEnhancedDeduction"`
	Section68Reduction                     USD    `json:"section68Reduction"`
	TotalDeductionApplied                  USD    `json:"totalDeductionApplied"`
	OrdinaryTaxableIncome                  USD    `json:"ordinaryTaxableIncome"`
	LTCGTaxableIncome                      USD    `json:"ltcgTaxableIncome"`
	OrdinaryIncomeTax                      USD    `json:"ordinaryIncomeTax"`
	LTCGTax                                USD    `json:"ltcgTax"`
	NIITTax                                USD    `json:"niitTax"`
	AdditionalMedicareTax                  USD    `json:"additionalMedicareTax"`
	ProjectedTotalFederalTax               USD    `json:"projectedTotalFederalTax"`
	ProjectedIncomeTaxWithholding          USD    `json:"projectedIncomeTaxWithholding"`
	ProjectedAdditionalMedicareWithholding USD    `json:"projectedAdditionalMedicareWithholding"`
	ProjectedTotalWithholding              USD    `json:"projectedTotalWithholding"`
	EstimatedTaxPaymentsMade               USD    `json:"estimatedTaxPaymentsMade"`
	ProjectedTotalPayments                 USD    `json:"projectedTotalPayments"`
	ProjectedBalanceDue                    USD    `json:"projectedBalanceDue"`
	ProjectedOverwithholding               USD    `json:"projectedOverwithholding"`
	NetAdditionalMedicareDrift             USD    `json:"netAdditionalMedicareDrift"`
}

// PaycheckSafeHarborSummary reports IRC §6654 safe-harbor targets, binding
// method, shortfall/surplus, and aggregate extra Section 31 withholding needed.
type PaycheckSafeHarborSummary struct {
	SafeHarborMet                        bool   `json:"safeHarborMet"`
	BindingMethod                        string `json:"bindingMethod"`
	CurrentYear90Target                  USD    `json:"currentYear90Target"`
	PriorYearTarget                      *USD   `json:"priorYearTarget,omitempty"`
	PriorYearHighIncomeThreshold         *USD   `json:"priorYearHighIncomeThreshold,omitempty"`
	PriorYearPctBps                      *int   `json:"priorYearPctBps,omitempty"`
	RequiredAnnualPayment                USD    `json:"requiredAnnualPayment"`
	TaxMinusWithholding                  USD    `json:"taxMinusWithholding"`
	SafeHarborShortfall                  USD    `json:"safeHarborShortfall"`
	SafeHarborSurplus                    USD    `json:"safeHarborSurplus"`
	ExtraWithholdingNeededForSafeHarbor  USD    `json:"extraWithholdingNeededForSafeHarbor"`
	ExtraWithholdingNeededForZeroBalance USD    `json:"extraWithholdingNeededForZeroBalance"`
	RecommendedW4AdjustmentEarnerID      string `json:"recommendedW4AdjustmentEarnerId"`
}

// PaycheckEarnerResult reports one earner's projected wages, withholding,
// Form W-4 Step 4(c) per-paycheck recommendations, and 401(k)/HSA pace results.
type PaycheckEarnerResult struct {
	ID                                     string              `json:"id"`
	Age                                    int                 `json:"age"`
	RemainingPayPeriods                    int                 `json:"remainingPayPeriods"`
	ProjectedGrossWages                    USD                 `json:"projectedGrossWages"`
	ProjectedTaxableW2Wages                USD                 `json:"projectedTaxableW2Wages"`
	ProjectedMedicareWages                 USD                 `json:"projectedMedicareWages"`
	ProjectedIncomeTaxWithholding          USD                 `json:"projectedIncomeTaxWithholding"`
	ProjectedSupplementalWithholding       USD                 `json:"projectedSupplementalWithholding"`
	ProjectedAdditionalMedicareWithholding USD                 `json:"projectedAdditionalMedicareWithholding"`
	RecommendedW4AdjustmentEarner          bool                `json:"recommendedW4AdjustmentEarner"`
	W4Step4cExtraPerPaycheckForSafeHarbor  *USD                `json:"w4Step4cExtraPerPaycheckForSafeHarbor,omitempty"`
	W4Step4cExtraPerPaycheckForZeroBalance *USD                `json:"w4Step4cExtraPerPaycheckForZeroBalance,omitempty"`
	K401                                   *Paycheck401kResult `json:"k401,omitempty"`
	HSA                                    *PaycheckHSAResult  `json:"hsa,omitempty"`
}

// Paycheck401kResult reports one earner's 401(k) §402(g)/§414(v)/§603 limits,
// projected deferrals, cap-out periods, employer match, and forfeiture.
type Paycheck401kResult struct {
	BaseLimit                            USD   `json:"baseLimit"`
	CatchupLimit                         USD   `json:"catchupLimit"`
	EffectiveCatchupLimit                USD   `json:"effectiveCatchupLimit"`
	TotalElectiveLimit                   USD   `json:"totalElectiveLimit"`
	MandatoryRothCatchup                 bool  `json:"mandatoryRothCatchup"`
	ReclassifiedToRothCatchup            USD   `json:"reclassifiedToRothCatchup"`
	CombinedYTDDeferrals                 USD   `json:"combinedYtdDeferrals"`
	ProjectedCurrentEmployerDeferrals    USD   `json:"projectedCurrentEmployerDeferrals"`
	ProjectedCombinedDeferrals           USD   `json:"projectedCombinedDeferrals"`
	ProjectedCombinedPreTaxDeferrals     USD   `json:"projectedCombinedPreTaxDeferrals"`
	ProjectedCombinedRothDeferrals       USD   `json:"projectedCombinedRothDeferrals"`
	RemainingIRSRoom                     USD   `json:"remainingIrsRoom"`
	ProjectedUnfilledRoom                USD   `json:"projectedUnfilledRoom"`
	ProjectedExcessDeferral              USD   `json:"projectedExcessDeferral"`
	IRSCapOutPayPeriod                   *int  `json:"irsCapOutPayPeriod,omitempty"`
	CurrentEmployerCapOutPayPeriod       *int  `json:"currentEmployerCapOutPayPeriod,omitempty"`
	RecommendedPerPaycheckToHitCap       *USD  `json:"recommendedPerPaycheckToHitCap,omitempty"`
	RecommendedPerPaycheckRemainderCents int64 `json:"recommendedPerPaycheckRemainderCents"`
	ProjectedRemainingEmployerMatch      USD   `json:"projectedRemainingEmployerMatch"`
	ProjectedForfeitedEmployerMatch      USD   `json:"projectedForfeitedEmployerMatch"`
	MinimumPerPaycheckForFullMatch       *USD  `json:"minimumPerPaycheckForFullMatch,omitempty"`
}

// PaycheckHSAResult reports one earner's IRC §223 HSA pro-rated cap, projected
// contributions, allowed employee deduction, excess, and per-paycheck pace.
type PaycheckHSAResult struct {
	EffectiveCoverage                 string `json:"effectiveCoverage"`
	EffectiveMonths                   int    `json:"effectiveMonths"`
	BaseLimit                         USD    `json:"baseLimit"`
	CatchupLimit                      USD    `json:"catchupLimit"`
	TotalLimit                        USD    `json:"totalLimit"`
	ProjectedTotalEmployee            USD    `json:"projectedTotalEmployee"`
	ProjectedTotalEmployer            USD    `json:"projectedTotalEmployer"`
	ProjectedTotalContributions       USD    `json:"projectedTotalContributions"`
	AllowedEmployeeDeduction          USD    `json:"allowedEmployeeDeduction"`
	RemainingEmployeeRoom             USD    `json:"remainingEmployeeRoom"`
	ProjectedUnfilledRoom             USD    `json:"projectedUnfilledRoom"`
	ProjectedExcessContribution       USD    `json:"projectedExcessContribution"`
	RecommendedEmployeePerPaycheck    *USD   `json:"recommendedEmployeePerPaycheck,omitempty"`
	RecommendedEmployeeRemainderCents int64  `json:"recommendedEmployeeRemainderCents"`
}

// PaycheckHouseholdHSASummary aggregates household HSA caps, projected
// contributions, and excess contributions when at least one earner has HSA.
type PaycheckHouseholdHSASummary struct {
	SharedFamilyCapApplied         bool `json:"sharedFamilyCapApplied"`
	CombinedLimit                  USD  `json:"combinedLimit"`
	CombinedProjectedContributions USD  `json:"combinedProjectedContributions"`
	CombinedExcessContributions    USD  `json:"combinedExcessContributions"`
}

// PaycheckWarning surfaces a deterministic, severity-ranked payroll, benefit,
// or statutory-boundary warning on a completed paycheck pace evaluation.
type PaycheckWarning struct {
	Code     string `json:"code"`
	Severity string `json:"severity"`
	EarnerID string `json:"earnerId,omitempty"`
	Message  string `json:"message"`
}

// PaycheckUnsupportedElection identifies one declared out-of-scope tax
// treatment that causes CheckPaycheckPace to fail closed with status
// "unsupported".
type PaycheckUnsupportedElection struct {
	Code    string `json:"code"`
	Pointer string `json:"pointer"`
	Message string `json:"message"`
}

// paycheckPaceCanonicalExclusions returns a fresh copy of the 6 canonical
// out-of-scope boundary codes emitted on every "complete" PaycheckPaceResult.
func paycheckPaceCanonicalExclusions() []string {
	out := make([]string, len(paycheckCanonicalExclusions))
	copy(out, paycheckCanonicalExclusions)
	return out
}

func paycheckWarningSeverityRank(severity string) int {
	switch severity {
	case PaycheckWarningSeverityHigh:
		return 0
	case PaycheckWarningSeverityWarning:
		return 1
	case PaycheckWarningSeverityInfo:
		return 2
	default:
		return 3
	}
}

// sortPaycheckWarnings orders warnings deterministically by
// (severity, code, earnerId), breaking any remaining tie by message.
func sortPaycheckWarnings(warnings []PaycheckWarning) {
	slices.SortFunc(warnings, func(a, b PaycheckWarning) int {
		return cmp.Or(
			cmp.Compare(paycheckWarningSeverityRank(a.Severity), paycheckWarningSeverityRank(b.Severity)),
			cmp.Compare(a.Severity, b.Severity),
			cmp.Compare(a.Code, b.Code),
			cmp.Compare(a.EarnerID, b.EarnerID),
			cmp.Compare(a.Message, b.Message),
		)
	})
}

func paycheckMaxEarnersForFilingStatus(filingStatus string) (int, bool) {
	switch filingStatus {
	case "single", "married_separate", "head_of_household":
		return 1, true
	case "married_joint":
		return 2, true
	default:
		return 0, false
	}
}

// validatePaycheckPaceRequest validates req against all contract invariants and
// returns the effective tax year (defaulting 0 to 2026) or an invalid_input
// error carrying an exact RFC 6901 JSON pointer.
func validatePaycheckPaceRequest(req PaycheckPaceRequest, limits specialist.PaycheckLimits2026) (int, error) {
	taxYear := req.TaxYear
	if taxYear == 0 {
		taxYear = PaycheckPaceTaxYear2026
	}
	if taxYear != PaycheckPaceTaxYear2026 {
		return 0, contractjson.At("taxYear", fmt.Errorf("taxYear must be %d (got %d)", PaycheckPaceTaxYear2026, taxYear))
	}

	maxEarners, ok := paycheckMaxEarnersForFilingStatus(req.FilingStatus)
	if !ok {
		return 0, contractjson.At("filingStatus", errors.New("filingStatus must be single, married_joint, married_separate, or head_of_household"))
	}

	if len(req.Earners) == 0 {
		return 0, contractjson.At("earners", errors.New("earners must contain at least 1 earner"))
	}
	if len(req.Earners) > maxEarners {
		return 0, contractjson.At("earners", fmt.Errorf("filingStatus %s allows at most %d earner(s) (got %d)", req.FilingStatus, maxEarners, len(req.Earners)))
	}

	if req.SpouseAge != nil {
		if req.FilingStatus != "married_joint" {
			return 0, contractjson.At("spouseAge", errors.New("spouseAge is only valid when filingStatus is married_joint"))
		}
		if len(req.Earners) != 1 {
			return 0, contractjson.At("spouseAge", errors.New("spouseAge is only valid for single-earner married_joint requests"))
		}
		if *req.SpouseAge < paycheckMinAge || *req.SpouseAge > paycheckMaxAge {
			return 0, contractjson.At("spouseAge", fmt.Errorf("spouseAge must be between %d and %d", paycheckMinAge, paycheckMaxAge))
		}
	}

	seenEarnerIDs := make(map[string]struct{}, len(req.Earners))
	for i, earner := range req.Earners {
		earnerErr := func(field string, err error) error {
			return contractjson.At("earners", contractjson.At(strconv.Itoa(i), contractjson.At(field, err)))
		}
		id := strings.TrimSpace(earner.ID)
		if id == "" || id != earner.ID {
			return 0, earnerErr("id", errors.New("earner id must be nonblank without surrounding whitespace"))
		}
		if _, dup := seenEarnerIDs[id]; dup {
			return 0, earnerErr("id", fmt.Errorf("duplicate earner id %q", id))
		}
		seenEarnerIDs[id] = struct{}{}

		if earner.Age < paycheckMinAge || earner.Age > paycheckMaxAge {
			return 0, earnerErr("age", fmt.Errorf("age must be between %d and %d", paycheckMinAge, paycheckMaxAge))
		}
		if earner.RemainingPayPeriods < 0 || earner.RemainingPayPeriods > paycheckMaxRemainingPayPeriods {
			return 0, earnerErr("remainingPayPeriods", fmt.Errorf("remainingPayPeriods must be between 0 and %d", paycheckMaxRemainingPayPeriods))
		}

		earnerUSDChecks := []struct {
			field string
			val   USD
		}{
			{"grossPerPaycheck", earner.GrossPerPaycheck},
			{"ytdGross", earner.YTDGross},
			{"ytdFederalWithholding", earner.YTDFederalWithholding},
			{"currentFederalWithholdingPerPaycheck", earner.CurrentFederalWithholdingPerPaycheck},
			{"ytdSupplementalPay", earner.YTDSupplementalPay},
			{"expectedSupplementalPay", earner.ExpectedSupplementalPay},
			{"ytdPreTaxSection125", earner.YTDPreTaxSection125},
			{"preTaxSection125PerPaycheck", earner.PreTaxSection125PerPaycheck},
		}
		for _, c := range earnerUSDChecks {
			if c.val.Cents() < 0 {
				return 0, earnerErr(c.field, fmt.Errorf("%s must be nonnegative", c.field))
			}
		}
		if earner.ExpectedSupplementalWithholding != nil && earner.ExpectedSupplementalWithholding.Cents() < 0 {
			return 0, earnerErr("expectedSupplementalWithholding", errors.New("expectedSupplementalWithholding must be nonnegative"))
		}

		if earner.K401 != nil {
			if err := validatePaycheck401kInput(i, earner.K401); err != nil {
				return 0, err
			}
		}
		if earner.HSA != nil {
			if err := validatePaycheckHSAInput(i, earner.HSA); err != nil {
				return 0, err
			}
		}
		if earner.PriorEmployer != nil {
			if err := validatePaycheckPriorEmployerInput(i, earner.PriorEmployer); err != nil {
				return 0, err
			}
			if earner.HSA == nil && (earner.PriorEmployer.YTDHSAEmployee.Cents() > 0 || earner.PriorEmployer.YTDHSAEmployer.Cents() > 0) {
				return 0, earnerErr("hsa", errors.New("hsa coverage and eligibleMonths are required when priorEmployer declares HSA contributions"))
			}
		}
	}

	if req.PrimarySpouseHSAFamilyShare != nil {
		if err := validatePrimarySpouseHSAFamilyShare(req, limits); err != nil {
			return 0, err
		}
	}

	householdUSDChecks := []struct {
		field string
		val   USD
	}{
		{"otherOrdinaryIncome", req.OtherOrdinaryIncome},
		{"longTermCapitalGains", req.LongTermCapitalGains},
		{"otherNetInvestmentIncome", req.OtherNetInvestmentIncome},
		{"aboveTheLineDeductions", req.AboveTheLineDeductions},
		{"stateAndLocalTaxesPaid", req.StateAndLocalTaxesPaid},
		{"otherItemizedDeductions", req.OtherItemizedDeductions},
		{"nonrefundableTaxCredits", req.NonrefundableTaxCredits},
		{"refundableTaxCredits", req.RefundableTaxCredits},
		{"estimatedTaxPaymentsMade", req.EstimatedTaxPaymentsMade},
	}
	for _, c := range householdUSDChecks {
		if c.val.Cents() < 0 {
			return 0, contractjson.At(c.field, fmt.Errorf("%s must be nonnegative", c.field))
		}
	}

	if req.PriorYear != nil {
		if req.PriorYear.TotalTax.Cents() < 0 {
			return 0, contractjson.At("priorYear", contractjson.At("totalTax", errors.New("totalTax must be nonnegative")))
		}
		if req.PriorYear.AGI.Cents() < 0 {
			return 0, contractjson.At("priorYear", contractjson.At("agi", errors.New("agi must be nonnegative")))
		}
	}

	if err := validatePaycheckRequiredTaxTreatments(req.RequiredTaxTreatments); err != nil {
		return 0, err
	}

	if req.AlertMaterialityUSD != nil {
		if err := validateMandateUSD("alertMaterialityUsd", *req.AlertMaterialityUSD); err != nil {
			return 0, err
		}
	}
	if req.TaxPriorityOrder != nil {
		if _, err := canonicalizeTaxPriorityOrder("taxPriorityOrder", req.TaxPriorityOrder); err != nil {
			return 0, err
		}
	}

	if req.UseTaxYearPosition {
		if req.AsOf == "" {
			return 0, contractjson.At("asOf", errors.New("asOf is required when useTaxYearPosition is true"))
		}
		if err := (ProjectTaxYearPositionRequest{TaxYear: taxYear, AsOf: req.AsOf}).Validate(); err != nil {
			return 0, err
		}
	} else if req.AsOf != "" {
		return 0, contractjson.At("asOf", errors.New("asOf is only valid when useTaxYearPosition is true"))
	}

	return taxYear, nil
}

func validatePaycheck401kInput(earnerIdx int, k *Paycheck401kInput) error {
	k401Err := func(field string, err error) error {
		return contractjson.At("earners", contractjson.At(strconv.Itoa(earnerIdx), contractjson.At("k401", contractjson.At(field, err))))
	}
	usdChecks := []struct {
		field string
		val   USD
	}{
		{"ytdPreTaxDeferral", k.YTDPreTaxDeferral},
		{"ytdRothDeferral", k.YTDRothDeferral},
		{"ytdEmployerMatch", k.YTDEmployerMatch},
		{"currentPreTaxPerPaycheck", k.CurrentPreTaxPerPaycheck},
		{"currentRothPerPaycheck", k.CurrentRothPerPaycheck},
	}
	for _, c := range usdChecks {
		if c.val.Cents() < 0 {
			return k401Err(c.field, fmt.Errorf("%s must be nonnegative", c.field))
		}
	}
	if k.PriorYearEmployerFICAWages != nil && k.PriorYearEmployerFICAWages.Cents() < 0 {
		return k401Err("priorYearEmployerFicaWages", errors.New("priorYearEmployerFicaWages must be nonnegative"))
	}
	if k.EmployerMatch != nil {
		tiers := k.EmployerMatch.Tiers
		matchErr := func(err error) error {
			return contractjson.At("earners", contractjson.At(strconv.Itoa(earnerIdx), contractjson.At("k401", contractjson.At("employerMatch", contractjson.At("tiers", err)))))
		}
		if len(tiers) < paycheckMinMatchTiers || len(tiers) > paycheckMaxMatchTiers {
			return matchErr(fmt.Errorf("tiers must contain between %d and %d entries", paycheckMinMatchTiers, paycheckMaxMatchTiers))
		}
		totalGrossPctBps := 0
		for j, tier := range tiers {
			tierErr := func(field string, err error) error {
				return matchErr(contractjson.At(strconv.Itoa(j), contractjson.At(field, err)))
			}
			if tier.MatchRateBps < paycheckMinMatchRateBps || tier.MatchRateBps > paycheckMaxMatchRateBps {
				return tierErr("matchRateBps", fmt.Errorf("matchRateBps must be between %d and %d", paycheckMinMatchRateBps, paycheckMaxMatchRateBps))
			}
			if tier.UpToGrossPctBps < paycheckMinMatchGrossPctBps || tier.UpToGrossPctBps > paycheckMaxMatchGrossPctBps {
				return tierErr("upToGrossPctBps", fmt.Errorf("upToGrossPctBps must be between %d and %d", paycheckMinMatchGrossPctBps, paycheckMaxMatchGrossPctBps))
			}
			totalGrossPctBps += tier.UpToGrossPctBps
		}
		if totalGrossPctBps > paycheckMaxMatchGrossPctBps {
			return matchErr(fmt.Errorf("sum of upToGrossPctBps across tiers must not exceed %d (got %d)", paycheckMaxMatchGrossPctBps, totalGrossPctBps))
		}
	}
	return nil
}

func validatePaycheckHSAInput(earnerIdx int, h *PaycheckHSAInput) error {
	hsaErr := func(field string, err error) error {
		return contractjson.At("earners", contractjson.At(strconv.Itoa(earnerIdx), contractjson.At("hsa", contractjson.At(field, err))))
	}
	if h.Coverage != PaycheckHSACoverageSelfOnly && h.Coverage != PaycheckHSACoverageFamily {
		return hsaErr("coverage", errors.New("coverage must be self_only or family"))
	}
	if h.EligibleMonths < 0 || h.EligibleMonths > paycheckMaxHSAMonths {
		return hsaErr("eligibleMonths", fmt.Errorf("eligibleMonths must be between 0 and %d", paycheckMaxHSAMonths))
	}
	if h.LastMonthRule && h.EligibleMonths == 0 {
		return hsaErr("eligibleMonths", errors.New("eligibleMonths must be at least 1 when lastMonthRule is true"))
	}
	usdChecks := []struct {
		field string
		val   USD
	}{
		{"ytdEmployee", h.YTDEmployee},
		{"ytdEmployer", h.YTDEmployer},
		{"currentEmployeePerPaycheck", h.CurrentEmployeePerPaycheck},
		{"currentEmployerPerPaycheck", h.CurrentEmployerPerPaycheck},
	}
	for _, c := range usdChecks {
		if c.val.Cents() < 0 {
			return hsaErr(c.field, fmt.Errorf("%s must be nonnegative", c.field))
		}
	}
	return nil
}

func validatePaycheckPriorEmployerInput(earnerIdx int, p *PaycheckPriorEmployerInput) error {
	priorErr := func(field string, err error) error {
		return contractjson.At("earners", contractjson.At(strconv.Itoa(earnerIdx), contractjson.At("priorEmployer", contractjson.At(field, err))))
	}
	usdChecks := []struct {
		field string
		val   USD
	}{
		{"ytdGross", p.YTDGross},
		{"ytdPreTax401k", p.YTDPreTax401k},
		{"ytdRoth401k", p.YTDRoth401k},
		{"ytdHsaEmployee", p.YTDHSAEmployee},
		{"ytdHsaEmployer", p.YTDHSAEmployer},
		{"ytdPreTaxSection125", p.YTDPreTaxSection125},
		{"ytdFederalWithholding", p.YTDFederalWithholding},
	}
	for _, c := range usdChecks {
		if c.val.Cents() < 0 {
			return priorErr(c.field, fmt.Errorf("%s must be nonnegative", c.field))
		}
	}
	if p.YTDAdditionalMedicareWithholding != nil && p.YTDAdditionalMedicareWithholding.Cents() < 0 {
		return priorErr("ytdAdditionalMedicareWithholding", errors.New("ytdAdditionalMedicareWithholding must be nonnegative"))
	}
	return nil
}

func validatePrimarySpouseHSAFamilyShare(req PaycheckPaceRequest, limits specialist.PaycheckLimits2026) error {
	share := req.PrimarySpouseHSAFamilyShare.Cents()
	if share < 0 {
		return contractjson.At("primarySpouseHsaFamilyShare", errors.New("primarySpouseHsaFamilyShare must be nonnegative"))
	}
	if req.FilingStatus != "married_joint" || len(req.Earners) != 2 ||
		req.Earners[0].HSA == nil || req.Earners[1].HSA == nil ||
		req.Earners[0].HSA.EligibleMonths == 0 || req.Earners[1].HSA.EligibleMonths == 0 ||
		(req.Earners[0].HSA.Coverage != PaycheckHSACoverageFamily && req.Earners[1].HSA.Coverage != PaycheckHSACoverageFamily) {
		return contractjson.At("primarySpouseHsaFamilyShare", errors.New("primarySpouseHsaFamilyShare is only valid for married_joint two-earner requests with shared family HSA coverage"))
	}
	m0 := req.Earners[0].HSA.EligibleMonths
	if req.Earners[0].HSA.LastMonthRule {
		m0 = paycheckMaxHSAMonths
	}
	m1 := req.Earners[1].HSA.EligibleMonths
	if req.Earners[1].HSA.LastMonthRule {
		m1 = paycheckMaxHSAMonths
	}
	jointMonths := min(m0, m1)
	shared24 := 2 * int64(jointMonths) * limits.HSAFamilyLimitCents
	maxShare := shared24 / 24
	if share > maxShare {
		return contractjson.At("primarySpouseHsaFamilyShare", fmt.Errorf("primarySpouseHsaFamilyShare ($%s) exceeds shared family HSA cap ($%s)", USDFromCents(share).String(), USDFromCents(maxShare).String()))
	}
	return nil
}

func validatePaycheckRequiredTaxTreatments(treatments []string) error {
	seen := make(map[string]struct{}, len(treatments))
	for i, tok := range treatments {
		if strings.TrimSpace(tok) == "" {
			return contractjson.At("requiredTaxTreatments", contractjson.At(strconv.Itoa(i), errors.New("requiredTaxTreatments entry must be nonblank")))
		}
		if _, ok := paycheckUnsupportedTreatmentMessages[tok]; !ok {
			return contractjson.At("requiredTaxTreatments", contractjson.At(strconv.Itoa(i), fmt.Errorf("unknown required tax treatment %q", tok)))
		}
		if _, dup := seen[tok]; dup {
			return contractjson.At("requiredTaxTreatments", contractjson.At(strconv.Itoa(i), fmt.Errorf("duplicate required tax treatment %q", tok)))
		}
		seen[tok] = struct{}{}
	}
	return nil
}

// evaluatePaycheckPaceUnsupported fails closed when the caller declares any
// out-of-scope requiredTaxTreatments, returning status "unsupported" with exact
// RFC 6901 JSON pointers and omitting all numeric summaries.
func evaluatePaycheckPaceUnsupported(req PaycheckPaceRequest, taxYear int, rulesVersion string) (PaycheckPaceResult, bool) {
	if len(req.RequiredTaxTreatments) == 0 {
		return PaycheckPaceResult{}, false
	}
	unsupported := make([]PaycheckUnsupportedElection, 0, len(req.RequiredTaxTreatments))
	for i, tok := range req.RequiredTaxTreatments {
		unsupported = append(unsupported, PaycheckUnsupportedElection{
			Code:    tok,
			Pointer: fmt.Sprintf("/requiredTaxTreatments/%d", i),
			Message: paycheckUnsupportedTreatmentMessages[tok],
		})
	}
	return PaycheckPaceResult{
		Status:               PaycheckPaceStatusUnsupported,
		TaxYear:              taxYear,
		FilingStatus:         req.FilingStatus,
		RulesVersion:         rulesVersion,
		Warnings:             []PaycheckWarning{},
		UnsupportedElections: unsupported,
	}, true
}
