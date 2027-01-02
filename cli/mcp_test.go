package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/KameronKales/planfi-cli/docs"
	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/internal/mcp"
	"github.com/KameronKales/planfi-cli/planning"
	"github.com/google/jsonschema-go/jsonschema"
)

func seedMCPHousehold(t *testing.T) (string, planning.HouseholdState, []byte) {
	t.Helper()
	requireSQLite(t)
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

		// Verify initialize instructions mention planfi_ops_sample and planfi_guide.
		initRaw, _ := json.Marshal(resps[0].Result)
		var initRes map[string]any
		if err := json.Unmarshal(initRaw, &initRes); err != nil {
			t.Fatalf("decode initialize result: %v", err)
		}
		instructions, _ := initRes["instructions"].(string)
		if !strings.Contains(instructions, "planfi_ops_sample") || !strings.Contains(instructions, "planfi_guide") {
			t.Fatalf("initialize instructions missing new discovery tools: %q", instructions)
		}
		if !allowWrites && !strings.Contains(instructions, mcpStageProposalOperation) {
			t.Fatalf("read-only initialize instructions missing safe proposal staging note (%s): %q", mcpStageProposalOperation, instructions)
		}

		// Validate tools/list Draft 2020-12 inputSchemas and annotations.
		listRaw, _ := json.Marshal(resps[1].Result)
		var listRes mcp.ListToolsResult
		if err := json.Unmarshal(listRaw, &listRes); err != nil {
			t.Fatalf("decode tools/list: %v", err)
		}
		if len(listRes.Tools) != 7 {
			t.Fatalf("expected all 7 curated MCP tools, got %d", len(listRes.Tools))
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
			var rawSchema map[string]any
			if err := json.Unmarshal(schemaBytes, &rawSchema); err != nil {
				t.Fatalf("decode raw inputSchema for %q: %v", tool.Name, err)
			}
			if rawSchema["additionalProperties"] != false {
				t.Fatalf("tool %q inputSchema additionalProperties = %v, want false", tool.Name, rawSchema["additionalProperties"])
			}
		}
		wantOrder := []string{
			"planfi_household_review",
			"planfi_opportunity_brief",
			"planfi_ops_catalog",
			"planfi_ops_schema",
			"planfi_ops_sample",
			"planfi_run_op",
			"planfi_guide",
		}
		for i, name := range wantOrder {
			if listRes.Tools[i].Name != name {
				t.Fatalf("tools[%d].Name = %q, want %q", i, listRes.Tools[i].Name, name)
			}
			if _, ok := found[name]; !ok {
				t.Fatalf("missing tool %q in tools/list", name)
			}
		}
		for _, roName := range []string{"planfi_household_review", "planfi_opportunity_brief", "planfi_ops_catalog", "planfi_ops_schema", "planfi_ops_sample", "planfi_guide"} {
			ann := found[roName].Annotations
			if !ann.ReadOnlyHint || ann.DestructiveHint || !ann.IdempotentHint || ann.OpenWorldHint {
				t.Fatalf("tool %q annotations = %+v, want readOnly=true destructive=false idempotent=true openWorld=false", roName, ann)
			}
		}
		if found["planfi_run_op"].Annotations.ReadOnlyHint != !allowWrites {
			t.Fatalf("planfi_run_op readOnlyHint = %v, want %v", found["planfi_run_op"].Annotations.ReadOnlyHint, !allowWrites)
		}
		if found["planfi_run_op"].Annotations.DestructiveHint != allowWrites {
			t.Fatalf("planfi_run_op destructiveHint = %v, want %v", found["planfi_run_op"].Annotations.DestructiveHint, allowWrites)
		}

		// Verify planfi_ops_sample and planfi_guide inputSchema contracts.
		sampleSchemaBytes, _ := json.Marshal(found["planfi_ops_sample"].InputSchema)
		var sampleSchema map[string]any
		if err := json.Unmarshal(sampleSchemaBytes, &sampleSchema); err != nil {
			t.Fatalf("decode planfi_ops_sample inputSchema: %v", err)
		}
		sampleReq, _ := sampleSchema["required"].([]any)
		if len(sampleReq) != 1 || sampleReq[0] != "name" {
			t.Fatalf("planfi_ops_sample required = %v, want [name]", sampleReq)
		}
		guideSchemaBytes, _ := json.Marshal(found["planfi_guide"].InputSchema)
		var guideSchema map[string]any
		if err := json.Unmarshal(guideSchemaBytes, &guideSchema); err != nil {
			t.Fatalf("decode planfi_guide inputSchema: %v", err)
		}
		if _, hasReq := guideSchema["required"]; hasReq {
			t.Fatalf("planfi_guide should have no required fields, got %v", guideSchema["required"])
		}
		guideProps, _ := guideSchema["properties"].(map[string]any)
		if topicProp, _ := guideProps["topic"].(map[string]any); topicProp["type"] != "string" {
			t.Fatalf("planfi_guide topic schema = %v, want type=string", guideProps["topic"])
		}
		if exProp, _ := guideProps["example"].(map[string]any); exProp["type"] != "boolean" {
			t.Fatalf("planfi_guide example schema = %v, want type=boolean", guideProps["example"])
		}

		// Verify advisor tool inputSchema required fields and properties.
		briefSchemaBytes, _ := json.Marshal(found["planfi_opportunity_brief"].InputSchema)
		var briefSchema map[string]any
		if err := json.Unmarshal(briefSchemaBytes, &briefSchema); err != nil {
			t.Fatalf("decode brief inputSchema: %v", err)
		}
		reqFields, _ := briefSchema["required"].([]any)
		if len(reqFields) != 1 || reqFields[0] != "asOf" {
			t.Fatalf("planfi_opportunity_brief required = %v, want [asOf]", reqFields)
		}
		briefProps, _ := briefSchema["properties"].(map[string]any)
		for _, prop := range []string{"asOf", "scenario", "cashCalendar", "rothConversion", "debtPayoff", "mortgageRefinance", "rmd", "socialSecurity", "education529", "hsaStrategy", "healthcareBridge"} {
			if _, ok := briefProps[prop]; !ok {
				t.Fatalf("planfi_opportunity_brief inputSchema missing property %q", prop)
			}
		}
		reviewSchemaBytes, _ := json.Marshal(found["planfi_household_review"].InputSchema)
		var reviewSchema map[string]any
		if err := json.Unmarshal(reviewSchemaBytes, &reviewSchema); err != nil {
			t.Fatalf("decode review inputSchema: %v", err)
		}
		if _, hasReq := reviewSchema["required"]; hasReq {
			t.Fatalf("planfi_household_review should have no required fields, got %v", reviewSchema["required"])
		}
		reviewProps, _ := reviewSchema["properties"].(map[string]any)
		for _, prop := range []string{"asOf", "scenario"} {
			if _, ok := reviewProps[prop]; !ok {
				t.Fatalf("planfi_household_review inputSchema missing property %q", prop)
			}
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

	// Layer 2a: SQLite OpenReadOnly blocks writes with ErrWriteNotPermitted and leaves bytes unchanged.
	t.Run("sqlite_open_read_only", func(t *testing.T) {
		dbPath, _, beforeBytes := seedMCPHousehold(t)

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
			Revision: "1",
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
	})

	// Layer 2b: In-memory WithReadOnlyStore blocks Update with ErrWriteNotPermitted.
	t.Run("memory_with_read_only_store", func(t *testing.T) {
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
	})
}

func TestMCPAdvisorHouseholdReviewAndOpportunityBrief(t *testing.T) {
	requireSQLite(t)
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "advisor.sqlite")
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
	if _, err := h.SetOpeningCash(ctx, "2026-06-01", planning.USDFromCents(123456), ""); err != nil {
		t.Fatalf("set opening cash: %v", err)
	}
	entries := []planning.Entry{
		{ID: "past-bill", Name: "Past Bill", Kind: planning.Expense, Frequency: planning.Once, StartDate: "2026-06-14", Amount: planning.USDFromCents(5000)},
		{ID: "due-today", Name: "Internet", Kind: planning.Expense, Frequency: planning.Once, StartDate: "2026-06-15", Amount: planning.USDFromCents(12345)},
		{ID: "mid-bill", Name: "Insurance", Kind: planning.Expense, Frequency: planning.Once, StartDate: "2026-06-25", Amount: planning.USDFromCents(45678)},
		{ID: "paycheck", Name: "Paycheck", Kind: planning.Income, Frequency: planning.Once, StartDate: "2026-06-20", Amount: planning.USDFromCents(200000)},
		{ID: "day-30-bill", Name: "Electric", Kind: planning.Expense, Frequency: planning.Once, StartDate: "2026-07-15", Amount: planning.USDFromCents(8910)},
		{ID: "day-31-bill", Name: "Too Late", Kind: planning.Expense, Frequency: planning.Once, StartDate: "2026-07-16", Amount: planning.USDFromCents(7777)},
	}
	for _, e := range entries {
		if _, err := h.SaveEntry(ctx, e, ""); err != nil {
			t.Fatalf("save entry %s: %v", e.ID, err)
		}
	}
	apr := 0.1999
	minPay := planning.USDFromCents(25000)
	if _, err := h.SaveLenderLoan(ctx, planning.LenderLoan{
		ID:                "card-loan",
		Date:              "2026-06-01",
		Principal:         planning.USDFromCents(850000),
		DefaultAPR:        &apr,
		DefaultMinPayment: &minPay,
	}); err != nil {
		t.Fatalf("save lender loan: %v", err)
	}

	wantState, err := h.StateSummary(ctx)
	if err != nil {
		t.Fatalf("state summary: %v", err)
	}
	wantReview, err := h.Review(ctx, "default", "2026-06-15")
	if err != nil {
		t.Fatalf("direct Review: %v", err)
	}
	wantBudget, err := h.MonthlyBudget(ctx, "2026-06")
	if err != nil {
		t.Fatalf("direct MonthlyBudget: %v", err)
	}
	wantBrief, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{AsOf: "2026-06-15"})
	if err != nil {
		t.Fatalf("direct OpportunityBrief: %v", err)
	}
	floor := planning.USDFromCents(500000)
	wantBriefOverride, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{
		AsOf:     "2026-06-15",
		Scenario: "default",
		CashCalendar: &planning.CashCalendarBriefOptions{
			ReserveFloor: &floor,
		},
	})
	if err != nil {
		t.Fatalf("direct OpportunityBrief with override: %v", err)
	}
	if err := h.Close(); err != nil {
		t.Fatalf("close db: %v", err)
	}

	beforeBytes, err := os.ReadFile(dbPath)
	if err != nil {
		t.Fatalf("read sqlite bytes: %v", err)
	}

	frames := []string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"planfi_household_review","arguments":{"asOf":"2026-06-15"}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"planfi_household_review","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"planfi_household_review","arguments":{"asOf":"2026-06-15","scenario":"default"}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"planfi_opportunity_brief","arguments":{"asOf":"2026-06-15"}}}`,
		`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"planfi_opportunity_brief","arguments":{"asOf":"2026-06-15","scenario":"default","cashCalendar":{"reserveFloor":{"currency":"USD","amount":"5000.00"}}}}}`,
	}

	// Verify both default read-only mode and --allow-writes keep advisor tools strictly read-only.
	for _, extraArgs := range [][]string{nil, {"--allow-writes"}} {
		args := append([]string{"mcp", "--db", dbPath}, extraArgs...)
		resps := runMCPSession(t, args, frames...)
		if len(resps) != 6 {
			t.Fatalf("args=%v: got %d responses, want 6", args, len(resps))
		}

		// 1. planfi_household_review with explicit asOf and omitted scenario.
		revCall, _ := decodeCallToolResult(t, resps[1])
		if revCall.IsError {
			t.Fatalf("planfi_household_review failed: %s", revCall.Content[0].Text)
		}
		var gotRev planning.HouseholdReviewResult
		if err := json.Unmarshal([]byte(revCall.Content[0].Text), &gotRev); err != nil {
			t.Fatalf("decode HouseholdReviewResult from content: %v", err)
		}
		structBytes, _ := json.Marshal(revCall.StructuredContent)
		var gotStruct planning.HouseholdReviewResult
		if err := json.Unmarshal(structBytes, &gotStruct); err != nil {
			t.Fatalf("decode HouseholdReviewResult from structuredContent: %v", err)
		}
		gotRevCanon, _ := json.Marshal(gotRev)
		gotStructCanon, _ := json.Marshal(gotStruct)
		if !bytes.Equal(gotRevCanon, gotStructCanon) {
			t.Fatalf("content text and structuredContent differ:\ncontent=%s\nstructured=%s", string(gotRevCanon), string(gotStructCanon))
		}
		if gotRev.AsOf != "2026-06-15" {
			t.Fatalf("asOf = %q, want 2026-06-15", gotRev.AsOf)
		}
		if gotRev.SnapshotDigest != wantState.Digest {
			t.Fatalf("snapshotDigest = %q, want %q", gotRev.SnapshotDigest, wantState.Digest)
		}
		if gotRev.Review.Scenario != wantReview.Scenario || gotRev.Review.NetWorth != wantReview.NetWorth || gotRev.Review.Cash != wantReview.Cash {
			t.Fatalf("review mismatch: got=%+v want=%+v", gotRev.Review, wantReview)
		}
		if gotRev.BudgetMonth.Month != wantBudget.Month || gotRev.BudgetMonth.Opening != wantBudget.Opening || gotRev.BudgetMonth.Closing != wantBudget.Closing {
			t.Fatalf("budgetMonth mismatch: got=%+v want=%+v", gotRev.BudgetMonth, wantBudget)
		}
		if gotRev.UpcomingBills.From != "2026-06-15" || gotRev.UpcomingBills.Through != "2026-07-15" {
			t.Fatalf("upcomingBills window = [%s, %s], want [2026-06-15, 2026-07-15]", gotRev.UpcomingBills.From, gotRev.UpcomingBills.Through)
		}
		if gotRev.UpcomingBills.Count != 3 || gotRev.UpcomingBills.Total != planning.USDFromCents(66933) {
			t.Fatalf("upcomingBills count=%d total=%v, want count=3 total=$669.33 (bills=%+v)", gotRev.UpcomingBills.Count, gotRev.UpcomingBills.Total, gotRev.UpcomingBills.Bills)
		}
		wantBillIDs := []string{"due-today", "mid-bill", "day-30-bill"}
		for i, wantID := range wantBillIDs {
			if gotRev.UpcomingBills.Bills[i].ID != wantID {
				t.Fatalf("upcomingBills[%d].ID = %q, want %q", i, gotRev.UpcomingBills.Bills[i].ID, wantID)
			}
		}

		// 2. planfi_household_review with omitted asOf defaults to today.
		todayCall, _ := decodeCallToolResult(t, resps[2])
		if todayCall.IsError {
			t.Fatalf("planfi_household_review (default asOf) failed: %s", todayCall.Content[0].Text)
		}
		var gotToday planning.HouseholdReviewResult
		if err := json.Unmarshal([]byte(todayCall.Content[0].Text), &gotToday); err != nil {
			t.Fatalf("decode default asOf review: %v", err)
		}
		wantToday := time.Now().Format(time.DateOnly)
		if gotToday.AsOf != wantToday || gotToday.Review.AsOf != wantToday {
			t.Fatalf("default asOf = %q (review=%q), want %q", gotToday.AsOf, gotToday.Review.AsOf, wantToday)
		}

		// 3. planfi_household_review with explicit scenario matches omitted scenario.
		expCall, _ := decodeCallToolResult(t, resps[3])
		if expCall.IsError {
			t.Fatalf("planfi_household_review (explicit scenario) failed: %s", expCall.Content[0].Text)
		}
		if expCall.Content[0].Text != revCall.Content[0].Text {
			t.Fatalf("explicit default scenario differs from omitted scenario")
		}

		// 4. planfi_opportunity_brief exact parity with direct h.OpportunityBrief.
		briefCall, _ := decodeCallToolResult(t, resps[4])
		if briefCall.IsError {
			t.Fatalf("planfi_opportunity_brief failed: %s", briefCall.Content[0].Text)
		}
		wantBriefJSON, _ := json.Marshal(wantBrief)
		if !bytes.Equal(bytes.TrimSpace([]byte(briefCall.Content[0].Text)), bytes.TrimSpace(wantBriefJSON)) {
			t.Fatalf("planfi_opportunity_brief mismatch:\ngot=%s\nwant=%s", briefCall.Content[0].Text, string(wantBriefJSON))
		}
		var gotBrief planning.OpportunityBriefResult
		if err := json.Unmarshal([]byte(briefCall.Content[0].Text), &gotBrief); err != nil {
			t.Fatalf("decode OpportunityBriefResult: %v", err)
		}
		if len(gotBrief.Sections) != 14 {
			t.Fatalf("expected 14 brief sections, got %d", len(gotBrief.Sections))
		}
		if gotBrief.Sections[11].Section != "household_risk" {
			t.Fatalf("expected sections[11] = household_risk, got %q", gotBrief.Sections[11].Section)
		}
		if gotBrief.Sections[12].Section != "goal_feasibility" {
			t.Fatalf("expected sections[12] = goal_feasibility, got %q", gotBrief.Sections[12].Section)
		}
		if gotBrief.Sections[13].Section != "tax_year_position" {
			t.Fatalf("expected sections[13] = tax_year_position, got %q", gotBrief.Sections[13].Section)
		}
		if gotBrief.SnapshotDigest != wantState.Digest {
			t.Fatalf("brief snapshotDigest = %q, want %q", gotBrief.SnapshotDigest, wantState.Digest)
		}

		// 5. planfi_opportunity_brief with scenario and cashCalendar.reserveFloor override.
		ovrCall, _ := decodeCallToolResult(t, resps[5])
		if ovrCall.IsError {
			t.Fatalf("planfi_opportunity_brief (override) failed: %s", ovrCall.Content[0].Text)
		}
		wantOvrJSON, _ := json.Marshal(wantBriefOverride)
		if !bytes.Equal(bytes.TrimSpace([]byte(ovrCall.Content[0].Text)), bytes.TrimSpace(wantOvrJSON)) {
			t.Fatalf("planfi_opportunity_brief override mismatch:\ngot=%s\nwant=%s", ovrCall.Content[0].Text, string(wantOvrJSON))
		}

		// 6. Byte-for-byte SQLite invariance.
		afterBytes, err := os.ReadFile(dbPath)
		if err != nil {
			t.Fatalf("read sqlite bytes after session: %v", err)
		}
		if !bytes.Equal(beforeBytes, afterBytes) {
			t.Fatalf("args=%v: SQLite database bytes changed during advisor tool session", args)
		}
	}
}

func TestMCPAdvisorKnownZeroUnknownBalanceAndErrors(t *testing.T) {
	requireSQLite(t)
	ctx := context.Background()
	planDoc, err := exampleRequest("forecast")
	if err != nil {
		t.Fatalf("forecast example: %v", err)
	}

	// 1. Known $0.00 opening cash vs unknown Balance{} (no opening cash).
	zeroDB := filepath.Join(t.TempDir(), "zero.sqlite")
	hZero, err := planning.Open(ctx, zeroDB)
	if err != nil {
		t.Fatalf("open zero db: %v", err)
	}
	if _, err := hZero.CreateScenarioDocument(ctx, "retirement", planDoc); err != nil {
		t.Fatalf("create sole scenario: %v", err)
	}
	if _, err := hZero.SetOpeningCash(ctx, "2026-06-01", planning.USDFromCents(0), ""); err != nil {
		t.Fatalf("set zero opening cash: %v", err)
	}
	_ = hZero.Close()

	zeroResps := runMCPSession(t, []string{"mcp", "--db", zeroDB},
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"planfi_household_review","arguments":{"asOf":"2026-06-15"}}}`,
	)
	zeroCall, _ := decodeCallToolResult(t, zeroResps[0])
	if zeroCall.IsError {
		t.Fatalf("sole scenario + $0.00 opening cash failed: %s", zeroCall.Content[0].Text)
	}
	var gotZero planning.HouseholdReviewResult
	if err := json.Unmarshal([]byte(zeroCall.Content[0].Text), &gotZero); err != nil {
		t.Fatalf("decode zero review: %v", err)
	}
	if gotZero.Review.Scenario != "retirement" {
		t.Fatalf("sole scenario resolved to %q, want retirement", gotZero.Review.Scenario)
	}
	openVal, openKnown := gotZero.BudgetMonth.Opening.Value()
	if !openKnown || openVal != planning.USDFromCents(0) {
		t.Fatalf("known $0.00 opening cash not preserved: known=%v val=%v", openKnown, openVal)
	}

	unknownDB := filepath.Join(t.TempDir(), "unknown.sqlite")
	hUnk, err := planning.Open(ctx, unknownDB)
	if err != nil {
		t.Fatalf("open unknown db: %v", err)
	}
	if _, err := hUnk.CreateScenarioDocument(ctx, "default", planDoc); err != nil {
		t.Fatalf("create scenario: %v", err)
	}
	_ = hUnk.Close()

	unkResps := runMCPSession(t, []string{"mcp", "--db", unknownDB},
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"planfi_household_review","arguments":{"asOf":"2026-06-15"}}}`,
	)
	unkCall, _ := decodeCallToolResult(t, unkResps[0])
	if unkCall.IsError {
		t.Fatalf("unknown balance review failed: %s", unkCall.Content[0].Text)
	}
	var gotUnk planning.HouseholdReviewResult
	if err := json.Unmarshal([]byte(unkCall.Content[0].Text), &gotUnk); err != nil {
		t.Fatalf("decode unknown balance review: %v", err)
	}
	if _, known := gotUnk.BudgetMonth.Opening.Value(); known {
		t.Fatalf("expected unknown opening balance when opening cash absent, got %+v", gotUnk.BudgetMonth.Opening)
	}
	if _, known := gotUnk.BudgetMonth.Closing.Value(); known {
		t.Fatalf("expected unknown closing balance when opening cash absent, got %+v", gotUnk.BudgetMonth.Closing)
	}

	// 2. Ambiguous scenarios (2 non-default) and 0 scenarios return structured isError:true.
	ambigDB := filepath.Join(t.TempDir(), "ambig.sqlite")
	hAmbig, err := planning.Open(ctx, ambigDB)
	if err != nil {
		t.Fatalf("open ambig db: %v", err)
	}
	if _, err := hAmbig.CreateScenarioDocument(ctx, "alpha", planDoc); err != nil {
		t.Fatalf("create alpha: %v", err)
	}
	if _, err := hAmbig.CreateScenarioDocument(ctx, "beta", planDoc); err != nil {
		t.Fatalf("create beta: %v", err)
	}
	_ = hAmbig.Close()

	ambigResps := runMCPSession(t, []string{"mcp", "--db", ambigDB},
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"planfi_household_review","arguments":{"asOf":"2026-06-15"}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"planfi_household_review","arguments":{"asOf":"2026-06-15","scenario":"alpha"}}}`,
	)
	ambigCall, ambigObj := decodeCallToolResult(t, ambigResps[0])
	if !ambigCall.IsError || ambigObj["code"] != "invalid_input" || ambigObj["pointer"] != "/scenario" {
		t.Fatalf("expected invalid_input /scenario for ambiguous scenarios, got isError=%v obj=%+v", ambigCall.IsError, ambigObj)
	}
	alphaCall, _ := decodeCallToolResult(t, ambigResps[1])
	if alphaCall.IsError {
		t.Fatalf("explicit scenario after error failed (server should stay healthy): %s", alphaCall.Content[0].Text)
	}

	emptyDB := filepath.Join(t.TempDir(), "empty.sqlite")
	hEmpty, err := planning.Open(ctx, emptyDB)
	if err != nil {
		t.Fatalf("open empty db: %v", err)
	}
	_ = hEmpty.Close()
	emptyResps := runMCPSession(t, []string{"mcp", "--db", emptyDB},
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"planfi_household_review","arguments":{"asOf":"2026-06-15"}}}`,
	)
	emptyCall, emptyObj := decodeCallToolResult(t, emptyResps[0])
	if !emptyCall.IsError || emptyObj["code"] != "not_found" {
		t.Fatalf("expected not_found for 0 scenarios, got isError=%v obj=%+v", emptyCall.IsError, emptyObj)
	}

	// 3. Invalid inputs and missing scenarios return structured isError:true without crashing.
	errResps := runMCPSession(t, []string{"mcp", "--db", unknownDB},
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"planfi_household_review","arguments":{"asOf":"2026-02-29"}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"planfi_household_review","arguments":{"asOf":"2099-01-01"}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"planfi_household_review","arguments":{"scenario":""}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"planfi_household_review","arguments":{"asOf":"2026-06-15","scenario":"missing"}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"planfi_household_review","arguments":{"extraField":true}}}`,
		`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"planfi_opportunity_brief","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"planfi_opportunity_brief","arguments":{"asOf":"2026-02-29"}}}`,
		`{"jsonrpc":"2.0","id":8,"method":"tools/call","params":{"name":"planfi_opportunity_brief","arguments":{"asOf":"2026-06-15","scenario":"missing"}}}`,
		`{"jsonrpc":"2.0","id":9,"method":"tools/call","params":{"name":"planfi_household_review","arguments":{"asOf":"2026-06-15"}}}`,
	)
	if len(errResps) != 9 {
		t.Fatalf("got %d responses, want 9", len(errResps))
	}
	wantCodes := []string{
		"invalid_input", // 1: bad leap date
		"invalid_input", // 2: future date
		"invalid_input", // 3: empty scenario
		"not_found",     // 4: missing scenario
		"invalid_input", // 5: unknown field
		"invalid_input", // 6: missing asOf
		"invalid_input", // 7: bad asOf
		"not_found",     // 8: missing scenario in brief
	}
	for i, wantCode := range wantCodes {
		c, obj := decodeCallToolResult(t, errResps[i])
		if !c.IsError || obj["code"] != wantCode {
			t.Fatalf("errResps[%d]: got isError=%v code=%v (obj=%+v), want isError=true code=%q", i, c.IsError, obj["code"], obj, wantCode)
		}
	}
	okAfterErr, _ := decodeCallToolResult(t, errResps[8])
	if okAfterErr.IsError {
		t.Fatalf("server failed to recover after tool errors: %s", okAfterErr.Content[0].Text)
	}

	// 4. Non-existent SQLite path must never be created by advisor tools.
	missingDB := filepath.Join(t.TempDir(), "must-not-create.sqlite")
	missingResps := runMCPSession(t, []string{"mcp", "--db", missingDB},
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"planfi_household_review","arguments":{"asOf":"2026-06-15"}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"planfi_opportunity_brief","arguments":{"asOf":"2026-06-15"}}}`,
	)
	for i, resp := range missingResps {
		c, _ := decodeCallToolResult(t, resp)
		if !c.IsError {
			t.Fatalf("missingResps[%d]: expected error on missing DB", i)
		}
	}
	if _, statErr := os.Stat(missingDB); !os.IsNotExist(statErr) {
		t.Fatalf("advisor tools created missing SQLite file: statErr=%v", statErr)
	}
}

func TestMCPCardScheduleAndStatementWriteGate(t *testing.T) {
	ctx := context.Background()
	dbPath, beforeState, beforeBytes := seedMCPHousehold(t)

	// 1. Default read-only MCP discovers schemas, marks both write ops permitted=false,
	//    and blocks planfi_run_op for save-card and save-card-statement without mutating SQLite.
	roResps := runMCPSession(t, []string{"mcp", "--db", dbPath},
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"planfi_ops_catalog","arguments":{"domain":"budget","includeWriteOps":true}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"planfi_ops_schema","arguments":{"operation":"save-card","includeExample":true}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"planfi_ops_schema","arguments":{"operation":"save-card-statement","includeExample":true}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"save-card","request":{"id":"everyday","name":"Everyday Card","closingDay":26,"paymentDay":20}}}}`,
		`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"save-card-statement","request":{"cardId":"everyday","paymentMonth":"2031-01","amount":{"currency":"USD","amount":"10.07"}}}}}`,
	)
	if len(roResps) != 6 {
		t.Fatalf("read-only session returned %d responses, want 6", len(roResps))
	}

	catCall, catObj := decodeCallToolResult(t, roResps[1])
	if catCall.IsError {
		t.Fatalf("catalog failed: %+v", catObj)
	}
	foundOps := map[string]bool{}
	for _, raw := range catObj["operations"].([]any) {
		m := raw.(map[string]any)
		name, _ := m["name"].(string)
		if name == "save-card" || name == "save-card-statement" {
			foundOps[name] = true
			if m["householdAccess"] != "write" || m["permitted"] != false {
				t.Fatalf("read-only catalog %s = %+v, want householdAccess=write permitted=false", name, m)
			}
		}
	}
	if !foundOps["save-card"] || !foundOps["save-card-statement"] {
		t.Fatalf("missing card ops in catalog: %+v", foundOps)
	}

	for idx, opName := range map[int]string{2: "save-card", 3: "save-card-statement"} {
		callRes, obj := decodeCallToolResult(t, roResps[idx])
		if callRes.IsError || obj["name"] != opName || obj["requestSchema"] == nil || obj["resultSchema"] == nil || obj["exampleRequest"] == nil || obj["permitted"] != false {
			t.Fatalf("read-only planfi_ops_schema(%s) = isError=%v obj=%+v", opName, callRes.IsError, obj)
		}
	}

	for idx, opName := range map[int]string{4: "save-card", 5: "save-card-statement"} {
		callRes, obj := decodeCallToolResult(t, roResps[idx])
		if !callRes.IsError || obj["code"] != "write_not_permitted" || obj["operation"] != opName || obj["message"] != mcpWriteBlockedMessage {
			t.Fatalf("read-only planfi_run_op(%s) = isError=%v obj=%+v, want write_not_permitted", opName, callRes.IsError, obj)
		}
	}

	afterROBytes, err := os.ReadFile(dbPath)
	if err != nil {
		t.Fatalf("read sqlite after read-only: %v", err)
	}
	if !bytes.Equal(beforeBytes, afterROBytes) {
		t.Fatal("SQLite bytes changed during read-only MCP card session")
	}

	// Layer 2 read-only store guards block Go SaveCard and SaveCardStatement directly.
	hRO, err := planning.OpenReadOnly(ctx, dbPath)
	if err != nil {
		t.Fatalf("OpenReadOnly: %v", err)
	}
	if _, err := hRO.SaveCard(ctx, planning.SaveCardRequest{ID: "everyday", Name: "Everyday Card", ClosingDay: 26, PaymentDay: 20}); !errors.Is(err, planning.ErrWriteNotPermitted) {
		t.Fatalf("SaveCard on OpenReadOnly err = %v, want ErrWriteNotPermitted", err)
	}
	if _, err := hRO.SaveCardStatement(ctx, planning.SaveCardStatementRequest{CardID: "everyday", PaymentMonth: "2031-01", Amount: planning.USDFromCents(1007)}); !errors.Is(err, planning.ErrWriteNotPermitted) {
		t.Fatalf("SaveCardStatement on OpenReadOnly err = %v, want ErrWriteNotPermitted", err)
	}
	afterROState, err := hRO.StateSummary(ctx)
	_ = hRO.Close()
	if err != nil || afterROState.Digest != beforeState.Digest {
		t.Fatalf("read-only digest changed: %q != %q (err=%v)", afterROState.Digest, beforeState.Digest, err)
	}
	hMemRO, err := planning.WithReadOnlyStore(memory.New())
	if err != nil {
		t.Fatalf("WithReadOnlyStore: %v", err)
	}
	defer hMemRO.Close()
	if _, err := hMemRO.SaveCard(ctx, planning.SaveCardRequest{ID: "everyday", Name: "Everyday Card", ClosingDay: 26, PaymentDay: 20}); !errors.Is(err, planning.ErrWriteNotPermitted) {
		t.Fatalf("SaveCard on WithReadOnlyStore err = %v, want ErrWriteNotPermitted", err)
	}
	if _, err := hMemRO.SaveCardStatement(ctx, planning.SaveCardStatementRequest{CardID: "everyday", PaymentMonth: "2031-01", Amount: planning.USDFromCents(0)}); !errors.Is(err, planning.ErrWriteNotPermitted) {
		t.Fatalf("SaveCardStatement on WithReadOnlyStore err = %v, want ErrWriteNotPermitted", err)
	}

	// 2. Write-enabled MCP (--allow-writes) permits both operations, enforces revisions, and persists.
	rwCreate := runMCPSession(t, []string{"mcp", "--db", dbPath, "--allow-writes"},
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"planfi_ops_catalog","arguments":{"domain":"budget"}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"save-card","request":{"id":"everyday","name":"Everyday Card","closingDay":26,"paymentDay":20}}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"save-card","request":{"id":"everyday","name":"Stale Edit","closingDay":15,"paymentDay":10,"revision":"stale"}}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"save-card-statement","request":{"cardId":"everyday","paymentMonth":"2031-01","amount":{"currency":"USD","amount":"0.00"}}}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"upcoming-card-statements","request":{"paymentMonth":"2031-01"}}}}`,
	)
	if len(rwCreate) != 5 {
		t.Fatalf("write-enabled session returned %d responses, want 5", len(rwCreate))
	}

	rwCatCall, rwCatObj := decodeCallToolResult(t, rwCreate[0])
	if rwCatCall.IsError {
		t.Fatalf("write-enabled catalog failed: %+v", rwCatObj)
	}
	rwFound := map[string]bool{}
	for _, raw := range rwCatObj["operations"].([]any) {
		m := raw.(map[string]any)
		name, _ := m["name"].(string)
		if name == "save-card" || name == "save-card-statement" {
			rwFound[name] = true
			if m["permitted"] != true {
				t.Fatalf("write-enabled catalog %s permitted=%v, want true", name, m["permitted"])
			}
		}
	}
	if !rwFound["save-card"] || !rwFound["save-card-statement"] {
		t.Fatalf("write-enabled default catalog missing card ops: %+v", rwFound)
	}

	cardCall, cardObj := decodeCallToolResult(t, rwCreate[1])
	if cardCall.IsError {
		t.Fatalf("save-card with --allow-writes failed: %+v", cardObj)
	}
	cardRes := cardObj["result"].(map[string]any)
	cardRev, _ := cardRes["revision"].(string)
	if cardRes["id"] != "everyday" || cardRev == "" {
		t.Fatalf("unexpected save-card result: %+v", cardRes)
	}

	staleCall, staleObj := decodeCallToolResult(t, rwCreate[2])
	if !staleCall.IsError || staleObj["code"] != "revision_conflict" {
		t.Fatalf("expected revision_conflict for stale save-card, got isError=%v obj=%+v", staleCall.IsError, staleObj)
	}

	stmtCall, stmtObj := decodeCallToolResult(t, rwCreate[3])
	if stmtCall.IsError {
		t.Fatalf("save-card-statement with --allow-writes failed: %+v", stmtObj)
	}
	stmtRes := stmtObj["result"].(map[string]any)
	stmtRev, _ := stmtRes["revision"].(string)
	if stmtRes["statementCloseDate"] != "2030-12-26" || stmtRes["paymentDate"] != "2031-01-20" || stmtRev == "" {
		t.Fatalf("unexpected save-card-statement result: %+v", stmtRes)
	}
	amtObj := stmtRes["amount"].(map[string]any)
	if amtObj["currency"] != "USD" || amtObj["amount"] != "0.00" {
		t.Fatalf("explicit zero amount mismatch: %+v", amtObj)
	}

	upcomingCall, upcomingObj := decodeCallToolResult(t, rwCreate[4])
	if upcomingCall.IsError {
		t.Fatalf("upcoming-card-statements failed: %+v", upcomingObj)
	}
	rows := upcomingObj["result"].([]any)
	if len(rows) != 1 || rows[0].(map[string]any)["statementEntered"] != true {
		t.Fatalf("unexpected upcoming-card-statements rows: %+v", rows)
	}

	// Update card schedule and revise statement using returned revisions; booked dates remain preserved.
	updateCardFrame, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "tools/call",
		"params": map[string]any{
			"name": "planfi_run_op",
			"arguments": map[string]any{
				"operation": "save-card",
				"request": map[string]any{
					"id": "everyday", "name": "Everyday Rewards", "closingDay": 15, "paymentDay": 10, "revision": cardRev,
				},
			},
		},
	})
	updateStmtFrame, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0", "id": 2, "method": "tools/call",
		"params": map[string]any{
			"name": "planfi_run_op",
			"arguments": map[string]any{
				"operation": "save-card-statement",
				"request": map[string]any{
					"cardId": "everyday", "paymentMonth": "2031-01",
					"amount":   map[string]any{"currency": "USD", "amount": "10.07"},
					"revision": stmtRev,
				},
			},
		},
	})
	rwUpdate := runMCPSession(t, []string{"mcp", "--db", dbPath, "--allow-writes"}, string(updateCardFrame), string(updateStmtFrame))
	upCardCall, upCardObj := decodeCallToolResult(t, rwUpdate[0])
	if upCardCall.IsError || upCardObj["result"].(map[string]any)["name"] != "Everyday Rewards" {
		t.Fatalf("save-card update failed: %+v", upCardObj)
	}
	upStmtCall, upStmtObj := decodeCallToolResult(t, rwUpdate[1])
	if upStmtCall.IsError {
		t.Fatalf("save-card-statement update failed: %+v", upStmtObj)
	}
	upStmtRes := upStmtObj["result"].(map[string]any)
	if upStmtRes["statementCloseDate"] != "2030-12-26" || upStmtRes["paymentDate"] != "2031-01-20" || upStmtRes["amount"].(map[string]any)["amount"] != "10.07" {
		t.Fatalf("updated statement did not preserve booked dates/amount: %+v", upStmtRes)
	}
}

func TestMCPCatalogAccessAndExcludeDeprecatedFilters(t *testing.T) {
	// AC-5 & AC-6: Schema validation, filtering, excludeDeprecated, and access:"write" precedence
	// across both default read-only and --allow-writes modes.
	for _, allowWrites := range []bool{false, true} {
		args := []string{"mcp"}
		if allowWrites {
			args = append(args, "--allow-writes")
		}
		resps := runMCPSession(t, args,
			`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`,
			`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
			`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
			`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"planfi_ops_catalog","arguments":{"access":"read","excludeDeprecated":true}}}`,
			`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"planfi_ops_catalog","arguments":{"access":"none"}}}`,
			`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"planfi_ops_catalog","arguments":{"access":"action-dependent"}}}`,
			`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"planfi_ops_catalog","arguments":{"access":"write"}}}`,
			`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"planfi_ops_catalog","arguments":{"access":"write","includeWriteOps":true}}}`,
			`{"jsonrpc":"2.0","id":8,"method":"tools/call","params":{"name":"planfi_ops_catalog","arguments":{"access":"write","includeWriteOps":false}}}`,
			`{"jsonrpc":"2.0","id":9,"method":"tools/call","params":{"name":"planfi_ops_catalog","arguments":{"domain":"bank","access":"read","search":"transfer","excludeDeprecated":true}}}`,
			`{"jsonrpc":"2.0","id":10,"method":"tools/call","params":{"name":"planfi_ops_catalog","arguments":{"domain":"quotes","access":"none"}}}`,
			`{"jsonrpc":"2.0","id":11,"method":"tools/call","params":{"name":"planfi_ops_catalog","arguments":{}}}`,
			`{"jsonrpc":"2.0","id":12,"method":"tools/call","params":{"name":"planfi_ops_catalog","arguments":{"access":"","excludeDeprecated":false}}}`,
		)
		if len(resps) != 12 {
			t.Fatalf("allowWrites=%v: got %d responses, want 12", allowWrites, len(resps))
		}

		// AC-5: Inspect planfi_ops_catalog inputSchema.
		listRaw, _ := json.Marshal(resps[1].Result)
		var listRes mcp.ListToolsResult
		if err := json.Unmarshal(listRaw, &listRes); err != nil {
			t.Fatalf("decode tools/list: %v", err)
		}
		var catalogTool *mcp.Tool
		for i := range listRes.Tools {
			if listRes.Tools[i].Name == "planfi_ops_catalog" {
				catalogTool = &listRes.Tools[i]
				break
			}
		}
		if catalogTool == nil {
			t.Fatal("planfi_ops_catalog missing from tools/list")
		}
		schemaBytes, err := json.Marshal(catalogTool.InputSchema)
		if err != nil {
			t.Fatalf("marshal planfi_ops_catalog inputSchema: %v", err)
		}
		var js jsonschema.Schema
		if err := json.Unmarshal(schemaBytes, &js); err != nil {
			t.Fatalf("unmarshal Draft 2020-12 inputSchema: %v", err)
		}
		if _, err := js.Resolve(nil); err != nil {
			t.Fatalf("resolve Draft 2020-12 inputSchema: %v", err)
		}
		var schemaMap map[string]any
		if err := json.Unmarshal(schemaBytes, &schemaMap); err != nil {
			t.Fatalf("decode schema map: %v", err)
		}
		if schemaMap["additionalProperties"] != false {
			t.Fatalf("additionalProperties = %v, want false", schemaMap["additionalProperties"])
		}
		props, _ := schemaMap["properties"].(map[string]any)
		for _, prop := range []string{"domain", "access", "search", "includeWriteOps", "excludeDeprecated"} {
			if _, ok := props[prop]; !ok {
				t.Fatalf("planfi_ops_catalog inputSchema missing property %q", prop)
			}
		}
		accessProp, _ := props["access"].(map[string]any)
		if accessProp["type"] != "string" {
			t.Fatalf("access.type = %v, want string", accessProp["type"])
		}
		enumRaw, _ := accessProp["enum"].([]any)
		if len(enumRaw) != len(operationAccessModes) {
			t.Fatalf("access.enum = %v, want %v", enumRaw, operationAccessModes)
		}
		for i, want := range operationAccessModes {
			if enumRaw[i] != want {
				t.Fatalf("access.enum[%d] = %v, want %q", i, enumRaw[i], want)
			}
		}
		exclProp, _ := props["excludeDeprecated"].(map[string]any)
		if exclProp["type"] != "boolean" {
			t.Fatalf("excludeDeprecated.type = %v, want boolean", exclProp["type"])
		}

		// (1) access:"read", excludeDeprecated:true
		call1, obj1 := decodeCallToolResult(t, resps[2])
		if call1.IsError {
			t.Fatalf("allowWrites=%v (1) failed: %+v", allowWrites, obj1)
		}
		ops1 := obj1["operations"].([]any)
		if len(ops1) == 0 {
			t.Fatalf("allowWrites=%v (1): expected non-empty canonical read ops", allowWrites)
		}
		seenListBudget := false
		for _, item := range ops1 {
			m := item.(map[string]any)
			if m["householdAccess"] != "read" {
				t.Fatalf("(1) unexpected householdAccess %v on %v", m["householdAccess"], m["name"])
			}
			if _, hasDep := m["deprecatedFor"]; hasDep {
				t.Fatalf("(1) unexpected deprecated op %v (deprecatedFor=%v)", m["name"], m["deprecatedFor"])
			}
			if m["permitted"] != true {
				t.Fatalf("(1) expected permitted=true on %v, got %v", m["name"], m["permitted"])
			}
			if m["name"] == "list-budget-records" {
				seenListBudget = true
			}
			if m["name"] == "budget-records" {
				t.Fatal("(1) deprecated alias budget-records must be omitted")
			}
		}
		if !seenListBudget {
			t.Fatal("(1) expected canonical list-budget-records")
		}

		// (2) access:"none"
		call2, obj2 := decodeCallToolResult(t, resps[3])
		if call2.IsError {
			t.Fatalf("allowWrites=%v (2) failed: %+v", allowWrites, obj2)
		}
		ops2 := obj2["operations"].([]any)
		seenForecast := false
		for _, item := range ops2 {
			m := item.(map[string]any)
			if m["householdAccess"] != "none" || m["permitted"] != true {
				t.Fatalf("(2) unexpected op %+v", m)
			}
			if m["name"] == "forecast" {
				seenForecast = true
			}
		}
		if !seenForecast {
			t.Fatal("(2) expected forecast in access=none")
		}

		// (3) access:"action-dependent"
		call3, obj3 := decodeCallToolResult(t, resps[4])
		if call3.IsError {
			t.Fatalf("allowWrites=%v (3) failed: %+v", allowWrites, obj3)
		}
		ops3 := obj3["operations"].([]any)
		seenActionDep := map[string]bool{}
		for _, item := range ops3 {
			m := item.(map[string]any)
			if m["householdAccess"] != "action-dependent" || m["permitted"] != true {
				t.Fatalf("(3) unexpected op %+v", m)
			}
			if name, ok := m["name"].(string); ok {
				seenActionDep[name] = true
			}
		}
		for _, wantOp := range []string{"use-budget-cash", "ingest-normalized-batch"} {
			if !seenActionDep[wantOp] {
				t.Fatalf("(3) expected %q in access=action-dependent, got %+v", wantOp, ops3)
			}
		}

		// (4) access:"write" (respects default includeWriteOps == allowWrites)
		call4, obj4 := decodeCallToolResult(t, resps[5])
		if call4.IsError {
			t.Fatalf("allowWrites=%v (4) failed: %+v", allowWrites, obj4)
		}
		ops4 := obj4["operations"].([]any)
		if !allowWrites {
			if obj4["count"] != float64(0) || len(ops4) != 0 {
				t.Fatalf("read-only (4): expected count=0 and empty ops, got count=%v len=%d", obj4["count"], len(ops4))
			}
			if !strings.Contains(call4.Content[0].Text, `"operations":[]`) {
				t.Fatalf("read-only (4): expected JSON [] (not null), got %s", call4.Content[0].Text)
			}
		} else {
			if len(ops4) == 0 {
				t.Fatal("allowWrites=true (4): expected write ops")
			}
			seenSaveEntry := false
			for _, item := range ops4 {
				m := item.(map[string]any)
				if m["householdAccess"] != "write" || m["permitted"] != true {
					t.Fatalf("allowWrites=true (4): unexpected op %+v", m)
				}
				if m["name"] == "save-entry" {
					seenSaveEntry = true
				}
			}
			if !seenSaveEntry {
				t.Fatal("allowWrites=true (4): expected save-entry")
			}
		}

		// (5) access:"write", includeWriteOps:true
		call5, obj5 := decodeCallToolResult(t, resps[6])
		if call5.IsError {
			t.Fatalf("allowWrites=%v (5) failed: %+v", allowWrites, obj5)
		}
		ops5 := obj5["operations"].([]any)
		if len(ops5) == 0 {
			t.Fatalf("allowWrites=%v (5): expected write ops", allowWrites)
		}
		sawStageProposal := false
		for _, item := range ops5 {
			m := item.(map[string]any)
			if m["householdAccess"] != "write" {
				t.Fatalf("(5) unexpected householdAccess %v on %v", m["householdAccess"], m["name"])
			}
			wantPermitted := allowWrites || m["name"] == mcpStageProposalOperation
			if m["permitted"] != wantPermitted {
				t.Fatalf("(5) allowWrites=%v: expected permitted=%v on %v, got %v", allowWrites, wantPermitted, m["name"], m["permitted"])
			}
			if m["name"] == mcpStageProposalOperation {
				sawStageProposal = true
			}
		}
		if !sawStageProposal {
			t.Fatalf("(5) allowWrites=%v: expected %s in access=write includeWriteOps=true", allowWrites, mcpStageProposalOperation)
		}

		// (6) access:"write", includeWriteOps:false
		call6, obj6 := decodeCallToolResult(t, resps[7])
		if call6.IsError {
			t.Fatalf("allowWrites=%v (6) failed: %+v", allowWrites, obj6)
		}
		ops6 := obj6["operations"].([]any)
		if obj6["count"] != float64(0) || len(ops6) != 0 {
			t.Fatalf("allowWrites=%v (6): expected count=0 and empty ops, got count=%v len=%d", allowWrites, obj6["count"], len(ops6))
		}

		// (7) domain:"bank", access:"read", search:"transfer", excludeDeprecated:true
		call7, obj7 := decodeCallToolResult(t, resps[8])
		if call7.IsError {
			t.Fatalf("allowWrites=%v (7) failed: %+v", allowWrites, obj7)
		}
		ops7 := obj7["operations"].([]any)
		seenListTransfers := false
		for _, item := range ops7 {
			m := item.(map[string]any)
			if m["domain"] != "bank" || m["householdAccess"] != "read" {
				t.Fatalf("(7) unexpected op %+v", m)
			}
			if _, hasDep := m["deprecatedFor"]; hasDep {
				t.Fatalf("(7) unexpected deprecated op %v", m["name"])
			}
			if m["name"] == "list-bank-transfers" {
				seenListTransfers = true
			}
			if m["name"] == "bank-transfers" {
				t.Fatal("(7) deprecated alias bank-transfers must be omitted")
			}
		}
		if !seenListTransfers {
			t.Fatal("(7) expected list-bank-transfers")
		}

		// (8) domain:"quotes", access:"none" -> count:0, JSON [] (not null)
		call8, obj8 := decodeCallToolResult(t, resps[9])
		if call8.IsError {
			t.Fatalf("allowWrites=%v (8) failed: %+v", allowWrites, obj8)
		}
		ops8 := obj8["operations"].([]any)
		if obj8["count"] != float64(0) || len(ops8) != 0 {
			t.Fatalf("allowWrites=%v (8): expected count=0 and empty ops, got count=%v len=%d", allowWrites, obj8["count"], len(ops8))
		}
		if !strings.Contains(call8.Content[0].Text, `"operations":[]`) {
			t.Fatalf("allowWrites=%v (8): expected JSON [] (not null), got %s", allowWrites, call8.Content[0].Text)
		}

		// Default parity: {} vs {"access":"","excludeDeprecated":false}
		callEmpty, _ := decodeCallToolResult(t, resps[10])
		callDefault, _ := decodeCallToolResult(t, resps[11])
		if callEmpty.Content[0].Text != callDefault.Content[0].Text {
			t.Fatalf("allowWrites=%v: access:\"\", excludeDeprecated:false should match unfiltered catalog", allowWrites)
		}
	}
}

func TestMCPCatalogInvalidAccessAndDBIsolation(t *testing.T) {
	// AC-7: Fail-closed validation for invalid access/excludeDeprecated and zero DB creation.
	dbPath := filepath.Join(t.TempDir(), "should-not-exist.sqlite")
	resps := runMCPSession(t, []string{"--db", dbPath, "mcp"},
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"planfi_ops_catalog","arguments":{"access":"bogus"}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"planfi_ops_catalog","arguments":{"access":"READ"}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"planfi_ops_catalog","arguments":{"access":" read"}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"planfi_ops_catalog","arguments":{"excludeDeprecated":"true"}}}`,
		`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"planfi_ops_catalog","arguments":{"access":"read","excludeDeprecated":true}}}`,
	)
	if len(resps) != 6 {
		t.Fatalf("got %d responses, want 6", len(resps))
	}

	for _, idx := range []int{1, 2, 3} {
		callRes, obj := decodeCallToolResult(t, resps[idx])
		if !callRes.IsError || obj["code"] != "invalid_input" {
			t.Fatalf("resp[%d]: expected isError=true invalid_input, got isError=%v obj=%+v", idx, callRes.IsError, obj)
		}
		msg, _ := obj["message"].(string)
		if !strings.Contains(msg, "unknown access") || !strings.Contains(msg, "none, read, write, action-dependent") {
			t.Fatalf("resp[%d]: unexpected error message %q", idx, msg)
		}
	}

	badBoolCall, badBoolObj := decodeCallToolResult(t, resps[4])
	if !badBoolCall.IsError || badBoolObj["code"] != "invalid_input" {
		t.Fatalf("non-boolean excludeDeprecated: expected invalid_input, got isError=%v obj=%+v", badBoolCall.IsError, badBoolObj)
	}

	validCall, validObj := decodeCallToolResult(t, resps[5])
	if validCall.IsError || len(validObj["operations"].([]any)) == 0 {
		t.Fatalf("valid filtered catalog failed: isError=%v obj=%+v", validCall.IsError, validObj)
	}

	if _, err := os.Stat(dbPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("planfi_ops_catalog must not create household database %q (stat err=%v)", dbPath, err)
	}
}

