package factorycontrol

import (
	"regexp"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

// allowedArchPromMetrics maps each legal planfi_factory_arch_* metric name to
// its exact static enum allowlist for every permitted label key.
var allowedArchPromMetrics = map[string]map[string]map[string]bool{
	"planfi_factory_arch_evidence_complete": {
		"outcome": {
			"post_spec_redesigns":       true,
			"superseded_slices":         true,
			"public_contract_churn":     true,
			"duplicate_primitives":      true,
			"arch_corrective_work":      true,
			"gate_latency_and_overhead": true,
		},
	},
	"planfi_factory_arch_post_spec_redesigns_total": {
		"signal": {
			"arch_review_revise":     true,
			"stage_return_to_spec":   true,
			"escalation_replan_spec": true,
			"post_lock_digest_churn": true,
		},
	},
	"planfi_factory_arch_post_spec_redesign_rate": {},
	"planfi_factory_arch_superseded_total": {
		"entity": {
			"slice": true,
			"pr":    true,
		},
	},
	"planfi_factory_arch_superseded_slice_rate": {},
	"planfi_factory_arch_contract_events_total": {
		"kind": {
			"additive_ops":             true,
			"modified_shipped_ops":     true,
			"deprecated_ops_added":     true,
			"migration_rework_commits": true,
		},
	},
	"planfi_factory_arch_contract_churn_ratio": {},
	"planfi_factory_arch_duplicate_primitives": {
		"primitive_signal": {
			"deprecated_op_aliases":         true,
			"banned_pattern_declarations":   true,
			"duplicate_op_names":            true,
			"tracked_cohesion_remediations": true,
		},
	},
	"planfi_factory_arch_corrective_total": {
		"source": {
			"verified_slice":       true,
			"remediation_marker":   true,
			"excluded_routine_bug": true,
		},
	},
	"planfi_factory_arch_corrective_ratio": {
		"metric": {
			"arch_share":        true,
			"marker_only_share": true,
		},
	},
	"planfi_factory_arch_gate_latency_seconds": {
		"stage": {
			"arch-review":           true,
			"verify":                true,
			"controller_queue_wait": true,
		},
		"quantile": {
			"0.5":  true,
			"0.95": true,
		},
	},
	"planfi_factory_arch_gate_decisions_total": {
		"kind": {
			"triggered":                true,
			"exemption":                true,
			"low_risk_routine_trigger": true,
		},
	},
	"planfi_factory_arch_gate_rate": {
		"metric": {
			"trigger_rate":                  true,
			"low_risk_routine_trigger_rate": true,
		},
	},
}

var promSampleLineRe = regexp.MustCompile(`^([a-zA-Z_:][a-zA-Z0-9_:]*)(?:\{([^}]*)\})?\s+([0-9]+(?:\.[0-9]+)?)$`)
var promLabelPairRe = regexp.MustCompile(`^([a-zA-Z_][a-zA-Z0-9_]*)="([^"]*)"$`)

// assertArchPrometheusContract parses every line of Prometheus exposition
// output and enforces INV-0003-03:
//   - UTF-8, LF-only
//   - <= 39 total time series (strictly <= 40)
//   - all 6 planfi_factory_arch_evidence_complete gauges always present
//   - every metric name and label key/value strictly in static enum allowlist
//   - no duplicate time series
func assertArchPrometheusContract(t *testing.T, prom string) map[string]string {
	t.Helper()
	if !utf8.ValidString(prom) {
		t.Fatalf("prometheus output is not valid UTF-8")
	}
	if strings.Contains(prom, "\r\n") {
		t.Fatalf("prometheus output must use LF-only line endings")
	}

	series := make(map[string]string)
	evidenceOutcomes := make(map[string]string)

	for _, line := range strings.Split(strings.TrimSuffix(prom, "\n"), "\n") {
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "# HELP ") || strings.HasPrefix(line, "# TYPE ") {
			fields := strings.Fields(line)
			if len(fields) < 4 {
				t.Fatalf("malformed Prometheus metadata line: %q", line)
			}
			metric := fields[2]
			if _, ok := allowedArchPromMetrics[metric]; !ok {
				t.Fatalf("unexpected Prometheus metadata metric %q", metric)
			}
			if strings.HasPrefix(line, "# TYPE ") && fields[3] != "gauge" {
				t.Fatalf("expected gauge TYPE for %s, got %q", metric, fields[3])
			}
			continue
		}

		m := promSampleLineRe.FindStringSubmatch(line)
		if m == nil {
			t.Fatalf("invalid Prometheus sample line: %q", line)
		}
		metric, rawLabels, val := m[1], m[2], m[3]
		if !strings.HasPrefix(metric, "planfi_factory_arch_") {
			t.Fatalf("metric %q lacks planfi_factory_arch_ prefix", metric)
		}
		allowedLabels, ok := allowedArchPromMetrics[metric]
		if !ok {
			t.Fatalf("metric %q not in static allowlist", metric)
		}

		seenLabelKeys := make(map[string]string)
		if rawLabels != "" {
			for _, part := range strings.Split(rawLabels, ",") {
				lm := promLabelPairRe.FindStringSubmatch(part)
				if lm == nil {
					t.Fatalf("malformed label pair %q in line %q", part, line)
				}
				lk, lv := lm[1], lm[2]
				allowedVals, keyOK := allowedLabels[lk]
				if !keyOK {
					t.Fatalf("forbidden/dynamic label key %q on metric %q (line %q)", lk, metric, line)
				}
				if !allowedVals[lv] {
					t.Fatalf("forbidden/dynamic label value %q for %s{%s=...} (line %q)", lv, metric, lk, line)
				}
				if _, dup := seenLabelKeys[lk]; dup {
					t.Fatalf("duplicate label key %q in line %q", lk, line)
				}
				seenLabelKeys[lk] = lv
			}
		}
		if len(seenLabelKeys) != len(allowedLabels) {
			t.Fatalf("metric %q label count = %d, want %d (line %q)", metric, len(seenLabelKeys), len(allowedLabels), line)
		}

		seriesKey := metric
		if rawLabels != "" {
			seriesKey += "{" + rawLabels + "}"
		}
		if _, dup := series[seriesKey]; dup {
			t.Fatalf("duplicate Prometheus series %q", seriesKey)
		}
		series[seriesKey] = val

		if metric == "planfi_factory_arch_evidence_complete" {
			evidenceOutcomes[seenLabelKeys["outcome"]] = val
		}
	}

	if len(series) > MaxArchMetricsPrometheusSeries || len(series) > 40 {
		t.Fatalf("Prometheus series count %d exceeds hard ceiling %d (<=40)", len(series), MaxArchMetricsPrometheusSeries)
	}
	if len(evidenceOutcomes) != 6 {
		t.Fatalf("expected all 6 planfi_factory_arch_evidence_complete gauges, got %d: %v", len(evidenceOutcomes), evidenceOutcomes)
	}
	return series
}

