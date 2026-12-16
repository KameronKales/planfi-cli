package cli

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"html"
	"io"
	"path/filepath"
	"strings"
	"testing"

	samples "github.com/KameronKales/planfi-cli/examples"
	"github.com/KameronKales/planfi-cli/planning"
)

type jsonOpEnvelope struct {
	APIVersion int             `json:"apiVersion"`
	OK         bool            `json:"ok"`
	Result     json.RawMessage `json:"result,omitempty"`
	Error      *struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error,omitempty"`
}

type repeatByteReader struct {
	b         byte
	remaining int64
}

func (r *repeatByteReader) Read(p []byte) (int, error) {
	if r.remaining <= 0 {
		return 0, io.EOF
	}
	n := int64(len(p))
	if n > r.remaining {
		n = r.remaining
	}
	for i := int64(0); i < n; i++ {
		p[i] = r.b
	}
	r.remaining -= n
	return int(n), nil
}

func decodeJSONEnvelope(t *testing.T, raw []byte) jsonOpEnvelope {
	t.Helper()
	if !json.Valid(raw) {
		t.Fatalf("expected valid JSON envelope, got: %q", string(raw))
	}
	var env jsonOpEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		t.Fatalf("unmarshal JSON envelope: %v (raw: %q)", err, string(raw))
	}
	if env.APIVersion != 1 {
		t.Fatalf("expected apiVersion 1, got %d", env.APIVersion)
	}
	return env
}

func TestOpsRequestSizeAndNestingLimits(t *testing.T) {
	ctx := context.Background()

	t.Run("validate-forecast rejects >4 MiB", func(t *testing.T) {
		var out bytes.Buffer
		in := &repeatByteReader{b: ' ', remaining: (4 << 20) + 1}
		err := Run(ctx, []string{"--json", "ops", "validate-forecast", "-"}, in, &out)
		if err == nil {
			t.Fatal("expected error for >4 MiB validate-forecast input")
		}
		env := decodeJSONEnvelope(t, out.Bytes())
		if env.OK || env.Error == nil {
			t.Fatalf("expected error envelope, got %+v", env)
		}
		if env.Error.Code != "invalid_input" {
			t.Fatalf("expected error.code=invalid_input, got %q (message: %q)", env.Error.Code, env.Error.Message)
		}
		if !strings.Contains(env.Error.Message, "exceeds 4 MiB") {
			t.Fatalf("expected message containing 'exceeds 4 MiB', got %q", env.Error.Message)
		}
	})

	t.Run("replay-forecast rejects >64 MiB", func(t *testing.T) {
		var out bytes.Buffer
		in := &repeatByteReader{b: ' ', remaining: (64 << 20) + 1}
		err := Run(ctx, []string{"--json", "ops", "replay-forecast", "-"}, in, &out)
		if err == nil {
			t.Fatal("expected error for >64 MiB replay-forecast input")
		}
		env := decodeJSONEnvelope(t, out.Bytes())
		if env.OK || env.Error == nil {
			t.Fatalf("expected error envelope, got %+v", env)
		}
		if env.Error.Code != "invalid_input" {
			t.Fatalf("expected error.code=invalid_input, got %q (message: %q)", env.Error.Code, env.Error.Message)
		}
		if !strings.Contains(env.Error.Message, "exceeds 64 MiB") {
			t.Fatalf("expected message containing 'exceeds 64 MiB', got %q", env.Error.Message)
		}
	})

	t.Run(">128-level nested JSON rejected cleanly", func(t *testing.T) {
		nestedObject := strings.Repeat(`{"a":`, 130) + "1" + strings.Repeat("}", 130)
		nestedArray := `{"a":` + strings.Repeat("[", 130) + "1" + strings.Repeat("]", 130) + `}`
		cases := []struct {
			label string
			input string
		}{
			{label: "nested_objects", input: nestedObject},
			{label: "nested_arrays", input: nestedArray},
		}
		for _, tc := range cases {
			t.Run(tc.label, func(t *testing.T) {
				var out bytes.Buffer
				err := Run(ctx, []string{"--json", "ops", "validate-forecast", "-"}, strings.NewReader(tc.input), &out)
				if err == nil {
					t.Fatalf("%s accepted 130-level nested JSON", tc.label)
				}
				env := decodeJSONEnvelope(t, out.Bytes())
				if env.OK || env.Error == nil {
					t.Fatalf("%s expected error envelope, got %+v", tc.label, env)
				}
				if env.Error.Code != "invalid_input" {
					t.Fatalf("%s expected invalid_input, got %q (message: %q)", tc.label, env.Error.Code, env.Error.Message)
				}
				if !strings.Contains(env.Error.Message, "exceeds 128 levels of nesting") {
					t.Fatalf("%s expected message containing 'exceeds 128 levels of nesting', got %q", tc.label, env.Error.Message)
				}
			})
		}
	})
}