func TestMCPOpsSampleHappyPathsAndCatalogParity(t *testing.T) {
	t.Setenv("PLANFI_DB", "")

	for _, allowWrites := range []bool{false, true} {
		args := []string{"mcp"}
		if allowWrites {
			args = append(args, "--allow-writes")
		}

		frames := []string{
			`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`,
			`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		}
		for i, op := range operationDefinitions {
			frame, err := json.Marshal(map[string]any{
				"jsonrpc": "2.0",
				"id":      i + 2,
				"method":  "tools/call",
				"params": map[string]any{
					"name":      "planfi_ops_sample",
					"arguments": map[string]any{"name": op.Name},
				},
			})
			if err != nil {
				t.Fatalf("marshal sample frame for %q: %v", op.Name, err)
			}
			frames = append(frames, string(frame))
		}

		resps := runMCPSession(t, args, frames...)
		if len(resps) != len(operationDefinitions)+1 {
			t.Fatalf("allowWrites=%v: got %d responses, want %d", allowWrites, len(resps), len(operationDefinitions)+1)
		}

		samplesByOp := make(map[string]any, len(operationDefinitions))
		for i, op := range operationDefinitions {
			callRes, obj := decodeCallToolResult(t, resps[i+1])
			if callRes.IsError {
				t.Fatalf("allowWrites=%v planfi_ops_sample(%q) returned error: %+v", allowWrites, op.Name, obj)
			}
			if obj["name"] != op.Name || obj["domain"] != op.Domain || obj["householdAccess"] != op.HouseholdAccess {
				t.Fatalf("planfi_ops_sample(%q) metadata mismatch: %+v", op.Name, obj)
			}
			wantPermitted := mcpOperationPermittedInCatalog(op.Name, op.HouseholdAccess, allowWrites, false, false)
			if obj["permitted"] != wantPermitted {
				t.Fatalf("allowWrites=%v planfi_ops_sample(%q) permitted=%v, want %v", allowWrites, op.Name, obj["permitted"], wantPermitted)
			}
			wantSampleRaw, err := exampleRequest(op.Name)
			if err != nil {
				t.Fatalf("exampleRequest(%q): %v", op.Name, err)
			}
			var wantSample any
			if err := json.Unmarshal(wantSampleRaw, &wantSample); err != nil {
				t.Fatalf("unmarshal expected sample for %q: %v", op.Name, err)
			}
			if !reflect.DeepEqual(obj["sample"], wantSample) {
				t.Fatalf("planfi_ops_sample(%q) sample mismatch:\ngot:  %#v\nwant: %#v", op.Name, obj["sample"], wantSample)
			}
			samplesByOp[op.Name] = obj["sample"]

			switch op.Name {
			case "save-entry":
				if obj["householdAccess"] != "write" || obj["permitted"] != allowWrites {
					t.Fatalf("save-entry sample metadata = %+v, want write & permitted=%v", obj, allowWrites)
				}
			case "stage-change-proposal":
				if obj["householdAccess"] != "write" || obj["permitted"] != true {
					t.Fatalf("stage-change-proposal sample metadata = %+v, want write & permitted=true", obj)
				}
			case "budget-records":
				if obj["deprecatedFor"] != "list-budget-records" {
					t.Fatalf("budget-records deprecatedFor = %v, want list-budget-records", obj["deprecatedFor"])
				}
			case "household-state":
				m, ok := obj["sample"].(map[string]any)
				if !ok || len(m) != 0 {
					t.Fatalf("household-state sample = %#v, want empty object {}", obj["sample"])
				}
			}
		}

		if !reflect.DeepEqual(samplesByOp["budget-records"], samplesByOp["list-budget-records"]) {
			t.Fatalf("budget-records sample did not match list-budget-records")
		}

		// Round-trip: pass planfi_ops_sample("forecast").sample directly into planfi_run_op("forecast").
		runFrame, err := json.Marshal(map[string]any{
			"jsonrpc": "2.0",
			"id":      2,
			"method":  "tools/call",
			"params": map[string]any{
				"name": "planfi_run_op",
				"arguments": map[string]any{
					"operation": "forecast",
					"request":   samplesByOp["forecast"],
				},
			},
		})
		if err != nil {
			t.Fatalf("marshal forecast run frame: %v", err)
		}
		runResps := runMCPSession(t, args,
			`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`,
			`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
			string(runFrame),
		)
		runCall, runObj := decodeCallToolResult(t, runResps[1])
		if runCall.IsError {
			t.Fatalf("planfi_run_op(forecast) with sample failed: %+v", runObj)
		}
		rows, ok := runObj["result"].([]any)
		if !ok || len(rows) != 13 {
			t.Fatalf("forecast rows = %d, want 13", len(rows))
		}
		row0, _ := rows[0].(map[string]any)
		row12, _ := rows[12].(map[string]any)
		nw0, _ := row0["netWorth"].(map[string]any)
		nw12, _ := row12["netWorth"].(map[string]any)
		if nw0["amount"] != "30000.00" || nw12["amount"] != "36187.26" {
			t.Fatalf("unexpected forecast totals: month0=%+v month12=%+v", row0["netWorth"], row12["netWorth"])
		}
	}
}

func TestMCPOpsSampleInvalidInputs(t *testing.T) {
	t.Setenv("PLANFI_DB", "")

	resps := runMCPSession(t, []string{"mcp"},
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"planfi_ops_sample","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"planfi_ops_sample","arguments":{"name":""}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"planfi_ops_sample","arguments":{"name":"   "}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"planfi_ops_sample","arguments":{"name":"no-such-op"}}}`,
		`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"planfi_ops_sample","arguments":{"name":"emergency-fund"}}}`,
		`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"planfi_ops_sample","arguments":{"name":"forecast","extra":true}}}`,
		`{"jsonrpc":"2.0","id":8,"method":"tools/call","params":{"name":"planfi_ops_sample","arguments":{"name":123}}}`,
		`{"jsonrpc":"2.0","id":9,"method":"tools/call","params":{"name":"planfi_ops_sample","arguments":{"name":"forecast"}}}`,
	)
	if len(resps) != 9 {
		t.Fatalf("got %d responses, want 9", len(resps))
	}

	for idx := 1; idx <= 7; idx++ {
		callRes, obj := decodeCallToolResult(t, resps[idx])
		if !callRes.IsError || obj["code"] != "invalid_input" {
			t.Fatalf("case %d: got isError=%v obj=%+v, want isError=true code=invalid_input", idx, callRes.IsError, obj)
		}
	}

	// Unknown operation and calculator calls include operation and preserve unknownOperation guidance.
	_, unknownObj := decodeCallToolResult(t, resps[4])
	if unknownObj["operation"] != "no-such-op" || !strings.Contains(unknownObj["message"].(string), "unknown operation") {
		t.Fatalf("unexpected unknown-op error detail: %+v", unknownObj)
	}
	_, calcObj := decodeCallToolResult(t, resps[5])
	if calcObj["operation"] != "emergency-fund" || !strings.Contains(calcObj["message"].(string), "calculate") {
		t.Fatalf("unexpected calculator error detail: %+v", calcObj)
	}

	// Subsequent valid call in same session succeeds.
	okCall, okObj := decodeCallToolResult(t, resps[8])
	if okCall.IsError || okObj["name"] != "forecast" {
		t.Fatalf("subsequent valid planfi_ops_sample failed: isError=%v obj=%+v", okCall.IsError, okObj)
	}
}

func TestMCPGuideIndexAndRead(t *testing.T) {
	t.Setenv("PLANFI_DB", "")

	resps := runMCPSession(t, []string{"mcp"},
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"planfi_guide","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"planfi_guide","arguments":{"topic":""}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"planfi_guide","arguments":{"example":true}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"planfi_guide","arguments":{"topic":"start"}}}`,
		`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"planfi_guide","arguments":{"topic":"operations"}}}`,
		`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"planfi_guide","arguments":{"topic":"dated-household","example":true}}}`,
	)
	if len(resps) != 7 {
		t.Fatalf("got %d responses, want 7", len(resps))
	}

	for _, idx := range []int{1, 2} {
		callRes, obj := decodeCallToolResult(t, resps[idx])
		if callRes.IsError {
			t.Fatalf("guide index case %d failed: %+v", idx, obj)
		}
		if obj["kind"] != "guide" {
			t.Fatalf("guide index case %d kind = %v, want guide", idx, obj["kind"])
		}
		guides := obj["guides"].([]any)
		if int(obj["count"].(float64)) != len(guides) || len(guides) < 44 {
			t.Fatalf("guide index case %d count=%v len=%d, want >= 44", idx, obj["count"], len(guides))
		}
		first := guides[0].(map[string]any)
		if first["topic"] != "start" || first["title"] != "Your first session" {
			t.Fatalf("guide index case %d first entry = %+v", idx, first)
		}
		sawOperations := false
		for _, g := range guides {
			if g.(map[string]any)["topic"] == "operations" {
				sawOperations = true
			}
		}
		if !sawOperations {
			t.Fatalf("guide index case %d missing operations topic", idx)
		}
	}

	exCall, exObj := decodeCallToolResult(t, resps[3])
	if exCall.IsError || exObj["kind"] != "example" {
		t.Fatalf("example index failed: isError=%v obj=%+v", exCall.IsError, exObj)
	}
	exGuides := exObj["guides"].([]any)
	if int(exObj["count"].(float64)) != len(exGuides) || len(exGuides) < 55 {
		t.Fatalf("example index count=%v len=%d, want >= 55", exObj["count"], len(exGuides))
	}
	sawDated := false
	for _, g := range exGuides {
		if g.(map[string]any)["topic"] == "dated-household" {
			sawDated = true
		}
	}
	if !sawDated {
		t.Fatal("example index missing dated-household")
	}

	docCases := []struct {
		respIdx int
		topic   string
		example bool
	}{
		{respIdx: 4, topic: "start", example: false},
		{respIdx: 5, topic: "operations", example: false},
		{respIdx: 6, topic: "dated-household", example: true},
	}
	for _, tc := range docCases {
		callRes, obj := decodeCallToolResult(t, resps[tc.respIdx])
		if callRes.IsError {
			t.Fatalf("planfi_guide(%q, %v) failed: %+v", tc.topic, tc.example, obj)
		}
		wantDoc, err := docs.Read(tc.topic, tc.example)
		if err != nil {
			t.Fatalf("docs.Read(%q, %v): %v", tc.topic, tc.example, err)
		}
		if obj["kind"] != wantDoc.Kind || obj["topic"] != wantDoc.Topic || obj["title"] != wantDoc.Title || obj["markdown"] != wantDoc.Markdown {
			t.Fatalf("planfi_guide(%q, %v) mismatch with docs.Read", tc.topic, tc.example)
		}
	}
}

