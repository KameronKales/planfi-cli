package planfisdk

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"time"
)

const (
	defaultTransportTimeout = 30 * time.Second
	defaultMaxBytes         = 64 << 20 // 64 MiB
)

var (
	validOpName       = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)
	defaultHTTPClient = &http.Client{Timeout: defaultTransportTimeout}
)

// Transport executes a single typed PlanFi operation and returns the raw JSON
// result payload extracted from a validated apiVersion: 1 envelope.
type Transport interface {
	Call(ctx context.Context, op string, reqPayload []byte) ([]byte, error)
}

// MetadataTransport is optionally implemented by transports (such as CLITransport)
// that support PlanFi CLI discovery subcommands (version, catalog, schema, sample).
type MetadataTransport interface {
	RunRaw(ctx context.Context, args []string, body []byte) ([]byte, error)
}

// APIError represents a structured PlanFi apiVersion: 1 error envelope or a
// transport-level failure.
type APIError struct {
	Code       string `json:"code"`
	Message    string `json:"message"`
	Pointer    string `json:"pointer,omitempty"`
	Path       string `json:"path,omitempty"`
	Source     string `json:"source,omitempty"`
	Line       int    `json:"line,omitempty"`
	Column     int    `json:"column,omitempty"`
	ExitCode   int    `json:"-"`
	HTTPStatus int    `json:"-"`

	cause error
}

// Error implements the error interface.
func (e *APIError) Error() string {
	if e == nil {
		return "<nil>"
	}
	if e.Pointer != "" {
		return fmt.Sprintf("planfi %s (%s): %s", e.Code, e.Pointer, e.Message)
	}
	if e.Code != "" {
		return fmt.Sprintf("planfi %s: %s", e.Code, e.Message)
	}
	return e.Message
}

// Unwrap returns the underlying cause error (such as context.Canceled or
// context.DeadlineExceeded) so errors.Is and errors.As work transparently.
func (e *APIError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.cause
}

type apiEnvelope struct {
	APIVersion *int            `json:"apiVersion"`
	OK         *bool           `json:"ok"`
	Result     json.RawMessage `json:"result"`
	Error      *APIError       `json:"error"`
}

func boundedSnippet(raw []byte, limit int) string {
	trimmed := strings.TrimSpace(string(raw))
	if len(trimmed) <= limit {
		return trimmed
	}
	// Avoid splitting a multi-byte UTF-8 rune.
	cut := limit
	for cut > 0 && (trimmed[cut]&0xC0) == 0x80 {
		cut--
	}
	return trimmed[:cut]
}

// DecodeEnvelope validates a PlanFi apiVersion: 1 JSON response envelope and
// returns its raw result bytes or a typed *APIError.
//
// It enforces fail-closed reconciliation against httpStatus and exitCode:
//   - non-JSON bodies fail with code "invalid_response"
//   - apiVersion != 1 fails with code "incompatible_version"
//   - ok: false returns the structured *APIError (or "command_failed" if omitted)
//   - ok: true with httpStatus >= 400 (or non-2xx when httpStatus != 0) or
//     exitCode != 0 fails closed with code "command_failed"
func DecodeEnvelope(raw []byte, httpStatus, exitCode int) (json.RawMessage, error) {
	var env apiEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, &APIError{
			Code:       "invalid_response",
			Message:    fmt.Sprintf("PlanFi returned non-JSON output: %s", boundedSnippet(raw, 200)),
			HTTPStatus: httpStatus,
			ExitCode:   exitCode,
		}
	}
	if env.APIVersion == nil || *env.APIVersion != 1 {
		versionText := "<missing>"
		if env.APIVersion != nil {
			versionText = fmt.Sprintf("%d", *env.APIVersion)
		}
		return nil, &APIError{
			Code:       "incompatible_version",
			Message:    fmt.Sprintf("unsupported PlanFi apiVersion: %s", versionText),
			HTTPStatus: httpStatus,
			ExitCode:   exitCode,
		}
	}
	if env.OK == nil {
		return nil, &APIError{
			Code:       "invalid_response",
			Message:    "PlanFi response envelope missing ok field",
			HTTPStatus: httpStatus,
			ExitCode:   exitCode,
		}
	}
	if !*env.OK {
		if env.Error != nil {
			apiErr := *env.Error
			if apiErr.Code == "" {
				apiErr.Code = "command_failed"
			}
			apiErr.HTTPStatus = httpStatus
			apiErr.ExitCode = exitCode
			return nil, &apiErr
		}
		return nil, &APIError{
			Code:       "command_failed",
			Message:    "planfi operation failed",
			HTTPStatus: httpStatus,
			ExitCode:   exitCode,
		}
	}
	if httpStatus != 0 && (httpStatus < 200 || httpStatus >= 300) {
		return nil, &APIError{
			Code:       "command_failed",
			Message:    fmt.Sprintf("inconsistent HTTP status %d with ok:true envelope", httpStatus),
			HTTPStatus: httpStatus,
			ExitCode:   exitCode,
		}
	}
	if exitCode != 0 {
		return nil, &APIError{
			Code:       "command_failed",
			Message:    fmt.Sprintf("planfi exited with status %d despite ok:true envelope", exitCode),
			HTTPStatus: httpStatus,
			ExitCode:   exitCode,
		}
	}
	return env.Result, nil
}

