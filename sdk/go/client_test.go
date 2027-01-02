package planfisdk

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"go/parser"
	"go/token"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

var (
	testBinOnce sync.Once
	testBinPath string
	testBinErr  error
	testBinDir  string
)

func TestMain(m *testing.M) {
	code := m.Run()
	if testBinDir != "" {
		_ = os.RemoveAll(testBinDir)
	}
	os.Exit(code)
}

func repoRoot(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("failed to locate test file path")
	}
	return filepath.Clean(filepath.Join(filepath.Dir(file), "..", ".."))
}

func buildTestBinary(t *testing.T) string {
	t.Helper()
	if envBin := strings.TrimSpace(os.Getenv("PLANFI_BIN")); envBin != "" {
		return envBin
	}
	root := repoRoot(t)
	testBinOnce.Do(func() {
		dir, err := os.MkdirTemp("", "planfi-sdk-bin-*")
		if err != nil {
			testBinErr = err
			return
		}
		testBinDir = dir
		binName := "planfi"
		if runtime.GOOS == "windows" {
			binName += ".exe"
		}
		outPath := filepath.Join(dir, binName)
		cmd := exec.Command("go", "build", "-o", outPath, "./cmd/planfi")
		cmd.Dir = root
		out, err := cmd.CombinedOutput()
		if err != nil {
			testBinErr = fmt.Errorf("build planfi test binary: %w\n%s", err, string(out))
			return
		}
		testBinPath = outPath
	})
	if testBinErr != nil {
		t.Fatal(testBinErr)
	}
	return testBinPath
}

func newCLITestClient(t *testing.T) (*Client, string) {
	t.Helper()
	bin := buildTestBinary(t)
	dbPath := filepath.Join(t.TempDir(), "household.db")
	c := NewClient(&CLITransport{
		Binary:  bin,
		DB:      dbPath,
		Timeout: 30 * time.Second,
	})
	return c, dbPath
}

func TestHTTPTransportContract(t *testing.T) {
	// 1. Policy-free check: HTTPTransport must have zero hardcoded tenant/auth fields.
	htType := reflect.TypeFor[HTTPTransport]()
	for i := 0; i < htType.NumField(); i++ {
		name := strings.ToLower(htType.Field(i).Name)
		for _, forbidden := range []string{"household", "tenant", "auth", "token", "secret", "sign"} {
			if strings.Contains(name, forbidden) {
				t.Fatalf("HTTPTransport must be policy-free, found forbidden field %q", htType.Field(i).Name)
			}
		}
	}
	if defaultHTTPClient.Timeout != 30*time.Second {
		t.Fatalf("defaultHTTPClient.Timeout = %s, want 30s", defaultHTTPClient.Timeout)
	}

	// 2. Normal request with ModifyRequest attaching custom headers + default {} body.
	t.Run("success_and_modify_request", func(t *testing.T) {
		var gotMethod, gotPath, gotContentType, gotAccept, gotHousehold, gotAuth, gotBody string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotMethod = r.Method
			gotPath = r.URL.Path
			gotContentType = r.Header.Get("Content-Type")
			gotAccept = r.Header.Get("Accept")
			gotHousehold = r.Header.Get("X-Household-Id")
			gotAuth = r.Header.Get("Authorization")
			b, _ := io.ReadAll(r.Body)
			gotBody = string(b)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"apiVersion":1,"ok":true,"result":{"currency":"USD","amount":"12.34"}}`))
		}))
		defer srv.Close()

		tr := &HTTPTransport{
			BaseURL: srv.URL + "/",
			ModifyRequest: func(ctx context.Context, req *http.Request, body []byte) error {
				req.Header.Set("X-Household-Id", "hh-42")
				req.Header.Set("Authorization", "Bearer super-secret-token")
				if string(body) != "{}" {
					return fmt.Errorf("unexpected body %q", string(body))
				}
				return nil
			},
		}
		raw, err := tr.Call(context.Background(), "household-state", nil)
		if err != nil {
			t.Fatalf("HTTPTransport.Call failed: %v", err)
		}
		if gotMethod != http.MethodPost || gotPath != "/v1/ops/household-state" {
			t.Fatalf("unexpected request %s %s", gotMethod, gotPath)
		}
		if gotContentType != "application/json" || gotAccept != "application/json" {
			t.Fatalf("unexpected content headers: Content-Type=%q Accept=%q", gotContentType, gotAccept)
		}
		if gotHousehold != "hh-42" || gotAuth != "Bearer super-secret-token" {
			t.Fatalf("custom headers not applied: X-Household-Id=%q Authorization=%q", gotHousehold, gotAuth)
		}
		if gotBody != "{}" {
			t.Fatalf("got body %q, want {}", gotBody)
		}
		var u USD
		if err := json.Unmarshal(raw, &u); err != nil || u.Amount != "12.34" {
			t.Fatalf("unexpected result %s (err=%v)", string(raw), err)
		}
	})

	// 3. Invalid op names and invalid BaseURL rejected BEFORE any I/O.
	t.Run("reject_invalid_op_and_base_url_before_io", func(t *testing.T) {
		called := false
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			called = true
			w.WriteHeader(http.StatusOK)
		}))
		defer srv.Close()

		tr := &HTTPTransport{BaseURL: srv.URL}
		for _, badOp := range []string{"", "../secret", "foo?bar=1", "--help", "-lead", "UpperCase", "has space", "a/b"} {
			_, err := tr.Call(context.Background(), badOp, []byte("{}"))
			var apiErr *APIError
			if !errors.As(err, &apiErr) || apiErr.Code != "invalid_input" {
				t.Errorf("op %q: expected invalid_input APIError, got %v", badOp, err)
			}
		}
		for _, badURL := range []string{"", "ftp://example.com", "file:///etc/passwd", "not-a-url", "http://"} {
			badTr := &HTTPTransport{BaseURL: badURL}
			_, err := badTr.Call(context.Background(), "forecast", []byte("{}"))
			var apiErr *APIError
			if !errors.As(err, &apiErr) || apiErr.Code != "invalid_input" {
				t.Errorf("BaseURL %q: expected invalid_input APIError, got %v", badURL, err)
			}
		}
		if called {
			t.Fatal("server should never be contacted for invalid op or BaseURL")
		}
	})

	// 4. ModifyRequest error aborts before I/O and never leaks request headers in APIError.Message.
	t.Run("modify_request_error_no_header_leak", func(t *testing.T) {
		called := false
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			called = true
		}))
		defer srv.Close()

		const secretHeader = "Bearer top-secret-hmac-999"
		tr := &HTTPTransport{
			BaseURL: srv.URL,
			ModifyRequest: func(ctx context.Context, req *http.Request, body []byte) error {
				req.Header.Set("Authorization", secretHeader)
				return errors.New("signing key unavailable")
			},
		}
		_, err := tr.Call(context.Background(), "forecast", []byte("{}"))
		if called {
			t.Fatal("HTTP request should have been aborted before I/O")
		}
		var apiErr *APIError
		if !errors.As(err, &apiErr) {
			t.Fatalf("expected *APIError, got %T (%v)", err, err)
		}
		if strings.Contains(apiErr.Message, secretHeader) || strings.Contains(apiErr.Error(), secretHeader) {
			t.Fatalf("APIError leaked request header value: %q", apiErr.Error())
		}
	})

	// 5. MaxResponseBytes enforcement.
	t.Run("max_response_bytes", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"apiVersion":1,"ok":true,"result":"` + strings.Repeat("a", 256) + `"}`))
		}))
		defer srv.Close()

		tr := &HTTPTransport{BaseURL: srv.URL, MaxResponseBytes: 64}
		_, err := tr.Call(context.Background(), "forecast", []byte("{}"))
		var apiErr *APIError
		if !errors.As(err, &apiErr) || apiErr.Code != "invalid_response" || apiErr.HTTPStatus != http.StatusOK {
			t.Fatalf("expected invalid_response with HTTPStatus 200, got %+v", err)
		}
	})

	// 6. Fail-closed HTTP-status / envelope reconciliation matrix.
	t.Run("envelope_reconciliation_matrix", func(t *testing.T) {
		cases := []struct {
			name       string
			status     int
			body       string
			wantCode   string
			wantPtr    string
			wantStatus int
		}{
			{
				name:       "structured_error_400",
				status:     http.StatusBadRequest,
				body:       `{"apiVersion":1,"ok":false,"error":{"code":"invalid_input","message":"bad amount","pointer":"/amount/amount"}}`,
				wantCode:   "invalid_input",
				wantPtr:    "/amount/amount",
				wantStatus: http.StatusBadRequest,
			},
			{
				name:       "inconsistent_500_ok_true",
				status:     http.StatusInternalServerError,
				body:       `{"apiVersion":1,"ok":true,"result":{}}`,
				wantCode:   "command_failed",
				wantStatus: http.StatusInternalServerError,
			},
			{
				name:       "inconsistent_400_ok_true",
				status:     http.StatusBadRequest,
				body:       `{"apiVersion":1,"ok":true,"result":{}}`,
				wantCode:   "command_failed",
				wantStatus: http.StatusBadRequest,
			},
			{
				name:       "incompatible_api_version",
				status:     http.StatusOK,
				body:       `{"apiVersion":2,"ok":true,"result":{}}`,
				wantCode:   "incompatible_version",
				wantStatus: http.StatusOK,
			},
			{
				name:       "non_json_502_html",
				status:     http.StatusBadGateway,
				body:       "<html>" + strings.Repeat("x", 400) + "</html>",
				wantCode:   "invalid_response",
				wantStatus: http.StatusBadGateway,
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					w.WriteHeader(tc.status)
					_, _ = w.Write([]byte(tc.body))
				}))
				defer srv.Close()

				tr := &HTTPTransport{BaseURL: srv.URL}
				_, err := tr.Call(context.Background(), "forecast", []byte("{}"))
				var apiErr *APIError
				if !errors.As(err, &apiErr) {
					t.Fatalf("expected *APIError, got %v", err)
				}
				if apiErr.Code != tc.wantCode {
					t.Errorf("Code = %q, want %q", apiErr.Code, tc.wantCode)
				}
				if apiErr.HTTPStatus != tc.wantStatus {
					t.Errorf("HTTPStatus = %d, want %d", apiErr.HTTPStatus, tc.wantStatus)
				}
				if tc.wantPtr != "" && apiErr.Pointer != tc.wantPtr {
					t.Errorf("Pointer = %q, want %q", apiErr.Pointer, tc.wantPtr)
				}
				if tc.name == "non_json_502_html" && len(apiErr.Message) > 260 {
					t.Errorf("non-JSON snippet not bounded: len=%d", len(apiErr.Message))
				}
			})
		}
	})

	// 7. Context cancellation and deadline preservation via errors.Is.
	t.Run("context_cancel_and_deadline", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			select {
			case <-r.Context().Done():
			case <-time.After(2 * time.Second):
			}
		}))
		defer srv.Close()

		tr := &HTTPTransport{BaseURL: srv.URL}

		cctx, cancel := context.WithCancel(context.Background())
		cancel()
		_, err := tr.Call(cctx, "forecast", []byte("{}"))
		var apiErr *APIError
		if !errors.As(err, &apiErr) || apiErr.Code != "canceled" || !errors.Is(err, context.Canceled) {
			t.Fatalf("expected canceled APIError wrapping context.Canceled, got %+v", err)
		}

		dctx, dcancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
		defer dcancel()
		_, err = tr.Call(dctx, "forecast", []byte("{}"))
		apiErr = nil
		if !errors.As(err, &apiErr) || apiErr.Code != "timeout" || !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("expected timeout APIError wrapping context.DeadlineExceeded, got %+v", err)
		}
	})
}

