package factorycontrol

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"testing"
)

func TestEscalationContractV1(t *testing.T) {
	corpusDir := filepath.Join("testdata", "escalation", "v1")

	// 1. Verify pinned SHA256SUMS bidirectionally across every file in the portable v1 corpus
	//    (plus UTF-8 without BOM and LF line endings for cross-platform determinism).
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
	hasDigestFixture := false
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
		if ent.Name() == "digest-pre-post.json" {
			hasDigestFixture = true
		}
	}
	for name := range pinned {
		if !seenOnDisk[name] {
			t.Fatalf("SHA256SUMS references missing file %s", name)
		}
	}
	if len(inputFiles) < 10 {
		t.Fatalf("expected at least 10 portable v1 input fixtures, got %d", len(inputFiles))
	}
	if !hasDigestFixture {
		t.Fatalf("expected digest-pre-post.json in portable v1 corpus")
	}
	sort.Strings(inputFiles)

	// 2. Verify every *.input.json / *.expected.json pair semantically.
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
			case "human-retry-reset":
				verifyContractHumanRetryResetFixture(t, inRaw, expRaw)
				return
			case "adjudication":
				verifyContractAdjudicationFixture(t, inRaw, expRaw)
				return
			}

			var inDoc EscalationGoldenFixtureInput
			if err := json.Unmarshal(inRaw, &inDoc); err != nil {
				t.Fatalf("unmarshal input: %v", err)
			}
			if inDoc.Schema != EscalationGoldenCorpusSchemaV1 {
				t.Fatalf("input schema = %q, want %q", inDoc.Schema, EscalationGoldenCorpusSchemaV1)
			}
			var expDoc EscalationGoldenFixtureExpected
			if err := json.Unmarshal(expRaw, &expDoc); err != nil {
				t.Fatalf("unmarshal expected: %v", err)
			}
			if expDoc.Schema != EscalationGoldenCorpusSchemaV1 {
				t.Fatalf("expected schema = %q, want %q", expDoc.Schema, EscalationGoldenCorpusSchemaV1)
			}

			policy := DefaultEscalationPolicy()
			if inDoc.Policy != nil {
				policy = *inDoc.Policy
			}

			// Route through the exact shared EvaluateEscalation entrypoint used by
			// `cmd/factory-control evaluate-escalation`.
			opts := EscalationEvaluationOptions{
				Policy:       policy,
				Export:       inDoc.Snapshot.ControllerExport,
				TargetIssues: inDoc.TargetIssues,
				IncludeP0:    expDoc.Report.PriorityP0 != nil,
			}
			rep, err := EvaluateEscalation(inDoc.Snapshot, opts)
			if err != nil {
				t.Fatalf("EvaluateEscalation(%s): %v", fixtureName, err)
			}
			rep2, err := EvaluateEscalation(inDoc.Snapshot, opts)
			if err != nil {
				t.Fatalf("EvaluateEscalation(%s) repeat: %v", fixtureName, err)
			}
			b1, _ := json.Marshal(rep)
			b2, _ := json.Marshal(rep2)
			if string(b1) != string(b2) {
				t.Fatalf("EvaluateEscalation(%s) is non-deterministic", fixtureName)
			}

			// Verify top-level header, dry_run, and policy budgets on every fixture.
			if !rep.DryRun {
				t.Fatalf("report.DryRun = false, want true")
			}
			if rep.Schema != expDoc.Report.Schema ||
				rep.Repository != expDoc.Report.Repository ||
				rep.PolicyVersion != expDoc.Report.PolicyVersion ||
				rep.Policy != expDoc.Report.Policy {
				t.Fatalf("report header/policy mismatch:\ngot:  schema=%q repo=%q policy_version=%q policy=%+v\nwant: schema=%q repo=%q policy_version=%q policy=%+v",
					rep.Schema, rep.Repository, rep.PolicyVersion, rep.Policy,
					expDoc.Report.Schema, expDoc.Report.Repository, expDoc.Report.PolicyVersion, expDoc.Report.Policy)
			}

			// Verify ascending issue ordering and review_waived=false invariant across all rows.
			for i, row := range rep.Issues {
				if row.ReviewWaived {
					t.Fatalf("issue #%d has review_waived=true", row.Issue)
				}
				if i > 0 && rep.Issues[i-1].Issue >= row.Issue {
					t.Fatalf("issues not strictly ascending: %d >= %d", rep.Issues[i-1].Issue, row.Issue)
				}
				if row.Provenance != nil {
					if err := ValidateEscalationProvenance(*row.Provenance); err != nil {
						t.Fatalf("issue #%d invalid provenance: %v", row.Issue, err)
					}
					comment, err := FormatEscalationProvenanceComment(*row.Provenance)
					if err != nil {
						t.Fatalf("issue #%d FormatEscalationProvenanceComment: %v", row.Issue, err)
					}
					parsed, err := ParseEscalationProvenanceEnvelope(comment)
					if err != nil {
						t.Fatalf("issue #%d ParseEscalationProvenanceEnvelope round-trip: %v", row.Issue, err)
					}
					if parsed.ReviewWaived || parsed.ActionKey != row.ActionKey {
						t.Fatalf("issue #%d provenance round-trip mismatch: %+v", row.Issue, parsed)
					}
				}
			}

			// P0 fixtures verify full semantic JSON parity of PriorityP0 (including
			// JSON nulls for unknown counts, missing_evidence, and actionable_blockers)
			// produced through the shared EvaluateEscalation pipeline.
			if expDoc.Report.PriorityP0 != nil {
				if rep.PriorityP0 == nil {
					t.Fatalf("expected non-nil priority_p0 diagnostics")
				}
				assertJSONSemanticEqual(t, fixtureName+".priority_p0", rep.PriorityP0, expDoc.Report.PriorityP0)
				if expDoc.Report.PriorityP0.GateState == P0GateStateIndeterminate {
					rawP0, _ := json.Marshal(rep.PriorityP0)
					var obj map[string]any
					_ = json.Unmarshal(rawP0, &obj)
					for _, k := range []string{"runnable_count", "in_flight_count", "blocked_count"} {
						if v, present := obj[k]; !present || v != nil {
							t.Fatalf("%s: expected literal JSON null for %s, got present=%v val=%v", fixtureName, k, present, v)
						}
					}
				}
				md1 := FormatEscalationMarkdown(rep)
				md2 := FormatEscalationMarkdown(rep)
				if md1 != md2 || !strings.Contains(md1, "## Priority P0 Gate Diagnostics") {
					t.Fatalf("FormatEscalationMarkdown(%s) non-deterministic or missing P0 section", fixtureName)
				}
				return
			}

			// Standard escalation fixtures: compare full report when expected includes
			// full PR/provenance detail (incident, review-trust, legacy-incomplete), or
			// compare every issue-level contract field + policy/budgets/nulls/action_key
			// when expected uses compact summary rows (replay-idempotency, custom-ci-only-budget,
			// financial-boundaries).
			if isCompactExpectedReport(expDoc.Report) {
				assertCompactEscalationReportParity(t, fixtureName, rep, expDoc.Report)
			} else {
				assertJSONSemanticEqual(t, fixtureName+".report", rep, expDoc.Report)
			}

			// Verify incident attribution comparison (legacy [2,2,2,2] vs canonical [1,1,0,0]).
			if expDoc.AttributionComparison != nil {
				comp, _, err := CompareLegacyVsCanonicalAttribution(inDoc.Snapshot, policy, inDoc.TargetIssues)
				if err != nil {
					t.Fatalf("CompareLegacyVsCanonicalAttribution(%s): %v", fixtureName, err)
				}
				assertJSONSemanticEqual(t, fixtureName+".attribution_comparison", comp, *expDoc.AttributionComparison)
			}

			// Verify Markdown rendering is deterministic.
			md1 := FormatEscalationMarkdown(rep)
			md2 := FormatEscalationMarkdown(rep)
			if md1 != md2 || strings.TrimSpace(md1) == "" {
				t.Fatalf("FormatEscalationMarkdown(%s) is non-deterministic or empty", fixtureName)
			}
		})
	}

	// 3. Verify digest-pre-post.json (AC-8 / INV-0001-05).
	t.Run("digest-pre-post", func(t *testing.T) {
		verifyContractDigestPrePostFixture(t, filepath.Join(corpusDir, "digest-pre-post.json"))
	})

	// 4. Verify live fake-GitHub vs offline parity (AC-10 / read-only GET-only).
	t.Run("live-fake-github-vs-offline-parity", func(t *testing.T) {
		verifyContractLiveVsOfflineParity(t, corpusDir)
	})

	// 5. Verify Markdown escaping, secret redaction, finding bounding, and standalone
	//    provenance comment spec-digest preservation.
	t.Run("markdown-escaping-redaction-and-provenance-comment", func(t *testing.T) {
		verifyContractMarkdownAndProvenanceRendering(t)
	})
}

