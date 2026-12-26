package factorycontrol

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Canonical schema identifiers, domain prefixes, and default policy values for
// work-item-retry/v1 and retry-golden-corpus/v1 (ADR-0004).
const (
	WorkItemRetrySchemaV1            = "work-item-retry/v1"
	RetryGoldenCorpusSchemaV1        = "retry-golden-corpus/v1"
	WorkItemFailureFingerprintDomain = "work-item-failure-fp/v1"

	DefaultWorkItemRetryPolicyVersion        = "work-item-retry-v1"
	DefaultMaxUnproductiveAttempts           = 3
	DefaultDiagnoseAfterAttempt              = 2
	DefaultRetryCooldownSeconds              = 300
	DefaultDiagnoseCooldownSeconds           = 600
	DefaultMaxWIPCheckpointExtensions        = 2
	DefaultMaxConsecutiveExemptAttempts      = 4
	DefaultMaxTotalExemptAttemptsPerEpoch    = 8
	DefaultExemptBoundAction                 = ExemptBoundActionHoldUntilSignal
	DefaultExemptCooldownBackoffMultiplier   = 2
	MinExemptCooldownBackoffMultiplier       = 1
	MaxExemptCooldownBackoffMultiplier       = 4
	DefaultMaxExemptCooldownSeconds          = 3600
	DefaultQuarantineIncidentCooldownSeconds = 3600
	DefaultQuarantineIncidentPriority        = "priority:p1"
)

// Orthogonal execution-level failure_subcode vocabulary (ADR-0004).
// Every failure still uses the canonical ADR-0001 failure_class checked by
// IsValidFailureClass; failure_subcode provides orthogonal execution detail
// without introducing a parallel failure taxonomy.
const (
	FailureSubcodeNone = ""

	// Default parent class: infra_or_quota_transient.
	FailureSubcodeQuota429          = "quota_429"
	FailureSubcodeAuthError         = "auth_error"
	FailureSubcodeDependencyBlocked = "dependency_blocked"
	FailureSubcodeInfraTransient    = "infra_transient"

	// Default parent class: implementation_defect.
	FailureSubcodeHardExitMissingSummary = "hard_exit_missing_summary"
	FailureSubcodeTimeoutCheckpointed    = "timeout_checkpointed"
	FailureSubcodeNoProgress             = "no_progress"
	FailureSubcodeOOM137                 = "oom_137"
	FailureSubcodeConfigError            = "config_error"

	// Default parent class: ci_or_test_defect.
	FailureSubcodeCIOrTestFailure = "ci_or_test_failure"

	// Default parent class: product_or_financial_ambiguity.
	FailureSubcodeFinancialOrSpecAmbiguity = "financial_or_spec_ambiguity"

	// Default parent class: security_or_irreversible_gate.
	FailureSubcodeSecurityOrReviewWaiverAttempt = "security_or_review_waiver_attempt"
)

// Policy-configured actions when a budget-exempt failure stream hits its
// consecutive or per-epoch cap.
const (
	ExemptBoundActionHoldUntilSignal    = "hold_until_signal"
	ExemptBoundActionEscalateNeedsHuman = "escalate_needs_human"
	ExemptBoundActionQuarantineWorkItem = "quarantine_work_item"
)

// Next-action vocabulary emitted by work-item-retry/v1 decisions.
const (
	WorkItemActionDispatchNormal      = "dispatch_normal"
	WorkItemActionRetryWithContext    = "retry_with_context"
	WorkItemActionDiagnoseAndAdapt    = "diagnose_and_adapt"
	WorkItemActionRetryExemptCooldown = "retry_exempt_cooldown"
	WorkItemActionHoldUntilSignal     = "hold_until_signal"
	WorkItemActionQuarantineWorkItem  = "quarantine_work_item"
	WorkItemActionEscalateNeedsHuman  = "escalate_needs_human"
	WorkItemActionHoldIncomplete      = "hold_incomplete"
)

// Progress classifications for budget-consuming executions and WIP checkpoints.
const (
	ProgressClassificationSuccess                      = "success"
	ProgressClassificationExemptAttempt                = "exempt_attempt"
	ProgressClassificationWIPCheckpointExtension       = "wip_checkpoint_extension"
	ProgressClassificationUnproductiveRepeatedWIPSHA   = "unproductive_repeated_wip_sha"
	ProgressClassificationWIPCheckpointExtensionsSpent = "wip_checkpoint_extensions_exhausted"
	ProgressClassificationUnproductiveNoWIP            = "unproductive_no_wip"
)

// Hold reasons for budget-exempt bound transitions.
const (
	HoldReasonExemptConsecutiveLimitReached = "exempt_consecutive_limit_reached"
	HoldReasonExemptEpochLimitReached       = "exempt_epoch_limit_reached"
)

// Quarantine incident action vocabulary.
const (
	IncidentActionNone                  = "none"
	IncidentActionOpenIncident          = "open_incident"
	IncidentActionReuseExistingIncident = "reuse_existing_incident"
)

// Blocker status and detailed blocker state vocabularies for WorkItemBlockerStatus.
const (
	WorkItemBlockerStatusActive        = "active"
	WorkItemBlockerStatusResolved      = "resolved"
	WorkItemBlockerStatusIndeterminate = "indeterminate"

	WorkItemBlockerStateNone                = "none"
	WorkItemBlockerStateQuarantined         = "quarantined"
	WorkItemBlockerStateHeldExemptExhausted = "held_exempt_exhausted"
	WorkItemBlockerStateEscalatedNeedsHuman = "escalated_needs_human"
	WorkItemBlockerStateFailingRetrying     = "failing_retrying"
)