func TestCLITransportContract(t *testing.T) {
	bin := buildTestBinary(t)

	// 1. PLANFI_BIN fallback + metadata commands (Version, Catalog, HasOperation, Schema, Sample).
	t.Run("planfi_bin_fallback_and_metadata", func(t *testing.T) {
		t.Setenv("PLANFI_BIN", bin)
		c := NewClient(&CLITransport{DB: filepath.Join(t.TempDir(), "meta.db")})

		ver, err := c.Version(context.Background())
		if err != nil || strings.TrimSpace(ver) == "" {
			t.Fatalf("Version failed: ver=%q err=%v", ver, err)
		}
		ops, err := c.Catalog(context.Background(), CatalogFilter{Domain: "documents"})
		if err != nil || len(ops) == 0 {
			t.Fatalf("Catalog(documents) failed: len=%d err=%v", len(ops), err)
		}
		has, err := c.HasOperation(context.Background(), "save-document-ref")
		if err != nil || !has {
			t.Fatalf("HasOperation(save-document-ref) = %v, err=%v", has, err)
		}
		hasBad, err := c.HasOperation(context.Background(), "--flag")
		if err != nil || hasBad {
			t.Fatalf("HasOperation(--flag) = %v, err=%v", hasBad, err)
		}
		schema, err := c.Schema(context.Background(), "save-document-ref", SchemaOptions{Compact: true})
		if err != nil || len(schema) == 0 {
			t.Fatalf("Schema(save-document-ref) failed: err=%v", err)
		}
		sample, err := c.Sample(context.Background(), "save-document-ref")
		if err != nil || len(sample) == 0 {
			t.Fatalf("Sample(save-document-ref) failed: err=%v", err)
		}
	})

	// 2. Flag/path injection rejection before spawning subprocess.
	t.Run("flag_injection_guard", func(t *testing.T) {
		tr := &CLITransport{Binary: "/nonexistent-planfi-binary"}
		for _, badOp := range []string{"", "--help", "-v", "../ops", "a b"} {
			_, err := tr.Call(context.Background(), badOp, []byte("{}"))
			var apiErr *APIError
			if !errors.As(err, &apiErr) || apiErr.Code != "invalid_input" {
				t.Errorf("op %q: expected invalid_input APIError, got %v", badOp, err)
			}
		}
		badDBTr := &CLITransport{Binary: "/nonexistent-planfi-binary", DB: "--evil"}
		_, err := badDBTr.Call(context.Background(), "household-state", []byte("{}"))
		var apiErr *APIError
		if !errors.As(err, &apiErr) || apiErr.Code != "invalid_input" {
			t.Errorf("bad DB: expected invalid_input APIError, got %v", err)
		}
	})

	// 3. MaxOutputBytes and ExitCode surfacing.
	t.Run("max_output_bytes_and_exit_code", func(t *testing.T) {
		smallTr := &CLITransport{
			Binary:         bin,
			DB:             filepath.Join(t.TempDir(), "small.db"),
			MaxOutputBytes: 16,
		}
		_, err := smallTr.RunRaw(context.Background(), []string{"ops", "catalog"}, nil)
		var apiErr *APIError
		if !errors.As(err, &apiErr) || apiErr.Code != "invalid_response" {
			t.Fatalf("expected invalid_response for oversized stdout, got %+v", err)
		}

		errClient, _ := newCLITestClient(t)
		if _, err := errClient.SetOpeningCash(context.Background(), CashRequest{
			Date:   "2026-01-01",
			Amount: NewUSD("0.00"),
		}); err != nil {
			t.Fatalf("init db failed: %v", err)
		}
		_, err = errClient.GetDocumentRef(context.Background(), GetDocumentRefRequest{ID: "missing-doc"})
		apiErr = nil
		if !errors.As(err, &apiErr) || apiErr.Code != "not_found" || apiErr.ExitCode == 0 {
			t.Fatalf("expected not_found with non-zero ExitCode, got %+v", err)
		}
	})

	// 4. Timeout and context cancellation.
	t.Run("timeout_and_cancel", func(t *testing.T) {
		cctx, cancel := context.WithCancel(context.Background())
		cancel()
		tr := &CLITransport{Binary: bin, DB: filepath.Join(t.TempDir(), "cancel.db")}
		_, err := tr.Call(cctx, "household-state", []byte("{}"))
		var apiErr *APIError
		if !errors.As(err, &apiErr) || apiErr.Code != "canceled" || !errors.Is(err, context.Canceled) {
			t.Fatalf("expected canceled APIError wrapping context.Canceled, got %+v", err)
		}

		// Force a real subprocess timeout using a tiny shell/sleep helper on Unix or expired deadline.
		dctx, dcancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Millisecond))
		defer dcancel()
		_, err = tr.Call(dctx, "household-state", []byte("{}"))
		apiErr = nil
		if !errors.As(err, &apiErr) || apiErr.Code != "timeout" || !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("expected timeout APIError wrapping context.DeadlineExceeded, got %+v", err)
		}
	})

	// 5. Real-binary round-trips for required ops:
	// save-document-ref, list-document-refs, stage-change-proposal, commit-change-proposal,
	// ingest-normalized-batch, monthly-close-status, close-month, household-deadlines.
	t.Run("real_binary_round_trips", func(t *testing.T) {
		ctx := context.Background()
		c, _ := newCLITestClient(t)

		// 5a. save-document-ref + list-document-refs
		savedDoc, err := c.SaveDocumentRef(ctx, SaveDocumentRefRequest{
			EffectiveAt: "2026-01-15",
			Payload: DocumentRef{
				ID:            "doc-trust-1",
				Kind:          "trust",
				Title:         "Family Revocable Trust",
				URI:           "file:///vault/trust-2026.pdf",
				SHA256:        strings.Repeat("a", 64),
				EffectiveDate: "2026-01-15",
				LinkedRefs:    []AssetRef{},
			},
		})
		if err != nil {
			t.Fatalf("SaveDocumentRef failed: %v", err)
		}
		if savedDoc.Revision != "1" || savedDoc.Payload.ID != "doc-trust-1" {
			t.Fatalf("unexpected SaveDocumentRef result: %+v", savedDoc)
		}

		docs, err := c.ListDocumentRefs(ctx, ListDocumentRefsRequest{})
		if err != nil {
			t.Fatalf("ListDocumentRefs failed: %v", err)
		}
		if len(docs) != 1 || docs[0].Payload.ID != "doc-trust-1" {
			t.Fatalf("unexpected ListDocumentRefs result: %+v", docs)
		}

		// 5b. stage-change-proposal + commit-change-proposal
		if _, err := c.SaveHouseholdEntity(ctx, SaveHouseholdEntityRequest{
			EffectiveAt: "2026-01-15",
			Payload: HouseholdEntity{
				ID:          "household-member",
				Kind:        "person",
				DisplayName: "Alex Rivera",
			},
		}); err != nil {
			t.Fatalf("SaveHouseholdEntity failed: %v", err)
		}
		doc2Payload, err := json.Marshal(DocumentRef{
			ID:            "doc-will-1",
			Kind:          "will",
			Title:         "Last Will and Testament",
			URI:           "file:///vault/will-2026.pdf",
			SHA256:        strings.Repeat("b", 64),
			EffectiveDate: "2026-01-20",
			LinkedRefs:    []AssetRef{},
		})
		if err != nil {
			t.Fatalf("marshal doc2 payload: %v", err)
		}
		staged, err := c.StageChangeProposal(ctx, StageChangeProposalRequest{
			ID:                  "prop-doc-1",
			Title:               "Record family will document",
			SourceDocumentRefID: "doc-trust-1",
			ProposedBy:          "planner-agent",
			EffectiveAt:         "2026-01-20",
			Operations: []ChangeProposalOperation{
				{
					Op:          "save-document-ref",
					TargetRef:   AuditLogTargetRef{Domain: "document-ref", KeyParts: []string{"doc-will-1"}},
					EffectiveAt: "2026-01-20",
					Payload:     doc2Payload,
				},
			},
		})
		if err != nil {
			t.Fatalf("StageChangeProposal failed: %v", err)
		}
		if staged.Proposal.Revision != "1" || staged.Proposal.Payload.ID != "prop-doc-1" {
			t.Fatalf("unexpected StageChangeProposal result: %+v", staged)
		}

		committed, err := c.CommitChangeProposal(ctx, CommitChangeProposalRequest{
			ID:               "prop-doc-1",
			ExpectedRevision: staged.Proposal.Revision,
			ApprovedBy:       []string{"household-member"},
			EffectiveAt:      "2026-01-20",
		})
		if err != nil {
			t.Fatalf("CommitChangeProposal failed: %v", err)
		}
		if len(committed.CommittedRevisions) != 1 {
			t.Fatalf("expected 1 committed revision, got %d", len(committed.CommittedRevisions))
		}

		// 5c. ingest-normalized-batch (dryRun: true then commit)
		_, err = c.SaveDataSource(ctx, SaveDataSourceRequest{
			EffectiveAt: "2026-01-15",
			Payload: DataSource{
				ID:               "src-quotes-1",
				Name:             "Test Quote Feed",
				Kind:             "market_feed",
				SupportedDomains: []DataSourceDomain{"prices"},
				ValuationPolicy:  "observed",
			},
		})
		if err != nil {
			t.Fatalf("SaveDataSource failed: %v", err)
		}

		batchReq := IngestNormalizedBatchRequest{
			SourceID:    "src-quotes-1",
			DryRun:      true,
			EffectiveAt: "2026-01-31",
			Quotes: []NormalizedQuote{
				{
					ExternalRecordID: "q-vti-2026-01-31",
					Symbol:           "VTI",
					Price:            NewUnitPrice("295.42"),
					AsOf:             "2026-01-31T21:00:00Z",
					ObservedAt:       "2026-01-31T21:00:00Z",
				},
			},
		}
		dryRes, err := c.IngestNormalizedBatch(ctx, batchReq)
		if err != nil {
			t.Fatalf("IngestNormalizedBatch(dryRun=true) failed: %v", err)
		}
		if !dryRes.DryRun {
			t.Fatalf("expected dryRun=true in result: %+v", dryRes)
		}

		batchReq.DryRun = false
		commitBatchRes, err := c.IngestNormalizedBatch(ctx, batchReq)
		if err != nil {
			t.Fatalf("IngestNormalizedBatch(commit) failed: %v", err)
		}
		if commitBatchRes.DryRun {
			t.Fatalf("expected dryRun=false in committed batch result: %+v", commitBatchRes)
		}

		// 5d. monthly-close-status + close-month + household-deadlines
		if _, err := c.SetOpeningCash(ctx, CashRequest{
			Date:   "2026-01-01",
			Amount: NewUSD("5000.00"),
		}); err != nil {
			t.Fatalf("SetOpeningCash failed: %v", err)
		}
		if _, err := c.ReconcileMonth(ctx, ReconcileMonthRequest{
			Month:  "2026-01",
			Actual: NewUSD("5000.00"),
		}); err != nil {
			t.Fatalf("ReconcileMonth failed: %v", err)
		}

		statusRes, err := c.MonthlyCloseStatus(ctx, MonthlyCloseStatusRequest{
			Month: "2026-01",
			AsOf:  "2026-01-31",
		})
		if err != nil {
			t.Fatalf("MonthlyCloseStatus failed: %v", err)
		}
		if statusRes.Month != "2026-01" {
			t.Fatalf("MonthlyCloseStatus.Month = %q, want 2026-01", statusRes.Month)
		}

		closedRes, err := c.CloseMonth(ctx, CloseMonthRequest{
			Month: "2026-01",
			AsOf:  "2026-01-31",
		})
		if err != nil {
			t.Fatalf("CloseMonth failed: %v", err)
		}
		if closedRes.Payload.Month != "2026-01" {
			t.Fatalf("CloseMonth.Payload.Month = %q, want 2026-01", closedRes.Payload.Month)
		}

		deadlinesRes, err := c.HouseholdDeadlines(ctx, HouseholdDeadlinesRequest{
			From:    "2026-01-01",
			Through: "2026-12-31",
			AsOf:    "2026-01-31",
		})
		if err != nil {
			t.Fatalf("HouseholdDeadlines failed: %v", err)
		}
		if deadlinesRes.From != "2026-01-01" || deadlinesRes.Through != "2026-12-31" {
			t.Fatalf("unexpected HouseholdDeadlines range: %+v", deadlinesRes)
		}
	})
}