func verifyContractHumanRetryResetFixture(t *testing.T, inRaw, expRaw []byte) {
	t.Helper()
	var inFile struct {
		Schema string `json:"schema"`
		Cases  []struct {
			Name  string              `json:"name"`
			Input AuthorityResetInput `json:"input"`
		} `json:"cases"`
	}
	var expFile struct {
		Schema string `json:"schema"`
		Cases  []struct {
			Name     string `json:"name"`
			Expected any    `json:"expected"`
		} `json:"cases"`
	}
	if err := json.Unmarshal(inRaw, &inFile); err != nil {
		t.Fatalf("unmarshal human-retry-reset input: %v", err)
	}
	if err := json.Unmarshal(expRaw, &expFile); err != nil {
		t.Fatalf("unmarshal human-retry-reset expected: %v", err)
	}
	if inFile.Schema != EscalationGoldenCorpusSchemaV1 || expFile.Schema != EscalationGoldenCorpusSchemaV1 {
		t.Fatalf("unexpected human-retry-reset schema: in=%q exp=%q", inFile.Schema, expFile.Schema)
	}
	if len(inFile.Cases) == 0 || len(inFile.Cases) != len(expFile.Cases) {
		t.Fatalf("human-retry-reset case count mismatch: in=%d exp=%d", len(inFile.Cases), len(expFile.Cases))
	}
	for i, tc := range inFile.Cases {
		if tc.Name != expFile.Cases[i].Name {
			t.Fatalf("case[%d] name mismatch: %q vs %q", i, tc.Name, expFile.Cases[i].Name)
		}
		got := ResolveHumanRetryReset(tc.Input)
		if got.ReviewWaived {
			t.Fatalf("reset case %q unexpectedly set review_waived=true", tc.Name)
		}
		gotJSON := mustCanonicalJSON(t, got)
		if !reflect.DeepEqual(gotJSON, expFile.Cases[i].Expected) {
			gBytes, _ := json.MarshalIndent(gotJSON, "", "  ")
			wBytes, _ := json.MarshalIndent(expFile.Cases[i].Expected, "", "  ")
			t.Fatalf("human-retry-reset case %q mismatch:\ngot:\n%s\nwant:\n%s", tc.Name, gBytes, wBytes)
		}
	}
}