func TestCompareOpsMalformedInputsReturnInvalidInput(t *testing.T) {
	ctx := context.Background()
	ops := []struct {
		name           string
		nullFieldInput string
		wrongTypeInput string
	}{
		{
			name:           "compare-roth-conversions",
			nullFieldInput: `{"month":null}`,
			wrongTypeInput: `{"month":"not-an-int"}`,
		},
		{
			name:           "compare-rmd-schedule",
			nullFieldInput: `{"years":null}`,
			wrongTypeInput: `{"years":"not-an-int"}`,
		},
		{
			name:           "compare-social-security-claiming",
			nullFieldInput: `{"scenario":null}`,
			wrongTypeInput: `{"scenario":123}`,
		},
		{
			name:           "compare-529-funding",
			nullFieldInput: `{"accountId":null}`,
			wrongTypeInput: `{"accountId":123}`,
		},
		{
			name:           "compare-hsa-strategy",
			nullFieldInput: `{"scenario":null}`,
			wrongTypeInput: `{"scenario":123}`,
		},
		{
			name:           "compare-healthcare-bridge",
			nullFieldInput: `{"scenario":null}`,
			wrongTypeInput: `{"scenario":123}`,
		},
	}

	for _, op := range ops {
		t.Run(op.name, func(t *testing.T) {
			cases := []struct {
				label string
				input string
			}{
				{label: "unknown_field", input: `{"unexpectedField":true}`},
				{label: "null_value", input: op.nullFieldInput},
				{label: "wrong_type", input: op.wrongTypeInput},
				{label: "invalid_syntax", input: `{"broken":`},
			}
			for _, tc := range cases {
				t.Run(tc.label, func(t *testing.T) {
					var out bytes.Buffer
					err := Run(ctx, []string{"--json", "ops", op.name, "-"}, strings.NewReader(tc.input), &out)
					if err == nil {
						t.Fatalf("%s/%s: expected non-nil error", op.name, tc.label)
					}
					env := decodeJSONEnvelope(t, out.Bytes())
					if env.OK || env.Error == nil {
						t.Fatalf("%s/%s: expected error envelope, got %+v", op.name, tc.label, env)
					}
					if env.Error.Code != "invalid_input" {
						t.Fatalf("%s/%s: expected error.code=invalid_input, got %q (message: %q)", op.name, tc.label, env.Error.Code, env.Error.Message)
					}
					if strings.TrimSpace(env.Error.Message) == "" {
						t.Fatalf("%s/%s: expected non-empty error.message", op.name, tc.label)
					}
				})
			}
		})
	}
}

