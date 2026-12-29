package planning

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/KameronKales/planfi-cli/household/memory"
)

const securityFuzzSecretCanary = "PLFI_FUZZ_CANARY_9f8e7d6c5b"

func FuzzValidateNoCredentialMaterial(f *testing.F) {
	for _, seed := range []string{
		"",
		"Basic checking account",
		"Bearer bond certificate",
		"xpub6CUGRUonZSQ4TWtTMmzXdrXDtypWKiKp42uP5F9T8M1h1vK8g2xQ2e2v5x6g8b4h2c9d1e3f5a7b9c1d3e5f7a9b1c3d5e7f9a1b3c5d7e9f1a3b5c7d",
		"https://example.com/statements",
		"https://user:secretpass@beta-bridge.simplefin.org/simplefin",
		"http://alice:hunter2@example.invalid/feed",
		"https://example.invalid/export?access_token=abc1234567890",
		"https://example.invalid/export?api_key=abc1234567890",
		"Authorization: Bearer eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.signature123456",
		"Authorization: Basic dXNlcjpwYXNzd29yZA==",
		"Bearer tok_live_abcdefghijklmnop123456",
		"Basic dXNlcjpwYXNzd29yZA==",
		"eyJhbGciOiJSUzI1NiIsInR5cCI6IkpXVCJ9.eyJzdWIiOiJ1c2VyLTEifQ.sig_payload_123456",
		"access-production-12345678-1234-1234-1234-1234567890ab",
		"sk_live_51H1234567890abcdefghijklmnop",
		"password: my-super-secret-value",
		"api_key: supersecretkey12345",
		"bridge_url: https://bridge.example.invalid/claim/abc123",
		"-----BEGIN PRIVATE KEY-----\nMIIEvQIBADANBgkqhkiG9w0BAQEFAASCBKcwggSjAgEAAoIBAQC\n-----END PRIVATE KEY-----",
		"xprv9s21ZrQH143K3QTDL4LXw2F7HEK3wJUD2nW2nRk4stbPy6cq3jPPqjiChkVvvNKmPGJxWUtg6LnF5kejMRNNU3TGtRBeJgk33yuGBxrMPHi",
		"5HueCGU8rMjxEXxiPuD5BDku4MkFqeZyd4dZ1jvhTVqvbTLvyTJ",
		"nsec1vl029mgpspedva04g90vltkh6fvh240zqtv9k0t9af8935ke9laqsnlfe5",
		"AGE-SECRET-KEY-1QQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQ",
		strings.Repeat("ab", 32),
		"abandon abandon abandon abandon abandon abandon abandon abandon abandon abandon abandon about",
		"notes\x00with-nul",
		string([]byte{0xff, 0xfe, 'p', 'a', 's', 's'}),
	} {
		f.Add(seed)
	}

	assertCredentialErr := func(t *testing.T, fnName, field, input string, err error) {
		t.Helper()
		if err == nil {
			return
		}
		if !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("%s(%q, %q) returned non-ErrInvalidInput: %v", fnName, field, input, err)
		}
		ptr, ok := InputPointer(err)
		if field == "" {
			if ok || ptr != "" {
				t.Fatalf("%s(\"\", %q) expected no pointer, got ptr=%q ok=%t", fnName, input, ptr, ok)
			}
		} else {
			wantPtr := "/" + field
			if !ok || ptr != wantPtr {
				t.Fatalf("%s(%q, %q) expected pointer %q, got ptr=%q ok=%t", fnName, field, input, wantPtr, ptr, ok)
			}
		}
		msg := err.Error()
		if len(msg) > 160 {
			t.Fatalf("%s(%q, ...) error message too long (%d > 160): %q", fnName, field, len(msg), msg)
		}
		if input != "" && strings.Contains(msg, input) {
			t.Fatalf("%s(%q, ...) echoed raw input in error message %q", fnName, field, msg)
		}
	}

	f.Fuzz(func(t *testing.T, raw string) {
		assertCredentialErr(t, "ValidateNoCredentialMaterial", "notes", raw, ValidateNoCredentialMaterial("notes", raw))
		assertCredentialErr(t, "ValidateNoCredentialMaterial", "", raw, ValidateNoCredentialMaterial("", raw))
		assertCredentialErr(t, "ValidateNoSecretMaterial", "notes", raw, ValidateNoSecretMaterial("notes", raw))
		assertCredentialErr(t, "ValidateNoSecretMaterial", "", raw, ValidateNoSecretMaterial("", raw))

		credCanaryTemplates := []string{
			raw + " password=" + securityFuzzSecretCanary,
			raw + " https://u:" + securityFuzzSecretCanary + "@example.invalid/feed",
			raw + " Bearer " + securityFuzzSecretCanary,
		}
		for _, payload := range credCanaryTemplates {
			for _, field := range []string{"notes", ""} {
				err := ValidateNoCredentialMaterial(field, payload)
				if err == nil {
					t.Fatalf("ValidateNoCredentialMaterial(%q, canary template) unexpectedly accepted credential payload", field)
				}
				if !errors.Is(err, ErrInvalidInput) {
					t.Fatalf("ValidateNoCredentialMaterial(%q, canary template) returned non-ErrInvalidInput: %v", field, err)
				}
				if strings.Contains(err.Error(), securityFuzzSecretCanary) {
					t.Fatalf("ValidateNoCredentialMaterial(%q, canary template) leaked canary in error: %q", field, err.Error())
				}
				if len(err.Error()) > 160 {
					t.Fatalf("ValidateNoCredentialMaterial(%q, canary template) error too long (%d > 160): %q", field, len(err.Error()), err.Error())
				}
			}
		}

		secretCanaryTemplates := []string{
			raw + " private_key=" + securityFuzzSecretCanary,
			raw + " -----BEGIN PRIVATE KEY----- " + securityFuzzSecretCanary,
		}
		for _, payload := range secretCanaryTemplates {
			for _, field := range []string{"notes", ""} {
				for _, tc := range []struct {
					name string
					fn   func(string, string) error
				}{
					{"ValidateNoCredentialMaterial", ValidateNoCredentialMaterial},
					{"ValidateNoSecretMaterial", ValidateNoSecretMaterial},
				} {
					err := tc.fn(field, payload)
					if err == nil {
						t.Fatalf("%s(%q, secret canary template) unexpectedly accepted secret payload", tc.name, field)
					}
					if !errors.Is(err, ErrInvalidInput) {
						t.Fatalf("%s(%q, secret canary template) returned non-ErrInvalidInput: %v", tc.name, field, err)
					}
					if strings.Contains(err.Error(), securityFuzzSecretCanary) {
						t.Fatalf("%s(%q, secret canary template) leaked canary in error: %q", tc.name, field, err.Error())
					}
					if len(err.Error()) > 160 {
						t.Fatalf("%s(%q, secret canary template) error too long (%d > 160): %q", tc.name, field, len(err.Error()), err.Error())
					}
				}
			}
		}
	})
}

