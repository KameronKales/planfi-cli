package planning

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"slices"
	"strconv"
	"strings"

	"github.com/KameronKales/planfi-cli/internal/contractjson"
)

// Canonical EvaluateMandate v1 rule identifiers (in fixed 5-rule evaluation
// order) and compliance status tokens.
const (
	MandateRuleCashReserve         = "cash_reserve"
	MandateRuleMonthlyInvestTarget = "monthly_invest_target"
	MandateRuleAllocationTargets   = "allocation_targets"
	MandateRuleMaxSingleStock      = "max_single_stock"
	MandateRuleUmbrellaCoverage    = "umbrella_coverage"

	MandateStatusPass          = "pass"
	MandateStatusWarn          = "warn"
	MandateStatusBreach        = "breach"
	MandateStatusIncomplete    = "incomplete"
	MandateStatusNotApplicable = "not_applicable"

	// MandateRuleCount is the fixed number of policy rules emitted by
	// EvaluateMandate in canonical order.
	MandateRuleCount = 5

	// Canonical MandateGoalAlignmentSummary alignment status tokens.
	MandateGoalAlignmentAligned       = "aligned"
	MandateGoalAlignmentBelowFloor    = "below_floor"
	MandateGoalAlignmentBelowTarget   = "below_target"
	MandateGoalAlignmentMisaligned    = "misaligned"
	MandateGoalAlignmentIncomplete    = "incomplete"
	MandateGoalAlignmentNotApplicable = "not_applicable"
)

// IsValidMandateRuleID reports whether id is one of the five canonical
// EvaluateMandate rule identifiers.
func IsValidMandateRuleID(id string) bool {
	switch id {
	case MandateRuleCashReserve,
		MandateRuleMonthlyInvestTarget,
		MandateRuleAllocationTargets,
		MandateRuleMaxSingleStock,
		MandateRuleUmbrellaCoverage:
		return true
	default:
		return false
	}
}

// IsValidMandateStatus reports whether status is one of the five canonical
// EvaluateMandate rule status tokens.
func IsValidMandateStatus(status string) bool {
	switch status {
	case MandateStatusPass,
		MandateStatusWarn,
		MandateStatusBreach,
		MandateStatusIncomplete,
		MandateStatusNotApplicable:
		return true
	default:
		return false
	}
}

func mandateCanonicalRuleOrder() [MandateRuleCount]string {
	return [MandateRuleCount]string{
		MandateRuleCashReserve,
		MandateRuleMonthlyInvestTarget,
		MandateRuleAllocationTargets,
		MandateRuleMaxSingleStock,
		MandateRuleUmbrellaCoverage,
	}
}

// EvaluateMandateRequest configures a deterministic, read-only single-snapshot
// compliance evaluation of the active HouseholdMandate as of AsOf.
type EvaluateMandateRequest struct {
	AsOf                      string               `json:"asOf"`
	Month                     string               `json:"month,omitempty"`
	AccountIDs                []string             `json:"accountIds,omitempty"`
	RealEstateMarketValues    map[string]USD       `json:"realEstateMarketValues,omitempty"`
	NetWorthOverrideUSD       *USD                 `json:"netWorthOverrideUsd,omitempty"`
	SymbolPrices              map[string]UnitPrice `json:"symbolPrices,omitempty"`
	EmployerSymbols           []string             `json:"employerSymbols,omitempty"`
	ExcludeDiversifiedSymbols []string             `json:"excludeDiversifiedSymbols,omitempty"`
	LiquidCashOverrideUSD     *USD                 `json:"liquidCashOverrideUsd,omitempty"`
}

