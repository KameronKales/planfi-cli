package storage

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/KameronKales/planfi-cli/household"
)

func testStandingAuthAllProhibited() []string {
	return append([]string(nil), standingAuthPermanentProhibitedActions...)
}

func testValidStandingAuthMap(id string) map[string]any {
	return map[string]any{
		"id":    id,
		"title": "Quarterly Autonomous Bookkeeping",
		"limits": map[string]any{
			"statement_ingestion": map[string]any{
				"single":     map[string]any{"currency": "USD", "amount": "15000.00"},
				"cumulative": map[string]any{"currency": "USD", "amount": "50000.00"},
			},
			"quote_update": map[string]any{
				"single":     map[string]any{"currency": "USD", "amount": "5000.00"},
				"cumulative": map[string]any{"currency": "USD", "amount": "10000.00"},
			},
			"transfer_pairing": map[string]any{
				"single":     map[string]any{"currency": "USD", "amount": "0.00"},
				"cumulative": map[string]any{"currency": "USD", "amount": "25.50"},
			},
			"immaterial_restatement": map[string]any{
				"single":     map[string]any{"currency": "USD", "amount": "50.00"},
				"cumulative": map[string]any{"currency": "USD", "amount": "75.00"},
			},
			"monthly_close":                 map[string]any{},
			"merchant_rule_application":     map[string]any{},
			"reconciliation_exception_sync": map[string]any{},
			"routine_proposal_commit":       map[string]any{},
		},
		"authorizedActors":  []string{"agent:bookkeeper", "agent:closer"},
		"permittedDomains":  []string{"bank", "brokerage"},
		"permittedAccounts": []string{"account:vanguard-1", "bank:checking-main"},
		"requiredEvidence": map[string]any{
			"requireSourceDocId":            true,
			"requireCompletenessCloseReady": true,
			"requireVerifiedEvidenceRefs":   false,
			"minAuthorityRank":              25,
			"requiredSourceDomains":         []string{"balances", "transactions"},
		},
		"cumulativePeriod":  "monthly",
		"effectiveFrom":     "2026-01-01",
		"expiresAt":         "2026-12-31",
		"prohibitedActions": testStandingAuthAllProhibited(),
		"approvedBy":        []string{"entity-alex", "entity-jordan"},
		"snapshotDigest":    "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
	}
}

func testValidStandingAuthUsageMap(id string) map[string]any {
	return map[string]any{
		"id":             id,
		"grantId":        "grant-bookkeeper-2026",
		"grantRevision":  "1",
		"periodKey":      "2026-03",
		"actorId":        "agent:bookkeeper",
		"operationClass": "statement_ingestion",
		"operationName":  "import-bank-statement",
		"idempotencyKey": "stmt-2026-03-checking-main",
		"absImpact":      map[string]any{"currency": "USD", "amount": "4215.67"},
		"evidenceDigest": "fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210",
		"targetRefs":     []string{"bank:checking-main"},
		"recordedAsOf":   "2026-03-15",
	}
}

func mustMarshalStandingAuth(t *testing.T, v any) []byte {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	return raw
}

func TestValidateStandingAuthorizationPayloadValidCases(t *testing.T) {
	t.Run("all_8_classes_and_optional_fields", func(t *testing.T) {
		m := testValidStandingAuthMap("Grant_2026.Q1:Main-1")
		if issues := validateStandingAuthorizationPayload("standing_authorization", []string{"Grant_2026.Q1:Main-1"}, mustMarshalStandingAuth(t, m)); len(issues) != 0 {
			t.Fatalf("unexpected issues: %+v", issues)
		}
	})

	t.Run("revoked_grant_with_extra_prohibited_action", func(t *testing.T) {
		m := testValidStandingAuthMap("grant-revoked-1")
		delete(m, "permittedDomains")
		delete(m, "permittedAccounts")
		delete(m, "snapshotDigest")
		m["limits"] = map[string]any{"monthly_close": map[string]any{}}
		m["requiredEvidence"] = map[string]any{}
		m["cumulativePeriod"] = "quarterly"
		m["expiresAt"] = "2026-01-01" // equal to effectiveFrom
		m["revokedAt"] = "2026-01-01T14:30:00Z"
		m["revokedBy"] = "entity-alex"
		m["revocationReason"] = "Rotated to narrower Q2 grant."
		prohibited := append(testStandingAuthAllProhibited(), "z_custom_household_ban")
		m["prohibitedActions"] = prohibited
		if issues := validateStandingAuthorizationPayload("standing_authorization", []string{"grant-revoked-1"}, mustMarshalStandingAuth(t, m)); len(issues) != 0 {
			t.Fatalf("unexpected issues: %+v", issues)
		}
	})

	t.Run("annual_cumulative_period", func(t *testing.T) {
		m := testValidStandingAuthMap("grant-annual-1")
		m["cumulativePeriod"] = "annual"
		if issues := validateStandingAuthorizationPayload("standing_authorization", []string{"grant-annual-1"}, mustMarshalStandingAuth(t, m)); len(issues) != 0 {
			t.Fatalf("unexpected issues: %+v", issues)
		}
	})
}

