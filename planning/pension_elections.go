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
	"time"

	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/retirement"
	"github.com/KameronKales/planfi-cli/internal/specialist"
)

// Canonical option kinds and reserved option identifiers for ComparePensionElections.
const (
	PensionOptionKindAnnuity               = "annuity"
	PensionOptionKindLumpSumIRARollover    = "lump_sum_ira_rollover"
	PensionOptionKindLumpSumTaxableCashOut = "lump_sum_taxable_cashout"

	PensionOptionIDLumpSumIRARollover    = "lump_sum_ira_rollover"
	PensionOptionIDLumpSumTaxableCashOut = "lump_sum_taxable_cashout"
)

const (
	pensionMinCommencementYear      = 2026
	pensionMaxCommencementYear      = 2100
	pensionMinPrimaryAge            = 40
	pensionMaxPrimaryAge            = 100
	pensionMinSpouseAge             = 18
	pensionMaxSpouseAge             = 100
	pensionMaxDeathAge              = 120
	pensionMinOptions               = 1
	pensionMaxOptions               = 8
	pensionMaxLongevityPairs        = 25
	pensionMaxOptionIDLen           = 64
	pensionMaxOptionLabelLen        = 120
	pensionMaxSurvivorPctBps        = 10000
	pensionMaxColaBps               = 1000
	pensionMaxAnnualReturnBps       = 2000
	pensionMaxDiscountRateBps       = 2000
	pensionMaxInflationBps          = 1000
	pensionMaxTerminalTaxRateBps    = 5000
	pensionDefaultAnnualReturnBps   = 500
	pensionDefaultDiscountRateBps   = 400
	pensionDefaultInflationBps      = 0
	pensionDefaultTerminalTaxBps    = 2200
	pensionTable4MortalityTableName = "26 CFR 1.401(a)(9)-9(e) Table 4 (2026 unisex)"
)

var pensionSpecialCircumstanceMessages = map[string]string{
	"period_certain_guarantee":        "Period-certain guarantees (e.g., 10-year certain and life) are outside the pure life and joint-and-survivor comparator scope.",
	"pop_up_provision":                "Joint-and-survivor pop-up provisions that restore a single-life benefit if the spouse dies first are outside the supported scope.",
	"non_spousal_beneficiary":         "Non-spousal pension survivor beneficiaries and non-spousal inherited IRA rules are outside the supported scope.",
	"after_tax_pension_basis":         "After-tax employee pension basis recovery under the IRS Simplified Method (Pub. 575) is outside the supported scope.",
	"sepp_72t_schedule":               "IRC §72(t)(2)(A)(iv) substantially equal periodic payment (SEPP) penalty-exemption schedules are outside the supported scope.",
	"pbgc_guarantee_cap":              "PBGC maximum guarantee limits and distress-termination benefit haircuts are outside the supported scope.",
	"qdro_benefit_split":              "Qualified Domestic Relations Order (QDRO) benefit splits between alternate payees are outside the supported scope.",
	"qualifying_surviving_spouse":     "IRC §2(a) Qualifying Surviving Spouse filing status with qualifying dependents is outside the supported scope.",
	"segment_rate_417e_recalculation": "IRC §417(e) corporate segment-rate lump-sum actuarial recalculations are outside the supported scope; supply the plan packet's offered lumpSum directly.",
}

var pensionCompleteExclusions = []PensionElectionReason{
	{
		Code:    "state_tax",
		Message: "State and local income taxes and state-specific pension exclusions are omitted; federal ordinary income tax rules only.",
	},
	{
		Code:    "itemized_deductions",
		Message: "Deductions reflect federal standard, age-65+ additional, and 2026-2028 OBBBA enhanced senior deductions only; itemized deductions are excluded.",
	},
	{
		Code:    "social_security_and_irmaa_interaction",
		Message: "IRC §86 Social Security provisional-income taxability, 2-year Medicare IRMAA tiers, and ACA PTC cliffs are excluded from this standalone comparator; export forecastInputs or run compare-retirement-strategy for whole-plan interaction.",
	},
	{
		Code:    "unisex_independent_mortality",
		Message: "Actuarial EPV uses 26 CFR §1.401(a)(9)-9(e) Table 4 unisex mortality with independent primary and spousal survival rather than insurer underwriting or IRC §417(e) corporate segment-rate mortality.",
	},
	{
		Code:    "credit_and_pbgc_risk",
		Message: "Employer plan-funding credit risk, plan termination, and PBGC statutory guarantee caps are unpriced.",
	},
}

// PensionParticipant describes a primary retiree or spouse in a pension election comparison.
type PensionParticipant struct {
	BirthDate string `json:"birthDate"`
	DeathAge  int    `json:"deathAge"`
}

// UnmarshalJSON strictly decodes a PensionParticipant, rejecting unknown,
// duplicate, null, or missing required fields.
func (p *PensionParticipant) UnmarshalJSON(raw []byte) error {
	type wire PensionParticipant
	return contractjson.Object(raw, (*wire)(p))
}

// PensionAnnuityOption describes one defined-benefit monthly annuity tier from a
// pension election packet (for example single-life or 50%/75%/100% J&S).
type PensionAnnuityOption struct {
	ID             string `json:"id"`
	Label          string `json:"label,omitempty"`
	MonthlyBenefit USD    `json:"monthlyBenefit"`
	SurvivorPctBps int    `json:"survivorPctBps,omitempty"`
	ColaBps        int    `json:"colaBps,omitempty"`
}