func securityFuzzChangeProposalSeeds() [][]byte {
	var seeds [][]byte

	for _, op := range ChangeProposalSupportedOps() {
		domain := changeProposalOpDomains[op]
		if strings.HasPrefix(op, "save-") {
			opObj := fmt.Sprintf(
				`{"op":%q,"targetRef":{"domain":%q,"keyParts":["fuzz-1"]},"effectiveAt":"2026-06-01","payload":{"id":"fuzz-1"}}`,
				op, domain,
			)
			reqObj := fmt.Sprintf(
				`{"id":"prop-fuzz-%s","title":"Fuzz %s","summary":"Synthetic seed","proposedBy":"fuzz-agent","operations":[%s]}`,
				op, op, opObj,
			)
			seeds = append(seeds, []byte(opObj), []byte(reqObj))
		} else {
			opObj := fmt.Sprintf(
				`{"op":%q,"targetRef":{"domain":%q,"keyParts":["fuzz-1"]},"expectedRevision":1,"effectiveAt":"2026-06-01"}`,
				op, domain,
			)
			reqObj := fmt.Sprintf(
				`{"id":"prop-fuzz-%s","title":"Fuzz %s","summary":"Synthetic seed","proposedBy":"fuzz-agent","operations":[%s]}`,
				op, op, opObj,
			)
			seeds = append(seeds, []byte(opObj), []byte(reqObj))
		}
	}

	// Adversarial JSON & validation edge cases.
	seeds = append(seeds,
		[]byte(``),
		[]byte(`null`),
		[]byte(`[]`),
		[]byte(`{`),
		[]byte(`{"unknownField":true}`),
		[]byte(`{"op":"save-advisor-contact","op":"save-advisor-contact"}`),
		[]byte(`{"op":"delete-everything","targetRef":{"domain":"advisor-contact","keyParts":["a1"]},"effectiveAt":"2026-06-01","payload":{}}`),
		[]byte(`{"op":"save-advisor-contact","targetRef":{"domain":"document-ref","keyParts":["a1"]},"effectiveAt":"2026-06-01","payload":{}}`),
		[]byte(`{"op":"save-advisor-contact","targetRef":{"domain":"advisor-contact","keyParts":["a1","extra"]},"effectiveAt":"2026-06-01","payload":{}}`),
		[]byte(`{"op":"archive-advisor-contact","targetRef":{"domain":"advisor-contact","keyParts":["a1"]},"expectedRevision":1,"effectiveAt":"2026-06-01","payload":{"id":"a1"}}`),
		[]byte(`{"op":"archive-advisor-contact","targetRef":{"domain":"advisor-contact","keyParts":["a1"]},"effectiveAt":"2026-06-01"}`),
		[]byte(`{"op":"save-advisor-contact","targetRef":{"domain":"advisor-contact","keyParts":["a1"]},"effectiveAt":"2026-06-01","payload":null}`),
		[]byte(`{"op":"save-advisor-contact","targetRef":{"domain":"advisor-contact","keyParts":["a1"]},"effectiveAt":"2026-06-01","payload":[1,2,3]}`),
		[]byte("{\"id\":\"prop-nul\",\"title\":\"bad\x00title\",\"summary\":\"ok\",\"proposedBy\":\"agent\",\"operations\":[]}"),
		[]byte(`{"id":"prop-sec","title":"Bearer tok_live_abcdefghijklmnop123456","summary":"password: secret","proposedBy":"sk_live_51H1234567890abcdefghijklmnop","operations":[{"op":"save-advisor-contact","targetRef":{"domain":"advisor-contact","keyParts":["a1"]},"effectiveAt":"2026-06-01","payload":{"id":"a1","name":"Jane","role":"cpa"}}]}`),
	)
	return seeds
}

