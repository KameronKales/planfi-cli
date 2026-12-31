package planning

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	engine "github.com/KameronKales/planfi-cli"
	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/budget"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/specialist"
)

// StrategyStalenessStatus classifies a StrategyEvaluationReceipt against the
// current household snapshot and civil date.
type StrategyStalenessStatus string

const (
	StrategyStalenessFresh       StrategyStalenessStatus = "fresh"
	StrategyStalenessStale       StrategyStalenessStatus = "stale"
	StrategyStalenessInvalidated StrategyStalenessStatus = "invalidated"
)

// IsValid reports whether s is fresh, stale, or invalidated.
func (s StrategyStalenessStatus) IsValid() bool {
	return s == StrategyStalenessFresh || s == StrategyStalenessStale || s == StrategyStalenessInvalidated
}

// Canonical staleness and invalidation reason codes returned by
// CheckStrategyStaleness.
const (
	StrategyReasonHouseholdStateChanged  = "household_state_changed"
	StrategyReasonCashBalanceChanged     = "cash_balance_changed"
	StrategyReasonBoundRevisionChanged   = "bound_revision_changed"
	StrategyReasonMandateRevisionChanged = "mandate_revision_changed"
	StrategyReasonBaselinePlanChanged    = "baseline_plan_revision_changed"
	StrategyReasonAsOfChanged            = "as_of_changed"
	StrategyReasonTaxYearChanged         = "tax_year_changed"
	StrategyReasonObligationsChanged     = "obligations_changed"
	StrategyReasonTaxRulesVersionChanged = "tax_rules_version_changed"
	StrategyReasonEngineVersionChanged   = "engine_version_changed"
	StrategyReasonStrategyNowInfeasible  = "strategy_now_infeasible"
	StrategyReasonActionWindowExpired    = "action_window_expired"
	StrategyReasonBoundRecordArchived    = "bound_record_archived"

	strategyBoundStatusChanged  = "changed"
	strategyBoundStatusArchived = "archived"
	strategyBoundStatusMissing  = "missing"
)

// CheckStrategyStalenessRequest configures single-snapshot read-only
// verification of a StrategyEvaluationReceipt/v1 against current household
// state and civil date.
type CheckStrategyStalenessRequest struct {
	AsOf                  string                     `json:"asOf"`
	Receipt               StrategyEvaluationReceipt  `json:"receipt"`
	StrategyID            string                     `json:"strategyId,omitempty"`
	ReevaluateFeasibility *bool                      `json:"reevaluateFeasibility,omitempty"`
	Actions               []CandidateFinancialAction `json:"actions,omitempty"`
	Strategy              *CompositeStrategy         `json:"strategy,omitempty"`
}

