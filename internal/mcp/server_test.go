package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"
	"time"
)

func decodeResponses(t *testing.T, raw string) []Response {
	t.Helper()
	var out []Response
	for _, line := range strings.Split(strings.TrimRight(raw, "\n"), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var resp Response
		if err := json.Unmarshal([]byte(line), &resp); err != nil {
			t.Fatalf("non-JSON-RPC line on stdout: %q (%v)", line, err)
		}
		if resp.JSONRPC != JSONRPCVersion {
			t.Fatalf("unexpected jsonrpc version %q in %q", resp.JSONRPC, line)
		}
		out = append(out, resp)
	}
	return out
}

func newTestServer() *Server {
	s := NewServer(ServerConfig{
		Name:         "planfi",
		Version:      "0.1.0-test",
		Instructions: "Offline PlanFi MCP test server",
	})
	s.RegisterTool(Tool{
		Name:        "echo_tool",
		Description: "Echo input message.",
		InputSchema: map[string]any{
			"$schema":              "https://json-schema.org/draft/2020-12/schema",
			"type":                 "object",
			"additionalProperties": false,
			"properties": map[string]any{
				"msg": map[string]any{"type": "string"},
			},
		},
		Annotations: &ToolAnnotations{
			Title:           "Echo",
			ReadOnlyHint:    true,
			DestructiveHint: false,
			IdempotentHint:  true,
			OpenWorldHint:   false,
		},
	}, func(_ context.Context, args json.RawMessage) (CallToolResult, error) {
		var in map[string]any
		if err := json.Unmarshal(args, &in); err != nil {
			return CallToolResult{}, err
		}
		return JSONToolResult(map[string]any{"echo": in}, false)
	})
	s.RegisterTool(Tool{
		Name:        "fail_tool",
		Description: "Always fails.",
		InputSchema: map[string]any{
			"$schema": "https://json-schema.org/draft/2020-12/schema",
			"type":    "object",
		},
		Annotations: &ToolAnnotations{OpenWorldHint: false},
	}, func(_ context.Context, _ json.RawMessage) (CallToolResult, error) {
		return CallToolResult{}, errors.New("boom")
	})
	return s
}

