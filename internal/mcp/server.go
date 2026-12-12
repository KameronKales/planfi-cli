package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
)

var rawNull = json.RawMessage("null")

// ToolHandler executes one registered MCP tool call.
type ToolHandler func(ctx context.Context, arguments json.RawMessage) (CallToolResult, error)

// ServerConfig configures an MCP stdio server.
type ServerConfig struct {
	Name          string
	Version       string
	Instructions  string
	MaxFrameBytes int
}

// Server serves MCP JSON-RPC 2.0 requests over newline-delimited stdio streams.
type Server struct {
	config   ServerConfig
	tools    []Tool
	handlers map[string]ToolHandler
}

// NewServer creates an MCP server with the supplied configuration.
func NewServer(cfg ServerConfig) *Server {
	if cfg.MaxFrameBytes <= 0 {
		cfg.MaxFrameBytes = MaxFrameBytes
	}
	return &Server{
		config:   cfg,
		handlers: make(map[string]ToolHandler),
	}
}

// RegisterTool registers a tool definition and its handler in deterministic order.
func (s *Server) RegisterTool(tool Tool, handler ToolHandler) {
	if tool.Name == "" {
		panic("mcp: tool name is required")
	}
	if handler == nil {
		panic(fmt.Sprintf("mcp: nil handler for tool %q", tool.Name))
	}
	if _, exists := s.handlers[tool.Name]; exists {
		panic(fmt.Sprintf("mcp: duplicate tool registration %q", tool.Name))
	}
	s.tools = append(s.tools, tool)
	s.handlers[tool.Name] = handler
}

// Tools returns a copy of the registered tool definitions in registration order.
func (s *Server) Tools() []Tool {
	out := make([]Tool, len(s.tools))
	copy(out, s.tools)
	return out
}

type incomingFrame struct {
	data      []byte
	oversized bool
	err       error
}

// Serve runs the newline-delimited JSON-RPC 2.0 loop until io.EOF or ctx cancellation.
// Only JSON-RPC 2.0 response frames are ever written to out.
func (s *Server) Serve(ctx context.Context, in io.Reader, out io.Writer) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil || in == nil {
		return nil
	}

	frames := make(chan incomingFrame)
	br := bufio.NewReaderSize(in, 64*1024)
	go func() {
		defer close(frames)
		for {
			data, oversized, err := readFrame(br, s.config.MaxFrameBytes)
			select {
			case frames <- incomingFrame{data: data, oversized: oversized, err: err}:
			case <-ctx.Done():
				return
			}
			if err != nil {
				return
			}
		}
	}()

	for {
		select {
		case <-ctx.Done():
			return nil
		case frame, ok := <-frames:
			if !ok {
				return nil
			}
			if frame.err != nil && !errors.Is(frame.err, io.EOF) {
				return frame.err
			}
			if frame.oversized {
				msg := "Invalid Request: frame exceeds 4 MiB limit"
				if s.config.MaxFrameBytes != MaxFrameBytes {
					msg = fmt.Sprintf("Invalid Request: frame exceeds %d byte limit", s.config.MaxFrameBytes)
				}
				if err := writeResponse(out, errorResponse(rawNull, ErrCodeInvalidRequest, msg)); err != nil {
					return err
				}
				if errors.Is(frame.err, io.EOF) {
					return nil
				}
				continue
			}
			trimmed := bytes.TrimSpace(frame.data)
			if len(trimmed) > 0 {
				resp := s.handleFrame(ctx, trimmed)
				if ctx.Err() != nil {
					return nil
				}
				if resp != nil {
					if err := writeResponse(out, resp); err != nil {
						return err
					}
				}
			}
			if errors.Is(frame.err, io.EOF) {
				return nil
			}
		}
	}
}

// readFrame reads one newline-delimited frame bounded by maxBytes.
// If a line exceeds maxBytes, readFrame discards the remainder through the next
// newline without allocating unbounded memory and returns oversized=true.
func readFrame(r *bufio.Reader, maxBytes int) ([]byte, bool, error) {
	var (
		buf       []byte
		oversized bool
	)
	for {
		chunk, err := r.ReadSlice('\n')
		switch {
		case err == nil:
			if oversized {
				return nil, true, nil
			}
			trimmed := stripLineEnding(chunk)
			if len(buf)+len(trimmed) > maxBytes {
				return nil, true, nil
			}
			buf = append(buf, trimmed...)
			return buf, false, nil

		case errors.Is(err, bufio.ErrBufferFull):
			if !oversized {
				if len(buf)+len(chunk) > maxBytes {
					oversized = true
					buf = nil
				} else {
					buf = append(buf, chunk...)
				}
			}

		case errors.Is(err, io.EOF):
			if oversized {
				return nil, true, io.EOF
			}
			trimmed := stripLineEnding(chunk)
			if len(buf)+len(trimmed) > maxBytes {
				return nil, true, io.EOF
			}
			if len(trimmed) > 0 {
				buf = append(buf, trimmed...)
			}
			return buf, false, io.EOF

		default:
			return nil, false, err
		}
	}
}

func stripLineEnding(b []byte) []byte {
	b = bytes.TrimSuffix(b, []byte{'\n'})
	b = bytes.TrimSuffix(b, []byte{'\r'})
	return b
}

func writeResponse(out io.Writer, resp *Response) error {
	raw, err := json.Marshal(resp)
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	_, err = out.Write(raw)
	return err
}

func errorResponse(id json.RawMessage, code int, message string) *Response {
	if len(bytes.TrimSpace(id)) == 0 {
		id = rawNull
	}
	return &Response{
		JSONRPC: JSONRPCVersion,
		ID:      id,
		Error:   &RPCError{Code: code, Message: message},
	}
}

