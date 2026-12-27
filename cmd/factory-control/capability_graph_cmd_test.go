package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/internal/factorycontrol"
)

func TestCLIEvaluateCapabilityGraph(t *testing.T) {
	corpusDir := filepath.Join("..", "..", "internal", "factorycontrol", "testdata", "capability-graph", "v1")

	t.Run("replay_all_v1_corpus_fixtures_json_offline_deterministic", func(t *testing.T) {
		entries, err := os.ReadDir(corpusDir)
		if err != nil {
			t.Fatalf("readdir corpus: %v", err)
		}
		var inputFiles []string
		for _, ent := range entries {
			if !ent.IsDir() && strings.HasSuffix(ent.Name(), ".input.json") {
				inputFiles = append(inputFiles, ent.Name())
			}
		}
		sort.Strings(inputFiles)
		if len(inputFiles) < 8 {
			t.Fatalf("expected at least 8 v1 corpus input fixtures, got %d", len(inputFiles))
		}

		for _, inName := range inputFiles {
			fixtureName := strings.TrimSuffix(inName, ".input.json")
			t.Run(fixtureName, func(t *testing.T) {
				fixturePath := filepath.Join(corpusDir, inName)
				expPath := filepath.Join(corpusDir, fixtureName+".expected.json")

				var out1, err1 bytes.Buffer
				code1 := run([]string{"evaluate-capability-graph", "--fixture", fixturePath, "--format", "json"}, &out1, &err1)
				if code1 != 0 {
					t.Fatalf("run 1 exit=%d stderr=%s", code1, err1.String())
				}

				var out2, err2 bytes.Buffer
				code2 := run([]string{"evaluate-capability-graph", "--fixture", fixturePath, "--format", "json"}, &out2, &err2)
				if code2 != 0 {
					t.Fatalf("run 2 exit=%d stderr=%s", code2, err2.String())
				}
				if !bytes.Equal(out1.Bytes(), out2.Bytes()) {
					t.Fatalf("non-deterministic JSON output for %s", fixtureName)
				}

				var gotResult factorycontrol.CapabilityGraphResult
				if err := json.Unmarshal(out1.Bytes(), &gotResult); err != nil {
					t.Fatalf("unmarshal CLI JSON output: %v", err)
				}
				expRaw, err := os.ReadFile(expPath)
				if err != nil {
					t.Fatalf("read expected %s: %v", expPath, err)
				}
				var expDoc factorycontrol.CapabilityGraphCorpusFixtureExpected
				if err := json.Unmarshal(expRaw, &expDoc); err != nil {
					t.Fatalf("unmarshal expected %s: %v", expPath, err)
				}

				var gotGeneric, wantGeneric any
				gb, _ := json.Marshal(gotResult)
				wb, _ := json.Marshal(expDoc.Result)
				_ = json.Unmarshal(gb, &gotGeneric)
				_ = json.Unmarshal(wb, &wantGeneric)
				if !reflect.DeepEqual(gotGeneric, wantGeneric) {
					t.Fatalf("CLI replay result mismatch for %s:\ngot:  %s\nwant: %s", fixtureName, string(gb), string(wb))
				}
			})
		}
	})

	t.Run("markdown_format_and_output_file_determinism", func(t *testing.T) {
		c8Path := filepath.Join(corpusDir, "c8-beyond-windows.input.json")
		outFile := filepath.Join(t.TempDir(), "c8-report.md")

		var stdout1, stderr1 bytes.Buffer
		code := run([]string{"evaluate-capability-graph", "--fixture", c8Path, "--format", "markdown", "--output", outFile}, &stdout1, &stderr1)
		if code != 0 {
			t.Fatalf("markdown exit=%d stderr=%s", code, stderr1.String())
		}
		fileBytes, err := os.ReadFile(outFile)
		if err != nil {
			t.Fatalf("read --output file: %v", err)
		}
		if !bytes.Equal(stdout1.Bytes(), fileBytes) {
			t.Fatalf("stdout and --output file differ")
		}
		rendered := stdout1.String()
		for _, want := range []string{
			"# Capability Graph Evaluation",
			"synthetic/planfi-cli#779",
			"`10/10`",
			"`work_available`",
			"`complete`",
		} {
			if !strings.Contains(rendered, want) {
				t.Fatalf("markdown output missing %q:\n%s", want, rendered)
			}
		}

		// Repeat with short alias --format md must match byte-for-byte.
		var stdout2, stderr2 bytes.Buffer
		code2 := run([]string{"evaluate-capability-graph", "--fixture", c8Path, "--format", "md"}, &stdout2, &stderr2)
		if code2 != 0 {
			t.Fatalf("md alias exit=%d stderr=%s", code2, stderr2.String())
		}
		if stdout1.String() != stdout2.String() {
			t.Fatalf("markdown output non-deterministic between --format markdown and --format md")
		}

		// Partial rate-limit fixture renders scoped gap table and indeterminate notice.
		partialPath := filepath.Join(corpusDir, "ac2-partial-root-page-rate-limit.input.json")
		var stdout3, stderr3 bytes.Buffer
		code3 := run([]string{"evaluate-capability-graph", "--fixture", partialPath, "--format", "markdown"}, &stdout3, &stderr3)
		if code3 != 0 {
			t.Fatalf("partial markdown exit=%d stderr=%s", code3, stderr3.String())
		}
		for _, want := range []string{
			"capability_eligibility_unknown",
			"rate_limited",
			"2026-12-27T12:15:00Z",
			"## Scoped Gaps",
		} {
			if !strings.Contains(stdout3.String(), want) {
				t.Fatalf("partial markdown missing %q:\n%s", want, stdout3.String())
			}
		}
	})

	t.Run("raw_unwrapped_capability_graph_input_json_and_output_file", func(t *testing.T) {
		rawIn, err := os.ReadFile(filepath.Join(corpusDir, "ac2-exhaustive-empty-complete.input.json"))
		if err != nil {
			t.Fatalf("read fixture: %v", err)
		}
		var wrapped factorycontrol.CapabilityGraphCorpusFixtureInput
		if err := json.Unmarshal(rawIn, &wrapped); err != nil {
			t.Fatalf("unmarshal wrapped: %v", err)
		}
		unwrappedBytes, err := json.MarshalIndent(wrapped.Input, "", "  ")
		if err != nil {
			t.Fatalf("marshal unwrapped: %v", err)
		}
		tmpDir := t.TempDir()
		unwrappedPath := filepath.Join(tmpDir, "raw.input.json")
		outJSONPath := filepath.Join(tmpDir, "out.json")
		if err := os.WriteFile(unwrappedPath, unwrappedBytes, 0o600); err != nil {
			t.Fatalf("write unwrapped: %v", err)
		}

		var stdout, stderr bytes.Buffer
		code := run([]string{"evaluate-capability-graph", "--fixture", unwrappedPath, "--output", outJSONPath}, &stdout, &stderr)
		if code != 0 {
			t.Fatalf("unwrapped exit=%d stderr=%s", code, stderr.String())
		}
		diskBytes, err := os.ReadFile(outJSONPath)
		if err != nil {
			t.Fatalf("read json output: %v", err)
		}
		if !bytes.Equal(stdout.Bytes(), diskBytes) {
			t.Fatalf("JSON stdout and --output file differ")
		}
		var res factorycontrol.CapabilityGraphResult
		if err := json.Unmarshal(diskBytes, &res); err != nil {
			t.Fatalf("unmarshal output: %v", err)
		}
		if res.SchedulerStatus != factorycontrol.SchedulerStatusIdleNoEligibleWork || res.ObservedParentCount != 0 || res.CountsObservedOnly {
			t.Fatalf("unexpected empty inventory result: %+v", res)
		}
	})

	t.Run("exit_codes_0_1_2", func(t *testing.T) {
		tmpDir := t.TempDir()
		c8Path := filepath.Join(corpusDir, "c8-beyond-windows.input.json")

		// Exit 0: --help.
		var outHelp, errHelp bytes.Buffer
		if code := run([]string{"evaluate-capability-graph", "--help"}, &outHelp, &errHelp); code != 0 {
			t.Fatalf("--help expected exit 0, got %d", code)
		}

		// Exit 1: unreadable fixture path.
		var outMissing, errMissing bytes.Buffer
		if code := run([]string{"evaluate-capability-graph", "--fixture", filepath.Join(tmpDir, "does-not-exist.json")}, &outMissing, &errMissing); code != 1 {
			t.Fatalf("missing fixture expected exit 1, got %d (stderr=%s)", code, errMissing.String())
		}

		// Exit 1: unwritable --output path (directory path that does not exist).
		var outWriteErr, errWriteErr bytes.Buffer
		badOutPath := filepath.Join(tmpDir, "no-such-dir", "out.json")
		if code := run([]string{"evaluate-capability-graph", "--fixture", c8Path, "--output", badOutPath}, &outWriteErr, &errWriteErr); code != 1 {
			t.Fatalf("unwritable --output expected exit 1, got %d (stderr=%s)", code, errWriteErr.String())
		}

		// Exit 2: missing --fixture, positional arg, bad format, network flag rejected, bad JSON, bad schema, bad policy.
		badJSONPath := filepath.Join(tmpDir, "bad.json")
		_ = os.WriteFile(badJSONPath, []byte("{not-json"), 0o600)

		badSchemaPath := filepath.Join(tmpDir, "bad-schema.json")
		_ = os.WriteFile(badSchemaPath, []byte(`{"schema":"unknown/v99","input":{}}`), 0o600)

		missingInputPath := filepath.Join(tmpDir, "missing-input.json")
		_ = os.WriteFile(missingInputPath, []byte(`{"schema":"capability-graph-corpus/v1"}`), 0o600)

		badPolicyPath := filepath.Join(tmpDir, "bad-policy.json")
		_ = os.WriteFile(badPolicyPath, []byte(`{
			"schema": "capability-graph/v1",
			"contract_version": "1.0",
			"project": "planfi-synthetic",
			"repositories": ["synthetic/planfi-cli"],
			"evaluated_at": "2026-12-27T12:00:00Z",
			"policy": {
				"policy_version": "capability-graph-v1",
				"max_requests_per_pass": 50,
				"freshness_ttl_seconds": 300,
				"full_reconcile_interval_seconds": 900,
				"max_hold_seconds": 60,
				"max_graph_depth": 8,
				"max_graph_nodes": 256,
				"max_comment_pages": 20,
				"max_association_pages": 20,
				"project_repositories": ["synthetic/planfi-cli"],
				"allowed_repositories": ["synthetic/planfi-cli"],
				"allowed_target_branches": ["main"],
				"allowed_edge_sources": ["closing_issue_relation"]
			}
		}`), 0o600)

		exit2Cases := []struct {
			name string
			args []string
		}{
			{"missing_fixture_flag", []string{"evaluate-capability-graph"}},
			{"positional_arg", []string{"evaluate-capability-graph", "--fixture", c8Path, "extra"}},
			{"unsupported_format", []string{"evaluate-capability-graph", "--fixture", c8Path, "--format", "yaml"}},
			{"network_repo_flag_rejected", []string{"evaluate-capability-graph", "--repo", "synthetic/planfi-cli"}},
			{"malformed_json", []string{"evaluate-capability-graph", "--fixture", badJSONPath}},
			{"unsupported_schema", []string{"evaluate-capability-graph", "--fixture", badSchemaPath}},
			{"corpus_missing_input", []string{"evaluate-capability-graph", "--fixture", missingInputPath}},
			{"invalid_policy_hold_below_reconcile", []string{"evaluate-capability-graph", "--fixture", badPolicyPath}},
		}
		for _, tc := range exit2Cases {
			t.Run(tc.name, func(t *testing.T) {
				var outBuf, errBuf bytes.Buffer
				if code := run(tc.args, &outBuf, &errBuf); code != 2 {
					t.Fatalf("%s expected exit 2, got %d (stdout=%s stderr=%s)", tc.name, code, outBuf.String(), errBuf.String())
				}
			})
		}
	})
}