func TestMCPProtocolLifecycleAndNegotiation(t *testing.T) {
	for _, tc := range []struct {
		name      string
		requested string
		want      string
	}{
		{name: "latest_2025_03_26", requested: "2025-03-26", want: "2025-03-26"},
		{name: "legacy_2024_11_05", requested: "2024-11-05", want: "2024-11-05"},
		{name: "unknown_falls_back_to_latest", requested: "2099-01-01", want: "2025-03-26"},
		{name: "empty_falls_back_to_latest", requested: "", want: "2025-03-26"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newTestServer()
			var reqs strings.Builder
			reqs.WriteString(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"` + tc.requested + `","clientInfo":{"name":"test"}}}` + "\n")
			reqs.WriteString(`{"jsonrpc":"2.0","method":"notifications/initialized"}` + "\n")
			reqs.WriteString(`{"jsonrpc":"2.0","method":"notifications/custom","params":{"ignored":true}}` + "\n")
			reqs.WriteString(`{"jsonrpc":"2.0","id":"p-1","method":"ping"}` + "\n")
			reqs.WriteString(`{"jsonrpc":"2.0","id":2,"method":"tools/list"}` + "\n")
			reqs.WriteString(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"echo_tool","arguments":{"msg":"hello"}}}` + "\n")
			reqs.WriteString(`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"fail_tool"}}` + "\n")

			var out bytes.Buffer
			if err := s.Serve(context.Background(), strings.NewReader(reqs.String()), &out); err != nil {
				t.Fatalf("Serve returned error: %v", err)
			}

			// Notifications must emit zero frames: 5 requests => exactly 5 responses.
			responses := decodeResponses(t, out.String())
			if len(responses) != 5 {
				t.Fatalf("expected 5 responses, got %d:\n%s", len(responses), out.String())
			}

			// 1. initialize
			if responses[0].Error != nil || string(responses[0].ID) != "1" {
				t.Fatalf("unexpected initialize response: %+v", responses[0])
			}
			initBytes, _ := json.Marshal(responses[0].Result)
			var initRes InitializeResult
			if err := json.Unmarshal(initBytes, &initRes); err != nil {
				t.Fatalf("decode initialize result: %v", err)
			}
			if initRes.ProtocolVersion != tc.want {
				t.Fatalf("protocolVersion = %q, want %q", initRes.ProtocolVersion, tc.want)
			}
			if initRes.Capabilities.Tools == nil || initRes.Capabilities.Tools.ListChanged {
				t.Fatalf("unexpected capabilities: %+v", initRes.Capabilities)
			}
			if initRes.ServerInfo.Name != "planfi" || initRes.ServerInfo.Version != "0.1.0-test" {
				t.Fatalf("unexpected serverInfo: %+v", initRes.ServerInfo)
			}

			// 2. ping -> {}
			if responses[1].Error != nil || string(responses[1].ID) != `"p-1"` {
				t.Fatalf("unexpected ping response: %+v", responses[1])
			}
			pingBytes, _ := json.Marshal(responses[1].Result)
			if string(pingBytes) != "{}" {
				t.Fatalf("ping result = %s, want {}", pingBytes)
			}

			// 3. tools/list
			if responses[2].Error != nil || string(responses[2].ID) != "2" {
				t.Fatalf("unexpected tools/list response: %+v", responses[2])
			}
			listBytes, _ := json.Marshal(responses[2].Result)
			var listRes ListToolsResult
			if err := json.Unmarshal(listBytes, &listRes); err != nil {
				t.Fatalf("decode tools/list: %v", err)
			}
			if len(listRes.Tools) != 2 || listRes.Tools[0].Name != "echo_tool" {
				t.Fatalf("unexpected tools list: %+v", listRes.Tools)
			}
			if listRes.Tools[0].Annotations == nil || !listRes.Tools[0].Annotations.ReadOnlyHint || listRes.Tools[0].Annotations.OpenWorldHint {
				t.Fatalf("unexpected annotations: %+v", listRes.Tools[0].Annotations)
			}

			// 4. tools/call echo_tool
			if responses[3].Error != nil || string(responses[3].ID) != "3" {
				t.Fatalf("unexpected tools/call response: %+v", responses[3])
			}
			callBytes, _ := json.Marshal(responses[3].Result)
			var callRes CallToolResult
			if err := json.Unmarshal(callBytes, &callRes); err != nil {
				t.Fatalf("decode tools/call: %v", err)
			}
			if callRes.IsError || len(callRes.Content) != 1 || callRes.Content[0].Type != "text" || !strings.Contains(callRes.Content[0].Text, `"hello"`) {
				t.Fatalf("unexpected call result: %+v", callRes)
			}
			if callRes.StructuredContent == nil {
				t.Fatalf("expected structuredContent in call result: %+v", callRes)
			}

			// 5. tools/call fail_tool converts handler error into isError:true without crashing
			if responses[4].Error != nil || string(responses[4].ID) != "4" {
				t.Fatalf("unexpected fail_tool response: %+v", responses[4])
			}
			failBytes, _ := json.Marshal(responses[4].Result)
			var failRes CallToolResult
			if err := json.Unmarshal(failBytes, &failRes); err != nil {
				t.Fatalf("decode fail_tool result: %v", err)
			}
			if !failRes.IsError {
				t.Fatalf("expected isError:true on fail_tool: %+v", failRes)
			}
		})
	}
}