func validateOpName(op string) error {
	if !validOpName.MatchString(op) {
		return &APIError{
			Code:    "invalid_input",
			Message: fmt.Sprintf("invalid operation name %q", op),
		}
	}
	return nil
}

func normalizePayload(reqPayload []byte) []byte {
	if len(bytes.TrimSpace(reqPayload)) == 0 {
		return []byte("{}")
	}
	return reqPayload
}

// HTTPTransport invokes PlanFi operations over the policy-free planfi.http-ops/v1
// contract (POST <BaseURL>/v1/ops/<op>).
//
// HTTPTransport intentionally contains no hardcoded authentication or tenant
// headers; callers attach custom headers, signatures, or correlation metadata
// via ModifyRequest.
type HTTPTransport struct {
	BaseURL          string
	Client           *http.Client
	ModifyRequest    func(ctx context.Context, req *http.Request, body []byte) error
	MaxResponseBytes int64
}

func (t *HTTPTransport) validateBaseURL() (string, error) {
	base := strings.TrimSpace(t.BaseURL)
	if base == "" {
		return "", &APIError{
			Code:    "invalid_input",
			Message: "HTTPTransport BaseURL must be non-empty",
		}
	}
	u, err := url.Parse(base)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", &APIError{
			Code:    "invalid_input",
			Message: "HTTPTransport BaseURL must be a valid http or https URL",
		}
	}
	return strings.TrimRight(base, "/"), nil
}

func wrapContextOrTransportErr(ctx context.Context, err error, label string) error {
	if errors.Is(err, context.Canceled) || errors.Is(ctx.Err(), context.Canceled) {
		cause := err
		if !errors.Is(err, context.Canceled) {
			cause = ctx.Err()
		}
		return &APIError{
			Code:    "canceled",
			Message: label + " was canceled",
			cause:   cause,
		}
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
		cause := err
		if !errors.Is(err, context.DeadlineExceeded) {
			cause = ctx.Err()
		}
		return &APIError{
			Code:    "timeout",
			Message: label + " timed out",
			cause:   cause,
		}
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return &APIError{
			Code:    "timeout",
			Message: label + " timed out",
			cause:   err,
		}
	}
	return &APIError{
		Code:    "command_failed",
		Message: label + " failed",
		cause:   err,
	}
}

