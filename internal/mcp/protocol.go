// Package mcp implements a pure-Go standard-library Model Context Protocol (MCP)
// JSON-RPC 2.0 server over newline-delimited stdio streams.
package mcp

import (
	"encoding/json"
	"errors"
)

const (
	// JSONRPCVersion is the required JSON-RPC protocol version.
	JSONRPCVersion = "2.0"

	// ProtocolVersionLatest is the preferred MCP protocol version negotiated by the server.
	ProtocolVersionLatest = "2025-03-26"

	// ProtocolVersionLegacy is the previous MCP protocol version also supported by the server.
	ProtocolVersionLegacy = "2024-11-05"

	// MaxFrameBytes is the maximum permitted size of a single incoming JSON-RPC line (4 MiB).
	MaxFrameBytes = 4 << 20
)

// Standard JSON-RPC 2.0 error codes.
const (
	ErrCodeParse          = -32700
	ErrCodeInvalidRequest = -32600
	ErrCodeMethodNotFound = -32601
	ErrCodeInvalidParams  = -32602
	ErrCodeInternal       = -32603
)

// ErrInvalidParams may be wrapped by a ToolHandler to return JSON-RPC error -32602.
var ErrInvalidParams = errors.New("invalid params")

// Request is a decoded JSON-RPC 2.0 request or notification frame.
type Request struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

// Response is a JSON-RPC 2.0 response frame.
type Response struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *RPCError       `json:"error,omitempty"`
}

// RPCError is a JSON-RPC 2.0 error object.
type RPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

// ServerInfo identifies this MCP server in the initialize response.
type ServerInfo struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

// Capabilities advertises supported MCP server capabilities.
type Capabilities struct {
	Tools *ToolsCapability `json:"tools,omitempty"`
}

// ToolsCapability describes MCP tool list behavior.
type ToolsCapability struct {
	ListChanged bool `json:"listChanged"`
}

// InitializeParams holds client handshake metadata.
type InitializeParams struct {
	ProtocolVersion string         `json:"protocolVersion"`
	Capabilities    map[string]any `json:"capabilities,omitempty"`
	ClientInfo      map[string]any `json:"clientInfo,omitempty"`
}

// InitializeResult is returned from the MCP initialize method.
type InitializeResult struct {
	ProtocolVersion string       `json:"protocolVersion"`
	Capabilities    Capabilities `json:"capabilities"`
	ServerInfo      ServerInfo   `json:"serverInfo"`
	Instructions    string       `json:"instructions,omitempty"`
}

// ToolAnnotations advertises safety hints for an MCP tool.
type ToolAnnotations struct {
	Title           string `json:"title,omitempty"`
	ReadOnlyHint    bool   `json:"readOnlyHint"`
	DestructiveHint bool   `json:"destructiveHint"`
	IdempotentHint  bool   `json:"idempotentHint"`
	OpenWorldHint   bool   `json:"openWorldHint"`
}

// Tool describes one callable MCP tool in tools/list.
type Tool struct {
	Name        string           `json:"name"`
	Description string           `json:"description"`
	InputSchema map[string]any   `json:"inputSchema"`
	Annotations *ToolAnnotations `json:"annotations,omitempty"`
}

// ListToolsResult is returned from tools/list.
type ListToolsResult struct {
	Tools []Tool `json:"tools"`
}

// CallToolParams holds the tool name and JSON arguments for tools/call.
type CallToolParams struct {
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments,omitempty"`
}

// ContentItem is one content block inside CallToolResult.
type ContentItem struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

// CallToolResult is returned from tools/call.
type CallToolResult struct {
	Content           []ContentItem `json:"content"`
	StructuredContent any           `json:"structuredContent,omitempty"`
	IsError           bool          `json:"isError"`
}

// JSONToolResult constructs a CallToolResult whose text content and
// structuredContent both carry the JSON representation of structured.
func JSONToolResult(structured any, isError bool) (CallToolResult, error) {
	raw, err := json.Marshal(structured)
	if err != nil {
		return CallToolResult{}, err
	}
	return CallToolResult{
		Content:           []ContentItem{{Type: "text", Text: string(raw)}},
		StructuredContent: structured,
		IsError:           isError,
	}, nil
}

// NegotiateProtocolVersion selects a supported MCP protocol version.
func NegotiateProtocolVersion(requested string) string {
	switch requested {
	case ProtocolVersionLegacy:
		return ProtocolVersionLegacy
	case ProtocolVersionLatest:
		return ProtocolVersionLatest
	default:
		return ProtocolVersionLatest
	}
}
