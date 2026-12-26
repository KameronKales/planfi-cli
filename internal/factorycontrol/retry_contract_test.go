package factorycontrol

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestWorkItemRetryContractV1(t *testing.T) {
	corpusDir := filepath.Join("testdata", "retry", "v1")

	// 1. Verify pinned SHA256SUMS bidirectionally across every file in the
	//    portable v1 corpus (plus UTF-8 without BOM and LF-only line endings).
	sumsRaw, err := os.ReadFile(filepath.Join(corpusDir, "SHA256SUMS"))
	if err != nil {
		t.Fatalf("read SHA256SUMS: %v", err)
	}
	if bytes.HasPrefix(sumsRaw, []byte{0xEF, 0xBB, 0xBF}) {
		t.Fatalf("SHA256SUMS must not contain a UTF-8 BOM")
	}
	if bytes.Contains(sumsRaw, []byte("\r\n")) {
		t.Fatalf("SHA256SUMS must use LF line endings")
	}

	pinned := make(map[string]string)
	for _, line := range strings.Split(strings.TrimSpace(string(sumsRaw)), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) != 2 {
			t.Fatalf("malformed SHA256SUMS line: %q", line)
		}
		if _, dup := pinned[fields[1]]; dup {
			t.Fatalf("duplicate SHA256SUMS entry for %q", fields[1])
		}
		pinned[fields[1]] = fields[0]
	}

	entries, err := os.ReadDir(corpusDir)
	if err != nil {
		t.Fatalf("readdir %s: %v", corpusDir, err)
	}
	seenOnDisk := make(map[string]bool)
	var inputFiles []string
	for _, ent := range entries {
		if ent.IsDir() || ent.Name() == "SHA256SUMS" {
			continue
		}
		seenOnDisk[ent.Name()] = true
		raw, err := os.ReadFile(filepath.Join(corpusDir, ent.Name()))
		if err != nil {
			t.Fatalf("read %s: %v", ent.Name(), err)
		}
		if bytes.HasPrefix(raw, []byte{0xEF, 0xBB, 0xBF}) {
			t.Fatalf("corpus file %s must not contain a UTF-8 BOM", ent.Name())
		}
		if bytes.Contains(raw, []byte("\r\n")) {
			t.Fatalf("corpus file %s must use LF line endings", ent.Name())
		}
		if !utf8.Valid(raw) {
			t.Fatalf("corpus file %s is not valid UTF-8", ent.Name())
		}
		sum := sha256.Sum256(raw)
		gotHex := hex.EncodeToString(sum[:])
		wantHex, ok := pinned[ent.Name()]
		if !ok {
			t.Fatalf("corpus file %s missing from SHA256SUMS", ent.Name())
		}
		if gotHex != wantHex {
			t.Fatalf("SHA256 mismatch for %s: got %s, want %s", ent.Name(), gotHex, wantHex)
		}
		if strings.HasSuffix(ent.Name(), ".input.json") {
			inputFiles = append(inputFiles, ent.Name())
		}
	}
	for name := range pinned {
		if !seenOnDisk[name] {
			t.Fatalf("SHA256SUMS references missing file %s", name)
		}
	}

	requiredFixtures := []string{
		"issue-1016-storm",
		"persistent-infra-transient",
		"persistent-quota-429",
		"exempt-consuming-interleave",
		"exempt-hold-restart-blocker",
		"wip-exhaustion-and-alternation",
		"custom-policy-auth-consuming",
		"quarantine-manual-dedupe-and-cas-recovery",
		"p0-preemption-drain-auto-resume",
		"diagnostic-log-redaction-pagination",
		"financial-ambiguity-boundary",
	}
	for _, req := range requiredFixtures {
		if !seenOnDisk[req+".input.json"] || !seenOnDisk[req+".expected.json"] {
			t.Fatalf("required retry/v1 golden pair missing: %s", req)
		}
	}
	sort.Strings(inputFiles)

	// 2. Verify every *.input.json / *.expected.json pair semantically and deterministically.
	for _, inName := range inputFiles {
		fixtureName := strings.TrimSuffix(inName, ".input.json")
		t.Run(fixtureName, func(t *testing.T) {
			inRaw, err := os.ReadFile(filepath.Join(corpusDir, inName))
			if err != nil {
				t.Fatalf("read input: %v", err)
			}
			expName := fixtureName + ".expected.json"
			expRaw, err := os.ReadFile(filepath.Join(corpusDir, expName))
			if err != nil {
				t.Fatalf("read expected %s: %v", expName, err)
			}

			switch fixtureName {
			case "diagnostic-log-redaction-pagination":
				verifyContractDiagnosticLogFixture(t, inRaw, expRaw)
				return
			case "p0-preemption-drain-auto-resume":
				verifyContractP0PreemptionFixture(t, inRaw, expRaw)
				return
			}

			var inDoc RetryGoldenFixtureInput
			if err := json.Unmarshal(inRaw, &inDoc); err != nil {
				t.Fatalf("unmarshal input: %v", err)
			}
			if inDoc.Schema != RetryGoldenCorpusSchemaV1 || inDoc.Fixture != fixtureName {
				t.Fatalf("unexpected input header: schema=%q fixture=%q", inDoc.Schema, inDoc.Fixture)
			}
			var expDoc RetryGoldenFixtureExpected
			if err := json.Unmarshal(expRaw, &expDoc); err != nil {
				t.Fatalf("unmarshal expected: %v", err)
			}
			if expDoc.Schema != RetryGoldenCorpusSchemaV1 || expDoc.Fixture != fixtureName {
				t.Fatalf("unexpected expected header: schema=%q fixture=%q", expDoc.Schema, expDoc.Fixture)
			}

			opts := WorkItemRetryOptions{
				Policy:     inDoc.Policy,
				Export:     inDoc.Snapshot.ControllerExport,
				TargetKeys: inDoc.TargetKeys,
				IncludeP0:  inDoc.IncludeP0,
			}
			rep1, err := EvaluateWorkItemRetries(inDoc.Snapshot, opts)
			if err != nil {
				t.Fatalf("EvaluateWorkItemRetries(%s): %v", fixtureName, err)
			}
			rep2, err := EvaluateWorkItemRetries(inDoc.Snapshot, opts)
			if err != nil {
				t.Fatalf("EvaluateWorkItemRetries(%s) repeat: %v", fixtureName, err)
			}
			b1, _ := json.Marshal(rep1)
			b2, _ := json.Marshal(rep2)
			if string(b1) != string(b2) {
				t.Fatalf("EvaluateWorkItemRetries(%s) is non-deterministic", fixtureName)
			}

			// Verify invariants across every fixture.
			if !rep1.DryRun || rep1.Schema != WorkItemRetrySchemaV1 {
				t.Fatalf("invalid report header: dry_run=%t schema=%q", rep1.DryRun, rep1.Schema)
			}
			for _, d := range rep1.Decisions {
				if d.ReviewWaived {
					t.Fatalf("%s decision %s has review_waived=true", fixtureName, d.Key)
				}
				if d.Quarantined && strings.EqualFold(strings.TrimSpace(d.IncidentPriority), "priority:p0") {
					t.Fatalf("%s quarantined decision %s has forbidden priority:p0", fixtureName, d.Key)
				}
			}

			// Exact semantic parity with expected golden report.
			assertJSONSemanticEqual(t, fixtureName+".report", rep1, expDoc.Report)

			// Fixture-specific cross-restart and invariant assertions.
			if fixtureName == "exempt-hold-restart-blocker" {
				// Simulate JSON round-trip persistence across controller restart.
				snapBytes, err := json.Marshal(inDoc.Snapshot)
				if err != nil {
					t.Fatalf("marshal restart snapshot: %v", err)
				}
				var rehydrated Snapshot
				if err := json.Unmarshal(snapBytes, &rehydrated); err != nil {
					t.Fatalf("unmarshal restart snapshot: %v", err)
				}
				afterRestart, err := EvaluateWorkItemRetries(rehydrated, WorkItemRetryOptions{
					Policy:     inDoc.Policy,
					Export:     rehydrated.ControllerExport,
					TargetKeys: inDoc.TargetKeys,
				})
				if err != nil {
					t.Fatalf("EvaluateWorkItemRetries after restart: %v", err)
				}
				assertJSONSemanticEqual(t, fixtureName+".after_restart", afterRestart, rep1)
				if len(afterRestart.Decisions) < 2 {
					t.Fatalf("expected >= 2 held items in exempt-hold-restart-blocker, got %d", len(afterRestart.Decisions))
				}
				for _, d := range afterRestart.Decisions {
					if !d.Held || d.Quarantined || d.NextAction != WorkItemActionHoldUntilSignal {
						t.Fatalf("expected held non-quarantined hold_until_signal across restart for %s, got %+v", d.Key, d)
					}
					if d.Blocker.Status != WorkItemBlockerStatusActive || d.Blocker.BlockerState != WorkItemBlockerStateHeldExemptExhausted {
						t.Fatalf("held item %s must remain active/held_exempt_exhausted across restart, got %+v", d.Key, d.Blocker)
					}
				}
			}

			// Deterministic Markdown rendering check.
			md1 := FormatWorkItemRetryMarkdown(rep1)
			md2 := FormatWorkItemRetryMarkdown(rep1)
			if md1 != md2 || strings.TrimSpace(md1) == "" {
				t.Fatalf("FormatWorkItemRetryMarkdown(%s) is non-deterministic or empty", fixtureName)
			}
			if !strings.Contains(md1, "# Work-Item Retry Evaluation") || !strings.Contains(md1, "## Blocker Summary") {
				t.Fatalf("FormatWorkItemRetryMarkdown(%s) missing required headings:\n%s", fixtureName, md1)
			}
		})
	}

	// 3. Verify live fake-GitHub vs offline parity (read-only GET-only).
	t.Run("live-fake-github-vs-offline-parity", func(t *testing.T) {
		verifyRetryContractLiveVsOfflineParity(t, corpusDir)
	})

	// 4. Verify Markdown escaping, secret redaction, bounding, and P0/blocker formatting.
	t.Run("markdown-escaping-redaction-and-bounds", func(t *testing.T) {
		verifyRetryContractMarkdownRendering(t)
	})
}