// Call executes POST <BaseURL>/v1/ops/<op> and returns the decoded result JSON.
func (t *HTTPTransport) Call(ctx context.Context, op string, reqPayload []byte) ([]byte, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := validateOpName(op); err != nil {
		return nil, err
	}
	base, err := t.validateBaseURL()
	if err != nil {
		return nil, err
	}
	if ctx.Err() != nil {
		return nil, wrapContextOrTransportErr(ctx, ctx.Err(), "planfi HTTP request")
	}

	payload := normalizePayload(reqPayload)
	endpoint := base + "/v1/ops/" + op

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return nil, &APIError{
			Code:    "invalid_input",
			Message: "failed to construct HTTP request",
			cause:   err,
		}
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")

	if t.ModifyRequest != nil {
		bodyCopy := make([]byte, len(payload))
		copy(bodyCopy, payload)
		if err := t.ModifyRequest(ctx, req, bodyCopy); err != nil {
			if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
				return nil, wrapContextOrTransportErr(ctx, err, "planfi HTTP request modifier")
			}
			// Never echo request headers (Authorization, signatures, tenant headers) in APIError.Message.
			return nil, &APIError{
				Code:    "invalid_input",
				Message: "request modifier aborted HTTP call",
				cause:   err,
			}
		}
	}

	client := t.Client
	if client == nil {
		client = defaultHTTPClient
	}

	resp, err := client.Do(req)
	if err != nil {
		return nil, wrapContextOrTransportErr(ctx, err, "planfi HTTP request")
	}
	defer resp.Body.Close()

	maxBytes := t.MaxResponseBytes
	if maxBytes <= 0 {
		maxBytes = defaultMaxBytes
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return nil, wrapContextOrTransportErr(ctx, err, "planfi HTTP response read")
	}
	if int64(len(body)) > maxBytes {
		return nil, &APIError{
			Code:       "invalid_response",
			Message:    fmt.Sprintf("planfi HTTP response exceeded maximum size of %d bytes", maxBytes),
			HTTPStatus: resp.StatusCode,
		}
	}

	res, err := DecodeEnvelope(body, resp.StatusCode, 0)
	if err != nil {
		return nil, err
	}
	return res, nil
}

// CLITransport invokes PlanFi operations offline via `<Binary> --json [--db <DB>] ops <op>`.
type CLITransport struct {
	Binary         string
	DB             string
	Timeout        time.Duration
	MaxOutputBytes int64
}

func (t *CLITransport) resolveBinary() string {
	if b := strings.TrimSpace(t.Binary); b != "" {
		return b
	}
	if b := strings.TrimSpace(os.Getenv("PLANFI_BIN")); b != "" {
		return b
	}
	return "planfi"
}

type limitedBuffer struct {
	buf      bytes.Buffer
	limit    int64
	overflow bool
}

func (l *limitedBuffer) Write(p []byte) (int, error) {
	if l.overflow {
		return len(p), nil
	}
	remaining := l.limit - int64(l.buf.Len())
	if int64(len(p)) > remaining {
		if remaining > 0 {
			_, _ = l.buf.Write(p[:remaining])
		}
		l.overflow = true
		return len(p), nil
	}
	return l.buf.Write(p)
}

// Call executes `<Binary> --json [--db <DB>] ops <op>` with reqPayload on stdin.
func (t *CLITransport) Call(ctx context.Context, op string, reqPayload []byte) ([]byte, error) {
	if err := validateOpName(op); err != nil {
		return nil, err
	}
	return t.RunRaw(ctx, []string{"ops", op}, normalizePayload(reqPayload))
}