// UnmarshalJSON strictly decodes a PensionAnnuityOption and rejects explicitly
// blank optional label values.
func (o *PensionAnnuityOption) UnmarshalJSON(raw []byte) error {
	var wire struct {
		ID             string  `json:"id"`
		Label          *string `json:"label,omitempty"`
		MonthlyBenefit USD     `json:"monthlyBenefit"`
		SurvivorPctBps int     `json:"survivorPctBps,omitempty"`
		ColaBps        int     `json:"colaBps,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	label := ""
	if wire.Label != nil {
		if strings.TrimSpace(*wire.Label) == "" {
			return contractjson.At("label", errors.New("label must be nonblank when provided"))
		}
		label = *wire.Label
	}
	*o = PensionAnnuityOption{
		ID:             wire.ID,
		Label:          label,
		MonthlyBenefit: wire.MonthlyBenefit,
		SurvivorPctBps: wire.SurvivorPctBps,
		ColaBps:        wire.ColaBps,
	}
	return nil
}

// PensionLongevityPair identifies one (primaryDeathAge, spouseDeathAge) cell in
// the comparison matrix.
type PensionLongevityPair struct {
	PrimaryDeathAge int  `json:"primaryDeathAge"`
	SpouseDeathAge  *int `json:"spouseDeathAge,omitempty"`
}

// UnmarshalJSON strictly decodes a PensionLongevityPair.
func (p *PensionLongevityPair) UnmarshalJSON(raw []byte) error {
	type wire PensionLongevityPair
	return contractjson.Object(raw, (*wire)(p))
}

// PensionElectionRequest compares 1-8 pension annuity tiers (and optional
// lump-sum rollover / cash-out elections) across a 1-25 cell longevity matrix.
type PensionElectionRequest struct {
	CommencementYear            int                    `json:"commencementYear"`
	Primary                     PensionParticipant     `json:"primary"`
	Spouse                      *PensionParticipant    `json:"spouse,omitempty"`
	Options                     []PensionAnnuityOption `json:"options"`
	LumpSum                     *USD                   `json:"lumpSum,omitempty"`
	IncludeTaxableCashOut       bool                   `json:"includeTaxableCashOut,omitempty"`
	SeparatedAtOrAfterAge55     bool                   `json:"separatedAtOrAfterAge55,omitempty"`
	BenchmarkOptionID           string                 `json:"benchmarkOptionId,omitempty"`
	LongevityPairs              []PensionLongevityPair `json:"longevityPairs,omitempty"`
	AnnualReturnBps             *int                   `json:"annualReturnBps,omitempty"`
	DiscountRateBps             *int                   `json:"discountRateBps,omitempty"`
	InflationBps                *int                   `json:"inflationBps,omitempty"`
	TerminalPretaxTaxRateBps    *int                   `json:"terminalPretaxTaxRateBps,omitempty"`
	OtherOrdinaryIncome         *USD                   `json:"otherOrdinaryIncome,omitempty"`
	SurvivorOtherOrdinaryIncome *USD                   `json:"survivorOtherOrdinaryIncome,omitempty"`
	OtherOrdinaryIncomeIndexed  bool                   `json:"otherOrdinaryIncomeIndexed,omitempty"`
	IncludeYearlySchedule       bool                   `json:"includeYearlySchedule,omitempty"`
	SpecialCircumstances        []string               `json:"specialCircumstances,omitempty"`
}

// UnmarshalJSON strictly decodes a PensionElectionRequest with exact RFC 6901
// JSON pointers on unknown, duplicate, null, or malformed fields.
func (r *PensionElectionRequest) UnmarshalJSON(raw []byte) error {
	var wire struct {
		CommencementYear            int                    `json:"commencementYear"`
		Primary                     PensionParticipant     `json:"primary"`
		Spouse                      *PensionParticipant    `json:"spouse,omitempty"`
		Options                     []PensionAnnuityOption `json:"options"`
		LumpSum                     *USD                   `json:"lumpSum,omitempty"`
		IncludeTaxableCashOut       bool                   `json:"includeTaxableCashOut,omitempty"`
		SeparatedAtOrAfterAge55     bool                   `json:"separatedAtOrAfterAge55,omitempty"`
		BenchmarkOptionID           *string                `json:"benchmarkOptionId,omitempty"`
		LongevityPairs              []PensionLongevityPair `json:"longevityPairs,omitempty"`
		AnnualReturnBps             *int                   `json:"annualReturnBps,omitempty"`
		DiscountRateBps             *int                   `json:"discountRateBps,omitempty"`
		InflationBps                *int                   `json:"inflationBps,omitempty"`
		TerminalPretaxTaxRateBps    *int                   `json:"terminalPretaxTaxRateBps,omitempty"`
		OtherOrdinaryIncome         *USD                   `json:"otherOrdinaryIncome,omitempty"`
		SurvivorOtherOrdinaryIncome *USD                   `json:"survivorOtherOrdinaryIncome,omitempty"`
		OtherOrdinaryIncomeIndexed  bool                   `json:"otherOrdinaryIncomeIndexed,omitempty"`
		IncludeYearlySchedule       bool                   `json:"includeYearlySchedule,omitempty"`
		SpecialCircumstances        []string               `json:"specialCircumstances,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	benchmarkID := ""
	if wire.BenchmarkOptionID != nil {
		if strings.TrimSpace(*wire.BenchmarkOptionID) == "" {
			return contractjson.At("benchmarkOptionId", errors.New("benchmarkOptionId must be nonblank when provided"))
		}
		benchmarkID = *wire.BenchmarkOptionID
	}
	if wire.LongevityPairs != nil && len(wire.LongevityPairs) == 0 {
		return contractjson.At("longevityPairs", errors.New("longevityPairs must contain 1 to 25 unique pairs when provided"))
	}
	*r = PensionElectionRequest{
		CommencementYear:            wire.CommencementYear,
		Primary:                     wire.Primary,
		Spouse:                      wire.Spouse,
		Options:                     wire.Options,
		LumpSum:                     wire.LumpSum,
		IncludeTaxableCashOut:       wire.IncludeTaxableCashOut,
		SeparatedAtOrAfterAge55:     wire.SeparatedAtOrAfterAge55,
		BenchmarkOptionID:           benchmarkID,
		LongevityPairs:              wire.LongevityPairs,
		AnnualReturnBps:             wire.AnnualReturnBps,
		DiscountRateBps:             wire.DiscountRateBps,
		InflationBps:                wire.InflationBps,
		TerminalPretaxTaxRateBps:    wire.TerminalPretaxTaxRateBps,
		OtherOrdinaryIncome:         wire.OtherOrdinaryIncome,
		SurvivorOtherOrdinaryIncome: wire.SurvivorOtherOrdinaryIncome,
		OtherOrdinaryIncomeIndexed:  wire.OtherOrdinaryIncomeIndexed,
		IncludeYearlySchedule:       wire.IncludeYearlySchedule,
		SpecialCircumstances:        wire.SpecialCircumstances,
	}
	return nil
}

// PensionElectionResult is the complete or fail-closed unsupported response
// from ComparePensionElections.
type PensionElectionResult struct {
	Status               string                   `json:"status"`
	RuleSummary          *PensionRuleSummary      `json:"ruleSummary,omitempty"`
	ActuarialSummary     []PensionActuarialOption `json:"actuarialSummary,omitempty"`
	Baseline             *PensionLongevityCell    `json:"baseline,omitempty"`
	LongevityMatrix      []PensionLongevityCell   `json:"longevityMatrix"`
	ForecastInputs       *PensionForecastInputs   `json:"forecastInputs,omitempty"`
	Assumptions          []string                 `json:"assumptions,omitempty"`
	Exclusions           []PensionElectionReason  `json:"exclusions,omitempty"`
	UnsupportedElections []PensionElectionReason  `json:"unsupportedElections"`
}

// PensionRuleSummary records resolved statutory ages, rates, and table metadata
// used across all evaluated longevity cells.
type PensionRuleSummary struct {
	CommencementYear         int    `json:"commencementYear"`
	PrimaryCommencementAge   int    `json:"primaryCommencementAge"`
	SpouseCommencementAge    *int   `json:"spouseCommencementAge,omitempty"`
	InitialFilingStatus      string `json:"initialFilingStatus"`
	PrimaryRMDStartAge       int    `json:"primaryRmdStartAge"`
	SpouseRMDStartAge        *int   `json:"spouseRmdStartAge,omitempty"`
	AnnualReturnBps          int    `json:"annualReturnBps"`
	DiscountRateBps          int    `json:"discountRateBps"`
	InflationBps             int    `json:"inflationBps"`
	TerminalPretaxTaxRateBps int    `json:"terminalPretaxTaxRateBps"`
	BenchmarkOptionID        string `json:"benchmarkOptionId"`
	MortalityTable           string `json:"mortalityTable"`
	RulesVersion             string `json:"rulesVersion"`
}

// PensionActuarialOption reports IRS Table 4 mortality-weighted pre-tax
// expected present value for one annuity option, invariant across deterministic
// longevity pairs.
type PensionActuarialOption struct {
	OptionID                string `json:"optionId"`
	Label                   string `json:"label,omitempty"`
	SurvivorPctBps          int    `json:"survivorPctBps"`
	ColaBps                 int    `json:"colaBps"`
	PreTaxActuarialEPV      USD    `json:"preTaxActuarialEpv"`
	ActuarialMoneysWorthBps *int   `json:"actuarialMoneysWorthBps,omitempty"`
}

// PensionLongevityCell evaluates all options under one deterministic
// (primaryDeathAge, spouseDeathAge) outcome.
type PensionLongevityCell struct {
	PrimaryDeathAge          int                    `json:"primaryDeathAge"`
	SpouseDeathAge           *int                   `json:"spouseDeathAge,omitempty"`
	PrimaryDeathYear         int                    `json:"primaryDeathYear"`
	SpouseDeathYear          *int                   `json:"spouseDeathYear,omitempty"`
	FinalCalendarYear        int                    `json:"finalCalendarYear"`
	WidowTaxTransitionYear   *int                   `json:"widowTaxTransitionYear,omitempty"`
	BestOptionID             string                 `json:"bestOptionId"`
	BestAfterTaxPresentValue USD                    `json:"bestAfterTaxPresentValue"`
	Options                  []PensionOptionOutcome `json:"options"`
}

// PensionOptionOutcome summarizes cash flows, taxes, survivor floor, and
// present value for one option inside a longevity cell.
type PensionOptionOutcome struct {
	OptionID                        string                        `json:"optionId"`
	Kind                            string                        `json:"kind"`
	Label                           string                        `json:"label,omitempty"`
	SurvivorPctBps                  *int                          `json:"survivorPctBps,omitempty"`
	ColaBps                         *int                          `json:"colaBps,omitempty"`
	CumulativePreTaxCashFlow        USD                           `json:"cumulativePreTaxCashFlow"`
	CumulativeFederalTax            USD                           `json:"cumulativeFederalTax"`
	CumulativeEarlyPenalty          USD                           `json:"cumulativeEarlyPenalty"`
	CumulativeAfterTaxCashFlow      USD                           `json:"cumulativeAfterTaxCashFlow"`
	TerminalPretaxBalance           USD                           `json:"terminalPretaxBalance"`
	TerminalAfterTaxBequest         USD                           `json:"terminalAfterTaxBequest"`
	TotalAfterTaxValue              USD                           `json:"totalAfterTaxValue"`
	AfterTaxPresentValue            USD                           `json:"afterTaxPresentValue"`
	AfterTaxPVAdvantageVsBest       USD                           `json:"afterTaxPvAdvantageVsBest"`
	FirstYearPrimaryMonthlyGross    USD                           `json:"firstYearPrimaryMonthlyGross"`
	FirstYearSurvivorMonthlyGross   *USD                          `json:"firstYearSurvivorMonthlyGross,omitempty"`
	FirstYearSurvivorAnnualAfterTax *USD                          `json:"firstYearSurvivorAnnualAfterTax,omitempty"`
	LumpSumComparison               *PensionLumpSumComparison     `json:"lumpSumComparison,omitempty"`
	BreakEvenVsSingleLife           *PensionBreakEvenVsSingleLife `json:"breakEvenVsSingleLife,omitempty"`
	CashOutDetails                  *PensionCashOutDetails        `json:"cashOutDetails,omitempty"`
	YearlyRows                      []PensionYearlyRow            `json:"yearlyRows,omitempty"`
}

// PensionLumpSumComparison compares an annuity option against the offered lump
// sum rolled into a Traditional IRA. Nullable integer pointers serialize as
// JSON null when undefined.
type PensionLumpSumComparison struct {
	PreTaxImpliedIRRBps                 *int `json:"preTaxImpliedIrrBps"`
	IRAReplicationReturnBps             *int `json:"iraReplicationReturnBps"`
	CumulativePreTaxBreakEvenAge        *int `json:"cumulativePreTaxBreakEvenAge"`
	LumpSumDepletionAge                 *int `json:"lumpSumDepletionAge"`
	LumpSumDepletionYear                *int `json:"lumpSumDepletionYear"`
	TerminalIRABalanceIfMatched         USD  `json:"terminalIraBalanceIfMatched"`
	TerminalIRAAfterTaxBequestIfMatched USD  `json:"terminalIraAfterTaxBequestIfMatched"`
	AfterTaxPVDeltaVsMatchedIRA         USD  `json:"afterTaxPvDeltaVsMatchedIra"`
}

// PensionBreakEvenVsSingleLife reports the first calendar year and survivor age
// when a joint-and-survivor annuity's cumulative after-tax cash flow overtakes
// the reference single-life annuity. Nullable pointers serialize as JSON null
// if the J&S option never overtakes single-life in that cell.
type PensionBreakEvenVsSingleLife struct {
	ReferenceOptionID string `json:"referenceOptionId"`
	CalendarYear      *int   `json:"calendarYear"`
	SurvivorAge       *int   `json:"survivorAge"`
}

// PensionCashOutDetails breaks down the year-0 tax, IRC §72(t) penalty, and
// IRC §3405(c) mandatory withholding for an opt-in taxable lump-sum cash-out.
type PensionCashOutDetails struct {
	GrossLumpSum           USD  `json:"grossLumpSum"`
	IncrementalFederalTax  USD  `json:"incrementalFederalTax"`
	EarlyWithdrawalPenalty USD  `json:"earlyWithdrawalPenalty"`
	RuleOf55Applied        bool `json:"ruleOf55Applied"`
	MandatoryWithholding   USD  `json:"mandatoryWithholding"`
	TaxSettlementAtFiling  USD  `json:"taxSettlementAtFiling"`
	NetAfterTaxProceeds    USD  `json:"netAfterTaxProceeds"`
}

// PensionYearlyRow details one calendar year of cash flow, filing status, tax,
// and balance evolution for an option in the baseline cell.
type PensionYearlyRow struct {
	CalendarYear               int    `json:"calendarYear"`
	PrimaryAge                 int    `json:"primaryAge"`
	SpouseAge                  *int   `json:"spouseAge,omitempty"`
	PrimaryAlive               bool   `json:"primaryAlive"`
	SpouseAlive                *bool  `json:"spouseAlive,omitempty"`
	FilingStatus               string `json:"filingStatus"`
	EligibleSeniors            int    `json:"eligibleSeniors"`
	OtherOrdinaryIncome        USD    `json:"otherOrdinaryIncome"`
	GrossCashFlow              USD    `json:"grossCashFlow"`
	RequiredRMD                *USD   `json:"requiredRmd,omitempty"`
	IncrementalFederalTax      USD    `json:"incrementalFederalTax"`
	EarlyWithdrawalPenalty     USD    `json:"earlyWithdrawalPenalty"`
	AfterTaxCashFlow           USD    `json:"afterTaxCashFlow"`
	CumulativeAfterTaxCashFlow USD    `json:"cumulativeAfterTaxCashFlow"`
	ShortfallAfterTax          *USD   `json:"shortfallAfterTax,omitempty"`
	EndingPretaxBalance        USD    `json:"endingPretaxBalance"`
}

// PensionForecastInputs carries Plan-ready handoff fields for the winning
// baseline election.
type PensionForecastInputs struct {
	Status                    string            `json:"status"`
	Reason                    string            `json:"reason,omitempty"`
	SelectedOptionID          string            `json:"selectedOptionId,omitempty"`
	Earners                   []Earner          `json:"earners,omitzero"`
	GuaranteedIncome          *GuaranteedIncome `json:"guaranteedIncome,omitempty"`
	LumpSumRolloverIRABalance *USD              `json:"lumpSumRolloverIraBalance,omitempty"`
	LifeEvents                []LifeEvent       `json:"lifeEvents,omitzero"`
}

// PensionElectionReason describes a fail-closed unsupported election (with
// pointer) or a model-wide exclusion disclosure.
type PensionElectionReason struct {
	Code    string `json:"code"`
	Pointer string `json:"pointer,omitempty"`
	Message string `json:"message"`
}

type pensionResolvedRequest struct {
	commencementYear           int
	primaryBirth               time.Time
	primaryBirthDate           string
	primaryCommencementAge     int
	primaryBaselineDeathAge    int
	hasSpouse                  bool
	spouseBirth                time.Time
	spouseBirthDate            string
	spouseCommencementAge      int
	spouseBaselineDeathAge     int
	initialFilingStatus        string
	primaryRMDStartAge         int
	spouseRMDStartAge          *int
	options                    []PensionAnnuityOption
	optionOrder                map[string]int
	benchmarkOptionID          string
	lumpSumCents               *int64
	includeTaxableCashOut      bool
	separatedAtOrAfterAge55    bool
	longevityPairs             []PensionLongevityPair
	annualReturnBps            int
	discountRateBps            int
	inflationBps               int
	terminalPretaxTaxRateBps   int
	otherOrdinaryIncomeCents   int64
	survivorOtherOrdinaryCents int64
	otherOrdinaryIncomeIndexed bool
	includeYearlySchedule      bool
	specialCircumstances       []string
}

type pensionYearTaxContext struct {
	calendarYear        int
	yearOffset          int
	primaryAge          int
	spouseAge           int
	primaryAlive        bool
	spouseAlive         bool
	filingStatus        string
	eligibleSeniors     int
	otherOrdinaryCents  int64
	rules               specialist.FederalRetirementTaxRules
	baselineFedTaxCents int64
}

// ComparePensionElections evaluates 1-8 pension annuity options across 1-25
// longevity pairs under 2026+ federal ordinary tax rules (with IRC §6013(a)(3)
// year-of-death MFJ preservation, widow's tax transition, and 2026-2028 OBBBA
// senior deduction phase-out/sunset) and exact-rational 26 CFR §1.401(a)(9)-9(e)
// Table 4 actuarial EPV.
func ComparePensionElections(ctx context.Context, req PensionElectionRequest) (PensionElectionResult, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return PensionElectionResult{}, err
		}
	}

	resolved, err := validatePensionElectionRequest(req)
	if err != nil {
		return PensionElectionResult{}, err
	}

	if len(resolved.specialCircumstances) > 0 {
		unsupported := make([]PensionElectionReason, 0, len(resolved.specialCircumstances))
		for i, code := range resolved.specialCircumstances {
			unsupported = append(unsupported, PensionElectionReason{
				Code:    code,
				Pointer: fmt.Sprintf("/specialCircumstances/%d", i),
				Message: pensionSpecialCircumstanceMessages[code],
			})
		}
		return PensionElectionResult{
			Status:               "unsupported",
			LongevityMatrix:      []PensionLongevityCell{},
			UnsupportedElections: unsupported,
		}, nil
	}

	rulesVersion := specialist.TaxRulesInfo().RulesVersion
	var spouseAgePtr *int
	if resolved.hasSpouse {
		v := resolved.spouseCommencementAge
		spouseAgePtr = &v
	}
	ruleSummary := &PensionRuleSummary{
		CommencementYear:         resolved.commencementYear,
		PrimaryCommencementAge:   resolved.primaryCommencementAge,
		SpouseCommencementAge:    spouseAgePtr,
		InitialFilingStatus:      resolved.initialFilingStatus,
		PrimaryRMDStartAge:       resolved.primaryRMDStartAge,
		SpouseRMDStartAge:        resolved.spouseRMDStartAge,
		AnnualReturnBps:          resolved.annualReturnBps,
		DiscountRateBps:          resolved.discountRateBps,
		InflationBps:             resolved.inflationBps,
		TerminalPretaxTaxRateBps: resolved.terminalPretaxTaxRateBps,
		BenchmarkOptionID:        resolved.benchmarkOptionID,
		MortalityTable:           pensionTable4MortalityTableName,
		RulesVersion:             rulesVersion,
	}

	actuarialSummary, err := computePensionActuarialSummary(resolved)
	if err != nil {
		return PensionElectionResult{}, err
	}

	baselinePair := PensionLongevityPair{PrimaryDeathAge: resolved.primaryBaselineDeathAge}
	if resolved.hasSpouse {
		sAge := resolved.spouseBaselineDeathAge
		baselinePair.SpouseDeathAge = &sAge
	}
	baselineCell, err := evaluatePensionLongevityCell(ctx, resolved, baselinePair, resolved.includeYearlySchedule)
	if err != nil {
		return PensionElectionResult{}, err
	}

	matrix := make([]PensionLongevityCell, 0, len(resolved.longevityPairs))
	for _, pair := range resolved.longevityPairs {
		cell, err := evaluatePensionLongevityCell(ctx, resolved, pair, false)
		if err != nil {
			return PensionElectionResult{}, err
		}
		matrix = append(matrix, cell)
	}

	assumptions := []string{
		fmt.Sprintf("Annual calendar-year cash flows are evaluated at end of year t (t = calendarYear - %d) and discounted at %d bps using exact rational math/big arithmetic with a single half-away-from-zero cent round.", resolved.commencementYear, resolved.discountRateBps),
		fmt.Sprintf("Federal ordinary income taxes use tax-rules %s (2026 statutory brackets and deductions, 2027+ projected_indexed at %d bps inflation, age-65+ additional deduction, and 2026-2028 OBBBA enhanced senior deduction with 6%% phase-out and 2029+ sunset).", rulesVersion, resolved.inflationBps),
		"For married households, IRC §6013(a)(3) preserves married_joint filing in the calendar year of the first spouse's death and transitions the surviving spouse to single filing in the following calendar year.",
		"Actuarial preTaxActuarialEpv uses 26 CFR §1.401(a)(9)-9(e) Table 4 (2026 unisex) mortality through age 120 assuming independent primary and spousal survival and is invariant across deterministic longevity pairs.",
	}
	if resolved.lumpSumCents != nil {
		assumptions = append(assumptions,
			fmt.Sprintf("Traditional IRA rollover (lump_sum_ira_rollover) assumes a tax-free direct IRC §402(c) rollover growing at %d bps/yr, SECURE 2.0 RMDs via Table II (>10 yr younger sole spouse) or Table III with IRC §408(d)(3)(C) spousal treat-as-own after primary death, 10%% IRC §72(t) early-withdrawal penalty on pre-59.5 primary IRA withdrawals (never exempted by Rule of 55; 0%% on post-death survivor draws under IRC §72(t)(2)(A)(ii)), after-tax withdrawals matching benchmark option %q, and terminal bequest valuation at %d bps tax.", resolved.annualReturnBps, resolved.benchmarkOptionID, resolved.terminalPretaxTaxRateBps),
		)
	}
	if resolved.includeTaxableCashOut {
		assumptions = append(assumptions,
			"Direct taxable lump-sum cash-out (lump_sum_taxable_cashout) models year-0 ordinary federal income tax at commencement, applies the 10% IRC §72(t) early-withdrawal penalty unless primary reaches age 59.5 by December 31 of commencementYear or separatedAtOrAfterAge55 is true (IRC §72(t)(2)(A)(v) Rule of 55), and reports 20% IRC §3405(c) mandatory withholding separately as a prepayment reconciled at filing.",
		)
	}

	forecastInputs := exportPensionForecastInputs(resolved, baselineCell)

	return PensionElectionResult{
		Status:               "complete",
		RuleSummary:          ruleSummary,
		ActuarialSummary:     actuarialSummary,
		Baseline:             &baselineCell,
		LongevityMatrix:      matrix,
		ForecastInputs:       forecastInputs,
		Assumptions:          assumptions,
		Exclusions:           slices.Clone(pensionCompleteExclusions),
		UnsupportedElections: []PensionElectionReason{},
	}, nil
}

