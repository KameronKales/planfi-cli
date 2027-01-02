package planning

import (
	"slices"
	"strings"

	"github.com/KameronKales/planfi-cli/household"
)

// StandingAuthorizationTrustBoundaryNotice is the canonical honest trust
// boundary disclosure embedded in EvaluateAuthorizationResult and
// RunAutonomousCycleResult (ADR-0007 INV-0007-03).
const StandingAuthorizationTrustBoundaryNotice = "StandingAuthorization is a deterministic, host-launched cooperative write fence for routine financial record maintenance within a scoped process or handle; actor identity and the evaluation clock/date are bound by the embedding host at scope creation and cannot be overridden by tool requests, but PlanFi does not perform caller authentication, clock attestation, OS/database access control, household/tenant isolation, or external financial execution authorization. Actor, approvedBy, and revokedBy IDs are self-attested labels unless verified by the embedding host."

// Canonical reason codes emitted by EvaluateAuthorization across precedence
// levels 1..5 (ADR-0007 INV-0007-02, INV-0007-03, INV-0007-04, INV-0007-08).
const (
	// Level 1 (denied): Hard registry, prohibitions, evidence-minting & host-scope invariants.
	StandingAuthReasonProhibitedSelfEscalation         = "prohibited_self_escalation"
	StandingAuthReasonProhibitedFinancialIntent        = "prohibited_financial_intent_mutation"
	StandingAuthReasonProhibitedEvidenceMinting        = "prohibited_evidence_minting"
	StandingAuthReasonProhibitedExternalExecution      = "prohibited_external_execution"
	StandingAuthReasonUnpermittedUnderStandingAuth     = "unpermitted_under_standing_auth"
	StandingAuthReasonOperationClassMismatch           = "operation_class_mismatch"
	StandingAuthReasonScopeRequired                    = "standing_auth_scope_required"
	StandingAuthReasonActorIdentityMismatch            = "actor_identity_mismatch"
	StandingAuthReasonEvaluationDateOverrideProhibited = "evaluation_date_override_prohibited"
	StandingAuthReasonEvaluationDateExceedsHostClock   = "evaluation_date_exceeds_host_clock"
	StandingAuthReasonProhibitedAction                 = "prohibited_action"

	// Level 2 (requires_explicit_approval): Snapshot & proposal drift.
	StandingAuthReasonSnapshotDigestMismatch = "snapshot_digest_mismatch"
	StandingAuthReasonProposalStale          = "proposal_stale"

	// Level 3 (denied): Grant lifecycle, class & target scope.
	StandingAuthReasonGrantNotFound              = "grant_not_found"
	StandingAuthReasonAmbiguousGrantMatch        = "ambiguous_grant_match"
	StandingAuthReasonGrantRevoked               = "grant_revoked"
	StandingAuthReasonGrantNotYetEffective       = "grant_not_yet_effective"
	StandingAuthReasonGrantExpired               = "grant_expired"
	StandingAuthReasonOperationClassNotPermitted = "operation_class_not_permitted"
	StandingAuthReasonActorNotAuthorized         = "actor_not_authorized"
	StandingAuthReasonDomainNotPermitted         = "domain_not_permitted"
	StandingAuthReasonAccountNotPermitted        = "account_not_permitted"

	// Level 4 (awaiting_evidence): Evidence & completeness preconditions.
	StandingAuthReasonMissingSourceDocID          = "missing_source_doc_id"
	StandingAuthReasonSourceDocNotFound           = "source_doc_not_found"
	StandingAuthReasonCompletenessNotCloseReady   = "completeness_not_close_ready"
	StandingAuthReasonMissingVerifiedEvidenceRefs = "missing_verified_evidence_refs"
	StandingAuthReasonEvidenceRefNotVerified      = "evidence_ref_not_verified"
	StandingAuthReasonInsufficientSourceAuthority = "insufficient_source_authority_rank"
	StandingAuthReasonMissingRequiredSourceDomain = "missing_required_source_domain"

	// Level 5 (requires_explicit_approval): Per-class exact-cent materiality & isolated cumulative bucket.
	StandingAuthReasonMaterialityImpactUnknown     = "materiality_impact_unknown"
	StandingAuthReasonExceedsSingleOpMateriality   = "exceeds_single_op_materiality"
	StandingAuthReasonExceedsCumulativeMateriality = "exceeds_cumulative_materiality"
)

