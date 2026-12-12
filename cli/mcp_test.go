package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/internal/mcp"
	"github.com/KameronKales/planfi-cli/planning"
	"github.com/google/jsonschema-go/jsonschema"
)

func seedMCPHousehold(t *testing.T) (string, planning.HouseholdState, []byte) {
	t.Helper()
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "household.sqlite")
	h, err := planning.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	planDoc, err := exampleRequest("forecast")
	if err != nil {
		t.Fatalf("forecast example: %v", err)
	}
	if _, err := h.CreateScenarioDocument(ctx, "default", planDoc); err != nil {
		t.Fatalf("create scenario: %v", err)
	}
	if _, err := h.SetOpeningCash(ctx, "2026-01-01", planning.USDFromCents(150000), ""); err != nil {
		t.Fatalf("set opening cash: %v", err)
	}
	if _, err := h.SaveEntry(ctx, planning.Entry{
		ID:        "rent",
		Name:      "Rent",
		Kind:      planning.Expense,
		Frequency: planning.Monthly,
		StartDate: "2026-01-01",
		Amount:    planning.USDFromCents(120000),
	}, ""); err != nil {
		t.Fatalf("save initial entry: %v", err)
	}
	state, err := h.StateSummary(ctx)
	if err != nil {
		t.Fatalf("state summary: %v", err)
	}
	if err := h.Close(); err != nil {
		t.Fatalf("close db: %v", err)
	}
	rawBytes, err := os.ReadFile(dbPath)
	if err != nil {
		t.Fatalf("read sqlite bytes: %v", err)
	}
	return dbPath, state, rawBytes
}

func runMCPSession(t *testing.T, args []string, frames ...string) []mcp.Response {
	t.Helper()
	var out bytes.Buffer
	in := strings.NewReader(strings.Join(frames, "\n") + "\n")
	if err := Run(context.Background(), args, in, &out); err != nil {
		t.Fatalf("Run(%v) failed: %v\nstdout=%s", args, err, out.String())
	}
	var resps []mcp.Response
	for _, line := range strings.Split(strings.TrimRight(out.String(), "\n"), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var r mcp.Response
		if err := json.Unmarshal([]byte(line), &r); err != nil {
			t.Fatalf("stdout contains non-JSON-RPC line %q: %v", line, err)
		}
		if r.JSONRPC != mcp.JSONRPCVersion {
			t.Fatalf("unexpected jsonrpc %q in %q", r.JSONRPC, line)
		}
		resps = append(resps, r)
	}
	return resps
}

func decodeCallToolResult(t *testing.T, resp mcp.Response) (mcp.CallToolResult, map[string]any) {
	t.Helper()
	if resp.Error != nil {
		t.Fatalf("expected tool result, got JSON-RPC error %+v", resp.Error)
	}
	raw, err := json.Marshal(resp.Result)
	if err != nil {
		t.Fatalf("marshal result: %v", err)
	}
	var callRes mcp.CallToolResult
	if err := json.Unmarshal(raw, &callRes); err != nil {
		t.Fatalf("unmarshal CallToolResult: %v", err)
	}
	if len(callRes.Content) != 1 || callRes.Content[0].Type != "text" {
		t.Fatalf("expected 1 text content block, got %+v", callRes.Content)
	}
	var structured map[string]any
	structRaw, err := json.Marshal(callRes.StructuredContent)
	if err != nil {
		t.Fatalf("marshal structuredContent: %v", err)
	}
	if err := json.Unmarshal(structRaw, &structured); err != nil {
		t.Fatalf("unmarshal structuredContent: %v (%s)", err, string(structRaw))
	}
	if !json.Valid([]byte(callRes.Content[0].Text)) {
		t.Fatalf("content[0].text is not valid JSON: %q", callRes.Content[0].Text)
	}
	return callRes, structured
}