type recordingTransport struct {
	mu      sync.Mutex
	calls   []recordedCall
	payload []byte
}

type recordedCall struct {
	op   string
	body string
}

func (r *recordingTransport) Call(ctx context.Context, op string, reqPayload []byte) ([]byte, error) {
	r.mu.Lock()
	r.calls = append(r.calls, recordedCall{op: op, body: string(reqPayload)})
	r.mu.Unlock()
	if r.payload != nil {
		return r.payload, nil
	}
	return []byte("null"), nil
}

func TestGoSDKSpecialContracts(t *testing.T) {
	// 1. ForecastInput dual-form JSON marshaling/unmarshaling.
	t.Run("forecast_input_dual_form", func(t *testing.T) {
		sampleBytes, err := os.ReadFile(filepath.Join(repoRoot(t), "examples", "plan.json"))
		if err != nil {
			t.Fatalf("read examples/plan.json: %v", err)
		}

		// Bare Plan form (Months == nil)
		var bareInput ForecastInput
		if err := json.Unmarshal(sampleBytes, &bareInput); err != nil {
			t.Fatalf("unmarshal bare Plan into ForecastInput: %v", err)
		}
		if bareInput.Months != nil {
			t.Fatalf("expected Months == nil for bare Plan, got %d", *bareInput.Months)
		}
		bareWire, err := json.Marshal(bareInput)
		if err != nil {
			t.Fatalf("marshal bare ForecastInput: %v", err)
		}
		var bareMap map[string]json.RawMessage
		if err := json.Unmarshal(bareWire, &bareMap); err != nil {
			t.Fatalf("unmarshal bare wire: %v", err)
		}
		if _, hasPlanKey := bareMap["plan"]; hasPlanKey {
			t.Fatalf("bare ForecastInput must NOT emit outer \"plan\" key")
		}

		// Wrapped form (Months != nil)
		months := 12
		wrappedInput := ForecastInput{Plan: bareInput.Plan, Months: &months}
		wrappedWire, err := json.Marshal(wrappedInput)
		if err != nil {
			t.Fatalf("marshal wrapped ForecastInput: %v", err)
		}
		var wrappedMap map[string]json.RawMessage
		if err := json.Unmarshal(wrappedWire, &wrappedMap); err != nil {
			t.Fatalf("unmarshal wrapped wire: %v", err)
		}
		if _, hasPlanKey := wrappedMap["plan"]; !hasPlanKey {
			t.Fatalf("wrapped ForecastInput missing \"plan\" key")
		}
		if string(wrappedMap["months"]) != "12" {
			t.Fatalf("wrapped ForecastInput months = %s, want 12", string(wrappedMap["months"]))
		}

		var decodedWrapped ForecastInput
		if err := json.Unmarshal(wrappedWire, &decodedWrapped); err != nil {
			t.Fatalf("unmarshal wrapped ForecastInput: %v", err)
		}
		if decodedWrapped.Months == nil || *decodedWrapped.Months != 12 {
			t.Fatalf("decoded wrapped Months = %v, want 12", decodedWrapped.Months)
		}

		// Verify live CLI accepts both bare and wrapped forms via Client.Forecast.
		c, _ := newCLITestClient(t)
		rowsBare, err := c.Forecast(context.Background(), bareInput)
		if err != nil {
			t.Fatalf("Client.Forecast(bare) failed: %v", err)
		}
		rowsWrapped, err := c.Forecast(context.Background(), wrappedInput)
		if err != nil {
			t.Fatalf("Client.Forecast(wrapped) failed: %v", err)
		}
		if len(rowsBare) != 13 || len(rowsWrapped) != 13 {
			t.Fatalf("expected 13 rows for both forms, got bare=%d wrapped=%d", len(rowsBare), len(rowsWrapped))
		}
	})

	// 2. All 12 parameterless empty struct{} Client methods send {} on the wire.
	t.Run("parameterless_struct_ops_send_empty_object", func(t *testing.T) {
		parameterlessOps := []struct {
			method string
			opName string
		}{
			{"ListBudgetRecords", "list-budget-records"},
			{"ListCards", "list-cards"},
			{"ListMerchantRules", "list-merchant-rules"},
			{"ListBankTransfers", "list-bank-transfers"},
			{"HouseholdState", "household-state"},
			{"VerifyHousehold", "verify-household"},
			{"ListHouseholdEntities", "list-household-entities"},
			{"ListEstateInstruments", "list-estate-instruments"},
			{"ListOwnershipEdges", "list-ownership-edges"},
			{"BudgetRecords", "budget-records"},
			{"MerchantRules", "merchant-rules"},
			{"BankTransfers", "bank-transfers"},
		}

		rec := &recordingTransport{payload: []byte("null")}
		c := NewClient(rec)
		cv := reflect.ValueOf(c)
		ctxVal := reflect.ValueOf(context.Background())

		for _, tc := range parameterlessOps {
			m := cv.MethodByName(tc.method)
			if !m.IsValid() {
				t.Fatalf("missing Client method %s", tc.method)
			}
			if m.Type().NumIn() != 1 {
				t.Fatalf("Client.%s has %d args, want 1 (ctx only)", tc.method, m.Type().NumIn())
			}
			out := m.Call([]reflect.Value{ctxVal})
			if !out[1].IsNil() {
				t.Fatalf("Client.%s returned unexpected error: %v", tc.method, out[1].Interface())
			}
		}

		if len(rec.calls) != len(parameterlessOps) {
			t.Fatalf("recorded %d calls, want %d", len(rec.calls), len(parameterlessOps))
		}
		for i, tc := range parameterlessOps {
			got := rec.calls[i]
			if got.op != tc.opName {
				t.Errorf("call[%d].op = %q, want %q", i, got.op, tc.opName)
			}
			if got.body != "{}" {
				t.Errorf("call[%d] (%s) body = %q, want {}", i, tc.opName, got.body)
			}
		}
	})

	// 3. Zero-value USD, Observation[T], Revision, and LifestyleGoal wire contracts.
	t.Run("canonical_wire_types", func(t *testing.T) {
		var zeroUSD USD
		b, err := json.Marshal(zeroUSD)
		if err != nil {
			t.Fatalf("marshal zero USD: %v", err)
		}
		if string(b) != `{"currency":"USD","amount":"0.00"}` {
			t.Fatalf("zero USD marshaled as %s", string(b))
		}

		// Observation unknown vs known $0.00
		unk := Unknown[USD]()
		if unk.IsKnown() {
			t.Fatal("Unknown[USD]() must not be known")
		}
		if b, err := json.Marshal(unk); err != nil || string(b) != `{"status":"unknown"}` {
			t.Fatalf("unknown marshal = %s, err=%v", string(b), err)
		}
		kZero := Known(USDFromCents(0))
		if !kZero.IsKnown() {
			t.Fatal("Known($0.00) must be known")
		}
		if v, ok := kZero.Unwrap(); !ok || v.Amount != "0.00" {
			t.Fatalf("Known($0.00).Unwrap() = (%+v, %v)", v, ok)
		}
		var badObs Observation[USD]
		if err := json.Unmarshal([]byte(`{"status":"unknown","value":{"currency":"USD","amount":"0.00"}}`), &badObs); err == nil {
			t.Fatal("expected error unmarshaling unknown observation with value")
		}
		if err := json.Unmarshal([]byte(`{"status":"known"}`), &badObs); err == nil {
			t.Fatal("expected error unmarshaling known observation without value")
		}

		// LifestyleGoal round-trip
		rawGoal := `{"type":"vehicle","name":"Family SUV","price":{"currency":"USD","amount":"42000.00"}}`
		var lg LifestyleGoal
		if err := json.Unmarshal([]byte(rawGoal), &lg); err != nil {
			t.Fatalf("unmarshal LifestyleGoal: %v", err)
		}
		if lg.Type != "vehicle" {
			t.Fatalf("LifestyleGoal.Type = %q, want vehicle", lg.Type)
		}
		reEncoded, err := json.Marshal(lg)
		if err != nil || !bytes.Equal(reEncoded, []byte(rawGoal)) {
			t.Fatalf("LifestyleGoal round-trip = %s (err=%v)", string(reEncoded), err)
		}

		// Revision string and legacy non-negative int
		var rev Revision
		if err := json.Unmarshal([]byte(`"7"`), &rev); err != nil || rev != "7" {
			t.Fatalf("unmarshal string revision = %q, err=%v", rev, err)
		}
		if err := json.Unmarshal([]byte(`3`), &rev); err != nil || rev != "3" {
			t.Fatalf("unmarshal legacy int revision = %q, err=%v", rev, err)
		}
		if err := json.Unmarshal([]byte(`-1`), &rev); err == nil {
			t.Fatal("expected error for negative revision")
		}
	})
}

