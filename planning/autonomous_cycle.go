package planning

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"slices"
	"strings"
	"time"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/storage"
)

const (
	// Canonical RunAutonomousCycle 5-stage identifiers.
	AutonomousCycleStageSourceCoverage = "assess-source-coverage"
	AutonomousCycleStageReconcile      = "reconcile-household"
	AutonomousCycleStageCloseStatus    = "monthly-close-status"
	AutonomousCycleStageCloseMonth     = "close-month"
	AutonomousCycleStageRestateMonth   = "restate-month"
	AutonomousCycleStageCloseSummary   = "monthly-close-summary"

	// Canonical AutonomousCycleStepReceipt.Status tokens.
	AutonomousCycleStepStatusCompleted          = "completed"
	AutonomousCycleStepStatusExecuted           = "executed"
	AutonomousCycleStepStatusDryRunPreview      = "dry_run_preview"
	AutonomousCycleStepStatusSkippedIdempotent  = "skipped_idempotent"
	AutonomousCycleStepStatusSkippedNotEligible = "skipped_not_eligible"
	AutonomousCycleStepStatusBlocked            = "blocked"
	AutonomousCycleStepStatusEscalated          = "escalated"

	// Canonical AutonomousCycleEscalation.Severity tokens.
	AutonomousCycleEscalationSeverityBlocking = "blocking"
	AutonomousCycleEscalationSeverityWarning  = "warning"

	defaultAutonomousRestatementReason = "Autonomous cycle restatement after late-arriving reconciled changes"
)

// CanonicalAutonomousCycleStages returns the 6 canonical stage identifiers
// (Stage 4 emits either close-month or restate-month).
func CanonicalAutonomousCycleStages() []string {
	return []string{
		AutonomousCycleStageSourceCoverage,
		AutonomousCycleStageReconcile,
		AutonomousCycleStageCloseStatus,
		AutonomousCycleStageCloseMonth,
		AutonomousCycleStageRestateMonth,
		AutonomousCycleStageCloseSummary,
	}
}

// CanonicalAutonomousCycleStepStatuses returns the 7 canonical step status tokens.
func CanonicalAutonomousCycleStepStatuses() []string {
	return []string{
		AutonomousCycleStepStatusCompleted,
		AutonomousCycleStepStatusExecuted,
		AutonomousCycleStepStatusDryRunPreview,
		AutonomousCycleStepStatusSkippedIdempotent,
		AutonomousCycleStepStatusSkippedNotEligible,
		AutonomousCycleStepStatusBlocked,
		AutonomousCycleStepStatusEscalated,
	}
}

// RunAutonomousCycleRequest configures a synchronous, idempotent, pull-based
// 5-stage autonomous monthly close cycle with zero internal daemons or timers
// (AutonomousCycle/v1, ADR-0007 INV-0007-07).
type RunAutonomousCycleRequest struct {
	Month                         string               `json:"month"`
	DryRun                        bool                 `json:"dryRun"`
	AsOf                          string               `json:"asOf,omitempty"`
	AsOfInstant                   string               `json:"asOfInstant,omitempty"`
	Scenario                      string               `json:"scenario,omitempty"`
	DeadlineWindowDays            *int                 `json:"deadlineWindowDays,omitempty"`
	QuoteMaxAgeDays               *int                 `json:"quoteMaxAgeDays,omitempty"`
	RealEstateMarketValues        map[string]USD       `json:"realEstateMarketValues,omitempty"`
	OpeningRealEstateMarketValues map[string]USD       `json:"openingRealEstateMarketValues,omitempty"`
	SymbolPrices                  map[string]UnitPrice `json:"symbolPrices,omitempty"`
	EmployerSymbols               []string             `json:"employerSymbols,omitempty"`
	ExcludeDiversifiedSymbols     []string             `json:"excludeDiversifiedSymbols,omitempty"`
	ExtraTaxAndFeeCategories      []string             `json:"extraTaxAndFeeCategories,omitempty"`
	Owners                        []RMDOwnerInput      `json:"owners,omitempty"`
	IncludeStatutoryDefaults      *bool                `json:"includeStatutoryDefaults,omitempty"`
	ApplyMerchantRules            *bool                `json:"applyMerchantRules,omitempty"`
	ApplyTransferPairing          *bool                `json:"applyTransferPairing,omitempty"`
	SyncExceptions                *bool                `json:"syncExceptions,omitempty"`
	AllowRestatement              *bool                `json:"allowRestatement,omitempty"`
	CascadeSubsequent             *bool                `json:"cascadeSubsequent,omitempty"`
	RestatementReason             string               `json:"restatementReason,omitempty"`
	Notes                         string               `json:"notes,omitempty"`
	ActorEntityID                 string               `json:"actorEntityId,omitempty"`
	SourceDocID                   string               `json:"sourceDocId,omitempty"`
	ProposalID                    string               `json:"proposalId,omitempty"`
	EvidenceRefIDs                []string             `json:"evidenceRefIds,omitempty"`
	SourceAuthorityRank           *int                 `json:"sourceAuthorityRank,omitempty"`
	SupportingEvidenceRefs        []string             `json:"supportingEvidenceRefs,omitempty"`
	StandingAuth                  *StandingAuthContext `json:"standingAuth,omitempty"`
}

