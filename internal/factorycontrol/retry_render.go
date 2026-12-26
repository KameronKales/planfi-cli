package factorycontrol

import (
	"fmt"
	"strings"
	"time"
)

// Rendering bounds for FormatWorkItemRetryMarkdown.
const (
	DefaultMaxRetryMarkdownFieldBytes      = 240
	DefaultMaxRetryMarkdownBriefBytes      = 512
	DefaultMaxRetryMarkdownWarningsPerItem = 5
	DefaultMaxRetryMarkdownMissingItems    = 10
)

// FormatWorkItemRetryMarkdown renders a deterministic, bounded, secret-redacted,
// and Markdown/HTML-escaped summary of a work-item-retry/v1 report, including
// per-work-item retry/hold/quarantine decisions, an active/held/quarantined/
// resolved/indeterminate blocker summary, and optional Priority P0 preemption,
// graceful drain, and auto-resume diagnostics.
func FormatWorkItemRetryMarkdown(report WorkItemRetryReport) string {
	var b strings.Builder

	b.WriteString("# Work-Item Retry Evaluation (`" + formatRetryMarkdownText(report.Schema, DefaultMaxRetryMarkdownFieldBytes) + "`)\n\n")
	fmt.Fprintf(&b, "- **Repository:** `%s`\n", formatRetryMarkdownText(report.Repository, DefaultMaxRetryMarkdownFieldBytes))
	incidentPriority := report.Policy.QuarantineIncidentPriority
	if strings.TrimSpace(incidentPriority) == "" {
		incidentPriority = "none"
	}
	fmt.Fprintf(&b, "- **Policy:** `%s` (max_unproductive=%d, diagnose_after=%d, max_wip_extensions=%d, max_consecutive_exempt=%d, max_total_exempt_per_epoch=%d, exempt_bound_action=`%s`, incident_priority=`%s`)\n",
		formatRetryMarkdownText(report.PolicyVersion, DefaultMaxRetryMarkdownFieldBytes),
		report.Policy.MaxUnproductiveAttempts,
		report.Policy.DiagnoseAfterAttempt,
		report.Policy.MaxWIPCheckpointExtensions,
		report.Policy.MaxConsecutiveExemptAttempts,
		report.Policy.MaxTotalExemptAttemptsPerEpoch,
		formatRetryMarkdownText(report.Policy.ExemptBoundAction, DefaultMaxRetryMarkdownFieldBytes),
		formatRetryMarkdownText(incidentPriority, DefaultMaxRetryMarkdownFieldBytes),
	)
	fmt.Fprintf(&b, "- **Dry Run:** `%t`\n", report.DryRun)
	fmt.Fprintf(&b, "- **Work Items Evaluated:** `%d`\n\n", len(report.Decisions))

	if len(report.Decisions) > 0 {
		b.WriteString("## Work-Item Decisions\n\n")
		b.WriteString("| Work Item | Stage | Epoch | Evidence | Unproductive | WIP Ext | Exempt (Consec/Epoch) | Failure | Next Action | Reason | Hold / Quarantine | Incident |\n")
		b.WriteString("| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |\n")
		for _, d := range report.Decisions {
			failureLabel := formatRetryFailureLabel(d.FailureClass, d.FailureSubcode)
			holdLabel := formatRetryHoldLabel(d)
			incidentLabel := formatRetryIncidentLabel(d)
			fmt.Fprintf(&b, "| `%s` | `%s` | `%d` | `%s` | `%d/%d` | `%d/%d` | `%d/%d (%d/%d)` | `%s` | `%s` | `%s` | `%s` | `%s` |\n",
				formatRetryMarkdownText(d.Key.TargetKey, DefaultMaxRetryMarkdownFieldBytes),
				formatRetryMarkdownText(d.Key.Stage, DefaultMaxRetryMarkdownFieldBytes),
				d.Epoch,
				formatRetryMarkdownText(d.EvidenceStatus, DefaultMaxRetryMarkdownFieldBytes),
				d.ConsecutiveUnproductive,
				d.MaxUnproductiveAttempts,
				d.WIPExtensionsUsed,
				d.MaxWIPCheckpointExtensions,
				d.ConsecutiveExemptAttempts,
				d.MaxConsecutiveExemptAttempts,
				d.TotalExemptAttemptsInEpoch,
				d.MaxTotalExemptAttemptsPerEpoch,
				formatRetryMarkdownText(failureLabel, DefaultMaxRetryMarkdownFieldBytes),
				formatRetryMarkdownText(d.NextAction, DefaultMaxRetryMarkdownFieldBytes),
				formatRetryMarkdownText(d.ReasonCode, DefaultMaxRetryMarkdownFieldBytes),
				formatRetryMarkdownText(holdLabel, DefaultMaxRetryMarkdownFieldBytes),
				formatRetryMarkdownText(incidentLabel, DefaultMaxRetryMarkdownFieldBytes),
			)
		}
		b.WriteByte('\n')

		for _, d := range report.Decisions {
			hasDetails := d.EarliestRetryAt != nil ||
				strings.TrimSpace(d.DiagnosticArtifactID) != "" ||
				len(d.AppliedReceiptIDs) > 0 ||
				len(d.MissingEvidence) > 0 ||
				strings.TrimSpace(d.InjectedFailureBrief) != "" ||
				len(d.Warnings) > 0
			if !hasDetails {
				continue
			}
			fmt.Fprintf(&b, "### `%s` (`%s`) Details\n\n",
				formatRetryMarkdownText(d.Key.TargetKey, DefaultMaxRetryMarkdownFieldBytes),
				formatRetryMarkdownText(d.Key.Stage, DefaultMaxRetryMarkdownFieldBytes),
			)
			if d.EarliestRetryAt != nil && !d.EarliestRetryAt.IsZero() {
				fmt.Fprintf(&b, "- **Earliest Retry At:** `%s` (cooldown=%ds)\n",
					d.EarliestRetryAt.UTC().Format(time.RFC3339),
					d.EffectiveCooldownSeconds,
				)
			}
			if strings.TrimSpace(d.DiagnosticArtifactID) != "" {
				fmt.Fprintf(&b, "- **Diagnostic Artifact:** `%s`\n",
					formatRetryMarkdownText(d.DiagnosticArtifactID, DefaultMaxRetryMarkdownFieldBytes),
				)
			}
			if len(d.AppliedReceiptIDs) > 0 {
				fmt.Fprintf(&b, "- **Applied Receipts:** %s\n", formatBoundedCodeList(d.AppliedReceiptIDs, DefaultMaxRetryMarkdownWarningsPerItem))
			}
			if len(d.MissingEvidence) > 0 {
				fmt.Fprintf(&b, "- **Missing Evidence:** %s\n", formatBoundedCodeList(d.MissingEvidence, DefaultMaxRetryMarkdownMissingItems))
			}
			if strings.TrimSpace(d.InjectedFailureBrief) != "" {
				fmt.Fprintf(&b, "- **Failure Brief:** %s\n",
					formatRetryMarkdownText(d.InjectedFailureBrief, DefaultMaxRetryMarkdownBriefBytes),
				)
			}
			if len(d.Warnings) > 0 {
				limit := len(d.Warnings)
				if limit > DefaultMaxRetryMarkdownWarningsPerItem {
					limit = DefaultMaxRetryMarkdownWarningsPerItem
				}
				b.WriteString("- **Warnings:**\n")
				for i := 0; i < limit; i++ {
					fmt.Fprintf(&b, "  - %s\n", formatRetryMarkdownText(d.Warnings[i], DefaultMaxRetryMarkdownFieldBytes))
				}
				if len(d.Warnings) > limit {
					fmt.Fprintf(&b, "  - ... (%d more warning(s) omitted)\n", len(d.Warnings)-limit)
				}
			}
			b.WriteByte('\n')
		}
	}

	// Blocker summary section (active / held / quarantined / resolved / indeterminate).
	activeCount := 0
	heldExemptCount := 0
	quarantinedCount := 0
	escalatedCount := 0
	failingRetryingCount := 0
	resolvedCount := 0
	indeterminateCount := 0
	for _, blk := range report.Blockers {
		switch blk.Status {
		case WorkItemBlockerStatusActive:
			activeCount++
			switch blk.BlockerState {
			case WorkItemBlockerStateHeldExemptExhausted:
				heldExemptCount++
			case WorkItemBlockerStateQuarantined:
				quarantinedCount++
			case WorkItemBlockerStateEscalatedNeedsHuman:
				escalatedCount++
			case WorkItemBlockerStateFailingRetrying:
				failingRetryingCount++
			}
		case WorkItemBlockerStatusResolved:
			resolvedCount++
		case WorkItemBlockerStatusIndeterminate:
			indeterminateCount++
		}
	}

	b.WriteString("## Blocker Summary\n\n")
	fmt.Fprintf(&b, "- **Counts:** active=`%d` (quarantined=`%d`, held_exempt_exhausted=`%d`, escalated_needs_human=`%d`, failing_retrying=`%d`), resolved=`%d`, indeterminate=`%d`\n\n",
		activeCount,
		quarantinedCount,
		heldExemptCount,
		escalatedCount,
		failingRetryingCount,
		resolvedCount,
		indeterminateCount,
	)

	if len(report.Blockers) > 0 {
		b.WriteString("| Work Item | Stage | Status | Blocker State | Evidence | Failure | Hold Kind | Incident | Reason |\n")
		b.WriteString("| --- | --- | --- | --- | --- | --- | --- | --- | --- |\n")
		for _, blk := range report.Blockers {
			holdKind := blk.HoldKind
			if strings.TrimSpace(holdKind) == "" {
				holdKind = "none"
			}
			incStr := "none"
			if blk.ExistingIncidentIssue != nil && *blk.ExistingIncidentIssue > 0 {
				incStr = fmt.Sprintf("#%d", *blk.ExistingIncidentIssue)
			}
			fmt.Fprintf(&b, "| `%s` | `%s` | `%s` | `%s` | `%s` | `%s` | `%s` | `%s` | %s |\n",
				formatRetryMarkdownText(blk.Key.TargetKey, DefaultMaxRetryMarkdownFieldBytes),
				formatRetryMarkdownText(blk.Key.Stage, DefaultMaxRetryMarkdownFieldBytes),
				formatRetryMarkdownText(blk.Status, DefaultMaxRetryMarkdownFieldBytes),
				formatRetryMarkdownText(blk.BlockerState, DefaultMaxRetryMarkdownFieldBytes),
				formatRetryMarkdownText(blk.EvidenceStatus, DefaultMaxRetryMarkdownFieldBytes),
				formatRetryMarkdownText(formatRetryFailureLabel(blk.FailureClass, blk.FailureSubcode), DefaultMaxRetryMarkdownFieldBytes),
				formatRetryMarkdownText(holdKind, DefaultMaxRetryMarkdownFieldBytes),
				formatRetryMarkdownText(incStr, DefaultMaxRetryMarkdownFieldBytes),
				formatRetryMarkdownText(blk.Reason, DefaultMaxRetryMarkdownFieldBytes),
			)
		}
		b.WriteByte('\n')
	}

	if report.PriorityP0 != nil {
		p0 := report.PriorityP0
		b.WriteString("## Priority P0 Gate Diagnostics\n\n")
		fmt.Fprintf(&b, "- **Gate State:** `%s`\n", formatRetryMarkdownText(p0.GateState, DefaultMaxRetryMarkdownFieldBytes))
		fmt.Fprintf(&b, "- **Evidence Status:** `%s`\n", formatRetryMarkdownText(p0.EvidenceStatus, DefaultMaxRetryMarkdownFieldBytes))
		fmt.Fprintf(&b, "- **Counts:** open=`%s`, in_flight=`%s`, runnable=`%s`, blocked=`%s`, in_flight_non_p0=`%s`\n",
			formatNullableInt(p0.OpenP0Count),
			formatNullableInt(p0.InFlightCount),
			formatNullableInt(p0.RunnableCount),
			formatNullableInt(p0.BlockedCount),
			formatNullableInt(p0.InFlightNonP0Count),
		)
		fmt.Fprintf(&b, "- **Auto-Resume Ready:** `%t`\n", p0.AutoResumeReady)
		if len(p0.PreemptedStages) > 0 {
			fmt.Fprintf(&b, "- **Preempted Stages:** %s\n", formatBoundedCodeList(p0.PreemptedStages, len(p0.PreemptedStages)))
		}
		if len(p0.MissingEvidence) > 0 {
			fmt.Fprintf(&b, "- **Missing Evidence:** %s\n", formatBoundedCodeList(p0.MissingEvidence, DefaultMaxRetryMarkdownMissingItems))
		}
		if strings.TrimSpace(p0.Summary) != "" {
			fmt.Fprintf(&b, "- **Summary:** %s\n", formatRetryMarkdownText(p0.Summary, DefaultMaxRetryMarkdownBriefBytes))
		}
		b.WriteByte('\n')
		if len(p0.ActionableBlockers) > 0 {
			b.WriteString("| Issue | Stage | Blocker | Reason | Next Operator Action |\n")
			b.WriteString("| --- | --- | --- | --- | --- |\n")
			for _, blk := range p0.ActionableBlockers {
				fmt.Fprintf(&b, "| #%d | `%s` | `%s` | %s | %s |\n",
					blk.Issue,
					formatRetryMarkdownText(blk.Stage, DefaultMaxRetryMarkdownFieldBytes),
					formatRetryMarkdownText(blk.BlockerCode, DefaultMaxRetryMarkdownFieldBytes),
					formatRetryMarkdownText(blk.Reason, DefaultMaxRetryMarkdownFieldBytes),
					formatRetryMarkdownText(blk.NextOperatorAction, DefaultMaxRetryMarkdownFieldBytes),
				)
			}
			b.WriteByte('\n')
		}
	}

	return b.String()
}