func validatePensionElectionRequest(req PensionElectionRequest) (pensionResolvedRequest, error) {
	var out pensionResolvedRequest

	if req.CommencementYear < pensionMinCommencementYear || req.CommencementYear > pensionMaxCommencementYear {
		return out, contractjson.At("commencementYear", fmt.Errorf("commencementYear must be between %d and %d", pensionMinCommencementYear, pensionMaxCommencementYear))
	}
	out.commencementYear = req.CommencementYear

	primaryBirth, err := parseStrictPensionDate(req.Primary.BirthDate)
	if err != nil {
		return out, contractjson.At("primary", contractjson.At("birthDate", err))
	}
	primaryAge := req.CommencementYear - primaryBirth.Year()
	if primaryAge < pensionMinPrimaryAge || primaryAge > pensionMaxPrimaryAge {
		return out, contractjson.At("primary", contractjson.At("birthDate", fmt.Errorf("primary attained age in %d (%d) must be between %d and %d", req.CommencementYear, primaryAge, pensionMinPrimaryAge, pensionMaxPrimaryAge)))
	}
	if req.Primary.DeathAge < primaryAge || req.Primary.DeathAge > pensionMaxDeathAge {
		return out, contractjson.At("primary", contractjson.At("deathAge", fmt.Errorf("primary deathAge must be between %d and %d", primaryAge, pensionMaxDeathAge)))
	}
	out.primaryBirth = primaryBirth
	out.primaryBirthDate = req.Primary.BirthDate
	out.primaryCommencementAge = primaryAge
	out.primaryBaselineDeathAge = req.Primary.DeathAge
	out.primaryRMDStartAge = retirement.RMDStartAge(float64(primaryBirth.Year()))

	if req.Spouse != nil {
		spouseBirth, err := parseStrictPensionDate(req.Spouse.BirthDate)
		if err != nil {
			return out, contractjson.At("spouse", contractjson.At("birthDate", err))
		}
		spouseAge := req.CommencementYear - spouseBirth.Year()
		if spouseAge < pensionMinSpouseAge || spouseAge > pensionMaxSpouseAge {
			return out, contractjson.At("spouse", contractjson.At("birthDate", fmt.Errorf("spouse attained age in %d (%d) must be between %d and %d", req.CommencementYear, spouseAge, pensionMinSpouseAge, pensionMaxSpouseAge)))
		}
		if req.Spouse.DeathAge < spouseAge || req.Spouse.DeathAge > pensionMaxDeathAge {
			return out, contractjson.At("spouse", contractjson.At("deathAge", fmt.Errorf("spouse deathAge must be between %d and %d", spouseAge, pensionMaxDeathAge)))
		}
		out.hasSpouse = true
		out.spouseBirth = spouseBirth
		out.spouseBirthDate = req.Spouse.BirthDate
		out.spouseCommencementAge = spouseAge
		out.spouseBaselineDeathAge = req.Spouse.DeathAge
		out.initialFilingStatus = "married_joint"
		rmdAge := retirement.RMDStartAge(float64(spouseBirth.Year()))
		out.spouseRMDStartAge = &rmdAge
	} else {
		out.initialFilingStatus = "single"
	}

	if len(req.Options) < pensionMinOptions || len(req.Options) > pensionMaxOptions {
		return out, contractjson.At("options", fmt.Errorf("options must contain between %d and %d annuity options", pensionMinOptions, pensionMaxOptions))
	}
	optionOrder := make(map[string]int, len(req.Options))
	for i, opt := range req.Options {
		idx := strconv.Itoa(i)
		if err := validatePensionIdentifier(opt.ID, pensionMaxOptionIDLen); err != nil {
			return out, contractjson.At("options", contractjson.At(idx, contractjson.At("id", err)))
		}
		if opt.ID == PensionOptionIDLumpSumIRARollover || opt.ID == PensionOptionIDLumpSumTaxableCashOut {
			return out, contractjson.At("options", contractjson.At(idx, contractjson.At("id", fmt.Errorf("option id %q is reserved", opt.ID))))
		}
		if _, dup := optionOrder[opt.ID]; dup {
			return out, contractjson.At("options", contractjson.At(idx, contractjson.At("id", fmt.Errorf("duplicate option id %q", opt.ID))))
		}
		if opt.Label != "" {
			if err := validatePensionIdentifier(opt.Label, pensionMaxOptionLabelLen); err != nil {
				return out, contractjson.At("options", contractjson.At(idx, contractjson.At("label", err)))
			}
		}
		if opt.MonthlyBenefit.Cents() <= 0 {
			return out, contractjson.At("options", contractjson.At(idx, contractjson.At("monthlyBenefit", errors.New("monthlyBenefit must be greater than $0.00"))))
		}
		if opt.SurvivorPctBps < 0 || opt.SurvivorPctBps > pensionMaxSurvivorPctBps {
			return out, contractjson.At("options", contractjson.At(idx, contractjson.At("survivorPctBps", fmt.Errorf("survivorPctBps must be between 0 and %d", pensionMaxSurvivorPctBps))))
		}
		if !out.hasSpouse && opt.SurvivorPctBps != 0 {
			return out, contractjson.At("options", contractjson.At(idx, contractjson.At("survivorPctBps", errors.New("survivorPctBps must be 0 when spouse is omitted"))))
		}
		if opt.ColaBps < 0 || opt.ColaBps > pensionMaxColaBps {
			return out, contractjson.At("options", contractjson.At(idx, contractjson.At("colaBps", fmt.Errorf("colaBps must be between 0 and %d", pensionMaxColaBps))))
		}
		optionOrder[opt.ID] = i
	}
	out.options = slices.Clone(req.Options)
	out.optionOrder = optionOrder

	if req.LumpSum != nil {
		if req.LumpSum.Cents() <= 0 {
			return out, contractjson.At("lumpSum", errors.New("lumpSum must be greater than $0.00"))
		}
		ls := req.LumpSum.Cents()
		out.lumpSumCents = &ls
	}
	if req.IncludeTaxableCashOut && out.lumpSumCents == nil {
		return out, contractjson.At("includeTaxableCashOut", errors.New("includeTaxableCashOut requires lumpSum"))
	}
	out.includeTaxableCashOut = req.IncludeTaxableCashOut
	out.separatedAtOrAfterAge55 = req.SeparatedAtOrAfterAge55

	if req.BenchmarkOptionID == "" {
		out.benchmarkOptionID = req.Options[0].ID
	} else {
		if _, ok := optionOrder[req.BenchmarkOptionID]; !ok {
			return out, contractjson.At("benchmarkOptionId", fmt.Errorf("benchmarkOptionId %q must match an option id in options", req.BenchmarkOptionID))
		}
		out.benchmarkOptionID = req.BenchmarkOptionID
	}

	if req.LongevityPairs != nil {
		if len(req.LongevityPairs) == 0 || len(req.LongevityPairs) > pensionMaxLongevityPairs {
			return out, contractjson.At("longevityPairs", fmt.Errorf("longevityPairs must contain 1 to %d unique pairs", pensionMaxLongevityPairs))
		}
		type pairKey struct {
			p int
			s int
		}
		seen := make(map[pairKey]struct{}, len(req.LongevityPairs))
		pairs := make([]PensionLongevityPair, 0, len(req.LongevityPairs))
		for i, pair := range req.LongevityPairs {
			idx := strconv.Itoa(i)
			if pair.PrimaryDeathAge < primaryAge || pair.PrimaryDeathAge > pensionMaxDeathAge {
				return out, contractjson.At("longevityPairs", contractjson.At(idx, contractjson.At("primaryDeathAge", fmt.Errorf("primaryDeathAge must be between %d and %d", primaryAge, pensionMaxDeathAge))))
			}
			key := pairKey{p: pair.PrimaryDeathAge, s: -1}
			if out.hasSpouse {
				if pair.SpouseDeathAge == nil {
					return out, contractjson.At("longevityPairs", contractjson.At(idx, contractjson.At("spouseDeathAge", errors.New("spouseDeathAge is required when spouse is supplied"))))
				}
				if *pair.SpouseDeathAge < out.spouseCommencementAge || *pair.SpouseDeathAge > pensionMaxDeathAge {
					return out, contractjson.At("longevityPairs", contractjson.At(idx, contractjson.At("spouseDeathAge", fmt.Errorf("spouseDeathAge must be between %d and %d", out.spouseCommencementAge, pensionMaxDeathAge))))
				}
				key.s = *pair.SpouseDeathAge
				sCopy := *pair.SpouseDeathAge
				pairs = append(pairs, PensionLongevityPair{PrimaryDeathAge: pair.PrimaryDeathAge, SpouseDeathAge: &sCopy})
			} else {
				if pair.SpouseDeathAge != nil {
					return out, contractjson.At("longevityPairs", contractjson.At(idx, contractjson.At("spouseDeathAge", errors.New("spouseDeathAge is not allowed when spouse is omitted"))))
				}
				pairs = append(pairs, PensionLongevityPair{PrimaryDeathAge: pair.PrimaryDeathAge})
			}
			if _, dup := seen[key]; dup {
				return out, contractjson.At("longevityPairs", contractjson.At(idx, errors.New("duplicate longevity pair")))
			}
			seen[key] = struct{}{}
		}
		out.longevityPairs = pairs
	} else {
		basePair := PensionLongevityPair{PrimaryDeathAge: out.primaryBaselineDeathAge}
		if out.hasSpouse {
			sCopy := out.spouseBaselineDeathAge
			basePair.SpouseDeathAge = &sCopy
		}
		out.longevityPairs = []PensionLongevityPair{basePair}
	}

	out.annualReturnBps = pensionDefaultAnnualReturnBps
	if req.AnnualReturnBps != nil {
		if *req.AnnualReturnBps < 0 || *req.AnnualReturnBps > pensionMaxAnnualReturnBps {
			return out, contractjson.At("annualReturnBps", fmt.Errorf("annualReturnBps must be between 0 and %d", pensionMaxAnnualReturnBps))
		}
		out.annualReturnBps = *req.AnnualReturnBps
	}

	out.discountRateBps = pensionDefaultDiscountRateBps
	if req.DiscountRateBps != nil {
		if *req.DiscountRateBps < 0 || *req.DiscountRateBps > pensionMaxDiscountRateBps {
			return out, contractjson.At("discountRateBps", fmt.Errorf("discountRateBps must be between 0 and %d", pensionMaxDiscountRateBps))
		}
		out.discountRateBps = *req.DiscountRateBps
	}

	out.inflationBps = pensionDefaultInflationBps
	if req.InflationBps != nil {
		if *req.InflationBps < 0 || *req.InflationBps > pensionMaxInflationBps {
			return out, contractjson.At("inflationBps", fmt.Errorf("inflationBps must be between 0 and %d", pensionMaxInflationBps))
		}
		out.inflationBps = *req.InflationBps
	}

	out.terminalPretaxTaxRateBps = pensionDefaultTerminalTaxBps
	if req.TerminalPretaxTaxRateBps != nil {
		if *req.TerminalPretaxTaxRateBps < 0 || *req.TerminalPretaxTaxRateBps > pensionMaxTerminalTaxRateBps {
			return out, contractjson.At("terminalPretaxTaxRateBps", fmt.Errorf("terminalPretaxTaxRateBps must be between 0 and %d", pensionMaxTerminalTaxRateBps))
		}
		out.terminalPretaxTaxRateBps = *req.TerminalPretaxTaxRateBps
	}

	if req.OtherOrdinaryIncome != nil {
		if req.OtherOrdinaryIncome.Cents() < 0 {
			return out, contractjson.At("otherOrdinaryIncome", errors.New("otherOrdinaryIncome must be nonnegative"))
		}
		out.otherOrdinaryIncomeCents = req.OtherOrdinaryIncome.Cents()
	}

	if req.SurvivorOtherOrdinaryIncome != nil {
		if !out.hasSpouse {
			return out, contractjson.At("survivorOtherOrdinaryIncome", errors.New("survivorOtherOrdinaryIncome is not allowed when spouse is omitted"))
		}
		if req.SurvivorOtherOrdinaryIncome.Cents() < 0 {
			return out, contractjson.At("survivorOtherOrdinaryIncome", errors.New("survivorOtherOrdinaryIncome must be nonnegative"))
		}
		out.survivorOtherOrdinaryCents = req.SurvivorOtherOrdinaryIncome.Cents()
	} else {
		out.survivorOtherOrdinaryCents = out.otherOrdinaryIncomeCents
	}

	out.otherOrdinaryIncomeIndexed = req.OtherOrdinaryIncomeIndexed
	out.includeYearlySchedule = req.IncludeYearlySchedule

	if len(req.SpecialCircumstances) > 0 {
		seen := make(map[string]struct{}, len(req.SpecialCircumstances))
		for i, code := range req.SpecialCircumstances {
			idx := strconv.Itoa(i)
			if _, ok := pensionSpecialCircumstanceMessages[code]; !ok {
				return out, contractjson.At("specialCircumstances", contractjson.At(idx, fmt.Errorf("unknown special circumstance %q", code)))
			}
			if _, dup := seen[code]; dup {
				return out, contractjson.At("specialCircumstances", contractjson.At(idx, fmt.Errorf("duplicate special circumstance %q", code)))
			}
			seen[code] = struct{}{}
		}
		out.specialCircumstances = slices.Clone(req.SpecialCircumstances)
	}

	return out, nil
}