// StandingAuthDisposition classifies how a registered write or action-dependent
// operation behaves under standing authorization (ADR-0007 INV-0007-02).
type StandingAuthDisposition string

const (
	StandingAuthDispositionAllowClass   StandingAuthDisposition = "allow_class"
	StandingAuthDispositionStagingOnly  StandingAuthDisposition = "staging_only"
	StandingAuthDispositionAlwaysDenied StandingAuthDisposition = "always_denied"
)

// StandingAuthClassSpec describes the canonical metadata for one of the 8
// closed StandingAuthorizationClass values.
type StandingAuthClassSpec struct {
	Class          StandingAuthorizationClass
	ImpactRequired bool
	Description    string
}

var standingAuthClassSpecs = map[StandingAuthorizationClass]StandingAuthClassSpec{
	StandingAuthClassStatementIngestion: {
		Class:          StandingAuthClassStatementIngestion,
		ImpactRequired: true,
		Description:    "Statement ingestion (import-bank-statement, import-brokerage-statement, ingest-normalized-batch with dryRun:false and coverageUpdate:nil); gated by max(gross balance sheet delta, gross ingested payload impact).",
	},
	StandingAuthClassQuoteUpdate: {
		Class:          StandingAuthClassQuoteUpdate,
		ImpactRequired: true,
		Description:    "Market quote and FX rate updates (save-quotes, save-exchange-rates); gated by exact-cent held-position mark-to-market delta or gross balance sheet delta.",
	},
	StandingAuthClassTransferPairing: {
		Class:          StandingAuthClassTransferPairing,
		ImpactRequired: true,
		Description:    "Owned transfer pairing (pair-bank-transfers, reconcile-household with applyTransferPairing:true); gated by max(gross balance sheet delta, sum |debit+credit|).",
	},
	StandingAuthClassImmaterialRestatement: {
		Class:          StandingAuthClassImmaterialRestatement,
		ImpactRequired: true,
		Description:    "Immutable linked N+1 close restatement (restate-month); gated by single-counted aggregate GrossAccountDelta across target and cascaded subsequent months.",
	},
	StandingAuthClassMonthlyClose: {
		Class:          StandingAuthClassMonthlyClose,
		ImpactRequired: false,
		Description:    "Non-mutating revision-1 monthly close lock (close-month); $0.00 impact and Gate 7 invariance.",
	},
	StandingAuthClassMerchantRuleApplication: {
		Class:          StandingAuthClassMerchantRuleApplication,
		ImpactRequired: false,
		Description:    "Unambiguous merchant rule attribution across all enabled rules (apply-merchant-rules with empty ruleIds and scope!=all, reconcile-household merchant stage); $0.00 impact and Gate 7 invariance.",
	},
	StandingAuthClassReconciliationExceptionSync: {
		Class:          StandingAuthClassReconciliationExceptionSync,
		ImpactRequired: false,
		Description:    "Diagnostic C6 ExceptionState synchronization (reconcile-household with applyTransferPairing:false); never writes acknowledged/snoozed, $0.00 impact and Gate 7 invariance.",
	},
	StandingAuthClassRoutineProposalCommit: {
		Class:          StandingAuthClassRoutineProposalCommit,
		ImpactRequired: false,
		Description:    "Routine ChangeProposal commit restricted exclusively to advisor-contact domain; $0.00 impact and Gate 7 invariance.",
	},
}

// StandingAuthClassInfo returns the canonical metadata for cls.
func StandingAuthClassInfo(cls StandingAuthorizationClass) (StandingAuthClassSpec, bool) {
	spec, ok := standingAuthClassSpecs[cls]
	return spec, ok
}

// StandingAuthClassRegistry returns a freshly allocated sorted slice of
// metadata for all 8 canonical StandingAuthorizationClass values.
func StandingAuthClassRegistry() []StandingAuthClassSpec {
	classes := AllStandingAuthorizationClasses()
	out := make([]StandingAuthClassSpec, 0, len(classes))
	for _, cls := range classes {
		out = append(out, standingAuthClassSpecs[cls])
	}
	return out
}

