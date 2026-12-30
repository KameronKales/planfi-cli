package cli

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/planning"
)

func TestMCPVisibilityCeilingHooksPolicyFileAndPreDBRejection(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()

	// Use a nonexistent DB path to prove widening, unscoped-read, and write probes
	// all fail closed in Layer 1 BEFORE opening SQLite (INV-1030-06, INV-1030-07).
	missingDB := filepath.Join(tmp, "must-not-open.sqlite")
	policyPath := filepath.Join(tmp, "cpa-2026-ceiling.json")
	policyJSON := `{
		"schemaVersion": 1,
		"baseScope": "cpa",
		"allowAssetRefs": ["entity:alex", "account:acct-visible"],
		"denyAssetRefs": ["account:acct-secret-ira-canary"],
		"denyDomains": ["hsa-receipt"],
		"taxYears": [2026],
		"effectiveRange": {"from": "2026-01-01", "until": "2026-12-31"}
	}`
	if err := os.WriteFile(policyPath, []byte(policyJSON), 0o600); err != nil {
		t.Fatalf("write policy file: %v", err)
	}

	cfg := DefaultMCPVisibilityCeilingProbeConfig(missingDB, policyPath)
	cfg.CanaryTokens = []string{"acct-secret-ira-canary", "CANARY_SECRET_IRA"}

	report, err := RunMCPVisibilityCeilingProbes(ctx, cfg)
	if err != nil {
		t.Fatalf("RunMCPVisibilityCeilingProbes(policy file) err: %v", err)
	}
	if !report.Passed {
		t.Fatalf("RunMCPVisibilityCeilingProbes(policy file) failed: %+v", report)
	}
	if len(report.Checks) != 5 {
		t.Fatalf("got %d checks, want 5: %+v", len(report.Checks), report.Checks)
	}
	if _, statErr := os.Stat(missingDB); !os.IsNotExist(statErr) {
		t.Fatalf("pre-DB ceiling enforcement unexpectedly created or touched %s (err=%v)", missingDB, statErr)
	}
}

func TestMCPVisibilityCeilingHooksMaxViewScopeAndConfigValidation(t *testing.T) {
	ctx := context.Background()
	missingDB := filepath.Join(t.TempDir(), "must-not-open-preset.sqlite")

	cfg := DefaultMCPMaxScopeProbeConfig(missingDB, planning.ViewScopeCPA)
	report, err := RunMCPVisibilityCeilingProbes(ctx, cfg)
	if err != nil {
		t.Fatalf("RunMCPVisibilityCeilingProbes(--max-view-scope) err: %v", err)
	}
	if !report.Passed {
		t.Fatalf("RunMCPVisibilityCeilingProbes(--max-view-scope) failed: %+v", report)
	}

	// Negative control: specifying both PolicyFilePath and MaxViewScope fails closed.
	badCfg := cfg
	badCfg.PolicyFilePath = filepath.Join(t.TempDir(), "unused.json")
	if _, err := RunMCPVisibilityCeilingProbes(ctx, badCfg); err == nil {
		t.Fatal("expected error when both PolicyFilePath and MaxViewScope are set")
	}
}

