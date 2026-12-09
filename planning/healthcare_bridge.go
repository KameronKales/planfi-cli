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

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/invest"
	"github.com/KameronKales/planfi-cli/internal/retirement"
	"github.com/KameronKales/planfi-cli/internal/specialist"
)

const (
	healthcareBridgeMinYear              = 1900
	healthcareBridgeMaxYear              = 2199
	healthcareBridgeEnactedYear          = 2026
	healthcareBridgeMaxMonths            = 180
	healthcareBridgeMaxHouseholdSize     = 20
	healthcareBridgeMaxAnnualIncomeItems = 16
	healthcareBridgeMaxInflationBps      = 2500
	healthcareBridgeMaxCobraMonths       = 36
	healthcareBridgeMaxMagiDeltas        = 16
)

var healthcareBridgeFPLThresholdPercents = []int{100, 133, 150, 200, 250, 300, 400}

var healthcareBridgeDefaultMagiDeltaCents = []int64{100000, 500000, 1000000}

var healthcareBridgeExclusions = []string{
	"state_tax",
	"state_aca_subsidy",
	"enhanced_arpa_ira_subsidies",
	"medicaid_csr",
	"employer_affordability",
	"preferential_gains",
	"niit",
	"itemized_deductions",
	"senior_deductions",
	"couple_split_age_medicare",
	"advance_ptc_credits",
}

var healthcareBridgeExclusionMessages = map[string]string{
	"state_tax":                   "State and local income taxes are excluded from compare-healthcare-bridge.",
	"state_aca_subsidy":           "State-funded ACA Marketplace premium subsidies are excluded from compare-healthcare-bridge.",
	"enhanced_arpa_ira_subsidies": "Expired ARPA/IRA enhanced ACA Premium Tax Credit schedules (post-2025) are excluded; 2026 federal rules enforce the statutory 400% FPL cliff.",
	"medicaid_csr":                "Medicaid eligibility and Cost-Sharing Reductions (CSR) are excluded from compare-healthcare-bridge.",
	"employer_affordability":      "Employer-sponsored coverage affordability tests (IRC §36B(c)(2)(C)) are excluded from compare-healthcare-bridge.",
	"preferential_gains":          "Preferential long-term capital gains and qualified dividend tax stacking is excluded; compare-healthcare-bridge taxes ordinaryIncome at federal ordinary brackets.",
	"niit":                        "Net Investment Income Tax (3.8% NIIT, IRC §1411) is excluded from compare-healthcare-bridge.",
	"itemized_deductions":         "Itemized deductions are excluded; compare-healthcare-bridge applies the federal standard deduction only.",
	"senior_deductions":           "Age-65+ additional and temporary senior deductions are excluded from pre-65 healthcare bridge comparisons.",
	"couple_split_age_medicare":   "Split-age couple Medicare transitions where one spouse enrolls in Medicare while the other remains on ACA/COBRA are excluded in v1.",
	"advance_ptc_credits":         "Advance Premium Tax Credit (APTC) monthly disbursement and Form 8962 repayment caps are excluded; credits settle at December reconciliation.",
}

// HealthcareBridgeRequest compares pre-65 healthcare bridge strategies
// (ACA Marketplace immediately vs. COBRA first then ACA) and probes ACA
// subsidy phase-out surtax and 400% FPL cliff sensitivity across MAGI deltas.
// Callers may pass standalone inline values or read saved household scenario
// defaults via Scenario with (*Household).CompareHealthcareBridge.
type HealthcareBridgeRequest struct {
	Scenario           string                            `json:"scenario,omitempty"`
	CoverageStartMonth string                            `json:"coverageStartMonth,omitempty"`
	MedicareStartMonth string                            `json:"medicareStartMonth,omitempty"`
	State              string                            `json:"state,omitempty"`
	HouseholdSize      *int                              `json:"householdSize,omitempty"`
	FilingStatus       string                            `json:"filingStatus,omitempty"`
	OrdinaryIncome     *USD                              `json:"ordinaryIncome,omitempty"`
	AdditionalMagi     *USD                              `json:"additionalMagi,omitempty"`
	AnnualIncome       []HealthcareBridgeAnnualIncome    `json:"annualIncome,omitempty"`
	Marketplace        *HealthcareBridgeMarketplace      `json:"marketplace,omitempty"`
	Cobra              *HealthcareBridgeCobra            `json:"cobra,omitempty"`
	SpouseTransition   *HealthcareBridgeSpouseTransition `json:"spouseTransition,omitempty"`
	CashFlow           *HealthcareBridgeCashFlow         `json:"cashFlow,omitempty"`
	SensitivityYear    *int                              `json:"sensitivityYear,omitempty"`
	MagiDeltas         []USD                             `json:"magiDeltas,omitempty"`
	FutureRulesPolicy  string                            `json:"futureRulesPolicy,omitempty"`
	RequiredTreatments []string                          `json:"requiredTreatments,omitempty"`
}

// HealthcareBridgeAnnualIncome overrides ordinaryIncome (and optionally
// additionalMagi) for a specific bridge calendar year.
type HealthcareBridgeAnnualIncome struct {
	Year           int  `json:"year"`
	OrdinaryIncome USD  `json:"ordinaryIncome"`
	AdditionalMagi *USD `json:"additionalMagi,omitempty"`
}

// HealthcareBridgeMarketplace holds 2026-base quoted monthly ACA Marketplace
// premiums, federal subsidy eligibility, and optional annual premium inflation.
type HealthcareBridgeMarketplace struct {
	MonthlyEnrollmentPremium  USD    `json:"monthlyEnrollmentPremium"`
	MonthlyBenchmarkPremium   USD    `json:"monthlyBenchmarkPremium"`
	Eligibility               string `json:"eligibility"`
	AnnualPremiumInflationBps int    `json:"annualPremiumInflationBps,omitempty"`
}

// HealthcareBridgeCobra holds a quoted monthly COBRA premium (applied verbatim
// without markup) and maximum COBRA duration in months.
type HealthcareBridgeCobra struct {
	MonthlyPremium USD `json:"monthlyPremium"`
	Months         int `json:"months"`
}

// HealthcareBridgePostTransitionCobra holds the quoted single-spouse monthly
// COBRA premium applied verbatim from firstMedicareStartMonth onward.
type HealthcareBridgePostTransitionCobra struct {
	MonthlyPremium USD `json:"monthlyPremium"`
}

// HealthcareBridgeSpouseTransition models a split-age married_joint couple
// where the older spouse transitions to Medicare at FirstMedicareStartMonth
// while the younger spouse remains on ACA/COBRA with unchanged tax-household
// FPL size (IRC §36B(d)(1)).
type HealthcareBridgeSpouseTransition struct {
	FirstMedicareStartMonth   string                               `json:"firstMedicareStartMonth"`
	PostTransitionMarketplace *HealthcareBridgeMarketplace         `json:"postTransitionMarketplace"`
	PostTransitionCobra       *HealthcareBridgePostTransitionCobra `json:"postTransitionCobra,omitempty"`
}