func fullSyntheticArchMetricsReport() ArchMetricsReport {
	start := time.Date(2026, 11, 24, 0, 0, 0, 0, time.UTC)
	end := time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)
	return ArchMetricsReport{
		Schema:                 FactoryArchMetricsSchemaV1,
		DryRun:                 true,
		Repository:             "synthetic/planfi-cli",
		Window:                 ArchMetricsWindow{Start: start, End: end, Days: 30},
		EvidenceStatus:         EvidenceStatusComplete,
		MissingEvidence:        []string{},
		IgnoredUntrustedEvents: 2,
		Outcomes: ArchMetricsOutcomes{
			PostSpecRedesigns: PostSpecRedesignsOutcome{
				EvidenceStatus:  EvidenceStatusComplete,
				MissingEvidence: []string{},
				TotalCount:      intPtr(4),
				BySignal: PostSpecRedesignSignals{
					ArchReviewRevise:     intPtr(1),
					StageReturnToSpec:    intPtr(1),
					EscalationReplanSpec: intPtr(1),
					PostLockDigestChurn:  intPtr(1),
				},
				AffectedIssuesCount:         intPtr(3),
				SpecLockedIssuesDenominator: intPtr(6),
				RedesignRate:                float64Ptr(0.5),
			},
			SupersededSlices: SupersededSlicesOutcome{
				EvidenceStatus:             EvidenceStatusComplete,
				MissingEvidence:            []string{},
				SupersededPRsCount:         intPtr(2),
				SupersededSlicesCount:      intPtr(1),
				CompletedSlicesDenominator: intPtr(5),
				SupersededRate:             float64Ptr(0.2),
				ExcludedTransientPRsCount:  intPtr(1),
			},
			PublicContractChurn: PublicContractChurnOutcome{
				EvidenceStatus:              EvidenceStatusComplete,
				MissingEvidence:             []string{},
				ShippedAnchorRef:            "v0.1.0-rc.28",
				ShippedAnchorSHA:            "1111111111111111111111111111111111111111",
				ShippedAnchorSource:         ShippedAnchorSourceLatestReleaseTagBeforeSince,
				CommitsAnalyzed:             intPtr(7),
				CommitsTruncated:            false,
				AdditiveOpsCount:            intPtr(3),
				ModifiedShippedOpsCount:     intPtr(1),
				DeprecatedOpsAddedCount:     intPtr(1),
				MigrationReworkCommitsCount: intPtr(1),
				RenameOnlyOpsMovesCount:     intPtr(1),
				ADRRevisionsCount:           intPtr(1),
				ContractChurnRatio:          float64Ptr(0.5),
			},
			DuplicatePrimitives: DuplicatePrimitivesOutcome{
				EvidenceStatus:                   EvidenceStatusComplete,
				MissingEvidence:                  []string{},
				DeprecatedOpAliasesCount:         intPtr(8),
				BannedPatternDeclarationsCount:   intPtr(0),
				DuplicateOpNamesCount:            intPtr(0),
				TrackedCohesionRemediationsCount: intPtr(4),
			},
			ArchCorrectiveWork: ArchCorrectiveWorkOutcome{
				EvidenceStatus:                EvidenceStatusComplete,
				MissingEvidence:               []string{},
				ArchCorrectiveSlicesCount:     intPtr(1),
				ArchRemediationIssuesCount:    intPtr(2),
				TotalArchCorrectiveItemsCount: intPtr(3),
				TotalCorrectiveSlicesCount:    intPtr(2),
				ArchCorrectiveShare:           float64Ptr(0.5),
				MarkerOnlyArchCorrectiveShare: float64Ptr(0.6667),
				ADRInvariantGapCount:          intPtr(2),
				ExcludedRoutineBugFixesCount:  intPtr(4),
			},
			GateLatencyAndOverhead: GateLatencyAndOverheadOutcome{
				EvidenceStatus:  EvidenceStatusComplete,
				MissingEvidence: []string{},
				ArchReviewDwellSeconds: GateLatencyQuantiles{
					EvidenceStatus:          EvidenceStatusComplete,
					MissingEvidence:         []string{},
					SampleCount:             intPtr(4),
					InProgressCount:         intPtr(1),
					IgnoredInvalidIntervals: 0,
					MedianSeconds:           float64Ptr(210),
					P95Seconds:              float64Ptr(810),
					MaxSeconds:              float64Ptr(900),
				},
				VerifyDwellSeconds: GateLatencyQuantiles{
					EvidenceStatus:          EvidenceStatusComplete,
					MissingEvidence:         []string{},
					SampleCount:             intPtr(2),
					InProgressCount:         intPtr(0),
					IgnoredInvalidIntervals: 0,
					MedianSeconds:           float64Ptr(150),
					P95Seconds:              float64Ptr(195),
					MaxSeconds:              float64Ptr(200),
				},
				ControllerQueueWaitSeconds: GateLatencyQuantiles{
					EvidenceStatus:          EvidenceStatusComplete,
					MissingEvidence:         []string{},
					SampleCount:             intPtr(3),
					InProgressCount:         intPtr(0),
					IgnoredInvalidIntervals: 0,
					MedianSeconds:           float64Ptr(45),
					P95Seconds:              float64Ptr(85.5),
					MaxSeconds:              float64Ptr(90),
				},
				ArchGateTriggeredCount:         intPtr(6),
				ArchGateExemptionCount:         intPtr(1),
				SpecEvaluatedIssuesDenominator: intPtr(20),
				ArchGateTriggerRate:            float64Ptr(0.3),
				LowRiskRoutineTriggerCount:     intPtr(1),
				LowRiskRoutineTriggerRate:      float64Ptr(0.1667),
			},
		},
	}
}