func TestValidateStandingAuthorizationPayloadNegativeCases(t *testing.T) {
	secretCanary := "sk_live_CanarySecret99887766"

	cases := []struct {
		name   string
		mutate func(m map[string]any) []byte
	}{
		{
			name: "id_mismatch",
			mutate: func(m map[string]any) []byte {
				m["id"] = "grant-other"
				return mustMarshalStandingAuth(t, m)
			},
		},
		{
			name: "unknown_field",
			mutate: func(m map[string]any) []byte {
				m["policyDSL"] = "allow *"
				return mustMarshalStandingAuth(t, m)
			},
		},
		{
			name: "duplicate_json_key",
			mutate: func(m map[string]any) []byte {
				raw := string(mustMarshalStandingAuth(t, m))
				return []byte(strings.Replace(raw, `"cumulativePeriod":"monthly"`, `"cumulativePeriod":"monthly","cumulativePeriod":"annual"`, 1))
			},
		},
		{
			name: "empty_limits",
			mutate: func(m map[string]any) []byte {
				m["limits"] = map[string]any{}
				return mustMarshalStandingAuth(t, m)
			},
		},
		{
			name: "unknown_class_in_limits",
			mutate: func(m map[string]any) []byte {
				m["limits"] = map[string]any{"sync_coverage": map[string]any{}}
				return mustMarshalStandingAuth(t, m)
			},
		},
		{
			name: "monetary_class_missing_cumulative",
			mutate: func(m map[string]any) []byte {
				m["limits"] = map[string]any{
					"statement_ingestion": map[string]any{
						"single": map[string]any{"currency": "USD", "amount": "100.00"},
					},
				}
				return mustMarshalStandingAuth(t, m)
			},
		},
		{
			name: "monetary_class_cumulative_lt_single",
			mutate: func(m map[string]any) []byte {
				m["limits"] = map[string]any{
					"immaterial_restatement": map[string]any{
						"single":     map[string]any{"currency": "USD", "amount": "50.01"},
						"cumulative": map[string]any{"currency": "USD", "amount": "50.00"},
					},
				}
				return mustMarshalStandingAuth(t, m)
			},
		},
		{
			name: "monetary_class_negative_single",
			mutate: func(m map[string]any) []byte {
				m["limits"] = map[string]any{
					"quote_update": map[string]any{
						"single":     map[string]any{"currency": "USD", "amount": "-1.00"},
						"cumulative": map[string]any{"currency": "USD", "amount": "10.00"},
					},
				}
				return mustMarshalStandingAuth(t, m)
			},
		},
		{
			name: "ungated_class_forbids_single",
			mutate: func(m map[string]any) []byte {
				m["limits"] = map[string]any{
					"monthly_close": map[string]any{
						"single": map[string]any{"currency": "USD", "amount": "0.00"},
					},
				}
				return mustMarshalStandingAuth(t, m)
			},
		},
		{
			name: "ungated_class_forbids_cumulative",
			mutate: func(m map[string]any) []byte {
				m["limits"] = map[string]any{
					"routine_proposal_commit": map[string]any{
						"cumulative": map[string]any{"currency": "USD", "amount": "0.00"},
					},
				}
				return mustMarshalStandingAuth(t, m)
			},
		},
		{
			name: "unsorted_authorized_actors",
			mutate: func(m map[string]any) []byte {
				m["authorizedActors"] = []string{"agent:closer", "agent:bookkeeper"}
				return mustMarshalStandingAuth(t, m)
			},
		},
		{
			name: "empty_authorized_actors",
			mutate: func(m map[string]any) []byte {
				m["authorizedActors"] = []string{}
				return mustMarshalStandingAuth(t, m)
			},
		},
		{
			name: "invalid_permitted_account_ref",
			mutate: func(m map[string]any) []byte {
				m["permittedAccounts"] = []string{"not-a-canonical-ref"}
				return mustMarshalStandingAuth(t, m)
			},
		},
		{
			name: "min_authority_rank_out_of_bounds",
			mutate: func(m map[string]any) []byte {
				m["requiredEvidence"] = map[string]any{"minAuthorityRank": 1001}
				return mustMarshalStandingAuth(t, m)
			},
		},
		{
			name: "min_authority_rank_float",
			mutate: func(m map[string]any) []byte {
				m["requiredEvidence"] = map[string]any{"minAuthorityRank": 10.5}
				return mustMarshalStandingAuth(t, m)
			},
		},
		{
			name: "invalid_required_source_domain",
			mutate: func(m map[string]any) []byte {
				m["requiredEvidence"] = map[string]any{"requiredSourceDomains": []string{"unknown_domain"}}
				return mustMarshalStandingAuth(t, m)
			},
		},
		{
			name: "invalid_cumulative_period",
			mutate: func(m map[string]any) []byte {
				m["cumulativePeriod"] = "weekly"
				return mustMarshalStandingAuth(t, m)
			},
		},
		{
			name: "expires_before_effective",
			mutate: func(m map[string]any) []byte {
				m["effectiveFrom"] = "2026-06-01"
				m["expiresAt"] = "2026-05-31"
				return mustMarshalStandingAuth(t, m)
			},
		},
		{
			name: "revoked_at_without_revoked_by",
			mutate: func(m map[string]any) []byte {
				m["revokedAt"] = "2026-06-01T12:00:00Z"
				return mustMarshalStandingAuth(t, m)
			},
		},
		{
			name: "revoked_by_without_revoked_at",
			mutate: func(m map[string]any) []byte {
				m["revokedBy"] = "entity-alex"
				return mustMarshalStandingAuth(t, m)
			},
		},
		{
			name: "revocation_reason_without_revoked_at",
			mutate: func(m map[string]any) []byte {
				m["revocationReason"] = "premature"
				return mustMarshalStandingAuth(t, m)
			},
		},
		{
			name: "revoked_at_non_utc_offset",
			mutate: func(m map[string]any) []byte {
				m["revokedAt"] = "2026-06-01T12:00:00-04:00"
				m["revokedBy"] = "entity-alex"
				return mustMarshalStandingAuth(t, m)
			},
		},
		{
			name: "missing_permanent_prohibited_probe",
			mutate: func(m map[string]any) []byte {
				m["prohibitedActions"] = testStandingAuthAllProhibited()[1:]
				return mustMarshalStandingAuth(t, m)
			},
		},
		{
			name: "empty_approved_by",
			mutate: func(m map[string]any) []byte {
				m["approvedBy"] = []string{}
				return mustMarshalStandingAuth(t, m)
			},
		},
		{
			name: "invalid_snapshot_digest",
			mutate: func(m map[string]any) []byte {
				m["snapshotDigest"] = "not-sha256"
				return mustMarshalStandingAuth(t, m)
			},
		},
		{
			name: "secret_in_title_no_echo",
			mutate: func(m map[string]any) []byte {
				m["title"] = "Grant with " + secretCanary
				return mustMarshalStandingAuth(t, m)
			},
		},
		{
			name: "secret_in_revocation_reason_no_echo",
			mutate: func(m map[string]any) []byte {
				m["revokedAt"] = "2026-06-01T12:00:00Z"
				m["revokedBy"] = "entity-alex"
				m["revocationReason"] = "Revoked due to " + secretCanary
				return mustMarshalStandingAuth(t, m)
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			raw := tc.mutate(testValidStandingAuthMap("grant-neg-1"))
			issues := validateStandingAuthorizationPayload("standing_authorization", []string{"grant-neg-1"}, raw)
			if len(issues) == 0 {
				t.Fatalf("expected validation failure for %s", tc.name)
			}
			for _, iss := range issues {
				if strings.Contains(iss.Message, secretCanary) {
					t.Fatalf("validation issue echoed secret material: %+v", iss)
				}
			}
		})
	}
}