func verifyContractP0PreemptionFixture(t *testing.T, inRaw, expRaw []byte) {
	t.Helper()
	var inDoc struct {
		RetryGoldenFixtureInput
		Phases []struct {
			Name       string   `json:"name"`
			IncludeP0  bool     `json:"include_p0"`
			TargetKeys []string `json:"target_keys,omitempty"`
			Snapshot   Snapshot `json:"snapshot"`
		} `json:"phases"`
	}
	var expDoc struct {
		RetryGoldenFixtureExpected
		Phases []struct {
			Name   string              `json:"name"`
			Report WorkItemRetryReport `json:"report"`
		} `json:"phases"`
	}
	if err := json.Unmarshal(inRaw, &inDoc); err != nil {
		t.Fatalf("unmarshal p0 input: %v", err)
	}
	if err := json.Unmarshal(expRaw, &expDoc); err != nil {
		t.Fatalf("unmarshal p0 expected: %v", err)
	}
	if inDoc.Schema != RetryGoldenCorpusSchemaV1 || expDoc.Schema != RetryGoldenCorpusSchemaV1 {
		t.Fatalf("unexpected p0 schema: in=%q exp=%q", inDoc.Schema, expDoc.Schema)
	}

	topRep, err := EvaluateWorkItemRetries(inDoc.Snapshot, WorkItemRetryOptions{
		Policy:     inDoc.Policy,
		Export:     inDoc.Snapshot.ControllerExport,
		TargetKeys: inDoc.TargetKeys,
		IncludeP0:  inDoc.IncludeP0,
	})
	if err != nil {
		t.Fatalf("EvaluateWorkItemRetries(p0 top): %v", err)
	}
	assertJSONSemanticEqual(t, "p0-preemption-drain-auto-resume.report", topRep, expDoc.Report)
	if topRep.PriorityP0 == nil || len(topRep.PriorityP0.PreemptedStages) != len(P0PreemptedStages()) {
		t.Fatalf("expected all %d preempted stages in top report, got %+v", len(P0PreemptedStages()), topRep.PriorityP0)
	}

	if len(inDoc.Phases) != 3 || len(inDoc.Phases) != len(expDoc.Phases) {
		t.Fatalf("expected 3 p0 phases, got in=%d exp=%d", len(inDoc.Phases), len(expDoc.Phases))
	}
	for i, ph := range inDoc.Phases {
		if ph.Name != expDoc.Phases[i].Name {
			t.Fatalf("phase[%d] name mismatch: %q vs %q", i, ph.Name, expDoc.Phases[i].Name)
		}
		rep, err := EvaluateWorkItemRetries(ph.Snapshot, WorkItemRetryOptions{
			Export:     ph.Snapshot.ControllerExport,
			TargetKeys: ph.TargetKeys,
			IncludeP0:  ph.IncludeP0,
		})
		if err != nil {
			t.Fatalf("EvaluateWorkItemRetries(phase=%s): %v", ph.Name, err)
		}
		assertJSONSemanticEqual(t, "p0-phase."+ph.Name, rep, expDoc.Phases[i].Report)
		if ph.Name == "post_p0_auto_resume" {
			if rep.PriorityP0 == nil || rep.PriorityP0.GateState != P0GateStateInactive || !rep.PriorityP0.AutoResumeReady {
				t.Fatalf("expected inactive + auto_resume_ready=true, got %+v", rep.PriorityP0)
			}
		}
		if ph.Name == "incomplete_indeterminate_withholds_resume" {
			if rep.PriorityP0 == nil || rep.PriorityP0.GateState != P0GateStateIndeterminate || rep.PriorityP0.AutoResumeReady {
				t.Fatalf("expected indeterminate + auto_resume_ready=false, got %+v", rep.PriorityP0)
			}
			rawP0, _ := json.Marshal(rep.PriorityP0)
			var obj map[string]any
			_ = json.Unmarshal(rawP0, &obj)
			for _, k := range []string{"runnable_count", "in_flight_count", "blocked_count"} {
				if v, present := obj[k]; !present || v != nil {
					t.Fatalf("expected literal JSON null for %s on indeterminate P0, got present=%v val=%v", k, present, v)
				}
			}
			if rep.PriorityP0.InFlightNonP0Count != nil {
				t.Fatalf("expected nil in_flight_non_p0_count on indeterminate P0, got %v", *rep.PriorityP0.InFlightNonP0Count)
			}
		}
		md := FormatWorkItemRetryMarkdown(rep)
		if !strings.Contains(md, "## Priority P0 Gate Diagnostics") || !strings.Contains(md, "Auto-Resume Ready") {
			t.Fatalf("FormatWorkItemRetryMarkdown(%s) missing P0 preemption/auto-resume details:\n%s", ph.Name, md)
		}
	}
}