// ErrInvalidRetryPolicy is returned when a WorkItemRetryPolicy or failure rule
// violates policy_version, threshold, cooldown, canonical taxonomy, exempt-bound,
// or non-P0 quarantine incident priority invariants.
var ErrInvalidRetryPolicy = errors.New("invalid work item retry policy")

var canonicalNonEmptyFailureClasses = []string{
	FailureClassInfraOrQuotaTransient,
	FailureClassImplementationDefect,
	FailureClassCIOrTestDefect,
	FailureClassProductOrFinancialAmbiguity,
	FailureClassSecurityOrIrreversibleGate,
}

// CanonicalNonEmptyFailureClasses returns a copy of all non-empty canonical
// ADR-0001 failure_class identifiers required in WorkItemRetryPolicy.FailureClassRules.
func CanonicalNonEmptyFailureClasses() []string {
	out := make([]string, len(canonicalNonEmptyFailureClasses))
	copy(out, canonicalNonEmptyFailureClasses)
	return out
}

// IsValidFailureSubcode reports whether subcode belongs to the orthogonal
// work-item-retry/v1 failure_subcode vocabulary (including empty when none).
func IsValidFailureSubcode(subcode string) bool {
	if subcode == FailureSubcodeNone {
		return true
	}
	return IsValidNonEmptyFailureSubcode(subcode)
}

// IsValidNonEmptyFailureSubcode reports whether subcode is a canonical
// non-empty work-item-retry/v1 failure_subcode.
func IsValidNonEmptyFailureSubcode(subcode string) bool {
	return DefaultFailureClassForSubcode(subcode) != FailureClassNone
}

// DefaultFailureClassForSubcode returns the default canonical ADR-0001
// failure_class associated with a non-empty failure_subcode, or empty when
// subcode is empty or unrecognized.
func DefaultFailureClassForSubcode(subcode string) string {
	switch subcode {
	case FailureSubcodeQuota429,
		FailureSubcodeAuthError,
		FailureSubcodeDependencyBlocked,
		FailureSubcodeInfraTransient:
		return FailureClassInfraOrQuotaTransient
	case FailureSubcodeHardExitMissingSummary,
		FailureSubcodeTimeoutCheckpointed,
		FailureSubcodeNoProgress,
		FailureSubcodeOOM137,
		FailureSubcodeConfigError:
		return FailureClassImplementationDefect
	case FailureSubcodeCIOrTestFailure:
		return FailureClassCIOrTestDefect
	case FailureSubcodeFinancialOrSpecAmbiguity:
		return FailureClassProductOrFinancialAmbiguity
	case FailureSubcodeSecurityOrReviewWaiverAttempt:
		return FailureClassSecurityOrIrreversibleGate
	default:
		return FailureClassNone
	}
}

// IsValidExemptBoundAction reports whether action is an allowed
// exempt_bound_action value.
func IsValidExemptBoundAction(action string) bool {
	switch action {
	case ExemptBoundActionHoldUntilSignal,
		ExemptBoundActionEscalateNeedsHuman,
		ExemptBoundActionQuarantineWorkItem:
		return true
	default:
		return false
	}
}

// IsValidWorkItemRetryAction reports whether action belongs to the canonical
// work-item-retry/v1 next_action vocabulary.
func IsValidWorkItemRetryAction(action string) bool {
	switch action {
	case WorkItemActionDispatchNormal,
		WorkItemActionRetryWithContext,
		WorkItemActionDiagnoseAndAdapt,
		WorkItemActionRetryExemptCooldown,
		WorkItemActionHoldUntilSignal,
		WorkItemActionQuarantineWorkItem,
		WorkItemActionEscalateNeedsHuman,
		WorkItemActionHoldIncomplete:
		return true
	default:
		return false
	}
}

// IsValidQuarantineIncidentPriority reports whether priority is allowed for an
// auto-opened quarantine incident. "priority:p0" is strictly forbidden so
// quarantine can never trigger the exclusive P0 preemption gate.
func IsValidQuarantineIncidentPriority(priority string) bool {
	switch priority {
	case "", "priority:p1", "priority:p2", "priority:p3":
		return true
	default:
		return false
	}
}

// WorkItemKey is the stable, job-ID-independent identity of a factory work item
// for retry, exempt-hold, and quarantine accounting.
type WorkItemKey struct {
	Repository string `json:"repository"`
	TargetKey  string `json:"target_key"`
	Stage      string `json:"stage"`
}

// NormalizeWorkItemKey trims whitespace and lowercases repository, target_key,
// and stage to produce a canonical WorkItemKey.
func NormalizeWorkItemKey(k WorkItemKey) WorkItemKey {
	return WorkItemKey{
		Repository: strings.ToLower(strings.TrimSpace(k.Repository)),
		TargetKey:  strings.ToLower(strings.TrimSpace(k.TargetKey)),
		Stage:      strings.ToLower(strings.TrimSpace(k.Stage)),
	}
}

// Normalized returns the canonical lowercase form of k.
func (k WorkItemKey) Normalized() WorkItemKey {
	return NormalizeWorkItemKey(k)
}

// Valid reports whether all three components of the normalized WorkItemKey are
// non-empty.
func (k WorkItemKey) Valid() bool {
	n := NormalizeWorkItemKey(k)
	return n.Repository != "" && n.TargetKey != "" && n.Stage != ""
}