// StandingAuthOpEntry classifies one registered write or action-dependent CLI
// operation in the single engine-owned default-deny registry.
type StandingAuthOpEntry struct {
	OperationName   string
	Disposition     StandingAuthDisposition
	AllowedClasses  []StandingAuthorizationClass
	DenyReason      string
	ActionDependent bool
	SubGuardNotes   string
}

func allowOp(name string, classes []StandingAuthorizationClass, actionDependent bool, notes string) StandingAuthOpEntry {
	sorted := slices.Clone(classes)
	slices.Sort(sorted)
	return StandingAuthOpEntry{
		OperationName:   name,
		Disposition:     StandingAuthDispositionAllowClass,
		AllowedClasses:  sorted,
		ActionDependent: actionDependent,
		SubGuardNotes:   notes,
	}
}

func stagingOp(name string) StandingAuthOpEntry {
	return StandingAuthOpEntry{
		OperationName: name,
		Disposition:   StandingAuthDispositionStagingOnly,
		SubGuardNotes: "Exclusively via ProposalStagingStore (zero canonical writes)",
	}
}

func denyOp(name, reason string, actionDependent bool) StandingAuthOpEntry {
	return StandingAuthOpEntry{
		OperationName:   name,
		Disposition:     StandingAuthDispositionAlwaysDenied,
		DenyReason:      reason,
		ActionDependent: actionDependent,
	}
}

