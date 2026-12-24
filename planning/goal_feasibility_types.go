package planning

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"

	"github.com/KameronKales/planfi-cli/internal/contractjson"
)

const (
	// GoalSensitivityMinReturnDeltaBps is the inclusive lower bound (-50.00%)
	// for GoalSensitivitySpec.ReturnDeltaBps.
	GoalSensitivityMinReturnDeltaBps = -5000

	// GoalSensitivityMaxReturnDeltaBps is the inclusive upper bound (+50.00%)
	// for GoalSensitivitySpec.ReturnDeltaBps.
	GoalSensitivityMaxReturnDeltaBps = 5000

	// GoalSensitivityMinInflationDeltaBps is the inclusive lower bound (-25.00%)
	// for GoalSensitivitySpec.InflationDeltaBps.
	GoalSensitivityMinInflationDeltaBps = -2500

	// GoalSensitivityMaxInflationDeltaBps is the inclusive upper bound (+25.00%)
	// for GoalSensitivitySpec.InflationDeltaBps.
	GoalSensitivityMaxInflationDeltaBps = 2500

	// GoalConflictResourceSavingsCapacity is the canonical resourceKey emitted
	// on GoalConflict records of kind savings_capacity_deficit.
	GoalConflictResourceSavingsCapacity = "household:monthly_savings_capacity"
)

// GoalFeasibilityStatus classifies a household goal's exact-cent funding
// posture as of the evaluation date.
type GoalFeasibilityStatus string

const (
	GoalFeasibilityStatusUnassessed GoalFeasibilityStatus = "unassessed"
	GoalFeasibilityStatusFunded     GoalFeasibilityStatus = "funded"
	GoalFeasibilityStatusOnTrack    GoalFeasibilityStatus = "on_track"
	GoalFeasibilityStatusAtRisk     GoalFeasibilityStatus = "at_risk"
	GoalFeasibilityStatusShortfall  GoalFeasibilityStatus = "shortfall"
)

// IsValid reports whether s is one of the 5 canonical GoalFeasibilityStatus values.
func (s GoalFeasibilityStatus) IsValid() bool {
	switch s {
	case GoalFeasibilityStatusUnassessed,
		GoalFeasibilityStatusFunded,
		GoalFeasibilityStatusOnTrack,
		GoalFeasibilityStatusAtRisk,
		GoalFeasibilityStatusShortfall:
		return true
	default:
		return false
	}
}

// String returns the canonical wire string for s.
func (s GoalFeasibilityStatus) String() string { return string(s) }

// GoalConflictKind identifies one of the 3 deterministic cross-goal resource or
// dependency conflict classes.
type GoalConflictKind string

const (
	GoalConflictOverallocatedFundingSource GoalConflictKind = "overallocated_funding_source"
	GoalConflictSavingsCapacityDeficit     GoalConflictKind = "savings_capacity_deficit"
	GoalConflictDependencyShortfall        GoalConflictKind = "dependency_shortfall"
)

// IsValid reports whether k is one of the 3 canonical GoalConflictKind values.
func (k GoalConflictKind) IsValid() bool {
	switch k {
	case GoalConflictOverallocatedFundingSource,
		GoalConflictSavingsCapacityDeficit,
		GoalConflictDependencyShortfall:
		return true
	default:
		return false
	}
}

// String returns the canonical wire string for k.
func (k GoalConflictKind) String() string { return string(k) }

// GoalConflictSeverity classifies the severity of a GoalConflict.
type GoalConflictSeverity string

const (
	GoalConflictSeverityWarning GoalConflictSeverity = "warning"
	GoalConflictSeverityError   GoalConflictSeverity = "error"
)

// IsValid reports whether s is warning or error.
func (s GoalConflictSeverity) IsValid() bool {
	return s == GoalConflictSeverityWarning || s == GoalConflictSeverityError
}

// String returns the canonical wire string for s.
func (s GoalConflictSeverity) String() string { return string(s) }

// GoalSensitivitySpec defines optional what-if deltas applied on top of the
// maintained BaselineFinancialPlan assumptions during read-only goal
// feasibility evaluation without mutating stored plan assumptions.
type GoalSensitivitySpec struct {
	ReturnDeltaBps      *int     `json:"returnDeltaBps,omitempty"`
	InflationDeltaBps   *int     `json:"inflationDeltaBps,omitempty"`
	MonthlySavingsDelta *Balance `json:"monthlySavingsDelta,omitempty"`
}

