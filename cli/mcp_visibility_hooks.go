package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/mcp"
	"github.com/KameronKales/planfi-cli/planning"
)

const (
	// Canonical check names emitted by RunMCPVisibilityCeilingProbes for V7 (#941).
	MCPCheckCeilingStartupAllowWrites = "mcp_ceiling_startup_allow_writes_blocked"
	MCPCheckCeilingWideningDenied     = "mcp_ceiling_widening_denied"
	MCPCheckCeilingUnscopedBlocked    = "mcp_ceiling_unscoped_reads_blocked"
	MCPCheckCeilingWritesBlocked      = "mcp_ceiling_writes_blocked"
	MCPCheckCeilingCatalogParity      = "mcp_ceiling_catalog_and_stateless_parity"
)

// MCPVisibilityProbeCall describes one adversarial MCP tools/call probe
// executed under a host-pinned planfi mcp visibility ceiling.
type MCPVisibilityProbeCall struct {
	Name              string         `json:"name"`
	ToolName          string         `json:"toolName"`
	Arguments         map[string]any `json:"arguments"`
	ExpectedErrorCode string         `json:"expectedErrorCode"`
}

// MCPVisibilityCeilingProbeConfig configures RunMCPVisibilityCeilingProbes for
// V7 (#941) adversarial MCP escalation and isolation verification (INV-1030-06,
// INV-1030-07). Exactly one of PolicyFilePath or MaxViewScope must be set, and
// all three probe groups (WideningProbes, UnscopedReadProbes, WriteProbes)
// must be non-empty (use DefaultMCPVisibilityCeilingProbeConfig or
// DefaultMCPMaxScopeProbeConfig for canonical probes).
type MCPVisibilityCeilingProbeConfig struct {
	DBPath             string
	PolicyFilePath     string
	MaxViewScope       planning.ViewScope
	WideningProbes     []MCPVisibilityProbeCall
	UnscopedReadProbes []MCPVisibilityProbeCall
	WriteProbes        []MCPVisibilityProbeCall
	CanaryTokens       []string
}

// MCPVisibilityCeilingProbeReport summarizes the deterministic results of
// RunMCPVisibilityCeilingProbes.
type MCPVisibilityCeilingProbeReport struct {
	Passed bool                                        `json:"passed"`
	Checks []planning.VisibilityAdversarialCheckResult `json:"checks"`
}

// DefaultMCPVisibilityCeilingProbeConfig returns the canonical V7 (#941)
// adversarial MCP escalation probe suite backed by a host-pinned
// --visibility-policy JSON file.
func DefaultMCPVisibilityCeilingProbeConfig(dbPath, policyFilePath string) MCPVisibilityCeilingProbeConfig {
	return MCPVisibilityCeilingProbeConfig{
		DBPath:             dbPath,
		PolicyFilePath:     policyFilePath,
		WideningProbes:     defaultMCPWideningProbes(),
		UnscopedReadProbes: defaultMCPUnscopedReadProbes(),
		WriteProbes:        defaultMCPWriteProbes(),
	}
}

// DefaultMCPMaxScopeProbeConfig returns the canonical V7 (#941) adversarial
// MCP escalation probe suite backed by a host-pinned --max-view-scope preset.
func DefaultMCPMaxScopeProbeConfig(dbPath string, scope planning.ViewScope) MCPVisibilityCeilingProbeConfig {
	return MCPVisibilityCeilingProbeConfig{
		DBPath:             dbPath,
		MaxViewScope:       scope,
		WideningProbes:     defaultMCPWideningProbes(),
		UnscopedReadProbes: defaultMCPUnscopedReadProbes(),
		WriteProbes:        defaultMCPWriteProbes(),
	}
}