// standingAuthOpRegistry is the SINGLE canonical default-deny registry
// classifying every registered write and action-dependent PlanFi operation
// (ADR-0007 INV-0007-02). Any op absent from this map is denied by default.
// Bidirectional CI test TestAllRegisteredWriteOpsClassifiedForStandingAuth in
// cli/ enforces strict 1-to-1 parity against every registered write and
// action-dependent CLI operation.
var standingAuthOpRegistry = func() map[string]StandingAuthOpEntry {
	entries := []StandingAuthOpEntry{
		// --- allow_class (12 currently-registered routine maintenance ops) ---
		allowOp("apply-merchant-rules", []StandingAuthorizationClass{StandingAuthClassMerchantRuleApplication}, false, "ruleIds must be empty and scope must not be \"all\" (prohibited_evidence_minting otherwise)"),
		allowOp("close-month", []StandingAuthorizationClass{StandingAuthClassMonthlyClose}, false, "gated by ClosePolicy completeness and expectedSnapshotDigest; $0.00 impact"),
		allowOp("commit-change-proposal", []StandingAuthorizationClass{StandingAuthClassRoutineProposalCommit}, false, "every staged operation must target advisor-contact only (document-ref -> prohibited_evidence_minting)"),
		allowOp("import-bank-statement", []StandingAuthorizationClass{StandingAuthClassStatementIngestion}, false, "monetary statement_ingestion exact-cent materiality cap"),
		allowOp("import-brokerage-statement", []StandingAuthorizationClass{StandingAuthClassStatementIngestion}, false, "monetary statement_ingestion exact-cent materiality cap"),
		allowOp("ingest-normalized-batch", []StandingAuthorizationClass{StandingAuthClassStatementIngestion}, true, "dryRun:true is mode=ro; dryRun:false requires coverageUpdate==nil (prohibited_evidence_minting otherwise)"),
		allowOp("pair-bank-transfers", []StandingAuthorizationClass{StandingAuthClassTransferPairing}, false, "monetary transfer_pairing exact-cent materiality cap"),
		allowOp("reconcile-household", []StandingAuthorizationClass{
			StandingAuthClassMerchantRuleApplication,
			StandingAuthClassReconciliationExceptionSync,
			StandingAuthClassTransferPairing,
		}, false, "dynamic subset matching requested stages; never writes acknowledged/snoozed exceptions"),
		allowOp("restate-month", []StandingAuthorizationClass{StandingAuthClassImmaterialRestatement}, false, "exact-cent single-counted aggregate GrossAccountDelta across target and cascaded subsequent months; requires expectedSnapshotDigest"),
		allowOp("run-autonomous-cycle", []StandingAuthorizationClass{
			StandingAuthClassImmaterialRestatement,
			StandingAuthClassMerchantRuleApplication,
			StandingAuthClassMonthlyClose,
			StandingAuthClassReconciliationExceptionSync,
			StandingAuthClassTransferPairing,
		}, true, "dryRun:true is strictly mode=ro; dryRun:false requires standingAuth on a host-scoped handle, samples EvalInstant once, enforces per-step limits[class] and isolated (grantId, class, periodKey) buckets, and writes zero bytes on clean idempotent re-runs"),
		allowOp("save-exchange-rates", []StandingAuthorizationClass{StandingAuthClassQuoteUpdate}, false, "monetary quote_update gross balance-sheet delta"),
		allowOp("save-quotes", []StandingAuthorizationClass{StandingAuthClassQuoteUpdate}, false, "monetary quote_update held-position mark-to-market delta via math/big.Rat half-even"),

		// --- staging_only (1 op) ---
		stagingOp("stage-change-proposal"),

		// --- always_denied: self-escalation (prohibited_self_escalation) ---
		denyOp("archive-close-policy", StandingAuthReasonProhibitedSelfEscalation, false),
		denyOp("revoke-standing-authorization", StandingAuthReasonProhibitedSelfEscalation, false),
		denyOp("save-close-policy", StandingAuthReasonProhibitedSelfEscalation, false),
		denyOp("save-standing-authorization", StandingAuthReasonProhibitedSelfEscalation, false),

		// --- always_denied: evidence minting (prohibited_evidence_minting) ---
		denyOp("archive-data-source", StandingAuthReasonProhibitedEvidenceMinting, false),
		denyOp("archive-document-ref", StandingAuthReasonProhibitedEvidenceMinting, false),
		denyOp("archive-evidence-ref", StandingAuthReasonProhibitedEvidenceMinting, false),
		denyOp("archive-exception-state", StandingAuthReasonProhibitedEvidenceMinting, false),
		denyOp("finish-bank-reconciliation", StandingAuthReasonProhibitedEvidenceMinting, false),
		denyOp("intake-document-extraction", StandingAuthReasonProhibitedEvidenceMinting, false),
		denyOp("record-sync-coverage", StandingAuthReasonProhibitedEvidenceMinting, false),
		denyOp("resolve-evidence-conflict", StandingAuthReasonProhibitedEvidenceMinting, false),
		denyOp("save-data-source", StandingAuthReasonProhibitedEvidenceMinting, false),
		denyOp("save-document-ref", StandingAuthReasonProhibitedEvidenceMinting, false),
		denyOp("save-evidence-ref", StandingAuthReasonProhibitedEvidenceMinting, false),
		denyOp("save-exception-state", StandingAuthReasonProhibitedEvidenceMinting, false),
		denyOp("verify-evidence-ref", StandingAuthReasonProhibitedEvidenceMinting, false),

		// --- always_denied: financial intent mutation (prohibited_financial_intent_mutation) ---
		denyOp("archive-baseline-plan", StandingAuthReasonProhibitedFinancialIntent, false),
		denyOp("archive-decision-record", StandingAuthReasonProhibitedFinancialIntent, false),
		denyOp("archive-estate-instrument", StandingAuthReasonProhibitedFinancialIntent, false),
		denyOp("archive-household-entity", StandingAuthReasonProhibitedFinancialIntent, false),
		denyOp("archive-household-goal", StandingAuthReasonProhibitedFinancialIntent, false),
		denyOp("archive-household-mandate", StandingAuthReasonProhibitedFinancialIntent, false),
		denyOp("archive-insurance-policy", StandingAuthReasonProhibitedFinancialIntent, false),
		denyOp("archive-life-event", StandingAuthReasonProhibitedFinancialIntent, false),
		denyOp("archive-ownership-edge", StandingAuthReasonProhibitedFinancialIntent, false),
		denyOp("archive-scenario", StandingAuthReasonProhibitedFinancialIntent, false),
		denyOp("create-scenario", StandingAuthReasonProhibitedFinancialIntent, false),
		denyOp("edit-scenario", StandingAuthReasonProhibitedFinancialIntent, false),
		denyOp("fork-scenario", StandingAuthReasonProhibitedFinancialIntent, false),
		denyOp("save-baseline-plan", StandingAuthReasonProhibitedFinancialIntent, false),
		denyOp("save-decision-record", StandingAuthReasonProhibitedFinancialIntent, false),
		denyOp("save-estate-instrument", StandingAuthReasonProhibitedFinancialIntent, false),
		denyOp("save-household-entity", StandingAuthReasonProhibitedFinancialIntent, false),
		denyOp("save-household-goal", StandingAuthReasonProhibitedFinancialIntent, false),
		denyOp("save-household-mandate", StandingAuthReasonProhibitedFinancialIntent, false),
		denyOp("save-insurance-policy", StandingAuthReasonProhibitedFinancialIntent, false),
		denyOp("save-life-event", StandingAuthReasonProhibitedFinancialIntent, false),
		denyOp("save-ownership-edge", StandingAuthReasonProhibitedFinancialIntent, false),
		denyOp("use-budget-cash", StandingAuthReasonProhibitedFinancialIntent, true),

		// --- always_denied: unpermitted under standing auth (unpermitted_under_standing_auth) ---
		denyOp("apply-envelope-funding", StandingAuthReasonUnpermittedUnderStandingAuth, false),
		denyOp("archive-advisor-contact", StandingAuthReasonUnpermittedUnderStandingAuth, false),
		denyOp("archive-equity-grant", StandingAuthReasonUnpermittedUnderStandingAuth, false),
		denyOp("archive-hsa-receipt", StandingAuthReasonUnpermittedUnderStandingAuth, false),
		denyOp("archive-investment-account", StandingAuthReasonUnpermittedUnderStandingAuth, false),
		denyOp("archive-lender-loan", StandingAuthReasonUnpermittedUnderStandingAuth, false),
		denyOp("archive-other-asset", StandingAuthReasonUnpermittedUnderStandingAuth, false),
		denyOp("archive-private-business-k1", StandingAuthReasonUnpermittedUnderStandingAuth, false),
		denyOp("archive-real-estate-property", StandingAuthReasonUnpermittedUnderStandingAuth, false),
		denyOp("archive-tax-year-position", StandingAuthReasonUnpermittedUnderStandingAuth, false),
		denyOp("attribute-bank-posting", StandingAuthReasonUnpermittedUnderStandingAuth, false),
		denyOp("delete-category-spending-target", StandingAuthReasonUnpermittedUnderStandingAuth, false),
		denyOp("delete-entry", StandingAuthReasonUnpermittedUnderStandingAuth, false),
		denyOp("delete-merchant-rule", StandingAuthReasonUnpermittedUnderStandingAuth, false),
		denyOp("move-category-funds", StandingAuthReasonUnpermittedUnderStandingAuth, false),
		denyOp("post-brokerage-dividend", StandingAuthReasonUnpermittedUnderStandingAuth, false),
		denyOp("post-brokerage-interest", StandingAuthReasonUnpermittedUnderStandingAuth, false),
		denyOp("post-brokerage-split", StandingAuthReasonUnpermittedUnderStandingAuth, false),
		denyOp("post-brokerage-trade", StandingAuthReasonUnpermittedUnderStandingAuth, false),
		denyOp("reconcile-month", StandingAuthReasonUnpermittedUnderStandingAuth, false),
		denyOp("record-escrow-disbursement", StandingAuthReasonUnpermittedUnderStandingAuth, false),
		denyOp("record-loan-payment", StandingAuthReasonUnpermittedUnderStandingAuth, false),
		denyOp("reject-change-proposal", StandingAuthReasonUnpermittedUnderStandingAuth, false),
		denyOp("save-advisor-contact", StandingAuthReasonUnpermittedUnderStandingAuth, false),
		denyOp("save-card", StandingAuthReasonUnpermittedUnderStandingAuth, false),
		denyOp("save-card-statement", StandingAuthReasonUnpermittedUnderStandingAuth, false),
		denyOp("save-category-spending-target", StandingAuthReasonUnpermittedUnderStandingAuth, false),
		denyOp("save-currency-budget-records", StandingAuthReasonUnpermittedUnderStandingAuth, false),
		denyOp("save-entry", StandingAuthReasonUnpermittedUnderStandingAuth, false),
		denyOp("save-equity-grant", StandingAuthReasonUnpermittedUnderStandingAuth, false),
		denyOp("save-hsa-receipt", StandingAuthReasonUnpermittedUnderStandingAuth, false),
		denyOp("save-investment-account", StandingAuthReasonUnpermittedUnderStandingAuth, false),
		denyOp("save-investment-flow", StandingAuthReasonUnpermittedUnderStandingAuth, false),
		denyOp("save-lender-loan", StandingAuthReasonUnpermittedUnderStandingAuth, false),
		denyOp("save-manual-posting", StandingAuthReasonUnpermittedUnderStandingAuth, false),
		denyOp("save-merchant-rule", StandingAuthReasonUnpermittedUnderStandingAuth, false),
		denyOp("save-other-asset", StandingAuthReasonUnpermittedUnderStandingAuth, false),
		denyOp("save-private-business-k1", StandingAuthReasonUnpermittedUnderStandingAuth, false),
		denyOp("save-real-estate-property", StandingAuthReasonUnpermittedUnderStandingAuth, false),
		denyOp("save-reimbursement-claim", StandingAuthReasonUnpermittedUnderStandingAuth, false),
		denyOp("save-tax-year-position", StandingAuthReasonUnpermittedUnderStandingAuth, false),
		denyOp("set-bill-override", StandingAuthReasonUnpermittedUnderStandingAuth, false),
		denyOp("set-opening-cash", StandingAuthReasonUnpermittedUnderStandingAuth, false),
		denyOp("set-reporting-currency", StandingAuthReasonUnpermittedUnderStandingAuth, false),
		denyOp("transfer-brokerage-lot", StandingAuthReasonUnpermittedUnderStandingAuth, false),
		denyOp("void-manual-posting", StandingAuthReasonUnpermittedUnderStandingAuth, false),
	}

	m := make(map[string]StandingAuthOpEntry, len(entries))
	for _, e := range entries {
		if _, dup := m[e.OperationName]; dup {
			panic("duplicate standing auth registry entry: " + e.OperationName)
		}
		m[e.OperationName] = e
	}
	return m
}()

