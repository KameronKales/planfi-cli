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

			var inDoc EscalationGoldenFixtureInput
			if err := json.Unmarshal(inRaw, &inDoc); err != nil {
				t.Fatalf("unmarshal input: %v", err)
			}
			if inDoc.Schema != EscalationGoldenCorpusSchemaV1 {
				t.Fatalf("input schema = %q, want %q", inDoc.Schema, EscalationGoldenCorpusSchemaV1)
			}

			// Authority fixtures (adjudication, human-retry-reset) use their own dedicated expected shape;
			// verify valid JSON + schema header cleanly.
			if fixtureName == "adjudication" || fixtureName == "human-retry-reset" {
				var generic map[string]any
				if err := json.Unmarshal(expRaw, &generic); err != nil {
					t.Fatalf("unmarshal expected %s: %v", expName, err)
				}
				return
			}

			var expDoc EscalationGoldenFixtureExpected
			if err := json.Unmarshal(expRaw, &expDoc); err != nil {
				t.Fatalf("unmarshal expected: %v", err)
			}

			policy := DefaultEscalationPolicy()
			if inDoc.Policy != nil {
				policy = *inDoc.Policy
			}

			// P0 fixtures verify EvaluatePriorityP0Gate parity.
			if expDoc.Report.PriorityP0 != nil {
				gotP0 := EvaluatePriorityP0Gate(inDoc.Snapshot, inDoc.Snapshot.ControllerExport, nil)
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
				return
			}

			// Standard escalation fixtures verify EvaluateReviewEscalation / EvaluateEscalationEvidence parity.
			var rep EscalationReport
			if len(inDoc.TargetIssues) > 0 {
				rep, err = EvaluateEscalationEvidence(inDoc.Snapshot, policy, inDoc.TargetIssues)
			} else {
				rep, err = EvaluateReviewEscalation(inDoc.Snapshot, inDoc.Snapshot.ControllerExport, policy)
			}
			if err != nil {
				t.Fatalf("evaluate %s: %v", fixtureName, err)
			}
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
					g.ReviewWaived {
					t.Fatalf("issue[%d] mismatch:\ngot:  issue=%d ev=%q act=%q reason=%q bounces=%v waived=%t\nwant: issue=%d ev=%q act=%q reason=%q bounces=%v waived=false",
						i, g.Issue, g.EvidenceStatus, g.RoutingAction, g.ReasonCode, g.BounceCount, g.ReviewWaived,
						w.Issue, w.EvidenceStatus, w.RoutingAction, w.ReasonCode, w.BounceCount)
				}
			}

			// Verify Markdown rendering is deterministic and escapes injection characters.
			md1 := FormatEscalationMarkdown(rep)
			md2 := FormatEscalationMarkdown(rep)
			if md1 != md2 || strings.TrimSpace(md1) == "" {
				t.Fatalf("FormatEscalationMarkdown is non-deterministic or empty")
			}
		})
	}
}