func FuzzStageChangeProposalDecodeAndValidate(f *testing.F) {
	for _, seed := range securityFuzzChangeProposalSeeds() {
		f.Add(seed)
	}

	f.Fuzz(func(t *testing.T, raw []byte) {
		var op ChangeProposalOperation
		if err := op.UnmarshalJSON(raw); err != nil {
			if !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("ChangeProposalOperation.UnmarshalJSON returned non-ErrInvalidInput: %v", err)
			}
			if ptr, ok := InputPointer(err); ok {
				if pErr := validateRFC6901Pointer(ptr); pErr != nil {
					t.Fatalf("ChangeProposalOperation.UnmarshalJSON invalid RFC 6901 pointer %q: %v", ptr, pErr)
				}
			}
		} else {
			if _, cErr := op.Canonical(); cErr != nil {
				if !errors.Is(cErr, ErrInvalidInput) {
					t.Fatalf("ChangeProposalOperation.Canonical returned non-ErrInvalidInput: %v", cErr)
				}
				ptr, ok := InputPointer(cErr)
				if !ok || ptr == "" || validateRFC6901Pointer(ptr) != nil {
					t.Fatalf("ChangeProposalOperation.Canonical missing/invalid pointer: ptr=%q ok=%t err=%v", ptr, ok, cErr)
				}
			}
		}

		var req StageChangeProposalRequest
		if err := req.UnmarshalJSON(raw); err != nil {
			if !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("StageChangeProposalRequest.UnmarshalJSON returned non-ErrInvalidInput: %v", err)
			}
			if ptr, ok := InputPointer(err); ok {
				if pErr := validateRFC6901Pointer(ptr); pErr != nil {
					t.Fatalf("StageChangeProposalRequest.UnmarshalJSON invalid RFC 6901 pointer %q: %v", ptr, pErr)
				}
			}
			return
		}

		canonReq, err := req.Canonical()
		if err != nil {
			if !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("StageChangeProposalRequest.Canonical returned non-ErrInvalidInput: %v", err)
			}
			ptr, ok := InputPointer(err)
			if !ok || ptr == "" || validateRFC6901Pointer(ptr) != nil {
				t.Fatalf("StageChangeProposalRequest.Canonical missing/invalid pointer: ptr=%q ok=%t err=%v", ptr, ok, err)
			}
			return
		}

		h, err := WithStore(memory.New())
		if err != nil {
			t.Fatalf("WithStore(memory.New()): %v", err)
		}
		defer func() { _ = h.Close() }()

		preview, err := h.PreviewChangeProposal(context.Background(), PreviewChangeProposalRequest{
			Draft: &canonReq,
		})
		if err != nil {
			t.Fatalf("PreviewChangeProposal failed unexpectedly on canonical draft: %v", err)
		}
		if err := preview.Validate(); err != nil {
			t.Fatalf("PreviewChangeProposal returned invalid preview: %v", err)
		}
		if preview.OperationCount != len(canonReq.Operations) {
			t.Fatalf("PreviewChangeProposal OperationCount=%d want=%d", preview.OperationCount, len(canonReq.Operations))
		}
		for i, ve := range preview.ValidationErrors {
			if err := validateRFC6901Pointer(ve.Pointer); err != nil {
				t.Fatalf("preview.ValidationErrors[%d] invalid pointer %q: %v", i, ve.Pointer, err)
			}
			if strings.TrimSpace(ve.Code) == "" || strings.TrimSpace(ve.Message) == "" {
				t.Fatalf("preview.ValidationErrors[%d] missing code/message: %+v", i, ve)
			}
		}
	})
}

