package storage

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/household/memory"
)

const (
	testC11SHAA = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	testC11SHAB = "fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210"
)

func mustMarshalC11(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	return b
}

func validC11EvidenceMap(id string) map[string]any {
	return map[string]any{
		"id":                 id,
		"targetRef":          "policy:term-20y",
		"fieldPath":          "/coverageAmount",
		"value":              map[string]any{"kind": "usd", "usd": map[string]any{"currency": "USD", "amount": "1500000.00"}},
		"canonicalValue":     "usd:150000000",
		"documentRefId":      "doc-policy-dec-2026",
		"documentSha256":     testC11SHAA,
		"locator":            map[string]any{"pageStart": 1, "pageEnd": 2, "section": "Declarations", "lineOrBox": "Box 4", "anchorLabel": "Death Benefit", "characterSpan": "10:42"},
		"effectiveDate":      "2026-06-30",
		"observedAt":         "2026-06-30T14:00:00Z",
		"extractionMethod":   "ocr_extraction",
		"qualityState":       "unverified_extraction",
		"verificationStatus": "unverified",
		"authorityRank":      25,
		"modelConfidenceBps": 9850,
		"extractionAgent":    "local-ocr-v1",
		"intakeId":           "intake-policy-2026",
		"evidenceDigest":     testC11SHAB,
		"notes":              "Extracted from declarations page.",
	}
}

func validC11IntakeMap(id string) map[string]any {
	return map[string]any{
		"id":                   id,
		"documentRefId":        "doc-policy-dec-2026",
		"documentSha256":       testC11SHAA,
		"documentProfile":      "insurance_policy",
		"extractionMethod":     "ocr_extraction",
		"extractionAgent":      "local-ocr-v1",
		"completeness":         "partial",
		"contentDigest":        testC11SHAB,
		"extractedEvidenceIds": []string{"ev-policy-1"},
		"unextractedFields":    []string{"/rider/waiverOfPremium"},
		"stagedProposalId":     "prop-policy-2026",
		"conflictCount":        0,
		"warnings":             []string{"Page 3 table faintly scanned"},
		"observedAt":           "2026-06-30T14:00:00Z",
		"notes":                "Initial intake batch.",
	}
}