func TestValidateStandingAuthUsagePayloadValidAndNegativeCases(t *testing.T) {
	for _, tc := range []struct {
		name      string
		periodKey string
		class     string
		impact    string
	}{
		{"monthly_monetary", "2026-03", "statement_ingestion", "4215.67"},
		{"quarterly_ungated", "2026-Q1", "monthly_close", "0.00"},
		{"annual_restatement", "2026", "immaterial_restatement", "49.99"},
	} {
		t.Run("valid_"+tc.name, func(t *testing.T) {
			id := "usage-" + tc.name
			m := testValidStandingAuthUsageMap(id)
			m["periodKey"] = tc.periodKey
			m["operationClass"] = tc.class
			m["absImpact"] = map[string]any{"currency": "USD", "amount": tc.impact}
			if issues := validateStandingAuthUsagePayload("standing_auth_usage", []string{id}, mustMarshalStandingAuth(t, m)); len(issues) != 0 {
				t.Fatalf("unexpected issues: %+v", issues)
			}
		})
	}

	secretCanary := "Bearer eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiJ1c2VyIn0.sig123456"
	negCases := []struct {
		name   string
		mutate func(m map[string]any) []byte
	}{
		{
			name: "id_mismatch",
			mutate: func(m map[string]any) []byte {
				m["id"] = "usage-other"
				return mustMarshalStandingAuth(t, m)
			},
		},
		{
			name: "non_canonical_grant_revision",
			mutate: func(m map[string]any) []byte {
				m["grantRevision"] = "01"
				return mustMarshalStandingAuth(t, m)
			},
		},
		{
			name: "integer_grant_revision",
			mutate: func(m map[string]any) []byte {
				m["grantRevision"] = 1
				return mustMarshalStandingAuth(t, m)
			},
		},
		{
			name: "invalid_period_key_month",
			mutate: func(m map[string]any) []byte {
				m["periodKey"] = "2026-13"
				return mustMarshalStandingAuth(t, m)
			},
		},
		{
			name: "invalid_period_key_quarter",
			mutate: func(m map[string]any) []byte {
				m["periodKey"] = "2026-Q5"
				return mustMarshalStandingAuth(t, m)
			},
		},
		{
			name: "period_key_mismatch_recorded_as_of",
			mutate: func(m map[string]any) []byte {
				m["recordedAsOf"] = "2026-03-15"
				m["periodKey"] = "2026-Q4"
				m["operationClass"] = "monthly_close"
				m["absImpact"] = map[string]any{"currency": "USD", "amount": "0.00"}
				return mustMarshalStandingAuth(t, m)
			},
		},
		{
			name: "unknown_operation_class",
			mutate: func(m map[string]any) []byte {
				m["operationClass"] = "sync_coverage"
				return mustMarshalStandingAuth(t, m)
			},
		},
		{
			name: "negative_abs_impact",
			mutate: func(m map[string]any) []byte {
				m["absImpact"] = map[string]any{"currency": "USD", "amount": "-0.01"}
				return mustMarshalStandingAuth(t, m)
			},
		},
		{
			name: "invalid_evidence_digest",
			mutate: func(m map[string]any) []byte {
				m["evidenceDigest"] = "ABCDEF"
				return mustMarshalStandingAuth(t, m)
			},
		},
		{
			name: "duplicate_target_refs",
			mutate: func(m map[string]any) []byte {
				m["targetRefs"] = []string{"bank:checking-main", "bank:checking-main"}
				return mustMarshalStandingAuth(t, m)
			},
		},
		{
			name: "unknown_field",
			mutate: func(m map[string]any) []byte {
				m["extra"] = true
				return mustMarshalStandingAuth(t, m)
			},
		},
		{
			name: "secret_in_idempotency_key_no_echo",
			mutate: func(m map[string]any) []byte {
				m["idempotencyKey"] = secretCanary
				return mustMarshalStandingAuth(t, m)
			},
		},
	}

	for _, tc := range negCases {
		t.Run("negative_"+tc.name, func(t *testing.T) {
			raw := tc.mutate(testValidStandingAuthUsageMap("usage-neg-1"))
			issues := validateStandingAuthUsagePayload("standing_auth_usage", []string{"usage-neg-1"}, raw)
			if len(issues) == 0 {
				t.Fatalf("expected validation failure for %s", tc.name)
			}
			for _, iss := range issues {
				if strings.Contains(iss.Message, secretCanary) {
					t.Fatalf("validation issue echoed secret material: %+v", iss)
				}
			}
		})
	}
}