func TestGoSDKFinancialBoundaries(t *testing.T) {
	ctx := context.Background()

	// F-1: Exact-Cent Forecast Preservation (No float64 Drift) + Sub-Cent Rejection.
	t.Run("F1_exact_cent_forecast_and_subcent_rejection", func(t *testing.T) {
		sampleBytes, err := os.ReadFile(filepath.Join(repoRoot(t), "examples", "plan.json"))
		if err != nil {
			t.Fatalf("read examples/plan.json: %v", err)
		}
		var input ForecastInput
		if err := json.Unmarshal(sampleBytes, &input); err != nil {
			t.Fatalf("unmarshal examples/plan.json: %v", err)
		}

		c, _ := newCLITestClient(t)
		rows, err := c.Forecast(ctx, input)
		if err != nil {
			t.Fatalf("Client.Forecast failed: %v", err)
		}
		if len(rows) != 13 {
			t.Fatalf("len(rows) = %d, want 13", len(rows))
		}
		if rows[0].NetWorth != (USD{Currency: "USD", Amount: "30000.00"}) {
			t.Fatalf("Month 0 NetWorth = %+v, want $30000.00", rows[0].NetWorth)
		}
		if cents, err := rows[0].NetWorth.Cents(); err != nil || cents != 3000000 {
			t.Fatalf("Month 0 Cents() = (%d, %v), want (3000000, nil)", cents, err)
		}
		if rows[12].NetWorth != (USD{Currency: "USD", Amount: "36187.26"}) {
			t.Fatalf("Month 12 NetWorth = %+v, want $36187.26", rows[12].NetWorth)
		}
		if cents, err := rows[12].NetWorth.Cents(); err != nil || cents != 3618726 {
			t.Fatalf("Month 12 Cents() = (%d, %v), want (3618726, nil)", cents, err)
		}

		// Adjacent invalid precision case: sub-cent "10.007" MUST fail with invalid_input + /amount/amount.
		if _, err := NewUSD("10.007").Cents(); err == nil {
			t.Fatal("USD.Cents() must reject sub-cent precision 10.007")
		}
		_, err = c.SetOpeningCash(ctx, CashRequest{
			Date:   "2026-01-01",
			Amount: NewUSD("10.007"),
		})
		var apiErr *APIError
		if !errors.As(err, &apiErr) {
			t.Fatalf("expected *APIError for sub-cent amount, got %v", err)
		}
		if apiErr.Code != "invalid_input" || apiErr.Pointer != "/amount/amount" {
			t.Fatalf("sub-cent error = {code:%q pointer:%q}, want {invalid_input /amount/amount}", apiErr.Code, apiErr.Pointer)
		}
	})

	// F-2: Explicit Completeness Boundary (GBP CurrencyValue + USD Balance).
	t.Run("F2_completeness_unknown_vs_known_zero", func(t *testing.T) {
		c, _ := newCLITestClient(t)

		if _, err := c.SetReportingCurrency(ctx, ReportingCurrency{Currency: "GBP"}); err != nil {
			t.Fatalf("SetReportingCurrency(GBP) failed: %v", err)
		}

		// 1. Empty household -> NetWorth unknown, KnownNetWorth £0.00, MissingAccountCount 0.
		r1, err := c.HouseholdCurrencyReport(ctx, HouseholdCurrencyReportRequest{AsOf: "2026-01-31"})
		if err != nil {
			t.Fatalf("HouseholdCurrencyReport (empty) failed: %v", err)
		}
		if r1.NetWorth.Status != "unknown" || r1.NetWorth.IsKnown() {
			t.Fatalf("empty household NetWorth = %+v, want unknown", r1.NetWorth)
		}
		if r1.KnownNetWorth != (CurrencyAmount{Currency: "GBP", Amount: "0.00"}) || r1.MissingAccountCount != 0 {
			t.Fatalf("empty household KnownNetWorth=%+v MissingAccountCount=%d", r1.KnownNetWorth, r1.MissingAccountCount)
		}

		// 2. Record cash opening £0.00 (2026-01-01) -> NetWorth known £0.00.
		if _, err := c.SaveCurrencyBudgetRecords(ctx, SaveCurrencyBudgetRecordsRequest{
			Accounts: []CurrencyAccount{
				{ID: "cash", Date: "2026-01-01", Opening: NewCurrencyAmount("GBP", "0.00")},
			},
		}); err != nil {
			t.Fatalf("SaveCurrencyBudgetRecords(£0.00) failed: %v", err)
		}
		r2, err := c.HouseholdCurrencyReport(ctx, HouseholdCurrencyReportRequest{AsOf: "2026-01-31"})
		if err != nil {
			t.Fatalf("HouseholdCurrencyReport (£0.00) failed: %v", err)
		}
		if v, ok := r2.NetWorth.Unwrap(); !ok || r2.NetWorth.Status != "known" || v != (CurrencyAmount{Currency: "GBP", Amount: "0.00"}) || r2.MissingAccountCount != 0 {
			t.Fatalf("known £0.00 NetWorth = %+v, MissingAccountCount=%d", r2.NetWorth, r2.MissingAccountCount)
		}

		// 3. Add wallet £12.50 + savings €20.00 (no EUR/GBP rate) -> NetWorth unknown, KnownNetWorth £12.50, MissingAccountCount 1.
		if _, err := c.SaveCurrencyBudgetRecords(ctx, SaveCurrencyBudgetRecordsRequest{
			Accounts: []CurrencyAccount{
				{ID: "wallet", Date: "2026-01-01", Opening: NewCurrencyAmount("GBP", "12.50")},
				{ID: "savings", Date: "2026-01-01", Opening: NewCurrencyAmount("EUR", "20.00")},
			},
		}); err != nil {
			t.Fatalf("SaveCurrencyBudgetRecords(wallet+savings) failed: %v", err)
		}
		r3, err := c.HouseholdCurrencyReport(ctx, HouseholdCurrencyReportRequest{AsOf: "2026-01-31"})
		if err != nil {
			t.Fatalf("HouseholdCurrencyReport (missing FX) failed: %v", err)
		}
		if r3.NetWorth.Status != "unknown" || r3.NetWorth.IsKnown() || r3.KnownNetWorth.Amount != "12.50" || r3.MissingAccountCount != 1 {
			t.Fatalf("missing FX report: NetWorth=%+v KnownNetWorth=%+v MissingAccountCount=%d", r3.NetWorth, r3.KnownNetWorth, r3.MissingAccountCount)
		}

		// 4. Record EUR/GBP rate 0.80 on 2026-01-31 -> 12.50 + 20.00 * 0.80 = £28.50 known.
		if _, err := c.SaveExchangeRates(ctx, SaveExchangeRatesRequest{
			Rates: []StatementQuote{
				{BaseCurrency: "EUR", QuoteCurrency: "GBP", Rate: "0.80", Date: "2026-01-31", Source: "ecb"},
			},
		}); err != nil {
			t.Fatalf("SaveExchangeRates failed: %v", err)
		}
		r4, err := c.HouseholdCurrencyReport(ctx, HouseholdCurrencyReportRequest{AsOf: "2026-01-31"})
		if err != nil {
			t.Fatalf("HouseholdCurrencyReport (with FX) failed: %v", err)
		}
		if v, ok := r4.NetWorth.Unwrap(); !ok || r4.NetWorth.Status != "known" || v != (CurrencyAmount{Currency: "GBP", Amount: "28.50"}) || r4.MissingAccountCount != 0 {
			t.Fatalf("resolved FX report: NetWorth=%+v MissingAccountCount=%d", r4.NetWorth, r4.MissingAccountCount)
		}

		// Adjacent USD Balance (Observation[USD]) check on a fresh household.
		cUSD, _ := newCLITestClient(t)
		rec1, err := cUSD.ListBudgetRecords(ctx)
		if err != nil {
			t.Fatalf("ListBudgetRecords (empty) failed: %v", err)
		}
		if rec1.OpeningCash.IsKnown() {
			t.Fatalf("empty household OpeningCash should be unknown, got %+v", rec1.OpeningCash)
		}
		setZero, err := cUSD.SetOpeningCash(ctx, CashRequest{Date: "2026-01-01", Amount: NewUSD("0.00")})
		if err != nil {
			t.Fatalf("SetOpeningCash($0.00) failed: %v", err)
		}
		rec2, err := cUSD.ListBudgetRecords(ctx)
		if err != nil {
			t.Fatalf("ListBudgetRecords ($0.00) failed: %v", err)
		}
		if v, ok := rec2.OpeningCash.Unwrap(); !ok || v.Amount.Amount != "0.00" {
			t.Fatalf("known $0.00 OpeningCash = (%+v, %v)", v, ok)
		}
		if _, err := cUSD.SetOpeningCash(ctx, CashRequest{
			Date:     "2026-01-01",
			Amount:   NewUSD("100.01"),
			Revision: setZero.Revision,
		}); err != nil {
			t.Fatalf("SetOpeningCash($100.01) failed: %v", err)
		}
		rec3, err := cUSD.ListBudgetRecords(ctx)
		if err != nil {
			t.Fatalf("ListBudgetRecords ($100.01) failed: %v", err)
		}
		if v, ok := rec3.OpeningCash.Unwrap(); !ok || v.Amount.Amount != "100.01" {
			t.Fatalf("updated OpeningCash = (%+v, %v), want 100.01", v, ok)
		}
	})

	// F-3: Exact 6-Decimal ShareQuantity Preservation without float64.
	t.Run("F3_share_quantity_exact_6_decimals", func(t *testing.T) {
		q := ShareQuantity("0.123456")
		wire, err := json.Marshal(q)
		if err != nil {
			t.Fatalf("marshal ShareQuantity: %v", err)
		}
		if string(wire) != "0.123456" {
			t.Fatalf("ShareQuantity wire = %s, want raw JSON number 0.123456", string(wire))
		}
		var decoded ShareQuantity
		if err := json.Unmarshal(wire, &decoded); err != nil {
			t.Fatalf("unmarshal ShareQuantity: %v", err)
		}
		if decoded != "0.123456" {
			t.Fatalf("decoded ShareQuantity = %q, want 0.123456", decoded)
		}

		for _, invalid := range []string{`"0.123456"`, `-1`, `0.1234567`, `true`, `null`, `{}`} {
			var bad ShareQuantity
			if err := json.Unmarshal([]byte(invalid), &bad); err == nil {
				t.Errorf("ShareQuantity unmarshal should reject %s", invalid)
			}
		}
	})

	// F-4: Wrapper Schema Fidelity & Optimistic Concurrency (SaveDocumentRef).
	t.Run("F4_save_document_ref_revision_conflict", func(t *testing.T) {
		c, _ := newCLITestClient(t)
		doc := DocumentRef{
			ID:            "doc-f4",
			Kind:          "1040",
			Title:         "2025 Federal Return",
			URI:           "file:///vault/2025-1040.pdf",
			SHA256:        strings.Repeat("c", 64),
			EffectiveDate: "2026-04-15",
			TaxYear:       2025,
			LinkedRefs:    []AssetRef{},
		}

		r1, err := c.SaveDocumentRef(ctx, SaveDocumentRefRequest{
			EffectiveAt: "2026-04-15",
			Payload:     doc,
		})
		if err != nil {
			t.Fatalf("initial SaveDocumentRef failed: %v", err)
		}
		if r1.Revision != "1" {
			t.Fatalf("initial Revision = %q, want \"1\"", r1.Revision)
		}

		doc.Title = "2025 Federal Return (Amended)"
		_, err = c.SaveDocumentRef(ctx, SaveDocumentRefRequest{
			EffectiveAt:      "2026-04-15",
			ExpectedRevision: "99",
			Payload:          doc,
		})
		var apiErr *APIError
		if !errors.As(err, &apiErr) || apiErr.Code != "revision_conflict" {
			t.Fatalf("mismatched ExpectedRevision=\"99\" error = %+v, want revision_conflict", err)
		}

		r2, err := c.SaveDocumentRef(ctx, SaveDocumentRefRequest{
			EffectiveAt:      "2026-04-15",
			ExpectedRevision: "1",
			Payload:          doc,
		})
		if err != nil {
			t.Fatalf("SaveDocumentRef with ExpectedRevision=\"1\" failed: %v", err)
		}
		if r2.Revision != "2" {
			t.Fatalf("updated Revision = %q, want \"2\"", r2.Revision)
		}

		// Stale revision "1" after advancing to "2" must fail with revision_conflict.
		doc.Title = "2025 Federal Return (Stale Update)"
		_, err = c.SaveDocumentRef(ctx, SaveDocumentRefRequest{
			EffectiveAt:      "2026-04-15",
			ExpectedRevision: "1",
			Payload:          doc,
		})
		apiErr = nil
		if !errors.As(err, &apiErr) || apiErr.Code != "revision_conflict" {
			t.Fatalf("stale ExpectedRevision=\"1\" error = %+v, want revision_conflict", err)
		}
	})

	// A3: Smoke parity across all 12 StandingAuthorization, ClosePolicy, Restatement, Summary, and AutonomousCycle ops.
	t.Run("A3_standing_auth_and_autonomous_close_12_ops_smoke", func(t *testing.T) {
		c, _ := newCLITestClient(t)

		if _, err := c.SaveHouseholdEntity(ctx, SaveHouseholdEntityRequest{
			EffectiveAt: "2026-01-01",
			Payload: HouseholdEntity{
				ID:          "alex",
				Kind:        "person",
				DisplayName: "Alex Rivera",
			},
		}); err != nil {
			t.Fatalf("SaveHouseholdEntity: %v", err)
		}

		prohibited := []string{
			"external_money_movement",
			"institution_beneficiary_change",
			"legal_arrangement_change",
			"mutate_beneficiaries",
			"mutate_close_policy",
			"mutate_estate_instrument",
			"mutate_household_entity",
			"mutate_household_mandate",
			"mutate_ownership_edge",
			"mutate_standing_authorization",
			"mutate_strategic_plan",
			"securities_trade_execution",
		}
		s50 := NewUSD("50.00")
		c75 := NewUSD("75.00")
		savedGrant, err := c.SaveStandingAuthorization(ctx, SaveStandingAuthorizationRequest{
			EffectiveAt: "2026-04-01",
			Payload: StandingAuthorization{
				ID:               "auth-a3-go-sdk",
				Title:            "Go SDK Close & Restatement Grant",
				AuthorizedActors: []string{"agent:closer"},
				Limits: map[StandingAuthorizationClass]StandingAuthorizationClassLimit{
					"monthly_close":          {},
					"immaterial_restatement": {Single: &s50, Cumulative: &c75},
				},
				RequiredEvidence:  StandingAuthorizationEvidence{},
				CumulativePeriod:  "monthly",
				EffectiveFrom:     "2026-04-01",
				ExpiresAt:         "2026-12-31",
				ProhibitedActions: prohibited,
				ApprovedBy:        []string{"alex"},
			},
		})
		if err != nil || savedGrant.Revision != "1" || savedGrant.Payload.ID != "auth-a3-go-sdk" {
			t.Fatalf("SaveStandingAuthorization = (%+v, %v)", savedGrant, err)
		}

		gotGrant, err := c.GetStandingAuthorization(ctx, GetStandingAuthorizationRequest{ID: "auth-a3-go-sdk", AsOf: "2026-06-05"})
		if err != nil || gotGrant.Revision != "1" || gotGrant.Payload.ID != "auth-a3-go-sdk" {
			t.Fatalf("GetStandingAuthorization = (%+v, %v)", gotGrant, err)
		}

		listedGrants, err := c.ListStandingAuthorizations(ctx, ListStandingAuthorizationsRequest{
			ActorID:        "agent:closer",
			OperationClass: "immaterial_restatement",
			AsOf:           "2026-06-05",
		})
		if err != nil || len(listedGrants) != 1 {
			t.Fatalf("ListStandingAuthorizations = (%d, %v)", len(listedGrants), err)
		}

		impactOK := Known(NewUSD("-50.00"))
		evalOK, err := c.EvaluateAuthorization(ctx, EvaluateAuthorizationRequest{
			GrantID:        "auth-a3-go-sdk",
			ActorID:        "agent:closer",
			OperationClass: "immaterial_restatement",
			AsOf:           "2026-06-05",
			Impact:         &impactOK,
		})
		if err != nil || evalOK.Decision != "authorized" || evalOK.TrustBoundaryNotice == "" {
			t.Fatalf("EvaluateAuthorization(-50.00) = (%+v, %v)", evalOK, err)
		}

		impactOver := Known(NewUSD("-50.01"))
		evalOver, err := c.EvaluateAuthorization(ctx, EvaluateAuthorizationRequest{
			GrantID:        "auth-a3-go-sdk",
			ActorID:        "agent:closer",
			OperationClass: "immaterial_restatement",
			AsOf:           "2026-06-05",
			Impact:         &impactOver,
		})
		if err != nil || evalOver.Decision != "requires_explicit_approval" {
			t.Fatalf("EvaluateAuthorization(-50.01) = (%+v, %v)", evalOver, err)
		}

		revokedGrant, err := c.RevokeStandingAuthorization(ctx, RevokeStandingAuthorizationRequest{
			ID:               "auth-a3-go-sdk",
			ExpectedRevision: "1",
			RevokedAt:        "2026-06-06T12:00:00Z",
			RevokedBy:        "alex",
			RevocationReason: "Go SDK smoke revocation",
			EffectiveAt:      "2026-06-06",
		})
		if err != nil || revokedGrant.Revision != "2" || revokedGrant.Payload.RevokedAt != "2026-06-06T12:00:00Z" {
			t.Fatalf("RevokeStandingAuthorization = (%+v, %v)", revokedGrant, err)
		}

		savedPolicy, err := c.SaveClosePolicy(ctx, SaveClosePolicyRequest{
			EffectiveAt: "2026-04-01",
			Payload: ClosePolicy{
				ReportingTimezone:            "America/New_York",
				EarliestEligibleDay:          2,
				TargetCloseDay:               5,
				EscalationDay:                10,
				RequireFinancialCompleteness: false,
				AllowAuthorizedExceptions:    true,
				QuoteMaxAgeDays:              7,
			},
		})
		if err != nil || savedPolicy.Revision != "1" || savedPolicy.Payload.ReportingTimezone != "America/New_York" {
			t.Fatalf("SaveClosePolicy = (%+v, %v)", savedPolicy, err)
		}

		gotPolicy, err := c.GetClosePolicy(ctx, GetClosePolicyRequest{AsOf: "2026-06-05"})
		if err != nil || gotPolicy.Revision != "1" || gotPolicy.Payload.TargetCloseDay != 5 {
			t.Fatalf("GetClosePolicy = (%+v, %v)", gotPolicy, err)
		}

		if _, err := c.SetOpeningCash(ctx, CashRequest{Date: "2026-04-01", Amount: NewUSD("60000.00")}); err != nil {
			t.Fatalf("SetOpeningCash: %v", err)
		}
		aprRec, err := c.ReconcileMonth(ctx, ReconcileMonthRequest{Month: "2026-04", Actual: NewUSD("60000.00")})
		if err != nil {
			t.Fatalf("ReconcileMonth(init): %v", err)
		}
		if _, err := c.CloseMonth(ctx, CloseMonthRequest{Month: "2026-04", AsOf: "2026-05-02"}); err != nil {
			t.Fatalf("CloseMonth: %v", err)
		}
		if _, err := c.ReconcileMonth(ctx, ReconcileMonthRequest{
			Month:    "2026-04",
			Actual:   NewUSD("59960.00"),
			Revision: aprRec.Reconciliation.Revision,
		}); err != nil {
			t.Fatalf("ReconcileMonth(drift): %v", err)
		}

		cascadeTrue := true
		previewRest, err := c.PreviewRestatement(ctx, PreviewRestatementRequest{
			Month:             "2026-04",
			AsOf:              "2026-06-03",
			CascadeSubsequent: &cascadeTrue,
		})
		if err != nil || !previewRest.NeedsRestatement || !previewRest.CanRestate {
			t.Fatalf("PreviewRestatement = (%+v, %v)", previewRest, err)
		}
		if agg, ok := previewRest.AggregateMaterialityImpact.Unwrap(); !ok || agg.Amount != "40.00" {
			t.Fatalf("PreviewRestatement aggregateMaterialityImpact = (%+v, %v), want 40.00", agg, ok)
		}

		restated, err := c.RestateMonth(ctx, RestateMonthRequest{
			Month:             "2026-04",
			ExpectedRevision:  "1",
			Reason:            "Late -$40.00 bank fee",
			ApprovedBy:        []string{"alex"},
			CascadeSubsequent: &cascadeTrue,
			AsOf:              "2026-06-03",
		})
		if err != nil || restated.Target.Revision != "2" {
			t.Fatalf("RestateMonth = (%+v, %v)", restated, err)
		}

		days30 := 30
		summary, err := c.MonthlyCloseSummary(ctx, MonthlyCloseSummaryRequest{
			Month:              "2026-04",
			AsOfInstant:        "2026-06-03T15:00:00Z",
			DeadlineWindowDays: &days30,
		})
		if err != nil || summary.CloseStatus != "closed" || summary.CloseRevision != "2" || summary.ResolvedReportingTimezone != "America/New_York" {
			t.Fatalf("MonthlyCloseSummary = (%+v, %v)", summary, err)
		}
		if nw, ok := summary.ClosingNetWorth.Unwrap(); !ok || nw.Amount != "59960.00" {
			t.Fatalf("MonthlyCloseSummary closingNetWorth = (%+v, %v), want 59960.00", nw, ok)
		}

		cycleDry, err := c.RunAutonomousCycle(ctx, RunAutonomousCycleRequest{
			Month:       "2026-04",
			DryRun:      true,
			AsOfInstant: "2026-06-03T15:00:00Z",
		})
		if err != nil || !cycleDry.DryRun || cycleDry.WritesPerformed || cycleDry.Summary.CloseRevision != "2" {
			t.Fatalf("RunAutonomousCycle(dryRun) = (%+v, %v)", cycleDry, err)
		}

		archivedPolicy, err := c.ArchiveClosePolicy(ctx, ArchiveClosePolicyRequest{
			EffectiveAt:      "2026-06-30",
			ExpectedRevision: "1",
		})
		if err != nil || archivedPolicy.Revision != "2" || archivedPolicy.Status != "tombstoned" {
			t.Fatalf("ArchiveClosePolicy = (%+v, %v)", archivedPolicy, err)
		}
	})
}

