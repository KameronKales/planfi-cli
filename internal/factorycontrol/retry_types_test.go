package factorycontrol

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"
)

func TestWorkItemRetryPolicy(t *testing.T) {
	t.Run("default_policy_valid_and_roundtrips", func(t *testing.T) {
		p := DefaultWorkItemRetryPolicy()
		if err := ValidateWorkItemRetryPolicy(p); err != nil {
			t.Fatalf("DefaultWorkItemRetryPolicy invalid: %v", err)
		}
		if p.PolicyVersion != DefaultWorkItemRetryPolicyVersion {
			t.Fatalf("policy_version = %q, want %q", p.PolicyVersion, DefaultWorkItemRetryPolicyVersion)
		}
		if p.MaxUnproductiveAttempts != 3 || p.DiagnoseAfterAttempt != 2 || p.MaxWIPCheckpointExtensions != 2 {
			t.Fatalf("unexpected consuming defaults: %+v", p)
		}
		if p.MaxConsecutiveExemptAttempts != 4 || p.MaxTotalExemptAttemptsPerEpoch != 8 || p.ExemptBoundAction != ExemptBoundActionHoldUntilSignal {
			t.Fatalf("unexpected exempt defaults: %+v", p)
		}
		if p.ExemptCooldownBackoffMultiplier != 2 || p.MaxExemptCooldownSeconds != 3600 {
			t.Fatalf("unexpected backoff defaults: %+v", p)
		}
		if p.QuarantineIncidentPriority != "priority:p1" {
			t.Fatalf("quarantine_incident_priority = %q, want priority:p1", p.QuarantineIncidentPriority)
		}

		raw, err := json.Marshal(p)
		if err != nil {
			t.Fatalf("marshal default policy: %v", err)
		}
		var decoded WorkItemRetryPolicy
		if err := json.Unmarshal(raw, &decoded); err != nil {
			t.Fatalf("unmarshal default policy: %v", err)
		}
		if err := ValidateWorkItemRetryPolicy(decoded); err != nil {
			t.Fatalf("round-tripped policy invalid: %v", err)
		}
		if !reflect.DeepEqual(decoded, p) {
			t.Fatalf("round-tripped policy mismatch:\ngot:  %+v\nwant: %+v", decoded, p)
		}
	})

	t.Run("validation_failures", func(t *testing.T) {
		cases := []struct {
			name   string
			mutate func(*WorkItemRetryPolicy)
		}{
			{
				name: "empty_policy_version",
				mutate: func(p *WorkItemRetryPolicy) {
					p.PolicyVersion = "   "
				},
			},
			{
				name: "max_unproductive_attempts_lt_1",
				mutate: func(p *WorkItemRetryPolicy) {
					p.MaxUnproductiveAttempts = 0
				},
			},
			{
				name: "diagnose_after_attempt_lt_1",
				mutate: func(p *WorkItemRetryPolicy) {
					p.DiagnoseAfterAttempt = 0
				},
			},
			{
				name: "diagnose_after_attempt_gt_max",
				mutate: func(p *WorkItemRetryPolicy) {
					p.DiagnoseAfterAttempt = p.MaxUnproductiveAttempts + 1
				},
			},
			{
				name: "negative_retry_cooldown",
				mutate: func(p *WorkItemRetryPolicy) {
					p.RetryCooldownSeconds = -1
				},
			},
			{
				name: "negative_diagnose_cooldown",
				mutate: func(p *WorkItemRetryPolicy) {
					p.DiagnoseCooldownSeconds = -1
				},
			},
			{
				name: "negative_wip_extensions",
				mutate: func(p *WorkItemRetryPolicy) {
					p.MaxWIPCheckpointExtensions = -1
				},
			},
			{
				name: "max_consecutive_exempt_lt_1",
				mutate: func(p *WorkItemRetryPolicy) {
					p.MaxConsecutiveExemptAttempts = 0
				},
			},
			{
				name: "max_total_exempt_lt_consecutive",
				mutate: func(p *WorkItemRetryPolicy) {
					p.MaxConsecutiveExemptAttempts = 4
					p.MaxTotalExemptAttemptsPerEpoch = 3
				},
			},
			{
				name: "invalid_exempt_bound_action",
				mutate: func(p *WorkItemRetryPolicy) {
					p.ExemptBoundAction = "retry_forever"
				},
			},
			{
				name: "empty_exempt_bound_action",
				mutate: func(p *WorkItemRetryPolicy) {
					p.ExemptBoundAction = ""
				},
			},
			{
				name: "backoff_multiplier_lt_1",
				mutate: func(p *WorkItemRetryPolicy) {
					p.ExemptCooldownBackoffMultiplier = 0
				},
			},
			{
				name: "backoff_multiplier_gt_4",
				mutate: func(p *WorkItemRetryPolicy) {
					p.ExemptCooldownBackoffMultiplier = 5
				},
			},
			{
				name: "negative_max_exempt_cooldown",
				mutate: func(p *WorkItemRetryPolicy) {
					p.MaxExemptCooldownSeconds = -1
				},
			},
			{
				name: "negative_quarantine_incident_cooldown",
				mutate: func(p *WorkItemRetryPolicy) {
					p.QuarantineIncidentCooldownSeconds = -1
				},
			},
			{
				name: "quarantine_incident_priority_p0_forbidden",
				mutate: func(p *WorkItemRetryPolicy) {
					p.QuarantineIncidentPriority = "priority:p0"
				},
			},
			{
				name: "quarantine_incident_priority_p0_uppercase_forbidden",
				mutate: func(p *WorkItemRetryPolicy) {
					p.QuarantineIncidentPriority = "PRIORITY:P0"
				},
			},
			{
				name: "quarantine_incident_priority_unknown",
				mutate: func(p *WorkItemRetryPolicy) {
					p.QuarantineIncidentPriority = "priority:p9"
				},
			},
			{
				name: "missing_canonical_failure_class",
				mutate: func(p *WorkItemRetryPolicy) {
					delete(p.FailureClassRules, FailureClassCIOrTestDefect)
				},
			},
			{
				name: "unknown_failure_class_key",
				mutate: func(p *WorkItemRetryPolicy) {
					p.FailureClassRules["code_error"] = FailureClassRule{ConsumesBudget: true, CooldownSeconds: 60}
				},
			},
			{
				name: "empty_failure_class_key",
				mutate: func(p *WorkItemRetryPolicy) {
					p.FailureClassRules[""] = FailureClassRule{ConsumesBudget: false, CooldownSeconds: 0}
				},
			},
			{
				name: "negative_class_rule_cooldown",
				mutate: func(p *WorkItemRetryPolicy) {
					r := p.FailureClassRules[FailureClassImplementationDefect]
					r.CooldownSeconds = -10
					p.FailureClassRules[FailureClassImplementationDefect] = r
				},
			},
			{
				name: "exempt_class_cooldown_exceeds_max_exempt",
				mutate: func(p *WorkItemRetryPolicy) {
					r := p.FailureClassRules[FailureClassInfraOrQuotaTransient]
					r.CooldownSeconds = p.MaxExemptCooldownSeconds + 1
					p.FailureClassRules[FailureClassInfraOrQuotaTransient] = r
				},
			},
			{
				name: "exempt_subcode_cooldown_exceeds_max_exempt",
				mutate: func(p *WorkItemRetryPolicy) {
					p.FailureSubcodeOverrides[FailureSubcodeQuota429] = FailureSubcodeOverride{
						ConsumesBudget:  retryBoolPtr(false),
						CooldownSeconds: intPtr(p.MaxExemptCooldownSeconds + 1),
					}
				},
			},
			{
				name: "unknown_failure_subcode_key",
				mutate: func(p *WorkItemRetryPolicy) {
					p.FailureSubcodeOverrides["unknown_subcode"] = FailureSubcodeOverride{
						CooldownSeconds: intPtr(60),
					}
				},
			},
			{
				name: "empty_failure_subcode_key",
				mutate: func(p *WorkItemRetryPolicy) {
					p.FailureSubcodeOverrides[""] = FailureSubcodeOverride{
						CooldownSeconds: intPtr(60),
					}
				},
			},
			{
				name: "negative_subcode_cooldown",
				mutate: func(p *WorkItemRetryPolicy) {
					p.FailureSubcodeOverrides[FailureSubcodeQuota429] = FailureSubcodeOverride{
						CooldownSeconds: intPtr(-5),
					}
				},
			},
			{
				name: "class_rule_max_consecutive_exempt_on_consuming",
				mutate: func(p *WorkItemRetryPolicy) {
					r := p.FailureClassRules[FailureClassImplementationDefect]
					r.MaxConsecutiveExemptAttempts = intPtr(2)
					p.FailureClassRules[FailureClassImplementationDefect] = r
				},
			},
			{
				name: "class_rule_exempt_bound_action_on_consuming",
				mutate: func(p *WorkItemRetryPolicy) {
					r := p.FailureClassRules[FailureClassImplementationDefect]
					r.ExemptBoundAction = ExemptBoundActionHoldUntilSignal
					p.FailureClassRules[FailureClassImplementationDefect] = r
				},
			},
			{
				name: "class_rule_max_consecutive_exempt_lt_1",
				mutate: func(p *WorkItemRetryPolicy) {
					r := p.FailureClassRules[FailureClassInfraOrQuotaTransient]
					r.MaxConsecutiveExemptAttempts = intPtr(0)
					p.FailureClassRules[FailureClassInfraOrQuotaTransient] = r
				},
			},
			{
				name: "class_rule_max_consecutive_exempt_gt_epoch_cap",
				mutate: func(p *WorkItemRetryPolicy) {
					r := p.FailureClassRules[FailureClassInfraOrQuotaTransient]
					r.MaxConsecutiveExemptAttempts = intPtr(p.MaxTotalExemptAttemptsPerEpoch + 1)
					p.FailureClassRules[FailureClassInfraOrQuotaTransient] = r
				},
			},
			{
				name: "class_rule_invalid_exempt_bound_action",
				mutate: func(p *WorkItemRetryPolicy) {
					r := p.FailureClassRules[FailureClassInfraOrQuotaTransient]
					r.ExemptBoundAction = "drop_silently"
					p.FailureClassRules[FailureClassInfraOrQuotaTransient] = r
				},
			},
			{
				name: "subcode_override_max_consecutive_exempt_on_explicit_consuming",
				mutate: func(p *WorkItemRetryPolicy) {
					p.FailureSubcodeOverrides[FailureSubcodeAuthError] = FailureSubcodeOverride{
						ConsumesBudget:               retryBoolPtr(true),
						MaxConsecutiveExemptAttempts: intPtr(2),
					}
				},
			},
			{
				name: "subcode_override_exempt_action_on_explicit_consuming",
				mutate: func(p *WorkItemRetryPolicy) {
					p.FailureSubcodeOverrides[FailureSubcodeAuthError] = FailureSubcodeOverride{
						ConsumesBudget:    retryBoolPtr(true),
						ExemptBoundAction: ExemptBoundActionEscalateNeedsHuman,
					}
				},
			},
			{
				name: "subcode_override_exempt_field_on_inherited_consuming_parent",
				mutate: func(p *WorkItemRetryPolicy) {
					p.FailureSubcodeOverrides[FailureSubcodeOOM137] = FailureSubcodeOverride{
						ExemptBoundAction: ExemptBoundActionHoldUntilSignal,
					}
				},
			},
			{
				name: "subcode_override_max_consecutive_exempt_gt_epoch_cap",
				mutate: func(p *WorkItemRetryPolicy) {
					p.FailureSubcodeOverrides[FailureSubcodeQuota429] = FailureSubcodeOverride{
						ConsumesBudget:               retryBoolPtr(false),
						MaxConsecutiveExemptAttempts: intPtr(p.MaxTotalExemptAttemptsPerEpoch + 1),
					}
				},
			},
			{
				name: "subcode_override_invalid_exempt_bound_action",
				mutate: func(p *WorkItemRetryPolicy) {
					p.FailureSubcodeOverrides[FailureSubcodeQuota429] = FailureSubcodeOverride{
						ConsumesBudget:    retryBoolPtr(false),
						ExemptBoundAction: "bad_action",
					}
				},
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				p := DefaultWorkItemRetryPolicy()
				tc.mutate(&p)
				err := ValidateWorkItemRetryPolicy(p)
				if err == nil {
					t.Fatalf("expected ErrInvalidRetryPolicy, got nil")
				}
				if !errors.Is(err, ErrInvalidRetryPolicy) {
					t.Fatalf("expected error wrapping ErrInvalidRetryPolicy, got %v", err)
				}
			})
		}
	})

	t.Run("valid_boundary_policies_and_rule_resolution", func(t *testing.T) {
		p := DefaultWorkItemRetryPolicy()
		p.MaxWIPCheckpointExtensions = 0
		p.ExemptCooldownBackoffMultiplier = 1
		p.QuarantineIncidentPriority = ""
		if err := ValidateWorkItemRetryPolicy(p); err != nil {
			t.Fatalf("valid boundary policy rejected: %v", err)
		}

		p2 := DefaultWorkItemRetryPolicy()
		p2.ExemptCooldownBackoffMultiplier = 4
		p2.QuarantineIncidentPriority = "priority:p3"
		// Parent exempt class sets custom exempt overrides.
		infraRule := p2.FailureClassRules[FailureClassInfraOrQuotaTransient]
		infraRule.MaxConsecutiveExemptAttempts = intPtr(3)
		infraRule.ExemptBoundAction = ExemptBoundActionQuarantineWorkItem
		p2.FailureClassRules[FailureClassInfraOrQuotaTransient] = infraRule

		// quota_429 overrides exempt action to escalate_needs_human.
		p2.FailureSubcodeOverrides[FailureSubcodeQuota429] = FailureSubcodeOverride{
			ConsumesBudget:               retryBoolPtr(false),
			CooldownSeconds:              intPtr(600),
			MaxConsecutiveExemptAttempts: intPtr(2),
			ExemptBoundAction:            ExemptBoundActionEscalateNeedsHuman,
		}
		// auth_error switches consumes_budget to true; MUST NOT inherit exempt fields from parent class.
		p2.FailureSubcodeOverrides[FailureSubcodeAuthError] = FailureSubcodeOverride{
			ConsumesBudget:  retryBoolPtr(true),
			CooldownSeconds: intPtr(180),
		}
		// oom_137 switches from consuming parent to exempt; receives policy defaults cleanly.
		p2.FailureSubcodeOverrides[FailureSubcodeOOM137] = FailureSubcodeOverride{
			ConsumesBudget:  retryBoolPtr(false),
			CooldownSeconds: intPtr(240),
		}

		if err := ValidateWorkItemRetryPolicy(p2); err != nil {
			t.Fatalf("valid custom policy rejected: %v", err)
		}

		// 1. Base exempt class without subcode uses parent class overrides.
		baseInfra, err := ResolveFailureRule(p2, FailureClassInfraOrQuotaTransient, "")
		if err != nil {
			t.Fatalf("ResolveFailureRule base infra: %v", err)
		}
		if baseInfra.ConsumesBudget || baseInfra.CooldownSeconds != 300 ||
			baseInfra.MaxConsecutiveExemptAttempts != 3 || baseInfra.ExemptBoundAction != ExemptBoundActionQuarantineWorkItem {
			t.Fatalf("unexpected base infra rule: %+v", baseInfra)
		}

		// 2. infra_transient inherits parent class exempt overrides while overriding cooldown.
		infraTransient, err := ResolveFailureRule(p2, FailureClassInfraOrQuotaTransient, FailureSubcodeInfraTransient)
		if err != nil {
			t.Fatalf("ResolveFailureRule infra_transient: %v", err)
		}
		if infraTransient.ConsumesBudget || infraTransient.CooldownSeconds != 120 ||
			infraTransient.MaxConsecutiveExemptAttempts != 3 || infraTransient.ExemptBoundAction != ExemptBoundActionQuarantineWorkItem {
			t.Fatalf("unexpected infra_transient rule: %+v", infraTransient)
		}

		// 3. quota_429 applies its own exempt overrides.
		quotaRule, err := ResolveFailureRule(p2, FailureClassInfraOrQuotaTransient, FailureSubcodeQuota429)
		if err != nil {
			t.Fatalf("ResolveFailureRule quota_429: %v", err)
		}
		if quotaRule.ConsumesBudget || quotaRule.CooldownSeconds != 600 ||
			quotaRule.MaxConsecutiveExemptAttempts != 2 || quotaRule.ExemptBoundAction != ExemptBoundActionEscalateNeedsHuman {
			t.Fatalf("unexpected quota_429 rule: %+v", quotaRule)
		}

		// 4. auth_error switches consumes_budget=true and MUST NOT inherit exempt fields.
		authRule, err := ResolveFailureRule(p2, FailureClassInfraOrQuotaTransient, FailureSubcodeAuthError)
		if err != nil {
			t.Fatalf("ResolveFailureRule auth_error: %v", err)
		}
		if !authRule.ConsumesBudget || authRule.CooldownSeconds != 180 || authRule.ImmediateEscalate {
			t.Fatalf("unexpected auth_error consuming rule: %+v", authRule)
		}
		if authRule.MaxConsecutiveExemptAttempts != 0 || authRule.ExemptBoundAction != "" {
			t.Fatalf("auth_error switched to consumes_budget=true must not inherit exempt fields, got %+v", authRule)
		}

		// 5. oom_137 switched to exempt inherits policy-level exempt defaults.
		oomRule, err := ResolveFailureRule(p2, "", FailureSubcodeOOM137)
		if err != nil {
			t.Fatalf("ResolveFailureRule oom_137: %v", err)
		}
		if oomRule.FailureClass != FailureClassImplementationDefect || oomRule.ConsumesBudget ||
			oomRule.CooldownSeconds != 240 || oomRule.MaxConsecutiveExemptAttempts != p2.MaxConsecutiveExemptAttempts ||
			oomRule.ExemptBoundAction != p2.ExemptBoundAction {
			t.Fatalf("unexpected oom_137 rule: %+v", oomRule)
		}

		// 6. Unknown class or subcode fails closed.
		if _, err := ResolveFailureRule(p2, "bogus_class", ""); !errors.Is(err, ErrInvalidRetryPolicy) {
			t.Fatalf("expected ErrInvalidRetryPolicy for unknown class, got %v", err)
		}
		if _, err := ResolveFailureRule(p2, FailureClassImplementationDefect, "bogus_subcode"); !errors.Is(err, ErrInvalidRetryPolicy) {
			t.Fatalf("expected ErrInvalidRetryPolicy for unknown subcode, got %v", err)
		}
	})

	t.Run("work_item_key_normalization_and_taxonomy_reuse", func(t *testing.T) {
		rawKey := WorkItemKey{
			Repository: "  KameronKales/PlanFi-CLI  ",
			TargetKey:  "  Issue-1016 ",
			Stage:      " READY ",
		}
		norm := rawKey.Normalized()
		if norm.Repository != "kameronkales/planfi-cli" || norm.TargetKey != "issue-1016" || norm.Stage != "ready" {
			t.Fatalf("unexpected normalized key: %+v", norm)
		}
		if !norm.Valid() {
			t.Fatalf("expected normalized key to be valid")
		}
		if got, want := rawKey.String(), "kameronkales/planfi-cli:issue-1016:ready"; got != want {
			t.Fatalf("WorkItemKey.String() = %q, want %q", got, want)
		}
		if (WorkItemKey{Repository: "repo", TargetKey: "", Stage: "ready"}).Valid() {
			t.Fatalf("expected key with empty target_key to be invalid")
		}
		dedupe := BuildQuarantineIncidentDedupeKey(rawKey, 2, "ABCDEF0123456789")
		if want := "kameronkales/planfi-cli:issue-1016:ready:epoch=2:fp=abcdef0123456789"; dedupe != want {
			t.Fatalf("BuildQuarantineIncidentDedupeKey = %q, want %q", dedupe, want)
		}

		// Every canonical subcode maps to an ADR-0001 IsValidFailureClass class (no parallel taxonomy).
		subcodes := []string{
			FailureSubcodeQuota429,
			FailureSubcodeAuthError,
			FailureSubcodeDependencyBlocked,
			FailureSubcodeInfraTransient,
			FailureSubcodeHardExitMissingSummary,
			FailureSubcodeTimeoutCheckpointed,
			FailureSubcodeNoProgress,
			FailureSubcodeOOM137,
			FailureSubcodeConfigError,
			FailureSubcodeCIOrTestFailure,
			FailureSubcodeFinancialOrSpecAmbiguity,
			FailureSubcodeSecurityOrReviewWaiverAttempt,
		}
		for _, sub := range subcodes {
			if !IsValidFailureSubcode(sub) || !IsValidNonEmptyFailureSubcode(sub) {
				t.Fatalf("subcode %q should be valid", sub)
			}
			cls := DefaultFailureClassForSubcode(sub)
			if cls == FailureClassNone || !IsValidFailureClass(cls) {
				t.Fatalf("subcode %q mapped to invalid ADR-0001 failure_class %q", sub, cls)
			}
		}
		if !IsValidFailureSubcode("") || IsValidNonEmptyFailureSubcode("") {
			t.Fatalf("empty subcode validity mismatch")
		}
	})

	t.Run("additive_adr0001_omitempty_and_contract_roundtrip", func(t *testing.T) {
		// Verify zero-value additive fields are omitted so existing ADR-0001 JSON output is untouched.
		exp := ControllerObservationExport{
			Schema:     ControllerObservationExportSchemaV1,
			Repository: "synthetic/planfi-cli",
		}
		rawExp, err := json.Marshal(exp)
		if err != nil {
			t.Fatalf("marshal empty export: %v", err)
		}
		for _, omitted := range []string{"work_item_executions", "active_non_p0_jobs"} {
			if strings.Contains(string(rawExp), omitted) {
				t.Fatalf("expected %q omitted from zero-value ControllerObservationExport JSON: %s", omitted, string(rawExp))
			}
		}

		p0 := PriorityP0Diagnostics{
			Schema:             PriorityP0DiagnosticsSchemaV1,
			GateState:          P0GateStateInactive,
			EvidenceStatus:     EvidenceStatusComplete,
			OpenP0Count:        intPtr(0),
			RunnableCount:      intPtr(0),
			InFlightCount:      intPtr(0),
			BlockedCount:       intPtr(0),
			ActionableBlockers: []PriorityP0Blocker{},
		}
		rawP0, err := json.Marshal(p0)
		if err != nil {
			t.Fatalf("marshal P0 diagnostics: %v", err)
		}
		for _, omitted := range []string{"preempted_stages", "in_flight_non_p0_count", "auto_resume_ready"} {
			if strings.Contains(string(rawP0), omitted) {
				t.Fatalf("expected %q omitted from zero-value PriorityP0Diagnostics JSON: %s", omitted, string(rawP0))
			}
		}

		// Verify hold kinds and receipt kinds match ADR-0004 canonical strings.
		if AuthorityHoldKindWorkItemQuarantine != "work_item_quarantine" {
			t.Fatalf("AuthorityHoldKindWorkItemQuarantine = %q", AuthorityHoldKindWorkItemQuarantine)
		}
		if AuthorityHoldKindWorkItemExemptHold != "work_item_exempt_hold" {
			t.Fatalf("AuthorityHoldKindWorkItemExemptHold = %q", AuthorityHoldKindWorkItemExemptHold)
		}
		if DecisionReceiptKindQuarantineOverride != "quarantine_override" ||
			DecisionReceiptKindVerifiedRemediationRecovery != "verified_remediation_recovery" ||
			DecisionReceiptKindExemptSignalRecovery != "exempt_signal_recovery" {
			t.Fatalf("unexpected receipt kind constants")
		}

		// Verify populated additive fields and golden fixture wrapper round-trip cleanly.
		ts := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)
		exitOne := 1
		inFlightNonP0 := 2
		pol := DefaultWorkItemRetryPolicy()
		fixtureIn := RetryGoldenFixtureInput{
			Schema:  RetryGoldenCorpusSchemaV1,
			Fixture: "contract-roundtrip",
			Policy:  &pol,
			Snapshot: Snapshot{
				Repository: "synthetic/planfi-cli",
				ControllerExport: &ControllerObservationExport{
					Schema:     ControllerObservationExportSchemaV1,
					Repository: "synthetic/planfi-cli",
					Epochs: []ControllerEpochObservation{
						{
							Issue:          1016,
							Stage:          "ready",
							Epoch:          1,
							BaselineWIPSHA: "2e6ded2f7f6af0debcfede0442a1781e65910e68",
							ActiveHold:     true,
							HoldKind:       AuthorityHoldKindWorkItemQuarantine,
						},
					},
					DecisionReceipts: []ControllerDecisionReceipt{
						{
							ReceiptID:           "rec-1",
							Kind:                DecisionReceiptKindExemptSignalRecovery,
							Issue:               1016,
							Stage:               "ready",
							FromEpoch:           0,
							ToEpoch:             1,
							RecoveryEvidenceRef: "signal:quota-restored-2026-12-26",
							AppliedAt:           &ts,
						},
					},
					ActiveNonP0Jobs: []ControllerPendingJob{
						{JobID: "pf-ready-issue-1050-1", Issue: 1050, Stage: "ready", Status: "running"},
					},
					WorkItemExecutions: []ControllerWorkItemExecution{
						{
							JobID:              "pf-ready-issue-1016-78009",
							Repository:         "synthetic/planfi-cli",
							TargetKey:          "issue-1016",
							Issue:              1016,
							Stage:              "ready",
							Outcome:            "failed",
							ExitCode:           &exitOne,
							Source:             "k8s-reconcile",
							TerminationReason:  "BackoffLimitExceeded",
							FailureClass:       FailureClassImplementationDefect,
							FailureSubcode:     FailureSubcodeHardExitMissingSummary,
							FailureFingerprint: ComputeWorkItemFailureFingerprint("ready", FailureClassImplementationDefect, FailureSubcodeHardExitMissingSummary, &exitOne, "BackoffLimitExceeded", "missing summary"),
							CompletedAt:        &ts,
						},
					},
				},
			},
		}
		rawFix, err := json.Marshal(fixtureIn)
		if err != nil {
			t.Fatalf("marshal RetryGoldenFixtureInput: %v", err)
		}
		var decFix RetryGoldenFixtureInput
		if err := json.Unmarshal(rawFix, &decFix); err != nil {
			t.Fatalf("unmarshal RetryGoldenFixtureInput: %v", err)
		}
		if len(decFix.Snapshot.ControllerExport.WorkItemExecutions) != 1 ||
			decFix.Snapshot.ControllerExport.Epochs[0].BaselineWIPSHA != "2e6ded2f7f6af0debcfede0442a1781e65910e68" ||
			decFix.Snapshot.ControllerExport.DecisionReceipts[0].RecoveryEvidenceRef != "signal:quota-restored-2026-12-26" {
			t.Fatalf("unexpected decoded additive export: %+v", decFix.Snapshot.ControllerExport)
		}

		fixtureExp := RetryGoldenFixtureExpected{
			Schema:  RetryGoldenCorpusSchemaV1,
			Fixture: "contract-roundtrip",
			Report: WorkItemRetryReport{
				Schema:        WorkItemRetrySchemaV1,
				DryRun:        true,
				Repository:    "synthetic/planfi-cli",
				PolicyVersion: pol.PolicyVersion,
				Policy:        pol,
				Decisions:     []WorkItemRetryDecision{},
				Blockers:      []WorkItemBlockerStatus{},
				PriorityP0: &PriorityP0Diagnostics{
					Schema:             PriorityP0DiagnosticsSchemaV1,
					GateState:          P0GateStateActiveRunnable,
					EvidenceStatus:     EvidenceStatusComplete,
					OpenP0Count:        intPtr(1),
					RunnableCount:      intPtr(1),
					InFlightCount:      intPtr(0),
					BlockedCount:       intPtr(0),
					ActionableBlockers: []PriorityP0Blocker{},
					PreemptedStages:    []string{"review", "verify", "ready"},
					InFlightNonP0Count: &inFlightNonP0,
					AutoResumeReady:    false,
				},
			},
		}
		rawExpFix, err := json.Marshal(fixtureExp)
		if err != nil {
			t.Fatalf("marshal RetryGoldenFixtureExpected: %v", err)
		}
		var decExpFix RetryGoldenFixtureExpected
		if err := json.Unmarshal(rawExpFix, &decExpFix); err != nil {
			t.Fatalf("unmarshal RetryGoldenFixtureExpected: %v", err)
		}
		if decExpFix.Report.PriorityP0 == nil || decExpFix.Report.PriorityP0.InFlightNonP0Count == nil || *decExpFix.Report.PriorityP0.InFlightNonP0Count != 2 {
			t.Fatalf("unexpected decoded PriorityP0 additive fields: %+v", decExpFix.Report.PriorityP0)
		}
	})

	t.Run("zero_cmd_planfi_coupling", func(t *testing.T) {
		fset := token.NewFileSet()
		for _, dir := range []string{
			filepath.Join("..", "..", "cmd", "planfi"),
			filepath.Join("..", "..", "cli"),
			filepath.Join("..", "..", "planning"),
		} {
			entries, err := os.ReadDir(dir)
			if err != nil {
				t.Fatalf("readdir %s: %v", dir, err)
			}
			for _, ent := range entries {
				if ent.IsDir() || !strings.HasSuffix(ent.Name(), ".go") || strings.HasSuffix(ent.Name(), "_test.go") {
					continue
				}
				path := filepath.Join(dir, ent.Name())
				file, err := parser.ParseFile(fset, path, nil, parser.ImportsOnly)
				if err != nil {
					t.Fatalf("parse imports %s: %v", path, err)
				}
				for _, imp := range file.Imports {
					if strings.Contains(imp.Path.Value, "factorycontrol") {
						t.Fatalf("runtime package file %s must not import factorycontrol: %s", path, imp.Path.Value)
					}
				}
			}
		}
	})
}

