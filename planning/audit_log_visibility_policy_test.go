package planning_test

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/internal/storage"
	"github.com/KameronKales/planfi-cli/planning"
)

func auditEntryKey(e planning.AuditLogEntry) string {
	return fmt.Sprintf("%s/%s#%s", e.TargetRef.Domain, strings.Join(e.TargetRef.KeyParts, "/"), e.Revision)
}

func auditEntryMap(entries []planning.AuditLogEntry) map[string]planning.AuditLogEntry {
	out := make(map[string]planning.AuditLogEntry, len(entries))
	for _, e := range entries {
		out[auditEntryKey(e)] = e
	}
	return out
}

func TestAuditLogVisibilityPolicyRequestExclusivityAndResultValidation(t *testing.T) {
	h, _, _ := openAuditLogTestHousehold(t, "memory")
	ctx := t.Context()

	t.Run("mutual_exclusivity_json", func(t *testing.T) {
		var req planning.AuditLogRequest
		raw := `{"viewScope":"cpa","visibilityPolicy":{"schemaVersion":1,"baseScope":"cpa"}}`
		err := json.Unmarshal([]byte(raw), &req)
		assertAuditInvalidPointer(t, err, "/visibilityPolicy")
	})

	t.Run("mutual_exclusivity_go_api", func(t *testing.T) {
		_, err := h.AuditLog(ctx, planning.AuditLogRequest{
			ViewScope: planning.ViewScopeCPA,
			VisibilityPolicy: &planning.VisibilityPolicy{
				SchemaVersion: planning.VisibilityPolicySchemaVersion,
				BaseScope:     planning.ViewScopeCPA,
			},
		})
		assertAuditInvalidPointer(t, err, "/visibilityPolicy")
	})

	t.Run("null_and_invalid_visibility_policy_json", func(t *testing.T) {
		cases := []struct {
			name    string
			payload string
			wantPtr string
		}{
			{
				name:    "null visibilityPolicy",
				payload: `{"visibilityPolicy":null}`,
				wantPtr: "/visibilityPolicy",
			},
			{
				name:    "wrong schemaVersion",
				payload: `{"visibilityPolicy":{"schemaVersion":2}}`,
				wantPtr: "/visibilityPolicy/schemaVersion",
			},
			{
				name:    "unknown field",
				payload: `{"visibilityPolicy":{"schemaVersion":1,"bogus":true}}`,
				wantPtr: "/visibilityPolicy/bogus",
			},
			{
				name:    "custom baseScope rejected",
				payload: `{"visibilityPolicy":{"schemaVersion":1,"baseScope":"custom"}}`,
				wantPtr: "/visibilityPolicy/baseScope",
			},
			{
				name:    "empty taxYears",
				payload: `{"visibilityPolicy":{"schemaVersion":1,"taxYears":[]}}`,
				wantPtr: "/visibilityPolicy/taxYears",
			},
			{
				name:    "inverted effectiveRange",
				payload: `{"visibilityPolicy":{"schemaVersion":1,"effectiveRange":{"from":"2026-12-31","until":"2026-01-01"}}}`,
				wantPtr: "/visibilityPolicy/effectiveRange",
			},
			{
				name:    "invalid allowAssetRefs",
				payload: `{"visibilityPolicy":{"schemaVersion":1,"allowAssetRefs":["bad:ref"]}}`,
				wantPtr: "/visibilityPolicy/allowAssetRefs/0",
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				var req planning.AuditLogRequest
				err := json.Unmarshal([]byte(tc.payload), &req)
				assertAuditInvalidPointer(t, err, tc.wantPtr)
			})
		}
	})

	t.Run("result_validate_custom_and_preset_scope_meta", func(t *testing.T) {
		validCustom := planning.AuditLogResult{
			Entries:        []planning.AuditLogEntry{},
			CoveredDomains: []string{"document-ref", "real-estate-property"},
			ScopeMeta: &planning.ScopeProjectionMeta{
				ViewScope:                   planning.ViewScopeCustom,
				PolicyDigest:                testDocSHA1,
				PolicyOmittedDomains:        []string{"asset-ref-subset", "evidence-ref"},
				AuthorizationBoundaryNotice: planning.ViewScopeAuthorizationBoundaryNotice,
			},
		}
		if err := validCustom.Validate(); err != nil {
			t.Fatalf("valid custom AuditLogResult rejected: %v", err)
		}
		raw, err := json.Marshal(validCustom)
		if err != nil {
			t.Fatalf("Marshal validCustom: %v", err)
		}
		var decoded planning.AuditLogResult
		if err := json.Unmarshal(raw, &decoded); err != nil {
			t.Fatalf("Unmarshal validCustom: %v", err)
		}
		if !reflect.DeepEqual(decoded, validCustom) {
			t.Fatalf("AuditLogResult round-trip mismatch:\ngot:  %+v\nwant: %+v", decoded, validCustom)
		}

		// Custom without 64-hex PolicyDigest must fail at /scopeMeta/policyDigest.
		badDigest := validCustom
		badDigest.ScopeMeta = &planning.ScopeProjectionMeta{
			ViewScope:                   planning.ViewScopeCustom,
			PolicyDigest:                "not-a-sha256",
			PolicyOmittedDomains:        []string{"evidence-ref"},
			AuthorizationBoundaryNotice: planning.ViewScopeAuthorizationBoundaryNotice,
		}
		assertAuditInvalidPointer(t, badDigest.Validate(), "/scopeMeta/policyDigest")

		// Preset ScopeMeta with PolicyDigest must fail at /scopeMeta/policyDigest.
		badPresetDigest := validCustom
		badPresetDigest.ScopeMeta = &planning.ScopeProjectionMeta{
			ViewScope:                   planning.ViewScopeCPA,
			PolicyDigest:                testDocSHA1,
			PolicyOmittedDomains:        planning.ScopePolicyOmittedDomains(planning.ViewScopeCPA),
			AuthorizationBoundaryNotice: planning.ViewScopeAuthorizationBoundaryNotice,
		}
		assertAuditInvalidPointer(t, badPresetDigest.Validate(), "/scopeMeta/policyDigest")

		// Preset result with nil ScopeMeta omits scopeMeta cleanly in JSON.
		noMeta := planning.AuditLogResult{
			Entries:        []planning.AuditLogEntry{},
			CoveredDomains: planning.AuditLogCoveredDomainsForScope(planning.ViewScopeCPA),
		}
		if err := noMeta.Validate(); err != nil {
			t.Fatalf("noMeta.Validate(): %v", err)
		}
		noMetaRaw, err := json.Marshal(noMeta)
		if err != nil {
			t.Fatalf("Marshal noMeta: %v", err)
		}
		if strings.Contains(string(noMetaRaw), "scopeMeta") {
			t.Fatalf("expected scopeMeta omitted when nil, got %s", noMetaRaw)
		}
	})
}

func TestAuditLogVisibilityPolicyPresetParityAllSixScopes(t *testing.T) {
	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			h, st, _ := openAuditLogTestHousehold(t, backend)
			seedWorkedCase3AuditHousehold(t, st)
			ctx := t.Context()

			for _, scope := range planning.AllViewScopes() {
				t.Run(string(scope), func(t *testing.T) {
					byScope, err := h.AuditLog(ctx, planning.AuditLogRequest{
						ViewScope: scope,
						Limit:     200,
					})
					if err != nil {
						t.Fatalf("AuditLog(viewScope=%s): %v", scope, err)
					}
					byPolicy, err := h.AuditLog(ctx, planning.AuditLogRequest{
						VisibilityPolicy: &planning.VisibilityPolicy{
							SchemaVersion: planning.VisibilityPolicySchemaVersion,
							BaseScope:     scope,
						},
						Limit: 200,
					})
					if err != nil {
						t.Fatalf("AuditLog(baseScope=%s): %v", scope, err)
					}
					if byScope.ScopeMeta != nil || byPolicy.ScopeMeta != nil {
						t.Fatalf("preset %s unexpectedly populated ScopeMeta: byScope=%+v byPolicy=%+v", scope, byScope.ScopeMeta, byPolicy.ScopeMeta)
					}
					rawScope, err := json.Marshal(byScope)
					if err != nil {
						t.Fatalf("Marshal(byScope): %v", err)
					}
					rawPolicy, err := json.Marshal(byPolicy)
					if err != nil {
						t.Fatalf("Marshal(byPolicy): %v", err)
					}
					if !bytes.Equal(rawScope, rawPolicy) {
						t.Fatalf("preset %s JSON mismatch between ViewScope and VisibilityPolicy{BaseScope}:\nscope:  %s\npolicy: %s", scope, rawScope, rawPolicy)
					}

					// Paginated cursor minted by ViewScope must be byte-identical to
					// VisibilityPolicy{BaseScope} and accepted interchangeably.
					pScope, err := h.AuditLog(ctx, planning.AuditLogRequest{ViewScope: scope, Limit: 2})
					if err != nil {
						t.Fatalf("page1(viewScope=%s): %v", scope, err)
					}
					pPolicy, err := h.AuditLog(ctx, planning.AuditLogRequest{
						VisibilityPolicy: &planning.VisibilityPolicy{
							SchemaVersion: planning.VisibilityPolicySchemaVersion,
							BaseScope:     scope,
						},
						Limit: 2,
					})
					if err != nil {
						t.Fatalf("page1(baseScope=%s): %v", scope, err)
					}
					if pScope.NextCursor != pPolicy.NextCursor {
						t.Fatalf("preset %s cursor mismatch: %q vs %q", scope, pScope.NextCursor, pPolicy.NextCursor)
					}
					if pScope.NextCursor != "" {
						p2, err := h.AuditLog(ctx, planning.AuditLogRequest{
							VisibilityPolicy: &planning.VisibilityPolicy{
								SchemaVersion: planning.VisibilityPolicySchemaVersion,
								BaseScope:     scope,
							},
							Limit: 2,
							After: pScope.NextCursor,
						})
						if err != nil {
							t.Fatalf("preset %s cross-use of ViewScope cursor with BaseScope policy failed: %v", scope, err)
						}
						if len(p2.Entries) == 0 {
							t.Fatalf("preset %s page2 expected entries", scope)
						}
					}
				})
			}
		})
	}
}