func TestC11VerifyValidEvidenceRefVariants(t *testing.T) {
	// 1. All 15 EvidenceTargetKinds (including percent-encoding and tax:<year>[/<entityId>]).
	targetRefs := []string{
		"bank:checking-main",
		"card:amex-gold",
		"account:vanguard%2F401k",
		"loan:mortgage-primary",
		"property:home-main",
		"other:cedar-lp",
		"grant:rsu-2026",
		"entity:entity-alex",
		"policy:term-20y",
		"instrument:revocable-trust",
		"ownership:account%3Avanguard",
		"mandate:default",
		"doc:doc-policy-2026",
		"tax:2026",
		"tax:2026%2Fentity-alex",
		"scenario:base-plan",
	}
	for i, tr := range targetRefs {
		id := "ev-target-" + string(rune('a'+i))
		m := validC11EvidenceMap(id)
		m["targetRef"] = tr
		if issues := validateEvidenceRefPayload("evidence_ref", []string{id}, mustMarshalC11(t, m)); len(issues) != 0 {
			t.Fatalf("targetRef %q produced unexpected issues: %+v", tr, issues)
		}
	}

	// 2. All 7 EvidenceValueKinds including 0, 2, 3, and 4 decimal ISO currencies.
	valueCases := []struct {
		name string
		val  map[string]any
		cv   string
	}{
		{"usd_pos", map[string]any{"kind": "usd", "usd": map[string]any{"currency": "USD", "amount": "1234.56"}}, "usd:123456"},
		{"usd_neg", map[string]any{"kind": "usd", "usd": map[string]any{"currency": "USD", "amount": "-0.01"}}, "usd:-1"},
		{"ccy_jpy_0dp", map[string]any{"kind": "currency_amount", "currencyAmount": map[string]any{"currency": "JPY", "amount": "250000"}}, "currency:JPY:250000"},
		{"ccy_eur_2dp", map[string]any{"kind": "currency_amount", "currencyAmount": map[string]any{"currency": "EUR", "amount": "4250.75"}}, "currency:EUR:425075"},
		{"ccy_kwd_3dp", map[string]any{"kind": "currency_amount", "currencyAmount": map[string]any{"currency": "KWD", "amount": "120.345"}}, "currency:KWD:120345"},
		{"ccy_clf_4dp", map[string]any{"kind": "currency_amount", "currencyAmount": map[string]any{"currency": "CLF", "amount": "9.1234"}}, "currency:CLF:91234"},
		{"bps_exact", map[string]any{"kind": "bps", "bps": 675}, "bps:675"},
		{"date_exact", map[string]any{"kind": "date", "date": "2026-06-30"}, "date:2026-06-30"},
		{"int_exact", map[string]any{"kind": "integer", "integer": -42}, "int:-42"},
		{"bool_true", map[string]any{"kind": "boolean", "boolean": true}, "bool:true"},
		{"bool_false", map[string]any{"kind": "boolean", "boolean": false}, "bool:false"},
		{"str_benign_bearer", map[string]any{"kind": "string", "string": "Bearer bond certificate"}, "str:Bearer bond certificate"},
		{"str_benign_basic", map[string]any{"kind": "string", "string": "Basic checking account"}, "str:Basic checking account"},
	}
	for _, tc := range valueCases {
		t.Run(tc.name, func(t *testing.T) {
			id := "ev-val-" + strings.ReplaceAll(tc.name, "_", "-")
			m := validC11EvidenceMap(id)
			m["value"] = tc.val
			m["canonicalValue"] = tc.cv
			if issues := validateEvidenceRefPayload("evidence_ref", []string{id}, mustMarshalC11(t, m)); len(issues) != 0 {
				t.Fatalf("%s produced unexpected issues: %+v", tc.name, issues)
			}
		})
	}

	// 3. Valid qualityState x verificationStatus x extractionMethod combinations (including Case 3 unverified_extraction states).
	stateCases := []struct {
		name   string
		mutate func(m map[string]any)
	}{
		{
			name: "unverified_extraction_unverified_conf_10000",
			mutate: func(m map[string]any) {
				m["modelConfidenceBps"] = 10000
			},
		},
		{
			name: "unverified_extraction_rejected_with_human",
			mutate: func(m map[string]any) {
				m["verificationStatus"] = "rejected"
				m["verifiedAt"] = "2026-07-01T09:00:00Z"
				m["verifiedByEntityId"] = "entity-alex"
				m["verificationNote"] = "OCR misread digit 5 as 6."
			},
		},
		{
			name: "unverified_extraction_superseded",
			mutate: func(m map[string]any) {
				m["verificationStatus"] = "superseded"
				m["supersededByEvidenceId"] = "ev-winning-1"
			},
		},
		{
			name: "authoritative_feed_verified_without_human_fields",
			mutate: func(m map[string]any) {
				delete(m, "documentRefId")
				delete(m, "documentSha256")
				delete(m, "locator")
				m["dataSourceId"] = "src-vanguard"
				m["dataSourceDomain"] = "balances"
				m["sourceRecordId"] = "acct-123-bal-2026-06"
				m["extractionMethod"] = "authoritative_feed"
				m["qualityState"] = "authoritative_observed"
				m["verificationStatus"] = "verified"
			},
		},
		{
			name: "manual_entry_manual_attested_verified",
			mutate: func(m map[string]any) {
				delete(m, "documentRefId")
				delete(m, "documentSha256")
				delete(m, "locator")
				m["extractionMethod"] = "manual_entry"
				m["qualityState"] = "manual_attested"
				m["verificationStatus"] = "verified"
				m["verifiedAt"] = "2026-07-01T09:00:00Z"
				m["verifiedByEntityId"] = "entity-alex"
			},
		},
		{
			name: "derived_calculation_inferred_unverified",
			mutate: func(m map[string]any) {
				delete(m, "documentRefId")
				delete(m, "documentSha256")
				delete(m, "locator")
				m["extractionMethod"] = "derived_calculation"
				m["qualityState"] = "inferred"
				m["verificationStatus"] = "unverified"
			},
		},
		{
			name: "estimated_with_sorted_related_revisions",
			mutate: func(m map[string]any) {
				m["extractionMethod"] = "structured_parser"
				m["qualityState"] = "estimated"
				m["verificationStatus"] = "unverified"
				m["relatedRevisions"] = []map[string]any{
					{"targetRef": map[string]any{"domain": "document-ref", "keyParts": []string{"doc-1"}}, "revision": "1"},
					{"targetRef": map[string]any{"domain": "insurance-policy", "keyParts": []string{"term-20y"}}, "revision": "2"},
					{"targetRef": map[string]any{"domain": "insurance-policy", "keyParts": []string{"term-20y"}}, "revision": "10"},
				}
			},
		},
	}
	for _, tc := range stateCases {
		t.Run(tc.name, func(t *testing.T) {
			id := "ev-st-" + strings.ReplaceAll(tc.name, "_", "-")
			if len(id) > 64 {
				id = id[:64]
			}
			m := validC11EvidenceMap(id)
			tc.mutate(m)
			if issues := validateEvidenceRefPayload("evidence_ref", []string{id}, mustMarshalC11(t, m)); len(issues) != 0 {
				t.Fatalf("%s produced unexpected issues: %+v", tc.name, issues)
			}
		})
	}
}