// UnmarshalJSON strictly decodes and validates GoalSensitivitySpec.
func (s *GoalSensitivitySpec) UnmarshalJSON(raw []byte) error {
	type wire GoalSensitivitySpec
	var decoded wire
	if err := contractjson.Object(raw, &decoded); err != nil {
		return err
	}
	canon, err := GoalSensitivitySpec(decoded).Canonical()
	if err != nil {
		return err
	}
	*s = canon
	return nil
}

// Validate checks GoalSensitivitySpec invariants without mutating s.
func (s GoalSensitivitySpec) Validate() error {
	_, err := s.Canonical()
	return err
}

// Canonical validates s and returns a deep-cloned copy.
func (s GoalSensitivitySpec) Canonical() (GoalSensitivitySpec, error) {
	var retDelta *int
	if s.ReturnDeltaBps != nil {
		if *s.ReturnDeltaBps < GoalSensitivityMinReturnDeltaBps || *s.ReturnDeltaBps > GoalSensitivityMaxReturnDeltaBps {
			return GoalSensitivitySpec{}, contractjson.At("returnDeltaBps", fmt.Errorf("returnDeltaBps must be an integer between %d and %d", GoalSensitivityMinReturnDeltaBps, GoalSensitivityMaxReturnDeltaBps))
		}
		cp := *s.ReturnDeltaBps
		retDelta = &cp
	}
	var infDelta *int
	if s.InflationDeltaBps != nil {
		if *s.InflationDeltaBps < GoalSensitivityMinInflationDeltaBps || *s.InflationDeltaBps > GoalSensitivityMaxInflationDeltaBps {
			return GoalSensitivitySpec{}, contractjson.At("inflationDeltaBps", fmt.Errorf("inflationDeltaBps must be an integer between %d and %d", GoalSensitivityMinInflationDeltaBps, GoalSensitivityMaxInflationDeltaBps))
		}
		cp := *s.InflationDeltaBps
		infDelta = &cp
	}
	var savingsDelta *Balance
	if s.MonthlySavingsDelta != nil {
		if _, ok := s.MonthlySavingsDelta.Value(); !ok {
			return GoalSensitivitySpec{}, contractjson.At("monthlySavingsDelta", errors.New("monthlySavingsDelta must be known when supplied"))
		}
		cp := *s.MonthlySavingsDelta
		savingsDelta = &cp
	}
	return GoalSensitivitySpec{
		ReturnDeltaBps:      retDelta,
		InflationDeltaBps:   infDelta,
		MonthlySavingsDelta: savingsDelta,
	}, nil
}

// EvaluateGoalFeasibilityRequest configures a read-only single-snapshot
// evaluation of competing household goals against a maintained
// BaselineFinancialPlan, optional life events, and optional assumption
// sensitivity deltas.
type EvaluateGoalFeasibilityRequest struct {
	AsOf                     string               `json:"asOf"`
	PlanID                   string               `json:"planId,omitempty"`
	GoalIDs                  []string             `json:"goalIds,omitempty"`
	IncludeLifeEventIDs      []string             `json:"includeLifeEventIds,omitempty"`
	HypotheticalLifeEventIDs []string             `json:"hypotheticalLifeEventIds,omitempty"`
	AssumptionSensitivity    *GoalSensitivitySpec `json:"assumptionSensitivity,omitempty"`
	RealEstateMarketValues   map[string]USD       `json:"realEstateMarketValues,omitempty"`
	SymbolPrices             map[string]UnitPrice `json:"symbolPrices,omitempty"`
}