func TestAuditLogVisibilityPolicyEvidenceRefOptInAndTargetVisibility(t *testing.T) {
	ctx := t.Context()
	rawStore := memory.New()
	spy := &scanCountingStore{Store: rawStore}
	h, err := planning.WithStore(spy)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = h.Close() })

	seedWorkedCase3AuditHousehold(t, rawStore)

	// Seed additional records for richer evidence-ref target testing:
	// - second entity (bob), second property (cabin), second tax year (2025/2026)
	seedRawAuditRevision(t, rawStore, "v1/householdentityrev", []string{"bob"}, 1,
		storage.EnvelopeStatusActive, "2026-06-01", "2026-06-01T10:05:00Z",
		"alice", "", "",
		json.RawMessage(`{"id":"bob","kind":"person","displayName":"Bob Example"}`),
	)
	seedRawAuditRevision(t, rawStore, "v1/realestate_rev", []string{"cabin"}, 1,
		storage.EnvelopeStatusActive, "2026-06-01", "2026-06-01T10:06:00Z",
		"alice", "", "",
		json.RawMessage(`{"id":"cabin","name":"Lake Cabin","kind":"vacation","purchaseDate":"2022-01-01","purchasePrice":"300000.00"}`),
	)
	seedRawAuditRevision(t, rawStore, "v1/estateinstrumentrev", []string{"trust-bob"}, 1,
		storage.EnvelopeStatusActive, "2026-06-01", "2026-06-01T10:07:00Z",
		"alice", "", "",
		json.RawMessage(`{"id":"trust-bob","kind":"revocable_trust","subjectRefs":["entity:bob"],"appointments":[]}`),
	)
	seedRawAuditRevision(t, rawStore, "v1/estateinstrumentrev", []string{"trust-alice"}, 1,
		storage.EnvelopeStatusActive, "2026-06-01", "2026-06-01T10:08:00Z",
		"alice", "", "",
		json.RawMessage(`{"id":"trust-alice","kind":"revocable_trust","subjectRefs":["entity:alice"],"appointments":[]}`),
	)

	// Seed EvidenceRef rows spanning allowed/disallowed domains, asset refs,
	// mixed-sensitivity targets, tax years, bank/card, empty tombstone, and
	// canary URIs/PII that must NEVER leak into AuditLog output.
	const canaryURI = "file:///Users/alice/vault/CANARY_EVIDENCE_URI.pdf"
	const canaryNote = "CANARY_EVIDENCE_SECRET_NOTE"
	evidenceRows := []struct {
		id          string
		status      storage.EnvelopeStatus
		recordedAt  string
		sourceDocID string
		payload     string
	}{
		{"ev-prop-home", storage.EnvelopeStatusActive, "2026-06-06T10:00:00Z", "doc-deed", fmt.Sprintf(`{"id":"ev-prop-home","targetRef":"property:home","uri":%q,"notes":%q}`, canaryURI, canaryNote)},
		{"ev-prop-cabin", storage.EnvelopeStatusActive, "2026-06-06T10:01:00Z", "", fmt.Sprintf(`{"id":"ev-prop-cabin","targetRef":"property:cabin","uri":%q}`, canaryURI)},
		{"ev-pol-canary", storage.EnvelopeStatusActive, "2026-06-06T10:02:00Z", "doc-policy-dec", fmt.Sprintf(`{"id":"ev-pol-canary","targetRef":"policy:pol-canary","uri":%q}`, canaryURI)},
		{"ev-doc-deed", storage.EnvelopeStatusActive, "2026-06-06T10:03:00Z", "doc-deed", fmt.Sprintf(`{"id":"ev-doc-deed","targetRef":"doc:doc-deed","uri":%q}`, canaryURI)},
		{"ev-doc-med-poa", storage.EnvelopeStatusActive, "2026-06-06T10:04:00Z", "doc-med-poa", fmt.Sprintf(`{"id":"ev-doc-med-poa","targetRef":"doc:doc-med-poa","uri":%q}`, canaryURI)},
		{"ev-other-car", storage.EnvelopeStatusActive, "2026-06-06T10:05:00Z", "", fmt.Sprintf(`{"id":"ev-other-car","targetRef":"other:oa-car","uri":%q}`, canaryURI)},
		{"ev-other-biz", storage.EnvelopeStatusActive, "2026-06-06T10:06:00Z", "", fmt.Sprintf(`{"id":"ev-other-biz","targetRef":"other:oa-biz","uri":%q}`, canaryURI)},
		{"ev-inst-trust-alice", storage.EnvelopeStatusActive, "2026-06-06T10:07:00Z", "", fmt.Sprintf(`{"id":"ev-inst-trust-alice","targetRef":"instrument:trust-alice","uri":%q}`, canaryURI)},
		{"ev-inst-trust-bob", storage.EnvelopeStatusActive, "2026-06-06T10:08:00Z", "", fmt.Sprintf(`{"id":"ev-inst-trust-bob","targetRef":"instrument:trust-bob","uri":%q}`, canaryURI)},
		{"ev-inst-med-poa", storage.EnvelopeStatusActive, "2026-06-06T10:09:00Z", "", fmt.Sprintf(`{"id":"ev-inst-med-poa","targetRef":"instrument:med-poa-canary","uri":%q}`, canaryURI)},
		{"ev-tax-2026", storage.EnvelopeStatusActive, "2026-06-06T10:10:00Z", "", fmt.Sprintf(`{"id":"ev-tax-2026","targetRef":"tax:2026","uri":%q}`, canaryURI)},
		{"ev-tax-2025", storage.EnvelopeStatusActive, "2026-06-06T10:11:00Z", "", fmt.Sprintf(`{"id":"ev-tax-2025","targetRef":"tax:2025","uri":%q}`, canaryURI)},
		{"ev-tax-2026-alice", storage.EnvelopeStatusActive, "2026-06-06T10:12:00Z", "", fmt.Sprintf(`{"id":"ev-tax-2026-alice","targetRef":"tax:2026%%2Falice","uri":%q}`, canaryURI)},
		{"ev-tax-2026-bob", storage.EnvelopeStatusActive, "2026-06-06T10:13:00Z", "", fmt.Sprintf(`{"id":"ev-tax-2026-bob","targetRef":"tax:2026%%2Fbob","uri":%q}`, canaryURI)},
		{"ev-acct-visible", storage.EnvelopeStatusActive, "2026-06-06T10:14:00Z", "", fmt.Sprintf(`{"id":"ev-acct-visible","targetRef":"account:acct-1","uri":%q}`, canaryURI)},
		{"ev-acct-hidden", storage.EnvelopeStatusActive, "2026-06-06T10:15:00Z", "", fmt.Sprintf(`{"id":"ev-acct-hidden","targetRef":"account:acct-secret","uri":%q}`, canaryURI)},
		{"ev-bank-1", storage.EnvelopeStatusActive, "2026-06-06T10:16:00Z", "", fmt.Sprintf(`{"id":"ev-bank-1","targetRef":"bank:chk-1","uri":%q}`, canaryURI)},
		{"ev-own-home", storage.EnvelopeStatusActive, "2026-06-06T10:17:00Z", "", fmt.Sprintf(`{"id":"ev-own-home","targetRef":"ownership:property%%3Ahome","uri":%q}`, canaryURI)},
		{"ev-own-cabin", storage.EnvelopeStatusActive, "2026-06-06T10:18:00Z", "", fmt.Sprintf(`{"id":"ev-own-cabin","targetRef":"ownership:property%%3Acabin","uri":%q}`, canaryURI)},
		{"ev-bad-target", storage.EnvelopeStatusActive, "2026-06-06T10:19:00Z", "", `{"id":"ev-bad-target","targetRef":"unknown:xyz"}`},
		{"ev-empty-tomb", storage.EnvelopeStatusTombstoned, "2026-06-06T10:20:00Z", "", ""},
	}
	for _, r := range evidenceRows {
		var payload json.RawMessage
		if r.payload != "" {
			payload = json.RawMessage(r.payload)
		}
		seedRawAuditRevision(t, rawStore, planning.EvidenceRefRevisionCollection, []string{r.id}, 1,
			r.status, "2026-06-06", r.recordedAt,
			"alice", r.sourceDocID, "prop-ev-"+r.id,
			payload,
		)
	}

	// 1. Restricted custom policy WITHOUT evidence-ref in allowDomains:
	//    evidence-ref stays denied by default with 0 scans of v1/evidencerefrev.
	noEvRes, err := h.AuditLog(ctx, planning.AuditLogRequest{
		VisibilityPolicy: &planning.VisibilityPolicy{
			SchemaVersion: planning.VisibilityPolicySchemaVersion,
			BaseScope:     planning.ViewScopeCPA,
			DenyDomains:   []string{"hsa-receipt"},
		},
		Limit: 200,
	})
	if err != nil {
		t.Fatalf("AuditLog(cpa without evidence-ref): %v", err)
	}
	if spy.count(planning.EvidenceRefRevisionCollection) != 0 {
		t.Fatalf("expected 0 scans of %s when evidence-ref denied, got %d", planning.EvidenceRefRevisionCollection, spy.count(planning.EvidenceRefRevisionCollection))
	}
	if slices.Contains(noEvRes.CoveredDomains, "evidence-ref") {
		t.Fatalf("coveredDomains unexpectedly contains evidence-ref: %v", noEvRes.CoveredDomains)
	}
	if noEvRes.ScopeMeta == nil || !slices.Contains(noEvRes.ScopeMeta.PolicyOmittedDomains, "evidence-ref") {
		t.Fatalf("expected evidence-ref in ScopeMeta.PolicyOmittedDomains, got %+v", noEvRes.ScopeMeta)
	}

	// 2. Explicit opt-in: CPA + allowDomains:["evidence-ref"] + allowAssetRefs + taxYears:[2026]
	//    Emits ONLY entries targeting visible refs, strips URIs/notes, and validates cleanly.
	cpaEvPolicy := &planning.VisibilityPolicy{
		SchemaVersion: planning.VisibilityPolicySchemaVersion,
		BaseScope:     planning.ViewScopeCPA,
		AllowDomains:  []string{"evidence-ref"},
		AllowAssetRefs: []planning.AssetRef{
			"entity:alice",
			"property:home",
			"account:acct-1",
		},
		TaxYears: []int{2026},
	}
	cpaEvRes, err := h.AuditLog(ctx, planning.AuditLogRequest{
		VisibilityPolicy: cpaEvPolicy,
		Limit:            200,
	})
	if err != nil {
		t.Fatalf("AuditLog(cpa with evidence-ref opt-in): %v", err)
	}
	if err := cpaEvRes.Validate(); err != nil {
		t.Fatalf("cpaEvRes.Validate(): %v", err)
	}
	if !slices.Contains(cpaEvRes.CoveredDomains, "evidence-ref") {
		t.Fatalf("coveredDomains missing evidence-ref: %v", cpaEvRes.CoveredDomains)
	}
	if cpaEvRes.ScopeMeta == nil || cpaEvRes.ScopeMeta.ViewScope != planning.ViewScopeCustom || slices.Contains(cpaEvRes.ScopeMeta.PolicyOmittedDomains, "evidence-ref") {
		t.Fatalf("unexpected ScopeMeta for evidence-ref opt-in: %+v", cpaEvRes.ScopeMeta)
	}

	cpaEvMap := auditEntryMap(cpaEvRes.Entries)
	for _, mustHave := range []string{
		"evidence-ref/ev-prop-home#1",
		"evidence-ref/ev-doc-deed#1",
		"evidence-ref/ev-inst-trust-alice#1",
		"evidence-ref/ev-tax-2026#1",
		"evidence-ref/ev-tax-2026-alice#1",
		"evidence-ref/ev-acct-visible#1",
	} {
		if _, ok := cpaEvMap[mustHave]; !ok {
			t.Errorf("cpa+evidence-ref missing expected entry %q", mustHave)
		}
	}
	for _, mustOmit := range []string{
		"evidence-ref/ev-prop-cabin#1",
		"evidence-ref/ev-pol-canary#1",
		"evidence-ref/ev-doc-med-poa#1",
		"evidence-ref/ev-other-car#1",
		"evidence-ref/ev-other-biz#1",
		"evidence-ref/ev-inst-trust-bob#1",
		"evidence-ref/ev-inst-med-poa#1",
		"evidence-ref/ev-tax-2025#1",
		"evidence-ref/ev-tax-2026-bob#1",
		"evidence-ref/ev-acct-hidden#1",
		"evidence-ref/ev-bank-1#1",
		"evidence-ref/ev-own-home#1", // ownership-edge denied under CPA
		"evidence-ref/ev-own-cabin#1",
		"evidence-ref/ev-bad-target#1",
		"evidence-ref/ev-empty-tomb#1",
	} {
		if _, ok := cpaEvMap[mustOmit]; ok {
			t.Errorf("cpa+evidence-ref leaked excluded entry %q", mustOmit)
		}
	}
	// Verify raw URI and notes never leak into AuditLog JSON (both without and with document_uri).
	for _, allowDocURI := range []bool{false, true} {
		pol := *cpaEvPolicy
		if allowDocURI {
			pol.AllowFieldGroups = []planning.VisibilityFieldGroup{planning.VisibilityFieldDocumentURI}
		}
		res, err := h.AuditLog(ctx, planning.AuditLogRequest{VisibilityPolicy: &pol, Limit: 200})
		if err != nil {
			t.Fatalf("AuditLog(allowDocURI=%v): %v", allowDocURI, err)
		}
		raw, _ := json.Marshal(res)
		for _, forbidden := range []string{canaryURI, canaryNote} {
			if strings.Contains(string(raw), forbidden) {
				t.Fatalf("evidence-ref AuditLog (allowDocURI=%v) leaked %q", allowDocURI, forbidden)
			}
		}
	}

	// 3. Insurance broker + allowDomains:["evidence-ref"] sees policy:pol-canary
	//    and insurable other:oa-car, while omitting non-insurable other:oa-biz and doc-deed.
	brokerEvRes, err := h.AuditLog(ctx, planning.AuditLogRequest{
		VisibilityPolicy: &planning.VisibilityPolicy{
			SchemaVersion: planning.VisibilityPolicySchemaVersion,
			BaseScope:     planning.ViewScopeInsuranceBroker,
			AllowDomains:  []string{"evidence-ref"},
		},
		Limit: 200,
	})
	if err != nil {
		t.Fatalf("AuditLog(insurance_broker + evidence-ref): %v", err)
	}
	brokerEvMap := auditEntryMap(brokerEvRes.Entries)
	for _, mustHave := range []string{
		"evidence-ref/ev-prop-home#1",
		"evidence-ref/ev-pol-canary#1",
		"evidence-ref/ev-other-car#1",
	} {
		if _, ok := brokerEvMap[mustHave]; !ok {
			t.Errorf("insurance_broker+evidence-ref missing %q", mustHave)
		}
	}
	for _, mustOmit := range []string{
		"evidence-ref/ev-other-biz#1",
		"evidence-ref/ev-doc-deed#1",
		"evidence-ref/ev-doc-med-poa#1",
		"evidence-ref/ev-tax-2026#1",
		"evidence-ref/ev-acct-visible#1",
		"evidence-ref/ev-own-home#1",
	} {
		if _, ok := brokerEvMap[mustOmit]; ok {
			t.Errorf("insurance_broker+evidence-ref leaked %q", mustOmit)
		}
	}

	// 4. Estate attorney + allowDomains:["evidence-ref"] + allowAssetRefs:["property:home"]
	//    sees ownership:property%3Ahome and omits ownership:property%3Acabin.
	estEvRes, err := h.AuditLog(ctx, planning.AuditLogRequest{
		VisibilityPolicy: &planning.VisibilityPolicy{
			SchemaVersion:  planning.VisibilityPolicySchemaVersion,
			BaseScope:      planning.ViewScopeEstateAttorney,
			AllowDomains:   []string{"evidence-ref"},
			AllowAssetRefs: []planning.AssetRef{"property:home"},
		},
		Limit: 200,
	})
	if err != nil {
		t.Fatalf("AuditLog(estate_attorney + evidence-ref): %v", err)
	}
	estEvMap := auditEntryMap(estEvRes.Entries)
	if _, ok := estEvMap["evidence-ref/ev-own-home#1"]; !ok {
		t.Errorf("estate_attorney+evidence-ref missing ownership:property:home")
	}
	if _, ok := estEvMap["evidence-ref/ev-own-cabin#1"]; ok {
		t.Errorf("estate_attorney+evidence-ref leaked ownership:property:cabin")
	}
}

