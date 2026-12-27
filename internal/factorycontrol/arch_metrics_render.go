package factorycontrol

import (
	"fmt"
	"math"
	"regexp"
	"strings"
	"time"
)

// Rendering bounds and cardinality ceiling for architectural metrics outputs (ADR-0003).
const (
	MaxArchMetricsPrometheusSeries    = 39
	defaultMaxArchMarkdownFieldBytes  = 240
	defaultMaxArchMarkdownMissingList = 20
)

var (
	archEmailRedactRe = regexp.MustCompile(`[A-Za-z0-9._%+\-]+@[A-Za-z0-9.\-]+\.[A-Za-z]{2,}`)
	archHomePathRe    = regexp.MustCompile(`(?:/Users/[A-Za-z0-9._-]+/[^\s,;]*|/home/[A-Za-z0-9._-]+/[^\s,;]*|[A-Za-z]:\\Users\\[A-Za-z0-9._-]+\\[^\s,;]*)`)
	archDBFileRe      = regexp.MustCompile(`(?i)\b[^\s/\\,;]+\.(?:sqlite3?|db)\b`)
)

// FormatArchMetricsPrometheus renders an ArchMetricsReport in bounded-cardinality
// Prometheus text exposition format (planfi_factory_arch_*, INV-0003-03).
//
// Invariants enforced:
//   - Hard mathematical ceiling of 39 total time series (strictly <= 40).
//   - Strictly static enum labels only; never emits issue/PR numbers, commit
//     SHAs, branch names, file paths, ADR IDs, author logins, error strings, or
//     titles as labels.
//   - Always emits all 6 planfi_factory_arch_evidence_complete{outcome="..."}
//     gauges (1 = complete, 0 = indeterminate).
//   - Omits indeterminate numeric series, null rates/ratios, and zero-sample or
//     indeterminate latency quantiles (never fabricating 0 for unknown values).
//   - Publishes planfi_factory_arch_corrective_ratio{metric="marker_only_share"}.
func FormatArchMetricsPrometheus(report ArchMetricsReport) string {
	var b strings.Builder

	ps := report.Outcomes.PostSpecRedesigns
	ss := report.Outcomes.SupersededSlices
	pc := report.Outcomes.PublicContractChurn
	dp := report.Outcomes.DuplicatePrimitives
	ac := report.Outcomes.ArchCorrectiveWork
	gl := report.Outcomes.GateLatencyAndOverhead

	psComplete := ps.EvidenceStatus == EvidenceStatusComplete
	ssComplete := ss.EvidenceStatus == EvidenceStatusComplete
	pcComplete := pc.EvidenceStatus == EvidenceStatusComplete && !pc.CommitsTruncated
	dpComplete := dp.EvidenceStatus == EvidenceStatusComplete
	acComplete := ac.EvidenceStatus == EvidenceStatusComplete
	glComplete := gl.EvidenceStatus == EvidenceStatusComplete

	// 1. planfi_factory_arch_evidence_complete (max 6 series; always emitted).
	b.WriteString("# HELP planfi_factory_arch_evidence_complete Whether evidence for an architectural governance outcome is complete (1) or indeterminate (0).\n")
	b.WriteString("# TYPE planfi_factory_arch_evidence_complete gauge\n")
	evidenceRows := []struct {
		outcome  string
		complete bool
	}{
		{"post_spec_redesigns", psComplete},
		{"superseded_slices", ssComplete},
		{"public_contract_churn", pcComplete},
		{"duplicate_primitives", dpComplete},
		{"arch_corrective_work", acComplete},
		{"gate_latency_and_overhead", glComplete},
	}
	for _, row := range evidenceRows {
		val := 0
		if row.complete {
			val = 1
		}
		fmt.Fprintf(&b, "planfi_factory_arch_evidence_complete{outcome=%q} %d\n", row.outcome, val)
	}

	// 2. planfi_factory_arch_post_spec_redesigns_total (max 4 series).
	if psComplete {
		var lines []string
		for _, item := range []struct {
			signal string
			val    *int
		}{
			{"arch_review_revise", ps.BySignal.ArchReviewRevise},
			{"stage_return_to_spec", ps.BySignal.StageReturnToSpec},
			{"escalation_replan_spec", ps.BySignal.EscalationReplanSpec},
			{"post_lock_digest_churn", ps.BySignal.PostLockDigestChurn},
		} {
			if item.val != nil {
				lines = append(lines, fmt.Sprintf("planfi_factory_arch_post_spec_redesigns_total{signal=%q} %d\n", item.signal, *item.val))
			}
		}
		writePromGaugeFamily(&b, "planfi_factory_arch_post_spec_redesigns_total",
			"Windowed count of post-spec-lock architectural redesign signals.", lines)

		// 3. planfi_factory_arch_post_spec_redesign_rate (max 1 series).
		if isFiniteFloatPtr(ps.RedesignRate) {
			writePromGaugeFamily(&b, "planfi_factory_arch_post_spec_redesign_rate",
				"Fraction of spec-locked issues experiencing at least one post-spec redesign in the window.",
				[]string{fmt.Sprintf("planfi_factory_arch_post_spec_redesign_rate %.4f\n", *ps.RedesignRate)})
		}
	}

	// 4. planfi_factory_arch_superseded_total (max 2 series).
	if ssComplete {
		var lines []string
		for _, item := range []struct {
			entity string
			val    *int
		}{
			{"slice", ss.SupersededSlicesCount},
			{"pr", ss.SupersededPRsCount},
		} {
			if item.val != nil {
				lines = append(lines, fmt.Sprintf("planfi_factory_arch_superseded_total{entity=%q} %d\n", item.entity, *item.val))
			}
		}
		writePromGaugeFamily(&b, "planfi_factory_arch_superseded_total",
			"Windowed count of superseded slices and superseded PRs excluding transient closures.", lines)

		// 5. planfi_factory_arch_superseded_slice_rate (max 1 series).
		if isFiniteFloatPtr(ss.SupersededRate) {
			writePromGaugeFamily(&b, "planfi_factory_arch_superseded_slice_rate",
				"Fraction of completed slices closed without merge due to supersession in the window.",
				[]string{fmt.Sprintf("planfi_factory_arch_superseded_slice_rate %.4f\n", *ss.SupersededRate)})
		}
	}

	// 6. planfi_factory_arch_contract_events_total (max 4 series).
	if pcComplete {
		var lines []string
		for _, item := range []struct {
			kind string
			val  *int
		}{
			{"additive_ops", pc.AdditiveOpsCount},
			{"modified_shipped_ops", pc.ModifiedShippedOpsCount},
			{"deprecated_ops_added", pc.DeprecatedOpsAddedCount},
			{"migration_rework_commits", pc.MigrationReworkCommitsCount},
		} {
			if item.val != nil {
				lines = append(lines, fmt.Sprintf("planfi_factory_arch_contract_events_total{kind=%q} %d\n", item.kind, *item.val))
			}
		}
		writePromGaugeFamily(&b, "planfi_factory_arch_contract_events_total",
			"Windowed count of additive public operations versus post-ship contract churn events.", lines)

		// 7. planfi_factory_arch_contract_churn_ratio (max 1 series).
		if isFiniteFloatPtr(pc.ContractChurnRatio) {
			writePromGaugeFamily(&b, "planfi_factory_arch_contract_churn_ratio",
				"Ratio of post-ship contract churn events to total contract surface changes in the window.",
				[]string{fmt.Sprintf("planfi_factory_arch_contract_churn_ratio %.4f\n", *pc.ContractChurnRatio)})
		}
	}

	// 8. planfi_factory_arch_duplicate_primitives (max 4 series).
	if dpComplete {
		var lines []string
		for _, item := range []struct {
			signal string
			val    *int
		}{
			{"deprecated_op_aliases", dp.DeprecatedOpAliasesCount},
			{"banned_pattern_declarations", dp.BannedPatternDeclarationsCount},
			{"duplicate_op_names", dp.DuplicateOpNamesCount},
			{"tracked_cohesion_remediations", dp.TrackedCohesionRemediationsCount},
		} {
			if item.val != nil {
				lines = append(lines, fmt.Sprintf("planfi_factory_arch_duplicate_primitives{primitive_signal=%q} %d\n", item.signal, *item.val))
			}
		}
		writePromGaugeFamily(&b, "planfi_factory_arch_duplicate_primitives",
			"Count-only longitudinal structural duplicate-primitive and cohesion signals.", lines)
	}

	// 9. planfi_factory_arch_corrective_total (max 3 series) & 10. planfi_factory_arch_corrective_ratio (max 2 series).
	if acComplete {
		var countLines []string
		for _, item := range []struct {
			source string
			val    *int
		}{
			{"verified_slice", ac.ArchCorrectiveSlicesCount},
			{"remediation_marker", ac.ArchRemediationIssuesCount},
			{"excluded_routine_bug", ac.ExcludedRoutineBugFixesCount},
		} {
			if item.val != nil {
				countLines = append(countLines, fmt.Sprintf("planfi_factory_arch_corrective_total{source=%q} %d\n", item.source, *item.val))
			}
		}
		writePromGaugeFamily(&b, "planfi_factory_arch_corrective_total",
			"Windowed count of architecture-attributed corrective work and excluded routine bug fixes.", countLines)

		var ratioLines []string
		for _, item := range []struct {
			metric string
			val    *float64
		}{
			{"arch_share", ac.ArchCorrectiveShare},
			{"marker_only_share", ac.MarkerOnlyArchCorrectiveShare},
		} {
			if isFiniteFloatPtr(item.val) {
				ratioLines = append(ratioLines, fmt.Sprintf("planfi_factory_arch_corrective_ratio{metric=%q} %.4f\n", item.metric, *item.val))
			}
		}
		writePromGaugeFamily(&b, "planfi_factory_arch_corrective_ratio",
			"Architecture corrective share of corrective slices and marker-only anti-gaming share.", ratioLines)
	}

	// 11. planfi_factory_arch_gate_latency_seconds (max 6 series; median 0.5 and p95 0.95 only).
	var latencyLines []string
	for _, st := range []struct {
		stage string
		q     GateLatencyQuantiles
	}{
		{"arch-review", gl.ArchReviewDwellSeconds},
		{"verify", gl.VerifyDwellSeconds},
		{"controller_queue_wait", gl.ControllerQueueWaitSeconds},
	} {
		if st.q.EvidenceStatus != EvidenceStatusComplete || st.q.SampleCount == nil || *st.q.SampleCount <= 0 {
			continue
		}
		if isFiniteFloatPtr(st.q.MedianSeconds) {
			latencyLines = append(latencyLines, fmt.Sprintf("planfi_factory_arch_gate_latency_seconds{stage=%q,quantile=\"0.5\"} %.4f\n", st.stage, *st.q.MedianSeconds))
		}
		if isFiniteFloatPtr(st.q.P95Seconds) {
			latencyLines = append(latencyLines, fmt.Sprintf("planfi_factory_arch_gate_latency_seconds{stage=%q,quantile=\"0.95\"} %.4f\n", st.stage, *st.q.P95Seconds))
		}
	}
	writePromGaugeFamily(&b, "planfi_factory_arch_gate_latency_seconds",
		"Deterministic R-7 gate dwell and controller queue wait latency quantiles in seconds.", latencyLines)

	// 12. planfi_factory_arch_gate_decisions_total (max 3 series) & 13. planfi_factory_arch_gate_rate (max 2 series).
	if glComplete {
		var decisionLines []string
		for _, item := range []struct {
			kind string
			val  *int
		}{
			{"triggered", gl.ArchGateTriggeredCount},
			{"exemption", gl.ArchGateExemptionCount},
			{"low_risk_routine_trigger", gl.LowRiskRoutineTriggerCount},
		} {
			if item.val != nil {
				decisionLines = append(decisionLines, fmt.Sprintf("planfi_factory_arch_gate_decisions_total{kind=%q} %d\n", item.kind, *item.val))
			}
		}
		writePromGaugeFamily(&b, "planfi_factory_arch_gate_decisions_total",
			"Windowed count of architecture review gate triggers, exemptions, and low-risk routine triggers.", decisionLines)

		var rateLines []string
		for _, item := range []struct {
			metric string
			val    *float64
		}{
			{"trigger_rate", gl.ArchGateTriggerRate},
			{"low_risk_routine_trigger_rate", gl.LowRiskRoutineTriggerRate},
		} {
			if isFiniteFloatPtr(item.val) {
				rateLines = append(rateLines, fmt.Sprintf("planfi_factory_arch_gate_rate{metric=%q} %.4f\n", item.metric, *item.val))
			}
		}
		writePromGaugeFamily(&b, "planfi_factory_arch_gate_rate",
			"Architecture review gate trigger rate and ADR-0000 Trigger #3 low-risk routine trigger rate.", rateLines)
	}

	return b.String()
}