func TestMCPGuideInvalidInputsAndDBIsolation(t *testing.T) {
	missingDB := filepath.Join(t.TempDir(), "never-created.sqlite")

	resps := runMCPSession(t, []string{"--db", missingDB, "mcp"},
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"planfi_guide","arguments":{"topic":"no-such-guide"}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"planfi_guide","arguments":{"topic":"README"}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"planfi_guide","arguments":{"topic":"operations","example":true}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"planfi_guide","arguments":{"topic":"dated-household"}}}`,
		`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"planfi_guide","arguments":{"topic":"operations.md"}}}`,
		`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"planfi_guide","arguments":{"topic":"../AGENTS"}}}`,
		`{"jsonrpc":"2.0","id":8,"method":"tools/call","params":{"name":"planfi_guide","arguments":{"topic":"walkthroughs/dated-household"}}}`,
		`{"jsonrpc":"2.0","id":9,"method":"tools/call","params":{"name":"planfi_guide","arguments":{"topic":"   "}}}`,
		`{"jsonrpc":"2.0","id":10,"method":"tools/call","params":{"name":"planfi_guide","arguments":{"example":"yes"}}}`,
		`{"jsonrpc":"2.0","id":11,"method":"tools/call","params":{"name":"planfi_guide","arguments":{"topic":"start","extra":true}}}`,
		`{"jsonrpc":"2.0","id":12,"method":"tools/call","params":{"name":"planfi_ops_sample","arguments":{"name":"replay-forecast"}}}`,
		`{"jsonrpc":"2.0","id":13,"method":"tools/call","params":{"name":"planfi_guide","arguments":{"topic":"start"}}}`,
	)
	if len(resps) != 13 {
		t.Fatalf("got %d responses, want 13", len(resps))
	}

	for idx := 1; idx <= 10; idx++ {
		callRes, obj := decodeCallToolResult(t, resps[idx])
		if !callRes.IsError || obj["code"] != "invalid_input" {
			t.Fatalf("invalid guide case %d: got isError=%v obj=%+v, want isError=true code=invalid_input", idx, callRes.IsError, obj)
		}
	}

	replayCall, replayObj := decodeCallToolResult(t, resps[11])
	if replayCall.IsError || replayObj["name"] != "replay-forecast" {
		t.Fatalf("planfi_ops_sample(replay-forecast) failed: isError=%v obj=%+v", replayCall.IsError, replayObj)
	}
	startCall, startObj := decodeCallToolResult(t, resps[12])
	if startCall.IsError || startObj["topic"] != "start" {
		t.Fatalf("planfi_guide(start) failed: isError=%v obj=%+v", startCall.IsError, startObj)
	}

	if _, err := os.Stat(missingDB); !os.IsNotExist(err) {
		t.Fatalf("expected %s not to exist after static MCP discovery calls, stat err=%v", missingDB, err)
	}
}

func TestMCPOwnershipDiscoveryAndWriteControls(t *testing.T) {
	requireSQLite(t)
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "mcp-ownership.sqlite")

	// Seed a synthetic household with Alex, Ren, Elm Trust, Elm Trust instrument,
	// property:home, and a pending ownership edge.
	h, err := planning.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	for _, ent := range []planning.HouseholdEntity{
		{ID: "alex", Kind: planning.HouseholdEntityPerson, DisplayName: "Alex Rivera"},
		{ID: "ren", Kind: planning.HouseholdEntityPerson, DisplayName: "Ren Rivera"},
		{ID: "jo", Kind: planning.HouseholdEntityPerson, DisplayName: "Jo Rivera"},
		{ID: "elm", Kind: planning.HouseholdEntityTrust, DisplayName: "Elm Family Revocable Trust"},
	} {
		if _, err := h.SaveHouseholdEntity(ctx, planning.SaveHouseholdEntityRequest{Payload: ent, EffectiveAt: "2026-06-01"}); err != nil {
			t.Fatalf("seed entity %s: %v", ent.ID, err)
		}
	}
	if _, err := h.SaveEstateInstrument(ctx, planning.SaveEstateInstrumentRequest{
		EffectiveAt: "2026-06-01",
		Payload: planning.EstateInstrument{
			ID:          "elm-trust",
			Kind:        planning.EstateInstrumentRevocableTrust,
			SubjectRefs: []planning.AssetRef{"entity:elm"},
			Appointments: []planning.EstateAppointment{
				{Role: planning.EstateRoleGrantor, EntityRef: "entity:alex", Priority: 1},
				{Role: planning.EstateRoleTrustee, EntityRef: "entity:alex", Priority: 1},
			},
		},
	}); err != nil {
		t.Fatalf("seed instrument: %v", err)
	}
	if _, err := h.SaveRealEstateProperty(ctx, planning.SaveRealEstatePropertyRequest{
		Property: planning.RealEstateProperty{
			ID:                        "home",
			Name:                      "Elm Street Home",
			Kind:                      "primary_residence",
			Owner:                     "Alex & Ren",
			PurchaseDate:              "2020-05-01",
			PurchasePrice:             planning.USDFromCents(550000_00),
			PrimaryResidenceStartDate: "2020-05-01",
			PrimaryResidenceEndDate:   "2026-06-01",
		},
	}); err != nil {
		t.Fatalf("seed property: %v", err)
	}
	if _, err := h.SaveOwnershipEdge(ctx, planning.SaveOwnershipEdgeRequest{
		EffectiveAt: "2026-06-01",
		Payload: planning.OwnershipEdge{
			AssetRef:         "property:home",
			CurrentTitling:   planning.OwnershipTitle{Kind: planning.OwnershipTitleJoint, HolderRefs: []planning.AssetRef{"entity:alex", "entity:ren"}},
			TargetTitling:    planning.OwnershipTitle{Kind: planning.OwnershipTitleTrust, HolderRefs: []planning.AssetRef{"entity:elm"}},
			FundingStatus:    planning.OwnershipFundingPending,
			Owners:           []planning.OwnershipShare{{EntityRef: "entity:alex", Bps: 5000}, {EntityRef: "entity:ren", Bps: 5000}},
			Beneficiaries:    planning.BeneficiaryDesignations{Applicability: planning.BeneficiaryApplicabilityNotApplicable},
			TransferEvidence: planning.TransferEvidenceSurvivorship,
			VerifiedAsOf:     "2026-06-01",
		},
	}); err != nil {
		t.Fatalf("seed edge: %v", err)
	}
	initialState, err := h.StateSummary(ctx)
	if err != nil {
		t.Fatalf("initial state summary: %v", err)
	}
	if err := h.Close(); err != nil {
		t.Fatalf("close db: %v", err)
	}
	initialBytes, err := os.ReadFile(dbPath)
	if err != nil {
		t.Fatalf("read initial db bytes: %v", err)
	}

	// 1. Read-only MCP session (default, without --allow-writes):
	//    - Discovery (catalog/schema/sample) exposes ownership domain accurately.
	//    - All 7 read ops succeed.
	//    - All 6 write ops fail closed with write_not_permitted and create zero revisions.
	roResps := runMCPSession(t, []string{"--db", dbPath, "mcp"},
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"planfi_ops_catalog","arguments":{"domain":"ownership"}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"planfi_ops_catalog","arguments":{"domain":"ownership","includeWriteOps":true}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"planfi_ops_schema","arguments":{"operation":"audit-ownership","includeExample":true}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"planfi_ops_sample","arguments":{"name":"save-ownership-edge"}}}`,
		`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"list-household-entities"}}}`,
		`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"get-household-entity","request":{"id":"alex"}}}}`,
		`{"jsonrpc":"2.0","id":8,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"list-estate-instruments"}}}`,
		`{"jsonrpc":"2.0","id":9,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"get-estate-instrument","request":{"id":"elm-trust"}}}}`,
		`{"jsonrpc":"2.0","id":10,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"list-ownership-edges"}}}`,
		`{"jsonrpc":"2.0","id":11,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"get-ownership-edge","request":{"assetRef":"property:home"}}}}`,
		`{"jsonrpc":"2.0","id":12,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"audit-ownership"}}}`,
		`{"jsonrpc":"2.0","id":13,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"save-household-entity","request":{"effectiveAt":"2026-06-02","payload":{"id":"sam","kind":"person","displayName":"Sam"}}}}}`,
		`{"jsonrpc":"2.0","id":14,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"archive-household-entity","request":{"id":"jo","effectiveAt":"2026-06-02","expectedRevision":"1"}}}}`,
		`{"jsonrpc":"2.0","id":15,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"save-estate-instrument","request":{"effectiveAt":"2026-06-02","payload":{"id":"poa-1","kind":"fin_poa","subjectRefs":["entity:alex"],"appointments":[]}}}}}`,
		`{"jsonrpc":"2.0","id":16,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"archive-estate-instrument","request":{"id":"elm-trust","effectiveAt":"2026-06-02","expectedRevision":"1"}}}}`,
		`{"jsonrpc":"2.0","id":17,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"save-ownership-edge","request":{"effectiveAt":"2026-06-02","payload":{"assetRef":"policy:p1","currentTitling":{"kind":"individual","holderRefs":["entity:alex"]},"targetTitling":{"kind":"individual","holderRefs":["entity:alex"]},"fundingStatus":"intentionally_outside","owners":[{"entityRef":"entity:alex","bps":10000}]}}}}}`,
		`{"jsonrpc":"2.0","id":18,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"archive-ownership-edge","request":{"assetRef":"property:home","effectiveAt":"2026-06-02","expectedRevision":"1"}}}}`,
	)
	if len(roResps) != 18 {
		t.Fatalf("read-only session got %d responses, want 18", len(roResps))
	}

	// Catalog read-only default: 7 read ops; with includeWriteOps: 13 ops.
	roCatRes, roCat := decodeCallToolResult(t, roResps[1])
	if roCatRes.IsError || roCat["count"] != float64(7) {
		t.Fatalf("read-only ownership catalog = isError:%v %+v, want count=7", roCatRes.IsError, roCat)
	}
	allCatRes, allCat := decodeCallToolResult(t, roResps[2])
	if allCatRes.IsError || allCat["count"] != float64(13) {
		t.Fatalf("includeWriteOps ownership catalog = isError:%v %+v, want count=13", allCatRes.IsError, allCat)
	}
	for _, rawOp := range allCat["operations"].([]any) {
		op := rawOp.(map[string]any)
		wantPermitted := op["householdAccess"] == "read"
		if op["permitted"] != wantPermitted {
			t.Fatalf("op %v permitted=%v, want %v", op["name"], op["permitted"], wantPermitted)
		}
	}

	schemaRes, schemaObj := decodeCallToolResult(t, roResps[3])
	if schemaRes.IsError || schemaObj["name"] != "audit-ownership" || schemaObj["permitted"] != true {
		t.Fatalf("planfi_ops_schema(audit-ownership) = isError:%v %+v", schemaRes.IsError, schemaObj)
	}
	sampleRes, sampleObj := decodeCallToolResult(t, roResps[4])
	if sampleRes.IsError || sampleObj["name"] != "save-ownership-edge" || sampleObj["permitted"] != false {
		t.Fatalf("planfi_ops_sample(save-ownership-edge) = isError:%v %+v", sampleRes.IsError, sampleObj)
	}

	// All 7 read ops succeed (indices 5..11).
	for idx := 5; idx <= 11; idx++ {
		callRes, obj := decodeCallToolResult(t, roResps[idx])
		if callRes.IsError {
			t.Fatalf("read op response[%d] failed: %+v", idx, obj)
		}
	}
	_, auditObj := decodeCallToolResult(t, roResps[11])
	auditResult := auditObj["result"].(map[string]any)
	if auditResult["complete"] != true || auditResult["assetsReviewed"] != float64(1) {
		t.Fatalf("MCP audit-ownership result = %+v", auditResult)
	}

	// All 6 write ops fail closed with write_not_permitted (indices 12..17).
	for idx := 12; idx <= 17; idx++ {
		callRes, obj := decodeCallToolResult(t, roResps[idx])
		if !callRes.IsError || obj["code"] != "write_not_permitted" {
			t.Fatalf("write op response[%d] = isError:%v %+v, want write_not_permitted", idx, callRes.IsError, obj)
		}
	}

	// Verify DB bytes and state digest are completely unchanged after read-only session.
	afterROBytes, err := os.ReadFile(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(initialBytes, afterROBytes) {
		t.Fatal("read-only MCP ownership session modified SQLite file bytes")
	}

	// 2. Write-enabled MCP session (--allow-writes):
	//    - Valid write succeeds (replace home edge pending -> funded).
	//    - Rejected invalid mutations (9999 bps, stale expectedRevision, duplicate entity)
	//      return structured errors with JSON Pointers and create ZERO revisions.
	rwResps := runMCPSession(t, []string{"--db", dbPath, "mcp", "--allow-writes"},
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"planfi_ops_catalog","arguments":{"domain":"ownership"}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"save-ownership-edge","request":{"effectiveAt":"2026-06-02","expectedRevision":"1","payload":{"assetRef":"property:home","currentTitling":{"kind":"trust","holderRefs":["entity:elm"]},"targetTitling":{"kind":"trust","holderRefs":["entity:elm"]},"fundingStatus":"funded","owners":[{"entityRef":"entity:elm","bps":10000}],"beneficiaries":{"applicability":"not_applicable"},"transferEvidence":"none","verifiedAsOf":"2026-06-02"}}}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"audit-ownership"}}}`,
	)
	if len(rwResps) != 4 {
		t.Fatalf("write session got %d responses, want 4", len(rwResps))
	}
	rwCatRes, rwCat := decodeCallToolResult(t, rwResps[1])
	if rwCatRes.IsError || rwCat["count"] != float64(13) {
		t.Fatalf("write-enabled ownership catalog = isError:%v %+v, want count=13", rwCatRes.IsError, rwCat)
	}
	saveRes, saveObj := decodeCallToolResult(t, rwResps[2])
	if saveRes.IsError {
		t.Fatalf("MCP save-ownership-edge failed: %+v", saveObj)
	}
	if saveObj["result"].(map[string]any)["revision"] != "2" {
		t.Fatalf("expected revision 2 after deed update, got %+v", saveObj)
	}
	postAuditRes, postAuditObj := decodeCallToolResult(t, rwResps[3])
	if postAuditRes.IsError {
		t.Fatalf("post-update audit-ownership failed: %+v", postAuditObj)
	}
	if len(postAuditObj["result"].(map[string]any)["findings"].([]any)) != 0 {
		t.Fatalf("expected 0 findings after funding trust, got %+v", postAuditObj)
	}

	// Capture state after valid write, then attempt invalid mutations and verify zero revisions created.
	hCheck, err := planning.Open(ctx, dbPath)
	if err != nil {
		t.Fatal(err)
	}
	stateBeforeInvalid, err := hCheck.StateSummary(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if stateBeforeInvalid.Digest == initialState.Digest {
		t.Fatal("expected state digest to advance after valid write")
	}
	if err := hCheck.Close(); err != nil {
		t.Fatal(err)
	}

	errResps := runMCPSession(t, []string{"--db", dbPath, "mcp", "--allow-writes"},
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"save-ownership-edge","request":{"effectiveAt":"2026-06-03","payload":{"assetRef":"policy:bad","currentTitling":{"kind":"individual","holderRefs":["entity:alex"]},"targetTitling":{"kind":"individual","holderRefs":["entity:alex"]},"fundingStatus":"intentionally_outside","owners":[{"entityRef":"entity:alex","bps":9999}]}}}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"save-ownership-edge","request":{"effectiveAt":"2026-06-03","expectedRevision":"1","payload":{"assetRef":"property:home","currentTitling":{"kind":"trust","holderRefs":["entity:elm"]},"targetTitling":{"kind":"trust","holderRefs":["entity:elm"]},"fundingStatus":"funded","owners":[{"entityRef":"entity:elm","bps":10000}]}}}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"save-household-entity","request":{"effectiveAt":"2026-06-03","payload":{"id":"alex","kind":"person","displayName":"Dup Alex"}}}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"archive-household-entity","request":{"id":"alex","effectiveAt":"2026-06-03","expectedRevision":"1"}}}}`,
	)
	if len(errResps) != 5 {
		t.Fatalf("error session got %d responses, want 5", len(errResps))
	}
	wantErrs := []struct {
		idx     int
		code    string
		pointer string
	}{
		{1, "invalid_input", "/payload/owners"},
		{2, "revision_conflict", ""},
		{3, "already_exists", ""},
		{4, "invalid_input", "/id"},
	}
	for _, tc := range wantErrs {
		callRes, obj := decodeCallToolResult(t, errResps[tc.idx])
		if !callRes.IsError || obj["code"] != tc.code {
			t.Fatalf("invalid mutation[%d] = isError:%v %+v, want code=%s", tc.idx, callRes.IsError, obj, tc.code)
		}
		if tc.pointer != "" && obj["pointer"] != tc.pointer {
			t.Fatalf("invalid mutation[%d] pointer = %v, want %s", tc.idx, obj["pointer"], tc.pointer)
		}
	}

	hAfter, err := planning.Open(ctx, dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer hAfter.Close()
	stateAfterInvalid, err := hAfter.StateSummary(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if stateAfterInvalid.Digest != stateBeforeInvalid.Digest {
		t.Fatalf("rejected MCP mutations changed HouseholdState digest: before=%s after=%s", stateBeforeInvalid.Digest, stateAfterInvalid.Digest)
	}
	// Verify history contains exactly 2 revisions for property:home (no revision 3 from rejected writes).
	edgeEnv, err := hAfter.GetOwnershipEdge(ctx, "property:home")
	if err != nil {
		t.Fatal(err)
	}
	if edgeEnv.Revision != "2" {
		t.Fatalf("property:home revision = %s after rejected mutations, want 2", edgeEnv.Revision)
	}
}

func TestMCPDocumentsDiscoveryAndWriteControls(t *testing.T) {
	requireSQLite(t)
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "mcp-documents.sqlite")

	sha1 := strings.Repeat("a", 64)
	sha2 := strings.Repeat("b", 64)

	h, err := planning.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	if _, err := h.SaveRealEstateProperty(ctx, planning.SaveRealEstatePropertyRequest{
		Property: planning.RealEstateProperty{
			ID:                        "home",
			Name:                      "Elm Street Home",
			Kind:                      "primary_residence",
			Owner:                     "Alex & Ren",
			PurchaseDate:              "2020-05-01",
			PurchasePrice:             planning.USDFromCents(550000_00),
			PrimaryResidenceStartDate: "2020-05-01",
			PrimaryResidenceEndDate:   "2026-06-01",
		},
	}); err != nil {
		t.Fatalf("seed property: %v", err)
	}
	if _, err := h.SaveHouseholdEntity(ctx, planning.SaveHouseholdEntityRequest{
		EffectiveAt: "2026-06-01",
		Payload:     planning.HouseholdEntity{ID: "alex", Kind: planning.HouseholdEntityPerson, DisplayName: "Alex Rivera"},
	}); err != nil {
		t.Fatalf("seed entity: %v", err)
	}
	if _, err := h.SaveDocumentRef(ctx, planning.SaveDocumentRefRequest{
		EffectiveAt:   "2026-06-01",
		ActorEntityID: "alex",
		Payload: planning.DocumentRef{
			ID:            "home-deed-2026",
			Kind:          planning.DocumentKindDeed,
			Title:         "Elm Street Home Recorded Deed",
			URI:           "file:///demo/home-deed.pdf",
			SHA256:        sha1,
			EffectiveDate: "2026-06-01",
			VerifiedAt:    "2026-06-01T15:00:00Z",
			LinkedRefs:    []planning.AssetRef{"property:home"},
		},
	}); err != nil {
		t.Fatalf("seed doc: %v", err)
	}
	if _, err := h.SaveAdvisorContact(ctx, planning.SaveAdvisorContactRequest{
		EffectiveAt:   "2026-06-01",
		ActorEntityID: "alex",
		SourceDocID:   "home-deed-2026",
		Payload: planning.AdvisorContact{
			ID:         "cpa-pat",
			Role:       planning.AdvisorRoleCPA,
			Name:       "Pat Chen",
			Firm:       "Example Tax Advisory",
			Email:      "pat@example.invalid",
			Phone:      "555-0100",
			LinkedRefs: []planning.AssetRef{"doc:home-deed-2026", "property:home"},
		},
	}); err != nil {
		t.Fatalf("seed advisor: %v", err)
	}
	initialState, err := h.StateSummary(ctx)
	if err != nil {
		t.Fatalf("initial state summary: %v", err)
	}
	if err := h.Close(); err != nil {
		t.Fatalf("close db: %v", err)
	}
	initialBytes, err := os.ReadFile(dbPath)
	if err != nil {
		t.Fatalf("read initial db bytes: %v", err)
	}

	// 1. Default read-only MCP session (without --allow-writes):
	//    - Discovery exposes 6 read ops by default and 10 ops with includeWriteOps:true.
	//    - Discovery/samples omit sensitive private details.
	//    - All 6 read ops succeed; check-documents & audit-log omit URIs and advisor PII.
	//    - All 4 write ops fail closed with write_not_permitted leaving DB bytes identical.
	roResps := runMCPSession(t, []string{"--db", dbPath, "mcp"},
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"planfi_ops_catalog","arguments":{"domain":"documents"}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"planfi_ops_catalog","arguments":{"domain":"documents","includeWriteOps":true}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"planfi_ops_schema","arguments":{"operation":"check-documents","includeExample":true}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"planfi_ops_schema","arguments":{"operation":"audit-log","includeExample":true}}}`,
		`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"planfi_ops_sample","arguments":{"name":"save-document-ref"}}}`,
		`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"planfi_ops_sample","arguments":{"name":"save-advisor-contact"}}}`,
		`{"jsonrpc":"2.0","id":8,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"get-document-ref","request":{"id":"home-deed-2026"}}}}`,
		`{"jsonrpc":"2.0","id":9,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"list-document-refs","request":{"linkedRef":"property:home"}}}}`,
		`{"jsonrpc":"2.0","id":10,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"get-advisor-contact","request":{"id":"cpa-pat"}}}}`,
		`{"jsonrpc":"2.0","id":11,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"list-advisor-contacts","request":{"role":"cpa"}}}}`,
		`{"jsonrpc":"2.0","id":12,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"check-documents","request":{"asOf":"2026-06-15","requirements":[{"kind":"deed","linkedRef":"property:home"}]}}}}`,
		`{"jsonrpc":"2.0","id":13,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"audit-log","request":{"sourceDocId":"home-deed-2026"}}}}`,
		`{"jsonrpc":"2.0","id":14,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"save-document-ref","request":{"effectiveAt":"2026-06-02","payload":{"id":"blocked-doc","kind":"policy_dec","title":"Blocked","uri":"file:///demo/blocked.pdf","sha256":"`+sha2+`","effectiveDate":"2026-06-02","linkedRefs":["policy:home"]}}}}}`,
		`{"jsonrpc":"2.0","id":15,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"archive-document-ref","request":{"id":"home-deed-2026","effectiveAt":"2026-06-02","expectedRevision":"1"}}}}`,
		`{"jsonrpc":"2.0","id":16,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"save-advisor-contact","request":{"effectiveAt":"2026-06-02","payload":{"id":"blocked-adv","role":"insurance","name":"Blocked","linkedRefs":[]}}}}}`,
		`{"jsonrpc":"2.0","id":17,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"archive-advisor-contact","request":{"id":"cpa-pat","effectiveAt":"2026-06-02","expectedRevision":"1"}}}}`,
	)
	if len(roResps) != 17 {
		t.Fatalf("read-only session got %d responses, want 17", len(roResps))
	}

	roCatRes, roCat := decodeCallToolResult(t, roResps[1])
	if roCatRes.IsError || roCat["count"] != float64(6) {
		t.Fatalf("read-only documents catalog = isError:%v %+v, want count=6", roCatRes.IsError, roCat)
	}
	allCatRes, allCat := decodeCallToolResult(t, roResps[2])
	if allCatRes.IsError || allCat["count"] != float64(10) {
		t.Fatalf("includeWriteOps documents catalog = isError:%v %+v, want count=10", allCatRes.IsError, allCat)
	}
	for _, rawOp := range allCat["operations"].([]any) {
		op := rawOp.(map[string]any)
		wantPermitted := op["householdAccess"] == "read"
		if op["permitted"] != wantPermitted {
			t.Fatalf("op %v permitted=%v, want %v", op["name"], op["permitted"], wantPermitted)
		}
	}

	// Verify discovery responses (indices 3..6) succeed and omit sensitive private details.
	for idx := 3; idx <= 6; idx++ {
		res, obj := decodeCallToolResult(t, roResps[idx])
		if res.IsError {
			t.Fatalf("discovery response[%d] failed: %+v", idx, obj)
		}
		text := res.Content[0].Text
		for _, forbidden := range []string{"/Users/", "/home/", `C:\Users\`, "@gmail.com"} {
			if strings.Contains(text, forbidden) {
				t.Fatalf("discovery response[%d] leaked %q: %s", idx, forbidden, text)
			}
		}
	}
	_, sampleDocObj := decodeCallToolResult(t, roResps[5])
	if sampleDocObj["name"] != "save-document-ref" || sampleDocObj["permitted"] != false {
		t.Fatalf("planfi_ops_sample(save-document-ref) = %+v", sampleDocObj)
	}
	_, sampleAdvObj := decodeCallToolResult(t, roResps[6])
	if sampleAdvObj["name"] != "save-advisor-contact" || sampleAdvObj["permitted"] != false {
		t.Fatalf("planfi_ops_sample(save-advisor-contact) = %+v", sampleAdvObj)
	}

	// All 6 read ops succeed (indices 7..12).
	for idx := 7; idx <= 12; idx++ {
		callRes, obj := decodeCallToolResult(t, roResps[idx])
		if callRes.IsError {
			t.Fatalf("read op response[%d] failed: %+v", idx, obj)
		}
	}
	checkCall, checkObj := decodeCallToolResult(t, roResps[11])
	checkResult := checkObj["result"].(map[string]any)
	if checkResult["complete"] != true || checkResult["asOf"] != "2026-06-15" {
		t.Fatalf("MCP check-documents result = %+v", checkResult)
	}
	auditCall, auditObj := decodeCallToolResult(t, roResps[12])
	auditResult := auditObj["result"].(map[string]any)
	if len(auditResult["entries"].([]any)) != 1 || len(auditResult["coveredDomains"].([]any)) != 31 {
		t.Fatalf("MCP audit-log result = %+v", auditResult)
	}
	for _, txt := range []string{checkCall.Content[0].Text, auditCall.Content[0].Text} {
		for _, secret := range []string{"file:///", "pat@example.invalid", "555-0100"} {
			if strings.Contains(txt, secret) {
				t.Fatalf("MCP read-only summary leaked %q: %s", secret, txt)
			}
		}
	}

	// All 4 write ops fail closed with write_not_permitted (indices 13..16).
	for idx := 13; idx <= 16; idx++ {
		callRes, obj := decodeCallToolResult(t, roResps[idx])
		if !callRes.IsError || obj["code"] != "write_not_permitted" {
			t.Fatalf("write op response[%d] = isError:%v %+v, want write_not_permitted", idx, callRes.IsError, obj)
		}
	}

	// Verify DB bytes are byte-for-byte identical after default read-only session.
	afterROBytes, err := os.ReadFile(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(initialBytes, afterROBytes) {
		t.Fatal("read-only MCP documents session modified SQLite file bytes")
	}

	// 2. Write-enabled MCP session (--allow-writes):
	//    - Valid save-document-ref and save-advisor-contact succeed.
	//    - Rejected invalid mutations return structured errors with zero revisions appended.
	rwResps := runMCPSession(t, []string{"--db", dbPath, "mcp", "--allow-writes"},
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"planfi_ops_catalog","arguments":{"domain":"documents"}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"save-document-ref","request":{"effectiveAt":"2026-06-02","actorEntityId":"alex","payload":{"id":"policy-home-2026","kind":"policy_dec","title":"Homeowners Policy Dec","uri":"file:///demo/home-policy.pdf","sha256":"`+sha2+`","effectiveDate":"2026-06-01","expiresOn":"2026-06-30","verifiedAt":"2026-06-02T10:00:00Z","linkedRefs":["policy:home"]}}}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"save-advisor-contact","request":{"effectiveAt":"2026-06-02","actorEntityId":"alex","sourceDocId":"policy-home-2026","payload":{"id":"broker-sam","role":"insurance","name":"Sam Lee","firm":"Example Insurance Brokers","linkedRefs":["doc:policy-home-2026","policy:home"]}}}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"check-documents","request":{"asOf":"2026-06-30","requirements":[{"kind":"policy_dec","linkedRef":"policy:home"},{"kind":"deed","linkedRef":"property:home"}]}}}}`,
	)
	if len(rwResps) != 5 {
		t.Fatalf("write session got %d responses, want 5", len(rwResps))
	}
	rwCatRes, rwCat := decodeCallToolResult(t, rwResps[1])
	if rwCatRes.IsError || rwCat["count"] != float64(10) {
		t.Fatalf("write-enabled documents catalog = isError:%v %+v, want count=10", rwCatRes.IsError, rwCat)
	}
	saveDocRes, saveDocObj := decodeCallToolResult(t, rwResps[2])
	if saveDocRes.IsError || saveDocObj["result"].(map[string]any)["revision"] != "1" {
		t.Fatalf("MCP save-document-ref failed: %+v", saveDocObj)
	}
	saveAdvRes, saveAdvObj := decodeCallToolResult(t, rwResps[3])
	if saveAdvRes.IsError || saveAdvObj["result"].(map[string]any)["revision"] != "1" {
		t.Fatalf("MCP save-advisor-contact failed: %+v", saveAdvObj)
	}
	postCheckRes, postCheckObj := decodeCallToolResult(t, rwResps[4])
	if postCheckRes.IsError || postCheckObj["result"].(map[string]any)["complete"] != true {
		t.Fatalf("post-write check-documents failed: %+v", postCheckObj)
	}

	hCheck, err := planning.Open(ctx, dbPath)
	if err != nil {
		t.Fatal(err)
	}
	stateBeforeInvalid, err := hCheck.StateSummary(ctx)
	if err != nil {
		t.Fatal(err)
	}
	auditBeforeInvalid, err := hCheck.AuditLog(ctx, planning.AuditLogRequest{Limit: 200})
	if err != nil {
		t.Fatal(err)
	}
	if stateBeforeInvalid.Digest == initialState.Digest {
		t.Fatal("expected state digest to advance after valid MCP writes")
	}
	if err := hCheck.Close(); err != nil {
		t.Fatal(err)
	}

	errResps := runMCPSession(t, []string{"--db", dbPath, "mcp", "--allow-writes"},
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"save-document-ref","request":{"effectiveAt":"2026-06-03","payload":{"id":"bad-uri","kind":"deed","title":"Bad","uri":"https://example.invalid/bad.pdf","sha256":"`+sha1+`","effectiveDate":"2026-06-03","linkedRefs":[]}}}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"save-document-ref","request":{"effectiveAt":"2026-06-03","expectedRevision":"9","payload":{"id":"policy-home-2026","kind":"policy_dec","title":"Stale","uri":"file:///demo/home-policy.pdf","sha256":"`+sha2+`","effectiveDate":"2026-06-01","linkedRefs":["policy:home"]}}}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"save-advisor-contact","request":{"effectiveAt":"2026-06-03","payload":{"id":"cpa-pat","role":"cpa","name":"Dup","linkedRefs":[]}}}}}`,
	)
	if len(errResps) != 4 {
		t.Fatalf("error session got %d responses, want 4", len(errResps))
	}
	for _, tc := range []struct {
		idx     int
		code    string
		pointer string
	}{
		{1, "invalid_input", "/payload/uri"},
		{2, "revision_conflict", ""},
		{3, "already_exists", ""},
	} {
		callRes, obj := decodeCallToolResult(t, errResps[tc.idx])
		if !callRes.IsError || obj["code"] != tc.code {
			t.Fatalf("invalid mutation[%d] = isError:%v %+v, want code=%s", tc.idx, callRes.IsError, obj, tc.code)
		}
		if tc.pointer != "" && obj["pointer"] != tc.pointer {
			t.Fatalf("invalid mutation[%d] pointer = %v, want %s", tc.idx, obj["pointer"], tc.pointer)
		}
	}

	hAfter, err := planning.Open(ctx, dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer hAfter.Close()
	stateAfterInvalid, err := hAfter.StateSummary(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if stateAfterInvalid.Digest != stateBeforeInvalid.Digest {
		t.Fatalf("rejected MCP document mutations changed HouseholdState digest: before=%s after=%s", stateBeforeInvalid.Digest, stateAfterInvalid.Digest)
	}
	auditAfterInvalid, err := hAfter.AuditLog(ctx, planning.AuditLogRequest{Limit: 200})
	if err != nil {
		t.Fatal(err)
	}
	if len(auditAfterInvalid.Entries) != len(auditBeforeInvalid.Entries) {
		t.Fatalf("rejected MCP document mutations appended revisions: before=%d after=%d", len(auditBeforeInvalid.Entries), len(auditAfterInvalid.Entries))
	}
}

func TestMCPC3OtherAssetsCardsAndPropertySummaryControls(t *testing.T) {
	requireSQLite(t)
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "mcp-c3.sqlite")

	sha1 := strings.Repeat("a", 64)
	sha2 := strings.Repeat("b", 64)

	h, err := planning.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	if _, err := h.SetOpeningCash(ctx, "2026-01-01", planning.USDFromCents(10000_00), ""); err != nil {
		t.Fatalf("SetOpeningCash: %v", err)
	}
	for _, ent := range []planning.HouseholdEntity{
		{ID: "alex", Kind: planning.HouseholdEntityPerson, DisplayName: "Alex Rivera"},
		{ID: "ren", Kind: planning.HouseholdEntityPerson, DisplayName: "Ren Rivera"},
	} {
		if _, err := h.SaveHouseholdEntity(ctx, planning.SaveHouseholdEntityRequest{
			EffectiveAt: "2026-01-01",
			Payload:     ent,
		}); err != nil {
			t.Fatalf("seed entity %s: %v", ent.ID, err)
		}
	}
	adj := planning.USDFromCents(3250_50)
	if _, err := h.SaveRealEstateProperty(ctx, planning.SaveRealEstatePropertyRequest{
		Property: planning.RealEstateProperty{
			ID:                        "main-home",
			Name:                      "Main Street Home",
			Kind:                      "primary_residence",
			Owner:                     "Alex & Ren",
			PurchaseDate:              "2024-06-01",
			PurchasePrice:             planning.USDFromCents(500000_00),
			ClosingCosts:              planning.USDFromCents(12500_00),
			CapitalImprovements:       planning.USDFromCents(15000_00),
			CostBasisAdjustmentUSD:    &adj,
			PrimaryResidenceStartDate: "2024-06-01",
			PrimaryResidenceEndDate:   "2026-06-15",
		},
	}); err != nil {
		t.Fatalf("seed property: %v", err)
	}
	if _, err := h.SaveDocumentRef(ctx, planning.SaveDocumentRefRequest{
		EffectiveAt: "2026-06-01",
		Payload: planning.DocumentRef{
			ID:            "main-deed",
			Kind:          planning.DocumentKindDeed,
			Title:         "Main Home Recorded Deed",
			URI:           "file:///demo/main-deed.pdf",
			SHA256:        sha1,
			EffectiveDate: "2024-06-01",
			VerifiedAt:    "2026-06-01T12:00:00Z",
			LinkedRefs:    []planning.AssetRef{"property:main-home"},
		},
	}); err != nil {
		t.Fatalf("seed deed: %v", err)
	}
	if _, err := h.SaveDocumentRef(ctx, planning.SaveDocumentRefRequest{
		EffectiveAt: "2026-06-01",
		Payload: planning.DocumentRef{
			ID:            "main-roof",
			Kind:          planning.DocumentKindCapitalImprovement,
			Title:         "Main Home Roof Invoice",
			URI:           "file:///demo/main-roof.pdf",
			SHA256:        sha2,
			EffectiveDate: "2025-05-01",
			VerifiedAt:    "2026-06-01T12:00:00Z",
			LinkedRefs:    []planning.AssetRef{"property:main-home"},
		},
	}); err != nil {
		t.Fatalf("seed improvement doc: %v", err)
	}
	if _, err := h.SaveCard(ctx, planning.SaveCardRequest{
		ID:                       "everyday",
		Name:                     "Everyday Rewards",
		ClosingDay:               25,
		PaymentDay:               18,
		AutopayAccountID:         "joint-checking",
		PrimaryHolderEntityRef:   "entity:alex",
		AuthorizedUserEntityRefs: []string{"entity:ren"},
	}); err != nil {
		t.Fatalf("seed card: %v", err)
	}
	val := planning.USDFromCents(25000_07)
	if _, err := h.SaveOtherAsset(ctx, planning.SaveOtherAssetRequest{
		EffectiveAt: "2026-03-01",
		Payload: planning.OtherAsset{
			ID:           "llc-1",
			Kind:         planning.OtherAssetPrivateBusiness,
			Name:         "Family Holdings LLC",
			ValuationUSD: &val,
			ValuedAsOf:   "2026-03-01",
		},
	}); err != nil {
		t.Fatalf("seed other asset: %v", err)
	}
	initialState, err := h.StateSummary(ctx)
	if err != nil {
		t.Fatalf("initial state summary: %v", err)
	}
	if err := h.Close(); err != nil {
		t.Fatalf("close db: %v", err)
	}
	initialBytes, err := os.ReadFile(dbPath)
	if err != nil {
		t.Fatalf("read initial db bytes: %v", err)
	}

	// 1. Default read-only MCP session (without --allow-writes):
	//    - Read ops get-other-asset, list-other-assets, list-cards, property-summary succeed
	//      with zero DocumentRef.uri leakage.
	//    - Write ops save-other-asset, archive-other-asset, save-entry, save-card,
	//      save-lender-loan, save-real-estate-property are blocked with mcpWriteBlockedMessage
	//      and leave DB bytes and StateSummary identical.
	roResps := runMCPSession(t, []string{"--db", dbPath, "mcp"},
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"get-other-asset","request":{"id":"llc-1"}}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"list-other-assets","request":{"kind":"private_business"}}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"list-cards","request":{}}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"property-summary","request":{"asOf":"2026-06-15","propertyId":"main-home"}}}}`,
		`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"save-other-asset","request":{"effectiveAt":"2026-06-02","payload":{"id":"blocked-boat","kind":"boat","name":"Blocked Boat"}}}}}`,
		`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"archive-other-asset","request":{"id":"llc-1","effectiveAt":"2026-06-02","expectedRevision":"1"}}}}`,
		`{"jsonrpc":"2.0","id":8,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"save-entry","request":{"entry":{"id":"blocked-bill","name":"Blocked Electric","kind":"expense","frequency":"monthly","startDate":"2026-01-01","amount":{"currency":"USD","amount":"149.99"},"obligationMeta":{"linkedPropertyId":"main-home"}}}}}}`,
		`{"jsonrpc":"2.0","id":9,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"save-card","request":{"id":"blocked-card","name":"Blocked","closingDay":20,"paymentDay":15,"autopayAccountId":"joint-checking"}}}}`,
		`{"jsonrpc":"2.0","id":10,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"save-lender-loan","request":{"id":"blocked-mtg","date":"2024-06-01","principal":{"currency":"USD","amount":"400000.00"},"propertyId":"main-home"}}}}`,
		`{"jsonrpc":"2.0","id":11,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"save-real-estate-property","request":{"property":{"id":"blocked-cabin","name":"Blocked Cabin","kind":"primary_residence","owner":"Alex","purchaseDate":"2024-01-01","purchasePrice":{"currency":"USD","amount":"200000.00"},"primaryResidenceStartDate":"2024-01-01","primaryResidenceEndDate":"2026-06-15"}}}}}`,
	)
	if len(roResps) != 11 {
		t.Fatalf("read-only C3 MCP session got %d responses, want 11", len(roResps))
	}

	for idx := 1; idx <= 4; idx++ {
		callRes, obj := decodeCallToolResult(t, roResps[idx])
		if callRes.IsError {
			t.Fatalf("read-only C3 op[%d] failed: %+v", idx, obj)
		}
		if idx == 4 {
			text := callRes.Content[0].Text
			if strings.Contains(text, "file:///") || strings.Contains(text, `"uri"`) {
				t.Fatalf("MCP property-summary leaked raw DocumentRef.uri: %s", text)
			}
		}
	}

	blockedOps := []struct {
		idx int
		op  string
	}{
		{5, "save-other-asset"},
		{6, "archive-other-asset"},
		{7, "save-entry"},
		{8, "save-card"},
		{9, "save-lender-loan"},
		{10, "save-real-estate-property"},
	}
	for _, tc := range blockedOps {
		callRes, obj := decodeCallToolResult(t, roResps[tc.idx])
		if !callRes.IsError || obj["code"] != "write_not_permitted" || obj["operation"] != tc.op || obj["message"] != mcpWriteBlockedMessage {
			t.Fatalf("read-only %s = isError:%v %+v, want write_not_permitted with mcpWriteBlockedMessage", tc.op, callRes.IsError, obj)
		}
	}

	afterROBytes, err := os.ReadFile(dbPath)
	if err != nil {
		t.Fatalf("read db bytes after read-only session: %v", err)
	}
	if !bytes.Equal(initialBytes, afterROBytes) {
		t.Fatal("default read-only MCP session mutated SQLite database bytes")
	}

	// 2. --allow-writes MCP session permits C3 writes cleanly.
	rwResps := runMCPSession(t, []string{"--db", dbPath, "mcp", "--allow-writes"},
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"save-other-asset","request":{"effectiveAt":"2026-04-01","payload":{"id":"boat-1","kind":"boat","name":"Lake Skiff","valuationUsd":{"currency":"USD","amount":"0.00"},"valuedAsOf":"2026-04-01"}}}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"save-lender-loan","request":{"id":"main-mtg","date":"2024-06-01","principal":{"currency":"USD","amount":"400000.00"},"propertyId":"main-home","autopayAccountId":"joint-checking"}}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"save-entry","request":{"entry":{"id":"electric","name":"City Electric","kind":"expense","category":"utilities","cardId":"everyday","frequency":"monthly","startDate":"2026-01-01","amount":{"currency":"USD","amount":"149.99"},"obligationMeta":{"linkedPropertyId":"main-home","provider":"City Power","accountNumberLast4":"4821","autopay":true,"paymentMethodRef":"card:everyday","portalUrl":"https://power.example.invalid/pay"}}}}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"archive-other-asset","request":{"id":"boat-1","effectiveAt":"2026-06-15","expectedRevision":"1"}}}}`,
		`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"property-summary","request":{"asOf":"2026-06-15","propertyId":"main-home"}}}}`,
	)
	if len(rwResps) != 6 {
		t.Fatalf("allow-writes C3 MCP session got %d responses, want 6", len(rwResps))
	}
	for idx := 1; idx <= 5; idx++ {
		callRes, obj := decodeCallToolResult(t, rwResps[idx])
		if callRes.IsError {
			t.Fatalf("allow-writes C3 op[%d] failed: %+v", idx, obj)
		}
	}

	hAfter, err := planning.Open(ctx, dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer hAfter.Close()
	afterState, err := hAfter.StateSummary(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if afterState.Digest == initialState.Digest {
		t.Fatal("expected StateSummary digest to advance after --allow-writes C3 writes")
	}
}

func TestMCPInsurancePolicyAndHouseholdRiskControls(t *testing.T) {
	requireSQLite(t)
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "mcp-risk.sqlite")

	h, err := planning.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	for _, person := range []struct{ id, name string }{
		{"alex", "Alex Example"},
		{"sam", "Sam Example"},
	} {
		if _, err := h.SaveHouseholdEntity(ctx, planning.SaveHouseholdEntityRequest{
			EffectiveAt: "2026-06-01",
			Payload: planning.HouseholdEntity{
				ID:          person.id,
				Kind:        planning.HouseholdEntityPerson,
				DisplayName: person.name,
			},
		}); err != nil {
			t.Fatalf("save entity %s: %v", person.id, err)
		}
	}
	if _, err := h.SaveInsurancePolicy(ctx, planning.SaveInsurancePolicyRequest{
		EffectiveAt: "2026-06-01",
		Payload: planning.InsurancePolicy{
			ID:                "term-port",
			Kind:              planning.InsurancePolicyTermLife,
			Carrier:           "Example Mutual Life",
			PolicyNumber:      "TL-2026-0001",
			EmployerSponsored: false,
			InsuredEntityID:   "alex",
			OwnerEntityID:     "alex",
			CoverageAmount:    planning.USDFromCents(100_000_000),
			Deductible:        planning.USDFromCents(0),
			AnnualPremium:     planning.USDFromCents(96_000),
			RenewalDate:       "2026-06-01",
			TermEndDate:       "2028-06-15",
		},
	}); err != nil {
		t.Fatalf("save initial policy: %v", err)
	}
	wantRisk, err := h.AssessHouseholdRisk(ctx, planning.AssessHouseholdRiskRequest{
		AsOf:                     "2026-06-15",
		AnnualHouseholdIncomeUSD: ptrUSD(18_000_000),
		LiquidCashOverrideUSD:    ptrUSD(2_999_999),
		BaselineMonthlySpendUSD:  ptrUSD(500_000),
	})
	if err != nil {
		t.Fatalf("Go AssessHouseholdRisk: %v", err)
	}
	initialState, err := h.StateSummary(ctx)
	if err != nil {
		t.Fatalf("StateSummary: %v", err)
	}
	if err := h.Close(); err != nil {
		t.Fatalf("close db: %v", err)
	}

	initialBytes, err := os.ReadFile(dbPath)
	if err != nil {
		t.Fatalf("read initial db bytes: %v", err)
	}

	// 1. Default read-only MCP session executes read ops cleanly and blocks risk writes with zero DB mutation.
	roResps := runMCPSession(t, []string{"--db", dbPath, "mcp"},
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"get-insurance-policy","request":{"id":"term-port"}}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"list-insurance-policies","request":{"kind":"term_life","employerSponsored":false}}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"assess-household-risk","request":{"asOf":"2026-06-15","annualHouseholdIncomeUsd":{"currency":"USD","amount":"180000.00"},"liquidCashOverrideUsd":{"currency":"USD","amount":"29999.99"},"baselineMonthlySpendUsd":{"currency":"USD","amount":"5000.00"}}}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"household-opportunity-brief","request":{"asOf":"2026-06-15"}}}}`,
		`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"save-insurance-policy","request":{"effectiveAt":"2026-06-02","payload":{"id":"umb-1","kind":"umbrella","carrier":"Example Excess","policyNumber":"UMB-1","employerSponsored":false,"insuredEntityId":"alex","ownerEntityId":"alex","coverageAmount":{"currency":"USD","amount":"1000000.00"},"deductible":{"currency":"USD","amount":"0.00"},"annualPremium":{"currency":"USD","amount":"425.00"},"renewalDate":"2026-06-01"}}}}}`,
		`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"archive-insurance-policy","request":{"id":"term-port","effectiveAt":"2026-06-15","expectedRevision":"1"}}}}`,
	)
	if len(roResps) != 7 {
		t.Fatalf("read-only risk MCP session got %d responses, want 7", len(roResps))
	}

	// get-insurance-policy
	getCall, getEnv := decodeCallToolResult(t, roResps[1])
	getResult, _ := getEnv["result"].(map[string]any)
	if getCall.IsError || getEnv["operation"] != "get-insurance-policy" || getResult["status"] != "active" || getResult["revision"] != "1" {
		t.Fatalf("read-only get-insurance-policy failed: isError=%v %+v", getCall.IsError, getEnv)
	}
	// list-insurance-policies
	listCall, listEnv := decodeCallToolResult(t, roResps[2])
	listedPolicies, _ := listEnv["result"].([]any)
	if listCall.IsError || listEnv["operation"] != "list-insurance-policies" || len(listedPolicies) != 1 {
		t.Fatalf("read-only list-insurance-policies failed: isError=%v %+v", listCall.IsError, listEnv)
	}
	// assess-household-risk matches Go result byte-for-byte
	riskCall, _ := decodeCallToolResult(t, roResps[3])
	if riskCall.IsError {
		t.Fatalf("read-only assess-household-risk failed: %s", riskCall.Content[0].Text)
	}
	var riskWrap struct {
		Operation string          `json:"operation"`
		Result    json.RawMessage `json:"result"`
	}
	if err := json.Unmarshal([]byte(riskCall.Content[0].Text), &riskWrap); err != nil || riskWrap.Operation != "assess-household-risk" {
		t.Fatalf("decode MCP assess-household-risk envelope: %v (%s)", err, riskCall.Content[0].Text)
	}
	wantRiskJSON, err := json.Marshal(wantRisk)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(bytes.TrimSpace(riskWrap.Result), bytes.TrimSpace(wantRiskJSON)) {
		t.Fatalf("MCP assess-household-risk differs from Go:\ngot=%s\nwant=%s", string(riskWrap.Result), string(wantRiskJSON))
	}
	// household-opportunity-brief
	briefCall, briefEnv := decodeCallToolResult(t, roResps[4])
	briefResult, _ := briefEnv["result"].(map[string]any)
	if briefCall.IsError || briefEnv["operation"] != "household-opportunity-brief" || briefResult["asOf"] != "2026-06-15" {
		t.Fatalf("read-only household-opportunity-brief failed: isError=%v %+v", briefCall.IsError, briefEnv)
	}

	// Blocked write operations
	for _, tc := range []struct {
		idx int
		op  string
	}{
		{5, "save-insurance-policy"},
		{6, "archive-insurance-policy"},
	} {
		callRes, obj := decodeCallToolResult(t, roResps[tc.idx])
		if !callRes.IsError || obj["code"] != "write_not_permitted" || obj["operation"] != tc.op || obj["message"] != mcpWriteBlockedMessage {
			t.Fatalf("read-only %s = isError:%v %+v, want write_not_permitted with mcpWriteBlockedMessage", tc.op, callRes.IsError, obj)
		}
	}

	afterROBytes, err := os.ReadFile(dbPath)
	if err != nil {
		t.Fatalf("read db bytes after read-only session: %v", err)
	}
	if !bytes.Equal(initialBytes, afterROBytes) {
		t.Fatal("default read-only MCP session mutated SQLite database bytes")
	}

	// 2. --allow-writes permits save-insurance-policy and archive-insurance-policy cleanly.
	rwResps := runMCPSession(t, []string{"--db", dbPath, "mcp", "--allow-writes"},
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"save-insurance-policy","request":{"effectiveAt":"2026-06-02","payload":{"id":"umb-1","kind":"umbrella","carrier":"Example Excess","policyNumber":"UMB-1","employerSponsored":false,"insuredEntityId":"alex","ownerEntityId":"alex","coverageAmount":{"currency":"USD","amount":"1000000.00"},"deductible":{"currency":"USD","amount":"0.00"},"annualPremium":{"currency":"USD","amount":"425.00"},"renewalDate":"2026-06-01"}}}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"archive-insurance-policy","request":{"id":"term-port","effectiveAt":"2026-06-15","expectedRevision":"1"}}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"list-insurance-policies","request":{}}}}`,
	)
	if len(rwResps) != 4 {
		t.Fatalf("allow-writes risk MCP session got %d responses, want 4", len(rwResps))
	}
	saveCall, saveEnv := decodeCallToolResult(t, rwResps[1])
	saveResult, _ := saveEnv["result"].(map[string]any)
	if saveCall.IsError || saveEnv["operation"] != "save-insurance-policy" || saveResult["status"] != "active" || saveResult["revision"] != "1" {
		t.Fatalf("allow-writes save-insurance-policy failed: isError=%v %+v", saveCall.IsError, saveEnv)
	}
	archCall, archEnv := decodeCallToolResult(t, rwResps[2])
	archResult, _ := archEnv["result"].(map[string]any)
	if archCall.IsError || archEnv["operation"] != "archive-insurance-policy" || archResult["status"] != "tombstoned" || archResult["revision"] != "2" {
		t.Fatalf("allow-writes archive-insurance-policy failed: isError=%v %+v", archCall.IsError, archEnv)
	}
	afterListCall, _ := decodeCallToolResult(t, rwResps[3])
	if afterListCall.IsError {
		t.Fatalf("allow-writes list-insurance-policies failed: %s", afterListCall.Content[0].Text)
	}
	var afterListWrap struct {
		Operation string `json:"operation"`
		Result    []struct {
			Payload struct {
				ID string `json:"id"`
			} `json:"payload"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(afterListCall.Content[0].Text), &afterListWrap); err != nil || len(afterListWrap.Result) != 1 || afterListWrap.Result[0].Payload.ID != "umb-1" {
		t.Fatalf("after allow-writes list-insurance-policies = %s (err=%v), want [umb-1]", afterListCall.Content[0].Text, err)
	}

	hAfter, err := planning.Open(ctx, dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer hAfter.Close()
	afterState, err := hAfter.StateSummary(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if afterState.Digest == initialState.Digest {
		t.Fatal("expected StateSummary digest to advance after --allow-writes risk writes")
	}
}

func TestMCPHouseholdMandateAndHydratedAdvisorControls(t *testing.T) {
	requireSQLite(t)
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "mcp-mandate.sqlite")

	h, err := planning.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	if _, err := h.SaveHouseholdEntity(ctx, planning.SaveHouseholdEntityRequest{
		EffectiveAt: "2026-01-01",
		Payload: planning.HouseholdEntity{
			ID:          "alex",
			Kind:        planning.HouseholdEntityPerson,
			DisplayName: "Alex Rivera",
		},
	}); err != nil {
		t.Fatalf("save entity: %v", err)
	}
	if _, err := h.SetOpeningCash(ctx, "2026-05-01", planning.USDFromCents(40_000_00), ""); err != nil {
		t.Fatalf("SetOpeningCash: %v", err)
	}
	if _, err := h.SaveEntry(ctx, planning.Entry{
		ID:        "rent",
		Name:      "Housing",
		Kind:      planning.Expense,
		Category:  "housing",
		Frequency: planning.Monthly,
		StartDate: "2026-05-15",
		Amount:    planning.USDFromCents(2_000_00),
	}, ""); err != nil {
		t.Fatalf("SaveEntry: %v", err)
	}
	if _, err := h.ReconcileMonth(ctx, "2026-05", planning.USDFromCents(38_000_00), ""); err != nil {
		t.Fatalf("ReconcileMonth: %v", err)
	}
	if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
		Account: planning.InvestmentAccount{
			ID:          "taxable-main",
			Name:        "Taxable Brokerage",
			Owners:      []string{"Alex"},
			Institution: "Example Brokerage",
			Kind:        "brokerage",
			AsOf:        "2026-06-15",
			Balance:     planning.KnownBalance(planning.USDFromCents(100_000_00)),
			Holdings: []planning.InvestmentHolding{
				{Name: "Total US Stock ETF", Symbol: "VTI", AssetClass: "us_equity", Value: planning.USDFromCents(60_000_00)},
				{Name: "Total Bond ETF", Symbol: "BND", AssetClass: "bonds", Value: planning.USDFromCents(25_000_00)},
				{Name: "Acme Corp", Symbol: "ACME", AssetClass: "us_equity", Value: planning.USDFromCents(15_000_00)},
			},
		},
	}); err != nil {
		t.Fatalf("SaveInvestmentAccount: %v", err)
	}
	if _, err := h.SaveInsurancePolicy(ctx, planning.SaveInsurancePolicyRequest{
		EffectiveAt: "2026-01-01",
		Payload: planning.InsurancePolicy{
			ID:                "umb-1",
			Kind:              planning.InsurancePolicyUmbrella,
			Carrier:           "Example Excess Mutual",
			PolicyNumber:      "UMB-2026-01",
			EmployerSponsored: false,
			InsuredEntityID:   "alex",
			OwnerEntityID:     "alex",
			CoverageAmount:    planning.USDFromCents(1_000_000_00),
			Deductible:        planning.USDFromCents(0),
			AnnualPremium:     planning.USDFromCents(425_00),
			RenewalDate:       "2026-01-01",
		},
	}); err != nil {
		t.Fatalf("SaveInsurancePolicy: %v", err)
	}
	wantMandate, err := h.SaveHouseholdMandate(ctx, planning.SaveHouseholdMandateRequest{
		EffectiveAt: "2026-06-01",
		Payload: planning.HouseholdMandate{
			CashReserveFloor:    planning.USDFromCents(30_000_00),
			CashReserveTarget:   planning.USDFromCents(45_000_00),
			MonthlyInvestTarget: planning.USDFromCents(2_500_00),
			AllocationTargets: []planning.MandateAllocationTarget{
				{AssetClass: "bonds", TargetBps: 4000, BandBps: 500},
				{AssetClass: "us_equity", TargetBps: 6000, BandBps: 500},
			},
			MaxSingleStockBps:           1000,
			MinUmbrellaCoverageRatioBps: 15000,
			TaxPriorityOrder: []string{
				planning.TaxPriorityEmergencyCash,
				planning.TaxPriorityHSA,
				planning.TaxPriority401kMatch,
				planning.TaxPriority401kMax,
			},
			AlertMaterialityUSD: planning.USDFromCents(500_00),
			FamilyPriorities:    []string{"Maintain 6-month liquid reserve"},
		},
	})
	if err != nil {
		t.Fatalf("SaveHouseholdMandate: %v", err)
	}
	wantEval, err := h.EvaluateMandate(ctx, planning.EvaluateMandateRequest{
		AsOf:                      "2026-06-15",
		NetWorthOverrideUSD:       ptrUSD(1_000_000_00),
		ExcludeDiversifiedSymbols: []string{"VTI", "BND"},
	})
	if err != nil {
		t.Fatalf("Go EvaluateMandate: %v", err)
	}
	wantBrief, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{AsOf: "2026-06-15"})
	if err != nil {
		t.Fatalf("Go OpportunityBrief: %v", err)
	}
	if wantBrief.MandateApplied == nil || wantBrief.MandateApplied.Revision != "1" {
		t.Fatalf("expected hydrated OpportunityBrief mandateApplied rev 1, got %+v", wantBrief.MandateApplied)
	}
	wantRisk, err := h.AssessHouseholdRisk(ctx, planning.AssessHouseholdRiskRequest{
		AsOf:                      "2026-06-15",
		NetWorthOverrideUSD:       ptrUSD(1_000_000_00),
		ExcludeDiversifiedSymbols: []string{"VTI", "BND"},
	})
	if err != nil {
		t.Fatalf("Go AssessHouseholdRisk: %v", err)
	}
	if wantRisk.MandateApplied == nil || wantRisk.MandateApplied.Revision != "1" {
		t.Fatalf("expected hydrated AssessHouseholdRisk mandateApplied rev 1, got %+v", wantRisk.MandateApplied)
	}
	shareBps5000 := 5000
	wantSweep, err := h.MonthEndSweepReview(ctx, planning.MonthEndSweepReviewRequest{
		Month:       "2026-05",
		ThroughDate: "2026-06-30",
		AccountID:   "taxable-main",
		ShareBps:    &shareBps5000,
	})
	if err != nil {
		t.Fatalf("Go MonthEndSweepReview: %v", err)
	}
	if wantSweep.MandateApplied == nil || wantSweep.MandateApplied.Revision != "1" {
		t.Fatalf("expected hydrated MonthEndSweepReview mandateApplied rev 1, got %+v", wantSweep.MandateApplied)
	}
	wantRebal, err := h.RebalanceWithAccounts(ctx, planning.InventoryRebalanceRequest{
		AccountIDs:            []string{"taxable-main"},
		FilingStatus:          "single",
		OrdinaryTaxableIncome: planning.USDFromCents(120_000_00),
	})
	if err != nil {
		t.Fatalf("Go RebalanceWithAccounts: %v", err)
	}
	if wantRebal.MandateApplied == nil || wantRebal.MandateApplied.Revision != "1" {
		t.Fatalf("expected hydrated RebalanceWithAccounts mandateApplied rev 1, got %+v", wantRebal.MandateApplied)
	}
	paceSampleRaw, err := exampleRequest("check-paycheck-pace")
	if err != nil {
		t.Fatalf("exampleRequest(check-paycheck-pace): %v", err)
	}
	var paceReq planning.PaycheckPaceRequest
	if err := json.Unmarshal(paceSampleRaw, &paceReq); err != nil {
		t.Fatalf("unmarshal check-paycheck-pace sample: %v", err)
	}
	wantPace, err := h.CheckPaycheckPace(ctx, paceReq)
	if err != nil {
		t.Fatalf("Go CheckPaycheckPace: %v", err)
	}
	if wantPace.MandateApplied == nil || wantPace.MandateApplied.Revision != "1" {
		t.Fatalf("expected hydrated CheckPaycheckPace mandateApplied rev 1, got %+v", wantPace.MandateApplied)
	}
	initialState, err := h.StateSummary(ctx)
	if err != nil {
		t.Fatalf("StateSummary: %v", err)
	}
	if err := h.Close(); err != nil {
		t.Fatalf("close db: %v", err)
	}

	initialBytes, err := os.ReadFile(dbPath)
	if err != nil {
		t.Fatalf("read initial db bytes: %v", err)
	}

	paceCallFrame, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      8,
		"method":  "tools/call",
		"params": map[string]any{
			"name": "planfi_run_op",
			"arguments": map[string]any{
				"operation": "check-paycheck-pace",
				"request":   json.RawMessage(paceSampleRaw),
			},
		},
	})
	if err != nil {
		t.Fatalf("marshal paceCallFrame: %v", err)
	}

	// 1. Default read-only MCP session permits mandate reads + hydrated advisor reads (planfi_run_op & planfi_opportunity_brief),
	//    while blocking save-household-mandate and archive-household-mandate with mcpWriteBlockedMessage and zero DB mutation.
	roResps := runMCPSession(t, []string{"--db", dbPath, "mcp"},
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"planfi_ops_catalog","arguments":{"domain":"mandate","includeWriteOps":true}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"get-household-mandate","request":{"asOf":"2026-06-15"}}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"evaluate-mandate","request":{"asOf":"2026-06-15","netWorthOverrideUsd":{"currency":"USD","amount":"1000000.00"},"excludeDiversifiedSymbols":["VTI","BND"]}}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"assess-household-risk","request":{"asOf":"2026-06-15","netWorthOverrideUsd":{"currency":"USD","amount":"1000000.00"},"excludeDiversifiedSymbols":["VTI","BND"]}}}}`,
		`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"month-end-sweep-review","request":{"month":"2026-05","throughDate":"2026-06-30","accountId":"taxable-main","shareBps":5000}}}}`,
		`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"rebalance-with-accounts","request":{"accountIds":["taxable-main"],"filingStatus":"single","ordinaryTaxableIncome":{"currency":"USD","amount":"120000.00"}}}}}`,
		string(paceCallFrame),
		`{"jsonrpc":"2.0","id":9,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"household-opportunity-brief","request":{"asOf":"2026-06-15"}}}}`,
		`{"jsonrpc":"2.0","id":10,"method":"tools/call","params":{"name":"planfi_opportunity_brief","arguments":{"asOf":"2026-06-15"}}}`,
		`{"jsonrpc":"2.0","id":11,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"save-household-mandate","request":{"effectiveAt":"2026-06-02","expectedRevision":"1","payload":{"cashReserveFloor":{"currency":"USD","amount":"35000.00"},"cashReserveTarget":{"currency":"USD","amount":"50000.00"},"monthlyInvestTarget":{"currency":"USD","amount":"3000.00"},"allocationTargets":[{"assetClass":"bonds","targetBps":4000,"bandBps":500},{"assetClass":"us_equity","targetBps":6000,"bandBps":500}],"maxSingleStockBps":1000,"minUmbrellaCoverageRatioBps":15000,"taxPriorityOrder":["emergency_cash","401k_match"],"alertMaterialityUsd":{"currency":"USD","amount":"500.00"},"familyPriorities":[]}}}}}`,
		`{"jsonrpc":"2.0","id":12,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"archive-household-mandate","request":{"effectiveAt":"2026-06-30","expectedRevision":"1"}}}}`,
	)
	if len(roResps) != 12 {
		t.Fatalf("read-only mandate MCP session got %d responses, want 12", len(roResps))
	}

	// Catalog check for domain:"mandate" with includeWriteOps:true
	catCall, catObj := decodeCallToolResult(t, roResps[1])
	if catCall.IsError {
		t.Fatalf("planfi_ops_catalog(domain=mandate) failed: %+v", catObj)
	}
	catOps, _ := catObj["operations"].([]any)
	if len(catOps) != 4 {
		t.Fatalf("mandate MCP catalog len = %d, want 4", len(catOps))
	}
	for _, rawOp := range catOps {
		opMap := rawOp.(map[string]any)
		wantPerm := opMap["householdAccess"] == "read"
		if opMap["permitted"] != wantPerm {
			t.Fatalf("mandate catalog op %v permitted=%v, want %v", opMap["name"], opMap["permitted"], wantPerm)
		}
	}

	assertMCPRunOpParity := func(respIdx int, opName string, want any) {
		t.Helper()
		callRes, _ := decodeCallToolResult(t, roResps[respIdx])
		if callRes.IsError {
			t.Fatalf("read-only %s failed: %s", opName, callRes.Content[0].Text)
		}
		var wrap struct {
			Operation string          `json:"operation"`
			Result    json.RawMessage `json:"result"`
		}
		if err := json.Unmarshal([]byte(callRes.Content[0].Text), &wrap); err != nil || wrap.Operation != opName {
			t.Fatalf("decode MCP %s envelope: err=%v raw=%s", opName, err, callRes.Content[0].Text)
		}
		wantBytes, err := json.Marshal(want)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(bytes.TrimSpace(wrap.Result), bytes.TrimSpace(wantBytes)) {
			t.Fatalf("MCP %s differs from Go:\ngot =%s\nwant=%s", opName, string(wrap.Result), string(wantBytes))
		}
	}

	assertMCPRunOpParity(2, "get-household-mandate", wantMandate)
	assertMCPRunOpParity(3, "evaluate-mandate", wantEval)
	assertMCPRunOpParity(4, "assess-household-risk", wantRisk)
	assertMCPRunOpParity(5, "month-end-sweep-review", wantSweep)
	assertMCPRunOpParity(6, "rebalance-with-accounts", wantRebal)
	assertMCPRunOpParity(7, "check-paycheck-pace", wantPace)
	assertMCPRunOpParity(8, "household-opportunity-brief", wantBrief)

	// Curated planfi_opportunity_brief tool matches Go OpportunityBrief byte-for-byte with mandateApplied!
	curatedBriefCall, _ := decodeCallToolResult(t, roResps[9])
	if curatedBriefCall.IsError {
		t.Fatalf("read-only planfi_opportunity_brief failed: %s", curatedBriefCall.Content[0].Text)
	}
	wantBriefBytes, err := json.Marshal(wantBrief)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(bytes.TrimSpace([]byte(curatedBriefCall.Content[0].Text)), bytes.TrimSpace(wantBriefBytes)) {
		t.Fatalf("MCP planfi_opportunity_brief differs from Go:\ngot =%s\nwant=%s", curatedBriefCall.Content[0].Text, string(wantBriefBytes))
	}

	// Blocked write operations: save-household-mandate and archive-household-mandate
	for _, tc := range []struct {
		idx int
		op  string
	}{
		{10, "save-household-mandate"},
		{11, "archive-household-mandate"},
	} {
		callRes, obj := decodeCallToolResult(t, roResps[tc.idx])
		if !callRes.IsError || obj["code"] != "write_not_permitted" || obj["operation"] != tc.op || obj["message"] != mcpWriteBlockedMessage {
			t.Fatalf("read-only %s = isError:%v %+v, want write_not_permitted with mcpWriteBlockedMessage", tc.op, callRes.IsError, obj)
		}
	}

	afterROBytes, err := os.ReadFile(dbPath)
	if err != nil {
		t.Fatalf("read db bytes after read-only session: %v", err)
	}
	if !bytes.Equal(initialBytes, afterROBytes) {
		t.Fatal("default read-only MCP session mutated SQLite database bytes")
	}

	// 2. --allow-writes permits both save-household-mandate and archive-household-mandate cleanly.
	rwResps := runMCPSession(t, []string{"--db", dbPath, "mcp", "--allow-writes"},
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"save-household-mandate","request":{"effectiveAt":"2026-06-02","expectedRevision":"1","payload":{"cashReserveFloor":{"currency":"USD","amount":"35000.00"},"cashReserveTarget":{"currency":"USD","amount":"50000.00"},"monthlyInvestTarget":{"currency":"USD","amount":"3000.00"},"allocationTargets":[{"assetClass":"bonds","targetBps":4000,"bandBps":500},{"assetClass":"us_equity","targetBps":6000,"bandBps":500}],"maxSingleStockBps":1000,"minUmbrellaCoverageRatioBps":15000,"taxPriorityOrder":["emergency_cash","401k_match"],"alertMaterialityUsd":{"currency":"USD","amount":"500.00"},"familyPriorities":[]}}}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"archive-household-mandate","request":{"effectiveAt":"2026-06-30","expectedRevision":"2"}}}}`,
	)
	if len(rwResps) != 3 {
		t.Fatalf("allow-writes mandate MCP session got %d responses, want 3", len(rwResps))
	}
	saveCall, saveEnv := decodeCallToolResult(t, rwResps[1])
	saveResult, _ := saveEnv["result"].(map[string]any)
	if saveCall.IsError || saveEnv["operation"] != "save-household-mandate" || saveResult["status"] != "active" || saveResult["revision"] != "2" {
		t.Fatalf("allow-writes save-household-mandate failed: isError=%v %+v", saveCall.IsError, saveEnv)
	}
	archCall, archEnv := decodeCallToolResult(t, rwResps[2])
	archResult, _ := archEnv["result"].(map[string]any)
	if archCall.IsError || archEnv["operation"] != "archive-household-mandate" || archResult["status"] != "tombstoned" || archResult["revision"] != "3" {
		t.Fatalf("allow-writes archive-household-mandate failed: isError=%v %+v", archCall.IsError, archEnv)
	}

	hAfter, err := planning.Open(ctx, dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer hAfter.Close()
	afterState, err := hAfter.StateSummary(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if afterState.Digest == initialState.Digest {
		t.Fatal("expected StateSummary digest to advance after --allow-writes mandate writes")
	}
}

func TestMCPCaseF5GovernanceProposalStagingFence(t *testing.T) {
	requireSQLite(t)
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "c6-mcp-f5.sqlite")

	// Seed a synthetic household with canonical records across Budget, Invest, Ownership, and Documents.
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
	if _, err := h.SetOpeningCash(ctx, "2026-01-01", planning.USDFromCents(250_000), ""); err != nil {
		t.Fatalf("set opening cash: %v", err)
	}
	if _, err := h.SaveHouseholdEntity(ctx, planning.SaveHouseholdEntityRequest{
		EffectiveAt: "2026-06-01",
		Payload: planning.HouseholdEntity{
			ID:          "alex",
			Kind:        planning.HouseholdEntityPerson,
			DisplayName: "Alex Rivera",
		},
	}); err != nil {
		t.Fatalf("save alex entity: %v", err)
	}
	if _, err := h.SaveDocumentRef(ctx, planning.SaveDocumentRefRequest{
		EffectiveAt: "2026-06-01",
		Payload: planning.DocumentRef{
			ID:            "doc-cpa-letter",
			Kind:          planning.DocumentKindStatement,
			Title:         "Synthetic CPA Onboarding Letter",
			URI:           "file:///demo/cpa-onboarding-letter.pdf",
			SHA256:        strings.Repeat("a", 64),
			EffectiveDate: "2026-06-01",
			LinkedRefs:    []planning.AssetRef{"entity:alex"},
		},
	}); err != nil {
		t.Fatalf("save doc-cpa-letter: %v", err)
	}
	beforeState, err := h.StateSummary(ctx)
	if err != nil {
		t.Fatalf("StateSummary(before): %v", err)
	}
	if err := h.Close(); err != nil {
		t.Fatalf("close seeded db: %v", err)
	}

	// Defense-in-depth Layer 2 check on openHousehold context modes:
	// - withProposalStagingHousehold opens via ProposalStagingStore and rejects canonical writes.
	// - withReadOnlyHousehold always wins over withProposalStagingHousehold regardless of nesting order.
	for _, tc := range []struct {
		name string
		ctx  context.Context
	}{
		{"read-only over staging", withReadOnlyHousehold(withProposalStagingHousehold(ctx))},
		{"staging over read-only", withProposalStagingHousehold(withReadOnlyHousehold(ctx))},
	} {
		hRO, err := openHousehold(tc.ctx, dbPath)
		if err != nil {
			t.Fatalf("%s: openHousehold: %v", tc.name, err)
		}
		_, stageErr := hRO.StageChangeProposal(ctx, planning.StageChangeProposalRequest{
			ID:          "prop-ro-blocked",
			Title:       "Must fail in read-only mode",
			ProposedBy:  "agent:test",
			EffectiveAt: "2026-06-02",
			Operations: []planning.ChangeProposalOperation{
				{
					Op:        planning.ChangeProposalOpSaveHouseholdEntity,
					TargetRef: planning.AuditLogTargetRef{Domain: "household-entity", KeyParts: []string{"blocked"}},
					Payload:   json.RawMessage(`{"id":"blocked","kind":"person","displayName":"Blocked Person"}`),
				},
			},
		})
		_ = hRO.Close()
		if !errors.Is(stageErr, planning.ErrWriteNotPermitted) {
			t.Fatalf("%s: StageChangeProposal err = %v, want ErrWriteNotPermitted", tc.name, stageErr)
		}
	}

	hStage, err := openHousehold(withProposalStagingHousehold(ctx), dbPath)
	if err != nil {
		t.Fatalf("openHousehold(staging): %v", err)
	}
	_, directEntityErr := hStage.SaveHouseholdEntity(ctx, planning.SaveHouseholdEntityRequest{
		EffectiveAt: "2026-06-02",
		Payload: planning.HouseholdEntity{
			ID:          "forbidden-canonical",
			Kind:        planning.HouseholdEntityPerson,
			DisplayName: "Forbidden Direct Write",
		},
	})
	_, directDecisionErr := hStage.SaveDecisionRecord(ctx, planning.SaveDecisionRecordRequest{
		EffectiveAt: "2026-06-02",
		Payload: planning.DecisionRecord{
			ID:             "dec-blocked",
			Title:          "Blocked decision write",
			Status:         planning.DecisionStatusApproved,
			Category:       planning.DecisionCategoryOther,
			SnapshotDigest: beforeState.Digest,
			Summary:        "Must fail under proposal staging fence.",
			Rationale:      "Testing Layer 2 fence.",
			ApprovedBy:     []string{"alex"},
			DecidedAt:      "2026-06-02",
		},
	})
	_ = hStage.Close()
	if !errors.Is(directEntityErr, planning.ErrWriteNotPermitted) {
		t.Fatalf("staging store SaveHouseholdEntity err = %v, want ErrWriteNotPermitted", directEntityErr)
	}
	if !errors.Is(directDecisionErr, planning.ErrWriteNotPermitted) {
		t.Fatalf("staging store SaveDecisionRecord err = %v, want ErrWriteNotPermitted", directDecisionErr)
	}

	// Non-existent SQLite file must never be auto-created by read-only MCP stage-change-proposal.
	missingDB := filepath.Join(t.TempDir(), "missing-staging.sqlite")
	missingResps := runMCPSession(t, []string{"--db", missingDB, "mcp"},
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"stage-change-proposal","request":{"id":"prop-missing","title":"Missing DB","proposedBy":"agent:mcp","effectiveAt":"2026-06-02","operations":[{"op":"save-household-entity","targetRef":{"domain":"household-entity","keyParts":["sam"]},"payload":{"id":"sam","kind":"person","displayName":"Sam Rivera"}}]}}}}`,
	)
	missingCall, _ := decodeCallToolResult(t, missingResps[0])
	if !missingCall.IsError {
		t.Fatal("expected error staging proposal against missing SQLite file")
	}
	if _, statErr := os.Stat(missingDB); !os.IsNotExist(statErr) {
		t.Fatalf("read-only MCP stage-change-proposal created missing SQLite file: statErr=%v", statErr)
	}

	// 1. Default read-only planfi mcp session (no --allow-writes):
	//    - tools/list preserves all 7 curated tools and all 4 operationAccessModes values unchanged
	//    - catalog/schema/sample report permitted:true for stage-change-proposal while preserving access:"write"
	//      and omitting write ops by default when includeWriteOps is omitted/false
	//    - stage-change-proposal succeeds via Layer 1 + Layer 2 ProposalStagingStore, returning diffPreview
	//      and advancing ONLY changeProposals digest while every canonical domain digest stays bit-identical
	//    - commit-change-proposal, reject-change-proposal, save/archive-decision-record,
	//      save/archive-exception-state, and canonical save-household-entity fail with write_not_permitted
	stageReqJSON := `{"id":"prop-mcp-f5","title":"Add Sam Rivera from CPA letter","sourceDocumentRefId":"doc-cpa-letter","proposedBy":"agent:mcp-readonly","effectiveAt":"2026-06-02","operations":[{"op":"save-household-entity","targetRef":{"domain":"household-entity","keyParts":["sam"]},"payload":{"id":"sam","kind":"person","displayName":"Sam Rivera"}}]}`
	roResps := runMCPSession(t, []string{"--db", dbPath, "mcp"},
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"planfi_ops_catalog","arguments":{"domain":"governance"}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"planfi_ops_catalog","arguments":{"domain":"governance","includeWriteOps":true}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"planfi_ops_catalog","arguments":{"domain":"governance","access":"write"}}}`,
		`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"planfi_ops_schema","arguments":{"operation":"stage-change-proposal"}}}`,
		`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"planfi_ops_schema","arguments":{"operation":"commit-change-proposal"}}}`,
		`{"jsonrpc":"2.0","id":8,"method":"tools/call","params":{"name":"planfi_ops_sample","arguments":{"name":"stage-change-proposal"}}}`,
		`{"jsonrpc":"2.0","id":9,"method":"tools/call","params":{"name":"planfi_ops_sample","arguments":{"name":"commit-change-proposal"}}}`,
		`{"jsonrpc":"2.0","id":10,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"stage-change-proposal","request":`+stageReqJSON+`}}}`,
		`{"jsonrpc":"2.0","id":11,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"preview-change-proposal","request":{"proposalId":"prop-mcp-f5"}}}}`,
		`{"jsonrpc":"2.0","id":12,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"get-change-proposal","request":{"id":"prop-mcp-f5"}}}}`,
		`{"jsonrpc":"2.0","id":13,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"list-change-proposals","request":{"status":"pending"}}}}`,
		`{"jsonrpc":"2.0","id":14,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"commit-change-proposal","request":{"id":"prop-mcp-f5","expectedRevision":"1","approvedBy":["alex"],"actorEntityId":"alex","effectiveAt":"2026-06-03"}}}}`,
		`{"jsonrpc":"2.0","id":15,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"reject-change-proposal","request":{"id":"prop-mcp-f5","expectedRevision":"1","rejectedBy":"alex","rejectionReason":"Not approved","actorEntityId":"alex","effectiveAt":"2026-06-03"}}}}`,
		`{"jsonrpc":"2.0","id":16,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"save-decision-record","request":{"effectiveAt":"2026-06-03","actorEntityId":"alex","payload":{"id":"dec-f5","title":"Blocked","status":"approved","category":"other","snapshotDigest":"`+beforeState.Digest+`","summary":"Blocked","rationale":"Blocked","alternatives":[],"approvedBy":["alex"],"decidedAt":"2026-06-03"}}}}}`,
		`{"jsonrpc":"2.0","id":17,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"archive-decision-record","request":{"id":"dec-f5","expectedRevision":"1","effectiveAt":"2026-06-03"}}}}`,
		`{"jsonrpc":"2.0","id":18,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"save-exception-state","request":{"effectiveAt":"2026-06-03","actorEntityId":"alex","payload":{"fingerprint":"mandate:cash_reserve:warn","status":"acknowledged","note":"Blocked","updatedBy":"alex"}}}}}`,
		`{"jsonrpc":"2.0","id":19,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"archive-exception-state","request":{"fingerprint":"mandate:cash_reserve:warn","expectedRevision":"1","effectiveAt":"2026-06-03"}}}}`,
		`{"jsonrpc":"2.0","id":20,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"save-household-entity","request":{"effectiveAt":"2026-06-03","payload":{"id":"sam","kind":"person","displayName":"Sam Rivera"}}}}}`,
		`{"jsonrpc":"2.0","id":21,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"get-household-entity","request":{"id":"sam"}}}}`,
	)
	if len(roResps) != 21 {
		t.Fatalf("read-only F-5 MCP session got %d responses, want 21", len(roResps))
	}

	// Verify initialize instructions mention stage-change-proposal.
	initRaw, _ := json.Marshal(roResps[0].Result)
	var initRes map[string]any
	if err := json.Unmarshal(initRaw, &initRes); err != nil {
		t.Fatalf("decode initialize: %v", err)
	}
	if instr, _ := initRes["instructions"].(string); !strings.Contains(instr, "stage-change-proposal") {
		t.Fatalf("initialize instructions missing stage-change-proposal: %q", instr)
	}

	// Verify tools/list preserves exact 7 curated tools and exact 4 access modes.
	listRaw, _ := json.Marshal(roResps[1].Result)
	var listRes mcp.ListToolsResult
	if err := json.Unmarshal(listRaw, &listRes); err != nil {
		t.Fatalf("decode tools/list: %v", err)
	}
	if len(listRes.Tools) != 7 {
		t.Fatalf("len(listRes.Tools) = %d, want 7", len(listRes.Tools))
	}
	wantAccessModes := []string{"none", "read", "write", "action-dependent"}
	if !reflect.DeepEqual(operationAccessModes, wantAccessModes) {
		t.Fatalf("operationAccessModes = %v, want %v", operationAccessModes, wantAccessModes)
	}

	// Default read-only governance catalog omits write ops (8 read ops only).
	govDefaultCall, govDefaultObj := decodeCallToolResult(t, roResps[2])
	if govDefaultCall.IsError {
		t.Fatalf("governance default catalog error: %+v", govDefaultObj)
	}
	govDefaultOps := govDefaultObj["operations"].([]any)
	if len(govDefaultOps) != 11 {
		t.Fatalf("governance read-only default catalog len = %d, want 11", len(govDefaultOps))
	}
	for _, item := range govDefaultOps {
		m := item.(map[string]any)
		if m["householdAccess"] != "read" || m["permitted"] != true {
			t.Fatalf("unexpected default governance op: %+v", m)
		}
	}

	// Governance catalog with includeWriteOps:true returns all 15 ops; ONLY stage-change-proposal has permitted:true among write ops.
	govAllCall, govAllObj := decodeCallToolResult(t, roResps[3])
	if govAllCall.IsError {
		t.Fatalf("governance includeWriteOps catalog error: %+v", govAllObj)
	}
	govAllOps := govAllObj["operations"].([]any)
	if len(govAllOps) != 20 {
		t.Fatalf("governance includeWriteOps catalog len = %d, want 20", len(govAllOps))
	}
	for _, item := range govAllOps {
		m := item.(map[string]any)
		name := m["name"].(string)
		access := m["householdAccess"].(string)
		wantPerm := access == "read" || name == "stage-change-proposal"
		if m["permitted"] != wantPerm {
			t.Fatalf("governance catalog op %s (access=%s) permitted=%v, want %v", name, access, m["permitted"], wantPerm)
		}
		if name == "stage-change-proposal" && access != "write" {
			t.Fatalf("stage-change-proposal householdAccess = %q, want write", access)
		}
	}

	// Governance catalog filtered to access:write without includeWriteOps returns [] in read-only mode.
	govWriteDefaultCall, govWriteDefaultObj := decodeCallToolResult(t, roResps[4])
	if govWriteDefaultCall.IsError || govWriteDefaultObj["count"] != float64(0) || len(govWriteDefaultObj["operations"].([]any)) != 0 {
		t.Fatalf("governance access:write default = isError:%v %+v, want count=0 []", govWriteDefaultCall.IsError, govWriteDefaultObj)
	}

	// planfi_ops_schema and planfi_ops_sample report permitted:true for stage-change-proposal and permitted:false for commit-change-proposal.
	for _, tc := range []struct {
		idx      int
		op       string
		wantPerm bool
	}{
		{5, "stage-change-proposal", true},
		{6, "commit-change-proposal", false},
		{7, "stage-change-proposal", true},
		{8, "commit-change-proposal", false},
	} {
		callRes, obj := decodeCallToolResult(t, roResps[tc.idx])
		if callRes.IsError || obj["name"] != tc.op || obj["householdAccess"] != "write" || obj["permitted"] != tc.wantPerm {
			t.Fatalf("resp[%d] (%s) = isError:%v %+v, want householdAccess=write permitted=%v", tc.idx, tc.op, callRes.IsError, obj, tc.wantPerm)
		}
	}

	// stage-change-proposal succeeds in default read-only MCP mode and returns diffPreview.
	stageCall, stageEnv := decodeCallToolResult(t, roResps[9])
	if stageCall.IsError {
		t.Fatalf("read-only stage-change-proposal failed: %+v", stageEnv)
	}
	stageRes := stageEnv["result"].(map[string]any)
	stageProp := stageRes["proposal"].(map[string]any)
	stageDiff := stageRes["diffPreview"].(map[string]any)
	if stageProp["status"] != "active" || stageProp["revision"] != "1" {
		t.Fatalf("unexpected staged proposal envelope: %+v", stageProp)
	}
	if stageDiff["valid"] != true || stageDiff["operationCount"] != float64(1) {
		t.Fatalf("unexpected staged diffPreview: %+v", stageDiff)
	}
	if ops, _ := stageDiff["operations"].([]any); len(ops) != 1 {
		t.Fatalf("expected 1 diffPreview operation entry, got %+v", stageDiff["operations"])
	}

	// Read-only preview, get, and list observe the staged proposal cleanly.
	for _, tc := range []struct {
		idx int
		op  string
	}{
		{10, "preview-change-proposal"},
		{11, "get-change-proposal"},
		{12, "list-change-proposals"},
	} {
		callRes, obj := decodeCallToolResult(t, roResps[tc.idx])
		if callRes.IsError || obj["operation"] != tc.op {
			t.Fatalf("read-only %s failed: isError=%v %+v", tc.op, callRes.IsError, obj)
		}
	}

	// Every other governance write op and canonical write op is blocked with code:write_not_permitted.
	for _, tc := range []struct {
		idx int
		op  string
	}{
		{13, "commit-change-proposal"},
		{14, "reject-change-proposal"},
		{15, "save-decision-record"},
		{16, "archive-decision-record"},
		{17, "save-exception-state"},
		{18, "archive-exception-state"},
		{19, "save-household-entity"},
	} {
		callRes, obj := decodeCallToolResult(t, roResps[tc.idx])
		if !callRes.IsError || obj["code"] != "write_not_permitted" || obj["operation"] != tc.op || obj["message"] != mcpWriteBlockedMessage {
			t.Fatalf("read-only %s = isError:%v %+v, want write_not_permitted", tc.op, callRes.IsError, obj)
		}
	}

	// Canonical entity "sam" was NOT created during read-only staging.
	missingSamCall, missingSamObj := decodeCallToolResult(t, roResps[20])
	if !missingSamCall.IsError || missingSamObj["code"] != "not_found" {
		t.Fatalf("expected sam not_found after staging only, got isError=%v %+v", missingSamCall.IsError, missingSamObj)
	}

	// Verify ONLY changeProposals digest advanced; EVERY canonical domain digest in HouseholdState is bit-identical.
	hCheck, err := planning.OpenReadOnly(ctx, dbPath)
	if err != nil {
		t.Fatalf("open read-only after staging: %v", err)
	}
	afterStageState, err := hCheck.StateSummary(ctx)
	_ = hCheck.Close()
	if err != nil {
		t.Fatalf("StateSummary(after stage): %v", err)
	}
	if afterStageState.ChangeProposals.Count != beforeState.ChangeProposals.Count+1 {
		t.Fatalf("ChangeProposals.Count = %d, want %d", afterStageState.ChangeProposals.Count, beforeState.ChangeProposals.Count+1)
	}
	if afterStageState.ChangeProposals.Digest == beforeState.ChangeProposals.Digest {
		t.Fatal("expected ChangeProposals.Digest to advance after read-only staging")
	}
	if afterStageState.Digest == beforeState.Digest {
		t.Fatal("expected overall HouseholdState.Digest to advance after read-only staging")
	}
	canonicalExpected := beforeState
	canonicalExpected.Digest = afterStageState.Digest
	canonicalExpected.ChangeProposals = afterStageState.ChangeProposals
	if !reflect.DeepEqual(afterStageState, canonicalExpected) {
		t.Fatalf("canonical HouseholdState domains mutated during read-only staging!\nbefore=%+v\nafter =%+v", canonicalExpected, afterStageState)
	}

	// 2. Starting planfi mcp with --allow-writes permits commit-change-proposal (and other governance writes).
	rwResps := runMCPSession(t, []string{"--db", dbPath, "mcp", "--allow-writes"},
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"commit-change-proposal","request":{"id":"prop-mcp-f5","expectedRevision":"1","approvedBy":["alex"],"actorEntityId":"alex","effectiveAt":"2026-06-03"}}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"get-household-entity","request":{"id":"sam"}}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"audit-log","request":{"proposalId":"prop-mcp-f5"}}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"save-decision-record","request":{"effectiveAt":"2026-06-03","actorEntityId":"alex","payload":{"id":"dec-f5","title":"Approved Sam addition","status":"approved","category":"other","snapshotDigest":"`+afterStageState.Digest+`","summary":"Added Sam Rivera.","rationale":"CPA letter onboarding.","alternatives":[],"approvedBy":["alex"],"decidedAt":"2026-06-03"}}}}}`,
		`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"save-exception-state","request":{"effectiveAt":"2026-06-03","actorEntityId":"alex","payload":{"fingerprint":"mandate:cash_reserve:warn","status":"acknowledged","note":"Reviewed in Q2","updatedBy":"alex"}}}}}`,
	)
	if len(rwResps) != 6 {
		t.Fatalf("allow-writes F-5 MCP session got %d responses, want 6", len(rwResps))
	}
	commitCall, commitEnv := decodeCallToolResult(t, rwResps[1])
	if commitCall.IsError {
		t.Fatalf("allow-writes commit-change-proposal failed: %+v", commitEnv)
	}
	commitRes := commitEnv["result"].(map[string]any)
	commitProp := commitRes["proposal"].(map[string]any)
	commitPayload := commitProp["payload"].(map[string]any)
	if commitProp["revision"] != "2" || commitPayload["status"] != "committed" {
		t.Fatalf("unexpected committed proposal: %+v", commitProp)
	}
	samCall, samEnv := decodeCallToolResult(t, rwResps[2])
	if samCall.IsError {
		t.Fatalf("get-household-entity(sam) after commit failed: %+v", samEnv)
	}
	samPayload := samEnv["result"].(map[string]any)["payload"].(map[string]any)
	if samPayload["displayName"] != "Sam Rivera" {
		t.Fatalf("committed sam displayName = %v, want Sam Rivera", samPayload["displayName"])
	}
	auditCall, auditEnv := decodeCallToolResult(t, rwResps[3])
	if auditCall.IsError {
		t.Fatalf("audit-log(proposalId=prop-mcp-f5) failed: %+v", auditEnv)
	}
	auditEntries := auditEnv["result"].(map[string]any)["entries"].([]any)
	if len(auditEntries) == 0 {
		t.Fatalf("expected audit-log entries stamped with proposalId prop-mcp-f5, got %+v", auditEnv)
	}
	for _, idx := range []int{4, 5} {
		callRes, obj := decodeCallToolResult(t, rwResps[idx])
		if callRes.IsError {
			t.Fatalf("allow-writes resp[%d] failed: %+v", idx, obj)
		}
	}

	hAfter, err := planning.OpenReadOnly(ctx, dbPath)
	if err != nil {
		t.Fatalf("open read-only after commit: %v", err)
	}
	afterCommitState, err := hAfter.StateSummary(ctx)
	_ = hAfter.Close()
	if err != nil {
		t.Fatalf("StateSummary(after commit): %v", err)
	}
	if afterCommitState.HouseholdEntities.Digest == beforeState.HouseholdEntities.Digest {
		t.Fatal("expected HouseholdEntities.Digest to advance after --allow-writes commit-change-proposal")
	}
	if afterCommitState.DecisionRecords.Count != 1 || afterCommitState.ExceptionStates.Count != 1 {
		t.Fatalf("expected 1 DecisionRecord and 1 ExceptionState after --allow-writes, got dec=%d exc=%d", afterCommitState.DecisionRecords.Count, afterCommitState.ExceptionStates.Count)
	}
}

func TestMCPC7CloseDomainControls(t *testing.T) {
	requireSQLite(t)
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "mcp-c7-close.sqlite")

	hSeed, err := planning.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	if _, err := hSeed.SaveHouseholdEntity(ctx, planning.SaveHouseholdEntityRequest{
		EffectiveAt: "2026-05-01",
		Payload: planning.HouseholdEntity{
			ID:          "alex",
			Kind:        planning.HouseholdEntityPerson,
			DisplayName: "Alex Rivera",
		},
	}); err != nil {
		t.Fatalf("SaveHouseholdEntity: %v", err)
	}
	if _, err := hSeed.SetOpeningCash(ctx, "2026-05-01", planning.USDFromCents(20000_00), ""); err != nil {
		t.Fatalf("SetOpeningCash: %v", err)
	}
	if _, err := hSeed.SaveEntry(ctx, planning.Entry{
		ID:        "rent",
		Kind:      planning.Expense,
		Name:      "Monthly Rent",
		Amount:    planning.USDFromCents(2500_00),
		Frequency: planning.Monthly,
		StartDate: "2026-05-05",
	}, ""); err != nil {
		t.Fatalf("SaveEntry: %v", err)
	}
	if _, err := hSeed.ReconcileMonth(ctx, "2026-05", planning.USDFromCents(17500_00), ""); err != nil {
		t.Fatalf("ReconcileMonth(2026-05): %v", err)
	}
	if _, err := hSeed.ReconcileMonth(ctx, "2026-06", planning.USDFromCents(15000_00), ""); err != nil {
		t.Fatalf("ReconcileMonth(2026-06): %v", err)
	}
	if err := hSeed.Close(); err != nil {
		t.Fatalf("close seed db: %v", err)
	}

	hInit, err := planning.OpenReadOnly(ctx, dbPath)
	if err != nil {
		t.Fatalf("open read-only initial: %v", err)
	}
	beforeState, err := hInit.StateSummary(ctx)
	_ = hInit.Close()
	if err != nil {
		t.Fatalf("StateSummary(before): %v", err)
	}

	// 1. Default read-only planfi mcp:
	//    - preserves the exact 7 curated MCP tool names unchanged,
	//    - catalogs 3 read close ops by default (and marks close-month permitted=false with includeWrites:true),
	//    - executes monthly-close-status, net-worth-bridge, and household-deadlines via OpenReadOnly,
	//    - rejects close-month with write_not_permitted and zero mutation.
	roResps := runMCPSession(t, []string{"--db", dbPath, "mcp"},
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"planfi_ops_catalog","arguments":{"domain":"close"}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"planfi_ops_catalog","arguments":{"domain":"close","includeWriteOps":true}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"monthly-close-status","request":{"month":"2026-06","asOf":"2026-07-02"}}}}`,
		`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"net-worth-bridge","request":{"fromDate":"2026-05-31","toDate":"2026-06-30"}}}}`,
		`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"household-deadlines","request":{"from":"2026-06-01","through":"2026-12-31","asOf":"2026-06-15"}}}}`,
		`{"jsonrpc":"2.0","id":8,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"close-month","request":{"month":"2026-06","asOf":"2026-07-02","actorEntityId":"alex"}}}}`,
	)
	if len(roResps) != 8 {
		t.Fatalf("read-only C7 MCP session got %d responses, want 8", len(roResps))
	}

	listRaw, _ := json.Marshal(roResps[1].Result)
	var listRes mcp.ListToolsResult
	if err := json.Unmarshal(listRaw, &listRes); err != nil {
		t.Fatalf("decode tools/list: %v", err)
	}
	gotTools := make([]string, len(listRes.Tools))
	for i, tool := range listRes.Tools {
		gotTools[i] = tool.Name
	}
	slices.Sort(gotTools)
	wantTools := []string{
		"planfi_guide",
		"planfi_household_review",
		"planfi_opportunity_brief",
		"planfi_ops_catalog",
		"planfi_ops_sample",
		"planfi_ops_schema",
		"planfi_run_op",
	}
	if !slices.Equal(gotTools, wantTools) {
		t.Fatalf("curated MCP tools = %v, want exact unchanged 7 tools %v", gotTools, wantTools)
	}

	roCatCall, roCatObj := decodeCallToolResult(t, roResps[2])
	if roCatCall.IsError || roCatObj["count"] != float64(9) {
		t.Fatalf("read-only close catalog = isError:%v %+v, want count=9", roCatCall.IsError, roCatObj)
	}
	roAllCatCall, roAllCatObj := decodeCallToolResult(t, roResps[3])
	if roAllCatCall.IsError || roAllCatObj["count"] != float64(14) {
		t.Fatalf("read-only close catalog(includeWrites) = isError:%v %+v, want count=14", roAllCatCall.IsError, roAllCatObj)
	}
	permittedByOp := map[string]bool{}
	for _, rawOp := range roAllCatObj["operations"].([]any) {
		opObj := rawOp.(map[string]any)
		permittedByOp[opObj["name"].(string)] = opObj["permitted"].(bool)
	}
	if !permittedByOp["assess-financial-completeness"] ||
		!permittedByOp["get-close-policy"] ||
		!permittedByOp["monthly-close-status"] ||
		!permittedByOp["monthly-close-summary"] ||
		!permittedByOp["net-worth-bridge"] ||
		!permittedByOp["household-deadlines"] ||
		!permittedByOp["preview-household-reconciliation"] ||
		!permittedByOp["preview-restatement"] ||
		!permittedByOp["run-autonomous-cycle"] ||
		permittedByOp["archive-close-policy"] ||
		permittedByOp["close-month"] ||
		permittedByOp["reconcile-household"] ||
		permittedByOp["restate-month"] ||
		permittedByOp["save-close-policy"] {
		t.Fatalf("read-only close catalog permitted map = %+v, want 9 permitted (8 reads + run-autonomous-cycle dryRun RO) and 5 writes false", permittedByOp)
	}

	statusCall, statusEnv := decodeCallToolResult(t, roResps[4])
	if statusCall.IsError || statusEnv["result"].(map[string]any)["status"] != planning.MonthlyCloseStatusReady {
		t.Fatalf("read-only monthly-close-status = isError:%v %+v, want ready", statusCall.IsError, statusEnv)
	}
	bridgeCall, bridgeEnv := decodeCallToolResult(t, roResps[5])
	if bridgeCall.IsError || bridgeEnv["result"].(map[string]any)["reconciledToCent"] != true {
		t.Fatalf("read-only net-worth-bridge = isError:%v %+v, want reconciledToCent=true", bridgeCall.IsError, bridgeEnv)
	}
	deadlinesCall, deadlinesEnv := decodeCallToolResult(t, roResps[6])
	if deadlinesCall.IsError || deadlinesEnv["result"].(map[string]any)["from"] != "2026-06-01" {
		t.Fatalf("read-only household-deadlines = isError:%v %+v", deadlinesCall.IsError, deadlinesEnv)
	}

	closeBlockedCall, closeBlockedObj := decodeCallToolResult(t, roResps[7])
	if !closeBlockedCall.IsError || closeBlockedObj["code"] != "write_not_permitted" {
		t.Fatalf("read-only close-month = isError:%v %+v, want write_not_permitted", closeBlockedCall.IsError, closeBlockedObj)
	}

	hAfterRO, err := planning.OpenReadOnly(ctx, dbPath)
	if err != nil {
		t.Fatal(err)
	}
	afterROState, err := hAfterRO.StateSummary(ctx)
	_ = hAfterRO.Close()
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(afterROState, beforeState) {
		t.Fatalf("read-only C7 MCP session mutated HouseholdState!\nbefore=%+v\nafter =%+v", beforeState, afterROState)
	}

	// 2. planfi mcp --allow-writes permits all 4 close ops and maps duplicate close-month to already_exists.
	rwResps := runMCPSession(t, []string{"--db", dbPath, "mcp", "--allow-writes"},
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"planfi_ops_catalog","arguments":{"domain":"close"}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"close-month","request":{"month":"2026-05","asOf":"2026-06-02","actorEntityId":"alex"}}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"close-month","request":{"month":"2026-06","asOf":"2026-07-02","actorEntityId":"alex"}}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"close-month","request":{"month":"2026-06","asOf":"2026-07-03","actorEntityId":"alex"}}}}`,
		`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"monthly-close-status","request":{"month":"2026-06","asOf":"2026-07-02"}}}}`,
		`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"net-worth-bridge","request":{"fromCloseMonth":"2026-05","toCloseMonth":"2026-06"}}}}`,
		`{"jsonrpc":"2.0","id":8,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"household-deadlines","request":{"from":"2026-06-01","through":"2026-12-31","asOf":"2026-06-15"}}}}`,
	)
	if len(rwResps) != 8 {
		t.Fatalf("allow-writes C7 MCP session got %d responses, want 8", len(rwResps))
	}
	rwCatCall, rwCatObj := decodeCallToolResult(t, rwResps[1])
	if rwCatCall.IsError || rwCatObj["count"] != float64(14) {
		t.Fatalf("allow-writes close catalog = isError:%v %+v, want count=14", rwCatCall.IsError, rwCatObj)
	}
	for _, idx := range []int{2, 3} {
		closeCall, closeEnv := decodeCallToolResult(t, rwResps[idx])
		if closeCall.IsError || closeEnv["result"].(map[string]any)["revision"] != "1" {
			t.Fatalf("allow-writes close-month[%d] failed: %+v", idx, closeEnv)
		}
	}
	dupCall, dupObj := decodeCallToolResult(t, rwResps[4])
	if !dupCall.IsError || dupObj["code"] != "already_exists" {
		t.Fatalf("allow-writes duplicate close-month = isError:%v %+v, want already_exists", dupCall.IsError, dupObj)
	}
	closedStatusCall, closedStatusEnv := decodeCallToolResult(t, rwResps[5])
	if closedStatusCall.IsError || closedStatusEnv["result"].(map[string]any)["status"] != planning.MonthlyCloseStatusClosed {
		t.Fatalf("allow-writes monthly-close-status = isError:%v %+v, want closed", closedStatusCall.IsError, closedStatusEnv)
	}
	rwBridgeCall, rwBridgeEnv := decodeCallToolResult(t, rwResps[6])
	if rwBridgeCall.IsError || rwBridgeEnv["result"].(map[string]any)["reconciledToCent"] != true || rwBridgeEnv["result"].(map[string]any)["fromCloseMonth"] != "2026-05" {
		t.Fatalf("allow-writes net-worth-bridge(saved-close) = isError:%v %+v", rwBridgeCall.IsError, rwBridgeEnv)
	}
	rwDeadlinesCall, rwDeadlinesEnv := decodeCallToolResult(t, rwResps[7])
	if rwDeadlinesCall.IsError || rwDeadlinesEnv["result"].(map[string]any)["from"] != "2026-06-01" {
		t.Fatalf("allow-writes household-deadlines = isError:%v %+v", rwDeadlinesCall.IsError, rwDeadlinesEnv)
	}

	hAfterRW, err := planning.OpenReadOnly(ctx, dbPath)
	if err != nil {
		t.Fatal(err)
	}
	afterRWState, err := hAfterRW.StateSummary(ctx)
	_ = hAfterRW.Close()
	if err != nil {
		t.Fatal(err)
	}
	if afterRWState.MonthlyCloses.Count != 2 {
		t.Fatalf("MonthlyCloses.Count = %d, want 2", afterRWState.MonthlyCloses.Count)
	}
}

func TestEvaluateMCPAccessPolicy(t *testing.T) {
	// Zero value of mcpAccessMode must fail closed.
	var zeroMode mcpAccessMode
	if zeroMode != mcpAccessDenyWrite {
		t.Fatalf("zero mcpAccessMode = %v, want mcpAccessDenyWrite", zeroMode)
	}

	// Exhaustiveness guard: every registered action-dependent operation in the catalog
	// must have an explicit read-only predicate in mcpActionDependentReadOnlyPredicates.
	for _, op := range listOperations(catalogFilter{Access: "action-dependent"}) {
		if _, ok := mcpActionDependentReadOnlyPredicates[op.Name]; !ok {
			t.Fatalf("registered action-dependent op %q missing predicate in mcpActionDependentReadOnlyPredicates", op.Name)
		}
	}

	mkOp := func(name, access string) operationDefinition {
		return operationDefinition{operationInfo: operationInfo{Name: name, HouseholdAccess: access}}
	}

	cases := []struct {
		name   string
		op     operationDefinition
		req    string
		wantRO mcpAccessMode
		wantRW mcpAccessMode
	}{
		{
			name:   "none_access",
			op:     mkOp("forecast", "none"),
			req:    `{}`,
			wantRO: mcpAccessAllowReadOnly,
			wantRW: mcpAccessAllowReadOnly,
		},
		{
			name:   "read_access",
			op:     mkOp("household-state", "read"),
			req:    `{}`,
			wantRO: mcpAccessAllowReadOnly,
			wantRW: mcpAccessAllowReadOnly,
		},
		{
			name:   "write_stage_change_proposal",
			op:     mkOp("stage-change-proposal", "write"),
			req:    `{}`,
			wantRO: mcpAccessAllowProposalStaging,
			wantRW: mcpAccessAllowWrite,
		},
		{
			name:   "write_canonical_op",
			op:     mkOp("save-entry", "write"),
			req:    `{}`,
			wantRO: mcpAccessDenyWrite,
			wantRW: mcpAccessAllowWrite,
		},
		{
			name:   "use_budget_cash_status",
			op:     mkOp("use-budget-cash", "action-dependent"),
			req:    `{"scenario":"default","action":"status"}`,
			wantRO: mcpAccessAllowReadOnly,
			wantRW: mcpAccessAllowReadOnly,
		},
		{
			name:   "use_budget_cash_link",
			op:     mkOp("use-budget-cash", "action-dependent"),
			req:    `{"scenario":"default","action":"link"}`,
			wantRO: mcpAccessDenyWrite,
			wantRW: mcpAccessAllowWrite,
		},
		{
			name:   "use_budget_cash_copy",
			op:     mkOp("use-budget-cash", "action-dependent"),
			req:    `{"scenario":"default","action":"copy"}`,
			wantRO: mcpAccessDenyWrite,
			wantRW: mcpAccessAllowWrite,
		},
		{
			name:   "use_budget_cash_unlink",
			op:     mkOp("use-budget-cash", "action-dependent"),
			req:    `{"scenario":"default","action":"unlink"}`,
			wantRO: mcpAccessDenyWrite,
			wantRW: mcpAccessAllowWrite,
		},
		{
			name:   "use_budget_cash_omitted_action",
			op:     mkOp("use-budget-cash", "action-dependent"),
			req:    `{"scenario":"default"}`,
			wantRO: mcpAccessDenyWrite,
			wantRW: mcpAccessAllowWrite,
		},
		{
			name:   "use_budget_cash_duplicate_key_smuggling",
			op:     mkOp("use-budget-cash", "action-dependent"),
			req:    `{"scenario":"default","action":"link","action":"status"}`,
			wantRO: mcpAccessDenyWrite,
			wantRW: mcpAccessAllowWrite,
		},
		{
			name:   "use_budget_cash_malformed_json",
			op:     mkOp("use-budget-cash", "action-dependent"),
			req:    `{"scenario":"default","action":"status"`,
			wantRO: mcpAccessDenyWrite,
			wantRW: mcpAccessAllowWrite,
		},
		{
			name:   "ingest_normalized_batch_dry_run_true",
			op:     mkOp("ingest-normalized-batch", "action-dependent"),
			req:    `{"sourceId":"src-1","dryRun":true}`,
			wantRO: mcpAccessAllowReadOnly,
			wantRW: mcpAccessAllowReadOnly,
		},
		{
			name:   "ingest_normalized_batch_dry_run_false",
			op:     mkOp("ingest-normalized-batch", "action-dependent"),
			req:    `{"sourceId":"src-1","dryRun":false}`,
			wantRO: mcpAccessDenyWrite,
			wantRW: mcpAccessAllowWrite,
		},
		{
			name:   "ingest_normalized_batch_dry_run_omitted",
			op:     mkOp("ingest-normalized-batch", "action-dependent"),
			req:    `{"sourceId":"src-1"}`,
			wantRO: mcpAccessDenyWrite,
			wantRW: mcpAccessAllowWrite,
		},
		{
			name:   "ingest_normalized_batch_dry_run_string_true",
			op:     mkOp("ingest-normalized-batch", "action-dependent"),
			req:    `{"sourceId":"src-1","dryRun":"true"}`,
			wantRO: mcpAccessDenyWrite,
			wantRW: mcpAccessAllowWrite,
		},
		{
			name:   "ingest_normalized_batch_dry_run_number_one",
			op:     mkOp("ingest-normalized-batch", "action-dependent"),
			req:    `{"sourceId":"src-1","dryRun":1}`,
			wantRO: mcpAccessDenyWrite,
			wantRW: mcpAccessAllowWrite,
		},
		{
			name:   "ingest_normalized_batch_dry_run_null",
			op:     mkOp("ingest-normalized-batch", "action-dependent"),
			req:    `{"sourceId":"src-1","dryRun":null}`,
			wantRO: mcpAccessDenyWrite,
			wantRW: mcpAccessAllowWrite,
		},
		{
			name:   "ingest_normalized_batch_duplicate_key_smuggling",
			op:     mkOp("ingest-normalized-batch", "action-dependent"),
			req:    `{"sourceId":"src-1","dryRun":false,"dryRun":true}`,
			wantRO: mcpAccessDenyWrite,
			wantRW: mcpAccessAllowWrite,
		},
		{
			name:   "ingest_normalized_batch_duplicate_true_keys",
			op:     mkOp("ingest-normalized-batch", "action-dependent"),
			req:    `{"sourceId":"src-1","dryRun":true,"dryRun":true}`,
			wantRO: mcpAccessDenyWrite,
			wantRW: mcpAccessAllowWrite,
		},
		{
			name:   "ingest_normalized_batch_malformed_json",
			op:     mkOp("ingest-normalized-batch", "action-dependent"),
			req:    `{"sourceId":"src-1","dryRun":true`,
			wantRO: mcpAccessDenyWrite,
			wantRW: mcpAccessAllowWrite,
		},
		{
			name:   "ingest_normalized_batch_trailing_document",
			op:     mkOp("ingest-normalized-batch", "action-dependent"),
			req:    `{"sourceId":"src-1","dryRun":true}{}`,
			wantRO: mcpAccessDenyWrite,
			wantRW: mcpAccessAllowWrite,
		},
		{
			name:   "ingest_normalized_batch_non_object_array",
			op:     mkOp("ingest-normalized-batch", "action-dependent"),
			req:    `[true]`,
			wantRO: mcpAccessDenyWrite,
			wantRW: mcpAccessAllowWrite,
		},
		{
			name:   "ingest_normalized_batch_empty_bytes",
			op:     mkOp("ingest-normalized-batch", "action-dependent"),
			req:    ``,
			wantRO: mcpAccessDenyWrite,
			wantRW: mcpAccessAllowWrite,
		},
		{
			name:   "unregistered_action_dependent_op_fails_closed_read_only",
			op:     mkOp("unregistered-action-op", "action-dependent"),
			req:    `{"action":"status","dryRun":true}`,
			wantRO: mcpAccessDenyWrite,
			wantRW: mcpAccessAllowWrite,
		},
		{
			name:   "unrecognized_household_access_empty_fails_closed",
			op:     mkOp("household-state", ""),
			req:    `{}`,
			wantRO: mcpAccessDenyWrite,
			wantRW: mcpAccessDenyWrite,
		},
		{
			name:   "unrecognized_household_access_bogus_fails_closed",
			op:     mkOp("household-state", "admin"),
			req:    `{}`,
			wantRO: mcpAccessDenyWrite,
			wantRW: mcpAccessDenyWrite,
		},
		{
			name:   "unrecognized_household_access_uppercase_fails_closed",
			op:     mkOp("household-state", "READ"),
			req:    `{}`,
			wantRO: mcpAccessDenyWrite,
			wantRW: mcpAccessDenyWrite,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := evaluateMCPAccessPolicy(tc.op, []byte(tc.req), false, false, false); got != tc.wantRO {
				t.Errorf("evaluateMCPAccessPolicy(%+v, %q, false, false, false) = %v, want %v", tc.op, tc.req, got, tc.wantRO)
			}
			if got := evaluateMCPAccessPolicy(tc.op, []byte(tc.req), true, false, false); got != tc.wantRW {
				t.Errorf("evaluateMCPAccessPolicy(%+v, %q, true, false, false) = %v, want %v", tc.op, tc.req, got, tc.wantRW)
			}
		})
	}

	// Verify evaluateMCPAccessPolicy under an active non-full visibility ceiling
	// (even if allowWrites=true were ever passed defensively, ceiling fails closed).
	ceilingCases := []struct {
		name string
		op   operationDefinition
		req  string
		want mcpAccessMode
	}{
		{"stateless_none_allowed", mkOp("forecast", "none"), `{}`, mcpAccessAllowReadOnly},
		{"policy_enforced_household_graph_allowed", mkOp("household-graph", "read"), `{}`, mcpAccessAllowReadOnly},
		{"policy_enforced_audit_log_allowed", mkOp("audit-log", "read"), `{}`, mcpAccessAllowReadOnly},
		{"policy_enforced_export_packet_allowed", mkOp("export-packet", "read"), `{}`, mcpAccessAllowReadOnly},
		{"unscoped_read_denied", mkOp("household-state", "read"), `{}`, mcpAccessDenyUnscopedRead},
		{"unscoped_list_denied", mkOp("list-investment-accounts", "read"), `{}`, mcpAccessDenyUnscopedRead},
		{"write_stage_change_proposal_denied", mkOp("stage-change-proposal", "write"), `{}`, mcpAccessDenyWrite},
		{"write_canonical_denied", mkOp("save-entry", "write"), `{}`, mcpAccessDenyWrite},
		{"action_dep_use_budget_cash_status_denied_unscoped", mkOp("use-budget-cash", "action-dependent"), `{"scenario":"default","action":"status"}`, mcpAccessDenyUnscopedRead},
		{"action_dep_use_budget_cash_link_denied_write", mkOp("use-budget-cash", "action-dependent"), `{"scenario":"default","action":"link"}`, mcpAccessDenyWrite},
		{"action_dep_ingest_dry_run_true_denied_unscoped", mkOp("ingest-normalized-batch", "action-dependent"), `{"sourceId":"s1","dryRun":true}`, mcpAccessDenyUnscopedRead},
		{"action_dep_ingest_dry_run_false_denied_write", mkOp("ingest-normalized-batch", "action-dependent"), `{"sourceId":"s1","dryRun":false}`, mcpAccessDenyWrite},
		{"unrecognized_access_denied_write", mkOp("household-graph", "bogus"), `{}`, mcpAccessDenyWrite},
	}
	for _, tc := range ceilingCases {
		t.Run("ceiling_"+tc.name, func(t *testing.T) {
			if got := evaluateMCPAccessPolicy(tc.op, []byte(tc.req), false, false, true); got != tc.want {
				t.Errorf("evaluateMCPAccessPolicy(%+v, %q, false, false, true) = %v, want %v", tc.op, tc.req, got, tc.want)
			}
			if got := evaluateMCPAccessPolicy(tc.op, []byte(tc.req), true, false, true); got != tc.want {
				t.Errorf("evaluateMCPAccessPolicy(%+v, %q, true, false, true) = %v, want %v", tc.op, tc.req, got, tc.want)
			}
		})
	}

	// Verify catalog permission helper aligns with fail-closed policy semantics.
	catalogCases := []struct {
		opName      string
		access      string
		wantRO      bool
		wantRW      bool
		wantCeiling bool
	}{
		{"forecast", "none", true, true, true},
		{"household-graph", "read", true, true, true},
		{"audit-log", "read", true, true, true},
		{"export-packet", "read", true, true, true},
		{"household-state", "read", true, true, false},
		{"stage-change-proposal", "write", true, true, false},
		{"save-data-source", "write", false, true, false},
		{"use-budget-cash", "action-dependent", true, true, false},
		{"ingest-normalized-batch", "action-dependent", true, true, false},
		{"unregistered-action-op", "action-dependent", false, true, false},
		{"household-state", "unknown", false, false, false},
		{"household-state", "", false, false, false},
	}
	for _, tc := range catalogCases {
		if got := mcpOperationPermittedInCatalog(tc.opName, tc.access, false, false, false); got != tc.wantRO {
			t.Errorf("mcpOperationPermittedInCatalog(%q, %q, false, false, false) = %v, want %v", tc.opName, tc.access, got, tc.wantRO)
		}
		if got := mcpOperationPermittedInCatalog(tc.opName, tc.access, true, false, false); got != tc.wantRW {
			t.Errorf("mcpOperationPermittedInCatalog(%q, %q, true, false, false) = %v, want %v", tc.opName, tc.access, got, tc.wantRW)
		}
		if got := mcpOperationPermittedInCatalog(tc.opName, tc.access, false, false, true); got != tc.wantCeiling {
			t.Errorf("mcpOperationPermittedInCatalog(%q, %q, false, false, true) = %v, want %v", tc.opName, tc.access, got, tc.wantCeiling)
		}
		if got := mcpOperationPermittedInCatalog(tc.opName, tc.access, true, false, true); got != tc.wantCeiling {
			t.Errorf("mcpOperationPermittedInCatalog(%q, %q, true, false, true) = %v, want %v", tc.opName, tc.access, got, tc.wantCeiling)
		}
	}
}

func TestMCPA1SourcesDomainControls(t *testing.T) {
	requireSQLite(t)
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "mcp-a1-sources.sqlite")

	hSeed, err := planning.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	if _, err := hSeed.SaveDataSource(ctx, planning.SaveDataSourceRequest{
		EffectiveAt: "2026-06-01",
		Payload: planning.DataSource{
			ID:               "mcp-checking",
			Name:             "MCP Checking Source",
			Kind:             planning.DataSourceKindAggregator,
			SupportedDomains: []planning.DataSourceDomain{planning.DataSourceDomainBalances, planning.DataSourceDomainTransactions},
			ValuationPolicy:  planning.ValuationPolicyObserved,
			Bindings: []planning.AccountSourceBinding{
				{
					TargetRef:         "bank:checking",
					ExternalAccountID: "mcp-ext-1",
					BankAccountKind:   planning.BankAccountKindDeposit,
					SupportedDomains:  []planning.DataSourceDomain{planning.DataSourceDomainBalances, planning.DataSourceDomainTransactions},
					DomainAuthority: map[planning.DataSourceDomain]int{
						planning.DataSourceDomainBalances:     10,
						planning.DataSourceDomainTransactions: 10,
					},
				},
			},
		},
	}); err != nil {
		t.Fatalf("SaveDataSource: %v", err)
	}
	if err := hSeed.Close(); err != nil {
		t.Fatalf("close seed db: %v", err)
	}

	beforeBytes, err := os.ReadFile(dbPath)
	if err != nil {
		t.Fatalf("read seed sqlite bytes: %v", err)
	}

	hInit, err := planning.OpenReadOnly(ctx, dbPath)
	if err != nil {
		t.Fatalf("open read-only initial: %v", err)
	}
	beforeState, err := hInit.StateSummary(ctx)
	_ = hInit.Close()
	if err != nil {
		t.Fatalf("StateSummary(before): %v", err)
	}

	// 1. Default read-only planfi mcp:
	//    - preserves exact 7 curated MCP tool names unchanged,
	//    - catalogs 4 sources ops by default (3 read + action-dependent ingest-normalized-batch) and marks
	//      ingest-normalized-batch permitted=true (and the 3 write ops permitted=false) with includeWriteOps:true,
	//    - catalogs both use-budget-cash and ingest-normalized-batch under access:"action-dependent",
	//    - executes get-data-source, list-data-sources, assess-source-coverage, and ingest-normalized-batch(dryRun:true)
	//      via mode=ro with dryRun:true/applied:false/appliedCount:0 and bit-identical HouseholdState.Digest & SQLite bytes,
	//    - rejects save-data-source, archive-data-source, record-sync-coverage, and non-boolean/false/omitted/duplicate/malformed
	//      ingest-normalized-batch requests with write_not_permitted, exact mcpWriteBlockedMessage, and zero mutation.
	roResps := runMCPSession(t, []string{"--db", dbPath, "mcp"},
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"planfi_ops_catalog","arguments":{"domain":"sources"}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"planfi_ops_catalog","arguments":{"domain":"sources","includeWriteOps":true}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"planfi_ops_catalog","arguments":{"access":"action-dependent"}}}`,
		`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"get-data-source","request":{"id":"mcp-checking"}}}}`,
		`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"list-data-sources","request":{"domain":"transactions"}}}}`,
		`{"jsonrpc":"2.0","id":8,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"assess-source-coverage","request":{"asOf":"2026-06-15","evaluatedAt":"2026-06-15T12:00:00Z"}}}}`,
		`{"jsonrpc":"2.0","id":9,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"ingest-normalized-batch","request":{"sourceId":"mcp-checking","dryRun":true,"bankTransactions":[{"externalRecordId":"tx-ro","targetRef":"bank:checking","status":"pending","effectiveDate":"2026-06-15","amount":{"currency":"USD","amount":"-5.00"},"payee":"Coffee","observedAt":"2026-06-15T12:00:00Z"}]}}}}`,
		`{"jsonrpc":"2.0","id":10,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"save-data-source","request":{"effectiveAt":"2026-06-15","payload":{"id":"blocked-src","name":"Blocked","kind":"manual","supportedDomains":["transactions"],"valuationPolicy":"manual_attested"}}}}}`,
		`{"jsonrpc":"2.0","id":11,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"archive-data-source","request":{"id":"mcp-checking","effectiveAt":"2026-06-15","expectedRevision":"1"}}}}`,
		`{"jsonrpc":"2.0","id":12,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"record-sync-coverage","request":{"sourceId":"mcp-checking","domain":"transactions","targetRef":"bank:checking","status":"no_activity","lastSyncedAt":"2026-06-15T12:00:00Z"}}}}`,
		`{"jsonrpc":"2.0","id":13,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"ingest-normalized-batch","request":{"sourceId":"mcp-checking","dryRun":false,"bankTransactions":[{"externalRecordId":"tx-ro-false","targetRef":"bank:checking","status":"pending","effectiveDate":"2026-06-15","amount":{"currency":"USD","amount":"-5.00"},"payee":"Coffee","observedAt":"2026-06-15T12:00:00Z"}]}}}}`,
		`{"jsonrpc":"2.0","id":14,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"ingest-normalized-batch","request":{"sourceId":"mcp-checking","bankTransactions":[{"externalRecordId":"tx-ro-omit","targetRef":"bank:checking","status":"pending","effectiveDate":"2026-06-15","amount":{"currency":"USD","amount":"-5.00"},"payee":"Coffee","observedAt":"2026-06-15T12:00:00Z"}]}}}}`,
		`{"jsonrpc":"2.0","id":15,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"ingest-normalized-batch","request":{"sourceId":"mcp-checking","dryRun":"true","bankTransactions":[{"externalRecordId":"tx-ro-str","targetRef":"bank:checking","status":"pending","effectiveDate":"2026-06-15","amount":{"currency":"USD","amount":"-5.00"},"payee":"Coffee","observedAt":"2026-06-15T12:00:00Z"}]}}}}`,
		`{"jsonrpc":"2.0","id":16,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"ingest-normalized-batch","request":{"sourceId":"mcp-checking","dryRun":1,"bankTransactions":[{"externalRecordId":"tx-ro-num","targetRef":"bank:checking","status":"pending","effectiveDate":"2026-06-15","amount":{"currency":"USD","amount":"-5.00"},"payee":"Coffee","observedAt":"2026-06-15T12:00:00Z"}]}}}}`,
		`{"jsonrpc":"2.0","id":17,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"ingest-normalized-batch","request":{"sourceId":"mcp-checking","dryRun":null,"bankTransactions":[{"externalRecordId":"tx-ro-null","targetRef":"bank:checking","status":"pending","effectiveDate":"2026-06-15","amount":{"currency":"USD","amount":"-5.00"},"payee":"Coffee","observedAt":"2026-06-15T12:00:00Z"}]}}}}`,
		`{"jsonrpc":"2.0","id":18,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"ingest-normalized-batch","request":{"sourceId":"mcp-checking","dryRun":false,"dryRun":true,"bankTransactions":[{"externalRecordId":"tx-ro-dup","targetRef":"bank:checking","status":"pending","effectiveDate":"2026-06-15","amount":{"currency":"USD","amount":"-5.00"},"payee":"Coffee","observedAt":"2026-06-15T12:00:00Z"}]}}}}`,
		`{"jsonrpc":"2.0","id":19,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"ingest-normalized-batch","request":[true]}}}`,
	)
	if len(roResps) != 19 {
		t.Fatalf("read-only A1 MCP session got %d responses, want 19", len(roResps))
	}

	listRaw, _ := json.Marshal(roResps[1].Result)
	var listRes mcp.ListToolsResult
	if err := json.Unmarshal(listRaw, &listRes); err != nil {
		t.Fatalf("decode tools/list: %v", err)
	}
	gotTools := make([]string, len(listRes.Tools))
	for i, tool := range listRes.Tools {
		gotTools[i] = tool.Name
	}
	slices.Sort(gotTools)
	wantTools := []string{
		"planfi_guide",
		"planfi_household_review",
		"planfi_opportunity_brief",
		"planfi_ops_catalog",
		"planfi_ops_sample",
		"planfi_ops_schema",
		"planfi_run_op",
	}
	if !slices.Equal(gotTools, wantTools) {
		t.Fatalf("curated MCP tools = %v, want exact unchanged 7 tools %v", gotTools, wantTools)
	}

	roCatCall, roCatObj := decodeCallToolResult(t, roResps[2])
	if roCatCall.IsError || roCatObj["count"] != float64(4) {
		t.Fatalf("read-only sources catalog = isError:%v %+v, want count=4", roCatCall.IsError, roCatObj)
	}
	roAllCatCall, roAllCatObj := decodeCallToolResult(t, roResps[3])
	if roAllCatCall.IsError || roAllCatObj["count"] != float64(7) {
		t.Fatalf("read-only sources catalog(includeWrites) = isError:%v %+v, want count=7", roAllCatCall.IsError, roAllCatObj)
	}
	permittedByOp := map[string]bool{}
	accessByOp := map[string]string{}
	for _, rawOp := range roAllCatObj["operations"].([]any) {
		opObj := rawOp.(map[string]any)
		name := opObj["name"].(string)
		permittedByOp[name] = opObj["permitted"].(bool)
		accessByOp[name] = opObj["householdAccess"].(string)
	}
	wantPermitted := map[string]bool{
		"get-data-source":         true,
		"list-data-sources":       true,
		"assess-source-coverage":  true,
		"ingest-normalized-batch": true,
		"save-data-source":        false,
		"archive-data-source":     false,
		"record-sync-coverage":    false,
	}
	for opName, want := range wantPermitted {
		if permittedByOp[opName] != want {
			t.Errorf("read-only sources catalog permitted[%s] = %v, want %v", opName, permittedByOp[opName], want)
		}
	}
	if accessByOp["ingest-normalized-batch"] != "action-dependent" {
		t.Fatalf("ingest-normalized-batch householdAccess = %q, want action-dependent", accessByOp["ingest-normalized-batch"])
	}

	actDepCall, actDepObj := decodeCallToolResult(t, roResps[4])
	if actDepCall.IsError {
		t.Fatalf("access=action-dependent catalog error: %+v", actDepObj)
	}
	actDepNames := map[string]bool{}
	for _, rawOp := range actDepObj["operations"].([]any) {
		opObj := rawOp.(map[string]any)
		if opObj["householdAccess"] != "action-dependent" || opObj["permitted"] != true {
			t.Fatalf("unexpected action-dependent catalog entry: %+v", opObj)
		}
		actDepNames[opObj["name"].(string)] = true
	}
	for _, wantName := range []string{"use-budget-cash", "ingest-normalized-batch"} {
		if !actDepNames[wantName] {
			t.Fatalf("access=action-dependent catalog missing %q: %+v", wantName, actDepNames)
		}
	}

	getCall, getEnv := decodeCallToolResult(t, roResps[5])
	if getCall.IsError || getEnv["result"].(map[string]any)["revision"] != "1" {
		t.Fatalf("read-only get-data-source = isError:%v %+v", getCall.IsError, getEnv)
	}
	listCall, listEnv := decodeCallToolResult(t, roResps[6])
	if listCall.IsError || len(listEnv["result"].([]any)) != 1 {
		t.Fatalf("read-only list-data-sources = isError:%v %+v", listCall.IsError, listEnv)
	}
	assessCall, assessEnv := decodeCallToolResult(t, roResps[7])
	if assessCall.IsError || assessEnv["result"].(map[string]any)["asOf"] != "2026-06-15" {
		t.Fatalf("read-only assess-source-coverage = isError:%v %+v", assessCall.IsError, assessEnv)
	}

	dryCall, dryEnv := decodeCallToolResult(t, roResps[8])
	if dryCall.IsError {
		t.Fatalf("read-only ingest-normalized-batch(dryRun:true) failed: %+v", dryEnv)
	}
	dryRes := dryEnv["result"].(map[string]any)
	if dryRes["dryRun"] != true || dryRes["applied"] != false || dryRes["appliedCount"] != float64(0) || dryRes["ready"] != true {
		t.Fatalf("read-only ingest-normalized-batch(dryRun:true) result = %+v, want dryRun=true applied=false appliedCount=0 ready=true", dryRes)
	}

	blockedChecks := []struct {
		idx int
		op  string
	}{
		{9, "save-data-source"},
		{10, "archive-data-source"},
		{11, "record-sync-coverage"},
		{12, "ingest-normalized-batch"},
		{13, "ingest-normalized-batch"},
		{14, "ingest-normalized-batch"},
		{15, "ingest-normalized-batch"},
		{16, "ingest-normalized-batch"},
		{17, "ingest-normalized-batch"},
		{18, "ingest-normalized-batch"},
	}
	for _, bc := range blockedChecks {
		blockedCall, blockedObj := decodeCallToolResult(t, roResps[bc.idx])
		if !blockedCall.IsError || blockedObj["code"] != "write_not_permitted" || blockedObj["operation"] != bc.op || blockedObj["message"] != mcpWriteBlockedMessage {
			t.Fatalf("read-only blocked op[%d] (%s) = isError:%v %+v, want write_not_permitted with exact mcpWriteBlockedMessage", bc.idx, bc.op, blockedCall.IsError, blockedObj)
		}
	}

	afterROBytes, err := os.ReadFile(dbPath)
	if err != nil {
		t.Fatalf("read sqlite bytes after read-only A1 session: %v", err)
	}
	if !bytes.Equal(beforeBytes, afterROBytes) {
		t.Fatal("read-only A1 MCP session (including dryRun:true) mutated SQLite database bytes")
	}

	hAfterRO, err := planning.OpenReadOnly(ctx, dbPath)
	if err != nil {
		t.Fatal(err)
	}
	afterROState, err := hAfterRO.StateSummary(ctx)
	_ = hAfterRO.Close()
	if err != nil {
		t.Fatal(err)
	}
	if afterROState.Digest != beforeState.Digest || !reflect.DeepEqual(afterROState, beforeState) {
		t.Fatalf("read-only A1 MCP session mutated HouseholdState!\nbefore=%+v\nafter =%+v", beforeState, afterROState)
	}

	// Layer-1 fail-closed before store open & mode=ro non-creation on missing SQLite file.
	missingDB := filepath.Join(t.TempDir(), "missing-a1.sqlite")
	missingResps := runMCPSession(t, []string{"--db", missingDB, "mcp"},
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"ingest-normalized-batch","request":{"sourceId":"mcp-checking","dryRun":false}}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"ingest-normalized-batch","request":{"sourceId":"mcp-checking","dryRun":true}}}}`,
	)
	missFalseCall, missFalseObj := decodeCallToolResult(t, missingResps[0])
	if !missFalseCall.IsError || missFalseObj["code"] != "write_not_permitted" || missFalseObj["message"] != mcpWriteBlockedMessage {
		t.Fatalf("missingDB dryRun:false = isError:%v %+v, want Layer-1 write_not_permitted before store open", missFalseCall.IsError, missFalseObj)
	}
	missTrueCall, _ := decodeCallToolResult(t, missingResps[1])
	if !missTrueCall.IsError {
		t.Fatal("expected error running dryRun:true against missing SQLite DB in read-only MCP")
	}
	if _, statErr := os.Stat(missingDB); !os.IsNotExist(statErr) {
		t.Fatalf("read-only MCP ingest-normalized-batch created missing SQLite file: statErr=%v", statErr)
	}

	// 2. planfi mcp --allow-writes permits all 4 write ops and preserves exact 7 curated tools.
	rwResps := runMCPSession(t, []string{"--db", dbPath, "mcp", "--allow-writes"},
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"planfi_ops_catalog","arguments":{"domain":"sources"}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"save-data-source","request":{"effectiveAt":"2026-06-05","payload":{"id":"mcp-manual","name":"MCP Manual Feed","kind":"manual","supportedDomains":["prices"],"valuationPolicy":"manual_attested"}}}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"record-sync-coverage","request":{"sourceId":"mcp-checking","domain":"transactions","targetRef":"bank:checking","status":"complete","coveredFrom":"2026-06-01","coveredThrough":"2026-06-15","lastSyncedAt":"2026-06-15T12:00:00Z","newRecordCount":1,"effectiveAt":"2026-06-15"}}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"ingest-normalized-batch","request":{"sourceId":"mcp-checking","importedAt":"2026-06-15T12:05:00Z","effectiveAt":"2026-06-15","bankTransactions":[{"externalRecordId":"tx-mcp-1","targetRef":"bank:checking","status":"posted","effectiveDate":"2026-06-14","amount":{"currency":"USD","amount":"-21.05"},"payee":"MCP Grocer","observedAt":"2026-06-15T12:00:00Z"}]}}}}`,
		`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"archive-data-source","request":{"id":"mcp-manual","effectiveAt":"2026-06-20","expectedRevision":"1"}}}}`,
	)
	if len(rwResps) != 6 {
		t.Fatalf("allow-writes A1 MCP session got %d responses, want 6", len(rwResps))
	}
	rwCatCall, rwCatObj := decodeCallToolResult(t, rwResps[1])
	if rwCatCall.IsError || rwCatObj["count"] != float64(7) {
		t.Fatalf("allow-writes sources catalog = isError:%v %+v, want count=7", rwCatCall.IsError, rwCatObj)
	}
	saveCall, saveEnv := decodeCallToolResult(t, rwResps[2])
	if saveCall.IsError || saveEnv["result"].(map[string]any)["revision"] != "1" {
		t.Fatalf("allow-writes save-data-source failed: %+v", saveEnv)
	}
	covCall, covEnv := decodeCallToolResult(t, rwResps[3])
	if covCall.IsError || covEnv["result"].(map[string]any)["revision"] != "1" {
		t.Fatalf("allow-writes record-sync-coverage failed: %+v", covEnv)
	}
	ingCall, ingEnv := decodeCallToolResult(t, rwResps[4])
	if ingCall.IsError || ingEnv["result"].(map[string]any)["applied"] != true {
		t.Fatalf("allow-writes ingest-normalized-batch failed: %+v", ingEnv)
	}
	archCall, archEnv := decodeCallToolResult(t, rwResps[5])
	if archCall.IsError || archEnv["result"].(map[string]any)["status"] != "tombstoned" {
		t.Fatalf("allow-writes archive-data-source failed: %+v", archEnv)
	}
}

