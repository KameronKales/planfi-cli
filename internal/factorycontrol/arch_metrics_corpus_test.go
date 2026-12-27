package factorycontrol

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestArchMetricsGoldenCorpusV1(t *testing.T) {
	corpusDir := filepath.Join("testdata", "arch_metrics", "v1")

	// 1. Verify pinned SHA256SUMS bidirectionally across every file in the
	//    portable v1 corpus (UTF-8 without BOM and LF-only line endings).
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
	if !utf8.Valid(sumsRaw) {
		t.Fatalf("SHA256SUMS is not valid UTF-8")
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
		"complete-replay",
		"anti-gaming-boundaries",
		"indeterminate-truncated",
		"complete-empty-window",
	}
	for _, req := range requiredFixtures {
		for _, suffix := range []string{".input.json", ".expected.json", ".expected.prom", ".expected.md"} {
			if !seenOnDisk[req+suffix] {
				t.Fatalf("required arch_metrics/v1 golden file missing: %s%s", req, suffix)
			}
		}
	}
	sort.Strings(inputFiles)

	// 2. Verify every fixture deterministically across JSON, Prometheus, and Markdown.
	for _, inName := range inputFiles {
		fixtureName := strings.TrimSuffix(inName, ".input.json")
		t.Run(fixtureName, func(t *testing.T) {
			inRaw, err := os.ReadFile(filepath.Join(corpusDir, inName))
			if err != nil {
				t.Fatalf("read input: %v", err)
			}
			var inDoc ArchMetricsGoldenFixtureInput
			if err := json.Unmarshal(inRaw, &inDoc); err != nil {
				t.Fatalf("unmarshal input: %v", err)
			}
			if inDoc.Schema != ArchMetricsGoldenCorpusSchemaV1 || inDoc.Fixture != fixtureName {
				t.Fatalf("unexpected input header: schema=%q fixture=%q", inDoc.Schema, inDoc.Fixture)
			}

			opts := ArchMetricsOptions{
				WindowDays:              inDoc.WindowDays,
				GitContractWindow:       inDoc.GitContractWindow,
				StructuralDuplicateScan: inDoc.StructuralDuplicateScan,
				ControllerExport:        inDoc.ControllerExport,
			}
			if inDoc.Since != nil {
				opts.Since = inDoc.Since.UTC()
			}
			if inDoc.Until != nil {
				opts.Until = inDoc.Until.UTC()
			}

			rep1, err := EvaluateArchMetrics(inDoc.Snapshot, opts)
			if err != nil {
				t.Fatalf("EvaluateArchMetrics(%s): %v", fixtureName, err)
			}
			rep2, err := EvaluateArchMetrics(inDoc.Snapshot, opts)
			if err != nil {
				t.Fatalf("EvaluateArchMetrics(%s) repeat: %v", fixtureName, err)
			}
			b1, _ := json.Marshal(rep1)
			b2, _ := json.Marshal(rep2)
			if string(b1) != string(b2) {
				t.Fatalf("EvaluateArchMetrics(%s) is non-deterministic", fixtureName)
			}
			if !rep1.DryRun || rep1.Schema != FactoryArchMetricsSchemaV1 {
				t.Fatalf("invalid report header: dry_run=%t schema=%q", rep1.DryRun, rep1.Schema)
			}

			// Verify JSON parity.
			expJSONRaw, err := os.ReadFile(filepath.Join(corpusDir, fixtureName+".expected.json"))
			if err != nil {
				t.Fatalf("read expected json: %v", err)
			}
			var expRep ArchMetricsReport
			if err := json.Unmarshal(expJSONRaw, &expRep); err != nil {
				t.Fatalf("unmarshal expected json: %v", err)
			}
			assertJSONSemanticEqual(t, fixtureName+".json", rep1, expRep)

			// Verify Prometheus parity and hard cardinality/allowlist contract.
			expPromRaw, err := os.ReadFile(filepath.Join(corpusDir, fixtureName+".expected.prom"))
			if err != nil {
				t.Fatalf("read expected prom: %v", err)
			}
			gotProm := FormatArchMetricsPrometheus(rep1)
			series := assertArchPrometheusContract(t, gotProm)
			if gotProm != string(expPromRaw) {
				t.Fatalf("%s Prometheus mismatch:\n--- got ---\n%s\n--- want ---\n%s", fixtureName, gotProm, string(expPromRaw))
			}

			// Verify Markdown parity.
			expMDRaw, err := os.ReadFile(filepath.Join(corpusDir, fixtureName+".expected.md"))
			if err != nil {
				t.Fatalf("read expected md: %v", err)
			}
			gotMD := FormatArchMetricsMarkdown(rep1)
			if gotMD != string(expMDRaw) {
				t.Fatalf("%s Markdown mismatch:\n--- got ---\n%s\n--- want ---\n%s", fixtureName, gotMD, string(expMDRaw))
			}

			// Fixture-specific boundary invariants.
			switch fixtureName {
			case "complete-replay":
				if len(series) != MaxArchMetricsPrometheusSeries {
					t.Fatalf("complete-replay emitted %d series, want exact ceiling %d", len(series), MaxArchMetricsPrometheusSeries)
				}
				if rep1.Outcomes.GateLatencyAndOverhead.ControllerQueueWaitSeconds.EvidenceStatus != EvidenceStatusComplete {
					t.Fatalf("complete-replay expected complete controller_queue_wait_seconds")
				}
			case "anti-gaming-boundaries":
				if rep1.Outcomes.GateLatencyAndOverhead.ControllerQueueWaitSeconds.EvidenceStatus != EvidenceStatusIndeterminate {
					t.Fatalf("anti-gaming-boundaries expected indeterminate controller_queue_wait_seconds when absent")
				}
				if got := series[`planfi_factory_arch_corrective_ratio{metric="marker_only_share"}`]; got != "0.5000" {
					t.Fatalf("anti-gaming-boundaries marker_only_share = %q, want 0.5000", got)
				}
			case "indeterminate-truncated":
				if len(series) != 6 {
					t.Fatalf("indeterminate-truncated emitted %d series, want exactly 6 evidence_complete gauges", len(series))
				}
				rawJSON, _ := json.Marshal(rep1)
				var obj map[string]any
				_ = json.Unmarshal(rawJSON, &obj)
				outcomes := obj["outcomes"].(map[string]any)
				pc := outcomes["public_contract_churn"].(map[string]any)
				if pc["additive_ops_count"] != nil || pc["contract_churn_ratio"] != nil {
					t.Fatalf("indeterminate-truncated must emit literal JSON null for truncated contract churn fields: %v", pc)
				}
			case "complete-empty-window":
				if rep1.EvidenceStatus != EvidenceStatusComplete {
					t.Fatalf("complete-empty-window expected overall complete status")
				}
				if len(series) != 26 {
					t.Fatalf("complete-empty-window emitted %d series, want 26 (omitting null rates & zero-sample quantiles)", len(series))
				}
			}
		})
	}

	// 3. Verify testdata/arch_metrics/v1 stays repo-internal (NOT in release-files.txt).
	t.Run("not-in-release-files", func(t *testing.T) {
		relPath := filepath.Join("..", "..", "release-files.txt")
		raw, err := os.ReadFile(relPath)
		if err != nil {
			t.Fatalf("read release-files.txt: %v", err)
		}
		if strings.Contains(string(raw), "internal/factorycontrol/testdata/arch_metrics") {
			t.Fatalf("internal/factorycontrol/testdata/arch_metrics must stay repo-internal and NOT be added to release-files.txt")
		}
	})

	// 4. Verify live fake-GitHub FetchEscalationSnapshot(IncludeClosedIssues: true)
	//    matches offline replay on complete-replay snapshot.
	t.Run("live-readonly-github-parity", func(t *testing.T) {
		verifyArchMetricsLiveVsOfflineParity(t, corpusDir)
	})
}

