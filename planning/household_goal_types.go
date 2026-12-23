package planning

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/storage"
)

const (
	// HouseholdGoalSchemaVersion is the current VersionedEnvelope schemaVersion
	// for HouseholdGoal payloads.
	HouseholdGoalSchemaVersion = 1

	// HouseholdGoalMaxUSDCents is the inclusive upper bound ($1,000,000,000.00)
	// for HouseholdGoal.TargetAmount.
	HouseholdGoalMaxUSDCents int64 = 100_000_000_000

	// HouseholdGoalMaxNameBytes is the maximum trimmed UTF-8 byte length of HouseholdGoal.Name.
	HouseholdGoalMaxNameBytes = 160

	// HouseholdGoalMaxNotesBytes is the maximum trimmed UTF-8 byte length of HouseholdGoal.Notes.
	HouseholdGoalMaxNotesBytes = 1024

	// HouseholdGoalMaxFundingSources is the maximum number of funding sources on a HouseholdGoal.
	HouseholdGoalMaxFundingSources = 32

	// HouseholdGoalMaxPriorityRank is the inclusive upper bound for HouseholdGoal.PriorityRank.
	HouseholdGoalMaxPriorityRank = 1000

	// HouseholdGoalMaxOccurrenceCount is the inclusive upper bound for GoalRecurrence.OccurrenceCount.
	HouseholdGoalMaxOccurrenceCount = 1200

	// HouseholdGoalMinAnnualInflationBps is the inclusive lower bound (-5.00%) for GoalRecurrence.AnnualInflationBps.
	HouseholdGoalMinAnnualInflationBps = -500

	// HouseholdGoalMaxAnnualInflationBps is the inclusive upper bound (+20.00%) for GoalRecurrence.AnnualInflationBps.
	HouseholdGoalMaxAnnualInflationBps = 2000

	// HouseholdGoalMaxDelayMonths is the inclusive upper bound for GoalFlexibility.MaxDelayMonths.
	HouseholdGoalMaxDelayMonths = 360

	// HouseholdGoalMinAllocationBps is the inclusive lower bound (0.01%) for GoalFundingSource.AllocationBps.
	HouseholdGoalMinAllocationBps = 1

	// HouseholdGoalMaxAllocationBps is the inclusive upper bound (100.00%) for GoalFundingSource.AllocationBps.
	HouseholdGoalMaxAllocationBps = 10000

	// HouseholdGoalMinReturnBps is the inclusive lower bound (-20.00%) for GoalFundingSource.ExpectedAnnualReturnBps.
	HouseholdGoalMinReturnBps = -2000

	// HouseholdGoalMaxReturnBps is the inclusive upper bound (+30.00%) for GoalFundingSource.ExpectedAnnualReturnBps.
	HouseholdGoalMaxReturnBps = 3000

	// HouseholdGoalMaxSourceRefBytes is the maximum UTF-8 byte length of GoalFundingSource.SourceRef.
	HouseholdGoalMaxSourceRefBytes = 128

	// HouseholdGoalMinCivilYear is the inclusive lower civil year bound for goal dates.
	HouseholdGoalMinCivilYear = 1900

	// HouseholdGoalMaxCivilYear is the inclusive upper civil year bound for goal dates.
	HouseholdGoalMaxCivilYear = 2199

	// HouseholdGoalBudgetCashRef is the canonical sourceRef for budget_cash funding sources.
	HouseholdGoalBudgetCashRef = "household-cash"

	householdGoalCollection         = "householdgoal"
	householdGoalCurrentCollection  = "v1/householdgoal"
	householdGoalRevisionCollection = "v1/householdgoalrev"
)