func writePromGaugeFamily(b *strings.Builder, name, help string, lines []string) {
	if len(lines) == 0 {
		return
	}
	fmt.Fprintf(b, "# HELP %s %s\n", name, help)
	fmt.Fprintf(b, "# TYPE %s gauge\n", name)
	for _, line := range lines {
		b.WriteString(line)
	}
}

func isFiniteFloatPtr(v *float64) bool {
	return v != nil && !math.IsNaN(*v) && !math.IsInf(*v, 0)
}

// FormatArchMetricsMarkdown renders a deterministic, redacted, and
// HTML/Markdown-escaped summary of an ArchMetricsReport covering all 6 outcomes,
// anti-gaming disclosures, ADR-0000 Reconsideration Trigger #3 status, and
// missing-evidence disclosures with zero raw comment text, secrets, emails, or
// household data (INV-0003-06).
func FormatArchMetricsMarkdown(report ArchMetricsReport) string {
	var b strings.Builder

	ps := report.Outcomes.PostSpecRedesigns
	ss := report.Outcomes.SupersededSlices
	pc := report.Outcomes.PublicContractChurn
	dp := report.Outcomes.DuplicatePrimitives
	ac := report.Outcomes.ArchCorrectiveWork
	gl := report.Outcomes.GateLatencyAndOverhead

	b.WriteString("# Architectural Metrics Evaluation (`" + formatArchMarkdownText(report.Schema) + "`)\n\n")
	fmt.Fprintf(&b, "- **Repository:** `%s`\n", formatArchMarkdownText(report.Repository))
	fmt.Fprintf(&b, "- **Window:** `%s` to `%s` (`%d` days)\n",
		formatArchTimestamp(report.Window.Start),
		formatArchTimestamp(report.Window.End),
		report.Window.Days,
	)
	fmt.Fprintf(&b, "- **Dry Run:** `%t`\n", report.DryRun)
	fmt.Fprintf(&b, "- **Overall Evidence Status:** `%s`\n", formatArchMarkdownText(report.EvidenceStatus))
	fmt.Fprintf(&b, "- **Ignored Untrusted Events:** `%d`\n", report.IgnoredUntrustedEvents)
	if len(report.MissingEvidence) > 0 {
		fmt.Fprintf(&b, "- **Overall Missing Evidence:** %s\n", formatArchCodeList(report.MissingEvidence))
	} else {
		b.WriteString("- **Overall Missing Evidence:** none\n")
	}
	b.WriteByte('\n')

	// 1. Outcome Summary Table covering all 6 outcomes.
	b.WriteString("## Outcome Summary\n\n")
	b.WriteString("| Outcome | Evidence | Primary Count | Rate / Ratio | Missing Evidence |\n")
	b.WriteString("| --- | --- | --- | --- | --- |\n")
	fmt.Fprintf(&b, "| `post_spec_redesigns` | `%s` | `%s` (affected=`%s` / denom=`%s`) | `%s` | %s |\n",
		formatArchMarkdownText(ps.EvidenceStatus),
		formatNullableInt(ps.TotalCount),
		formatNullableInt(ps.AffectedIssuesCount),
		formatNullableInt(ps.SpecLockedIssuesDenominator),
		formatNullableFloat(ps.RedesignRate),
		formatArchMissingCell(ps.MissingEvidence),
	)
	fmt.Fprintf(&b, "| `superseded_slices` | `%s` | slices=`%s`, prs=`%s` (denom=`%s`) | `%s` | %s |\n",
		formatArchMarkdownText(ss.EvidenceStatus),
		formatNullableInt(ss.SupersededSlicesCount),
		formatNullableInt(ss.SupersededPRsCount),
		formatNullableInt(ss.CompletedSlicesDenominator),
		formatNullableFloat(ss.SupersededRate),
		formatArchMissingCell(ss.MissingEvidence),
	)
	fmt.Fprintf(&b, "| `public_contract_churn` | `%s` | additive=`%s`, mod_ops=`%s`, dep_ops=`%s`, mig_rework=`%s` | `%s` | %s |\n",
		formatArchMarkdownText(pc.EvidenceStatus),
		formatNullableInt(pc.AdditiveOpsCount),
		formatNullableInt(pc.ModifiedShippedOpsCount),
		formatNullableInt(pc.DeprecatedOpsAddedCount),
		formatNullableInt(pc.MigrationReworkCommitsCount),
		formatNullableFloat(pc.ContractChurnRatio),
		formatArchMissingCell(pc.MissingEvidence),
	)
	fmt.Fprintf(&b, "| `duplicate_primitives` | `%s` | dep_aliases=`%s`, banned=`%s`, dup_ops=`%s`, coh=`%s` | `n/a` | %s |\n",
		formatArchMarkdownText(dp.EvidenceStatus),
		formatNullableInt(dp.DeprecatedOpAliasesCount),
		formatNullableInt(dp.BannedPatternDeclarationsCount),
		formatNullableInt(dp.DuplicateOpNamesCount),
		formatNullableInt(dp.TrackedCohesionRemediationsCount),
		formatArchMissingCell(dp.MissingEvidence),
	)
	fmt.Fprintf(&b, "| `arch_corrective_work` | `%s` | slices=`%s`, markers=`%s`, total=`%s` (corr_slices=`%s`) | `%s` | %s |\n",
		formatArchMarkdownText(ac.EvidenceStatus),
		formatNullableInt(ac.ArchCorrectiveSlicesCount),
		formatNullableInt(ac.ArchRemediationIssuesCount),
		formatNullableInt(ac.TotalArchCorrectiveItemsCount),
		formatNullableInt(ac.TotalCorrectiveSlicesCount),
		formatNullableFloat(ac.ArchCorrectiveShare),
		formatArchMissingCell(ac.MissingEvidence),
	)
	fmt.Fprintf(&b, "| `gate_latency_and_overhead` | `%s` | triggered=`%s`, exemptions=`%s`, low_risk=`%s` (denom=`%s`) | `%s` | %s |\n",
		formatArchMarkdownText(gl.EvidenceStatus),
		formatNullableInt(gl.ArchGateTriggeredCount),
		formatNullableInt(gl.ArchGateExemptionCount),
		formatNullableInt(gl.LowRiskRoutineTriggerCount),
		formatNullableInt(gl.SpecEvaluatedIssuesDenominator),
		formatNullableFloat(gl.ArchGateTriggerRate),
		formatArchMissingCell(gl.MissingEvidence),
	)
	b.WriteByte('\n')

	// 2. Outcome Details (signals, contract churn anchor, and corrective breakdown).
	b.WriteString("## Outcome Details\n\n")
	b.WriteString("### Post-Spec Redesign Signals\n\n")
	b.WriteString("| Signal | Count |\n")
	b.WriteString("| --- | --- |\n")
	fmt.Fprintf(&b, "| `arch_review_revise` | `%s` |\n", formatNullableInt(ps.BySignal.ArchReviewRevise))
	fmt.Fprintf(&b, "| `stage_return_to_spec` | `%s` |\n", formatNullableInt(ps.BySignal.StageReturnToSpec))
	fmt.Fprintf(&b, "| `escalation_replan_spec` | `%s` |\n", formatNullableInt(ps.BySignal.EscalationReplanSpec))
	fmt.Fprintf(&b, "| `post_lock_digest_churn` | `%s` |\n", formatNullableInt(ps.BySignal.PostLockDigestChurn))
	b.WriteByte('\n')

	b.WriteString("### Public Contract Churn & Shipped Anchor\n\n")
	anchorSource := formatArchMarkdownOrNone(pc.ShippedAnchorSource)
	anchorRef := formatArchMarkdownOrNone(pc.ShippedAnchorRef)
	anchorSHA := formatArchMarkdownOrNone(pc.ShippedAnchorSHA)
	fmt.Fprintf(&b, "- **Shipped Anchor:** source=`%s`, ref=`%s`, sha=`%s`\n", anchorSource, anchorRef, anchorSHA)
	fmt.Fprintf(&b, "- **Commits:** analyzed=`%s`, truncated=`%t`, rename_only_ops_moves=`%s`, adr_revisions=`%s`\n\n",
		formatNullableInt(pc.CommitsAnalyzed),
		pc.CommitsTruncated,
		formatNullableInt(pc.RenameOnlyOpsMovesCount),
		formatNullableInt(pc.ADRRevisionsCount),
	)

	b.WriteString("### Gate Latency Quantiles (Seconds)\n\n")
	b.WriteString("| Stage | Evidence | Samples | In Progress | Invalid Intervals | Median (s) | P95 (s) | Max (s) | Missing Evidence |\n")
	b.WriteString("| --- | --- | --- | --- | --- | --- | --- | --- | --- |\n")
	for _, st := range []struct {
		stage string
		q     GateLatencyQuantiles
	}{
		{"arch-review", gl.ArchReviewDwellSeconds},
		{"verify", gl.VerifyDwellSeconds},
		{"controller_queue_wait", gl.ControllerQueueWaitSeconds},
	} {
		fmt.Fprintf(&b, "| `%s` | `%s` | `%s` | `%s` | `%d` | `%s` | `%s` | `%s` | %s |\n",
			st.stage,
			formatArchMarkdownText(st.q.EvidenceStatus),
			formatNullableInt(st.q.SampleCount),
			formatNullableInt(st.q.InProgressCount),
			st.q.IgnoredInvalidIntervals,
			formatNullableFloat(st.q.MedianSeconds),
			formatNullableFloat(st.q.P95Seconds),
			formatNullableFloat(st.q.MaxSeconds),
			formatArchMissingCell(st.q.MissingEvidence),
		)
	}
	b.WriteByte('\n')

	// 3. ADR-0000 Trigger #3 Status.
	b.WriteString("## ADR-0000 Trigger #3 Status\n\n")
	trigger3Status := "indeterminate"
	trigger3Note := "Insufficient complete evidence to evaluate mandatory architecture triggers on low-risk routine changes."
	if gl.EvidenceStatus == EvidenceStatusComplete && gl.LowRiskRoutineTriggerCount != nil {
		if *gl.LowRiskRoutineTriggerCount > 0 {
			trigger3Status = "triggered"
			trigger3Note = "Mandatory architecture gate fired on low-risk routine change(s); review ADR-0000 Reconsideration Trigger #3."
		} else {
			trigger3Status = "ok"
			trigger3Note = "Zero mandatory architecture gate triggers observed on low-risk routine changes in this window."
		}
	}
	fmt.Fprintf(&b, "- **Status:** `%s` — %s\n", trigger3Status, trigger3Note)
	fmt.Fprintf(&b, "- **Gate Decisions:** triggered=`%s`, exemptions=`%s`, evaluated_denominator=`%s`, trigger_rate=`%s`\n",
		formatNullableInt(gl.ArchGateTriggeredCount),
		formatNullableInt(gl.ArchGateExemptionCount),
		formatNullableInt(gl.SpecEvaluatedIssuesDenominator),
		formatNullableFloat(gl.ArchGateTriggerRate),
	)
	fmt.Fprintf(&b, "- **Low-Risk Routine Triggers:** count=`%s`, rate=`%s`\n\n",
		formatNullableInt(gl.LowRiskRoutineTriggerCount),
		formatNullableFloat(gl.LowRiskRoutineTriggerRate),
	)

	// 4. Anti-Gaming & Missing-Evidence Disclosures.
	b.WriteString("## Anti-Gaming & Missing-Evidence Disclosures\n\n")
	b.WriteString("| Disclosure Metric | Value | Purpose |\n")
	b.WriteString("| --- | --- | --- |\n")
	fmt.Fprintf(&b, "| `marker_only_arch_corrective_share` | `%s` | Share of architecture corrective items relying solely on standalone remediation markers (ADR-0003 Trigger #2 threshold: 0.50) |\n",
		formatNullableFloat(ac.MarkerOnlyArchCorrectiveShare))
	fmt.Fprintf(&b, "| `adr_invariant_gap_count` | `%s` | Verified ADR invariant gaps across parent completeness reports and corrective slices |\n",
		formatNullableInt(ac.ADRInvariantGapCount))
	fmt.Fprintf(&b, "| `excluded_routine_bug_fixes_count` | `%s` | Routine bug/CI/non-architecture fixes excluded from architecture corrective counts |\n",
		formatNullableInt(ac.ExcludedRoutineBugFixesCount))
	fmt.Fprintf(&b, "| `excluded_transient_prs_count` | `%s` | Transient infra/quota PR closures excluded from superseded slice counts |\n",
		formatNullableInt(ss.ExcludedTransientPRsCount))
	fmt.Fprintf(&b, "| `ignored_untrusted_events` | `%d` | Untrusted actor comments/events and fork/cross-repo PRs ignored |\n",
		report.IgnoredUntrustedEvents)
	b.WriteByte('\n')

	if ac.EvidenceStatus == EvidenceStatusComplete && isFiniteFloatPtr(ac.MarkerOnlyArchCorrectiveShare) && *ac.MarkerOnlyArchCorrectiveShare > 0.50 {
		b.WriteString("- **Anti-Gaming Notice:** `marker_only_arch_corrective_share` exceeds `0.50` in this window (monitor per ADR-0003 Reconsideration Trigger #2).\n")
	}

	b.WriteString("### Missing-Evidence Disclosures\n\n")
	missingSections := []struct {
		scope   string
		missing []string
	}{
		{"overall", report.MissingEvidence},
		{"post_spec_redesigns", ps.MissingEvidence},
		{"superseded_slices", ss.MissingEvidence},
		{"public_contract_churn", pc.MissingEvidence},
		{"duplicate_primitives", dp.MissingEvidence},
		{"arch_corrective_work", ac.MissingEvidence},
		{"gate_latency_and_overhead", gl.MissingEvidence},
		{"gate_latency.arch-review", gl.ArchReviewDwellSeconds.MissingEvidence},
		{"gate_latency.verify", gl.VerifyDwellSeconds.MissingEvidence},
		{"gate_latency.controller_queue_wait", gl.ControllerQueueWaitSeconds.MissingEvidence},
	}
	anyMissing := false
	for _, sec := range missingSections {
		if len(sec.missing) == 0 {
			continue
		}
		anyMissing = true
		fmt.Fprintf(&b, "- `%s`: %s\n", sec.scope, formatArchCodeList(sec.missing))
	}
	if !anyMissing {
		b.WriteString("- None (all outcomes and latency stages have complete evidence).\n")
	}

	return b.String()
}