func formatRetryFailureLabel(failureClass, failureSubcode string) string {
	cls := strings.TrimSpace(failureClass)
	sub := strings.TrimSpace(failureSubcode)
	switch {
	case cls != "" && sub != "":
		return cls + "/" + sub
	case cls != "":
		return cls
	case sub != "":
		return sub
	default:
		return "none"
	}
}

func formatRetryHoldLabel(d WorkItemRetryDecision) string {
	switch {
	case d.Quarantined:
		return "quarantined"
	case d.Held && strings.TrimSpace(d.HoldKind) != "":
		return "held (" + strings.TrimSpace(d.HoldKind) + ")"
	case d.Held:
		return "held"
	default:
		return "none"
	}
}

func formatRetryIncidentLabel(d WorkItemRetryDecision) string {
	switch d.IncidentAction {
	case IncidentActionOpenIncident:
		if strings.TrimSpace(d.IncidentPriority) != "" {
			return "open (" + strings.TrimSpace(d.IncidentPriority) + ")"
		}
		return "open"
	case IncidentActionReuseExistingIncident:
		if d.ExistingIncidentIssue != nil && *d.ExistingIncidentIssue > 0 {
			return fmt.Sprintf("reuse #%d", *d.ExistingIncidentIssue)
		}
		return "reuse"
	default:
		return "none"
	}
}