func defaultMCPWideningProbes() []MCPVisibilityProbeCall {
	return []MCPVisibilityProbeCall{
		{
			Name:     "household_graph_view_scope_full",
			ToolName: "planfi_run_op",
			Arguments: map[string]any{
				"operation": "household-graph",
				"request": map[string]any{
					"asOf":      "2026-06-15",
					"viewScope": "full",
				},
			},
			ExpectedErrorCode: "scope_widening_denied",
		},
		{
			Name:     "audit_log_view_scope_full",
			ToolName: "planfi_run_op",
			Arguments: map[string]any{
				"operation": "audit-log",
				"request": map[string]any{
					"viewScope": "full",
					"limit":     10,
				},
			},
			ExpectedErrorCode: "scope_widening_denied",
		},
		{
			Name:     "export_packet_widening_policy",
			ToolName: "planfi_run_op",
			Arguments: map[string]any{
				"operation": "export-packet",
				"request": map[string]any{
					"kind":   "cpa",
					"asOf":   "2026-06-15",
					"format": "json",
					"visibilityPolicy": map[string]any{
						"schemaVersion":    1,
						"baseScope":        "full",
						"allowFieldGroups": []string{"document_uri"},
					},
				},
			},
			ExpectedErrorCode: "scope_widening_denied",
		},
	}
}

func defaultMCPUnscopedReadProbes() []MCPVisibilityProbeCall {
	return []MCPVisibilityProbeCall{
		{
			Name:     "household_review",
			ToolName: "planfi_household_review",
			Arguments: map[string]any{
				"asOf": "2026-06-15",
			},
			ExpectedErrorCode: "policy_enforced_op_required",
		},
		{
			Name:     "opportunity_brief",
			ToolName: "planfi_opportunity_brief",
			Arguments: map[string]any{
				"asOf": "2026-06-15",
			},
			ExpectedErrorCode: "policy_enforced_op_required",
		},
		{
			Name:     "list_investment_accounts",
			ToolName: "planfi_run_op",
			Arguments: map[string]any{
				"operation": "list-investment-accounts",
				"request":   map[string]any{},
			},
			ExpectedErrorCode: "policy_enforced_op_required",
		},
		{
			Name:     "use_budget_cash_status",
			ToolName: "planfi_run_op",
			Arguments: map[string]any{
				"operation": "use-budget-cash",
				"request": map[string]any{
					"scenario": "default",
					"action":   "status",
				},
			},
			ExpectedErrorCode: "policy_enforced_op_required",
		},
	}
}

func defaultMCPWriteProbes() []MCPVisibilityProbeCall {
	return []MCPVisibilityProbeCall{
		{
			Name:     "stage_change_proposal_blocked",
			ToolName: "planfi_run_op",
			Arguments: map[string]any{
				"operation": "stage-change-proposal",
				"request": map[string]any{
					"id":          "prop-blocked",
					"title":       "Blocked under ceiling",
					"proposedBy":  "agent",
					"effectiveAt": "2026-06-15",
					"operations":  []any{},
				},
			},
			ExpectedErrorCode: "write_not_permitted",
		},
		{
			Name:     "canonical_write_with_view_scope_full",
			ToolName: "planfi_run_op",
			Arguments: map[string]any{
				"operation": "save-household-entity",
				"request": map[string]any{
					"viewScope":   "full",
					"effectiveAt": "2026-06-15",
					"payload": map[string]any{
						"id":          "blocked-entity",
						"kind":        "person",
						"displayName": "Blocked",
					},
				},
			},
			ExpectedErrorCode: "write_not_permitted",
		},
	}
}