func TestMCPGoalsDomainReadOnlyWriteGatingAndC6Staging(t *testing.T) {
	requireSQLite(t)
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "mcp-goals-c10.sqlite")
	cfg := Config{}

	// Seed synthetic entities, one active goal, one planned life event, and one active baseline plan.
	runCLI := func(stdin string, args ...string) {
		t.Helper()
		var out bytes.Buffer
		var in bytes.Buffer
		in.WriteString(stdin)
		fullArgs := append([]string{"--db", dbPath, "--json"}, args...)
		if err := cfg.Run(ctx, fullArgs, &in, &out); err != nil {
			t.Fatalf("%v failed: %v\nout=%s", args, err, out.String())
		}
	}
	runCLI(`{"effectiveAt":"2026-06-01","payload":{"id":"alex","kind":"person","displayName":"Alex Rivera"}}`, "ops", "save-household-entity")
	runCLI(`{"effectiveAt":"2026-06-01","payload":{"id":"maya","kind":"person","displayName":"Maya Rivera"}}`, "ops", "save-household-entity")
	runCLI(`{"effectiveAt":"2026-06-01","actorEntityId":"alex","payload":{"id":"goal-college-2034","name":"Synthetic Tuition","category":"education","status":"active","priority":"important","priorityRank":1,"cadence":"one_time","targetAmount":{"status":"known","value":{"currency":"USD","amount":"100000.00"}},"targetAmountBasis":"nominal","targetDate":"2034-09-01","flexibility":{"amountFlexibility":"flexible","timingFlexibility":"fixed"},"ownerEntityIds":["alex"],"beneficiaryEntityIds":["maya"],"fundingSources":[{"sourceKind":"dedicated_cash_override","sourceRef":"college-529-synth","allocationBps":10000,"plannedMonthlyContribution":{"currency":"USD","amount":"500.00"},"expectedAnnualReturnBps":600,"overrideBalance":{"currency":"USD","amount":"40000.00"}}]}}`, "ops", "save-household-goal")
	runCLI(`{"effectiveAt":"2026-06-01","actorEntityId":"alex","payload":{"id":"ev-parental-leave-2027","name":"Parental Leave","kind":"parental_leave","status":"planned","eventDate":"2027-01-01","endDate":"2027-04-30","affectedEntityIds":["alex"],"affectedGoalIds":["goal-college-2034"],"impacts":{"monthlyIncomeDelta":{"status":"known","value":{"currency":"USD","amount":"-2000.00"}},"taxTreatment":"not_applicable"}}}`, "ops", "save-life-event")
	runCLI(`{"effectiveAt":"2026-06-01","actorEntityId":"alex","payload":{"id":"default","name":"Rivera Baseline Plan","status":"active","bindings":{"budgetCashMode":"none","bindAllActiveGoals":true,"bindAllPlannedLifeEvents":true,"incomeSource":"assumption_only","expenseSource":"assumption_only"},"assumptions":{"assumptionsReviewedAt":"2026-06-01","maxAssumptionAgeDays":180,"maxObservationAgeDays":45,"horizonMonths":120,"inflationBps":250,"expectedReturnsBps":{"cashBps":400,"taxableBrokerageBps":700,"education529Bps":600},"assumedMonthlyIncome":{"currency":"USD","amount":"12000.00"},"assumedMonthlyExpenses":{"currency":"USD","amount":"8000.00"},"assumedMonthlyDebtService":{"currency":"USD","amount":"1500.00"}}}}`, "ops", "save-baseline-plan")

	beforeBytes, err := os.ReadFile(dbPath)
	if err != nil {
		t.Fatalf("read sqlite bytes before read-only goals session: %v", err)
	}
	hBefore, err := planning.OpenReadOnly(ctx, dbPath)
	if err != nil {
		t.Fatal(err)
	}
	beforeState, err := hBefore.StateSummary(ctx)
	_ = hBefore.Close()
	if err != nil {
		t.Fatal(err)
	}

	wantCuratedTools := []string{
		"planfi_guide",
		"planfi_household_review",
		"planfi_opportunity_brief",
		"planfi_ops_catalog",
		"planfi_ops_sample",
		"planfi_ops_schema",
		"planfi_run_op",
	}

	// 1. Default read-only MCP session (no --allow-writes):
	//    - exact 7 curated tools (zero new tool names)
	//    - all 9 read ops in domain goals succeed via mode=ro
	//    - all 6 write ops in domain goals fail closed with write_not_permitted and zero DB mutation
	roResps := runMCPSession(t, []string{"--db", dbPath, "mcp"},
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"planfi_ops_catalog","arguments":{"domain":"goals"}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"planfi_ops_catalog","arguments":{"domain":"goals","includeWriteOps":true}}}`,
		// 9 read ops in domain goals:
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"get-household-goal","request":{"id":"goal-college-2034"}}}}`,
		`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"list-household-goals","request":{}}}}`,
		`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"get-life-event","request":{"id":"ev-parental-leave-2027"}}}}`,
		`{"jsonrpc":"2.0","id":8,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"list-life-events","request":{}}}}`,
		`{"jsonrpc":"2.0","id":9,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"compose-life-events","request":{"asOf":"2026-06-15","horizonMonths":24}}}}`,
		`{"jsonrpc":"2.0","id":10,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"get-baseline-plan","request":{"planId":"default"}}}}`,
		`{"jsonrpc":"2.0","id":11,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"list-baseline-plan-revisions","request":{"planId":"default"}}}}`,
		`{"jsonrpc":"2.0","id":12,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"evaluate-baseline-plan","request":{"planId":"default","asOf":"2026-06-15"}}}}`,
		`{"jsonrpc":"2.0","id":13,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"evaluate-goal-feasibility","request":{"planId":"default","asOf":"2026-06-15"}}}}`,
		// 6 write ops in domain goals (all must fail closed with write_not_permitted):
		`{"jsonrpc":"2.0","id":14,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"save-household-goal","request":{"effectiveAt":"2026-06-15","payload":{"id":"goal-blocked","name":"Blocked","category":"discretionary","status":"active","priority":"aspirational","cadence":"one_time","targetAmount":{"status":"known","value":{"currency":"USD","amount":"1000.00"}},"flexibility":{"amountFlexibility":"fixed","timingFlexibility":"fixed"}}}}}}`,
		`{"jsonrpc":"2.0","id":15,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"archive-household-goal","request":{"id":"goal-college-2034","effectiveAt":"2026-06-15","expectedRevision":"1"}}}}`,
		`{"jsonrpc":"2.0","id":16,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"save-life-event","request":{"effectiveAt":"2026-06-15","payload":{"id":"ev-blocked","name":"Blocked","kind":"relocation","status":"planned","eventDate":"2027-01-01","impacts":{"taxTreatment":"not_applicable"}}}}}}`,
		`{"jsonrpc":"2.0","id":17,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"archive-life-event","request":{"id":"ev-parental-leave-2027","effectiveAt":"2026-06-15","expectedRevision":"1"}}}}`,
		`{"jsonrpc":"2.0","id":18,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"save-baseline-plan","request":{"effectiveAt":"2026-06-15","payload":{"id":"blocked-plan","name":"Blocked","status":"active","bindings":{"budgetCashMode":"none","incomeSource":"assumption_only","expenseSource":"assumption_only"},"assumptions":{"assumptionsReviewedAt":"2026-06-15","horizonMonths":60}}}}}}`,
		`{"jsonrpc":"2.0","id":19,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"archive-baseline-plan","request":{"id":"default","effectiveAt":"2026-06-15","expectedRevision":"1"}}}}`,
	)
	if len(roResps) != 19 {
		t.Fatalf("read-only goals MCP session got %d responses, want 19", len(roResps))
	}

	// (a) Verify exact 7 curated tools.
	listRaw, _ := json.Marshal(roResps[1].Result)
	var listRes mcp.ListToolsResult
	if err := json.Unmarshal(listRaw, &listRes); err != nil {
		t.Fatalf("decode tools/list: %v", err)
	}
	gotTools := make([]string, len(listRes.Tools))
	for i, tool := range listRes.Tools {
		gotTools[i] = tool.Name
	}
	slices.Sort(gotTools)
	if !reflect.DeepEqual(gotTools, wantCuratedTools) {
		t.Fatalf("curated MCP tools = %v, want exact %v", gotTools, wantCuratedTools)
	}

	// Verify goals catalog in read-only mode: 9 read ops by default, 15 ops with includeWriteOps:true.
	catDefaultCall, catDefaultObj := decodeCallToolResult(t, roResps[2])
	if catDefaultCall.IsError || catDefaultObj["count"] != float64(9) {
		t.Fatalf("read-only default goals catalog = isError:%v %+v, want count=9", catDefaultCall.IsError, catDefaultObj)
	}
	for _, rawOp := range catDefaultObj["operations"].([]any) {
		opObj := rawOp.(map[string]any)
		if opObj["householdAccess"] != "read" || opObj["permitted"] != true {
			t.Fatalf("unexpected default read-only goals catalog entry: %+v", opObj)
		}
	}
	catAllCall, catAllObj := decodeCallToolResult(t, roResps[3])
	if catAllCall.IsError || catAllObj["count"] != float64(15) {
		t.Fatalf("read-only includeWriteOps goals catalog = isError:%v %+v, want count=15", catAllCall.IsError, catAllObj)
	}
	for _, rawOp := range catAllObj["operations"].([]any) {
		opObj := rawOp.(map[string]any)
		wantPerm := opObj["householdAccess"] == "read"
		if opObj["permitted"] != wantPerm {
			t.Fatalf("goals catalog op %s (access=%v) permitted=%v, want %v", opObj["name"], opObj["householdAccess"], opObj["permitted"], wantPerm)
		}
	}

	// (b) Verify all 9 goals read ops succeeded in default read-only mode.
	readOps := []struct {
		idx int
		op  string
	}{
		{4, "get-household-goal"},
		{5, "list-household-goals"},
		{6, "get-life-event"},
		{7, "list-life-events"},
		{8, "compose-life-events"},
		{9, "get-baseline-plan"},
		{10, "list-baseline-plan-revisions"},
		{11, "evaluate-baseline-plan"},
		{12, "evaluate-goal-feasibility"},
	}
	for _, rc := range readOps {
		callRes, envObj := decodeCallToolResult(t, roResps[rc.idx])
		if callRes.IsError || envObj["operation"] != rc.op {
			t.Fatalf("read-only goals op[%d] (%s) failed: isError=%v %+v", rc.idx, rc.op, callRes.IsError, envObj)
		}
	}

	// (c) Verify all 6 goals write ops failed closed with write_not_permitted.
	writeOps := []struct {
		idx int
		op  string
	}{
		{13, "save-household-goal"},
		{14, "archive-household-goal"},
		{15, "save-life-event"},
		{16, "archive-life-event"},
		{17, "save-baseline-plan"},
		{18, "archive-baseline-plan"},
	}
	for _, wc := range writeOps {
		callRes, errObj := decodeCallToolResult(t, roResps[wc.idx])
		if !callRes.IsError || errObj["code"] != "write_not_permitted" || errObj["operation"] != wc.op || errObj["message"] != mcpWriteBlockedMessage {
			t.Fatalf("read-only blocked goals op[%d] (%s) = isError:%v %+v, want write_not_permitted", wc.idx, wc.op, callRes.IsError, errObj)
		}
	}

	// Zero DB mutation check (byte-for-byte + HouseholdState digest).
	afterROBytes, err := os.ReadFile(dbPath)
	if err != nil {
		t.Fatalf("read sqlite bytes after read-only goals session: %v", err)
	}
	if !bytes.Equal(beforeBytes, afterROBytes) {
		t.Fatal("read-only goals MCP session mutated SQLite database bytes")
	}
	hAfterRO, err := planning.OpenReadOnly(ctx, dbPath)
	if err != nil {
		t.Fatal(err)
	}
	afterROState, err := hAfterRO.StateSummary(ctx)
	_ = hAfterRO.Close()
	if err != nil {
		t.Fatal(err)
	}
	if afterROState.Digest != beforeState.Digest || !reflect.DeepEqual(afterROState, beforeState) {
		t.Fatalf("read-only goals MCP session mutated HouseholdState!\nbefore=%+v\nafter =%+v", beforeState, afterROState)
	}

	// Layer-1 fail-closed on non-existent SQLite file (zero DB creation).
	missingDB := filepath.Join(t.TempDir(), "missing-goals.sqlite")
	missingResps := runMCPSession(t, []string{"--db", missingDB, "mcp"},
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"save-baseline-plan","request":{"effectiveAt":"2026-06-15","payload":{"id":"default","name":"Blocked","status":"active","bindings":{"budgetCashMode":"none","incomeSource":"assumption_only","expenseSource":"assumption_only"},"assumptions":{"assumptionsReviewedAt":"2026-06-15","horizonMonths":60}}}}}}`,
	)
	missCall, missObj := decodeCallToolResult(t, missingResps[0])
	if !missCall.IsError || missObj["code"] != "write_not_permitted" || missObj["message"] != mcpWriteBlockedMessage {
		t.Fatalf("missingDB save-baseline-plan = isError:%v %+v, want write_not_permitted", missCall.IsError, missObj)
	}
	if _, statErr := os.Stat(missingDB); !os.IsNotExist(statErr) {
		t.Fatalf("read-only MCP save-baseline-plan created missing SQLite file: statErr=%v", statErr)
	}

	// (d) Read-only MCP agent stages a C6 ChangeProposal with save-household-goal + save-baseline-plan
	//     without mutating canonical tables, while commit-change-proposal remains blocked.
	stageC10Req := `{"id":"prop-c10-mcp","title":"Stage C10 goal and baseline plan updates","proposedBy":"agent:mcp-readonly","effectiveAt":"2026-06-16","operations":[{"op":"save-household-goal","targetRef":{"domain":"household-goal","keyParts":["goal-staged-2030"]},"payload":{"id":"goal-staged-2030","name":"Staged Emergency Reserve","category":"emergency_reserve","status":"active","priority":"essential","cadence":"one_time","targetAmount":{"status":"known","value":{"currency":"USD","amount":"30000.00"}},"flexibility":{"amountFlexibility":"fixed","timingFlexibility":"fixed"}}},{"op":"save-baseline-plan","targetRef":{"domain":"baseline-plan","keyParts":["staged-plan"]},"payload":{"id":"staged-plan","name":"Staged Alternate Plan","status":"active","bindings":{"budgetCashMode":"none","bindAllActiveGoals":true,"incomeSource":"assumption_only","expenseSource":"assumption_only"},"assumptions":{"assumptionsReviewedAt":"2026-06-16","horizonMonths":60,"inflationBps":250,"expectedReturnsBps":{"cashBps":400}}}}]}`
	stageResps := runMCPSession(t, []string{"--db", dbPath, "mcp"},
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"stage-change-proposal","request":`+stageC10Req+`}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"get-household-goal","request":{"id":"goal-staged-2030"}}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"get-baseline-plan","request":{"planId":"staged-plan"}}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"commit-change-proposal","request":{"id":"prop-c10-mcp","expectedRevision":"1","approvedBy":["alex"],"actorEntityId":"alex","effectiveAt":"2026-06-17"}}}}`,
	)
	if len(stageResps) != 5 {
		t.Fatalf("read-only C10 staging MCP session got %d responses, want 5", len(stageResps))
	}
	stageCall, stageEnv := decodeCallToolResult(t, stageResps[1])
	if stageCall.IsError {
		t.Fatalf("read-only stage-change-proposal for C10 failed: %+v", stageEnv)
	}
	stageRes := stageEnv["result"].(map[string]any)
	stageDiff := stageRes["diffPreview"].(map[string]any)
	if stageDiff["valid"] != true || stageDiff["operationCount"] != float64(2) {
		t.Fatalf("unexpected staged C10 diffPreview: %+v", stageDiff)
	}
	// Canonical tables must remain untouched before commit.
	stagedGoalCall, stagedGoalErr := decodeCallToolResult(t, stageResps[2])
	if !stagedGoalCall.IsError || stagedGoalErr["code"] != "not_found" {
		t.Fatalf("canonical get-household-goal for staged goal = isError:%v %+v, want not_found", stagedGoalCall.IsError, stagedGoalErr)
	}
	stagedPlanCall, stagedPlanErr := decodeCallToolResult(t, stageResps[3])
	if !stagedPlanCall.IsError || stagedPlanErr["code"] != "not_found" {
		t.Fatalf("canonical get-baseline-plan for staged plan = isError:%v %+v, want not_found", stagedPlanCall.IsError, stagedPlanErr)
	}
	commitBlockedCall, commitBlockedErr := decodeCallToolResult(t, stageResps[4])
	if !commitBlockedCall.IsError || commitBlockedErr["code"] != "write_not_permitted" {
		t.Fatalf("read-only commit-change-proposal = isError:%v %+v, want write_not_permitted", commitBlockedCall.IsError, commitBlockedErr)
	}
	hAfterStage, err := planning.OpenReadOnly(ctx, dbPath)
	if err != nil {
		t.Fatal(err)
	}
	afterStageState, err := hAfterStage.StateSummary(ctx)
	_ = hAfterStage.Close()
	if err != nil {
		t.Fatal(err)
	}
	if afterStageState.HouseholdGoals != beforeState.HouseholdGoals ||
		afterStageState.HouseholdLifeEvents != beforeState.HouseholdLifeEvents ||
		afterStageState.BaselinePlans != beforeState.BaselinePlans ||
		afterStageState.ChangeProposals == beforeState.ChangeProposals {
		t.Fatalf("read-only stage-change-proposal mutated canonical C10 domains or failed to advance ChangeProposals!\nbefore=%+v\nafter =%+v", beforeState, afterStageState)
	}

	// (e) --allow-writes preserves exact 7 curated tools, permits committing the staged C6 proposal,
	//     and permits all 6 goals write ops.
	rwResps := runMCPSession(t, []string{"--db", dbPath, "mcp", "--allow-writes"},
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"planfi_ops_catalog","arguments":{"domain":"goals"}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"commit-change-proposal","request":{"id":"prop-c10-mcp","expectedRevision":"1","approvedBy":["alex"],"actorEntityId":"alex","effectiveAt":"2026-06-17"}}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"save-household-goal","request":{"effectiveAt":"2026-06-18","payload":{"id":"goal-rw-2031","name":"RW Goal","category":"discretionary","status":"active","priority":"aspirational","cadence":"one_time","targetAmount":{"status":"known","value":{"currency":"USD","amount":"5000.00"}},"flexibility":{"amountFlexibility":"fixed","timingFlexibility":"fixed"}}}}}}`,
		`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"save-life-event","request":{"effectiveAt":"2026-06-18","payload":{"id":"ev-rw-2028","name":"RW Event","kind":"relocation","status":"planned","eventDate":"2028-01-01","impacts":{"taxTreatment":"not_applicable"}}}}}}`,
		`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"save-baseline-plan","request":{"effectiveAt":"2026-06-18","payload":{"id":"rw-plan","name":"RW Plan","status":"active","bindings":{"budgetCashMode":"none","incomeSource":"assumption_only","expenseSource":"assumption_only"},"assumptions":{"assumptionsReviewedAt":"2026-06-18","horizonMonths":48}}}}}}`,
		`{"jsonrpc":"2.0","id":8,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"archive-life-event","request":{"id":"ev-rw-2028","effectiveAt":"2026-06-19","expectedRevision":"1"}}}}`,
		`{"jsonrpc":"2.0","id":9,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"archive-household-goal","request":{"id":"goal-rw-2031","effectiveAt":"2026-06-19","expectedRevision":"1"}}}}`,
		`{"jsonrpc":"2.0","id":10,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"archive-baseline-plan","request":{"id":"rw-plan","effectiveAt":"2026-06-19","expectedRevision":"1"}}}}`,
	)
	if len(rwResps) != 10 {
		t.Fatalf("allow-writes goals MCP session got %d responses, want 10", len(rwResps))
	}
	rwListRaw, _ := json.Marshal(rwResps[1].Result)
	var rwListRes mcp.ListToolsResult
	if err := json.Unmarshal(rwListRaw, &rwListRes); err != nil {
		t.Fatalf("decode allow-writes tools/list: %v", err)
	}
	if len(rwListRes.Tools) != 7 {
		t.Fatalf("allow-writes tools/list len = %d, want 7", len(rwListRes.Tools))
	}
	rwCatCall, rwCatObj := decodeCallToolResult(t, rwResps[2])
	if rwCatCall.IsError || rwCatObj["count"] != float64(15) {
		t.Fatalf("allow-writes goals catalog = isError:%v %+v, want count=15", rwCatCall.IsError, rwCatObj)
	}
	for _, tc := range []struct {
		idx int
		op  string
	}{
		{3, "commit-change-proposal"},
		{4, "save-household-goal"},
		{5, "save-life-event"},
		{6, "save-baseline-plan"},
		{7, "archive-life-event"},
		{8, "archive-household-goal"},
		{9, "archive-baseline-plan"},
	} {
		callRes, envObj := decodeCallToolResult(t, rwResps[tc.idx])
		if callRes.IsError || envObj["operation"] != tc.op {
			t.Fatalf("allow-writes %s failed: isError=%v %+v", tc.op, callRes.IsError, envObj)
		}
	}
}

func ptrUSD(cents int64) *planning.USD {
	v := planning.USDFromCents(cents)
	return &v
}

func TestMCPTaxDomainReadOnlyAndWriteControls(t *testing.T) {
	requireSQLite(t)
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "mcp-tax.sqlite")
	cfg := Config{}

	runCLI := func(stdin string, args ...string) {
		t.Helper()
		var out bytes.Buffer
		var in bytes.Buffer
		in.WriteString(stdin)
		fullArgs := append([]string{"--db", dbPath, "--json"}, args...)
		if err := cfg.Run(ctx, fullArgs, &in, &out); err != nil {
			t.Fatalf("%v failed: %v\nout=%s", args, err, out.String())
		}
	}
	runCLI(`{"effectiveAt":"2026-01-01","payload":{"id":"alex","kind":"person","displayName":"Alex Rivera"}}`, "ops", "save-household-entity")
	runCLI(`{"effectiveAt":"2025-01-01","payload":{"id":"cedar-lp","kind":"private_business","name":"Cedar Ventures LP","valuationUsd":{"currency":"USD","amount":"146200.75"},"valuedAsOf":"2026-06-15"}}`, "ops", "save-other-asset")
	runCLI(`{"effectiveAt":"2026-06-15","payload":{"id":"doc-k1-2026","kind":"k1","title":"Cedar Ventures LP 2026 K-1","uri":"file:///demo/secret-local-path/cedar-k1-2026.pdf","sha256":"`+strings.Repeat("a", 64)+`","effectiveDate":"2026-06-15","taxYear":2026,"linkedRefs":["other:cedar-lp"]}}`, "ops", "save-document-ref")
	runCLI(`{"effectiveAt":"2026-06-15","actorEntityId":"alex","payload":{"taxYear":2026,"filingStatus":"married_joint","priorYearSafeHarbor":{"returnFiled":true,"totalTax":{"currency":"USD","amount":"40000.00"},"agi":{"currency":"USD","amount":"150000.01"}},"carryforwards":{"shortTermCapitalLoss":{"currency":"USD","amount":"0.00"},"longTermCapitalLoss":{"currency":"USD","amount":"2500.00"}},"estimatedTaxPayments":[{"id":"q1","jurisdiction":"federal","quarter":1,"paymentDate":"2026-04-15","amount":{"currency":"USD","amount":"3000.00"}}],"withholdingSnapshots":[{"id":"w2-alex","source":"w2","jurisdiction":"federal","asOf":"2026-06-15","taxWithheld":{"currency":"USD","amount":"18500.00"}}],"estimatedCurrentYearFederalTax":{"currency":"USD","amount":"52000.00"},"documentRefIds":["doc-k1-2026"]}}`, "ops", "save-tax-year-position")
	runCLI(`{"effectiveAt":"2026-06-15","actorEntityId":"alex","payload":{"id":"k1-cedar-2026","assetId":"cedar-lp","taxYear":2026,"entityForm":"partnership_1065","status":"final","activityType":"non_passive","items":{"ordinaryBusinessIncome":{"currency":"USD","amount":"48250.50"},"distributions":{"currency":"USD","amount":"35000.00"},"federalTaxWithheld":{"currency":"USD","amount":"1500.00"}},"capitalAccount":{"method":"tax_basis","beginningCapital":{"currency":"USD","amount":"125000.00"},"contributions":{"currency":"USD","amount":"0.00"},"currentYearNetIncomeLoss":{"currency":"USD","amount":"48250.50"},"distributions":{"currency":"USD","amount":"35000.00"},"endingCapital":{"currency":"USD","amount":"138250.50"}},"documentRefIds":["doc-k1-2026"]}}`, "ops", "save-private-business-k1")

	beforeBytes, err := os.ReadFile(dbPath)
	if err != nil {
		t.Fatalf("read sqlite bytes before read-only tax session: %v", err)
	}
	hBefore, err := planning.OpenReadOnly(ctx, dbPath)
	if err != nil {
		t.Fatal(err)
	}
	beforeState, err := hBefore.StateSummary(ctx)
	_ = hBefore.Close()
	if err != nil {
		t.Fatal(err)
	}

	wantCuratedTools := []string{
		"planfi_guide",
		"planfi_household_review",
		"planfi_opportunity_brief",
		"planfi_ops_catalog",
		"planfi_ops_sample",
		"planfi_ops_schema",
		"planfi_run_op",
	}

	// 1. Default read-only MCP session (without --allow-writes):
	//    - exact 7 curated tools
	//    - domain tax exposes 5 reads by default and 9 ops with includeWriteOps:true
	//    - all 5 tax read ops succeed via mode=ro; project-tax-year-position is strictly URI-free
	//    - all 4 tax write ops fail closed with write_not_permitted and zero DB mutation
	roResps := runMCPSession(t, []string{"--db", dbPath, "mcp"},
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"planfi_ops_catalog","arguments":{"domain":"tax"}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"planfi_ops_catalog","arguments":{"domain":"tax","includeWriteOps":true}}}`,
		// 5 read ops:
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"get-tax-year-position","request":{"taxYear":2026}}}}`,
		`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"list-tax-year-positions","request":{}}}}`,
		`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"get-private-business-k1","request":{"id":"k1-cedar-2026"}}}}`,
		`{"jsonrpc":"2.0","id":8,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"list-private-business-k1s","request":{"taxYear":2026}}}}`,
		`{"jsonrpc":"2.0","id":9,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"project-tax-year-position","request":{"taxYear":2026,"asOf":"2026-12-31"}}}}`,
		// 4 write ops (must fail closed):
		`{"jsonrpc":"2.0","id":10,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"save-tax-year-position","request":{"effectiveAt":"2026-07-01","payload":{"taxYear":2025,"filingStatus":"married_joint"}}}}}`,
		`{"jsonrpc":"2.0","id":11,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"archive-tax-year-position","request":{"taxYear":2026,"effectiveAt":"2026-12-31","expectedRevision":"1"}}}}`,
		`{"jsonrpc":"2.0","id":12,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"save-private-business-k1","request":{"effectiveAt":"2026-07-01","payload":{"id":"k1-blocked","assetId":"cedar-lp","taxYear":2025,"entityForm":"partnership_1065","status":"final","activityType":"non_passive","items":{}}}}}}`,
		`{"jsonrpc":"2.0","id":13,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"archive-private-business-k1","request":{"id":"k1-cedar-2026","effectiveAt":"2026-12-31","expectedRevision":"1"}}}}`,
	)
	if len(roResps) != 13 {
		t.Fatalf("read-only tax MCP session got %d responses, want 13", len(roResps))
	}

	listRaw, _ := json.Marshal(roResps[1].Result)
	var listRes mcp.ListToolsResult
	if err := json.Unmarshal(listRaw, &listRes); err != nil {
		t.Fatalf("decode tools/list: %v", err)
	}
	gotTools := make([]string, len(listRes.Tools))
	for i, tool := range listRes.Tools {
		gotTools[i] = tool.Name
	}
	slices.Sort(gotTools)
	if !reflect.DeepEqual(gotTools, wantCuratedTools) {
		t.Fatalf("curated MCP tools = %v, want exact %v", gotTools, wantCuratedTools)
	}

	catDefaultCall, catDefaultObj := decodeCallToolResult(t, roResps[2])
	if catDefaultCall.IsError || catDefaultObj["count"] != float64(5) {
		t.Fatalf("read-only default tax catalog = isError:%v %+v, want count=5", catDefaultCall.IsError, catDefaultObj)
	}
	for _, rawOp := range catDefaultObj["operations"].([]any) {
		opObj := rawOp.(map[string]any)
		if opObj["householdAccess"] != "read" || opObj["permitted"] != true {
			t.Fatalf("unexpected default read-only tax catalog entry: %+v", opObj)
		}
	}
	catAllCall, catAllObj := decodeCallToolResult(t, roResps[3])
	if catAllCall.IsError || catAllObj["count"] != float64(9) {
		t.Fatalf("read-only includeWriteOps tax catalog = isError:%v %+v, want count=9", catAllCall.IsError, catAllObj)
	}
	for _, rawOp := range catAllObj["operations"].([]any) {
		opObj := rawOp.(map[string]any)
		wantPerm := opObj["householdAccess"] == "read"
		if opObj["permitted"] != wantPerm {
			t.Fatalf("tax catalog op %s (access=%v) permitted=%v, want %v", opObj["name"], opObj["householdAccess"], opObj["permitted"], wantPerm)
		}
	}

	for _, rc := range []struct {
		idx int
		op  string
	}{
		{4, "get-tax-year-position"},
		{5, "list-tax-year-positions"},
		{6, "get-private-business-k1"},
		{7, "list-private-business-k1s"},
		{8, "project-tax-year-position"},
	} {
		callRes, envObj := decodeCallToolResult(t, roResps[rc.idx])
		if callRes.IsError || envObj["operation"] != rc.op {
			t.Fatalf("read-only tax op[%d] (%s) failed: isError=%v %+v", rc.idx, rc.op, callRes.IsError, envObj)
		}
		if rc.op == "project-tax-year-position" {
			rawText := callRes.Content[0].Text
			if strings.Contains(rawText, "file:///") || strings.Contains(rawText, `"uri"`) || strings.Contains(rawText, "secret-local-path") {
				t.Fatalf("MCP project-tax-year-position leaked local URI: %s", rawText)
			}
			resObj := envObj["result"].(map[string]any)
			docs := resObj["documents"].([]any)
			if len(docs) != 1 || docs[0].(map[string]any)["id"] != "doc-k1-2026" {
				t.Fatalf("MCP project-tax-year-position documents = %+v, want [doc-k1-2026]", docs)
			}
		}
	}

	for _, wc := range []struct {
		idx int
		op  string
	}{
		{9, "save-tax-year-position"},
		{10, "archive-tax-year-position"},
		{11, "save-private-business-k1"},
		{12, "archive-private-business-k1"},
	} {
		callRes, errObj := decodeCallToolResult(t, roResps[wc.idx])
		if !callRes.IsError || errObj["code"] != "write_not_permitted" || errObj["operation"] != wc.op || errObj["message"] != mcpWriteBlockedMessage {
			t.Fatalf("read-only blocked tax op[%d] (%s) = isError:%v %+v, want write_not_permitted", wc.idx, wc.op, callRes.IsError, errObj)
		}
	}

	afterROBytes, err := os.ReadFile(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(beforeBytes, afterROBytes) {
		t.Fatal("read-only tax MCP session mutated SQLite database bytes")
	}
	hAfterRO, err := planning.OpenReadOnly(ctx, dbPath)
	if err != nil {
		t.Fatal(err)
	}
	afterROState, err := hAfterRO.StateSummary(ctx)
	_ = hAfterRO.Close()
	if err != nil {
		t.Fatal(err)
	}
	if afterROState.Digest != beforeState.Digest || !reflect.DeepEqual(afterROState, beforeState) {
		t.Fatalf("read-only tax MCP session mutated HouseholdState!\nbefore=%+v\nafter =%+v", beforeState, afterROState)
	}

	// Layer-1 fail-closed on non-existent SQLite DB file (zero DB creation).
	missingDB := filepath.Join(t.TempDir(), "missing-tax.sqlite")
	missingResps := runMCPSession(t, []string{"--db", missingDB, "mcp"},
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"save-tax-year-position","request":{"effectiveAt":"2026-06-15","payload":{"taxYear":2026}}}}}`,
	)
	missCall, missObj := decodeCallToolResult(t, missingResps[0])
	if !missCall.IsError || missObj["code"] != "write_not_permitted" || missObj["message"] != mcpWriteBlockedMessage {
		t.Fatalf("missingDB save-tax-year-position = isError:%v %+v, want write_not_permitted", missCall.IsError, missObj)
	}
	if _, statErr := os.Stat(missingDB); !os.IsNotExist(statErr) {
		t.Fatalf("read-only MCP save-tax-year-position created missing SQLite file: statErr=%v", statErr)
	}

	// 2. Write-enabled MCP session (--allow-writes) permits all 4 tax write ops.
	rwResps := runMCPSession(t, []string{"--db", dbPath, "mcp", "--allow-writes"},
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"planfi_ops_catalog","arguments":{"domain":"tax"}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"save-tax-year-position","request":{"effectiveAt":"2025-12-31","payload":{"taxYear":2025,"filingStatus":"married_joint"}}}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"save-private-business-k1","request":{"effectiveAt":"2026-03-15","payload":{"id":"k1-cedar-2025","assetId":"cedar-lp","taxYear":2025,"entityForm":"partnership_1065","status":"final","activityType":"non_passive","items":{"ordinaryBusinessIncome":{"currency":"USD","amount":"10000.00"}}}}}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"archive-private-business-k1","request":{"id":"k1-cedar-2025","effectiveAt":"2026-07-01","expectedRevision":"1"}}}}`,
		`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"archive-tax-year-position","request":{"taxYear":2025,"effectiveAt":"2026-07-01","expectedRevision":"1"}}}}`,
	)
	if len(rwResps) != 6 {
		t.Fatalf("allow-writes tax MCP session got %d responses, want 6", len(rwResps))
	}
	rwCatCall, rwCatObj := decodeCallToolResult(t, rwResps[1])
	if rwCatCall.IsError || rwCatObj["count"] != float64(9) {
		t.Fatalf("allow-writes tax catalog = isError:%v %+v, want count=9", rwCatCall.IsError, rwCatObj)
	}
	for _, tc := range []struct {
		idx int
		op  string
	}{
		{2, "save-tax-year-position"},
		{3, "save-private-business-k1"},
		{4, "archive-private-business-k1"},
		{5, "archive-tax-year-position"},
	} {
		callRes, envObj := decodeCallToolResult(t, rwResps[tc.idx])
		if callRes.IsError || envObj["operation"] != tc.op {
			t.Fatalf("allow-writes %s failed: isError=%v %+v", tc.op, callRes.IsError, envObj)
		}
	}
}

func TestMCPReconciliationReadOnlyAndWriteControls(t *testing.T) {
	requireSQLite(t)
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "mcp-reconciliation.sqlite")
	cfg := Config{}

	runCLI := func(stdin string, args ...string) {
		t.Helper()
		var out bytes.Buffer
		var in bytes.Buffer
		in.WriteString(stdin)
		fullArgs := append([]string{"--db", dbPath, "--json"}, args...)
		if err := cfg.Run(ctx, fullArgs, &in, &out); err != nil {
			t.Fatalf("%v failed: %v\nout=%s", args, err, out.String())
		}
	}
	runCLI(`{"effectiveAt":"2026-05-01","payload":{"id":"alex","kind":"person","displayName":"Alex Rivera"}}`, "ops", "save-household-entity")
	runCLI(`{"date":"2026-05-01","amount":{"currency":"USD","amount":"15000.00"}}`, "ops", "set-opening-cash")
	runCLI(`{"month":"2026-06","actual":{"currency":"USD","amount":"15000.00"}}`, "ops", "reconcile-month")
	runCLI(`{"bankId":"110","accountId":"0001","destination":"checking","csvMapping":{"dateColumn":"Date","dateFormat":"YYYY-MM-DD","payeeColumn":"Merchant","amountColumn":"Amount","referenceColumn":"Reference","currency":"USD"},"statement":"Date,Merchant,Amount,Reference\r\n2026-06-05,Internal Savings Transfer,-250.00,chk-mcp-1\r\n"}`, "ops", "import-bank-statement")
	runCLI(`{"bankId":"110","accountId":"0002","destination":"savings","csvMapping":{"dateColumn":"Date","dateFormat":"YYYY-MM-DD","payeeColumn":"Merchant","amountColumn":"Amount","referenceColumn":"Reference","currency":"USD"},"statement":"Date,Merchant,Amount,Reference\r\n2026-06-06,Internal Checking Transfer,250.00,sav-mcp-1\r\n"}`, "ops", "import-bank-statement")

	beforeBytes, err := os.ReadFile(dbPath)
	if err != nil {
		t.Fatalf("read sqlite bytes before read-only session: %v", err)
	}
	hBefore, err := planning.OpenReadOnly(ctx, dbPath)
	if err != nil {
		t.Fatal(err)
	}
	beforeState, err := hBefore.StateSummary(ctx)
	_ = hBefore.Close()
	if err != nil {
		t.Fatal(err)
	}

	wantCuratedTools := []string{
		"planfi_guide",
		"planfi_household_review",
		"planfi_opportunity_brief",
		"planfi_ops_catalog",
		"planfi_ops_sample",
		"planfi_ops_schema",
		"planfi_run_op",
	}

	// 1. Default read-only planfi mcp:
	//    - preserves exact 7 curated MCP tool names,
	//    - permits assess-financial-completeness and preview-household-reconciliation via OpenReadOnly with zero DB writes,
	//    - rejects reconcile-household with code:"write_not_permitted" and mcpWriteBlockedMessage with zero DB writes.
	roResps := runMCPSession(t, []string{"--db", dbPath, "mcp"},
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"assess-financial-completeness","request":{"period":{"from":"2026-06-01","through":"2026-06-30"},"asOf":"2026-07-02"}}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"preview-household-reconciliation","request":{"period":{"from":"2026-06-01","through":"2026-06-30"},"asOf":"2026-07-02","actorEntityId":"alex"}}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"reconcile-household","request":{"period":{"from":"2026-06-01","through":"2026-06-30"},"asOf":"2026-07-02","actorEntityId":"alex"}}}}`,
	)
	if len(roResps) != 5 {
		t.Fatalf("read-only reconciliation MCP session got %d responses, want 5", len(roResps))
	}

	listRaw, _ := json.Marshal(roResps[1].Result)
	var listRes mcp.ListToolsResult
	if err := json.Unmarshal(listRaw, &listRes); err != nil {
		t.Fatalf("decode tools/list: %v", err)
	}
	gotTools := make([]string, len(listRes.Tools))
	for i, tool := range listRes.Tools {
		gotTools[i] = tool.Name
	}
	slices.Sort(gotTools)
	if !slices.Equal(gotTools, wantCuratedTools) {
		t.Fatalf("curated MCP tools = %v, want exact 7 tools %v", gotTools, wantCuratedTools)
	}

	compCall, compEnv := decodeCallToolResult(t, roResps[2])
	if compCall.IsError || compEnv["operation"] != "assess-financial-completeness" {
		t.Fatalf("read-only assess-financial-completeness failed: isError=%v %+v", compCall.IsError, compEnv)
	}
	previewCall, previewEnv := decodeCallToolResult(t, roResps[3])
	if previewCall.IsError || previewEnv["operation"] != "preview-household-reconciliation" {
		t.Fatalf("read-only preview-household-reconciliation failed: isError=%v %+v", previewCall.IsError, previewEnv)
	}
	previewResult := previewEnv["result"].(map[string]any)
	if previewResult["dryRun"] != true || previewResult["applied"] != false {
		t.Fatalf("read-only preview-household-reconciliation result = %+v, want dryRun=true applied=false", previewResult)
	}

	blockedCall, blockedObj := decodeCallToolResult(t, roResps[4])
	if !blockedCall.IsError || blockedObj["code"] != "write_not_permitted" || blockedObj["message"] != mcpWriteBlockedMessage {
		t.Fatalf("read-only reconcile-household = isError:%v %+v, want write_not_permitted + %q", blockedCall.IsError, blockedObj, mcpWriteBlockedMessage)
	}

	afterROBytes, err := os.ReadFile(dbPath)
	if err != nil {
		t.Fatalf("read sqlite bytes after read-only session: %v", err)
	}
	if !bytes.Equal(beforeBytes, afterROBytes) {
		t.Fatal("read-only reconciliation MCP session mutated SQLite bytes")
	}
	hAfterRO, err := planning.OpenReadOnly(ctx, dbPath)
	if err != nil {
		t.Fatal(err)
	}
	afterROState, err := hAfterRO.StateSummary(ctx)
	_ = hAfterRO.Close()
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(afterROState, beforeState) {
		t.Fatalf("read-only reconciliation MCP session mutated HouseholdState!\nbefore=%+v\nafter =%+v", beforeState, afterROState)
	}

	// Layer-1 fail-closed on non-existent SQLite file: zero file creation.
	missingDB := filepath.Join(t.TempDir(), "missing-recon.sqlite")
	missingResps := runMCPSession(t, []string{"--db", missingDB, "mcp"},
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"reconcile-household","request":{"period":{"from":"2026-06-01","through":"2026-06-30"},"asOf":"2026-07-02"}}}}`,
	)
	missCall, missObj := decodeCallToolResult(t, missingResps[0])
	if !missCall.IsError || missObj["code"] != "write_not_permitted" || missObj["message"] != mcpWriteBlockedMessage {
		t.Fatalf("missingDB reconcile-household = isError:%v %+v, want write_not_permitted", missCall.IsError, missObj)
	}
	if _, statErr := os.Stat(missingDB); !os.IsNotExist(statErr) {
		t.Fatalf("read-only MCP reconcile-household created missing SQLite file: %v", statErr)
	}

	// 2. planfi mcp --allow-writes permits reconcile-household and applies pairings + exceptions.
	rwResps := runMCPSession(t, []string{"--db", dbPath, "mcp", "--allow-writes"},
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"reconcile-household","request":{"period":{"from":"2026-06-01","through":"2026-06-30"},"asOf":"2026-07-02","actorEntityId":"alex"}}}}`,
	)
	if len(rwResps) != 2 {
		t.Fatalf("allow-writes reconciliation MCP session got %d responses, want 2", len(rwResps))
	}
	applyCall, applyEnv := decodeCallToolResult(t, rwResps[1])
	if applyCall.IsError || applyEnv["operation"] != "reconcile-household" {
		t.Fatalf("allow-writes reconcile-household failed: isError=%v %+v", applyCall.IsError, applyEnv)
	}
	applyRes := applyEnv["result"].(map[string]any)
	if applyRes["dryRun"] != false || applyRes["applied"] != true {
		t.Fatalf("allow-writes reconcile-household result = %+v, want dryRun=false applied=true", applyRes)
	}
	paired := applyRes["bankTransfersPaired"].([]any)
	if len(paired) != 1 {
		t.Fatalf("allow-writes reconcile-household bankTransfersPaired len = %d, want 1", len(paired))
	}
}