// String renders the canonical lowercase key "<repository>:<target_key>:<stage>".
func (k WorkItemKey) String() string {
	n := NormalizeWorkItemKey(k)
	return fmt.Sprintf("%s:%s:%s", n.Repository, n.TargetKey, n.Stage)
}

// BuildQuarantineIncidentDedupeKey constructs the deterministic quarantine
// incident deduplication key "<repo>:<target_key>:<stage>:epoch=<E>:fp=<fp>".
func BuildQuarantineIncidentDedupeKey(key WorkItemKey, epoch int, fingerprint string) string {
	n := NormalizeWorkItemKey(key)
	fp := strings.ToLower(strings.TrimSpace(fingerprint))
	if fp == "" {
		fp = "none"
	}
	return fmt.Sprintf("%s:%s:%s:epoch=%d:fp=%s", n.Repository, n.TargetKey, n.Stage, epoch, fp)
}

// FailureClassRule defines policy behavior for one canonical ADR-0001
// failure_class. Optional exempt-bound fields are valid only when
// ConsumesBudget is false.
type FailureClassRule struct {
	ConsumesBudget               bool   `json:"consumes_budget"`
	CooldownSeconds              int    `json:"cooldown_seconds"`
	ImmediateEscalate            bool   `json:"immediate_escalate"`
	MaxConsecutiveExemptAttempts *int   `json:"max_consecutive_exempt_attempts,omitempty"`
	ExemptBoundAction            string `json:"exempt_bound_action,omitempty"`
}

// FailureSubcodeOverride overlays optional per-subcode fields onto a canonical
// failure_class rule. Pointer fields distinguish omitted (inherit from class)
// from explicit false/zero overrides.
type FailureSubcodeOverride struct {
	ConsumesBudget               *bool  `json:"consumes_budget,omitempty"`
	CooldownSeconds              *int   `json:"cooldown_seconds,omitempty"`
	ImmediateEscalate            *bool  `json:"immediate_escalate,omitempty"`
	MaxConsecutiveExemptAttempts *int   `json:"max_consecutive_exempt_attempts,omitempty"`
	ExemptBoundAction            string `json:"exempt_bound_action,omitempty"`
}

// ResolvedFailureRule is the effective rule computed by ResolveFailureRule for
// a (failure_class, failure_subcode) pair. When ConsumesBudget is true,
// exempt-bound fields are never inherited and remain zero.
type ResolvedFailureRule struct {
	FailureClass                 string `json:"failure_class"`
	FailureSubcode               string `json:"failure_subcode,omitempty"`
	ConsumesBudget               bool   `json:"consumes_budget"`
	CooldownSeconds              int    `json:"cooldown_seconds"`
	ImmediateEscalate            bool   `json:"immediate_escalate"`
	MaxConsecutiveExemptAttempts int    `json:"max_consecutive_exempt_attempts,omitempty"`
	ExemptBoundAction            string `json:"exempt_bound_action,omitempty"`
}

// WorkItemRetryPolicy defines explicit, data-driven bounds, cooldowns,
// per-class rules, per-subcode overrides, exempt-failure limits, and non-P0
// quarantine incident policy for work-item-retry/v1 evaluation.
type WorkItemRetryPolicy struct {
	PolicyVersion                     string                            `json:"policy_version"`
	MaxUnproductiveAttempts           int                               `json:"max_unproductive_attempts"`
	DiagnoseAfterAttempt              int                               `json:"diagnose_after_attempt"`
	RetryCooldownSeconds              int                               `json:"retry_cooldown_seconds"`
	DiagnoseCooldownSeconds           int                               `json:"diagnose_cooldown_seconds"`
	MaxWIPCheckpointExtensions        int                               `json:"max_wip_checkpoint_extensions"`
	MaxConsecutiveExemptAttempts      int                               `json:"max_consecutive_exempt_attempts"`
	MaxTotalExemptAttemptsPerEpoch    int                               `json:"max_total_exempt_attempts_per_epoch"`
	ExemptBoundAction                 string                            `json:"exempt_bound_action"`
	ExemptCooldownBackoffMultiplier   int                               `json:"exempt_cooldown_backoff_multiplier"`
	MaxExemptCooldownSeconds          int                               `json:"max_exempt_cooldown_seconds"`
	QuarantineIncidentCooldownSeconds int                               `json:"quarantine_incident_cooldown_seconds"`
	QuarantineIncidentPriority        string                            `json:"quarantine_incident_priority"`
	FailureClassRules                 map[string]FailureClassRule       `json:"failure_class_rules"`
	FailureSubcodeOverrides           map[string]FailureSubcodeOverride `json:"failure_subcode_overrides,omitempty"`
}