func TestMCPCLIWiringAndFlags(t *testing.T) {
	// Help topics print usage cleanly and exit without errors.
	for _, args := range [][]string{{"help", "mcp"}, {"mcp", "--help"}, {"mcp", "-h"}} {
		var out bytes.Buffer
		err := Run(context.Background(), args, strings.NewReader(""), &out)
		if args[0] == "help" && err != nil {
			t.Fatalf("Run(%v) error: %v", args, err)
		}
		if args[0] == "mcp" && err == nil {
			// flag.ErrHelp is returned for --help/-h and mapped to exit 0 by Main.
			t.Fatalf("Run(%v) expected flag.ErrHelp, got nil", args)
		}
		if !strings.Contains(out.String(), "planfi [--db TARGET] mcp") || !strings.Contains(out.String(), "--allow-writes") {
			t.Fatalf("unexpected help output for %v: %s", args, out.String())
		}
	}

	// Reject --json and --interactive combined with mcp.
	for _, args := range [][]string{
		{"--json", "mcp"},
		{"--interactive", "mcp"},
		{"--db", "a.sqlite", "mcp", "--db", "b.sqlite"},
		{"mcp", "unexpected-positional"},
	} {
		var out bytes.Buffer
		err := Run(context.Background(), args, strings.NewReader(""), &out)
		if err == nil {
			t.Fatalf("Run(%v) succeeded, want error", args)
		}
	}
}

func TestMCPToolsListSchemasAndCatalogDiscovery(t *testing.T) {
	for _, allowWrites := range []bool{false, true} {
		args := []string{"mcp"}
		if allowWrites {
			args = append(args, "--allow-writes")
		}
		resps := runMCPSession(t, args,
			`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`,
			`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
			`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
			`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"planfi_ops_catalog","arguments":{"domain":"budget"}}}`,
			`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"planfi_ops_catalog","arguments":{"domain":"budget","includeWriteOps":true}}}`,
			`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"planfi_ops_catalog","arguments":{"search":"variance"}}}`,
			`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"planfi_ops_schema","arguments":{"operation":"forecast","includeExample":true}}}`,
		)
		if len(resps) != 6 {
			t.Fatalf("allowWrites=%v: got %d responses, want 6", allowWrites, len(resps))
		}

		// Validate tools/list Draft 2020-12 inputSchemas and annotations.
		listRaw, _ := json.Marshal(resps[1].Result)
		var listRes mcp.ListToolsResult
		if err := json.Unmarshal(listRaw, &listRes); err != nil {
			t.Fatalf("decode tools/list: %v", err)
		}
		if len(listRes.Tools) < 3 {
			t.Fatalf("expected at least 3 ops tools, got %d", len(listRes.Tools))
		}
		found := map[string]mcp.Tool{}
		for _, tool := range listRes.Tools {
			found[tool.Name] = tool
			if tool.Annotations == nil {
				t.Fatalf("tool %q missing annotations", tool.Name)
			}
			if tool.Annotations.OpenWorldHint {
				t.Fatalf("tool %q must set openWorldHint=false", tool.Name)
			}
			schemaBytes, err := json.Marshal(tool.InputSchema)
			if err != nil {
				t.Fatalf("marshal inputSchema for %q: %v", tool.Name, err)
			}
			var s jsonschema.Schema
			if err := json.Unmarshal(schemaBytes, &s); err != nil {
				t.Fatalf("unmarshal Draft 2020-12 inputSchema for %q: %v", tool.Name, err)
			}
			if _, err := s.Resolve(nil); err != nil {
				t.Fatalf("resolve Draft 2020-12 inputSchema for %q: %v", tool.Name, err)
			}
		}
		for _, name := range []string{"planfi_ops_catalog", "planfi_ops_schema", "planfi_run_op"} {
			if _, ok := found[name]; !ok {
				t.Fatalf("missing tool %q in tools/list", name)
			}
		}
		if !found["planfi_ops_catalog"].Annotations.ReadOnlyHint || !found["planfi_ops_schema"].Annotations.ReadOnlyHint {
			t.Fatalf("discovery tools must have readOnlyHint=true")
		}
		if found["planfi_run_op"].Annotations.ReadOnlyHint != !allowWrites {
			t.Fatalf("planfi_run_op readOnlyHint = %v, want %v", found["planfi_run_op"].Annotations.ReadOnlyHint, !allowWrites)
		}

		// Default catalog filtering for budget domain.
		catDefault, catObj := decodeCallToolResult(t, resps[2])
		if catDefault.IsError {
			t.Fatalf("catalog error: %+v", catObj)
		}
		opsDefault := catObj["operations"].([]any)
		sawWriteInDefault := false
		for _, item := range opsDefault {
			m := item.(map[string]any)
			if m["domain"] != "budget" {
				t.Fatalf("unexpected domain %v in budget-filtered catalog", m["domain"])
			}
			if m["householdAccess"] == "write" {
				sawWriteInDefault = true
			}
		}
		if !allowWrites && sawWriteInDefault {
			t.Fatal("read-only catalog defaulted to including write operations")
		}
		if allowWrites && !sawWriteInDefault {
			t.Fatal("--allow-writes catalog omitted write operations by default")
		}

		// Explicit includeWriteOps: true shows write ops annotated with permitted == allowWrites.
		catAll, catAllObj := decodeCallToolResult(t, resps[3])
		if catAll.IsError {
			t.Fatalf("catalog includeWriteOps error: %+v", catAllObj)
		}
		sawSaveEntry := false
		for _, item := range catAllObj["operations"].([]any) {
			m := item.(map[string]any)
			if m["name"] == "save-entry" {
				sawSaveEntry = true
				if m["permitted"] != allowWrites {
					t.Fatalf("save-entry permitted=%v, want %v", m["permitted"], allowWrites)
				}
			}
		}
		if !sawSaveEntry {
			t.Fatal("expected save-entry when includeWriteOps=true")
		}

		// Search filter.
		_, searchObj := decodeCallToolResult(t, resps[4])
		searchOps := searchObj["operations"].([]any)
		if len(searchOps) == 0 || searchOps[0].(map[string]any)["name"] != "bill-variance" {
			t.Fatalf("expected bill-variance from search='variance', got %+v", searchOps)
		}

		// planfi_ops_schema with includeExample=true.
		schemaRes, schemaObj := decodeCallToolResult(t, resps[5])
		if schemaRes.IsError {
			t.Fatalf("planfi_ops_schema failed: %+v", schemaObj)
		}
		if schemaObj["name"] != "forecast" || schemaObj["requestSchema"] == nil || schemaObj["resultSchema"] == nil || schemaObj["exampleRequest"] == nil {
			t.Fatalf("unexpected planfi_ops_schema result: %+v", schemaObj)
		}
	}
}

