package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/internal/factorycontrol"
)

func TestCLIDrillAndFixtureOutputs(t *testing.T) {
	// 1. Built-in offline circuit-breaker drill.
	var out, errOut bytes.Buffer
	if code := run([]string{"drill"}, &out, &errOut); code != 0 {
		t.Fatalf("drill exited %d: %s", code, errOut.String())
	}
	var dec factorycontrol.Decision
	if err := json.Unmarshal(out.Bytes(), &dec); err != nil {
		t.Fatalf("invalid drill JSON: %v\n%s", err, out.String())
	}
	if dec.CircuitBreaker != "open" || dec.Action != "incident_triage" {
		t.Fatalf("unexpected drill decision: %+v", dec)
	}

	// 2. Fixture-driven plan + --prometheus + --output + --fail-on-open.
	fixture := filepath.Join("..", "..", "internal", "factorycontrol", "testdata", "circuit_breaker_drill.json")
	promFile := filepath.Join(t.TempDir(), "metrics.prom")
	out.Reset()
	errOut.Reset()
	code := run([]string{"status", "--fixture", fixture, "--prometheus", "--output", promFile, "--fail-on-open"}, &out, &errOut)
	if code != 2 {
		t.Fatalf("expected exit 2 on --fail-on-open, got %d (%s)", code, errOut.String())
	}
	if !strings.Contains(out.String(), "planfi_factory_circuit_breaker_open 1") {
		t.Fatalf("missing expected prometheus gauge:\n%s", out.String())
	}
	saved, err := os.ReadFile(promFile)
	if err != nil {
		t.Fatal(err)
	}
	if string(saved) != out.String() {
		t.Fatalf("output file did not match stdout")
	}

	// 3. Resume-in-place fixture via CLI plan.
	resumeFixture := filepath.Join("..", "..", "internal", "factorycontrol", "testdata", "resume_pr.json")
	out.Reset()
	errOut.Reset()
	if code := run([]string{"plan", "--fixture", resumeFixture}, &out, &errOut); code != 0 {
		t.Fatalf("plan exited %d: %s", code, errOut.String())
	}
	var resumeDec factorycontrol.Decision
	if err := json.Unmarshal(out.Bytes(), &resumeDec); err != nil {
		t.Fatal(err)
	}
	if resumeDec.Action != "resume_pr" || resumeDec.SelectedIssue == nil || resumeDec.SelectedIssue.ExistingPR != 404 {
		t.Fatalf("unexpected resume plan: %+v", resumeDec)
	}
}
