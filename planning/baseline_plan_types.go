package planning

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/storage"
)

const (
	// BaselinePlanSchemaVersion is the current VersionedEnvelope schemaVersion
	// for BaselineFinancialPlan payloads.
	BaselinePlanSchemaVersion = 1

	// BaselinePlanReceiptVersion is the current receiptVersion for
	// BaselinePlanReceipt payloads.
	BaselinePlanReceiptVersion = 1

	// BaselinePlanDefaultID is the recommended primary BaselineFinancialPlan ID
	// auto-resolved when planId is omitted on read/evaluation operations.
	BaselinePlanDefaultID = "default"

	// BaselinePlanDefaultMaxAssumptionAgeDays is the default assumption review
	// freshness window (180 days) when maxAssumptionAgeDays is omitted.
	BaselinePlanDefaultMaxAssumptionAgeDays = 180

	// BaselinePlanMaxAssumptionAgeDays is the inclusive upper bound for
	// BaselinePlanAssumptions.MaxAssumptionAgeDays.
	BaselinePlanMaxAssumptionAgeDays = 730

	// BaselinePlanDefaultMaxObservationAgeDays is the default observation
	// freshness window (45 days) when maxObservationAgeDays is omitted.
	BaselinePlanDefaultMaxObservationAgeDays = 45

	// BaselinePlanMaxObservationAgeDays is the inclusive upper bound for
	// BaselinePlanAssumptions.MaxObservationAgeDays.
	BaselinePlanMaxObservationAgeDays = 365

	// BaselinePlanMaxHorizonMonths is the inclusive upper bound (60 years) for
	// BaselinePlanAssumptions.HorizonMonths.
	BaselinePlanMaxHorizonMonths = 720

	// BaselinePlanMinInflationBps is the inclusive lower bound (-5.00%) for
	// BaselinePlanAssumptions.InflationBps.
	BaselinePlanMinInflationBps = -500

	// BaselinePlanMaxInflationBps is the inclusive upper bound (+20.00%) for
	// BaselinePlanAssumptions.InflationBps.
	BaselinePlanMaxInflationBps = 2000

	// BaselinePlanMinReturnBps is the inclusive lower bound (-20.00%) for
	// BaselineReturnAssumptions sleeve return rates.
	BaselinePlanMinReturnBps = -2000

	// BaselinePlanMaxReturnBps is the inclusive upper bound (+30.00%) for
	// BaselineReturnAssumptions sleeve return rates.
	BaselinePlanMaxReturnBps = 3000

	// BaselinePlanMaxEffectiveTaxRateBps is the inclusive upper bound (60.00%)
	// for BaselinePlanAssumptions.EffectiveTaxRateBps.
	BaselinePlanMaxEffectiveTaxRateBps = 6000

	// BaselinePlanMaxNameBytes is the maximum trimmed UTF-8 byte length of
	// BaselineFinancialPlan.Name.
	BaselinePlanMaxNameBytes = 160

	// BaselinePlanMaxNotesBytes is the maximum trimmed UTF-8 byte length of
	// BaselineFinancialPlan.Notes.
	BaselinePlanMaxNotesBytes = 1024

	// BaselinePlanMaxLinkIDBytes is the maximum UTF-8 byte length of
	// BaselineObservationBindings.ScenarioID.
	BaselinePlanMaxLinkIDBytes = 128

	baselinePlanCollection         = "baselineplan"
	baselinePlanCurrentCollection  = "v1/baselineplan"
	baselinePlanRevisionCollection = "v1/baselineplanrev"
)

// ValidateBaselinePlanID checks that id is 1..64 ASCII bytes matching
// ^[a-zA-Z0-9][a-zA-Z0-9._:-]{0,63}$.
func ValidateBaselinePlanID(id string) error {
	if !householdGoalIDRe.MatchString(id) {
		return contractjson.Invalid(errors.New("id must match ^[a-zA-Z0-9][a-zA-Z0-9._:-]{0,63}$"))
	}
	return nil
}

// BaselinePlanStatus identifies the lifecycle state of a BaselineFinancialPlan.
type BaselinePlanStatus string

const (
	BaselinePlanStatusActive   BaselinePlanStatus = "active"
	BaselinePlanStatusArchived BaselinePlanStatus = "archived"
)

// IsValid reports whether s is active or archived.
func (s BaselinePlanStatus) IsValid() bool {
	return s == BaselinePlanStatusActive || s == BaselinePlanStatusArchived
}

// String returns the canonical wire string for s.
func (s BaselinePlanStatus) String() string { return string(s) }

// BaselineBudgetCashMode selects how household cash is bound during evaluation.
type BaselineBudgetCashMode string

const (
	BaselineBudgetCashModeLive               BaselineBudgetCashMode = "live_budget_cash"
	BaselineBudgetCashModeLatestMonthlyClose BaselineBudgetCashMode = "latest_monthly_close"
	BaselineBudgetCashModeNone               BaselineBudgetCashMode = "none"
)

// IsValid reports whether m is live_budget_cash, latest_monthly_close, or none.
func (m BaselineBudgetCashMode) IsValid() bool {
	switch m {
	case BaselineBudgetCashModeLive, BaselineBudgetCashModeLatestMonthlyClose, BaselineBudgetCashModeNone:
		return true
	default:
		return false
	}
}

// String returns the canonical wire string for m.
func (m BaselineBudgetCashMode) String() string { return string(m) }

// BaselineCashFlowSourceMode selects whether monthly income or expenses derive
// from recurring Budget entries or strictly from user-selected assumptions.
type BaselineCashFlowSourceMode string

const (
	BaselineCashFlowSourceBudgetRecurring BaselineCashFlowSourceMode = "budget_recurring"
	BaselineCashFlowSourceAssumptionOnly  BaselineCashFlowSourceMode = "assumption_only"
)

// IsValid reports whether m is budget_recurring or assumption_only.
func (m BaselineCashFlowSourceMode) IsValid() bool {
	return m == BaselineCashFlowSourceBudgetRecurring || m == BaselineCashFlowSourceAssumptionOnly
}

// String returns the canonical wire string for m.
func (m BaselineCashFlowSourceMode) String() string { return string(m) }

// BaselineObservedFlowSource labels the provenance of an evaluated monthly
// cash-flow figure without obscuring observed vs assumed inputs.
type BaselineObservedFlowSource string

const (
	BaselineFlowSourceObservedBudget BaselineObservedFlowSource = "observed_budget"
	BaselineFlowSourceAssumed        BaselineObservedFlowSource = "assumed"
	BaselineFlowSourceUnknown        BaselineObservedFlowSource = "unknown"
)

// IsValid reports whether s is observed_budget, assumed, or unknown.
func (s BaselineObservedFlowSource) IsValid() bool {
	return s == BaselineFlowSourceObservedBudget || s == BaselineFlowSourceAssumed || s == BaselineFlowSourceUnknown
}