func TestArchMetricsRenderAndPrivacyPrometheusCeilingAndAllowlist(t *testing.T) {
	rep := fullSyntheticArchMetricsReport()
	prom1 := FormatArchMetricsPrometheus(rep)
	prom2 := FormatArchMetricsPrometheus(rep)
	if prom1 != prom2 {
		t.Fatalf("FormatArchMetricsPrometheus is non-deterministic")
	}

	series := assertArchPrometheusContract(t, prom1)
	if len(series) != MaxArchMetricsPrometheusSeries {
		t.Fatalf("fully populated report emitted %d series, want exact ceiling %d", len(series), MaxArchMetricsPrometheusSeries)
	}

	// Verify marker_only_share is published and max_seconds is omitted from Prometheus.
	if got := series[`planfi_factory_arch_corrective_ratio{metric="marker_only_share"}`]; got != "0.6667" {
		t.Fatalf("marker_only_share = %q, want 0.6667", got)
	}
	if strings.Contains(prom1, `quantile="max"`) {
		t.Fatalf("Prometheus output must omit max quantile (stays in JSON/Markdown):\n%s", prom1)
	}

	// Verify dynamic/sensitive fields in the report NEVER appear in Prometheus output.
	for _, forbidden := range []string{
		"synthetic/planfi-cli",
		"v0.1.0-rc.28",
		"1111111111111111111111111111111111111111",
		"ADR-0003",
	} {
		if strings.Contains(prom1, forbidden) {
			t.Fatalf("Prometheus output leaked forbidden token %q:\n%s", forbidden, prom1)
		}
	}
}