func TestAuditLogVisibilityPolicyEffectiveRangeTaxYearsAssetRefsAndProposalID(t *testing.T) {
	ctx := t.Context()
	h, st, _ := openAuditLogTestHousehold(t, "memory")

	// Seed records across timestamps, tax years, asset-mapped domains, and proposal IDs.
	seedRawAuditRevision(t, st, "v1/householdentityrev", []string{"alice"}, 1,
		storage.EnvelopeStatusActive, "2026-06-01", "2026-06-01T00:00:00Z",
		"alice", "", "prop-alice-1",
		json.RawMessage(`{"id":"alice","kind":"person","displayName":"Alice"}`),
	)
	seedRawAuditRevision(t, st, "v1/householdentityrev", []string{"bob"}, 1,
		storage.EnvelopeStatusActive, "2026-06-01", "2026-06-01T12:00:00Z",
		"alice", "", "prop-bob-1",
		json.RawMessage(`{"id":"bob","kind":"person","displayName":"Bob"}`),
	)
	seedRawAuditRevision(t, st, "v1/realestate_rev", []string{"home"}, 1,
		storage.EnvelopeStatusActive, "2026-06-02", "2026-06-02T10:00:00Z",
		"alice", "doc-deed-home", "prop-home-1",
		json.RawMessage(`{"id":"home","name":"Home","kind":"primary_residence","purchaseDate":"2020-05-01","purchasePrice":"500000.00"}`),
	)
	seedRawAuditRevision(t, st, "v1/realestate_rev", []string{"cabin"}, 1,
		storage.EnvelopeStatusActive, "2026-06-02", "2026-06-02T11:00:00Z",
		"alice", "", "prop-cabin-1",
		json.RawMessage(`{"id":"cabin","name":"Cabin","kind":"vacation","purchaseDate":"2022-05-01","purchasePrice":"300000.00"}`),
	)
	seedRawAuditRevision(t, st, "v1/insurancepolicyrev", []string{"pol-home"}, 1,
		storage.EnvelopeStatusActive, "2026-06-03", "2026-06-03T10:00:00Z",
		"alice", "", "prop-pol-1",
		json.RawMessage(`{"id":"pol-home","kind":"homeowners"}`),
	)
	seedRawAuditRevision(t, st, "v1/insurancepolicyrev", []string{"pol-secret"}, 1,
		storage.EnvelopeStatusActive, "2026-06-03", "2026-06-03T11:00:00Z",
		"alice", "", "prop-pol-2",
		json.RawMessage(`{"id":"pol-secret","kind":"term_life"}`),
	)
	seedRawAuditRevision(t, st, "v1/equitygrant_rev", []string{"grant-1"}, 1,
		storage.EnvelopeStatusActive, "2026-06-03", "2026-06-03T12:00:00Z",
		"alice", "", "prop-grant-1",
		json.RawMessage(`{"id":"grant-1","symbol":"ACME"}`),
	)
	seedRawAuditRevision(t, st, "v1/equitygrant_rev", []string{"grant-2"}, 1,
		storage.EnvelopeStatusActive, "2026-06-03", "2026-06-03T13:00:00Z",
		"alice", "", "prop-grant-2",
		json.RawMessage(`{"id":"grant-2","symbol":"BETA"}`),
	)
	seedRawAuditRevision(t, st, "v1/otherassetrev", []string{"oa-biz"}, 1,
		storage.EnvelopeStatusActive, "2026-06-03", "2026-06-03T14:00:00Z",
		"alice", "", "prop-oa-1",
		json.RawMessage(`{"id":"oa-biz","kind":"private_business","name":"Biz"}`),
	)
	seedRawAuditRevision(t, st, "v1/otherassetrev", []string{"oa-boat"}, 1,
		storage.EnvelopeStatusActive, "2026-06-03", "2026-06-03T15:00:00Z",
		"alice", "", "prop-oa-2",
		json.RawMessage(`{"id":"oa-boat","kind":"boat","name":"Boat"}`),
	)
	seedRawAuditRevision(t, st, "v1/ownershipedgerev", []string{"property:home"}, 1,
		storage.EnvelopeStatusActive, "2026-06-03", "2026-06-03T16:00:00Z",
		"alice", "", "prop-edge-1",
		json.RawMessage(`{"assetRef":"property:home"}`),
	)
	seedRawAuditRevision(t, st, "v1/ownershipedgerev", []string{"property:cabin"}, 1,
		storage.EnvelopeStatusActive, "2026-06-03", "2026-06-03T17:00:00Z",
		"alice", "", "prop-edge-2",
		json.RawMessage(`{"assetRef":"property:cabin"}`),
	)

	// Documents: linked to home, directly allowed unlinked, explicitly denied even though linked to home,
	// tax-year 2026 vs 2025 vs missing taxYear on W-2, evergreen deed with taxYear 0.
	seedRawAuditRevision(t, st, "v1/documentrefrev", []string{"doc-deed-home"}, 1,
		storage.EnvelopeStatusActive, "2026-06-04", "2026-06-04T09:00:00Z",
		"alice", "", "",
		json.RawMessage(fmt.Sprintf(`{"id":"doc-deed-home","kind":"deed","title":"Deed","uri":"file:///a.pdf","sha256":%q,"effectiveDate":"2026-06-04","linkedRefs":["property:home"]}`, testDocSHA1)),
	)
	seedRawAuditRevision(t, st, "v1/documentrefrev", []string{"doc-explicit"}, 1,
		storage.EnvelopeStatusActive, "2026-06-04", "2026-06-04T09:30:00Z",
		"alice", "", "",
		json.RawMessage(fmt.Sprintf(`{"id":"doc-explicit","kind":"trust","title":"Trust","uri":"file:///b.pdf","sha256":%q,"effectiveDate":"2026-06-04","linkedRefs":[]}`, testDocSHA1)),
	)
	seedRawAuditRevision(t, st, "v1/documentrefrev", []string{"doc-denied-linked"}, 1,
		storage.EnvelopeStatusActive, "2026-06-04", "2026-06-04T09:45:00Z",
		"alice", "", "",
		json.RawMessage(fmt.Sprintf(`{"id":"doc-denied-linked","kind":"deed","title":"Denied Deed","uri":"file:///c.pdf","sha256":%q,"effectiveDate":"2026-06-04","linkedRefs":["property:home"]}`, testDocSHA1)),
	)
	seedRawAuditRevision(t, st, "v1/documentrefrev", []string{"doc-unlinked"}, 1,
		storage.EnvelopeStatusActive, "2026-06-04", "2026-06-04T10:00:00Z",
		"alice", "", "",
		json.RawMessage(fmt.Sprintf(`{"id":"doc-unlinked","kind":"deed","title":"Unlinked","uri":"file:///d.pdf","sha256":%q,"effectiveDate":"2026-06-04","linkedRefs":[]}`, testDocSHA1)),
	)
	seedRawAuditRevision(t, st, "v1/documentrefrev", []string{"doc-1040-2026"}, 1,
		storage.EnvelopeStatusActive, "2026-06-04", "2026-06-04T10:30:00Z",
		"alice", "", "",
		json.RawMessage(fmt.Sprintf(`{"id":"doc-1040-2026","kind":"1040","taxYear":2026,"title":"2026 1040","uri":"file:///e.pdf","sha256":%q,"effectiveDate":"2026-06-04","linkedRefs":["entity:alice"]}`, testDocSHA1)),
	)
	seedRawAuditRevision(t, st, "v1/documentrefrev", []string{"doc-1040-2025"}, 1,
		storage.EnvelopeStatusActive, "2026-06-04", "2026-06-04T10:45:00Z",
		"alice", "", "",
		json.RawMessage(fmt.Sprintf(`{"id":"doc-1040-2025","kind":"1040","taxYear":2025,"title":"2025 1040","uri":"file:///f.pdf","sha256":%q,"effectiveDate":"2026-06-04","linkedRefs":["entity:alice"]}`, testDocSHA1)),
	)
	seedRawAuditRevision(t, st, "v1/documentrefrev", []string{"doc-w2-noyear"}, 1,
		storage.EnvelopeStatusActive, "2026-06-04", "2026-06-04T10:50:00Z",
		"alice", "", "",
		json.RawMessage(fmt.Sprintf(`{"id":"doc-w2-noyear","kind":"w2","title":"W-2 No Year","uri":"file:///g.pdf","sha256":%q,"effectiveDate":"2026-06-04","linkedRefs":["entity:alice"]}`, testDocSHA1)),
	)

	// Tax-scoped records across 2025 and 2026.
	seedRawAuditRevision(t, st, "v1/taxyearpositionrev", []string{"2026"}, 1,
		storage.EnvelopeStatusActive, "2026-06-04", "2026-06-04T11:00:00Z",
		"alice", "doc-1040-2026", "prop-tax-2026",
		json.RawMessage(`{"taxYear":2026,"filingStatus":"married_joint"}`),
	)
	seedRawAuditRevision(t, st, "v1/taxyearpositionrev", []string{"2025"}, 1,
		storage.EnvelopeStatusActive, "2025-06-04", "2026-06-04T11:05:00Z",
		"alice", "doc-1040-2025", "prop-tax-2025",
		json.RawMessage(`{"taxYear":2025,"filingStatus":"married_joint"}`),
	)
	seedRawAuditRevision(t, st, "v1/privatebusinessk1rev", []string{"k1-2026"}, 1,
		storage.EnvelopeStatusActive, "2026-06-04", "2026-06-04T11:10:00Z",
		"alice", "", "",
		json.RawMessage(`{"id":"k1-2026","assetId":"oa-biz","taxYear":2026}`),
	)
	seedRawAuditRevision(t, st, "v1/privatebusinessk1rev", []string{"k1-2025"}, 1,
		storage.EnvelopeStatusActive, "2025-06-04", "2026-06-04T11:15:00Z",
		"alice", "", "",
		json.RawMessage(`{"id":"k1-2025","assetId":"oa-biz","taxYear":2025}`),
	)
	seedRawAuditRevision(t, st, "v1/hsareceipt_rev", []string{"hsa-2026"}, 1,
		storage.EnvelopeStatusActive, "2026-03-10", "2026-06-04T11:20:00Z",
		"alice", "", "",
		json.RawMessage(`{"id":"hsa-2026","hsaAccountId":"hsa-1","serviceDate":"2026-03-10","amount":"412.75"}`),
	)
	seedRawAuditRevision(t, st, "v1/hsareceipt_rev", []string{"hsa-2025"}, 1,
		storage.EnvelopeStatusActive, "2025-11-01", "2026-06-04T11:25:00Z",
		"alice", "", "",
		json.RawMessage(`{"id":"hsa-2025","hsaAccountId":"hsa-1","serviceDate":"2025-11-01","amount":"200.00"}`),
	)
	// Later entry for effectiveRange boundary check.
	seedRawAuditRevision(t, st, "v1/householdentityrev", []string{"alice"}, 2,
		storage.EnvelopeStatusActive, "2026-06-10", "2026-06-10T00:00:00Z",
		"alice", "doc-1040-2025", "prop-alice-2",
		json.RawMessage(`{"id":"alice","kind":"person","displayName":"Alice Updated"}`),
	)

	// 1. allowAssetRefs + denyAssetRefs (deny strictly overrides allow + doc:<id> override).
	assetPolicy := &planning.VisibilityPolicy{
		SchemaVersion: planning.VisibilityPolicySchemaVersion,
		BaseScope:     planning.ViewScopeFull,
		AllowAssetRefs: []planning.AssetRef{
			"entity:alice",
			"property:home",
			"policy:pol-home",
			"grant:grant-1",
			"other:oa-biz",
			"doc:doc-explicit",
		},
		DenyAssetRefs: []planning.AssetRef{
			"doc:doc-denied-linked",
			"property:SECRET_VACATION_HOME",
		},
	}
	assetRes, err := h.AuditLog(ctx, planning.AuditLogRequest{VisibilityPolicy: assetPolicy, Limit: 200})
	if err != nil {
		t.Fatalf("AuditLog(assetPolicy): %v", err)
	}
	if assetRes.ScopeMeta == nil || assetRes.ScopeMeta.ViewScope != planning.ViewScopeCustom {
		t.Fatalf("expected custom ScopeMeta, got %+v", assetRes.ScopeMeta)
	}
	if !slices.Contains(assetRes.ScopeMeta.PolicyOmittedDomains, "asset-ref-subset") {
		t.Fatalf("PolicyOmittedDomains missing asset-ref-subset: %v", assetRes.ScopeMeta.PolicyOmittedDomains)
	}
	if strings.Contains(strings.Join(assetRes.ScopeMeta.PolicyOmittedDomains, ","), "SECRET_VACATION_HOME") {
		t.Fatalf("PolicyOmittedDomains leaked denyAssetRefs ID: %v", assetRes.ScopeMeta.PolicyOmittedDomains)
	}
	assetMap := auditEntryMap(assetRes.Entries)
	for _, mustHave := range []string{
		"household-entity/alice#1",
		"household-entity/alice#2",
		"real-estate-property/home#1",
		"insurance-policy/pol-home#1",
		"equity-grant/grant-1#1",
		"other-asset/oa-biz#1",
		"ownership-edge/property:home#1",
		"document-ref/doc-deed-home#1", // linked to property:home
		"document-ref/doc-explicit#1",  // explicitly allowed doc:doc-explicit
		"document-ref/doc-1040-2026#1", // linked to entity:alice
	} {
		if _, ok := assetMap[mustHave]; !ok {
			t.Errorf("assetPolicy missing %q", mustHave)
		}
	}
	for _, mustOmit := range []string{
		"household-entity/bob#1",
		"real-estate-property/cabin#1",
		"insurance-policy/pol-secret#1",
		"equity-grant/grant-2#1",
		"other-asset/oa-boat#1",
		"ownership-edge/property:cabin#1",
		"document-ref/doc-denied-linked#1", // denied doc overrides linkedRefs
		"document-ref/doc-unlinked#1",      // unlinked doc fails closed
	} {
		if _, ok := assetMap[mustOmit]; ok {
			t.Errorf("assetPolicy leaked %q", mustOmit)
		}
	}

	// 2. Denylist-only mode (denyAssetRefs without allowAssetRefs).
	denyOnlyRes, err := h.AuditLog(ctx, planning.AuditLogRequest{
		VisibilityPolicy: &planning.VisibilityPolicy{
			SchemaVersion: planning.VisibilityPolicySchemaVersion,
			BaseScope:     planning.ViewScopeFull,
			DenyAssetRefs: []planning.AssetRef{"property:cabin", "doc:doc-denied-linked", "other:oa-boat"},
		},
		Limit: 200,
	})
	if err != nil {
		t.Fatalf("AuditLog(denyOnly): %v", err)
	}
	denyOnlyMap := auditEntryMap(denyOnlyRes.Entries)
	for _, mustHave := range []string{"household-entity/bob#1", "real-estate-property/home#1", "document-ref/doc-unlinked#1"} {
		if _, ok := denyOnlyMap[mustHave]; !ok {
			t.Errorf("denyOnly missing %q", mustHave)
		}
	}
	for _, mustOmit := range []string{"real-estate-property/cabin#1", "ownership-edge/property:cabin#1", "document-ref/doc-denied-linked#1", "other-asset/oa-boat#1"} {
		if _, ok := denyOnlyMap[mustOmit]; ok {
			t.Errorf("denyOnly leaked %q", mustOmit)
		}
	}

	// 3. taxYears filtering across tax-year-position, private-business-k1, hsa-receipt, document-ref,
	//    and sourceDocId scrubbing for out-of-window tax docs.
	taxRes, err := h.AuditLog(ctx, planning.AuditLogRequest{
		VisibilityPolicy: &planning.VisibilityPolicy{
			SchemaVersion: planning.VisibilityPolicySchemaVersion,
			BaseScope:     planning.ViewScopeCPA,
			TaxYears:      []int{2026},
		},
		Limit: 200,
	})
	if err != nil {
		t.Fatalf("AuditLog(taxYears=[2026]): %v", err)
	}
	taxMap := auditEntryMap(taxRes.Entries)
	for _, mustHave := range []string{
		"tax-year-position/2026#1",
		"private-business-k1/k1-2026#1",
		"hsa-receipt/hsa-2026#1",
		"document-ref/doc-1040-2026#1",
		"document-ref/doc-deed-home#1", // evergreen deed (taxYear=0) retained
	} {
		if _, ok := taxMap[mustHave]; !ok {
			t.Errorf("taxYears=[2026] missing %q", mustHave)
		}
	}
	for _, mustOmit := range []string{
		"tax-year-position/2025#1",
		"private-business-k1/k1-2025#1",
		"hsa-receipt/hsa-2025#1",
		"document-ref/doc-1040-2025#1",
		"document-ref/doc-w2-noyear#1", // tax-specific kind without taxYear fails closed
	} {
		if _, ok := taxMap[mustOmit]; ok {
			t.Errorf("taxYears=[2026] leaked %q", mustOmit)
		}
	}
	// alice#2 references doc-1040-2025, which is out of taxYears:[2026], so sourceDocId must be scrubbed!
	if alice2 := taxMap["household-entity/alice#2"]; alice2.SourceDocID != "" {
		t.Errorf("taxYears=[2026] did not scrub out-of-year sourceDocId on alice#2: %+v", alice2)
	}
	// tax-year-position/2026#1 references doc-1040-2026, which IS allowed, so sourceDocId stays!
	if tax26 := taxMap["tax-year-position/2026#1"]; tax26.SourceDocID != "doc-1040-2026" {
		t.Errorf("taxYears=[2026] unexpected sourceDocId on tax-year-position/2026#1: %+v", tax26)
	}

	// 4. effectiveRange narrowing on [recordedFrom, recordedUntil).
	// Civil dates [2026-06-02, 2026-06-03] include all of June 2 & June 3, exclude June 1 & June 4+.
	rangeRes, err := h.AuditLog(ctx, planning.AuditLogRequest{
		VisibilityPolicy: &planning.VisibilityPolicy{
			SchemaVersion: planning.VisibilityPolicySchemaVersion,
			BaseScope:     planning.ViewScopeFull,
			EffectiveRange: &planning.VisibilityEffectiveRange{
				From:  "2026-06-02",
				Until: "2026-06-03",
			},
		},
		Limit: 200,
	})
	if err != nil {
		t.Fatalf("AuditLog(effectiveRange civil): %v", err)
	}
	if len(rangeRes.Entries) == 0 {
		t.Fatalf("expected entries within [2026-06-02, 2026-06-03]")
	}
	for _, e := range rangeRes.Entries {
		if !strings.HasPrefix(e.RecordedAt, "2026-06-02") && !strings.HasPrefix(e.RecordedAt, "2026-06-03") {
			t.Fatalf("effectiveRange leaked out-of-window entry: %+v", e)
		}
	}
	// Narrowing combined with [recordedFrom, recordedUntil):
	// request [2026-06-01T00:00:00Z, 2026-06-03T12:00:00Z) ∩ policy [2026-06-02T10:30:00Z, 2026-06-03T11:00:00Z]
	// includes 2026-06-02T11:00:00Z (cabin), 2026-06-03T10:00:00Z (pol-home), 2026-06-03T11:00:00Z (pol-secret)
	// and excludes 2026-06-02T10:00:00Z (home) and 2026-06-03T12:00:00Z (grant-1).
	narrowRes, err := h.AuditLog(ctx, planning.AuditLogRequest{
		RecordedFrom:  "2026-06-01T00:00:00Z",
		RecordedUntil: "2026-06-03T12:00:00Z",
		VisibilityPolicy: &planning.VisibilityPolicy{
			SchemaVersion: planning.VisibilityPolicySchemaVersion,
			BaseScope:     planning.ViewScopeFull,
			EffectiveRange: &planning.VisibilityEffectiveRange{
				From:  "2026-06-02T10:30:00Z",
				Until: "2026-06-03T11:00:00Z",
			},
		},
		Limit: 200,
	})
	if err != nil {
		t.Fatalf("AuditLog(narrowed range): %v", err)
	}
	narrowMap := auditEntryMap(narrowRes.Entries)
	if len(narrowMap) != 3 {
		t.Fatalf("narrowed range len = %d (%+v), want 3", len(narrowMap), narrowRes.Entries)
	}
	for _, want := range []string{"real-estate-property/cabin#1", "insurance-policy/pol-home#1", "insurance-policy/pol-secret#1"} {
		if _, ok := narrowMap[want]; !ok {
			t.Errorf("narrowed range missing %q", want)
		}
	}
	// Disjoint request window vs policy effectiveRange returns 0 entries cleanly.
	disjointRes, err := h.AuditLog(ctx, planning.AuditLogRequest{
		RecordedFrom:  "2026-06-05T00:00:00Z",
		RecordedUntil: "2026-06-11T00:00:00Z",
		VisibilityPolicy: &planning.VisibilityPolicy{
			SchemaVersion: planning.VisibilityPolicySchemaVersion,
			BaseScope:     planning.ViewScopeFull,
			EffectiveRange: &planning.VisibilityEffectiveRange{
				From:  "2026-06-01",
				Until: "2026-06-03",
			},
		},
	})
	if err != nil {
		t.Fatalf("AuditLog(disjoint range): %v", err)
	}
	if len(disjointRes.Entries) != 0 {
		t.Fatalf("disjoint range expected 0 entries, got %+v", disjointRes.Entries)
	}

	// 5. audit_proposal_id toggle (allow on CPA, deny on Spouse).
	cpaWithProp, err := h.AuditLog(ctx, planning.AuditLogRequest{
		ProposalID: "prop-home-1",
		VisibilityPolicy: &planning.VisibilityPolicy{
			SchemaVersion:    planning.VisibilityPolicySchemaVersion,
			BaseScope:        planning.ViewScopeCPA,
			AllowFieldGroups: []planning.VisibilityFieldGroup{planning.VisibilityFieldAuditProposalID},
		},
	})
	if err != nil {
		t.Fatalf("AuditLog(cpa + audit_proposal_id): %v", err)
	}
	if len(cpaWithProp.Entries) != 1 || cpaWithProp.Entries[0].ProposalID != "prop-home-1" {
		t.Fatalf("cpa + audit_proposal_id expected home#1 with proposalId, got %+v", cpaWithProp.Entries)
	}

	spouseNoProp, err := h.AuditLog(ctx, planning.AuditLogRequest{
		ProposalID: "prop-home-1",
		VisibilityPolicy: &planning.VisibilityPolicy{
			SchemaVersion:   planning.VisibilityPolicySchemaVersion,
			BaseScope:       planning.ViewScopeSpouse,
			DenyFieldGroups: []planning.VisibilityFieldGroup{planning.VisibilityFieldAuditProposalID},
		},
	})
	if err != nil {
		t.Fatalf("AuditLog(spouse - audit_proposal_id): %v", err)
	}
	if len(spouseNoProp.Entries) != 0 {
		t.Fatalf("spouse - audit_proposal_id leaked entries on proposalId probe: %+v", spouseNoProp.Entries)
	}

	// 6. coveredDomains matches exact policy-allowed C0 domains (including deny-all and non-C0 allowDomains).
	denyAllRes, err := h.AuditLog(ctx, planning.AuditLogRequest{
		VisibilityPolicy: &planning.VisibilityPolicy{
			SchemaVersion: planning.VisibilityPolicySchemaVersion,
		},
	})
	if err != nil {
		t.Fatalf("AuditLog(deny-all): %v", err)
	}
	if denyAllRes.CoveredDomains == nil || len(denyAllRes.CoveredDomains) != 0 || len(denyAllRes.Entries) != 0 {
		t.Fatalf("deny-all unexpected result: %+v", denyAllRes)
	}
	customDomRes, err := h.AuditLog(ctx, planning.AuditLogRequest{
		VisibilityPolicy: &planning.VisibilityPolicy{
			SchemaVersion: planning.VisibilityPolicySchemaVersion,
			AllowDomains:  []string{"real-estate-property", "household-entity", "investment-account"},
		},
	})
	if err != nil {
		t.Fatalf("AuditLog(custom domains): %v", err)
	}
	wantCovered := []string{"household-entity", "real-estate-property"}
	if !reflect.DeepEqual(customDomRes.CoveredDomains, wantCovered) {
		t.Fatalf("custom CoveredDomains = %v, want %v", customDomRes.CoveredDomains, wantCovered)
	}
}

