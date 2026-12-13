package planning

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/big"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/specialist"
	"github.com/KameronKales/planfi-cli/internal/storage"
)

const (
	education529MaxYears              = 50
	education529MinRolloverYears      = 1
	education529MaxRolloverYears      = 10
	education529MinRateBps            = -10000
	education529MaxRateBps            = 10000
	education529AdditionalTaxRateBps  = 1000 // 10% federal additional tax (IRC §529(c)(6) / §530(d)(4))
	education529SupportedDecisionYear = 2026
)

// Education529ComparisonRequest projects single-account 529 education funding
// across an annual expense schedule and compares a SECURE 2.0 direct Roth IRA
// rollover (single-date or multi-year schedule) against a full non-qualified
// cash liquidation, with optional hybrid rollover+liquidation and IRC §529(c)(6)
// scholarship 10% penalty waiver.
type Education529ComparisonRequest struct {
	AccountID                          string                     `json:"accountId,omitempty"`
	AsOf                               string                     `json:"asOf,omitempty"`
	OpeningBalance                     *USD                       `json:"openingBalance,omitempty"`
	OpeningBasis                       *USD                       `json:"openingBasis,omitempty"`
	AnnualReturnBps                    *int                       `json:"annualReturnBps,omitempty"`
	TuitionInflationBps                *int                       `json:"tuitionInflationBps,omitempty"`
	PriorLifetimeStudentLoanRepayments *USD                       `json:"priorLifetimeStudentLoanRepayments,omitempty"`
	Years                              []Education529YearInput    `json:"years"`
	OrdinaryFederalRateBps             *int                       `json:"ordinaryFederalRateBps,omitempty"`
	LiquidationPenaltyWaiverAmount     *USD                       `json:"liquidationPenaltyWaiverAmount,omitempty"`
	HybridLiquidation                  bool                       `json:"hybridLiquidation,omitempty"`
	Rollover                           *Education529RolloverInput `json:"rollover,omitempty"`
	RequiredTreatments                 []string                   `json:"requiredTreatments,omitempty"`
}