func TestC11VerifyValidExtractionIntakeVariants(t *testing.T) {
	profiles := []string{
		"trust", "will", "property_deed", "insurance_policy",
		"brokerage_statement", "payroll_record", "tax_document", "loan_statement",
	}
	methods := []string{
		"structured_parser", "ocr_extraction", "llm_extraction", "hybrid_extraction", "manual_entry",
	}
	for i, prof := range profiles {
		id := "intake-prof-" + string(rune('a'+i))
		m := validC11IntakeMap(id)
		m["documentProfile"] = prof
		m["extractionMethod"] = methods[i%len(methods)]
		if i%2 == 0 {
			m["completeness"] = "complete"
			m["dataSourceId"] = "src-local-docs"
		}
		if issues := validateExtractionIntakePayload("extraction_intake", []string{id}, mustMarshalC11(t, m)); len(issues) != 0 {
			t.Fatalf("profile %q produced unexpected issues: %+v", prof, issues)
		}
	}
}

func TestC11VerifyRejectsTamperAndNegativeControls(t *testing.T) {
	type negCase struct {
		name        string
		mutate      func(m map[string]any)
		rawOverride string
		wantField   string
		secretToken string
	}

	evCases := []negCase{
		{
			name:      "unknown_raw_pdf_base64_field",
			mutate:    func(m map[string]any) { m["rawPdfBase64"] = "JVBERi0xLjQ=" },
			wantField: "rawPdfBase64",
		},
		{
			name:      "id_mismatch_with_key",
			mutate:    func(m map[string]any) { m["id"] = "ev-other-id" },
			wantField: "id",
		},
		{
			name:      "malformed_targetRef_unknown_kind",
			mutate:    func(m map[string]any) { m["targetRef"] = "bogus:123" },
			wantField: "targetRef",
		},
		{
			name:      "malformed_targetRef_raw_colon",
			mutate:    func(m map[string]any) { m["targetRef"] = "account:a:b" },
			wantField: "targetRef",
		},
		{
			name:      "malformed_targetRef_lowercase_hex",
			mutate:    func(m map[string]any) { m["targetRef"] = "tax:2026%2fentity-alex" },
			wantField: "targetRef",
		},
		{
			name:      "malformed_targetRef_escaped_unreserved",
			mutate:    func(m map[string]any) { m["targetRef"] = "account:%41bc" },
			wantField: "targetRef",
		},
		{
			name:      "malformed_targetRef_tax_year_out_of_range",
			mutate:    func(m map[string]any) { m["targetRef"] = "tax:1899" },
			wantField: "targetRef",
		},
		{
			name:      "malformed_targetRef_tax_extra_slash",
			mutate:    func(m map[string]any) { m["targetRef"] = "tax:2026%2Fa%2Fb" },
			wantField: "targetRef",
		},
		{
			name:      "malformed_fieldPath_root_only",
			mutate:    func(m map[string]any) { m["fieldPath"] = "/" },
			wantField: "fieldPath",
		},
		{
			name:      "malformed_fieldPath_empty_segment",
			mutate:    func(m map[string]any) { m["fieldPath"] = "/a//b" },
			wantField: "fieldPath",
		},
		{
			name:      "malformed_fieldPath_trailing_slash",
			mutate:    func(m map[string]any) { m["fieldPath"] = "/a/" },
			wantField: "fieldPath",
		},
		{
			name:      "malformed_fieldPath_bad_tilde_escape",
			mutate:    func(m map[string]any) { m["fieldPath"] = "/a~2b" },
			wantField: "fieldPath",
		},
		{
			name:      "1cent_usd_canonicalValue_tamper",
			mutate:    func(m map[string]any) { m["canonicalValue"] = "usd:150000001" },
			wantField: "canonicalValue",
		},
		{
			name: "1minor_unit_jpy_canonicalValue_tamper",
			mutate: func(m map[string]any) {
				m["value"] = map[string]any{"kind": "currency_amount", "currencyAmount": map[string]any{"currency": "JPY", "amount": "250000"}}
				m["canonicalValue"] = "currency:JPY:250001"
			},
			wantField: "canonicalValue",
		},
		{
			name: "jpy_excess_fractional_digits",
			mutate: func(m map[string]any) {
				m["value"] = map[string]any{"kind": "currency_amount", "currencyAmount": map[string]any{"currency": "JPY", "amount": "250000.5"}}
				m["canonicalValue"] = "currency:JPY:250000"
			},
			wantField: "value.currencyAmount",
		},
		{
			name: "1bps_canonicalValue_tamper",
			mutate: func(m map[string]any) {
				m["value"] = map[string]any{"kind": "bps", "bps": 675}
				m["canonicalValue"] = "bps:676"
			},
			wantField: "canonicalValue",
		},
		{
			name: "multi_field_evidence_value",
			mutate: func(m map[string]any) {
				m["value"] = map[string]any{
					"kind": "usd",
					"usd":  map[string]any{"currency": "USD", "amount": "1500000.00"},
					"bps":  100,
				}
			},
			wantField: "value.bps",
		},
		{
			name: "unverified_extraction_marked_verified_even_at_10000_bps",
			mutate: func(m map[string]any) {
				m["qualityState"] = "unverified_extraction"
				m["verificationStatus"] = "verified"
				m["modelConfidenceBps"] = 10000
				m["verifiedAt"] = "2026-07-01T09:00:00Z"
				m["verifiedByEntityId"] = "entity-alex"
			},
			wantField: "verificationStatus",
		},
		{
			name: "automated_extraction_verified_without_human",
			mutate: func(m map[string]any) {
				m["qualityState"] = "authoritative_observed"
				m["verificationStatus"] = "verified"
				m["dataSourceId"] = "src-ocr"
				m["dataSourceDomain"] = "statements"
			},
			wantField: "verifiedByEntityId",
		},
		{
			name: "authoritative_observed_unverified",
			mutate: func(m map[string]any) {
				m["qualityState"] = "authoritative_observed"
				m["verificationStatus"] = "unverified"
				m["dataSourceId"] = "src-vanguard"
				m["dataSourceDomain"] = "balances"
			},
			wantField: "verificationStatus",
		},
		{
			name: "manual_attested_missing_human_verifier",
			mutate: func(m map[string]any) {
				m["qualityState"] = "manual_attested"
				m["verificationStatus"] = "verified"
			},
			wantField: "verifiedByEntityId",
		},
		{
			name: "unpaired_verifiedAt_without_verifiedByEntityId",
			mutate: func(m map[string]any) {
				m["verifiedAt"] = "2026-07-01T09:00:00Z"
			},
			wantField: "verifiedByEntityId",
		},
		{
			name: "superseded_missing_supersededByEvidenceId",
			mutate: func(m map[string]any) {
				m["verificationStatus"] = "superseded"
			},
			wantField: "supersededByEvidenceId",
		},
		{
			name: "superseded_self_reference",
			mutate: func(m map[string]any) {
				m["verificationStatus"] = "superseded"
				m["supersededByEvidenceId"] = "ev-neg-1"
			},
			wantField: "supersededByEvidenceId",
		},
		{
			name: "supersededByEvidenceId_when_not_superseded",
			mutate: func(m map[string]any) {
				m["supersededByEvidenceId"] = "ev-other-1"
			},
			wantField: "supersededByEvidenceId",
		},
		{
			name:      "missing_required_locator_for_document_ocr",
			mutate:    func(m map[string]any) { delete(m, "locator") },
			wantField: "locator",
		},
		{
			name:      "locator_pageEnd_lt_pageStart",
			mutate:    func(m map[string]any) { m["locator"] = map[string]any{"pageStart": 5, "pageEnd": 4} },
			wantField: "locator.pageEnd",
		},
		{
			name:      "locator_characterSpan_inverted",
			mutate:    func(m map[string]any) { m["locator"] = map[string]any{"characterSpan": "50:10"} },
			wantField: "locator.characterSpan",
		},
		{
			name:      "documentSha256_uppercase_hex",
			mutate:    func(m map[string]any) { m["documentSha256"] = strings.ToUpper(testC11SHAA) },
			wantField: "documentSha256",
		},
		{
			name:      "evidenceDigest_short_hex",
			mutate:    func(m map[string]any) { m["evidenceDigest"] = "0123456789abcdef" },
			wantField: "evidenceDigest",
		},
		{
			name:      "authorityRank_zero",
			mutate:    func(m map[string]any) { m["authorityRank"] = 0 },
			wantField: "authorityRank",
		},
		{
			name:      "authorityRank_over_1000",
			mutate:    func(m map[string]any) { m["authorityRank"] = 1001 },
			wantField: "authorityRank",
		},
		{
			name:      "modelConfidenceBps_negative",
			mutate:    func(m map[string]any) { m["modelConfidenceBps"] = -1 },
			wantField: "modelConfidenceBps",
		},
		{
			name:      "modelConfidenceBps_over_10000",
			mutate:    func(m map[string]any) { m["modelConfidenceBps"] = 10001 },
			wantField: "modelConfidenceBps",
		},
		{
			name: "unsorted_relatedRevisions",
			mutate: func(m map[string]any) {
				m["relatedRevisions"] = []map[string]any{
					{"targetRef": map[string]any{"domain": "insurance-policy", "keyParts": []string{"z"}}, "revision": "1"},
					{"targetRef": map[string]any{"domain": "document-ref", "keyParts": []string{"a"}}, "revision": "1"},
				}
			},
			wantField: "relatedRevisions",
		},
		{
			name: "duplicate_relatedRevisions",
			mutate: func(m map[string]any) {
				m["relatedRevisions"] = []map[string]any{
					{"targetRef": map[string]any{"domain": "document-ref", "keyParts": []string{"a"}}, "revision": "1"},
					{"targetRef": map[string]any{"domain": "document-ref", "keyParts": []string{"a"}}, "revision": "1"},
				}
			},
			wantField: "relatedRevisions",
		},
		{
			name: "credential_url_in_notes_zero_echo",
			mutate: func(m map[string]any) {
				m["notes"] = "fetched from https://alice:SuperSecretPass99@bridge.example.test/api"
			},
			wantField:   "notes",
			secretToken: "SuperSecretPass99",
		},
		{
			name: "jwt_in_verificationNote_zero_echo",
			mutate: func(m map[string]any) {
				m["verificationNote"] = "eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiJ1c2VyMTIzIn0.SflKxwRJSMeKKF2QT4fwpMeJf36POk6yJV_adQssw5c"
			},
			wantField:   "verificationNote",
			secretToken: "SflKxwRJSMeKKF2QT4fwpMeJf36POk6yJV_adQssw5c",
		},
		{
			name:        "plaid_token_in_extractionAgent_zero_echo",
			mutate:      func(m map[string]any) { m["extractionAgent"] = "access-production-abcd1234secret" },
			wantField:   "extractionAgent",
			secretToken: "abcd1234secret",
		},
		{
			name: "stripe_live_key_in_string_value_zero_echo",
			mutate: func(m map[string]any) {
				tok := "sk_live_51SecretStripeTokenXYZ99"
				m["value"] = map[string]any{"kind": "string", "string": tok}
				m["canonicalValue"] = "str:" + tok
			},
			wantField:   "value.string",
			secretToken: "sk_live_51SecretStripeTokenXYZ99",
		},
		{
			name:        "duplicate_json_keys",
			rawOverride: `{"id":"ev-neg-1","id":"ev-neg-1"}`,
			wantField:   "payload",
		},
	}

	for _, tc := range evCases {
		t.Run("evidence_"+tc.name, func(t *testing.T) {
			var raw []byte
			if tc.rawOverride != "" {
				raw = []byte(tc.rawOverride)
			} else {
				m := validC11EvidenceMap("ev-neg-1")
				tc.mutate(m)
				raw = mustMarshalC11(t, m)
			}
			issues := validateEvidenceRefPayload("evidence_ref", []string{"ev-neg-1"}, raw)
			if len(issues) == 0 {
				t.Fatalf("%s: expected validation issues, got none", tc.name)
			}
			matched := false
			for _, iss := range issues {
				if iss.Field == tc.wantField {
					matched = true
				}
				if tc.secretToken != "" && strings.Contains(iss.Message, tc.secretToken) {
					t.Fatalf("%s: IntegrityIssue.Message echoed secret token %q: %q", tc.name, tc.secretToken, iss.Message)
				}
			}
			if !matched {
				t.Fatalf("%s: expected issue on field %q, got %+v", tc.name, tc.wantField, issues)
			}
		})
	}

	intakeCases := []negCase{
		{
			name:      "unknown_image_base64_field",
			mutate:    func(m map[string]any) { m["imageBase64"] = "iVBORw0KGgo=" },
			wantField: "imageBase64",
		},
		{
			name:      "invalid_documentProfile",
			mutate:    func(m map[string]any) { m["documentProfile"] = "unknown_doc" },
			wantField: "documentProfile",
		},
		{
			name:      "disallowed_authoritative_feed_method",
			mutate:    func(m map[string]any) { m["extractionMethod"] = "authoritative_feed" },
			wantField: "extractionMethod",
		},
		{
			name:      "invalid_completeness",
			mutate:    func(m map[string]any) { m["completeness"] = "draft" },
			wantField: "completeness",
		},
		{
			name:      "malformed_contentDigest",
			mutate:    func(m map[string]any) { m["contentDigest"] = "not-a-sha256" },
			wantField: "contentDigest",
		},
		{
			name:      "empty_extractedEvidenceIds",
			mutate:    func(m map[string]any) { m["extractedEvidenceIds"] = []string{} },
			wantField: "extractedEvidenceIds",
		},
		{
			name:      "duplicate_extractedEvidenceIds",
			mutate:    func(m map[string]any) { m["extractedEvidenceIds"] = []string{"ev-1", "ev-1"} },
			wantField: "extractedEvidenceIds[1]",
		},
		{
			name:      "invalid_unextractedFields_path",
			mutate:    func(m map[string]any) { m["unextractedFields"] = []string{"bad-pointer"} },
			wantField: "unextractedFields[0]",
		},
		{
			name:      "negative_conflictCount",
			mutate:    func(m map[string]any) { m["conflictCount"] = -1 },
			wantField: "conflictCount",
		},
		{
			name:        "bearer_token_in_warning_zero_echo",
			mutate:      func(m map[string]any) { m["warnings"] = []string{"Bearer tok_9876543210SecretAuth"} },
			wantField:   "warnings[0]",
			secretToken: "tok_9876543210SecretAuth",
		},
	}

	for _, tc := range intakeCases {
		t.Run("intake_"+tc.name, func(t *testing.T) {
			m := validC11IntakeMap("intake-neg-1")
			tc.mutate(m)
			issues := validateExtractionIntakePayload("extraction_intake", []string{"intake-neg-1"}, mustMarshalC11(t, m))
			if len(issues) == 0 {
				t.Fatalf("%s: expected validation issues, got none", tc.name)
			}
			matched := false
			for _, iss := range issues {
				if iss.Field == tc.wantField {
					matched = true
				}
				if tc.secretToken != "" && strings.Contains(iss.Message, tc.secretToken) {
					t.Fatalf("%s: IntegrityIssue.Message echoed secret token %q: %q", tc.name, tc.secretToken, iss.Message)
				}
			}
			if !matched {
				t.Fatalf("%s: expected issue on field %q, got %+v", tc.name, tc.wantField, issues)
			}
		})
	}
}