// DefaultWorkItemRetryPolicy returns the canonical work-item-retry-v1 baseline
// policy from ADR-0004.
func DefaultWorkItemRetryPolicy() WorkItemRetryPolicy {
	return WorkItemRetryPolicy{
		PolicyVersion:                     DefaultWorkItemRetryPolicyVersion,
		MaxUnproductiveAttempts:           DefaultMaxUnproductiveAttempts,
		DiagnoseAfterAttempt:              DefaultDiagnoseAfterAttempt,
		RetryCooldownSeconds:              DefaultRetryCooldownSeconds,
		DiagnoseCooldownSeconds:           DefaultDiagnoseCooldownSeconds,
		MaxWIPCheckpointExtensions:        DefaultMaxWIPCheckpointExtensions,
		MaxConsecutiveExemptAttempts:      DefaultMaxConsecutiveExemptAttempts,
		MaxTotalExemptAttemptsPerEpoch:    DefaultMaxTotalExemptAttemptsPerEpoch,
		ExemptBoundAction:                 DefaultExemptBoundAction,
		ExemptCooldownBackoffMultiplier:   DefaultExemptCooldownBackoffMultiplier,
		MaxExemptCooldownSeconds:          DefaultMaxExemptCooldownSeconds,
		QuarantineIncidentCooldownSeconds: DefaultQuarantineIncidentCooldownSeconds,
		QuarantineIncidentPriority:        DefaultQuarantineIncidentPriority,
		FailureClassRules: map[string]FailureClassRule{
			FailureClassInfraOrQuotaTransient: {
				ConsumesBudget:    false,
				CooldownSeconds:   300,
				ImmediateEscalate: false,
			},
			FailureClassImplementationDefect: {
				ConsumesBudget:    true,
				CooldownSeconds:   300,
				ImmediateEscalate: false,
			},
			FailureClassCIOrTestDefect: {
				ConsumesBudget:    true,
				CooldownSeconds:   300,
				ImmediateEscalate: false,
			},
			FailureClassProductOrFinancialAmbiguity: {
				ConsumesBudget:    true,
				CooldownSeconds:   0,
				ImmediateEscalate: true,
			},
			FailureClassSecurityOrIrreversibleGate: {
				ConsumesBudget:    true,
				CooldownSeconds:   0,
				ImmediateEscalate: true,
			},
		},
		FailureSubcodeOverrides: map[string]FailureSubcodeOverride{
			FailureSubcodeQuota429: {
				ConsumesBudget:  retryBoolPtr(false),
				CooldownSeconds: intPtr(600),
			},
			FailureSubcodeAuthError: {
				ConsumesBudget:  retryBoolPtr(false),
				CooldownSeconds: intPtr(300),
			},
			FailureSubcodeDependencyBlocked: {
				ConsumesBudget:  retryBoolPtr(false),
				CooldownSeconds: intPtr(300),
			},
			FailureSubcodeInfraTransient: {
				ConsumesBudget:  retryBoolPtr(false),
				CooldownSeconds: intPtr(120),
			},
		},
	}
}

