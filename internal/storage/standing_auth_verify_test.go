package storage

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/household/memory"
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
		{"quarterly_ungated", "2026-Q4", "monthly_close", "0.00"},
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
	mem := memory.New()
	t.Cleanup(func() { _ = mem.Close() })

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
}