// UnmarshalJSON strictly decodes and validates CheckStrategyStalenessRequest.
func (r *CheckStrategyStalenessRequest) UnmarshalJSON(raw []byte) error {
	var wire struct {
		AsOf                  string                    `json:"asOf"`
		Receipt               StrategyEvaluationReceipt `json:"receipt"`
		StrategyID            *string                   `json:"strategyId,omitempty"`
		ReevaluateFeasibility *bool                     `json:"reevaluateFeasibility,omitempty"`
		Actions               json.RawMessage           `json:"actions,omitempty"`
		Strategy              *CompositeStrategy        `json:"strategy,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	strategyID, err := decodeStrategyOptionalString("strategyId", wire.StrategyID)
	if err != nil {
		return err
	}
	actions, err := decodeStrategyStructSlice[CandidateFinancialAction](wire.Actions)
	if err != nil {
		return contractjson.At("actions", err)
	}
	decoded := CheckStrategyStalenessRequest{
		AsOf:                  wire.AsOf,
		Receipt:               wire.Receipt,
		StrategyID:            strategyID,
		ReevaluateFeasibility: wire.ReevaluateFeasibility,
		Actions:               actions,
		Strategy:              wire.Strategy,
	}
	if err := decoded.Validate(); err != nil {
		return err
	}
	*r = decoded
	return nil
}

// Validate checks structural invariants on CheckStrategyStalenessRequest.
func (r CheckStrategyStalenessRequest) Validate() error {
	if err := validateStrategyCivilDate(r.AsOf); err != nil {
		return contractjson.At("asOf", err)
	}
	if err := r.Receipt.Validate(); err != nil {
		return contractjson.At("receipt", err)
	}
	if r.StrategyID != "" {
		if err := ValidateStrategyID(r.StrategyID); err != nil {
			return contractjson.At("strategyId", err)
		}
	}
	if r.Strategy != nil {
		if err := r.Strategy.Validate(); err != nil {
			return contractjson.At("strategy", err)
		}
		if r.StrategyID != "" && r.Strategy.ID != r.StrategyID {
			return contractjson.At("strategy", contractjson.At("id", fmt.Errorf("strategy.id %q conflicts with strategyId %q", r.Strategy.ID, r.StrategyID)))
		}
	}
	if len(r.Actions) > 0 {
		if _, err := ValidateCandidateActionCatalog(r.Actions); err != nil {
			return contractjson.At("actions", err)
		}
	}
	return nil
}

// StrategyBoundRevisionDiff reports a bound household record whose revision
// changed or whose record was archived/removed since receipt generation.
// Revision holds the current observed revision when status is "changed" and is
// omitted when status is "archived" or "missing".
type StrategyBoundRevisionDiff struct {
	Domain           string   `json:"domain"`
	ID               string   `json:"id"`
	ExpectedRevision Revision `json:"expectedRevision"`
	Revision         Revision `json:"revision,omitempty"`
	Status           string   `json:"status"`
}

// CheckStrategyStalenessResult is the read-only single-snapshot output of
// (*Household).CheckStrategyStaleness.
type CheckStrategyStalenessResult struct {
	AsOf                        string                      `json:"asOf"`
	ReceiptAsOf                 string                      `json:"receiptAsOf"`
	ReceiptIntegrityDigest      string                      `json:"receiptIntegrityDigest"`
	Status                      StrategyStalenessStatus     `json:"status"`
	Reasons                     []string                    `json:"reasons"`
	HouseholdStateDigestChanged bool                        `json:"householdStateDigestChanged"`
	PreviousHouseholdDigest     string                      `json:"previousHouseholdDigest"`
	CurrentHouseholdDigest      string                      `json:"currentHouseholdDigest"`
	ChangedBoundRevisions       []StrategyBoundRevisionDiff `json:"changedBoundRevisions"`
	ExpiredActionIDs            []string                    `json:"expiredActionIds,omitempty"`
	Reevaluated                 bool                        `json:"reevaluated"`
	ReevaluatedStrategyID       string                      `json:"reevaluatedStrategyId,omitempty"`
	ReevaluatedEvaluation       *StrategyEvaluation         `json:"reevaluatedEvaluation,omitempty"`
	ReevaluatedReceipt          *StrategyEvaluationReceipt  `json:"reevaluatedReceipt,omitempty"`
}

// CheckStrategyStaleness verifies a StrategyEvaluationReceipt/v1 fail-closed
// inside ONE read-only h.db.View snapshot (zero writes, INV-0009-04,
// INV-0009-05, INV-0009-06):
//
//  1. Recomputes receipt.IntegrityDigest; any mismatch fails closed with
//     ErrInvalidInput (receipt_integrity_mismatch).
//  2. Recomputes actionCatalogDigest and/or strategyDigests from supplied
//     actions/strategy (or from re-extracted actions when omitted and
//     reevaluateFeasibility is true); any mismatch fails closed with
//     ErrInvalidInput (receipt_integrity_mismatch).
//  3. Compares current HouseholdState.Digest, boundRevisions, asOf drift (tax
//     year, action windows, deadlines/obligations), and optional feasibility
//     re-evaluation under receipt.EvaluationContext -> fresh, stale, or
//     invalidated (strategy_now_infeasible, action_window_expired,
//     bound_record_archived).
func (h *Household) CheckStrategyStaleness(
	ctx context.Context,
	req CheckStrategyStalenessRequest,
) (CheckStrategyStalenessResult, error) {
	if err := ctx.Err(); err != nil {
		return CheckStrategyStalenessResult{}, err
	}
	if err := req.Validate(); err != nil {
		return CheckStrategyStalenessResult{}, err
	}
	return transaction(ctx, h.db.View, func(tx household.Reader) (CheckStrategyStalenessResult, error) {
		return checkStrategyStalenessTx(ctx, tx, h.path, req)
	})
}

func checkStrategyStalenessTx(
	ctx context.Context,
	tx household.Reader,
	dbPath string,
	req CheckStrategyStalenessRequest,
) (CheckStrategyStalenessResult, error) {
	if err := ctx.Err(); err != nil {
		return CheckStrategyStalenessResult{}, err
	}
	if tx == nil {
		return CheckStrategyStalenessResult{}, contractjson.Invalid(errors.New("household reader is required"))
	}
	if err := req.Validate(); err != nil {
		return CheckStrategyStalenessResult{}, err
	}

	receipt := req.Receipt

	// (a) Fail-closed cryptographic verification of receipt.IntegrityDigest FIRST
	// so any tampered receipt field (including asOf or evaluationContext) always
	// returns ErrInvalidInput (receipt_integrity_mismatch).
	expectedIntegrity, err := receipt.computeIntegrityDigest()
	if err != nil {
		return CheckStrategyStalenessResult{}, contractjson.At("receipt", fmt.Errorf("%s: %w", StrategyReasonReceiptIntegrityMismatch, err))
	}
	if expectedIntegrity != receipt.IntegrityDigest {
		return CheckStrategyStalenessResult{}, contractjson.At(
			"receipt",
			contractjson.At("integrityDigest", fmt.Errorf("%s: recomputed integrity digest does not match receipt", StrategyReasonReceiptIntegrityMismatch)),
		)
	}

	if req.AsOf < receipt.AsOf {
		return CheckStrategyStalenessResult{}, contractjson.At("asOf", fmt.Errorf("asOf %s must be on or after receipt.asOf %s", req.AsOf, receipt.AsOf))
	}

	// Resolve target strategy ID and confirm it is bound in receipt.StrategyDigests.
	var targetStrategyID string
	var canonStrategy *CompositeStrategy
	if req.Strategy != nil {
		cs, err := req.Strategy.Canonical()
		if err != nil {
			return CheckStrategyStalenessResult{}, contractjson.At("strategy", err)
		}
		canonStrategy = &cs
		targetStrategyID = cs.ID
	} else if req.StrategyID != "" {
		targetStrategyID = req.StrategyID
	} else if len(receipt.EvaluatedStrategyIDs) == 1 {
		targetStrategyID = receipt.EvaluatedStrategyIDs[0]
	}

	if targetStrategyID != "" {
		if _, ok := receipt.StrategyDigests[targetStrategyID]; !ok {
			field := "strategyId"
			if canonStrategy != nil {
				field = "strategy"
			}
			return CheckStrategyStalenessResult{}, contractjson.At(field, fmt.Errorf("%s: strategy %q is not present in receipt.strategyDigests", StrategyReasonReceiptIntegrityMismatch, targetStrategyID))
		}
	}

	reevaluate := req.ReevaluateFeasibility == nil || *req.ReevaluateFeasibility

	// (b) Recompute and verify actionCatalogDigest and strategyDigests from
	// supplied actions/strategy OR from re-extracted actions when omitted with
	// reevaluateFeasibility == true. Fail closed on any mismatch.
	verifiedActions, verifiedActionByID, err := verifyStalenessActionsAndStrategyTx(
		ctx, tx, dbPath, req.AsOf, receipt, req.Actions, canonStrategy, reevaluate,
	)
	if err != nil {
		return CheckStrategyStalenessResult{}, err
	}

	// (c) Compare current HouseholdState.Digest, boundRevisions, asOf drift,
	// action windows, obligations/deadlines, and optional feasibility re-eval
	// inside the exact same read-only tx snapshot.
	state, err := stateSummaryTx(tx)
	if err != nil {
		return CheckStrategyStalenessResult{}, err
	}

	reasons := make([]string, 0, 8)
	var invalidated bool
	var stale bool

	digestChanged := state.Digest != receipt.HouseholdStateDigest
	if digestChanged {
		reasons = append(reasons, StrategyReasonHouseholdStateChanged)
		stale = true
	}

	if receipt.TaxRulesVersion != specialist.TaxRulesInfo().RulesVersion {
		reasons = append(reasons, StrategyReasonTaxRulesVersionChanged)
		stale = true
	}
	if receipt.EngineVersion != engine.Version() {
		reasons = append(reasons, StrategyReasonEngineVersionChanged)
		stale = true
	}

	// Check current bound revisions (including mandate, baseline plan, loans,
	// investment accounts, goals, tax year positions, and budget cash).
	boundDiffs, boundReasons, boundArchived, baselinePlanArchived, budgetPlan, reserveFloor, err := checkStrategyBoundRevisionsTx(
		ctx, tx, dbPath, req.AsOf, receipt,
	)
	if err != nil {
		return CheckStrategyStalenessResult{}, err
	}
	reasons = append(reasons, boundReasons...)
	if boundArchived {
		invalidated = true
	} else if len(boundDiffs) > 0 || len(boundReasons) > 0 {
		stale = true
	}

	// Check asOf drift: tax year boundary, obligations/deadlines crossed, and
	// expired action windows.
	receiptDate, err := parseStrictISODate(receipt.AsOf)
	if err != nil {
		return CheckStrategyStalenessResult{}, contractjson.At("receipt", contractjson.At("asOf", err))
	}
	checkDate, err := parseStrictISODate(req.AsOf)
	if err != nil {
		return CheckStrategyStalenessResult{}, contractjson.At("asOf", err)
	}

	if checkDate.Year() != receiptDate.Year() {
		reasons = append(reasons, StrategyReasonTaxYearChanged)
		stale = true
	}

	if req.AsOf > receipt.AsOf {
		crossedObligation, err := checkStrategyObligationsCrossedTx(ctx, tx, budgetPlan, reserveFloor, receipt, req.AsOf)
		if err != nil {
			return CheckStrategyStalenessResult{}, err
		}
		if crossedObligation {
			reasons = append(reasons, StrategyReasonAsOfChanged, StrategyReasonObligationsChanged)
			stale = true
		}
	}

	expiredActionIDs := findExpiredStrategyActionIDs(req.AsOf, checkDate.Year(), canonStrategy, verifiedActions, verifiedActionByID)
	if len(expiredActionIDs) > 0 {
		reasons = append(reasons, StrategyReasonActionWindowExpired)
		invalidated = true
	}

	// Optional feasibility re-evaluation under receipt.EvaluationContext when
	// reevaluateFeasibility == true and a verified strategy + action set exist.
	var (
		reevaluated   bool
		reevalStratID string
		reevalEval    *StrategyEvaluation
		reevalReceipt *StrategyEvaluationReceipt
	)
	canReevaluateBaselinePlan := receipt.EvaluationContext.BaselinePlanID == "" || !baselinePlanArchived
	if reevaluate && canonStrategy != nil && len(verifiedActions) > 0 && canReevaluateBaselinePlan {
		reEvalRes, err := reevaluateStrategyUnderReceiptContextTx(ctx, tx, dbPath, req.AsOf, receipt, verifiedActions, *canonStrategy)
		if err != nil {
			return CheckStrategyStalenessResult{}, err
		}
		reevaluated = true
		reevalStratID = canonStrategy.ID
		ev := reEvalRes.Evaluations[0]
		reevalEval = &ev
		rec := reEvalRes.Receipt
		reevalReceipt = &rec

		wasFeasible := slices.Contains(receipt.FeasibleStrategyIDs, canonStrategy.ID)
		if wasFeasible && !ev.Feasible {
			reasons = append(reasons, StrategyReasonStrategyNowInfeasible)
			invalidated = true
		}
	}

	status := StrategyStalenessFresh
	switch {
	case invalidated:
		status = StrategyStalenessInvalidated
	case stale:
		status = StrategyStalenessStale
	}

	return CheckStrategyStalenessResult{
		AsOf:                        req.AsOf,
		ReceiptAsOf:                 receipt.AsOf,
		ReceiptIntegrityDigest:      receipt.IntegrityDigest,
		Status:                      status,
		Reasons:                     nonNilSortedStrings(reasons),
		HouseholdStateDigestChanged: digestChanged,
		PreviousHouseholdDigest:     receipt.HouseholdStateDigest,
		CurrentHouseholdDigest:      state.Digest,
		ChangedBoundRevisions:       boundDiffs,
		ExpiredActionIDs:            expiredActionIDs,
		Reevaluated:                 reevaluated,
		ReevaluatedStrategyID:       reevalStratID,
		ReevaluatedEvaluation:       reevalEval,
		ReevaluatedReceipt:          reevalReceipt,
	}, nil
}

func verifyStalenessActionsAndStrategyTx(
	ctx context.Context,
	tx household.Reader,
	dbPath string,
	checkAsOf string,
	receipt StrategyEvaluationReceipt,
	suppliedActions []CandidateFinancialAction,
	canonStrategy *CompositeStrategy,
	reevaluate bool,
) ([]CandidateFinancialAction, map[string]CandidateFinancialAction, error) {
	if len(suppliedActions) > 0 {
		canonActions, err := ValidateCandidateActionCatalog(suppliedActions)
		if err != nil {
			return nil, nil, contractjson.At("actions", err)
		}
		actionByID := make(map[string]CandidateFinancialAction, len(canonActions))
		for _, act := range canonActions {
			actionByID[act.ID] = act
		}

		// Check whether supplied actions directly match actionCatalogDigest.
		gotCatalogDigest, err := computeActionCatalogDigest(canonActions)
		if err != nil {
			return nil, nil, contractjson.At("actions", fmt.Errorf("%s: %w", StrategyReasonReceiptIntegrityMismatch, err))
		}
		catalogMatches := gotCatalogDigest == receipt.ActionCatalogDigest

		if canonStrategy != nil {
			expectedStratDigest, ok := receipt.StrategyDigests[canonStrategy.ID]
			if !ok {
				return nil, nil, contractjson.At("strategy", fmt.Errorf("%s: strategy %q is not bound in receipt", StrategyReasonReceiptIntegrityMismatch, canonStrategy.ID))
			}
			// If actions were merged with baseline opportunity actions and caller supplied
			// only their custom actions, merge re-extracted actions before failing.
			allInSupplied := true
			for _, aid := range canonStrategy.ActionIDs {
				if _, exists := actionByID[aid]; !exists {
					allInSupplied = false
					break
				}
			}
			if !allInSupplied && receipt.EvaluationContext.ActionSource == StrategyActionSourceMerged {
				merged, mergedMap, mergeErr := reextractAndMergeActionsTx(ctx, tx, dbPath, checkAsOf, receipt, canonActions)
				if mergeErr != nil {
					return nil, nil, mergeErr
				}
				mergedDigest, err := computeActionCatalogDigest(merged)
				if err != nil || mergedDigest != receipt.ActionCatalogDigest {
					return nil, nil, contractjson.At("actions", fmt.Errorf("%s: merged action catalog digest does not match receipt.actionCatalogDigest", StrategyReasonReceiptIntegrityMismatch))
				}
				gotStratDigest, err := computeStrategyDigest(*canonStrategy, mergedMap)
				if err != nil || gotStratDigest != expectedStratDigest {
					return nil, nil, contractjson.At("strategy", fmt.Errorf("%s: strategy digest does not match receipt.strategyDigests[%q]", StrategyReasonReceiptIntegrityMismatch, canonStrategy.ID))
				}
				return merged, mergedMap, nil
			}
			if !allInSupplied {
				return nil, nil, contractjson.At("actions", fmt.Errorf("%s: supplied actions omit one or more actionIds required by strategy %q", StrategyReasonReceiptIntegrityMismatch, canonStrategy.ID))
			}

			gotStratDigest, err := computeStrategyDigest(*canonStrategy, actionByID)
			if err != nil || gotStratDigest != expectedStratDigest {
				return nil, nil, contractjson.At("strategy", fmt.Errorf("%s: recomputed strategy digest does not match receipt.strategyDigests[%q]", StrategyReasonReceiptIntegrityMismatch, canonStrategy.ID))
			}

			// If the caller supplied any actions outside strategy.ActionIDs, require
			// the entire supplied catalog to match receipt.ActionCatalogDigest so
			// altered extra catalog actions are never silently accepted.
			if !catalogMatches && len(canonActions) != len(canonStrategy.ActionIDs) {
				return nil, nil, contractjson.At("actions", fmt.Errorf("%s: recomputed actionCatalogDigest does not match receipt.actionCatalogDigest", StrategyReasonReceiptIntegrityMismatch))
			}
			return canonActions, actionByID, nil
		}

		// No strategy supplied: verify the full actionCatalogDigest (supporting
		// merged re-extraction if actionSource == "merged").
		if catalogMatches {
			return canonActions, actionByID, nil
		}
		if receipt.EvaluationContext.ActionSource == StrategyActionSourceMerged {
			merged, mergedMap, mergeErr := reextractAndMergeActionsTx(ctx, tx, dbPath, checkAsOf, receipt, canonActions)
			if mergeErr != nil {
				return nil, nil, mergeErr
			}
			mergedDigest, err := computeActionCatalogDigest(merged)
			if err != nil || mergedDigest != receipt.ActionCatalogDigest {
				return nil, nil, contractjson.At("actions", fmt.Errorf("%s: recomputed actionCatalogDigest does not match receipt.actionCatalogDigest", StrategyReasonReceiptIntegrityMismatch))
			}
			return merged, mergedMap, nil
		}
		return nil, nil, contractjson.At("actions", fmt.Errorf("%s: recomputed actionCatalogDigest does not match receipt.actionCatalogDigest", StrategyReasonReceiptIntegrityMismatch))
	}

	// Supplied actions omitted.
	if !reevaluate {
		if canonStrategy != nil && len(canonStrategy.ActionIDs) > 0 {
			return nil, nil, contractjson.At("actions", fmt.Errorf("%s: actions are required to verify supplied strategy %q", StrategyReasonReceiptIntegrityMismatch, canonStrategy.ID))
		}
		if canonStrategy != nil {
			expectedStratDigest := receipt.StrategyDigests[canonStrategy.ID]
			gotStratDigest, err := computeStrategyDigest(*canonStrategy, map[string]CandidateFinancialAction{})
			if err != nil || gotStratDigest != expectedStratDigest {
				return nil, nil, contractjson.At("strategy", fmt.Errorf("%s: recomputed strategy digest does not match receipt.strategyDigests[%q]", StrategyReasonReceiptIntegrityMismatch, canonStrategy.ID))
			}
		}
		return nil, nil, nil
	}

	// actions omitted with reevaluateFeasibility == true: re-extract actions in
	// the same snapshot and fail closed on any digest mismatch (catching drifted
	// re-extracted actions or missing caller-supplied actions).
	extractThrough := receipt.EvaluationContext.CashHorizonThroughMonth
	if checkAsOf[:7] > extractThrough {
		extractThrough = ""
	}
	extractRes, err := extractCandidateActionsTx(ctx, tx, dbPath, ExtractCandidateActionsRequest{
		AsOf:                    checkAsOf,
		BaselinePlanID:          receipt.EvaluationContext.BaselinePlanID,
		CashHorizonThroughMonth: extractThrough,
	})
	if err != nil {
		return nil, nil, err
	}
	reextracted, err := ValidateCandidateActionCatalog(extractRes.Actions)
	if err != nil {
		return nil, nil, contractjson.At("actions", fmt.Errorf("%s: %w", StrategyReasonReceiptIntegrityMismatch, err))
	}
	gotCatalogDigest, err := computeActionCatalogDigest(reextracted)
	if err != nil || gotCatalogDigest != receipt.ActionCatalogDigest {
		return nil, nil, contractjson.At("actions", fmt.Errorf("%s: re-extracted actions digest does not match receipt.actionCatalogDigest", StrategyReasonReceiptIntegrityMismatch))
	}
	actionByID := make(map[string]CandidateFinancialAction, len(reextracted))
	for _, act := range reextracted {
		actionByID[act.ID] = act
	}
	if canonStrategy != nil {
		expectedStratDigest := receipt.StrategyDigests[canonStrategy.ID]
		gotStratDigest, err := computeStrategyDigest(*canonStrategy, actionByID)
		if err != nil || gotStratDigest != expectedStratDigest {
			return nil, nil, contractjson.At("strategy", fmt.Errorf("%s: strategy digest against re-extracted actions does not match receipt.strategyDigests[%q]", StrategyReasonReceiptIntegrityMismatch, canonStrategy.ID))
		}
	}
	return reextracted, actionByID, nil
}

func reextractAndMergeActionsTx(
	ctx context.Context,
	tx household.Reader,
	dbPath string,
	checkAsOf string,
	receipt StrategyEvaluationReceipt,
	callerActions []CandidateFinancialAction,
) ([]CandidateFinancialAction, map[string]CandidateFinancialAction, error) {
	extractThrough := receipt.EvaluationContext.CashHorizonThroughMonth
	if checkAsOf[:7] > extractThrough {
		extractThrough = ""
	}
	extractRes, err := extractCandidateActionsTx(ctx, tx, dbPath, ExtractCandidateActionsRequest{
		AsOf:                    checkAsOf,
		BaselinePlanID:          receipt.EvaluationContext.BaselinePlanID,
		CashHorizonThroughMonth: extractThrough,
	})
	if err != nil {
		return nil, nil, err
	}
	merged := slices.Clone(callerActions)
	existingIDs := make(map[string]struct{}, len(merged))
	for _, act := range merged {
		existingIDs[act.ID] = struct{}{}
	}
	for _, extAct := range extractRes.Actions {
		if _, exists := existingIDs[extAct.ID]; exists {
			continue
		}
		existingIDs[extAct.ID] = struct{}{}
		merged = append(merged, extAct)
	}
	canonMerged, err := ValidateCandidateActionCatalog(merged)
	if err != nil {
		return nil, nil, contractjson.At("actions", fmt.Errorf("%s: %w", StrategyReasonReceiptIntegrityMismatch, err))
	}
	byID := make(map[string]CandidateFinancialAction, len(canonMerged))
	for _, act := range canonMerged {
		byID[act.ID] = act
	}
	return canonMerged, byID, nil
}

func checkStrategyBoundRevisionsTx(
	ctx context.Context,
	tx household.Reader,
	dbPath string,
	checkAsOf string,
	receipt StrategyEvaluationReceipt,
) (
	diffs []StrategyBoundRevisionDiff,
	reasons []string,
	anyArchived bool,
	baselinePlanArchived bool,
	budgetPlan budget.Plan,
	reserveFloor USD,
	err error,
) {
	diffs = []StrategyBoundRevisionDiff{}
	reasons = []string{}

	// Hydrate active mandate, budget records, tax year positions, and investment accounts once.
	mandateEnv, hasMandate, err := readActiveMandateTx(tx)
	if err != nil {
		return nil, nil, false, false, budget.Plan{}, USD{}, err
	}
	if hasMandate && mandateEnv != nil {
		reserveFloor = mandateEnv.Payload.CashReserveFloor
	}

	budgetPlan, err = budget.Records(ctx, tx)
	if err != nil {
		return nil, nil, false, false, budget.Plan{}, USD{}, err
	}
	loansByID := make(map[string]budget.LenderLoan, len(budgetPlan.LenderLoans))
	for _, loan := range budgetPlan.LenderLoans {
		loansByID[loan.ID] = loan
	}

	taxPositions, err := listActiveTaxYearPositionsTx(tx, ListTaxYearPositionsRequest{})
	if err != nil {
		return nil, nil, false, false, budget.Plan{}, USD{}, err
	}
	taxPosByKey := make(map[string]VersionedEnvelope[TaxYearPosition], len(taxPositions))
	for _, pos := range taxPositions {
		taxPosByKey[formatTaxYearKey(pos.Payload.TaxYear)] = pos
	}

	invCurrentByID := make(map[string]InvestmentAccountDetail)
	if err := scanInvestmentAccounts(tx, func(d InvestmentAccountDetail) error {
		invCurrentByID[d.Account.ID] = d
		return nil
	}); err != nil {
		return nil, nil, false, false, budget.Plan{}, USD{}, err
	}

	// Check cash state lazily if boundRevisions includes budget_cash.
	var (
		cashChecked bool
		currentCash Revision
	)
	getCurrentCashRev := func() (Revision, error) {
		if cashChecked {
			return currentCash, nil
		}
		cashChecked = true
		throughMonth := receipt.EvaluationContext.CashHorizonThroughMonth
		if checkAsOf[:7] > throughMonth {
			var mErr error
			throughMonth, mErr = strategyEffectiveCashHorizonThroughMonth(checkAsOf, "")
			if mErr != nil {
				return "", mErr
			}
		}
		endDate, mErr := civilMonthEndDate(throughMonth)
		if mErr != nil {
			return "", mErr
		}
		cashSnap := &strategyResourceSnapshot{
			asOf:                    checkAsOf,
			cashHorizonThroughMonth: throughMonth,
			cashHorizonEndDate:      endDate,
			mandatePresent:          hasMandate && mandateEnv != nil,
		}
		if hasMandate && mandateEnv != nil {
			cashSnap.mandate = mandateEnv.Payload
		}
		if hErr := hydrateStrategyCashAndDeadlinesTx(ctx, tx, budgetPlan, reserveFloor, cashSnap); hErr != nil {
			return "", hErr
		}
		if _, obsOK := cashSnap.observedLiquidCash.Value(); obsOK {
			currentCash = computeStrategyCashStateRevision(cashSnap.observedLiquidCash, cashSnap.troughCash)
		}
		return currentCash, nil
	}

	for _, rev := range receipt.BoundRevisions {
		switch rev.Domain {
		case strategyBoundDomainMandate:
			if !hasMandate || mandateEnv == nil {
				diffs = append(diffs, StrategyBoundRevisionDiff{
					Domain:           rev.Domain,
					ID:               rev.ID,
					ExpectedRevision: rev.Revision,
					Status:           strategyBoundStatusArchived,
				})
				reasons = append(reasons, StrategyReasonBoundRecordArchived, StrategyReasonMandateRevisionChanged)
				anyArchived = true
			} else if mandateEnv.Revision != rev.Revision {
				diffs = append(diffs, StrategyBoundRevisionDiff{
					Domain:           rev.Domain,
					ID:               rev.ID,
					ExpectedRevision: rev.Revision,
					Revision:         mandateEnv.Revision,
					Status:           strategyBoundStatusChanged,
				})
				reasons = append(reasons, StrategyReasonBoundRevisionChanged, StrategyReasonMandateRevisionChanged)
			}

		case strategyBoundDomainBaselinePlan:
			_, env, bpErr := readActiveBaselinePlan(tx, rev.ID)
			if bpErr != nil {
				if errors.Is(bpErr, ErrNotFound) {
					diffs = append(diffs, StrategyBoundRevisionDiff{
						Domain:           rev.Domain,
						ID:               rev.ID,
						ExpectedRevision: rev.Revision,
						Status:           strategyBoundStatusArchived,
					})
					reasons = append(reasons, StrategyReasonBoundRecordArchived, StrategyReasonBaselinePlanChanged)
					anyArchived = true
					baselinePlanArchived = true
					continue
				}
				return nil, nil, false, false, budget.Plan{}, USD{}, bpErr
			}
			if env.Revision != rev.Revision {
				diffs = append(diffs, StrategyBoundRevisionDiff{
					Domain:           rev.Domain,
					ID:               rev.ID,
					ExpectedRevision: rev.Revision,
					Revision:         env.Revision,
					Status:           strategyBoundStatusChanged,
				})
				reasons = append(reasons, StrategyReasonBoundRevisionChanged, StrategyReasonBaselinePlanChanged)
			}

		case strategyBoundDomainLenderLoan:
			loan, exists := loansByID[rev.ID]
			if !exists || loan.Archived {
				diffs = append(diffs, StrategyBoundRevisionDiff{
					Domain:           rev.Domain,
					ID:               rev.ID,
					ExpectedRevision: rev.Revision,
					Status:           strategyBoundStatusArchived,
				})
				reasons = append(reasons, StrategyReasonBoundRecordArchived)
				anyArchived = true
			} else if Revision(loan.Revision) != rev.Revision {
				diffs = append(diffs, StrategyBoundRevisionDiff{
					Domain:           rev.Domain,
					ID:               rev.ID,
					ExpectedRevision: rev.Revision,
					Revision:         Revision(loan.Revision),
					Status:           strategyBoundStatusChanged,
				})
				reasons = append(reasons, StrategyReasonBoundRevisionChanged)
			}

		case strategyBoundDomainInvestmentAccount:
			cur, exists := invCurrentByID[rev.ID]
			if !exists || cur.Account.Archived {
				diffs = append(diffs, StrategyBoundRevisionDiff{
					Domain:           rev.Domain,
					ID:               rev.ID,
					ExpectedRevision: rev.Revision,
					Status:           strategyBoundStatusArchived,
				})
				reasons = append(reasons, StrategyReasonBoundRecordArchived)
				anyArchived = true
				continue
			}
			revisions, vErr := readValuations(tx, rev.ID)
			if vErr != nil {
				return nil, nil, false, false, budget.Plan{}, USD{}, vErr
			}
			d, found := valuationAsOf(revisions, checkAsOf)
			if !found || d.Account.Archived {
				diffs = append(diffs, StrategyBoundRevisionDiff{
					Domain:           rev.Domain,
					ID:               rev.ID,
					ExpectedRevision: rev.Revision,
					Status:           strategyBoundStatusArchived,
				})
				reasons = append(reasons, StrategyReasonBoundRecordArchived)
				anyArchived = true
			} else if d.Revision != rev.Revision {
				diffs = append(diffs, StrategyBoundRevisionDiff{
					Domain:           rev.Domain,
					ID:               rev.ID,
					ExpectedRevision: rev.Revision,
					Revision:         d.Revision,
					Status:           strategyBoundStatusChanged,
				})
				reasons = append(reasons, StrategyReasonBoundRevisionChanged)
			}

		case strategyBoundDomainHouseholdGoal:
			_, env, gErr := readActiveHouseholdGoal(tx, rev.ID)
			if gErr != nil {
				if errors.Is(gErr, ErrNotFound) {
					diffs = append(diffs, StrategyBoundRevisionDiff{
						Domain:           rev.Domain,
						ID:               rev.ID,
						ExpectedRevision: rev.Revision,
						Status:           strategyBoundStatusArchived,
					})
					reasons = append(reasons, StrategyReasonBoundRecordArchived)
					anyArchived = true
					continue
				}
				return nil, nil, false, false, budget.Plan{}, USD{}, gErr
			}
			if env.Revision != rev.Revision {
				diffs = append(diffs, StrategyBoundRevisionDiff{
					Domain:           rev.Domain,
					ID:               rev.ID,
					ExpectedRevision: rev.Revision,
					Revision:         env.Revision,
					Status:           strategyBoundStatusChanged,
				})
				reasons = append(reasons, StrategyReasonBoundRevisionChanged)
			}

		case strategyBoundDomainTaxYearPosition:
			pos, exists := taxPosByKey[rev.ID]
			if !exists {
				diffs = append(diffs, StrategyBoundRevisionDiff{
					Domain:           rev.Domain,
					ID:               rev.ID,
					ExpectedRevision: rev.Revision,
					Status:           strategyBoundStatusArchived,
				})
				reasons = append(reasons, StrategyReasonBoundRecordArchived)
				anyArchived = true
			} else if pos.Revision != rev.Revision {
				diffs = append(diffs, StrategyBoundRevisionDiff{
					Domain:           rev.Domain,
					ID:               rev.ID,
					ExpectedRevision: rev.Revision,
					Revision:         pos.Revision,
					Status:           strategyBoundStatusChanged,
				})
				reasons = append(reasons, StrategyReasonBoundRevisionChanged)
			}

		case strategyBoundDomainBudgetCash:
			curRev, cErr := getCurrentCashRev()
			if cErr != nil {
				return nil, nil, false, false, budget.Plan{}, USD{}, cErr
			}
			if curRev != rev.Revision {
				diffs = append(diffs, StrategyBoundRevisionDiff{
					Domain:           rev.Domain,
					ID:               rev.ID,
					ExpectedRevision: rev.Revision,
					Revision:         curRev,
					Status:           strategyBoundStatusChanged,
				})
				reasons = append(reasons, StrategyReasonCashBalanceChanged)
			}

		default:
			diffs = append(diffs, StrategyBoundRevisionDiff{
				Domain:           rev.Domain,
				ID:               rev.ID,
				ExpectedRevision: rev.Revision,
				Status:           strategyBoundStatusMissing,
			})
			reasons = append(reasons, StrategyReasonBoundRecordArchived)
			anyArchived = true
		}
	}

	// Detect newly added active mandate when the receipt had none.
	if receipt.MandateRevision.IsEmpty() && hasMandate && mandateEnv != nil {
		reasons = append(reasons, StrategyReasonMandateRevisionChanged)
	}
	// Detect newly added baseline plan when the receipt had none.
	if receipt.BaselinePlanRevision.IsEmpty() {
		plansAsOf, pErr := listBaselinePlansAsOfTx(tx, checkAsOf)
		if pErr != nil {
			return nil, nil, false, false, budget.Plan{}, USD{}, pErr
		}
		if _, selErr := selectDefaultOrSoleBaselinePlan(plansAsOf, checkAsOf); selErr == nil {
			reasons = append(reasons, StrategyReasonBaselinePlanChanged)
		}
	}

	slices.SortFunc(diffs, func(a, b StrategyBoundRevisionDiff) int {
		if c := cmp.Compare(a.Domain, b.Domain); c != 0 {
			return c
		}
		return cmp.Compare(a.ID, b.ID)
	})

	_ = dbPath
	return diffs, reasons, anyArchived, baselinePlanArchived, budgetPlan, reserveFloor, nil
}

func checkStrategyObligationsCrossedTx(
	ctx context.Context,
	tx household.Reader,
	budgetPlan budget.Plan,
	reserveFloor USD,
	receipt StrategyEvaluationReceipt,
	checkAsOf string,
) (bool, error) {
	if checkAsOf[:7] > receipt.EvaluationContext.CashHorizonThroughMonth {
		return true, nil
	}
	cal, err := calendarFor(ctx, budgetPlan, receipt.AsOf[:7], checkAsOf[:7], reserveFloor)
	if err != nil {
		return false, err
	}
	for _, day := range cal.Days {
		if day.Date <= receipt.AsOf || day.Date > checkAsOf {
			continue
		}
		if day.NetChange.Cents() != 0 {
			return true, nil
		}
	}
	includeStatutory := false
	dlRes, err := householdDeadlinesTx(ctx, tx, HouseholdDeadlinesRequest{
		From:                     receipt.AsOf,
		Through:                  checkAsOf,
		AsOf:                     checkAsOf,
		Categories:               []string{DeadlineCategoryEstimatedTax, DeadlineCategoryInsuranceRenewal},
		IncludeStatutoryDefaults: &includeStatutory,
	})
	if err != nil {
		return false, err
	}
	for _, item := range dlRes.Deadlines {
		if item.DueDate < receipt.AsOf || item.DueDate >= checkAsOf {
			continue
		}
		var outflowCents int64
		switch item.Category {
		case DeadlineCategoryEstimatedTax:
			if item.PaymentStatus == "paid" {
				continue
			}
			if item.RemainingAmount != nil {
				outflowCents = item.RemainingAmount.Cents()
			} else if amt, ok := item.Amount.Value(); ok {
				outflowCents = amt.Cents()
			}
		case DeadlineCategoryInsuranceRenewal:
			if item.Subtype != "policy_renewal" {
				continue
			}
			if amt, ok := item.Amount.Value(); ok {
				outflowCents = amt.Cents()
			}
		default:
			continue
		}
		if outflowCents <= 0 {
			continue
		}
		return true, nil
	}
	return false, nil
}

func findExpiredStrategyActionIDs(
	checkAsOf string,
	checkYear int,
	canonStrategy *CompositeStrategy,
	verifiedActions []CandidateFinancialAction,
	verifiedActionByID map[string]CandidateFinancialAction,
) []string {
	var actionsToCheck []CandidateFinancialAction
	if canonStrategy != nil && len(verifiedActionByID) > 0 {
		actionsToCheck = make([]CandidateFinancialAction, 0, len(canonStrategy.ActionIDs))
		for _, aid := range canonStrategy.ActionIDs {
			if act, ok := verifiedActionByID[aid]; ok {
				actionsToCheck = append(actionsToCheck, act)
			}
		}
	} else {
		actionsToCheck = verifiedActions
	}

	var expired []string
	for _, act := range actionsToCheck {
		isExpired := false
		if act.Horizon.EndDate != "" && checkAsOf > act.Horizon.EndDate {
			isExpired = true
		}
		if !isExpired {
			for _, eff := range act.BucketEffects {
				if eff.TaxYear < checkYear {
					isExpired = true
					break
				}
			}
		}
		if !isExpired && act.TaxEffects != nil && act.TaxEffects.TaxYear != 0 && act.TaxEffects.TaxYear < checkYear {
			isExpired = true
		}
		if isExpired {
			expired = append(expired, act.ID)
		}
	}
	if len(expired) == 0 {
		return nil
	}
	return nonNilSortedStrings(expired)
}

func reevaluateStrategyUnderReceiptContextTx(
	ctx context.Context,
	tx household.Reader,
	dbPath string,
	checkAsOf string,
	receipt StrategyEvaluationReceipt,
	verifiedActions []CandidateFinancialAction,
	strategy CompositeStrategy,
) (EvaluateCompositeStrategiesResult, error) {
	evalCtx := receipt.EvaluationContext
	throughMonth := evalCtx.CashHorizonThroughMonth
	if checkAsOf[:7] > throughMonth {
		throughMonth = ""
	}
	var filingStatus string
	if evalCtx.FilingStatusSource == StrategyContextSourceRequest {
		filingStatus = evalCtx.FilingStatus
	}
	var baselineIncome *USD
	if evalCtx.BaselineTaxableOrdinaryIncomeSource == StrategyContextSourceRequest && evalCtx.BaselineTaxableOrdinaryIncome != nil {
		cp := *evalCtx.BaselineTaxableOrdinaryIncome
		baselineIncome = &cp
	}

	evalReq := EvaluateCompositeStrategiesRequest{
		AsOf:                              checkAsOf,
		BaselinePlanID:                    evalCtx.BaselinePlanID,
		CashHorizonThroughMonth:           throughMonth,
		AllocationBandBreachSeverity:      evalCtx.AllocationBandBreachSeverity,
		FilingStatus:                      filingStatus,
		BaselineTaxableOrdinaryIncome:     baselineIncome,
		TaxpayerBirthDates:                evalCtx.TaxpayerBirthDates,
		PriorYearEmployerFICAWages:        evalCtx.PriorYearEmployerFICAWages,
		HSACoverageTier:                   evalCtx.HSACoverageTier,
		YTDBuckets:                        evalCtx.YTDBuckets,
		ResourceLimits:                    evalCtx.CallerResourceLimits,
		BucketLimits:                      evalCtx.CallerBucketLimits,
		RequiredTaxTreatments:             evalCtx.RequiredTaxTreatments,
		Actions:                           verifiedActions,
		Strategies:                        []CompositeStrategy{strategy},
		IncludeBaselineOpportunityActions: false,
		IncludeDecisionDrafts:             false,
	}
	return evaluateCompositeStrategiesTx(ctx, tx, dbPath, evalReq)
}