func FuzzIngestNormalizedBatchDecodeAndValidate(f *testing.F) {
	seeds := [][]byte{
		// 1. bankTransactions (valid non-zero exact-cent + zero-dollar rejection)
		[]byte(`{"sourceId":"fuzz-src","dryRun":true,"bankTransactions":[{"externalRecordId":"tx-1","targetRef":{"kind":"bank","id":"checking"},"status":"posted","effectiveDate":"2026-06-01","amount":"-10.07","payee":"Coffee Shop","memo":"Morning coffee","observedAt":"2026-06-01T12:00:00Z"}]}`),
		[]byte(`{"sourceId":"fuzz-src","bankTransactions":[{"externalRecordId":"tx-zero","targetRef":{"kind":"bank","id":"checking"},"status":"posted","effectiveDate":"2026-06-01","amount":"0.00","payee":"Zero","observedAt":"2026-06-01T12:00:00Z"}]}`),
		// 2. bankBalances
		[]byte(`{"sourceId":"fuzz-src","dryRun":true,"bankBalances":[{"externalRecordId":"bal-1","targetRef":{"kind":"bank","id":"checking"},"asOfDate":"2026-06-01","balance":"1250.50","observedAt":"2026-06-01T12:00:00Z"}]}`),
		// 3. cardStatements (explicit known $0.00 accepted, negative rejected)
		[]byte(`{"sourceId":"fuzz-src","dryRun":true,"cardStatements":[{"externalRecordId":"cs-0","targetRef":{"kind":"card","id":"sapphire"},"statementDate":"2026-06-01","dueDate":"2026-06-25","statementBalance":"0.00","observedAt":"2026-06-01T12:00:00Z"}]}`),
		[]byte(`{"sourceId":"fuzz-src","cardStatements":[{"externalRecordId":"cs-neg","targetRef":{"kind":"card","id":"sapphire"},"statementDate":"2026-06-01","dueDate":"2026-06-25","statementBalance":"-0.01","observedAt":"2026-06-01T12:00:00Z"}]}`),
		// 4. brokerageActivities
		[]byte(`{"sourceId":"fuzz-src","dryRun":true,"brokerageActivities":[{"externalRecordId":"ba-1","targetRef":{"kind":"account","id":"taxable"},"kind":"buy","tradeDate":"2026-06-01","symbol":"VTI","quantity":"10","amount":"2500.00","observedAt":"2026-06-01T12:00:00Z"}]}`),
		// 5. accountValuations (explicit $0.00 accepted, negative rejected)
		[]byte(`{"sourceId":"fuzz-src","dryRun":true,"accountValuations":[{"externalRecordId":"av-0","targetRef":{"kind":"account","id":"taxable"},"asOfDate":"2026-06-01","balance":"0.00","observedAt":"2026-06-01T12:00:00Z"}]}`),
		[]byte(`{"sourceId":"fuzz-src","accountValuations":[{"externalRecordId":"av-neg","targetRef":{"kind":"account","id":"taxable"},"asOfDate":"2026-06-01","balance":"-0.01","observedAt":"2026-06-01T12:00:00Z"}]}`),
		// 6. quotes
		[]byte(`{"sourceId":"fuzz-src","dryRun":true,"quotes":[{"externalRecordId":"q-1","symbol":"VTI","asOfDate":"2026-06-01","price":"250.125","observedAt":"2026-06-01T12:00:00Z"}]}`),
		[]byte(`{"sourceId":"fuzz-src","quotes":[{"externalRecordId":"q-bad","symbol":"VTI","asOfDate":"2026-06-01","price":"-1.00","observedAt":"2026-06-01T12:00:00Z"}]}`),
		// 7. liabilityBalances
		[]byte(`{"sourceId":"fuzz-src","dryRun":true,"liabilityBalances":[{"externalRecordId":"lb-0","targetRef":{"kind":"liability","id":"mortgage-1"},"asOfDate":"2026-06-01","remainingBalance":"0.00","observedAt":"2026-06-01T12:00:00Z"}]}`),
		[]byte(`{"sourceId":"fuzz-src","liabilityBalances":[{"externalRecordId":"lb-neg","targetRef":{"kind":"liability","id":"mortgage-1"},"asOfDate":"2026-06-01","remainingBalance":"-0.01","observedAt":"2026-06-01T12:00:00Z"}]}`),
		// 8. payrollObservations
		[]byte(`{"sourceId":"fuzz-src","dryRun":true,"payrollObservations":[{"externalRecordId":"pay-1","targetRef":{"kind":"workplace","id":"emp-1"},"payDate":"2026-06-01","employer":"Acme Corp","grossPay":"5000.00","netPay":"3500.00","observedAt":"2026-06-01T12:00:00Z"}]}`),
		// 9. coverageUpdate only + mismatched sourceId
		[]byte(`{"sourceId":"fuzz-src","dryRun":true,"coverageUpdate":{"sourceId":"fuzz-src","domain":"transactions","targetRef":{"kind":"bank","id":"checking"},"coveredThrough":"2026-06-01","syncedAt":"2026-06-01T12:00:00Z","status":"complete"}}`),
		[]byte(`{"sourceId":"fuzz-src","coverageUpdate":{"sourceId":"other-src","domain":"transactions","targetRef":{"kind":"bank","id":"checking"},"coveredThrough":"2026-06-01","syncedAt":"2026-06-01T12:00:00Z","status":"complete"}}`),
		// Adversarial JSON / validation / credential-bearing fields
		[]byte(``),
		[]byte(`null`),
		[]byte(`[]`),
		[]byte(`{`),
		[]byte(`{"sourceId":"fuzz-src"}`),
		[]byte(`{"sourceId":"fuzz-src","unknown":1}`),
		[]byte(`{"sourceId":"fuzz-src","sourceId":"fuzz-src"}`),
		[]byte(`{"sourceId":"fuzz-src","conflictPolicy":"invalid_policy","bankTransactions":null}`),
		[]byte("{\"sourceId\":\"fuzz-src\",\"bankTransactions\":[{\"externalRecordId\":\"tx\x001\",\"targetRef\":{\"kind\":\"bank\",\"id\":\"checking\"},\"status\":\"posted\",\"effectiveDate\":\"2026-06-01\",\"amount\":\"-5.00\",\"payee\":\"Bearer tok_live_1234567890abcdef\",\"memo\":\"password: secret\",\"observedAt\":\"2026-06-01T12:00:00Z\"}]}"),
	}
	for _, seed := range seeds {
		f.Add(seed)
	}

	// Pre-seed a read-only in-memory Household once for dry-run evaluator checks.
	h, err := WithStore(memory.New())
	if err != nil {
		f.Fatalf("WithStore(memory.New()): %v", err)
	}
	f.Cleanup(func() { _ = h.Close() })
	if _, err := h.SaveDataSource(context.Background(), SaveDataSourceRequest{
		EffectiveAt: "2026-06-01",
		Payload: DataSource{
			ID:            "fuzz-src",
			Name:          "Fuzz Source",
			Kind:          DataSourceKindAggregator,
			ProviderLabel: "fuzz-adapter",
			SupportedDomains: []DataSourceDomain{
				DataSourceDomainBalances,
				DataSourceDomainTransactions,
				DataSourceDomainHoldings,
				DataSourceDomainTaxLots,
				DataSourceDomainStatements,
				DataSourceDomainLiabilities,
				DataSourceDomainPayroll,
				DataSourceDomainPrices,
			},
			ValuationPolicy: ValuationPolicyObserved,
		},
	}); err != nil {
		f.Fatalf("SaveDataSource(fuzz-src): %v", err)
	}

	f.Fuzz(func(t *testing.T, raw []byte) {
		var req IngestNormalizedBatchRequest
		if err := req.UnmarshalJSON(raw); err != nil {
			if !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("IngestNormalizedBatchRequest.UnmarshalJSON returned non-ErrInvalidInput: %v", err)
			}
			if ptr, ok := InputPointer(err); ok {
				if pErr := validateRFC6901Pointer(ptr); pErr != nil {
					t.Fatalf("IngestNormalizedBatchRequest.UnmarshalJSON invalid RFC 6901 pointer %q: %v", ptr, pErr)
				}
			}
			return
		}

		if req.ItemCount() > IngestNormalizedBatchMaxItems {
			t.Fatalf("accepted batch exceeding max items: %d > %d", req.ItemCount(), IngestNormalizedBatchMaxItems)
		}
		if req.ItemCount() == 0 && req.CoverageUpdate == nil {
			t.Fatalf("accepted empty batch with nil CoverageUpdate")
		}
		if err := req.Validate(); err != nil {
			t.Fatalf("accepted batch failed idempotent Validate(): %v", err)
		}

		if req.SourceID == "fuzz-src" {
			dryRunReq := req
			dryRunReq.DryRun = true
			res, err := h.IngestNormalizedBatch(context.Background(), dryRunReq)
			if err != nil {
				if !errors.Is(err, ErrInvalidInput) && !errors.Is(err, ErrNotFound) {
					t.Fatalf("dry-run IngestNormalizedBatch returned unclassified error: %v", err)
				}
				return
			}
			if !res.DryRun || res.Applied || res.AppliedCount != 0 || res.TotalItems != req.ItemCount() {
				t.Fatalf("dry-run IngestNormalizedBatch invariant violated: dryRun=%t applied=%t appliedCount=%d totalItems=%d wantTotal=%d",
					res.DryRun, res.Applied, res.AppliedCount, res.TotalItems, req.ItemCount())
			}
		}
	})
}