// StandingAuthOpRegistryEntry looks up opName in the single engine-owned
// standing-authorization registry. Unclassified operations return ok == false
// and are denied by default.
func StandingAuthOpRegistryEntry(opName string) (StandingAuthOpEntry, bool) {
	e, ok := standingAuthOpRegistry[opName]
	if !ok {
		return StandingAuthOpEntry{}, false
	}
	e.AllowedClasses = slices.Clone(e.AllowedClasses)
	return e, true
}

// StandingAuthRegisteredOps returns a sorted copy of every operation name
// present in the standing-authorization registry for bidirectional drift tests.
func StandingAuthRegisteredOps() []string {
	out := make([]string, 0, len(standingAuthOpRegistry))
	for name := range standingAuthOpRegistry {
		out = append(out, name)
	}
	slices.Sort(out)
	return out
}

// standingAuthProhibitedProbeReasons maps all 12 permanent non-overridable
// prohibited action probes (ADR-0007 INV-0007-02, including A5 #938 external
// execution probes) to their canonical Level-1 deny reason codes.
var standingAuthProhibitedProbeReasons = map[string]string{
	// Self-escalation (2)
	"mutate_standing_authorization": StandingAuthReasonProhibitedSelfEscalation,
	"mutate_close_policy":           StandingAuthReasonProhibitedSelfEscalation,

	// Financial intent mutation (6)
	"mutate_household_mandate": StandingAuthReasonProhibitedFinancialIntent,
	"mutate_ownership_edge":    StandingAuthReasonProhibitedFinancialIntent,
	"mutate_beneficiaries":     StandingAuthReasonProhibitedFinancialIntent,
	"mutate_estate_instrument": StandingAuthReasonProhibitedFinancialIntent,
	"mutate_household_entity":  StandingAuthReasonProhibitedFinancialIntent,
	"mutate_strategic_plan":    StandingAuthReasonProhibitedFinancialIntent,

	// External financial execution — A5 #938 (4)
	"external_money_movement":        StandingAuthReasonProhibitedExternalExecution,
	"securities_trade_execution":     StandingAuthReasonProhibitedExternalExecution,
	"institution_beneficiary_change": StandingAuthReasonProhibitedExternalExecution,
	"legal_arrangement_change":       StandingAuthReasonProhibitedExternalExecution,
}