func parseStrictPensionDate(s string) (time.Time, error) {
	if len(s) != 10 {
		return time.Time{}, fmt.Errorf("expected Gregorian date YYYY-MM-DD, got %q", s)
	}
	t, err := time.Parse("2006-01-02", s)
	if err != nil || t.Format("2006-01-02") != s {
		return time.Time{}, fmt.Errorf("expected Gregorian date YYYY-MM-DD, got %q", s)
	}
	return t, nil
}

func validatePensionIdentifier(s string, maxLen int) error {
	if len(s) == 0 || len(s) > maxLen {
		return fmt.Errorf("must be between 1 and %d characters", maxLen)
	}
	if strings.TrimSpace(s) != s {
		return errors.New("must not have leading or trailing whitespace")
	}
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return errors.New("must not contain control characters")
		}
	}
	return nil
}

func computePensionActuarialSummary(resolved pensionResolvedRequest) ([]PensionActuarialOption, error) {
	out := make([]PensionActuarialOption, 0, len(resolved.options))
	for _, opt := range resolved.options {
		epvCents, err := computePensionActuarialEPVCents(
			opt.MonthlyBenefit.Cents(),
			resolved.primaryCommencementAge,
			resolved.hasSpouse,
			resolved.spouseCommencementAge,
			opt.SurvivorPctBps,
			opt.ColaBps,
			resolved.discountRateBps,
		)
		if err != nil {
			return nil, err
		}
		var mwPtr *int
		if resolved.lumpSumCents != nil {
			num := new(big.Int).Mul(big.NewInt(epvCents), big.NewInt(10000))
			mw, err := roundHalfAwayFromZero(num, big.NewInt(*resolved.lumpSumCents))
			if err != nil {
				return nil, err
			}
			mwInt := int(mw)
			mwPtr = &mwInt
		}
		out = append(out, PensionActuarialOption{
			OptionID:                opt.ID,
			Label:                   opt.Label,
			SurvivorPctBps:          opt.SurvivorPctBps,
			ColaBps:                 opt.ColaBps,
			PreTaxActuarialEPV:      USDFromCents(epvCents),
			ActuarialMoneysWorthBps: mwPtr,
		})
	}
	return out, nil
}