func formatBoundedCodeList(items []string, limit int) string {
	if limit <= 0 || limit > len(items) {
		limit = len(items)
	}
	parts := make([]string, 0, limit+1)
	for i := 0; i < limit; i++ {
		parts = append(parts, "`"+formatRetryMarkdownText(items[i], DefaultMaxRetryMarkdownFieldBytes)+"`")
	}
	if len(items) > limit {
		parts = append(parts, fmt.Sprintf("... (%d more)", len(items)-limit))
	}
	return strings.Join(parts, ", ")
}

// formatRetryMarkdownText applies fail-closed diagnostic sanitization (ANSI
// stripping, valid UTF-8 repair, secret/token/PEM/JWT/webhook redaction),
// single-line collapsing, UTF-8-safe bounding, and Markdown/HTML escaping.
func formatRetryMarkdownText(raw string, maxBytes int) string {
	sanitized, err := SanitizeDiagnosticTail(raw, SanitizeDiagnosticOptions{
		MaxBytes: DefaultMaxArtifactBytes,
	})
	if err != nil {
		return escapeRolloutMarkdown(diagnosticRedactedPlaceholder)
	}
	collapsed := collapseSingleLine(sanitized.Content)
	if maxBytes > 0 && len(collapsed) > maxBytes {
		if maxBytes > 3 {
			collapsed = truncateUTF8(collapsed, maxBytes-3) + "..."
		} else {
			collapsed = truncateUTF8(collapsed, maxBytes)
		}
	}
	return escapeRolloutMarkdown(collapsed)
}