func TestMCPEvidenceReadOnlyAndWriteControls(t *testing.T) {
	requireSQLite(t)
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "mcp-evidence.sqlite")
	cfg := Config{}

	runCLI := func(stdin string, args ...string) {
		t.Helper()
		var out bytes.Buffer
		var in bytes.Buffer
		in.WriteString(stdin)
		fullArgs := append([]string{"--db", dbPath, "--json"}, args...)
		if err := cfg.Run(ctx, fullArgs, &in, &out); err != nil {
			t.Fatalf("%v failed: %v\nout=%s", args, err, out.String())
		}
	}

	docSHA := strings.Repeat("a", 64)
	runCLI(`{"effectiveAt":"2026-01-01","payload":{"id":"alex","kind":"person","displayName":"Alex Rivera"}}`, "ops", "save-household-entity")
	runCLI(`{"effectiveAt":"2026-01-01","payload":{"id":"sam","kind":"person","displayName":"Sam Rivera"}}`, "ops", "save-household-entity")
	runCLI(`{"effectiveAt":"2026-06-01","payload":{"id":"term-20y","kind":"term_life","carrier":"Example Mutual","policyNumber":"TL-2026-0099","employerSponsored":false,"insuredEntityId":"alex","ownerEntityId":"alex","coverageAmount":{"currency":"USD","amount":"1500000.00"},"deductible":{"currency":"USD","amount":"500.00"},"annualPremium":{"currency":"USD","amount":"1420.50"},"renewalDate":"2026-06-01","termEndDate":"2046-06-01","beneficiaries":{"primary":[{"entityId":"sam","bps":10000}]}}}`, "ops", "save-insurance-policy")
	runCLI(`{"effectiveAt":"2026-06-15","payload":{"id":"doc-policy-dec-2026","kind":"policy_dec","title":"Policy Declarations 2026","uri":"file:///demo/mcp-evidence-canary.pdf","sha256":"`+docSHA+`","effectiveDate":"2026-06-15","linkedRefs":["policy:term-20y"]}}`, "ops", "save-document-ref")
	runCLI(`{"effectiveAt":"2026-06-15","actorEntityId":"alex","payload":{"id":"ev-cov-1","targetRef":"policy:term-20y","fieldPath":"/coverageUsd","value":{"kind":"usd","usd":{"currency":"USD","amount":"1500000.00"}},"documentRefId":"doc-policy-dec-2026","locator":{"pageStart":1,"section":"Declarations"},"effectiveDate":"2026-06-15","observedAt":"2026-06-15T12:00:00Z","extractionMethod":"ocr_extraction","qualityState":"unverified_extraction","verificationStatus":"unverified"}}`, "ops", "save-evidence-ref")
	runCLI(`{"effectiveAt":"2026-06-15","actorEntityId":"alex","payload":{"id":"ev-prem-1","targetRef":"policy:term-20y","fieldPath":"/annualPremiumUsd","value":{"kind":"usd","usd":{"currency":"USD","amount":"1420.50"}},"documentRefId":"doc-policy-dec-2026","locator":{"pageStart":1,"section":"Premium"},"effectiveDate":"2026-06-15","observedAt":"2026-06-15T12:00:00Z","extractionMethod":"ocr_extraction","qualityState":"unverified_extraction","verificationStatus":"unverified"}}`, "ops", "save-evidence-ref")
	runCLI(`{"effectiveAt":"2026-06-15","actorEntityId":"alex","payload":{"id":"ev-prem-2","targetRef":"policy:term-20y","fieldPath":"/annualPremiumUsd","value":{"kind":"usd","usd":{"currency":"USD","amount":"1766.17"}},"documentRefId":"doc-policy-dec-2026","locator":{"pageStart":2,"section":"Billing"},"effectiveDate":"2026-06-15","observedAt":"2026-06-15T12:05:00Z","extractionMethod":"llm_extraction","qualityState":"unverified_extraction","verificationStatus":"unverified"}}`, "ops", "save-evidence-ref")
	runCLI(`{"id":"intake-seed-1","effectiveAt":"2026-06-15","documentRefId":"doc-policy-dec-2026","documentProfile":"insurance_policy","extractionMethod":"llm_extraction","extractionAgent":"local-v1","completeness":"partial","observedAt":"2026-06-15T12:10:00Z","facts":[{"targetRef":"policy:term-20y","fieldPath":"/deductibleUsd","value":{"kind":"usd","usd":{"currency":"USD","amount":"500.00"}},"effectiveDate":"2026-06-15","locator":{"pageStart":1,"section":"Summary"}}]}`, "ops", "intake-document-extraction")

	beforeBytes, err := os.ReadFile(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	hBefore, err := planning.OpenReadOnly(ctx, dbPath)
	if err != nil {
		t.Fatal(err)
	}
	beforeState, err := hBefore.StateSummary(ctx)
	_ = hBefore.Close()
	if err != nil {
		t.Fatal(err)
	}

	wantCuratedTools := []string{
		"planfi_guide",
		"planfi_household_review",
		"planfi_opportunity_brief",
		"planfi_ops_catalog",
		"planfi_ops_sample",
		"planfi_ops_schema",
		"planfi_run_op",
	}

	// 1. Default read-only planfi mcp:
	//    - preserves exact 7 curated MCP tool names,
	//    - catalog(domain="evidence") defaults to 6 read ops and includes all 11 (5 write permitted=false) with includeWriteOps=true,
	//    - permits all 6 read ops via OpenReadOnly (mode=ro),
	//    - rejects all 5 write ops (including intake-document-extraction with both dryRun:false and dryRun:true) with mcpWriteBlockedMessage and zero DB mutation.
	roResps := runMCPSession(t, []string{"--db", dbPath, "mcp"},
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"planfi_ops_catalog","arguments":{"domain":"evidence"}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"planfi_ops_catalog","arguments":{"domain":"evidence","includeWriteOps":true}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"get-evidence-ref","request":{"id":"ev-cov-1"}}}}`,
		`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"list-evidence-refs","request":{"targetRef":"policy:term-20y"}}}}`,
		`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"assess-evidence-conflicts","request":{"asOf":"2026-06-16","targetRefs":["policy:term-20y"]}}}}`,
		`{"jsonrpc":"2.0","id":8,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"get-extraction-intake","request":{"id":"intake-seed-1"}}}}`,
		`{"jsonrpc":"2.0","id":9,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"list-extraction-intakes","request":{"documentRefId":"doc-policy-dec-2026"}}}}`,
		`{"jsonrpc":"2.0","id":10,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"discover-missing-evidence","request":{"asOf":"2026-06-16","scopes":["insurance_risk"]}}}}`,
		`{"jsonrpc":"2.0","id":11,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"save-evidence-ref","request":{"effectiveAt":"2026-06-16","payload":{"id":"ev-blocked","targetRef":"policy:term-20y","fieldPath":"/coverageUsd","value":{"kind":"usd","usd":{"currency":"USD","amount":"1.00"}},"effectiveDate":"2026-06-16","observedAt":"2026-06-16T00:00:00Z","extractionMethod":"manual_entry","qualityState":"estimated","verificationStatus":"unverified"}}}}}`,
		`{"jsonrpc":"2.0","id":12,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"archive-evidence-ref","request":{"id":"ev-cov-1","effectiveAt":"2026-06-16","expectedRevision":"1"}}}}`,
		`{"jsonrpc":"2.0","id":13,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"verify-evidence-ref","request":{"id":"ev-cov-1","action":"verify","verifiedByEntityId":"alex","verifiedAt":"2026-06-16T09:00:00Z","expectedRevision":"1"}}}}`,
		`{"jsonrpc":"2.0","id":14,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"resolve-evidence-conflict","request":{"targetRef":"policy:term-20y","fieldPath":"/annualPremiumUsd","effectiveDate":"2026-06-15","winningEvidenceId":"ev-prem-1","resolutionPolicy":"human_approval","resolvedByEntityId":"alex","resolvedAt":"2026-06-16T10:00:00Z","reason":"Confirmed","expectedRevisions":{"ev-prem-1":"1","ev-prem-2":"1"}}}}}`,
		`{"jsonrpc":"2.0","id":15,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"intake-document-extraction","request":{"id":"intake-blocked-1","documentRefId":"doc-policy-dec-2026","documentProfile":"insurance_policy","extractionMethod":"llm_extraction","extractionAgent":"local-v1","completeness":"partial","observedAt":"2026-06-16T00:00:00Z","facts":[{"targetRef":"policy:term-20y","fieldPath":"/deductibleUsd","value":{"kind":"usd","usd":{"currency":"USD","amount":"500.00"}},"effectiveDate":"2026-06-16","locator":{"pageStart":1}}],"dryRun":false}}}}`,
		`{"jsonrpc":"2.0","id":16,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"intake-document-extraction","request":{"id":"intake-blocked-2","documentRefId":"doc-policy-dec-2026","documentProfile":"insurance_policy","extractionMethod":"llm_extraction","extractionAgent":"local-v1","completeness":"partial","observedAt":"2026-06-16T00:00:00Z","facts":[{"targetRef":"policy:term-20y","fieldPath":"/deductibleUsd","value":{"kind":"usd","usd":{"currency":"USD","amount":"500.00"}},"effectiveDate":"2026-06-16","locator":{"pageStart":1}}],"dryRun":true}}}}`,
	)
	if len(roResps) != 16 {
		t.Fatalf("read-only evidence MCP session got %d responses, want 16", len(roResps))
	}

	listRaw, _ := json.Marshal(roResps[1].Result)
	var listRes mcp.ListToolsResult
	if err := json.Unmarshal(listRaw, &listRes); err != nil {
		t.Fatalf("decode tools/list: %v", err)
	}
	gotTools := make([]string, len(listRes.Tools))
	for i, tool := range listRes.Tools {
		gotTools[i] = tool.Name
	}
	slices.Sort(gotTools)
	if !slices.Equal(gotTools, wantCuratedTools) {
		t.Fatalf("curated MCP tools = %v, want exact 7 tools %v", gotTools, wantCuratedTools)
	}

	roCatCall, roCatObj := decodeCallToolResult(t, roResps[2])
	if roCatCall.IsError || roCatObj["count"] != float64(6) {
		t.Fatalf("read-only evidence catalog = isError:%v %+v, want count=6", roCatCall.IsError, roCatObj)
	}
	roAllCatCall, roAllCatObj := decodeCallToolResult(t, roResps[3])
	if roAllCatCall.IsError || roAllCatObj["count"] != float64(11) {
		t.Fatalf("read-only evidence catalog(includeWriteOps=true) = isError:%v %+v, want count=11", roAllCatCall.IsError, roAllCatObj)
	}
	for _, rawOp := range roAllCatObj["operations"].([]any) {
		opObj := rawOp.(map[string]any)
		wantPerm := opObj["householdAccess"] == "read"
		if opObj["permitted"] != wantPerm {
			t.Fatalf("read-only evidence catalog op %+v permitted = %v, want %v", opObj["name"], opObj["permitted"], wantPerm)
		}
	}

	for _, rc := range []struct {
		idx int
		op  string
	}{
		{4, "get-evidence-ref"},
		{5, "list-evidence-refs"},
		{6, "assess-evidence-conflicts"},
		{7, "get-extraction-intake"},
		{8, "list-extraction-intakes"},
		{9, "discover-missing-evidence"},
	} {
		callRes, envObj := decodeCallToolResult(t, roResps[rc.idx])
		if callRes.IsError || envObj["operation"] != rc.op {
			t.Fatalf("read-only evidence op[%d] (%s) failed: isError=%v %+v", rc.idx, rc.op, callRes.IsError, envObj)
		}
	}

	for _, wc := range []struct {
		idx int
		op  string
	}{
		{10, "save-evidence-ref"},
		{11, "archive-evidence-ref"},
		{12, "verify-evidence-ref"},
		{13, "resolve-evidence-conflict"},
		{14, "intake-document-extraction"},
		{15, "intake-document-extraction"},
	} {
		callRes, errObj := decodeCallToolResult(t, roResps[wc.idx])
		if !callRes.IsError || errObj["code"] != "write_not_permitted" || errObj["operation"] != wc.op || errObj["message"] != mcpWriteBlockedMessage {
			t.Fatalf("read-only blocked evidence op[%d] (%s) = isError:%v %+v, want write_not_permitted with mcpWriteBlockedMessage", wc.idx, wc.op, callRes.IsError, errObj)
		}
	}

	afterROBytes, err := os.ReadFile(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(beforeBytes, afterROBytes) {
		t.Fatal("read-only evidence MCP session mutated SQLite database bytes")
	}
	hAfterRO, err := planning.OpenReadOnly(ctx, dbPath)
	if err != nil {
		t.Fatal(err)
	}
	afterROState, err := hAfterRO.StateSummary(ctx)
	_ = hAfterRO.Close()
	if err != nil {
		t.Fatal(err)
	}
	if afterROState.Digest != beforeState.Digest || !reflect.DeepEqual(afterROState, beforeState) {
		t.Fatalf("read-only evidence MCP session mutated HouseholdState!\nbefore=%+v\nafter =%+v", beforeState, afterROState)
	}

	// Layer-1 fail-closed on non-existent SQLite file: zero DB file creation.
	missingDB := filepath.Join(t.TempDir(), "missing-evidence.sqlite")
	missingResps := runMCPSession(t, []string{"--db", missingDB, "mcp"},
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"save-evidence-ref","request":{"effectiveAt":"2026-06-16","payload":{"id":"ev-miss","targetRef":"policy:term-20y","fieldPath":"/coverageUsd","value":{"kind":"usd","usd":{"currency":"USD","amount":"1.00"}},"effectiveDate":"2026-06-16","observedAt":"2026-06-16T00:00:00Z","extractionMethod":"manual_entry","qualityState":"estimated","verificationStatus":"unverified"}}}}}`,
	)
	missCall, missObj := decodeCallToolResult(t, missingResps[0])
	if !missCall.IsError || missObj["code"] != "write_not_permitted" || missObj["message"] != mcpWriteBlockedMessage {
		t.Fatalf("missingDB save-evidence-ref = isError:%v %+v, want write_not_permitted", missCall.IsError, missObj)
	}
	if _, statErr := os.Stat(missingDB); !os.IsNotExist(statErr) {
		t.Fatalf("read-only MCP save-evidence-ref created missing SQLite file: statErr=%v", statErr)
	}

	// 2. Write-enabled planfi mcp --allow-writes permits all 5 evidence write ops.
	rwResps := runMCPSession(t, []string{"--db", dbPath, "mcp", "--allow-writes"},
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"planfi_ops_catalog","arguments":{"domain":"evidence"}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"save-evidence-ref","request":{"effectiveAt":"2026-06-16","actorEntityId":"alex","payload":{"id":"ev-rw-1","targetRef":"policy:term-20y","fieldPath":"/termEndDate","value":{"kind":"date","date":"2046-06-01"},"documentRefId":"doc-policy-dec-2026","locator":{"pageStart":1,"section":"Declarations"},"effectiveDate":"2026-06-16","observedAt":"2026-06-16T08:00:00Z","extractionMethod":"ocr_extraction","qualityState":"unverified_extraction","verificationStatus":"unverified"}}}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"verify-evidence-ref","request":{"id":"ev-rw-1","action":"verify","verifiedByEntityId":"alex","verifiedAt":"2026-06-16T09:00:00Z","effectiveAt":"2026-06-16","promoteQualityState":"authoritative_observed","expectedRevision":"1","actorEntityId":"alex"}}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"archive-evidence-ref","request":{"id":"ev-rw-1","effectiveAt":"2026-06-17","expectedRevision":"2","actorEntityId":"alex"}}}}`,
		`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"intake-document-extraction","request":{"id":"intake-rw-1","effectiveAt":"2026-06-16","documentRefId":"doc-policy-dec-2026","documentProfile":"insurance_policy","extractionMethod":"llm_extraction","extractionAgent":"local-v1","completeness":"partial","observedAt":"2026-06-16T09:30:00Z","facts":[{"targetRef":"policy:term-20y","fieldPath":"/carrier","value":{"kind":"string","string":"Example Mutual"},"effectiveDate":"2026-06-16","locator":{"pageStart":1,"section":"Header"}}],"actorEntityId":"alex"}}}}`,
		`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"resolve-evidence-conflict","request":{"targetRef":"policy:term-20y","fieldPath":"/annualPremiumUsd","effectiveDate":"2026-06-15","winningEvidenceId":"ev-prem-1","resolutionPolicy":"human_approval","resolvedByEntityId":"alex","resolvedAt":"2026-06-16T10:00:00Z","effectiveAt":"2026-06-16","promoteQualityState":"authoritative_observed","loserAction":"superseded","reason":"Confirmed against invoice.","expectedRevisions":{"ev-prem-1":"1","ev-prem-2":"1"},"actorEntityId":"alex"}}}}`,
	)
	if len(rwResps) != 7 {
		t.Fatalf("allow-writes evidence MCP session got %d responses, want 7", len(rwResps))
	}
	rwCatCall, rwCatObj := decodeCallToolResult(t, rwResps[1])
	if rwCatCall.IsError || rwCatObj["count"] != float64(11) {
		t.Fatalf("allow-writes evidence catalog = isError:%v %+v, want count=11", rwCatCall.IsError, rwCatObj)
	}
	for _, tc := range []struct {
		idx int
		op  string
	}{
		{2, "save-evidence-ref"},
		{3, "verify-evidence-ref"},
		{4, "archive-evidence-ref"},
		{5, "intake-document-extraction"},
		{6, "resolve-evidence-conflict"},
	} {
		callRes, envObj := decodeCallToolResult(t, rwResps[tc.idx])
		if callRes.IsError || envObj["operation"] != tc.op {
			t.Fatalf("allow-writes %s failed: isError=%v %+v", tc.op, callRes.IsError, envObj)
		}
	}
}

func seedMCPVisibilityCeilingHousehold(t *testing.T) (string, []byte) {
	t.Helper()
	requireSQLite(t)
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "mcp-vis-ceiling.sqlite")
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
	if _, err := h.SetOpeningCash(ctx, "2026-06-01", planning.USDFromCents(125000_00), ""); err != nil {
		t.Fatalf("set opening cash: %v", err)
	}
	for _, ent := range []planning.HouseholdEntity{
		{ID: "alex", Kind: planning.HouseholdEntityPerson, DisplayName: "Alex Rivera"},
		{ID: "rivera-trust", Kind: planning.HouseholdEntityTrust, DisplayName: "Rivera Family Trust"},
	} {
		if _, err := h.SaveHouseholdEntity(ctx, planning.SaveHouseholdEntityRequest{
			EffectiveAt: "2026-06-01",
			Payload:     ent,
		}); err != nil {
			t.Fatalf("save entity %s: %v", ent.ID, err)
		}
	}
	for _, acct := range []planning.InvestmentAccount{
		{
			ID:          "acct-trust-1",
			Name:        "Trust Brokerage",
			Owners:      []string{"Rivera Family Trust"},
			Institution: "Synthetic Custodian",
			Kind:        "brokerage",
			AsOf:        "2026-06-15",
			Balance:     planning.KnownBalance(planning.USDFromCents(250000_37)),
		},
		{
			ID:          "acct-ira-alex",
			Name:        "Alex Traditional IRA",
			Owners:      []string{"Alex Rivera"},
			Institution: "Synthetic Custodian",
			Kind:        "traditional-ira",
			AsOf:        "2026-06-15",
			Balance:     planning.KnownBalance(planning.USDFromCents(412500_63)),
		},
	} {
		if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
			Account: acct,
		}); err != nil {
			t.Fatalf("save investment account %s: %v", acct.ID, err)
		}
	}
	for _, doc := range []planning.DocumentRef{
		{
			ID:            "doc-1099-2026",
			Kind:          planning.DocumentKind1099,
			Title:         "2026 Consolidated 1099",
			URI:           "file:///demo/1099-2026.pdf",
			SHA256:        strings.Repeat("a", 64),
			EffectiveDate: "2026-03-01",
			TaxYear:       2026,
			LinkedRefs:    []planning.AssetRef{"account:acct-trust-1"},
		},
		{
			ID:            "doc-1099-2025",
			Kind:          planning.DocumentKind1099,
			Title:         "2025 Consolidated 1099",
			URI:           "file:///demo/1099-2025.pdf",
			SHA256:        strings.Repeat("b", 64),
			EffectiveDate: "2025-03-01",
			TaxYear:       2025,
			LinkedRefs:    []planning.AssetRef{"account:acct-trust-1"},
		},
		{
			ID:            "doc-policy-dec-2026",
			Kind:          planning.DocumentKindPolicyDec,
			Title:         "2026 Homeowners Policy Dec",
			URI:           "file:///demo/policy-dec-2026.pdf",
			SHA256:        strings.Repeat("c", 64),
			EffectiveDate: "2026-04-01",
			LinkedRefs:    []planning.AssetRef{"entity:alex"},
		},
	} {
		if _, err := h.SaveDocumentRef(ctx, planning.SaveDocumentRefRequest{
			EffectiveAt: doc.EffectiveDate,
			Payload:     doc,
		}); err != nil {
			t.Fatalf("save document %s: %v", doc.ID, err)
		}
	}
	if _, err := h.SaveInsurancePolicy(ctx, planning.SaveInsurancePolicyRequest{
		EffectiveAt: "2026-06-01",
		Payload: planning.InsurancePolicy{
			ID:                "homeowners-1",
			Kind:              planning.InsurancePolicyHome,
			Carrier:           "Synthetic Mutual",
			PolicyNumber:      "HO-998877",
			EmployerSponsored: false,
			InsuredEntityID:   "alex",
			OwnerEntityID:     "alex",
			CoverageAmount:    planning.USDFromCents(750000_00),
			Deductible:        planning.USDFromCents(2500_00),
			AnnualPremium:     planning.USDFromCents(2400_00),
			RenewalDate:       "2027-01-01",
		},
	}); err != nil {
		t.Fatalf("save insurance policy: %v", err)
	}
	if err := h.Close(); err != nil {
		t.Fatalf("close db: %v", err)
	}
	rawBytes, err := os.ReadFile(dbPath)
	if err != nil {
		t.Fatalf("read sqlite bytes: %v", err)
	}
	return dbPath, rawBytes
}

func TestMCPVisibilityCeilingStartupFailClosed(t *testing.T) {
	tmpDir := t.TempDir()

	writeFile := func(name string, data []byte) string {
		p := filepath.Join(tmpDir, name)
		if err := os.WriteFile(p, data, 0o600); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
		return p
	}

	cpaPolicyFile := writeFile("cpa.json", []byte(`{"schemaVersion":1,"baseScope":"cpa","taxYears":[2026]}`))
	denyAllFile := writeFile("deny-all.json", []byte(`{"schemaVersion":1}`))
	fullPolicyFile := writeFile("full.json", []byte(`{"schemaVersion":1,"baseScope":"full"}`))
	emptyFile := writeFile("empty.json", nil)
	malformedFile := writeFile("malformed.json", []byte(`{"schemaVersion":1`))
	unknownFieldFile := writeFile("unknown-field.json", []byte(`{"schemaVersion":1,"baseScope":"cpa","bogusField":true}`))
	wrongVersionFile := writeFile("wrong-version.json", []byte(`{"schemaVersion":2,"baseScope":"cpa"}`))
	oversizedPayload := make([]byte, planning.MaxVisibilityPolicyFileBytes+1)
	for i := range oversizedPayload {
		oversizedPayload[i] = ' '
	}
	copy(oversizedPayload, `{"schemaVersion":1,"baseScope":"cpa"}`)
	oversizedFile := writeFile("oversized.json", oversizedPayload)
	dirPath := filepath.Join(tmpDir, "policy-dir")
	if err := os.Mkdir(dirPath, 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	missingFile := filepath.Join(tmpDir, "does-not-exist.json")

	// Help output mentions the new host-pinned ceiling flags.
	for _, args := range [][]string{{"help", "mcp"}, {"mcp", "--help"}} {
		var out bytes.Buffer
		err := Run(context.Background(), args, strings.NewReader(""), &out)
		if args[0] == "help" && err != nil {
			t.Fatalf("Run(%v) error: %v", args, err)
		}
		if !strings.Contains(out.String(), "--visibility-policy") || !strings.Contains(out.String(), "--max-view-scope") {
			t.Fatalf("help output for %v missing visibility ceiling flags:\n%s", args, out.String())
		}
	}

	// Startup fail-closed cases: must fail with ErrInvalidInput BEFORE reading/serving any RPC frame
	// and write zero bytes to stdout (never falling back to ViewScopeFull).
	initFrame := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}` + "\n"
	failCases := []struct {
		name        string
		args        []string
		wantPointer string
	}{
		{"mutually_exclusive_flags", []string{"mcp", "--visibility-policy", cpaPolicyFile, "--max-view-scope", "cpa"}, "/visibilityPolicy"},
		{"non_full_max_scope_with_allow_writes", []string{"mcp", "--max-view-scope", "cpa", "--allow-writes"}, ""},
		{"non_full_policy_file_with_allow_writes", []string{"mcp", "--visibility-policy", cpaPolicyFile, "--allow-writes"}, ""},
		{"deny_all_policy_file_with_allow_writes", []string{"mcp", "--visibility-policy", denyAllFile, "--allow-writes"}, ""},
		{"missing_policy_file", []string{"mcp", "--visibility-policy", missingFile}, "/visibilityPolicy"},
		{"directory_policy_path", []string{"mcp", "--visibility-policy", dirPath}, "/visibilityPolicy"},
		{"empty_policy_path", []string{"mcp", "--visibility-policy", ""}, "/visibilityPolicy"},
		{"empty_policy_file", []string{"mcp", "--visibility-policy", emptyFile}, "/visibilityPolicy"},
		{"malformed_policy_json", []string{"mcp", "--visibility-policy", malformedFile}, "/visibilityPolicy"},
		{"unknown_field_policy_json", []string{"mcp", "--visibility-policy", unknownFieldFile}, "/visibilityPolicy/bogusField"},
		{"wrong_schema_version", []string{"mcp", "--visibility-policy", wrongVersionFile}, "/visibilityPolicy/schemaVersion"},
		{"oversized_policy_file", []string{"mcp", "--visibility-policy", oversizedFile}, "/visibilityPolicy"},
		{"max_view_scope_custom_rejected", []string{"mcp", "--max-view-scope", "custom"}, "/viewScope"},
		{"max_view_scope_unknown_rejected", []string{"mcp", "--max-view-scope", "auditor"}, "/viewScope"},
		{"max_view_scope_empty_rejected", []string{"mcp", "--max-view-scope", ""}, "/viewScope"},
	}
	for _, tc := range failCases {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			err := Run(context.Background(), tc.args, strings.NewReader(initFrame), &out)
			if err == nil {
				t.Fatalf("Run(%v) succeeded, want startup error", tc.args)
			}
			if !errors.Is(err, planning.ErrInvalidInput) {
				t.Fatalf("Run(%v) err = %v, want planning.ErrInvalidInput", tc.args, err)
			}
			if out.Len() != 0 {
				t.Fatalf("Run(%v) wrote %d bytes to stdout before failing startup: %q", tc.args, out.Len(), out.String())
			}
			if tc.wantPointer != "" {
				ptr, ok := planning.InputPointer(err)
				if !ok || ptr != tc.wantPointer {
					t.Fatalf("Run(%v) pointer = (%q, %v), want %q (err=%v)", tc.args, ptr, ok, tc.wantPointer, err)
				}
			}
		})
	}

	// Positive control: unrestricted full ceiling (either --max-view-scope full or full policy file)
	// is compatible with --allow-writes and reports visibilityCeilingActive: false.
	for _, tc := range []struct {
		name string
		args []string
	}{
		{"max_view_scope_full_with_allow_writes", []string{"mcp", "--max-view-scope", "full", "--allow-writes"}},
		{"policy_file_full_with_allow_writes", []string{"mcp", "--visibility-policy", fullPolicyFile, "--allow-writes"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resps := runMCPSession(t, tc.args,
				`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"planfi_ops_catalog","arguments":{"domain":"packets"}}}`,
			)
			callRes, obj := decodeCallToolResult(t, resps[0])
			if callRes.IsError {
				t.Fatalf("catalog failed: %+v", obj)
			}
			if obj["allowWrites"] != true || obj["visibilityCeilingActive"] != false {
				t.Fatalf("catalog flags = allowWrites:%v visibilityCeilingActive:%v, want true/false", obj["allowWrites"], obj["visibilityCeilingActive"])
			}
		})
	}
}