// computePensionActuarialEPVCents computes the exact-rational pre-tax actuarial
// expected present value under 26 CFR §1.401(a)(9)-9(e) Table 4 with a single
// half-away-from-zero cent round at the end.
func computePensionActuarialEPVCents(
	monthlyBenefitCents int64,
	primaryAge int,
	hasSpouse bool,
	spouseAge int,
	survivorPctBps int,
	colaBps int,
	discountRateBps int,
) (int64, error) {
	baseAnnualCents, err := checkedMulInt64Local(monthlyBenefitCents, 12)
	if err != nil {
		return 0, err
	}
	tMax := pensionMaxDeathAge - primaryAge
	if hasSpouse && survivorPctBps > 0 && (pensionMaxDeathAge-spouseAge) > tMax {
		tMax = pensionMaxDeathAge - spouseAge
	}

	const microScale int64 = 1_000_000
	p1 := big.NewRat(1, 1)
	p2 := big.NewRat(0, 1)
	if hasSpouse {
		p2.SetInt64(1)
	}
	discFactor := big.NewRat(1, 1)
	discStep := big.NewRat(10000, int64(10000+discountRateBps))
	survFrac := big.NewRat(int64(survivorPctBps), 10000)
	one := big.NewRat(1, 1)
	total := new(big.Rat)

	stepRat := new(big.Rat)
	oneMinusP1 := new(big.Rat)
	weight := new(big.Rat)
	term := new(big.Rat)

	for t := 0; t <= tMax; t++ {
		ax := primaryAge + t
		if ax <= pensionMaxDeathAge {
			q, ok := specialist.Table4MortalityProbability(ax)
			if !ok {
				return 0, fmt.Errorf("missing Table 4 mortality probability for age %d", ax)
			}
			qMicro := int64(math.Round(q * float64(microScale)))
			stepRat.SetFrac64(microScale-qMicro, microScale)
			p1.Mul(p1, stepRat)
		} else {
			p1.SetInt64(0)
		}

		if hasSpouse {
			ay := spouseAge + t
			if ay <= pensionMaxDeathAge {
				q, ok := specialist.Table4MortalityProbability(ay)
				if !ok {
					return 0, fmt.Errorf("missing Table 4 mortality probability for age %d", ay)
				}
				qMicro := int64(math.Round(q * float64(microScale)))
				stepRat.SetFrac64(microScale-qMicro, microScale)
				p2.Mul(p2, stepRat)
			} else {
				p2.SetInt64(0)
			}
		}

		discFactor.Mul(discFactor, discStep)

		gt, err := specialist.ScaleCentsHalfUp(baseAnnualCents, colaBps, t)
		if err != nil {
			return 0, err
		}

		// weight = p1 + survFrac * (1 - p1) * p2
		weight.Set(p1)
		if hasSpouse && survivorPctBps > 0 && p2.Sign() > 0 {
			oneMinusP1.Sub(one, p1)
			term.Mul(survFrac, oneMinusP1)
			term.Mul(term, p2)
			weight.Add(weight, term)
		}

		term.SetInt64(gt)
		term.Mul(term, weight)
		term.Mul(term, discFactor)
		total.Add(total, term)
	}

	return roundHalfAwayFromZero(total.Num(), total.Denom())
}