// UnmarshalJSON strictly decodes an EvaluateMandateRequest JSON object,
// rejecting unknown fields, duplicate keys (including within maps), missing
// required fields, nulls (including null slice elements), explicit blank month,
// and invalid domain values with RFC 6901 JSON Pointer errors.
func (r *EvaluateMandateRequest) UnmarshalJSON(raw []byte) error {
	var wire struct {
		AsOf                      string          `json:"asOf"`
		Month                     *string         `json:"month,omitempty"`
		AccountIDs                json.RawMessage `json:"accountIds,omitempty"`
		RealEstateMarketValues    json.RawMessage `json:"realEstateMarketValues,omitempty"`
		NetWorthOverrideUSD       *USD            `json:"netWorthOverrideUsd,omitempty"`
		SymbolPrices              json.RawMessage `json:"symbolPrices,omitempty"`
		EmployerSymbols           json.RawMessage `json:"employerSymbols,omitempty"`
		ExcludeDiversifiedSymbols json.RawMessage `json:"excludeDiversifiedSymbols,omitempty"`
		LiquidCashOverrideUSD     *USD            `json:"liquidCashOverrideUsd,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}

	month := ""
	if wire.Month != nil {
		if strings.TrimSpace(*wire.Month) == "" {
			return contractjson.At("month", errors.New("month must be a valid YYYY-MM month when supplied"))
		}
		month = *wire.Month
	}

	accountIDs, err := decodeStrictStringSlice(wire.AccountIDs)
	if err != nil {
		return contractjson.At("accountIds", err)
	}
	realEstateMarketValues, err := decodeStrictMap[USD](wire.RealEstateMarketValues)
	if err != nil {
		return contractjson.At("realEstateMarketValues", err)
	}
	symbolPrices, err := decodeStrictMap[UnitPrice](wire.SymbolPrices)
	if err != nil {
		return contractjson.At("symbolPrices", err)
	}
	employerSymbols, err := decodeStrictStringSlice(wire.EmployerSymbols)
	if err != nil {
		return contractjson.At("employerSymbols", err)
	}
	excludeDiversifiedSymbols, err := decodeStrictStringSlice(wire.ExcludeDiversifiedSymbols)
	if err != nil {
		return contractjson.At("excludeDiversifiedSymbols", err)
	}

	decoded := EvaluateMandateRequest{
		AsOf:                      wire.AsOf,
		Month:                     month,
		AccountIDs:                accountIDs,
		RealEstateMarketValues:    realEstateMarketValues,
		NetWorthOverrideUSD:       wire.NetWorthOverrideUSD,
		SymbolPrices:              symbolPrices,
		EmployerSymbols:           employerSymbols,
		ExcludeDiversifiedSymbols: excludeDiversifiedSymbols,
		LiquidCashOverrideUSD:     wire.LiquidCashOverrideUSD,
	}
	canon, err := decoded.Canonical()
	if err != nil {
		return err
	}
	*r = canon
	return nil
}

// Validate checks all EvaluateMandateRequest invariants without mutating r.
func (r EvaluateMandateRequest) Validate() error {
	_, err := r.Canonical()
	return err
}

// Canonical validates r and returns a cloned copy with normalized symbols,
// cloned maps/pointers, and preserved AccountIDs order so downstream store
// lookups report exact caller /accountIds/<idx> pointers.
func (r EvaluateMandateRequest) Canonical() (EvaluateMandateRequest, error) {
	if err := validateInsurancePolicyCivilDate("asOf", r.AsOf); err != nil {
		return EvaluateMandateRequest{}, contractjson.At("asOf", err)
	}
	if r.Month != "" {
		if _, err := parseBillVarianceMonth(r.Month, "month"); err != nil {
			return EvaluateMandateRequest{}, err
		}
		if r.Month > r.AsOf[:7] {
			return EvaluateMandateRequest{}, contractjson.At("month", fmt.Errorf("month %s cannot be after asOf month %s", r.Month, r.AsOf[:7]))
		}
	}

	accountIDs, err := validateMandateAccountIDs(r.AccountIDs)
	if err != nil {
		return EvaluateMandateRequest{}, err
	}
	realEstateValues, err := validateRiskSlugUSDMap("realEstateMarketValues", r.RealEstateMarketValues)
	if err != nil {
		return EvaluateMandateRequest{}, err
	}
	if r.NetWorthOverrideUSD != nil && r.NetWorthOverrideUSD.Cents() < 0 {
		return EvaluateMandateRequest{}, contractjson.At("netWorthOverrideUsd", errors.New("netWorthOverrideUsd must be greater than or equal to $0.00"))
	}
	symbolPrices, err := validateRiskSymbolPrices(r.SymbolPrices)
	if err != nil {
		return EvaluateMandateRequest{}, err
	}
	employerSymbols, err := validateRiskSymbolList("employerSymbols", r.EmployerSymbols)
	if err != nil {
		return EvaluateMandateRequest{}, err
	}
	excludeDiversifiedSymbols, err := validateRiskSymbolList("excludeDiversifiedSymbols", r.ExcludeDiversifiedSymbols)
	if err != nil {
		return EvaluateMandateRequest{}, err
	}
	if r.LiquidCashOverrideUSD != nil && r.LiquidCashOverrideUSD.Cents() < 0 {
		return EvaluateMandateRequest{}, contractjson.At("liquidCashOverrideUsd", errors.New("liquidCashOverrideUsd must be greater than or equal to $0.00"))
	}

	return EvaluateMandateRequest{
		AsOf:                      r.AsOf,
		Month:                     r.Month,
		AccountIDs:                accountIDs,
		RealEstateMarketValues:    realEstateValues,
		NetWorthOverrideUSD:       cloneUSDPtr(r.NetWorthOverrideUSD),
		SymbolPrices:              symbolPrices,
		EmployerSymbols:           employerSymbols,
		ExcludeDiversifiedSymbols: excludeDiversifiedSymbols,
		LiquidCashOverrideUSD:     cloneUSDPtr(r.LiquidCashOverrideUSD),
	}, nil
}

// EffectiveMonth returns Month when supplied, or AsOf[:7] when AsOf is a valid
// YYYY-MM-DD date.
func (r EvaluateMandateRequest) EffectiveMonth() string {
	if r.Month != "" {
		return r.Month
	}
	if len(r.AsOf) >= 7 {
		return r.AsOf[:7]
	}
	return ""
}

// MandateComplianceSummary aggregates deterministic rule status and materiality
// counts across the fixed 5-rule EvaluateMandate output.
type MandateComplianceSummary struct {
	TotalRules          int `json:"totalRules"`
	PassCount           int `json:"passCount"`
	WarnCount           int `json:"warnCount"`
	BreachCount         int `json:"breachCount"`
	IncompleteCount     int `json:"incompleteCount"`
	NotApplicableCount  int `json:"notApplicableCount"`
	MaterialBreachCount int `json:"materialBreachCount"`
	MaterialWarnCount   int `json:"materialWarnCount"`
}

// UnmarshalJSON strictly decodes a MandateComplianceSummary JSON object.
func (s *MandateComplianceSummary) UnmarshalJSON(raw []byte) error {
	type wire MandateComplianceSummary
	return contractjson.Object(raw, (*wire)(s))
}

// MandateAllocationEvaluation reports exact-cent and exact-bps compliance for
// one asset class against the household's MandateAllocationTarget band.
type MandateAllocationEvaluation struct {
	AssetClass  string `json:"assetClass"`
	TargetBps   int    `json:"targetBps"`
	BandBps     int    `json:"bandBps"`
	ActualBps   int    `json:"actualBps"`
	DriftBps    int    `json:"driftBps"`
	ObservedUSD USD    `json:"observedUsd"`
	TargetUSD   USD    `json:"targetUsd"`
	VarianceUSD USD    `json:"varianceUsd"`
	Status      string `json:"status"`
	Material    bool   `json:"material"`
}

// UnmarshalJSON strictly decodes a MandateAllocationEvaluation JSON object.
func (e *MandateAllocationEvaluation) UnmarshalJSON(raw []byte) error {
	type wire MandateAllocationEvaluation
	return contractjson.Object(raw, (*wire)(e))
}

// MandateRuleDiagnostic records one structured completeness gap or compliance
// detail emitted by a single mandate rule evaluation.
type MandateRuleDiagnostic struct {
	Code       string `json:"code"`
	SubjectRef string `json:"subjectRef,omitempty"`
	Message    string `json:"message"`
}

// UnmarshalJSON strictly decodes a MandateRuleDiagnostic JSON object.
func (d *MandateRuleDiagnostic) UnmarshalJSON(raw []byte) error {
	type wire MandateRuleDiagnostic
	return contractjson.Object(raw, (*wire)(d))
}

// MandateRuleEvaluation reports the deterministic compliance status, exact-cent
// and exact-bps variances, materiality, optional allocation details, and
// diagnostics for one canonical mandate rule.
type MandateRuleEvaluation struct {
	RuleID               string                        `json:"ruleId"`
	Status               string                        `json:"status"`
	Material             bool                          `json:"material"`
	ObservedUSD          Balance                       `json:"observedUsd"`
	TargetUSD            Balance                       `json:"targetUsd"`
	VarianceUSD          Balance                       `json:"varianceUsd"`
	SecondaryVarianceUSD *Balance                      `json:"secondaryVarianceUsd,omitempty"`
	ObservedBps          *int                          `json:"observedBps,omitempty"`
	TargetBps            *int                          `json:"targetBps,omitempty"`
	VarianceBps          *int                          `json:"varianceBps,omitempty"`
	SubjectRef           string                        `json:"subjectRef,omitempty"`
	Message              string                        `json:"message"`
	AllocationDetails    []MandateAllocationEvaluation `json:"allocationDetails,omitempty"`
	Diagnostics          []MandateRuleDiagnostic       `json:"diagnostics"`
}

// UnmarshalJSON strictly decodes a MandateRuleEvaluation JSON object, rejecting
// unknown fields, duplicate keys, missing required fields, and null slice
// elements with RFC 6901 JSON Pointer errors.
func (e *MandateRuleEvaluation) UnmarshalJSON(raw []byte) error {
	var wire struct {
		RuleID               string          `json:"ruleId"`
		Status               string          `json:"status"`
		Material             bool            `json:"material"`
		ObservedUSD          Balance         `json:"observedUsd"`
		TargetUSD            Balance         `json:"targetUsd"`
		VarianceUSD          Balance         `json:"varianceUsd"`
		SecondaryVarianceUSD *Balance        `json:"secondaryVarianceUsd,omitempty"`
		ObservedBps          *int            `json:"observedBps,omitempty"`
		TargetBps            *int            `json:"targetBps,omitempty"`
		VarianceBps          *int            `json:"varianceBps,omitempty"`
		SubjectRef           string          `json:"subjectRef,omitempty"`
		Message              string          `json:"message"`
		AllocationDetails    json.RawMessage `json:"allocationDetails,omitempty"`
		Diagnostics          json.RawMessage `json:"diagnostics"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	details, err := decodeStrictObjectSlice[MandateAllocationEvaluation](wire.AllocationDetails)
	if err != nil {
		return contractjson.At("allocationDetails", err)
	}
	diagnostics, err := decodeStrictObjectSlice[MandateRuleDiagnostic](wire.Diagnostics)
	if err != nil {
		return contractjson.At("diagnostics", err)
	}
	*e = MandateRuleEvaluation{
		RuleID:               wire.RuleID,
		Status:               wire.Status,
		Material:             wire.Material,
		ObservedUSD:          wire.ObservedUSD,
		TargetUSD:            wire.TargetUSD,
		VarianceUSD:          wire.VarianceUSD,
		SecondaryVarianceUSD: wire.SecondaryVarianceUSD,
		ObservedBps:          wire.ObservedBps,
		TargetBps:            wire.TargetBps,
		VarianceBps:          wire.VarianceBps,
		SubjectRef:           wire.SubjectRef,
		Message:              wire.Message,
		AllocationDetails:    details,
		Diagnostics:          diagnostics,
	}
	return nil
}

// MandateGoalAlignmentSummary reports additive cross-checks between active
// HouseholdGoal records as of EvaluateMandateRequest.AsOf and the active
// HouseholdMandate policy without altering any of the 5 canonical mandate
// rules. Omitted from EvaluateMandateResult when 0 active goals exist.
type MandateGoalAlignmentSummary struct {
	ActiveGoalCount                int                     `json:"activeGoalCount"`
	EmergencyReserveGoalCount      int                     `json:"emergencyReserveGoalCount"`
	ConflictCount                  int                     `json:"conflictCount"`
	EmergencyReserveGoalTargetUSD  Balance                 `json:"emergencyReserveGoalTargetUsd"`
	EmergencyReserveAlignment      string                  `json:"emergencyReserveAlignment"`
	EmergencyReserveVarianceFloor  *Balance                `json:"emergencyReserveVarianceFloorUsd,omitempty"`
	EmergencyReserveVarianceTarget *Balance                `json:"emergencyReserveVarianceTargetUsd,omitempty"`
	TotalPlannedMonthlyUSD         USD                     `json:"totalPlannedMonthlyUsd"`
	PlannedMonthlyInvestmentUSD    USD                     `json:"plannedMonthlyInvestmentUsd"`
	MonthlyInvestTargetUSD         USD                     `json:"monthlyInvestTargetUsd"`
	MonthlyInvestVarianceUSD       USD                     `json:"monthlyInvestVarianceUsd"`
	MonthlyInvestAlignment         string                  `json:"monthlyInvestAlignment"`
	TaxPriorityAlignment           string                  `json:"taxPriorityAlignment"`
	AlignedTaxPriorityTokens       []string                `json:"alignedTaxPriorityTokens"`
	Diagnostics                    []MandateRuleDiagnostic `json:"diagnostics"`
}

// UnmarshalJSON strictly decodes a MandateGoalAlignmentSummary JSON object,
// rejecting unknown fields, duplicate keys, missing required fields, and null
// slice elements with RFC 6901 JSON Pointer errors.
func (g *MandateGoalAlignmentSummary) UnmarshalJSON(raw []byte) error {
	var wire struct {
		ActiveGoalCount                int             `json:"activeGoalCount"`
		EmergencyReserveGoalCount      int             `json:"emergencyReserveGoalCount"`
		ConflictCount                  int             `json:"conflictCount"`
		EmergencyReserveGoalTargetUSD  Balance         `json:"emergencyReserveGoalTargetUsd"`
		EmergencyReserveAlignment      string          `json:"emergencyReserveAlignment"`
		EmergencyReserveVarianceFloor  *Balance        `json:"emergencyReserveVarianceFloorUsd,omitempty"`
		EmergencyReserveVarianceTarget *Balance        `json:"emergencyReserveVarianceTargetUsd,omitempty"`
		TotalPlannedMonthlyUSD         USD             `json:"totalPlannedMonthlyUsd"`
		PlannedMonthlyInvestmentUSD    USD             `json:"plannedMonthlyInvestmentUsd"`
		MonthlyInvestTargetUSD         USD             `json:"monthlyInvestTargetUsd"`
		MonthlyInvestVarianceUSD       USD             `json:"monthlyInvestVarianceUsd"`
		MonthlyInvestAlignment         string          `json:"monthlyInvestAlignment"`
		TaxPriorityAlignment           string          `json:"taxPriorityAlignment"`
		AlignedTaxPriorityTokens       json.RawMessage `json:"alignedTaxPriorityTokens"`
		Diagnostics                    json.RawMessage `json:"diagnostics"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	tokens, err := decodeStrictStringSlice(wire.AlignedTaxPriorityTokens)
	if err != nil {
		return contractjson.At("alignedTaxPriorityTokens", err)
	}
	diags, err := decodeStrictObjectSlice[MandateRuleDiagnostic](wire.Diagnostics)
	if err != nil {
		return contractjson.At("diagnostics", err)
	}
	*g = MandateGoalAlignmentSummary{
		ActiveGoalCount:                wire.ActiveGoalCount,
		EmergencyReserveGoalCount:      wire.EmergencyReserveGoalCount,
		ConflictCount:                  wire.ConflictCount,
		EmergencyReserveGoalTargetUSD:  wire.EmergencyReserveGoalTargetUSD,
		EmergencyReserveAlignment:      wire.EmergencyReserveAlignment,
		EmergencyReserveVarianceFloor:  wire.EmergencyReserveVarianceFloor,
		EmergencyReserveVarianceTarget: wire.EmergencyReserveVarianceTarget,
		TotalPlannedMonthlyUSD:         wire.TotalPlannedMonthlyUSD,
		PlannedMonthlyInvestmentUSD:    wire.PlannedMonthlyInvestmentUSD,
		MonthlyInvestTargetUSD:         wire.MonthlyInvestTargetUSD,
		MonthlyInvestVarianceUSD:       wire.MonthlyInvestVarianceUSD,
		MonthlyInvestAlignment:         wire.MonthlyInvestAlignment,
		TaxPriorityAlignment:           wire.TaxPriorityAlignment,
		AlignedTaxPriorityTokens:       tokens,
		Diagnostics:                    diags,
	}
	return nil
}

// EvaluateMandateResult is the v1 deterministic single-snapshot output of
// (*Household).EvaluateMandate.
type EvaluateMandateResult struct {
	AsOf                string                       `json:"asOf"`
	Month               string                       `json:"month"`
	SnapshotDigest      string                       `json:"snapshotDigest"`
	MandateRevision     Revision                     `json:"mandateRevision"`
	MandateEffectiveAt  string                       `json:"mandateEffectiveAt"`
	AlertMaterialityUSD USD                          `json:"alertMaterialityUsd"`
	TaxPriorityOrder    []string                     `json:"taxPriorityOrder"`
	FamilyPriorities    []string                     `json:"familyPriorities"`
	OverallStatus       string                       `json:"overallStatus"`
	Complete            bool                         `json:"complete"`
	Summary             MandateComplianceSummary     `json:"summary"`
	Rules               []MandateRuleEvaluation      `json:"rules"`
	GoalAlignment       *MandateGoalAlignmentSummary `json:"goalAlignment,omitempty"`
}

// UnmarshalJSON strictly decodes an EvaluateMandateResult JSON object,
// rejecting unknown fields, duplicate keys, missing required fields, and null
// slice elements with RFC 6901 JSON Pointer errors.
func (r *EvaluateMandateResult) UnmarshalJSON(raw []byte) error {
	var wire struct {
		AsOf                string                       `json:"asOf"`
		Month               string                       `json:"month"`
		SnapshotDigest      string                       `json:"snapshotDigest"`
		MandateRevision     Revision                     `json:"mandateRevision"`
		MandateEffectiveAt  string                       `json:"mandateEffectiveAt"`
		AlertMaterialityUSD USD                          `json:"alertMaterialityUsd"`
		TaxPriorityOrder    json.RawMessage              `json:"taxPriorityOrder"`
		FamilyPriorities    json.RawMessage              `json:"familyPriorities"`
		OverallStatus       string                       `json:"overallStatus"`
		Complete            bool                         `json:"complete"`
		Summary             MandateComplianceSummary     `json:"summary"`
		Rules               json.RawMessage              `json:"rules"`
		GoalAlignment       *MandateGoalAlignmentSummary `json:"goalAlignment,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	taxOrder, err := decodeStrictStringSlice(wire.TaxPriorityOrder)
	if err != nil {
		return contractjson.At("taxPriorityOrder", err)
	}
	priorities, err := decodeStrictStringSlice(wire.FamilyPriorities)
	if err != nil {
		return contractjson.At("familyPriorities", err)
	}
	rules, err := decodeStrictObjectSlice[MandateRuleEvaluation](wire.Rules)
	if err != nil {
		return contractjson.At("rules", err)
	}
	*r = EvaluateMandateResult{
		AsOf:                wire.AsOf,
		Month:               wire.Month,
		SnapshotDigest:      wire.SnapshotDigest,
		MandateRevision:     wire.MandateRevision,
		MandateEffectiveAt:  wire.MandateEffectiveAt,
		AlertMaterialityUSD: wire.AlertMaterialityUSD,
		TaxPriorityOrder:    taxOrder,
		FamilyPriorities:    priorities,
		OverallStatus:       wire.OverallStatus,
		Complete:            wire.Complete,
		Summary:             wire.Summary,
		Rules:               rules,
		GoalAlignment:       wire.GoalAlignment,
	}
	return nil
}

type mandateAllocationBandOutcome struct {
	Details  []MandateAllocationEvaluation
	Worst    MandateAllocationEvaluation
	Status   string
	Material bool
}

// evaluateMandateAllocationBands evaluates per-class and rule-level allocation
// band compliance using exact rational math/big cross-multiplication with zero
// floating-point drift.
//
// For each asset class in the union of targets and positive observedByClass
// entries (unmandated classes receive implicit targetBps=0, bandBps=0):
//   - actualBps   = computeRiskBps(observedCents, totalCents)
//   - targetCents = scaleByBps(totalCents, targetBps)
//   - variance    = observedCents - targetCents
//   - driftBps    = actualBps - targetBps
//   - D = |observedCents*10000 - totalCents*targetBps|, B = totalCents*bandBps:
//     breach when D > B, warn when bandBps > 0 && 5*D >= 4*B, pass otherwise.
//   - material = (status != pass) && |variance| >= alertMaterialityCents.
//
// Details are sorted ascending by assetClass; Worst is selected by
// (severity desc, abs(varianceCents) desc, abs(driftBps) desc, assetClass asc)
// without cancelling offsetting drifts across classes; rule-level Material is
// true iff any class detail is material.
func evaluateMandateAllocationBands(
	targets []MandateAllocationTarget,
	observedByClass map[string]int64,
	alertMaterialityCents int64,
) (mandateAllocationBandOutcome, error) {
	if alertMaterialityCents < 0 {
		return mandateAllocationBandOutcome{}, contractjson.Invalid(errors.New("alertMaterialityCents must be nonnegative"))
	}
	canonTargets, err := canonicalizeMandateAllocationTargets(targets)
	if err != nil {
		return mandateAllocationBandOutcome{}, err
	}

	targetByClass := make(map[string]MandateAllocationTarget, len(canonTargets))
	classSet := make(map[string]struct{}, len(canonTargets)+len(observedByClass))
	for _, t := range canonTargets {
		targetByClass[t.AssetClass] = t
		classSet[t.AssetClass] = struct{}{}
	}

	var totalCents int64
	obsKeys := make([]string, 0, len(observedByClass))
	for c := range observedByClass {
		obsKeys = append(obsKeys, c)
	}
	slices.Sort(obsKeys)
	for _, c := range obsKeys {
		if !validAssetClass(c) {
			return mandateAllocationBandOutcome{}, contractjson.Invalid(fmt.Errorf("invalid assetClass %q", c))
		}
		v := observedByClass[c]
		if v < 0 {
			return mandateAllocationBandOutcome{}, contractjson.Invalid(fmt.Errorf("observed cents for assetClass %q must be nonnegative", c))
		}
		next, err := checkedAdd64(totalCents, v)
		if err != nil {
			return mandateAllocationBandOutcome{}, err
		}
		totalCents = next
		if v > 0 {
			classSet[c] = struct{}{}
		}
	}
	if totalCents <= 0 {
		return mandateAllocationBandOutcome{}, contractjson.Invalid(errors.New("total portfolio cents must be positive"))
	}

	classes := make([]string, 0, len(classSet))
	for c := range classSet {
		classes = append(classes, c)
	}
	slices.Sort(classes)

	details := make([]MandateAllocationEvaluation, 0, len(classes))
	anyMaterial := false
	for _, c := range classes {
		observedCents := observedByClass[c]
		t := targetByClass[c] // zero-valued TargetBps=0, BandBps=0 for unmandated classes

		actualBps, err := computeRiskBps(observedCents, totalCents)
		if err != nil {
			return mandateAllocationBandOutcome{}, err
		}
		targetCents, err := scaleByBps(totalCents, t.TargetBps)
		if err != nil {
			return mandateAllocationBandOutcome{}, err
		}
		varianceCents, err := checkedSub64(observedCents, targetCents)
		if err != nil {
			return mandateAllocationBandOutcome{}, err
		}
		status := classifyMandateAllocationBand(observedCents, totalCents, t.TargetBps, t.BandBps)
		material := status != MandateStatusPass && isMaterialMandateVariance(varianceCents, alertMaterialityCents)
		if material {
			anyMaterial = true
		}

		details = append(details, MandateAllocationEvaluation{
			AssetClass:  c,
			TargetBps:   t.TargetBps,
			BandBps:     t.BandBps,
			ActualBps:   actualBps,
			DriftBps:    actualBps - t.TargetBps,
			ObservedUSD: USDFromCents(observedCents),
			TargetUSD:   USDFromCents(targetCents),
			VarianceUSD: USDFromCents(varianceCents),
			Status:      status,
			Material:    material,
		})
	}

	worst, ok := selectWorstMandateAllocation(details)
	if !ok {
		return mandateAllocationBandOutcome{}, contractjson.Invalid(errors.New("no allocation classes to evaluate"))
	}
	return mandateAllocationBandOutcome{
		Details:  details,
		Worst:    worst,
		Status:   worst.Status,
		Material: anyMaterial,
	}, nil
}

// classifyMandateAllocationBand classifies one asset class using exact rational
// integer arithmetic:
//
//	D = |observedCents * 10000 - totalCents * targetBps|
//	B = totalCents * bandBps
//	breach iff D > B
//	warn   iff D <= B && bandBps > 0 && 5*D >= 4*B
//	pass   otherwise
func classifyMandateAllocationBand(observedCents, totalCents int64, targetBps, bandBps int) string {
	obsScaled := new(big.Int).Mul(big.NewInt(observedCents), big.NewInt(10000))
	tgtScaled := new(big.Int).Mul(big.NewInt(totalCents), big.NewInt(int64(targetBps)))
	driftNum := new(big.Int).Sub(obsScaled, tgtScaled)
	driftNum.Abs(driftNum)

	bandBound := new(big.Int).Mul(big.NewInt(totalCents), big.NewInt(int64(bandBps)))
	if driftNum.Cmp(bandBound) > 0 {
		return MandateStatusBreach
	}
	if bandBps > 0 {
		fiveD := new(big.Int).Mul(big.NewInt(5), driftNum)
		fourB := new(big.Int).Mul(big.NewInt(4), bandBound)
		if fiveD.Cmp(fourB) >= 0 {
			return MandateStatusWarn
		}
	}
	return MandateStatusPass
}

// selectWorstMandateAllocation picks the worst offending allocation evaluation
// using deterministic precedence:
//
//	severity desc (breach > warn > pass)
//	-> abs(varianceCents) desc
//	-> abs(driftBps) desc
//	-> assetClass asc
func selectWorstMandateAllocation(details []MandateAllocationEvaluation) (MandateAllocationEvaluation, bool) {
	if len(details) == 0 {
		return MandateAllocationEvaluation{}, false
	}
	worst := details[0]
	for _, cand := range details[1:] {
		if compareMandateAllocationWorst(cand, worst) < 0 {
			worst = cand
		}
	}
	return worst, true
}

func compareMandateAllocationWorst(a, b MandateAllocationEvaluation) int {
	if c := cmp.Compare(mandateAllocationStatusRank(b.Status), mandateAllocationStatusRank(a.Status)); c != 0 {
		return c
	}
	if c := compareAbsInt64Desc(a.VarianceUSD.Cents(), b.VarianceUSD.Cents()); c != 0 {
		return c
	}
	if c := compareAbsInt64Desc(int64(a.DriftBps), int64(b.DriftBps)); c != 0 {
		return c
	}
	return cmp.Compare(a.AssetClass, b.AssetClass)
}

func mandateAllocationStatusRank(status string) int {
	switch status {
	case MandateStatusBreach:
		return 3
	case MandateStatusWarn:
		return 2
	case MandateStatusPass:
		return 1
	default:
		return 0
	}
}

func compareAbsInt64Desc(a, b int64) int {
	absA := new(big.Int).Abs(big.NewInt(a))
	absB := new(big.Int).Abs(big.NewInt(b))
	return absB.Cmp(absA)
}

// isMaterialMandateVariance reports whether |varianceCents| >= alertMaterialityCents
// without signed int64 negation overflow.
func isMaterialMandateVariance(varianceCents, alertMaterialityCents int64) bool {
	if alertMaterialityCents < 0 {
		return false
	}
	absVar := new(big.Int).Abs(big.NewInt(varianceCents))
	return absVar.Cmp(big.NewInt(alertMaterialityCents)) >= 0
}

// summarizeMandateRules validates the fixed 5-rule canonical slice and computes
// MandateComplianceSummary, OverallStatus (breach > warn > incomplete > pass),
// and Complete == (IncompleteCount == 0).
func summarizeMandateRules(rules []MandateRuleEvaluation) (MandateComplianceSummary, string, bool, error) {
	if len(rules) != MandateRuleCount {
		return MandateComplianceSummary{}, "", false, contractjson.Invalid(fmt.Errorf("expected exactly %d mandate rules, got %d", MandateRuleCount, len(rules)))
	}
	order := mandateCanonicalRuleOrder()
	summary := MandateComplianceSummary{
		TotalRules: MandateRuleCount,
	}
	for i, rule := range rules {
		if rule.RuleID != order[i] {
			return MandateComplianceSummary{}, "", false, contractjson.At("rules", contractjson.At(strconv.Itoa(i), fmt.Errorf("expected ruleId %q, got %q", order[i], rule.RuleID)))
		}
		switch rule.Status {
		case MandateStatusPass:
			summary.PassCount++
		case MandateStatusWarn:
			summary.WarnCount++
			if rule.Material {
				summary.MaterialWarnCount++
			}
		case MandateStatusBreach:
			summary.BreachCount++
			if rule.Material {
				summary.MaterialBreachCount++
			}
		case MandateStatusIncomplete:
			summary.IncompleteCount++
		case MandateStatusNotApplicable:
			summary.NotApplicableCount++
		default:
			return MandateComplianceSummary{}, "", false, contractjson.At("rules", contractjson.At(strconv.Itoa(i), fmt.Errorf("invalid mandate rule status %q", rule.Status)))
		}
	}
	overall := mandateOverallStatus(summary)
	complete := summary.IncompleteCount == 0
	return summary, overall, complete, nil
}

// mandateOverallStatus returns the deterministic aggregate status following
// breach > warn > incomplete > pass precedence.
func mandateOverallStatus(summary MandateComplianceSummary) string {
	switch {
	case summary.BreachCount > 0:
		return MandateStatusBreach
	case summary.WarnCount > 0:
		return MandateStatusWarn
	case summary.IncompleteCount > 0:
		return MandateStatusIncomplete
	default:
		return MandateStatusPass
	}
}

func validateMandateAccountIDs(ids []string) ([]string, error) {
	if ids == nil {
		return nil, nil
	}
	if len(ids) == 0 {
		return nil, contractjson.At("accountIds", errors.New("accountIds must contain at least one account ID when supplied"))
	}
	seen := make(map[string]struct{}, len(ids))
	out := make([]string, 0, len(ids))
	for i, id := range ids {
		idx := strconv.Itoa(i)
		if !inventoryLabel(id) {
			return nil, contractjson.At("accountIds", contractjson.At(idx, errors.New("accountId must be a nonempty label without surrounding whitespace or control characters")))
		}
		if _, dup := seen[id]; dup {
			return nil, contractjson.At("accountIds", contractjson.At(idx, fmt.Errorf("duplicate accountId %q", id)))
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return slices.Clip(out), nil
}

func decodeStrictObjectSlice[T any](raw json.RawMessage) ([]T, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	var items []json.RawMessage
	if err := json.Unmarshal(raw, &items); err != nil {
		return nil, contractjson.Invalid(errors.New("expected a JSON array"))
	}
	out := make([]T, len(items))
	for i, item := range items {
		idx := strconv.Itoa(i)
		if bytes.Equal(bytes.TrimSpace(item), []byte("null")) {
			return nil, contractjson.At(idx, errors.New("element cannot be null"))
		}
		if err := json.Unmarshal(item, &out[i]); err != nil {
			return nil, contractjson.At(idx, err)
		}
	}
	return out, nil
}