func TestAuditLogVisibilityPolicyCursorBindingAndCrossPolicyReplay(t *testing.T) {
	h, st, _ := openAuditLogTestHousehold(t, "memory")
	seedWorkedCase3AuditHousehold(t, st)
	ctx := t.Context()

	policyA := &planning.VisibilityPolicy{
		SchemaVersion: planning.VisibilityPolicySchemaVersion,
		BaseScope:     planning.ViewScopeCPA,
		DenyDomains:   []string{"hsa-receipt", "equity-grant"},
	}
	// Semantically identical to policyA with permuted DenyDomains order.
	policyAEquivalent := &planning.VisibilityPolicy{
		SchemaVersion: planning.VisibilityPolicySchemaVersion,
		BaseScope:     planning.ViewScopeCPA,
		DenyDomains:   []string{"equity-grant", "hsa-receipt"},
	}

	// Lossless limit=2 pagination under policyA matches unpaginated policyA.
	fullA, err := h.AuditLog(ctx, planning.AuditLogRequest{
		VisibilityPolicy: policyA,
		Limit:            200,
	})
	if err != nil || len(fullA.Entries) < 4 {
		t.Fatalf("AuditLog(policyA): len=%d err=%v", len(fullA.Entries), err)
	}
	var paged []planning.AuditLogEntry
	var cursor string
	var firstCursorA string
	for step := 0; step < 30; step++ {
		page, err := h.AuditLog(ctx, planning.AuditLogRequest{
			VisibilityPolicy: policyA,
			Limit:            2,
			After:            cursor,
		})
		if err != nil {
			t.Fatalf("policyA page %d: %v", step, err)
		}
		if page.ScopeMeta == nil || page.ScopeMeta.ViewScope != planning.ViewScopeCustom || page.ScopeMeta.PolicyDigest != fullA.ScopeMeta.PolicyDigest {
			t.Fatalf("policyA page %d ScopeMeta mismatch: %+v", step, page.ScopeMeta)
		}
		paged = append(paged, page.Entries...)
		if page.NextCursor == "" {
			break
		}
		if firstCursorA == "" {
			firstCursorA = page.NextCursor
		}
		cursor = page.NextCursor
	}
	if !reflect.DeepEqual(paged, fullA.Entries) {
		t.Fatalf("paginated policyA entries mismatch:\ngot:  %+v\nwant: %+v", paged, fullA.Entries)
	}

	// Semantically equivalent policy (same PolicyDigest) accepts policyA cursor seamlessly.
	eqPage2, err := h.AuditLog(ctx, planning.AuditLogRequest{
		VisibilityPolicy: policyAEquivalent,
		Limit:            2,
		After:            firstCursorA,
	})
	if err != nil {
		t.Fatalf("equivalent policy rejected cursor: %v", err)
	}
	if !reflect.DeepEqual(eqPage2.Entries, fullA.Entries[2:4]) {
		t.Fatalf("equivalent policy page2 mismatch:\ngot:  %+v\nwant: %+v", eqPage2.Entries, fullA.Entries[2:4])
	}

	// Replaying policyA cursor under ANY different custom policy fails closed at /after (INV-1030-08).
	differentPolicies := []struct {
		name   string
		policy *planning.VisibilityPolicy
	}{
		{
			name: "fewer denied domains",
			policy: &planning.VisibilityPolicy{
				SchemaVersion: planning.VisibilityPolicySchemaVersion,
				BaseScope:     planning.ViewScopeCPA,
				DenyDomains:   []string{"hsa-receipt"},
			},
		},
		{
			name: "extra audit_proposal_id",
			policy: &planning.VisibilityPolicy{
				SchemaVersion:    planning.VisibilityPolicySchemaVersion,
				BaseScope:        planning.ViewScopeCPA,
				DenyDomains:      []string{"hsa-receipt", "equity-grant"},
				AllowFieldGroups: []planning.VisibilityFieldGroup{planning.VisibilityFieldAuditProposalID},
			},
		},
		{
			name: "added taxYears",
			policy: &planning.VisibilityPolicy{
				SchemaVersion: planning.VisibilityPolicySchemaVersion,
				BaseScope:     planning.ViewScopeCPA,
				DenyDomains:   []string{"hsa-receipt", "equity-grant"},
				TaxYears:      []int{2026},
			},
		},
		{
			name: "added effectiveRange",
			policy: &planning.VisibilityPolicy{
				SchemaVersion:  planning.VisibilityPolicySchemaVersion,
				BaseScope:      planning.ViewScopeCPA,
				DenyDomains:    []string{"hsa-receipt", "equity-grant"},
				EffectiveRange: &planning.VisibilityEffectiveRange{From: "2026-06-01", Until: "2026-06-30"},
			},
		},
		{
			name: "added denyAssetRefs",
			policy: &planning.VisibilityPolicy{
				SchemaVersion: planning.VisibilityPolicySchemaVersion,
				BaseScope:     planning.ViewScopeCPA,
				DenyDomains:   []string{"hsa-receipt", "equity-grant"},
				DenyAssetRefs: []planning.AssetRef{"property:home"},
			},
		},
	}
	for _, tc := range differentPolicies {
		t.Run("replay_under_"+tc.name, func(t *testing.T) {
			_, err := h.AuditLog(ctx, planning.AuditLogRequest{
				VisibilityPolicy: tc.policy,
				Limit:            2,
				After:            firstCursorA,
			})
			assertAuditInvalidPointer(t, err, "/after")
		})
	}

	// Replaying policyA cursor under every preset fails closed at /after.
	for _, scope := range append([]planning.ViewScope{""}, planning.AllViewScopes()...) {
		_, err := h.AuditLog(ctx, planning.AuditLogRequest{
			ViewScope: scope,
			Limit:     2,
			After:     firstCursorA,
		})
		assertAuditInvalidPointer(t, err, "/after")
	}

	// Replaying a CPA or full preset cursor under policyA fails closed at /after.
	for _, presetScope := range []planning.ViewScope{planning.ViewScopeFull, planning.ViewScopeCPA} {
		p1, err := h.AuditLog(ctx, planning.AuditLogRequest{ViewScope: presetScope, Limit: 2})
		if err != nil || p1.NextCursor == "" {
			t.Fatalf("preset %s page1 failed: next=%q err=%v", presetScope, p1.NextCursor, err)
		}
		_, err = h.AuditLog(ctx, planning.AuditLogRequest{
			VisibilityPolicy: policyA,
			Limit:            2,
			After:            p1.NextCursor,
		})
		assertAuditInvalidPointer(t, err, "/after")
	}

	// Forged cursor naming a policy-denied domain fails closed at /after.
	forgedRaw, _ := json.Marshal(map[string]any{
		"v": 1,
		"f": "forged",
		"t": "2026-06-02T10:00:00Z",
		"d": "hsa-receipt",
		"k": []string{"hsa-1"},
		"r": 1,
	})
	_, err = h.AuditLog(ctx, planning.AuditLogRequest{
		VisibilityPolicy: policyA,
		After:            base64.RawURLEncoding.EncodeToString(forgedRaw),
	})
	assertAuditInvalidPointer(t, err, "/after")
}