func TestVerifyReaderStandingAuthOrphanAndFutureSchemaVersion(t *testing.T) {
	ctx := t.Context()
	src, mem := registerMemoryStore(t)

	grantPayload := mustMarshalStandingAuth(t, testValidStandingAuthMap("grant-orphan-1"))
	usagePayload := mustMarshalStandingAuth(t, testValidStandingAuthUsageMap("usage-future-1"))

	if err := mem.Update(ctx, func(w household.Writer) error {
		orphanEnv, err := EncodeEnvelope(VersionedEnvelope[json.RawMessage]{
			SchemaVersion: 1,
			Revision:      "1",
			Status:        EnvelopeStatusActive,
			EffectiveAt:   "2026-01-01",
			RecordedAt:    "2026-01-01T12:00:00Z",
			Payload:       json.RawMessage(grantPayload),
		})
		if err != nil {
			return err
		}
		rowOrphan, err := json.Marshal(map[string]any{
			"revision":      1,
			"envelope_json": string(orphanEnv),
		})
		if err != nil {
			return err
		}
		if err := w.Put(K("standingauthorizationrev", "grant-orphan-1", FormatRevisionKey(1)), rowOrphan); err != nil {
			return err
		}

		futureEnv, err := EncodeEnvelope(VersionedEnvelope[json.RawMessage]{
			SchemaVersion: 2,
			Revision:      "1",
			Status:        EnvelopeStatusActive,
			EffectiveAt:   "2026-03-15",
			RecordedAt:    "2026-03-15T12:00:00Z",
			Payload:       json.RawMessage(usagePayload),
		})
		if err != nil {
			return err
		}
		rowFuture, err := json.Marshal(map[string]any{
			"revision":      1,
			"envelope_json": string(futureEnv),
		})
		if err != nil {
			return err
		}
		if err := w.Put(K("standingauthusage", "usage-future-1"), rowFuture); err != nil {
			return err
		}
		return w.Put(K("standingauthusagerev", "usage-future-1", FormatRevisionKey(1)), rowFuture)
	}); err != nil {
		t.Fatal(err)
	}

	var issues []IntegrityIssue
	if err := mem.View(ctx, func(r household.Reader) error {
		var err error
		_, issues, err = VerifyReader(r, Version)
		return err
	}); err != nil {
		t.Fatal(err)
	}

	var sawOrphan, sawFutureCur, sawFutureRev bool
	for _, iss := range issues {
		if iss.Collection == "standing_authorization_revision" && iss.Code == "orphan_reference" {
			sawOrphan = true
		}
		if iss.Collection == "standing_auth_usage" && strings.Contains(iss.Message, "unsupported schemaVersion 2") {
			sawFutureCur = true
		}
		if iss.Collection == "standing_auth_usage_revision" && strings.Contains(iss.Message, "unsupported schemaVersion 2") {
			sawFutureRev = true
		}
	}
	if !sawOrphan || !sawFutureCur || !sawFutureRev {
		t.Fatalf("missing expected VerifyReader issues (orphan=%v, futureCur=%v, futureRev=%v): %+v",
			sawOrphan, sawFutureCur, sawFutureRev, issues)
	}
	dst, _ := registerMemoryStore(t)
	if err := Copy(ctx, src, dst); !errors.Is(err, ErrUnsupportedSchemaVersion) {
		t.Fatalf("copy error = %v, want ErrUnsupportedSchemaVersion", err)
	}
	result, err := VerifyStore(ctx, dst)
	if err != nil {
		t.Fatal(err)
	}
	for name, n := range result.Records {
		if n != 0 {
			t.Fatalf("failed copy left %d records in %s", n, name)
		}
	}
}