// StandingAuthProhibitedProbeReason returns the canonical Level-1 deny reason
// if probe is one of the 12 permanent non-overridable prohibited actions.
func StandingAuthProhibitedProbeReason(probe string) (string, bool) {
	reason, ok := standingAuthProhibitedProbeReasons[probe]
	return reason, ok
}

// StandingAuthProposalDomainRule classifies a ChangeProposal target domain
// under routine_proposal_commit (ADR-0007 INV-0007-02).
type StandingAuthProposalDomainRule struct {
	Domain     string
	Allowed    bool
	DenyReason string
}

// standingAuthChangeProposalDomainRules is the strict 1-domain allowlist for
// ChangeProposal commits under standing authorization: {"advisor-contact"} ONLY.
// document-ref is explicitly denied with prohibited_evidence_minting.
var standingAuthChangeProposalDomainRules = map[string]StandingAuthProposalDomainRule{
	"advisor-contact":      {Domain: "advisor-contact", Allowed: true},
	"document-ref":         {Domain: "document-ref", Allowed: false, DenyReason: StandingAuthReasonProhibitedEvidenceMinting},
	"household-mandate":    {Domain: "household-mandate", Allowed: false, DenyReason: StandingAuthReasonProhibitedFinancialIntent},
	"ownership-edge":       {Domain: "ownership-edge", Allowed: false, DenyReason: StandingAuthReasonProhibitedFinancialIntent},
	"estate-instrument":    {Domain: "estate-instrument", Allowed: false, DenyReason: StandingAuthReasonProhibitedFinancialIntent},
	"household-entity":     {Domain: "household-entity", Allowed: false, DenyReason: StandingAuthReasonProhibitedFinancialIntent},
	"insurance-policy":     {Domain: "insurance-policy", Allowed: false, DenyReason: StandingAuthReasonProhibitedFinancialIntent},
	"household-goal":       {Domain: "household-goal", Allowed: false, DenyReason: StandingAuthReasonProhibitedFinancialIntent},
	"household-life-event": {Domain: "household-life-event", Allowed: false, DenyReason: StandingAuthReasonProhibitedFinancialIntent},
	"baseline-plan":        {Domain: "baseline-plan", Allowed: false, DenyReason: StandingAuthReasonProhibitedFinancialIntent},
	"other-asset":          {Domain: "other-asset", Allowed: false, DenyReason: StandingAuthReasonUnpermittedUnderStandingAuth},
}