func evaluatePensionLongevityCell(
	ctx context.Context,
	resolved pensionResolvedRequest,
	pair PensionLongevityPair,
	includeYearlyRows bool,
) (PensionLongevityCell, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return PensionLongevityCell{}, err
		}
	}

	primaryDeathYear := resolved.primaryBirth.Year() + pair.PrimaryDeathAge
	var spouseDeathAgePtr *int
	var spouseDeathYearPtr *int
	var widowTransitionPtr *int
	firstDeathYear := primaryDeathYear
	finalCalendarYear := primaryDeathYear

	if resolved.hasSpouse {
		sDeathAge := *pair.SpouseDeathAge
		sDeathYear := resolved.spouseBirth.Year() + sDeathAge
		spouseDeathAgePtr = &sDeathAge
		spouseDeathYearPtr = &sDeathYear
		firstDeathYear = min(primaryDeathYear, sDeathYear)
		finalCalendarYear = max(primaryDeathYear, sDeathYear)
		if finalCalendarYear > firstDeathYear {
			wYear := firstDeathYear + 1
			widowTransitionPtr = &wYear
		}
	}

	yearCtxs, err := pensionBuildYearTaxContexts(
		resolved,
		primaryDeathYear,
		spouseDeathYearPtr,
		firstDeathYear,
		finalCalendarYear,
	)
	if err != nil {
		return PensionLongevityCell{}, err
	}

	extraCap := 0
	if resolved.lumpSumCents != nil {
		extraCap++
		if resolved.includeTaxableCashOut {
			extraCap++
		}
	}
	outcomes := make([]PensionOptionOutcome, 0, len(resolved.options)+extraCap)
	seriesByOption := make(map[string]pensionAnnuitySeries, len(resolved.options))
	refSingleLifeID := ""
	for _, opt := range resolved.options {
		if opt.SurvivorPctBps == 0 && refSingleLifeID == "" {
			refSingleLifeID = opt.ID
		}
	}

	for _, opt := range resolved.options {
		outcome, series, err := evaluatePensionAnnuityOption(
			resolved,
			opt,
			primaryDeathYear,
			spouseDeathYearPtr,
			yearCtxs,
			includeYearlyRows,
		)
		if err != nil {
			return PensionLongevityCell{}, err
		}
		outcomes = append(outcomes, outcome)
		seriesByOption[opt.ID] = series
	}

	// Pairwise J&S vs reference single-life cumulative after-tax break-even.
	if refSingleLifeID != "" && resolved.hasSpouse {
		refSeries := seriesByOption[refSingleLifeID].cumAfterTax
		for i := range outcomes {
			if outcomes[i].Kind != PensionOptionKindAnnuity || outcomes[i].SurvivorPctBps == nil || *outcomes[i].SurvivorPctBps == 0 {
				continue
			}
			series := seriesByOption[outcomes[i].OptionID].cumAfterTax
			be := &PensionBreakEvenVsSingleLife{
				ReferenceOptionID: refSingleLifeID,
			}
			for t, cumNet := range series {
				if cumNet >= refSeries[t] {
					calYear := yearCtxs[t].calendarYear
					survAge := calYear - resolved.spouseBirth.Year()
					be.CalendarYear = &calYear
					be.SurvivorAge = &survAge
					break
				}
			}
			outcomes[i].BreakEvenVsSingleLife = be
		}
	}

	// Traditional IRA rollover simulation and per-annuity lumpSumComparison.
	if resolved.lumpSumCents != nil {
		var standaloneIRAOutcome PensionOptionOutcome
		hasStandaloneIRA := false
		for i := range outcomes {
			if outcomes[i].Kind != PensionOptionKindAnnuity {
				continue
			}
			isBenchmark := outcomes[i].OptionID == resolved.benchmarkOptionID
			comp, sim, err := evaluatePensionLumpSumComparison(
				resolved,
				outcomes[i],
				seriesByOption[outcomes[i].OptionID],
				primaryDeathYear,
				spouseDeathYearPtr,
				yearCtxs,
				includeYearlyRows && isBenchmark,
			)
			if err != nil {
				return PensionLongevityCell{}, err
			}
			outcomes[i].LumpSumComparison = comp
			if isBenchmark {
				standaloneIRAOutcome = sim.outcome
				hasStandaloneIRA = true
			}
		}
		if hasStandaloneIRA {
			outcomes = append(outcomes, standaloneIRAOutcome)
		}
		if resolved.includeTaxableCashOut {
			cashOutOutcome, err := evaluatePensionTaxableCashOut(
				resolved,
				primaryDeathYear,
				spouseDeathYearPtr,
				yearCtxs,
				includeYearlyRows,
			)
			if err != nil {
				return PensionLongevityCell{}, err
			}
			outcomes = append(outcomes, cashOutOutcome)
		}
	}

	cell := PensionLongevityCell{
		PrimaryDeathAge:        pair.PrimaryDeathAge,
		SpouseDeathAge:         spouseDeathAgePtr,
		PrimaryDeathYear:       primaryDeathYear,
		SpouseDeathYear:        spouseDeathYearPtr,
		FinalCalendarYear:      finalCalendarYear,
		WidowTaxTransitionYear: widowTransitionPtr,
		Options:                outcomes,
	}
	pensionRankCellOptions(&cell, resolved.optionOrder)
	return cell, nil
}