// UnmarshalJSON strictly decodes HealthcareBridgePostTransitionCobra.
func (c *HealthcareBridgePostTransitionCobra) UnmarshalJSON(raw []byte) error {
	var wire struct {
		MonthlyPremium USD `json:"monthlyPremium"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	*c = HealthcareBridgePostTransitionCobra{
		MonthlyPremium: wire.MonthlyPremium,
	}
	return nil
}

// UnmarshalJSON strictly decodes HealthcareBridgeSpouseTransition.
func (s *HealthcareBridgeSpouseTransition) UnmarshalJSON(raw []byte) error {
	var wire struct {
		FirstMedicareStartMonth   *string                              `json:"firstMedicareStartMonth"`
		PostTransitionMarketplace *HealthcareBridgeMarketplace         `json:"postTransitionMarketplace"`
		PostTransitionCobra       *HealthcareBridgePostTransitionCobra `json:"postTransitionCobra,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	firstMed := ""
	if wire.FirstMedicareStartMonth != nil {
		if strings.TrimSpace(*wire.FirstMedicareStartMonth) == "" {
			return contractjson.At("firstMedicareStartMonth", errors.New("firstMedicareStartMonth must be YYYY-MM"))
		}
		firstMed = *wire.FirstMedicareStartMonth
	}
	*s = HealthcareBridgeSpouseTransition{
		FirstMedicareStartMonth:   firstMed,
		PostTransitionMarketplace: wire.PostTransitionMarketplace,
		PostTransitionCobra:       wire.PostTransitionCobra,
	}
	return nil
}

// HealthcareBridgeCashFlow supplies optional cash-sufficiency inputs for the
// pre-reconciliation monthly cash ledger.
type HealthcareBridgeCashFlow struct {
	OpeningCash         USD `json:"openingCash"`
	AnnualOtherSpending USD `json:"annualOtherSpending"`
}

// UnmarshalJSON strictly decodes HealthcareBridgeAnnualIncome.
func (a *HealthcareBridgeAnnualIncome) UnmarshalJSON(raw []byte) error {
	var wire struct {
		Year           int  `json:"year"`
		OrdinaryIncome USD  `json:"ordinaryIncome"`
		AdditionalMagi *USD `json:"additionalMagi,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	*a = HealthcareBridgeAnnualIncome{
		Year:           wire.Year,
		OrdinaryIncome: wire.OrdinaryIncome,
		AdditionalMagi: wire.AdditionalMagi,
	}
	return nil
}

// UnmarshalJSON strictly decodes HealthcareBridgeMarketplace.
func (m *HealthcareBridgeMarketplace) UnmarshalJSON(raw []byte) error {
	var wire struct {
		MonthlyEnrollmentPremium  USD    `json:"monthlyEnrollmentPremium"`
		MonthlyBenchmarkPremium   USD    `json:"monthlyBenchmarkPremium"`
		Eligibility               string `json:"eligibility"`
		AnnualPremiumInflationBps *int   `json:"annualPremiumInflationBps,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	infl := 0
	if wire.AnnualPremiumInflationBps != nil {
		infl = *wire.AnnualPremiumInflationBps
	}
	*m = HealthcareBridgeMarketplace{
		MonthlyEnrollmentPremium:  wire.MonthlyEnrollmentPremium,
		MonthlyBenchmarkPremium:   wire.MonthlyBenchmarkPremium,
		Eligibility:               wire.Eligibility,
		AnnualPremiumInflationBps: infl,
	}
	return nil
}

// UnmarshalJSON strictly decodes HealthcareBridgeCobra.
func (c *HealthcareBridgeCobra) UnmarshalJSON(raw []byte) error {
	var wire struct {
		MonthlyPremium USD `json:"monthlyPremium"`
		Months         int `json:"months"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	*c = HealthcareBridgeCobra{
		MonthlyPremium: wire.MonthlyPremium,
		Months:         wire.Months,
	}
	return nil
}

// UnmarshalJSON strictly decodes HealthcareBridgeCashFlow.
func (c *HealthcareBridgeCashFlow) UnmarshalJSON(raw []byte) error {
	var wire struct {
		OpeningCash         USD `json:"openingCash"`
		AnnualOtherSpending USD `json:"annualOtherSpending"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	*c = HealthcareBridgeCashFlow{
		OpeningCash:         wire.OpeningCash,
		AnnualOtherSpending: wire.AnnualOtherSpending,
	}
	return nil
}

// UnmarshalJSON strictly decodes HealthcareBridgeRequest, rejecting unknown
// fields, duplicate keys, nulls, and blank optional string elections with
// RFC 6901 JSON pointers.
func (r *HealthcareBridgeRequest) UnmarshalJSON(raw []byte) error {
	var wire struct {
		Scenario           *string                           `json:"scenario,omitempty"`
		CoverageStartMonth *string                           `json:"coverageStartMonth,omitempty"`
		MedicareStartMonth *string                           `json:"medicareStartMonth,omitempty"`
		State              *string                           `json:"state,omitempty"`
		HouseholdSize      *int                              `json:"householdSize,omitempty"`
		FilingStatus       *string                           `json:"filingStatus,omitempty"`
		OrdinaryIncome     *USD                              `json:"ordinaryIncome,omitempty"`
		AdditionalMagi     *USD                              `json:"additionalMagi,omitempty"`
		AnnualIncome       []HealthcareBridgeAnnualIncome    `json:"annualIncome,omitempty"`
		Marketplace        *HealthcareBridgeMarketplace      `json:"marketplace,omitempty"`
		Cobra              *HealthcareBridgeCobra            `json:"cobra,omitempty"`
		SpouseTransition   *HealthcareBridgeSpouseTransition `json:"spouseTransition,omitempty"`
		CashFlow           *HealthcareBridgeCashFlow         `json:"cashFlow,omitempty"`
		SensitivityYear    *int                              `json:"sensitivityYear,omitempty"`
		MagiDeltas         []USD                             `json:"magiDeltas,omitempty"`
		FutureRulesPolicy  *string                           `json:"futureRulesPolicy,omitempty"`
		RequiredTreatments []string                          `json:"requiredTreatments,omitempty"`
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
	coverageStart, err := nonEmptyOpt("coverageStartMonth", wire.CoverageStartMonth, "coverageStartMonth must be YYYY-MM")
	if err != nil {
		return err
	}
	medicareStart, err := nonEmptyOpt("medicareStartMonth", wire.MedicareStartMonth, "medicareStartMonth must be YYYY-MM")
	if err != nil {
		return err
	}
	state, err := nonEmptyOpt("state", wire.State, "state must be a two-letter uppercase U.S. state or DC")
	if err != nil {
		return err
	}
	filingStatus, err := nonEmptyOpt("filingStatus", wire.FilingStatus, "filingStatus must be single, married_joint, married_separate, or head_of_household")
	if err != nil {
		return err
	}
	futurePolicy, err := nonEmptyOpt("futureRulesPolicy", wire.FutureRulesPolicy, "futureRulesPolicy must be freeze_2026 when provided")
	if err != nil {
		return err
	}
	*r = HealthcareBridgeRequest{
		Scenario:           scenario,
		CoverageStartMonth: coverageStart,
		MedicareStartMonth: medicareStart,
		State:              state,
		HouseholdSize:      wire.HouseholdSize,
		FilingStatus:       filingStatus,
		OrdinaryIncome:     wire.OrdinaryIncome,
		AdditionalMagi:     wire.AdditionalMagi,
		AnnualIncome:       wire.AnnualIncome,
		Marketplace:        wire.Marketplace,
		Cobra:              wire.Cobra,
		SpouseTransition:   wire.SpouseTransition,
		CashFlow:           wire.CashFlow,
		SensitivityYear:    wire.SensitivityYear,
		MagiDeltas:         wire.MagiDeltas,
		FutureRulesPolicy:  futurePolicy,
		RequiredTreatments: wire.RequiredTreatments,
	}
	return nil
}

// HealthcareBridgeWarning surfaces modeling boundary notices on completed
// bridge evaluations (COBRA truncation at Medicare, split-year MAGI, partial
// calendar years, or MAGI below 100% FPL).
type HealthcareBridgeWarning struct {
	Code     string `json:"code"`
	Strategy string `json:"strategy,omitempty"`
	Year     *int   `json:"year,omitempty"`
	Message  string `json:"message"`
}

// HealthcareBridgeIssue identifies an unsupported statutory election, excluded
// treatment, or missing projection policy that prevents a complete result.
type HealthcareBridgeIssue struct {
	Code    string `json:"code"`
	Pointer string `json:"pointer"`
	Message string `json:"message"`
}

// HealthcareBridgeComparison compares total net healthcare premiums between
// aca_immediate and cobra_first when COBRA inputs are supplied.
type HealthcareBridgeComparison struct {
	LowerNetPremiumStrategy string `json:"lowerNetPremiumStrategy"`
	NetPremiumSavings       USD    `json:"netPremiumSavings"`
	CobraFirstMinusAca      USD    `json:"cobraFirstMinusAca"`
}

// HealthcareBridgeCashSummary tracks monthly pre-reconciliation cash balances
// across the bridge horizon and any final partial-year unsettled tax/PTC.
type HealthcareBridgeCashSummary struct {
	OpeningCash                  USD    `json:"openingCash"`
	EndingCash                   USD    `json:"endingCash"`
	LowestCash                   USD    `json:"lowestCash"`
	LowestCashMonth              string `json:"lowestCashMonth"`
	Sufficient                   bool   `json:"sufficient"`
	MaxShortfall                 USD    `json:"maxShortfall"`
	UnsettledFinalYearCredit     USD    `json:"unsettledFinalYearCredit"`
	UnsettledFinalYearFederalTax USD    `json:"unsettledFinalYearFederalTax"`
}

// HealthcareBridgeYear reports annual coverage months, FPL metrics, premiums,
// credits, and federal ordinary tax for one bridge calendar year.
type HealthcareBridgeYear struct {
	Year                    int    `json:"year"`
	RuleBasis               string `json:"ruleBasis"`
	BridgeMonths            int    `json:"bridgeMonths"`
	CobraMonths             int    `json:"cobraMonths"`
	AcaMonths               int    `json:"acaMonths"`
	OrdinaryIncome          USD    `json:"ordinaryIncome"`
	AdditionalMagi          USD    `json:"additionalMagi"`
	Magi                    USD    `json:"magi"`
	FederalPovertyLine      USD    `json:"federalPovertyLine"`
	FplPercentWhole         int    `json:"fplPercentWhole"`
	ApplicablePercentageBps *int   `json:"applicablePercentageBps,omitempty"`
	CobraPremium            USD    `json:"cobraPremium"`
	AcaGrossPremium         USD    `json:"acaGrossPremium"`
	AcaBenchmarkPremium     USD    `json:"acaBenchmarkPremium"`
	AcaFederalCredit        USD    `json:"acaFederalCredit"`
	AcaNetPremium           USD    `json:"acaNetPremium"`
	TotalNetPremium         USD    `json:"totalNetPremium"`
	FederalIncomeTax        USD    `json:"federalIncomeTax"`
	TotalHealthcareAndTax   USD    `json:"totalHealthcareAndTax"`
}

// HealthcareBridgeStrategy aggregates multi-year coverage totals, annual rows,
// and optional monthly cash-sufficiency summary for one bridge strategy.
type HealthcareBridgeStrategy struct {
	Kind                  string                       `json:"kind"`
	CobraMonths           int                          `json:"cobraMonths"`
	AcaMonths             int                          `json:"acaMonths"`
	TotalCobraPremium     USD                          `json:"totalCobraPremium"`
	TotalAcaGrossPremium  USD                          `json:"totalAcaGrossPremium"`
	TotalAcaFederalCredit USD                          `json:"totalAcaFederalCredit"`
	TotalAcaNetPremium    USD                          `json:"totalAcaNetPremium"`
	TotalGrossPremium     USD                          `json:"totalGrossPremium"`
	TotalNetPremium       USD                          `json:"totalNetPremium"`
	TotalFederalIncomeTax USD                          `json:"totalFederalIncomeTax"`
	TotalHealthcareAndTax USD                          `json:"totalHealthcareAndTax"`
	Years                 []HealthcareBridgeYear       `json:"years"`
	CashSummary           *HealthcareBridgeCashSummary `json:"cashSummary,omitempty"`
}

// HealthcareBridgeFPLThreshold records one of the seven statutory FPL tiers
// (100/133/150/200/250/300/400%) and its signed headroom from baseline MAGI.
type HealthcareBridgeFPLThreshold struct {
	FplPercent              int    `json:"fplPercent"`
	MagiThreshold           USD    `json:"magiThreshold"`
	ApplicablePercentageBps int    `json:"applicablePercentageBps"`
	HeadroomFromBaseline    USD    `json:"headroomFromBaseline"`
	Status                  string `json:"status"`
}

// HealthcareBridgeCliff summarizes the exact 400% FPL subsidy cliff and the
// one-cent subsidy loss at thresholdMagi + $0.01.
type HealthcareBridgeCliff struct {
	ThresholdMagi        USD `json:"thresholdMagi"`
	HeadroomFromBaseline USD `json:"headroomFromBaseline"`
	NetPremiumAtCliff    USD `json:"netPremiumAtCliff"`
	NetPremiumOverCliff  USD `json:"netPremiumOverCliff"`
	CliffSubsidyLoss     USD `json:"cliffSubsidyLoss"`
}

// HealthcareBridgeSensitivityPoint reports incremental federal income tax, ACA
// net premium change, and marginal effective basis-point rates for one MAGI delta.
type HealthcareBridgeSensitivityPoint struct {
	DeltaMagi                 USD   `json:"deltaMagi"`
	OrdinaryIncome            USD   `json:"ordinaryIncome"`
	Magi                      USD   `json:"magi"`
	FplPercentWhole           int   `json:"fplPercentWhole"`
	ApplicablePercentageBps   *int  `json:"applicablePercentageBps,omitempty"`
	FederalIncomeTax          USD   `json:"federalIncomeTax"`
	AcaFederalCredit          USD   `json:"acaFederalCredit"`
	AcaNetPremium             USD   `json:"acaNetPremium"`
	DeltaFederalIncomeTax     USD   `json:"deltaFederalIncomeTax"`
	DeltaAcaNetPremium        USD   `json:"deltaAcaNetPremium"`
	DeltaTotalCost            USD   `json:"deltaTotalCost"`
	MarginalFederalTaxRateBps int64 `json:"marginalFederalTaxRateBps"`
	MarginalAcaSurtaxRateBps  int64 `json:"marginalAcaSurtaxRateBps"`
	MarginalCombinedRateBps   int64 `json:"marginalCombinedRateBps"`
	Crosses100FplFloor        bool  `json:"crosses100FplFloor"`
	Crosses400FplCliff        bool  `json:"crosses400FplCliff"`
	Below100FplIneligible     bool  `json:"below100FplIneligible"`
}

// HealthcareBridgeSensitivity reports baseline metrics, 7-tier FPL thresholds,
// 400% FPL cliff summary, and MAGI delta sensitivity points for one bridge year.
type HealthcareBridgeSensitivity struct {
	Year                     int                                `json:"year"`
	RuleBasis                string                             `json:"ruleBasis"`
	IncomeCharacter          string                             `json:"incomeCharacter"`
	AcaCoveredMonths         int                                `json:"acaCoveredMonths"`
	FederalPovertyLine       USD                                `json:"federalPovertyLine"`
	BaselineOrdinaryIncome   USD                                `json:"baselineOrdinaryIncome"`
	BaselineMagi             USD                                `json:"baselineMagi"`
	BaselineFederalIncomeTax USD                                `json:"baselineFederalIncomeTax"`
	BaselineAcaFederalCredit USD                                `json:"baselineAcaFederalCredit"`
	BaselineAcaNetPremium    USD                                `json:"baselineAcaNetPremium"`
	BaselineCombinedCost     USD                                `json:"baselineCombinedCost"`
	FplThresholds            []HealthcareBridgeFPLThreshold     `json:"fplThresholds"`
	Cliff400Fpl              *HealthcareBridgeCliff             `json:"cliff400Fpl,omitempty"`
	Points                   []HealthcareBridgeSensitivityPoint `json:"points"`
}

// HealthcareBridgeResult reports a completed pre-65 healthcare bridge
// comparison and MAGI sensitivity schedule, or an explicit non-complete status
// (unsupported or insufficient_input) without emitting strategy outputs.
type HealthcareBridgeResult struct {
	Status             string                       `json:"status"`
	RulesVersion       string                       `json:"rulesVersion"`
	BridgeMonths       int                          `json:"bridgeMonths"`
	CoverageStartMonth string                       `json:"coverageStartMonth"`
	MedicareStartMonth string                       `json:"medicareStartMonth"`
	Assumptions        []string                     `json:"assumptions"`
	Exclusions         []string                     `json:"exclusions"`
	Warnings           []HealthcareBridgeWarning    `json:"warnings"`
	Issues             []HealthcareBridgeIssue      `json:"issues"`
	Strategies         []HealthcareBridgeStrategy   `json:"strategies"`
	Comparison         *HealthcareBridgeComparison  `json:"comparison,omitempty"`
	MagiSensitivity    *HealthcareBridgeSensitivity `json:"magiSensitivity,omitempty"`
}

// CompareHealthcareBridge evaluates a standalone inline pre-65 healthcare
// bridge comparison without opening a household store.
func CompareHealthcareBridge(ctx context.Context, req HealthcareBridgeRequest) (HealthcareBridgeResult, error) {
	if err := ctx.Err(); err != nil {
		return HealthcareBridgeResult{}, err
	}
	if req.Scenario != "" {
		return HealthcareBridgeResult{}, contractjson.At("scenario", errors.New("saved scenario requires a Household; use (*Household).CompareHealthcareBridge"))
	}
	return evaluateHealthcareBridge(ctx, req)
}

// CompareHealthcareBridge evaluates a read-only pre-65 healthcare bridge
// comparison using either standalone inline inputs or a saved household
// scenario (including linked Budget cash resolved via ExtractScenario) with
// optional inline overrides.
func (h *Household) CompareHealthcareBridge(ctx context.Context, req HealthcareBridgeRequest) (HealthcareBridgeResult, error) {
	if err := ctx.Err(); err != nil {
		return HealthcareBridgeResult{}, err
	}
	if req.Scenario == "" {
		return evaluateHealthcareBridge(ctx, req)
	}
	return transaction(ctx, h.db.View, func(tx household.Reader) (HealthcareBridgeResult, error) {
		return compareHealthcareBridgeTx(ctx, tx, req)
	})
}

func compareHealthcareBridgeTx(ctx context.Context, tx household.Reader, req HealthcareBridgeRequest) (HealthcareBridgeResult, error) {
	if err := ctx.Err(); err != nil {
		return HealthcareBridgeResult{}, err
	}
	if req.Scenario == "" {
		return evaluateHealthcareBridge(ctx, req)
	}
	if err := validScenarioID(req.Scenario); err != nil {
		return HealthcareBridgeResult{}, contractjson.At("scenario", err)
	}
	s, err := invest.EffectiveScenario(tx, req.Scenario, time.Now().UTC())
	if err != nil {
		if errors.Is(err, household.ErrNotFound) {
			return HealthcareBridgeResult{}, &locatedError{pointer: "/scenario", cause: err}
		}
		return HealthcareBridgeResult{}, err
	}
	plan, err := decodeStoredPlan(s.Input)
	if err != nil {
		return HealthcareBridgeResult{}, err
	}
	resolved, sc, err := resolveHealthcareBridgeRequestFromPlan(req, plan)
	if err != nil {
		return HealthcareBridgeResult{}, err
	}
	return evaluateHealthcareBridgeWithContext(ctx, resolved, sc)
}

type hbScenarioContext struct {
	nonCashOrdinaryByYear map[int]int64
	unsupportedIssues     []HealthcareBridgeIssue
}

func resolveHealthcareBridgeRequestFromPlan(req HealthcareBridgeRequest, plan Plan) (HealthcareBridgeRequest, hbScenarioContext, error) {
	resolved := req
	resolved.Scenario = ""
	var sc hbScenarioContext

	rmd := plan.HouseholdRMD
	var mc *MarketplaceCoverage
	if rmd != nil {
		mc = rmd.MarketplaceCoverage
	}

	resolveIncomeFromPlan := req.OrdinaryIncome == nil && len(req.AnnualIncome) == 0
	resolveAdditionalFromPlan := req.AdditionalMagi == nil && len(req.AnnualIncome) == 0

	var baseOrdinaryGross USD
	if rmd != nil {
		if resolved.FilingStatus == "" && rmd.FilingStatus != "" {
			resolved.FilingStatus = string(rmd.FilingStatus)
		}
		gross := rmd.OtherOrdinaryIncome
		if rmd.IncomeTaxFunding != nil && rmd.IncomeTaxFunding.IncomeBasis == IncomeBasisNet {
			sum, err := addMoney(gross, rmd.IncomeTaxFunding.AnnualFederalWithholding)
			if err != nil {
				return resolved, sc, contractjson.At("scenario", err)
			}
			gross = sum
		}
		baseOrdinaryGross = gross
		if resolved.OrdinaryIncome == nil {
			g := gross
			resolved.OrdinaryIncome = &g
		}
	}

	if mc != nil {
		if resolved.CoverageStartMonth == "" {
			resolved.CoverageStartMonth = mc.StartMonth
		}
		if resolved.MedicareStartMonth == "" {
			if mc.MedicareStartMonth != nil && strings.TrimSpace(*mc.MedicareStartMonth) != "" {
				resolved.MedicareStartMonth = strings.TrimSpace(*mc.MedicareStartMonth)
			} else if mc.EndMonth != "" {
				ey, em, ok := parseHealthcareBridgeMonth(mc.EndMonth)
				if !ok {
					return resolved, sc, contractjson.At("scenario", fmt.Errorf("saved scenario %q has invalid marketplaceCoverage.endMonth %q", req.Scenario, mc.EndMonth))
				}
				resolved.MedicareStartMonth = nextHealthcareBridgeMonth(ey, em)
			}
		}
		if resolved.State == "" {
			resolved.State = mc.State
		}
		if resolved.HouseholdSize == nil {
			if math.IsNaN(mc.HouseholdSize) || math.IsInf(mc.HouseholdSize, 0) || math.Trunc(mc.HouseholdSize) != mc.HouseholdSize {
				return resolved, sc, contractjson.At("scenario", fmt.Errorf("saved scenario %q has non-integer marketplaceCoverage.householdSize", req.Scenario))
			}
			sz := int(mc.HouseholdSize)
			resolved.HouseholdSize = &sz
		}
		if resolved.AdditionalMagi == nil {
			add := mc.AdditionalAnnualMAGI
			resolved.AdditionalMagi = &add
		}
		if resolved.Marketplace == nil {
			inflBps := 0
			if mc.AnnualPremiumInflationBps != nil {
				inflBps = int(*mc.AnnualPremiumInflationBps)
			}
			resolved.Marketplace = &HealthcareBridgeMarketplace{
				MonthlyEnrollmentPremium:  mc.MonthlyEnrollmentPremium,
				MonthlyBenchmarkPremium:   mc.MonthlyBenchmarkPremium,
				Eligibility:               string(mc.Eligibility),
				AnnualPremiumInflationBps: inflBps,
			}
		}
		if resolved.FutureRulesPolicy == "" && mc.FutureRulesPolicy != nil {
			resolved.FutureRulesPolicy = string(*mc.FutureRulesPolicy)
		}
	}

	if resolved.State == "" {
		if plan.HouseholdBenefits != nil && plan.HouseholdBenefits.StateTax != nil && plan.HouseholdBenefits.StateTax.OpeningState != "" {
			resolved.State = string(plan.HouseholdBenefits.StateTax.OpeningState)
		} else if plan.HouseholdCashFlow != nil && plan.HouseholdCashFlow.StateCode != nil && *plan.HouseholdCashFlow.StateCode != "" {
			resolved.State = *plan.HouseholdCashFlow.StateCode
		}
	}

	if len(resolved.AnnualIncome) == 0 && rmd != nil {
		sy, sm, ok1 := parseHealthcareBridgeMonth(resolved.CoverageStartMonth)
		my, mm, ok2 := parseHealthcareBridgeMonth(resolved.MedicareStartMonth)
		if ok1 && ok2 && (sy < my || (sy == my && sm < mm)) {
			lastYear := my
			if mm == 1 {
				lastYear = my - 1
			}

			// Fail closed on saved-scenario MAGI drivers that compare-healthcare-bridge
			// does not model natively, rather than silently understating MAGI.
			// Gate ordinary-income drivers on resolveIncomeFromPlan and Social Security
			// drivers on resolveAdditionalFromPlan so single-field inline overrides work
			// as documented in the issue messages.
			if resolveIncomeFromPlan {
				if rmd.Withdrawals != nil || len(rmd.WithdrawalOrder) > 0 {
					sc.unsupportedIssues = append(sc.unsupportedIssues, HealthcareBridgeIssue{
						Code:    "scenario_retirement_withdrawals",
						Pointer: "/scenario",
						Message: fmt.Sprintf("saved scenario %q schedules householdRmd.withdrawals or withdrawalOrder during the bridge; run ops forecast or supply inline ordinaryIncome/annualIncome.", req.Scenario),
					})
				}
				rmdActive := false
				for _, acc := range rmd.Accounts {
					if acc.PriorDecemberBalance.Cents() <= 0 {
						continue
					}
					birthYear := int(acc.BirthYear)
					startAge := retirement.RMDStartAge(float64(birthYear))
					for y := sy; y <= lastYear; y++ {
						if y-birthYear >= startAge {
							rmdActive = true
							break
						}
					}
					if rmdActive {
						break
					}
				}
				if rmdActive {
					sc.unsupportedIssues = append(sc.unsupportedIssues, HealthcareBridgeIssue{
						Code:    "scenario_rmd_during_bridge",
						Pointer: "/scenario",
						Message: fmt.Sprintf("saved scenario %q has Traditional IRA accounts subject to RMDs during %d–%d; run ops forecast or supply inline ordinaryIncome/annualIncome.", req.Scenario, sy, lastYear),
					})
				}
			}
			if resolveAdditionalFromPlan {
				if rmd.RetirementEarningsTest != nil {
					sc.unsupportedIssues = append(sc.unsupportedIssues, HealthcareBridgeIssue{
						Code:    "scenario_retirement_earnings_test",
						Pointer: "/scenario",
						Message: fmt.Sprintf("saved scenario %q configures householdRmd.retirementEarningsTest; run ops forecast or supply inline additionalMagi/annualIncome.", req.Scenario),
					})
				}
				firstCalYear := int(rmd.FirstCalendarYear)
				for _, ev := range plan.LifeEvents {
					if ev.Type != "earner_death" {
						continue
					}
					hasSurvivor := ev.Parameters != nil && (ev.Parameters.SSSurvivorElection != nil || (ev.Parameters.SSSurvivorAnnualBenefit != nil && ev.Parameters.SSSurvivorAnnualBenefit.Cents() > 0))
					deathYear := firstCalYear + int(ev.Year)
					stopsOwnSS := len(plan.SocialSecurity) > 0 && deathYear <= lastYear
					if hasSurvivor || stopsOwnSS {
						sc.unsupportedIssues = append(sc.unsupportedIssues, HealthcareBridgeIssue{
							Code:    "scenario_survivor_social_security",
							Pointer: "/scenario",
							Message: fmt.Sprintf("saved scenario %q includes earner_death Social Security events affecting bridge MAGI; run ops forecast or supply inline additionalMagi/annualIncome.", req.Scenario),
						})
						break
					}
				}
				for _, ss := range plan.SocialSecurity {
					if (len(ss.EarningsHistory) > 0 && ss.BirthYear != nil) || (ss.MonthlyAmount.Cents() == 0 && (ss.AIME != nil || len(ss.EarningsHistory) > 0)) {
						sc.unsupportedIssues = append(sc.unsupportedIssues, HealthcareBridgeIssue{
							Code:    "scenario_derived_social_security",
							Pointer: "/scenario",
							Message: fmt.Sprintf("saved scenario %q derives Social Security from AIME or earningsHistory; run ops forecast or supply inline additionalMagi/annualIncome.", req.Scenario),
						})
						break
					}
				}
			}

			// Collect annualTaxAssumptions indexed by calendar year.
			annualByYear := make(map[int]DistributionTaxYear, len(rmd.AnnualTaxAssumptions))
			for _, ov := range rmd.AnnualTaxAssumptions {
				y := int(ov.Year)
				if y >= sy && y <= lastYear {
					annualByYear[y] = ov
				}
			}

			// Sum scheduled Roth conversions per bridge year (IRC §408A(d)(3)).
			convByYear := make(map[int]int64)
			hasBridgeConversion := false
			if resolveIncomeFromPlan {
				for _, conv := range rmd.Conversions {
					y := int(conv.Year)
					if y < sy || y > lastYear || conv.Amount.Cents() <= 0 {
						continue
					}
					sum, err := hbAdd(convByYear[y], conv.Amount.Cents())
					if err != nil {
						return resolved, sc, contractjson.At("scenario", err)
					}
					convByYear[y] = sum
					hasBridgeConversion = true
				}
				if hasBridgeConversion {
					for _, acc := range rmd.Accounts {
						if acc.OpeningNondeductibleBasis != nil && acc.OpeningNondeductibleBasis.Cents() > 0 {
							sc.unsupportedIssues = append(sc.unsupportedIssues, HealthcareBridgeIssue{
								Code:    "scenario_nondeductible_ira_basis",
								Pointer: "/scenario",
								Message: fmt.Sprintf("saved scenario %q combines scheduled Roth conversions with nonzero openingNondeductibleBasis (Form 8606 pro-rata); run ops forecast or supply inline ordinaryIncome.", req.Scenario),
							})
							break
						}
					}
				}
			}

			// Sum gross Social Security benefits and tax-exempt interest per bridge year (IRC §36B(d)(2)(B)).
			extraMagiByYear := make(map[int]int64)
			if resolveAdditionalFromPlan {
				firstCalYear := int(rmd.FirstCalendarYear)
				for y := sy; y <= lastYear; y++ {
					var extra int64
					// Tax-exempt interest (year override takes precedence over base funding election).
					funding := rmd.IncomeTaxFunding
					if ov, ok := annualByYear[y]; ok && ov.IncomeTaxFunding != nil {
						funding = ov.IncomeTaxFunding
					}
					if funding != nil && funding.SocialSecurityTax != nil && funding.SocialSecurityTax.AnnualTaxExemptInterest.Cents() > 0 {
						var err error
						extra, err = hbAdd(extra, funding.SocialSecurityTax.AnnualTaxExemptInterest.Cents())
						if err != nil {
							return resolved, sc, contractjson.At("scenario", err)
						}
					}
					// Full gross Social Security benefits active during calendar year y.
					for _, ss := range plan.SocialSecurity {
						monthly := ss.MonthlyAmount.Cents()
						if monthly <= 0 {
							continue
						}
						startAge, okAge := scenarioEarnerAge(plan, ss.EarnerIndex)
						if !okAge {
							continue
						}
						activeMonths := 0
						for m := 0; m < 12; m++ {
							ageAtMonth := startAge + float64((y-firstCalYear)*12+m)/12.0
							if ageAtMonth >= ss.StartAge {
								activeMonths++
							}
						}
						if activeMonths > 0 {
							annualSS, err := hbMul(monthly, int64(activeMonths))
							if err != nil {
								return resolved, sc, contractjson.At("scenario", err)
							}
							extra, err = hbAdd(extra, annualSS)
							if err != nil {
								return resolved, sc, contractjson.At("scenario", err)
							}
						}
					}
					if extra > 0 {
						extraMagiByYear[y] = extra
					}
				}
			}

			baseAddCents := int64(0)
			if resolved.AdditionalMagi != nil {
				baseAddCents = resolved.AdditionalMagi.Cents()
			}
			for y := sy; y <= lastYear; y++ {
				ov, hasOv := annualByYear[y]
				convCents := convByYear[y]
				extraAdd := extraMagiByYear[y]
				if !hasOv && convCents == 0 && extraAdd == 0 {
					continue
				}
				var ordCents int64
				if resolveIncomeFromPlan {
					gross := baseOrdinaryGross
					if hasOv && (ov.OtherOrdinaryIncome != nil || ov.IncomeTaxFunding != nil) {
						gross = rmd.OtherOrdinaryIncome
						if ov.OtherOrdinaryIncome != nil {
							gross = *ov.OtherOrdinaryIncome
						}
						funding := rmd.IncomeTaxFunding
						if ov.IncomeTaxFunding != nil {
							funding = ov.IncomeTaxFunding
						}
						if funding != nil && funding.IncomeBasis == IncomeBasisNet {
							sum, err := addMoney(gross, funding.AnnualFederalWithholding)
							if err != nil {
								return resolved, sc, contractjson.At("scenario", err)
							}
							gross = sum
						}
					}
					var err error
					ordCents, err = hbAdd(gross.Cents(), convCents)
					if err != nil {
						return resolved, sc, contractjson.At("scenario", err)
					}
					if convCents > 0 {
						if sc.nonCashOrdinaryByYear == nil {
							sc.nonCashOrdinaryByYear = make(map[int]int64)
						}
						sc.nonCashOrdinaryByYear[y] = convCents
					}
				} else if resolved.OrdinaryIncome != nil {
					ordCents = resolved.OrdinaryIncome.Cents()
				}

				addCents := baseAddCents
				if resolveAdditionalFromPlan && extraAdd > 0 {
					var err error
					addCents, err = hbAdd(baseAddCents, extraAdd)
					if err != nil {
						return resolved, sc, contractjson.At("scenario", err)
					}
				}

				item := HealthcareBridgeAnnualIncome{
					Year:           y,
					OrdinaryIncome: USDFromCents(ordCents),
				}
				if addCents != baseAddCents {
					am := USDFromCents(addCents)
					item.AdditionalMagi = &am
				}
				resolved.AnnualIncome = append(resolved.AnnualIncome, item)
			}
		}
	}

	if resolved.CashFlow == nil && plan.Cash != nil && plan.DesiredAnnualSpend != nil {
		if plan.Cash.InitialValue.Cents() < 0 {
			return resolved, sc, contractjson.At("scenario", fmt.Errorf("saved scenario %q has negative opening cash %s", req.Scenario, plan.Cash.InitialValue))
		}
		resolved.CashFlow = &HealthcareBridgeCashFlow{
			OpeningCash:         plan.Cash.InitialValue,
			AnnualOtherSpending: *plan.DesiredAnnualSpend,
		}
	}

	if mc == nil && resolved.Marketplace == nil {
		return resolved, sc, contractjson.At("scenario", fmt.Errorf("saved scenario %q does not define householdRmd.marketplaceCoverage; supply marketplace inputs inline or configure marketplaceCoverage on the scenario", req.Scenario))
	}

	return resolved, sc, nil
}

func scenarioEarnerAge(plan Plan, earnerIndex *Integer) (float64, bool) {
	if earnerIndex != nil {
		idx := int(*earnerIndex)
		if idx >= 0 && idx < len(plan.Earners) {
			return float64(plan.Earners[idx].Age), true
		}
	}
	if len(plan.Earners) > 0 {
		maxAge := float64(plan.Earners[0].Age)
		for _, e := range plan.Earners[1:] {
			if float64(e.Age) > maxAge {
				maxAge = float64(e.Age)
			}
		}
		return maxAge, true
	}
	if plan.Age != nil {
		return float64(*plan.Age), true
	}
	return 0, false
}

type validatedHealthcareBridge struct {
	startYear, startMonth       int
	medicareYear, medicareMonth int
	firstBridgeYear             int
	lastBridgeYear              int
	lastBridgeMonth             int
	bridgeMonths                int
	state                       string
	householdSize               int
	filingStatus                string
	baseOrdinaryCents           int64
	baseAdditionalCents         int64
	annualOverrides             map[int]hbYearIncome
	marketplace                 HealthcareBridgeMarketplace
	cobra                       *HealthcareBridgeCobra
	spouseTransition            *validatedSpouseTransition
	cashFlow                    *HealthcareBridgeCashFlow
	sensitivityYear             int
	magiDeltaCents              []int64
	futureRulesPolicy           string
	requiredTreatments          []string
}

type hbYearIncome struct {
	ordinaryCents   int64
	additionalCents int64
}

type validatedSpouseTransition struct {
	firstMedicareYear  int
	firstMedicareMonth int
	marketplace        HealthcareBridgeMarketplace
	cobraMonthlyCents  *int64
}

type acaMonthQuote struct {
	month       int
	enrollCents int64
	benchCents  int64
	eligible    bool
}

func validateHealthcareBridge(req HealthcareBridgeRequest) (validatedHealthcareBridge, error) {
	var v validatedHealthcareBridge

	sy, sm, ok := parseHealthcareBridgeMonth(req.CoverageStartMonth)
	if !ok {
		return v, contractjson.At("coverageStartMonth", errors.New("coverageStartMonth must be YYYY-MM with year 1900..2199 and month 01..12"))
	}
	my, mm, ok := parseHealthcareBridgeMonth(req.MedicareStartMonth)
	if !ok {
		return v, contractjson.At("medicareStartMonth", errors.New("medicareStartMonth must be YYYY-MM with year 1900..2199 and month 01..12"))
	}
	bridgeMonths := (my-sy)*12 + (mm - sm)
	if bridgeMonths < 1 {
		return v, contractjson.At("medicareStartMonth", errors.New("medicareStartMonth must be strictly after coverageStartMonth"))
	}
	if bridgeMonths > healthcareBridgeMaxMonths {
		return v, contractjson.At("medicareStartMonth", fmt.Errorf("bridge duration %d months exceeds maximum of %d months", bridgeMonths, healthcareBridgeMaxMonths))
	}
	lastYear, lastMonth := advanceHealthcareBridgeMonth(sy, sm, bridgeMonths-1)
	v.startYear, v.startMonth = sy, sm
	v.medicareYear, v.medicareMonth = my, mm
	v.firstBridgeYear = sy
	v.lastBridgeYear = lastYear
	v.lastBridgeMonth = lastMonth
	v.bridgeMonths = bridgeMonths

	if !hsaValidUSStates[req.State] {
		return v, contractjson.At("state", errors.New("state must be a two-letter uppercase U.S. state postal code or DC"))
	}
	v.state = req.State

	switch req.FilingStatus {
	case "single", "married_joint", "married_separate", "head_of_household":
		v.filingStatus = req.FilingStatus
	default:
		return v, contractjson.At("filingStatus", errors.New("filingStatus must be single, married_joint, married_separate, or head_of_household"))
	}

	if req.HouseholdSize == nil {
		return v, contractjson.At("householdSize", errors.New("householdSize is required"))
	}
	sz := *req.HouseholdSize
	if sz < 1 || sz > healthcareBridgeMaxHouseholdSize {
		return v, contractjson.At("householdSize", fmt.Errorf("householdSize must be between 1 and %d", healthcareBridgeMaxHouseholdSize))
	}
	if v.filingStatus == "married_joint" && sz < 2 {
		return v, contractjson.At("householdSize", errors.New("householdSize must be at least 2 for married_joint filingStatus"))
	}
	v.householdSize = sz

	if req.OrdinaryIncome == nil {
		return v, contractjson.At("ordinaryIncome", errors.New("ordinaryIncome is required"))
	}
	if req.OrdinaryIncome.Cents() < 0 {
		return v, contractjson.At("ordinaryIncome", errors.New("ordinaryIncome must be nonnegative"))
	}
	v.baseOrdinaryCents = req.OrdinaryIncome.Cents()

	if req.AdditionalMagi != nil {
		if req.AdditionalMagi.Cents() < 0 {
			return v, contractjson.At("additionalMagi", errors.New("additionalMagi must be nonnegative"))
		}
		v.baseAdditionalCents = req.AdditionalMagi.Cents()
	}

	if len(req.AnnualIncome) > healthcareBridgeMaxAnnualIncomeItems {
		return v, contractjson.At("annualIncome", fmt.Errorf("annualIncome allows at most %d items", healthcareBridgeMaxAnnualIncomeItems))
	}
	v.annualOverrides = make(map[int]hbYearIncome, len(req.AnnualIncome))
	for i, item := range req.AnnualIncome {
		if item.Year < v.firstBridgeYear || item.Year > v.lastBridgeYear {
			return v, contractjson.At("annualIncome", contractjson.At(strconv.Itoa(i), contractjson.At("year", fmt.Errorf("year %d must fall within [%d, %d]", item.Year, v.firstBridgeYear, v.lastBridgeYear))))
		}
		if _, dup := v.annualOverrides[item.Year]; dup {
			return v, contractjson.At("annualIncome", contractjson.At(strconv.Itoa(i), contractjson.At("year", fmt.Errorf("duplicate annualIncome year %d", item.Year))))
		}
		if item.OrdinaryIncome.Cents() < 0 {
			return v, contractjson.At("annualIncome", contractjson.At(strconv.Itoa(i), contractjson.At("ordinaryIncome", errors.New("ordinaryIncome must be nonnegative"))))
		}
		addCents := v.baseAdditionalCents
		if item.AdditionalMagi != nil {
			if item.AdditionalMagi.Cents() < 0 {
				return v, contractjson.At("annualIncome", contractjson.At(strconv.Itoa(i), contractjson.At("additionalMagi", errors.New("additionalMagi must be nonnegative"))))
			}
			addCents = item.AdditionalMagi.Cents()
		}
		v.annualOverrides[item.Year] = hbYearIncome{
			ordinaryCents:   item.OrdinaryIncome.Cents(),
			additionalCents: addCents,
		}
	}

	if req.Marketplace == nil {
		return v, contractjson.At("marketplace", errors.New("marketplace is required"))
	}
	if req.Marketplace.MonthlyEnrollmentPremium.Cents() < 0 {
		return v, contractjson.At("marketplace", contractjson.At("monthlyEnrollmentPremium", errors.New("monthlyEnrollmentPremium must be nonnegative")))
	}
	if req.Marketplace.MonthlyBenchmarkPremium.Cents() < 0 {
		return v, contractjson.At("marketplace", contractjson.At("monthlyBenchmarkPremium", errors.New("monthlyBenchmarkPremium must be nonnegative")))
	}
	if req.Marketplace.Eligibility != "eligible_federal_coverage" && req.Marketplace.Eligibility != "no_federal_credit" {
		return v, contractjson.At("marketplace", contractjson.At("eligibility", errors.New("eligibility must be eligible_federal_coverage or no_federal_credit")))
	}
	if req.Marketplace.AnnualPremiumInflationBps < 0 || req.Marketplace.AnnualPremiumInflationBps > healthcareBridgeMaxInflationBps {
		return v, contractjson.At("marketplace", contractjson.At("annualPremiumInflationBps", fmt.Errorf("annualPremiumInflationBps must be between 0 and %d", healthcareBridgeMaxInflationBps)))
	}
	v.marketplace = *req.Marketplace

	if req.Cobra != nil {
		if req.Cobra.MonthlyPremium.Cents() < 0 {
			return v, contractjson.At("cobra", contractjson.At("monthlyPremium", errors.New("monthlyPremium must be nonnegative")))
		}
		if req.Cobra.Months < 1 || req.Cobra.Months > healthcareBridgeMaxCobraMonths {
			return v, contractjson.At("cobra", contractjson.At("months", fmt.Errorf("months must be between 1 and %d", healthcareBridgeMaxCobraMonths)))
		}
		cp := *req.Cobra
		v.cobra = &cp
	}

	if req.SpouseTransition != nil {
		if v.filingStatus != "married_joint" {
			return v, contractjson.At("spouseTransition", errors.New("spouseTransition is only supported for married_joint filingStatus"))
		}
		fmy, fmm, ok := parseHealthcareBridgeMonth(req.SpouseTransition.FirstMedicareStartMonth)
		if !ok {
			return v, contractjson.At("spouseTransition", contractjson.At("firstMedicareStartMonth", errors.New("firstMedicareStartMonth must be YYYY-MM with year 1900..2199 and month 01..12")))
		}
		preMonths := (fmy-sy)*12 + (fmm - sm)
		postMonths := (my-fmy)*12 + (mm - fmm)
		if preMonths < 1 || postMonths < 1 {
			return v, contractjson.At("spouseTransition", contractjson.At("firstMedicareStartMonth", errors.New("firstMedicareStartMonth must be strictly after coverageStartMonth and strictly before medicareStartMonth")))
		}
		pm := req.SpouseTransition.PostTransitionMarketplace
		if pm == nil {
			return v, contractjson.At("spouseTransition", contractjson.At("postTransitionMarketplace", errors.New("postTransitionMarketplace is required")))
		}
		if pm.MonthlyEnrollmentPremium.Cents() < 0 {
			return v, contractjson.At("spouseTransition", contractjson.At("postTransitionMarketplace", contractjson.At("monthlyEnrollmentPremium", errors.New("monthlyEnrollmentPremium must be nonnegative"))))
		}
		if pm.MonthlyBenchmarkPremium.Cents() < 0 {
			return v, contractjson.At("spouseTransition", contractjson.At("postTransitionMarketplace", contractjson.At("monthlyBenchmarkPremium", errors.New("monthlyBenchmarkPremium must be nonnegative"))))
		}
		if pm.Eligibility != "eligible_federal_coverage" && pm.Eligibility != "no_federal_credit" {
			return v, contractjson.At("spouseTransition", contractjson.At("postTransitionMarketplace", contractjson.At("eligibility", errors.New("eligibility must be eligible_federal_coverage or no_federal_credit"))))
		}
		if pm.AnnualPremiumInflationBps < 0 || pm.AnnualPremiumInflationBps > healthcareBridgeMaxInflationBps {
			return v, contractjson.At("spouseTransition", contractjson.At("postTransitionMarketplace", contractjson.At("annualPremiumInflationBps", fmt.Errorf("annualPremiumInflationBps must be between 0 and %d", healthcareBridgeMaxInflationBps))))
		}
		st := &validatedSpouseTransition{
			firstMedicareYear:  fmy,
			firstMedicareMonth: fmm,
			marketplace:        *pm,
		}
		if req.SpouseTransition.PostTransitionCobra != nil {
			if v.cobra == nil {
				return v, contractjson.At("spouseTransition", contractjson.At("postTransitionCobra", errors.New("postTransitionCobra requires cobra")))
			}
			if req.SpouseTransition.PostTransitionCobra.MonthlyPremium.Cents() < 0 {
				return v, contractjson.At("spouseTransition", contractjson.At("postTransitionCobra", contractjson.At("monthlyPremium", errors.New("monthlyPremium must be nonnegative"))))
			}
			c := req.SpouseTransition.PostTransitionCobra.MonthlyPremium.Cents()
			st.cobraMonthlyCents = &c
		}
		v.spouseTransition = st
	}

	if req.CashFlow != nil {
		if req.CashFlow.OpeningCash.Cents() < 0 {
			return v, contractjson.At("cashFlow", contractjson.At("openingCash", errors.New("openingCash must be nonnegative")))
		}
		if req.CashFlow.AnnualOtherSpending.Cents() < 0 {
			return v, contractjson.At("cashFlow", contractjson.At("annualOtherSpending", errors.New("annualOtherSpending must be nonnegative")))
		}
		cf := *req.CashFlow
		v.cashFlow = &cf
	}

	v.sensitivityYear = v.firstBridgeYear
	if req.SensitivityYear != nil {
		if *req.SensitivityYear < v.firstBridgeYear || *req.SensitivityYear > v.lastBridgeYear {
			return v, contractjson.At("sensitivityYear", fmt.Errorf("sensitivityYear %d must fall within [%d, %d]", *req.SensitivityYear, v.firstBridgeYear, v.lastBridgeYear))
		}
		v.sensitivityYear = *req.SensitivityYear
	}

	sensIncome := v.yearIncome(v.sensitivityYear)
	if len(req.MagiDeltas) > healthcareBridgeMaxMagiDeltas {
		return v, contractjson.At("magiDeltas", fmt.Errorf("magiDeltas allows at most %d items", healthcareBridgeMaxMagiDeltas))
	}
	if len(req.MagiDeltas) == 0 {
		v.magiDeltaCents = append([]int64(nil), healthcareBridgeDefaultMagiDeltaCents...)
	} else {
		seenDelta := make(map[int64]bool, len(req.MagiDeltas))
		v.magiDeltaCents = make([]int64, 0, len(req.MagiDeltas))
		for i, d := range req.MagiDeltas {
			dc := d.Cents()
			if dc == 0 {
				return v, contractjson.At("magiDeltas", contractjson.At(strconv.Itoa(i), errors.New("delta must be nonzero")))
			}
			newOrd, err := hbAdd(sensIncome.ordinaryCents, dc)
			if err != nil {
				return v, contractjson.At("magiDeltas", contractjson.At(strconv.Itoa(i), err))
			}
			if newOrd < 0 {
				return v, contractjson.At("magiDeltas", contractjson.At(strconv.Itoa(i), errors.New("sensitivityYear ordinaryIncome plus delta must be nonnegative")))
			}
			if !seenDelta[dc] {
				seenDelta[dc] = true
				v.magiDeltaCents = append(v.magiDeltaCents, dc)
			}
		}
		slices.Sort(v.magiDeltaCents)
	}

	switch req.FutureRulesPolicy {
	case "", "freeze_2026":
		v.futureRulesPolicy = req.FutureRulesPolicy
	default:
		return v, contractjson.At("futureRulesPolicy", errors.New("futureRulesPolicy must be freeze_2026 when provided"))
	}

	if len(req.RequiredTreatments) > 0 {
		seen := make(map[string]bool, len(req.RequiredTreatments))
		v.requiredTreatments = make([]string, 0, len(req.RequiredTreatments))
		for i, tok := range req.RequiredTreatments {
			if _, ok := healthcareBridgeExclusionMessages[tok]; !ok {
				return v, contractjson.At("requiredTreatments", contractjson.At(strconv.Itoa(i), fmt.Errorf("unknown required treatment %q", tok)))
			}
			if seen[tok] {
				return v, contractjson.At("requiredTreatments", contractjson.At(strconv.Itoa(i), fmt.Errorf("duplicate required treatment %q", tok)))
			}
			seen[tok] = true
			v.requiredTreatments = append(v.requiredTreatments, tok)
		}
	}

	return v, nil
}

func (v validatedHealthcareBridge) yearIncome(year int) hbYearIncome {
	if ov, ok := v.annualOverrides[year]; ok {
		return ov
	}
	return hbYearIncome{
		ordinaryCents:   v.baseOrdinaryCents,
		additionalCents: v.baseAdditionalCents,
	}
}

func evaluateHealthcareBridge(ctx context.Context, req HealthcareBridgeRequest) (HealthcareBridgeResult, error) {
	return evaluateHealthcareBridgeWithContext(ctx, req, hbScenarioContext{})
}

func evaluateHealthcareBridgeWithContext(ctx context.Context, req HealthcareBridgeRequest, sc hbScenarioContext) (HealthcareBridgeResult, error) {
	if err := ctx.Err(); err != nil {
		return HealthcareBridgeResult{}, err
	}
	v, err := validateHealthcareBridge(req)
	if err != nil {
		return HealthcareBridgeResult{}, err
	}

	exclusions := make([]string, 0, len(healthcareBridgeExclusions))
	for _, ex := range healthcareBridgeExclusions {
		if ex == "couple_split_age_medicare" && v.spouseTransition != nil {
			continue
		}
		exclusions = append(exclusions, ex)
	}

	baseResult := HealthcareBridgeResult{
		RulesVersion:       specialist.TaxRulesInfo().RulesVersion,
		BridgeMonths:       v.bridgeMonths,
		CoverageStartMonth: req.CoverageStartMonth,
		MedicareStartMonth: req.MedicareStartMonth,
		Assumptions:        []string{},
		Exclusions:         exclusions,
		Warnings:           []HealthcareBridgeWarning{},
		Issues:             []HealthcareBridgeIssue{},
		Strategies:         []HealthcareBridgeStrategy{},
	}

	// Status precedence #2: unsupported elections.
	var unsupported []HealthcareBridgeIssue
	if v.firstBridgeYear < healthcareBridgeEnactedYear {
		unsupported = append(unsupported, HealthcareBridgeIssue{
			Code:    "unsupported_tax_year",
			Pointer: "/coverageStartMonth",
			Message: fmt.Sprintf("coverageStartMonth %s precedes supported enacted tax year %d.", req.CoverageStartMonth, healthcareBridgeEnactedYear),
		})
	}
	if v.filingStatus == "married_separate" || v.filingStatus == "head_of_household" {
		unsupported = append(unsupported, HealthcareBridgeIssue{
			Code:    "unsupported_filing_status",
			Pointer: "/filingStatus",
			Message: fmt.Sprintf("filingStatus %q is outside the supported federal single and married_joint schedules.", v.filingStatus),
		})
	}
	for i, tok := range v.requiredTreatments {
		if tok == "couple_split_age_medicare" && v.spouseTransition != nil {
			continue
		}
		unsupported = append(unsupported, HealthcareBridgeIssue{
			Code:    tok,
			Pointer: fmt.Sprintf("/requiredTreatments/%d", i),
			Message: healthcareBridgeExclusionMessages[tok],
		})
	}
	if len(sc.unsupportedIssues) > 0 {
		unsupported = append(unsupported, sc.unsupportedIssues...)
	}
	if len(unsupported) > 0 {
		baseResult.Status = "unsupported"
		baseResult.Issues = unsupported
		return baseResult, nil
	}

	// Status precedence #3: missing futureRulesPolicy for 2027+ bridge months.
	if v.lastBridgeYear > healthcareBridgeEnactedYear && v.futureRulesPolicy == "" {
		baseResult.Status = "insufficient_input"
		baseResult.Issues = []HealthcareBridgeIssue{{
			Code:    "missing_future_rules_policy",
			Pointer: "/futureRulesPolicy",
			Message: fmt.Sprintf("Bridge spans into %d where statutory IRS ACA applicable percentages are not enacted; elect futureRulesPolicy \"freeze_2026\" to project 2027+ years under frozen 2026 statutory schedules.", v.lastBridgeYear),
		}}
		return baseResult, nil
	}

	// Build ordered assumptions for complete result.
	assumptions := []string{
		"no_advance_ptc_credits",
		"federal_standard_deduction_only",
	}
	if v.cobra != nil {
		assumptions = append(assumptions, "cobra_premium_quoted_verbatim")
	}
	if v.lastBridgeYear > healthcareBridgeEnactedYear && v.futureRulesPolicy == "freeze_2026" {
		assumptions = append(assumptions, "future_rules_frozen_2026")
	}
	if v.spouseTransition != nil {
		assumptions = append(assumptions, "split_age_couple_medicare_transition")
	}
	baseResult.Assumptions = assumptions

	fplCents := specialist.MarketplacePovertyLineCents(v.state, v.householdSize)

	isPostTransition := func(year, month int) bool {
		if v.spouseTransition == nil {
			return false
		}
		return year > v.spouseTransition.firstMedicareYear ||
			(year == v.spouseTransition.firstMedicareYear && month >= v.spouseTransition.firstMedicareMonth)
	}

	// Precompute per-year bridge month lists, inflated monthly ACA premiums, and tax.
	type yearSchedule struct {
		year                 int
		ruleBasis            string
		months               []int // calendar months 1..12 in bridge
		ordinaryCents        int64
		additionalCents      int64
		magiCents            int64
		fplPercentWhole      int
		statRateBps          *int
		rateBps              *int
		enrollMonthCents     int64
		benchMonthCents      int64
		preEligible          bool
		postEnrollMonthCents int64
		postBenchMonthCents  int64
		postEligible         bool
		federalTaxCents      int64
		below100Inelig       bool
	}
	yearIndex := make(map[int]int)
	var schedules []yearSchedule
	for i := 0; i < v.bridgeMonths; i++ {
		y, m := advanceHealthcareBridgeMonth(v.startYear, v.startMonth, i)
		idx, exists := yearIndex[y]
		if !exists {
			idx = len(schedules)
			yearIndex[y] = idx
			inc := v.yearIncome(y)
			magiCents, err := hbAdd(inc.ordinaryCents, inc.additionalCents)
			if err != nil {
				return HealthcareBridgeResult{}, err
			}
			fplWhole, rateBps, eligible := specialist.MarketplaceContributionRateBps(magiCents, fplCents)
			var statRatePtr *int
			if eligible {
				r := rateBps
				statRatePtr = &r
			}
			enrollY, err := inflatedMonthlyPremiumCents(v.marketplace.MonthlyEnrollmentPremium.Cents(), v.marketplace.AnnualPremiumInflationBps, y)
			if err != nil {
				return HealthcareBridgeResult{}, err
			}
			benchY, err := inflatedMonthlyPremiumCents(v.marketplace.MonthlyBenchmarkPremium.Cents(), v.marketplace.AnnualPremiumInflationBps, y)
			if err != nil {
				return HealthcareBridgeResult{}, err
			}
			preElig := v.marketplace.Eligibility == "eligible_federal_coverage"
			postEnrollY, postBenchY, postElig := enrollY, benchY, preElig
			if v.spouseTransition != nil {
				postEnrollY, err = inflatedMonthlyPremiumCents(v.spouseTransition.marketplace.MonthlyEnrollmentPremium.Cents(), v.spouseTransition.marketplace.AnnualPremiumInflationBps, y)
				if err != nil {
					return HealthcareBridgeResult{}, err
				}
				postBenchY, err = inflatedMonthlyPremiumCents(v.spouseTransition.marketplace.MonthlyBenchmarkPremium.Cents(), v.spouseTransition.marketplace.AnnualPremiumInflationBps, y)
				if err != nil {
					return HealthcareBridgeResult{}, err
				}
				postElig = v.spouseTransition.marketplace.Eligibility == "eligible_federal_coverage"
			}
			taxCents, err := specialist.FederalOrdinaryTax2026Cents(inc.ordinaryCents, v.filingStatus)
			if err != nil {
				return HealthcareBridgeResult{}, err
			}
			basis := "enacted_2026"
			if y > healthcareBridgeEnactedYear {
				basis = "frozen_2026_schedule"
			}
			schedules = append(schedules, yearSchedule{
				year:                 y,
				ruleBasis:            basis,
				ordinaryCents:        inc.ordinaryCents,
				additionalCents:      inc.additionalCents,
				magiCents:            magiCents,
				fplPercentWhole:      fplWhole,
				statRateBps:          statRatePtr,
				enrollMonthCents:     enrollY,
				benchMonthCents:      benchY,
				preEligible:          preElig,
				postEnrollMonthCents: postEnrollY,
				postBenchMonthCents:  postBenchY,
				postEligible:         postElig,
				federalTaxCents:      taxCents,
			})
		}
		schedules[idx].months = append(schedules[idx].months, m)
	}

	monthAcaQuote := func(ys yearSchedule, calMonth int) acaMonthQuote {
		if isPostTransition(ys.year, calMonth) {
			return acaMonthQuote{
				month:       calMonth,
				enrollCents: ys.postEnrollMonthCents,
				benchCents:  ys.postBenchMonthCents,
				eligible:    ys.postEligible,
			}
		}
		return acaMonthQuote{
			month:       calMonth,
			enrollCents: ys.enrollMonthCents,
			benchCents:  ys.benchMonthCents,
			eligible:    ys.preEligible,
		}
	}

	for i := range schedules {
		anyElig := false
		for _, m := range schedules[i].months {
			if monthAcaQuote(schedules[i], m).eligible {
				anyElig = true
				break
			}
		}
		if anyElig && schedules[i].statRateBps != nil {
			r := *schedules[i].statRateBps
			schedules[i].rateBps = &r
		}
		schedules[i].below100Inelig = anyElig && schedules[i].magiCents < fplCents
	}

	var warnings []HealthcareBridgeWarning

	// Top-level warning for partial calendar years.
	for _, ys := range schedules {
		if len(ys.months) < 12 {
			yr := ys.year
			warnings = append(warnings, HealthcareBridgeWarning{
				Code:    "partial_year_full_year_magi_and_tax",
				Year:    &yr,
				Message: fmt.Sprintf("Calendar year %d has %d bridge months; ACA MAGI eligibility and federal ordinary income tax are evaluated on full calendar-year income.", ys.year, len(ys.months)),
			})
		}
	}

	// Strategy evaluation helper.
	evalStrategy := func(kind string, cobraLimit int) (HealthcareBridgeStrategy, error) {
		strat := HealthcareBridgeStrategy{
			Kind:  kind,
			Years: make([]HealthcareBridgeYear, 0, len(schedules)),
		}
		if kind == "cobra_first" && v.cobra != nil && v.cobra.Months > v.bridgeMonths {
			warnings = append(warnings, HealthcareBridgeWarning{
				Code:     "cobra_truncated_at_medicare",
				Strategy: kind,
				Message:  fmt.Sprintf("COBRA duration (%d months) exceeds the %d-month pre-Medicare bridge and is truncated before %s; COBRA is not creditable active-employer coverage for Medicare Part B.", v.cobra.Months, v.bridgeMonths, req.MedicareStartMonth),
			})
		}

		// Map each bridge month index -> cobra or ACA.
		cobraMonthCents := int64(0)
		if v.cobra != nil {
			cobraMonthCents = v.cobra.MonthlyPremium.Cents()
		}
		cobraCentsForMonth := func(year, month int) int64 {
			if isPostTransition(year, month) && v.spouseTransition.cobraMonthlyCents != nil {
				return *v.spouseTransition.cobraMonthlyCents
			}
			return cobraMonthCents
		}
		cobraRemaining := cobraLimit

		// Track per-year credit and gross-premium per bridge month for cash flow.
		yearCreditByYear := make(map[int]int64, len(schedules))
		yearTaxByYear := make(map[int]int64, len(schedules))
		monthGrossPremium := make([]int64, 0, v.bridgeMonths)

		var totCobra, totAcaGross, totAcaCredit, totAcaNet, totTax int64
		for _, ys := range schedules {
			var cobraM, acaM int
			var cobraPrem, acaGross, acaBench int64
			var acaQuotes []acaMonthQuote
			anyAcaEligible := false
			for _, calMonth := range ys.months {
				if cobraRemaining > 0 {
					cobraM++
					cobraRemaining--
					cCents := cobraCentsForMonth(ys.year, calMonth)
					var err error
					if cobraPrem, err = hbAdd(cobraPrem, cCents); err != nil {
						return strat, err
					}
					monthGrossPremium = append(monthGrossPremium, cCents)
				} else {
					acaM++
					q := monthAcaQuote(ys, calMonth)
					if q.eligible {
						anyAcaEligible = true
					}
					var err error
					if acaGross, err = hbAdd(acaGross, q.enrollCents); err != nil {
						return strat, err
					}
					if acaBench, err = hbAdd(acaBench, q.benchCents); err != nil {
						return strat, err
					}
					acaQuotes = append(acaQuotes, q)
					monthGrossPremium = append(monthGrossPremium, q.enrollCents)
				}
			}
			if cobraM > 0 && acaM > 0 {
				yr := ys.year
				warnings = append(warnings, HealthcareBridgeWarning{
					Code:     "split_year_full_year_magi",
					Strategy: kind,
					Year:     &yr,
					Message:  fmt.Sprintf("Calendar year %d splits %d COBRA months and %d ACA months; under IRC §36B, full calendar-year MAGI governs ACA credit eligibility for the %d ACA months.", ys.year, cobraM, acaM, acaM),
				})
			}
			if acaM > 0 && anyAcaEligible && ys.magiCents < fplCents {
				yr := ys.year
				warnings = append(warnings, HealthcareBridgeWarning{
					Code:     "below_100_fpl_no_federal_credit",
					Strategy: kind,
					Year:     &yr,
					Message:  fmt.Sprintf("Calendar year %d MAGI (%s) is below 100%% FPL (%s); federal Premium Tax Credit is $0.00 (Medicaid/exception rules are excluded).", ys.year, USDFromCents(ys.magiCents), USDFromCents(fplCents)),
				})
			}

			acaCredit, err := computeAcaCreditMonthsCents(ys.magiCents, ys.statRateBps, acaQuotes)
			if err != nil {
				return strat, err
			}
			acaNet, err := hbSub(acaGross, acaCredit)
			if err != nil {
				return strat, err
			}
			totalNet, err := hbAdd(cobraPrem, acaNet)
			if err != nil {
				return strat, err
			}
			totalHealthTax, err := hbAdd(totalNet, ys.federalTaxCents)
			if err != nil {
				return strat, err
			}

			yearCreditByYear[ys.year] = acaCredit
			yearTaxByYear[ys.year] = ys.federalTaxCents

			strat.CobraMonths += cobraM
			strat.AcaMonths += acaM
			if totCobra, err = hbAdd(totCobra, cobraPrem); err != nil {
				return strat, err
			}
			if totAcaGross, err = hbAdd(totAcaGross, acaGross); err != nil {
				return strat, err
			}
			if totAcaCredit, err = hbAdd(totAcaCredit, acaCredit); err != nil {
				return strat, err
			}
			if totAcaNet, err = hbAdd(totAcaNet, acaNet); err != nil {
				return strat, err
			}
			if totTax, err = hbAdd(totTax, ys.federalTaxCents); err != nil {
				return strat, err
			}

			var rateCopy *int
			if ys.rateBps != nil {
				r := *ys.rateBps
				rateCopy = &r
			}
			strat.Years = append(strat.Years, HealthcareBridgeYear{
				Year:                    ys.year,
				RuleBasis:               ys.ruleBasis,
				BridgeMonths:            len(ys.months),
				CobraMonths:             cobraM,
				AcaMonths:               acaM,
				OrdinaryIncome:          USDFromCents(ys.ordinaryCents),
				AdditionalMagi:          USDFromCents(ys.additionalCents),
				Magi:                    USDFromCents(ys.magiCents),
				FederalPovertyLine:      USDFromCents(fplCents),
				FplPercentWhole:         ys.fplPercentWhole,
				ApplicablePercentageBps: rateCopy,
				CobraPremium:            USDFromCents(cobraPrem),
				AcaGrossPremium:         USDFromCents(acaGross),
				AcaBenchmarkPremium:     USDFromCents(acaBench),
				AcaFederalCredit:        USDFromCents(acaCredit),
				AcaNetPremium:           USDFromCents(acaNet),
				TotalNetPremium:         USDFromCents(totalNet),
				FederalIncomeTax:        USDFromCents(ys.federalTaxCents),
				TotalHealthcareAndTax:   USDFromCents(totalHealthTax),
			})
		}

		totGross, err := hbAdd(totCobra, totAcaGross)
		if err != nil {
			return strat, err
		}
		totNet, err := hbAdd(totCobra, totAcaNet)
		if err != nil {
			return strat, err
		}
		totAll, err := hbAdd(totNet, totTax)
		if err != nil {
			return strat, err
		}
		strat.TotalCobraPremium = USDFromCents(totCobra)
		strat.TotalAcaGrossPremium = USDFromCents(totAcaGross)
		strat.TotalAcaFederalCredit = USDFromCents(totAcaCredit)
		strat.TotalAcaNetPremium = USDFromCents(totAcaNet)
		strat.TotalGrossPremium = USDFromCents(totGross)
		strat.TotalNetPremium = USDFromCents(totNet)
		strat.TotalFederalIncomeTax = USDFromCents(totTax)
		strat.TotalHealthcareAndTax = USDFromCents(totAll)

		if v.cashFlow != nil {
			cash := v.cashFlow.OpeningCash.Cents()
			otherSpend := v.cashFlow.AnnualOtherSpending.Cents()
			var lowestCash int64
			var lowestMonth string
			for i := 0; i < v.bridgeMonths; i++ {
				y, m := advanceHealthcareBridgeMonth(v.startYear, v.startMonth, i)
				ys := schedules[yearIndex[y]]
				cashOrd := ys.ordinaryCents - sc.nonCashOrdinaryByYear[y]
				if cashOrd < 0 {
					cashOrd = 0
				}
				incMonth := specialist.InstallmentCents(cashOrd, m)
				spendMonth := specialist.InstallmentCents(otherSpend, m)
				var err error
				if cash, err = hbAdd(cash, incMonth); err != nil {
					return strat, err
				}
				if cash, err = hbSub(cash, spendMonth); err != nil {
					return strat, err
				}
				if cash, err = hbSub(cash, monthGrossPremium[i]); err != nil {
					return strat, err
				}
				if m == 12 {
					if cash, err = hbSub(cash, yearTaxByYear[y]); err != nil {
						return strat, err
					}
					if cash, err = hbAdd(cash, yearCreditByYear[y]); err != nil {
						return strat, err
					}
				}
				if i == 0 || cash < lowestCash {
					lowestCash = cash
					lowestMonth = fmt.Sprintf("%04d-%02d", y, m)
				}
			}
			var maxShortfall int64
			if lowestCash < 0 {
				maxShortfall = -lowestCash
			}
			var unsettledCredit, unsettledTax int64
			if v.lastBridgeMonth < 12 {
				unsettledCredit = yearCreditByYear[v.lastBridgeYear]
				unsettledTax = yearTaxByYear[v.lastBridgeYear]
			}
			strat.CashSummary = &HealthcareBridgeCashSummary{
				OpeningCash:                  v.cashFlow.OpeningCash,
				EndingCash:                   USDFromCents(cash),
				LowestCash:                   USDFromCents(lowestCash),
				LowestCashMonth:              lowestMonth,
				Sufficient:                   lowestCash >= 0,
				MaxShortfall:                 USDFromCents(maxShortfall),
				UnsettledFinalYearCredit:     USDFromCents(unsettledCredit),
				UnsettledFinalYearFederalTax: USDFromCents(unsettledTax),
			}
		}

		return strat, nil
	}

	acaStrat, err := evalStrategy("aca_immediate", 0)
	if err != nil {
		return HealthcareBridgeResult{}, err
	}
	strategies := []HealthcareBridgeStrategy{acaStrat}

	var comparison *HealthcareBridgeComparison
	if v.cobra != nil {
		cobraStrat, err := evalStrategy("cobra_first", v.cobra.Months)
		if err != nil {
			return HealthcareBridgeResult{}, err
		}
		strategies = append(strategies, cobraStrat)

		diff, err := hbSub(cobraStrat.TotalNetPremium.Cents(), acaStrat.TotalNetPremium.Cents())
		if err != nil {
			return HealthcareBridgeResult{}, err
		}
		lower := "tie"
		var savings int64
		if diff < 0 {
			lower = "cobra_first"
			savings = -diff
		} else if diff > 0 {
			lower = "aca_immediate"
			savings = diff
		}
		comparison = &HealthcareBridgeComparison{
			LowerNetPremiumStrategy: lower,
			NetPremiumSavings:       USDFromCents(savings),
			CobraFirstMinusAca:      USDFromCents(diff),
		}
	}

	// MAGI sensitivity on sensitivityYear using aca_immediate's ACA coverage window.
	sensYS := schedules[yearIndex[v.sensitivityYear]]
	sensQuotes := make([]acaMonthQuote, 0, len(sensYS.months))
	var sensAcaGross int64
	anySensEligible := false
	for _, m := range sensYS.months {
		q := monthAcaQuote(sensYS, m)
		if q.eligible {
			anySensEligible = true
		}
		var err error
		if sensAcaGross, err = hbAdd(sensAcaGross, q.enrollCents); err != nil {
			return HealthcareBridgeResult{}, err
		}
		sensQuotes = append(sensQuotes, q)
	}
	baseAcaCredit, err := computeAcaCreditMonthsCents(sensYS.magiCents, sensYS.statRateBps, sensQuotes)
	if err != nil {
		return HealthcareBridgeResult{}, err
	}
	baseAcaNet, err := hbSub(sensAcaGross, baseAcaCredit)
	if err != nil {
		return HealthcareBridgeResult{}, err
	}
	baseCombined, err := hbAdd(sensYS.federalTaxCents, baseAcaNet)
	if err != nil {
		return HealthcareBridgeResult{}, err
	}

	fplThresholds := make([]HealthcareBridgeFPLThreshold, 0, len(healthcareBridgeFPLThresholdPercents))
	for _, pct := range healthcareBridgeFPLThresholdPercents {
		threshCents := (fplCents * int64(pct)) / 100
		rateBps, _ := specialist.MarketplaceThresholdRateBps(pct)
		headroom, err := hbSub(threshCents, sensYS.magiCents)
		if err != nil {
			return HealthcareBridgeResult{}, err
		}
		status := "at_baseline"
		if threshCents > sensYS.magiCents {
			status = "above_baseline"
		} else if threshCents < sensYS.magiCents {
			status = "below_baseline"
		}
		fplThresholds = append(fplThresholds, HealthcareBridgeFPLThreshold{
			FplPercent:              pct,
			MagiThreshold:           USDFromCents(threshCents),
			ApplicablePercentageBps: rateBps,
			HeadroomFromBaseline:    USDFromCents(headroom),
			Status:                  status,
		})
	}

	fourFplCents, err := hbMul(fplCents, 4)
	if err != nil {
		return HealthcareBridgeResult{}, err
	}

	var cliffSummary *HealthcareBridgeCliff
	if anySensEligible {
		cliffRateBps, _ := specialist.MarketplaceThresholdRateBps(400)
		cliffCredit, err := computeAcaCreditMonthsCents(fourFplCents, &cliffRateBps, sensQuotes)
		if err != nil {
			return HealthcareBridgeResult{}, err
		}
		netAtCliff, err := hbSub(sensAcaGross, cliffCredit)
		if err != nil {
			return HealthcareBridgeResult{}, err
		}
		headroom, err := hbSub(fourFplCents, sensYS.magiCents)
		if err != nil {
			return HealthcareBridgeResult{}, err
		}
		cliffSummary = &HealthcareBridgeCliff{
			ThresholdMagi:        USDFromCents(fourFplCents),
			HeadroomFromBaseline: USDFromCents(headroom),
			NetPremiumAtCliff:    USDFromCents(netAtCliff),
			NetPremiumOverCliff:  USDFromCents(sensAcaGross),
			CliffSubsidyLoss:     USDFromCents(cliffCredit),
		}
	}

	points := make([]HealthcareBridgeSensitivityPoint, 0, len(v.magiDeltaCents))
	for _, deltaCents := range v.magiDeltaCents {
		ptOrd, err := hbAdd(sensYS.ordinaryCents, deltaCents)
		if err != nil {
			return HealthcareBridgeResult{}, err
		}
		ptMagi, err := hbAdd(sensYS.magiCents, deltaCents)
		if err != nil {
			return HealthcareBridgeResult{}, err
		}
		ptWhole, ptRate, ptEligible := specialist.MarketplaceContributionRateBps(ptMagi, fplCents)
		var ptStatRatePtr *int
		if ptEligible {
			r := ptRate
			ptStatRatePtr = &r
		}
		var ptRatePtr *int
		if anySensEligible && ptEligible {
			r := ptRate
			ptRatePtr = &r
		}
		ptTax, err := specialist.FederalOrdinaryTax2026Cents(ptOrd, v.filingStatus)
		if err != nil {
			return HealthcareBridgeResult{}, err
		}
		ptCredit, err := computeAcaCreditMonthsCents(ptMagi, ptStatRatePtr, sensQuotes)
		if err != nil {
			return HealthcareBridgeResult{}, err
		}
		ptNet, err := hbSub(sensAcaGross, ptCredit)
		if err != nil {
			return HealthcareBridgeResult{}, err
		}
		dTax, err := hbSub(ptTax, sensYS.federalTaxCents)
		if err != nil {
			return HealthcareBridgeResult{}, err
		}
		dNet, err := hbSub(ptNet, baseAcaNet)
		if err != nil {
			return HealthcareBridgeResult{}, err
		}
		dTotal, err := hbAdd(dTax, dNet)
		if err != nil {
			return HealthcareBridgeResult{}, err
		}

		taxBps, err := marginalRateBps(dTax, deltaCents)
		if err != nil {
			return HealthcareBridgeResult{}, err
		}
		acaBps, err := marginalRateBps(dNet, deltaCents)
		if err != nil {
			return HealthcareBridgeResult{}, err
		}
		combBps, err := marginalRateBps(dTotal, deltaCents)
		if err != nil {
			return HealthcareBridgeResult{}, err
		}

		cross100 := anySensEligible &&
			((sensYS.magiCents < fplCents && ptMagi >= fplCents) || (sensYS.magiCents >= fplCents && ptMagi < fplCents))
		cross400 := anySensEligible &&
			((sensYS.magiCents <= fourFplCents && ptMagi > fourFplCents) || (sensYS.magiCents > fourFplCents && ptMagi <= fourFplCents))

		points = append(points, HealthcareBridgeSensitivityPoint{
			DeltaMagi:                 USDFromCents(deltaCents),
			OrdinaryIncome:            USDFromCents(ptOrd),
			Magi:                      USDFromCents(ptMagi),
			FplPercentWhole:           ptWhole,
			ApplicablePercentageBps:   ptRatePtr,
			FederalIncomeTax:          USDFromCents(ptTax),
			AcaFederalCredit:          USDFromCents(ptCredit),
			AcaNetPremium:             USDFromCents(ptNet),
			DeltaFederalIncomeTax:     USDFromCents(dTax),
			DeltaAcaNetPremium:        USDFromCents(dNet),
			DeltaTotalCost:            USDFromCents(dTotal),
			MarginalFederalTaxRateBps: taxBps,
			MarginalAcaSurtaxRateBps:  acaBps,
			MarginalCombinedRateBps:   combBps,
			Crosses100FplFloor:        cross100,
			Crosses400FplCliff:        cross400,
			Below100FplIneligible:     ptMagi < fplCents,
		})
	}

	if warnings == nil {
		warnings = []HealthcareBridgeWarning{}
	}

	baseResult.Status = "complete"
	baseResult.Warnings = warnings
	baseResult.Strategies = strategies
	baseResult.Comparison = comparison
	baseResult.MagiSensitivity = &HealthcareBridgeSensitivity{
		Year:                     sensYS.year,
		RuleBasis:                sensYS.ruleBasis,
		IncomeCharacter:          "ordinary",
		AcaCoveredMonths:         len(sensYS.months),
		FederalPovertyLine:       USDFromCents(fplCents),
		BaselineOrdinaryIncome:   USDFromCents(sensYS.ordinaryCents),
		BaselineMagi:             USDFromCents(sensYS.magiCents),
		BaselineFederalIncomeTax: USDFromCents(sensYS.federalTaxCents),
		BaselineAcaFederalCredit: USDFromCents(baseAcaCredit),
		BaselineAcaNetPremium:    USDFromCents(baseAcaNet),
		BaselineCombinedCost:     USDFromCents(baseCombined),
		FplThresholds:            fplThresholds,
		Cliff400Fpl:              cliffSummary,
		Points:                   points,
	}
	return baseResult, nil
}

func computeAcaCreditMonthsCents(magiCents int64, rateBps *int, quotes []acaMonthQuote) (int64, error) {
	if rateBps == nil || len(quotes) == 0 {
		return 0, nil
	}
	annualReq := specialist.AnnualRequiredContributionCents(magiCents, *rateBps)
	var total int64
	for _, q := range quotes {
		if !q.eligible {
			continue
		}
		contrib := specialist.InstallmentCents(annualReq, q.month)
		credit := q.benchCents - contrib
		if credit < 0 {
			credit = 0
		}
		if credit > q.enrollCents {
			credit = q.enrollCents
		}
		var err error
		total, err = hbAdd(total, credit)
		if err != nil {
			return 0, err
		}
	}
	return total, nil
}

func inflatedMonthlyPremiumCents(baseCents int64, inflationBps, year int) (int64, error) {
	return specialist.InflatedMonthlyPremiumCents(baseCents, inflationBps, year)
}

func marginalRateBps(deltaCostCents, deltaMagiCents int64) (int64, error) {
	num := new(big.Int).Mul(big.NewInt(10000), big.NewInt(deltaCostCents))
	return roundDivHalfAwayBig(num, big.NewInt(deltaMagiCents))
}

func roundDivHalfAwayBig(num, den *big.Int) (int64, error) {
	if den.Sign() == 0 {
		return 0, errors.New("division by zero")
	}
	neg := (num.Sign() < 0) != (den.Sign() < 0)
	absNum := new(big.Int).Abs(num)
	absDen := new(big.Int).Abs(den)
	q, r := new(big.Int).QuoRem(absNum, absDen, new(big.Int))
	twiceR := new(big.Int).Mul(r, big.NewInt(2))
	if twiceR.Cmp(absDen) >= 0 {
		q.Add(q, big.NewInt(1))
	}
	if neg {
		q.Neg(q)
	}
	if !q.IsInt64() {
		return 0, errors.New("healthcare bridge calculation overflowed int64")
	}
	return q.Int64(), nil
}

func parseHealthcareBridgeMonth(s string) (int, int, bool) {
	if len(s) != 7 || s[4] != '-' {
		return 0, 0, false
	}
	for _, i := range []int{0, 1, 2, 3, 5, 6} {
		if s[i] < '0' || s[i] > '9' {
			return 0, 0, false
		}
	}
	y, err1 := strconv.Atoi(s[0:4])
	m, err2 := strconv.Atoi(s[5:7])
	if err1 != nil || err2 != nil || y < healthcareBridgeMinYear || y > healthcareBridgeMaxYear || m < 1 || m > 12 {
		return 0, 0, false
	}
	return y, m, true
}

func nextHealthcareBridgeMonth(year, month int) string {
	y, m := advanceHealthcareBridgeMonth(year, month, 1)
	return fmt.Sprintf("%04d-%02d", y, m)
}

func advanceHealthcareBridgeMonth(year, month, offset int) (int, int) {
	total := (year * 12) + (month - 1) + offset
	return total / 12, (total % 12) + 1
}

func hbAdd(a, b int64) (int64, error) {
	if (b > 0 && a > math.MaxInt64-b) || (b < 0 && a < math.MinInt64-b) {
		return 0, errors.New("healthcare bridge cent addition overflow")
	}
	return a + b, nil
}

func hbSub(a, b int64) (int64, error) {
	if (b < 0 && a > math.MaxInt64+b) || (b > 0 && a < math.MinInt64+b) {
		return 0, errors.New("healthcare bridge cent subtraction overflow")
	}
	return a - b, nil
}

func hbMul(a, b int64) (int64, error) {
	p := new(big.Int).Mul(big.NewInt(a), big.NewInt(b))
	if !p.IsInt64() {
		return 0, errors.New("healthcare bridge cent multiplication overflow")
	}
	return p.Int64(), nil
}