func TestArchMetricsRenderAndPrivacyPrometheusIndeterminateAndNullOmission(t *testing.T) {
	start := time.Date(2026, 11, 24, 0, 0, 0, 0, time.UTC)
	end := time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)

	// 1. All outcomes indeterminate: ONLY the 6 evidence_complete gauges (value 0)
	//    may be emitted; zero indeterminate numeric series.
	indet := ArchMetricsReport{
		Schema:          FactoryArchMetricsSchemaV1,
		DryRun:          true,
		Repository:      "synthetic/secret-repo-ghp_abcdefghijklmnopqrstuvwxyz1234567890",
		Window:          ArchMetricsWindow{Start: start, End: end, Days: 30},
		EvidenceStatus:  EvidenceStatusIndeterminate,
		MissingEvidence: []string{"issues_incomplete", "git_history:commits_truncated"},
		Outcomes: ArchMetricsOutcomes{
			PostSpecRedesigns:      PostSpecRedesignsOutcome{EvidenceStatus: EvidenceStatusIndeterminate, MissingEvidence: []string{"issues_incomplete"}},
			SupersededSlices:       SupersededSlicesOutcome{EvidenceStatus: EvidenceStatusIndeterminate, MissingEvidence: []string{"pull_requests_incomplete"}},
			PublicContractChurn:    PublicContractChurnOutcome{EvidenceStatus: EvidenceStatusIndeterminate, CommitsTruncated: true, CommitsAnalyzed: intPtr(2), MissingEvidence: []string{"git_history:commits_truncated"}},
			DuplicatePrimitives:    DuplicatePrimitivesOutcome{EvidenceStatus: EvidenceStatusIndeterminate, MissingEvidence: []string{"structural_duplicate_scan:not_provided"}},
			ArchCorrectiveWork:     ArchCorrectiveWorkOutcome{EvidenceStatus: EvidenceStatusIndeterminate, MissingEvidence: []string{"issues_incomplete"}},
			GateLatencyAndOverhead: GateLatencyAndOverheadOutcome{EvidenceStatus: EvidenceStatusIndeterminate, MissingEvidence: []string{"issues_incomplete"}},
		},
	}

	promIndet := FormatArchMetricsPrometheus(indet)
	seriesIndet := assertArchPrometheusContract(t, promIndet)
	if len(seriesIndet) != 6 {
		t.Fatalf("all-indeterminate report emitted %d series, want exactly 6 evidence_complete gauges:\n%s", len(seriesIndet), promIndet)
	}
	for k, v := range seriesIndet {
		if !strings.HasPrefix(k, "planfi_factory_arch_evidence_complete{") || v != "0" {
			t.Fatalf("unexpected series %s = %s in all-indeterminate output", k, v)
		}
	}
	if strings.Contains(promIndet, "ghp_") {
		t.Fatalf("Prometheus output leaked secret from repository field")
	}

	// 2. Complete empty window: count gauges emit 0, null rates and 0-sample latency
	//    quantiles are omitted (never fabricated as 0).
	empty := ArchMetricsReport{
		Schema:          FactoryArchMetricsSchemaV1,
		DryRun:          true,
		Repository:      "synthetic/empty",
		Window:          ArchMetricsWindow{Start: start, End: end, Days: 30},
		EvidenceStatus:  EvidenceStatusComplete,
		MissingEvidence: []string{},
		Outcomes: ArchMetricsOutcomes{
			PostSpecRedesigns: PostSpecRedesignsOutcome{
				EvidenceStatus: EvidenceStatusComplete,
				TotalCount:     intPtr(0),
				BySignal: PostSpecRedesignSignals{
					ArchReviewRevise:     intPtr(0),
					StageReturnToSpec:    intPtr(0),
					EscalationReplanSpec: intPtr(0),
					PostLockDigestChurn:  intPtr(0),
				},
				AffectedIssuesCount:         intPtr(0),
				SpecLockedIssuesDenominator: intPtr(0),
				RedesignRate:                nil,
			},
			SupersededSlices: SupersededSlicesOutcome{
				EvidenceStatus:             EvidenceStatusComplete,
				SupersededPRsCount:         intPtr(0),
				SupersededSlicesCount:      intPtr(0),
				CompletedSlicesDenominator: intPtr(0),
				SupersededRate:             nil,
				ExcludedTransientPRsCount:  intPtr(0),
			},
			PublicContractChurn: PublicContractChurnOutcome{
				EvidenceStatus:              EvidenceStatusComplete,
				CommitsAnalyzed:             intPtr(0),
				AdditiveOpsCount:            intPtr(0),
				ModifiedShippedOpsCount:     intPtr(0),
				DeprecatedOpsAddedCount:     intPtr(0),
				MigrationReworkCommitsCount: intPtr(0),
				ContractChurnRatio:          nil,
			},
			DuplicatePrimitives: DuplicatePrimitivesOutcome{
				EvidenceStatus:                   EvidenceStatusComplete,
				DeprecatedOpAliasesCount:         intPtr(0),
				BannedPatternDeclarationsCount:   intPtr(0),
				DuplicateOpNamesCount:            intPtr(0),
				TrackedCohesionRemediationsCount: intPtr(0),
			},
			ArchCorrectiveWork: ArchCorrectiveWorkOutcome{
				EvidenceStatus:                EvidenceStatusComplete,
				ArchCorrectiveSlicesCount:     intPtr(0),
				ArchRemediationIssuesCount:    intPtr(0),
				TotalArchCorrectiveItemsCount: intPtr(0),
				TotalCorrectiveSlicesCount:    intPtr(0),
				ArchCorrectiveShare:           nil,
				MarkerOnlyArchCorrectiveShare: nil,
				ExcludedRoutineBugFixesCount:  intPtr(0),
			},
			GateLatencyAndOverhead: GateLatencyAndOverheadOutcome{
				EvidenceStatus: EvidenceStatusComplete,
				ArchReviewDwellSeconds: GateLatencyQuantiles{
					EvidenceStatus:  EvidenceStatusComplete,
					SampleCount:     intPtr(0),
					InProgressCount: intPtr(0),
				},
				VerifyDwellSeconds: GateLatencyQuantiles{
					EvidenceStatus:  EvidenceStatusComplete,
					SampleCount:     intPtr(0),
					InProgressCount: intPtr(0),
				},
				ControllerQueueWaitSeconds: GateLatencyQuantiles{
					EvidenceStatus:  EvidenceStatusIndeterminate,
					MissingEvidence: []string{"controller_export:not_provided"},
				},
				ArchGateTriggeredCount:         intPtr(0),
				ArchGateExemptionCount:         intPtr(0),
				SpecEvaluatedIssuesDenominator: intPtr(0),
				ArchGateTriggerRate:            nil,
				LowRiskRoutineTriggerCount:     intPtr(0),
				LowRiskRoutineTriggerRate:      nil,
			},
		},
	}

	promEmpty := FormatArchMetricsPrometheus(empty)
	seriesEmpty := assertArchPrometheusContract(t, promEmpty)
	// 6 evidence_complete + 4 redesigns + 2 superseded + 4 contract + 4 dup + 3 corrective + 3 gate_decisions = 26
	// All 7 rates/ratios + 6 latency quantiles omitted = 39 - 13 = 26.
	if len(seriesEmpty) != 26 {
		t.Fatalf("complete empty window emitted %d series, want 26:\n%s", len(seriesEmpty), promEmpty)
	}
	for _, omitted := range []string{
		"planfi_factory_arch_post_spec_redesign_rate",
		"planfi_factory_arch_superseded_slice_rate",
		"planfi_factory_arch_contract_churn_ratio",
		"planfi_factory_arch_corrective_ratio",
		"planfi_factory_arch_gate_latency_seconds",
		"planfi_factory_arch_gate_rate",
	} {
		if strings.Contains(promEmpty, omitted) {
			t.Fatalf("complete empty window must omit null/zero-sample metric %q:\n%s", omitted, promEmpty)
		}
	}
}