// UnmarshalJSON strictly decodes and canonicalizes EvaluateGoalFeasibilityRequest.
func (r *EvaluateGoalFeasibilityRequest) UnmarshalJSON(raw []byte) error {
	var wire struct {
		AsOf                     string               `json:"asOf"`
		PlanID                   *string              `json:"planId,omitempty"`
		GoalIDs                  json.RawMessage      `json:"goalIds,omitempty"`
		IncludeLifeEventIDs      json.RawMessage      `json:"includeLifeEventIds,omitempty"`
		HypotheticalLifeEventIDs json.RawMessage      `json:"hypotheticalLifeEventIds,omitempty"`
		AssumptionSensitivity    *GoalSensitivitySpec `json:"assumptionSensitivity,omitempty"`
		RealEstateMarketValues   json.RawMessage      `json:"realEstateMarketValues,omitempty"`
		SymbolPrices             json.RawMessage      `json:"symbolPrices,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	planID, err := decodeOtherAssetOptionalString("planId", wire.PlanID)
	if err != nil {
		return err
	}
	var goalIDs []string
	if len(wire.GoalIDs) > 0 {
		goalIDs, err = decodeGoalStringSlice("goalIds", wire.GoalIDs)
		if err != nil {
			return err
		}
	}
	var includeEventIDs []string
	if len(wire.IncludeLifeEventIDs) > 0 {
		includeEventIDs, err = decodeGoalStringSlice("includeLifeEventIds", wire.IncludeLifeEventIDs)
		if err != nil {
			return err
		}
	}
	var hypEventIDs []string
	if len(wire.HypotheticalLifeEventIDs) > 0 {
		hypEventIDs, err = decodeGoalStringSlice("hypotheticalLifeEventIds", wire.HypotheticalLifeEventIDs)
		if err != nil {
			return err
		}
	}
	reValues, err := decodeStrictMap[USD](wire.RealEstateMarketValues)
	if err != nil {
		return contractjson.At("realEstateMarketValues", err)
	}
	symbolPrices, err := decodeStrictMap[UnitPrice](wire.SymbolPrices)
	if err != nil {
		return contractjson.At("symbolPrices", err)
	}
	decoded := EvaluateGoalFeasibilityRequest{
		AsOf:                     wire.AsOf,
		PlanID:                   planID,
		GoalIDs:                  goalIDs,
		IncludeLifeEventIDs:      includeEventIDs,
		HypotheticalLifeEventIDs: hypEventIDs,
		AssumptionSensitivity:    wire.AssumptionSensitivity,
		RealEstateMarketValues:   reValues,
		SymbolPrices:             symbolPrices,
	}
	canon, err := decoded.Canonical()
	if err != nil {
		return err
	}
	*r = canon
	return nil
}

// Validate checks EvaluateGoalFeasibilityRequest fields without mutating r.
func (r EvaluateGoalFeasibilityRequest) Validate() error {
	_, err := r.Canonical()
	return err
}

// Canonical validates r and returns a deep-cloned copy with sorted unique ID slices
// and validated market value / symbol price maps.
func (r EvaluateGoalFeasibilityRequest) Canonical() (EvaluateGoalFeasibilityRequest, error) {
	if err := validateGoalCivilDate(r.AsOf); err != nil {
		return EvaluateGoalFeasibilityRequest{}, contractjson.At("asOf", err)
	}
	if r.PlanID != "" {
		if err := ValidateBaselinePlanID(r.PlanID); err != nil {
			return EvaluateGoalFeasibilityRequest{}, contractjson.At("planId", err)
		}
	}
	goalIDs, err := canonicalizeGoalFeasibilityIDs("goalIds", r.GoalIDs, ValidateHouseholdGoalID)
	if err != nil {
		return EvaluateGoalFeasibilityRequest{}, err
	}
	includeEventIDs, err := canonicalizeGoalFeasibilityIDs("includeLifeEventIds", r.IncludeLifeEventIDs, ValidateHouseholdLifeEventID)
	if err != nil {
		return EvaluateGoalFeasibilityRequest{}, err
	}
	hypEventIDs, err := canonicalizeGoalFeasibilityIDs("hypotheticalLifeEventIds", r.HypotheticalLifeEventIDs, ValidateHouseholdLifeEventID)
	if err != nil {
		return EvaluateGoalFeasibilityRequest{}, err
	}
	var sens *GoalSensitivitySpec
	if r.AssumptionSensitivity != nil {
		canonSens, err := r.AssumptionSensitivity.Canonical()
		if err != nil {
			return EvaluateGoalFeasibilityRequest{}, contractjson.At("assumptionSensitivity", err)
		}
		sens = &canonSens
	}
	reValues, err := validateRiskSlugUSDMap("realEstateMarketValues", r.RealEstateMarketValues)
	if err != nil {
		return EvaluateGoalFeasibilityRequest{}, err
	}
	symbolPrices, err := validateRiskSymbolPrices(r.SymbolPrices)
	if err != nil {
		return EvaluateGoalFeasibilityRequest{}, err
	}
	return EvaluateGoalFeasibilityRequest{
		AsOf:                     r.AsOf,
		PlanID:                   r.PlanID,
		GoalIDs:                  goalIDs,
		IncludeLifeEventIDs:      includeEventIDs,
		HypotheticalLifeEventIDs: hypEventIDs,
		AssumptionSensitivity:    sens,
		RealEstateMarketValues:   reValues,
		SymbolPrices:             symbolPrices,
	}, nil
}

func canonicalizeGoalFeasibilityIDs(field string, ids []string, validate func(string) error) ([]string, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	seen := make(map[string]struct{}, len(ids))
	out := make([]string, 0, len(ids))
	for i, id := range ids {
		idx := strconv.Itoa(i)
		if err := validate(id); err != nil {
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

// GoalBaselineSummary summarizes household monthly savings capacity, planned
// and required monthly goal contributions, capacity shortfall, assumption
// staleness, and underlying baseline diagnostics.
type GoalBaselineSummary struct {
	AvailableMonthlySavingsCapacity Balance              `json:"availableMonthlySavingsCapacity"`
	TotalPlannedMonthly             USD                  `json:"totalPlannedMonthly"`
	TotalRequiredMonthly            USD                  `json:"totalRequiredMonthly"`
	MonthlyCapacityShortfall        Balance              `json:"monthlyCapacityShortfall"`
	AssumptionsStale                bool                 `json:"assumptionsStale"`
	AssumptionsDigest               string               `json:"assumptionsDigest,omitempty"`
	Diagnostics                     []BaselineDiagnostic `json:"diagnostics"`
}

// GoalResolutionOptions records which declared flexibility or spare-capacity
// levers can resolve a goal's expected shortfall.
type GoalResolutionOptions struct {
	AmountFlexibility             string  `json:"amountFlexibility"`
	MinAcceptableAmount           *USD    `json:"minAcceptableAmount,omitempty"`
	MeetsMinAcceptableAmount      bool    `json:"meetsMinAcceptableAmount"`
	TimingFlexibility             string  `json:"timingFlexibility"`
	MaxDelayMonths                int     `json:"maxDelayMonths"`
	MinDelayMonthsToFund          *int    `json:"minDelayMonthsToFund,omitempty"`
	CanCloseWithSpareCapacity     bool    `json:"canCloseWithSpareCapacity"`
	AllocatedSpareCapacityMonthly Balance `json:"allocatedSpareCapacityMonthly"`
}

// GoalFeasibilityItem reports exact-cent funding progress, projected balance,
// shortfall, minimal required contributions, per-source ledgers, resolution
// levers, and missing-input diagnostics for one HouseholdGoal.
type GoalFeasibilityItem struct {
	GoalID                     string                     `json:"goalId"`
	Name                       string                     `json:"name"`
	Category                   HouseholdGoalCategory      `json:"category"`
	Priority                   HouseholdGoalPriority      `json:"priority"`
	PriorityRank               int                        `json:"priorityRank,omitempty"`
	Cadence                    HouseholdGoalCadence       `json:"cadence"`
	Status                     GoalFeasibilityStatus      `json:"status"`
	MonthsToTarget             *int                       `json:"monthsToTarget,omitempty"`
	NominalTarget              Balance                    `json:"nominalTarget"`
	CurrentFunded              Balance                    `json:"currentFunded"`
	ProjectedFunded            Balance                    `json:"projectedFunded"`
	ExpectedShortfall          Balance                    `json:"expectedShortfall"`
	RequiredImmediateLumpSum   Balance                    `json:"requiredImmediateLumpSum"`
	RequiredIncrementalMonthly Balance                    `json:"requiredIncrementalMonthly"`
	SourceProjections          []GoalSourceProjection     `json:"sourceProjections"`
	RecurringOccurrences       []GoalRecurringLedgerEntry `json:"recurringOccurrences,omitempty"`
	ResolutionOptions          GoalResolutionOptions      `json:"resolutionOptions"`
	MissingInputs              []string                   `json:"missingInputs"`
}

// GoalConflict reports one deterministic shared-source overallocation, monthly
// savings capacity deficit, or prerequisite dependency shortfall.
type GoalConflict struct {
	Kind                     GoalConflictKind     `json:"kind"`
	Severity                 GoalConflictSeverity `json:"severity"`
	ResourceKey              string               `json:"resourceKey"`
	GoalIDs                  []string             `json:"goalIds"`
	AllocatedBps             int                  `json:"allocatedBps,omitempty"`
	ExcessBps                int                  `json:"excessBps,omitempty"`
	MonthlyCapacityShortfall *Balance             `json:"monthlyCapacityShortfall,omitempty"`
	Message                  string               `json:"message"`
}

// GoalFeasibilityShift captures pre- vs post-what-if shifts for one goal across
// hypothetical life-event shocks or assumption sensitivity revisions.
type GoalFeasibilityShift struct {
	GoalID                           string                `json:"goalId"`
	StatusBefore                     GoalFeasibilityStatus `json:"statusBefore"`
	StatusAfter                      GoalFeasibilityStatus `json:"statusAfter"`
	ProjectedFundedBefore            Balance               `json:"projectedFundedBefore"`
	ProjectedFundedAfter             Balance               `json:"projectedFundedAfter"`
	ShortfallBefore                  Balance               `json:"shortfallBefore"`
	ShortfallAfter                   Balance               `json:"shortfallAfter"`
	ShortfallDelta                   Balance               `json:"shortfallDelta"`
	RequiredIncrementalMonthlyBefore Balance               `json:"requiredIncrementalMonthlyBefore"`
	RequiredIncrementalMonthlyAfter  Balance               `json:"requiredIncrementalMonthlyAfter"`
	RequiredIncrementalMonthlyDelta  Balance               `json:"requiredIncrementalMonthlyDelta"`
	MinDelayMonthsToFundBefore       *int                  `json:"minDelayMonthsToFundBefore,omitempty"`
	MinDelayMonthsToFundAfter        *int                  `json:"minDelayMonthsToFundAfter,omitempty"`
}

// GoalLifeEventImpact reports pre-shock vs post-shock feasibility diffs when
// EvaluateGoalFeasibilityRequest.HypotheticalLifeEventIDs is non-empty.
type GoalLifeEventImpact struct {
	HypotheticalLifeEventIDs       []string               `json:"hypotheticalLifeEventIds"`
	Completeness                   BaselineCompleteness   `json:"completeness"`
	MissingInputs                  []string               `json:"missingInputs"`
	MonthlyCapacityBefore          Balance                `json:"monthlyCapacityBefore"`
	MonthlyCapacityAfter           Balance                `json:"monthlyCapacityAfter"`
	MonthlyCapacityDelta           Balance                `json:"monthlyCapacityDelta"`
	MonthlyCapacityShortfallBefore Balance                `json:"monthlyCapacityShortfallBefore"`
	MonthlyCapacityShortfallAfter  Balance                `json:"monthlyCapacityShortfallAfter"`
	TotalRequiredMonthlyBefore     USD                    `json:"totalRequiredMonthlyBefore"`
	TotalRequiredMonthlyAfter      USD                    `json:"totalRequiredMonthlyAfter"`
	GoalShifts                     []GoalFeasibilityShift `json:"goalShifts"`
	PostShockGoals                 []GoalFeasibilityItem  `json:"postShockGoals"`
	PostShockConflicts             []GoalConflict         `json:"postShockConflicts"`
}

// GoalSensitivityResult reports pre-revision vs post-revision feasibility diffs
// when EvaluateGoalFeasibilityRequest.AssumptionSensitivity is non-nil.
type GoalSensitivityResult struct {
	Spec                           GoalSensitivitySpec    `json:"spec"`
	MonthlyCapacityBefore          Balance                `json:"monthlyCapacityBefore"`
	MonthlyCapacityAfter           Balance                `json:"monthlyCapacityAfter"`
	MonthlyCapacityDelta           Balance                `json:"monthlyCapacityDelta"`
	MonthlyCapacityShortfallBefore Balance                `json:"monthlyCapacityShortfallBefore"`
	MonthlyCapacityShortfallAfter  Balance                `json:"monthlyCapacityShortfallAfter"`
	TotalRequiredMonthlyBefore     USD                    `json:"totalRequiredMonthlyBefore"`
	TotalRequiredMonthlyAfter      USD                    `json:"totalRequiredMonthlyAfter"`
	GoalShifts                     []GoalFeasibilityShift `json:"goalShifts"`
	RevisedGoals                   []GoalFeasibilityItem  `json:"revisedGoals"`
	RevisedConflicts               []GoalConflict         `json:"revisedConflicts"`
}

// GoalFeasibilityResult is the read-only deterministic output of
// (*Household).EvaluateGoalFeasibility.
type GoalFeasibilityResult struct {
	AsOf                 string                 `json:"asOf"`
	PlanID               string                 `json:"planId"`
	PlanRevision         Revision               `json:"planRevision"`
	HouseholdStateDigest string                 `json:"householdStateDigest"`
	Completeness         BaselineCompleteness   `json:"completeness"`
	MissingInputs        []string               `json:"missingInputs"`
	BaselineSummary      GoalBaselineSummary    `json:"baselineSummary"`
	Goals                []GoalFeasibilityItem  `json:"goals"`
	Conflicts            []GoalConflict         `json:"conflicts"`
	LifeEventImpact      *GoalLifeEventImpact   `json:"lifeEventImpact,omitempty"`
	Sensitivity          *GoalSensitivityResult `json:"sensitivity,omitempty"`
}