// Check one committed source through whole-store verification, copy and portable
// snapshot import. Both transfer failures must leave every destination row absent.
func checkStandingAuthTransfers(t *testing.T, src string, wantMessage, redacted string) {
	t.Helper()
	ctx := t.Context()
	checkError := func(t *testing.T, err error) {
		t.Helper()
		if wantMessage == "" {
			if err != nil {
				t.Fatal(err)
			}
			return
		}
		if err == nil || !strings.Contains(err.Error(), wantMessage) {
			t.Fatalf("error = %v, want %q", err, wantMessage)
		}
		if redacted != "" && strings.Contains(err.Error(), redacted) {
			t.Fatal("diagnostic exposed rejected input")
		}
	}
	if err := InspectRecords(ctx, src, func(r Reader, version int) error {
		_, issues, err := VerifyReader(r, version)
		if err != nil {
			return err
		}
		if redacted != "" && bytes.Contains(mustMarshalStandingAuth(t, issues), []byte(redacted)) {
			t.Fatal("serialized integrity issues exposed rejected input")
		}
		if len(issues) == 0 {
			checkError(t, nil)
		} else {
			checkError(t, formatIntegrityError(issues))
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	var snapshot bytes.Buffer
	if _, err := ExportSnapshot(ctx, src, &snapshot); err != nil {
		t.Fatal(err)
	}
	for _, method := range []string{"copy", "snapshot"} {
		t.Run(method, func(t *testing.T) {
			dst, _ := registerMemoryStore(t)
			var err error
			if method == "copy" {
				err = Copy(ctx, src, dst)
			} else {
				_, err = ImportSnapshot(ctx, dst, bytes.NewReader(snapshot.Bytes()))
			}
			checkError(t, err)
			verified, err := VerifyStore(ctx, dst)
			if err != nil {
				t.Fatal(err)
			}
			if wantMessage == "" {
				if verified.Records["standing_auth_usage"] != 1 {
					t.Fatal("missing restored receipt")
				}
			} else {
				for col, count := range verified.Records {
					if count != 0 {
						t.Fatalf("failed transfer left %d rows in %s", count, col)
					}
				}
			}
		})
	}
}

func TestStandingAuthUsageHistoryAndPeriod(t *testing.T) {
	const grantID = "grant-bookkeeper-2026"
	const usageID = "usage-receipt"
	for _, tc := range []struct {
		name, period, date, key, grantRevision, change, want string
	}{
		{"last_day_Q1", "quarterly", "2026-03-31", "2026-Q1", "1", "", ""},
		{"first_day_Q2", "quarterly", "2026-04-01", "2026-Q2", "1", "", ""},
		{"wrong_quarter", "quarterly", "2026-04-01", "2026-Q1", "1", "", "periodKey"},
		{"wrong_granularity", "annual", "2026-04-01", "2026-04", "1", "", "periodKey"},
		{"annual", "annual", "2026-04-01", "2026", "1", "", ""},
		{"wrong_month", "monthly", "2026-04-01", "2026-03", "1", "", "periodKey"},
		{"absent_revision", "monthly", "2026-04-01", "2026-04", "3", "", "missing active grant revision"},
		{"replacement", "monthly", "2026-04-01", "2026-04", "1", "replace", "active revision 1"},
		{"tombstone", "monthly", "2026-04-01", "2026-04", "1", "archive", "active revision 1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src, mem := registerMemoryStore(t)
			if err := mem.Update(t.Context(), func(w household.Writer) error {
				grant := testValidStandingAuthMap(grantID)
				grant["cumulativePeriod"] = tc.period
				write := func(collection, id, date string, rev int64, payload map[string]any) error {
					at, err := time.Parse(time.DateOnly, date)
					if err != nil {
						return err
					}
					return writeC1Dual(t, w, "v1/"+collection, "v1/"+collection+"rev", id, rev, date, at, string(mustMarshalStandingAuth(t, payload)))
				}
				if err := write("standingauthorization", grantID, "2026-01-01", 1, grant); err != nil {
					return err
				}
				usage := testValidStandingAuthUsageMap(usageID)
				usage["periodKey"], usage["recordedAsOf"], usage["grantRevision"] = tc.key, tc.date, tc.grantRevision
				if err := write("standingauthusage", usageID, tc.date, 1, usage); err != nil {
					return err
				}
				grant["title"] = "Updated bookkeeping grant"
				if err := write("standingauthorization", grantID, "2026-05-01", 2, grant); err != nil {
					return err
				}
				switch tc.change {
				case "replace":
					usage["absImpact"] = map[string]string{"currency": "USD", "amount": "0.01"}
					return write("standingauthusage", usageID, "2026-05-02", 2, usage)
				case "archive":
					return TombstoneDual(w, DualWriteRequest{
						CurrentCollection: "v1/standingauthusage", RevisionCollection: "v1/standingauthusagerev",
						EntityParts: []string{usageID}, SchemaVersion: 1, Revision: 2,
						EffectiveAt: "2026-05-02", RecordedAt: time.Date(2026, 5, 2, 0, 0, 0, 0, time.UTC),
					})
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			checkStandingAuthTransfers(t, src, tc.want, "")
		})
	}
}

func TestStandingAuthFixedZeroImpact(t *testing.T) {
	for _, class := range []string{"monthly_close", "merchant_rule_application", "reconciliation_exception_sync", "routine_proposal_commit"} {
		t.Run(class, func(t *testing.T) {
			usage := testValidStandingAuthUsageMap("receipt")
			usage["operationClass"] = class
			for _, amount := range []string{"0.00", "0.01"} {
				usage["absImpact"] = map[string]string{"currency": "USD", "amount": amount}
				issues := validateStandingAuthUsagePayload("standing_auth_usage", []string{"receipt"}, mustMarshalStandingAuth(t, usage))
				if amount == "0.00" && len(issues) != 0 || amount == "0.01" && (len(issues) != 1 || issues[0].Field != "absImpact") {
					t.Fatalf("amount %s: %+v", amount, issues)
				}
			}
		})
	}
}

func TestStandingAuthDiagnosticsRedactInput(t *testing.T) {
	const canary = "synthetic-private-input"
	for _, tc := range []struct{ name, collection, old, replacement, want string }{
		{"class_value", "standingauthusage", `"operationClass":"statement_ingestion"`, `"operationClass":"` + canary + `"`, "unknown operationClass"},
		{"limit_key", "standingauthorization", `"statement_ingestion":`, `"` + canary + `":`, "unknown operation class"},
		{"limit_entry_unknown_key", "standingauthorization", `"single":{`, `"` + canary + `":1,"single":{`, "unknown field"},
		{"unknown_key", "standingauthusage", `"recordedAsOf":`, `"` + canary + `":`, "unknown field"},
		{"nested_unknown_key", "standingauthorization", `"minAuthorityRank":`, `"` + canary + `":`, "unknown field"},
		{"duplicate_key", "standingauthusage", `"recordedAsOf":`, `"` + canary + `":1,"` + canary + `":2,"recordedAsOf":`, "unique keys"},
		{"duplicate_amount_key", "standingauthusage", `"amount":"4215.67"`, `"` + canary + `":1,"` + canary + `":2,"amount":"4215.67"`, "unique keys"},
		{"duplicate_approver", "standingauthorization", `["entity-alex","entity-jordan"]`, `["` + canary + `","` + canary + `"]`, "approvedBy"},
		{"invalid_date", "standingauthusage", `"2026-03-15"`, `"` + canary + `"`, "invalid recordedAsOf"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			payload := testValidStandingAuthUsageMap("record")
			if tc.collection == "standingauthorization" {
				payload = testValidStandingAuthMap("record")
			}
			raw := string(mustMarshalStandingAuth(t, payload))
			if !strings.Contains(raw, tc.old) {
				t.Fatal("fixture missing field")
			}
			raw = strings.Replace(raw, tc.old, tc.replacement, 1)
			src, mem := registerMemoryStore(t)
			if err := mem.Update(t.Context(), func(w household.Writer) error {
				row := stagingEnvelopeRow(t, 1, json.RawMessage(raw))
				if err := w.Put(K(tc.collection, "record"), row); err != nil {
					return err
				}
				return w.Put(K(tc.collection+"rev", "record", FormatRevisionKey(1)), row)
			}); err != nil {
				t.Fatal(err)
			}
			checkStandingAuthTransfers(t, src, tc.want, canary)
		})
	}
	t.Run("invalid_record_key", func(t *testing.T) {
		src, mem := registerMemoryStore(t)
		badKey := "bad " + canary
		if err := mem.Update(t.Context(), func(w household.Writer) error {
			row := stagingEnvelopeRow(t, 1, json.RawMessage(mustMarshalStandingAuth(t, testValidStandingAuthUsageMap("record"))))
			return w.Put(K("standingauthusage", badKey), row)
		}); err != nil {
			t.Fatal(err)
		}
		checkStandingAuthTransfers(t, src, "invalid standing authorization record key", canary)
	})
}