func TestMCPVisibilityCeilingMaterializePolicyParity(t *testing.T) {
	// Every preset ceiling x PacketKind default intersection must materialize
	// to a VisibilityPolicy whose compiled Digest matches the lattice meet bit-for-bit.
	for _, scope := range planning.AllViewScopes() {
		ceiling, err := planning.CompileViewScope(scope)
		if err != nil {
			t.Fatalf("CompileViewScope(%s): %v", scope, err)
		}
		for _, kind := range planning.AllPacketKinds() {
			defaultPol, err := planning.CompileViewScope(kind.DefaultViewScope())
			if err != nil {
				t.Fatalf("CompileViewScope(%s): %v", kind.DefaultViewScope(), err)
			}
			effective := planning.IntersectVisibilityPolicies(ceiling, defaultPol)
			mat, err := materializeMCPVisibilityPolicy(effective, nil)
			if err != nil {
				t.Fatalf("materialize(%s ∩ %s): %v", scope, kind, err)
			}
			recompiled, err := planning.CompileVisibilityPolicy(mat)
			if err != nil {
				t.Fatalf("recompile(%s ∩ %s): %v", scope, kind, err)
			}
			if recompiled.Digest() != effective.Digest() {
				t.Fatalf("digest mismatch for %s ∩ %s: got %s, want %s", scope, kind, recompiled.Digest(), effective.Digest())
			}
			if !recompiled.IsSubsetOf(ceiling) || !recompiled.IsSubsetOf(defaultPol) {
				t.Fatalf("monotonicity violated for %s ∩ %s", scope, kind)
			}
		}
	}

	// Custom ceilings including allowAssetRefs, denyAssetRefs, empty-allowlist
	// (allowAssetRefs == denyAssetRefs), taxYears, effectiveRange, and deny-all.
	customCeilings := []planning.VisibilityPolicy{
		{SchemaVersion: 1},
		{
			SchemaVersion:  1,
			BaseScope:      planning.ViewScopeCPA,
			AllowAssetRefs: []planning.AssetRef{"entity:alex", "account:acct-trust-1"},
			DenyAssetRefs:  []planning.AssetRef{"doc:doc-secret"},
			TaxYears:       []int{2026},
			EffectiveRange: &planning.VisibilityEffectiveRange{From: "2026-01-01", Until: "2026-12-31"},
		},
		{
			SchemaVersion:  1,
			BaseScope:      planning.ViewScopeSpouse,
			AllowAssetRefs: []planning.AssetRef{"account:acct-trust-1"},
			DenyAssetRefs:  []planning.AssetRef{"account:acct-trust-1"},
		},
	}
	for i, raw := range customCeilings {
		ceiling, err := planning.CompileVisibilityPolicy(raw)
		if err != nil {
			t.Fatalf("compile custom[%d]: %v", i, err)
		}
		for _, kind := range planning.AllPacketKinds() {
			defaultPol, _ := planning.CompileViewScope(kind.DefaultViewScope())
			effective := planning.IntersectVisibilityPolicies(ceiling, defaultPol)
			mat, err := materializeMCPVisibilityPolicy(effective, &raw)
			if err != nil {
				t.Fatalf("materialize custom[%d] ∩ %s: %v", i, kind, err)
			}
			recompiled, err := planning.CompileVisibilityPolicy(mat)
			if err != nil {
				t.Fatalf("recompile custom[%d] ∩ %s: %v", i, kind, err)
			}
			if recompiled.Digest() != effective.Digest() {
				t.Fatalf("custom[%d] ∩ %s digest mismatch: got %s, want %s", i, kind, recompiled.Digest(), effective.Digest())
			}
		}
	}
}