func fuzzPercentDecodeURISegment(seg string) (string, error) {
	if !strings.ContainsRune(seg, '%') {
		return seg, nil
	}
	var out strings.Builder
	out.Grow(len(seg))
	for i := 0; i < len(seg); i++ {
		if seg[i] != '%' {
			out.WriteByte(seg[i])
			continue
		}
		if i+2 >= len(seg) {
			return "", errors.New("truncated percent escape")
		}
		hi, okHi := fuzzHexValue(seg[i+1])
		lo, okLo := fuzzHexValue(seg[i+2])
		if !okHi || !okLo {
			return "", errors.New("invalid percent escape")
		}
		out.WriteByte(hi<<4 | lo)
		i += 2
	}
	decoded := out.String()
	if !utf8.ValidString(decoded) {
		return "", errors.New("decoded segment is not valid UTF-8")
	}
	return decoded, nil
}

func fuzzHexValue(b byte) (byte, bool) {
	switch {
	case b >= '0' && b <= '9':
		return b - '0', true
	case b >= 'a' && b <= 'f':
		return b - 'a' + 10, true
	case b >= 'A' && b <= 'F':
		return b - 'A' + 10, true
	default:
		return 0, false
	}
}

func FuzzDocumentRefURIValidation(f *testing.F) {
	exact2048 := "file:///" + strings.Repeat("a", MaxDocumentURIBytes-len("file:///"))
	over2049 := exact2048 + "b"

	for _, seed := range []string{
		"file:///docs/deed.pdf",
		"file:///C:/Users/Family/deed.pdf",
		"file:///docs/2026%20Tax%20Return.pdf",
		"file:///docs/caf%C3%A9/a..b.pdf",
		"file:///docs/résumé.pdf",
		exact2048,
		over2049,
		"",
		"file:///",
		"file:///C:",
		"file:///C:/",
		"file:///C%3A/deed.pdf",
		"http://example.com/deed.pdf",
		"https://example.com/deed.pdf",
		"ftp://example.com/deed.pdf",
		"data:text/plain;base64,SGVsbG8=",
		"FILE:///docs/deed.pdf",
		"file://localhost/docs/deed.pdf",
		"file://server/share/deed.pdf",
		"file://user@host/docs/deed.pdf",
		"file:////server/share/deed.pdf",
		"file:///docs/a%2fb.pdf",
		"file:///docs/a%2Fb.pdf",
		"file:///docs/./deed.pdf",
		"file:///docs/../secret.pdf",
		"file:///docs/%2e/deed.pdf",
		"file:///docs/%2e%2e/secret.pdf",
		"file:///docs/%2E%2E/secret.pdf",
		"file:///docs/.%2e/secret.pdf",
		"file:///docs/deed.pdf?download=1",
		"file:///docs/deed.pdf#page=1",
		"file:///docs\\deed.pdf",
		"file:///docs/%5cdeed.pdf",
		"file:///docs/%5Cdeed.pdf",
		"file:///docs/deed\x00.pdf",
		"file:///docs/deed%00.pdf",
		"file:///docs/deed%0a.pdf",
		"file:///docs/deed%7f.pdf",
		"file:///docs/my deed.pdf",
		"file:///docs/" + string([]byte{0xff, 0xfe}),
		"file:///docs/%ff%fe.pdf",
		"file:///docs/bad%2",
		"file:///docs/bad%ZZ.pdf",
	} {
		f.Add(seed)
	}

	f.Fuzz(func(t *testing.T, raw string) {
		doc := DocumentRef{
			ID:            "doc-fuzz",
			Kind:          DocumentKindDeed,
			Title:         "Synthetic Deed",
			URI:           raw,
			SHA256:        strings.Repeat("a", 64),
			EffectiveDate: "2026-01-15",
			LinkedRefs:    []AssetRef{},
		}
		saveReq := SaveDocumentRefRequest{
			Payload:     doc,
			EffectiveAt: "2026-01-15",
		}

		err := ValidateLocalDocumentURI(raw)
		if err != nil {
			if !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("ValidateLocalDocumentURI(%q) returned non-ErrInvalidInput: %v", raw, err)
			}
			docErr := doc.Validate()
			if docErr == nil || !errors.Is(docErr, ErrInvalidInput) {
				t.Fatalf("DocumentRef.Validate() should fail with ErrInvalidInput for invalid URI %q: %v", raw, docErr)
			}
			if ptr, ok := InputPointer(docErr); !ok || ptr != "/uri" {
				t.Fatalf("DocumentRef.Validate() expected pointer /uri for %q, got ptr=%q ok=%t err=%v", raw, ptr, ok, docErr)
			}
			reqErr := saveReq.Validate()
			if reqErr == nil || !errors.Is(reqErr, ErrInvalidInput) {
				t.Fatalf("SaveDocumentRefRequest.Validate() should fail with ErrInvalidInput for invalid URI %q: %v", raw, reqErr)
			}
			if ptr, ok := InputPointer(reqErr); !ok || ptr != "/payload/uri" {
				t.Fatalf("SaveDocumentRefRequest.Validate() expected pointer /payload/uri for %q, got ptr=%q ok=%t err=%v", raw, ptr, ok, reqErr)
			}
			return
		}

		// Security postconditions on accepted URIs.
		if !utf8.ValidString(raw) {
			t.Fatalf("accepted non-UTF-8 URI: %q", raw)
		}
		if len(raw) > MaxDocumentURIBytes {
			t.Fatalf("accepted URI exceeding MaxDocumentURIBytes (%d > %d)", len(raw), MaxDocumentURIBytes)
		}
		if !strings.HasPrefix(raw, "file:///") || strings.HasPrefix(raw, "file:////") {
			t.Fatalf("accepted URI violating file:/// prefix invariant: %q", raw)
		}
		if strings.ContainsAny(raw, "\x00?\\#\r\n\t ") {
			t.Fatalf("accepted URI containing forbidden raw character: %q", raw)
		}
		rest := raw[len("file:///"):]
		for _, seg := range strings.Split(rest, "/") {
			if seg == "" {
				t.Fatalf("accepted URI with empty path segment: %q", raw)
			}
			if seg == "." || seg == ".." {
				t.Fatalf("accepted URI with raw traversal segment: %q", raw)
			}
			decoded, dErr := fuzzPercentDecodeURISegment(seg)
			if dErr != nil {
				t.Fatalf("accepted URI with undecodable segment %q in %q: %v", seg, raw, dErr)
			}
			if decoded == "." || decoded == ".." {
				t.Fatalf("accepted URI with decoded traversal segment %q in %q", decoded, raw)
			}
		}
		if err := doc.Validate(); err != nil {
			t.Fatalf("DocumentRef.Validate() failed for accepted URI %q: %v", raw, err)
		}
		if err := saveReq.Validate(); err != nil {
			t.Fatalf("SaveDocumentRefRequest.Validate() failed for accepted URI %q: %v", raw, err)
		}
	})
}