func TestArchMetricsRenderAndPrivacyMarkdownEscapingAndRedaction(t *testing.T) {
	rep := fullSyntheticArchMetricsReport()
	// Inject hostile HTML/Markdown, credentials, emails, and household DB paths
	// into string fields to verify fail-closed sanitization and escaping.
	rep.Repository = `synthetic/repo|<script>alert(1)</script>|ghp_abcdefghijklmnopqrstuvwxyz1234567890|alice@example.com|/Users/alice/planfi/budget.sqlite`
	rep.Outcomes.PublicContractChurn.ShippedAnchorRef = "v0.1.0-rc.28|<img src=x> `code` [link] Bearer superSecretBearerToken999999"
	rep.MissingEvidence = []string{
		"leak: sk-abcdefghijklmnopqrstuvwxyz123456 | bob@corp.example | /home/bob/household.db | <b>html</b>",
		"-----BEGIN PRIVATE KEY-----\nMIIEvQIBADANBgkqhkiG9w0BAQEFAASCBKcwggSjAgEAAoIBAQ==\n-----END PRIVATE KEY-----",
	}
	rep.Outcomes.GateLatencyAndOverhead.ControllerQueueWaitSeconds.MissingEvidence = []string{
		"controller_export:stage_timings_missing|<script>bad()</script>",
	}

	md1 := FormatArchMetricsMarkdown(rep)
	md2 := FormatArchMetricsMarkdown(rep)
	if md1 != md2 {
		t.Fatalf("FormatArchMetricsMarkdown is non-deterministic")
	}
	if !utf8.ValidString(md1) || strings.Contains(md1, "\r\n") {
		t.Fatalf("FormatArchMetricsMarkdown must be valid UTF-8 with LF-only endings")
	}

	// Verify zero secrets, emails, home paths, or household DB paths leak.
	for _, secret := range []string{
		"ghp_abcdefghijklmnopqrstuvwxyz1234567890",
		"superSecretBearerToken999999",
		"sk-abcdefghijklmnopqrstuvwxyz123456",
		"MIIEvQIBADAN",
		"alice@example.com",
		"bob@corp.example",
		"/Users/alice/planfi/budget.sqlite",
		"/home/bob/household.db",
	} {
		if strings.Contains(md1, secret) {
			t.Fatalf("FormatArchMetricsMarkdown leaked sensitive value %q:\n%s", secret, md1)
		}
	}

	// Verify zero raw HTML tags leak and HTML/Markdown control characters are escaped.
	for _, rawTag := range []string{"<script>", "<img", "<b>"} {
		if strings.Contains(md1, rawTag) {
			t.Fatalf("FormatArchMetricsMarkdown left unescaped HTML %q:\n%s", rawTag, md1)
		}
	}
	if !strings.Contains(md1, "&lt;script&gt;") || !strings.Contains(md1, `\|`) || !strings.Contains(md1, `\[REDACTED\]`) {
		t.Fatalf("expected escaped HTML, pipe, and redaction markers in Markdown:\n%s", md1)
	}

	// Verify all 6 outcomes, anti-gaming disclosures, ADR-0000 Trigger #3, and
	// missing-evidence disclosures are rendered.
	for _, req := range []string{
		"## Outcome Summary",
		"`post_spec_redesigns`",
		"`superseded_slices`",
		"`public_contract_churn`",
		"`duplicate_primitives`",
		"`arch_corrective_work`",
		"`gate_latency_and_overhead`",
		"## ADR-0000 Trigger #3 Status",
		"`triggered`",
		"## Anti-Gaming & Missing-Evidence Disclosures",
		"`marker_only_arch_corrective_share`",
		"`excluded_routine_bug_fixes_count`",
		"`excluded_transient_prs_count`",
		"`ignored_untrusted_events`",
		"### Missing-Evidence Disclosures",
		"exceeds `0.50`",
	} {
		if !strings.Contains(md1, req) {
			t.Fatalf("FormatArchMetricsMarkdown missing required section/disclosure %q:\n%s", req, md1)
		}
	}

	// Verify every Markdown table row has uncorrupted column delimiters.
	for _, line := range strings.Split(md1, "\n") {
		if !strings.HasPrefix(line, "| ") {
			continue
		}
		unescaped := strings.ReplaceAll(line, `\|`, "")
		cols := strings.Count(unescaped, "|")
		if cols != 3 && cols != 4 && cols != 6 && cols != 10 {
			t.Fatalf("unexpected column delimiter count %d in Markdown row %q", cols, line)
		}
	}
}