// ValidateWorkItemRetryPolicy enforces all work-item-retry/v1 policy invariants
// and returns an error wrapping ErrInvalidRetryPolicy on any violation.
func ValidateWorkItemRetryPolicy(p WorkItemRetryPolicy) error {
	if strings.TrimSpace(p.PolicyVersion) == "" {
		return fmt.Errorf("%w: policy_version must be non-empty", ErrInvalidRetryPolicy)
	}
	if p.MaxUnproductiveAttempts < 1 {
		return fmt.Errorf("%w: max_unproductive_attempts must be >= 1, got %d", ErrInvalidRetryPolicy, p.MaxUnproductiveAttempts)
	}
	if p.DiagnoseAfterAttempt < 1 {
		return fmt.Errorf("%w: diagnose_after_attempt must be >= 1, got %d", ErrInvalidRetryPolicy, p.DiagnoseAfterAttempt)
	}
	if p.DiagnoseAfterAttempt > p.MaxUnproductiveAttempts {
		return fmt.Errorf("%w: diagnose_after_attempt (%d) must be <= max_unproductive_attempts (%d)",
			ErrInvalidRetryPolicy, p.DiagnoseAfterAttempt, p.MaxUnproductiveAttempts)
	}
	if p.RetryCooldownSeconds < 0 {
		return fmt.Errorf("%w: retry_cooldown_seconds must be >= 0, got %d", ErrInvalidRetryPolicy, p.RetryCooldownSeconds)
	}
	if p.DiagnoseCooldownSeconds < 0 {
		return fmt.Errorf("%w: diagnose_cooldown_seconds must be >= 0, got %d", ErrInvalidRetryPolicy, p.DiagnoseCooldownSeconds)
	}
	if p.MaxWIPCheckpointExtensions < 0 {
		return fmt.Errorf("%w: max_wip_checkpoint_extensions must be >= 0, got %d", ErrInvalidRetryPolicy, p.MaxWIPCheckpointExtensions)
	}
	if p.MaxConsecutiveExemptAttempts < 1 {
		return fmt.Errorf("%w: max_consecutive_exempt_attempts must be >= 1, got %d", ErrInvalidRetryPolicy, p.MaxConsecutiveExemptAttempts)
	}
	if p.MaxTotalExemptAttemptsPerEpoch < p.MaxConsecutiveExemptAttempts {
		return fmt.Errorf("%w: max_total_exempt_attempts_per_epoch (%d) must be >= max_consecutive_exempt_attempts (%d)",
			ErrInvalidRetryPolicy, p.MaxTotalExemptAttemptsPerEpoch, p.MaxConsecutiveExemptAttempts)
	}
	if !IsValidExemptBoundAction(p.ExemptBoundAction) {
		return fmt.Errorf("%w: unsupported exempt_bound_action %q", ErrInvalidRetryPolicy, p.ExemptBoundAction)
	}
	if p.ExemptCooldownBackoffMultiplier < MinExemptCooldownBackoffMultiplier || p.ExemptCooldownBackoffMultiplier > MaxExemptCooldownBackoffMultiplier {
		return fmt.Errorf("%w: exempt_cooldown_backoff_multiplier must be in [%d,%d], got %d",
			ErrInvalidRetryPolicy, MinExemptCooldownBackoffMultiplier, MaxExemptCooldownBackoffMultiplier, p.ExemptCooldownBackoffMultiplier)
	}
	if p.MaxExemptCooldownSeconds < 0 {
		return fmt.Errorf("%w: max_exempt_cooldown_seconds must be >= 0, got %d", ErrInvalidRetryPolicy, p.MaxExemptCooldownSeconds)
	}
	if p.QuarantineIncidentCooldownSeconds < 0 {
		return fmt.Errorf("%w: quarantine_incident_cooldown_seconds must be >= 0, got %d", ErrInvalidRetryPolicy, p.QuarantineIncidentCooldownSeconds)
	}
	if strings.EqualFold(strings.TrimSpace(p.QuarantineIncidentPriority), "priority:p0") {
		return fmt.Errorf("%w: quarantine_incident_priority must never be priority:p0", ErrInvalidRetryPolicy)
	}
	if !IsValidQuarantineIncidentPriority(p.QuarantineIncidentPriority) {
		return fmt.Errorf("%w: unsupported quarantine_incident_priority %q (allowed: \"\", priority:p1, priority:p2, priority:p3)",
			ErrInvalidRetryPolicy, p.QuarantineIncidentPriority)
	}

	if len(p.FailureClassRules) == 0 {
		return fmt.Errorf("%w: failure_class_rules must cover all canonical failure classes", ErrInvalidRetryPolicy)
	}

	// Validate unknown/empty failure_class keys in deterministic sorted order.
	classKeys := make([]string, 0, len(p.FailureClassRules))
	for k := range p.FailureClassRules {
		classKeys = append(classKeys, k)
	}
	sort.Strings(classKeys)
	for _, classKey := range classKeys {
		if classKey == FailureClassNone || !IsValidFailureClass(classKey) {
			return fmt.Errorf("%w: unknown failure_class_rules key %q", ErrInvalidRetryPolicy, classKey)
		}
	}

	// Require coverage of every non-empty canonical ADR-0001 failure class.
	for _, requiredClass := range canonicalNonEmptyFailureClasses {
		rule, ok := p.FailureClassRules[requiredClass]
		if !ok {
			return fmt.Errorf("%w: failure_class_rules missing required canonical failure_class %q", ErrInvalidRetryPolicy, requiredClass)
		}
		if rule.CooldownSeconds < 0 {
			return fmt.Errorf("%w: failure_class_rules[%q].cooldown_seconds must be >= 0, got %d",
				ErrInvalidRetryPolicy, requiredClass, rule.CooldownSeconds)
		}
		if rule.MaxConsecutiveExemptAttempts != nil {
			if rule.ConsumesBudget {
				return fmt.Errorf("%w: failure_class_rules[%q].max_consecutive_exempt_attempts is forbidden when consumes_budget is true",
					ErrInvalidRetryPolicy, requiredClass)
			}
			v := *rule.MaxConsecutiveExemptAttempts
			if v < 1 || v > p.MaxTotalExemptAttemptsPerEpoch {
				return fmt.Errorf("%w: failure_class_rules[%q].max_consecutive_exempt_attempts (%d) must be in [1,%d]",
					ErrInvalidRetryPolicy, requiredClass, v, p.MaxTotalExemptAttemptsPerEpoch)
			}
		}
		if rule.ExemptBoundAction != "" {
			if rule.ConsumesBudget {
				return fmt.Errorf("%w: failure_class_rules[%q].exempt_bound_action is forbidden when consumes_budget is true",
					ErrInvalidRetryPolicy, requiredClass)
			}
			if !IsValidExemptBoundAction(rule.ExemptBoundAction) {
				return fmt.Errorf("%w: failure_class_rules[%q] has unsupported exempt_bound_action %q",
					ErrInvalidRetryPolicy, requiredClass, rule.ExemptBoundAction)
			}
		}
		if !rule.ConsumesBudget && !rule.ImmediateEscalate && rule.CooldownSeconds > p.MaxExemptCooldownSeconds {
			return fmt.Errorf("%w: failure_class_rules[%q].cooldown_seconds (%d) exceeds max_exempt_cooldown_seconds (%d)",
				ErrInvalidRetryPolicy, requiredClass, rule.CooldownSeconds, p.MaxExemptCooldownSeconds)
		}
	}

	// Validate per-subcode overrides in deterministic sorted order.
	subcodeKeys := make([]string, 0, len(p.FailureSubcodeOverrides))
	for k := range p.FailureSubcodeOverrides {
		subcodeKeys = append(subcodeKeys, k)
	}
	sort.Strings(subcodeKeys)
	for _, subcode := range subcodeKeys {
		if !IsValidNonEmptyFailureSubcode(subcode) {
			return fmt.Errorf("%w: unknown failure_subcode_overrides key %q", ErrInvalidRetryPolicy, subcode)
		}
		ov := p.FailureSubcodeOverrides[subcode]
		if ov.CooldownSeconds != nil && *ov.CooldownSeconds < 0 {
			return fmt.Errorf("%w: failure_subcode_overrides[%q].cooldown_seconds must be >= 0, got %d",
				ErrInvalidRetryPolicy, subcode, *ov.CooldownSeconds)
		}

		parentClass := DefaultFailureClassForSubcode(subcode)
		parentRule := p.FailureClassRules[parentClass]
		effectiveConsumesBudget := parentRule.ConsumesBudget
		if ov.ConsumesBudget != nil {
			effectiveConsumesBudget = *ov.ConsumesBudget
		}

		if ov.MaxConsecutiveExemptAttempts != nil {
			if effectiveConsumesBudget {
				return fmt.Errorf("%w: failure_subcode_overrides[%q].max_consecutive_exempt_attempts is forbidden when consumes_budget is true",
					ErrInvalidRetryPolicy, subcode)
			}
			v := *ov.MaxConsecutiveExemptAttempts
			if v < 1 || v > p.MaxTotalExemptAttemptsPerEpoch {
				return fmt.Errorf("%w: failure_subcode_overrides[%q].max_consecutive_exempt_attempts (%d) must be in [1,%d]",
					ErrInvalidRetryPolicy, subcode, v, p.MaxTotalExemptAttemptsPerEpoch)
			}
		}
		if ov.ExemptBoundAction != "" {
			if effectiveConsumesBudget {
				return fmt.Errorf("%w: failure_subcode_overrides[%q].exempt_bound_action is forbidden when consumes_budget is true",
					ErrInvalidRetryPolicy, subcode)
			}
			if !IsValidExemptBoundAction(ov.ExemptBoundAction) {
				return fmt.Errorf("%w: failure_subcode_overrides[%q] has unsupported exempt_bound_action %q",
					ErrInvalidRetryPolicy, subcode, ov.ExemptBoundAction)
			}
		}

		resolved, err := ResolveFailureRule(p, parentClass, subcode)
		if err != nil {
			return err
		}
		if !resolved.ConsumesBudget && !resolved.ImmediateEscalate && resolved.CooldownSeconds > p.MaxExemptCooldownSeconds {
			return fmt.Errorf("%w: resolved exempt rule for subcode %q has cooldown_seconds (%d) > max_exempt_cooldown_seconds (%d)",
				ErrInvalidRetryPolicy, subcode, resolved.CooldownSeconds, p.MaxExemptCooldownSeconds)
		}
	}

	return nil
}