func verifyArchMetricsLiveVsOfflineParity(t *testing.T, corpusDir string) {
	t.Helper()
	inRaw, err := os.ReadFile(filepath.Join(corpusDir, "complete-empty-window.input.json"))
	if err != nil {
		t.Fatalf("read complete-empty-window.input.json: %v", err)
	}
	var inDoc ArchMetricsGoldenFixtureInput
	if err := json.Unmarshal(inRaw, &inDoc); err != nil {
		t.Fatalf("unmarshal input: %v", err)
	}

	opts := ArchMetricsOptions{
		GitContractWindow:       inDoc.GitContractWindow,
		StructuralDuplicateScan: inDoc.StructuralDuplicateScan,
		ControllerExport:        inDoc.ControllerExport,
	}
	if inDoc.Since != nil {
		opts.Since = inDoc.Since.UTC()
	}
	if inDoc.Until != nil {
		opts.Until = inDoc.Until.UTC()
	}
	offlineRep, err := EvaluateArchMetrics(inDoc.Snapshot, opts)
	if err != nil {
		t.Fatalf("offline EvaluateArchMetrics: %v", err)
	}

	repo := inDoc.Snapshot.Repository
	sawClosedIssuesQuery := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("fake GitHub received non-GET method: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		prefix := "/repos/" + repo
		switch r.URL.Path {
		case prefix + "/issues":
			if r.URL.Query().Get("state") == "closed" {
				sawClosedIssuesQuery = true
			}
			_, _ = w.Write([]byte("[]"))
		case prefix + "/pulls":
			_, _ = w.Write([]byte("[]"))
		case prefix + "/actions/runs":
			_, _ = w.Write([]byte(`{"total_count":0,"workflow_runs":[]}`))
		default:
			if strings.HasPrefix(r.URL.Path, prefix+"/issues/") {
				numStr := strings.Split(strings.TrimPrefix(r.URL.Path, prefix+"/issues/"), "/")[0]
				if _, convErr := strconv.Atoi(numStr); convErr == nil {
					_, _ = w.Write([]byte("[]"))
					return
				}
			}
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	client := &GitHubClient{BaseURL: srv.URL}
	liveSnap, err := client.FetchEscalationSnapshot(context.Background(), repo, EscalationSnapshotOptions{
		IncludeClosedIssues: true,
		ObservedAt:          inDoc.Snapshot.ObservedAt,
		ControllerExport:    inDoc.ControllerExport,
	})
	if err != nil {
		t.Fatalf("FetchEscalationSnapshot: %v", err)
	}
	if !sawClosedIssuesQuery {
		t.Fatalf("expected FetchEscalationSnapshot(IncludeClosedIssues: true) to request state=closed issues")
	}

	liveRep, err := EvaluateArchMetrics(liveSnap, opts)
	if err != nil {
		t.Fatalf("live EvaluateArchMetrics: %v", err)
	}
	assertJSONSemanticEqual(t, "arch-metrics-live-vs-offline", liveRep, offlineRep)
}