func verifyContractAdjudicationFixture(t *testing.T, inRaw, expRaw []byte) {
	t.Helper()
	var inFile struct {
		Schema string `json:"schema"`
		Cases  []struct {
			Name  string                     `json:"name"`
			Input AuthorityAdjudicationInput `json:"input"`
		} `json:"cases"`
	}
	var expFile struct {
		Schema string `json:"schema"`
		Cases  []struct {
			Name     string `json:"name"`
			Expected any    `json:"expected"`
		} `json:"cases"`
	}
	if err := json.Unmarshal(inRaw, &inFile); err != nil {
		t.Fatalf("unmarshal adjudication input: %v", err)
	}
	if err := json.Unmarshal(expRaw, &expFile); err != nil {
		t.Fatalf("unmarshal adjudication expected: %v", err)
	}
	if inFile.Schema != EscalationGoldenCorpusSchemaV1 || expFile.Schema != EscalationGoldenCorpusSchemaV1 {
		t.Fatalf("unexpected adjudication schema: in=%q exp=%q", inFile.Schema, expFile.Schema)
	}
	if len(inFile.Cases) == 0 || len(inFile.Cases) != len(expFile.Cases) {
		t.Fatalf("adjudication case count mismatch: in=%d exp=%d", len(inFile.Cases), len(expFile.Cases))
	}
	for i, tc := range inFile.Cases {
		if tc.Name != expFile.Cases[i].Name {
			t.Fatalf("case[%d] name mismatch: %q vs %q", i, tc.Name, expFile.Cases[i].Name)
		}
		got := VerifyAdjudication(tc.Input)
		if got.ReviewWaived {
			t.Fatalf("adjudication case %q unexpectedly set review_waived=true", tc.Name)
		}
		gotJSON := mustCanonicalJSON(t, got)
		if !reflect.DeepEqual(gotJSON, expFile.Cases[i].Expected) {
			gBytes, _ := json.MarshalIndent(gotJSON, "", "  ")
			wBytes, _ := json.MarshalIndent(expFile.Cases[i].Expected, "", "  ")
			t.Fatalf("adjudication case %q mismatch:\ngot:\n%s\nwant:\n%s", tc.Name, gBytes, wBytes)
		}
	}
}