// ResolveFailureRule resolves the effective rule for a (failure_class,
// failure_subcode) pair by starting from failure_class_rules[failure_class] and
// overlaying failure_subcode_overrides[failure_subcode] when present.
//
// When a subcode override switches consumes_budget to true, exempt-bound fields
// (max_consecutive_exempt_attempts, exempt_bound_action) are NOT inherited from
// the parent failure_class rule or policy defaults.
func ResolveFailureRule(p WorkItemRetryPolicy, failureClass, failureSubcode string) (ResolvedFailureRule, error) {
	cls := strings.ToLower(strings.TrimSpace(failureClass))
	sub := strings.ToLower(strings.TrimSpace(failureSubcode))

	if sub != FailureSubcodeNone && !IsValidNonEmptyFailureSubcode(sub) {
		return ResolvedFailureRule{}, fmt.Errorf("%w: unsupported failure_subcode %q", ErrInvalidRetryPolicy, failureSubcode)
	}
	if cls == FailureClassNone && sub != FailureSubcodeNone {
		cls = DefaultFailureClassForSubcode(sub)
	}
	if cls == FailureClassNone || !IsValidFailureClass(cls) {
		return ResolvedFailureRule{}, fmt.Errorf("%w: unsupported failure_class %q", ErrInvalidRetryPolicy, failureClass)
	}

	baseRule, ok := p.FailureClassRules[cls]
	if !ok {
		return ResolvedFailureRule{}, fmt.Errorf("%w: failure_class_rules missing %q", ErrInvalidRetryPolicy, cls)
	}

	consumesBudget := baseRule.ConsumesBudget
	cooldownSeconds := baseRule.CooldownSeconds
	immediateEscalate := baseRule.ImmediateEscalate
	maxConsecExempt := baseRule.MaxConsecutiveExemptAttempts
	exemptAction := baseRule.ExemptBoundAction

	if sub != FailureSubcodeNone {
		if ov, hasOv := p.FailureSubcodeOverrides[sub]; hasOv {
			if ov.ConsumesBudget != nil {
				consumesBudget = *ov.ConsumesBudget
			}
			if ov.CooldownSeconds != nil {
				cooldownSeconds = *ov.CooldownSeconds
			}
			if ov.ImmediateEscalate != nil {
				immediateEscalate = *ov.ImmediateEscalate
			}
			if consumesBudget {
				if ov.MaxConsecutiveExemptAttempts != nil {
					return ResolvedFailureRule{}, fmt.Errorf("%w: subcode override %q cannot set max_consecutive_exempt_attempts when consumes_budget is true", ErrInvalidRetryPolicy, sub)
				}
				if ov.ExemptBoundAction != "" {
					return ResolvedFailureRule{}, fmt.Errorf("%w: subcode override %q cannot set exempt_bound_action when consumes_budget is true", ErrInvalidRetryPolicy, sub)
				}
				// Explicitly clear any parent-class exempt fields when switching to consuming.
				maxConsecExempt = nil
				exemptAction = ""
			} else {
				if ov.MaxConsecutiveExemptAttempts != nil {
					maxConsecExempt = ov.MaxConsecutiveExemptAttempts
				}
				if ov.ExemptBoundAction != "" {
					exemptAction = ov.ExemptBoundAction
				}
			}
		}
	}

	resolved := ResolvedFailureRule{
		FailureClass:      cls,
		FailureSubcode:    sub,
		ConsumesBudget:    consumesBudget,
		CooldownSeconds:   cooldownSeconds,
		ImmediateEscalate: immediateEscalate,
	}
	if !consumesBudget {
		effMax := p.MaxConsecutiveExemptAttempts
		if maxConsecExempt != nil {
			effMax = *maxConsecExempt
		}
		effAction := p.ExemptBoundAction
		if exemptAction != "" {
			effAction = exemptAction
		}
		resolved.MaxConsecutiveExemptAttempts = effMax
		resolved.ExemptBoundAction = effAction
	}
	return resolved, nil
}