func TestGoSDKStdlibOnlyImports(t *testing.T) {
	sdkDir := filepath.Join(repoRoot(t), "sdk", "go")
	entries, err := os.ReadDir(sdkDir)
	if err != nil {
		t.Fatalf("read sdk/go dir: %v", err)
	}
	fset := token.NewFileSet()
	checked := 0
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".go") {
			continue
		}
		checked++
		path := filepath.Join(sdkDir, entry.Name())
		file, err := parser.ParseFile(fset, path, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("parse %s: %v", path, err)
		}
		for _, imp := range file.Imports {
			impPath := strings.Trim(imp.Path.Value, `"`)
			if impPath == "C" {
				t.Fatalf("%s imports CGO (\"C\")", entry.Name())
			}
			firstSeg, _, _ := strings.Cut(impPath, "/")
			if strings.Contains(firstSeg, ".") {
				t.Fatalf("%s imports non-stdlib package %q", entry.Name(), impPath)
			}
			if strings.Contains(impPath, "planfi-cli") {
				t.Fatalf("%s imports planfi-cli package %q", entry.Name(), impPath)
			}
		}
	}
	if checked < 4 {
		t.Fatalf("expected at least 4 Go files in sdk/go, checked %d", checked)
	}
}

func TestGoSDKConsumerOfflineBuild(t *testing.T) {
	root := repoRoot(t)
	consumerDir := t.TempDir()
	emptyModCache := t.TempDir()

	goMod := fmt.Sprintf(`module example.com/planfi-consumer

go 1.24

require github.com/KameronKales/planfi-cli v0.0.0

replace github.com/KameronKales/planfi-cli => %s
`, filepath.ToSlash(root))

	mainGo := `package main

import (
	"context"
	"fmt"
	"net/http"

	planfisdk "github.com/KameronKales/planfi-cli/sdk/go"
)

func main() {
	c := planfisdk.NewClient(&planfisdk.HTTPTransport{
		BaseURL: "https://example.invalid",
		ModifyRequest: func(ctx context.Context, req *http.Request, body []byte) error {
			req.Header.Set("X-Household-Id", "hh-1")
			return nil
		},
	})
	_ = c
	fmt.Println(planfisdk.NewUSD("100.01").Amount, planfisdk.Known(planfisdk.USDFromCents(0)).IsKnown())
}
`
	if err := os.WriteFile(filepath.Join(consumerDir, "go.mod"), []byte(goMod), 0o644); err != nil {
		t.Fatalf("write consumer go.mod: %v", err)
	}
	if err := os.WriteFile(filepath.Join(consumerDir, "main.go"), []byte(mainGo), 0o644); err != nil {
		t.Fatalf("write consumer main.go: %v", err)
	}

	env := append(os.Environ(),
		"CGO_ENABLED=0",
		"GOPROXY=off",
		"GOSUMDB=off",
		"GOMODCACHE="+emptyModCache,
	)

	runGo := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("go", args...)
		cmd.Dir = consumerDir
		cmd.Env = env
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("go %v failed: %v\n%s", args, err, string(out))
		}
		return string(out)
	}

	runGo("mod", "tidy")
	runGo("build", ".")

	depsOut := strings.TrimSpace(runGo("list", "-deps", "-f", `{{if not .Standard}}{{.ImportPath}}{{end}}`, "."))
	var nonStd []string
	for _, line := range strings.Split(depsOut, "\n") {
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			nonStd = append(nonStd, trimmed)
		}
	}
	for _, dep := range nonStd {
		if dep != "example.com/planfi-consumer" && dep != "github.com/KameronKales/planfi-cli/sdk/go" {
			t.Fatalf("unexpected non-stdlib dependency in consumer: %q (all: %v)", dep, nonStd)
		}
	}

	// Confirm consumer go.mod and go.sum (if generated) contain zero SQLite/Postgres/crypto references.
	for _, name := range []string{"go.mod", "go.sum"} {
		data, err := os.ReadFile(filepath.Join(consumerDir, name))
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			t.Fatalf("read consumer %s: %v", name, err)
		}
		lower := strings.ToLower(string(data))
		for _, forbidden := range []string{"sqlite", "modernc.org", "lib/pq", "golang.org/x/crypto"} {
			if strings.Contains(lower, forbidden) {
				t.Fatalf("consumer %s unexpectedly contains %q:\n%s", name, forbidden, string(data))
			}
		}
	}
}