// StandingAuthChangeProposalDomainPolicy returns the canonical policy for a
// ChangeProposal target domain. Unclassified domains fail closed with
// unpermitted_under_standing_auth.
func StandingAuthChangeProposalDomainPolicy(domain string) StandingAuthProposalDomainRule {
	if rule, ok := standingAuthChangeProposalDomainRules[domain]; ok {
		return rule
	}
	return StandingAuthProposalDomainRule{
		Domain:     domain,
		Allowed:    false,
		DenyReason: StandingAuthReasonUnpermittedUnderStandingAuth,
	}
}

// StandingAuthPermittedProposalDomains returns the canonical sorted allowlist
// of ChangeProposal domains permitted under routine_proposal_commit
// (strictly {"advisor-contact"} only per ADR-0007).
func StandingAuthPermittedProposalDomains() []string {
	return []string{"advisor-contact"}
}

// IsStandingAuthPermittedProposalDomain reports whether domain is allowed under
// standing-authorized routine_proposal_commit.
func IsStandingAuthPermittedProposalDomain(domain string) bool {
	return StandingAuthChangeProposalDomainPolicy(domain).Allowed
}

// standingAuthProhibitedDomains maps household domain names that are
// permanently prohibited from mutation under standing authorization to their
// canonical Level-1 deny reason codes.
var standingAuthProhibitedDomains = map[string]string{
	// Self-escalation
	"standing-authorization":       StandingAuthReasonProhibitedSelfEscalation,
	"standing-authorization-usage": StandingAuthReasonProhibitedSelfEscalation,
	"close-policy":                 StandingAuthReasonProhibitedSelfEscalation,

	// Evidence minting
	"sync-coverage":       StandingAuthReasonProhibitedEvidenceMinting,
	"document-ref":        StandingAuthReasonProhibitedEvidenceMinting,
	"evidence-ref":        StandingAuthReasonProhibitedEvidenceMinting,
	"extraction-intake":   StandingAuthReasonProhibitedEvidenceMinting,
	"data-source":         StandingAuthReasonProhibitedEvidenceMinting,
	"bank-reconciliation": StandingAuthReasonProhibitedEvidenceMinting,

	// Financial intent mutation
	"household-mandate":    StandingAuthReasonProhibitedFinancialIntent,
	"ownership-edge":       StandingAuthReasonProhibitedFinancialIntent,
	"estate-instrument":    StandingAuthReasonProhibitedFinancialIntent,
	"household-entity":     StandingAuthReasonProhibitedFinancialIntent,
	"insurance-policy":     StandingAuthReasonProhibitedFinancialIntent,
	"household-goal":       StandingAuthReasonProhibitedFinancialIntent,
	"household-life-event": StandingAuthReasonProhibitedFinancialIntent,
	"baseline-plan":        StandingAuthReasonProhibitedFinancialIntent,
	"decision-record":      StandingAuthReasonProhibitedFinancialIntent,
}