func TestSecurityFuzzStageChangeProposalOversizedOperations(t *testing.T) {
	ops := make([]ChangeProposalOperation, ChangeProposalMaxOperations+1)
	for i := range ops {
		ops[i] = ChangeProposalOperation{
			Op: ChangeProposalOpSaveAdvisorContact,
			TargetRef: AuditLogTargetRef{
				Domain:   "advisor-contact",
				KeyParts: []string{fmt.Sprintf("adv-%d", i)},
			},
			EffectiveAt: "2026-06-01",
			Payload:     json.RawMessage(`{"id":"adv"}`),
		}
	}
	req := StageChangeProposalRequest{
		ID:          "prop-oversized",
		Title:       "Oversized batch",
		Summary:     "Exceeds ChangeProposalMaxOperations",
		ProposedBy:  "fuzz-test",
		EffectiveAt: "2026-06-01",
		Operations:  ops,
	}
	_, err := req.Canonical()
	if !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for %d ops, got: %v", len(ops), err)
	}
	if ptr, ok := InputPointer(err); !ok || ptr != "/operations" {
		t.Fatalf("expected pointer /operations, got ptr=%q ok=%t err=%v", ptr, ok, err)
	}
}

func TestSecurityFuzzIngestNormalizedBatchOversizedItems(t *testing.T) {
	var b strings.Builder
	b.WriteString(`{"sourceId":"fuzz-src","bankTransactions":[`)
	for i := 0; i < IngestNormalizedBatchMaxItems+1; i++ {
		if i > 0 {
			b.WriteByte(',')
		}
		fmt.Fprintf(&b, `{"externalRecordId":"tx-%d","targetRef":{"kind":"bank","id":"checking"},"status":"posted","effectiveDate":"2026-06-01","amount":"-1.00","payee":"Shop","observedAt":"2026-06-01T12:00:00Z"}`, i)
	}
	b.WriteString(`]}`)

	var req IngestNormalizedBatchRequest
	err := req.UnmarshalJSON([]byte(b.String()))
	if !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for %d items, got: %v", IngestNormalizedBatchMaxItems+1, err)
	}
}

