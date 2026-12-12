package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/KameronKales/planfi-cli/cli"
	"github.com/KameronKales/planfi-cli/internal/mcp"
	"github.com/KameronKales/planfi-cli/planning"
)

func TestMCPStdioEndToEndAndPLANFIDB(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "e2e-mcp.sqlite")

	h, err := planning.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	if _, err := h.CreateScenarioDocument(ctx, "default", []byte(example(t))); err != nil {
		t.Fatalf("create scenario: %v", err)
	}
	if _, err := h.SetOpeningCash(ctx, "2026-01-01", planning.USDFromCents(250000), ""); err != nil {
		t.Fatalf("set opening cash: %v", err)
	}
	beforeState, err := h.StateSummary(ctx)
	if err != nil {
		t.Fatalf("state summary: %v", err)
	}
	if err := h.Close(); err != nil {
		t.Fatalf("close db: %v", err)
	}
	beforeBytes, err := os.ReadFile(dbPath)
	if err != nil {
		t.Fatalf("read sqlite bytes: %v", err)
	}

	// Verify PLANFI_DB fallback when --db is omitted over live interactive pipes.
	t.Setenv("PLANFI_DB", dbPath)

	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	serveCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	done := make(chan error, 1)
	go func() {
		done <- cli.Run(serveCtx, []string{"mcp"}, inR, outW)
		_ = outW.Close()
	}()

	reader := bufio.NewReader(outR)
	sendAndRecv := func(frame string) mcp.Response {
		t.Helper()
		if _, err := io.WriteString(inW, frame+"\n"); err != nil {
			t.Fatalf("write frame: %v", err)
		}
		line, err := reader.ReadString('\n')
		if err != nil {
			t.Fatalf("read response: %v", err)
		}
		var resp mcp.Response
		if err := json.Unmarshal([]byte(line), &resp); err != nil {
			t.Fatalf("non-JSON-RPC line %q: %v", line, err)
		}
		if resp.JSONRPC != mcp.JSONRPCVersion {
			t.Fatalf("unexpected jsonrpc %q", resp.JSONRPC)
		}
		return resp
	}

	// Negotiate legacy 2024-11-05 protocol version.
	initResp := sendAndRecv(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05"}}`)
	initBytes, _ := json.Marshal(initResp.Result)
	if !strings.Contains(string(initBytes), `"protocolVersion":"2024-11-05"`) {
		t.Fatalf("unexpected initialize response: %s", initBytes)
	}

	// Notification must emit zero bytes; follow immediately with ping to prove alignment.
	if _, err := io.WriteString(inW, "{\"jsonrpc\":\"2.0\",\"method\":\"notifications/initialized\"}\n"); err != nil {
		t.Fatalf("write notification: %v", err)
	}
	pingResp := sendAndRecv(`{"jsonrpc":"2.0","id":2,"method":"ping"}`)
	if pingResp.Error != nil || string(pingResp.ID) != "2" {
		t.Fatalf("unexpected ping response: %+v", pingResp)
	}

	// Read-only use-budget-cash status succeeds via PLANFI_DB.
	statusResp := sendAndRecv(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"use-budget-cash","request":{"scenario":"default","action":"status"}}}}`)
	statusBytes, _ := json.Marshal(statusResp.Result)
	if !strings.Contains(string(statusBytes), `"isError":false`) || !strings.Contains(string(statusBytes), `"scenario":"default"`) {
		t.Fatalf("expected status success, got %s", statusBytes)
	}

	// Write op save-entry blocked in default read-only mode.
	writeBlocked := sendAndRecv(`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"save-entry","request":{"entry":{"id":"water","name":"Water","kind":"expense","frequency":"monthly","startDate":"2026-01-01","amount":{"currency":"USD","amount":"45.00"}}}}}}`)
	blockedBytes, _ := json.Marshal(writeBlocked.Result)
	if !strings.Contains(string(blockedBytes), `"isError":true`) || !strings.Contains(string(blockedBytes), `"code":"write_not_permitted"`) {
		t.Fatalf("expected write_not_permitted, got %s", blockedBytes)
	}

	// Clean EOF shutdown.
	_ = inW.Close()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("mcp server returned error on EOF: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("mcp server did not exit on EOF")
	}

	// SQLite file bytes and StateSummary digest must remain completely unchanged.
	afterBytes, err := os.ReadFile(dbPath)
	if err != nil {
		t.Fatalf("read sqlite bytes: %v", err)
	}
	if !bytes.Equal(beforeBytes, afterBytes) {
		t.Fatal("SQLite bytes changed during read-only MCP e2e session")
	}
	hRO, err := planning.OpenReadOnly(ctx, dbPath)
	if err != nil {
		t.Fatalf("open read-only: %v", err)
	}
	afterState, err := hRO.StateSummary(ctx)
	_ = hRO.Close()
	if err != nil {
		t.Fatalf("state summary: %v", err)
	}
	if afterState.Digest != beforeState.Digest {
		t.Fatalf("digest changed: %q != %q", afterState.Digest, beforeState.Digest)
	}

	// With --allow-writes, save-entry succeeds and persists via PLANFI_DB.
	var writeOut bytes.Buffer
	writeReq := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"save-entry","request":{"entry":{"id":"water","name":"Water","kind":"expense","frequency":"monthly","startDate":"2026-01-01","amount":{"currency":"USD","amount":"45.00"}}}}}}` + "\n"
	if err := cli.Run(ctx, []string{"mcp", "--allow-writes"}, strings.NewReader(writeReq), &writeOut); err != nil {
		t.Fatalf("mcp --allow-writes failed: %v", err)
	}
	if !strings.Contains(writeOut.String(), `"isError":false`) {
		t.Fatalf("expected save-entry success with --allow-writes, got %s", writeOut.String())
	}
}