func pensionBuildYearTaxContexts(
	resolved pensionResolvedRequest,
	primaryDeathYear int,
	spouseDeathYear *int,
	firstDeathYear int,
	finalCalendarYear int,
) ([]pensionYearTaxContext, error) {
	numYears := finalCalendarYear - resolved.commencementYear + 1
	ctxs := make([]pensionYearTaxContext, 0, numYears)
	for t := 0; t < numYears; t++ {
		calYear := resolved.commencementYear + t
		pAlive := calYear <= primaryDeathYear
		sAlive := resolved.hasSpouse && spouseDeathYear != nil && calYear <= *spouseDeathYear

		var filingStatus string
		var birthDates []string
		var baseOtherOrd int64

		if resolved.hasSpouse && calYear <= firstDeathYear {
			// IRC §6013(a)(3): joint filing preserved through calendar year of first death.
			filingStatus = "married_joint"
			birthDates = []string{resolved.primaryBirthDate, resolved.spouseBirthDate}
			baseOtherOrd = resolved.otherOrdinaryIncomeCents
		} else if !resolved.hasSpouse {
			filingStatus = "single"
			birthDates = []string{resolved.primaryBirthDate}
			baseOtherOrd = resolved.otherOrdinaryIncomeCents
		} else {
			// Widow's tax transition: surviving spouse files single in years after first death.
			filingStatus = "single"
			if pAlive {
				birthDates = []string{resolved.primaryBirthDate}
			} else {
				birthDates = []string{resolved.spouseBirthDate}
			}
			baseOtherOrd = resolved.survivorOtherOrdinaryCents
		}

		otherOrd := baseOtherOrd
		if resolved.otherOrdinaryIncomeIndexed && resolved.inflationBps > 0 && t > 0 {
			scaled, err := specialist.ScaleCentsHalfUp(baseOtherOrd, resolved.inflationBps, t)
			if err != nil {
				return nil, err
			}
			otherOrd = scaled
		}

		seniors, err := specialist.EligibleSeniorCount(calYear, birthDates)
		if err != nil {
			return nil, err
		}
		rules, err := specialist.ResolveFederalRetirementTaxRules(calYear, filingStatus, resolved.inflationBps)
		if err != nil {
			return nil, err
		}
		baseTax, err := rules.FederalTaxCents(otherOrd, 0, seniors, otherOrd)
		if err != nil {
			return nil, err
		}

		spouseAge := 0
		if resolved.hasSpouse {
			spouseAge = calYear - resolved.spouseBirth.Year()
		}
		ctxs = append(ctxs, pensionYearTaxContext{
			calendarYear:        calYear,
			yearOffset:          t,
			primaryAge:          calYear - resolved.primaryBirth.Year(),
			spouseAge:           spouseAge,
			primaryAlive:        pAlive,
			spouseAlive:         sAlive,
			filingStatus:        filingStatus,
			eligibleSeniors:     seniors,
			otherOrdinaryCents:  otherOrd,
			rules:               rules,
			baselineFedTaxCents: baseTax.TotalTaxCents,
		})
	}
	return ctxs, nil
}

func pensionIncrementalFederalTax(tc pensionYearTaxContext, grossCents int64) (int64, error) {
	if grossCents == 0 {
		return 0, nil
	}
	totalOrd, err := pensionCheckedAddInt64(tc.otherOrdinaryCents, grossCents)
	if err != nil {
		return 0, err
	}
	withIncome, err := tc.rules.FederalTaxCents(totalOrd, 0, tc.eligibleSeniors, totalOrd)
	if err != nil {
		return 0, err
	}
	return pensionCheckedSubInt64(withIncome.TotalTaxCents, tc.baselineFedTaxCents)
}