func verifyContractDiagnosticLogFixture(t *testing.T, inRaw, expRaw []byte) {
	t.Helper()
	var inDoc struct {
		Schema       string `json:"schema"`
		Fixture      string `json:"fixture"`
		ArtifactCase struct {
			JobID              string                    `json:"job_id"`
			Repository         string                    `json:"repository"`
			TargetKey          string                    `json:"target_key"`
			Stage              string                    `json:"stage"`
			Source             string                    `json:"source"`
			CapturedAt         time.Time                 `json:"captured_at"`
			ExitCode           *int                      `json:"exit_code,omitempty"`
			OOMKilled          *bool                     `json:"oom_killed,omitempty"`
			TerminationReason  string                    `json:"termination_reason,omitempty"`
			TerminationMessage string                    `json:"termination_message,omitempty"`
			FailureClass       string                    `json:"failure_class,omitempty"`
			FailureSubcode     string                    `json:"failure_subcode,omitempty"`
			FailureFingerprint string                    `json:"failure_fingerprint,omitempty"`
			WIPSHA             string                    `json:"wip_sha,omitempty"`
			PodEvents          []DiagnosticPodEvent      `json:"pod_events,omitempty"`
			RawLog             string                    `json:"raw_log"`
			RetainedAfterTTL   bool                      `json:"retained_after_ttl"`
			KnownSecrets       []string                  `json:"known_secrets"`
			Policy             DiagnosticRetentionPolicy `json:"policy"`
		} `json:"artifact_case"`
		PaginationNow   time.Time   `json:"pagination_now"`
		PaginationQuery JobLogQuery `json:"pagination_query"`
		ErrorProbes     []struct {
			Name  string      `json:"name"`
			Query JobLogQuery `json:"query"`
			Now   time.Time   `json:"now"`
		} `json:"error_probes"`
		RetentionCase struct {
			Now       time.Time                 `json:"now"`
			Policy    DiagnosticRetentionPolicy `json:"policy"`
			Artifacts []RetainedArtifactSummary `json:"artifacts"`
		} `json:"retention_case"`
		DiscordCases []struct {
			Name         string                   `json:"name"`
			Input        DiscordFailureAlertInput `json:"input"`
			KnownSecrets []string                 `json:"known_secrets,omitempty"`
		} `json:"discord_cases"`
	}
	var expDoc struct {
		Schema      string                `json:"schema"`
		Fixture     string                `json:"fixture"`
		Artifact    JobDiagnosticArtifact `json:"artifact"`
		Pages       []JobLogPage          `json:"pages"`
		ErrorProbes []struct {
			Name      string     `json:"name"`
			ErrorCode string     `json:"error_code"`
			Page      JobLogPage `json:"page"`
		} `json:"error_probes"`
		RetentionPlan ArtifactRetentionEvictionPlan `json:"retention_plan"`
		DiscordAlerts []struct {
			Name  string `json:"name"`
			Alert string `json:"alert"`
		} `json:"discord_alerts"`
	}
	if err := json.Unmarshal(inRaw, &inDoc); err != nil {
		t.Fatalf("unmarshal diagnostic input: %v", err)
	}
	if err := json.Unmarshal(expRaw, &expDoc); err != nil {
		t.Fatalf("unmarshal diagnostic expected: %v", err)
	}
	if inDoc.Schema != RetryGoldenCorpusSchemaV1 || expDoc.Schema != RetryGoldenCorpusSchemaV1 {
		t.Fatalf("unexpected diagnostic schema: in=%q exp=%q", inDoc.Schema, expDoc.Schema)
	}

	ac := inDoc.ArtifactCase
	art, err := BuildJobDiagnosticArtifact(JobDiagnosticArtifactInput{
		JobID:              ac.JobID,
		Repository:         ac.Repository,
		TargetKey:          ac.TargetKey,
		Stage:              ac.Stage,
		Source:             ac.Source,
		CapturedAt:         ac.CapturedAt,
		ExitCode:           ac.ExitCode,
		OOMKilled:          ac.OOMKilled,
		TerminationReason:  ac.TerminationReason,
		TerminationMessage: ac.TerminationMessage,
		FailureClass:       ac.FailureClass,
		FailureSubcode:     ac.FailureSubcode,
		FailureFingerprint: ac.FailureFingerprint,
		WIPSHA:             ac.WIPSHA,
		PodEvents:          ac.PodEvents,
		RawLog:             ac.RawLog,
		RetainedAfterTTL:   ac.RetainedAfterTTL,
	}, ac.Policy, SanitizeDiagnosticOptions{KnownSecrets: ac.KnownSecrets})
	if err != nil {
		t.Fatalf("BuildJobDiagnosticArtifact: %v", err)
	}
	assertJSONSemanticEqual(t, "diagnostic.artifact", art, expDoc.Artifact)
	if !utf8.ValidString(art.Content) {
		t.Fatalf("artifact content is not valid UTF-8")
	}
	for _, sec := range ac.KnownSecrets {
		if strings.Contains(art.Content, sec) || strings.Contains(art.TerminationMessage, sec) {
			t.Fatalf("artifact leaked known secret %q", sec)
		}
	}

	// Walk pagination cursor to completion.
	var gotPages []JobLogPage
	var reconstructed strings.Builder
	cursor := ""
	for {
		q := inDoc.PaginationQuery
		q.Cursor = cursor
		pg, err := PaginateJobLog(&art, q, inDoc.PaginationNow)
		if err != nil {
			t.Fatalf("PaginateJobLog(cursor=%q): %v", cursor, err)
		}
		if pg.ContentTrust != DiagnosticContentTrustUntrusted || pg.PromptInjectionNotice == "" {
			t.Fatalf("page missing untrusted_worker_output trust marker: %+v", pg)
		}
		if !utf8.ValidString(pg.Content) {
			t.Fatalf("page content split UTF-8 codepoint")
		}
		gotPages = append(gotPages, pg)
		reconstructed.WriteString(pg.Content)
		if !pg.HasMore {
			break
		}
		cursor = pg.NextCursor
	}
	assertJSONSemanticEqual(t, "diagnostic.pages", gotPages, expDoc.Pages)
	if reconstructed.String() != art.Content {
		t.Fatalf("paginated content reconstruction mismatch")
	}

	// Verify structured error probes (path traversal, invalid cursor, not found, expired TTL).
	if len(inDoc.ErrorProbes) != len(expDoc.ErrorProbes) {
		t.Fatalf("error probes len mismatch: in=%d exp=%d", len(inDoc.ErrorProbes), len(expDoc.ErrorProbes))
	}
	for i, pr := range inDoc.ErrorProbes {
		pg, err := PaginateJobLog(&art, pr.Query, pr.Now)
		if err == nil {
			t.Fatalf("probe %s unexpectedly succeeded", pr.Name)
		}
		var jle *JobLogError
		if !errors.As(err, &jle) {
			t.Fatalf("probe %s returned non-JobLogError: %T", pr.Name, err)
		}
		if jle.Code != expDoc.ErrorProbes[i].ErrorCode {
			t.Fatalf("probe %s code = %q, want %q", pr.Name, jle.Code, expDoc.ErrorProbes[i].ErrorCode)
		}
		assertJSONSemanticEqual(t, "diagnostic.probe."+pr.Name, pg, expDoc.ErrorProbes[i].Page)
	}

	// Verify retention eviction plan.
	plan, err := PlanArtifactRetentionEviction(inDoc.RetentionCase.Artifacts, inDoc.RetentionCase.Policy, inDoc.RetentionCase.Now)
	if err != nil {
		t.Fatalf("PlanArtifactRetentionEviction: %v", err)
	}
	assertJSONSemanticEqual(t, "diagnostic.retention_plan", plan, expDoc.RetentionPlan)

	// Verify Discord alerts.
	if len(inDoc.DiscordCases) != len(expDoc.DiscordAlerts) {
		t.Fatalf("discord cases len mismatch: in=%d exp=%d", len(inDoc.DiscordCases), len(expDoc.DiscordAlerts))
	}
	for i, dc := range inDoc.DiscordCases {
		gotAlert, err := FormatDiscordFailureAlert(dc.Input, SanitizeDiagnosticOptions{KnownSecrets: dc.KnownSecrets})
		if err != nil {
			t.Fatalf("FormatDiscordFailureAlert(%s): %v", dc.Name, err)
		}
		if len(gotAlert) > MaxDiscordFailureAlertBytes {
			t.Fatalf("alert %s exceeded %d bytes (%d)", dc.Name, MaxDiscordFailureAlertBytes, len(gotAlert))
		}
		if gotAlert != expDoc.DiscordAlerts[i].Alert {
			t.Fatalf("discord alert %s mismatch:\ngot:\n%s\nwant:\n%s", dc.Name, gotAlert, expDoc.DiscordAlerts[i].Alert)
		}
	}

	// In-test check covering GitHub PAT / OpenAI key / PEM redaction (kept in _test.go).
	patRaw := "pat=ghp_abcdefghijklmnopqrstuvwxyz1234567890 key=sk-abcdefghijklmnopqrstuvwxyz123456\n-----BEGIN PRIVATE KEY-----\nMIIEvQIBADANBgkqhkiG9w0BAQEFAASCBKcwggSjAgEAAoIBAQ==\n-----END PRIVATE KEY-----"
	sanitized, err := SanitizeDiagnosticTail(patRaw, SanitizeDiagnosticOptions{})
	if err != nil {
		t.Fatalf("SanitizeDiagnosticTail(pat/pem): %v", err)
	}
	for _, secret := range []string{"ghp_abcdefghijklmnopqrstuvwxyz1234567890", "sk-abcdefghijklmnopqrstuvwxyz123456", "MIIEvQIBADAN"} {
		if strings.Contains(sanitized.Content, secret) {
			t.Fatalf("SanitizeDiagnosticTail leaked %q: %s", secret, sanitized.Content)
		}
	}
}