// RunRaw executes `<Binary> --json [--db <DB>] <args...>` with optional stdin body
// and decodes the apiVersion: 1 JSON envelope.
func (t *CLITransport) RunRaw(ctx context.Context, args []string, body []byte) ([]byte, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil {
		return nil, wrapContextOrTransportErr(ctx, ctx.Err(), "planfi CLI operation")
	}
	if strings.HasPrefix(t.DB, "-") {
		return nil, &APIError{
			Code:    "invalid_input",
			Message: fmt.Sprintf("invalid database path %q: must not start with '-'", t.DB),
		}
	}

	fullArgs := make([]string, 0, len(args)+3)
	fullArgs = append(fullArgs, "--json")
	if t.DB != "" {
		fullArgs = append(fullArgs, "--db", t.DB)
	}
	fullArgs = append(fullArgs, args...)

	timeout := t.Timeout
	if timeout <= 0 {
		timeout = defaultTransportTimeout
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	maxBytes := t.MaxOutputBytes
	if maxBytes <= 0 {
		maxBytes = defaultMaxBytes
	}

	cmd := exec.CommandContext(runCtx, t.resolveBinary(), fullArgs...)
	if len(body) > 0 {
		cmd.Stdin = bytes.NewReader(body)
	}
	stdout := &limitedBuffer{limit: maxBytes}
	stderr := &limitedBuffer{limit: 4096}
	cmd.Stdout = stdout
	cmd.Stderr = stderr

	runErr := cmd.Run()

	exitCode := 0
	if runErr != nil {
		var exitErr *exec.ExitError
		if errors.As(runErr, &exitErr) {
			exitCode = exitErr.ExitCode()
		} else {
			exitCode = 1
		}
	}

	if ctx.Err() != nil {
		apiErr := wrapContextOrTransportErr(ctx, ctx.Err(), "planfi CLI operation").(*APIError)
		apiErr.ExitCode = exitCode
		return nil, apiErr
	}
	if runCtx.Err() != nil {
		apiErr := wrapContextOrTransportErr(runCtx, runCtx.Err(), "planfi CLI operation").(*APIError)
		apiErr.ExitCode = exitCode
		return nil, apiErr
	}

	if stdout.overflow {
		return nil, &APIError{
			Code:     "invalid_response",
			Message:  fmt.Sprintf("planfi CLI output exceeded maximum size of %d bytes", maxBytes),
			ExitCode: exitCode,
		}
	}

	rawOut := stdout.buf.Bytes()
	if len(bytes.TrimSpace(rawOut)) == 0 {
		if runErr != nil {
			msg := runErr.Error()
			if errText := strings.TrimSpace(stderr.buf.String()); errText != "" {
				msg = boundedSnippet([]byte(errText), 200)
			}
			return nil, &APIError{
				Code:     "command_failed",
				Message:  msg,
				ExitCode: exitCode,
				cause:    runErr,
			}
		}
		return nil, &APIError{
			Code:     "invalid_response",
			Message:  "PlanFi returned empty output",
			ExitCode: exitCode,
		}
	}

	res, err := DecodeEnvelope(rawOut, 0, exitCode)
	if err != nil {
		return nil, err
	}
	return res, nil
}

// CatalogFilter narrows the operations returned by Client.Catalog.
type CatalogFilter struct {
	Domain            string
	Access            string
	Search            string
	ExcludeDeprecated bool
}

// OperationInfo describes a registered PlanFi operation from `ops catalog`.
type OperationInfo struct {
	Name            string `json:"name"`
	Domain          string `json:"domain"`
	Description     string `json:"description"`
	HouseholdAccess string `json:"householdAccess"`
	DeprecatedFor   string `json:"deprecatedFor,omitempty"`
}

// SchemaOptions controls `ops schema` output formatting.
type SchemaOptions struct {
	Compact bool
	Example bool
	Result  bool
}

// Client provides typed and raw access to PlanFi operations over any Transport.
type Client struct {
	transport Transport
}

// NewClient constructs a PlanFi Client backed by transport.
func NewClient(transport Transport) *Client {
	return &Client{transport: transport}
}

// CallRaw invokes op with a raw JSON request payload and returns the raw JSON result.
func (c *Client) CallRaw(ctx context.Context, op string, reqPayload []byte) ([]byte, error) {
	if c == nil || c.transport == nil {
		return nil, &APIError{
			Code:    "invalid_input",
			Message: "client transport is nil",
		}
	}
	if err := validateOpName(op); err != nil {
		return nil, err
	}
	return c.transport.Call(ctx, op, normalizePayload(reqPayload))
}

// Call marshals req to JSON, invokes op, and unmarshals the response into out (if non-nil).
func (c *Client) Call(ctx context.Context, op string, req any, out any) error {
	var payload []byte
	if req == nil {
		payload = []byte("{}")
	} else {
		var err error
		payload, err = json.Marshal(req)
		if err != nil {
			return &APIError{
				Code:    "invalid_input",
				Message: fmt.Sprintf("marshal request for %s: %v", op, err),
				cause:   err,
			}
		}
	}
	raw, err := c.CallRaw(ctx, op, payload)
	if err != nil {
		return err
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return &APIError{
			Code:    "invalid_response",
			Message: fmt.Sprintf("decode response for %s: %v", op, err),
			cause:   err,
		}
	}
	return nil
}

func (c *Client) metadataTransport() (MetadataTransport, error) {
	if c == nil || c.transport == nil {
		return nil, &APIError{
			Code:    "invalid_input",
			Message: "client transport is nil",
		}
	}
	mt, ok := c.transport.(MetadataTransport)
	if !ok {
		return nil, &APIError{
			Code:    "invalid_input",
			Message: "configured transport does not support CLI metadata commands",
		}
	}
	return mt, nil
}

// Version returns the installed PlanFi binary version string via `planfi --json version`.
func (c *Client) Version(ctx context.Context) (string, error) {
	mt, err := c.metadataTransport()
	if err != nil {
		return "", err
	}
	raw, err := mt.RunRaw(ctx, []string{"version"}, nil)
	if err != nil {
		return "", err
	}
	var payload struct {
		Version string `json:"version"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil || payload.Version == "" {
		return "", &APIError{
			Code:    "invalid_response",
			Message: "PlanFi returned an unexpected version payload",
		}
	}
	return payload.Version, nil
}

// Catalog lists registered PlanFi operations matching filter via `planfi --json ops catalog`.
func (c *Client) Catalog(ctx context.Context, filter CatalogFilter) ([]OperationInfo, error) {
	mt, err := c.metadataTransport()
	if err != nil {
		return nil, err
	}
	args := []string{"ops", "catalog"}
	if filter.Domain != "" {
		args = append(args, "-domain", filter.Domain)
	}
	if filter.Access != "" {
		args = append(args, "-access", filter.Access)
	}
	if filter.Search != "" {
		args = append(args, "-search", filter.Search)
	}
	if filter.ExcludeDeprecated {
		args = append(args, "-exclude-deprecated")
	}
	raw, err := mt.RunRaw(ctx, args, nil)
	if err != nil {
		return nil, err
	}
	var ops []OperationInfo
	if err := json.Unmarshal(raw, &ops); err != nil {
		return nil, &APIError{
			Code:    "invalid_response",
			Message: fmt.Sprintf("decode catalog response: %v", err),
			cause:   err,
		}
	}
	return ops, nil
}

// HasOperation reports whether name is a registered operation in the installed CLI catalog.
func (c *Client) HasOperation(ctx context.Context, name string) (bool, error) {
	if !validOpName.MatchString(name) {
		return false, nil
	}
	ops, err := c.Catalog(ctx, CatalogFilter{})
	if err != nil {
		return false, err
	}
	for _, op := range ops {
		if op.Name == name {
			return true, nil
		}
	}
	return false, nil
}

// Schema returns the Draft 2020-12 JSON Schema for name via `planfi --json ops schema`.
func (c *Client) Schema(ctx context.Context, name string, opts SchemaOptions) (json.RawMessage, error) {
	if err := validateOpName(name); err != nil {
		return nil, err
	}
	mt, err := c.metadataTransport()
	if err != nil {
		return nil, err
	}
	args := []string{"ops", "schema"}
	if opts.Result {
		args = append(args, "-result")
	}
	if opts.Compact {
		args = append(args, "-compact")
	}
	if opts.Example {
		args = append(args, "-example")
	}
	args = append(args, name)
	raw, err := mt.RunRaw(ctx, args, nil)
	if err != nil {
		return nil, err
	}
	return json.RawMessage(raw), nil
}

// Sample returns the sample JSON request for name via `planfi --json ops sample`.
func (c *Client) Sample(ctx context.Context, name string) (json.RawMessage, error) {
	if err := validateOpName(name); err != nil {
		return nil, err
	}
	mt, err := c.metadataTransport()
	if err != nil {
		return nil, err
	}
	raw, err := mt.RunRaw(ctx, []string{"ops", "sample", name}, nil)
	if err != nil {
		return nil, err
	}
	return json.RawMessage(raw), nil
}