// ComputeWorkItemFailureFingerprint returns the deterministic lowercase 16-hex
// SHA-256 prefix over the canonical work-item-failure-fp/v1 payload:
//
//	work-item-failure-fp/v1\n
//	<stage>\n
//	<failure_class>\n
//	<failure_subcode>\n
//	<exit_code>\n
//	<normalized_termination_reason>\n
//	<normalized_redacted_root_error>
func ComputeWorkItemFailureFingerprint(stage, failureClass, failureSubcode string, exitCode *int, terminationReason, rootError string) string {
	normStage := strings.ToLower(strings.TrimSpace(stage))
	normClass := strings.ToLower(strings.TrimSpace(failureClass))
	normSubcode := strings.ToLower(strings.TrimSpace(failureSubcode))

	exitPart := "none"
	if exitCode != nil {
		exitPart = strconv.Itoa(*exitCode)
	}

	normTermReason := normalizeFingerprintField(terminationReason)
	normRootErr := normalizeFingerprintRootError(rootError)

	payload := strings.Join([]string{
		WorkItemFailureFingerprintDomain,
		normStage,
		normClass,
		normSubcode,
		exitPart,
		normTermReason,
		normRootErr,
	}, "\n")
	sum := sha256.Sum256([]byte(payload))
	return hex.EncodeToString(sum[:])[:16]
}

func normalizeFingerprintField(s string) string {
	s = ansiRe.ReplaceAllString(s, "")
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	fields := strings.Fields(s)
	return strings.ToLower(strings.Join(fields, " "))
}

func normalizeFingerprintRootError(s string) string {
	s = ansiRe.ReplaceAllString(s, "")
	s = RedactSecrets(s)
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	fields := strings.Fields(s)
	norm := strings.ToLower(strings.Join(fields, " "))
	return truncateUTF8(norm, 512)
}

func retryBoolPtr(v bool) *bool {
	return &v
}

// ControllerWorkItemExecution describes one controller-observed worker job
// execution bound to a stable work-item target and stage.
type ControllerWorkItemExecution struct {
	JobID                string     `json:"job_id"`
	Repository           string     `json:"repository,omitempty"`
	TargetKey            string     `json:"target_key"`
	Issue                int        `json:"issue,omitempty"`
	PR                   *int       `json:"pr,omitempty"`
	Stage                string     `json:"stage"`
	Agent                string     `json:"agent,omitempty"`
	Model                string     `json:"model,omitempty"`
	Reasoning            string     `json:"reasoning,omitempty"`
	Outcome              string     `json:"outcome"`
	ExitCode             *int       `json:"exit_code,omitempty"`
	Source               string     `json:"source,omitempty"`
	TerminationReason    string     `json:"termination_reason,omitempty"`
	FailureClass         string     `json:"failure_class,omitempty"`
	FailureSubcode       string     `json:"failure_subcode,omitempty"`
	FailureFingerprint   string     `json:"failure_fingerprint,omitempty"`
	WIPPushed            bool       `json:"wip_pushed,omitempty"`
	WIPSHA               string     `json:"wip_sha,omitempty"`
	SummaryExcerpt       string     `json:"summary_excerpt,omitempty"`
	DiagnosticArtifactID string     `json:"diagnostic_artifact_id,omitempty"`
	StartedAt            *time.Time `json:"started_at,omitempty"`
	CompletedAt          *time.Time `json:"completed_at,omitempty"`
	DurationSeconds      int        `json:"duration_seconds,omitempty"`
	CooldownUntil        *time.Time `json:"cooldown_until,omitempty"`
}

// WorkItemRetryOptions configures EvaluateWorkItemRetries.
type WorkItemRetryOptions struct {
	Policy     *WorkItemRetryPolicy         `json:"policy,omitempty"`
	Export     *ControllerObservationExport `json:"export,omitempty"`
	TargetKeys []string                     `json:"target_keys,omitempty"`
	IncludeP0  bool                         `json:"include_p0,omitempty"`
	Now        *time.Time                   `json:"now,omitempty"`
}

// WorkItemBlockerStatus reports the active, resolved, or indeterminate blocker
// state for a single (repository, target_key, stage) work item.
type WorkItemBlockerStatus struct {
	Key                       WorkItemKey `json:"key"`
	Issue                     int         `json:"issue,omitempty"`
	Status                    string      `json:"status"`
	BlockerState              string      `json:"blocker_state"`
	EvidenceStatus            string      `json:"evidence_status"`
	MissingEvidence           []string    `json:"missing_evidence,omitempty"`
	HoldKind                  string      `json:"hold_kind,omitempty"`
	FailureClass              string      `json:"failure_class,omitempty"`
	FailureSubcode            string      `json:"failure_subcode,omitempty"`
	FailureFingerprint        string      `json:"failure_fingerprint,omitempty"`
	LastJobID                 string      `json:"last_job_id,omitempty"`
	ConsecutiveUnproductive   int         `json:"consecutive_unproductive"`
	ConsecutiveExemptAttempts int         `json:"consecutive_exempt_attempts"`
	ExistingIncidentIssue     *int        `json:"existing_incident_issue,omitempty"`
	Reason                    string      `json:"reason,omitempty"`
}