func resultResponse(id json.RawMessage, result any) *Response {
	return &Response{
		JSONRPC: JSONRPCVersion,
		ID:      id,
		Result:  result,
	}
}

func (s *Server) handleFrame(ctx context.Context, raw []byte) *Response {
	if !json.Valid(raw) {
		return errorResponse(rawNull, ErrCodeParse, "Parse error: invalid JSON")
	}
	if raw[0] != '{' {
		return errorResponse(rawNull, ErrCodeInvalidRequest, "Invalid Request: expected JSON object")
	}

	var req Request
	if err := json.Unmarshal(raw, &req); err != nil {
		return errorResponse(rawNull, ErrCodeInvalidRequest, "Invalid Request: malformed JSON-RPC fields")
	}

	id := bytes.TrimSpace(req.ID)
	isNotification := len(id) == 0

	if req.JSONRPC != JSONRPCVersion || req.Method == "" {
		if isNotification || !validRequestID(id) {
			return errorResponse(rawNull, ErrCodeInvalidRequest, "Invalid Request: jsonrpc must be \"2.0\" and method must be non-empty")
		}
		return errorResponse(id, ErrCodeInvalidRequest, "Invalid Request: jsonrpc must be \"2.0\" and method must be non-empty")
	}

	if isNotification {
		// JSON-RPC 2.0 notifications (including notifications/initialized) emit no stdout response.
		return nil
	}

	if !validRequestID(id) {
		return errorResponse(rawNull, ErrCodeInvalidRequest, "Invalid Request: id must be a string, number, or null")
	}

	switch req.Method {
	case "initialize":
		return s.handleInitialize(id, req.Params)
	case "ping":
		return resultResponse(id, map[string]any{})
	case "tools/list":
		return s.handleToolsList(id, req.Params)
	case "tools/call":
		return s.handleToolsCall(ctx, id, req.Params)
	default:
		return errorResponse(id, ErrCodeMethodNotFound, fmt.Sprintf("Method not found: %s", req.Method))
	}
}

func validRequestID(raw json.RawMessage) bool {
	if len(raw) == 0 {
		return false
	}
	switch raw[0] {
	case '"', '-', '0', '1', '2', '3', '4', '5', '6', '7', '8', '9':
		return true
	default:
		return bytes.Equal(raw, rawNull)
	}
}

func (s *Server) handleInitialize(id, params json.RawMessage) *Response {
	var initParams InitializeParams
	trimmed := bytes.TrimSpace(params)
	if len(trimmed) > 0 && !bytes.Equal(trimmed, rawNull) {
		if trimmed[0] != '{' {
			return errorResponse(id, ErrCodeInvalidParams, "Invalid params: initialize params must be an object")
		}
		if err := json.Unmarshal(trimmed, &initParams); err != nil {
			return errorResponse(id, ErrCodeInvalidParams, fmt.Sprintf("Invalid params: %v", err))
		}
	}
	result := InitializeResult{
		ProtocolVersion: NegotiateProtocolVersion(initParams.ProtocolVersion),
		Capabilities: Capabilities{
			Tools: &ToolsCapability{ListChanged: false},
		},
		ServerInfo: ServerInfo{
			Name:    s.config.Name,
			Version: s.config.Version,
		},
		Instructions: s.config.Instructions,
	}
	return resultResponse(id, result)
}

func (s *Server) handleToolsList(id, params json.RawMessage) *Response {
	trimmed := bytes.TrimSpace(params)
	if len(trimmed) > 0 && !bytes.Equal(trimmed, rawNull) && trimmed[0] != '{' {
		return errorResponse(id, ErrCodeInvalidParams, "Invalid params: tools/list params must be an object")
	}
	return resultResponse(id, ListToolsResult{Tools: s.Tools()})
}

func (s *Server) handleToolsCall(ctx context.Context, id, params json.RawMessage) *Response {
	trimmed := bytes.TrimSpace(params)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return errorResponse(id, ErrCodeInvalidParams, "Invalid params: tools/call params must be an object")
	}
	var call CallToolParams
	if err := json.Unmarshal(trimmed, &call); err != nil {
		return errorResponse(id, ErrCodeInvalidParams, fmt.Sprintf("Invalid params: %v", err))
	}
	if call.Name == "" {
		return errorResponse(id, ErrCodeInvalidParams, "Invalid params: tool name is required")
	}
	args := bytes.TrimSpace(call.Arguments)
	if len(args) == 0 || bytes.Equal(args, rawNull) {
		args = json.RawMessage("{}")
	} else if args[0] != '{' {
		return errorResponse(id, ErrCodeInvalidParams, "Invalid params: tool arguments must be a JSON object")
	}

	handler, ok := s.handlers[call.Name]
	if !ok {
		return errorResponse(id, ErrCodeInvalidParams, fmt.Sprintf("Invalid params: unknown tool %q", call.Name))
	}

	res, err := handler(ctx, args)
	if err != nil {
		if errors.Is(err, ErrInvalidParams) {
			return errorResponse(id, ErrCodeInvalidParams, err.Error())
		}
		if ctx.Err() != nil {
			return nil
		}
		fallback, marshalErr := JSONToolResult(map[string]any{
			"code":    "tool_error",
			"message": err.Error(),
		}, true)
		if marshalErr != nil {
			return errorResponse(id, ErrCodeInternal, err.Error())
		}
		return resultResponse(id, fallback)
	}
	return resultResponse(id, res)
}