func TestCredentialRedactionInCLIErrorsAndReceipts(t *testing.T) {
	const (
		pgPasswordSecret = "dummy-pg-env-secret-777"
		pgURLSecret      = "dummy-pg-secret-999"
		apcaSecret       = "dummy-apca-secret-888"
		pgURL            = "postgres://planfi_test:" + pgURLSecret + "@127.0.0.1:1/planfi?sslmode=disable"
	)
	secrets := []string{pgPasswordSecret, pgURLSecret, apcaSecret}
	assertNoSecrets := func(t *testing.T, label string, texts ...string) {
		t.Helper()
		for _, text := range texts {
			for _, secret := range secrets {
				if strings.Contains(text, secret) {
					t.Fatalf("%s leaked secret %q in output: %q", label, secret, text)
				}
			}
		}
	}

	t.Setenv("PGPASSWORD", pgPasswordSecret)
	t.Setenv("PLANFI_DB", pgURL)
	t.Setenv("APCA_API_SECRET_KEY", apcaSecret)
	t.Setenv("APCA_API_KEY_ID", "")

	ctx := context.Background()

	t.Run("offline postgres failure human", func(t *testing.T) {
		var out bytes.Buffer
		err := Run(ctx, []string{"ops", "household-state", "-"}, strings.NewReader("{}"), &out)
		if err == nil {
			t.Fatal("expected offline PostgreSQL connection failure")
		}
		assertNoSecrets(t, "postgres human", out.String(), err.Error())
	})

	t.Run("offline postgres failure json", func(t *testing.T) {
		var out bytes.Buffer
		err := Run(ctx, []string{"--json", "ops", "household-state", "-"}, strings.NewReader("{}"), &out)
		if err == nil {
			t.Fatal("expected offline PostgreSQL connection failure")
		}
		env := decodeJSONEnvelope(t, out.Bytes())
		if env.OK || env.Error == nil {
			t.Fatalf("expected error envelope, got %+v", env)
		}
		assertNoSecrets(t, "postgres json", out.String(), err.Error(), env.Error.Message)
	})

	t.Run("offline alpaca provider failure", func(t *testing.T) {
		sqliteDB := filepath.Join(t.TempDir(), "alpaca.sqlite")

		// Missing key with secret set fails offline in NewAlpaca.
		for _, mode := range []struct {
			label string
			args  []string
		}{
			{label: "human", args: []string{"--db", sqliteDB, "data", "quotes", "-provider", "alpaca", "-symbols", "AAPL"}},
			{label: "json", args: []string{"--json", "--db", sqliteDB, "data", "quotes", "-provider", "alpaca", "-symbols", "AAPL"}},
		} {
			var out bytes.Buffer
			err := Run(ctx, mode.args, nil, &out)
			if err == nil {
				t.Fatalf("alpaca missing-key (%s): expected error", mode.label)
			}
			if mode.label == "json" {
				env := decodeJSONEnvelope(t, out.Bytes())
				if env.OK || env.Error == nil {
					t.Fatalf("alpaca missing-key (json): expected error envelope, got %+v", env)
				}
			}
			assertNoSecrets(t, "alpaca missing-key "+mode.label, out.String(), err.Error())
		}

		// Both key and secret set with canceled context fails offline inside HTTP request path.
		t.Setenv("APCA_API_KEY_ID", "dummy-apca-key-888")
		canceledCtx, cancel := context.WithCancel(ctx)
		cancel()
		var out bytes.Buffer
		err := Run(canceledCtx, []string{"--json", "--db", sqliteDB, "data", "quotes", "-provider", "alpaca", "-symbols", "AAPL"}, nil, &out)
		if err == nil {
			t.Fatal("alpaca canceled context: expected error")
		}
		env := decodeJSONEnvelope(t, out.Bytes())
		if env.OK || env.Error == nil {
			t.Fatalf("alpaca canceled context: expected error envelope, got %+v", env)
		}
		assertNoSecrets(t, "alpaca canceled json", out.String(), err.Error(), env.Error.Message)
	})

	t.Run("saved-forecast-receipt redacts environment secrets", func(t *testing.T) {
		requireSQLite(t)
		sqliteDB := filepath.Join(t.TempDir(), "receipt.sqlite")
		createPayload := `{"scenario":"baseline","plan":` + samples.Plan + `}`
		var createOut bytes.Buffer
		if err := Run(ctx, []string{"--json", "--db", sqliteDB, "ops", "create-scenario", "-"}, strings.NewReader(createPayload), &createOut); err != nil {
			t.Fatalf("create-scenario failed: %v (out: %s)", err, createOut.String())
		}
		var receiptOut bytes.Buffer
		if err := Run(ctx, []string{"--json", "--db", sqliteDB, "ops", "saved-forecast-receipt", "-"}, strings.NewReader(`{"scenario":"baseline","months":12}`), &receiptOut); err != nil {
			t.Fatalf("saved-forecast-receipt failed: %v (out: %s)", err, receiptOut.String())
		}
		env := decodeJSONEnvelope(t, receiptOut.Bytes())
		if !env.OK {
			t.Fatalf("expected ok receipt envelope, got %+v", env)
		}
		var receipt planning.ForecastReceipt
		if err := json.Unmarshal(env.Result, &receipt); err != nil {
			t.Fatalf("unmarshal receipt: %v", err)
		}
		if receipt.Months != 12 {
			t.Fatalf("expected 12 months in receipt, got %d", receipt.Months)
		}
		assertNoSecrets(t, "saved-forecast-receipt", createOut.String(), receiptOut.String())
	})
}

func assertAdversarialHTMLSafe(t *testing.T, label, doc string, payloads []string) {
	t.Helper()
	for _, payload := range payloads {
		if strings.Contains(doc, payload) {
			t.Fatalf("%s: raw unescaped payload %q appeared in HTML", label, payload)
		}
	}
	if strings.Contains(doc, `onmouseover="alert(1)"`) || strings.Contains(doc, "<script>alert(1)</script>") {
		t.Fatalf("%s: unescaped script or attribute breakout appeared in HTML", label)
	}
	if got := strings.Count(doc, "<script"); got != 1 {
		t.Fatalf("%s: expected exactly 1 <script tag, got %d", label, got)
	}
	if got := strings.Count(doc, "</script>"); got != 1 {
		t.Fatalf("%s: expected exactly 1 </script> tag, got %d", label, got)
	}
	before, rest, ok := strings.Cut(doc, "<script>")
	if !ok {
		t.Fatalf("%s: missing embedded <script>", label)
	}
	js, _, ok := strings.Cut(rest, "</script>")
	if !ok {
		t.Fatalf("%s: missing closing </script>", label)
	}
	digest := sha256.Sum256([]byte(js))
	wantCSP := "script-src 'sha256-" + base64.StdEncoding.EncodeToString(digest[:]) + "'"
	if !strings.Contains(html.UnescapeString(before), wantCSP) {
		t.Fatalf("%s: CSP header missing matching script hash %s", label, wantCSP)
	}
}