// WorkItemRetryDecision is the canonical per-work-item decision row in a
// work-item-retry/v1 evaluation report.
type WorkItemRetryDecision struct {
	Key                            WorkItemKey           `json:"key"`
	Issue                          int                   `json:"issue,omitempty"`
	PR                             *int                  `json:"pr,omitempty"`
	Epoch                          int                   `json:"epoch"`
	EvidenceStatus                 string                `json:"evidence_status"`
	MissingEvidence                []string              `json:"missing_evidence,omitempty"`
	TotalExecutions                int                   `json:"total_executions"`
	ConsecutiveUnproductive        int                   `json:"consecutive_unproductive"`
	MaxUnproductiveAttempts        int                   `json:"max_unproductive_attempts"`
	WIPExtensionsUsed              int                   `json:"wip_extensions_used"`
	MaxWIPCheckpointExtensions     int                   `json:"max_wip_checkpoint_extensions"`
	SeenWIPSHAs                    []string              `json:"seen_wip_shas,omitempty"`
	ConsecutiveExemptAttempts      int                   `json:"consecutive_exempt_attempts"`
	MaxConsecutiveExemptAttempts   int                   `json:"max_consecutive_exempt_attempts,omitempty"`
	TotalExemptAttemptsInEpoch     int                   `json:"total_exempt_attempts_in_epoch"`
	MaxTotalExemptAttemptsPerEpoch int                   `json:"max_total_exempt_attempts_per_epoch,omitempty"`
	ExemptBoundTriggered           bool                  `json:"exempt_bound_triggered,omitempty"`
	LastJobID                      string                `json:"last_job_id,omitempty"`
	LastOutcome                    string                `json:"last_outcome,omitempty"`
	LastExitCode                   *int                  `json:"last_exit_code,omitempty"`
	LastWIPSHA                     string                `json:"last_wip_sha,omitempty"`
	FailureClass                   string                `json:"failure_class,omitempty"`
	FailureSubcode                 string                `json:"failure_subcode,omitempty"`
	FailureFingerprint             string                `json:"failure_fingerprint,omitempty"`
	ProgressClassification         string                `json:"progress_classification,omitempty"`
	LastSummaryExcerpt             string                `json:"last_summary_excerpt,omitempty"`
	DiagnosticArtifactID           string                `json:"diagnostic_artifact_id,omitempty"`
	NextAction                     string                `json:"next_action"`
	ReasonCode                     string                `json:"reason_code"`
	Held                           bool                  `json:"held"`
	Quarantined                    bool                  `json:"quarantined"`
	HoldKind                       string                `json:"hold_kind,omitempty"`
	HoldReason                     string                `json:"hold_reason,omitempty"`
	EffectiveCooldownSeconds       int                   `json:"effective_cooldown_seconds,omitempty"`
	EarliestRetryAt                *time.Time            `json:"earliest_retry_at"`
	WorkItemEligible               bool                  `json:"work_item_eligible"`
	IncidentEligible               bool                  `json:"incident_eligible"`
	UnrelatedWorkEligible          bool                  `json:"unrelated_work_eligible"`
	ReviewWaived                   bool                  `json:"review_waived"`
	OpenIncident                   bool                  `json:"open_incident"`
	IncidentAction                 string                `json:"incident_action,omitempty"`
	IncidentDedupeKey              string                `json:"incident_dedupe_key,omitempty"`
	IncidentPriority               string                `json:"incident_priority,omitempty"`
	ExistingIncidentIssue          *int                  `json:"existing_incident_issue,omitempty"`
	AppliedReceiptIDs              []string              `json:"applied_receipt_ids,omitempty"`
	IgnoredUntrustedComments       int                   `json:"ignored_untrusted_comments,omitempty"`
	InjectedFailureBrief           string                `json:"injected_failure_brief,omitempty"`
	Warnings                       []string              `json:"warnings,omitempty"`
	Blocker                        WorkItemBlockerStatus `json:"blocker"`
}

// WorkItemRetryReport is the top-level work-item-retry/v1 document.
type WorkItemRetryReport struct {
	Schema        string                  `json:"schema"`
	DryRun        bool                    `json:"dry_run"`
	Repository    string                  `json:"repository"`
	PolicyVersion string                  `json:"policy_version"`
	Policy        WorkItemRetryPolicy     `json:"policy"`
	Decisions     []WorkItemRetryDecision `json:"decisions"`
	Blockers      []WorkItemBlockerStatus `json:"blockers"`
	PriorityP0    *PriorityP0Diagnostics  `json:"priority_p0,omitempty"`
}

// RetryGoldenFixtureInput wraps a portable retry-golden-corpus/v1 input fixture
// consumed identically across repositories.
type RetryGoldenFixtureInput struct {
	Schema           string               `json:"schema"`
	Fixture          string               `json:"fixture"`
	Description      string               `json:"description,omitempty"`
	ContractVersions map[string]string    `json:"contract_versions,omitempty"`
	Policy           *WorkItemRetryPolicy `json:"policy,omitempty"`
	TargetKeys       []string             `json:"target_keys,omitempty"`
	IncludeP0        bool                 `json:"include_p0,omitempty"`
	Snapshot         Snapshot             `json:"snapshot"`
}

// RetryGoldenFixtureExpected wraps the expected work-item-retry/v1 output for a
// portable retry-golden-corpus/v1 fixture.
type RetryGoldenFixtureExpected struct {
	Schema  string              `json:"schema"`
	Fixture string              `json:"fixture"`
	Report  WorkItemRetryReport `json:"report"`
}