func isCompactExpectedReport(want EscalationReport) bool {
	for _, row := range want.Issues {
		if row.ActivePR != nil && len(row.PRs) == 0 {
			return true
		}
	}
	return false
}

func assertCompactEscalationReportParity(t *testing.T, label string, got, want EscalationReport) {
	t.Helper()
	// Normalize PRs and Provenance on a shallow copy when the compact golden fixture
	// intentionally leaves prs=[] and omits provenance, while keeping every single
	// top-level and per-issue contract field (nulls, ordering, action_key, budgets,
	// bounce_count, corrective_retries_used, failure_class, routing_action, reason_code).
	if len(got.Issues) != len(want.Issues) {
		t.Fatalf("%s: issues len = %d, want %d", label, len(got.Issues), len(want.Issues))
	}
	gotCopy := got
	gotCopy.Issues = make([]EscalationIssueRow, len(got.Issues))
	for i := range got.Issues {
		row := got.Issues[i]
		if len(want.Issues[i].PRs) == 0 {
			row.PRs = []EscalationPREvidenceRow{}
		}
		if want.Issues[i].Provenance == nil {
			row.Provenance = nil
		}
		gotCopy.Issues[i] = row
	}
	assertJSONSemanticEqual(t, label+".report", gotCopy, want)
}