// UnmarshalJSON strictly decodes a RunAutonomousCycleRequest JSON object.
func (r *RunAutonomousCycleRequest) UnmarshalJSON(raw []byte) error {
	var wire struct {
		Month                         string          `json:"month"`
		DryRun                        bool            `json:"dryRun"`
		AsOf                          *string         `json:"asOf,omitempty"`
		AsOfInstant                   *string         `json:"asOfInstant,omitempty"`
		Scenario                      *string         `json:"scenario,omitempty"`
		DeadlineWindowDays            *int            `json:"deadlineWindowDays,omitempty"`
		QuoteMaxAgeDays               *int            `json:"quoteMaxAgeDays,omitempty"`
		RealEstateMarketValues        json.RawMessage `json:"realEstateMarketValues,omitempty"`
		OpeningRealEstateMarketValues json.RawMessage `json:"openingRealEstateMarketValues,omitempty"`
		SymbolPrices                  json.RawMessage `json:"symbolPrices,omitempty"`
		EmployerSymbols               json.RawMessage `json:"employerSymbols,omitempty"`
		ExcludeDiversifiedSymbols     json.RawMessage `json:"excludeDiversifiedSymbols,omitempty"`
		ExtraTaxAndFeeCategories      json.RawMessage `json:"extraTaxAndFeeCategories,omitempty"`
		Owners                        json.RawMessage `json:"owners,omitempty"`
		IncludeStatutoryDefaults      *bool           `json:"includeStatutoryDefaults,omitempty"`
		ApplyMerchantRules            *bool           `json:"applyMerchantRules,omitempty"`
		ApplyTransferPairing          *bool           `json:"applyTransferPairing,omitempty"`
		SyncExceptions                *bool           `json:"syncExceptions,omitempty"`
		AllowRestatement              *bool           `json:"allowRestatement,omitempty"`
		CascadeSubsequent             *bool           `json:"cascadeSubsequent,omitempty"`
		RestatementReason             *string         `json:"restatementReason,omitempty"`
		Notes                         *string         `json:"notes,omitempty"`
		ActorEntityID                 *string         `json:"actorEntityId,omitempty"`
		SourceDocID                   *string         `json:"sourceDocId,omitempty"`
		ProposalID                    *string         `json:"proposalId,omitempty"`
		EvidenceRefIDs                json.RawMessage `json:"evidenceRefIds,omitempty"`
		SourceAuthorityRank           *int            `json:"sourceAuthorityRank,omitempty"`
		SupportingEvidenceRefs        json.RawMessage `json:"supportingEvidenceRefs,omitempty"`
		StandingAuth                  json.RawMessage `json:"standingAuth,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	asOf, err := decodeOtherAssetOptionalString("asOf", wire.AsOf)
	if err != nil {
		return err
	}
	asOfInstant, err := decodeOtherAssetOptionalString("asOfInstant", wire.AsOfInstant)
	if err != nil {
		return err
	}
	scenario, err := decodeOtherAssetOptionalString("scenario", wire.Scenario)
	if err != nil {
		return err
	}
	realEstateValues, err := decodeStrictMap[USD](wire.RealEstateMarketValues)
	if err != nil {
		return contractjson.At("realEstateMarketValues", err)
	}
	openingREValues, err := decodeStrictMap[USD](wire.OpeningRealEstateMarketValues)
	if err != nil {
		return contractjson.At("openingRealEstateMarketValues", err)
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
	extraTaxCats, err := decodeStrictStringSlice(wire.ExtraTaxAndFeeCategories)
	if err != nil {
		return contractjson.At("extraTaxAndFeeCategories", err)
	}
	owners, err := decodeStrictSlice[RMDOwnerInput](wire.Owners)
	if err != nil {
		return contractjson.At("owners", err)
	}
	restatementReason, err := decodeOtherAssetOptionalString("restatementReason", wire.RestatementReason)
	if err != nil {
		return err
	}
	notes := ""
	if wire.Notes != nil {
		notes = *wire.Notes
	}
	actorEntityID, err := decodeOtherAssetOptionalString("actorEntityId", wire.ActorEntityID)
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
	evidenceRefIDs, err := decodeStrictStringSlice(wire.EvidenceRefIDs)
	if err != nil {
		return contractjson.At("evidenceRefIds", err)
	}
	supportingEvidenceRefs, err := decodeStrictStringSlice(wire.SupportingEvidenceRefs)
	if err != nil {
		return contractjson.At("supportingEvidenceRefs", err)
	}
	standingAuth, err := decodeOptionalStandingAuthContext("standingAuth", wire.StandingAuth)
	if err != nil {
		return err
	}

	decoded := RunAutonomousCycleRequest{
		Month:                         wire.Month,
		DryRun:                        wire.DryRun,
		AsOf:                          asOf,
		AsOfInstant:                   asOfInstant,
		Scenario:                      scenario,
		DeadlineWindowDays:            wire.DeadlineWindowDays,
		QuoteMaxAgeDays:               wire.QuoteMaxAgeDays,
		RealEstateMarketValues:        realEstateValues,
		OpeningRealEstateMarketValues: openingREValues,
		SymbolPrices:                  symbolPrices,
		EmployerSymbols:               employerSymbols,
		ExcludeDiversifiedSymbols:     excludeDiversifiedSymbols,
		ExtraTaxAndFeeCategories:      extraTaxCats,
		Owners:                        owners,
		IncludeStatutoryDefaults:      wire.IncludeStatutoryDefaults,
		ApplyMerchantRules:            wire.ApplyMerchantRules,
		ApplyTransferPairing:          wire.ApplyTransferPairing,
		SyncExceptions:                wire.SyncExceptions,
		AllowRestatement:              wire.AllowRestatement,
		CascadeSubsequent:             wire.CascadeSubsequent,
		RestatementReason:             restatementReason,
		Notes:                         notes,
		ActorEntityID:                 actorEntityID,
		SourceDocID:                   sourceDocID,
		ProposalID:                    proposalID,
		EvidenceRefIDs:                evidenceRefIDs,
		SourceAuthorityRank:           wire.SourceAuthorityRank,
		SupportingEvidenceRefs:        supportingEvidenceRefs,
		StandingAuth:                  standingAuth,
	}
	canon, err := decoded.Canonical()
	if err != nil {
		return err
	}
	*r = canon
	return nil
}

// Validate checks all RunAutonomousCycleRequest invariants without mutating r.
func (r RunAutonomousCycleRequest) Validate() error {
	_, err := r.Canonical()
	return err
}

// EffectiveApplyMerchantRules returns ApplyMerchantRules or true by default.
func (r RunAutonomousCycleRequest) EffectiveApplyMerchantRules() bool {
	if r.ApplyMerchantRules != nil {
		return *r.ApplyMerchantRules
	}
	return true
}

// EffectiveApplyTransferPairing returns ApplyTransferPairing or true by default.
func (r RunAutonomousCycleRequest) EffectiveApplyTransferPairing() bool {
	if r.ApplyTransferPairing != nil {
		return *r.ApplyTransferPairing
	}
	return true
}

// EffectiveSyncExceptions returns SyncExceptions or true by default.
func (r RunAutonomousCycleRequest) EffectiveSyncExceptions() bool {
	if r.SyncExceptions != nil {
		return *r.SyncExceptions
	}
	return true
}

// EffectiveAllowRestatement returns AllowRestatement or true by default.
func (r RunAutonomousCycleRequest) EffectiveAllowRestatement() bool {
	if r.AllowRestatement != nil {
		return *r.AllowRestatement
	}
	return true
}

// EffectiveCascadeSubsequent returns CascadeSubsequent or true by default.
func (r RunAutonomousCycleRequest) EffectiveCascadeSubsequent() bool {
	if r.CascadeSubsequent != nil {
		return *r.CascadeSubsequent
	}
	return true
}

// EffectiveRestatementReason returns RestatementReason or the canonical default.
func (r RunAutonomousCycleRequest) EffectiveRestatementReason() string {
	if r.RestatementReason != "" {
		return r.RestatementReason
	}
	return defaultAutonomousRestatementReason
}

// SummaryRequest extracts the canonical MonthlyCloseSummaryRequest from r.
func (r RunAutonomousCycleRequest) SummaryRequest(resolvedAsOf string) MonthlyCloseSummaryRequest {
	return MonthlyCloseSummaryRequest{
		Month:                         r.Month,
		AsOf:                          resolvedAsOf,
		Scenario:                      r.Scenario,
		DeadlineWindowDays:            cloneIntPtr(r.DeadlineWindowDays),
		QuoteMaxAgeDays:               cloneIntPtr(r.QuoteMaxAgeDays),
		RealEstateMarketValues:        cloneUSDMap(r.RealEstateMarketValues),
		OpeningRealEstateMarketValues: cloneUSDMap(r.OpeningRealEstateMarketValues),
		SymbolPrices:                  cloneUnitPriceMap(r.SymbolPrices),
		EmployerSymbols:               slices.Clone(r.EmployerSymbols),
		ExcludeDiversifiedSymbols:     slices.Clone(r.ExcludeDiversifiedSymbols),
		ExtraTaxAndFeeCategories:      slices.Clone(r.ExtraTaxAndFeeCategories),
		Owners:                        slices.Clone(r.Owners),
		IncludeStatutoryDefaults:      cloneBoolPtr(r.IncludeStatutoryDefaults),
	}
}

// Canonical validates r and returns a deep-cloned normalized copy.
func (r RunAutonomousCycleRequest) Canonical() (RunAutonomousCycleRequest, error) {
	summaryBase, err := (MonthlyCloseSummaryRequest{
		Month:                         r.Month,
		AsOf:                          r.AsOf,
		AsOfInstant:                   r.AsOfInstant,
		Scenario:                      r.Scenario,
		DeadlineWindowDays:            r.DeadlineWindowDays,
		QuoteMaxAgeDays:               r.QuoteMaxAgeDays,
		RealEstateMarketValues:        r.RealEstateMarketValues,
		OpeningRealEstateMarketValues: r.OpeningRealEstateMarketValues,
		SymbolPrices:                  r.SymbolPrices,
		EmployerSymbols:               r.EmployerSymbols,
		ExcludeDiversifiedSymbols:     r.ExcludeDiversifiedSymbols,
		ExtraTaxAndFeeCategories:      r.ExtraTaxAndFeeCategories,
		Owners:                        r.Owners,
		IncludeStatutoryDefaults:      r.IncludeStatutoryDefaults,
	}).Canonical()
	if err != nil {
		return RunAutonomousCycleRequest{}, err
	}

	var restatementReason string
	if r.RestatementReason != "" {
		restatementReason, err = normalizeMonthlyCloseRestatementReason("restatementReason", r.RestatementReason)
		if err != nil {
			return RunAutonomousCycleRequest{}, err
		}
	}
	notes, err := normalizeMonthlyCloseNotes(r.Notes)
	if err != nil {
		return RunAutonomousCycleRequest{}, err
	}
	if r.ActorEntityID != "" {
		if err := validateOtherAssetProvenanceID("actorEntityId", r.ActorEntityID); err != nil {
			return RunAutonomousCycleRequest{}, err
		}
	}
	if r.SourceDocID != "" {
		if err := validateOtherAssetProvenanceID("sourceDocId", r.SourceDocID); err != nil {
			return RunAutonomousCycleRequest{}, err
		}
	}
	if r.ProposalID != "" {
		if err := validateOtherAssetProvenanceID("proposalId", r.ProposalID); err != nil {
			return RunAutonomousCycleRequest{}, err
		}
	}
	var evidenceRefIDs []string
	if len(r.EvidenceRefIDs) > 0 {
		evidenceRefIDs, err = canonicalizeRestatementSupportingRefs("evidenceRefIds", r.EvidenceRefIDs)
		if err != nil {
			return RunAutonomousCycleRequest{}, err
		}
	}
	if r.SourceAuthorityRank != nil && *r.SourceAuthorityRank < 1 {
		return RunAutonomousCycleRequest{}, contractjson.At("sourceAuthorityRank", errors.New("sourceAuthorityRank must be >= 1"))
	}
	var supportingEvidenceRefs []string
	if len(r.SupportingEvidenceRefs) > 0 {
		supportingEvidenceRefs, err = canonicalizeRestatementSupportingRefs("supportingEvidenceRefs", r.SupportingEvidenceRefs)
		if err != nil {
			return RunAutonomousCycleRequest{}, err
		}
	}
	var standingAuth *StandingAuthContext
	if r.StandingAuth != nil {
		sa, saErr := r.StandingAuth.Canonical()
		if saErr != nil {
			return RunAutonomousCycleRequest{}, contractjson.At("standingAuth", saErr)
		}
		standingAuth = &sa
	}

	return RunAutonomousCycleRequest{
		Month:                         summaryBase.Month,
		DryRun:                        r.DryRun,
		AsOf:                          summaryBase.AsOf,
		AsOfInstant:                   summaryBase.AsOfInstant,
		Scenario:                      summaryBase.Scenario,
		DeadlineWindowDays:            summaryBase.DeadlineWindowDays,
		QuoteMaxAgeDays:               summaryBase.QuoteMaxAgeDays,
		RealEstateMarketValues:        summaryBase.RealEstateMarketValues,
		OpeningRealEstateMarketValues: summaryBase.OpeningRealEstateMarketValues,
		SymbolPrices:                  summaryBase.SymbolPrices,
		EmployerSymbols:               summaryBase.EmployerSymbols,
		ExcludeDiversifiedSymbols:     summaryBase.ExcludeDiversifiedSymbols,
		ExtraTaxAndFeeCategories:      summaryBase.ExtraTaxAndFeeCategories,
		Owners:                        summaryBase.Owners,
		IncludeStatutoryDefaults:      summaryBase.IncludeStatutoryDefaults,
		ApplyMerchantRules:            cloneBoolPtr(r.ApplyMerchantRules),
		ApplyTransferPairing:          cloneBoolPtr(r.ApplyTransferPairing),
		SyncExceptions:                cloneBoolPtr(r.SyncExceptions),
		AllowRestatement:              cloneBoolPtr(r.AllowRestatement),
		CascadeSubsequent:             cloneBoolPtr(r.CascadeSubsequent),
		RestatementReason:             restatementReason,
		Notes:                         notes,
		ActorEntityID:                 r.ActorEntityID,
		SourceDocID:                   r.SourceDocID,
		ProposalID:                    r.ProposalID,
		EvidenceRefIDs:                evidenceRefIDs,
		SourceAuthorityRank:           cloneIntPtr(r.SourceAuthorityRank),
		SupportingEvidenceRefs:        supportingEvidenceRefs,
		StandingAuth:                  standingAuth,
	}, nil
}

// AutonomousCycleStepReceipt records the deterministic execution outcome of
// one of the 5 synchronous stages in RunAutonomousCycle.
type AutonomousCycleStepReceipt struct {
	Stage                 string                        `json:"stage"`
	Status                string                        `json:"status"`
	Mutated               bool                          `json:"mutated"`
	OperationClasses      []StandingAuthorizationClass  `json:"operationClasses,omitempty"`
	AuthorizationDecision StandingAuthorizationDecision `json:"authorizationDecision,omitempty"`
	ReasonCodes           []string                      `json:"reasonCodes,omitempty"`
	Blockers              []string                      `json:"blockers,omitempty"`
	MaterialityImpact     *Balance                      `json:"materialityImpact,omitempty"`
	UsageIDs              []string                      `json:"usageIds,omitempty"`
	CloseRevision         Revision                      `json:"closeRevision,omitempty"`
	CascadedMonths        []string                      `json:"cascadedMonths,omitempty"`
	Message               string                        `json:"message"`
}

// AutonomousCycleEscalation records a structured human-actionable escalation
// emitted by RunAutonomousCycle when a stage is blocked, exceeds standing
// authorization materiality/scope, or surfaces an actionable summary reason.
type AutonomousCycleEscalation struct {
	Stage                 string                        `json:"stage"`
	Code                  string                        `json:"code"`
	Severity              string                        `json:"severity"`
	OperationClass        StandingAuthorizationClass    `json:"operationClass,omitempty"`
	AuthorizationDecision StandingAuthorizationDecision `json:"authorizationDecision,omitempty"`
	ReasonCodes           []string                      `json:"reasonCodes,omitempty"`
	Message               string                        `json:"message"`
}

// RunAutonomousCycleResult is the deterministic result emitted by
// RunAutonomousCycle across all 5 synchronous stages, including grounded
// MonthlyCloseSummary, structured escalations, executed step receipts, and
// StandingAuthorizationTrustBoundaryNotice (ADR-0007 INV-0007-03, INV-0007-07).
type RunAutonomousCycleResult struct {
	Month                     string                       `json:"month"`
	DryRun                    bool                         `json:"dryRun"`
	ResolvedAsOf              string                       `json:"resolvedAsOf"`
	ResolvedReportingTimezone string                       `json:"resolvedReportingTimezone"`
	AuthEvalDate              string                       `json:"authEvalDate,omitempty"`
	PeriodKey                 string                       `json:"periodKey,omitempty"`
	WritesPerformed           bool                         `json:"writesPerformed"`
	TotalMaterialityConsumed  USD                          `json:"totalMaterialityConsumed"`
	Steps                     []AutonomousCycleStepReceipt `json:"steps"`
	Escalations               []AutonomousCycleEscalation  `json:"escalations"`
	ActionRequired            bool                         `json:"actionRequired"`
	Summary                   MonthlyCloseSummaryResult    `json:"summary"`
	TrustBoundaryNotice       string                       `json:"trustBoundaryNotice"`
}

// RunAutonomousCycle executes a synchronous, idempotent, pull-based 5-stage
// autonomous monthly close cycle with zero internal daemons or timers:
//
//  1. assess-source-coverage
//  2. preview/reconcile-household
//  3. monthly-close-status
//  4. conditional close-month or preview/restate-month
//  5. monthly-close-summary
//
// When dryRun is true, all 5 stages execute inside a single read-only h.db.View
// snapshot (strictly mode=ro in MCP) with zero mutations.
//
// When dryRun is false, RunAutonomousCycle requires standingAuth on a
// host-scoped *Household handle (WithStandingAuthorizationScope), samples
// scope.EvalInstant() ONCE, threads (evalNow, authEvalDate, periodKey) across
// all 5 stages, enforces each executed step's own limits[class] and isolated
// (grantId, class, periodKey) bucket, and writes zero bytes / consumes zero
// materiality on clean idempotent re-runs.
func (h *Household) RunAutonomousCycle(
	ctx context.Context,
	req RunAutonomousCycleRequest,
) (RunAutonomousCycleResult, error) {
	if err := ctx.Err(); err != nil {
		return RunAutonomousCycleResult{}, err
	}
	canon, err := req.Canonical()
	if err != nil {
		return RunAutonomousCycleResult{}, err
	}

	if canon.DryRun {
		var (
			scoped  bool
			evalNow time.Time
		)
		if h.isStandingAuthScoped() {
			scoped = true
			if canon.StandingAuth != nil && canon.StandingAuth.ActorID != h.standingAuthScope.ActorID {
				return RunAutonomousCycleResult{}, newStandingAuthDeniedError(StandingAuthReasonActorIdentityMismatch)
			}
			evalNow, err = h.standingAuthScope.sampleEvalInstant()
			if err != nil {
				return RunAutonomousCycleResult{}, err
			}
		}
		return transaction(ctx, h.db.View, func(tx household.Reader) (RunAutonomousCycleResult, error) {
			var clockPtr *resolvedStandingAuthClock
			if scoped {
				clock, clockErr := resolveStandingAuthClockTx(tx, evalNow)
				if clockErr != nil {
					return RunAutonomousCycleResult{}, clockErr
				}
				clockPtr = &clock
			}
			return runAutonomousCycleDryRunTx(ctx, tx, h.path, canon, h.standingAuthScope, clockPtr)
		})
	}

	// Write mode (dryRun: false) strictly requires standingAuth on a host-scoped handle.
	if canon.StandingAuth == nil || !h.isStandingAuthScoped() {
		return RunAutonomousCycleResult{}, newStandingAuthDeniedError(StandingAuthReasonScopeRequired)
	}
	if canon.StandingAuth.ActorID != h.standingAuthScope.ActorID {
		return RunAutonomousCycleResult{}, newStandingAuthDeniedError(StandingAuthReasonActorIdentityMismatch)
	}
	// Sample host clock ONCE and thread (evalNow, authEvalDate, periodKey) across all 5 stages.
	evalNow, err := h.standingAuthScope.sampleEvalInstant()
	if err != nil {
		return RunAutonomousCycleResult{}, err
	}

	return transaction(ctx, h.db.Update, func(tx household.Writer) (RunAutonomousCycleResult, error) {
		clock, clockErr := resolveStandingAuthClockTx(tx, evalNow)
		if clockErr != nil {
			return RunAutonomousCycleResult{}, clockErr
		}
		return runAutonomousCycleWriteTx(ctx, tx, h.path, canon, h.standingAuthScope, clock)
	})
}

func preflightAutonomousCycleGrantTx(
	tx household.Reader,
	scope *StandingAuthorizationScope,
	clock resolvedStandingAuthClock,
	sa *StandingAuthContext,
	preStateDigest string,
) (VersionedEnvelope[StandingAuthorization], string, error) {
	var zero VersionedEnvelope[StandingAuthorization]
	if sa == nil || scope == nil {
		return zero, "", newStandingAuthDeniedError(StandingAuthReasonScopeRequired)
	}
	if sa.ActorID != scope.ActorID {
		return zero, "", newStandingAuthDeniedError(StandingAuthReasonActorIdentityMismatch)
	}
	if sa.ExpectedSnapshotDigest != "" && sa.ExpectedSnapshotDigest != preStateDigest {
		return zero, "", newStandingAuthErrorFromEval(EvaluateAuthorizationResult{
			Decision:    StandingAuthDecisionRequiresExplicitApproval,
			ReasonCodes: []string{StandingAuthReasonSnapshotDigestMismatch},
		})
	}
	raw, err := tx.Get(storage.K(standingAuthorizationCollection, sa.GrantID))
	if err != nil {
		if errors.Is(err, household.ErrNotFound) {
			return zero, "", newStandingAuthDeniedError(StandingAuthReasonGrantNotFound)
		}
		return zero, "", err
	}
	_, env, err := decodeStandingAuthStoredEnvelope(raw)
	if err != nil {
		return zero, "", err
	}
	if env.Status == EnvelopeStatusTombstoned || env.Payload.RevokedAt != "" {
		return zero, "", newStandingAuthDeniedError(StandingAuthReasonGrantRevoked)
	}
	canonGrant, err := env.Payload.Canonical()
	if err != nil {
		return zero, "", err
	}
	env.Payload = canonGrant
	if canonGrant.SnapshotDigest != "" && canonGrant.SnapshotDigest != preStateDigest {
		return zero, "", newStandingAuthErrorFromEval(EvaluateAuthorizationResult{
			Decision:    StandingAuthDecisionRequiresExplicitApproval,
			ReasonCodes: []string{StandingAuthReasonSnapshotDigestMismatch},
		})
	}
	if clock.AuthEvalDate < canonGrant.EffectiveFrom {
		return zero, "", newStandingAuthDeniedError(StandingAuthReasonGrantNotYetEffective)
	}
	if clock.AuthEvalDate > canonGrant.ExpiresAt {
		return zero, "", newStandingAuthDeniedError(StandingAuthReasonGrantExpired)
	}
	if !slices.Contains(canonGrant.AuthorizedActors, scope.ActorID) {
		return zero, "", newStandingAuthDeniedError(StandingAuthReasonActorNotAuthorized)
	}
	periodKey, err := StandingAuthPeriodKey(canonGrant.CumulativePeriod, clock.AuthEvalDate)
	if err != nil {
		return zero, "", err
	}
	return env, periodKey, nil
}

func stageScopedIdempotencyKey(baseKey, stage, fallbackDigest, month, asOf string) string {
	if baseKey == "" {
		return standingAuthDefaultIdemKey("autonomous-cycle:"+stage, fallbackDigest, month, asOf)
	}
	candidate := baseKey + ":" + stage
	if len(candidate) <= StandingAuthMaxIdempotencyKeyBytes {
		return candidate
	}
	return standingAuthDefaultIdemKey("autonomous-cycle:"+stage, baseKey, month, asOf)
}

func buildAutonomousReconcileRequest(
	canon RunAutonomousCycleRequest,
	monthStart, monthEnd, resolvedAsOf string,
	policy *ClosePolicy,
	sa *StandingAuthContext,
) (HouseholdReconciliationRequest, error) {
	applyMerchant := canon.EffectiveApplyMerchantRules()
	applyTransfer := canon.EffectiveApplyTransferPairing()
	syncExc := canon.EffectiveSyncExceptions()
	quoteMaxAge := cloneIntPtr(canon.QuoteMaxAgeDays)
	var excludedDomains []string
	var excludedTargets []SourceTargetRef
	if policy != nil {
		if quoteMaxAge == nil {
			v := policy.QuoteMaxAgeDays
			quoteMaxAge = &v
		}
		excludedDomains = slices.Clone(policy.ExcludedCompletenessDomains)
		excludedTargets = slices.Clone(policy.ExcludedCompletenessTargets)
	}
	return (HouseholdReconciliationRequest{
		Period:               DateRange{From: monthStart, Through: monthEnd},
		AsOf:                 resolvedAsOf,
		ExcludedDomains:      excludedDomains,
		ExcludedTargets:      excludedTargets,
		QuoteMaxAgeDays:      quoteMaxAge,
		ApplyMerchantRules:   &applyMerchant,
		ApplyTransferPairing: &applyTransfer,
		SyncExceptions:       &syncExc,
		ActorEntityID:        canon.ActorEntityID,
		SourceDocID:          canon.SourceDocID,
		ProposalID:           canon.ProposalID,
		StandingAuth:         cloneStandingAuthContext(sa),
	}).Canonical()
}

func reconcileResultMutationFlags(res HouseholdReconciliationResult) (hasTransfers, hasMerchant, hasExceptions bool) {
	for _, tr := range res.BankTransfersPaired {
		if !tr.AlreadyPaired {
			hasTransfers = true
			break
		}
	}
	if res.CrossAccountLinkedCount > 0 {
		hasTransfers = true
	}
	hasMerchant = res.MerchantRulesApplied > 0
	hasExceptions = res.ExceptionsOpened > 0 ||
		res.ExceptionsUpdated > 0 ||
		res.ExceptionsAutoResolved > 0 ||
		res.ExceptionsReopened > 0
	return hasTransfers, hasMerchant, hasExceptions
}

func runAutonomousCycleDryRunTx(
	ctx context.Context,
	tx household.Reader,
	path string,
	canon RunAutonomousCycleRequest,
	scope *StandingAuthorizationScope,
	clock *resolvedStandingAuthClock,
) (RunAutonomousCycleResult, error) {
	var zero RunAutonomousCycleResult
	monthStart, monthEnd, err := monthlyCloseMonthBounds(canon.Month)
	if err != nil {
		return zero, err
	}
	resolvedAsOf, resolvedTZ, policyEnv, hasPolicy, err := resolveMonthlyCloseDateTx(tx, canon.AsOf, canon.AsOfInstant, clock)
	if err != nil {
		return zero, err
	}
	var policyPtr *ClosePolicy
	if hasPolicy {
		p := policyEnv.Payload
		policyPtr = &p
	}

	var authEvalDate, periodKey string
	if clock != nil {
		authEvalDate = clock.AuthEvalDate
		if canon.StandingAuth != nil {
			if raw, gErr := tx.Get(storage.K(standingAuthorizationCollection, canon.StandingAuth.GrantID)); gErr == nil {
				if _, env, dErr := decodeStandingAuthStoredEnvelope(raw); dErr == nil && env.Status == EnvelopeStatusActive {
					if pk, pErr := StandingAuthPeriodKey(env.Payload.CumulativePeriod, clock.AuthEvalDate); pErr == nil {
						periodKey = pk
					}
				}
			}
		}
	}

	steps := make([]AutonomousCycleStepReceipt, 0, 5)
	escalations := make([]AutonomousCycleEscalation, 0)

	// Stage 1: assess-source-coverage
	covReq, err := (AssessSourceCoverageRequest{
		AsOf:          resolvedAsOf,
		WindowFrom:    monthStart,
		WindowThrough: monthEnd,
	}).Canonical()
	if err != nil {
		return zero, err
	}
	covRes, err := assessSourceCoverageTx(ctx, tx, covReq)
	if err != nil {
		return zero, err
	}
	covMsg := fmt.Sprintf("Assessed source coverage for %s..%s as of %s (ready=%t, targets=%d, unbound=%d)", monthStart, monthEnd, resolvedAsOf, covRes.Ready, len(covRes.Targets), len(covRes.UnboundTargets))
	steps = append(steps, AutonomousCycleStepReceipt{
		Stage:   AutonomousCycleStageSourceCoverage,
		Status:  AutonomousCycleStepStatusCompleted,
		Mutated: false,
		Message: covMsg,
	})

	// Stage 2: preview-household-reconciliation (strictly read-only overlay)
	recReq, err := buildAutonomousReconcileRequest(canon, monthStart, monthEnd, resolvedAsOf, policyPtr, nil)
	if err != nil {
		return zero, err
	}
	overlayNow := time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)
	if clock != nil {
		overlayNow = clock.EvalNow
	} else if d, dErr := time.Parse(time.DateOnly, resolvedAsOf); dErr == nil {
		overlayNow = d.UTC()
	}
	recOverlay := newOverlayReaderWriter(tx)
	recPreview, err := reconcileHouseholdTx(ctx, recOverlay, normalizeTxNow(overlayNow), recReq, true)
	if err != nil {
		return zero, err
	}
	hasTr, hasMR, hasExc := reconcileResultMutationFlags(recPreview)
	recStatus := AutonomousCycleStepStatusSkippedIdempotent
	recMsg := "Previewed household reconciliation: no pending mutations"
	if hasTr || hasMR || hasExc {
		recStatus = AutonomousCycleStepStatusDryRunPreview
		recMsg = fmt.Sprintf("Previewed household reconciliation (dryRun): transfers=%d crossAccount=%d merchantRules=%d exceptionsOpened=%d updated=%d autoResolved=%d reopened=%d",
			len(recPreview.BankTransfersPaired), recPreview.CrossAccountLinkedCount, recPreview.MerchantRulesApplied,
			recPreview.ExceptionsOpened, recPreview.ExceptionsUpdated, recPreview.ExceptionsAutoResolved, recPreview.ExceptionsReopened)
	}
	steps = append(steps, AutonomousCycleStepReceipt{
		Stage:   AutonomousCycleStageReconcile,
		Status:  recStatus,
		Mutated: false,
		Message: recMsg,
	})

	// Stage 3: monthly-close-status
	statusReq, err := (MonthlyCloseStatusRequest{
		Month:                     canon.Month,
		AsOf:                      resolvedAsOf,
		ApplyClosePolicy:          hasPolicy,
		QuoteMaxAgeDays:           cloneIntPtr(canon.QuoteMaxAgeDays),
		Scenario:                  canon.Scenario,
		RealEstateMarketValues:    cloneUSDMap(canon.RealEstateMarketValues),
		SymbolPrices:              cloneUnitPriceMap(canon.SymbolPrices),
		EmployerSymbols:           slices.Clone(canon.EmployerSymbols),
		ExcludeDiversifiedSymbols: slices.Clone(canon.ExcludeDiversifiedSymbols),
		IncludeCompleteness:       true,
	}).Canonical()
	if err != nil {
		return zero, err
	}
	statusRes, _, _, err := monthlyCloseStatusTx(ctx, tx, path, statusReq, clock, false)
	if err != nil {
		return zero, err
	}
	steps = append(steps, AutonomousCycleStepReceipt{
		Stage:    AutonomousCycleStageCloseStatus,
		Status:   AutonomousCycleStepStatusCompleted,
		Mutated:  false,
		Blockers: slices.Clone(statusRes.Blockers),
		Message:  fmt.Sprintf("Evaluated monthly close status for %s: status=%s canClose=%t changedSinceClose=%t", canon.Month, statusRes.Status, statusRes.CanClose, statusRes.ChangedSinceClose),
	})

	// Stage 4: dry-run close-month or preview-restatement
	switch {
	case statusRes.Status == MonthlyCloseStatusClosed && !statusRes.ChangedSinceClose:
		var rev Revision
		if statusRes.ClosedRecord != nil {
			rev = statusRes.ClosedRecord.Revision
		}
		zeroImpact := KnownBalance(USDFromCents(0))
		steps = append(steps, AutonomousCycleStepReceipt{
			Stage:             AutonomousCycleStageCloseMonth,
			Status:            AutonomousCycleStepStatusSkippedIdempotent,
			Mutated:           false,
			MaterialityImpact: &zeroImpact,
			CloseRevision:     rev,
			Message:           fmt.Sprintf("Month %s is already closed at revision %s with zero drift", canon.Month, rev),
		})
	case statusRes.Status == MonthlyCloseStatusClosed && statusRes.ChangedSinceClose:
		cascade := canon.EffectiveCascadeSubsequent()
		previewReq, pErr := (PreviewRestatementRequest{
			Month:                     canon.Month,
			AsOf:                      resolvedAsOf,
			ApplyClosePolicy:          hasPolicy,
			QuoteMaxAgeDays:           cloneIntPtr(canon.QuoteMaxAgeDays),
			Scenario:                  canon.Scenario,
			RealEstateMarketValues:    cloneUSDMap(canon.RealEstateMarketValues),
			SymbolPrices:              cloneUnitPriceMap(canon.SymbolPrices),
			EmployerSymbols:           slices.Clone(canon.EmployerSymbols),
			ExcludeDiversifiedSymbols: slices.Clone(canon.ExcludeDiversifiedSymbols),
			IncludeCompleteness:       true,
			CascadeSubsequent:         &cascade,
			StandingAuth:              cloneStandingAuthContext(canon.StandingAuth),
			SourceDocID:               canon.SourceDocID,
			EvidenceRefIDs:            slices.Clone(canon.EvidenceRefIDs),
			SourceAuthorityRank:       cloneIntPtr(canon.SourceAuthorityRank),
		}).Canonical()
		if pErr != nil {
			return zero, pErr
		}
		plan, rErr := buildRestatementPlanTx(ctx, tx, path, previewReq, scope, clock, false)
		if rErr != nil {
			return zero, rErr
		}
		aggImpact := plan.preview.AggregateMaterialityImpact
		step := AutonomousCycleStepReceipt{
			Stage:             AutonomousCycleStageRestateMonth,
			Status:            AutonomousCycleStepStatusDryRunPreview,
			Mutated:           false,
			OperationClasses:  []StandingAuthorizationClass{StandingAuthClassImmaterialRestatement},
			MaterialityImpact: &aggImpact,
			Blockers:          slices.Clone(plan.preview.Blockers),
			Message:           fmt.Sprintf("Previewed restatement for %s (dryRun): canRestate=%t affectedSubsequent=%d", canon.Month, plan.preview.CanRestate, len(plan.subsequent)),
		}
		if !plan.preview.CanRestate {
			step.Status = AutonomousCycleStepStatusBlocked
			escalations = append(escalations, AutonomousCycleEscalation{
				Stage:       AutonomousCycleStageRestateMonth,
				Code:        "restatement_blocked",
				Severity:    AutonomousCycleEscalationSeverityBlocking,
				ReasonCodes: slices.Clone(plan.preview.Blockers),
				Message:     fmt.Sprintf("Restatement for %s is blocked (%s)", canon.Month, strings.Join(plan.preview.Blockers, ", ")),
			})
		} else if plan.preview.Authorization != nil {
			step.AuthorizationDecision = plan.preview.Authorization.Decision
			step.ReasonCodes = slices.Clone(plan.preview.Authorization.ReasonCodes)
			if plan.preview.Authorization.Decision != StandingAuthDecisionAuthorized {
				step.Status = AutonomousCycleStepStatusEscalated
				escalations = append(escalations, AutonomousCycleEscalation{
					Stage:                 AutonomousCycleStageRestateMonth,
					Code:                  "authorization_" + string(plan.preview.Authorization.Decision),
					Severity:              AutonomousCycleEscalationSeverityBlocking,
					OperationClass:        StandingAuthClassImmaterialRestatement,
					AuthorizationDecision: plan.preview.Authorization.Decision,
					ReasonCodes:           slices.Clone(plan.preview.Authorization.ReasonCodes),
					Message:               fmt.Sprintf("Restatement for %s requires escalation (%s: %s)", canon.Month, plan.preview.Authorization.Decision, strings.Join(plan.preview.Authorization.ReasonCodes, ", ")),
				})
			}
		}
		steps = append(steps, step)
	case statusRes.Status == MonthlyCloseStatusReady:
		zeroImpact := KnownBalance(USDFromCents(0))
		steps = append(steps, AutonomousCycleStepReceipt{
			Stage:             AutonomousCycleStageCloseMonth,
			Status:            AutonomousCycleStepStatusDryRunPreview,
			Mutated:           false,
			OperationClasses:  []StandingAuthorizationClass{StandingAuthClassMonthlyClose},
			MaterialityImpact: &zeroImpact,
			Message:           fmt.Sprintf("Month %s is ready to close (dryRun: zero writes performed)", canon.Month),
		})
	case statusRes.Status == MonthlyCloseStatusOpen:
		steps = append(steps, AutonomousCycleStepReceipt{
			Stage:    AutonomousCycleStageCloseMonth,
			Status:   AutonomousCycleStepStatusSkippedNotEligible,
			Mutated:  false,
			Blockers: slices.Clone(statusRes.Blockers),
			Message:  fmt.Sprintf("Month %s is not yet eligible to close (%s)", canon.Month, strings.Join(statusRes.Blockers, ", ")),
		})
	default: // needs_reconciliation
		steps = append(steps, AutonomousCycleStepReceipt{
			Stage:    AutonomousCycleStageCloseMonth,
			Status:   AutonomousCycleStepStatusBlocked,
			Mutated:  false,
			Blockers: slices.Clone(statusRes.Blockers),
			Message:  fmt.Sprintf("Month %s close is blocked by failing gates (%s)", canon.Month, strings.Join(statusRes.Blockers, ", ")),
		})
		escalations = append(escalations, AutonomousCycleEscalation{
			Stage:       AutonomousCycleStageCloseMonth,
			Code:        "close_blocked_by_gates",
			Severity:    AutonomousCycleEscalationSeverityBlocking,
			ReasonCodes: slices.Clone(statusRes.Blockers),
			Message:     fmt.Sprintf("Close for %s blocked by gates: %s", canon.Month, strings.Join(statusRes.Blockers, ", ")),
		})
	}

	// Stage 5: monthly-close-summary
	summaryReq, err := canon.SummaryRequest(resolvedAsOf).Canonical()
	if err != nil {
		return zero, err
	}
	summary, err := monthlyCloseSummaryTx(ctx, tx, path, summaryReq, scope, clock)
	if err != nil {
		return zero, err
	}
	steps = append(steps, AutonomousCycleStepReceipt{
		Stage:   AutonomousCycleStageCloseSummary,
		Status:  AutonomousCycleStepStatusCompleted,
		Mutated: false,
		Message: fmt.Sprintf("Generated grounded monthly close summary for %s (closeStatus=%s, actionRequired=%t)", canon.Month, summary.CloseStatus, summary.ActionRequired),
	})

	escalations = mergeSummaryActionEscalations(escalations, summary)

	return RunAutonomousCycleResult{
		Month:                     canon.Month,
		DryRun:                    true,
		ResolvedAsOf:              resolvedAsOf,
		ResolvedReportingTimezone: resolvedTZ,
		AuthEvalDate:              authEvalDate,
		PeriodKey:                 periodKey,
		WritesPerformed:           false,
		TotalMaterialityConsumed:  USDFromCents(0),
		Steps:                     steps,
		Escalations:               escalations,
		ActionRequired:            summary.ActionRequired || len(escalations) > 0,
		Summary:                   summary,
		TrustBoundaryNotice:       StandingAuthorizationTrustBoundaryNotice,
	}, nil
}

func runAutonomousCycleWriteTx(
	ctx context.Context,
	tx household.Writer,
	path string,
	canon RunAutonomousCycleRequest,
	scope *StandingAuthorizationScope,
	clock resolvedStandingAuthClock,
) (RunAutonomousCycleResult, error) {
	var zero RunAutonomousCycleResult
	monthStart, monthEnd, err := monthlyCloseMonthBounds(canon.Month)
	if err != nil {
		return zero, err
	}

	resolvedAsOf, resolvedTZ, policyEnv, hasPolicy, err := resolveMonthlyCloseDateTx(tx, canon.AsOf, canon.AsOfInstant, &clock)
	if err != nil {
		return zero, err
	}
	var policyPtr *ClosePolicy
	if hasPolicy {
		p := policyEnv.Payload
		policyPtr = &p
	}

	preState, err := stateSummaryTx(tx)
	if err != nil {
		return zero, err
	}
	_, periodKey, err := preflightAutonomousCycleGrantTx(tx, scope, clock, canon.StandingAuth, preState.Digest)
	if err != nil {
		return zero, err
	}

	steps := make([]AutonomousCycleStepReceipt, 0, 5)
	escalations := make([]AutonomousCycleEscalation, 0)
	writesPerformed := false
	totalMaterialityCents := new(big.Int)

	// Stage 1: assess-source-coverage (read-only)
	covReq, err := (AssessSourceCoverageRequest{
		AsOf:          resolvedAsOf,
		WindowFrom:    monthStart,
		WindowThrough: monthEnd,
	}).Canonical()
	if err != nil {
		return zero, err
	}
	covRes, err := assessSourceCoverageTx(ctx, tx, covReq)
	if err != nil {
		return zero, err
	}
	steps = append(steps, AutonomousCycleStepReceipt{
		Stage:   AutonomousCycleStageSourceCoverage,
		Status:  AutonomousCycleStepStatusCompleted,
		Mutated: false,
		Message: fmt.Sprintf("Assessed source coverage for %s..%s as of %s (ready=%t, targets=%d, unbound=%d)", monthStart, monthEnd, resolvedAsOf, covRes.Ready, len(covRes.Targets), len(covRes.UnboundTargets)),
	})

	// Stage 2: reconcile-household (overlay-first so clean idempotent runs write 0 bytes & consume $0.00)
	recStep, recEsc, recConsumedCents, err := executeAutonomousReconcileStageTx(
		ctx, tx, canon, scope, clock, monthStart, monthEnd, resolvedAsOf, policyPtr, preState.Digest,
	)
	if err != nil {
		return zero, err
	}
	steps = append(steps, recStep)
	escalations = append(escalations, recEsc...)
	if recStep.Mutated {
		writesPerformed = true
	}
	totalMaterialityCents.Add(totalMaterialityCents, big.NewInt(recConsumedCents))

	// Stage 3: monthly-close-status (on post-Stage-2 live state)
	statusReq, err := (MonthlyCloseStatusRequest{
		Month:                     canon.Month,
		AsOf:                      resolvedAsOf,
		ApplyClosePolicy:          hasPolicy,
		QuoteMaxAgeDays:           cloneIntPtr(canon.QuoteMaxAgeDays),
		Scenario:                  canon.Scenario,
		RealEstateMarketValues:    cloneUSDMap(canon.RealEstateMarketValues),
		SymbolPrices:              cloneUnitPriceMap(canon.SymbolPrices),
		EmployerSymbols:           slices.Clone(canon.EmployerSymbols),
		ExcludeDiversifiedSymbols: slices.Clone(canon.ExcludeDiversifiedSymbols),
		IncludeCompleteness:       true,
	}).Canonical()
	if err != nil {
		return zero, err
	}
	statusRes, _, liveStateDigest, err := monthlyCloseStatusTx(ctx, tx, path, statusReq, &clock, true)
	if err != nil {
		return zero, err
	}
	steps = append(steps, AutonomousCycleStepReceipt{
		Stage:    AutonomousCycleStageCloseStatus,
		Status:   AutonomousCycleStepStatusCompleted,
		Mutated:  false,
		Blockers: slices.Clone(statusRes.Blockers),
		Message:  fmt.Sprintf("Evaluated monthly close status for %s: status=%s canClose=%t changedSinceClose=%t", canon.Month, statusRes.Status, statusRes.CanClose, statusRes.ChangedSinceClose),
	})

	// Stage 4: conditional close-month or restate-month
	stage4Step, stage4Esc, stage4ConsumedCents, err := executeAutonomousStage4Tx(
		ctx, tx, path, canon, scope, clock, resolvedAsOf, hasPolicy, statusRes, liveStateDigest,
	)
	if err != nil {
		return zero, err
	}
	steps = append(steps, stage4Step)
	escalations = append(escalations, stage4Esc...)
	if stage4Step.Mutated {
		writesPerformed = true
	}
	totalMaterialityCents.Add(totalMaterialityCents, big.NewInt(stage4ConsumedCents))

	// Stage 5: monthly-close-summary (grounded on post-Stage-4 snapshot)
	summaryReq, err := canon.SummaryRequest(resolvedAsOf).Canonical()
	if err != nil {
		return zero, err
	}
	summary, err := monthlyCloseSummaryTx(ctx, tx, path, summaryReq, scope, &clock)
	if err != nil {
		return zero, err
	}
	steps = append(steps, AutonomousCycleStepReceipt{
		Stage:   AutonomousCycleStageCloseSummary,
		Status:  AutonomousCycleStepStatusCompleted,
		Mutated: false,
		Message: fmt.Sprintf("Generated grounded monthly close summary for %s (closeStatus=%s, actionRequired=%t)", canon.Month, summary.CloseStatus, summary.ActionRequired),
	})

	escalations = mergeSummaryActionEscalations(escalations, summary)

	if !totalMaterialityCents.IsInt64() {
		return zero, errors.New("total materiality consumed overflows USD cents")
	}

	return RunAutonomousCycleResult{
		Month:                     canon.Month,
		DryRun:                    false,
		ResolvedAsOf:              resolvedAsOf,
		ResolvedReportingTimezone: resolvedTZ,
		AuthEvalDate:              clock.AuthEvalDate,
		PeriodKey:                 periodKey,
		WritesPerformed:           writesPerformed,
		TotalMaterialityConsumed:  USDFromCents(totalMaterialityCents.Int64()),
		Steps:                     steps,
		Escalations:               escalations,
		ActionRequired:            summary.ActionRequired || len(escalations) > 0,
		Summary:                   summary,
		TrustBoundaryNotice:       StandingAuthorizationTrustBoundaryNotice,
	}, nil
}

func executeAutonomousReconcileStageTx(
	ctx context.Context,
	tx household.Writer,
	canon RunAutonomousCycleRequest,
	scope *StandingAuthorizationScope,
	clock resolvedStandingAuthClock,
	monthStart, monthEnd, resolvedAsOf string,
	policy *ClosePolicy,
	preStateDigest string,
) (AutonomousCycleStepReceipt, []AutonomousCycleEscalation, int64, error) {
	var zeroStep AutonomousCycleStepReceipt
	recIdemKey := stageScopedIdempotencyKey(canon.StandingAuth.IdempotencyKey, AutonomousCycleStageReconcile, preStateDigest, canon.Month, resolvedAsOf)
	recSA := &StandingAuthContext{
		GrantID:                canon.StandingAuth.GrantID,
		ActorID:                canon.StandingAuth.ActorID,
		ExpectedSnapshotDigest: preStateDigest,
		IdempotencyKey:         recIdemKey,
	}
	recReq, err := buildAutonomousReconcileRequest(canon, monthStart, monthEnd, resolvedAsOf, policy, recSA)
	if err != nil {
		return zeroStep, nil, 0, err
	}

	now := normalizeTxNow(clock.EvalNow)
	bsAsOf := maxISOString(clock.AuthEvalDate, recReq.AsOf, recReq.Period.Through)
	preBS, err := householdBalanceSheetAsOfTx(ctx, tx, bsAsOf, nil)
	if err != nil {
		return zeroStep, nil, 0, err
	}

	// Run on copy-on-write overlay first so a clean no-op writes zero bytes and
	// consumes zero materiality, and any authorization/materiality rejection
	// leaves tx completely untouched.
	overlay := newOverlayReaderWriter(tx)
	overlayRes, err := reconcileHouseholdTx(ctx, overlay, now, recReq, false)
	if err != nil {
		return zeroStep, nil, 0, err
	}

	hasTransfers, hasMerchant, hasExceptions := reconcileResultMutationFlags(overlayRes)
	if !hasTransfers && !hasMerchant && !hasExceptions {
		zeroImpact := KnownBalance(USDFromCents(0))
		return AutonomousCycleStepReceipt{
			Stage:             AutonomousCycleStageReconcile,
			Status:            AutonomousCycleStepStatusSkippedIdempotent,
			Mutated:           false,
			MaterialityImpact: &zeroImpact,
			Message:           "Household reconciliation clean: zero mutations required",
		}, nil, 0, nil
	}

	neededClasses := make([]StandingAuthorizationClass, 0, 3)
	if hasTransfers {
		neededClasses = append(neededClasses, StandingAuthClassTransferPairing)
	}
	if hasMerchant {
		neededClasses = append(neededClasses, StandingAuthClassMerchantRuleApplication)
	}
	if hasExceptions {
		neededClasses = append(neededClasses, StandingAuthClassReconciliationExceptionSync)
	}

	// Compute exact-cent materiality and affected accounts from overlay diff.
	maxEffectiveDate := recReq.AsOf
	protectedMonths := make(map[string]bool, len(overlayRes.ClosedMonthsProtected))
	for _, m := range overlayRes.ClosedMonthsProtected {
		protectedMonths[m] = true
	}
	var legResidualAcc absCentsAccumulator
	var acctRefs []SourceTargetRef
	var transferAcctRefs []SourceTargetRef
	for _, tr := range overlayRes.BankTransfersPaired {
		if tr.Transfer.Debit != nil {
			maxEffectiveDate = maxISOString(maxEffectiveDate, tr.Transfer.Debit.Date)
		}
		if tr.Transfer.Credit != nil {
			maxEffectiveDate = maxISOString(maxEffectiveDate, tr.Transfer.Credit.Date)
		}
		if !tr.AlreadyPaired && tr.Transfer.Debit != nil && tr.Transfer.Credit != nil {
			legResidualAcc.addCents(tr.Transfer.Debit.Change.Cents() + tr.Transfer.Credit.Change.Cents())
		}
		if tr.Transfer.From != "" {
			if ref, rErr := resolveBankDestinationTargetRefTx(tx, tr.Transfer.From, false); rErr == nil && !ref.IsEmpty() {
				acctRefs = append(acctRefs, ref)
				if !tr.AlreadyPaired {
					transferAcctRefs = append(transferAcctRefs, ref)
				}
			}
		}
		if tr.Transfer.To != "" {
			if ref, rErr := resolveBankDestinationTargetRefTx(tx, tr.Transfer.To, tr.CardPayment); rErr == nil && !ref.IsEmpty() {
				acctRefs = append(acctRefs, ref)
				if !tr.AlreadyPaired {
					transferAcctRefs = append(transferAcctRefs, ref)
				}
			}
		}
	}
	for _, cand := range overlayRes.CrossAccountMatches {
		if cand.Status != CrossAccountMatchStatusUnambiguous {
			continue
		}
		if cand.Kind != CrossAccountMatchKindInvestmentContribution && cand.Kind != CrossAccountMatchKindInvestmentWithdrawal {
			continue
		}
		blocked := false
		for _, leg := range cand.BankLegs {
			if len(leg.Date) >= 7 && protectedMonths[leg.Date[:7]] {
				blocked = true
				break
			}
			maxEffectiveDate = maxISOString(maxEffectiveDate, leg.Date)
		}
		if blocked {
			continue
		}
		legResidualAcc.addCents(cand.Fee.Cents())
		if !cand.TargetRef.IsEmpty() {
			acctRefs = append(acctRefs, cand.TargetRef)
			transferAcctRefs = append(transferAcctRefs, cand.TargetRef)
		}
		for _, leg := range cand.BankLegs {
			if ref, rErr := resolveBankDestinationTargetRefTx(tx, leg.Destination, false); rErr == nil && !ref.IsEmpty() {
				acctRefs = append(acctRefs, ref)
				transferAcctRefs = append(transferAcctRefs, ref)
			}
		}
	}

	postBS, err := householdBalanceSheetAsOfTx(ctx, overlay, bsAsOf, nil)
	if err != nil {
		return zeroStep, nil, 0, err
	}
	bsDelta := computeGrossBalanceSheetDelta(preBS, postBS)
	transferImpact := maxStandingAuthImpact(bsDelta, legResidualAcc.balance())
	transferAcctRefs = uniqueSortedSourceTargetRefs(transferAcctRefs)
	if hasTransfers && len(transferAcctRefs) > 0 && affectedAccountsHaveUnknownBalance(preBS, postBS, transferAcctRefs) {
		transferImpact = Balance{}
	}
	acctRefs = append(acctRefs, balanceSheetChangedAccountRefsTx(tx, preBS, postBS)...)
	acctRefs = uniqueSortedSourceTargetRefs(acctRefs)

	type stagedEval struct {
		cls     StandingAuthorizationClass
		evalRes EvaluateAuthorizationResult
	}
	staged := make([]stagedEval, 0, len(neededClasses))
	zeroImpact := KnownBalance(USDFromCents(0))
	for _, cls := range neededClasses {
		var clsImpact *Balance
		switch {
		case cls == StandingAuthClassTransferPairing:
			clsImpact = &transferImpact
		case !hasTransfers:
			clsImpact = &bsDelta
		default:
			clsImpact = &zeroImpact
		}
		evalRes, evalErr := evaluateStandingAuthForOpTx(tx, scope, &clock, standingAuthOpEvalParams{
			StandingAuth:              recSA,
			OperationClass:            cls,
			OperationName:             "reconcile-household",
			DomainAsOf:                maxEffectiveDate,
			Domains:                   []string{"close"},
			Accounts:                  acctRefs,
			Impact:                    clsImpact,
			SourceDocID:               canon.SourceDocID,
			EvidenceRefIDs:            canon.EvidenceRefIDs,
			SourceAuthorityRank:       canon.SourceAuthorityRank,
			IdempotencyKey:            recIdemKey,
			PreMutationSnapshotDigest: preStateDigest,
		})
		if evalErr != nil {
			var saErr *StandingAuthorizationError
			if errors.As(evalErr, &saErr) && isAutonomousCycleHardError(saErr) {
				return zeroStep, nil, 0, evalErr
			}
			if errors.As(evalErr, &saErr) {
				esc := []AutonomousCycleEscalation{{
					Stage:                 AutonomousCycleStageReconcile,
					Code:                  "authorization_" + string(saErr.Decision),
					Severity:              AutonomousCycleEscalationSeverityBlocking,
					OperationClass:        cls,
					AuthorizationDecision: saErr.Decision,
					ReasonCodes:           slices.Clone(saErr.ReasonCodes),
					Message:               fmt.Sprintf("Reconciliation stage %s requires escalation (%s: %s)", cls, saErr.Decision, strings.Join(saErr.ReasonCodes, ", ")),
				}}
				return AutonomousCycleStepReceipt{
					Stage:                 AutonomousCycleStageReconcile,
					Status:                AutonomousCycleStepStatusEscalated,
					Mutated:               false,
					OperationClasses:      neededClasses,
					AuthorizationDecision: saErr.Decision,
					ReasonCodes:           slices.Clone(saErr.ReasonCodes),
					MaterialityImpact:     clsImpact,
					Message:               fmt.Sprintf("Reconciliation skipped (escalated on %s: %s)", cls, strings.Join(saErr.ReasonCodes, ", ")),
				}, esc, 0, nil
			}
			return zeroStep, nil, 0, evalErr
		}
		staged = append(staged, stagedEval{cls: cls, evalRes: evalRes})
	}

	// All needed classes authorized — apply mutations atomically onto tx and record per-class usage.
	if _, err := reconcileHouseholdTx(ctx, tx, now, recReq, false); err != nil {
		return zeroStep, nil, 0, err
	}
	targets := sourceTargetRefsToStrings(acctRefs)
	usageIDs := make([]string, 0, len(staged))
	var consumedCents int64
	for _, st := range staged {
		impactVal, _ := st.evalRes.SingleOpImpact.Value()
		usageEnv, useErr := recordStandingAuthUsageIdempotentTx(
			tx,
			clock,
			st.evalRes,
			scope.ActorID,
			st.cls,
			"reconcile-household",
			recIdemKey,
			impactVal,
			targets,
			canon.ActorEntityID,
			canon.SourceDocID,
			canon.ProposalID,
		)
		if useErr != nil {
			return zeroStep, nil, 0, useErr
		}
		usageIDs = append(usageIDs, usageEnv.Payload.ID)
		consumedCents += impactVal.Cents()
	}
	stepImpact := KnownBalance(USDFromCents(consumedCents))
	return AutonomousCycleStepReceipt{
		Stage:                 AutonomousCycleStageReconcile,
		Status:                AutonomousCycleStepStatusExecuted,
		Mutated:               true,
		OperationClasses:      neededClasses,
		AuthorizationDecision: StandingAuthDecisionAuthorized,
		MaterialityImpact:     &stepImpact,
		UsageIDs:              usageIDs,
		Message:               fmt.Sprintf("Executed household reconciliation across %d authorized class(es)", len(neededClasses)),
	}, nil, consumedCents, nil
}

func executeAutonomousStage4Tx(
	ctx context.Context,
	tx household.Writer,
	path string,
	canon RunAutonomousCycleRequest,
	scope *StandingAuthorizationScope,
	clock resolvedStandingAuthClock,
	resolvedAsOf string,
	hasPolicy bool,
	statusRes MonthlyCloseStatusResult,
	liveStateDigest string,
) (AutonomousCycleStepReceipt, []AutonomousCycleEscalation, int64, error) {
	var zeroStep AutonomousCycleStepReceipt

	switch {
	case statusRes.Status == MonthlyCloseStatusClosed && !statusRes.ChangedSinceClose:
		var rev Revision
		if statusRes.ClosedRecord != nil {
			rev = statusRes.ClosedRecord.Revision
		}
		zeroImpact := KnownBalance(USDFromCents(0))
		return AutonomousCycleStepReceipt{
			Stage:             AutonomousCycleStageCloseMonth,
			Status:            AutonomousCycleStepStatusSkippedIdempotent,
			Mutated:           false,
			MaterialityImpact: &zeroImpact,
			CloseRevision:     rev,
			Message:           fmt.Sprintf("Month %s is already closed at revision %s with zero drift (skipped idempotently)", canon.Month, rev),
		}, nil, 0, nil

	case statusRes.Status == MonthlyCloseStatusOpen:
		return AutonomousCycleStepReceipt{
			Stage:    AutonomousCycleStageCloseMonth,
			Status:   AutonomousCycleStepStatusSkippedNotEligible,
			Mutated:  false,
			Blockers: slices.Clone(statusRes.Blockers),
			Message:  fmt.Sprintf("Month %s is not yet eligible to close (%s)", canon.Month, strings.Join(statusRes.Blockers, ", ")),
		}, nil, 0, nil

	case statusRes.Status == MonthlyCloseStatusNeedsReconciliation:
		esc := []AutonomousCycleEscalation{{
			Stage:       AutonomousCycleStageCloseMonth,
			Code:        "close_blocked_by_gates",
			Severity:    AutonomousCycleEscalationSeverityBlocking,
			ReasonCodes: slices.Clone(statusRes.Blockers),
			Message:     fmt.Sprintf("Close for %s blocked by gates: %s", canon.Month, strings.Join(statusRes.Blockers, ", ")),
		}}
		return AutonomousCycleStepReceipt{
			Stage:    AutonomousCycleStageCloseMonth,
			Status:   AutonomousCycleStepStatusBlocked,
			Mutated:  false,
			Blockers: slices.Clone(statusRes.Blockers),
			Message:  fmt.Sprintf("Month %s close is blocked by failing gates (%s)", canon.Month, strings.Join(statusRes.Blockers, ", ")),
		}, esc, 0, nil

	case statusRes.Status == MonthlyCloseStatusReady:
		closeIdemKey := stageScopedIdempotencyKey(canon.StandingAuth.IdempotencyKey, AutonomousCycleStageCloseMonth, liveStateDigest, canon.Month, resolvedAsOf)
		closeSA := &StandingAuthContext{
			GrantID:                canon.StandingAuth.GrantID,
			ActorID:                canon.StandingAuth.ActorID,
			ExpectedSnapshotDigest: liveStateDigest,
			IdempotencyKey:         closeIdemKey,
		}
		// Pre-evaluate monthly_close authorization so policy/evidence denials
		// surface as structured escalations with zero writes.
		zeroImpact := KnownBalance(USDFromCents(0))
		compStatus := ""
		if statusRes.CompletenessSummary != nil {
			compStatus = statusRes.CompletenessSummary.Status
		}
		accountRefs := balanceSheetAccountRefsTx(tx, statusRes.BalanceSheet)
		evalRes, evalErr := evaluateStandingAuthForOpTx(tx, scope, &clock, standingAuthOpEvalParams{
			StandingAuth:              closeSA,
			OperationClass:            StandingAuthClassMonthlyClose,
			OperationName:             "close-month",
			DomainAsOf:                resolvedAsOf,
			Domains:                   []string{"close"},
			Accounts:                  accountRefs,
			Impact:                    &zeroImpact,
			ExpectedSnapshotDigest:    liveStateDigest,
			SourceDocID:               canon.SourceDocID,
			EvidenceRefIDs:            canon.EvidenceRefIDs,
			CompletenessStatus:        compStatus,
			SourceAuthorityRank:       canon.SourceAuthorityRank,
			IdempotencyKey:            closeIdemKey,
			PreMutationSnapshotDigest: liveStateDigest,
		})
		if evalErr != nil {
			var saErr *StandingAuthorizationError
			if errors.As(evalErr, &saErr) && isAutonomousCycleHardError(saErr) {
				return zeroStep, nil, 0, evalErr
			}
			if errors.As(evalErr, &saErr) {
				esc := []AutonomousCycleEscalation{{
					Stage:                 AutonomousCycleStageCloseMonth,
					Code:                  "authorization_" + string(saErr.Decision),
					Severity:              AutonomousCycleEscalationSeverityBlocking,
					OperationClass:        StandingAuthClassMonthlyClose,
					AuthorizationDecision: saErr.Decision,
					ReasonCodes:           slices.Clone(saErr.ReasonCodes),
					Message:               fmt.Sprintf("Close for %s requires escalation (%s: %s)", canon.Month, saErr.Decision, strings.Join(saErr.ReasonCodes, ", ")),
				}}
				return AutonomousCycleStepReceipt{
					Stage:                 AutonomousCycleStageCloseMonth,
					Status:                AutonomousCycleStepStatusEscalated,
					Mutated:               false,
					OperationClasses:      []StandingAuthorizationClass{StandingAuthClassMonthlyClose},
					AuthorizationDecision: saErr.Decision,
					ReasonCodes:           slices.Clone(saErr.ReasonCodes),
					MaterialityImpact:     &zeroImpact,
					Message:               fmt.Sprintf("Close for %s skipped (escalated: %s)", canon.Month, strings.Join(saErr.ReasonCodes, ", ")),
				}, esc, 0, nil
			}
			return zeroStep, nil, 0, evalErr
		}

		closeReq, err := (CloseMonthRequest{
			Month:                     canon.Month,
			AsOf:                      resolvedAsOf,
			ApplyClosePolicy:          hasPolicy,
			Idempotent:                true,
			QuoteMaxAgeDays:           cloneIntPtr(canon.QuoteMaxAgeDays),
			Scenario:                  canon.Scenario,
			RealEstateMarketValues:    cloneUSDMap(canon.RealEstateMarketValues),
			SymbolPrices:              cloneUnitPriceMap(canon.SymbolPrices),
			EmployerSymbols:           slices.Clone(canon.EmployerSymbols),
			ExcludeDiversifiedSymbols: slices.Clone(canon.ExcludeDiversifiedSymbols),
			IncludeCompleteness:       true,
			Notes:                     canon.Notes,
			ActorEntityID:             canon.ActorEntityID,
			SourceDocID:               canon.SourceDocID,
			ProposalID:                canon.ProposalID,
			StandingAuth:              closeSA,
		}).Canonical()
		if err != nil {
			return zeroStep, nil, 0, err
		}
		closedEnv, err := closeMonthTx(ctx, tx, path, clock.EvalNow, closeReq, scope, &clock)
		if err != nil {
			return zeroStep, nil, 0, err
		}
		var usageIDs []string
		if usageID, uErr := StandingAuthUsageID(evalRes.GrantID, evalRes.CumulativePeriodKey, StandingAuthClassMonthlyClose, closeIdemKey); uErr == nil {
			usageIDs = []string{usageID}
		}
		return AutonomousCycleStepReceipt{
			Stage:                 AutonomousCycleStageCloseMonth,
			Status:                AutonomousCycleStepStatusExecuted,
			Mutated:               true,
			OperationClasses:      []StandingAuthorizationClass{StandingAuthClassMonthlyClose},
			AuthorizationDecision: StandingAuthDecisionAuthorized,
			MaterialityImpact:     &zeroImpact,
			UsageIDs:              usageIDs,
			CloseRevision:         closedEnv.Revision,
			Message:               fmt.Sprintf("Closed month %s at revision %s", canon.Month, closedEnv.Revision),
		}, nil, 0, nil

	default: // closed && changedSinceClose -> restate-month
		if statusRes.ClosedRecord == nil {
			return zeroStep, nil, 0, fmt.Errorf("closed month %s missing closed record", canon.Month)
		}
		cascade := canon.EffectiveCascadeSubsequent()
		previewReq, err := (PreviewRestatementRequest{
			Month:                     canon.Month,
			AsOf:                      resolvedAsOf,
			ApplyClosePolicy:          hasPolicy,
			QuoteMaxAgeDays:           cloneIntPtr(canon.QuoteMaxAgeDays),
			Scenario:                  canon.Scenario,
			RealEstateMarketValues:    cloneUSDMap(canon.RealEstateMarketValues),
			SymbolPrices:              cloneUnitPriceMap(canon.SymbolPrices),
			EmployerSymbols:           slices.Clone(canon.EmployerSymbols),
			ExcludeDiversifiedSymbols: slices.Clone(canon.ExcludeDiversifiedSymbols),
			IncludeCompleteness:       true,
			CascadeSubsequent:         &cascade,
			SourceDocID:               canon.SourceDocID,
			EvidenceRefIDs:            slices.Clone(canon.EvidenceRefIDs),
			SourceAuthorityRank:       cloneIntPtr(canon.SourceAuthorityRank),
		}).Canonical()
		if err != nil {
			return zeroStep, nil, 0, err
		}
		plan, err := buildRestatementPlanTx(ctx, tx, path, previewReq, scope, &clock, true)
		if err != nil {
			return zeroStep, nil, 0, err
		}
		aggImpact := plan.preview.AggregateMaterialityImpact

		if !canon.EffectiveAllowRestatement() {
			esc := []AutonomousCycleEscalation{{
				Stage:       AutonomousCycleStageRestateMonth,
				Code:        "restatement_disabled",
				Severity:    AutonomousCycleEscalationSeverityBlocking,
				ReasonCodes: []string{MonthlyCloseActionRestatementPending},
				Message:     fmt.Sprintf("Closed month %s has drifted since close, but allowRestatement is false", canon.Month),
			}}
			return AutonomousCycleStepReceipt{
				Stage:             AutonomousCycleStageRestateMonth,
				Status:            AutonomousCycleStepStatusEscalated,
				Mutated:           false,
				OperationClasses:  []StandingAuthorizationClass{StandingAuthClassImmaterialRestatement},
				MaterialityImpact: &aggImpact,
				Message:           fmt.Sprintf("Restatement skipped for %s because allowRestatement is false", canon.Month),
			}, esc, 0, nil
		}

		if !plan.preview.CanRestate {
			esc := []AutonomousCycleEscalation{{
				Stage:       AutonomousCycleStageRestateMonth,
				Code:        "restatement_blocked",
				Severity:    AutonomousCycleEscalationSeverityBlocking,
				ReasonCodes: slices.Clone(plan.preview.Blockers),
				Message:     fmt.Sprintf("Restatement for %s is blocked (%s)", canon.Month, strings.Join(plan.preview.Blockers, ", ")),
			}}
			return AutonomousCycleStepReceipt{
				Stage:             AutonomousCycleStageRestateMonth,
				Status:            AutonomousCycleStepStatusBlocked,
				Mutated:           false,
				OperationClasses:  []StandingAuthorizationClass{StandingAuthClassImmaterialRestatement},
				Blockers:          slices.Clone(plan.preview.Blockers),
				MaterialityImpact: &aggImpact,
				Message:           fmt.Sprintf("Restatement for %s blocked (%s)", canon.Month, strings.Join(plan.preview.Blockers, ", ")),
			}, esc, 0, nil
		}

		restatIdemKey := stageScopedIdempotencyKey(canon.StandingAuth.IdempotencyKey, AutonomousCycleStageRestateMonth, liveStateDigest, canon.Month, statusRes.ClosedRecord.Revision.String())
		restatSA := &StandingAuthContext{
			GrantID:                canon.StandingAuth.GrantID,
			ActorID:                canon.StandingAuth.ActorID,
			ExpectedSnapshotDigest: liveStateDigest,
			IdempotencyKey:         restatIdemKey,
		}
		evalRes, evalErr := evaluateStandingAuthForOpTx(tx, scope, &clock, standingAuthOpEvalParams{
			StandingAuth:              restatSA,
			OperationClass:            StandingAuthClassImmaterialRestatement,
			OperationName:             "restate-month",
			DomainAsOf:                resolvedAsOf,
			Domains:                   []string{"close"},
			Accounts:                  plan.affectedAccounts,
			Impact:                    &aggImpact,
			ExpectedSnapshotDigest:    liveStateDigest,
			SourceDocID:               canon.SourceDocID,
			EvidenceRefIDs:            canon.EvidenceRefIDs,
			CompletenessStatus:        plan.completenessStat,
			SourceAuthorityRank:       canon.SourceAuthorityRank,
			IdempotencyKey:            restatIdemKey,
			PreMutationSnapshotDigest: liveStateDigest,
		})
		if evalErr != nil {
			var saErr *StandingAuthorizationError
			if errors.As(evalErr, &saErr) && isAutonomousCycleHardError(saErr) {
				return zeroStep, nil, 0, evalErr
			}
			if errors.As(evalErr, &saErr) {
				esc := []AutonomousCycleEscalation{{
					Stage:                 AutonomousCycleStageRestateMonth,
					Code:                  "authorization_" + string(saErr.Decision),
					Severity:              AutonomousCycleEscalationSeverityBlocking,
					OperationClass:        StandingAuthClassImmaterialRestatement,
					AuthorizationDecision: saErr.Decision,
					ReasonCodes:           slices.Clone(saErr.ReasonCodes),
					Message:               fmt.Sprintf("Restatement for %s requires escalation (%s: %s)", canon.Month, saErr.Decision, strings.Join(saErr.ReasonCodes, ", ")),
				}}
				return AutonomousCycleStepReceipt{
					Stage:                 AutonomousCycleStageRestateMonth,
					Status:                AutonomousCycleStepStatusEscalated,
					Mutated:               false,
					OperationClasses:      []StandingAuthorizationClass{StandingAuthClassImmaterialRestatement},
					AuthorizationDecision: saErr.Decision,
					ReasonCodes:           slices.Clone(saErr.ReasonCodes),
					MaterialityImpact:     &aggImpact,
					Message:               fmt.Sprintf("Restatement for %s skipped (escalated: %s)", canon.Month, strings.Join(saErr.ReasonCodes, ", ")),
				}, esc, 0, nil
			}
			return zeroStep, nil, 0, evalErr
		}

		restateReq, err := (RestateMonthRequest{
			Month:                     canon.Month,
			ExpectedRevision:          statusRes.ClosedRecord.Revision,
			AsOf:                      resolvedAsOf,
			ApplyClosePolicy:          hasPolicy,
			QuoteMaxAgeDays:           cloneIntPtr(canon.QuoteMaxAgeDays),
			Scenario:                  canon.Scenario,
			RealEstateMarketValues:    cloneUSDMap(canon.RealEstateMarketValues),
			SymbolPrices:              cloneUnitPriceMap(canon.SymbolPrices),
			EmployerSymbols:           slices.Clone(canon.EmployerSymbols),
			ExcludeDiversifiedSymbols: slices.Clone(canon.ExcludeDiversifiedSymbols),
			IncludeCompleteness:       true,
			Reason:                    canon.EffectiveRestatementReason(),
			StandingAuth:              restatSA,
			CascadeSubsequent:         &cascade,
			SupportingEvidenceRefs:    slices.Clone(canon.SupportingEvidenceRefs),
			Notes:                     canon.Notes,
			ActorEntityID:             canon.ActorEntityID,
			SourceDocID:               canon.SourceDocID,
			ProposalID:                canon.ProposalID,
			EvidenceRefIDs:            slices.Clone(canon.EvidenceRefIDs),
			SourceAuthorityRank:       cloneIntPtr(canon.SourceAuthorityRank),
		}).Canonical()
		if err != nil {
			return zeroStep, nil, 0, err
		}
		restated, err := restateMonthTx(ctx, tx, path, clock.EvalNow, restateReq, scope, &clock)
		if err != nil {
			return zeroStep, nil, 0, err
		}
		cascadedMonths := make([]string, 0, len(restated.Cascaded))
		for _, c := range restated.Cascaded {
			cascadedMonths = append(cascadedMonths, c.Payload.Month)
		}
		var usageIDs []string
		if usageID, uErr := StandingAuthUsageID(evalRes.GrantID, evalRes.CumulativePeriodKey, StandingAuthClassImmaterialRestatement, restatIdemKey); uErr == nil {
			usageIDs = []string{usageID}
		}
		aggUSD, _ := restated.AggregateMaterialityImpact.Value()
		return AutonomousCycleStepReceipt{
			Stage:                 AutonomousCycleStageRestateMonth,
			Status:                AutonomousCycleStepStatusExecuted,
			Mutated:               true,
			OperationClasses:      []StandingAuthorizationClass{StandingAuthClassImmaterialRestatement},
			AuthorizationDecision: StandingAuthDecisionAuthorized,
			MaterialityImpact:     &restated.AggregateMaterialityImpact,
			UsageIDs:              usageIDs,
			CloseRevision:         restated.Target.Revision,
			CascadedMonths:        cascadedMonths,
			Message:               fmt.Sprintf("Restated month %s to revision %s (cascaded=%d)", canon.Month, restated.Target.Revision, len(cascadedMonths)),
		}, nil, aggUSD.Cents(), nil
	}
}

// isAutonomousCycleHardError returns true for security, scope, clock, or grant
// lifecycle violations that must fail closed immediately with an error rather
// than being downgraded into a soft escalation.
func isAutonomousCycleHardError(saErr *StandingAuthorizationError) bool {
	if saErr == nil {
		return false
	}
	for _, code := range saErr.ReasonCodes {
		switch code {
		case StandingAuthReasonScopeRequired,
			StandingAuthReasonActorIdentityMismatch,
			StandingAuthReasonEvaluationDateOverrideProhibited,
			StandingAuthReasonEvaluationDateExceedsHostClock,
			StandingAuthReasonProhibitedSelfEscalation,
			StandingAuthReasonProhibitedFinancialIntent,
			StandingAuthReasonProhibitedEvidenceMinting,
			StandingAuthReasonProhibitedExternalExecution,
			StandingAuthReasonSnapshotDigestMismatch,
			StandingAuthReasonGrantNotFound,
			StandingAuthReasonGrantRevoked,
			StandingAuthReasonGrantNotYetEffective,
			StandingAuthReasonGrantExpired,
			StandingAuthReasonActorNotAuthorized:
			return true
		}
	}
	return false
}

func mergeSummaryActionEscalations(existing []AutonomousCycleEscalation, summary MonthlyCloseSummaryResult) []AutonomousCycleEscalation {
	out := slices.Clone(existing)
	if out == nil {
		out = []AutonomousCycleEscalation{}
	}
	hasCode := func(code string) bool {
		for _, e := range out {
			if e.Code == code {
				return true
			}
		}
		return false
	}
	for _, reason := range summary.ActionReasons {
		if hasCode(reason) {
			continue
		}
		msg := "Monthly close summary flagged action reason: " + reason
		switch reason {
		case MonthlyCloseActionCloseSLOEscalated:
			msg = fmt.Sprintf("Monthly close SLO for %s is escalated", summary.Month)
		case MonthlyCloseActionOpenBlockingExceptions:
			msg = fmt.Sprintf("Household has open blocking exceptions for %s", summary.Month)
		case MonthlyCloseActionRestatementPending:
			msg = fmt.Sprintf("Closed month %s has post-close drift requiring restatement", summary.Month)
		case MonthlyCloseActionOverdueCriticalDeadlines:
			msg = fmt.Sprintf("Household has %d overdue critical deadline(s) as of %s", summary.Deadlines.OverdueCount, summary.ResolvedAsOf)
		case MonthlyCloseActionMandateBreach:
			msg = fmt.Sprintf("Household mandate is in breach for %s", summary.Month)
		}
		out = append(out, AutonomousCycleEscalation{
			Stage:       AutonomousCycleStageCloseSummary,
			Code:        reason,
			Severity:    AutonomousCycleEscalationSeverityBlocking,
			ReasonCodes: []string{reason},
			Message:     msg,
		})
	}
	slices.SortStableFunc(out, func(a, b AutonomousCycleEscalation) int {
		if c := strings.Compare(a.Stage, b.Stage); c != 0 {
			return c
		}
		if c := strings.Compare(a.Code, b.Code); c != 0 {
			return c
		}
		return strings.Compare(string(a.OperationClass), string(b.OperationClass))
	})
	return out
}