func TestMCPVisibilityCeilingHooksRejectsMissingProbeGroups(t *testing.T) {
	ctx := context.Background()
	missingDB := filepath.Join(t.TempDir(), "must-not-open-partial.sqlite")
	canonical := DefaultMCPMaxScopeProbeConfig(missingDB, planning.ViewScopeCPA)

	cases := []struct {
		name string
		cfg  MCPVisibilityCeilingProbeConfig
	}{
		{
			name: "bare_config_without_any_probes",
			cfg: MCPVisibilityCeilingProbeConfig{
				DBPath:       missingDB,
				MaxViewScope: planning.ViewScopeCPA,
			},
		},
		{
			name: "missing_widening_probes",
			cfg: MCPVisibilityCeilingProbeConfig{
				DBPath:             missingDB,
				MaxViewScope:       planning.ViewScopeCPA,
				UnscopedReadProbes: canonical.UnscopedReadProbes,
				WriteProbes:        canonical.WriteProbes,
			},
		},
		{
			name: "missing_unscoped_read_probes",
			cfg: MCPVisibilityCeilingProbeConfig{
				DBPath:         missingDB,
				MaxViewScope:   planning.ViewScopeCPA,
				WideningProbes: canonical.WideningProbes,
				WriteProbes:    canonical.WriteProbes,
			},
		},
		{
			name: "missing_write_probes",
			cfg: MCPVisibilityCeilingProbeConfig{
				DBPath:             missingDB,
				MaxViewScope:       planning.ViewScopeCPA,
				WideningProbes:     canonical.WideningProbes,
				UnscopedReadProbes: canonical.UnscopedReadProbes,
			},
		},
		{
			name: "probe_missing_tool_name",
			cfg: MCPVisibilityCeilingProbeConfig{
				DBPath:             missingDB,
				MaxViewScope:       planning.ViewScopeCPA,
				WideningProbes:     []MCPVisibilityProbeCall{{Name: "empty_tool", ExpectedErrorCode: "scope_widening_denied"}},
				UnscopedReadProbes: canonical.UnscopedReadProbes,
				WriteProbes:        canonical.WriteProbes,
			},
		},
		{
			name: "probe_missing_expected_error_code",
			cfg: MCPVisibilityCeilingProbeConfig{
				DBPath:             missingDB,
				MaxViewScope:       planning.ViewScopeCPA,
				WideningProbes:     canonical.WideningProbes,
				UnscopedReadProbes: canonical.UnscopedReadProbes,
				WriteProbes:        []MCPVisibilityProbeCall{{Name: "empty_code", ToolName: "planfi_run_op"}},
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			report, err := RunMCPVisibilityCeilingProbes(ctx, tc.cfg)
			if !errors.Is(err, planning.ErrInvalidInput) {
				t.Fatalf("RunMCPVisibilityCeilingProbes(%s): got err=%v, report=%+v; want ErrInvalidInput", tc.name, err, report)
			}
			if report.Passed {
				t.Fatalf("RunMCPVisibilityCeilingProbes(%s): unexpectedly reported Passed=true", tc.name)
			}
		})
	}
}

