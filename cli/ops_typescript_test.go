package cli_test

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/cli"
)

func TestOperationTypescript(t *testing.T) {
	db := filepath.Join(t.TempDir(), "unopened.sqlite")
	var catalog []struct{ Name string }
	if err := json.Unmarshal(mustCommand(t, cli.Config{}, db, "", "ops", "catalog"), &catalog); err != nil {
		t.Fatal(err)
	}
	for _, op := range catalog {
		var text string
		raw := mustCommand(t, cli.Config{}, db, "", "ops", "typescript", op.Name)
		if err := json.Unmarshal(raw, &text); err != nil {
			t.Fatal(op.Name, err)
		}
		for _, header := range []string{"export type Request =", "export type Result =", "export type Response =", "ok: false", "ok: true"} {
			if !strings.Contains(text, header) {
				t.Fatalf("%s: missing %s", op.Name, header)
			}
		}
		switch op.Name {
		case "set-opening-cash":
			for _, field := range []string{`"amount": string`, `"currency": "USD"`, `"revision"?: string`} {
				if !strings.Contains(text, field) {
					t.Fatal(field, text)
				}
			}
		case "budget-records":
			if !strings.Contains(text, `"status": "known"`) || !strings.Contains(text, `"status": "unknown"`) {
				t.Fatal("missing observation states")
			}
		case "forecast":
			if !strings.Contains(text, "type RequestPlan = ") || !strings.Contains(text, `"plan": RequestPlan`) {
				t.Fatal("missing named plan")
			}
		}
	}
	if _, err := os.Stat(db); !os.IsNotExist(err) {
		t.Fatal("type discovery opened a household", err)
	}
	var first, again bytes.Buffer
	args := []string{"--db", db, "ops", "typescript", "set-opening-cash"}
	for _, buffer := range []*bytes.Buffer{&first, &again} {
		if err := (cli.Config{}).Run(t.Context(), args, nil, buffer); err != nil {
			t.Fatal(err)
		}
	}
	if !bytes.Equal(first.Bytes(), again.Bytes()) || !strings.HasPrefix(first.String(), "// PlanFi operation set-opening-cash") {
		t.Fatal("expected repeatable declaration text")
	}
	for _, tail := range [][]string{{}, {"typo"}, {"budget-month", "extra"}} {
		res, err := command(t, cli.Config{}, db, "", append([]string{"ops", "typescript"}, tail...)...)
		if err == nil || res.Error == nil || res.Error.Code != "invalid_input" {
			t.Fatal(tail, res, err)
		}
	}
}

// Hosted contributor checks make tsc available for this external consumer. The
// structural tests above still run on a Go-only installation.
func TestTypeScriptCompiler(t *testing.T) {
	compiler, err := exec.LookPath("tsc")
	if err != nil {
		if os.Getenv("PLANFI_REQUIRE_TYPESCRIPT") != "" {
			t.Fatal("the required TypeScript compiler is unavailable")
		}
		t.Skip("TypeScript compiler unavailable")
	}
	dir := t.TempDir()
	for _, name := range []string{"set-opening-cash", "budget-records", "use-budget-cash", "forecast", "post-brokerage-interest", "household-currency-report", "currency-security-report", "compare-social-security-claiming", "compare-rmd-schedule", "compare-debt-payoff", "compare-mortgage-refinance"} {
		var output bytes.Buffer
		err := (cli.Config{}).Run(t.Context(), []string{"ops", "typescript", name}, nil, &output)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name+".d.ts"), output.Bytes(), 0600); err != nil {
			t.Fatal(err)
		}
	}
	consumer, err := os.ReadFile("testdata/operation-consumer.ts")
	if err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(dir, "consumer.ts")
	if err := os.WriteFile(target, consumer, 0600); err != nil {
		t.Fatal(err)
	}
	if output, err := exec.CommandContext(t.Context(), compiler, "--strict", "--noEmit", target).CombinedOutput(); err != nil {
		t.Fatalf("tsc: %s: %v", output, err)
	}
}