func formatArchTimestamp(t time.Time) string {
	if t.IsZero() {
		return "none"
	}
	return t.UTC().Format(time.RFC3339)
}

func formatNullableFloat(p *float64) string {
	if !isFiniteFloatPtr(p) {
		return "null"
	}
	return fmt.Sprintf("%.4f", *p)
}

func formatArchMarkdownOrNone(raw string) string {
	if strings.TrimSpace(raw) == "" {
		return "none"
	}
	return formatArchMarkdownText(raw)
}

func formatArchMissingCell(items []string) string {
	if len(items) == 0 {
		return "none"
	}
	return formatArchCodeList(items)
}

func formatArchCodeList(items []string) string {
	limit := len(items)
	if limit > defaultMaxArchMarkdownMissingList {
		limit = defaultMaxArchMarkdownMissingList
	}
	parts := make([]string, 0, limit+1)
	for i := 0; i < limit; i++ {
		parts = append(parts, "`"+formatArchMarkdownText(items[i])+"`")
	}
	if len(items) > limit {
		parts = append(parts, fmt.Sprintf("... (%d more)", len(items)-limit))
	}
	return strings.Join(parts, ", ")
}

// formatArchMarkdownText applies fail-closed secret sanitization, email and
// personal-path redaction, single-line collapsing, UTF-8-safe bounding, and
// HTML/Markdown escaping.
func formatArchMarkdownText(raw string) string {
	sanitized, err := SanitizeDiagnosticTail(raw, SanitizeDiagnosticOptions{
		MaxBytes: DefaultMaxArtifactBytes,
	})
	if err != nil {
		return escapeRolloutMarkdown(diagnosticRedactedPlaceholder)
	}
	s := sanitized.Content
	s = archEmailRedactRe.ReplaceAllString(s, diagnosticRedactedPlaceholder)
	s = archHomePathRe.ReplaceAllString(s, diagnosticRedactedPlaceholder)
	s = archDBFileRe.ReplaceAllString(s, diagnosticRedactedPlaceholder)
	collapsed := collapseSingleLine(s)
	if len(collapsed) > defaultMaxArchMarkdownFieldBytes {
		collapsed = truncateUTF8(collapsed, defaultMaxArchMarkdownFieldBytes-3) + "..."
	}
	return escapeRolloutMarkdown(collapsed)
}