func TestMCPJSONRPCErrorCodes(t *testing.T) {
	s := newTestServer()
	lines := []string{
		`{not valid json`, // -32700 parse error
		`[1,2,3]`,         // -32600 invalid request (non-object)
		`{"jsonrpc":"1.0","id":1,"method":"ping"}`,                                                     // -32600 invalid jsonrpc version
		`{"jsonrpc":"2.0","id":2,"method":""}`,                                                         // -32600 empty method
		`{"jsonrpc":"2.0","id":{"bad":true},"method":"ping"}`,                                          // -32600 invalid id type
		`{"jsonrpc":"2.0","id":3,"method":"does/not/exist"}`,                                           // -32601 method not found
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":"bad"}`,                                // -32602 non-object params
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":""}}`,                          // -32602 missing tool name
		`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"unknown_tool"}}`,              // -32602 unknown tool
		`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"echo_tool","arguments":[1]}}`, // -32602 non-object args
	}
	wantCodes := []int{
		ErrCodeParse,
		ErrCodeInvalidRequest,
		ErrCodeInvalidRequest,
		ErrCodeInvalidRequest,
		ErrCodeInvalidRequest,
		ErrCodeMethodNotFound,
		ErrCodeInvalidParams,
		ErrCodeInvalidParams,
		ErrCodeInvalidParams,
		ErrCodeInvalidParams,
	}

	var out bytes.Buffer
	if err := s.Serve(context.Background(), strings.NewReader(strings.Join(lines, "\n")+"\n"), &out); err != nil {
		t.Fatalf("Serve error: %v", err)
	}
	responses := decodeResponses(t, out.String())
	if len(responses) != len(wantCodes) {
		t.Fatalf("got %d responses, want %d:\n%s", len(responses), len(wantCodes), out.String())
	}
	for i, want := range wantCodes {
		if responses[i].Error == nil {
			t.Fatalf("case %d: expected error code %d, got result %+v", i, want, responses[i].Result)
		}
		if responses[i].Error.Code != want {
			t.Fatalf("case %d: error code = %d, want %d (msg=%q)", i, responses[i].Error.Code, want, responses[i].Error.Message)
		}
	}
}

func TestMCPFrameLimitDrainAndRecovery(t *testing.T) {
	s := newTestServer()

	// Build a single line exceeding 4 MiB (4<<20 bytes), followed immediately by a valid ping frame.
	oversized := `{"jsonrpc":"2.0","id":99,"method":"ping","params":{"pad":"` + strings.Repeat("a", MaxFrameBytes+256) + `"}}` + "\n"
	validPing := `{"jsonrpc":"2.0","id":"after-oversized","method":"ping"}` + "\n"
	trailingOversized := strings.Repeat("x", MaxFrameBytes+10) // EOF without trailing newline

	in := io.MultiReader(
		strings.NewReader(oversized),
		strings.NewReader(validPing),
		strings.NewReader(trailingOversized),
	)
	var out bytes.Buffer
	if err := s.Serve(context.Background(), in, &out); err != nil {
		t.Fatalf("Serve error: %v", err)
	}

	responses := decodeResponses(t, out.String())
	if len(responses) != 3 {
		t.Fatalf("got %d responses, want 3:\n%s", len(responses), out.String())
	}
	if responses[0].Error == nil || responses[0].Error.Code != ErrCodeInvalidRequest || !strings.Contains(responses[0].Error.Message, "4 MiB") {
		t.Fatalf("unexpected oversized error response: %+v", responses[0])
	}
	if string(responses[0].ID) != "null" {
		t.Fatalf("oversized response id = %s, want null", responses[0].ID)
	}
	if responses[1].Error != nil || string(responses[1].ID) != `"after-oversized"` {
		t.Fatalf("server failed to recover after oversized line: %+v", responses[1])
	}
	if responses[2].Error == nil || responses[2].Error.Code != ErrCodeInvalidRequest {
		t.Fatalf("unexpected trailing oversized error response: %+v", responses[2])
	}
}

func TestMCPContextCancelShutdown(t *testing.T) {
	s := newTestServer()
	pr, pw := io.Pipe()
	defer pw.Close()

	ctx, cancel := context.WithCancel(context.Background())
	var out bytes.Buffer
	done := make(chan error, 1)
	go func() {
		done <- s.Serve(ctx, pr, &out)
	}()

	// Write one valid ping, then cancel while the reader blocks on the pipe.
	if _, err := io.WriteString(pw, "{\"jsonrpc\":\"2.0\",\"id\":1,\"method\":\"ping\"}\n"); err != nil {
		t.Fatal(err)
	}
	// Give the loop a brief moment to emit the ping response before canceling.
	time.Sleep(25 * time.Millisecond)
	cancel()

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Serve on cancel returned %v, want nil", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Serve did not exit promptly after context cancellation")
	}
	_ = pr.Close()

	responses := decodeResponses(t, out.String())
	if len(responses) != 1 || responses[0].Error != nil {
		t.Fatalf("unexpected output on cancel shutdown: %q", out.String())
	}
}
