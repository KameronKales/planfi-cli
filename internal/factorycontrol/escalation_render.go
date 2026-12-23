package factorycontrol

import (
	"encoding/json"
	"fmt"
	"strings"
)

// FormatEscalationMarkdown renders a deterministic, redacted, and Markdown/HTML-escaped
// diagnostic summary of a factory-escalation/v1 report.
func FormatEscalationMarkdown(report EscalationReport) string {
	var b strings.Builder
	b.WriteString("# Factory Escalation Evaluation (`" + escapeRolloutMarkdown(report.Schema) + "`)\n\n")
	fmt.Fprintf(&b, "- **Repository:** `%s`\n", escapeRolloutMarkdown(RedactSecrets(report.Repository)))
	fmt.Fprintf(&b, "- **Policy:** `%s` (max_retries=%d, max_adjudication=%d, max_pr_lifecycles=%d)\n",
		escapeRolloutMarkdown(RedactSecrets(report.PolicyVersion)),
		report.Policy.MaxCorrectiveRetries,
		report.Policy.MaxAdjudicationCycles,
		report.Policy.MaxPRLifecyclesPerEpoch)
	fmt.Fprintf(&b, "- **Dry Run:** `%t`\n", report.DryRun)
	fmt.Fprintf(&b, "- **Issues Evaluated:** `%d`\n\n", len(report.Issues))

	if len(report.Issues) > 0 {
		b.WriteString("## Issue Decisions\n\n")
		b.WriteString("| Issue | PR | Stage | Evidence | Bounces | Retries | Failure Class | Action | Reason |\n")
		b.WriteString("| --- | --- | --- | --- | --- | --- | --- | --- | --- |\n")
		for _, row := range report.Issues {
			prStr := "none"
			if row.ActivePR != nil && *row.ActivePR > 0 {
				prStr = fmt.Sprintf("#%d", *row.ActivePR)
			}
			bounceStr := "null"
			if row.BounceCount != nil {
				bounceStr = fmt.Sprintf("%d", *row.BounceCount)
			}
			retryStr := "null"
			if row.CorrectiveRetriesUsed != nil {
				retryStr = fmt.Sprintf("%d", *row.CorrectiveRetriesUsed)
			}
			fc := row.FailureClass
			if fc == "" {
				fc = "none"
			}
			fmt.Fprintf(&b, "| #%d | %s | `%s` | `%s` | `%s` | `%s` | `%s` | `%s` | `%s` |\n",
				row.Issue,
				prStr,
				escapeRolloutMarkdown(RedactSecrets(row.Stage)),
				escapeRolloutMarkdown(RedactSecrets(row.EvidenceStatus)),
				bounceStr,
				retryStr,
				escapeRolloutMarkdown(RedactSecrets(fc)),
				escapeRolloutMarkdown(RedactSecrets(row.RoutingAction)),
				escapeRolloutMarkdown(RedactSecrets(row.ReasonCode)),
			)
		}
		b.WriteByte('\n')

		for _, row := range report.Issues {
			if row.Provenance == nil || len(row.Provenance.ActionableFindings) == 0 {
				continue
			}
			findings := SanitizeActionableFindings(row.Provenance.ActionableFindings, DefaultMaxProvenanceFindings, DefaultMaxProvenanceFindingBytes)
			if len(findings) == 0 {
				continue
			}
			fmt.Fprintf(&b, "### Issue #%d Findings\n\n", row.Issue)
			for _, f := range findings {
				fmt.Fprintf(&b, "- %s\n", escapeRolloutMarkdown(RedactSecrets(f)))
			}
			b.WriteByte('\n')
		}
	}

	if report.PriorityP0 != nil {
		p0 := report.PriorityP0
		b.WriteString("## Priority P0 Gate Diagnostics\n\n")
		fmt.Fprintf(&b, "- **Gate State:** `%s`\n", escapeRolloutMarkdown(p0.GateState))
		fmt.Fprintf(&b, "- **Evidence Status:** `%s`\n", escapeRolloutMarkdown(p0.EvidenceStatus))
		fmt.Fprintf(&b, "- **Counts:** open=`%s`, in_flight=`%s`, runnable=`%s`, blocked=`%s`\n",
			formatNullableInt(p0.OpenP0Count),
			formatNullableInt(p0.InFlightCount),
			formatNullableInt(p0.RunnableCount),
			formatNullableInt(p0.BlockedCount))
		if len(p0.MissingEvidence) > 0 {
			escaped := make([]string, len(p0.MissingEvidence))
			for i, m := range p0.MissingEvidence {
				escaped[i] = "`" + escapeRolloutMarkdown(m) + "`"
			}
			fmt.Fprintf(&b, "- **Missing Evidence:** %s\n", strings.Join(escaped, ", "))
		}
		if strings.TrimSpace(p0.Summary) != "" {
			fmt.Fprintf(&b, "- **Summary:** %s\n", escapeRolloutMarkdown(RedactSecrets(p0.Summary)))
		}
		b.WriteByte('\n')
		if len(p0.ActionableBlockers) > 0 {
			b.WriteString("| Issue | Stage | Blocker | Reason | Next Operator Action |\n")
			b.WriteString("| --- | --- | --- | --- | --- |\n")
			for _, blk := range p0.ActionableBlockers {
				fmt.Fprintf(&b, "| #%d | `%s` | `%s` | %s | %s |\n",
					blk.Issue,
					escapeRolloutMarkdown(RedactSecrets(blk.Stage)),
					escapeRolloutMarkdown(RedactSecrets(blk.BlockerCode)),
					escapeRolloutMarkdown(RedactSecrets(blk.Reason)),
					escapeRolloutMarkdown(RedactSecrets(blk.NextOperatorAction)),
				)
			}
			b.WriteByte('\n')
		}
	}
	return b.String()
}

// FormatEscalationProvenanceComment validates, sanitizes, and renders a
// standalone `<!-- planfi-escalation-provenance: {...} -->` HTML comment.
func FormatEscalationProvenanceComment(p EscalationProvenance) (string, error) {
	p.ReviewWaived = false
	p.ActionableFindings = SanitizeActionableFindings(p.ActionableFindings, DefaultMaxProvenanceFindings, DefaultMaxProvenanceFindingBytes)
	if err := ValidateEscalationProvenance(p); err != nil {
		return "", err
	}
	raw, err := json.Marshal(p)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("<!-- planfi-escalation-provenance: %s -->", string(raw)), nil
}

func formatNullableInt(p *int) string {
	if p == nil {
		return "null"
	}
	return fmt.Sprintf("%d", *p)
}