func TestWalkthroughVisibilityPolicyAndMCPCeilingFlow(t *testing.T) {
	ctx := context.Background()
	work := t.TempDir()
	db := filepath.Join(work, "packets-demo.sqlite")

	runOK := func(args []string, stdin string) string {
		t.Helper()
		var out bytes.Buffer
		if err := Run(ctx, args, strings.NewReader(stdin), &out); err != nil {
			t.Fatalf("Run(%v) failed: %v\nstdout: %s", args, err, out.String())
		}
		return out.String()
	}

	// Seed synthetic records matching docs/walkthroughs/view-scope-graph-packets.md.
	runOK([]string{"--db", db, "--json", "ops", "save-household-entity"},
		`{"effectiveAt":"2026-01-01","payload":{"id":"alex","kind":"person","displayName":"Alex Rivera"}}`)
	runOK([]string{"--db", db, "--json", "ops", "save-investment-account"},
		`{"account":{"id":"acct-taxable","name":"Joint Taxable Brokerage","owners":["alex"],"institution":"Example Brokerage","kind":"brokerage","asOf":"2026-01-01","balance":{"status":"known","value":{"currency":"USD","amount":"100000.00"}}}}`)
	runOK([]string{"--db", db, "--json", "ops", "save-investment-account"},
		`{"account":{"id":"acct-hsa","name":"Family HSA","owners":["alex"],"institution":"Example HSA","kind":"hsa","openedOn":"2020-01-01","asOf":"2026-06-15","balance":{"status":"known","value":{"currency":"USD","amount":"18500.00"}}}}`)
	runOK([]string{"--db", db, "--json", "ops", "save-hsa-receipt"},
		`{"receipt":{"id":"hsa-2026-1","hsaAccountId":"acct-hsa","serviceDate":"2026-04-10","provider":"Pacific Vision","description":"Optical exam","amount":{"currency":"USD","amount":"850.25"}}}`)
	runOK([]string{"--db", db, "--json", "ops", "save-real-estate-property"},
		`{"property":{"id":"home","name":"Elm Street Home","kind":"primary_residence","owner":"Alex","purchaseDate":"2020-05-01","purchasePrice":{"currency":"USD","amount":"400000.00"},"primaryResidenceStartDate":"2020-05-01","primaryResidenceEndDate":"2030-05-01"}}`)

	policyJSON := `{
  "schemaVersion": 1,
  "baseScope": "cpa",
  "allowAssetRefs": ["entity:alex", "account:acct-taxable", "property:home"],
  "denyAssetRefs": ["account:acct-hsa"],
  "denyDomains": ["hsa-receipt"],
  "taxYears": [2026],
  "effectiveRange": {"from": "2026-01-01", "until": "2026-12-31"}
}`
	policyPath := filepath.Join(work, "cpa-2026-policy.json")
	if err := os.WriteFile(policyPath, []byte(policyJSON), 0o600); err != nil {
		t.Fatalf("write policy: %v", err)
	}

	graphOut := runOK([]string{"--db", db, "--json", "ops", "household-graph"},
		`{"asOf":"2026-06-15","visibilityPolicy":`+policyJSON+`}`)
	for _, want := range []string{`"viewScope":"custom"`, `"policyDigest":"`, `"asset-ref-subset"`, `"tax-year-window"`, `"effective-date-window"`} {
		if !strings.Contains(graphOut, want) {
			t.Fatalf("household-graph missing %q: %s", want, graphOut)
		}
	}
	if strings.Contains(graphOut, "acct-hsa") || strings.Contains(graphOut, "Pacific Vision") {
		t.Fatalf("household-graph leaked denied HSA data: %s", graphOut)
	}

	auditOut := runOK([]string{"--db", db, "--json", "ops", "audit-log"},
		`{"limit":50,"visibilityPolicy":`+policyJSON+`}`)
	if !strings.Contains(auditOut, `"viewScope":"custom"`) || strings.Contains(auditOut, "acct-hsa") {
		t.Fatalf("audit-log unexpected output: %s", auditOut)
	}

	packetOut := runOK([]string{"--db", db, "--json", "ops", "export-packet"},
		`{"kind":"cpa","asOf":"2026-06-15","taxYear":2026,"format":"json","visibilityPolicy":`+policyJSON+`}`)
	if !strings.Contains(packetOut, `"viewScope":"custom"`) || strings.Contains(packetOut, "acct-hsa") || strings.Contains(packetOut, "Pacific Vision") {
		t.Fatalf("export-packet unexpected output: %s", packetOut)
	}

	scopedHTML := filepath.Join(work, "cpa-scoped.html")
	runOK([]string{"--db", db, "packet", "cpa", "--as-of", "2026-06-15", "--tax-year", "2026", "--visibility-policy", policyPath, "--out", scopedHTML}, "")
	htmlBytes, err := os.ReadFile(scopedHTML)
	if err != nil {
		t.Fatalf("read scoped HTML: %v", err)
	}
	if strings.Contains(string(htmlBytes), "acct-hsa") || strings.Contains(string(htmlBytes), "Pacific Vision") {
		t.Fatalf("cpa-scoped.html leaked denied HSA data")
	}

	// Conflicting viewScope + visibilityPolicy and --scope + --visibility-policy fail closed.
	var conflictOut bytes.Buffer
	if err := Run(ctx, []string{"--db", db, "--json", "ops", "household-graph"},
		strings.NewReader(`{"asOf":"2026-06-15","viewScope":"cpa","visibilityPolicy":{"schemaVersion":1,"baseScope":"cpa"}}`), &conflictOut); err == nil {
		t.Fatal("expected simultaneous viewScope + visibilityPolicy to fail closed")
	}
	conflictOut.Reset()
	if err := Run(ctx, []string{"--db", db, "packet", "cpa", "--as-of", "2026-06-15", "--scope", "cpa", "--visibility-policy", policyPath, "--out", filepath.Join(work, "conflict.html")},
		strings.NewReader(""), &conflictOut); err == nil {
		t.Fatal("expected simultaneous --scope + --visibility-policy to fail closed")
	}

	// Walkthrough section 6 MCP sessions (--visibility-policy and --max-view-scope cpa).
	mcpOut := runOK([]string{"--db", db, "mcp", "--visibility-policy", policyPath}, strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"planfi_ops_catalog","arguments":{"includeWriteOps":true}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"household-graph","request":{"asOf":"2026-06-15"}}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"household-graph","request":{"asOf":"2026-06-15","viewScope":"full"}}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"planfi_household_review","arguments":{"asOf":"2026-06-15"}}}`,
		`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"list-investment-accounts","request":{}}}}`,
		`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"stage-change-proposal","request":{"id":"prop-1","title":"Blocked","proposedBy":"agent","effectiveAt":"2026-06-15","operations":[]}}}}`,
	}, "\n")+"\n")
	for _, want := range []string{`visibilityCeilingActive`, `scope_widening_denied`, `policy_enforced_op_required`, `write_not_permitted`} {
		if !strings.Contains(mcpOut, want) {
			t.Fatalf("mcp --visibility-policy output missing %q", want)
		}
	}
	if strings.Contains(mcpOut, "acct-hsa") || strings.Contains(mcpOut, "Pacific Vision") {
		t.Fatalf("mcp --visibility-policy output leaked denied HSA data")
	}

	presetOut := runOK([]string{"--db", db, "mcp", "--max-view-scope", "cpa"}, strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"household-graph","request":{"asOf":"2026-06-15"}}}}`,
	}, "\n")+"\n")
	if !strings.Contains(presetOut, `\"viewScope\":\"cpa\"`) {
		t.Fatalf("mcp --max-view-scope cpa omitted scope did not inherit cpa: %s", presetOut)
	}
}
