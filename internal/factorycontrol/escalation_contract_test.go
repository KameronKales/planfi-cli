package factorycontrol

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
)

func TestEscalationContractV1(t *testing.T) {
	corpusDir := filepath.Join("testdata", "escalation", "v1")

	// 1. Verify pinned SHA256SUMS across every file in the portable v1 corpus.
	sumsRaw, err := os.ReadFile(filepath.Join(corpusDir, "SHA256SUMS"))
	if err != nil {
		t.Fatalf("read SHA256SUMS: %v", err)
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
		pinned[fields[1]] = fields[0]
	}

	entries, err := os.ReadDir(corpusDir)
	if err != nil {
		t.Fatalf("readdir %s: %v", corpusDir, err)
	}
	var inputFiles []string
	for _, ent := range entries {
		if ent.IsDir() || ent.Name() == "SHA256SUMS" {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(corpusDir, ent.Name()))
		if err != nil {
			t.Fatalf("read %s: %v", ent.Name(), err)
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
	if len(inputFiles) < 8 {
		t.Fatalf("expected at least 8 portable v1 input fixtures, got %d", len(inputFiles))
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

			// Authority fixtures verify ResolveHumanRetryReset and VerifyAdjudication semantically.
			if fixtureName == "human-retry-reset" {
				verifyResetContractFixture(t, inRaw, expRaw)
				return
			}
			if fixtureName == "adjudication" {
				verifyAdjudicationContractFixture(t, inRaw, expRaw)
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

			policy := DefaultEscalationPolicy()
			if inDoc.Policy != nil {
				policy = *inDoc.Policy
			}

			// Run the exact CLI evaluation path: EvaluateReviewEscalation -> filter TargetIssues -> EvaluatePriorityP0Gate.
			rep, err := EvaluateReviewEscalation(inDoc.Snapshot, inDoc.Snapshot.ControllerExport, policy)
			if err != nil {
				t.Fatalf("EvaluateReviewEscalation %s: %v", fixtureName, err)
			}
			if len(inDoc.TargetIssues) > 0 {
				wantSet := make(map[int]bool, len(inDoc.TargetIssues))
				for _, n := range inDoc.TargetIssues {
					wantSet[n] = true
				}
				filtered := make([]EscalationIssueRow, 0, len(inDoc.TargetIssues))
				for _, row := range rep.Issues {
					if wantSet[row.Issue] {
						filtered = append(filtered, row)
					}
				}
				rep.Issues = filtered
			}

			// Verify policy/budget parity.
			if rep.Policy != expDoc.Report.Policy || rep.PolicyVersion != expDoc.Report.PolicyVersion {
				t.Fatalf("policy mismatch:\ngot:  %+v (%q)\nwant: %+v (%q)", rep.Policy, rep.PolicyVersion, expDoc.Report.Policy, expDoc.Report.PolicyVersion)
			}

			// Verify P0 gate parity when expected (using evaluated rows just like the CLI).
			if expDoc.Report.PriorityP0 != nil {
				gotP0 := EvaluatePriorityP0Gate(inDoc.Snapshot, inDoc.Snapshot.ControllerExport, rep.Issues)
				wantP0 := expDoc.Report.PriorityP0
				if gotP0.GateState != wantP0.GateState ||
					gotP0.EvidenceStatus != wantP0.EvidenceStatus ||
					!reflect.DeepEqual(gotP0.OpenP0Count, wantP0.OpenP0Count) ||
					!reflect.DeepEqual(gotP0.RunnableCount, wantP0.RunnableCount) ||
					!reflect.DeepEqual(gotP0.InFlightCount, wantP0.InFlightCount) ||
					!reflect.DeepEqual(gotP0.BlockedCount, wantP0.BlockedCount) ||
					!reflect.DeepEqual(gotP0.MissingEvidence, wantP0.MissingEvidence) {
					t.Fatalf("p0 parity mismatch:\ngot:  %+v\nwant: %+v", gotP0, wantP0)
				}
				if len(gotP0.ActionableBlockers) != len(wantP0.ActionableBlockers) {
					t.Fatalf("p0 blockers len = %d, want %d", len(gotP0.ActionableBlockers), len(wantP0.ActionableBlockers))
				}
				for i := range gotP0.ActionableBlockers {
					gb, wb := gotP0.ActionableBlockers[i], wantP0.ActionableBlockers[i]
					if gb.Issue != wb.Issue || gb.BlockerCode != wb.BlockerCode || !reflect.DeepEqual(gb.Dependencies, wb.Dependencies) {
						t.Fatalf("p0 blocker[%d] mismatch:\ngot:  %+v\nwant: %+v", i, gb, wb)
					}
				}
				return
			}

			// Verify per-issue semantic parity (ordering, nulls, action_key, budgets, review_waived=false).
			if len(rep.Issues) != len(expDoc.Report.Issues) {
				t.Fatalf("issues len = %d, want %d", len(rep.Issues), len(expDoc.Report.Issues))
			}
			for i := range rep.Issues {
				g, w := rep.Issues[i], expDoc.Report.Issues[i]
				if g.Issue != w.Issue ||
					g.EvidenceStatus != w.EvidenceStatus ||
					g.RoutingAction != w.RoutingAction ||
					g.ReasonCode != w.ReasonCode ||
					!reflect.DeepEqual(g.BounceCount, w.BounceCount) ||
					!reflect.DeepEqual(g.CorrectiveRetriesUsed, w.CorrectiveRetriesUsed) ||
					g.ReviewWaived {
					t.Fatalf("issue[%d] mismatch:\ngot:  issue=%d ev=%q act=%q reason=%q bounces=%v retries=%v waived=%t\nwant: issue=%d ev=%q act=%q reason=%q bounces=%v retries=%v waived=false",
						i, g.Issue, g.EvidenceStatus, g.RoutingAction, g.ReasonCode, g.BounceCount, g.CorrectiveRetriesUsed, g.ReviewWaived,
						w.Issue, w.EvidenceStatus, w.RoutingAction, w.ReasonCode, w.BounceCount, w.CorrectiveRetriesUsed)
				}
				if w.ActionKey != "" && g.ActionKey != w.ActionKey {
					t.Fatalf("issue #%d action_key mismatch:\ngot:  %q\nwant: %q", g.Issue, g.ActionKey, w.ActionKey)
				}
				if g.Provenance != nil && g.Provenance.ReviewWaived {
					t.Fatalf("issue #%d provenance review_waived must be false", g.Issue)
				}
			}

			// Verify Markdown rendering is deterministic.
			md1 := FormatEscalationMarkdown(rep)
			md2 := FormatEscalationMarkdown(rep)
			if md1 != md2 || strings.TrimSpace(md1) == "" {
				t.Fatalf("FormatEscalationMarkdown is non-deterministic or empty")
			}
		})
	}

	// 3. Verify Markdown escaping and secret redaction explicitly.
	t.Run("markdown_escaping_and_redaction", func(t *testing.T) {
		rep := EscalationReport{
			Schema:        FactoryEscalationSchemaV1,
			DryRun:        true,
			Repository:    "synthetic/planfi-cli",
			PolicyVersion: DefaultEscalationPolicyVersion,
			Policy:        DefaultEscalationPolicy(),
			Issues: []EscalationIssueRow{{
				Issue:          999,
				Stage:          "ready",
				EvidenceStatus: EvidenceStatusComplete,
				RoutingAction:  EscalationActionEscalateNeedsHuman,
				ReasonCode:     "security_gate|test",
				Provenance: &EscalationProvenance{
					ActionableFindings: []string{
						"Leaked token ghp_1234567890abcdef1234567890abcdef1234 and <script>alert(1)</script> | pipe",
					},
				},
			}},
		}
		md := FormatEscalationMarkdown(rep)
		if strings.Contains(md, "ghp_1234567890abcdef1234567890abcdef1234") {
			t.Fatalf("Markdown leaked raw GitHub token:\n%s", md)
		}
		if strings.Contains(md, "<script>") {
			t.Fatalf("Markdown failed to escape raw HTML <script>:\n%s", md)
		}
		if !strings.Contains(md, `\|`) {
			t.Fatalf("Markdown failed to escape pipe delimiter:\n%s", md)
		}
	})
}

func verifyResetContractFixture(t *testing.T, inRaw, expRaw []byte) {
	t.Helper()
	type resetCaseInput struct {
		Name  string              `json:"name"`
		Input AuthorityResetInput `json:"input"`
	}
	type resetInputFile struct {
		Schema string           `json:"schema"`
		Cases  []resetCaseInput `json:"cases"`
	}
	type resetCaseExpected struct {
		Name     string `json:"name"`
		Expected any    `json:"expected"`
	}
	type resetExpectedFile struct {
		Schema string              `json:"schema"`
		Cases  []resetCaseExpected `json:"cases"`
	}
	var inFile resetInputFile
	if err := json.Unmarshal(inRaw, &inFile); err != nil {
		t.Fatalf("unmarshal reset input: %v", err)
	}
	var expFile resetExpectedFile
	if err := json.Unmarshal(expRaw, &expFile); err != nil {
		t.Fatalf("unmarshal reset expected: %v", err)
	}
	if len(inFile.Cases) == 0 || len(inFile.Cases) != len(expFile.Cases) {
		t.Fatalf("reset case count mismatch: input=%d expected=%d", len(inFile.Cases), len(expFile.Cases))
	}
	for i, tc := range inFile.Cases {
		got := mustCanonicalJSON(t, ResolveHumanRetryReset(tc.Input))
		if !reflect.DeepEqual(got, expFile.Cases[i].Expected) {
			t.Fatalf("reset case %q mismatch", tc.Name)
		}
	}
}

func verifyAdjudicationContractFixture(t *testing.T, inRaw, expRaw []byte) {
	t.Helper()
	type adjCaseInput struct {
		Name  string                     `json:"name"`
		Input AuthorityAdjudicationInput `json:"input"`
	}
	type adjInputFile struct {
		Schema string         `json:"schema"`
		Cases  []adjCaseInput `json:"cases"`
	}
	type adjCaseExpected struct {
		Name     string `json:"name"`
		Expected any    `json:"expected"`
	}
	type adjExpectedFile struct {
		Schema string            `json:"schema"`
		Cases  []adjCaseExpected `json:"cases"`
	}
	var inFile adjInputFile
	if err := json.Unmarshal(inRaw, &inFile); err != nil {
		t.Fatalf("unmarshal adjudication input: %v", err)
	}
	var expFile adjExpectedFile
	if err := json.Unmarshal(expRaw, &expFile); err != nil {
		t.Fatalf("unmarshal adjudication expected: %v", err)
	}
	if len(inFile.Cases) == 0 || len(inFile.Cases) != len(expFile.Cases) {
		t.Fatalf("adjudication case count mismatch: input=%d expected=%d", len(inFile.Cases), len(expFile.Cases))
	}
	for i, tc := range inFile.Cases {
		got := mustCanonicalJSON(t, VerifyAdjudication(tc.Input))
		if !reflect.DeepEqual(got, expFile.Cases[i].Expected) {
			t.Fatalf("adjudication case %q mismatch", tc.Name)
		}
	}
}