// String returns the canonical wire string for s.
func (s BaselineObservedFlowSource) String() string { return string(s) }

// BaselineDiagnosticCode classifies baseline plan staleness and completeness issues.
type BaselineDiagnosticCode string

const (
	BaselineDiagnosticStaleAssumptions   BaselineDiagnosticCode = "stale_assumptions"
	BaselineDiagnosticMissingAssumption  BaselineDiagnosticCode = "missing_assumption"
	BaselineDiagnosticStaleObservation   BaselineDiagnosticCode = "stale_observation"
	BaselineDiagnosticMissingObservation BaselineDiagnosticCode = "missing_observation"
)

// BaselineDiagnosticSeverity classifies the severity of a BaselineDiagnostic.
type BaselineDiagnosticSeverity string

const (
	BaselineDiagnosticSeverityWarning BaselineDiagnosticSeverity = "warning"
	BaselineDiagnosticSeverityError   BaselineDiagnosticSeverity = "error"
	BaselineDiagnosticSeverityInfo    BaselineDiagnosticSeverity = "info"
)

// BaselineCompleteness reports whether all bound observations and required
// assumptions were available for evaluation.
type BaselineCompleteness string

const (
	BaselineCompletenessComplete BaselineCompleteness = "complete"
	BaselineCompletenessPartial  BaselineCompleteness = "partial"
)

// BaselineObservationBindings holds pointers to authoritative household records
// and never stores persisted balance snapshots.
type BaselineObservationBindings struct {
	ScenarioID                      string                     `json:"scenarioId,omitempty"`
	BudgetCashMode                  BaselineBudgetCashMode     `json:"budgetCashMode"`
	BindAllActiveInvestmentAccounts bool                       `json:"bindAllActiveInvestmentAccounts,omitempty"`
	InvestmentAccountIDs            []string                   `json:"investmentAccountIds,omitempty"`
	BindAllActiveLoans              bool                       `json:"bindAllActiveLoans,omitempty"`
	LenderLoanIDs                   []string                   `json:"lenderLoanIds,omitempty"`
	BindAllActiveProperties         bool                       `json:"bindAllActiveProperties,omitempty"`
	RealEstatePropertyIDs           []string                   `json:"realEstatePropertyIds,omitempty"`
	BindAllActiveOtherAssets        bool                       `json:"bindAllActiveOtherAssets,omitempty"`
	OtherAssetIDs                   []string                   `json:"otherAssetIds,omitempty"`
	BindAllActiveGoals              bool                       `json:"bindAllActiveGoals,omitempty"`
	GoalIDs                         []string                   `json:"goalIds,omitempty"`
	BindAllPlannedLifeEvents        bool                       `json:"bindAllPlannedLifeEvents,omitempty"`
	LifeEventIDs                    []string                   `json:"lifeEventIds,omitempty"`
	IncomeSource                    BaselineCashFlowSourceMode `json:"incomeSource"`
	ExpenseSource                   BaselineCashFlowSourceMode `json:"expenseSource"`
}