var householdGoalIDRe = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._:-]{0,63}$`)

// ValidateHouseholdGoalID checks that id is 1..64 ASCII bytes matching
// ^[a-zA-Z0-9][a-zA-Z0-9._:-]{0,63}$.
func ValidateHouseholdGoalID(id string) error {
	if !householdGoalIDRe.MatchString(id) {
		return contractjson.Invalid(errors.New("id must match ^[a-zA-Z0-9][a-zA-Z0-9._:-]{0,63}$"))
	}
	return nil
}

// HouseholdGoalCategory identifies the canonical financial category of a HouseholdGoal.
type HouseholdGoalCategory string

const (
	GoalCategoryRetirement             HouseholdGoalCategory = "retirement"
	GoalCategoryEducation              HouseholdGoalCategory = "education"
	GoalCategoryHomePurchase           HouseholdGoalCategory = "home_purchase"
	GoalCategoryEmergencyReserve       HouseholdGoalCategory = "emergency_reserve"
	GoalCategoryGiftsMultigenerational HouseholdGoalCategory = "gifts_multigenerational"
	GoalCategoryDebtRepayment          HouseholdGoalCategory = "debt_repayment"
	GoalCategoryFamilySupport          HouseholdGoalCategory = "family_support"
	GoalCategoryDiscretionary          HouseholdGoalCategory = "discretionary"
)

// IsValid reports whether c is one of the 8 canonical HouseholdGoalCategory values.
func (c HouseholdGoalCategory) IsValid() bool {
	switch c {
	case GoalCategoryRetirement,
		GoalCategoryEducation,
		GoalCategoryHomePurchase,
		GoalCategoryEmergencyReserve,
		GoalCategoryGiftsMultigenerational,
		GoalCategoryDebtRepayment,
		GoalCategoryFamilySupport,
		GoalCategoryDiscretionary:
		return true
	default:
		return false
	}
}

// String returns the canonical wire string for c.
func (c HouseholdGoalCategory) String() string { return string(c) }

// HouseholdGoalStatus identifies the lifecycle state of a HouseholdGoal.
type HouseholdGoalStatus string

const (
	GoalStatusActive     HouseholdGoalStatus = "active"
	GoalStatusCompleted  HouseholdGoalStatus = "completed"
	GoalStatusDeferred   HouseholdGoalStatus = "deferred"
	GoalStatusCanceled   HouseholdGoalStatus = "canceled"
	GoalStatusSuperseded HouseholdGoalStatus = "superseded"
)

// IsValid reports whether s is one of the 5 canonical HouseholdGoalStatus values.
func (s HouseholdGoalStatus) IsValid() bool {
	switch s {
	case GoalStatusActive,
		GoalStatusCompleted,
		GoalStatusDeferred,
		GoalStatusCanceled,
		GoalStatusSuperseded:
		return true
	default:
		return false
	}
}

// String returns the canonical wire string for s.
func (s HouseholdGoalStatus) String() string { return string(s) }

// HouseholdGoalPriority identifies the competing-goal allocation tier.
type HouseholdGoalPriority string

const (
	GoalPriorityEssential    HouseholdGoalPriority = "essential"
	GoalPriorityImportant    HouseholdGoalPriority = "important"
	GoalPriorityAspirational HouseholdGoalPriority = "aspirational"
)

// IsValid reports whether p is essential, important, or aspirational.
func (p HouseholdGoalPriority) IsValid() bool {
	switch p {
	case GoalPriorityEssential, GoalPriorityImportant, GoalPriorityAspirational:
		return true
	default:
		return false
	}
}

// TierRank returns the canonical ascending priority tier rank (essential=1,
// important=2, aspirational=3, invalid=4).
func (p HouseholdGoalPriority) TierRank() int {
	switch p {
	case GoalPriorityEssential:
		return 1
	case GoalPriorityImportant:
		return 2
	case GoalPriorityAspirational:
		return 3
	default:
		return 4
	}
}

// String returns the canonical wire string for p.
func (p HouseholdGoalPriority) String() string { return string(p) }

// HouseholdGoalCadence distinguishes one-time from recurring goal obligations.
type HouseholdGoalCadence string

const (
	GoalCadenceOneTime   HouseholdGoalCadence = "one_time"
	GoalCadenceRecurring HouseholdGoalCadence = "recurring"
)

// IsValid reports whether c is one_time or recurring.
func (c HouseholdGoalCadence) IsValid() bool {
	return c == GoalCadenceOneTime || c == GoalCadenceRecurring
}

// String returns the canonical wire string for c.
func (c HouseholdGoalCadence) String() string { return string(c) }

// Canonical recurrence frequency tokens.
const (
	GoalRecurrenceMonthly   = "monthly"
	GoalRecurrenceQuarterly = "quarterly"
	GoalRecurrenceAnnual    = "annual"
)

// IsValidGoalRecurrenceFrequency reports whether freq is monthly, quarterly, or annual.
func IsValidGoalRecurrenceFrequency(freq string) bool {
	return freq == GoalRecurrenceMonthly || freq == GoalRecurrenceQuarterly || freq == GoalRecurrenceAnnual
}

// GoalRecurrenceStepMonths returns the exact month spacing (1, 3, or 12) for
// a canonical recurrence frequency, or 0 if invalid.
func GoalRecurrenceStepMonths(freq string) int {
	switch freq {
	case GoalRecurrenceMonthly:
		return 1
	case GoalRecurrenceQuarterly:
		return 3
	case GoalRecurrenceAnnual:
		return 12
	default:
		return 0
	}
}

// Canonical target amount basis tokens.
const (
	GoalTargetBasisNominal   = "nominal"
	GoalTargetBasisRealToday = "real_today"
)

// IsValidGoalTargetAmountBasis reports whether basis is nominal or real_today.
func IsValidGoalTargetAmountBasis(basis string) bool {
	return basis == GoalTargetBasisNominal || basis == GoalTargetBasisRealToday
}

// Canonical amount flexibility tokens.
const (
	GoalAmountFlexibilityFixed         = "fixed"
	GoalAmountFlexibilityFlexible      = "flexible"
	GoalAmountFlexibilityDiscretionary = "discretionary"
)

// IsValidGoalAmountFlexibility reports whether flex is fixed, flexible, or discretionary.
func IsValidGoalAmountFlexibility(flex string) bool {
	return flex == GoalAmountFlexibilityFixed || flex == GoalAmountFlexibilityFlexible || flex == GoalAmountFlexibilityDiscretionary
}

// Canonical timing flexibility tokens.
const (
	GoalTimingFlexibilityFixed          = "fixed"
	GoalTimingFlexibilityFlexibleMonths = "flexible_months"
	GoalTimingFlexibilityFlexibleYears  = "flexible_years"
)

// IsValidGoalTimingFlexibility reports whether flex is fixed, flexible_months, or flexible_years.
func IsValidGoalTimingFlexibility(flex string) bool {
	return flex == GoalTimingFlexibilityFixed || flex == GoalTimingFlexibilityFlexibleMonths || flex == GoalTimingFlexibilityFlexibleYears
}

// Canonical funding source kind tokens.
const (
	GoalFundingSourceInvestmentAccount     = "investment_account"
	GoalFundingSourceBudgetCash            = "budget_cash"
	GoalFundingSourceEnvelope              = "envelope"
	GoalFundingSourceSinkingFundBill       = "sinking_fund_bill"
	GoalFundingSourceRealEstateEquity      = "real_estate_equity"
	GoalFundingSourceOtherAsset            = "other_asset"
	GoalFundingSourceDedicatedCashOverride = "dedicated_cash_override"
)

// IsValidGoalFundingSourceKind reports whether kind is one of the 7 canonical funding source kinds.
func IsValidGoalFundingSourceKind(kind string) bool {
	switch kind {
	case GoalFundingSourceInvestmentAccount,
		GoalFundingSourceBudgetCash,
		GoalFundingSourceEnvelope,
		GoalFundingSourceSinkingFundBill,
		GoalFundingSourceRealEstateEquity,
		GoalFundingSourceOtherAsset,
		GoalFundingSourceDedicatedCashOverride:
		return true
	default:
		return false
	}
}

// GoalRecurrence defines the repetition schedule and per-year inflation rate
// for a recurring HouseholdGoal.
type GoalRecurrence struct {
	Frequency          string `json:"frequency"`
	OccurrenceCount    int    `json:"occurrenceCount"`
	AnnualInflationBps int    `json:"annualInflationBps,omitempty"`
}

// UnmarshalJSON strictly decodes and validates a GoalRecurrence JSON object.
func (r *GoalRecurrence) UnmarshalJSON(raw []byte) error {
	var wire struct {
		Frequency          string `json:"frequency"`
		OccurrenceCount    int    `json:"occurrenceCount"`
		AnnualInflationBps int    `json:"annualInflationBps,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	decoded := GoalRecurrence{
		Frequency:          wire.Frequency,
		OccurrenceCount:    wire.OccurrenceCount,
		AnnualInflationBps: wire.AnnualInflationBps,
	}
	if err := decoded.Validate(); err != nil {
		return err
	}
	*r = decoded
	return nil
}

// Validate checks GoalRecurrence invariants.
func (r GoalRecurrence) Validate() error {
	if !IsValidGoalRecurrenceFrequency(r.Frequency) {
		return contractjson.At("frequency", errors.New("frequency must be monthly, quarterly, or annual"))
	}
	if r.OccurrenceCount < 1 || r.OccurrenceCount > HouseholdGoalMaxOccurrenceCount {
		return contractjson.At("occurrenceCount", fmt.Errorf("occurrenceCount must be an integer between 1 and %d", HouseholdGoalMaxOccurrenceCount))
	}
	if r.AnnualInflationBps < HouseholdGoalMinAnnualInflationBps || r.AnnualInflationBps > HouseholdGoalMaxAnnualInflationBps {
		return contractjson.At("annualInflationBps", fmt.Errorf("annualInflationBps must be an integer between %d and %d", HouseholdGoalMinAnnualInflationBps, HouseholdGoalMaxAnnualInflationBps))
	}
	return nil
}

// GoalDateRange defines an inclusive earliest..latest YYYY-MM-DD window for a goal.
type GoalDateRange struct {
	Earliest string `json:"earliest"`
	Latest   string `json:"latest"`
}

// UnmarshalJSON strictly decodes and validates a GoalDateRange JSON object.
func (r *GoalDateRange) UnmarshalJSON(raw []byte) error {
	type wire GoalDateRange
	var decoded wire
	if err := contractjson.Object(raw, &decoded); err != nil {
		return err
	}
	out := GoalDateRange(decoded)
	if err := out.Validate(); err != nil {
		return err
	}
	*r = out
	return nil
}

// Validate checks earliest/latest civil dates and earliest <= latest.
func (r GoalDateRange) Validate() error {
	if err := validateGoalCivilDate(r.Earliest); err != nil {
		return contractjson.At("earliest", err)
	}
	if err := validateGoalCivilDate(r.Latest); err != nil {
		return contractjson.At("latest", err)
	}
	if r.Earliest > r.Latest {
		return contractjson.At("latest", errors.New("latest must be on or after earliest"))
	}
	return nil
}

// GoalFlexibility specifies acceptable target-amount and target-date tolerances.
type GoalFlexibility struct {
	AmountFlexibility   string `json:"amountFlexibility"`
	MinAcceptableAmount *USD   `json:"minAcceptableAmount,omitempty"`
	TimingFlexibility   string `json:"timingFlexibility"`
	MaxDelayMonths      int    `json:"maxDelayMonths,omitempty"`
}