func verifyContractDigestPrePostFixture(t *testing.T, fixturePath string) {
	t.Helper()
	raw, err := os.ReadFile(fixturePath)
	if err != nil {
		t.Fatalf("read %s: %v", fixturePath, err)
	}
	var fx digestPrePostFixture
	if err := json.Unmarshal(raw, &fx); err != nil {
		t.Fatalf("unmarshal %s: %v", fixturePath, err)
	}
	if fx.Schema != EscalationGoldenCorpusSchemaV1 || fx.Fixture != "digest-pre-post" {
		t.Fatalf("unexpected digest-pre-post header: schema=%q fixture=%q", fx.Schema, fx.Fixture)
	}
	preDigest := ComputeSpecDigest(fx.BaseIssue)
	if preDigest != fx.PreExpected.SpecDigestSHA256 {
		t.Fatalf("pre spec digest = %s, want %s", preDigest, fx.PreExpected.SpecDigestSHA256)
	}
	preRes := ValidateArchApproval(fx.BaseIssue, ArchApprovalOptions{SpecAuthorIdentity: "anthropic/claude-opus-4"})
	if preRes.Approved != fx.PreExpected.Approved || preRes.Status != fx.PreExpected.Status || preRes.NextStage != fx.PreExpected.NextStage {
		t.Fatalf("pre approval mismatch: got=(%v,%q,%q) want=(%v,%q,%q)",
			preRes.Approved, preRes.Status, preRes.NextStage,
			fx.PreExpected.Approved, fx.PreExpected.Status, fx.PreExpected.NextStage)
	}
	for _, tc := range fx.Cases {
		iss := cloneIssueForDigestTest(fx.BaseIssue)
		switch tc.Operation {
		case "append_comments":
			for i, c := range tc.Comments {
				if got := IsDesignatedControlEnvelopeActor(c); got != tc.Expected.DesignatedActor[i] {
					t.Fatalf("case %s comment[%d] designated=%v, want %v", tc.Name, i, got, tc.Expected.DesignatedActor[i])
				}
				if got := IsStandaloneControlEnvelopeComment(iss.Number, c); got != tc.Expected.StandaloneEnvelopeRecognized[i] {
					t.Fatalf("case %s comment[%d] standalone=%v, want %v", tc.Name, i, got, tc.Expected.StandaloneEnvelopeRecognized[i])
				}
			}
			iss.Comments = append(iss.Comments, tc.Comments...)
		case "edit_prd_comment":
			for i := range iss.Comments {
				if iss.Comments[i].ID == tc.TargetCommentID {
					iss.Comments[i].Body = strings.Replace(iss.Comments[i].Body, tc.ReplaceOld, tc.ReplaceNew, 1)
				}
			}
		case "edit_issue_body":
			iss.Body = strings.Replace(iss.Body, tc.ReplaceOld, tc.ReplaceNew, 1)
		default:
			t.Fatalf("unsupported operation %q in digest-pre-post case %s", tc.Operation, tc.Name)
		}
		postDigest := ComputeSpecDigest(iss)
		if (postDigest == preDigest) != tc.Expected.DigestUnchanged {
			t.Fatalf("digest-pre-post case %s: digest_unchanged=%v, want %v", tc.Name, postDigest == preDigest, tc.Expected.DigestUnchanged)
		}
		postRes := ValidateArchApproval(iss, ArchApprovalOptions{SpecAuthorIdentity: "anthropic/claude-opus-4"})
		if postRes.Approved != tc.Expected.Approved || postRes.Status != tc.Expected.Status || postRes.NextStage != tc.Expected.NextStage {
			t.Fatalf("digest-pre-post case %s: approval=(%v,%q,%q), want (%v,%q,%q)",
				tc.Name, postRes.Approved, postRes.Status, postRes.NextStage,
				tc.Expected.Approved, tc.Expected.Status, tc.Expected.NextStage)
		}
	}
}

