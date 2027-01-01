package planning

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/budget"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
)

const (
	// Canonical ReconciliationExceptionAction.Action values.
	ReconciliationExceptionActionOpened              = "opened"
	ReconciliationExceptionActionUpdated             = "updated"
	ReconciliationExceptionActionUnchanged           = "unchanged"
	ReconciliationExceptionActionPreservedAuthorized = "preserved_authorized"
	ReconciliationExceptionActionAutoResolved        = "auto_resolved"
	ReconciliationExceptionActionReopened            = "reopened"
)

// IsValidReconciliationExceptionAction reports whether action is one of the 6
// canonical C6 exception lifecycle transitions emitted by reconciliation.
func IsValidReconciliationExceptionAction(action string) bool {
	switch action {
	case ReconciliationExceptionActionOpened,
		ReconciliationExceptionActionUpdated,
		ReconciliationExceptionActionUnchanged,
		ReconciliationExceptionActionPreservedAuthorized,
		ReconciliationExceptionActionAutoResolved,
		ReconciliationExceptionActionReopened:
		return true
	default:
		return false
	}
}

// HouseholdReconciliationRequest configures a dry-run preview or atomic
// idempotent whole-household reconciliation pass over a civil-date period as
// of a bi-temporal asOf civil date.
type HouseholdReconciliationRequest struct {
	Period                     DateRange            `json:"period"`
	AsOf                       string               `json:"asOf"`
	Domains                    []string             `json:"domains,omitempty"`
	Targets                    []SourceTargetRef    `json:"targets,omitempty"`
	ExcludedDomains            []string             `json:"excludedDomains,omitempty"`
	ExcludedTargets            []SourceTargetRef    `json:"excludedTargets,omitempty"`
	MaxTransferDayDelta        *int                 `json:"maxTransferDayDelta,omitempty"`
	MaxPayrollContributionDays *int                 `json:"maxPayrollContributionDays,omitempty"`
	MaxTransferFee             *USD                 `json:"maxTransferFee,omitempty"`
	QuoteMaxAgeDays            *int                 `json:"quoteMaxAgeDays,omitempty"`
	ApplyMerchantRules         *bool                `json:"applyMerchantRules,omitempty"`   // default true
	ApplyTransferPairing       *bool                `json:"applyTransferPairing,omitempty"` // default true
	SyncExceptions             *bool                `json:"syncExceptions,omitempty"`       // default true
	ActorEntityID              string               `json:"actorEntityId,omitempty"`        // optional validated C0 provenance
	SourceDocID                string               `json:"sourceDocId,omitempty"`          // optional validated C0 provenance
	ProposalID                 string               `json:"proposalId,omitempty"`           // optional validated C0 provenance
	StandingAuth               *StandingAuthContext `json:"standingAuth,omitempty"`         // optional host-scoped standing authorization binding
}