func TestSecurityReportHTMLAdversarialEscaping(t *testing.T) {
	payloads := []string{
		`<script>alert(1)</script>`,
		`'" onmouseover="alert(1)'`,
	}

	t.Run("writeSecurityReport positions", func(t *testing.T) {
		rows := make([]planning.SecurityContribution, 0, len(payloads))
		for _, p := range payloads {
			rows = append(rows, planning.SecurityContribution{
				Symbol:                   p,
				Opening:                  planning.USDFromCents(10000),
				Closing:                  planning.USDFromCents(12500),
				Gain:                     planning.USDFromCents(2500),
				MoneyWeightedUnavailable: p,
			})
		}
		r := planning.SecurityReportResult{
			From:          "2026-01-01",
			Through:       "2026-06-30",
			SecurityCount: len(rows),
			Rows:          rows,
			HouseholdGain: planning.KnownBalance(planning.USDFromCents(5000)),
			FilteredGain:  planning.KnownBalance(planning.USDFromCents(5000)),
		}
		var b bytes.Buffer
		if err := writeSecurityReport(&b, r); err != nil {
			t.Fatal(err)
		}
		doc := b.String()
		assertAdversarialHTMLSafe(t, "writeSecurityReport/positions", doc, payloads)
		if !strings.Contains(doc, "&lt;script&gt;alert(1)&lt;/script&gt;") {
			t.Fatal("expected HTML-escaped script payload in writeSecurityReport")
		}
	})

	t.Run("writeSecurityReport unavailable", func(t *testing.T) {
		for _, p := range payloads {
			var b bytes.Buffer
			r := planning.SecurityReportResult{
				From:        "2026-01-01",
				Through:     "2026-06-30",
				Unavailable: p,
			}
			if err := writeSecurityReport(&b, r); err != nil {
				t.Fatal(err)
			}
			assertAdversarialHTMLSafe(t, "writeSecurityReport/unavailable", b.String(), payloads)
		}
	})

	t.Run("writeCurrencySecurityReport positions", func(t *testing.T) {
		opening := planning.CurrencyAmount{Currency: "EUR", Amount: "100.00"}
		closing := planning.CurrencyAmount{Currency: "EUR", Amount: "125.00"}
		gain := planning.CurrencyAmount{Currency: "EUR", Amount: "25.00"}
		rows := make([]planning.CurrencySecurityContribution, 0, len(payloads))
		for _, p := range payloads {
			rows = append(rows, planning.CurrencySecurityContribution{
				Symbol:                   p,
				Opening:                  opening,
				Closing:                  closing,
				Gain:                     gain,
				MoneyWeightedUnavailable: p,
			})
		}
		totalGain := planning.CurrencyAmount{Currency: "EUR", Amount: "50.00"}
		r := planning.CurrencySecurityReportResult{
			From:          "2026-01-01",
			Through:       "2026-06-30",
			Currency:      "EUR",
			SecurityCount: len(rows),
			Rows:          rows,
			HouseholdGain: planning.CurrencyValue{Status: "known", Value: &totalGain},
			FilteredGain:  planning.CurrencyValue{Status: "known", Value: &totalGain},
		}
		var b bytes.Buffer
		if err := writeCurrencySecurityReport(&b, r); err != nil {
			t.Fatal(err)
		}
		doc := b.String()
		assertAdversarialHTMLSafe(t, "writeCurrencySecurityReport/positions", doc, payloads)
		if !strings.Contains(doc, "&lt;script&gt;alert(1)&lt;/script&gt;") {
			t.Fatal("expected HTML-escaped script payload in writeCurrencySecurityReport")
		}
	})

	t.Run("writeCurrencySecurityReport unavailable", func(t *testing.T) {
		for _, p := range payloads {
			var b bytes.Buffer
			r := planning.CurrencySecurityReportResult{
				From:        "2026-01-01",
				Through:     "2026-06-30",
				Currency:    "EUR",
				Unavailable: p,
			}
			if err := writeCurrencySecurityReport(&b, r); err != nil {
				t.Fatal(err)
			}
			assertAdversarialHTMLSafe(t, "writeCurrencySecurityReport/unavailable", b.String(), payloads)
		}
	})
}