func evaluatePensionAnnuityOption(
	resolved pensionResolvedRequest,
	opt PensionAnnuityOption,
	primaryDeathYear int,
	spouseDeathYear *int,
	yearCtxs []pensionYearTaxContext,
	includeYearlyRows bool,
) (PensionOptionOutcome, pensionAnnuitySeries, error) {
	baseAnnualCents, err := checkedMulInt64Local(opt.MonthlyBenefit.Cents(), 12)
	if err != nil {
		return PensionOptionOutcome{}, pensionAnnuitySeries{}, err
	}

	numYears := len(yearCtxs)
	grossCFs := make([]int64, numYears)
	afterTaxCFs := make([]int64, numYears)
	cumAfterTaxSeries := make([]int64, numYears)
	var rows []PensionYearlyRow
	if includeYearlyRows {
		rows = make([]PensionYearlyRow, 0, numYears)
	}

	var cumGross, cumTax, cumNet int64
	var firstYearSurvMo *USD
	var firstYearSurvNet *USD

	hasPostPrimarySurvivorYear := resolved.hasSpouse && spouseDeathYear != nil && *spouseDeathYear > primaryDeathYear

	for i, tc := range yearCtxs {
		indexedAnnual, err := specialist.ScaleCentsHalfUp(baseAnnualCents, opt.ColaBps, tc.yearOffset)
		if err != nil {
			return PensionOptionOutcome{}, pensionAnnuitySeries{}, err
		}

		var gross int64
		switch {
		case tc.primaryAlive:
			gross = indexedAnnual
		case tc.spouseAlive:
			gross, err = specialist.MulBpsHalfUp(indexedAnnual, opt.SurvivorPctBps)
			if err != nil {
				return PensionOptionOutcome{}, pensionAnnuitySeries{}, err
			}
		default:
			gross = 0
		}

		incTax, err := pensionIncrementalFederalTax(tc, gross)
		if err != nil {
			return PensionOptionOutcome{}, pensionAnnuitySeries{}, err
		}
		net, err := pensionCheckedSubInt64(gross, incTax)
		if err != nil {
			return PensionOptionOutcome{}, pensionAnnuitySeries{}, err
		}

		cumGross, err = pensionCheckedAddInt64(cumGross, gross)
		if err != nil {
			return PensionOptionOutcome{}, pensionAnnuitySeries{}, err
		}
		cumTax, err = pensionCheckedAddInt64(cumTax, incTax)
		if err != nil {
			return PensionOptionOutcome{}, pensionAnnuitySeries{}, err
		}
		cumNet, err = pensionCheckedAddInt64(cumNet, net)
		if err != nil {
			return PensionOptionOutcome{}, pensionAnnuitySeries{}, err
		}

		grossCFs[i] = gross
		afterTaxCFs[i] = net
		cumAfterTaxSeries[i] = cumNet

		if hasPostPrimarySurvivorYear && tc.calendarYear == primaryDeathYear+1 {
			survMoCents, err := roundHalfAwayFromZero(big.NewInt(gross), big.NewInt(12))
			if err != nil {
				return PensionOptionOutcome{}, pensionAnnuitySeries{}, err
			}
			moUSD := USDFromCents(survMoCents)
			netUSD := USDFromCents(net)
			firstYearSurvMo = &moUSD
			firstYearSurvNet = &netUSD
		}

		if includeYearlyRows {
			var sAgePtr *int
			var sAlivePtr *bool
			if resolved.hasSpouse {
				sAge := tc.spouseAge
				sAlive := tc.spouseAlive
				sAgePtr = &sAge
				sAlivePtr = &sAlive
			}
			rows = append(rows, PensionYearlyRow{
				CalendarYear:               tc.calendarYear,
				PrimaryAge:                 tc.primaryAge,
				SpouseAge:                  sAgePtr,
				PrimaryAlive:               tc.primaryAlive,
				SpouseAlive:                sAlivePtr,
				FilingStatus:               tc.filingStatus,
				EligibleSeniors:            tc.eligibleSeniors,
				OtherOrdinaryIncome:        USDFromCents(tc.otherOrdinaryCents),
				GrossCashFlow:              USDFromCents(gross),
				IncrementalFederalTax:      USDFromCents(incTax),
				EarlyWithdrawalPenalty:     USDFromCents(0),
				AfterTaxCashFlow:           USDFromCents(net),
				CumulativeAfterTaxCashFlow: USDFromCents(cumNet),
				EndingPretaxBalance:        USDFromCents(0),
			})
		}
	}

	pvCents, err := pensionPresentValueCents(afterTaxCFs, 0, resolved.discountRateBps)
	if err != nil {
		return PensionOptionOutcome{}, pensionAnnuitySeries{}, err
	}

	survPctCopy := opt.SurvivorPctBps
	colaCopy := opt.ColaBps
	outcome := PensionOptionOutcome{
		OptionID:                        opt.ID,
		Kind:                            PensionOptionKindAnnuity,
		Label:                           opt.Label,
		SurvivorPctBps:                  &survPctCopy,
		ColaBps:                         &colaCopy,
		CumulativePreTaxCashFlow:        USDFromCents(cumGross),
		CumulativeFederalTax:            USDFromCents(cumTax),
		CumulativeEarlyPenalty:          USDFromCents(0),
		CumulativeAfterTaxCashFlow:      USDFromCents(cumNet),
		TerminalPretaxBalance:           USDFromCents(0),
		TerminalAfterTaxBequest:         USDFromCents(0),
		TotalAfterTaxValue:              USDFromCents(cumNet),
		AfterTaxPresentValue:            USDFromCents(pvCents),
		FirstYearPrimaryMonthlyGross:    opt.MonthlyBenefit,
		FirstYearSurvivorMonthlyGross:   firstYearSurvMo,
		FirstYearSurvivorAnnualAfterTax: firstYearSurvNet,
		YearlyRows:                      rows,
	}
	return outcome, pensionAnnuitySeries{
		gross:       grossCFs,
		afterTax:    afterTaxCFs,
		cumAfterTax: cumAfterTaxSeries,
	}, nil
}

// pensionPresentValueCents computes exact rational end-of-year Present Value
// with a single half-away-from-zero cent round:
//
//	PV = roundHalfAway( (sum_{t=0}^{N-1} CF_t * 10000^(t+1) * (10000+d)^(N-1-t) + B_N * 10000^N) / (10000+d)^N )
func pensionPresentValueCents(afterTaxCFs []int64, terminalAfterTaxBequest int64, discountRateBps int) (int64, error) {
	n := len(afterTaxCFs)
	if n == 0 {
		return terminalAfterTaxBequest, nil
	}
	if discountRateBps == 0 {
		sum := terminalAfterTaxBequest
		for _, cf := range afterTaxCFs {
			var err error
			sum, err = pensionCheckedAddInt64(sum, cf)
			if err != nil {
				return 0, err
			}
		}
		return sum, nil
	}

	base10k := big.NewInt(10000)
	baseGrowth := big.NewInt(int64(10000 + discountRateBps))

	pow10k := make([]*big.Int, n+1)
	powGrowth := make([]*big.Int, n+1)
	pow10k[0] = big.NewInt(1)
	powGrowth[0] = big.NewInt(1)
	for i := 1; i <= n; i++ {
		pow10k[i] = new(big.Int).Mul(pow10k[i-1], base10k)
		powGrowth[i] = new(big.Int).Mul(powGrowth[i-1], baseGrowth)
	}

	num := new(big.Int)
	term := new(big.Int)
	for t, cf := range afterTaxCFs {
		if cf == 0 {
			continue
		}
		term.SetInt64(cf)
		term.Mul(term, pow10k[t+1])
		term.Mul(term, powGrowth[n-1-t])
		num.Add(num, term)
	}
	if terminalAfterTaxBequest != 0 {
		term.SetInt64(terminalAfterTaxBequest)
		term.Mul(term, pow10k[n])
		num.Add(num, term)
	}

	return roundHalfAwayFromZero(num, powGrowth[n])
}

// pensionRankCellOptions selects the winning option using the deterministic
// tie-break order and populates BestOptionID, BestAfterTaxPresentValue, and
// each option's AfterTaxPVAdvantageVsBest.
func pensionRankCellOptions(cell *PensionLongevityCell, optionOrder map[string]int) {
	if len(cell.Options) == 0 {
		return
	}
	bestIdx := 0
	for i := 1; i < len(cell.Options); i++ {
		if pensionOutcomeBeats(cell.Options[i], cell.Options[bestIdx], optionOrder) {
			bestIdx = i
		}
	}
	best := cell.Options[bestIdx]
	cell.BestOptionID = best.OptionID
	cell.BestAfterTaxPresentValue = best.AfterTaxPresentValue
	for i := range cell.Options {
		cell.Options[i].AfterTaxPVAdvantageVsBest = USDFromCents(
			cell.Options[i].AfterTaxPresentValue.Cents() - best.AfterTaxPresentValue.Cents(),
		)
	}
}

// pensionOutcomeBeats returns true iff candidate a outranks b under the
// deterministic winner tie-break:
//  1. Higher afterTaxPresentValue
//  2. Annuity before lump-sum
//  3. Lower survivorPctBps (for annuities)
//  4. Earlier caller option order (for annuities)
//  5. lump_sum_ira_rollover before lump_sum_taxable_cashout
func pensionOutcomeBeats(a, b PensionOptionOutcome, optionOrder map[string]int) bool {
	if a.AfterTaxPresentValue.Cents() != b.AfterTaxPresentValue.Cents() {
		return a.AfterTaxPresentValue.Cents() > b.AfterTaxPresentValue.Cents()
	}
	aKindRank := pensionOptionKindRank(a.Kind)
	bKindRank := pensionOptionKindRank(b.Kind)
	if aKindRank != bKindRank {
		return aKindRank < bKindRank
	}
	if a.Kind == PensionOptionKindAnnuity {
		aSurv, bSurv := 0, 0
		if a.SurvivorPctBps != nil {
			aSurv = *a.SurvivorPctBps
		}
		if b.SurvivorPctBps != nil {
			bSurv = *b.SurvivorPctBps
		}
		if aSurv != bSurv {
			return aSurv < bSurv
		}
		return optionOrder[a.OptionID] < optionOrder[b.OptionID]
	}
	return false
}

func pensionOptionKindRank(kind string) int {
	switch kind {
	case PensionOptionKindAnnuity:
		return 0
	case PensionOptionKindLumpSumIRARollover:
		return 1
	case PensionOptionKindLumpSumTaxableCashOut:
		return 2
	default:
		return 3
	}
}

func pensionCheckedAddInt64(a, b int64) (int64, error) {
	if (b > 0 && a > math.MaxInt64-b) || (b < 0 && a < math.MinInt64-b) {
		return 0, contractjson.Invalid(errors.New("arithmetic overflow"))
	}
	return a + b, nil
}

func pensionCheckedSubInt64(a, b int64) (int64, error) {
	if (b < 0 && a > math.MaxInt64+b) || (b > 0 && a < math.MinInt64+b) {
		return 0, contractjson.Invalid(errors.New("arithmetic overflow"))
	}
	return a - b, nil
}

func checkedMulInt64Local(a, b int64) (int64, error) {
	res := new(big.Int).Mul(big.NewInt(a), big.NewInt(b))
	if !res.IsInt64() {
		return 0, contractjson.Invalid(errors.New("arithmetic overflow"))
	}
	return res.Int64(), nil
}