// UnmarshalJSON strictly decodes HouseholdReconciliationRequest, rejecting
// unknown fields, duplicate keys, nulls, explicit blank optional provenance
// strings, invalid dates/domains/targets, out-of-range options, and secret
// material with RFC 6901 JSON Pointer errors.
func (r *HouseholdReconciliationRequest) UnmarshalJSON(raw []byte) error {
	var wire struct {
		Period                     DateRange       `json:"period"`
		AsOf                       string          `json:"asOf"`
		Domains                    json.RawMessage `json:"domains,omitempty"`
		Targets                    json.RawMessage `json:"targets,omitempty"`
		ExcludedDomains            json.RawMessage `json:"excludedDomains,omitempty"`
		ExcludedTargets            json.RawMessage `json:"excludedTargets,omitempty"`
		MaxTransferDayDelta        *int            `json:"maxTransferDayDelta,omitempty"`
		MaxPayrollContributionDays *int            `json:"maxPayrollContributionDays,omitempty"`
		MaxTransferFee             *USD            `json:"maxTransferFee,omitempty"`
		QuoteMaxAgeDays            *int            `json:"quoteMaxAgeDays,omitempty"`
		ApplyMerchantRules         *bool           `json:"applyMerchantRules,omitempty"`
		ApplyTransferPairing       *bool           `json:"applyTransferPairing,omitempty"`
		SyncExceptions             *bool           `json:"syncExceptions,omitempty"`
		ActorEntityID              *string         `json:"actorEntityId,omitempty"`
		SourceDocID                *string         `json:"sourceDocId,omitempty"`
		ProposalID                 *string         `json:"proposalId,omitempty"`
		StandingAuth               json.RawMessage `json:"standingAuth,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	domains, err := decodeStrictStringSlice(wire.Domains)
	if err != nil {
		return contractjson.At("domains", err)
	}
	targets, err := decodeStrictSlice[SourceTargetRef](wire.Targets)
	if err != nil {
		return contractjson.At("targets", err)
	}
	excludedDomains, err := decodeStrictStringSlice(wire.ExcludedDomains)
	if err != nil {
		return contractjson.At("excludedDomains", err)
	}
	excludedTargets, err := decodeStrictSlice[SourceTargetRef](wire.ExcludedTargets)
	if err != nil {
		return contractjson.At("excludedTargets", err)
	}
	actorEntityID, err := decodeOptionalNonblankString("actorEntityId", wire.ActorEntityID)
	if err != nil {
		return err
	}
	sourceDocID, err := decodeOptionalNonblankString("sourceDocId", wire.SourceDocID)
	if err != nil {
		return err
	}
	proposalID, err := decodeOptionalNonblankString("proposalId", wire.ProposalID)
	if err != nil {
		return err
	}
	standingAuth, err := decodeOptionalStandingAuthContext("standingAuth", wire.StandingAuth)
	if err != nil {
		return err
	}

	decoded := HouseholdReconciliationRequest{
		Period:                     wire.Period,
		AsOf:                       wire.AsOf,
		Domains:                    domains,
		Targets:                    targets,
		ExcludedDomains:            excludedDomains,
		ExcludedTargets:            excludedTargets,
		MaxTransferDayDelta:        wire.MaxTransferDayDelta,
		MaxPayrollContributionDays: wire.MaxPayrollContributionDays,
		MaxTransferFee:             wire.MaxTransferFee,
		QuoteMaxAgeDays:            wire.QuoteMaxAgeDays,
		ApplyMerchantRules:         wire.ApplyMerchantRules,
		ApplyTransferPairing:       wire.ApplyTransferPairing,
		SyncExceptions:             wire.SyncExceptions,
		ActorEntityID:              actorEntityID,
		SourceDocID:                sourceDocID,
		ProposalID:                 proposalID,
		StandingAuth:               standingAuth,
	}
	canon, err := decoded.Canonical()
	if err != nil {
		return err
	}
	*r = canon
	return nil
}

// Validate checks all HouseholdReconciliationRequest invariants without
// mutating r.
func (r HouseholdReconciliationRequest) Validate() error {
	_, err := r.Canonical()
	return err
}

// Canonical validates r and returns a deep-cloned copy with deduplicated,
// deterministically sorted filter and exclusion slices.
func (r HouseholdReconciliationRequest) Canonical() (HouseholdReconciliationRequest, error) {
	compCanon, err := r.completenessRequest().Canonical()
	if err != nil {
		return HouseholdReconciliationRequest{}, err
	}
	if err := validateReconciliationProvenanceID("actorEntityId", r.ActorEntityID); err != nil {
		return HouseholdReconciliationRequest{}, err
	}
	if err := validateReconciliationProvenanceID("sourceDocId", r.SourceDocID); err != nil {
		return HouseholdReconciliationRequest{}, err
	}
	if err := validateReconciliationProvenanceID("proposalId", r.ProposalID); err != nil {
		return HouseholdReconciliationRequest{}, err
	}
	var standingAuth *StandingAuthContext
	if r.StandingAuth != nil {
		saCanon, saErr := r.StandingAuth.Canonical()
		if saErr != nil {
			return HouseholdReconciliationRequest{}, contractjson.At("standingAuth", saErr)
		}
		standingAuth = &saCanon
	}
	return HouseholdReconciliationRequest{
		Period:                     compCanon.Period,
		AsOf:                       compCanon.AsOf,
		Domains:                    compCanon.Domains,
		Targets:                    compCanon.Targets,
		ExcludedDomains:            compCanon.ExcludedDomains,
		ExcludedTargets:            compCanon.ExcludedTargets,
		MaxTransferDayDelta:        compCanon.MaxTransferDayDelta,
		MaxPayrollContributionDays: compCanon.MaxPayrollContributionDays,
		MaxTransferFee:             compCanon.MaxTransferFee,
		QuoteMaxAgeDays:            compCanon.QuoteMaxAgeDays,
		ApplyMerchantRules:         cloneBoolPtr(r.ApplyMerchantRules),
		ApplyTransferPairing:       cloneBoolPtr(r.ApplyTransferPairing),
		SyncExceptions:             cloneBoolPtr(r.SyncExceptions),
		ActorEntityID:              r.ActorEntityID,
		SourceDocID:                r.SourceDocID,
		ProposalID:                 r.ProposalID,
		StandingAuth:               standingAuth,
	}, nil
}

// EffectiveApplyMerchantRules returns the configured ApplyMerchantRules flag,
// defaulting to true when omitted.
func (r HouseholdReconciliationRequest) EffectiveApplyMerchantRules() bool {
	if r.ApplyMerchantRules != nil {
		return *r.ApplyMerchantRules
	}
	return true
}

// EffectiveApplyTransferPairing returns the configured ApplyTransferPairing
// flag, defaulting to true when omitted.
func (r HouseholdReconciliationRequest) EffectiveApplyTransferPairing() bool {
	if r.ApplyTransferPairing != nil {
		return *r.ApplyTransferPairing
	}
	return true
}

// EffectiveSyncExceptions returns the configured SyncExceptions flag,
// defaulting to true when omitted.
func (r HouseholdReconciliationRequest) EffectiveSyncExceptions() bool {
	if r.SyncExceptions != nil {
		return *r.SyncExceptions
	}
	return true
}

func (r HouseholdReconciliationRequest) completenessRequest() FinancialCompletenessRequest {
	return FinancialCompletenessRequest{
		Period:                     r.Period,
		AsOf:                       r.AsOf,
		Domains:                    r.Domains,
		Targets:                    r.Targets,
		ExcludedDomains:            r.ExcludedDomains,
		ExcludedTargets:            r.ExcludedTargets,
		MaxTransferDayDelta:        r.MaxTransferDayDelta,
		MaxPayrollContributionDays: r.MaxPayrollContributionDays,
		MaxTransferFee:             r.MaxTransferFee,
		QuoteMaxAgeDays:            r.QuoteMaxAgeDays,
	}
}

func validateReconciliationProvenanceID(field, value string) error {
	if value == "" {
		return nil
	}
	if err := validateOptionalProvenanceID(field, value); err != nil {
		return err
	}
	if err := ValidateNoCredentialMaterial(field, value); err != nil {
		return err
	}
	return ValidateNoSecretMaterial(field, value)
}

// ReconciliationExceptionAction describes one deterministic C6 ExceptionState
// lifecycle action planned by PreviewHouseholdReconciliation or applied by
// ReconcileHousehold.
type ReconciliationExceptionAction struct {
	Fingerprint      string          `json:"fingerprint"`
	Action           string          `json:"action"` // opened | updated | unchanged | preserved_authorized | auto_resolved | reopened
	PreviousStatus   ExceptionStatus `json:"previousStatus,omitempty"`
	Status           ExceptionStatus `json:"status"`
	PreviousRevision Revision        `json:"previousRevision,omitempty"`
	Revision         Revision        `json:"revision,omitempty"`
	CloseBlocking    bool            `json:"closeBlocking"`
	FinancialImpact  *USD            `json:"financialImpact,omitempty"`
	Reason           string          `json:"reason"`
}

// HouseholdReconciliationResult reports the exact planned (DryRun=true) or
// atomically committed (DryRun=false, Applied=true) outcome of a whole-household
// reconciliation pass across all 5 pipeline stages.
type HouseholdReconciliationResult struct {
	DryRun                  bool                            `json:"dryRun"`
	Period                  DateRange                       `json:"period"`
	AsOf                    string                          `json:"asOf"`
	Applied                 bool                            `json:"applied"`
	ClosedMonthsProtected   []string                        `json:"closedMonthsProtected,omitempty"` // YYYY-MM months skipped from posting mutation
	BankTransfersPaired     []PairedBankTransfer            `json:"bankTransfersPaired"`
	CrossAccountMatches     []CrossAccountMatchCandidate    `json:"crossAccountMatches"` // includes both applied unambiguous and surfaced ambiguous
	CrossAccountLinkedCount int                             `json:"crossAccountLinkedCount"`
	AmbiguousMatchCount     int                             `json:"ambiguousMatchCount"`
	MerchantRulesApplied    int                             `json:"merchantRulesApplied"`
	MerchantRuleConflicts   int                             `json:"merchantRuleConflicts"`
	ExceptionsOpened        int                             `json:"exceptionsOpened"`
	ExceptionsUpdated       int                             `json:"exceptionsUpdated"`
	ExceptionsUnchanged     int                             `json:"exceptionsUnchanged"` // counts unchanged + preserved_authorized (zero writes)
	ExceptionsAutoResolved  int                             `json:"exceptionsAutoResolved"`
	ExceptionsReopened      int                             `json:"exceptionsReopened"`
	ExceptionActions        []ReconciliationExceptionAction `json:"exceptionActions"` // sorted by Fingerprint
	Completeness            FinancialCompletenessReport     `json:"completeness"`
}

// PreviewHouseholdReconciliation executes a strictly read-only dry-run of the
// 5-stage whole-household reconciliation pipeline inside h.db.View using an
// in-memory copy-on-write overlay, returning exact planned pairings, merchant
// rule applications, C6 ExceptionState lifecycle actions, and post-pass
// completeness with zero storage mutations.
func (h *Household) PreviewHouseholdReconciliation(
	ctx context.Context,
	req HouseholdReconciliationRequest,
) (HouseholdReconciliationResult, error) {
	if err := ctx.Err(); err != nil {
		return HouseholdReconciliationResult{}, err
	}
	canon, err := req.Canonical()
	if err != nil {
		return HouseholdReconciliationResult{}, err
	}
	now := normalizeTxNow(time.Now().UTC())
	return transaction(ctx, h.db.View, func(tx household.Reader) (HouseholdReconciliationResult, error) {
		overlay := newOverlayReaderWriter(tx)
		return reconcileHouseholdTx(ctx, overlay, now, canon, true)
	})
}

// ReconcileHousehold executes the 5-stage whole-household reconciliation
// pipeline atomically inside a single h.db.Update transaction:
//  1. Identify closed MonthlyClose months intersecting the period (and transfer
//     lookback/lookahead window) and protect them from posting/transfer/rule
//     mutations (closedMonthsProtected).
//  2. Apply unambiguous intra-bank and cross-account/payroll links (skipping
//     closed months and ambiguous candidates) when applyTransferPairing=true.
//  3. Apply verified single-match merchant rules via evaluateMerchantRules
//     (skipping closed months, cross-account-linked/paired postings, and
//     multi-rule conflicts) when applyMerchantRules=true.
//  4. Evaluate post-pass completeness via assessFinancialCompletenessTx.
//  5. Sync structured FinancialExceptionDetail records into C6 ExceptionState
//     via saveExceptionStateTx when syncExceptions=true, preserving human
//     acknowledged/non-expired snoozed states and auto-resolving only
//     reconcile-household-managed exceptions for req.Period whose owning
//     target/domain is positively complete_reconciled.
//
// Any validation, provenance, or persistence error rolls back the entire
// transaction with zero partial writes. An immediate repeat call performs zero
// mutations and leaves HouseholdState.OverallDigest byte-identical.
func (h *Household) ReconcileHousehold(
	ctx context.Context,
	req HouseholdReconciliationRequest,
) (HouseholdReconciliationResult, error) {
	if err := ctx.Err(); err != nil {
		return HouseholdReconciliationResult{}, err
	}
	canon, err := req.Canonical()
	if err != nil {
		return HouseholdReconciliationResult{}, err
	}
	usingStandingAuth, evalNow, err := prepareStandingAuthOp(h, canon.StandingAuth)
	if err != nil {
		return HouseholdReconciliationResult{}, err
	}
	return transaction(ctx, h.db.Update, func(tx household.Writer) (HouseholdReconciliationResult, error) {
		var (
			now        time.Time
			clock      resolvedStandingAuthClock
			preDigest  string
			bsAsOf     string
			preBS      MonthlyCloseBalanceSheet
			reqClasses []StandingAuthorizationClass
		)
		doTransfers := canon.EffectiveApplyTransferPairing()
		doMerchant := canon.EffectiveApplyMerchantRules()
		doExceptions := canon.EffectiveSyncExceptions()

		if usingStandingAuth {
			clock, err = resolveStandingAuthClockTx(tx, evalNow)
			if err != nil {
				return HouseholdReconciliationResult{}, err
			}
			now = normalizeTxNow(clock.EvalNow)
			preState, stateErr := stateSummaryTx(tx)
			if stateErr != nil {
				return HouseholdReconciliationResult{}, stateErr
			}
			preDigest = preState.Digest

			if doTransfers {
				reqClasses = append(reqClasses, StandingAuthClassTransferPairing)
			}
			if doMerchant {
				reqClasses = append(reqClasses, StandingAuthClassMerchantRuleApplication)
			}
			if doExceptions {
				reqClasses = append(reqClasses, StandingAuthClassReconciliationExceptionSync)
			}
			if len(reqClasses) == 0 {
				reqClasses = []StandingAuthorizationClass{StandingAuthClassReconciliationExceptionSync}
			}

			bsAsOf = maxISOString(clock.AuthEvalDate, canon.AsOf, canon.Period.Through)
			preBS, err = householdBalanceSheetAsOfTx(ctx, tx, bsAsOf, nil)
			if err != nil {
				return HouseholdReconciliationResult{}, err
			}
		} else {
			now = normalizeTxNow(time.Now().UTC())
		}

		res, err := reconcileHouseholdTx(ctx, tx, now, canon, false)
		if err != nil {
			return HouseholdReconciliationResult{}, err
		}

		if usingStandingAuth {
			maxEffectiveDate := canon.AsOf
			protectedMonths := make(map[string]bool, len(res.ClosedMonthsProtected))
			for _, m := range res.ClosedMonthsProtected {
				protectedMonths[m] = true
			}
			var legResidualAcc absCentsAccumulator
			var acctRefs []SourceTargetRef
			var transferAcctRefs []SourceTargetRef
			acctRefs = append(acctRefs, canon.Targets...)

			for _, tr := range res.BankTransfersPaired {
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
			for _, cand := range res.CrossAccountMatches {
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

			postBS, bsErr := householdBalanceSheetAsOfTx(ctx, tx, bsAsOf, nil)
			if bsErr != nil {
				return HouseholdReconciliationResult{}, bsErr
			}
			bsDelta := computeGrossBalanceSheetDelta(preBS, postBS)
			transferImpact := maxStandingAuthImpact(bsDelta, legResidualAcc.balance())
			transferAcctRefs = uniqueSortedSourceTargetRefs(transferAcctRefs)
			if doTransfers && len(transferAcctRefs) > 0 && affectedAccountsHaveUnknownBalance(preBS, postBS, transferAcctRefs) {
				transferImpact = Balance{}
			}
			acctRefs = append(acctRefs, balanceSheetChangedAccountRefsTx(tx, preBS, postBS)...)
			acctRefs = uniqueSortedSourceTargetRefs(acctRefs)

			domains := canon.Domains
			if len(domains) == 0 {
				domains = []string{"close"}
			}
			idemKey := canon.StandingAuth.IdempotencyKey
			if idemKey == "" {
				idemKey = standingAuthDefaultIdemKey("reconcile-household", preDigest, canon.Period.From, canon.Period.Through, canon.AsOf)
			}

			type stagedEval struct {
				cls     StandingAuthorizationClass
				evalRes EvaluateAuthorizationResult
			}
			staged := make([]stagedEval, 0, len(reqClasses))
			zeroImpact := KnownBalance(USDFromCents(0))
			for _, cls := range reqClasses {
				var clsImpact *Balance
				switch {
				case cls == StandingAuthClassTransferPairing:
					clsImpact = &transferImpact
				case !doTransfers:
					clsImpact = &bsDelta
				default:
					clsImpact = &zeroImpact
				}
				evalRes, evalErr := evaluateStandingAuthForOpTx(tx, h.standingAuthScope, &clock, standingAuthOpEvalParams{
					StandingAuth:              canon.StandingAuth,
					OperationClass:            cls,
					OperationName:             "reconcile-household",
					DomainAsOf:                maxEffectiveDate,
					Domains:                   domains,
					Accounts:                  acctRefs,
					Impact:                    clsImpact,
					SourceDocID:               canon.SourceDocID,
					IdempotencyKey:            idemKey,
					PreMutationSnapshotDigest: preDigest,
				})
				if evalErr != nil {
					return HouseholdReconciliationResult{}, evalErr
				}
				staged = append(staged, stagedEval{cls: cls, evalRes: evalRes})
			}

			targets := sourceTargetRefsToStrings(acctRefs)
			for _, st := range staged {
				impactVal, _ := st.evalRes.SingleOpImpact.Value()
				if _, useErr := recordStandingAuthUsageIdempotentTx(
					tx,
					clock,
					st.evalRes,
					h.standingAuthScope.ActorID,
					st.cls,
					"reconcile-household",
					idemKey,
					impactVal,
					targets,
					canon.ActorEntityID,
					canon.SourceDocID,
					canon.ProposalID,
				); useErr != nil {
					return HouseholdReconciliationResult{}, useErr
				}
			}
		}

		return res, nil
	})
}

func reconcileHouseholdTx(
	ctx context.Context,
	tx household.Writer,
	now time.Time,
	canon HouseholdReconciliationRequest,
	dryRun bool,
) (HouseholdReconciliationResult, error) {
	var zero HouseholdReconciliationResult
	if err := ctx.Err(); err != nil {
		return zero, err
	}
	if tx == nil {
		return zero, contractjson.Invalid(errors.New("household writer is required"))
	}

	// Validate optional C0 provenance references up front inside the transaction
	// so missing/archived actorEntityId or sourceDocId fails atomically with
	// zero partial writes regardless of which stages are enabled.
	if err := validateDataSourceProvenanceRefsTx(tx, canon.ActorEntityID, canon.SourceDocID); err != nil {
		return zero, err
	}

	compReq, err := canon.completenessRequest().Canonical()
	if err != nil {
		return zero, err
	}

	res := HouseholdReconciliationResult{
		DryRun:              dryRun,
		Period:              canon.Period,
		AsOf:                canon.AsOf,
		Applied:             !dryRun,
		BankTransfersPaired: []PairedBankTransfer{},
		CrossAccountMatches: []CrossAccountMatchCandidate{},
		ExceptionActions:    []ReconciliationExceptionAction{},
	}

	// Stage (a): Identify closed MonthlyClose months intersecting req.Period
	// (always reported in closedMonthsProtected) and any closed adjacent months
	// intersecting the transfer/payroll matching window (protected from mutation).
	closedMonths, protectedSet, err := discoverProtectedClosedMonthsTx(tx, canon, compReq)
	if err != nil {
		return zero, err
	}

	// Build optional scope/exclusion predicate when caller supplied domains,
	// targets, excludedDomains, or excludedTargets.
	hasScopeFilter := len(canon.Domains) > 0 || len(canon.Targets) > 0 || len(canon.ExcludedDomains) > 0 || len(canon.ExcludedTargets) > 0
	var scopeFilter *reconcileScopeFilter
	if hasScopeFilter {
		scopeFilter, err = buildReconcileScopeFilterTx(ctx, tx, canon)
		if err != nil {
			return zero, err
		}
	}

	// Stage (b): Apply unambiguous intra-bank and cross-account/payroll links.
	if canon.EffectiveApplyTransferPairing() {
		crossOpts := crossAccountMatchOptions{
			Period:                     canon.Period,
			AsOf:                       canon.AsOf,
			MaxTransferDayDelta:        canon.MaxTransferDayDelta,
			MaxPayrollContributionDays: canon.MaxPayrollContributionDays,
			MaxTransferFee:             canon.MaxTransferFee,
		}
		applyOpts := crossAccountApplyOptions{
			ClosedMonths: closedMonths,
		}
		if scopeFilter != nil {
			applyOpts.AllowCandidate = scopeFilter.allowsCrossAccountCandidate
		}
		crossRes, err := applyCrossAccountMatchesTx(ctx, tx, crossOpts, applyOpts)
		if err != nil {
			return zero, err
		}
		if dryRun && len(crossRes.BankTransfersPaired) > 0 {
			// Restore deterministic pre-mutation leg revisions on dry-run preview
			// so repeated PreviewHouseholdReconciliation calls emit byte-identical JSON
			// instead of ephemeral unsaved random budget revision tokens.
			origByTransferID := make(map[string]CrossAccountMatchCandidate, len(crossRes.CrossAccountMatches))
			for _, cand := range crossRes.CrossAccountMatches {
				if (cand.Kind == CrossAccountMatchKindBankTransfer || cand.Kind == CrossAccountMatchKindCardPayment) && len(cand.BankLegs) == 2 {
					origByTransferID[cand.SuggestedLinkID] = cand
				}
			}
			for i := range crossRes.BankTransfersPaired {
				if cand, ok := origByTransferID[crossRes.BankTransfersPaired[i].TransferID]; ok {
					crossRes.BankTransfersPaired[i].DebitRevision = cand.BankLegs[0].Revision
					crossRes.BankTransfersPaired[i].CreditRevision = cand.BankLegs[1].Revision
				}
			}
		}
		res.BankTransfersPaired = crossRes.BankTransfersPaired
		res.CrossAccountMatches = crossRes.CrossAccountMatches
		res.CrossAccountLinkedCount = crossRes.CrossAccountLinkedCount
		res.AmbiguousMatchCount = crossRes.AmbiguousMatchCount
		for _, m := range crossRes.SkippedClosedMonths {
			protectedSet[m] = true
		}
	}

	if len(protectedSet) > 0 {
		protected := make([]string, 0, len(protectedSet))
		for m := range protectedSet {
			protected = append(protected, m)
		}
		slices.Sort(protected)
		res.ClosedMonthsProtected = protected
	}

	// Stage (c): Apply verified single-match merchant rules on uncategorized
	// non-linked purchases inside [period.From, min(period.Through, asOf)],
	// skipping closed months, cross-account/transfer-linked postings, and
	// multi-rule conflicts.
	if canon.EffectiveApplyMerchantRules() {
		applied, conflicts, err := applyReconciliationMerchantRulesTx(ctx, tx, canon, closedMonths, scopeFilter)
		if err != nil {
			return zero, err
		}
		res.MerchantRulesApplied = applied
		res.MerchantRuleConflicts = conflicts
	}

	// Stage (d): Evaluate post-pass whole-household completeness.
	completeness, err := assessFinancialCompletenessTx(ctx, tx, compReq)
	if err != nil {
		return zero, err
	}

	// Stage (e): Sync structured FinancialExceptionDetail records into C6
	// ExceptionState when syncExceptions=true.
	if canon.EffectiveSyncExceptions() {
		syncRes, err := syncReconciliationExceptionsTx(tx, now, canon, completeness)
		if err != nil {
			return zero, err
		}
		res.ExceptionsOpened = syncRes.opened
		res.ExceptionsUpdated = syncRes.updated
		res.ExceptionsUnchanged = syncRes.unchanged
		res.ExceptionsAutoResolved = syncRes.autoResolved
		res.ExceptionsReopened = syncRes.reopened
		res.ExceptionActions = syncRes.actions

		// Refresh completeness report when Stage (e) wrote any ExceptionState
		// transition so result.Completeness reflects exact post-sync C6 statuses
		// and matches a subsequent AssessFinancialCompleteness call byte-for-byte.
		if syncRes.wroteAny {
			completeness, err = assessFinancialCompletenessTx(ctx, tx, compReq)
			if err != nil {
				return zero, err
			}
		}
	}

	res.Completeness = completeness
	return res, nil
}

// ---------------------------------------------------------------------------
// Stage (a): Closed MonthlyClose Month Protection
// ---------------------------------------------------------------------------

func discoverProtectedClosedMonthsTx(
	tx household.Reader,
	canon HouseholdReconciliationRequest,
	compReq FinancialCompletenessRequest,
) (closedMonths map[string]bool, protectedSet map[string]bool, err error) {
	closedMonths = make(map[string]bool)
	protectedSet = make(map[string]bool)

	periodMonths, err := enumerateCalendarMonthsInRange(canon.Period)
	if err != nil {
		return nil, nil, err
	}
	checked := make(map[string]bool, len(periodMonths)+2)
	for _, m := range periodMonths {
		checked[m] = true
		_, isClosed, err := readActiveMonthlyCloseTx(tx, m)
		if err != nil {
			return nil, nil, err
		}
		if isClosed {
			closedMonths[m] = true
			protectedSet[m] = true
		}
	}

	// Also protect any closed adjacent months that fall inside the cross-account
	// transfer or payroll lookback/lookahead matching window so a cross-period
	// link can never mutate a bank leg inside an already-closed month.
	maxLookback := max(compReq.EffectiveMaxTransferDayDelta(), compReq.EffectiveMaxPayrollContributionDays())
	windowStart, err := addCalendarDaysISO(canon.Period.From, -maxLookback)
	if err != nil {
		return nil, nil, err
	}
	windowEndMax, err := addCalendarDaysISO(canon.Period.Through, maxLookback)
	if err != nil {
		return nil, nil, err
	}
	windowEnd := minISOString(windowEndMax, canon.AsOf)
	if windowEnd < windowStart {
		windowEnd = windowStart
	}
	windowMonths, err := enumerateCalendarMonthsInRange(DateRange{From: windowStart, Through: windowEnd})
	if err != nil {
		return nil, nil, err
	}
	for _, m := range windowMonths {
		if checked[m] {
			continue
		}
		checked[m] = true
		_, isClosed, err := readActiveMonthlyCloseTx(tx, m)
		if err != nil {
			return nil, nil, err
		}
		if isClosed {
			closedMonths[m] = true
		}
	}

	return closedMonths, protectedSet, nil
}

// ---------------------------------------------------------------------------
// Scope & Policy Exclusion Filtering for Stage (b) and Stage (c)
// ---------------------------------------------------------------------------

type reconcileScopeFilter struct {
	includedDomains map[string]bool
	targetFilter    map[SourceTargetRef]bool
	excludedDomains map[string]bool
	excludedTargets map[SourceTargetRef]bool
	cardDestSet     map[string]bool
	targetDomains   map[SourceTargetRef]string
	payrollTargets  map[string]SourceTargetRef
}

func buildReconcileScopeFilterTx(
	ctx context.Context,
	tx household.Reader,
	canon HouseholdReconciliationRequest,
) (*reconcileScopeFilter, error) {
	f := &reconcileScopeFilter{
		includedDomains: make(map[string]bool, len(canonicalCompletenessDomains)),
		targetFilter:    make(map[SourceTargetRef]bool, len(canon.Targets)),
		excludedDomains: make(map[string]bool, len(canon.ExcludedDomains)),
		excludedTargets: make(map[SourceTargetRef]bool, len(canon.ExcludedTargets)),
		targetDomains:   make(map[SourceTargetRef]string),
		payrollTargets:  make(map[string]SourceTargetRef),
	}
	activeDomains := canonicalCompletenessDomains
	if len(canon.Domains) > 0 {
		activeDomains = canon.Domains
	}
	for _, d := range activeDomains {
		f.includedDomains[d] = true
	}
	for _, ref := range canon.Targets {
		f.targetFilter[ref] = true
	}
	for _, d := range canon.ExcludedDomains {
		f.excludedDomains[d] = true
	}
	for _, ref := range canon.ExcludedTargets {
		f.excludedTargets[ref] = true
	}

	plan, err := budget.Records(ctx, tx)
	if err != nil {
		return nil, err
	}
	sources, err := listDataSourcesAsOfTx(tx, canon.AsOf)
	if err != nil {
		return nil, err
	}
	f.cardDestSet = discoverCardBankDestinations(plan, sources)

	if err := scanInvestmentAccounts(tx, func(detail InvestmentAccountDetail) error {
		if ref, refErr := FormatSourceTargetRef(SourceTargetAccount, detail.Account.ID); refErr == nil {
			f.targetDomains[ref] = completenessDomainForInvestmentKind(detail.Account.Kind)
		}
		return nil
	}); err != nil {
		return nil, err
	}

	sourceRecords, err := listActiveSourceRecordsTx(tx)
	if err != nil {
		return nil, err
	}
	for _, env := range sourceRecords {
		if env.Payload.Domain == DataSourceDomainPayroll && !env.Payload.TargetRef.IsEmpty() {
			f.payrollTargets[env.Payload.ID] = env.Payload.TargetRef
		}
	}
	return f, nil
}

func (f *reconcileScopeFilter) bankPostingDomainAndRefs(dest string, creditCard bool) (string, []SourceTargetRef) {
	isCard := creditCard || f.cardDestSet[dest]
	domain := CompletenessDomainCheckingSavings
	if isCard {
		domain = CompletenessDomainCreditCards
	}
	refs := make([]SourceTargetRef, 0, 2)
	if bankRef, err := FormatSourceTargetRef(SourceTargetBank, dest); err == nil {
		refs = append(refs, bankRef)
	}
	if isCard {
		if cardRef, err := FormatSourceTargetRef(SourceTargetCard, dest); err == nil {
			refs = append(refs, cardRef)
		}
	}
	return domain, refs
}

func (f *reconcileScopeFilter) allowsBankPosting(p budget.BankPosting) bool {
	domain, refs := f.bankPostingDomainAndRefs(p.Destination, p.CreditCard)
	if f.excludedDomains[domain] {
		return false
	}
	for _, ref := range refs {
		if f.excludedTargets[ref] {
			return false
		}
	}
	if !f.includedDomains[domain] {
		return false
	}
	if len(f.targetFilter) > 0 {
		matched := false
		for _, ref := range refs {
			if f.targetFilter[ref] {
				matched = true
				break
			}
		}
		if !matched {
			return false
		}
	}
	return true
}

func (f *reconcileScopeFilter) allowsCrossAccountCandidate(cand CrossAccountMatchCandidate) bool {
	type domainRef struct {
		domain string
		refs   []SourceTargetRef
	}
	var participants []domainRef

	for _, leg := range cand.BankLegs {
		dom, refs := f.bankPostingDomainAndRefs(leg.Destination, leg.CreditCard)
		participants = append(participants, domainRef{domain: dom, refs: refs})
	}
	if !cand.TargetRef.IsEmpty() {
		dom := f.targetDomains[cand.TargetRef]
		if dom == "" {
			switch cand.TargetRef.Kind() {
			case SourceTargetBank:
				dom = CompletenessDomainCheckingSavings
			case SourceTargetCard:
				dom = CompletenessDomainCreditCards
			case SourceTargetEntity:
				dom = CompletenessDomainPayroll
			case SourceTargetLoan:
				dom = CompletenessDomainLoans
			case SourceTargetAccount:
				dom = CompletenessDomainBrokerage
			}
		}
		participants = append(participants, domainRef{domain: dom, refs: []SourceTargetRef{cand.TargetRef}})
	}
	if cand.SourceRecordID != "" {
		var refs []SourceTargetRef
		if ref, ok := f.payrollTargets[cand.SourceRecordID]; ok && !ref.IsEmpty() {
			refs = []SourceTargetRef{ref}
		}
		participants = append(participants, domainRef{domain: CompletenessDomainPayroll, refs: refs})
	}

	// Never mutate or surface a candidate if any participating target or domain
	// is explicitly policy-excluded.
	for _, p := range participants {
		if p.domain != "" && f.excludedDomains[p.domain] {
			return false
		}
		for _, ref := range p.refs {
			if f.excludedTargets[ref] {
				return false
			}
		}
	}

	// When explicit domains or targets filters are supplied, at least one
	// participating domain/target must match the filter.
	anyMatched := false
	for _, p := range participants {
		if p.domain != "" && !f.includedDomains[p.domain] {
			continue
		}
		if len(f.targetFilter) > 0 {
			targetMatch := false
			for _, ref := range p.refs {
				if f.targetFilter[ref] {
					targetMatch = true
					break
				}
			}
			if !targetMatch {
				continue
			}
		}
		anyMatched = true
		break
	}
	return anyMatched
}

// ---------------------------------------------------------------------------
// Stage (c): Verified Single-Match Merchant Rules
// ---------------------------------------------------------------------------

func applyReconciliationMerchantRulesTx(
	ctx context.Context,
	tx household.Writer,
	canon HouseholdReconciliationRequest,
	closedMonths map[string]bool,
	scopeFilter *reconcileScopeFilter,
) (appliedCount int, conflictCount int, err error) {
	throughDate := minISOString(canon.Period.Through, canon.AsOf)
	if throughDate < canon.Period.From {
		return 0, 0, nil
	}

	plan, err := budget.Records(ctx, tx)
	if err != nil {
		return 0, 0, err
	}

	// Filter plan.BankPostings for evaluation: skip out-of-scope/excluded
	// postings and skip postings inside already-closed MonthlyClose months so
	// closed months are never mutated by merchant rules.
	evalPlan := plan
	filtered := make([]budget.BankPosting, 0, len(plan.BankPostings))
	for _, p := range plan.BankPostings {
		if len(p.Date) >= 7 && closedMonths[p.Date[:7]] {
			continue
		}
		if scopeFilter != nil && !scopeFilter.allowsBankPosting(p) {
			continue
		}
		filtered = append(filtered, p)
	}
	evalPlan.BankPostings = filtered

	eval, err := evaluateMerchantRules(evalPlan, MerchantRuleApplyRequest{
		FromDate:    canon.Period.From,
		ThroughDate: throughDate,
		Scope:       merchantRuleScopeUncategorized,
	})
	if err != nil {
		return 0, 0, err
	}

	for _, u := range eval.updates {
		p := eval.candidates[u.candidateIdx]
		p.Allocations = u.target
		p.MerchantRuleID = u.rule.ID
		p.MerchantRuleRevision = u.rule.Revision
		if _, err := budget.SavePostingAllocations(ctx, tx, p, p.Revision); err != nil {
			return 0, 0, err
		}
		appliedCount++
	}
	return appliedCount, eval.result.ConflictCount, nil
}

// ---------------------------------------------------------------------------
// Stage (e): Auto-Resolving C6 ExceptionState Lifecycle
// ---------------------------------------------------------------------------

type reconcileExceptionSyncResult struct {
	opened       int
	updated      int
	unchanged    int
	autoResolved int
	reopened     int
	wroteAny     bool
	actions      []ReconciliationExceptionAction
}

func syncReconciliationExceptionsTx(
	tx household.Writer,
	now time.Time,
	canon HouseholdReconciliationRequest,
	completeness FinancialCompletenessReport,
) (reconcileExceptionSyncResult, error) {
	res := reconcileExceptionSyncResult{
		actions: []ReconciliationExceptionAction{},
	}

	existingList, err := listActiveExceptionStatesTx(tx)
	if err != nil {
		return res, err
	}
	existingByFP := make(map[string]VersionedEnvelope[ExceptionState], len(existingList))
	for _, env := range existingList {
		existingByFP[env.Payload.Fingerprint] = env
	}

	activeFindingByFP := make(map[string]CompletenessFinding, len(completeness.Findings))
	for _, f := range completeness.Findings {
		activeFindingByFP[f.Fingerprint] = f
	}

	// Build positive-evidence indices from post-pass completeness report for
	// safe auto-resolution checks.
	itemByTargetRef := make(map[SourceTargetRef]TargetCompletenessItem, len(completeness.Items))
	for _, item := range completeness.Items {
		if !item.TargetRef.IsEmpty() {
			itemByTargetRef[item.TargetRef] = item
		}
	}
	domainSummaryByDomain := make(map[string]DomainCompletenessSummary, len(completeness.Domains))
	for _, d := range completeness.Domains {
		domainSummaryByDomain[d.Domain] = d
	}

	updatedBy := FinancialExceptionSourceReconcileHousehold
	if canon.ActorEntityID != "" {
		updatedBy = canon.ActorEntityID
	}

	// 1. Reconcile all active completeness findings into C6 ExceptionState.
	for _, f := range completeness.Findings {
		rawDetail := FinancialExceptionDetail{
			Category:        f.Category,
			Domain:          f.Domain,
			Severity:        f.Severity,
			CloseBlocking:   f.CloseBlocking,
			FinancialImpact: cloneOtherAssetUSD(f.FinancialImpact),
			Period:          canon.Period,
			AffectedTargets: slices.Clone(f.AffectedTargets),
			EvidenceSummary: f.Summary,
			SourceRule:      FinancialExceptionSourceReconcileHousehold,
			AutoResolved:    false,
			ResolvedReason:  "",
		}
		canonDetail, err := rawDetail.Canonical()
		if err != nil {
			return res, err
		}

		existingEnv, exists := existingByFP[f.Fingerprint]
		if !exists {
			// Open new finding (or monotonically re-adopt a previously archived fingerprint).
			savedEnv, err := saveExceptionStateTx(tx, now, SaveExceptionStateRequest{
				Payload: ExceptionState{
					Fingerprint: f.Fingerprint,
					Status:      ExceptionStatusOpen,
					UpdatedBy:   updatedBy,
					Financial:   &canonDetail,
				},
				EffectiveAt:   canon.AsOf,
				ActorEntityID: canon.ActorEntityID,
				SourceDocID:   canon.SourceDocID,
				ProposalID:    canon.ProposalID,
			})
			if err != nil {
				return res, err
			}
			res.opened++
			res.wroteAny = true
			res.actions = append(res.actions, ReconciliationExceptionAction{
				Fingerprint:     f.Fingerprint,
				Action:          ReconciliationExceptionActionOpened,
				Status:          ExceptionStatusOpen,
				Revision:        savedEnv.Revision,
				CloseBlocking:   canonDetail.CloseBlocking,
				FinancialImpact: cloneOtherAssetUSD(canonDetail.FinancialImpact),
				Reason:          canonDetail.EvidenceSummary,
			})
			continue
		}

		cur := existingEnv.Payload
		switch {
		case isExceptionAuthorizedAsOf(cur, canon.AsOf):
			// Preserve human acknowledged or non-expired snoozed state without
			// writing or bumping revision.
			reason := fmt.Sprintf("preserved human %s authorization", cur.Status)
			if cur.Status == ExceptionStatusSnoozed && cur.SnoozedUntil != "" {
				reason = fmt.Sprintf("preserved human snoozed authorization until %s", cur.SnoozedUntil)
			}
			res.unchanged++
			res.actions = append(res.actions, ReconciliationExceptionAction{
				Fingerprint:      f.Fingerprint,
				Action:           ReconciliationExceptionActionPreservedAuthorized,
				PreviousStatus:   cur.Status,
				Status:           cur.Status,
				PreviousRevision: existingEnv.Revision,
				Revision:         existingEnv.Revision,
				CloseBlocking:    canonDetail.CloseBlocking,
				FinancialImpact:  cloneOtherAssetUSD(canonDetail.FinancialImpact),
				Reason:           reason,
			})

		case cur.Status == ExceptionStatusOpen:
			if cur.Financial != nil && financialExceptionDetailEqual(*cur.Financial, canonDetail) {
				// Identical open finding -> zero writes, zero revision churn.
				res.unchanged++
				res.actions = append(res.actions, ReconciliationExceptionAction{
					Fingerprint:      f.Fingerprint,
					Action:           ReconciliationExceptionActionUnchanged,
					PreviousStatus:   ExceptionStatusOpen,
					Status:           ExceptionStatusOpen,
					PreviousRevision: existingEnv.Revision,
					Revision:         existingEnv.Revision,
					CloseBlocking:    canonDetail.CloseBlocking,
					FinancialImpact:  cloneOtherAssetUSD(canonDetail.FinancialImpact),
					Reason:           "reconciliation finding unchanged",
				})
				continue
			}
			// Changed open finding -> update in place at next revision (zero duplicates).
			savedEnv, err := saveExceptionStateTx(tx, now, SaveExceptionStateRequest{
				Payload: ExceptionState{
					Fingerprint: f.Fingerprint,
					Status:      ExceptionStatusOpen,
					Note:        cur.Note,
					UpdatedBy:   updatedBy,
					Financial:   &canonDetail,
				},
				EffectiveAt:      canon.AsOf,
				ExpectedRevision: existingEnv.Revision,
				ActorEntityID:    canon.ActorEntityID,
				SourceDocID:      canon.SourceDocID,
				ProposalID:       canon.ProposalID,
			})
			if err != nil {
				return res, err
			}
			res.updated++
			res.wroteAny = true
			res.actions = append(res.actions, ReconciliationExceptionAction{
				Fingerprint:      f.Fingerprint,
				Action:           ReconciliationExceptionActionUpdated,
				PreviousStatus:   ExceptionStatusOpen,
				Status:           ExceptionStatusOpen,
				PreviousRevision: existingEnv.Revision,
				Revision:         savedEnv.Revision,
				CloseBlocking:    canonDetail.CloseBlocking,
				FinancialImpact:  cloneOtherAssetUSD(canonDetail.FinancialImpact),
				Reason:           canonDetail.EvidenceSummary,
			})

		default:
			// Previously resolved (regression) OR expired snooze (asOf >= snoozedUntil):
			// re-open the same fingerprint in place with live evidence.
			savedEnv, err := saveExceptionStateTx(tx, now, SaveExceptionStateRequest{
				Payload: ExceptionState{
					Fingerprint: f.Fingerprint,
					Status:      ExceptionStatusOpen,
					Note:        cur.Note,
					UpdatedBy:   updatedBy,
					Financial:   &canonDetail,
				},
				EffectiveAt:      canon.AsOf,
				ExpectedRevision: existingEnv.Revision,
				ActorEntityID:    canon.ActorEntityID,
				SourceDocID:      canon.SourceDocID,
				ProposalID:       canon.ProposalID,
			})
			if err != nil {
				return res, err
			}
			res.reopened++
			res.wroteAny = true
			reason := canonDetail.EvidenceSummary
			if cur.Status == ExceptionStatusSnoozed {
				reason = fmt.Sprintf("reopened after snooze expired on %s: %s", cur.SnoozedUntil, canonDetail.EvidenceSummary)
			}
			res.actions = append(res.actions, ReconciliationExceptionAction{
				Fingerprint:      f.Fingerprint,
				Action:           ReconciliationExceptionActionReopened,
				PreviousStatus:   cur.Status,
				Status:           ExceptionStatusOpen,
				PreviousRevision: existingEnv.Revision,
				Revision:         savedEnv.Revision,
				CloseBlocking:    canonDetail.CloseBlocking,
				FinancialImpact:  cloneOtherAssetUSD(canonDetail.FinancialImpact),
				Reason:           reason,
			})
		}
	}

	// 2. Auto-resolve ONLY reconcile-household-managed exceptions for req.Period
	//    whose finding is no longer present AND whose owning target(s)/domain
	//    are positively complete_reconciled (never touching unrelated manual C6
	//    exceptions, other periods, policy-excluded targets, or targets with
	//    missing/stale/pending/unreconciled status).
	for _, env := range existingList {
		fp := env.Payload.Fingerprint
		if _, stillActive := activeFindingByFP[fp]; stillActive {
			continue
		}
		if env.Payload.Status == ExceptionStatusResolved {
			continue
		}
		fin := env.Payload.Financial
		if fin == nil || fin.SourceRule != FinancialExceptionSourceReconcileHousehold || fin.Period != canon.Period {
			continue
		}
		if !isExceptionPositivelySatisfied(*fin, itemByTargetRef, domainSummaryByDomain) {
			continue
		}

		resolvedReason := buildAutoResolvedReason(*fin, canon.Period, canon.AsOf)
		resolvedFin := FinancialExceptionDetail{
			Category:        fin.Category,
			Domain:          fin.Domain,
			Severity:        fin.Severity,
			CloseBlocking:   fin.CloseBlocking,
			FinancialImpact: cloneOtherAssetUSD(fin.FinancialImpact),
			Period:          fin.Period,
			AffectedTargets: slices.Clone(fin.AffectedTargets),
			EvidenceSummary: fin.EvidenceSummary,
			SourceRule:      fin.SourceRule,
			AutoResolved:    true,
			ResolvedReason:  resolvedReason,
		}
		canonResolvedFin, err := resolvedFin.Canonical()
		if err != nil {
			return res, err
		}

		savedEnv, err := saveExceptionStateTx(tx, now, SaveExceptionStateRequest{
			Payload: ExceptionState{
				Fingerprint: fp,
				Status:      ExceptionStatusResolved,
				Note:        env.Payload.Note,
				UpdatedBy:   updatedBy,
				Financial:   &canonResolvedFin,
			},
			EffectiveAt:      canon.AsOf,
			ExpectedRevision: env.Revision,
			ActorEntityID:    canon.ActorEntityID,
			SourceDocID:      canon.SourceDocID,
			ProposalID:       canon.ProposalID,
		})
		if err != nil {
			return res, err
		}
		res.autoResolved++
		res.wroteAny = true
		res.actions = append(res.actions, ReconciliationExceptionAction{
			Fingerprint:      fp,
			Action:           ReconciliationExceptionActionAutoResolved,
			PreviousStatus:   env.Payload.Status,
			Status:           ExceptionStatusResolved,
			PreviousRevision: env.Revision,
			Revision:         savedEnv.Revision,
			CloseBlocking:    false,
			FinancialImpact:  cloneOtherAssetUSD(fin.FinancialImpact),
			Reason:           canonResolvedFin.ResolvedReason,
		})
	}

	slices.SortFunc(res.actions, func(a, b ReconciliationExceptionAction) int {
		return strings.Compare(a.Fingerprint, b.Fingerprint)
	})
	return res, nil
}

func isExceptionPositivelySatisfied(
	fin FinancialExceptionDetail,
	itemByTargetRef map[SourceTargetRef]TargetCompletenessItem,
	domainSummaryByDomain map[string]DomainCompletenessSummary,
) bool {
	if len(fin.AffectedTargets) > 0 {
		for _, ref := range fin.AffectedTargets {
			item, ok := itemByTargetRef[ref]
			if !ok {
				return false
			}
			if item.Status != CompletenessStatusCompleteReconciled {
				return false
			}
		}
		return true
	}
	domSummary, ok := domainSummaryByDomain[fin.Domain]
	if !ok || domSummary.TargetCount == 0 {
		return false
	}
	return domSummary.Status == CompletenessStatusCompleteReconciled
}

func buildAutoResolvedReason(fin FinancialExceptionDetail, period DateRange, asOf string) string {
	var raw string
	if len(fin.AffectedTargets) > 0 {
		parts := make([]string, len(fin.AffectedTargets))
		for i, ref := range fin.AffectedTargets {
			parts[i] = string(ref)
		}
		raw = fmt.Sprintf(
			"auto-resolved: %s positively complete_reconciled for %s..%s as of %s",
			strings.Join(parts, ", "),
			period.From,
			period.Through,
			asOf,
		)
	} else {
		raw = fmt.Sprintf(
			"auto-resolved: domain %s positively complete_reconciled for %s..%s as of %s",
			fin.Domain,
			period.From,
			period.Through,
			asOf,
		)
	}
	return strings.TrimSpace(truncateUTF8Bytes(raw, FinancialExceptionMaxResolvedReasonBytes))
}

func financialExceptionDetailEqual(a, b FinancialExceptionDetail) bool {
	if a.Category != b.Category ||
		a.Domain != b.Domain ||
		a.Severity != b.Severity ||
		a.CloseBlocking != b.CloseBlocking ||
		a.Period != b.Period ||
		a.EvidenceSummary != b.EvidenceSummary ||
		a.SourceRule != b.SourceRule ||
		a.AutoResolved != b.AutoResolved ||
		a.ResolvedReason != b.ResolvedReason {
		return false
	}
	if (a.FinancialImpact == nil) != (b.FinancialImpact == nil) {
		return false
	}
	if a.FinancialImpact != nil && a.FinancialImpact.Cents() != b.FinancialImpact.Cents() {
		return false
	}
	return slices.Equal(a.AffectedTargets, b.AffectedTargets)
}