// UnmarshalJSON strictly decodes and canonicalizes BaselineObservationBindings.
func (b *BaselineObservationBindings) UnmarshalJSON(raw []byte) error {
	var wire struct {
		ScenarioID                      *string                    `json:"scenarioId,omitempty"`
		BudgetCashMode                  BaselineBudgetCashMode     `json:"budgetCashMode"`
		BindAllActiveInvestmentAccounts *bool                      `json:"bindAllActiveInvestmentAccounts,omitempty"`
		InvestmentAccountIDs            json.RawMessage            `json:"investmentAccountIds,omitempty"`
		BindAllActiveLoans              *bool                      `json:"bindAllActiveLoans,omitempty"`
		LenderLoanIDs                   json.RawMessage            `json:"lenderLoanIds,omitempty"`
		BindAllActiveProperties         *bool                      `json:"bindAllActiveProperties,omitempty"`
		RealEstatePropertyIDs           json.RawMessage            `json:"realEstatePropertyIds,omitempty"`
		BindAllActiveOtherAssets        *bool                      `json:"bindAllActiveOtherAssets,omitempty"`
		OtherAssetIDs                   json.RawMessage            `json:"otherAssetIds,omitempty"`
		BindAllActiveGoals              *bool                      `json:"bindAllActiveGoals,omitempty"`
		GoalIDs                         json.RawMessage            `json:"goalIds,omitempty"`
		BindAllPlannedLifeEvents        *bool                      `json:"bindAllPlannedLifeEvents,omitempty"`
		LifeEventIDs                    json.RawMessage            `json:"lifeEventIds,omitempty"`
		IncomeSource                    BaselineCashFlowSourceMode `json:"incomeSource"`
		ExpenseSource                   BaselineCashFlowSourceMode `json:"expenseSource"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	scenarioID, err := decodeOtherAssetOptionalString("scenarioId", wire.ScenarioID)
	if err != nil {
		return err
	}
	invIDs, err := decodeGoalStringSlice("investmentAccountIds", wire.InvestmentAccountIDs)
	if err != nil {
		return err
	}
	loanIDs, err := decodeGoalStringSlice("lenderLoanIds", wire.LenderLoanIDs)
	if err != nil {
		return err
	}
	propIDs, err := decodeGoalStringSlice("realEstatePropertyIds", wire.RealEstatePropertyIDs)
	if err != nil {
		return err
	}
	otherIDs, err := decodeGoalStringSlice("otherAssetIds", wire.OtherAssetIDs)
	if err != nil {
		return err
	}
	goalIDs, err := decodeGoalStringSlice("goalIds", wire.GoalIDs)
	if err != nil {
		return err
	}
	lifeEventIDs, err := decodeGoalStringSlice("lifeEventIds", wire.LifeEventIDs)
	if err != nil {
		return err
	}
	boolVal := func(p *bool) bool {
		if p == nil {
			return false
		}
		return *p
	}
	decoded := BaselineObservationBindings{
		ScenarioID:                      scenarioID,
		BudgetCashMode:                  wire.BudgetCashMode,
		BindAllActiveInvestmentAccounts: boolVal(wire.BindAllActiveInvestmentAccounts),
		InvestmentAccountIDs:            invIDs,
		BindAllActiveLoans:              boolVal(wire.BindAllActiveLoans),
		LenderLoanIDs:                   loanIDs,
		BindAllActiveProperties:         boolVal(wire.BindAllActiveProperties),
		RealEstatePropertyIDs:           propIDs,
		BindAllActiveOtherAssets:        boolVal(wire.BindAllActiveOtherAssets),
		OtherAssetIDs:                   otherIDs,
		BindAllActiveGoals:              boolVal(wire.BindAllActiveGoals),
		GoalIDs:                         goalIDs,
		BindAllPlannedLifeEvents:        boolVal(wire.BindAllPlannedLifeEvents),
		LifeEventIDs:                    lifeEventIDs,
		IncomeSource:                    wire.IncomeSource,
		ExpenseSource:                   wire.ExpenseSource,
	}
	canon, err := decoded.Canonical()
	if err != nil {
		return err
	}
	*b = canon
	return nil
}

// Validate checks BaselineObservationBindings invariants without mutating b.
func (b BaselineObservationBindings) Validate() error {
	_, err := b.Canonical()
	return err
}

// Canonical validates b and returns a cloned copy with sorted unique ID slices.
func (b BaselineObservationBindings) Canonical() (BaselineObservationBindings, error) {
	if b.ScenarioID != "" {
		if !inventoryLabel(b.ScenarioID) || len(b.ScenarioID) > BaselinePlanMaxLinkIDBytes {
			return BaselineObservationBindings{}, contractjson.At("scenarioId", fmt.Errorf("scenarioId must be a valid label of at most %d bytes", BaselinePlanMaxLinkIDBytes))
		}
	}
	if !b.BudgetCashMode.IsValid() {
		return BaselineObservationBindings{}, contractjson.At("budgetCashMode", errors.New("budgetCashMode must be live_budget_cash, latest_monthly_close, or none"))
	}
	invIDs, err := canonicalizeBaselineInventoryIDs("investmentAccountIds", b.InvestmentAccountIDs)
	if err != nil {
		return BaselineObservationBindings{}, err
	}
	loanIDs, err := canonicalizeBaselineInventoryIDs("lenderLoanIds", b.LenderLoanIDs)
	if err != nil {
		return BaselineObservationBindings{}, err
	}
	propIDs, err := canonicalizeBaselineInventoryIDs("realEstatePropertyIds", b.RealEstatePropertyIDs)
	if err != nil {
		return BaselineObservationBindings{}, err
	}
	otherIDs, err := canonicalizeBaselineInventoryIDs("otherAssetIds", b.OtherAssetIDs)
	if err != nil {
		return BaselineObservationBindings{}, err
	}
	goalIDs, err := canonicalizeBaselineRecordIDs("goalIds", b.GoalIDs)
	if err != nil {
		return BaselineObservationBindings{}, err
	}
	lifeEventIDs, err := canonicalizeBaselineRecordIDs("lifeEventIds", b.LifeEventIDs)
	if err != nil {
		return BaselineObservationBindings{}, err
	}
	if !b.IncomeSource.IsValid() {
		return BaselineObservationBindings{}, contractjson.At("incomeSource", errors.New("incomeSource must be budget_recurring or assumption_only"))
	}
	if !b.ExpenseSource.IsValid() {
		return BaselineObservationBindings{}, contractjson.At("expenseSource", errors.New("expenseSource must be budget_recurring or assumption_only"))
	}
	return BaselineObservationBindings{
		ScenarioID:                      b.ScenarioID,
		BudgetCashMode:                  b.BudgetCashMode,
		BindAllActiveInvestmentAccounts: b.BindAllActiveInvestmentAccounts,
		InvestmentAccountIDs:            invIDs,
		BindAllActiveLoans:              b.BindAllActiveLoans,
		LenderLoanIDs:                   loanIDs,
		BindAllActiveProperties:         b.BindAllActiveProperties,
		RealEstatePropertyIDs:           propIDs,
		BindAllActiveOtherAssets:        b.BindAllActiveOtherAssets,
		OtherAssetIDs:                   otherIDs,
		BindAllActiveGoals:              b.BindAllActiveGoals,
		GoalIDs:                         goalIDs,
		BindAllPlannedLifeEvents:        b.BindAllPlannedLifeEvents,
		LifeEventIDs:                    lifeEventIDs,
		IncomeSource:                    b.IncomeSource,
		ExpenseSource:                   b.ExpenseSource,
	}, nil
}

// BaselineReturnAssumptions defines optional sleeve-level expected annual nominal
// return rates in integer basis points (each in [-2000, 3000]). Nil entries stay
// visibly missing and are never silently defaulted.
type BaselineReturnAssumptions struct {
	CashBps                   *int `json:"cashBps,omitempty"`
	TaxableBrokerageBps       *int `json:"taxableBrokerageBps,omitempty"`
	TaxDeferredBps            *int `json:"taxDeferredBps,omitempty"`
	TaxFreeRothBps            *int `json:"taxFreeRothBps,omitempty"`
	Education529Bps           *int `json:"education529Bps,omitempty"`
	RealEstateAppreciationBps *int `json:"realEstateAppreciationBps,omitempty"`
}

// UnmarshalJSON strictly decodes and validates BaselineReturnAssumptions.
func (r *BaselineReturnAssumptions) UnmarshalJSON(raw []byte) error {
	type wire BaselineReturnAssumptions
	var decoded wire
	if err := contractjson.Object(raw, &decoded); err != nil {
		return err
	}
	canon, err := BaselineReturnAssumptions(decoded).Canonical()
	if err != nil {
		return err
	}
	*r = canon
	return nil
}

// Validate checks all populated sleeve return rates without mutating r.
func (r BaselineReturnAssumptions) Validate() error {
	_, err := r.Canonical()
	return err
}

// Canonical validates and deep-clones r.
func (r BaselineReturnAssumptions) Canonical() (BaselineReturnAssumptions, error) {
	check := func(field string, ptr *int) (*int, error) {
		if ptr == nil {
			return nil, nil
		}
		if *ptr < BaselinePlanMinReturnBps || *ptr > BaselinePlanMaxReturnBps {
			return nil, contractjson.At(field, fmt.Errorf("%s must be an integer between %d and %d", field, BaselinePlanMinReturnBps, BaselinePlanMaxReturnBps))
		}
		cp := *ptr
		return &cp, nil
	}
	cash, err := check("cashBps", r.CashBps)
	if err != nil {
		return BaselineReturnAssumptions{}, err
	}
	taxable, err := check("taxableBrokerageBps", r.TaxableBrokerageBps)
	if err != nil {
		return BaselineReturnAssumptions{}, err
	}
	taxDef, err := check("taxDeferredBps", r.TaxDeferredBps)
	if err != nil {
		return BaselineReturnAssumptions{}, err
	}
	roth, err := check("taxFreeRothBps", r.TaxFreeRothBps)
	if err != nil {
		return BaselineReturnAssumptions{}, err
	}
	edu529, err := check("education529Bps", r.Education529Bps)
	if err != nil {
		return BaselineReturnAssumptions{}, err
	}
	reApprec, err := check("realEstateAppreciationBps", r.RealEstateAppreciationBps)
	if err != nil {
		return BaselineReturnAssumptions{}, err
	}
	return BaselineReturnAssumptions{
		CashBps:                   cash,
		TaxableBrokerageBps:       taxable,
		TaxDeferredBps:            taxDef,
		TaxFreeRothBps:            roth,
		Education529Bps:           edu529,
		RealEstateAppreciationBps: reApprec,
	}, nil
}

// ReturnForInvestmentAccountKind returns the canonical sleeve field name and
// configured return rate pointer for an InvestmentAccount.Kind value.
func (r BaselineReturnAssumptions) ReturnForInvestmentAccountKind(kind string) (string, *int) {
	switch kind {
	case "401k", "403b", "457b", "traditional-ira":
		return "expectedReturnsBps.taxDeferredBps", r.TaxDeferredBps
	case "roth-ira", "hsa":
		return "expectedReturnsBps.taxFreeRothBps", r.TaxFreeRothBps
	case "529":
		return "expectedReturnsBps.education529Bps", r.Education529Bps
	default:
		return "expectedReturnsBps.taxableBrokerageBps", r.TaxableBrokerageBps
	}
}

// BaselinePlanAssumptions captures user-selected forward planning assumptions.
// These remain strictly immutable when authoritative household observations refresh.
type BaselinePlanAssumptions struct {
	AssumptionsReviewedAt         string                    `json:"assumptionsReviewedAt"`
	MaxAssumptionAgeDays          int                       `json:"maxAssumptionAgeDays,omitempty"`
	MaxObservationAgeDays         int                       `json:"maxObservationAgeDays,omitempty"`
	HorizonMonths                 int                       `json:"horizonMonths"`
	InflationBps                  *int                      `json:"inflationBps,omitempty"`
	ExpectedReturnsBps            BaselineReturnAssumptions `json:"expectedReturnsBps"`
	AssumedMonthlyIncome          *USD                      `json:"assumedMonthlyIncome,omitempty"`
	AssumedMonthlyExpenses        *USD                      `json:"assumedMonthlyExpenses,omitempty"`
	AssumedMonthlyDebtService     *USD                      `json:"assumedMonthlyDebtService,omitempty"`
	AssumedMonthlySavingsCapacity *USD                      `json:"assumedMonthlySavingsCapacity,omitempty"`
	EffectiveTaxRateBps           *int                      `json:"effectiveTaxRateBps,omitempty"`
	FilingStatus                  string                    `json:"filingStatus,omitempty"`
}

// EffectiveMaxAssumptionAgeDays returns MaxAssumptionAgeDays, defaulting 0 to 180.
func (a BaselinePlanAssumptions) EffectiveMaxAssumptionAgeDays() int {
	if a.MaxAssumptionAgeDays <= 0 {
		return BaselinePlanDefaultMaxAssumptionAgeDays
	}
	return a.MaxAssumptionAgeDays
}

// EffectiveMaxObservationAgeDays returns MaxObservationAgeDays, defaulting 0 to 45.
func (a BaselinePlanAssumptions) EffectiveMaxObservationAgeDays() int {
	if a.MaxObservationAgeDays <= 0 {
		return BaselinePlanDefaultMaxObservationAgeDays
	}
	return a.MaxObservationAgeDays
}

// UnmarshalJSON strictly decodes and canonicalizes BaselinePlanAssumptions.
func (a *BaselinePlanAssumptions) UnmarshalJSON(raw []byte) error {
	var wire struct {
		AssumptionsReviewedAt         string                     `json:"assumptionsReviewedAt"`
		MaxAssumptionAgeDays          *int                       `json:"maxAssumptionAgeDays,omitempty"`
		MaxObservationAgeDays         *int                       `json:"maxObservationAgeDays,omitempty"`
		HorizonMonths                 *int                       `json:"horizonMonths"`
		InflationBps                  *int                       `json:"inflationBps,omitempty"`
		ExpectedReturnsBps            *BaselineReturnAssumptions `json:"expectedReturnsBps,omitempty"`
		AssumedMonthlyIncome          *USD                       `json:"assumedMonthlyIncome,omitempty"`
		AssumedMonthlyExpenses        *USD                       `json:"assumedMonthlyExpenses,omitempty"`
		AssumedMonthlyDebtService     *USD                       `json:"assumedMonthlyDebtService,omitempty"`
		AssumedMonthlySavingsCapacity *USD                       `json:"assumedMonthlySavingsCapacity,omitempty"`
		EffectiveTaxRateBps           *int                       `json:"effectiveTaxRateBps,omitempty"`
		FilingStatus                  *string                    `json:"filingStatus,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	maxAssumpAge := BaselinePlanDefaultMaxAssumptionAgeDays
	if wire.MaxAssumptionAgeDays != nil {
		if *wire.MaxAssumptionAgeDays < 1 || *wire.MaxAssumptionAgeDays > BaselinePlanMaxAssumptionAgeDays {
			return contractjson.At("maxAssumptionAgeDays", fmt.Errorf("maxAssumptionAgeDays must be an integer between 1 and %d", BaselinePlanMaxAssumptionAgeDays))
		}
		maxAssumpAge = *wire.MaxAssumptionAgeDays
	}
	maxObsAge := BaselinePlanDefaultMaxObservationAgeDays
	if wire.MaxObservationAgeDays != nil {
		if *wire.MaxObservationAgeDays < 1 || *wire.MaxObservationAgeDays > BaselinePlanMaxObservationAgeDays {
			return contractjson.At("maxObservationAgeDays", fmt.Errorf("maxObservationAgeDays must be an integer between 1 and %d", BaselinePlanMaxObservationAgeDays))
		}
		maxObsAge = *wire.MaxObservationAgeDays
	}
	if wire.HorizonMonths == nil {
		return contractjson.At("horizonMonths", errors.New("horizonMonths is required"))
	}
	var ret BaselineReturnAssumptions
	if wire.ExpectedReturnsBps != nil {
		ret = *wire.ExpectedReturnsBps
	}
	filingStatus, err := decodeOtherAssetOptionalString("filingStatus", wire.FilingStatus)
	if err != nil {
		return err
	}
	decoded := BaselinePlanAssumptions{
		AssumptionsReviewedAt:         wire.AssumptionsReviewedAt,
		MaxAssumptionAgeDays:          maxAssumpAge,
		MaxObservationAgeDays:         maxObsAge,
		HorizonMonths:                 *wire.HorizonMonths,
		InflationBps:                  wire.InflationBps,
		ExpectedReturnsBps:            ret,
		AssumedMonthlyIncome:          wire.AssumedMonthlyIncome,
		AssumedMonthlyExpenses:        wire.AssumedMonthlyExpenses,
		AssumedMonthlyDebtService:     wire.AssumedMonthlyDebtService,
		AssumedMonthlySavingsCapacity: wire.AssumedMonthlySavingsCapacity,
		EffectiveTaxRateBps:           wire.EffectiveTaxRateBps,
		FilingStatus:                  filingStatus,
	}
	canon, err := decoded.Canonical()
	if err != nil {
		return err
	}
	*a = canon
	return nil
}

// Validate checks BaselinePlanAssumptions invariants without mutating a.
func (a BaselinePlanAssumptions) Validate() error {
	_, err := a.Canonical()
	return err
}

// Canonical validates a, defaults zero MaxAssumptionAgeDays/MaxObservationAgeDays
// to 180/45, and returns a deep-cloned copy. Nil InflationBps and nil return
// sleeves remain nil and are never fabricated.
func (a BaselinePlanAssumptions) Canonical() (BaselinePlanAssumptions, error) {
	if err := validateGoalCivilDate(a.AssumptionsReviewedAt); err != nil {
		return BaselinePlanAssumptions{}, contractjson.At("assumptionsReviewedAt", err)
	}
	maxAssumpAge := a.MaxAssumptionAgeDays
	if maxAssumpAge == 0 {
		maxAssumpAge = BaselinePlanDefaultMaxAssumptionAgeDays
	}
	if maxAssumpAge < 1 || maxAssumpAge > BaselinePlanMaxAssumptionAgeDays {
		return BaselinePlanAssumptions{}, contractjson.At("maxAssumptionAgeDays", fmt.Errorf("maxAssumptionAgeDays must be an integer between 1 and %d", BaselinePlanMaxAssumptionAgeDays))
	}
	maxObsAge := a.MaxObservationAgeDays
	if maxObsAge == 0 {
		maxObsAge = BaselinePlanDefaultMaxObservationAgeDays
	}
	if maxObsAge < 1 || maxObsAge > BaselinePlanMaxObservationAgeDays {
		return BaselinePlanAssumptions{}, contractjson.At("maxObservationAgeDays", fmt.Errorf("maxObservationAgeDays must be an integer between 1 and %d", BaselinePlanMaxObservationAgeDays))
	}
	if a.HorizonMonths < 1 || a.HorizonMonths > BaselinePlanMaxHorizonMonths {
		return BaselinePlanAssumptions{}, contractjson.At("horizonMonths", fmt.Errorf("horizonMonths must be an integer between 1 and %d", BaselinePlanMaxHorizonMonths))
	}
	var inflation *int
	if a.InflationBps != nil {
		if *a.InflationBps < BaselinePlanMinInflationBps || *a.InflationBps > BaselinePlanMaxInflationBps {
			return BaselinePlanAssumptions{}, contractjson.At("inflationBps", fmt.Errorf("inflationBps must be an integer between %d and %d", BaselinePlanMinInflationBps, BaselinePlanMaxInflationBps))
		}
		cp := *a.InflationBps
		inflation = &cp
	}
	returns, err := a.ExpectedReturnsBps.Canonical()
	if err != nil {
		return BaselinePlanAssumptions{}, contractjson.At("expectedReturnsBps", err)
	}
	cloneNonNegUSD := func(field string, ptr *USD) (*USD, error) {
		if ptr == nil {
			return nil, nil
		}
		if ptr.Cents() < 0 {
			return nil, contractjson.At(field, fmt.Errorf("%s must be >= $0.00", field))
		}
		cp := *ptr
		return &cp, nil
	}
	inc, err := cloneNonNegUSD("assumedMonthlyIncome", a.AssumedMonthlyIncome)
	if err != nil {
		return BaselinePlanAssumptions{}, err
	}
	exp, err := cloneNonNegUSD("assumedMonthlyExpenses", a.AssumedMonthlyExpenses)
	if err != nil {
		return BaselinePlanAssumptions{}, err
	}
	debt, err := cloneNonNegUSD("assumedMonthlyDebtService", a.AssumedMonthlyDebtService)
	if err != nil {
		return BaselinePlanAssumptions{}, err
	}
	var capOverride *USD
	if a.AssumedMonthlySavingsCapacity != nil {
		cp := *a.AssumedMonthlySavingsCapacity
		capOverride = &cp
	}
	var effTax *int
	if a.EffectiveTaxRateBps != nil {
		if *a.EffectiveTaxRateBps < 0 || *a.EffectiveTaxRateBps > BaselinePlanMaxEffectiveTaxRateBps {
			return BaselinePlanAssumptions{}, contractjson.At("effectiveTaxRateBps", fmt.Errorf("effectiveTaxRateBps must be an integer between 0 and %d", BaselinePlanMaxEffectiveTaxRateBps))
		}
		cp := *a.EffectiveTaxRateBps
		effTax = &cp
	}
	if !IsValidLifeEventFilingStatus(a.FilingStatus) {
		return BaselinePlanAssumptions{}, contractjson.At("filingStatus", errors.New("filingStatus must be single, married_joint, married_separate, head_of_household, or qualifying_surviving_spouse"))
	}
	return BaselinePlanAssumptions{
		AssumptionsReviewedAt:         a.AssumptionsReviewedAt,
		MaxAssumptionAgeDays:          maxAssumpAge,
		MaxObservationAgeDays:         maxObsAge,
		HorizonMonths:                 a.HorizonMonths,
		InflationBps:                  inflation,
		ExpectedReturnsBps:            returns,
		AssumedMonthlyIncome:          inc,
		AssumedMonthlyExpenses:        exp,
		AssumedMonthlyDebtService:     debt,
		AssumedMonthlySavingsCapacity: capOverride,
		EffectiveTaxRateBps:           effTax,
		FilingStatus:                  a.FilingStatus,
	}, nil
}

// BaselineFinancialPlan is the canonical C0 versioned baseline financial plan
// payload separating authoritative observation bindings from forward assumptions.
type BaselineFinancialPlan struct {
	ID          string                      `json:"id"`
	Name        string                      `json:"name"`
	Status      BaselinePlanStatus          `json:"status"`
	Bindings    BaselineObservationBindings `json:"bindings"`
	Assumptions BaselinePlanAssumptions     `json:"assumptions"`
	Notes       string                      `json:"notes,omitempty"`
}

// UnmarshalJSON strictly decodes and canonicalizes BaselineFinancialPlan.
func (p *BaselineFinancialPlan) UnmarshalJSON(raw []byte) error {
	var wire struct {
		ID          string                      `json:"id"`
		Name        string                      `json:"name"`
		Status      BaselinePlanStatus          `json:"status"`
		Bindings    BaselineObservationBindings `json:"bindings"`
		Assumptions BaselinePlanAssumptions     `json:"assumptions"`
		Notes       string                      `json:"notes,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	decoded := BaselineFinancialPlan{
		ID:          wire.ID,
		Name:        wire.Name,
		Status:      wire.Status,
		Bindings:    wire.Bindings,
		Assumptions: wire.Assumptions,
		Notes:       wire.Notes,
	}
	canon, err := decoded.Canonical()
	if err != nil {
		return err
	}
	*p = canon
	return nil
}

// Validate checks all BaselineFinancialPlan domain invariants and secret-scan
// rules without mutating p.
func (p BaselineFinancialPlan) Validate() error {
	_, err := p.Canonical()
	return err
}

// Canonical validates p and returns a deep-cloned canonical copy.
func (p BaselineFinancialPlan) Canonical() (BaselineFinancialPlan, error) {
	if err := ValidateBaselinePlanID(p.ID); err != nil {
		return BaselineFinancialPlan{}, contractjson.At("id", err)
	}
	name, err := normalizeGoalName(p.Name)
	if err != nil {
		return BaselineFinancialPlan{}, contractjson.At("name", err)
	}
	if err := ValidateNoSecretMaterial("name", name); err != nil {
		return BaselineFinancialPlan{}, err
	}
	if !p.Status.IsValid() {
		return BaselineFinancialPlan{}, contractjson.At("status", errors.New("status must be active or archived"))
	}
	bindings, err := p.Bindings.Canonical()
	if err != nil {
		return BaselineFinancialPlan{}, contractjson.At("bindings", err)
	}
	assumptions, err := p.Assumptions.Canonical()
	if err != nil {
		return BaselineFinancialPlan{}, contractjson.At("assumptions", err)
	}
	notes, err := normalizeGoalNotes(p.Notes)
	if err != nil {
		return BaselineFinancialPlan{}, err
	}
	return BaselineFinancialPlan{
		ID:          p.ID,
		Name:        name,
		Status:      p.Status,
		Bindings:    bindings,
		Assumptions: assumptions,
		Notes:       notes,
	}, nil
}

// SaveBaselinePlanRequest creates (expectedRevision omitted) or replaces
// (expectedRevision set to the observed C0 revision) a BaselineFinancialPlan.
type SaveBaselinePlanRequest struct {
	Payload          BaselineFinancialPlan `json:"payload"`
	EffectiveAt      string                `json:"effectiveAt"`
	ExpectedRevision Revision              `json:"expectedRevision,omitempty"`
	ActorEntityID    string                `json:"actorEntityId,omitempty"`
	SourceDocID      string                `json:"sourceDocId,omitempty"`
	ProposalID       string                `json:"proposalId,omitempty"`
}

// UnmarshalJSON strictly decodes SaveBaselinePlanRequest.
func (r *SaveBaselinePlanRequest) UnmarshalJSON(raw []byte) error {
	var wire struct {
		Payload          BaselineFinancialPlan `json:"payload"`
		EffectiveAt      string                `json:"effectiveAt"`
		ExpectedRevision *Revision             `json:"expectedRevision,omitempty"`
		ActorEntityID    *string               `json:"actorEntityId,omitempty"`
		SourceDocID      *string               `json:"sourceDocId,omitempty"`
		ProposalID       *string               `json:"proposalId,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	expectedRev, err := decodeOtherAssetOptionalRevision("expectedRevision", wire.ExpectedRevision)
	if err != nil {
		return err
	}
	actorID, err := decodeOtherAssetOptionalString("actorEntityId", wire.ActorEntityID)
	if err != nil {
		return err
	}
	sourceDocID, err := decodeOtherAssetOptionalString("sourceDocId", wire.SourceDocID)
	if err != nil {
		return err
	}
	proposalID, err := decodeOtherAssetOptionalString("proposalId", wire.ProposalID)
	if err != nil {
		return err
	}
	decoded := SaveBaselinePlanRequest{
		Payload:          wire.Payload,
		EffectiveAt:      wire.EffectiveAt,
		ExpectedRevision: expectedRev,
		ActorEntityID:    actorID,
		SourceDocID:      sourceDocID,
		ProposalID:       proposalID,
	}
	canon, err := decoded.Canonical()
	if err != nil {
		return err
	}
	*r = canon
	return nil
}

// Validate checks SaveBaselinePlanRequest fields without mutating r.
func (r SaveBaselinePlanRequest) Validate() error {
	_, err := r.Canonical()
	return err
}

// Canonical validates r and returns a copy with Payload canonicalized.
func (r SaveBaselinePlanRequest) Canonical() (SaveBaselinePlanRequest, error) {
	payload, err := r.Payload.Canonical()
	if err != nil {
		return SaveBaselinePlanRequest{}, contractjson.At("payload", err)
	}
	if err := validateOtherAssetEffectiveAt(r.EffectiveAt); err != nil {
		return SaveBaselinePlanRequest{}, contractjson.At("effectiveAt", err)
	}
	if !r.ExpectedRevision.IsEmpty() {
		if _, err := storage.ParseCanonicalRevision(r.ExpectedRevision.String()); err != nil {
			return SaveBaselinePlanRequest{}, contractjson.At("expectedRevision", err)
		}
	}
	if err := validateOtherAssetProvenanceID("actorEntityId", r.ActorEntityID); err != nil {
		return SaveBaselinePlanRequest{}, err
	}
	if err := validateOtherAssetProvenanceID("sourceDocId", r.SourceDocID); err != nil {
		return SaveBaselinePlanRequest{}, err
	}
	if err := validateOtherAssetProvenanceID("proposalId", r.ProposalID); err != nil {
		return SaveBaselinePlanRequest{}, err
	}
	out := r
	out.Payload = payload
	return out, nil
}

// GetBaselinePlanRequest retrieves a BaselineFinancialPlan envelope. When
// PlanID is omitted, resolves active "default" or the sole active baseline plan.
// When AsOf is supplied (YYYY-MM-DD), resolves bi-temporally from revision history.
type GetBaselinePlanRequest struct {
	PlanID string `json:"planId,omitempty"`
	AsOf   string `json:"asOf,omitempty"`
}

// UnmarshalJSON strictly decodes GetBaselinePlanRequest.
func (r *GetBaselinePlanRequest) UnmarshalJSON(raw []byte) error {
	var wire struct {
		PlanID *string `json:"planId,omitempty"`
		AsOf   *string `json:"asOf,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	planID, err := decodeOtherAssetOptionalString("planId", wire.PlanID)
	if err != nil {
		return err
	}
	asOf, err := decodeOtherAssetOptionalString("asOf", wire.AsOf)
	if err != nil {
		return err
	}
	decoded := GetBaselinePlanRequest{
		PlanID: planID,
		AsOf:   asOf,
	}
	if err := decoded.Validate(); err != nil {
		return err
	}
	*r = decoded
	return nil
}

// Validate checks optional PlanID and AsOf on GetBaselinePlanRequest.
func (r GetBaselinePlanRequest) Validate() error {
	if r.PlanID != "" {
		if err := ValidateBaselinePlanID(r.PlanID); err != nil {
			return contractjson.At("planId", err)
		}
	}
	if r.AsOf != "" {
		if err := validateOtherAssetEffectiveAt(r.AsOf); err != nil {
			return contractjson.At("asOf", err)
		}
	}
	return nil
}

// ListBaselinePlanRevisionsRequest lists the full append-only revision history
// for one BaselineFinancialPlan in ascending revision order. When PlanID is
// omitted, resolves active "default" or the sole active (or historical) plan.
type ListBaselinePlanRevisionsRequest struct {
	PlanID string `json:"planId,omitempty"`
}

// UnmarshalJSON strictly decodes ListBaselinePlanRevisionsRequest.
func (r *ListBaselinePlanRevisionsRequest) UnmarshalJSON(raw []byte) error {
	var wire struct {
		PlanID *string `json:"planId,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	planID, err := decodeOtherAssetOptionalString("planId", wire.PlanID)
	if err != nil {
		return err
	}
	decoded := ListBaselinePlanRevisionsRequest{PlanID: planID}
	if err := decoded.Validate(); err != nil {
		return err
	}
	*r = decoded
	return nil
}

// Validate checks optional PlanID on ListBaselinePlanRevisionsRequest.
func (r ListBaselinePlanRevisionsRequest) Validate() error {
	if r.PlanID != "" {
		if err := ValidateBaselinePlanID(r.PlanID); err != nil {
			return contractjson.At("planId", err)
		}
	}
	return nil
}

// ArchiveBaselinePlanRequest tombstones an active BaselineFinancialPlan using
// C0 optimistic concurrency and optional provenance metadata.
type ArchiveBaselinePlanRequest struct {
	ID               string   `json:"id"`
	EffectiveAt      string   `json:"effectiveAt"`
	ExpectedRevision Revision `json:"expectedRevision"`
	ActorEntityID    string   `json:"actorEntityId,omitempty"`
	SourceDocID      string   `json:"sourceDocId,omitempty"`
	ProposalID       string   `json:"proposalId,omitempty"`
}

// UnmarshalJSON strictly decodes ArchiveBaselinePlanRequest.
func (r *ArchiveBaselinePlanRequest) UnmarshalJSON(raw []byte) error {
	var wire struct {
		ID               string   `json:"id"`
		EffectiveAt      string   `json:"effectiveAt"`
		ExpectedRevision Revision `json:"expectedRevision"`
		ActorEntityID    *string  `json:"actorEntityId,omitempty"`
		SourceDocID      *string  `json:"sourceDocId,omitempty"`
		ProposalID       *string  `json:"proposalId,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	actorID, err := decodeOtherAssetOptionalString("actorEntityId", wire.ActorEntityID)
	if err != nil {
		return err
	}
	sourceDocID, err := decodeOtherAssetOptionalString("sourceDocId", wire.SourceDocID)
	if err != nil {
		return err
	}
	proposalID, err := decodeOtherAssetOptionalString("proposalId", wire.ProposalID)
	if err != nil {
		return err
	}
	decoded := ArchiveBaselinePlanRequest{
		ID:               wire.ID,
		EffectiveAt:      wire.EffectiveAt,
		ExpectedRevision: wire.ExpectedRevision,
		ActorEntityID:    actorID,
		SourceDocID:      sourceDocID,
		ProposalID:       proposalID,
	}
	if err := decoded.Validate(); err != nil {
		return err
	}
	*r = decoded
	return nil
}

// Validate checks ArchiveBaselinePlanRequest fields without mutating r.
func (r ArchiveBaselinePlanRequest) Validate() error {
	if err := ValidateBaselinePlanID(r.ID); err != nil {
		return contractjson.At("id", err)
	}
	if err := validateOtherAssetEffectiveAt(r.EffectiveAt); err != nil {
		return contractjson.At("effectiveAt", err)
	}
	if _, err := storage.ParseCanonicalRevision(r.ExpectedRevision.String()); err != nil {
		return contractjson.At("expectedRevision", err)
	}
	if err := validateOtherAssetProvenanceID("actorEntityId", r.ActorEntityID); err != nil {
		return err
	}
	if err := validateOtherAssetProvenanceID("sourceDocId", r.SourceDocID); err != nil {
		return err
	}
	if err := validateOtherAssetProvenanceID("proposalId", r.ProposalID); err != nil {
		return err
	}
	return nil
}

// EvaluateBaselinePlanRequest evaluates a maintained BaselineFinancialPlan as
// of AsOf inside a single read-only household snapshot without mutating plan
// revisions or user-selected assumptions.
type EvaluateBaselinePlanRequest struct {
	PlanID                 string               `json:"planId,omitempty"`
	AsOf                   string               `json:"asOf"`
	RealEstateMarketValues map[string]USD       `json:"realEstateMarketValues,omitempty"`
	SymbolPrices           map[string]UnitPrice `json:"symbolPrices,omitempty"`
	IncludeForecastReceipt bool                 `json:"includeForecastReceipt,omitempty"`
}

// UnmarshalJSON strictly decodes EvaluateBaselinePlanRequest.
func (r *EvaluateBaselinePlanRequest) UnmarshalJSON(raw []byte) error {
	var wire struct {
		PlanID                 *string         `json:"planId,omitempty"`
		AsOf                   string          `json:"asOf"`
		RealEstateMarketValues json.RawMessage `json:"realEstateMarketValues,omitempty"`
		SymbolPrices           json.RawMessage `json:"symbolPrices,omitempty"`
		IncludeForecastReceipt *bool           `json:"includeForecastReceipt,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	planID, err := decodeOtherAssetOptionalString("planId", wire.PlanID)
	if err != nil {
		return err
	}
	reValues, err := decodeStrictMap[USD](wire.RealEstateMarketValues)
	if err != nil {
		return contractjson.At("realEstateMarketValues", err)
	}
	symbolPrices, err := decodeStrictMap[UnitPrice](wire.SymbolPrices)
	if err != nil {
		return contractjson.At("symbolPrices", err)
	}
	includeReceipt := false
	if wire.IncludeForecastReceipt != nil {
		includeReceipt = *wire.IncludeForecastReceipt
	}
	decoded := EvaluateBaselinePlanRequest{
		PlanID:                 planID,
		AsOf:                   wire.AsOf,
		RealEstateMarketValues: reValues,
		SymbolPrices:           symbolPrices,
		IncludeForecastReceipt: includeReceipt,
	}
	canon, err := decoded.Canonical()
	if err != nil {
		return err
	}
	*r = canon
	return nil
}

// Validate checks EvaluateBaselinePlanRequest fields without mutating r.
func (r EvaluateBaselinePlanRequest) Validate() error {
	_, err := r.Canonical()
	return err
}

// Canonical validates r and returns a copy with normalized maps.
func (r EvaluateBaselinePlanRequest) Canonical() (EvaluateBaselinePlanRequest, error) {
	if r.PlanID != "" {
		if err := ValidateBaselinePlanID(r.PlanID); err != nil {
			return EvaluateBaselinePlanRequest{}, contractjson.At("planId", err)
		}
	}
	if err := validateInsurancePolicyCivilDate("asOf", r.AsOf); err != nil {
		return EvaluateBaselinePlanRequest{}, contractjson.At("asOf", err)
	}
	reValues, err := validateRiskSlugUSDMap("realEstateMarketValues", r.RealEstateMarketValues)
	if err != nil {
		return EvaluateBaselinePlanRequest{}, err
	}
	symbolPrices, err := validateRiskSymbolPrices(r.SymbolPrices)
	if err != nil {
		return EvaluateBaselinePlanRequest{}, err
	}
	return EvaluateBaselinePlanRequest{
		PlanID:                 r.PlanID,
		AsOf:                   r.AsOf,
		RealEstateMarketValues: reValues,
		SymbolPrices:           symbolPrices,
		IncludeForecastReceipt: r.IncludeForecastReceipt,
	}, nil
}

// BaselineObservedCashFlowLine pairs an exact-cent known/unknown monthly cash
// flow figure with its observed_budget, assumed, or unknown provenance label.
type BaselineObservedCashFlowLine struct {
	Amount Balance                    `json:"amount"`
	Source BaselineObservedFlowSource `json:"source"`
}

// BaselineObservedCashFlow summarizes the monthly cash-flow inputs and derived
// savings capacity materialized for a baseline plan evaluation.
type BaselineObservedCashFlow struct {
	MonthlyIncome                   BaselineObservedCashFlowLine `json:"monthlyIncome"`
	MonthlyExpenses                 BaselineObservedCashFlowLine `json:"monthlyExpenses"`
	MonthlyDebtService              BaselineObservedCashFlowLine `json:"monthlyDebtService"`
	AvailableMonthlySavingsCapacity BaselineObservedCashFlowLine `json:"availableMonthlySavingsCapacity"`
}

// BaselineDiagnostic describes a staleness or missing-input condition surfaced
// during BaselineFinancialPlan evaluation.
type BaselineDiagnostic struct {
	Code       BaselineDiagnosticCode     `json:"code"`
	Severity   BaselineDiagnosticSeverity `json:"severity"`
	SubjectRef string                     `json:"subjectRef"`
	Message    string                     `json:"message"`
}

// BaselineBoundRevision links a materialized baseline plan evaluation to one
// authoritative underlying household record revision.
type BaselineBoundRevision struct {
	Domain   string   `json:"domain"`
	ID       string   `json:"id"`
	Revision Revision `json:"revision"`
	AsOf     string   `json:"asOf,omitempty"`
}

// BaselinePlanReceipt provides a deterministic, reproducible cryptographic
// digest of a BaselineFinancialPlan evaluation separating user-selected
// assumptions (assumptionsDigest) from authoritative observations
// (observationsDigest, boundRevisions, householdStateDigest).
type BaselinePlanReceipt struct {
	ReceiptVersion       int                     `json:"receiptVersion"`
	EngineVersion        string                  `json:"engineVersion"`
	PlanID               string                  `json:"planId"`
	PlanRevision         Revision                `json:"planRevision"`
	AsOf                 string                  `json:"asOf"`
	HouseholdStateDigest string                  `json:"householdStateDigest"`
	BoundRevisions       []BaselineBoundRevision `json:"boundRevisions"`
	AssumptionsDigest    string                  `json:"assumptionsDigest"`
	ObservationsDigest   string                  `json:"observationsDigest"`
	IntegrityDigest      string                  `json:"integrityDigest"`
	ForecastReceipt      *ForecastReceipt        `json:"forecastReceipt,omitempty"`
}

// BaselinePlanEvaluationResult is the read-only materialization of a
// BaselineFinancialPlan against authoritative household observations as of AsOf.
type BaselinePlanEvaluationResult struct {
	Plan                 VersionedEnvelope[BaselineFinancialPlan] `json:"plan"`
	AsOf                 string                                   `json:"asOf"`
	Completeness         BaselineCompleteness                     `json:"completeness"`
	AssumptionsStale     bool                                     `json:"assumptionsStale"`
	AssumptionAgeDays    int                                      `json:"assumptionAgeDays"`
	ObservedBalanceSheet MonthlyCloseBalanceSheet                 `json:"observedBalanceSheet"`
	CashFlow             BaselineObservedCashFlow                 `json:"cashFlow"`
	BoundGoalIDs         []string                                 `json:"boundGoalIds"`
	BoundLifeEventIDs    []string                                 `json:"boundLifeEventIds"`
	MissingInputs        []string                                 `json:"missingInputs"`
	Diagnostics          []BaselineDiagnostic                     `json:"diagnostics"`
	Receipt              BaselinePlanReceipt                      `json:"receipt"`
}

func canonicalizeBaselineInventoryIDs(field string, ids []string) ([]string, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	seen := make(map[string]struct{}, len(ids))
	out := make([]string, 0, len(ids))
	for i, id := range ids {
		idx := strconv.Itoa(i)
		if !inventoryLabel(id) {
			return nil, contractjson.At(field, contractjson.At(idx, errors.New("id must be a nonempty label without surrounding whitespace or control characters")))
		}
		if _, dup := seen[id]; dup {
			return nil, contractjson.At(field, contractjson.At(idx, fmt.Errorf("duplicate id %q", id)))
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	slices.Sort(out)
	return slices.Clip(out), nil
}

func canonicalizeBaselineRecordIDs(field string, ids []string) ([]string, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	seen := make(map[string]struct{}, len(ids))
	out := make([]string, 0, len(ids))
	for i, id := range ids {
		idx := strconv.Itoa(i)
		if err := ValidateBaselinePlanID(id); err != nil {
			return nil, contractjson.At(field, contractjson.At(idx, err))
		}
		if _, dup := seen[id]; dup {
			return nil, contractjson.At(field, contractjson.At(idx, fmt.Errorf("duplicate id %q", id)))
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	slices.Sort(out)
	return slices.Clip(out), nil
}

func nonNilSortedStrings(in []string) []string {
	if len(in) == 0 {
		return []string{}
	}
	out := slices.Clone(in)
	slices.Sort(out)
	out = slices.Compact(out)
	if out == nil {
		return []string{}
	}
	return slices.Clip(out)
}

func baselinePlanTrimmedStringsJoined(ids []string) string {
	return strings.Join(ids, ", ")
}