func verifyContractLiveVsOfflineParity(t *testing.T, corpusDir string) {
	t.Helper()
	inRaw, err := os.ReadFile(filepath.Join(corpusDir, "incident.input.json"))
	if err != nil {
		t.Fatalf("read incident.input.json: %v", err)
	}
	var inDoc EscalationGoldenFixtureInput
	if err := json.Unmarshal(inRaw, &inDoc); err != nil {
		t.Fatalf("unmarshal incident.input.json: %v", err)
	}
	policy := DefaultEscalationPolicy()
	if inDoc.Policy != nil {
		policy = *inDoc.Policy
	}

	offlineRep, err := EvaluateEscalation(inDoc.Snapshot, EscalationEvaluationOptions{
		Policy:       policy,
		Export:       inDoc.Snapshot.ControllerExport,
		TargetIssues: inDoc.TargetIssues,
		IncludeP0:    true,
	})
	if err != nil {
		t.Fatalf("offline EvaluateEscalation: %v", err)
	}

	// Serve the identical incident topology over a strictly read-only fake GitHub API.
	repo := inDoc.Snapshot.Repository
	openIssues := make([]map[string]any, 0)
	closedIssues := make([]map[string]any, 0)
	for _, iss := range inDoc.Snapshot.Issues {
		labels := make([]map[string]any, 0, len(iss.Labels))
		for _, l := range iss.Labels {
			labels = append(labels, map[string]any{"name": l})
		}
		body := iss.Body
		if body == "" && iss.ParentIssue > 0 {
			body = fmt.Sprintf("Parent capability: #%d\n", iss.ParentIssue)
		}
		obj := map[string]any{
			"number":             iss.Number,
			"title":              iss.Title,
			"body":               body,
			"state":              iss.State,
			"comments":           0,
			"author_association": iss.AuthorAssociation,
			"user":               map[string]any{"login": iss.Author},
			"labels":             labels,
		}
		if strings.EqualFold(iss.State, "closed") {
			closedIssues = append(closedIssues, obj)
		} else {
			openIssues = append(openIssues, obj)
		}
	}
	openPRs := make([]map[string]any, 0)
	closedPRs := make([]map[string]any, 0)
	reviewsByPR := make(map[int][]map[string]any)
	for _, pr := range inDoc.Snapshot.PullRequests {
		obj := map[string]any{
			"number":             pr.Number,
			"title":              pr.Title,
			"body":               pr.Body,
			"state":              pr.State,
			"draft":              pr.Draft != nil && *pr.Draft,
			"author_association": pr.AuthorAssociation,
			"user":               map[string]any{"login": pr.Author},
			"head": map[string]any{
				"ref":  pr.HeadRef,
				"sha":  pr.HeadSHA,
				"repo": map[string]any{"full_name": pr.HeadRepoFullName},
			},
			"base": map[string]any{
				"ref":  pr.BaseRef,
				"repo": map[string]any{"full_name": pr.BaseRepoFullName},
			},
		}
		if !pr.CreatedAt.IsZero() {
			obj["created_at"] = pr.CreatedAt.Format("2006-01-02T15:04:05Z")
		}
		if pr.MergedAt != nil {
			obj["merged_at"] = pr.MergedAt.Format("2006-01-02T15:04:05Z")
		}
		if pr.ClosedAt != nil {
			obj["closed_at"] = pr.ClosedAt.Format("2006-01-02T15:04:05Z")
		}
		if strings.EqualFold(pr.State, "closed") {
			closedPRs = append(closedPRs, obj)
		} else {
			openPRs = append(openPRs, obj)
		}
		revs := make([]map[string]any, 0, len(pr.Reviews))
		for _, r := range pr.Reviews {
			rObj := map[string]any{
				"id":                 r.ID,
				"state":              r.State,
				"body":               r.Body,
				"commit_id":          r.CommitID,
				"author_association": r.AuthorAssociation,
				"user":               map[string]any{"login": r.Author},
			}
			if r.SubmittedAt != nil {
				rObj["submitted_at"] = r.SubmittedAt.Format("2006-01-02T15:04:05Z")
			}
			revs = append(revs, rObj)
		}
		reviewsByPR[pr.Number] = revs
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
				writeJSON(w, closedIssues)
				return
			}
			writeJSON(w, openIssues)
		case r.URL.Path == prefix+"/pulls":
			if r.URL.Query().Get("state") == "closed" {
				writeJSON(w, closedPRs)
				return
			}
			writeJSON(w, openPRs)
		case strings.HasPrefix(r.URL.Path, prefix+"/pulls/") && strings.HasSuffix(r.URL.Path, "/reviews"):
			numStr := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, prefix+"/pulls/"), "/reviews")
			n, _ := strconv.Atoi(numStr)
			writeJSON(w, reviewsByPR[n])
		case strings.HasPrefix(r.URL.Path, prefix+"/issues/") && strings.HasSuffix(r.URL.Path, "/comments"):
			writeJSON(w, []any{})
		case strings.HasPrefix(r.URL.Path, prefix+"/issues/") && strings.HasSuffix(r.URL.Path, "/timeline"):
			writeJSON(w, []any{})
		case strings.HasPrefix(r.URL.Path, prefix+"/commits/") && strings.HasSuffix(r.URL.Path, "/check-runs"):
			writeJSON(w, map[string]any{"total_count": 0, "check_runs": []any{}})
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

	liveRep, err := EvaluateEscalation(liveSnap, EscalationEvaluationOptions{
		Policy:       policy,
		Export:       inDoc.Snapshot.ControllerExport,
		TargetIssues: inDoc.TargetIssues,
		IncludeP0:    true,
	})
	if err != nil {
		t.Fatalf("live EvaluateEscalation: %v", err)
	}

	assertJSONSemanticEqual(t, "live-vs-offline.report", liveRep, offlineRep)
}