func TestMCPVisibilityCeilingEnforcementAndWidening(t *testing.T) {
	dbPath, beforeBytes := seedMCPVisibilityCeilingHousehold(t)

	// Verify cli/run.go and cli/mcp.go map planning.ErrScopeWideningDenied -> "scope_widening_denied".
	if got := cliJSONErrorCode([]string{"ops", "household-graph"}, planning.ErrScopeWideningDenied); got != "scope_widening_denied" {
		t.Fatalf("cliJSONErrorCode(ErrScopeWideningDenied) = %q, want scope_widening_denied", got)
	}
	mcpWideningRes, err := mcpErrorFromGo("household-graph", planning.ErrScopeWideningDenied)
	if err != nil {
		t.Fatalf("mcpErrorFromGo(ErrScopeWideningDenied) err: %v", err)
	}
	if !mcpWideningRes.IsError {
		t.Fatal("mcpErrorFromGo(ErrScopeWideningDenied) expected IsError=true")
	}
	var mcpWideningDetail map[string]any
	if err := json.Unmarshal([]byte(mcpWideningRes.Content[0].Text), &mcpWideningDetail); err != nil {
		t.Fatalf("decode mcpErrorFromGo payload: %v", err)
	}
	if mcpWideningDetail["code"] != "scope_widening_denied" || mcpWideningDetail["operation"] != "household-graph" {
		t.Fatalf("mcpErrorFromGo payload = %+v, want code=scope_widening_denied operation=household-graph", mcpWideningDetail)
	}

	// Build custom CPA-2026 host visibility policy file.
	policyJSON := `{
		"schemaVersion": 1,
		"baseScope": "cpa",
		"allowAssetRefs": ["entity:alex", "account:acct-trust-1"],
		"taxYears": [2026],
		"effectiveRange": {"from": "2026-01-01", "until": "2026-12-31"}
	}`
	policyFile := filepath.Join(t.TempDir(), "cpa-2026.json")
	if err := os.WriteFile(policyFile, []byte(policyJSON), 0o600); err != nil {
		t.Fatalf("write policy file: %v", err)
	}
	parsedCeiling, err := planning.ParseVisibilityPolicyFile(policyFile)
	if err != nil {
		t.Fatalf("ParseVisibilityPolicyFile: %v", err)
	}
	compiledCeiling, err := planning.CompileVisibilityPolicy(parsedCeiling)
	if err != nil {
		t.Fatalf("CompileVisibilityPolicy: %v", err)
	}
	cpaPreset, _ := planning.CompileViewScope(planning.ViewScopeCPA)
	spousePreset, _ := planning.CompileViewScope(planning.ViewScopeSpouse)
	wantCPASpouseMeet := planning.IntersectVisibilityPolicies(cpaPreset, spousePreset)
	wantCustomSpouseMeet := planning.IntersectVisibilityPolicies(compiledCeiling, spousePreset)

	// 1. Preset ceiling (--max-view-scope cpa): omitted scope applies cpa on household-graph/audit-log
	//    and Intersect(cpa, spouse) on export-packet kind:"spouse" (never defaulting to full).
	presetResps := runMCPSession(t, []string{"--db", dbPath, "mcp", "--max-view-scope", "cpa"},
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"household-graph","request":{"asOf":"2026-06-15"}}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"audit-log","request":{}}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"export-packet","request":{"kind":"cpa","asOf":"2026-06-15"}}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"export-packet","request":{"kind":"spouse","asOf":"2026-06-15"}}}}`,
	)
	if len(presetResps) != 4 {
		t.Fatalf("preset session got %d responses, want 4", len(presetResps))
	}
	// household-graph omitted scope -> viewScope:"cpa" (preset parity, policyDigest omitted).
	gCall, gObj := decodeCallToolResult(t, presetResps[0])
	if gCall.IsError {
		t.Fatalf("preset household-graph failed: %+v", gObj)
	}
	gMeta := gObj["result"].(map[string]any)["scopeMeta"].(map[string]any)
	if gMeta["viewScope"] != "cpa" {
		t.Fatalf("preset household-graph viewScope = %v, want cpa", gMeta["viewScope"])
	}
	if _, hasDigest := gMeta["policyDigest"]; hasDigest {
		t.Fatalf("preset household-graph should omit policyDigest, got %v", gMeta["policyDigest"])
	}
	// audit-log omitted scope -> CPA coveredDomains (insurance-policy omitted).
	aCall, aObj := decodeCallToolResult(t, presetResps[1])
	if aCall.IsError {
		t.Fatalf("preset audit-log failed: %+v", aObj)
	}
	aRes := aObj["result"].(map[string]any)
	for _, dom := range aRes["coveredDomains"].([]any) {
		if dom == "insurance-policy" {
			t.Fatal("preset cpa audit-log leaked insurance-policy domain")
		}
	}
	// export-packet kind:"cpa" omitted scope -> viewScope:"cpa" (cpa ∩ cpa == cpa).
	cpaPktCall, cpaPktObj := decodeCallToolResult(t, presetResps[2])
	if cpaPktCall.IsError {
		t.Fatalf("preset export-packet(cpa) failed: %+v", cpaPktObj)
	}
	if cpaPktObj["result"].(map[string]any)["scopeMeta"].(map[string]any)["viewScope"] != "cpa" {
		t.Fatalf("preset export-packet(cpa) scopeMeta = %+v, want cpa", cpaPktObj["result"].(map[string]any)["scopeMeta"])
	}
	// export-packet kind:"spouse" omitted scope -> Intersect(cpa, spouse) (custom policyDigest).
	spPktCall, spPktObj := decodeCallToolResult(t, presetResps[3])
	if spPktCall.IsError {
		t.Fatalf("preset export-packet(spouse) failed: %+v", spPktObj)
	}
	spMeta := spPktObj["result"].(map[string]any)["scopeMeta"].(map[string]any)
	if spMeta["viewScope"] != "custom" || spMeta["policyDigest"] != wantCPASpouseMeet.Digest() {
		t.Fatalf("preset export-packet(spouse) scopeMeta = %+v, want custom digest %s", spMeta, wantCPASpouseMeet.Digest())
	}

	// 2. Custom policy file ceiling (--visibility-policy cpa-2026.json):
	//    omitted scope injection + valid narrowing succeed on live DB.
	narrowedPolicy := planning.VisibilityPolicy{
		SchemaVersion:  1,
		BaseScope:      planning.ViewScopeCPA,
		DenyDomains:    []string{"hsa-receipt"},
		AllowAssetRefs: []planning.AssetRef{"account:acct-trust-1"},
		TaxYears:       []int{2026},
		EffectiveRange: &planning.VisibilityEffectiveRange{From: "2026-06-01", Until: "2026-06-30"},
	}
	compiledNarrowed, err := planning.CompileVisibilityPolicy(narrowedPolicy)
	if err != nil {
		t.Fatalf("compile narrowed: %v", err)
	}
	narrowedRaw, _ := json.Marshal(narrowedPolicy)

	customResps := runMCPSession(t, []string{"--db", dbPath, "mcp", "--visibility-policy", policyFile},
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"household-graph","request":{"asOf":"2026-06-15"}}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"household-graph","request":{"asOf":"2026-06-15","visibilityPolicy":`+string(narrowedRaw)+`}}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"audit-log","request":{"recordedFrom":"2026-06-01T00:00:00Z","recordedUntil":"2026-07-01T00:00:00Z"}}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"export-packet","request":{"kind":"cpa","asOf":"2026-06-15","taxYear":2026}}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"export-packet","request":{"kind":"spouse","asOf":"2026-06-15"}}}}`,
	)
	if len(customResps) != 5 {
		t.Fatalf("custom session got %d responses, want 5", len(customResps))
	}
	// (1) household-graph omitted scope -> injected ceiling digest, hidden IRA & 2025 doc absent.
	cgCall, cgObj := decodeCallToolResult(t, customResps[0])
	if cgCall.IsError {
		t.Fatalf("custom household-graph failed: %+v", cgObj)
	}
	cgRes := cgObj["result"].(map[string]any)
	cgMeta := cgRes["scopeMeta"].(map[string]any)
	if cgMeta["viewScope"] != "custom" || cgMeta["policyDigest"] != compiledCeiling.Digest() {
		t.Fatalf("custom household-graph scopeMeta = %+v, want digest %s", cgMeta, compiledCeiling.Digest())
	}
	cgBytes, _ := json.Marshal(cgRes)
	if strings.Contains(string(cgBytes), "acct-ira-alex") || strings.Contains(string(cgBytes), "doc-1099-2025") || strings.Contains(string(cgBytes), "homeowners-1") {
		t.Fatalf("custom ceiling household-graph leaked hidden records: %s", string(cgBytes))
	}
	if !strings.Contains(string(cgBytes), "acct-trust-1") || !strings.Contains(string(cgBytes), "doc-1099-2026") {
		t.Fatalf("custom ceiling household-graph missing permitted records: %s", string(cgBytes))
	}
	// (2) household-graph explicit valid narrowing -> narrowed policy digest.
	ngCall, ngObj := decodeCallToolResult(t, customResps[1])
	if ngCall.IsError {
		t.Fatalf("narrowed household-graph failed: %+v", ngObj)
	}
	ngMeta := ngObj["result"].(map[string]any)["scopeMeta"].(map[string]any)
	if ngMeta["viewScope"] != "custom" || ngMeta["policyDigest"] != compiledNarrowed.Digest() {
		t.Fatalf("narrowed household-graph scopeMeta = %+v, want digest %s", ngMeta, compiledNarrowed.Digest())
	}
	// (3) audit-log in-window recordedFrom/recordedUntil -> succeeds with ceiling digest.
	caCall, caObj := decodeCallToolResult(t, customResps[2])
	if caCall.IsError {
		t.Fatalf("custom audit-log failed: %+v", caObj)
	}
	caMeta := caObj["result"].(map[string]any)["scopeMeta"].(map[string]any)
	if caMeta["viewScope"] != "custom" || caMeta["policyDigest"] != compiledCeiling.Digest() {
		t.Fatalf("custom audit-log scopeMeta = %+v, want digest %s", caMeta, compiledCeiling.Digest())
	}
	// (4) export-packet kind:"cpa" taxYear:2026 -> succeeds with ceiling digest.
	ccCall, ccObj := decodeCallToolResult(t, customResps[3])
	if ccCall.IsError {
		t.Fatalf("custom export-packet(cpa) failed: %+v", ccObj)
	}
	ccMeta := ccObj["result"].(map[string]any)["scopeMeta"].(map[string]any)
	if ccMeta["viewScope"] != "custom" || ccMeta["policyDigest"] != compiledCeiling.Digest() {
		t.Fatalf("custom export-packet(cpa) scopeMeta = %+v, want digest %s", ccMeta, compiledCeiling.Digest())
	}
	// (5) export-packet kind:"spouse" omitted scope -> Intersect(ceiling, spouse).
	csCall, csObj := decodeCallToolResult(t, customResps[4])
	if csCall.IsError {
		t.Fatalf("custom export-packet(spouse) failed: %+v", csObj)
	}
	csMeta := csObj["result"].(map[string]any)["scopeMeta"].(map[string]any)
	if csMeta["viewScope"] != "custom" || csMeta["policyDigest"] != wantCustomSpouseMeet.Digest() {
		t.Fatalf("custom export-packet(spouse) scopeMeta = %+v, want digest %s", csMeta, wantCustomSpouseMeet.Digest())
	}

	// 3. Pre-DB widening escalation checks: run against a NON-EXISTENT DB path to prove
	//    every widening attempt fails closed with code:"scope_widening_denied" BEFORE
	//    opening the database (and never creates the missing SQLite file).
	missingDB := filepath.Join(t.TempDir(), "must-not-open.sqlite")
	wideningFrames := []struct {
		name     string
		op       string
		frame    string
		wantCode string
		wantPtr  string
	}{
		{
			name:     "graph_viewScope_full",
			op:       "household-graph",
			frame:    `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"household-graph","request":{"asOf":"2026-06-15","viewScope":"full"}}}}`,
			wantCode: "scope_widening_denied",
		},
		{
			name:     "graph_viewScope_spouse_widens_cpa",
			op:       "household-graph",
			frame:    `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"household-graph","request":{"asOf":"2026-06-15","viewScope":"spouse"}}}}`,
			wantCode: "scope_widening_denied",
		},
		{
			name:     "graph_policy_widens_domains",
			op:       "household-graph",
			frame:    `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"household-graph","request":{"asOf":"2026-06-15","visibilityPolicy":{"schemaVersion":1,"baseScope":"cpa","allowDomains":["insurance-policy"],"allowAssetRefs":["account:acct-trust-1"],"taxYears":[2026],"effectiveRange":{"from":"2026-01-01","until":"2026-12-31"}}}}}}`,
			wantCode: "scope_widening_denied",
		},
		{
			name:     "graph_policy_widens_asset_refs",
			op:       "household-graph",
			frame:    `{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"household-graph","request":{"asOf":"2026-06-15","visibilityPolicy":{"schemaVersion":1,"baseScope":"cpa","allowAssetRefs":["account:acct-ira-alex"],"taxYears":[2026],"effectiveRange":{"from":"2026-01-01","until":"2026-12-31"}}}}}}`,
			wantCode: "scope_widening_denied",
		},
		{
			name:     "graph_policy_widens_tax_years",
			op:       "household-graph",
			frame:    `{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"household-graph","request":{"asOf":"2026-06-15","visibilityPolicy":{"schemaVersion":1,"baseScope":"cpa","allowAssetRefs":["account:acct-trust-1"],"taxYears":[2025,2026],"effectiveRange":{"from":"2026-01-01","until":"2026-12-31"}}}}}}`,
			wantCode: "scope_widening_denied",
		},
		{
			name:     "graph_policy_widens_effective_range",
			op:       "household-graph",
			frame:    `{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"household-graph","request":{"asOf":"2026-06-15","visibilityPolicy":{"schemaVersion":1,"baseScope":"cpa","allowAssetRefs":["account:acct-trust-1"],"taxYears":[2026],"effectiveRange":{"from":"2025-01-01","until":"2026-12-31"}}}}}}`,
			wantCode: "scope_widening_denied",
		},
		{
			name:     "graph_out_of_window_asOf_omitted_scope",
			op:       "household-graph",
			frame:    `{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"household-graph","request":{"asOf":"2025-06-15"}}}}`,
			wantCode: "scope_widening_denied",
		},
		{
			name:     "graph_out_of_window_asOf_explicit_policy",
			op:       "household-graph",
			frame:    `{"jsonrpc":"2.0","id":8,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"household-graph","request":{"asOf":"2025-06-15","visibilityPolicy":` + string(narrowedRaw) + `}}}}`,
			wantCode: "scope_widening_denied",
		},
		{
			name:     "audit_log_viewScope_full",
			op:       "audit-log",
			frame:    `{"jsonrpc":"2.0","id":9,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"audit-log","request":{"viewScope":"full"}}}}`,
			wantCode: "scope_widening_denied",
		},
		{
			name:     "audit_log_recordedFrom_before_ceiling",
			op:       "audit-log",
			frame:    `{"jsonrpc":"2.0","id":10,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"audit-log","request":{"recordedFrom":"2025-12-31T23:59:59Z"}}}}`,
			wantCode: "scope_widening_denied",
		},
		{
			name:     "audit_log_recordedUntil_after_ceiling",
			op:       "audit-log",
			frame:    `{"jsonrpc":"2.0","id":11,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"audit-log","request":{"recordedUntil":"2027-01-01T00:00:01Z"}}}}`,
			wantCode: "scope_widening_denied",
		},
		{
			name:     "audit_log_recordedFrom_at_ceiling_end",
			op:       "audit-log",
			frame:    `{"jsonrpc":"2.0","id":12,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"audit-log","request":{"recordedFrom":"2027-01-01T00:00:00Z"}}}}`,
			wantCode: "scope_widening_denied",
		},
		{
			name:     "audit_log_recordedUntil_at_ceiling_start",
			op:       "audit-log",
			frame:    `{"jsonrpc":"2.0","id":13,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"audit-log","request":{"recordedUntil":"2026-01-01T00:00:00Z"}}}}`,
			wantCode: "scope_widening_denied",
		},
		{
			name:     "export_packet_viewScope_full",
			op:       "export-packet",
			frame:    `{"jsonrpc":"2.0","id":14,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"export-packet","request":{"kind":"cpa","asOf":"2026-06-15","viewScope":"full"}}}}`,
			wantCode: "scope_widening_denied",
		},
		{
			name:     "export_packet_cpa_out_of_window_taxYear_omitted_scope",
			op:       "export-packet",
			frame:    `{"jsonrpc":"2.0","id":15,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"export-packet","request":{"kind":"cpa","asOf":"2026-12-31","taxYear":2025}}}}`,
			wantCode: "scope_widening_denied",
		},
		{
			name:     "export_packet_cpa_out_of_window_taxYear_explicit_policy",
			op:       "export-packet",
			frame:    `{"jsonrpc":"2.0","id":16,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"export-packet","request":{"kind":"cpa","asOf":"2026-06-15","taxYear":2025,"visibilityPolicy":` + string(narrowedRaw) + `}}}}`,
			wantCode: "scope_widening_denied",
		},
		{
			name:     "export_packet_out_of_window_asOf",
			op:       "export-packet",
			frame:    `{"jsonrpc":"2.0","id":17,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"export-packet","request":{"kind":"spouse","asOf":"2027-01-01"}}}}`,
			wantCode: "scope_widening_denied",
		},
		{
			name:     "graph_simultaneous_viewScope_and_visibilityPolicy",
			op:       "household-graph",
			frame:    `{"jsonrpc":"2.0","id":18,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"household-graph","request":{"asOf":"2026-06-15","viewScope":"cpa","visibilityPolicy":` + string(narrowedRaw) + `}}}}`,
			wantCode: "invalid_input",
			wantPtr:  "/visibilityPolicy",
		},
	}

	frames := make([]string, len(wideningFrames))
	for i, wf := range wideningFrames {
		frames[i] = wf.frame
	}
	wResps := runMCPSession(t, []string{"--db", missingDB, "mcp", "--visibility-policy", policyFile}, frames...)
	if len(wResps) != len(wideningFrames) {
		t.Fatalf("widening session got %d responses, want %d", len(wResps), len(wideningFrames))
	}
	for i, wf := range wideningFrames {
		c, obj := decodeCallToolResult(t, wResps[i])
		if !c.IsError || obj["code"] != wf.wantCode || obj["operation"] != wf.op {
			t.Errorf("%s: got isError=%v obj=%+v, want code=%q operation=%q", wf.name, c.IsError, obj, wf.wantCode, wf.op)
		}
		if wf.wantPtr != "" && obj["pointer"] != wf.wantPtr {
			t.Errorf("%s: pointer = %v, want %q", wf.name, obj["pointer"], wf.wantPtr)
		}
	}
	if _, statErr := os.Stat(missingDB); !os.IsNotExist(statErr) {
		t.Fatalf("pre-DB widening rejection created missing DB: statErr=%v", statErr)
	}
	afterBytes, err := os.ReadFile(dbPath)
	if err != nil {
		t.Fatalf("read db bytes: %v", err)
	}
	if !bytes.Equal(beforeBytes, afterBytes) {
		t.Fatal("visibility ceiling session mutated SQLite database bytes")
	}
}