// UnmarshalJSON strictly decodes the request object, rejecting unknown fields,
// duplicate keys, nulls, missing required fields, and explicitly blank
// accountId or asOf values with RFC 6901 pointers.
func (r *Education529ComparisonRequest) UnmarshalJSON(raw []byte) error {
	var wire struct {
		AccountID                          *string                    `json:"accountId,omitempty"`
		AsOf                               *string                    `json:"asOf,omitempty"`
		OpeningBalance                     *USD                       `json:"openingBalance,omitempty"`
		OpeningBasis                       *USD                       `json:"openingBasis,omitempty"`
		AnnualReturnBps                    *int                       `json:"annualReturnBps,omitempty"`
		TuitionInflationBps                *int                       `json:"tuitionInflationBps,omitempty"`
		PriorLifetimeStudentLoanRepayments *USD                       `json:"priorLifetimeStudentLoanRepayments,omitempty"`
		Years                              []Education529YearInput    `json:"years"`
		OrdinaryFederalRateBps             *int                       `json:"ordinaryFederalRateBps,omitempty"`
		LiquidationPenaltyWaiverAmount     *USD                       `json:"liquidationPenaltyWaiverAmount,omitempty"`
		HybridLiquidation                  bool                       `json:"hybridLiquidation,omitempty"`
		Rollover                           *Education529RolloverInput `json:"rollover,omitempty"`
		RequiredTreatments                 []string                   `json:"requiredTreatments,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	accountID := ""
	if wire.AccountID != nil {
		if !inventoryLabel(*wire.AccountID) {
			return contractjson.At("accountId", errors.New("supply a nonempty accountId without surrounding whitespace or control characters"))
		}
		accountID = *wire.AccountID
	}
	asOf := ""
	if wire.AsOf != nil {
		if strings.TrimSpace(*wire.AsOf) == "" {
			return contractjson.At("asOf", errors.New("asOf must be a valid YYYY-MM-DD date"))
		}
		asOf = *wire.AsOf
	}
	*r = Education529ComparisonRequest{
		AccountID:                          accountID,
		AsOf:                               asOf,
		OpeningBalance:                     wire.OpeningBalance,
		OpeningBasis:                       wire.OpeningBasis,
		AnnualReturnBps:                    wire.AnnualReturnBps,
		TuitionInflationBps:                wire.TuitionInflationBps,
		PriorLifetimeStudentLoanRepayments: wire.PriorLifetimeStudentLoanRepayments,
		Years:                              wire.Years,
		OrdinaryFederalRateBps:             wire.OrdinaryFederalRateBps,
		LiquidationPenaltyWaiverAmount:     wire.LiquidationPenaltyWaiverAmount,
		HybridLiquidation:                  wire.HybridLiquidation,
		Rollover:                           wire.Rollover,
		RequiredTreatments:                 wire.RequiredTreatments,
	}
	return nil
}

// Education529YearInput specifies one annual step of nominal 529 contribution,
// higher-education qualified expense stated in asOf-date prices, optional K-12
// expense stated in asOf-date prices (subject to the IRC §529(c)(7) annual cap),
// and optional nominal student-loan repayment (subject to the IRC §529(c)(9)
// $10,000 per-beneficiary lifetime cap).
type Education529YearInput struct {
	Contribution                 USD  `json:"contribution"`
	QualifiedExpenseAtAsOfPrices USD  `json:"qualifiedExpenseAtAsOfPrices"`
	K12ExpenseAtAsOfPrices       *USD `json:"k12ExpenseAtAsOfPrices,omitempty"`
	StudentLoanRepayment         *USD `json:"studentLoanRepayment,omitempty"`
}

// UnmarshalJSON strictly decodes one schedule entry.
func (y *Education529YearInput) UnmarshalJSON(raw []byte) error {
	type wire Education529YearInput
	return contractjson.Object(raw, (*wire)(y))
}

// Education529RolloverInput supplies beneficiary and provider-confirmed
// evidence for a single-date or multi-year SECURE 2.0 529-to-Roth IRA transfer
// under IRC §529(c)(3)(E).
type Education529RolloverInput struct {
	AccountOpenedOn                  string `json:"accountOpenedOn,omitempty"`
	SameBeneficiarySinceOpening      *bool  `json:"sameBeneficiarySinceOpening,omitempty"`
	BeneficiaryAgeAtYearEnd          *int   `json:"beneficiaryAgeAtYearEnd,omitempty"`
	SeasonedBalance                  *USD   `json:"seasonedBalance,omitempty"`
	BeneficiaryCompensation          *USD   `json:"beneficiaryCompensation,omitempty"`
	TraditionalContributionsThisYear *USD   `json:"traditionalContributionsThisYear,omitempty"`
	RothContributionsThisYear        *USD   `json:"rothContributionsThisYear,omitempty"`
	PriorRolloversThisYear           *USD   `json:"priorRolloversThisYear,omitempty"`
	PriorLifetimeRollovers           *USD   `json:"priorLifetimeRollovers,omitempty"`
	ScheduleYears                    *int   `json:"scheduleYears,omitempty"`
}

// UnmarshalJSON strictly decodes rollover evidence while distinguishing an
// explicitly blank accountOpenedOn from an omitted field.
func (r *Education529RolloverInput) UnmarshalJSON(raw []byte) error {
	var wire struct {
		AccountOpenedOn                  *string `json:"accountOpenedOn,omitempty"`
		SameBeneficiarySinceOpening      *bool   `json:"sameBeneficiarySinceOpening,omitempty"`
		BeneficiaryAgeAtYearEnd          *int    `json:"beneficiaryAgeAtYearEnd,omitempty"`
		SeasonedBalance                  *USD    `json:"seasonedBalance,omitempty"`
		BeneficiaryCompensation          *USD    `json:"beneficiaryCompensation,omitempty"`
		TraditionalContributionsThisYear *USD    `json:"traditionalContributionsThisYear,omitempty"`
		RothContributionsThisYear        *USD    `json:"rothContributionsThisYear,omitempty"`
		PriorRolloversThisYear           *USD    `json:"priorRolloversThisYear,omitempty"`
		PriorLifetimeRollovers           *USD    `json:"priorLifetimeRollovers,omitempty"`
		ScheduleYears                    *int    `json:"scheduleYears,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	openedOn := ""
	if wire.AccountOpenedOn != nil {
		if strings.TrimSpace(*wire.AccountOpenedOn) == "" {
			return contractjson.At("accountOpenedOn", errors.New("accountOpenedOn must be a valid YYYY-MM-DD date"))
		}
		openedOn = *wire.AccountOpenedOn
	}
	*r = Education529RolloverInput{
		AccountOpenedOn:                  openedOn,
		SameBeneficiarySinceOpening:      wire.SameBeneficiarySinceOpening,
		BeneficiaryAgeAtYearEnd:          wire.BeneficiaryAgeAtYearEnd,
		SeasonedBalance:                  wire.SeasonedBalance,
		BeneficiaryCompensation:          wire.BeneficiaryCompensation,
		TraditionalContributionsThisYear: wire.TraditionalContributionsThisYear,
		RothContributionsThisYear:        wire.RothContributionsThisYear,
		PriorRolloversThisYear:           wire.PriorRolloversThisYear,
		PriorLifetimeRollovers:           wire.PriorLifetimeRollovers,
		ScheduleYears:                    wire.ScheduleYears,
	}
	return nil
}

// Education529AccountSource identifies the saved household 529 account and how
// each opening field was resolved. Omitted for standalone inline requests.
type Education529AccountSource struct {
	AccountID                    string   `json:"accountId"`
	Revision                     Revision `json:"revision"`
	AsOf                         string   `json:"asOf"`
	StatementAsOf                string   `json:"statementAsOf,omitempty"`
	BalanceSource                string   `json:"balanceSource"`  // "account" | "override"
	BasisSource                  string   `json:"basisSource"`    // "statement" | "ledger" | "override" | "unknown"
	OpenedOnSource               string   `json:"openedOnSource"` // "account" | "override" | "unknown"
	BasisAnchorDate              string   `json:"basisAnchorDate,omitempty"`
	Beneficiary                  string   `json:"beneficiary,omitempty"`
	SiblingBeneficiaryAccountIDs []string `json:"siblingBeneficiaryAccountIds,omitempty"`
	SharedBeneficiaryWarning     string   `json:"sharedBeneficiaryWarning,omitempty"`
}

// Education529ComparisonResult reports the chronological single-account 529
// funding ledger alongside the Roth rollover, full non-qualified liquidation,
// and optional hybrid rollover+liquidation alternatives for the leftover balance.
type Education529ComparisonResult struct {
	Status            string                               `json:"status"`
	DecisionDate      string                               `json:"decisionDate"`
	DecisionYear      int                                  `json:"decisionYear"`
	RulesVersion      string                               `json:"rulesVersion"`
	Account           *Education529AccountSource           `json:"account,omitempty"`
	Issues            []Education529Issue                  `json:"issues"`
	Exclusions        []string                             `json:"exclusions"`
	Rows              []Education529YearRow                `json:"rows"`
	TotalExpense      USD                                  `json:"totalExpense"`
	TotalFunded       USD                                  `json:"totalFunded"`
	TotalShortfall    USD                                  `json:"totalShortfall"`
	CapSummary        *Education529CapSummary              `json:"capSummary,omitempty"`
	LeftoverBalance   USD                                  `json:"leftoverBalance"`
	LeftoverBasis     Balance                              `json:"leftoverBasis"`
	LeftoverEarnings  Balance                              `json:"leftoverEarnings"`
	Rollover          Education529RolloverResult           `json:"rollover"`
	Liquidation       Education529LiquidationResult        `json:"liquidation"`
	HybridLiquidation *Education529HybridLiquidationResult `json:"hybridLiquidation,omitempty"`
}

// Education529CapSummary aggregates statutory K-12 annual cap (IRC §529(c)(7))
// and $10,000 per-beneficiary lifetime student-loan repayment cap (IRC §529(c)(9))
// tracking across the funding ledger. Omitted when no K-12 or student-loan inputs
// are supplied.
type Education529CapSummary struct {
	TotalK12Expense            USD `json:"totalK12Expense"`
	TotalK12Qualified          USD `json:"totalK12Qualified"`
	TotalK12Excess             USD `json:"totalK12Excess"`
	TotalStudentLoanExpense    USD `json:"totalStudentLoanExpense"`
	TotalStudentLoanQualified  USD `json:"totalStudentLoanQualified"`
	TotalStudentLoanExcess     USD `json:"totalStudentLoanExcess"`
	TotalNonQualifiedExcess    USD `json:"totalNonQualifiedExcess"`
	PriorStudentLoanRepayments USD `json:"priorStudentLoanRepayments"`
	RemainingStudentLoanCap    USD `json:"remainingStudentLoanCap"`
}

// Education529Issue locates a missing evidence field, unsupported tax year,
// requested excluded treatment, or beneficiary change affecting completeness.
type Education529Issue struct {
	Code    string `json:"code"`
	Pointer string `json:"pointer"`
	Message string `json:"message"`
}

// Education529YearRow records one completed annual step on the anniversary of asOf.
type Education529YearRow struct {
	Date                    string  `json:"date"`
	OpeningBalance          USD     `json:"openingBalance"`
	Growth                  USD     `json:"growth"`
	Contribution            USD     `json:"contribution"`
	Expense                 USD     `json:"expense"`
	Funded                  USD     `json:"funded"`
	Shortfall               USD     `json:"shortfall"`
	K12AnnualCap            *USD    `json:"k12AnnualCap,omitempty"`
	K12Expense              *USD    `json:"k12Expense,omitempty"`
	K12Qualified            *USD    `json:"k12Qualified,omitempty"`
	K12Excess               *USD    `json:"k12Excess,omitempty"`
	StudentLoanExpense      *USD    `json:"studentLoanExpense,omitempty"`
	StudentLoanQualified    *USD    `json:"studentLoanQualified,omitempty"`
	StudentLoanExcess       *USD    `json:"studentLoanExcess,omitempty"`
	RemainingStudentLoanCap *USD    `json:"remainingStudentLoanCap,omitempty"`
	ClosingBalance          USD     `json:"closingBalance"`
	ClosingBasis            Balance `json:"closingBasis"`
}

// Education529RolloverScheduleRow records one annual SECURE 2.0 529-to-Roth
// IRA transfer slot in a multi-year rollover schedule.
type Education529RolloverScheduleRow struct {
	Date                  string  `json:"date"`
	TaxYear               int     `json:"taxYear"`
	LimitBasis            string  `json:"limitBasis"` // "statutory" | "projected_flat"
	AnnualLimit           Balance `json:"annualLimit"`
	Transferable          USD     `json:"transferable"`
	CumulativeTransferred USD     `json:"cumulativeTransferred"`
	RemainingLifetimeCap  Balance `json:"remainingLifetimeCap"`
	Remaining529          USD     `json:"remaining529"`
}

// Education529RolloverResult reports the direct trustee-to-trustee SECURE 2.0
// 529-to-Roth IRA transfer ceiling (single-date or multi-year schedule) and
// the balance remaining in the 529.
type Education529RolloverResult struct {
	Status       string                            `json:"status"`
	Transferable Balance                           `json:"transferable"`
	Retained529  Balance                           `json:"retained529"`
	Schedule     []Education529RolloverScheduleRow `json:"schedule,omitempty"`
}

// Education529LiquidationResult reports a full non-qualified 529 cash-out on
// the decision date, applying any optional IRC §529(c)(6) scholarship penalty
// waiver to proportional earnings while retaining ordinary federal income tax
// on all earnings.
type Education529LiquidationResult struct {
	Status                string   `json:"status"`
	Gross                 USD      `json:"gross"`
	TaxableEarnings       Balance  `json:"taxableEarnings"`
	PenaltyWaiverApplied  *USD     `json:"penaltyWaiverApplied,omitempty"`
	PenaltyWaivedEarnings *Balance `json:"penaltyWaivedEarnings,omitempty"`
	OrdinaryFederalTax    Balance  `json:"ordinaryFederalTax"`
	AdditionalFederalTax  Balance  `json:"additionalFederalTax"`
	NetCash               Balance  `json:"netCash"`
}

// Education529HybridLiquidationResult reports the combined outcome of executing
// the SECURE 2.0 Roth IRA rollover (single-date or multi-year schedule) and
// taking a non-qualified liquidation of the unrollable 529 remainder.
type Education529HybridLiquidationResult struct {
	Status                string   `json:"status"`
	RolloverTransferred   Balance  `json:"rolloverTransferred"`
	Gross                 Balance  `json:"gross"`
	TaxableEarnings       Balance  `json:"taxableEarnings"`
	PenaltyWaiverApplied  *Balance `json:"penaltyWaiverApplied,omitempty"`
	PenaltyWaivedEarnings *Balance `json:"penaltyWaivedEarnings,omitempty"`
	OrdinaryFederalTax    Balance  `json:"ordinaryFederalTax"`
	AdditionalFederalTax  Balance  `json:"additionalFederalTax"`
	NetCash               Balance  `json:"netCash"`
	TotalAfterTaxValue    Balance  `json:"totalAfterTaxValue"`
}

var education529Exclusions = []string{
	"state_tax_recapture",
	"state_penalty",
	"niit",
	"additional_tax_exception",
	"beneficiary_change",
}

var education529ExclusionMessages = map[string]string{
	"state_tax_recapture":      "State income tax deduction or credit recapture is excluded from compare-529-funding.",
	"state_penalty":            "State non-qualified withdrawal penalties and state income taxes are excluded from compare-529-funding.",
	"niit":                     "Net Investment Income Tax (3.8% NIIT) is excluded from compare-529-funding.",
	"additional_tax_exception": "General federal 10% additional-tax exceptions (such as disability, death, or academy eligibility determination beyond an explicit liquidationPenaltyWaiverAmount) are excluded from compare-529-funding.",
	"beneficiary_change":       "IRS guidance on whether a beneficiary change resets the 15-year 529-to-Roth clock is unfinalized and excluded from compare-529-funding.",
}

// Compare529Funding projects a single-account 529 funding ledger and compares
// a SECURE 2.0 529-to-Roth IRA rollover against a full non-qualified
// liquidation on the decision date without reading or writing household state.
func Compare529Funding(ctx context.Context, req Education529ComparisonRequest) (Education529ComparisonResult, error) {
	var empty Education529ComparisonResult
	if err := ctx.Err(); err != nil {
		return empty, err
	}
	if req.AccountID != "" {
		return empty, contractjson.At("accountId", errors.New("saved accountId requires a Household; use (*Household).Compare529Funding"))
	}

	asOf, err := parseStrictISODate(req.AsOf)
	if err != nil {
		return empty, contractjson.At("asOf", err)
	}
	if req.OpeningBalance == nil {
		return empty, contractjson.At("openingBalance", errors.New("openingBalance is required"))
	}
	if req.OpeningBalance.Cents() < 0 {
		return empty, contractjson.At("openingBalance", errors.New("openingBalance must be nonnegative"))
	}
	if req.OpeningBasis != nil && req.OpeningBasis.Cents() < 0 {
		return empty, contractjson.At("openingBasis", errors.New("openingBasis must be nonnegative"))
	}
	if len(req.Years) > education529MaxYears {
		return empty, contractjson.At("years", fmt.Errorf("supply at most %d projection years", education529MaxYears))
	}
	if len(req.Years) > 0 {
		if req.AnnualReturnBps == nil {
			return empty, contractjson.At("annualReturnBps", errors.New("annualReturnBps is required when years is nonempty"))
		}
		if req.TuitionInflationBps == nil {
			return empty, contractjson.At("tuitionInflationBps", errors.New("tuitionInflationBps is required when years is nonempty"))
		}
	}
	if req.AnnualReturnBps != nil && (*req.AnnualReturnBps < education529MinRateBps || *req.AnnualReturnBps > education529MaxRateBps) {
		return empty, contractjson.At("annualReturnBps", fmt.Errorf("annualReturnBps must be between %d and %d", education529MinRateBps, education529MaxRateBps))
	}
	if req.TuitionInflationBps != nil && (*req.TuitionInflationBps < education529MinRateBps || *req.TuitionInflationBps > education529MaxRateBps) {
		return empty, contractjson.At("tuitionInflationBps", fmt.Errorf("tuitionInflationBps must be between %d and %d", education529MinRateBps, education529MaxRateBps))
	}
	if req.OrdinaryFederalRateBps != nil && (*req.OrdinaryFederalRateBps < 0 || *req.OrdinaryFederalRateBps > education529MaxRateBps) {
		return empty, contractjson.At("ordinaryFederalRateBps", fmt.Errorf("ordinaryFederalRateBps must be between 0 and %d", education529MaxRateBps))
	}
	if req.LiquidationPenaltyWaiverAmount != nil && req.LiquidationPenaltyWaiverAmount.Cents() < 0 {
		return empty, contractjson.At("liquidationPenaltyWaiverAmount", errors.New("liquidationPenaltyWaiverAmount must be nonnegative"))
	}
	var priorStudentLoanCents int64
	if req.PriorLifetimeStudentLoanRepayments != nil {
		priorStudentLoanCents = req.PriorLifetimeStudentLoanRepayments.Cents()
		if priorStudentLoanCents < 0 {
			return empty, contractjson.At("priorLifetimeStudentLoanRepayments", errors.New("priorLifetimeStudentLoanRepayments must be nonnegative"))
		}
		if priorStudentLoanCents > specialist.Education529StudentLoanLifetimeCapCents {
			return empty, contractjson.At("priorLifetimeStudentLoanRepayments", errors.New("priorLifetimeStudentLoanRepayments cannot exceed $10,000.00"))
		}
	}
	for i, y := range req.Years {
		if y.Contribution.Cents() < 0 {
			return empty, contractjson.At("years", contractjson.At(strconv.Itoa(i), contractjson.At("contribution", errors.New("contribution must be nonnegative"))))
		}
		if y.QualifiedExpenseAtAsOfPrices.Cents() < 0 {
			return empty, contractjson.At("years", contractjson.At(strconv.Itoa(i), contractjson.At("qualifiedExpenseAtAsOfPrices", errors.New("qualifiedExpenseAtAsOfPrices must be nonnegative"))))
		}
		if y.K12ExpenseAtAsOfPrices != nil && y.K12ExpenseAtAsOfPrices.Cents() < 0 {
			return empty, contractjson.At("years", contractjson.At(strconv.Itoa(i), contractjson.At("k12ExpenseAtAsOfPrices", errors.New("k12ExpenseAtAsOfPrices must be nonnegative"))))
		}
		if y.StudentLoanRepayment != nil && y.StudentLoanRepayment.Cents() < 0 {
			return empty, contractjson.At("years", contractjson.At(strconv.Itoa(i), contractjson.At("studentLoanRepayment", errors.New("studentLoanRepayment must be nonnegative"))))
		}
	}
	requiredSet := map[string]bool{}
	for i, treatment := range req.RequiredTreatments {
		if _, ok := education529ExclusionMessages[treatment]; !ok {
			return empty, contractjson.At("requiredTreatments", contractjson.At(strconv.Itoa(i), fmt.Errorf("unknown required treatment %q", treatment)))
		}
		requiredSet[treatment] = true
	}

	// Validate static rollover input constraints before running the ledger.
	var openedOn time.Time
	hasOpenedOn := false
	if req.Rollover != nil {
		r := req.Rollover
		if r.AccountOpenedOn != "" {
			parsed, err := parseStrictISODate(r.AccountOpenedOn)
			if err != nil {
				return empty, contractjson.At("rollover", contractjson.At("accountOpenedOn", err))
			}
			if parsed.After(asOf) {
				return empty, contractjson.At("rollover", contractjson.At("accountOpenedOn", errors.New("accountOpenedOn cannot be after asOf")))
			}
			openedOn = parsed
			hasOpenedOn = true
		}
		if r.BeneficiaryAgeAtYearEnd != nil && *r.BeneficiaryAgeAtYearEnd < 0 {
			return empty, contractjson.At("rollover", contractjson.At("beneficiaryAgeAtYearEnd", errors.New("beneficiaryAgeAtYearEnd must be nonnegative")))
		}
		if r.ScheduleYears != nil {
			if *r.ScheduleYears < education529MinRolloverYears || *r.ScheduleYears > education529MaxRolloverYears {
				return empty, contractjson.At("rollover", contractjson.At("scheduleYears", fmt.Errorf("scheduleYears must be between %d and %d", education529MinRolloverYears, education529MaxRolloverYears)))
			}
			if r.BeneficiaryAgeAtYearEnd != nil && *r.BeneficiaryAgeAtYearEnd > math.MaxInt-*r.ScheduleYears {
				return empty, contractjson.At("rollover", contractjson.At("beneficiaryAgeAtYearEnd", errors.New("arithmetic overflow")))
			}
		}
		for _, f := range []struct {
			name string
			val  *USD
		}{
			{"seasonedBalance", r.SeasonedBalance},
			{"beneficiaryCompensation", r.BeneficiaryCompensation},
			{"traditionalContributionsThisYear", r.TraditionalContributionsThisYear},
			{"rothContributionsThisYear", r.RothContributionsThisYear},
			{"priorRolloversThisYear", r.PriorRolloversThisYear},
			{"priorLifetimeRollovers", r.PriorLifetimeRollovers},
		} {
			if f.val != nil && f.val.Cents() < 0 {
				return empty, contractjson.At("rollover", contractjson.At(f.name, fmt.Errorf("%s must be nonnegative", f.name)))
			}
		}
		if r.PriorLifetimeRollovers != nil && r.PriorLifetimeRollovers.Cents() > specialist.Rollover529LifetimeCapCents {
			return empty, contractjson.At("rollover", contractjson.At("priorLifetimeRollovers", errors.New("priorLifetimeRollovers cannot exceed $35,000.00")))
		}
		if r.PriorRolloversThisYear != nil {
			if r.PriorRolloversThisYear.Cents() > specialist.Rollover529LifetimeCapCents {
				return empty, contractjson.At("rollover", contractjson.At("priorRolloversThisYear", errors.New("priorRolloversThisYear cannot exceed $35,000.00")))
			}
			if r.PriorLifetimeRollovers != nil && r.PriorRolloversThisYear.Cents() > r.PriorLifetimeRollovers.Cents() {
				return empty, contractjson.At("rollover", contractjson.At("priorRolloversThisYear", errors.New("priorRolloversThisYear cannot exceed priorLifetimeRollovers")))
			}
		}
		// Check overflow of combined current-year IRA contributions + prior current-year transfers.
		var sum int64
		for _, v := range []*USD{r.TraditionalContributionsThisYear, r.RothContributionsThisYear, r.PriorRolloversThisYear} {
			if v != nil {
				sum, err = checkedAdd64(sum, v.Cents())
				if err != nil {
					return empty, contractjson.At("rollover", err)
				}
			}
		}
	}

	// Run the single-account annual economic funding ledger.
	rows := make([]Education529YearRow, 0, len(req.Years))
	balance := req.OpeningBalance.Cents()
	basisKnown := false
	var basis int64
	if req.OpeningBasis != nil {
		basisKnown = true
		basis = req.OpeningBasis.Cents()
	} else if balance == 0 {
		basisKnown = true
		basis = 0
	}

	var totalExpense, totalFunded, totalShortfall int64
	var totalK12Expense, totalK12Qualified, totalK12Excess int64
	var totalLoanExpense, totalLoanQualified, totalLoanExcess int64
	remainingLoanCap := specialist.Education529StudentLoanLifetimeCapCents - priorStudentLoanCents
	capTrackingUsed := req.PriorLifetimeStudentLoanRepayments != nil
	decisionTime := asOf
	for i, y := range req.Years {
		yearNum := i + 1
		stepDate := asOf.AddDate(yearNum, 0, 0)
		decisionTime = stepDate

		opening := balance
		growth, err := scaleByBps(opening, *req.AnnualReturnBps)
		if err != nil {
			return empty, err
		}
		afterGrowth, err := checkedAdd64(opening, growth)
		if err != nil {
			return empty, err
		}
		contrib := y.Contribution.Cents()
		available, err := checkedAdd64(afterGrowth, contrib)
		if err != nil {
			return empty, err
		}
		var preDrawBasis int64
		if basisKnown {
			preDrawBasis, err = checkedAdd64(basis, contrib)
			if err != nil {
				return empty, err
			}
		}

		higherEdExpense, err := inflateExpense529(y.QualifiedExpenseAtAsOfPrices.Cents(), *req.TuitionInflationBps, yearNum)
		if err != nil {
			return empty, err
		}
		hasK12 := y.K12ExpenseAtAsOfPrices != nil
		hasLoan := y.StudentLoanRepayment != nil
		if hasK12 || hasLoan {
			capTrackingUsed = true
		}

		var k12Cap, k12Expense, k12Eligible, k12Excess int64
		if hasK12 {
			k12Cap = specialist.Education529K12AnnualCapCents(stepDate.Year())
			k12Expense, err = inflateExpense529(y.K12ExpenseAtAsOfPrices.Cents(), *req.TuitionInflationBps, yearNum)
			if err != nil {
				return empty, err
			}
			k12Eligible = min(k12Expense, k12Cap)
			k12Excess = k12Expense - k12Eligible
		}

		var loanExpense, loanEligible, loanExcess int64
		if hasLoan {
			loanExpense = y.StudentLoanRepayment.Cents()
			loanEligible = min(loanExpense, remainingLoanCap)
			loanExcess = loanExpense - loanEligible
		}

		expense, err := checkedAdd64(higherEdExpense, k12Expense)
		if err != nil {
			return empty, err
		}
		expense, err = checkedAdd64(expense, loanExpense)
		if err != nil {
			return empty, err
		}

		fundedHigherEd := min(available, higherEdExpense)
		remAvail := available - fundedHigherEd
		fundedK12 := min(remAvail, k12Eligible)
		remAvail -= fundedK12
		fundedLoan := min(remAvail, loanEligible)
		remainingLoanCap -= fundedLoan

		funded := fundedHigherEd + fundedK12 + fundedLoan
		shortfall := expense - funded

		totalExpense, err = checkedAdd64(totalExpense, expense)
		if err != nil {
			return empty, err
		}
		totalFunded, err = checkedAdd64(totalFunded, funded)
		if err != nil {
			return empty, err
		}
		totalShortfall, err = checkedAdd64(totalShortfall, shortfall)
		if err != nil {
			return empty, err
		}
		if hasK12 {
			totalK12Expense, err = checkedAdd64(totalK12Expense, k12Expense)
			if err != nil {
				return empty, err
			}
			totalK12Qualified, err = checkedAdd64(totalK12Qualified, fundedK12)
			if err != nil {
				return empty, err
			}
			totalK12Excess, err = checkedAdd64(totalK12Excess, k12Excess)
			if err != nil {
				return empty, err
			}
		}
		if hasLoan {
			totalLoanExpense, err = checkedAdd64(totalLoanExpense, loanExpense)
			if err != nil {
				return empty, err
			}
			totalLoanQualified, err = checkedAdd64(totalLoanQualified, fundedLoan)
			if err != nil {
				return empty, err
			}
			totalLoanExcess, err = checkedAdd64(totalLoanExcess, loanExcess)
			if err != nil {
				return empty, err
			}
		}

		closing := available - funded
		var closingBasis Balance
		if funded == 0 {
			if basisKnown {
				basis = preDrawBasis
				closingBasis = knownUSD(basis)
			}
		} else if funded == available {
			// Full distribution closes the ledger and clears remaining basis.
			basisKnown = true
			basis = 0
			closingBasis = knownUSD(0)
		} else if basisKnown {
			// Partial qualified draw allocates positive earnings pro rata using the
			// immediately pre-draw valuation.
			var earningsPaid int64
			if available > preDrawBasis {
				positiveEarnings, err := checkedSub64(available, preDrawBasis)
				if err != nil {
					return empty, err
				}
				earningsPaid, err = proRataEarnings529(funded, positiveEarnings, available)
				if err != nil {
					return empty, err
				}
			}
			basisReduced := funded - earningsPaid
			basis, err = checkedSub64(preDrawBasis, basisReduced)
			if err != nil {
				return empty, err
			}
			closingBasis = knownUSD(basis)
		}

		balance = closing
		row := Education529YearRow{
			Date:           stepDate.Format(time.DateOnly),
			OpeningBalance: USDFromCents(opening),
			Growth:         USDFromCents(growth),
			Contribution:   USDFromCents(contrib),
			Expense:        USDFromCents(expense),
			Funded:         USDFromCents(funded),
			Shortfall:      USDFromCents(shortfall),
			ClosingBalance: USDFromCents(closing),
			ClosingBasis:   closingBasis,
		}
		if hasK12 {
			row.K12AnnualCap = edu529USD(k12Cap)
			row.K12Expense = edu529USD(k12Expense)
			row.K12Qualified = edu529USD(fundedK12)
			row.K12Excess = edu529USD(k12Excess)
		}
		if hasLoan || req.PriorLifetimeStudentLoanRepayments != nil {
			row.StudentLoanExpense = edu529USD(loanExpense)
			row.StudentLoanQualified = edu529USD(fundedLoan)
			row.StudentLoanExcess = edu529USD(loanExcess)
			row.RemainingStudentLoanCap = edu529USD(remainingLoanCap)
		}
		rows = append(rows, row)
	}

	var capSummary *Education529CapSummary
	if capTrackingUsed {
		totalNonQualExcess, err := checkedAdd64(totalK12Excess, totalLoanExcess)
		if err != nil {
			return empty, err
		}
		capSummary = &Education529CapSummary{
			TotalK12Expense:            USDFromCents(totalK12Expense),
			TotalK12Qualified:          USDFromCents(totalK12Qualified),
			TotalK12Excess:             USDFromCents(totalK12Excess),
			TotalStudentLoanExpense:    USDFromCents(totalLoanExpense),
			TotalStudentLoanQualified:  USDFromCents(totalLoanQualified),
			TotalStudentLoanExcess:     USDFromCents(totalLoanExcess),
			TotalNonQualifiedExcess:    USDFromCents(totalNonQualExcess),
			PriorStudentLoanRepayments: USDFromCents(priorStudentLoanCents),
			RemainingStudentLoanCap:    USDFromCents(remainingLoanCap),
		}
	}

	leftoverCents := balance
	// Validate seasonedBalance against the computed leftover balance.
	if req.Rollover != nil && req.Rollover.SeasonedBalance != nil && req.Rollover.SeasonedBalance.Cents() > leftoverCents {
		return empty, contractjson.At("rollover", contractjson.At("seasonedBalance", errors.New("seasonedBalance cannot exceed leftoverBalance")))
	}

	var leftoverBasis, leftoverEarnings Balance
	if basisKnown {
		earningsCents, err := checkedSub64(leftoverCents, basis)
		if err != nil {
			return empty, err
		}
		leftoverBasis = knownUSD(basis)
		leftoverEarnings = knownUSD(earningsCents)
	}

	decisionDate := decisionTime.Format(time.DateOnly)
	decisionYear := decisionTime.Year()
	rulesVersion := specialist.TaxRulesInfo().RulesVersion

	issues := []Education529Issue{}
	addIssue := func(code, pointer, message string) {
		issues = append(issues, Education529Issue{
			Code:    code,
			Pointer: pointer,
			Message: message,
		})
	}

	// Emit unsupported_treatment issues for every requested excluded treatment.
	for i, treatment := range req.RequiredTreatments {
		addIssue("unsupported_treatment", fmt.Sprintf("/requiredTreatments/%d", i), education529ExclusionMessages[treatment])
	}

	var rolloverRes Education529RolloverResult
	var liquidationRes Education529LiquidationResult
	var hybridRes *Education529HybridLiquidationResult
	liquidationRes.Gross = USDFromCents(leftoverCents)

	if decisionYear != education529SupportedDecisionYear {
		addIssue("unsupported_year", "/asOf", fmt.Sprintf("Decision year %d is outside the supported %d federal rules edition; funding ledger is preserved without federal disposition estimates.", decisionYear, education529SupportedDecisionYear))
		rolloverRes.Status = "unsupported"
		liquidationRes.Status = "unsupported"
		if req.LiquidationPenaltyWaiverAmount != nil {
			applied := USDFromCents(min(req.LiquidationPenaltyWaiverAmount.Cents(), leftoverCents))
			liquidationRes.PenaltyWaiverApplied = &applied
			unk := Balance{}
			liquidationRes.PenaltyWaivedEarnings = &unk
		}
		if req.HybridLiquidation {
			h := &Education529HybridLiquidationResult{Status: "unsupported"}
			if req.LiquidationPenaltyWaiverAmount != nil {
				unk1 := Balance{}
				unk2 := Balance{}
				h.PenaltyWaiverApplied = &unk1
				h.PenaltyWaivedEarnings = &unk2
			}
			hybridRes = h
		}
	} else {
		// 1. Evaluate full liquidation branch.
		stateExcluded := requiredSet["state_tax_recapture"] || requiredSet["state_penalty"]
		niitExcluded := requiredSet["niit"]
		exceptionExcluded := requiredSet["additional_tax_exception"]
		liqUnsupported := stateExcluded || niitExcluded || exceptionExcluded

		liqEval, err := evaluate529Liquidation(
			leftoverCents,
			basisKnown,
			basis,
			req.LiquidationPenaltyWaiverAmount,
			req.OrdinaryFederalRateBps,
			liqUnsupported,
			exceptionExcluded,
		)
		if err != nil {
			return empty, err
		}
		if liqEval.missingBasis {
			addIssue("missing_evidence", "/openingBasis", "Supply openingBasis to determine taxable earnings and non-qualified liquidation taxes.")
		}
		if liqEval.missingRate {
			addIssue("missing_evidence", "/ordinaryFederalRateBps", "Supply ordinaryFederalRateBps to calculate federal ordinary income tax on non-qualified earnings.")
		}
		if liqEval.taxableKnown {
			liquidationRes.TaxableEarnings = knownUSD(liqEval.taxableCents)
		}
		if req.LiquidationPenaltyWaiverAmount != nil {
			applied := USDFromCents(liqEval.waiverAppliedCents)
			liquidationRes.PenaltyWaiverApplied = &applied
			if liqEval.waivedEarningsKnown {
				we := knownUSD(liqEval.waivedEarningsCents)
				liquidationRes.PenaltyWaivedEarnings = &we
			} else {
				unk := Balance{}
				liquidationRes.PenaltyWaivedEarnings = &unk
			}
		}
		if liqEval.addTaxKnown {
			liquidationRes.AdditionalFederalTax = knownUSD(liqEval.addTaxCents)
		}
		if liqEval.ordTaxKnown {
			liquidationRes.OrdinaryFederalTax = knownUSD(liqEval.ordTaxCents)
		}
		if liqEval.netCashKnown {
			liquidationRes.NetCash = knownUSD(liqEval.netCashCents)
		}

		switch {
		case liqUnsupported:
			liquidationRes.Status = "unsupported"
		case liqEval.missingBasis || liqEval.missingRate:
			liquidationRes.Status = "insufficient_input"
		default:
			liquidationRes.Status = "complete"
		}

		// 2. Evaluate SECURE 2.0 529-to-Roth rollover branch (single-date or multi-year schedule).
		beneficiaryExcluded := requiredSet["beneficiary_change"]
		changedBeneficiary := req.Rollover != nil && req.Rollover.SameBeneficiarySinceOpening != nil && !*req.Rollover.SameBeneficiarySinceOpening
		if changedBeneficiary {
			addIssue("beneficiary_change", "/rollover/sameBeneficiarySinceOpening", "A beneficiary change makes the 15-year 529-to-Roth holding clock unsupported until IRS guidance is finalized.")
		}

		if changedBeneficiary || beneficiaryExcluded {
			rolloverRes.Status = "unsupported"
		} else {
			bindingZero := isRollover529BindingZero(leftoverCents, decisionYear, decisionTime, openedOn, hasOpenedOn, req.Rollover)
			if bindingZero {
				rolloverRes.Transferable = knownUSD(0)
				rolloverRes.Retained529 = knownUSD(leftoverCents)
				if req.Rollover != nil && req.Rollover.ScheduleYears != nil {
					rolloverRes.Schedule = buildZeroRollover529Schedule(leftoverCents, decisionTime, req.Rollover)
				}
				if stateExcluded {
					rolloverRes.Status = "unsupported"
				} else {
					rolloverRes.Status = "complete"
				}
			} else if req.Rollover == nil {
				addIssue("missing_evidence", "/rollover", "Supply rollover evidence to evaluate SECURE 2.0 529-to-Roth transfer capacity.")
				if stateExcluded {
					rolloverRes.Status = "unsupported"
				} else {
					rolloverRes.Status = "insufficient_input"
				}
			} else {
				r := req.Rollover
				missingRollover := false
				if !hasOpenedOn {
					missingRollover = true
					addIssue("missing_evidence", "/rollover/accountOpenedOn", "Supply rollover.accountOpenedOn to verify the 15-year account age requirement.")
				}
				if r.SameBeneficiarySinceOpening == nil {
					missingRollover = true
					addIssue("missing_evidence", "/rollover/sameBeneficiarySinceOpening", "Supply rollover.sameBeneficiarySinceOpening to confirm uninterrupted beneficiary history.")
				}
				if r.BeneficiaryAgeAtYearEnd == nil {
					missingRollover = true
					addIssue("missing_evidence", "/rollover/beneficiaryAgeAtYearEnd", "Supply rollover.beneficiaryAgeAtYearEnd to select the annual IRA contribution limit.")
				}
				if r.SeasonedBalance == nil {
					missingRollover = true
					addIssue("missing_evidence", "/rollover/seasonedBalance", "Supply provider-confirmed rollover.seasonedBalance attributable to contributions before the 5-year lookback window.")
				}
				if r.BeneficiaryCompensation == nil {
					missingRollover = true
					addIssue("missing_evidence", "/rollover/beneficiaryCompensation", "Supply rollover.beneficiaryCompensation to enforce the annual earned-income floor.")
				}
				if r.TraditionalContributionsThisYear == nil {
					missingRollover = true
					addIssue("missing_evidence", "/rollover/traditionalContributionsThisYear", "Supply rollover.traditionalContributionsThisYear (use $0.00 if none).")
				}
				if r.RothContributionsThisYear == nil {
					missingRollover = true
					addIssue("missing_evidence", "/rollover/rothContributionsThisYear", "Supply rollover.rothContributionsThisYear (use $0.00 if none).")
				}
				if r.PriorRolloversThisYear == nil {
					missingRollover = true
					addIssue("missing_evidence", "/rollover/priorRolloversThisYear", "Supply rollover.priorRolloversThisYear (use $0.00 if none).")
				}
				if r.PriorLifetimeRollovers == nil {
					missingRollover = true
					addIssue("missing_evidence", "/rollover/priorLifetimeRollovers", "Supply rollover.priorLifetimeRollovers (use $0.00 if none).")
				}

				if missingRollover {
					if stateExcluded {
						rolloverRes.Status = "unsupported"
					} else {
						rolloverRes.Status = "insufficient_input"
					}
				} else if r.ScheduleYears == nil {
					iraLimitCents, ok := specialist.IRAContributionLimitCents(decisionYear, *r.BeneficiaryAgeAtYearEnd)
					if !ok {
						addIssue("unsupported_year", "/asOf", fmt.Sprintf("IRA contribution limits are not published for %d.", decisionYear))
						rolloverRes.Status = "unsupported"
					} else {
						decision := specialist.EvaluateRollover529Decision(specialist.Rollover529DecisionInput{
							Mature:                        specialist.Rollover529Mature(openedOn, decisionTime),
							AnnualIRALimitCents:           iraLimitCents,
							SeasonedBalanceCents:          r.SeasonedBalance.Cents(),
							BeneficiaryCompensationCents:  r.BeneficiaryCompensation.Cents(),
							TraditionalContributionsCents: r.TraditionalContributionsThisYear.Cents(),
							RothContributionsCents:        r.RothContributionsThisYear.Cents(),
							PriorRolloversThisYearCents:   r.PriorRolloversThisYear.Cents(),
							PriorLifetimeRolloversCents:   r.PriorLifetimeRollovers.Cents(),
						})
						rolloverRes.Transferable = knownUSD(decision.TransferableCents)
						rolloverRes.Retained529 = knownUSD(leftoverCents - decision.TransferableCents)
						if stateExcluded {
							rolloverRes.Status = "unsupported"
						} else {
							rolloverRes.Status = "complete"
						}
					}
				} else {
					n := *r.ScheduleYears
					schedule := make([]Education529RolloverScheduleRow, 0, n)
					var cumulative int64
					seasonedCents := r.SeasonedBalance.Cents()
					priorLifetimeCents := r.PriorLifetimeRollovers.Cents()
					slotFailed := false
					for i := 0; i < n; i++ {
						slotDate := decisionTime.AddDate(i, 0, 0)
						slotYear := slotDate.Year()
						slotAge := *r.BeneficiaryAgeAtYearEnd + i
						iraLimitCents, limitBasis, ok := iraLimitFor529Slot(slotYear, slotAge)
						if !ok {
							addIssue("unsupported_year", "/asOf", fmt.Sprintf("IRA contribution limits are not published for %d.", slotYear))
							rolloverRes.Status = "unsupported"
							slotFailed = true
							break
						}
						in := specialist.Rollover529DecisionInput{
							Mature:                       specialist.Rollover529Mature(openedOn, slotDate),
							AnnualIRALimitCents:          iraLimitCents,
							SeasonedBalanceCents:         seasonedCents - cumulative,
							BeneficiaryCompensationCents: r.BeneficiaryCompensation.Cents(),
							PriorLifetimeRolloversCents:  priorLifetimeCents + cumulative,
						}
						if i == 0 {
							in.TraditionalContributionsCents = r.TraditionalContributionsThisYear.Cents()
							in.RothContributionsCents = r.RothContributionsThisYear.Cents()
							in.PriorRolloversThisYearCents = r.PriorRolloversThisYear.Cents()
						}
						decision := specialist.EvaluateRollover529Decision(in)
						cumulative += decision.TransferableCents
						remCap := max(int64(0), specialist.Rollover529LifetimeCapCents-(priorLifetimeCents+cumulative))
						rem529 := leftoverCents - cumulative
						schedule = append(schedule, Education529RolloverScheduleRow{
							Date:                  slotDate.Format(time.DateOnly),
							TaxYear:               slotYear,
							LimitBasis:            limitBasis,
							AnnualLimit:           knownUSD(iraLimitCents),
							Transferable:          USDFromCents(decision.TransferableCents),
							CumulativeTransferred: USDFromCents(cumulative),
							RemainingLifetimeCap:  knownUSD(remCap),
							Remaining529:          USDFromCents(rem529),
						})
					}
					if !slotFailed {
						rolloverRes.Transferable = knownUSD(cumulative)
						rolloverRes.Retained529 = knownUSD(leftoverCents - cumulative)
						rolloverRes.Schedule = schedule
						if stateExcluded {
							rolloverRes.Status = "unsupported"
						} else {
							rolloverRes.Status = "complete"
						}
					}
				}
			}
		}

		// 3. Evaluate optional hybrid rollover + liquidation of unrollable remainder.
		if req.HybridLiquidation {
			h := &Education529HybridLiquidationResult{}
			hybridUnsupported := liqUnsupported || rolloverRes.Status == "unsupported"
			transferred, hasTransfer := rolloverRes.Transferable.Value()
			retained, hasRetained := rolloverRes.Retained529.Value()
			if !hasTransfer || !hasRetained {
				h.Status = combine529Status(rolloverRes.Status, liquidationRes.Status)
				if req.LiquidationPenaltyWaiverAmount != nil {
					unk1 := Balance{}
					unk2 := Balance{}
					h.PenaltyWaiverApplied = &unk1
					h.PenaltyWaivedEarnings = &unk2
				}
			} else {
				h.RolloverTransferred = knownUSD(transferred.Cents())
				h.Gross = knownUSD(retained.Cents())

				var remBasisCents int64
				if basisKnown {
					if retained.Cents() == 0 {
						remBasisCents = 0
					} else if transferred.Cents() == 0 {
						remBasisCents = basis
					} else {
						var rolloverEarnings int64
						if leftoverCents > basis {
							posEarnings, err := checkedSub64(leftoverCents, basis)
							if err != nil {
								return empty, err
							}
							rolloverEarnings, err = proRataEarnings529(transferred.Cents(), posEarnings, leftoverCents)
							if err != nil {
								return empty, err
							}
						}
						rolloverBasis := transferred.Cents() - rolloverEarnings
						remBasisCents, err = checkedSub64(basis, rolloverBasis)
						if err != nil {
							return empty, err
						}
					}
				}

				hEval, err := evaluate529Liquidation(
					retained.Cents(),
					basisKnown,
					remBasisCents,
					req.LiquidationPenaltyWaiverAmount,
					req.OrdinaryFederalRateBps,
					hybridUnsupported,
					exceptionExcluded,
				)
				if err != nil {
					return empty, err
				}
				if hEval.taxableKnown {
					h.TaxableEarnings = knownUSD(hEval.taxableCents)
				}
				if req.LiquidationPenaltyWaiverAmount != nil {
					wa := knownUSD(hEval.waiverAppliedCents)
					h.PenaltyWaiverApplied = &wa
					if hEval.waivedEarningsKnown {
						we := knownUSD(hEval.waivedEarningsCents)
						h.PenaltyWaivedEarnings = &we
					} else {
						unk := Balance{}
						h.PenaltyWaivedEarnings = &unk
					}
				}
				if hEval.ordTaxKnown {
					h.OrdinaryFederalTax = knownUSD(hEval.ordTaxCents)
				}
				if hEval.addTaxKnown {
					h.AdditionalFederalTax = knownUSD(hEval.addTaxCents)
				}
				if hEval.netCashKnown {
					h.NetCash = knownUSD(hEval.netCashCents)
					totalVal, err := checkedAdd64(transferred.Cents(), hEval.netCashCents)
					if err != nil {
						return empty, err
					}
					h.TotalAfterTaxValue = knownUSD(totalVal)
				}
				switch {
				case hybridUnsupported:
					h.Status = "unsupported"
				case hEval.missingBasis || hEval.missingRate:
					h.Status = "insufficient_input"
				default:
					h.Status = "complete"
				}
			}
			hybridRes = h
		}
	}

	sortEducation529Issues(issues)

	return Education529ComparisonResult{
		Status:            combine529Status(rolloverRes.Status, liquidationRes.Status),
		DecisionDate:      decisionDate,
		DecisionYear:      decisionYear,
		RulesVersion:      rulesVersion,
		Issues:            issues,
		Exclusions:        slices.Clone(education529Exclusions),
		Rows:              rows,
		TotalExpense:      USDFromCents(totalExpense),
		TotalFunded:       USDFromCents(totalFunded),
		TotalShortfall:    USDFromCents(totalShortfall),
		CapSummary:        capSummary,
		LeftoverBalance:   USDFromCents(leftoverCents),
		LeftoverBasis:     leftoverBasis,
		LeftoverEarnings:  leftoverEarnings,
		Rollover:          rolloverRes,
		Liquidation:       liquidationRes,
		HybridLiquidation: hybridRes,
	}, nil
}

type resolved529Account struct {
	effectiveAsOf                string
	effectiveBalance             USD
	effectiveBasis               *USD
	effectiveRollover            *Education529RolloverInput
	revision                     Revision
	statementAsOf                string
	balanceSource                string
	basisSource                  string
	openedOnSource               string
	basisAnchorDate              string
	basisUnknownMsg              string
	beneficiary                  string
	siblingBeneficiaryAccountIDs []string
	sharedBeneficiaryWarning     string
}

// Compare529Funding projects a single-account 529 funding ledger and compares
// a SECURE 2.0 529-to-Roth IRA rollover against a full non-qualified
// liquidation. When req.AccountID is empty, it delegates directly to the
// stateless Compare529Funding without opening a transaction. When req.AccountID
// is supplied, it resolves the saved 529 account statement, basis ledger, and
// opening date in one read-only snapshot, honoring explicit inline overrides.
func (h *Household) Compare529Funding(ctx context.Context, req Education529ComparisonRequest) (Education529ComparisonResult, error) {
	if err := ctx.Err(); err != nil {
		return Education529ComparisonResult{}, err
	}
	if req.AccountID == "" {
		return Compare529Funding(ctx, req)
	}
	return transaction(ctx, h.db.View, func(tx household.Reader) (Education529ComparisonResult, error) {
		return compare529FundingWithTx(ctx, tx, req)
	})
}

func compare529FundingWithTx(ctx context.Context, tx household.Reader, req Education529ComparisonRequest) (Education529ComparisonResult, error) {
	var empty Education529ComparisonResult
	if err := ctx.Err(); err != nil {
		return empty, err
	}
	if req.AccountID == "" {
		return Compare529Funding(ctx, req)
	}
	if !inventoryLabel(req.AccountID) {
		return empty, contractjson.At("accountId", errors.New("supply a nonempty accountId without surrounding whitespace or control characters"))
	}

	resolved, err := resolveHousehold529Account(tx, req)
	if err != nil {
		return empty, err
	}

	delegated := req
	delegated.AccountID = ""
	delegated.AsOf = resolved.effectiveAsOf
	balCopy := resolved.effectiveBalance
	delegated.OpeningBalance = &balCopy
	delegated.OpeningBasis = resolved.effectiveBasis
	delegated.Rollover = resolved.effectiveRollover

	res, err := Compare529Funding(ctx, delegated)
	if err != nil {
		return empty, err
	}
	if resolved.basisUnknownMsg != "" {
		enriched := false
		for i := range res.Issues {
			if res.Issues[i].Code == "missing_evidence" && res.Issues[i].Pointer == "/openingBasis" {
				res.Issues[i].Message = resolved.basisUnknownMsg
				enriched = true
			}
		}
		if enriched {
			sortEducation529Issues(res.Issues)
		}
	}
	res.Account = &Education529AccountSource{
		AccountID:                    req.AccountID,
		Revision:                     resolved.revision,
		AsOf:                         resolved.effectiveAsOf,
		StatementAsOf:                resolved.statementAsOf,
		BalanceSource:                resolved.balanceSource,
		BasisSource:                  resolved.basisSource,
		OpenedOnSource:               resolved.openedOnSource,
		BasisAnchorDate:              resolved.basisAnchorDate,
		Beneficiary:                  resolved.beneficiary,
		SiblingBeneficiaryAccountIDs: resolved.siblingBeneficiaryAccountIDs,
		SharedBeneficiaryWarning:     resolved.sharedBeneficiaryWarning,
	}
	return res, nil
}

func resolveHousehold529Account(tx household.Reader, req Education529ComparisonRequest) (resolved529Account, error) {
	var out resolved529Account

	current, err := readInvestmentAccount(tx, req.AccountID)
	if err != nil {
		if errors.Is(err, household.ErrNotFound) {
			return out, &locatedError{
				pointer: "/accountId",
				cause:   fmt.Errorf("investment account %q: %w", req.AccountID, household.ErrNotFound),
			}
		}
		return out, err
	}
	if current.Account.Archived {
		return out, contractjson.At("accountId", fmt.Errorf("investment account %q is archived", req.AccountID))
	}
	if current.Account.Kind != "529" {
		return out, contractjson.At("accountId", fmt.Errorf("investment account %q has kind %q; supply a 529 account", req.AccountID, current.Account.Kind))
	}

	revisions, err := readValuations(tx, req.AccountID)
	if err != nil {
		return out, err
	}
	flowRows, err := storage.Scan(tx, "investflow")
	if err != nil {
		return out, err
	}
	var flows []InvestmentFlow
	for _, row := range flowRows {
		var rec investmentFlowRecord
		if err := json.Unmarshal(row.Value, &rec); err != nil {
			return out, err
		}
		var f InvestmentFlow
		if err := json.Unmarshal([]byte(rec.Document), &f); err != nil {
			return out, err
		}
		if f.FromAccount == req.AccountID || f.ToAccount == req.AccountID {
			flows = append(flows, f)
		}
	}
	slices.SortFunc(flows, func(a, b InvestmentFlow) int {
		if c := cmp.Compare(a.Date, b.Date); c != 0 {
			return c
		}
		return cmp.Compare(a.ID, b.ID)
	})

	effectiveAsOf := req.AsOf
	if effectiveAsOf != "" {
		if _, err := parseStrictISODate(effectiveAsOf); err != nil {
			return out, contractjson.At("asOf", err)
		}
	} else {
		effectiveAsOf = current.Account.AsOf
		if effectiveAsOf == "" {
			return out, contractjson.At("asOf", fmt.Errorf("investment account %q has no statement asOf date; supply asOf", req.AccountID))
		}
	}
	snap, found := valuationAsOf(revisions, effectiveAsOf)
	if found && snap.Account.Kind != "529" {
		return out, contractjson.At("accountId", fmt.Errorf("investment account %q had kind %q as of %s; supply a 529 account", req.AccountID, snap.Account.Kind, effectiveAsOf))
	}
	if !found && current.Account.OpenedOn != "" && effectiveAsOf < current.Account.OpenedOn {
		return out, contractjson.At("asOf", fmt.Errorf("asOf %s precedes account openedOn %s", effectiveAsOf, current.Account.OpenedOn))
	}

	out.effectiveAsOf = effectiveAsOf
	if found {
		out.revision = snap.Revision
		out.statementAsOf = snap.Account.AsOf
	} else {
		out.revision = current.Revision
	}

	// Opening balance precedence.
	if req.OpeningBalance != nil {
		if req.OpeningBalance.Cents() < 0 {
			return out, contractjson.At("openingBalance", errors.New("openingBalance must be nonnegative"))
		}
		out.effectiveBalance = *req.OpeningBalance
		out.balanceSource = "override"
	} else {
		if !found {
			return out, contractjson.At("asOf", fmt.Errorf("investment account %q has no statement valuation on or before %s", req.AccountID, effectiveAsOf))
		}
		bal, known := snap.Account.Balance.Value()
		if !known {
			return out, contractjson.At("accountId", fmt.Errorf("investment account %q has an unknown balance as of %s", req.AccountID, snap.Account.AsOf))
		}
		for _, f := range flows {
			if snap.Account.AsOf < f.Date && f.Date <= effectiveAsOf {
				return out, contractjson.At("asOf", fmt.Errorf("investment account %q has flow %q on %s after statement date %s; record a statement on or after %s or supply openingBalance", req.AccountID, f.ID, f.Date, snap.Account.AsOf, f.Date))
			}
		}
		out.effectiveBalance = bal
		out.balanceSource = "account"
	}

	// Opening basis precedence & ledger reconstruction.
	if req.OpeningBasis != nil {
		out.effectiveBasis = req.OpeningBasis
		out.basisSource = "override"
	} else {
		byDate := make(map[string]InvestmentAccountDetail)
		for _, v := range revisions {
			if v.Account.AsOf == "" || v.Account.AsOf > effectiveAsOf {
				continue
			}
			if prev, ok := byDate[v.Account.AsOf]; !ok || parseCanonicalCounterRevision(v.Revision) > parseCanonicalCounterRevision(prev.Revision) {
				byDate[v.Account.AsOf] = v
			}
		}
		dates := make([]string, 0, len(byDate))
		for d := range byDate {
			dates = append(dates, d)
		}
		slices.Sort(dates)

		hasAnchor := false
		var anchorDate string
		var anchorBasis int64
		for i := len(dates) - 1; i >= 0; i-- {
			stmt := byDate[dates[i]]
			if stmt.Account.ContributionBasis != nil {
				hasAnchor = true
				anchorDate = stmt.Account.AsOf
				anchorBasis = stmt.Account.ContributionBasis.Cents()
				break
			}
			if bal, known := stmt.Account.Balance.Value(); known && bal.Cents() == 0 {
				hasAnchor = true
				anchorDate = stmt.Account.AsOf
				anchorBasis = 0
				break
			}
		}

		if !hasAnchor {
			out.basisSource = "unknown"
			out.basisUnknownMsg = fmt.Sprintf("Saved 529 account %q has no verified contributionBasis or $0.00 closing statement on or before %s; record contributionBasis on a statement or supply openingBasis.", req.AccountID, effectiveAsOf)
		} else {
			basisCents := anchorBasis
			addedFlows := 0
			for _, f := range flows {
				if f.Date <= anchorDate || f.Date > effectiveAsOf {
					continue
				}
				if f.Kind != "" {
					out.basisSource = "unknown"
					out.basisUnknownMsg = fmt.Sprintf("Saved 529 account %q has non-cash flow %q (%s) on %s after basis anchor %s; record a statement contributionBasis on or after %s or supply openingBasis.", req.AccountID, f.ID, f.Kind, f.Date, anchorDate, f.Date)
					break
				}
				if f.FromAccount == req.AccountID {
					out.basisSource = "unknown"
					out.basisUnknownMsg = fmt.Sprintf("Saved 529 account %q has withdrawal flow %q on %s after basis anchor %s whose pro-rata basis allocation is unrecorded; record a statement contributionBasis on or after %s or supply openingBasis.", req.AccountID, f.ID, f.Date, anchorDate, f.Date)
					break
				}
				if f.ToAccount == req.AccountID && f.FromAccount != "" {
					out.basisSource = "unknown"
					out.basisUnknownMsg = fmt.Sprintf("Saved 529 account %q has inbound transfer flow %q from %q on %s after basis anchor %s whose carryover basis is unrecorded; record a statement contributionBasis on or after %s or supply openingBasis.", req.AccountID, f.ID, f.FromAccount, f.Date, anchorDate, f.Date)
					break
				}
				basisCents, err = checkedAdd64(basisCents, f.Amount.Cents())
				if err != nil {
					return out, err
				}
				addedFlows++
			}
			if out.basisSource == "" {
				v := USDFromCents(basisCents)
				out.effectiveBasis = &v
				out.basisAnchorDate = anchorDate
				if addedFlows > 0 {
					out.basisSource = "ledger"
				} else {
					out.basisSource = "statement"
				}
			}
		}
	}

	// Account opening date precedence.
	savedOpenedOn := ""
	if found {
		savedOpenedOn = snap.Account.OpenedOn
	} else if current.Account.OpenedOn != "" && current.Account.OpenedOn <= effectiveAsOf {
		savedOpenedOn = current.Account.OpenedOn
	}
	out.effectiveRollover = req.Rollover
	out.openedOnSource = "unknown"
	if req.Rollover != nil && req.Rollover.AccountOpenedOn != "" {
		out.openedOnSource = "override"
	} else if savedOpenedOn != "" {
		var cloned Education529RolloverInput
		if req.Rollover != nil {
			cloned = *req.Rollover
		}
		cloned.AccountOpenedOn = savedOpenedOn
		out.effectiveRollover = &cloned
		out.openedOnSource = "account"
	}

	// Beneficiary provenance and sibling 529 shared lifetime-cap detection.
	if found {
		out.beneficiary = snap.Account.Beneficiary
	} else {
		out.beneficiary = current.Account.Beneficiary
	}
	if out.beneficiary != "" {
		var siblings []string
		if err := scanInvestmentAccounts(tx, func(d InvestmentAccountDetail) error {
			if d.Account.Archived || d.Account.Kind != "529" || d.Account.ID == req.AccountID {
				return nil
			}
			if d.Account.Beneficiary != "" && strings.EqualFold(d.Account.Beneficiary, out.beneficiary) {
				siblings = append(siblings, d.Account.ID)
			}
			return nil
		}); err != nil {
			return out, err
		}
		if len(siblings) > 0 {
			slices.Sort(siblings)
			out.siblingBeneficiaryAccountIDs = siblings
			out.sharedBeneficiaryWarning = fmt.Sprintf(
				"Beneficiary %q is shared with sibling 529 account(s) [%s]; IRC §529(c)(3)(E) enforces one $35,000.00 lifetime Roth IRA rollover cap per beneficiary across all 529 accounts—include sibling-account rollovers in rollover.priorLifetimeRollovers and rollover.priorRolloversThisYear.",
				out.beneficiary,
				strings.Join(siblings, ", "),
			)
		}
	}

	return out, nil
}

func sortEducation529Issues(issues []Education529Issue) {
	sort.Slice(issues, func(i, j int) bool {
		if issues[i].Pointer != issues[j].Pointer {
			return issues[i].Pointer < issues[j].Pointer
		}
		if issues[i].Code != issues[j].Code {
			return issues[i].Code < issues[j].Code
		}
		return issues[i].Message < issues[j].Message
	})
}

type liquidation529Eval struct {
	taxableKnown        bool
	taxableCents        int64
	waiverAppliedKnown  bool
	waiverAppliedCents  int64
	waivedEarningsKnown bool
	waivedEarningsCents int64
	ordTaxKnown         bool
	ordTaxCents         int64
	addTaxKnown         bool
	addTaxCents         int64
	netCashKnown        bool
	netCashCents        int64
	missingBasis        bool
	missingRate         bool
}

func evaluate529Liquidation(
	grossCents int64,
	basisKnown bool,
	basisCents int64,
	waiver *USD,
	ordinaryRateBps *int,
	liqUnsupported bool,
	exceptionExcluded bool,
) (liquidation529Eval, error) {
	var out liquidation529Eval
	if waiver != nil {
		out.waiverAppliedKnown = true
		out.waiverAppliedCents = min(waiver.Cents(), grossCents)
	}

	if grossCents == 0 {
		out.taxableKnown = true
		out.taxableCents = 0
	} else if basisKnown {
		out.taxableKnown = true
		if grossCents > basisCents {
			tc, err := checkedSub64(grossCents, basisCents)
			if err != nil {
				return out, err
			}
			out.taxableCents = tc
		}
	} else {
		out.missingBasis = true
	}

	// Additional 10% federal tax (with optional IRC §529(c)(6) scholarship penalty waiver).
	if out.taxableKnown {
		if out.taxableCents == 0 {
			if waiver != nil {
				out.waivedEarningsKnown = true
				out.waivedEarningsCents = 0
			}
			out.addTaxKnown = true
			out.addTaxCents = 0
		} else if !exceptionExcluded {
			penaltySubject := out.taxableCents
			if waiver != nil {
				var waived int64
				if out.waiverAppliedCents >= grossCents {
					waived = out.taxableCents
				} else if out.waiverAppliedCents > 0 {
					var err error
					waived, err = proRataEarnings529(out.waiverAppliedCents, out.taxableCents, grossCents)
					if err != nil {
						return out, err
					}
				}
				out.waivedEarningsKnown = true
				out.waivedEarningsCents = waived
				penaltySubject = out.taxableCents - waived
			}
			var err error
			out.addTaxCents, err = scaleByBps(penaltySubject, education529AdditionalTaxRateBps)
			if err != nil {
				return out, err
			}
			out.addTaxKnown = true
		}
	}

	// Ordinary federal income tax applies to all taxable earnings even when the
	// 10% additional tax is partially or fully waived under IRC §529(c)(6).
	if out.taxableKnown && out.taxableCents == 0 {
		out.ordTaxKnown = true
		out.ordTaxCents = 0
	} else if ordinaryRateBps != nil {
		if out.taxableKnown {
			var err error
			out.ordTaxCents, err = scaleByBps(out.taxableCents, *ordinaryRateBps)
			if err != nil {
				return out, err
			}
			out.ordTaxKnown = true
		}
	} else {
		out.missingRate = true
	}

	if !liqUnsupported && out.ordTaxKnown && out.addTaxKnown {
		totalTax, err := checkedAdd64(out.ordTaxCents, out.addTaxCents)
		if err != nil {
			return out, err
		}
		netCash, err := checkedSub64(grossCents, totalTax)
		if err != nil {
			return out, err
		}
		out.netCashKnown = true
		out.netCashCents = netCash
	}

	return out, nil
}

func iraLimitFor529Slot(slotYear, ageAtYearEnd int) (int64, string, bool) {
	if limitCents, ok := specialist.IRAContributionLimitCents(slotYear, ageAtYearEnd); ok {
		return limitCents, "statutory", true
	}
	if slotYear > education529SupportedDecisionYear {
		if limitCents, ok := specialist.IRAContributionLimitCents(education529SupportedDecisionYear, ageAtYearEnd); ok {
			return limitCents, "projected_flat", true
		}
	}
	return 0, "", false
}

func buildZeroRollover529Schedule(leftoverCents int64, decisionTime time.Time, r *Education529RolloverInput) []Education529RolloverScheduleRow {
	if r == nil || r.ScheduleYears == nil {
		return nil
	}
	n := *r.ScheduleYears
	rows := make([]Education529RolloverScheduleRow, 0, n)
	var remCap Balance
	if r.PriorLifetimeRollovers != nil {
		remCap = knownUSD(max(int64(0), specialist.Rollover529LifetimeCapCents-r.PriorLifetimeRollovers.Cents()))
	}
	for i := 0; i < n; i++ {
		slotDate := decisionTime.AddDate(i, 0, 0)
		slotYear := slotDate.Year()
		limitBasis := "projected_flat"
		if _, ok := specialist.IRAContributionLimitCents(slotYear, 25); ok {
			limitBasis = "statutory"
		}
		var annualLimit Balance
		if r.BeneficiaryAgeAtYearEnd != nil {
			if lim, basis, ok := iraLimitFor529Slot(slotYear, *r.BeneficiaryAgeAtYearEnd+i); ok {
				annualLimit = knownUSD(lim)
				limitBasis = basis
			}
		}
		rows = append(rows, Education529RolloverScheduleRow{
			Date:                  slotDate.Format(time.DateOnly),
			TaxYear:               slotYear,
			LimitBasis:            limitBasis,
			AnnualLimit:           annualLimit,
			Transferable:          USDFromCents(0),
			CumulativeTransferred: USDFromCents(0),
			RemainingLifetimeCap:  remCap,
			Remaining529:          USDFromCents(leftoverCents),
		})
	}
	return rows
}

func isRollover529BindingZero(leftoverCents int64, decisionYear int, decisionDate, openedOn time.Time, hasOpenedOn bool, r *Education529RolloverInput) bool {
	if leftoverCents == 0 {
		return true
	}
	if r == nil {
		return false
	}
	scheduleYears := 1
	if r.ScheduleYears != nil {
		scheduleYears = *r.ScheduleYears
	}
	lastTransferDate := decisionDate.AddDate(scheduleYears-1, 0, 0)
	if hasOpenedOn && !specialist.Rollover529Mature(openedOn, lastTransferDate) {
		return true
	}
	if r.SeasonedBalance != nil && r.SeasonedBalance.Cents() == 0 {
		return true
	}
	if r.PriorLifetimeRollovers != nil && r.PriorLifetimeRollovers.Cents() == specialist.Rollover529LifetimeCapCents {
		return true
	}
	if r.BeneficiaryCompensation != nil && r.BeneficiaryCompensation.Cents() == 0 {
		return true
	}
	if scheduleYears == 1 {
		var otherKnown int64
		if r.TraditionalContributionsThisYear != nil {
			otherKnown += r.TraditionalContributionsThisYear.Cents()
		}
		if r.RothContributionsThisYear != nil {
			otherKnown += r.RothContributionsThisYear.Cents()
		}
		if r.PriorRolloversThisYear != nil {
			otherKnown += r.PriorRolloversThisYear.Cents()
		}
		if otherKnown > 0 {
			upperLimit, ok := specialist.IRAContributionLimitCents(decisionYear, 50)
			if r.BeneficiaryAgeAtYearEnd != nil {
				upperLimit, ok = specialist.IRAContributionLimitCents(decisionYear, *r.BeneficiaryAgeAtYearEnd)
			}
			if ok {
				if r.BeneficiaryCompensation != nil && r.BeneficiaryCompensation.Cents() < upperLimit {
					upperLimit = r.BeneficiaryCompensation.Cents()
				}
				if otherKnown >= upperLimit {
					return true
				}
			}
		}
	}
	return false
}

func combine529Status(a, b string) string {
	if a == "unsupported" || b == "unsupported" {
		return "unsupported"
	}
	if a == "insufficient_input" || b == "insufficient_input" {
		return "insufficient_input"
	}
	return "complete"
}

func knownUSD(cents int64) Balance {
	return Balance{value: USDFromCents(cents), known: true}
}

func edu529USD(cents int64) *USD {
	v := USDFromCents(cents)
	return &v
}

func parseStrictISODate(s string) (time.Time, error) {
	if len(s) != len(time.DateOnly) {
		return time.Time{}, errors.New("date must use YYYY-MM-DD format")
	}
	t, err := time.Parse(time.DateOnly, s)
	if err != nil || t.Format(time.DateOnly) != s || t.Year() < 1 {
		return time.Time{}, errors.New("date must be a valid YYYY-MM-DD calendar date")
	}
	return t, nil
}

func checkedAdd64(a, b int64) (int64, error) {
	if (b > 0 && a > math.MaxInt64-b) || (b < 0 && a < math.MinInt64-b) {
		return 0, contractjson.Invalid(errors.New("arithmetic overflow"))
	}
	return a + b, nil
}

func checkedSub64(a, b int64) (int64, error) {
	if (b < 0 && a > math.MaxInt64+b) || (b > 0 && a < math.MinInt64+b) {
		return 0, contractjson.Invalid(errors.New("arithmetic overflow"))
	}
	return a - b, nil
}

func roundHalfAwayFromZero(num, den *big.Int) (int64, error) {
	if den.Sign() <= 0 {
		return 0, contractjson.Invalid(errors.New("invalid zero denominator"))
	}
	neg := num.Sign() < 0
	absNum := new(big.Int).Abs(num)
	q, r := new(big.Int).QuoRem(absNum, den, new(big.Int))
	twiceRem := new(big.Int).Lsh(r, 1)
	if twiceRem.Cmp(den) >= 0 {
		q.Add(q, big.NewInt(1))
	}
	if neg {
		q.Neg(q)
	}
	if !q.IsInt64() {
		return 0, contractjson.Invalid(errors.New("arithmetic overflow"))
	}
	return q.Int64(), nil
}

func scaleByBps(cents int64, bps int) (int64, error) {
	num := new(big.Int).Mul(big.NewInt(cents), big.NewInt(int64(bps)))
	return roundHalfAwayFromZero(num, big.NewInt(10000))
}

func inflateExpense529(baseCents int64, inflationBps, yearNum int) (int64, error) {
	if baseCents == 0 || inflationBps == 0 {
		return baseCents, nil
	}
	factorNum := new(big.Int).Exp(big.NewInt(int64(10000+inflationBps)), big.NewInt(int64(yearNum)), nil)
	factorDen := new(big.Int).Exp(big.NewInt(10000), big.NewInt(int64(yearNum)), nil)
	num := new(big.Int).Mul(big.NewInt(baseCents), factorNum)
	return roundHalfAwayFromZero(num, factorDen)
}

func proRataEarnings529(fundedCents, positiveEarningsCents, availableCents int64) (int64, error) {
	if fundedCents == 0 || positiveEarningsCents <= 0 || availableCents <= 0 {
		return 0, nil
	}
	num := new(big.Int).Mul(big.NewInt(fundedCents), big.NewInt(positiveEarningsCents))
	return roundHalfAwayFromZero(num, big.NewInt(availableCents))
}