func TestAuditLogVisibilityPolicyZeroExistenceOracleAndErrorSanitization(t *testing.T) {
	ctx := t.Context()

	customPolicy := &planning.VisibilityPolicy{
		SchemaVersion: planning.VisibilityPolicySchemaVersion,
		BaseScope:     planning.ViewScopeCPA,
		DenyDomains:   []string{"hsa-receipt", "document-ref"},
		DenyAssetRefs: []planning.AssetRef{"property:CANARY_SECRET_ESTATE", "other:CANARY_SECRET_LLC"},
		TaxYears:      []int{2026},
		EffectiveRange: &planning.VisibilityEffectiveRange{
			From:  "2026-06-01",
			Until: "2026-06-05",
		},
	}

	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			openSpyHousehold := func(name string) (*planning.Household, household.Store, *scanCountingStore) {
				var rawStore household.Store
				var err error
				if backend == "memory" {
					rawStore = memory.New()
				} else {
					requireSQLite(t)
					rawStore, err = storage.OpenStore(ctx, filepath.Join(t.TempDir(), name+".sqlite"))
					if err != nil {
						t.Fatal(err)
					}
				}
				spy := &scanCountingStore{Store: rawStore}
				h, err := planning.WithStore(spy)
				if err != nil {
					_ = rawStore.Close()
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = h.Close() })
				return h, rawStore, spy
			}

			// DB A: empty household.
			hEmpty, _, spyEmpty := openSpyHousehold("empty")
			emptyRes, err := hEmpty.AuditLog(ctx, planning.AuditLogRequest{
				VisibilityPolicy: customPolicy,
				Limit:            200,
			})
			if err != nil {
				t.Fatalf("AuditLog(empty): %v", err)
			}
			emptyJSON, err := json.Marshal(emptyRes)
			if err != nil {
				t.Fatalf("Marshal(emptyRes): %v", err)
			}

			// DB B: populated with hidden canary records across omitted domains,
			// denied asset refs, out-of-window tax years, out-of-range timestamps,
			// AND corrupt records in omitted domains (document-ref, hsa-receipt,
			// insurance-policy, evidence-ref).
			hCanary, stCanary, spyCanary := openSpyHousehold("canary")
			// Denied asset ref rows (in allowed domains).
			seedRawAuditRevision(t, stCanary, "v1/realestate_rev", []string{"CANARY_SECRET_ESTATE"}, 1,
				storage.EnvelopeStatusActive, "2026-06-02", "2026-06-02T10:00:00Z",
				"alice", "doc-corrupt-canary", "prop-canary",
				json.RawMessage(`{"id":"CANARY_SECRET_ESTATE","name":"Secret Estate"}`),
			)
			seedRawAuditRevision(t, stCanary, "v1/otherassetrev", []string{"CANARY_SECRET_LLC"}, 1,
				storage.EnvelopeStatusActive, "2026-06-02", "2026-06-02T10:01:00Z",
				"alice", "", "",
				json.RawMessage(`{"id":"CANARY_SECRET_LLC","kind":"private_business","name":"Secret LLC"}`),
			)
			// Out-of-window tax year row.
			seedRawAuditRevision(t, stCanary, "v1/taxyearpositionrev", []string{"2025"}, 1,
				storage.EnvelopeStatusActive, "2025-06-02", "2026-06-02T10:02:00Z",
				"alice", "", "",
				json.RawMessage(`{"taxYear":2025,"notes":"CANARY_2025_TAX"}`),
			)
			// Out-of-range timestamp row.
			seedRawAuditRevision(t, stCanary, "v1/householdentityrev", []string{"late-entity"}, 1,
				storage.EnvelopeStatusActive, "2026-06-10", "2026-06-10T10:00:00Z",
				"alice", "doc-corrupt-canary", "",
				json.RawMessage(`{"id":"late-entity","kind":"person","displayName":"CANARY_LATE"}`),
			)
			// Corrupt rows in omitted domains (must NEVER be scanned!).
			// Use valid JSON with corrupt envelope metadata (revision mismatch /
			// invalid timestamps) so SQLite's CHECK(json_valid(envelope_json))
			// stores the row while decodeAuditLogRow fails closed on any scan.
			corruptEnvRec, err := json.Marshal(storage.RevisionRecord{
				Revision: 1,
				Envelope: `{"schemaVersion":1,"revision":"999","status":"active","effectiveAt":"bad-date","recordedAt":"bad-ts","payload":{"secret":"CANARY_CORRUPT_PAYLOAD"}}`,
			})
			if err != nil {
				t.Fatal(err)
			}
			if err := stCanary.Update(ctx, func(tx household.Writer) error {
				for _, corrupt := range []struct {
					col string
					id  string
				}{
					{"v1/documentrefrev", "doc-corrupt-canary"},
					{"v1/hsareceipt_rev", "hsa-corrupt-canary"},
					{"v1/insurancepolicyrev", "pol-corrupt-canary"},
					{planning.EvidenceRefRevisionCollection, "ev-corrupt-canary"},
				} {
					if err := tx.Put(
						household.Key{Collection: corrupt.col, Parts: []string{corrupt.id, storage.FormatRevisionKey(1)}},
						corruptEnvRec,
					); err != nil {
						return err
					}
				}
				return nil
			}); err != nil {
				t.Fatalf("seed corrupt omitted domains: %v", err)
			}

			canaryRes, err := hCanary.AuditLog(ctx, planning.AuditLogRequest{
				VisibilityPolicy: customPolicy,
				Limit:            200,
			})
			if err != nil {
				t.Fatalf("AuditLog(canary) should ignore corrupt omitted domains, got: %v", err)
			}
			canaryJSON, err := json.Marshal(canaryRes)
			if err != nil {
				t.Fatalf("Marshal(canaryRes): %v", err)
			}

			// A/B empty vs canary JSON (including ScopeMeta.PolicyOmittedDomains) must be 100% byte-identical!
			if !bytes.Equal(emptyJSON, canaryJSON) {
				t.Fatalf("INV-1030-04 violated: empty vs canary AuditLog JSON differed:\nempty:  %s\ncanary: %s", emptyJSON, canaryJSON)
			}
			if canaryRes.ScopeMeta == nil {
				t.Fatalf("expected custom ScopeMeta on canaryRes")
			}
			for _, forbidden := range []string{"CANARY_SECRET_ESTATE", "CANARY_SECRET_LLC", "CANARY_2025_TAX", "CANARY_LATE"} {
				if strings.Contains(string(canaryJSON), forbidden) {
					t.Fatalf("canaryRes JSON leaked %q: %s", forbidden, canaryJSON)
				}
			}
			for _, omittedCol := range []string{"v1/documentrefrev", "v1/hsareceipt_rev", "v1/insurancepolicyrev", planning.EvidenceRefRevisionCollection} {
				if spyEmpty.count(omittedCol) != 0 || spyCanary.count(omittedCol) != 0 {
					t.Fatalf("omitted collection %s was scanned (empty=%d canary=%d)", omittedCol, spyEmpty.count(omittedCol), spyCanary.count(omittedCol))
				}
			}

			// Corrupt row in a PERMITTED domain (household-entity) fails closed with
			// identical sanitized error and zero canary key leakage.
			hCorrupt, stCorrupt, _ := openSpyHousehold("corrupt-permitted")
			if err := stCorrupt.Update(ctx, func(tx household.Writer) error {
				return tx.Put(
					household.Key{Collection: "v1/householdentityrev", Parts: []string{"CANARY_SECRET_ENTITY_KEY", storage.FormatRevisionKey(1)}},
					corruptEnvRec,
				)
			}); err != nil {
				t.Fatal(err)
			}
			_, corruptErr := hCorrupt.AuditLog(ctx, planning.AuditLogRequest{VisibilityPolicy: customPolicy})
			if corruptErr == nil {
				t.Fatalf("expected fail-closed error on corrupt permitted domain")
			}
			if strings.Contains(corruptErr.Error(), "CANARY_SECRET_ENTITY_KEY") {
				t.Fatalf("sanitized error leaked canary key: %v", corruptErr)
			}
			if corruptErr.Error() != "scoped read failed: corrupt stored metadata" {
				t.Fatalf("sanitized error = %q, want generic sanitized message", corruptErr.Error())
			}

			// Unsupported schemaVersion in a permitted domain preserves ErrUnsupportedSchemaVersion
			// while stripping canary key parts.
			hV99, stV99, _ := openSpyHousehold("v99-permitted")
			envV99, err := storage.EncodeEnvelope(storage.VersionedEnvelope[json.RawMessage]{
				SchemaVersion: 99,
				Revision:      "1",
				Status:        storage.EnvelopeStatusActive,
				EffectiveAt:   "2026-06-02",
				RecordedAt:    "2026-06-02T10:00:00Z",
				Payload:       json.RawMessage(`{"id":"CANARY_V99_ENTITY"}`),
			})
			if err != nil {
				t.Fatal(err)
			}
			recV99, _ := json.Marshal(storage.RevisionRecord{Revision: 1, Envelope: string(envV99)})
			if err := stV99.Update(ctx, func(tx household.Writer) error {
				return tx.Put(
					household.Key{Collection: "v1/householdentityrev", Parts: []string{"CANARY_V99_ENTITY", storage.FormatRevisionKey(1)}},
					recV99,
				)
			}); err != nil {
				t.Fatal(err)
			}
			_, v99Err := hV99.AuditLog(ctx, planning.AuditLogRequest{VisibilityPolicy: customPolicy})
			if !errors.Is(v99Err, planning.ErrUnsupportedSchemaVersion) {
				t.Fatalf("v99Err = %v, want ErrUnsupportedSchemaVersion", v99Err)
			}
			if strings.Contains(v99Err.Error(), "CANARY_V99_ENTITY") {
				t.Fatalf("v99Err leaked canary key: %v", v99Err)
			}
		})
	}
}