func TestSecurityFuzzChangeProposalSeedCoversAllSupportedOps(t *testing.T) {
	seeds := securityFuzzChangeProposalSeeds()
	combined := make([]string, len(seeds))
	for i, s := range seeds {
		combined[i] = string(s)
	}
	joined := strings.Join(combined, "\n")

	for _, op := range ChangeProposalSupportedOps() {
		needle := fmt.Sprintf(`"op":%q`, op)
		if !strings.Contains(joined, needle) {
			t.Fatalf("securityFuzzChangeProposalSeeds() missing supported op %q", op)
		}
	}
}

func TestSecurityFuzzCredentialHygieneOverlappingBearerBasic(t *testing.T) {
	cases := []struct {
		name  string
		input string
	}{
		{"overlapping bearer", "BeArer Bearer " + securityFuzzSecretCanary},
		{"triple bearer", "bearer bearer bearer tok_live_1234567890abcdef"},
		{"overlapping basic", "Basic Basic dXNlcjpwYXNzd29yZA=="},
		{"mixed case overlapping basic", "bAsIc Basic dXNlcjpwYXNzd29yZA=="},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateNoCredentialMaterial("notes", tc.input)
			if err == nil || !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("ValidateNoCredentialMaterial(%q) expected ErrInvalidInput, got %v", tc.input, err)
			}
			if ptr, ok := InputPointer(err); !ok || ptr != "/notes" {
				t.Fatalf("expected pointer /notes, got ptr=%q ok=%t", ptr, ok)
			}
			if strings.Contains(err.Error(), securityFuzzSecretCanary) {
				t.Fatalf("error echoed canary: %q", err.Error())
			}
		})
	}
}