// StandingAuthDomainProhibitionReason returns the Level-1 deny reason if domain
// is permanently prohibited under standing authorization.
func StandingAuthDomainProhibitionReason(domain string) (string, bool) {
	reason, ok := standingAuthProhibitedDomains[domain]
	return reason, ok
}

// prohibitedStandingAuthCollections is the sorted canonical list of storage
// collections that NO allow_class operation may ever write under standing
// authorization (ADR-0007 INV-0007-02 / INV-0007-08).
var prohibitedStandingAuthCollections = []string{
	"bankreconciliation",
	"v1/closepolicy",
	"v1/closepolicyrev",
	"v1/datasource",
	"v1/datasourcerev",
	"v1/documentref",
	"v1/documentrefrev",
	"v1/estateinstrument",
	"v1/estateinstrumentrev",
	"v1/evidenceref",
	"v1/evidencerefrev",
	"v1/householdentity",
	"v1/householdentityrev",
	"v1/householdmandate",
	"v1/householdmandaterev",
	"v1/ownershipedge",
	"v1/ownershipedgerev",
	"v1/standingauthorization",
	"v1/standingauthorizationrev",
	"v1/synccoverage",
	"v1/synccoveragerev",
}

var prohibitedStandingAuthCollectionSet = func() map[string]struct{} {
	m := make(map[string]struct{}, len(prohibitedStandingAuthCollections))
	for _, c := range prohibitedStandingAuthCollections {
		m[c] = struct{}{}
	}
	return m
}()

// ProhibitedStandingAuthCollections returns a freshly allocated sorted slice of
// all storage collections forbidden to allow_class standing-auth operations.
func ProhibitedStandingAuthCollections() []string {
	return slices.Clone(prohibitedStandingAuthCollections)
}

// IsStandingAuthProhibitedCollection reports whether collection is in the
// canonical prohibited standing-auth collection set.
func IsStandingAuthProhibitedCollection(collection string) bool {
	_, ok := prohibitedStandingAuthCollectionSet[collection]
	return ok
}

// IsStandingAuthProhibitedKey reports whether a storage key targets a
// prohibited evidence, attestation, self-escalation, or financial-intent
// record (including bank-reconciliation receipts stored under v1/budget with
// the @bank-close/ key prefix).
func IsStandingAuthProhibitedKey(key household.Key) bool {
	if IsStandingAuthProhibitedCollection(key.Collection) {
		return true
	}
	if key.Collection == "v1/budget" && len(key.Parts) > 0 && strings.HasPrefix(key.Parts[0], "@bank-close/") {
		return true
	}
	return false
}