func TestWorkItemFailureFingerprint(t *testing.T) {
	hex16Re := regexp.MustCompile(`^[0-9a-f]{16}$`)
	exit1 := 1
	exit0 := 0
	exit137 := 137

	fpBase := ComputeWorkItemFailureFingerprint(
		"ready",
		FailureClassImplementationDefect,
		FailureSubcodeHardExitMissingSummary,
		&exit1,
		"BackoffLimitExceeded",
		"worker exited 1 without summary",
	)
	if !hex16Re.MatchString(fpBase) {
		t.Fatalf("fingerprint %q is not a lowercase 16-hex SHA-256 prefix", fpBase)
	}

	// Verify exact independent SHA-256 derivation over work-item-failure-fp/v1.
	wantPayload := strings.Join([]string{
		"work-item-failure-fp/v1",
		"ready",
		"implementation_defect",
		"hard_exit_missing_summary",
		"1",
		"backofflimitexceeded",
		"worker exited 1 without summary",
	}, "\n")
	wantSum := sha256.Sum256([]byte(wantPayload))
	wantHex := hex.EncodeToString(wantSum[:])[:16]
	if fpBase != wantHex {
		t.Fatalf("fingerprint = %s, want independent SHA-256 prefix %s", fpBase, wantHex)
	}

	// Stability across restarts, case/whitespace/CRLF/ANSI normalization, and redacted secrets.
	fpNormalized := ComputeWorkItemFailureFingerprint(
		"  READY ",
		"IMPLEMENTATION_DEFECT",
		"Hard_Exit_Missing_Summary",
		&exit1,
		"  BackoffLimitExceeded\r\n",
		"\x1b[31mWorker   exited\t1\r\nwithout   summary\x1b[0m",
	)
	if fpNormalized != fpBase {
		t.Fatalf("normalized fingerprint drifted: got %s, want %s", fpNormalized, fpBase)
	}

	fpSecretA := ComputeWorkItemFailureFingerprint(
		"ready",
		FailureClassInfraOrQuotaTransient,
		FailureSubcodeAuthError,
		&exit1,
		"Error",
		"auth failed with ghp_secretTokenValue111111111111",
	)
	fpSecretB := ComputeWorkItemFailureFingerprint(
		"ready",
		FailureClassInfraOrQuotaTransient,
		FailureSubcodeAuthError,
		&exit1,
		"Error",
		"auth failed with ghp_secretTokenValue999999999999",
	)
	if fpSecretA != fpSecretB {
		t.Fatalf("redacted secret fingerprints should match across rotated tokens: %s != %s", fpSecretA, fpSecretB)
	}

	// Sensitivity: changing any single field must yield a distinct fingerprint.
	variants := map[string]string{
		"stage": ComputeWorkItemFailureFingerprint(
			"review", FailureClassImplementationDefect, FailureSubcodeHardExitMissingSummary, &exit1, "BackoffLimitExceeded", "worker exited 1 without summary",
		),
		"failure_class": ComputeWorkItemFailureFingerprint(
			"ready", FailureClassCIOrTestDefect, FailureSubcodeHardExitMissingSummary, &exit1, "BackoffLimitExceeded", "worker exited 1 without summary",
		),
		"failure_subcode": ComputeWorkItemFailureFingerprint(
			"ready", FailureClassImplementationDefect, FailureSubcodeNoProgress, &exit1, "BackoffLimitExceeded", "worker exited 1 without summary",
		),
		"exit_code_137": ComputeWorkItemFailureFingerprint(
			"ready", FailureClassImplementationDefect, FailureSubcodeHardExitMissingSummary, &exit137, "BackoffLimitExceeded", "worker exited 1 without summary",
		),
		"exit_code_0": ComputeWorkItemFailureFingerprint(
			"ready", FailureClassImplementationDefect, FailureSubcodeHardExitMissingSummary, &exit0, "BackoffLimitExceeded", "worker exited 1 without summary",
		),
		"exit_code_nil": ComputeWorkItemFailureFingerprint(
			"ready", FailureClassImplementationDefect, FailureSubcodeHardExitMissingSummary, nil, "BackoffLimitExceeded", "worker exited 1 without summary",
		),
		"termination_reason": ComputeWorkItemFailureFingerprint(
			"ready", FailureClassImplementationDefect, FailureSubcodeHardExitMissingSummary, &exit1, "OOMKilled", "worker exited 1 without summary",
		),
		"root_error": ComputeWorkItemFailureFingerprint(
			"ready", FailureClassImplementationDefect, FailureSubcodeHardExitMissingSummary, &exit1, "BackoffLimitExceeded", "go test failed in internal/factorycontrol",
		),
	}
	for field, got := range variants {
		if !hex16Re.MatchString(got) {
			t.Fatalf("variant %s produced invalid fingerprint %q", field, got)
		}
		if got == fpBase {
			t.Fatalf("changing %s did not alter fingerprint (%s)", field, got)
		}
	}
	if variants["exit_code_0"] == variants["exit_code_nil"] {
		t.Fatalf("exit_code 0 and nil must produce distinct fingerprints (%s)", variants["exit_code_0"])
	}
}