func TestC11VerifyReaderOrphanedRevisionsAndFutureSchema(t *testing.T) {
	ctx := t.Context()
	t1 := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)

	st := memory.New()
	defer st.Close()

	evPayload := string(mustMarshalC11(t, validC11EvidenceMap("ev-orphan-1")))
	inPayload := string(mustMarshalC11(t, validC11IntakeMap("intake-future-1")))

	// Write an orphaned evidencerefrev (latest active rev 1 with no current evidenceref row)
	// and a future schemaVersion=2 extractionintake pair.
	if err := st.Update(ctx, func(w household.Writer) error {
		envOrphan, err := json.Marshal(map[string]any{
			"schemaVersion": 1,
			"revision":      "1",
			"status":        EnvelopeStatusActive,
			"effectiveAt":   "2026-06-01",
			"recordedAt":    t1.Format(time.RFC3339),
			"payload":       json.RawMessage(evPayload),
		})
		if err != nil {
			return err
		}
		rowOrphan, err := json.Marshal(map[string]any{"revision": 1, "envelope_json": string(envOrphan)})
		if err != nil {
			return err
		}
		if err := w.Put(K("evidencerefrev", "ev-orphan-1", FormatRevisionKey(1)), rowOrphan); err != nil {
			return err
		}

		envFuture, err := json.Marshal(map[string]any{
			"schemaVersion": 2,
			"revision":      "1",
			"status":        EnvelopeStatusActive,
			"effectiveAt":   "2026-06-01",
			"recordedAt":    t1.Format(time.RFC3339),
			"payload":       json.RawMessage(inPayload),
		})
		if err != nil {
			return err
		}
		rowFuture, err := json.Marshal(map[string]any{"revision": 1, "envelope_json": string(envFuture)})
		if err != nil {
			return err
		}
		if err := w.Put(K("extractionintake", "intake-future-1"), rowFuture); err != nil {
			return err
		}
		return w.Put(K("extractionintakerev", "intake-future-1", FormatRevisionKey(1)), rowFuture)
	}); err != nil {
		t.Fatal(err)
	}

	var issues []IntegrityIssue
	if err := st.View(ctx, func(r household.Reader) error {
		var err error
		_, issues, err = VerifyReader(r, Version)
		return err
	}); err != nil {
		t.Fatal(err)
	}

	hasOrphan := false
	hasFutureCur := false
	hasFutureRev := false
	for _, iss := range issues {
		if iss.Collection == "evidence_ref_revision" && iss.Code == "orphan_reference" {
			hasOrphan = true
		}
		if iss.Collection == "extraction_intake" && strings.Contains(iss.Message, "unsupported schemaVersion 2") {
			hasFutureCur = true
		}
		if iss.Collection == "extraction_intake_revision" && strings.Contains(iss.Message, "unsupported schemaVersion 2") {
			hasFutureRev = true
		}
	}
	if !hasOrphan || !hasFutureCur || !hasFutureRev {
		t.Fatalf("missing expected VerifyReader issues (orphan=%v futureCur=%v futureRev=%v): %+v", hasOrphan, hasFutureCur, hasFutureRev, issues)
	}
}