func verifyContractMarkdownAndProvenanceRendering(t *testing.T) {
	t.Helper()
	longFinding := strings.Repeat("x", DefaultMaxProvenanceFindingBytes+80)
	rawFindings := []string{
		"leaked ghp_abcdefghijklmnopqrstuvwxyz1234567890 | <script>alert(1)</script> --> end",
		"Authorization: Bearer superSecretBearerToken999999 `inline` [link]",
		longFinding,
		"finding-4",
		"finding-5",
		"finding-6-should-be-bounded-out",
		"finding-7-should-be-bounded-out",
	}
	head := "1111111111111111111111111111111111111111"
	actionKey := BuildEscalationActionKey("synthetic/planfi|<b>", 2053, intPtr(2060), 0, 1, head, EscalationActionCorrectiveRetry)
	prov := EscalationProvenance{
		Schema:             FactoryEscalationSchemaV1,
		Repository:         "synthetic/planfi-cli",
		Issue:              2053,
		PR:                 intPtr(2060),
		PRNumbers:          []int{2060},
		HeadSHA:            head,
		Epoch:              intPtr(0),
		PolicyVersion:      DefaultEscalationPolicyVersion,
		FailureClass:       FailureClassImplementationDefect,
		RoutingAction:      EscalationActionCorrectiveRetry,
		ReasonCode:         "bounded_corrective_retry",
		ActionKey:          actionKey,
		ReviewIDs:          []int64{91},
		CIAttempts:         []CIAttemptEvidence{},
		ActionableFindings: rawFindings,
		ReviewWaived:       true, // must be forced false by FormatEscalationProvenanceComment
	}

	comment, err := FormatEscalationProvenanceComment(prov)
	if err != nil {
		t.Fatalf("FormatEscalationProvenanceComment: %v", err)
	}
	if strings.Contains(comment, "ghp_abcdefghijklmnopqrstuvwxyz1234567890") || strings.Contains(comment, "superSecretBearerToken999999") {
		t.Fatalf("FormatEscalationProvenanceComment leaked secret: %s", comment)
	}
	if strings.Contains(comment, "finding-6-should-be-bounded-out") {
		t.Fatalf("FormatEscalationProvenanceComment failed to bound findings: %s", comment)
	}
	parsed, err := ParseEscalationProvenanceEnvelope(comment)
	if err != nil {
		t.Fatalf("ParseEscalationProvenanceEnvelope failed on rendered comment: %v", err)
	}
	if parsed.ReviewWaived {
		t.Fatalf("FormatEscalationProvenanceComment must force review_waived=false")
	}
	if len(parsed.ActionableFindings) != DefaultMaxProvenanceFindings {
		t.Fatalf("expected %d bounded findings, got %d", DefaultMaxProvenanceFindings, len(parsed.ActionableFindings))
	}
	for _, f := range parsed.ActionableFindings {
		if len(f) > DefaultMaxProvenanceFindingBytes {
			t.Fatalf("finding exceeded byte cap (%d > %d)", len(f), DefaultMaxProvenanceFindingBytes)
		}
	}

	// Verify standalone provenance comment preserves ComputeSpecDigest for designated actors.
	baseIssue := Issue{
		Number: 2053,
		Title:  "Spec digest preservation check",
		Body:   "Requirement text",
		State:  "open",
		Labels: []string{"type:capability", "stage:arch-review"},
	}
	preDigest := ComputeSpecDigest(baseIssue)
	postIssue := cloneIssueForDigestTest(baseIssue)
	postIssue.Comments = append(postIssue.Comments, Comment{
		ID:                501,
		Author:            "factory-controller",
		AuthorAssociation: "OWNER",
		Body:              comment,
	})
	if got := ComputeSpecDigest(postIssue); got != preDigest {
		t.Fatalf("FormatEscalationProvenanceComment mutated ComputeSpecDigest: got %s want %s", got, preDigest)
	}

	// Verify FormatEscalationMarkdown escapes HTML/table injection, redacts secrets,
	// bounds findings, and is deterministic.
	rep := EscalationReport{
		Schema:        FactoryEscalationSchemaV1,
		DryRun:        true,
		Repository:    "synthetic/repo|ghp_secretTokenInRepo1234567890|<script>alert(1)</script>",
		PolicyVersion: "adaptive-v3",
		Policy:        DefaultEscalationPolicy(),
		Issues: []EscalationIssueRow{
			{
				Issue:                 2053,
				Stage:                 "review|<img src=x>",
				EvidenceStatus:        EvidenceStatusComplete,
				BounceCount:           intPtr(1),
				CorrectiveRetriesUsed: intPtr(0),
				FailureClass:          FailureClassImplementationDefect,
				RoutingAction:         EscalationActionCorrectiveRetry,
				ReasonCode:            "bounded_corrective_retry",
				ActivePR:              intPtr(2060),
				Provenance:            &prov,
			},
		},
		PriorityP0: &PriorityP0Diagnostics{
			Schema:         PriorityP0DiagnosticsSchemaV1,
			GateState:      P0GateStateDeadlocked,
			EvidenceStatus: EvidenceStatusComplete,
			OpenP0Count:    intPtr(1),
			RunnableCount:  intPtr(0),
			InFlightCount:  intPtr(0),
			BlockedCount:   intPtr(1),
			Summary:        "blocked with <script>bad()</script> and Bearer superSecretSummaryToken12345",
			ActionableBlockers: []PriorityP0Blocker{
				{
					Issue:              2053,
					Stage:              "ready",
					BlockerCode:        "needs_human_hold",
					Reason:             "reason | <script>x</script> ghp_blockerSecretToken1234567890",
					NextOperatorAction: "run /resume | <b>now</b>",
				},
			},
		},
	}

	md1 := FormatEscalationMarkdown(rep)
	md2 := FormatEscalationMarkdown(rep)
	if md1 != md2 {
		t.Fatalf("FormatEscalationMarkdown is non-deterministic")
	}
	for _, secret := range []string{
		"ghp_abcdefghijklmnopqrstuvwxyz1234567890",
		"superSecretBearerToken999999",
		"ghp_secretTokenInRepo1234567890",
		"superSecretSummaryToken12345",
		"ghp_blockerSecretToken1234567890",
	} {
		if strings.Contains(md1, secret) {
			t.Fatalf("FormatEscalationMarkdown leaked secret %q:\n%s", secret, md1)
		}
	}
	if !strings.Contains(md1, `\[REDACTED\]`) {
		t.Fatalf("expected escaped \\[REDACTED\\] marker in rendered Markdown:\n%s", md1)
	}
	for _, rawTag := range []string{"<script>", "<img", "<b>"} {
		if strings.Contains(md1, rawTag) {
			t.Fatalf("FormatEscalationMarkdown left unescaped HTML %q:\n%s", rawTag, md1)
		}
	}
	if !strings.Contains(md1, "&lt;script&gt;") || !strings.Contains(md1, `\|`) {
		t.Fatalf("expected escaped HTML and pipe characters in Markdown:\n%s", md1)
	}
	if strings.Contains(md1, "finding-6-should-be-bounded-out") {
		t.Fatalf("FormatEscalationMarkdown failed to bound findings:\n%s", md1)
	}
	// Verify every table row in rendered Markdown has consistent column count (no broken pipes).
	for _, line := range strings.Split(md1, "\n") {
		if strings.HasPrefix(line, "| #2053 ") {
			if strings.Contains(line, "<script>") || strings.Contains(line, "<img") {
				t.Fatalf("table row contains unescaped HTML: %s", line)
			}
			// Escaped pipes `\|` must not split columns.
			unescaped := strings.ReplaceAll(line, `\|`, "")
			cols := strings.Count(unescaped, "|")
			if cols != 10 && cols != 6 {
				t.Fatalf("unexpected column delimiter count %d in row %q (unescaped=%q)", cols, line, unescaped)
			}
		}
	}
	if strings.Contains(md1, "\r\n") {
		t.Fatalf("FormatEscalationMarkdown emitted CRLF")
	}
	_ = fmt.Sprintf("verified %d bytes", len(md1))
}