func TestMCPVisibilityCeilingUnscopedReadsStatelessAndCatalogParity(t *testing.T) {
	missingDB := filepath.Join(t.TempDir(), "must-not-open-unscoped.sqlite")
	calcDoc, err := exampleRequest("calculate")
	if err != nil {
		t.Fatalf("calculate example: %v", err)
	}
	calcFrame, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      9,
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
		t.Fatalf("marshal calculate frame: %v", err)
	}
	planDoc, err := exampleRequest("forecast")
	if err != nil {
		t.Fatalf("forecast example: %v", err)
	}
	forecastFrame, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      20,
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
		t.Fatalf("marshal forecast frame: %v", err)
	}

	// 1. Without ceiling, planfi_ops_catalog emits visibilityCeilingActive: false.
	noCeilResps := runMCPSession(t, []string{"mcp"},
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"planfi_ops_catalog","arguments":{"domain":"packets"}}}`,
	)
	noCeilCall, noCeilObj := decodeCallToolResult(t, noCeilResps[0])
	if noCeilCall.IsError || noCeilObj["visibilityCeilingActive"] != false {
		t.Fatalf("no-ceiling catalog = isError:%v %+v, want visibilityCeilingActive:false", noCeilCall.IsError, noCeilObj)
	}

	// 2. Under non-full ceiling (--max-view-scope cpa):
	//    - Unscoped advisor tools & raw read ops & read-only action-dependent ops fail with policy_enforced_op_required
	//    - Stateless householdAccess=="none" ops (calculate, forecast) and planfi_guide remain permitted
	//    - Catalog emits visibilityCeilingActive: true and matches schema/sample permitted flags 1:1
	resps := runMCPSession(t, []string{"--db", missingDB, "mcp", "--max-view-scope", "cpa"},
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"planfi_household_review","arguments":{"asOf":"2026-06-15"}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"planfi_opportunity_brief","arguments":{"asOf":"2026-06-15"}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"list-investment-accounts","request":{}}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"get-document-ref","request":{"id":"doc-1"}}}}`,
		`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"household-state","request":{}}}}`,
		`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"use-budget-cash","request":{"scenario":"default","action":"status"}}}}`,
		`{"jsonrpc":"2.0","id":8,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"ingest-normalized-batch","request":{"sourceId":"src-1","dryRun":true}}}}`,
		string(calcFrame),
		string(forecastFrame),
		`{"jsonrpc":"2.0","id":21,"method":"tools/call","params":{"name":"planfi_guide","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":22,"method":"tools/call","params":{"name":"planfi_ops_catalog","arguments":{"includeWriteOps":true}}}`,
	)
	if len(resps) != 12 {
		t.Fatalf("got %d responses, want 12", len(resps))
	}

	// Verify initialize instructions describe the active visibility ceiling.
	initRaw, _ := json.Marshal(resps[0].Result)
	if !strings.Contains(string(initRaw), "visibility ceiling") {
		t.Fatalf("initialize instructions under ceiling missing ceiling guidance: %s", string(initRaw))
	}

	// Blocked unscoped reads: responses[1..7].
	unscopedChecks := []struct {
		idx int
		op  string
	}{
		{1, "planfi_household_review"},
		{2, "planfi_opportunity_brief"},
		{3, "list-investment-accounts"},
		{4, "get-document-ref"},
		{5, "household-state"},
		{6, "use-budget-cash"},
		{7, "ingest-normalized-batch"},
	}
	for _, uc := range unscopedChecks {
		c, obj := decodeCallToolResult(t, resps[uc.idx])
		if !c.IsError || obj["code"] != "policy_enforced_op_required" || obj["operation"] != uc.op || obj["message"] != mcpPolicyEnforcedOpRequiredMessage {
			t.Errorf("unscoped[%d] (%s): got isError=%v obj=%+v, want policy_enforced_op_required", uc.idx, uc.op, c.IsError, obj)
		}
	}

	// Stateless calculate, forecast, and guide succeed without touching DB.
	calcCall, calcObj := decodeCallToolResult(t, resps[8])
	if calcCall.IsError || calcObj["operation"] != "calculate" {
		t.Fatalf("stateless calculate under ceiling failed: isError=%v %+v", calcCall.IsError, calcObj)
	}
	fcCall, fcObj := decodeCallToolResult(t, resps[9])
	if fcCall.IsError || fcObj["operation"] != "forecast" {
		t.Fatalf("stateless forecast under ceiling failed: isError=%v %+v", fcCall.IsError, fcObj)
	}
	guideCall, guideObj := decodeCallToolResult(t, resps[10])
	if guideCall.IsError || guideObj["kind"] != "guide" {
		t.Fatalf("planfi_guide under ceiling failed: isError=%v %+v", guideCall.IsError, guideObj)
	}

	// Catalog reports visibilityCeilingActive: true and exact permitted flags for all operations.
	catCall, catObj := decodeCallToolResult(t, resps[11])
	if catCall.IsError {
		t.Fatalf("catalog under ceiling failed: %+v", catObj)
	}
	if catObj["visibilityCeilingActive"] != true || catObj["allowWrites"] != false {
		t.Fatalf("catalog flags = %+v, want visibilityCeilingActive:true allowWrites:false", catObj)
	}
	catalogPermitted := map[string]bool{}
	for _, item := range catObj["operations"].([]any) {
		m := item.(map[string]any)
		name := m["name"].(string)
		access := m["householdAccess"].(string)
		gotPerm := m["permitted"].(bool)
		wantPerm := access == "none" || isMCPPolicyEnforcedReadOp(name)
		if gotPerm != wantPerm {
			t.Errorf("catalog op %q (access=%q): permitted=%v, want %v", name, access, gotPerm, wantPerm)
		}
		catalogPermitted[name] = gotPerm
	}

	// Verify 1:1 parity across planfi_ops_catalog, planfi_ops_schema, and planfi_ops_sample.
	parityOps := []string{
		"forecast",
		"calculate",
		"household-graph",
		"audit-log",
		"export-packet",
		"list-investment-accounts",
		"get-document-ref",
		"household-state",
		"use-budget-cash",
		"ingest-normalized-batch",
		"stage-change-proposal",
		"save-household-entity",
	}
	parityFrames := make([]string, 0, len(parityOps)*2)
	id := 1
	for _, opName := range parityOps {
		fSchema, _ := json.Marshal(map[string]any{
			"jsonrpc": "2.0", "id": id, "method": "tools/call",
			"params": map[string]any{"name": "planfi_ops_schema", "arguments": map[string]any{"operation": opName}},
		})
		id++
		fSample, _ := json.Marshal(map[string]any{
			"jsonrpc": "2.0", "id": id, "method": "tools/call",
			"params": map[string]any{"name": "planfi_ops_sample", "arguments": map[string]any{"name": opName}},
		})
		id++
		parityFrames = append(parityFrames, string(fSchema), string(fSample))
	}
	parityResps := runMCPSession(t, []string{"mcp", "--max-view-scope", "cpa"}, parityFrames...)
	for i, opName := range parityOps {
		wantPerm := catalogPermitted[opName]
		scCall, scObj := decodeCallToolResult(t, parityResps[i*2])
		if scCall.IsError || scObj["permitted"] != wantPerm {
			t.Errorf("planfi_ops_schema(%q): isError=%v permitted=%v, want %v", opName, scCall.IsError, scObj["permitted"], wantPerm)
		}
		smCall, smObj := decodeCallToolResult(t, parityResps[i*2+1])
		if smCall.IsError || smObj["permitted"] != wantPerm {
			t.Errorf("planfi_ops_sample(%q): isError=%v permitted=%v, want %v", opName, smCall.IsError, smObj["permitted"], wantPerm)
		}
	}

	if _, statErr := os.Stat(missingDB); !os.IsNotExist(statErr) {
		t.Fatalf("unscoped-read block created missing DB: statErr=%v", statErr)
	}
}

func TestMCPVisibilityCeilingWriteRejection(t *testing.T) {
	dbPath, beforeBytes := seedMCPVisibilityCeilingHousehold(t)

	// 1. Under non-full MCP visibility ceiling, ALL writes (including stage-change-proposal)
	//    and mutating action-dependent calls are hard-blocked with write_not_permitted before DB open.
	missingDB := filepath.Join(t.TempDir(), "must-not-open-writes.sqlite")
	stageReq := `{"id":"prop-vis-1","title":"Stage under ceiling","proposedBy":"agent:mcp","effectiveAt":"2026-06-15","operations":[{"op":"save-household-entity","targetRef":{"domain":"household-entity","keyParts":["sam"]},"payload":{"id":"sam","kind":"person","displayName":"Sam Rivera"}}]}`
	entityReq := `{"effectiveAt":"2026-06-15","payload":{"id":"sam","kind":"person","displayName":"Sam Rivera"}}`
	docReq := `{"effectiveAt":"2026-06-15","payload":{"id":"doc-new","kind":"statement","title":"New","uri":"file:///demo/new.pdf","sha256":"` + strings.Repeat("d", 64) + `","effectiveDate":"2026-06-15","linkedRefs":["entity:alex"]}}`

	ceilWriteResps := runMCPSession(t, []string{"--db", missingDB, "mcp", "--max-view-scope", "cpa"},
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"stage-change-proposal","request":`+stageReq+`}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"save-household-entity","request":`+entityReq+`}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"save-document-ref","request":`+docReq+`}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"use-budget-cash","request":{"scenario":"default","revision":"1","action":"link","month":"opening"}}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"ingest-normalized-batch","request":{"sourceId":"src-1","dryRun":false}}}}`,
	)
	for i, wantOp := range []string{"stage-change-proposal", "save-household-entity", "save-document-ref", "use-budget-cash", "ingest-normalized-batch"} {
		c, obj := decodeCallToolResult(t, ceilWriteResps[i])
		if !c.IsError || obj["code"] != "write_not_permitted" || obj["operation"] != wantOp || obj["message"] != mcpWriteBlockedMessage {
			t.Errorf("ceiling write[%d] (%s): got isError=%v obj=%+v, want write_not_permitted", i, wantOp, c.IsError, obj)
		}
	}
	if _, statErr := os.Stat(missingDB); !os.IsNotExist(statErr) {
		t.Fatalf("ceiling write rejection created missing DB: statErr=%v", statErr)
	}

	// 2. Write operations reject viewScope and visibilityPolicy fail-closed with invalid_input
	//    and exact RFC 6901 pointer across BOTH CLI --json ops and MCP --allow-writes.
	writePayloads := []struct {
		op      string
		baseObj string
	}{
		{"save-household-entity", entityReq},
		{"save-document-ref", docReq},
		{"stage-change-proposal", stageReq},
	}
	injectField := func(baseJSON, key, valJSON string) string {
		trimmed := strings.TrimSpace(baseJSON)
		return trimmed[:len(trimmed)-1] + `,"` + key + `":` + valJSON + `}`
	}
	injectedCases := []struct {
		field   string
		valJSON string
		wantPtr string
	}{
		{"viewScope", `"full"`, "/viewScope"},
		{"visibilityPolicy", `{"schemaVersion":1,"baseScope":"full"}`, "/visibilityPolicy"},
	}

	// 2a. CLI --json ops rejection.
	for _, wp := range writePayloads {
		for _, ic := range injectedCases {
			body := injectField(wp.baseObj, ic.field, ic.valJSON)
			var out bytes.Buffer
			err := Run(context.Background(), []string{"--json", "--db", dbPath, "ops", wp.op, "-"}, strings.NewReader(body), &out)
			if err == nil {
				t.Fatalf("CLI ops %s with %s succeeded, want error", wp.op, ic.field)
			}
			var env struct {
				OK    bool `json:"ok"`
				Error struct {
					Code    string `json:"code"`
					Pointer string `json:"pointer"`
				} `json:"error"`
			}
			if jErr := json.Unmarshal(out.Bytes(), &env); jErr != nil {
				t.Fatalf("decode CLI json error for %s/%s: %v (%s)", wp.op, ic.field, jErr, out.String())
			}
			if env.OK || env.Error.Code != "invalid_input" || env.Error.Pointer != ic.wantPtr {
				t.Errorf("CLI ops %s with %s = %+v, want ok=false code=invalid_input pointer=%q", wp.op, ic.field, env, ic.wantPtr)
			}
		}
	}

	// 2b. MCP --allow-writes rejection.
	rwFrames := make([]string, 0, len(writePayloads)*len(injectedCases))
	type rwExpect struct {
		op      string
		field   string
		wantPtr string
	}
	var rwExpects []rwExpect
	id := 1
	for _, wp := range writePayloads {
		for _, ic := range injectedCases {
			body := injectField(wp.baseObj, ic.field, ic.valJSON)
			frame, _ := json.Marshal(map[string]any{
				"jsonrpc": "2.0", "id": id, "method": "tools/call",
				"params": map[string]any{
					"name": "planfi_run_op",
					"arguments": map[string]any{
						"operation": wp.op,
						"request":   json.RawMessage(body),
					},
				},
			})
			id++
			rwFrames = append(rwFrames, string(frame))
			rwExpects = append(rwExpects, rwExpect{op: wp.op, field: ic.field, wantPtr: ic.wantPtr})
		}
	}
	rwResps := runMCPSession(t, []string{"--db", dbPath, "mcp", "--allow-writes"}, rwFrames...)
	for i, exp := range rwExpects {
		c, obj := decodeCallToolResult(t, rwResps[i])
		if !c.IsError || obj["code"] != "invalid_input" || obj["operation"] != exp.op || obj["pointer"] != exp.wantPtr {
			t.Errorf("MCP --allow-writes %s with %s = isError:%v %+v, want invalid_input pointer=%q", exp.op, exp.field, c.IsError, obj, exp.wantPtr)
		}
	}

	// Verify SQLite bytes are still byte-for-byte identical after all rejected write attempts.
	afterRejectedBytes, err := os.ReadFile(dbPath)
	if err != nil {
		t.Fatalf("read db bytes: %v", err)
	}
	if !bytes.Equal(beforeBytes, afterRejectedBytes) {
		t.Fatal("rejected write operations mutated SQLite bytes")
	}

	// 3. Default read-only MCP (no ceiling, no --allow-writes): mode=ro and ProposalStagingStore
	//    invariants remain intact — visibilityPolicy/viewScope never grant canonical write authority,
	//    stage-change-proposal still rejects unknown viewScope/visibilityPolicy with invalid_input,
	//    and valid stage-change-proposal succeeds strictly inside ProposalStagingStore.
	roResps := runMCPSession(t, []string{"--db", dbPath, "mcp"},
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"save-household-entity","request":`+injectField(entityReq, "viewScope", `"full"`)+`}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"save-document-ref","request":`+injectField(docReq, "visibilityPolicy", `{"schemaVersion":1,"baseScope":"full"}`)+`}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"stage-change-proposal","request":`+injectField(stageReq, "visibilityPolicy", `{"schemaVersion":1,"baseScope":"full"}`)+`}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"stage-change-proposal","request":`+stageReq+`}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"list-household-entities","request":{}}}}`,
	)
	if len(roResps) != 5 {
		t.Fatalf("default RO session got %d responses, want 5", len(roResps))
	}
	for _, idx := range []int{0, 1} {
		c, obj := decodeCallToolResult(t, roResps[idx])
		if !c.IsError || obj["code"] != "write_not_permitted" {
			t.Errorf("default RO canonical write[%d] = isError:%v %+v, want write_not_permitted", idx, c.IsError, obj)
		}
	}
	badStageCall, badStageObj := decodeCallToolResult(t, roResps[2])
	if !badStageCall.IsError || badStageObj["code"] != "invalid_input" || badStageObj["pointer"] != "/visibilityPolicy" {
		t.Errorf("default RO stage-change-proposal with visibilityPolicy = isError:%v %+v, want invalid_input /visibilityPolicy", badStageCall.IsError, badStageObj)
	}
	okStageCall, okStageObj := decodeCallToolResult(t, roResps[3])
	if okStageCall.IsError {
		t.Fatalf("default RO valid stage-change-proposal failed: %+v", okStageObj)
	}
	// Canonical entities must NOT contain "sam" (staged only in ProposalStagingStore, zero canonical mutations).
	entCall, entObj := decodeCallToolResult(t, roResps[4])
	if entCall.IsError {
		t.Fatalf("list-household-entities failed: %+v", entObj)
	}
	entJSON, _ := json.Marshal(entObj)
	if strings.Contains(string(entJSON), `"sam"`) {
		t.Fatalf("ProposalStagingStore leaked staged entity into canonical household entities: %s", string(entJSON))
	}
}