// UnmarshalJSON strictly decodes and validates a GoalFlexibility JSON object.
func (f *GoalFlexibility) UnmarshalJSON(raw []byte) error {
	var wire struct {
		AmountFlexibility   string `json:"amountFlexibility"`
		MinAcceptableAmount *USD   `json:"minAcceptableAmount,omitempty"`
		TimingFlexibility   string `json:"timingFlexibility"`
		MaxDelayMonths      int    `json:"maxDelayMonths,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	decoded := GoalFlexibility{
		AmountFlexibility:   wire.AmountFlexibility,
		MinAcceptableAmount: wire.MinAcceptableAmount,
		TimingFlexibility:   wire.TimingFlexibility,
		MaxDelayMonths:      wire.MaxDelayMonths,
	}
	canon, err := decoded.canonical(Balance{})
	if err != nil {
		return err
	}
	*f = canon
	return nil
}

// Validate checks GoalFlexibility standalone invariants.
func (f GoalFlexibility) Validate() error {
	_, err := f.canonical(Balance{})
	return err
}

func (f GoalFlexibility) canonical(targetAmount Balance) (GoalFlexibility, error) {
	if !IsValidGoalAmountFlexibility(f.AmountFlexibility) {
		return GoalFlexibility{}, contractjson.At("amountFlexibility", errors.New("amountFlexibility must be fixed, flexible, or discretionary"))
	}
	if f.MinAcceptableAmount != nil {
		if err := validateGoalNonNegativeUSD("minAcceptableAmount", *f.MinAcceptableAmount); err != nil {
			return GoalFlexibility{}, err
		}
		if target, ok := targetAmount.Value(); ok && f.MinAcceptableAmount.Cents() > target.Cents() {
			return GoalFlexibility{}, contractjson.At("minAcceptableAmount", errors.New("minAcceptableAmount cannot exceed targetAmount"))
		}
	}
	if !IsValidGoalTimingFlexibility(f.TimingFlexibility) {
		return GoalFlexibility{}, contractjson.At("timingFlexibility", errors.New("timingFlexibility must be fixed, flexible_months, or flexible_years"))
	}
	if f.MaxDelayMonths < 0 || f.MaxDelayMonths > HouseholdGoalMaxDelayMonths {
		return GoalFlexibility{}, contractjson.At("maxDelayMonths", fmt.Errorf("maxDelayMonths must be an integer between 0 and %d", HouseholdGoalMaxDelayMonths))
	}
	if f.TimingFlexibility == GoalTimingFlexibilityFixed && f.MaxDelayMonths != 0 {
		return GoalFlexibility{}, contractjson.At("maxDelayMonths", errors.New("maxDelayMonths must be 0 when timingFlexibility is fixed"))
	}
	return GoalFlexibility{
		AmountFlexibility:   f.AmountFlexibility,
		MinAcceptableAmount: cloneOtherAssetUSD(f.MinAcceptableAmount),
		TimingFlexibility:   f.TimingFlexibility,
		MaxDelayMonths:      f.MaxDelayMonths,
	}, nil
}

// GoalFundingSource links a HouseholdGoal to one household resource or explicit
// dedicated cash override with an exact basis-point allocation share.
type GoalFundingSource struct {
	SourceKind                 string `json:"sourceKind"`
	SourceRef                  string `json:"sourceRef"`
	AllocationBps              int    `json:"allocationBps"`
	PlannedMonthlyContribution *USD   `json:"plannedMonthlyContribution,omitempty"`
	ExpectedAnnualReturnBps    *int   `json:"expectedAnnualReturnBps,omitempty"`
	OverrideBalance            *USD   `json:"overrideBalance,omitempty"`
}

// UnmarshalJSON strictly decodes and validates a GoalFundingSource JSON object.
// When allocationBps is omitted, it defaults to 10000 (100.00%).
func (s *GoalFundingSource) UnmarshalJSON(raw []byte) error {
	var wire struct {
		SourceKind                 string `json:"sourceKind"`
		SourceRef                  string `json:"sourceRef"`
		AllocationBps              *int   `json:"allocationBps,omitempty"`
		PlannedMonthlyContribution *USD   `json:"plannedMonthlyContribution,omitempty"`
		ExpectedAnnualReturnBps    *int   `json:"expectedAnnualReturnBps,omitempty"`
		OverrideBalance            *USD   `json:"overrideBalance,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	allocBps := HouseholdGoalMaxAllocationBps
	if wire.AllocationBps != nil {
		allocBps = *wire.AllocationBps
	}
	decoded := GoalFundingSource{
		SourceKind:                 wire.SourceKind,
		SourceRef:                  wire.SourceRef,
		AllocationBps:              allocBps,
		PlannedMonthlyContribution: wire.PlannedMonthlyContribution,
		ExpectedAnnualReturnBps:    wire.ExpectedAnnualReturnBps,
		OverrideBalance:            wire.OverrideBalance,
	}
	canon, err := decoded.Canonical()
	if err != nil {
		return err
	}
	*s = canon
	return nil
}

// Validate checks GoalFundingSource invariants without mutating s.
func (s GoalFundingSource) Validate() error {
	_, err := s.Canonical()
	return err
}

// Canonical validates s and returns a cloned copy with no aliased pointers.
func (s GoalFundingSource) Canonical() (GoalFundingSource, error) {
	if !IsValidGoalFundingSourceKind(s.SourceKind) {
		return GoalFundingSource{}, contractjson.At("sourceKind", errors.New("sourceKind must be investment_account, budget_cash, envelope, sinking_fund_bill, real_estate_equity, other_asset, or dedicated_cash_override"))
	}
	if err := validateGoalSourceRef(s.SourceKind, s.SourceRef); err != nil {
		return GoalFundingSource{}, contractjson.At("sourceRef", err)
	}
	if s.AllocationBps < HouseholdGoalMinAllocationBps || s.AllocationBps > HouseholdGoalMaxAllocationBps {
		return GoalFundingSource{}, contractjson.At("allocationBps", fmt.Errorf("allocationBps must be an integer between %d and %d", HouseholdGoalMinAllocationBps, HouseholdGoalMaxAllocationBps))
	}
	if s.PlannedMonthlyContribution != nil {
		if err := validateGoalNonNegativeUSD("plannedMonthlyContribution", *s.PlannedMonthlyContribution); err != nil {
			return GoalFundingSource{}, err
		}
	}
	if s.ExpectedAnnualReturnBps != nil {
		if *s.ExpectedAnnualReturnBps < HouseholdGoalMinReturnBps || *s.ExpectedAnnualReturnBps > HouseholdGoalMaxReturnBps {
			return GoalFundingSource{}, contractjson.At("expectedAnnualReturnBps", fmt.Errorf("expectedAnnualReturnBps must be an integer between %d and %d", HouseholdGoalMinReturnBps, HouseholdGoalMaxReturnBps))
		}
	}
	switch {
	case s.SourceKind == GoalFundingSourceDedicatedCashOverride && s.OverrideBalance == nil:
		return GoalFundingSource{}, contractjson.At("overrideBalance", errors.New("overrideBalance is required when sourceKind is dedicated_cash_override"))
	case s.SourceKind != GoalFundingSourceDedicatedCashOverride && s.OverrideBalance != nil:
		return GoalFundingSource{}, contractjson.At("overrideBalance", errors.New("overrideBalance is only permitted when sourceKind is dedicated_cash_override"))
	case s.OverrideBalance != nil:
		if err := validateGoalNonNegativeUSD("overrideBalance", *s.OverrideBalance); err != nil {
			return GoalFundingSource{}, err
		}
	}
	return GoalFundingSource{
		SourceKind:                 s.SourceKind,
		SourceRef:                  s.SourceRef,
		AllocationBps:              s.AllocationBps,
		PlannedMonthlyContribution: cloneOtherAssetUSD(s.PlannedMonthlyContribution),
		ExpectedAnnualReturnBps:    cloneIntPtr(s.ExpectedAnnualReturnBps),
		OverrideBalance:            cloneOtherAssetUSD(s.OverrideBalance),
	}, nil
}

// ResourceKey returns the canonical "<sourceKind>:<sourceRef>" resource key.
func (s GoalFundingSource) ResourceKey() string {
	return s.SourceKind + ":" + s.SourceRef
}

// GoalManualProgress records an explicit caller-supplied funding progress
// override tagged with its observation date.
type GoalManualProgress struct {
	Amount Balance `json:"amount"`
	AsOf   string  `json:"asOf"`
}

// UnmarshalJSON strictly decodes and validates a GoalManualProgress JSON object.
func (p *GoalManualProgress) UnmarshalJSON(raw []byte) error {
	type wire GoalManualProgress
	var decoded wire
	if err := contractjson.Object(raw, &decoded); err != nil {
		return err
	}
	out := GoalManualProgress(decoded)
	if err := out.Validate(); err != nil {
		return err
	}
	*p = out
	return nil
}

// Validate checks GoalManualProgress invariants.
func (p GoalManualProgress) Validate() error {
	if amt, ok := p.Amount.Value(); ok {
		if err := validateGoalNonNegativeUSD("amount", amt); err != nil {
			return err
		}
	}
	if err := validateGoalCivilDate(p.AsOf); err != nil {
		return contractjson.At("asOf", err)
	}
	return nil
}

// HouseholdGoal is the v1 domain payload for a versioned household financial
// goal persisted inside a C0 VersionedEnvelope.
type HouseholdGoal struct {
	ID                      string                `json:"id"`
	Name                    string                `json:"name"`
	Category                HouseholdGoalCategory `json:"category"`
	Status                  HouseholdGoalStatus   `json:"status"`
	SupersededByGoalID      string                `json:"supersededByGoalId,omitempty"`
	Priority                HouseholdGoalPriority `json:"priority"`
	PriorityRank            int                   `json:"priorityRank,omitempty"`
	Cadence                 HouseholdGoalCadence  `json:"cadence"`
	Recurrence              *GoalRecurrence       `json:"recurrence,omitempty"`
	TargetAmount            Balance               `json:"targetAmount"`
	TargetAmountBasis       string                `json:"targetAmountBasis,omitempty"`
	InflationReferenceDate  string                `json:"inflationReferenceDate,omitempty"`
	TargetDate              string                `json:"targetDate,omitempty"`
	TargetDateRange         *GoalDateRange        `json:"targetDateRange,omitempty"`
	Flexibility             GoalFlexibility       `json:"flexibility"`
	OwnerEntityIDs          []string              `json:"ownerEntityIds"`
	BeneficiaryEntityIDs    []string              `json:"beneficiaryEntityIds"`
	FundingSources          []GoalFundingSource   `json:"fundingSources"`
	ManualProgressOverride  *GoalManualProgress   `json:"manualProgressOverride,omitempty"`
	DependsOnGoalIDs        []string              `json:"dependsOnGoalIds"`
	LinkedScenarioID        string                `json:"linkedScenarioId,omitempty"`
	LinkedSinkingFundBillID string                `json:"linkedSinkingFundBillId,omitempty"`
	Notes                   string                `json:"notes,omitempty"`
}

// MarshalJSON encodes HouseholdGoal as JSON, normalizing nil list fields
// (ownerEntityIds, beneficiaryEntityIds, fundingSources, dependsOnGoalIds) to
// empty JSON arrays ([]) so valid Go-constructed goals round-trip through
// strict JSON decoding without requiring a prior Canonical() call.
func (g HouseholdGoal) MarshalJSON() ([]byte, error) {
	type wire HouseholdGoal
	w := wire(g)
	if w.OwnerEntityIDs == nil {
		w.OwnerEntityIDs = []string{}
	}
	if w.BeneficiaryEntityIDs == nil {
		w.BeneficiaryEntityIDs = []string{}
	}
	if w.FundingSources == nil {
		w.FundingSources = []GoalFundingSource{}
	}
	if w.DependsOnGoalIDs == nil {
		w.DependsOnGoalIDs = []string{}
	}
	return json.Marshal(w)
}

// UnmarshalJSON strictly decodes and validates a HouseholdGoal JSON object,
// rejecting unknown fields, duplicate keys, nulls (including null slice
// elements), explicit blank optional strings, domain invariant violations, and
// secret material with RFC 6901 JSON Pointer errors without mutating g on error.
func (g *HouseholdGoal) UnmarshalJSON(raw []byte) error {
	var wire struct {
		ID                      string                `json:"id"`
		Name                    string                `json:"name"`
		Category                HouseholdGoalCategory `json:"category"`
		Status                  HouseholdGoalStatus   `json:"status"`
		SupersededByGoalID      *string               `json:"supersededByGoalId,omitempty"`
		Priority                HouseholdGoalPriority `json:"priority"`
		PriorityRank            int                   `json:"priorityRank,omitempty"`
		Cadence                 HouseholdGoalCadence  `json:"cadence"`
		Recurrence              *GoalRecurrence       `json:"recurrence,omitempty"`
		TargetAmount            Balance               `json:"targetAmount"`
		TargetAmountBasis       *string               `json:"targetAmountBasis,omitempty"`
		InflationReferenceDate  *string               `json:"inflationReferenceDate,omitempty"`
		TargetDate              *string               `json:"targetDate,omitempty"`
		TargetDateRange         *GoalDateRange        `json:"targetDateRange,omitempty"`
		Flexibility             GoalFlexibility       `json:"flexibility"`
		OwnerEntityIDs          json.RawMessage       `json:"ownerEntityIds,omitempty"`
		BeneficiaryEntityIDs    json.RawMessage       `json:"beneficiaryEntityIds,omitempty"`
		FundingSources          json.RawMessage       `json:"fundingSources,omitempty"`
		ManualProgressOverride  *GoalManualProgress   `json:"manualProgressOverride,omitempty"`
		DependsOnGoalIDs        json.RawMessage       `json:"dependsOnGoalIds,omitempty"`
		LinkedScenarioID        *string               `json:"linkedScenarioId,omitempty"`
		LinkedSinkingFundBillID *string               `json:"linkedSinkingFundBillId,omitempty"`
		Notes                   string                `json:"notes,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	supersededBy, err := decodeOtherAssetOptionalString("supersededByGoalId", wire.SupersededByGoalID)
	if err != nil {
		return err
	}
	basis := GoalTargetBasisNominal
	if wire.TargetAmountBasis != nil {
		b, err := decodeOtherAssetOptionalString("targetAmountBasis", wire.TargetAmountBasis)
		if err != nil {
			return err
		}
		basis = b
	}
	inflationRefDate, err := decodeOtherAssetOptionalString("inflationReferenceDate", wire.InflationReferenceDate)
	if err != nil {
		return err
	}
	targetDate, err := decodeOtherAssetOptionalString("targetDate", wire.TargetDate)
	if err != nil {
		return err
	}
	ownerIDs, err := decodeGoalStringSlice("ownerEntityIds", wire.OwnerEntityIDs)
	if err != nil {
		return err
	}
	beneficiaryIDs, err := decodeGoalStringSlice("beneficiaryEntityIds", wire.BeneficiaryEntityIDs)
	if err != nil {
		return err
	}
	fundingSources, err := decodeGoalFundingSources(wire.FundingSources)
	if err != nil {
		return err
	}
	dependsOnIDs, err := decodeGoalStringSlice("dependsOnGoalIds", wire.DependsOnGoalIDs)
	if err != nil {
		return err
	}
	linkedScenarioID, err := decodeOtherAssetOptionalString("linkedScenarioId", wire.LinkedScenarioID)
	if err != nil {
		return err
	}
	linkedSinkingBillID, err := decodeOtherAssetOptionalString("linkedSinkingFundBillId", wire.LinkedSinkingFundBillID)
	if err != nil {
		return err
	}
	decoded := HouseholdGoal{
		ID:                      wire.ID,
		Name:                    wire.Name,
		Category:                wire.Category,
		Status:                  wire.Status,
		SupersededByGoalID:      supersededBy,
		Priority:                wire.Priority,
		PriorityRank:            wire.PriorityRank,
		Cadence:                 wire.Cadence,
		Recurrence:              wire.Recurrence,
		TargetAmount:            wire.TargetAmount,
		TargetAmountBasis:       basis,
		InflationReferenceDate:  inflationRefDate,
		TargetDate:              targetDate,
		TargetDateRange:         wire.TargetDateRange,
		Flexibility:             wire.Flexibility,
		OwnerEntityIDs:          ownerIDs,
		BeneficiaryEntityIDs:    beneficiaryIDs,
		FundingSources:          fundingSources,
		ManualProgressOverride:  wire.ManualProgressOverride,
		DependsOnGoalIDs:        dependsOnIDs,
		LinkedScenarioID:        linkedScenarioID,
		LinkedSinkingFundBillID: linkedSinkingBillID,
		Notes:                   wire.Notes,
	}
	canon, err := decoded.Canonical()
	if err != nil {
		return err
	}
	*g = canon
	return nil
}

// EffectiveTargetDate returns the binding target date used for deterministic
// priority tie-breaking and primary horizon calculation: TargetDate if set,
// else TargetDateRange.Earliest if set, else "" (open-ended TBD).
func (g HouseholdGoal) EffectiveTargetDate() string {
	if g.TargetDate != "" {
		return g.TargetDate
	}
	if g.TargetDateRange != nil && g.TargetDateRange.Earliest != "" {
		return g.TargetDateRange.Earliest
	}
	return ""
}

// Validate checks all HouseholdGoal domain invariants and offline secret-scan
// rules without mutating g.
func (g HouseholdGoal) Validate() error {
	_, err := g.Canonical()
	return err
}

// Canonical validates g and returns a cloned copy with trimmed name/notes,
// defaulted targetAmountBasis ("nominal"), non-nil sorted unique entity/dep
// slices, and fundingSources sorted ascending by (sourceKind, sourceRef).
func (g HouseholdGoal) Canonical() (HouseholdGoal, error) {
	if err := ValidateHouseholdGoalID(g.ID); err != nil {
		return HouseholdGoal{}, contractjson.At("id", err)
	}
	name, err := normalizeGoalName(g.Name)
	if err != nil {
		return HouseholdGoal{}, contractjson.At("name", err)
	}
	if err := ValidateNoSecretMaterial("name", name); err != nil {
		return HouseholdGoal{}, err
	}
	if !g.Category.IsValid() {
		return HouseholdGoal{}, contractjson.At("category", errors.New("category must be retirement, education, home_purchase, emergency_reserve, gifts_multigenerational, debt_repayment, family_support, or discretionary"))
	}
	if !g.Status.IsValid() {
		return HouseholdGoal{}, contractjson.At("status", errors.New("status must be active, completed, deferred, canceled, or superseded"))
	}
	if g.SupersededByGoalID != "" {
		if g.Status != GoalStatusSuperseded {
			return HouseholdGoal{}, contractjson.At("supersededByGoalId", errors.New("supersededByGoalId is only permitted when status is superseded"))
		}
		if err := ValidateHouseholdGoalID(g.SupersededByGoalID); err != nil {
			return HouseholdGoal{}, contractjson.At("supersededByGoalId", err)
		}
		if g.SupersededByGoalID == g.ID {
			return HouseholdGoal{}, contractjson.At("supersededByGoalId", errors.New("supersededByGoalId cannot reference the goal's own id"))
		}
	}
	if !g.Priority.IsValid() {
		return HouseholdGoal{}, contractjson.At("priority", errors.New("priority must be essential, important, or aspirational"))
	}
	if g.PriorityRank < 0 || g.PriorityRank > HouseholdGoalMaxPriorityRank {
		return HouseholdGoal{}, contractjson.At("priorityRank", fmt.Errorf("priorityRank must be an integer between 0 and %d", HouseholdGoalMaxPriorityRank))
	}
	if !g.Cadence.IsValid() {
		return HouseholdGoal{}, contractjson.At("cadence", errors.New("cadence must be one_time or recurring"))
	}
	var recurrenceCopy *GoalRecurrence
	switch g.Cadence {
	case GoalCadenceRecurring:
		if g.Recurrence == nil {
			return HouseholdGoal{}, contractjson.At("recurrence", errors.New("recurrence is required when cadence is recurring"))
		}
		if err := g.Recurrence.Validate(); err != nil {
			return HouseholdGoal{}, contractjson.At("recurrence", err)
		}
		cp := *g.Recurrence
		recurrenceCopy = &cp
	case GoalCadenceOneTime:
		if g.Recurrence != nil {
			return HouseholdGoal{}, contractjson.At("recurrence", errors.New("recurrence is forbidden when cadence is one_time"))
		}
	}

	if target, ok := g.TargetAmount.Value(); ok {
		if err := validateGoalTargetUSD("targetAmount", target); err != nil {
			return HouseholdGoal{}, err
		}
	}

	basis := g.TargetAmountBasis
	if basis == "" {
		basis = GoalTargetBasisNominal
	}
	if !IsValidGoalTargetAmountBasis(basis) {
		return HouseholdGoal{}, contractjson.At("targetAmountBasis", errors.New("targetAmountBasis must be nominal or real_today"))
	}
	switch basis {
	case GoalTargetBasisRealToday:
		if g.InflationReferenceDate == "" {
			return HouseholdGoal{}, contractjson.At("inflationReferenceDate", errors.New("inflationReferenceDate is required when targetAmountBasis is real_today"))
		}
		if err := validateGoalCivilDate(g.InflationReferenceDate); err != nil {
			return HouseholdGoal{}, contractjson.At("inflationReferenceDate", err)
		}
	case GoalTargetBasisNominal:
		if g.InflationReferenceDate != "" {
			return HouseholdGoal{}, contractjson.At("inflationReferenceDate", errors.New("inflationReferenceDate is only permitted when targetAmountBasis is real_today"))
		}
	}

	if g.TargetDate != "" {
		if err := validateGoalCivilDate(g.TargetDate); err != nil {
			return HouseholdGoal{}, contractjson.At("targetDate", err)
		}
	}
	var dateRangeCopy *GoalDateRange
	if g.TargetDateRange != nil {
		if err := g.TargetDateRange.Validate(); err != nil {
			return HouseholdGoal{}, contractjson.At("targetDateRange", err)
		}
		if g.TargetDate != "" && (g.TargetDate < g.TargetDateRange.Earliest || g.TargetDate > g.TargetDateRange.Latest) {
			return HouseholdGoal{}, contractjson.At("targetDate", errors.New("targetDate must fall within targetDateRange [earliest, latest]"))
		}
		cp := *g.TargetDateRange
		dateRangeCopy = &cp
	}

	flex, err := g.Flexibility.canonical(g.TargetAmount)
	if err != nil {
		return HouseholdGoal{}, contractjson.At("flexibility", err)
	}

	ownerIDs, err := canonicalizeGoalEntityIDs("ownerEntityIds", g.OwnerEntityIDs)
	if err != nil {
		return HouseholdGoal{}, err
	}
	beneficiaryIDs, err := canonicalizeGoalEntityIDs("beneficiaryEntityIds", g.BeneficiaryEntityIDs)
	if err != nil {
		return HouseholdGoal{}, err
	}
	fundingSources, err := canonicalizeGoalFundingSources(g.FundingSources)
	if err != nil {
		return HouseholdGoal{}, err
	}

	var manualCopy *GoalManualProgress
	if g.ManualProgressOverride != nil {
		if err := g.ManualProgressOverride.Validate(); err != nil {
			return HouseholdGoal{}, contractjson.At("manualProgressOverride", err)
		}
		cp := *g.ManualProgressOverride
		manualCopy = &cp
	}

	dependsOnIDs, err := canonicalizeGoalDependsOnIDs(g.ID, g.DependsOnGoalIDs)
	if err != nil {
		return HouseholdGoal{}, err
	}

	if err := validateOtherAssetProvenanceID("linkedScenarioId", g.LinkedScenarioID); err != nil {
		return HouseholdGoal{}, err
	}
	if err := validateOtherAssetProvenanceID("linkedSinkingFundBillId", g.LinkedSinkingFundBillID); err != nil {
		return HouseholdGoal{}, err
	}

	notes, err := normalizeGoalNotes(g.Notes)
	if err != nil {
		return HouseholdGoal{}, err
	}

	return HouseholdGoal{
		ID:                      g.ID,
		Name:                    name,
		Category:                g.Category,
		Status:                  g.Status,
		SupersededByGoalID:      g.SupersededByGoalID,
		Priority:                g.Priority,
		PriorityRank:            g.PriorityRank,
		Cadence:                 g.Cadence,
		Recurrence:              recurrenceCopy,
		TargetAmount:            g.TargetAmount,
		TargetAmountBasis:       basis,
		InflationReferenceDate:  g.InflationReferenceDate,
		TargetDate:              g.TargetDate,
		TargetDateRange:         dateRangeCopy,
		Flexibility:             flex,
		OwnerEntityIDs:          ownerIDs,
		BeneficiaryEntityIDs:    beneficiaryIDs,
		FundingSources:          fundingSources,
		ManualProgressOverride:  manualCopy,
		DependsOnGoalIDs:        dependsOnIDs,
		LinkedScenarioID:        g.LinkedScenarioID,
		LinkedSinkingFundBillID: g.LinkedSinkingFundBillID,
		Notes:                   notes,
	}, nil
}

// PrimaryGoalFundingSourceIndex returns the index of the goal's primary funding
// source for incremental contribution calculations: the source with the highest
// plannedMonthlyContribution (treating nil as $0.00), tie-broken by lowest
// slice index (sources[0] when sorted canonically). Returns -1 if sources is empty.
func PrimaryGoalFundingSourceIndex(sources []GoalFundingSource) int {
	if len(sources) == 0 {
		return -1
	}
	bestIdx := 0
	var bestCents int64
	if sources[0].PlannedMonthlyContribution != nil {
		bestCents = sources[0].PlannedMonthlyContribution.Cents()
	}
	for i := 1; i < len(sources); i++ {
		var cents int64
		if sources[i].PlannedMonthlyContribution != nil {
			cents = sources[i].PlannedMonthlyContribution.Cents()
		}
		if cents > bestCents {
			bestCents = cents
			bestIdx = i
		}
	}
	return bestIdx
}

// CompareHouseholdGoalPriority compares two HouseholdGoal records using the
// canonical competing-goal allocation order:
//
//	(priorityTier[essential=1, important=2, aspirational=3],
//	 effectiveRank[priorityRank>0 ? priorityRank : MaxInt],
//	 effectiveTargetDateAsc["" last],
//	 idAsc)
func CompareHouseholdGoalPriority(a, b HouseholdGoal) int {
	if c := cmp.Compare(a.Priority.TierRank(), b.Priority.TierRank()); c != 0 {
		return c
	}
	if c := cmp.Compare(effectiveGoalRank(a.PriorityRank), effectiveGoalRank(b.PriorityRank)); c != 0 {
		return c
	}
	dateA := a.EffectiveTargetDate()
	dateB := b.EffectiveTargetDate()
	switch {
	case dateA == "" && dateB != "":
		return 1
	case dateA != "" && dateB == "":
		return -1
	case dateA != dateB:
		return strings.Compare(dateA, dateB)
	}
	return strings.Compare(a.ID, b.ID)
}

func effectiveGoalRank(rank int) int {
	if rank > 0 {
		return rank
	}
	return math.MaxInt
}

// SortHouseholdGoalsByPriority returns a new slice of goals ordered by
// CompareHouseholdGoalPriority without mutating the input slice.
func SortHouseholdGoalsByPriority(goals []HouseholdGoal) []HouseholdGoal {
	if len(goals) == 0 {
		return []HouseholdGoal{}
	}
	out := slices.Clone(goals)
	slices.SortFunc(out, CompareHouseholdGoalPriority)
	return out
}

// DetectHouseholdGoalDependencyCycle checks whether goals contain any direct or
// transitive dependency cycle via DependsOnGoalIDs. Traversal is deterministic
// (sorted ascending by goal ID and dependency ID). If a cycle exists, it returns
// the closed cycle path [u, ..., u] and true; otherwise nil and false.
func DetectHouseholdGoalDependencyCycle(goals []HouseholdGoal) ([]string, bool) {
	if len(goals) == 0 {
		return nil, false
	}
	depsByID := make(map[string][]string, len(goals))
	ids := make([]string, 0, len(goals))
	for _, g := range goals {
		if _, seen := depsByID[g.ID]; !seen {
			ids = append(ids, g.ID)
		}
		deps := slices.Clone(g.DependsOnGoalIDs)
		slices.Sort(deps)
		deps = slices.Compact(deps)
		depsByID[g.ID] = deps
	}
	slices.Sort(ids)

	const (
		stateUnvisited = 0
		stateVisiting  = 1
		stateVisited   = 2
	)
	state := make(map[string]uint8, len(ids))
	stack := make([]string, 0, len(ids))
	stackPos := make(map[string]int, len(ids))

	var dfs func(id string) ([]string, bool)
	dfs = func(id string) ([]string, bool) {
		state[id] = stateVisiting
		stackPos[id] = len(stack)
		stack = append(stack, id)

		for _, dep := range depsByID[id] {
			if _, exists := depsByID[dep]; !exists {
				// External or missing goal IDs cannot participate in a cycle within goals.
				continue
			}
			switch state[dep] {
			case stateVisiting:
				start := stackPos[dep]
				cycle := make([]string, 0, len(stack)-start+1)
				cycle = append(cycle, stack[start:]...)
				cycle = append(cycle, dep)
				return cycle, true
			case stateUnvisited:
				if cycle, found := dfs(dep); found {
					return cycle, true
				}
			}
		}

		stack = stack[:len(stack)-1]
		delete(stackPos, id)
		state[id] = stateVisited
		return nil, false
	}

	for _, id := range ids {
		if state[id] == stateUnvisited {
			if cycle, found := dfs(id); found {
				return cycle, true
			}
		}
	}
	return nil, false
}

// ValidateHouseholdGoalDependencyDAG returns an ErrInvalidInput error rooted at
// /dependsOnGoalIds if goals contain any direct or transitive dependency cycle.
func ValidateHouseholdGoalDependencyDAG(goals []HouseholdGoal) error {
	if cycle, found := DetectHouseholdGoalDependencyCycle(goals); found {
		return contractjson.At("dependsOnGoalIds", fmt.Errorf("goal dependency cycle detected: %s", strings.Join(cycle, " -> ")))
	}
	return nil
}

// SaveHouseholdGoalRequest creates (expectedRevision omitted) or replaces
// (expectedRevision set to the observed C0 revision) a versioned HouseholdGoal.
type SaveHouseholdGoalRequest struct {
	Payload          HouseholdGoal `json:"payload"`
	EffectiveAt      string        `json:"effectiveAt"`
	ExpectedRevision Revision      `json:"expectedRevision,omitempty"`
	ActorEntityID    string        `json:"actorEntityId,omitempty"`
	SourceDocID      string        `json:"sourceDocId,omitempty"`
	ProposalID       string        `json:"proposalId,omitempty"`
}

// UnmarshalJSON strictly decodes SaveHouseholdGoalRequest.
func (r *SaveHouseholdGoalRequest) UnmarshalJSON(raw []byte) error {
	var wire struct {
		Payload          HouseholdGoal `json:"payload"`
		EffectiveAt      string        `json:"effectiveAt"`
		ExpectedRevision *Revision     `json:"expectedRevision,omitempty"`
		ActorEntityID    *string       `json:"actorEntityId,omitempty"`
		SourceDocID      *string       `json:"sourceDocId,omitempty"`
		ProposalID       *string       `json:"proposalId,omitempty"`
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
	decoded := SaveHouseholdGoalRequest{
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

// Validate checks SaveHouseholdGoalRequest fields without mutating r.
func (r SaveHouseholdGoalRequest) Validate() error {
	_, err := r.Canonical()
	return err
}

// Canonical validates r and returns a copy with Payload canonicalized.
func (r SaveHouseholdGoalRequest) Canonical() (SaveHouseholdGoalRequest, error) {
	payload, err := r.Payload.Canonical()
	if err != nil {
		return SaveHouseholdGoalRequest{}, contractjson.At("payload", err)
	}
	if err := validateOtherAssetEffectiveAt(r.EffectiveAt); err != nil {
		return SaveHouseholdGoalRequest{}, contractjson.At("effectiveAt", err)
	}
	if !r.ExpectedRevision.IsEmpty() {
		if _, err := storage.ParseCanonicalRevision(r.ExpectedRevision.String()); err != nil {
			return SaveHouseholdGoalRequest{}, contractjson.At("expectedRevision", err)
		}
	}
	if err := validateOtherAssetProvenanceID("actorEntityId", r.ActorEntityID); err != nil {
		return SaveHouseholdGoalRequest{}, err
	}
	if err := validateOtherAssetProvenanceID("sourceDocId", r.SourceDocID); err != nil {
		return SaveHouseholdGoalRequest{}, err
	}
	if err := validateOtherAssetProvenanceID("proposalId", r.ProposalID); err != nil {
		return SaveHouseholdGoalRequest{}, err
	}
	out := r
	out.Payload = payload
	return out, nil
}

// GetHouseholdGoalRequest retrieves a HouseholdGoal by ID, either the current
// revision (when AsOf is omitted) or the bi-temporal revision effective on AsOf.
type GetHouseholdGoalRequest struct {
	ID   string `json:"id"`
	AsOf string `json:"asOf,omitempty"`
}

// UnmarshalJSON strictly decodes GetHouseholdGoalRequest.
func (r *GetHouseholdGoalRequest) UnmarshalJSON(raw []byte) error {
	var wire struct {
		ID   string  `json:"id"`
		AsOf *string `json:"asOf,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	asOf, err := decodeOtherAssetOptionalString("asOf", wire.AsOf)
	if err != nil {
		return err
	}
	decoded := GetHouseholdGoalRequest{
		ID:   wire.ID,
		AsOf: asOf,
	}
	if err := decoded.Validate(); err != nil {
		return err
	}
	*r = decoded
	return nil
}

// Validate checks ID and optional AsOf on GetHouseholdGoalRequest.
func (r GetHouseholdGoalRequest) Validate() error {
	if err := ValidateHouseholdGoalID(r.ID); err != nil {
		return contractjson.At("id", err)
	}
	if r.AsOf != "" {
		if err := validateOtherAssetEffectiveAt(r.AsOf); err != nil {
			return contractjson.At("asOf", err)
		}
	}
	return nil
}

// ListHouseholdGoalsRequest lists HouseholdGoal envelopes optionally filtered
// by bi-temporal asOf, category, status, priority, entityId, and includeArchived.
type ListHouseholdGoalsRequest struct {
	AsOf            string                `json:"asOf,omitempty"`
	Category        HouseholdGoalCategory `json:"category,omitempty"`
	Status          HouseholdGoalStatus   `json:"status,omitempty"`
	Priority        HouseholdGoalPriority `json:"priority,omitempty"`
	EntityID        string                `json:"entityId,omitempty"`
	IncludeArchived bool                  `json:"includeArchived,omitempty"`
}

// UnmarshalJSON strictly decodes ListHouseholdGoalsRequest.
func (r *ListHouseholdGoalsRequest) UnmarshalJSON(raw []byte) error {
	var wire struct {
		AsOf            *string                `json:"asOf,omitempty"`
		Category        *HouseholdGoalCategory `json:"category,omitempty"`
		Status          *HouseholdGoalStatus   `json:"status,omitempty"`
		Priority        *HouseholdGoalPriority `json:"priority,omitempty"`
		EntityID        *string                `json:"entityId,omitempty"`
		IncludeArchived *bool                  `json:"includeArchived,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	asOf, err := decodeOtherAssetOptionalString("asOf", wire.AsOf)
	if err != nil {
		return err
	}
	var category HouseholdGoalCategory
	if wire.Category != nil {
		if strings.TrimSpace(string(*wire.Category)) == "" {
			return contractjson.At("category", errors.New("category must be nonblank when supplied"))
		}
		category = *wire.Category
	}
	var status HouseholdGoalStatus
	if wire.Status != nil {
		if strings.TrimSpace(string(*wire.Status)) == "" {
			return contractjson.At("status", errors.New("status must be nonblank when supplied"))
		}
		status = *wire.Status
	}
	var priority HouseholdGoalPriority
	if wire.Priority != nil {
		if strings.TrimSpace(string(*wire.Priority)) == "" {
			return contractjson.At("priority", errors.New("priority must be nonblank when supplied"))
		}
		priority = *wire.Priority
	}
	entityID, err := decodeOtherAssetOptionalString("entityId", wire.EntityID)
	if err != nil {
		return err
	}
	includeArchived := false
	if wire.IncludeArchived != nil {
		includeArchived = *wire.IncludeArchived
	}
	decoded := ListHouseholdGoalsRequest{
		AsOf:            asOf,
		Category:        category,
		Status:          status,
		Priority:        priority,
		EntityID:        entityID,
		IncludeArchived: includeArchived,
	}
	if err := decoded.Validate(); err != nil {
		return err
	}
	*r = decoded
	return nil
}

// Validate checks optional filter fields on ListHouseholdGoalsRequest.
func (r ListHouseholdGoalsRequest) Validate() error {
	if r.AsOf != "" {
		if err := validateOtherAssetEffectiveAt(r.AsOf); err != nil {
			return contractjson.At("asOf", err)
		}
	}
	if r.Category != "" && !r.Category.IsValid() {
		return contractjson.At("category", errors.New("category must be retirement, education, home_purchase, emergency_reserve, gifts_multigenerational, debt_repayment, family_support, or discretionary"))
	}
	if r.Status != "" && !r.Status.IsValid() {
		return contractjson.At("status", errors.New("status must be active, completed, deferred, canceled, or superseded"))
	}
	if r.Priority != "" && !r.Priority.IsValid() {
		return contractjson.At("priority", errors.New("priority must be essential, important, or aspirational"))
	}
	if r.EntityID != "" && !inventoryLabel(r.EntityID) {
		return contractjson.At("entityId", errors.New("entityId must be a nonempty label without surrounding whitespace or control characters"))
	}
	return nil
}

// ArchiveHouseholdGoalRequest tombstones an active HouseholdGoal using C0
// optimistic concurrency and optional provenance metadata.
type ArchiveHouseholdGoalRequest struct {
	ID               string   `json:"id"`
	EffectiveAt      string   `json:"effectiveAt"`
	ExpectedRevision Revision `json:"expectedRevision"`
	ActorEntityID    string   `json:"actorEntityId,omitempty"`
	SourceDocID      string   `json:"sourceDocId,omitempty"`
	ProposalID       string   `json:"proposalId,omitempty"`
}

// UnmarshalJSON strictly decodes ArchiveHouseholdGoalRequest.
func (r *ArchiveHouseholdGoalRequest) UnmarshalJSON(raw []byte) error {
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
	decoded := ArchiveHouseholdGoalRequest{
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

// Validate checks ArchiveHouseholdGoalRequest fields without mutating r.
func (r ArchiveHouseholdGoalRequest) Validate() error {
	if err := ValidateHouseholdGoalID(r.ID); err != nil {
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

func validateGoalTargetUSD(field string, amount USD) error {
	cents := amount.Cents()
	if cents < 0 || cents > HouseholdGoalMaxUSDCents {
		return contractjson.At(field, fmt.Errorf("%s must be between $0.00 and $1,000,000,000.00", field))
	}
	return nil
}

func validateGoalNonNegativeUSD(field string, amount USD) error {
	if amount.Cents() < 0 {
		return contractjson.At(field, fmt.Errorf("%s must be >= $0.00", field))
	}
	return nil
}

func validateGoalCivilDate(date string) error {
	t, err := parseStrictISODate(date)
	if err != nil {
		return contractjson.Invalid(err)
	}
	if t.Year() < HouseholdGoalMinCivilYear || t.Year() > HouseholdGoalMaxCivilYear {
		return contractjson.Invalid(fmt.Errorf("date year must be between %d and %d", HouseholdGoalMinCivilYear, HouseholdGoalMaxCivilYear))
	}
	return nil
}

func normalizeGoalName(raw string) (string, error) {
	if !utf8.ValidString(raw) {
		return "", errors.New("name must be valid UTF-8")
	}
	if strings.IndexFunc(raw, unicode.IsControl) >= 0 {
		return "", errors.New("name must not contain control characters")
	}
	trimmed := strings.TrimSpace(raw)
	if len(trimmed) == 0 {
		return "", errors.New("name must be nonblank")
	}
	if len(trimmed) > HouseholdGoalMaxNameBytes {
		return "", fmt.Errorf("name must be at most %d UTF-8 bytes", HouseholdGoalMaxNameBytes)
	}
	return trimmed, nil
}

func normalizeGoalNotes(raw string) (string, error) {
	if raw == "" {
		return "", nil
	}
	if !utf8.ValidString(raw) {
		return "", contractjson.At("notes", errors.New("notes must be valid UTF-8"))
	}
	for _, r := range raw {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			return "", contractjson.At("notes", errors.New("notes must not contain control characters other than newline and tab"))
		}
	}
	trimmed := strings.TrimSpace(raw)
	if len(trimmed) > HouseholdGoalMaxNotesBytes {
		return "", contractjson.At("notes", fmt.Errorf("notes must be at most %d UTF-8 bytes", HouseholdGoalMaxNotesBytes))
	}
	if err := ValidateNoSecretMaterial("notes", trimmed); err != nil {
		return "", err
	}
	return trimmed, nil
}

func validateGoalSourceRef(sourceKind, sourceRef string) error {
	if sourceKind == GoalFundingSourceBudgetCash {
		if sourceRef != HouseholdGoalBudgetCashRef {
			return fmt.Errorf("sourceRef must be %q when sourceKind is %s", HouseholdGoalBudgetCashRef, GoalFundingSourceBudgetCash)
		}
		return nil
	}
	if sourceRef == "" {
		return errors.New("sourceRef must be nonempty")
	}
	if !utf8.ValidString(sourceRef) {
		return errors.New("sourceRef must be valid UTF-8")
	}
	if strings.TrimSpace(sourceRef) != sourceRef {
		return errors.New("sourceRef must not have surrounding whitespace")
	}
	if strings.IndexFunc(sourceRef, unicode.IsControl) >= 0 {
		return errors.New("sourceRef must not contain control characters")
	}
	if len(sourceRef) > HouseholdGoalMaxSourceRefBytes {
		return fmt.Errorf("sourceRef must be at most %d bytes", HouseholdGoalMaxSourceRefBytes)
	}
	return nil
}

func decodeGoalStringSlice(field string, raw json.RawMessage) ([]string, error) {
	if len(raw) == 0 {
		return []string{}, nil
	}
	out, err := decodeStrictStringSlice(raw)
	if err != nil {
		return nil, contractjson.At(field, err)
	}
	if out == nil {
		return []string{}, nil
	}
	return out, nil
}

func decodeGoalFundingSources(raw json.RawMessage) ([]GoalFundingSource, error) {
	if len(raw) == 0 {
		return []GoalFundingSource{}, nil
	}
	var items []json.RawMessage
	if err := json.Unmarshal(raw, &items); err != nil {
		return nil, contractjson.At("fundingSources", contractjson.Invalid(errors.New("expected a JSON array of funding sources")))
	}
	out := make([]GoalFundingSource, len(items))
	for i, item := range items {
		idx := strconv.Itoa(i)
		if bytes.Equal(bytes.TrimSpace(item), []byte("null")) {
			return nil, contractjson.At("fundingSources", contractjson.At(idx, errors.New("fundingSources element cannot be null")))
		}
		if err := json.Unmarshal(item, &out[i]); err != nil {
			return nil, contractjson.At("fundingSources", contractjson.At(idx, err))
		}
	}
	return out, nil
}

func canonicalizeGoalEntityIDs(field string, ids []string) ([]string, error) {
	if len(ids) == 0 {
		return []string{}, nil
	}
	seen := make(map[string]struct{}, len(ids))
	out := make([]string, 0, len(ids))
	for i, id := range ids {
		idx := strconv.Itoa(i)
		if !inventoryLabel(id) {
			return nil, contractjson.At(field, contractjson.At(idx, errors.New("entityId must be a nonempty label without surrounding whitespace or control characters")))
		}
		if _, dup := seen[id]; dup {
			return nil, contractjson.At(field, contractjson.At(idx, fmt.Errorf("duplicate entityId %q", id)))
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	slices.Sort(out)
	return slices.Clip(out), nil
}

func canonicalizeGoalDependsOnIDs(selfID string, ids []string) ([]string, error) {
	if len(ids) == 0 {
		return []string{}, nil
	}
	seen := make(map[string]struct{}, len(ids))
	out := make([]string, 0, len(ids))
	for i, dep := range ids {
		idx := strconv.Itoa(i)
		if err := ValidateHouseholdGoalID(dep); err != nil {
			return nil, contractjson.At("dependsOnGoalIds", contractjson.At(idx, err))
		}
		if dep == selfID {
			return nil, contractjson.At("dependsOnGoalIds", contractjson.At(idx, errors.New("goal cannot depend on itself")))
		}
		if _, dup := seen[dep]; dup {
			return nil, contractjson.At("dependsOnGoalIds", contractjson.At(idx, fmt.Errorf("duplicate dependsOnGoalId %q", dep)))
		}
		seen[dep] = struct{}{}
		out = append(out, dep)
	}
	slices.Sort(out)
	return slices.Clip(out), nil
}

func canonicalizeGoalFundingSources(sources []GoalFundingSource) ([]GoalFundingSource, error) {
	if len(sources) > HouseholdGoalMaxFundingSources {
		return nil, contractjson.At("fundingSources", fmt.Errorf("fundingSources exceeds maximum of %d entries", HouseholdGoalMaxFundingSources))
	}
	if len(sources) == 0 {
		return []GoalFundingSource{}, nil
	}
	type sourceKey struct {
		kind string
		ref  string
	}
	seen := make(map[sourceKey]struct{}, len(sources))
	out := make([]GoalFundingSource, 0, len(sources))
	for i, src := range sources {
		idx := strconv.Itoa(i)
		canon, err := src.Canonical()
		if err != nil {
			return nil, contractjson.At("fundingSources", contractjson.At(idx, err))
		}
		key := sourceKey{kind: canon.SourceKind, ref: canon.SourceRef}
		if _, dup := seen[key]; dup {
			return nil, contractjson.At("fundingSources", contractjson.At(idx, contractjson.At("sourceRef", fmt.Errorf("duplicate funding source (%s, %s)", canon.SourceKind, canon.SourceRef))))
		}
		seen[key] = struct{}{}
		out = append(out, canon)
	}
	slices.SortFunc(out, func(a, b GoalFundingSource) int {
		if c := strings.Compare(a.SourceKind, b.SourceKind); c != 0 {
			return c
		}
		return strings.Compare(a.SourceRef, b.SourceRef)
	})
	return slices.Clip(out), nil
}