func TestArchMetricsRenderAndPrivacyZeroRawCommentTextLeakage(t *testing.T) {
	winEnd := time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)
	winStart := winEnd.Add(-30 * 24 * time.Hour)
	base := winStart.Add(24 * time.Hour)

	const sentinelComment = "UNIQUE_RAW_COMMENT_SENTINEL_DO_NOT_LEAK_98765"
	const sentinelTitle = "UNIQUE_ISSUE_TITLE_SENTINEL_DO_NOT_LEAK_54321"
	const sentinelEmail = "private-household@example.org"

	snap := completeArchSnapshot("synthetic/planfi-cli", winEnd)
	snap.Issues = []Issue{
		{
			Number:            901,
			Title:             sentinelTitle,
			Body:              "Private household body " + sentinelEmail,
			State:             "open",
			Author:            "maintainer",
			AuthorAssociation: "OWNER",
			Labels:            []string{LabelStageArchReview},
			CreatedAt:         base,
			UpdatedAt:         base.Add(2 * time.Hour),
			Events: []IssueEvent{
				{ID: 1, Event: "labeled", Label: LabelStageArchReview, ActorAssociation: "OWNER", CreatedAt: base},
			},
			Comments: []Comment{
				{
					ID:                10,
					Author:            "reviewer",
					AuthorAssociation: "OWNER",
					Body:              sentinelComment + " ghp_secretCommentToken1234567890",
					CreatedAt:         base.Add(time.Hour),
				},
			},
		},
	}

	rep, err := EvaluateArchMetrics(snap, ArchMetricsOptions{Since: winStart, Until: winEnd})
	if err != nil {
		t.Fatalf("EvaluateArchMetrics: %v", err)
	}

	prom := FormatArchMetricsPrometheus(rep)
	assertArchPrometheusContract(t, prom)
	md := FormatArchMetricsMarkdown(rep)

	for _, sentinel := range []string{sentinelComment, sentinelTitle, sentinelEmail, "ghp_secretCommentToken1234567890"} {
		if strings.Contains(prom, sentinel) {
			t.Fatalf("Prometheus output leaked raw snapshot text %q", sentinel)
		}
		if strings.Contains(md, sentinel) {
			t.Fatalf("Markdown output leaked raw snapshot text %q", sentinel)
		}
	}
}