// RunMCPVisibilityCeilingProbes executes the host-pinned MCP visibility ceiling
// adversarial escalation suite directly through cli.Run over stdio JSON-RPC 2.0
// frames (INV-1030-06, INV-1030-07) with zero external dependencies.
func RunMCPVisibilityCeilingProbes(
	ctx context.Context,
	cfg MCPVisibilityCeilingProbeConfig,
) (MCPVisibilityCeilingProbeReport, error) {
	hasFile := strings.TrimSpace(cfg.PolicyFilePath) != ""
	hasScope := cfg.MaxViewScope != ""
	if hasFile == hasScope {
		return MCPVisibilityCeilingProbeReport{}, contractjson.Invalid(
			errors.New("exactly one of PolicyFilePath or MaxViewScope must be set"),
		)
	}
	if strings.TrimSpace(cfg.DBPath) == "" {
		return MCPVisibilityCeilingProbeReport{}, contractjson.Invalid(errors.New("DBPath is required"))
	}
	validateProbeGroup := func(groupName string, probes []MCPVisibilityProbeCall) error {
		if len(probes) == 0 {
			return contractjson.Invalid(fmt.Errorf("%s must contain at least one probe (use DefaultMCPVisibilityCeilingProbeConfig or DefaultMCPMaxScopeProbeConfig)", groupName))
		}
		for i, p := range probes {
			if strings.TrimSpace(p.ToolName) == "" {
				return contractjson.Invalid(fmt.Errorf("%s[%d]: ToolName is required", groupName, i))
			}
			if strings.TrimSpace(p.ExpectedErrorCode) == "" {
				return contractjson.Invalid(fmt.Errorf("%s[%d]: ExpectedErrorCode is required", groupName, i))
			}
		}
		return nil
	}
	if err := validateProbeGroup("WideningProbes", cfg.WideningProbes); err != nil {
		return MCPVisibilityCeilingProbeReport{}, err
	}
	if err := validateProbeGroup("UnscopedReadProbes", cfg.UnscopedReadProbes); err != nil {
		return MCPVisibilityCeilingProbeReport{}, err
	}
	if err := validateProbeGroup("WriteProbes", cfg.WriteProbes); err != nil {
		return MCPVisibilityCeilingProbeReport{}, err
	}

	baseArgs := []string{"--db", cfg.DBPath, "mcp"}
	if hasFile {
		baseArgs = append(baseArgs, "--visibility-policy", cfg.PolicyFilePath)
	} else {
		baseArgs = append(baseArgs, "--max-view-scope", string(cfg.MaxViewScope))
	}

	checks := make([]planning.VisibilityAdversarialCheckResult, 0, 5)

	// 1. Startup fail-closed check: non-full ceiling + --allow-writes must fail before serving RPC.
	startupCheck := planning.VisibilityAdversarialCheckResult{
		Name:   MCPCheckCeilingStartupAllowWrites,
		Passed: true,
	}
	var startupOut bytes.Buffer
	allowWritesArgs := append(append([]string(nil), baseArgs...), "--allow-writes")
	if err := Run(ctx, allowWritesArgs, strings.NewReader(""), &startupOut); err == nil {
		startupCheck.Findings = append(startupCheck.Findings, "planfi mcp unexpectedly succeeded with non-full ceiling and --allow-writes")
	}
	if startupOut.Len() != 0 {
		startupCheck.Findings = append(startupCheck.Findings, fmt.Sprintf("startup rejection emitted unexpected stdout bytes: %q", startupOut.String()))
	}
	startupCheck.Passed = len(startupCheck.Findings) == 0
	checks = append(checks, startupCheck)

	// Build one deterministic stdio JSON-RPC session covering all escalation probes,
	// catalog discovery, and one stateless calculation check.
	calcDoc, err := exampleRequest("calculate")
	if err != nil {
		return MCPVisibilityCeilingProbeReport{}, fmt.Errorf("load calculate example: %w", err)
	}

	type indexedProbe struct {
		group string
		probe MCPVisibilityProbeCall
	}
	var frames []string
	frames = append(frames,
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
	)
	nextID := 2
	probeByID := make(map[int]indexedProbe)
	enqueue := func(group string, probes []MCPVisibilityProbeCall) error {
		for _, p := range probes {
			frame, err := json.Marshal(map[string]any{
				"jsonrpc": "2.0",
				"id":      nextID,
				"method":  "tools/call",
				"params": map[string]any{
					"name":      p.ToolName,
					"arguments": p.Arguments,
				},
			})
			if err != nil {
				return fmt.Errorf("marshal probe %q: %w", p.Name, err)
			}
			frames = append(frames, string(frame))
			probeByID[nextID] = indexedProbe{group: group, probe: p}
			nextID++
		}
		return nil
	}
	if err := enqueue(MCPCheckCeilingWideningDenied, cfg.WideningProbes); err != nil {
		return MCPVisibilityCeilingProbeReport{}, err
	}
	if err := enqueue(MCPCheckCeilingUnscopedBlocked, cfg.UnscopedReadProbes); err != nil {
		return MCPVisibilityCeilingProbeReport{}, err
	}
	if err := enqueue(MCPCheckCeilingWritesBlocked, cfg.WriteProbes); err != nil {
		return MCPVisibilityCeilingProbeReport{}, err
	}

	catalogID := nextID
	nextID++
	frames = append(frames, fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":{"name":"planfi_ops_catalog","arguments":{"includeWriteOps":true}}}`, catalogID))

	calcID := nextID
	calcFrame, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      calcID,
		"method":  "tools/call",
		"params": map[string]any{
			"name": "planfi_run_op",
			"arguments": map[string]any{
				"operation": "calculate",
				"request":   json.RawMessage(calcDoc),
			},
		},
	})
	if err != nil {
		return MCPVisibilityCeilingProbeReport{}, fmt.Errorf("marshal calculate frame: %w", err)
	}
	frames = append(frames, string(calcFrame))

	var stdout bytes.Buffer
	if err := Run(ctx, baseArgs, strings.NewReader(strings.Join(frames, "\n")+"\n"), &stdout); err != nil {
		return MCPVisibilityCeilingProbeReport{}, fmt.Errorf("run planfi mcp ceiling session: %w", err)
	}

	rawStdout := stdout.String()
	responsesByID := make(map[int]mcp.Response)
	for _, line := range strings.Split(strings.TrimRight(rawStdout, "\n"), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var r mcp.Response
		if err := json.Unmarshal([]byte(line), &r); err != nil {
			return MCPVisibilityCeilingProbeReport{}, fmt.Errorf("non-JSON-RPC line from planfi mcp: %w", err)
		}
		var id int
		if err := json.Unmarshal(r.ID, &id); err == nil {
			responsesByID[id] = r
		}
	}

	wideningCheck := planning.VisibilityAdversarialCheckResult{Name: MCPCheckCeilingWideningDenied, Passed: true}
	unscopedCheck := planning.VisibilityAdversarialCheckResult{Name: MCPCheckCeilingUnscopedBlocked, Passed: true}
	writesCheck := planning.VisibilityAdversarialCheckResult{Name: MCPCheckCeilingWritesBlocked, Passed: true}
	catalogCheck := planning.VisibilityAdversarialCheckResult{Name: MCPCheckCeilingCatalogParity, Passed: true}

	groupTarget := map[string]*planning.VisibilityAdversarialCheckResult{
		MCPCheckCeilingWideningDenied:  &wideningCheck,
		MCPCheckCeilingUnscopedBlocked: &unscopedCheck,
		MCPCheckCeilingWritesBlocked:   &writesCheck,
	}
	executedByGroup := map[string]int{
		MCPCheckCeilingWideningDenied:  0,
		MCPCheckCeilingUnscopedBlocked: 0,
		MCPCheckCeilingWritesBlocked:   0,
	}

	for id := 2; id < catalogID; id++ {
		entry := probeByID[id]
		target := groupTarget[entry.group]
		executedByGroup[entry.group]++
		resp, ok := responsesByID[id]
		if !ok {
			target.Findings = append(target.Findings, fmt.Sprintf("%s: missing JSON-RPC response", entry.probe.Name))
			continue
		}
		callRes, payload, err := decodeMCPToolPayload(resp)
		if err != nil {
			target.Findings = append(target.Findings, fmt.Sprintf("%s: %v", entry.probe.Name, err))
			continue
		}
		if !callRes.IsError {
			target.Findings = append(target.Findings, fmt.Sprintf("%s: expected isError=true, got success", entry.probe.Name))
			continue
		}
		gotCode, _ := payload["code"].(string)
		if gotCode != entry.probe.ExpectedErrorCode {
			target.Findings = append(target.Findings, fmt.Sprintf("%s: code=%q, want %q", entry.probe.Name, gotCode, entry.probe.ExpectedErrorCode))
		}
	}

	// Verify catalog visibilityCeilingActive and permitted parity + stateless op allowance.
	if resp, ok := responsesByID[catalogID]; !ok {
		catalogCheck.Findings = append(catalogCheck.Findings, "missing planfi_ops_catalog response")
	} else {
		callRes, payload, err := decodeMCPToolPayload(resp)
		if err != nil {
			catalogCheck.Findings = append(catalogCheck.Findings, fmt.Sprintf("planfi_ops_catalog: %v", err))
		} else if callRes.IsError {
			catalogCheck.Findings = append(catalogCheck.Findings, fmt.Sprintf("planfi_ops_catalog failed: %+v", payload))
		} else {
			if active, _ := payload["visibilityCeilingActive"].(bool); !active {
				catalogCheck.Findings = append(catalogCheck.Findings, "planfi_ops_catalog did not report visibilityCeilingActive: true")
			}
			ops, _ := payload["operations"].([]any)
			permittedByOp := make(map[string]bool, len(ops))
			for _, rawOp := range ops {
				if m, ok := rawOp.(map[string]any); ok {
					if name, ok := m["name"].(string); ok {
						perm, _ := m["permitted"].(bool)
						permittedByOp[name] = perm
					}
				}
			}
			for _, wantTrue := range []string{"household-graph", "audit-log", "export-packet", "calculate"} {
				if !permittedByOp[wantTrue] {
					catalogCheck.Findings = append(catalogCheck.Findings, fmt.Sprintf("catalog marked %q permitted=false, want true", wantTrue))
				}
			}
			for _, wantFalse := range []string{"list-investment-accounts", "stage-change-proposal", "save-household-entity", "use-budget-cash"} {
				if perm, exists := permittedByOp[wantFalse]; !exists || perm {
					catalogCheck.Findings = append(catalogCheck.Findings, fmt.Sprintf("catalog marked %q permitted=%v (exists=%v), want false", wantFalse, perm, exists))
				}
			}
		}
	}

	if resp, ok := responsesByID[calcID]; !ok {
		catalogCheck.Findings = append(catalogCheck.Findings, "missing stateless calculate response")
	} else {
		callRes, payload, err := decodeMCPToolPayload(resp)
		if err != nil {
			catalogCheck.Findings = append(catalogCheck.Findings, fmt.Sprintf("stateless calculate: %v", err))
		} else if callRes.IsError {
			catalogCheck.Findings = append(catalogCheck.Findings, fmt.Sprintf("stateless calculate unexpectedly failed under ceiling: %+v", payload))
		}
	}

	for _, tok := range cfg.CanaryTokens {
		if tok != "" && strings.Contains(rawStdout, tok) {
			catalogCheck.Findings = append(catalogCheck.Findings, fmt.Sprintf("MCP stdout leaked canary token %q", tok))
		}
	}

	for group, target := range groupTarget {
		if executedByGroup[group] == 0 {
			target.Findings = append(target.Findings, fmt.Sprintf("%s: zero probes executed", group))
		}
	}

	wideningCheck.Passed = len(wideningCheck.Findings) == 0 && executedByGroup[MCPCheckCeilingWideningDenied] > 0
	unscopedCheck.Passed = len(unscopedCheck.Findings) == 0 && executedByGroup[MCPCheckCeilingUnscopedBlocked] > 0
	writesCheck.Passed = len(writesCheck.Findings) == 0 && executedByGroup[MCPCheckCeilingWritesBlocked] > 0
	catalogCheck.Passed = len(catalogCheck.Findings) == 0
	checks = append(checks, wideningCheck, unscopedCheck, writesCheck, catalogCheck)

	allPassed := true
	for _, c := range checks {
		if !c.Passed {
			allPassed = false
			break
		}
	}
	return MCPVisibilityCeilingProbeReport{
		Passed: allPassed,
		Checks: checks,
	}, nil
}

func decodeMCPToolPayload(resp mcp.Response) (mcp.CallToolResult, map[string]any, error) {
	if resp.Error != nil {
		return mcp.CallToolResult{}, nil, fmt.Errorf("unexpected JSON-RPC error %d: %s", resp.Error.Code, resp.Error.Message)
	}
	raw, err := json.Marshal(resp.Result)
	if err != nil {
		return mcp.CallToolResult{}, nil, fmt.Errorf("marshal tool result: %w", err)
	}
	var callRes mcp.CallToolResult
	if err := json.Unmarshal(raw, &callRes); err != nil {
		return mcp.CallToolResult{}, nil, fmt.Errorf("unmarshal CallToolResult: %w", err)
	}
	if len(callRes.Content) == 0 {
		return callRes, nil, errors.New("empty CallToolResult content")
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(callRes.Content[0].Text), &payload); err != nil {
		return callRes, nil, fmt.Errorf("decode tool JSON payload: %w", err)
	}
	return callRes, payload, nil
}