func TestValidateArchApproval(t *testing.T) {
	const approvedADR0004Digest = "241adecdb9139809ad195d41dedc91cbda3dde0981ce3423285bb63874631606"

	repoRoot := filepath.Join("..", "..")
	adrPath := filepath.Join(repoRoot, "docs", "adr", "0004-bound-work-item-retries-and-retain-diagnostics.md")
	rawADR, err := os.ReadFile(adrPath)
	if err != nil {
		t.Fatalf("read ADR-0004: %v", err)
	}
	if bytes.HasPrefix(rawADR, []byte{0xEF, 0xBB, 0xBF}) {
		t.Fatalf("ADR-0004 must not contain a UTF-8 BOM")
	}
	if bytes.Contains(rawADR, []byte("\r\n")) {
		t.Fatalf("ADR-0004 must use LF line endings")
	}
	if !strings.Contains(string(rawADR), "- **Status:** `Proposed`") {
		t.Fatalf("ADR-0004 must preserve Status: Proposed")
	}

	gotDigest, missing := ComputeADRDigest([]string{"ADR-0004"}, map[string]string{"ADR-0004": string(rawADR)})
	if len(missing) != 0 {
		t.Fatalf("missing ADR-0004: %v", missing)
	}
	if gotDigest != approvedADR0004Digest {
		t.Fatalf("ADR-0004 digest = %s, want approved %s (must remain byte-identical to approved draft)", gotDigest, approvedADR0004Digest)
	}

	// Verify docs/adr/README.md and release-files.txt registration.
	readmeRaw, err := os.ReadFile(filepath.Join(repoRoot, "docs", "adr", "README.md"))
	if err != nil {
		t.Fatalf("read docs/adr/README.md: %v", err)
	}
	if !strings.Contains(string(readmeRaw), "`ADR-0004`") ||
		!strings.Contains(string(readmeRaw), "0004-bound-work-item-retries-and-retain-diagnostics.md") {
		t.Fatalf("docs/adr/README.md missing ADR-0004 registry index entry")
	}

	manifestRaw, err := os.ReadFile(filepath.Join(repoRoot, "release-files.txt"))
	if err != nil {
		t.Fatalf("read release-files.txt: %v", err)
	}
	if !strings.Contains(string(manifestRaw), "docs/adr/0004-bound-work-item-retries-and-retain-diagnostics.md\n") {
		t.Fatalf("release-files.txt missing docs/adr/0004-bound-work-item-retries-and-retain-diagnostics.md")
	}

	// Verify ResolveADRDocuments and ValidateArchApproval see zero conflicting_adr_draft
	// when the committed ADR-0004 file coexists with the embedded draft from #1131.
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	specComment := Comment{
		ID:                1,
		Author:            "KameronKales",
		AuthorAssociation: "OWNER",
		Body: "## Revised Product Specification (PRD v3)\n\n" +
			"<!-- planfi-scope-assessment: {\"classification\":\"multi-slice-capability\",\"security_boundary\":true} -->\n\n" +
			"<!-- planfi-adr-draft: ADR-0004 -->\n" + strings.TrimSpace(string(rawADR)) + "\n<!-- /planfi-adr-draft -->\n",
		CreatedAt: now,
	}
	iss := Issue{
		Number: 1131,
		Title:  "P0 factory reliability incident: stop repeated work-item retries, retain failure diagnostics, and recover autonomously",
		Body:   "Parent capability #1131.",
		State:  "open",
		Labels: []string{"priority:p0", "risk:high", "type:capability"},
		Comments: []Comment{
			specComment,
		},
	}
	specDigest := ComputeSpecDigest(iss)
	iss.Comments = append(iss.Comments, Comment{
		ID:                2,
		Author:            "KameronKales",
		AuthorAssociation: "OWNER",
		Body: "Principal Architect Review APPROVE.\n" +
			"<!-- planfi-arch-review: {\"issue\":1131,\"verdict\":\"APPROVE\",\"reviewer_identity\":\"claude/opus\",\"spec_digest_sha256\":\"" + specDigest + "\",\"adr_digest_sha256\":\"" + approvedADR0004Digest + "\",\"adr_ids\":[\"ADR-0004\"],\"blocking_findings\":[]} -->",
		CreatedAt: now.Add(time.Minute),
	})

	docs, miss, conflicts := ResolveADRDocuments(iss, []string{"ADR-0004"}, ArchApprovalOptions{ADRRootDir: repoRoot})
	if len(miss) != 0 || len(conflicts) != 0 {
		t.Fatalf("ResolveADRDocuments(ADR-0004) returned missing=%v conflicts=%v", miss, conflicts)
	}
	if docs["ADR-0004"] == "" {
		t.Fatalf("ResolveADRDocuments(ADR-0004) returned empty document")
	}

	res := ValidateArchApproval(iss, ArchApprovalOptions{
		ADRRootDir:         repoRoot,
		SpecAuthorIdentity: "openai/codex",
	})
	if !res.Approved {
		t.Fatalf("ValidateArchApproval expected approved=true, got %+v", res)
	}
	if res.CurrentADRDigestSHA256 != approvedADR0004Digest {
		t.Fatalf("CurrentADRDigestSHA256 = %s, want %s", res.CurrentADRDigestSHA256, approvedADR0004Digest)
	}
	for _, ae := range res.Errors {
		if ae.Code == "conflicting_adr_draft" {
			t.Fatalf("unexpected conflicting_adr_draft error: %+v", ae)
		}
	}
}