func verifyRetryContractLiveVsOfflineParity(t *testing.T, corpusDir string) {
	t.Helper()
	inRaw, err := os.ReadFile(filepath.Join(corpusDir, "issue-1016-storm.input.json"))
	if err != nil {
		t.Fatalf("read issue-1016-storm.input.json: %v", err)
	}
	var inDoc RetryGoldenFixtureInput
	if err := json.Unmarshal(inRaw, &inDoc); err != nil {
		t.Fatalf("unmarshal issue-1016-storm.input.json: %v", err)
	}

	offlineRep, err := EvaluateWorkItemRetries(inDoc.Snapshot, WorkItemRetryOptions{
		Policy:     inDoc.Policy,
		Export:     inDoc.Snapshot.ControllerExport,
		TargetKeys: inDoc.TargetKeys,
		IncludeP0:  inDoc.IncludeP0,
	})
	if err != nil {
		t.Fatalf("offline EvaluateWorkItemRetries: %v", err)
	}

	repo := inDoc.Snapshot.Repository
	openIssues := make([]map[string]any, 0, len(inDoc.Snapshot.Issues))
	for _, iss := range inDoc.Snapshot.Issues {
		labels := make([]map[string]any, 0, len(iss.Labels))
		for _, l := range iss.Labels {
			labels = append(labels, map[string]any{"name": l})
		}
		openIssues = append(openIssues, map[string]any{
			"number":   iss.Number,
			"title":    iss.Title,
			"body":     iss.Body,
			"state":    iss.State,
			"comments": 0,
			"labels":   labels,
		})
	}

	writeJSON := func(w http.ResponseWriter, v any) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(v)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("fake GitHub received non-GET request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		prefix := "/repos/" + repo
		switch {
		case r.URL.Path == prefix+"/issues":
			if r.URL.Query().Get("state") == "closed" {
				writeJSON(w, []any{})
				return
			}
			writeJSON(w, openIssues)
		case r.URL.Path == prefix+"/pulls":
			writeJSON(w, []any{})
		case strings.HasPrefix(r.URL.Path, prefix+"/issues/") && strings.HasSuffix(r.URL.Path, "/comments"):
			writeJSON(w, []any{})
		case strings.HasPrefix(r.URL.Path, prefix+"/issues/") && strings.HasSuffix(r.URL.Path, "/timeline"):
			writeJSON(w, []any{})
		case r.URL.Path == prefix+"/actions/runs":
			writeJSON(w, map[string]any{"total_count": 0, "workflow_runs": []any{}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	client := &GitHubClient{BaseURL: srv.URL}
	liveSnap, err := client.FetchEscalationSnapshot(context.Background(), repo, EscalationSnapshotOptions{
		ObservedAt:       inDoc.Snapshot.ObservedAt,
		ControllerExport: inDoc.Snapshot.ControllerExport,
	})
	if err != nil {
		t.Fatalf("FetchEscalationSnapshot: %v", err)
	}

	liveRep, err := EvaluateWorkItemRetries(liveSnap, WorkItemRetryOptions{
		Policy:     inDoc.Policy,
		Export:     inDoc.Snapshot.ControllerExport,
		TargetKeys: inDoc.TargetKeys,
		IncludeP0:  inDoc.IncludeP0,
	})
	if err != nil {
		t.Fatalf("live EvaluateWorkItemRetries: %v", err)
	}

	assertJSONSemanticEqual(t, "retry-live-vs-offline.report", liveRep, offlineRep)
}

func verifyRetryContractMarkdownRendering(t *testing.T) {
	t.Helper()
	retryAt := time.Date(2026, 12, 26, 12, 10, 0, 0, time.UTC)
	longBrief := "leaked ghp_abcdefghijklmnopqrstuvwxyz1234567890 | <script>alert(1)</script> " + strings.Repeat("a", DefaultMaxRetryMarkdownBriefBytes+120)
	warnings := []string{
		"warn1 | <img src=x> Authorization: Bearer superSecretBearerToken999999",
		"warn2 API_SECRET=verysecretvalue999",
		"warn3",
		"warn4",
		"warn5",
		"warn6-should-be-bounded-out",
		"warn7-should-be-bounded-out",
	}

	rep := WorkItemRetryReport{
		Schema:        WorkItemRetrySchemaV1,
		DryRun:        true,
		Repository:    "synthetic/planfi-cli|ghp_repoSecret1234567890|<script>x</script>",
		PolicyVersion: DefaultWorkItemRetryPolicyVersion,
		Policy:        DefaultWorkItemRetryPolicy(),
		Decisions: []WorkItemRetryDecision{
			{
				Key:                            WorkItemKey{Repository: "synthetic/planfi-cli", TargetKey: "issue-1016", Stage: "ready"},
				Issue:                          1016,
				Epoch:                          0,
				EvidenceStatus:                 EvidenceStatusComplete,
				ConsecutiveUnproductive:        3,
				MaxUnproductiveAttempts:        3,
				WIPExtensionsUsed:              1,
				MaxWIPCheckpointExtensions:     2,
				MaxConsecutiveExemptAttempts:   4,
				MaxTotalExemptAttemptsPerEpoch: 8,
				FailureClass:                   FailureClassImplementationDefect,
				FailureSubcode:                 FailureSubcodeHardExitMissingSummary,
				NextAction:                     WorkItemActionQuarantineWorkItem,
				ReasonCode:                     "unproductive_budget_exhausted",
				Held:                           true,
				Quarantined:                    true,
				HoldKind:                       AuthorityHoldKindWorkItemQuarantine,
				IncidentAction:                 IncidentActionOpenIncident,
				IncidentPriority:               DefaultQuarantineIncidentPriority,
				DiagnosticArtifactID:           "pf-ready-issue-1016-82210",
				EarliestRetryAt:                &retryAt,
				EffectiveCooldownSeconds:       600,
				AppliedReceiptIDs:              []string{"rcpt-1"},
				InjectedFailureBrief:           longBrief,
				Warnings:                       warnings,
			},
			{
				Key:                            WorkItemKey{Repository: "synthetic/planfi-cli", TargetKey: "issue-1022", Stage: "ready"},
				Issue:                          1022,
				Epoch:                          0,
				EvidenceStatus:                 EvidenceStatusComplete,
				MaxUnproductiveAttempts:        3,
				MaxWIPCheckpointExtensions:     2,
				ConsecutiveExemptAttempts:      4,
				MaxConsecutiveExemptAttempts:   4,
				TotalExemptAttemptsInEpoch:     4,
				MaxTotalExemptAttemptsPerEpoch: 8,
				FailureClass:                   FailureClassInfraOrQuotaTransient,
				FailureSubcode:                 FailureSubcodeInfraTransient,
				NextAction:                     WorkItemActionHoldUntilSignal,
				ReasonCode:                     HoldReasonExemptConsecutiveLimitReached,
				Held:                           true,
				Quarantined:                    false,
				HoldKind:                       AuthorityHoldKindWorkItemExemptHold,
			},
		},
		Blockers: []WorkItemBlockerStatus{
			{
				Key:                   WorkItemKey{Repository: "synthetic/planfi-cli", TargetKey: "issue-1016", Stage: "ready"},
				Issue:                 1016,
				Status:                WorkItemBlockerStatusActive,
				BlockerState:          WorkItemBlockerStateQuarantined,
				EvidenceStatus:        EvidenceStatusComplete,
				HoldKind:              AuthorityHoldKindWorkItemQuarantine,
				FailureClass:          FailureClassImplementationDefect,
				FailureSubcode:        FailureSubcodeHardExitMissingSummary,
				ExistingIncidentIssue: intPtr(1201),
				Reason:                "quarantined | <b>html</b> ghp_blockerSecretToken1234567890",
			},
			{
				Key:            WorkItemKey{Repository: "synthetic/planfi-cli", TargetKey: "issue-1022", Stage: "ready"},
				Issue:          1022,
				Status:         WorkItemBlockerStatusActive,
				BlockerState:   WorkItemBlockerStateHeldExemptExhausted,
				EvidenceStatus: EvidenceStatusComplete,
				HoldKind:       AuthorityHoldKindWorkItemExemptHold,
				FailureClass:   FailureClassInfraOrQuotaTransient,
				FailureSubcode: FailureSubcodeInfraTransient,
				Reason:         "held pending recovery signal",
			},
			{
				Key:            WorkItemKey{Repository: "synthetic/planfi-cli", TargetKey: "issue-1099", Stage: "ready"},
				Issue:          1099,
				Status:         WorkItemBlockerStatusResolved,
				BlockerState:   WorkItemBlockerStateNone,
				EvidenceStatus: EvidenceStatusComplete,
				Reason:         "no active failure or hold",
			},
			{
				Key:            WorkItemKey{Repository: "synthetic/planfi-cli", TargetKey: "issue-1098", Stage: "ready"},
				Issue:          1098,
				Status:         WorkItemBlockerStatusIndeterminate,
				BlockerState:   WorkItemBlockerStateNone,
				EvidenceStatus: EvidenceStatusIndeterminate,
				Reason:         "controller export missing",
			},
		},
		PriorityP0: &PriorityP0Diagnostics{
			Schema:             PriorityP0DiagnosticsSchemaV1,
			GateState:          P0GateStateActiveRunnable,
			EvidenceStatus:     EvidenceStatusComplete,
			OpenP0Count:        intPtr(1),
			RunnableCount:      intPtr(1),
			InFlightCount:      intPtr(0),
			BlockedCount:       intPtr(0),
			InFlightNonP0Count: intPtr(2),
			AutoResumeReady:    false,
			PreemptedStages:    P0PreemptedStages(),
			Summary:            "P0 active | <script>p0()</script> Bearer superSecretP0Token999999",
			ActionableBlockers: []PriorityP0Blocker{
				{
					Issue:              1301,
					Stage:              "review",
					BlockerCode:        "needs_human_hold",
					Reason:             "reason | <img src=x> ghp_p0BlockerSecret1234567890",
					NextOperatorAction: "run /resume | <b>now</b>",
				},
			},
		},
	}

	md1 := FormatWorkItemRetryMarkdown(rep)
	md2 := FormatWorkItemRetryMarkdown(rep)
	if md1 != md2 {
		t.Fatalf("FormatWorkItemRetryMarkdown is non-deterministic")
	}

	for _, secret := range []string{
		"ghp_abcdefghijklmnopqrstuvwxyz1234567890",
		"superSecretBearerToken999999",
		"verysecretvalue999",
		"ghp_repoSecret1234567890",
		"ghp_blockerSecretToken1234567890",
		"superSecretP0Token999999",
		"ghp_p0BlockerSecret1234567890",
	} {
		if strings.Contains(md1, secret) {
			t.Fatalf("FormatWorkItemRetryMarkdown leaked secret %q:\n%s", secret, md1)
		}
	}
	if !strings.Contains(md1, `\[REDACTED\]`) {
		t.Fatalf("expected escaped \\[REDACTED\\] marker in rendered Markdown:\n%s", md1)
	}
	for _, rawTag := range []string{"<script>", "<img", "<b>"} {
		if strings.Contains(md1, rawTag) {
			t.Fatalf("FormatWorkItemRetryMarkdown left unescaped HTML %q:\n%s", rawTag, md1)
		}
	}
	if !strings.Contains(md1, "&lt;script&gt;") || !strings.Contains(md1, `\|`) {
		t.Fatalf("expected escaped HTML and pipes in rendered Markdown:\n%s", md1)
	}
	if strings.Contains(md1, "warn6-should-be-bounded-out") || !strings.Contains(md1, "2 more warning(s) omitted") {
		t.Fatalf("FormatWorkItemRetryMarkdown failed to bound warnings:\n%s", md1)
	}
	for _, expectedSnippet := range []string{
		"## Work-Item Decisions",
		"## Blocker Summary",
		"active=`2` (quarantined=`1`, held_exempt_exhausted=`1`, escalated_needs_human=`0`, failing_retrying=`0`), resolved=`1`, indeterminate=`1`",
		"## Priority P0 Gate Diagnostics",
		"in_flight_non_p0=`2`",
		"**Auto-Resume Ready:** `false`",
		"**Preempted Stages:**",
	} {
		if !strings.Contains(md1, expectedSnippet) {
			t.Fatalf("FormatWorkItemRetryMarkdown missing %q:\n%s", expectedSnippet, md1)
		}
	}

	// Verify table rows never split columns on escaped pipes.
	for _, line := range strings.Split(md1, "\n") {
		if !strings.HasPrefix(line, "| ") {
			continue
		}
		unescaped := strings.ReplaceAll(line, `\|`, "")
		cols := strings.Count(unescaped, "|")
		if cols != 13 && cols != 10 && cols != 6 {
			t.Fatalf("unexpected column delimiter count %d in Markdown row %q", cols, line)
		}
	}
}