func TestMCPCaseF6ReadOnlyEnforcementAndAllowWrites(t *testing.T) {
	dbPath, beforeState, beforeBytes := seedMCPHousehold(t)

	// 1. Default read-only mode (--allow-writes omitted):
	//    - household-state (read) succeeds
	//    - use-budget-cash action:"status" succeeds
	//    - save-entry (write) is blocked with code:"write_not_permitted"
	//    - use-budget-cash action:"link", "copy", "unlink", missing action are blocked with code:"write_not_permitted"
	readOnlyFrames := []string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"household-state"}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"use-budget-cash","request":{"scenario":"default","action":"status"}}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"save-entry","request":{"entry":{"id":"gym","name":"Gym","kind":"expense","frequency":"monthly","startDate":"2026-01-01","amount":{"currency":"USD","amount":"50.00"}}}}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"use-budget-cash","request":{"scenario":"default","revision":1,"action":"link","month":"opening"}}}}`,
		`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"use-budget-cash","request":{"scenario":"default","revision":1,"action":"copy","month":"opening"}}}}`,
		`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"use-budget-cash","request":{"scenario":"default","revision":1,"action":"unlink"}}}}`,
		`{"jsonrpc":"2.0","id":8,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"use-budget-cash","request":{"scenario":"default"}}}}`,
	}

	resps := runMCPSession(t, []string{"mcp", "--db", dbPath}, readOnlyFrames...)
	if len(resps) != 8 {
		t.Fatalf("got %d responses, want 8", len(resps))
	}

	// household-state succeeds and matches beforeState digest.
	stateCall, stateObj := decodeCallToolResult(t, resps[1])
	if stateCall.IsError {
		t.Fatalf("household-state failed in read-only mode: %+v", stateObj)
	}
	stateResult := stateObj["result"].(map[string]any)
	if stateResult["digest"] != beforeState.Digest {
		t.Fatalf("household-state digest = %v, want %q", stateResult["digest"], beforeState.Digest)
	}

	// use-budget-cash action:"status" succeeds in read-only mode.
	statusCall, statusObj := decodeCallToolResult(t, resps[2])
	if statusCall.IsError {
		t.Fatalf("use-budget-cash status failed in read-only mode: %+v", statusObj)
	}
	statusResult := statusObj["result"].(map[string]any)
	if statusResult["scenario"] != "default" {
		t.Fatalf("unexpected use-budget-cash status result: %+v", statusResult)
	}

	// Blocked write and mutating action-dependent calls.
	blockedChecks := []struct {
		idx int
		op  string
	}{
		{idx: 3, op: "save-entry"},
		{idx: 4, op: "use-budget-cash"},
		{idx: 5, op: "use-budget-cash"},
		{idx: 6, op: "use-budget-cash"},
		{idx: 7, op: "use-budget-cash"},
	}
	for _, bc := range blockedChecks {
		callRes, obj := decodeCallToolResult(t, resps[bc.idx])
		if !callRes.IsError {
			t.Fatalf("resp[%d] (%s): expected isError:true, got %+v", bc.idx, bc.op, obj)
		}
		if obj["code"] != "write_not_permitted" || obj["operation"] != bc.op || obj["message"] != mcpWriteBlockedMessage {
			t.Fatalf("resp[%d] (%s): unexpected error payload %+v", bc.idx, bc.op, obj)
		}
	}

	// Assert byte-for-byte SQLite invariance and identical StateSummary digest.
	afterReadOnlyBytes, err := os.ReadFile(dbPath)
	if err != nil {
		t.Fatalf("read sqlite after read-only: %v", err)
	}
	if !bytes.Equal(beforeBytes, afterReadOnlyBytes) {
		t.Fatal("SQLite database bytes changed during read-only MCP session")
	}
	hCheck, err := planning.OpenReadOnly(context.Background(), dbPath)
	if err != nil {
		t.Fatalf("open read-only after session: %v", err)
	}
	afterReadOnlyState, err := hCheck.StateSummary(context.Background())
	if err != nil {
		t.Fatalf("state summary after read-only: %v", err)
	}
	_ = hCheck.Close()
	if afterReadOnlyState.Digest != beforeState.Digest {
		t.Fatalf("StateSummary digest changed in read-only mode: %q != %q", afterReadOnlyState.Digest, beforeState.Digest)
	}

	// 2. Non-existent SQLite path must never be created in read-only mode.
	missingDB := filepath.Join(t.TempDir(), "must-not-exist.sqlite")
	missingResps := runMCPSession(t, []string{"--db", missingDB, "mcp"},
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"household-state"}}}`,
	)
	missingCall, _ := decodeCallToolResult(t, missingResps[0])
	if !missingCall.IsError {
		t.Fatal("expected error reading missing DB in read-only mode")
	}
	if _, statErr := os.Stat(missingDB); !os.IsNotExist(statErr) {
		t.Fatalf("read-only MCP created missing SQLite file: statErr=%v", statErr)
	}

	// 3. Explicit --allow-writes mode: save-entry succeeds and persists, and
	//    use-budget-cash link -> subsequent read-only status exercises the linked View path.
	writeResps := runMCPSession(t, []string{"mcp", "--db", dbPath, "--allow-writes"},
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"save-entry","request":{"entry":{"id":"gym","name":"Gym","kind":"expense","frequency":"monthly","startDate":"2026-01-01","amount":{"currency":"USD","amount":"50.00"}}}}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"budget-records"}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"use-budget-cash","request":{"scenario":"default","revision":1,"action":"link","month":"opening"}}}}`,
	)
	saveCall, saveObj := decodeCallToolResult(t, writeResps[0])
	if saveCall.IsError {
		t.Fatalf("save-entry with --allow-writes failed: %+v", saveObj)
	}
	recCall, recObj := decodeCallToolResult(t, writeResps[1])
	if recCall.IsError {
		t.Fatalf("budget-records after save-entry failed: %+v", recObj)
	}
	recJSON, _ := json.Marshal(recObj)
	if !strings.Contains(string(recJSON), `"gym"`) {
		t.Fatalf("saved entry 'gym' not persisted in budget-records: %s", recJSON)
	}
	linkCall, linkObj := decodeCallToolResult(t, writeResps[2])
	if linkCall.IsError {
		t.Fatalf("use-budget-cash link with --allow-writes failed: %+v", linkObj)
	}

	// 4. Linked scenario status in read-only mode succeeds via View without changing SQLite bytes,
	//    and duplicate-key action smuggling is rejected fail-closed as write_not_permitted.
	linkedBeforeBytes, err := os.ReadFile(dbPath)
	if err != nil {
		t.Fatalf("read sqlite bytes after link: %v", err)
	}
	linkedROResps := runMCPSession(t, []string{"mcp", "--db", dbPath},
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"use-budget-cash","request":{"scenario":"default","action":"status"}}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"use-budget-cash","request":{"scenario":"default","action":"link","action":"status"}}}}`,
	)
	linkedStatusCall, linkedStatusObj := decodeCallToolResult(t, linkedROResps[0])
	if linkedStatusCall.IsError {
		t.Fatalf("linked use-budget-cash status failed in read-only mode: %+v", linkedStatusObj)
	}
	linkedStatusJSON, _ := json.Marshal(linkedStatusObj)
	if !strings.Contains(string(linkedStatusJSON), `"linked":true`) || !strings.Contains(string(linkedStatusJSON), `"1500.00"`) {
		t.Fatalf("expected linked opening cash 1500.00, got %s", linkedStatusJSON)
	}
	dupCall, dupObj := decodeCallToolResult(t, linkedROResps[1])
	if !dupCall.IsError || dupObj["code"] != "write_not_permitted" {
		t.Fatalf("expected duplicate-key action to be blocked as write_not_permitted, got isError=%v obj=%+v", dupCall.IsError, dupObj)
	}
	linkedAfterBytes, err := os.ReadFile(dbPath)
	if err != nil {
		t.Fatalf("read sqlite bytes after linked status: %v", err)
	}
	if !bytes.Equal(linkedBeforeBytes, linkedAfterBytes) {
		t.Fatal("SQLite bytes changed during linked read-only use-budget-cash status")
	}

	hAfterWrite, err := planning.OpenReadOnly(context.Background(), dbPath)
	if err != nil {
		t.Fatalf("open read-only after write: %v", err)
	}
	afterWriteState, err := hAfterWrite.StateSummary(context.Background())
	_ = hAfterWrite.Close()
	if err != nil {
		t.Fatalf("state summary after write: %v", err)
	}
	if afterWriteState.Digest == beforeState.Digest {
		t.Fatal("expected StateSummary digest to change after --allow-writes save-entry")
	}
}

func TestMCPStatelessForecastAndErrorEdges(t *testing.T) {
	t.Setenv("PLANFI_DB", "")
	planDoc, err := exampleRequest("forecast")
	if err != nil {
		t.Fatalf("forecast example: %v", err)
	}
	runOpReq, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "tools/call",
		"params": map[string]any{
			"name": "planfi_run_op",
			"arguments": map[string]any{
				"operation": "forecast",
				"request":   json.RawMessage(planDoc),
			},
		},
	})
	if err != nil {
		t.Fatalf("marshal forecast call: %v", err)
	}

	resps := runMCPSession(t, []string{"mcp"},
		string(runOpReq),
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"planfi_ops_catalog","arguments":{"domain":"nonexistent"}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"planfi_ops_schema","arguments":{"operation":"forecast","compact":true}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"planfi_ops_schema","arguments":{"operation":"no-such-op"}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"no-such-op"}}}`,
	)
	if len(resps) != 5 {
		t.Fatalf("got %d responses, want 5", len(resps))
	}

	fcCall, fcObj := decodeCallToolResult(t, resps[0])
	if fcCall.IsError {
		t.Fatalf("stateless forecast failed: %+v", fcObj)
	}
	rows, ok := fcObj["result"].([]any)
	if !ok || len(rows) != 13 {
		t.Fatalf("expected 13 forecast rows, got %T len=%d", fcObj["result"], len(rows))
	}

	badDomainCall, badDomainObj := decodeCallToolResult(t, resps[1])
	if !badDomainCall.IsError || badDomainObj["code"] != "invalid_input" {
		t.Fatalf("expected invalid_input for unknown domain, got %+v", badDomainObj)
	}

	compactCall, compactObj := decodeCallToolResult(t, resps[2])
	if compactCall.IsError || compactObj["requestSchema"] == nil {
		t.Fatalf("compact planfi_ops_schema failed: %+v", compactObj)
	}

	unkSchemaCall, unkSchemaObj := decodeCallToolResult(t, resps[3])
	if !unkSchemaCall.IsError || unkSchemaObj["code"] != "invalid_input" {
		t.Fatalf("expected invalid_input for unknown schema op, got %+v", unkSchemaObj)
	}

	unkRunCall, unkRunObj := decodeCallToolResult(t, resps[4])
	if !unkRunCall.IsError || unkRunObj["code"] != "invalid_input" {
		t.Fatalf("expected invalid_input for unknown run op, got %+v", unkRunObj)
	}
}

func TestMCPStorageLayerReadOnlyEnforcement(t *testing.T) {
	ctx := context.Background()
	dbPath, _, beforeBytes := seedMCPHousehold(t)

	// Layer 2a: SQLite OpenReadOnly blocks writes with ErrWriteNotPermitted and leaves bytes unchanged.
	hSQLite, err := planning.OpenReadOnly(ctx, dbPath)
	if err != nil {
		t.Fatalf("OpenReadOnly(sqlite): %v", err)
	}
	defer hSQLite.Close()

	if _, err := hSQLite.UseBudgetCash(ctx, planning.BudgetCashRequest{
		Scenario: "default",
		Action:   planning.InspectBudgetCash,
	}); err != nil {
		t.Fatalf("UseBudgetCash(status) on OpenReadOnly failed: %v", err)
	}
	if _, err := hSQLite.SaveEntry(ctx, planning.Entry{
		ID:        "blocked",
		Name:      "Blocked",
		Kind:      planning.Expense,
		Frequency: planning.Monthly,
		StartDate: "2026-01-01",
		Amount:    planning.USDFromCents(1000),
	}, ""); !errors.Is(err, planning.ErrWriteNotPermitted) {
		t.Fatalf("SaveEntry on OpenReadOnly err = %v, want ErrWriteNotPermitted", err)
	}
	if _, err := hSQLite.UseBudgetCash(ctx, planning.BudgetCashRequest{
		Scenario: "default",
		Revision: 1,
		Action:   planning.LinkBudgetCash,
		Month:    "opening",
	}); !errors.Is(err, planning.ErrWriteNotPermitted) {
		t.Fatalf("UseBudgetCash(link) on OpenReadOnly err = %v, want ErrWriteNotPermitted", err)
	}
	afterBytes, err := os.ReadFile(dbPath)
	if err != nil {
		t.Fatalf("read sqlite bytes: %v", err)
	}
	if !bytes.Equal(beforeBytes, afterBytes) {
		t.Fatal("OpenReadOnly modified SQLite file bytes")
	}

	// Layer 2b: In-memory WithReadOnlyStore blocks Update with ErrWriteNotPermitted.
	hMem, err := planning.WithReadOnlyStore(memory.New())
	if err != nil {
		t.Fatalf("WithReadOnlyStore: %v", err)
	}
	defer hMem.Close()
	if _, err := hMem.StateSummary(ctx); err != nil {
		t.Fatalf("StateSummary on WithReadOnlyStore failed: %v", err)
	}
	if _, err := hMem.SetOpeningCash(ctx, "2026-01-01", planning.USDFromCents(100), ""); !errors.Is(err, planning.ErrWriteNotPermitted) {
		t.Fatalf("SetOpeningCash on WithReadOnlyStore err = %v, want ErrWriteNotPermitted", err)
	}
}
