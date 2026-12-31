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

func seedWorkedCase3AuditHousehold(t *testing.T, st household.Store) {
	t.Helper()
	const (
		t1 = "2026-06-01T10:00:00Z"
		t2 = "2026-06-02T10:00:00Z"
		t3 = "2026-06-03T10:00:00Z"
		t4 = "2026-06-04T10:00:00Z"
		t5 = "2026-06-05T10:00:00Z"
	)

	// 1. household-entity
	seedRawAuditRevision(t, st, "v1/householdentityrev", []string{"alice"}, 1,
		storage.EnvelopeStatusActive, "2026-06-01", t1,
		"alice", "", "prop-entity-1",
		json.RawMessage(`{"id":"alice","kind":"person","displayName":"Alice Example"}`),
	)

	// 2. estate-instrument (mixed-sensitivity: revocable_trust, will, fin_poa, med_poa)
	seedRawAuditRevision(t, st, "v1/estateinstrumentrev", []string{"trust-main"}, 1,
		storage.EnvelopeStatusActive, "2026-06-01", t1,
		"alice", "doc-trust", "prop-trust-1",
		json.RawMessage(`{"id":"trust-main","kind":"revocable_trust","subjectRefs":["entity:trust-ent"],"appointments":[]}`),
	)
	seedRawAuditRevision(t, st, "v1/estateinstrumentrev", []string{"will-alice"}, 1,
		storage.EnvelopeStatusActive, "2026-06-01", t1,
		"alice", "doc-will", "prop-will-1",
		json.RawMessage(`{"id":"will-alice","kind":"will","subjectRefs":["entity:alice"],"appointments":[]}`),
	)
	seedRawAuditRevision(t, st, "v1/estateinstrumentrev", []string{"fin-poa-alice"}, 1,
		storage.EnvelopeStatusActive, "2026-06-01", t1,
		"alice", "doc-fin-poa", "prop-fin-poa-1",
		json.RawMessage(`{"id":"fin-poa-alice","kind":"fin_poa","subjectRefs":["entity:alice"],"appointments":[]}`),
	)
	seedRawAuditRevision(t, st, "v1/estateinstrumentrev", []string{"med-poa-canary"}, 1,
		storage.EnvelopeStatusActive, "2026-06-01", t1,
		"alice", "doc-med-poa", "prop-med-poa-1",
		json.RawMessage(`{"id":"med-poa-canary","kind":"med_poa","subjectRefs":["entity:alice"],"appointments":[]}`),
	)

	// 3. document-ref (mixed-sensitivity across kinds + medical/financial POA + local URI canary)
	seedRawAuditRevision(t, st, "v1/documentrefrev", []string{"doc-med-poa"}, 1,
		storage.EnvelopeStatusActive, "2026-06-01", t2,
		"alice", "", "prop-doc-med",
		json.RawMessage(fmt.Sprintf(`{"id":"doc-med-poa","kind":"poa","poaType":"medical","title":"CANARY_MED_POA_DIRECTIVE","uri":"file:///Users/alice/vault/CANARY_LOCAL_URI.pdf","sha256":%q,"effectiveDate":"2026-06-01","linkedRefs":["entity:alice"]}`, testDocSHA1)),
	)
	seedRawAuditRevision(t, st, "v1/documentrefrev", []string{"doc-fin-poa"}, 1,
		storage.EnvelopeStatusActive, "2026-06-01", t2,
		"alice", "", "",
		json.RawMessage(fmt.Sprintf(`{"id":"doc-fin-poa","kind":"poa","poaType":"financial","title":"Financial POA","uri":"file:///Users/alice/vault/CANARY_LOCAL_URI.pdf","sha256":%q,"effectiveDate":"2026-06-01","linkedRefs":["entity:alice"]}`, testDocSHA1)),
	)
	seedRawAuditRevision(t, st, "v1/documentrefrev", []string{"doc-will"}, 1,
		storage.EnvelopeStatusActive, "2026-06-01", t2,
		"alice", "", "",
		json.RawMessage(fmt.Sprintf(`{"id":"doc-will","kind":"will","title":"Alice Will","uri":"file:///Users/alice/vault/CANARY_LOCAL_URI.pdf","sha256":%q,"effectiveDate":"2026-06-01","linkedRefs":["entity:alice"]}`, testDocSHA1)),
	)
	seedRawAuditRevision(t, st, "v1/documentrefrev", []string{"doc-trust"}, 1,
		storage.EnvelopeStatusActive, "2026-06-01", t2,
		"alice", "", "",
		json.RawMessage(fmt.Sprintf(`{"id":"doc-trust","kind":"trust","title":"Family Trust","uri":"file:///Users/alice/vault/CANARY_LOCAL_URI.pdf","sha256":%q,"effectiveDate":"2026-06-01","linkedRefs":[]}`, testDocSHA1)),
	)
	seedRawAuditRevision(t, st, "v1/documentrefrev", []string{"doc-deed"}, 1,
		storage.EnvelopeStatusActive, "2026-06-01", t2,
		"alice", "", "",
		json.RawMessage(fmt.Sprintf(`{"id":"doc-deed","kind":"deed","title":"Home Deed","uri":"file:///Users/alice/vault/CANARY_LOCAL_URI.pdf","sha256":%q,"effectiveDate":"2026-06-01","linkedRefs":["property:home"]}`, testDocSHA2)),
	)
	seedRawAuditRevision(t, st, "v1/documentrefrev", []string{"doc-1040"}, 1,
		storage.EnvelopeStatusActive, "2026-06-01", t2,
		"alice", "", "",
		json.RawMessage(fmt.Sprintf(`{"id":"doc-1040","kind":"1040","taxYear":2025,"title":"2025 Form 1040","uri":"file:///Users/alice/vault/CANARY_LOCAL_URI.pdf","sha256":%q,"effectiveDate":"2026-04-15","linkedRefs":[]}`, testDocSHA2)),
	)
	seedRawAuditRevision(t, st, "v1/documentrefrev", []string{"doc-policy-dec"}, 1,
		storage.EnvelopeStatusActive, "2026-06-01", t2,
		"alice", "", "",
		json.RawMessage(fmt.Sprintf(`{"id":"doc-policy-dec","kind":"policy_dec","title":"Umbrella Policy Dec","uri":"file:///Users/alice/vault/CANARY_LOCAL_URI.pdf","sha256":%q,"effectiveDate":"2026-06-01","linkedRefs":["policy:pol-canary"]}`, testDocSHA3)),
	)

	// 4. advisor-contact (mixed-sensitivity across roles + notes canary)
	for _, adv := range []struct {
		id   string
		role string
	}{
		{"adv-cpa", "cpa"},
		{"adv-attorney", "estate_attorney"},
		{"adv-insurance", "insurance"},
		{"adv-hr", "hr"},
	} {
		seedRawAuditRevision(t, st, "v1/advisorcontactrev", []string{adv.id}, 1,
			storage.EnvelopeStatusActive, "2026-06-01", t3,
			"alice", "", "prop-adv-"+adv.id,
			json.RawMessage(fmt.Sprintf(`{"id":%q,"role":%q,"name":"Advisor","notes":"CANARY_ADVISOR_PRIVATE_NOTE","linkedRefs":[]}`, adv.id, adv.role)),
		)
	}

	// 5. decision-record (mixed-sensitivity across categories)
	for _, dec := range []struct {
		id  string
		cat string
	}{
		{"dec-tax", "tax"},
		{"dec-retire", "retirement"},
		{"dec-estate", "estate"},
		{"dec-ins", "insurance"},
		{"dec-cash", "cash_reserve"},
		{"dec-budget", "budget"},
	} {
		seedRawAuditRevision(t, st, "v1/decisionrecordrev", []string{dec.id}, 1,
			storage.EnvelopeStatusActive, "2026-06-02", t3,
			"alice", "", "prop-"+dec.id,
			json.RawMessage(fmt.Sprintf(`{"id":%q,"title":"Decision","status":"proposed","category":%q,"snapshotDigest":"sha256:aaa","summary":"Sum","rationale":"Private rationale","alternatives":[],"approvedBy":[]}`, dec.id, dec.cat)),
		)
	}

	// 6. other-asset (mixed-sensitivity: vehicle vs private_business vs crypto_custody + custodyNote canary)
	for _, oa := range []struct {
		id   string
		kind string
	}{
		{"oa-car", "vehicle"},
		{"oa-boat", "boat"},
		{"oa-art", "collectible"},
		{"oa-biz", "private_business"},
		{"oa-crypto", "crypto_custody"},
		{"oa-note", "note"},
	} {
		seedRawAuditRevision(t, st, "v1/otherassetrev", []string{oa.id}, 1,
			storage.EnvelopeStatusActive, "2026-06-02", t4,
			"alice", "", "prop-"+oa.id,
			json.RawMessage(fmt.Sprintf(`{"id":%q,"kind":%q,"name":"Asset","custodyNote":"CANARY_CUSTODY_SAFE_LOCATION"}`, oa.id, oa.kind)),
		)
	}

	// 7. real-estate-property referencing disallowed sourceDocId ("doc-med-poa") on rev 1,
	//    allowed deed ("doc-deed") on rev 2, and proposalId on both!
	seedRawAuditRevision(t, st, "v1/realestate_rev", []string{"home"}, 1,
		storage.EnvelopeStatusActive, "2026-06-02", t4,
		"alice", "doc-med-poa", "prop-home-1",
		json.RawMessage(`{"id":"home","name":"Primary Residence","kind":"primary_residence","purchaseDate":"2020-05-01","purchasePrice":"400000.00"}`),
	)
	seedRawAuditRevision(t, st, "v1/realestate_rev", []string{"home"}, 2,
		storage.EnvelopeStatusActive, "2026-06-03", t5,
		"alice", "doc-deed", "prop-home-2",
		json.RawMessage(`{"id":"home","name":"Primary Residence","kind":"primary_residence","purchaseDate":"2020-05-01","purchasePrice":"400000.00"}`),
	)

	// 8. Non-mixed restricted domains (insurance-policy, ownership-edge, hsa-receipt,
	//    equity-grant, household-currency-record, household-mandate, monthly-close,
	//    change-proposal, exception-state, source-record).
	seedRawAuditRevision(t, st, "v1/insurancepolicyrev", []string{"pol-canary"}, 1,
		storage.EnvelopeStatusActive, "2026-06-02", t4,
		"alice", "doc-policy-dec", "prop-pol-1",
		json.RawMessage(`{"id":"pol-canary","policyNumber":"CANARY_POL_44210","kind":"umbrella"}`),
	)
	seedRawAuditRevision(t, st, "v1/ownershipedgerev", []string{"property:home"}, 1,
		storage.EnvelopeStatusActive, "2026-06-02", t4,
		"alice", "doc-deed", "prop-edge-1",
		json.RawMessage(`{"assetRef":"property:home"}`),
	)
	seedRawAuditRevision(t, st, "v1/hsareceipt_rev", []string{"hsa-1"}, 1,
		storage.EnvelopeStatusActive, "2026-06-02", t4,
		"alice", "", "prop-hsa-1",
		json.RawMessage(`{"id":"hsa-1","amount":"1200.00"}`),
	)
	seedRawAuditRevision(t, st, "v1/equitygrant_rev", []string{"grant-1"}, 1,
		storage.EnvelopeStatusActive, "2026-06-02", t4,
		"alice", "", "prop-grant-1",
		json.RawMessage(`{"id":"grant-1","symbol":"ACME"}`),
	)
	seedRawAuditRevision(t, st, "v1/currency_rev", []string{"posting", "swipe-canary"}, 1,
		storage.EnvelopeStatusActive, "2026-06-02", t4,
		"alice", "", "prop-swipe-1",
		json.RawMessage(`{"id":"swipe-canary","payee":"CANARY_CARD_SWIPE_PHARMACY","fitid":"CANARY_FITID_999","account":"CANARY_ACCT_8842"}`),
	)
	seedRawAuditRevision(t, st, "v1/householdmandaterev", []string{"default"}, 1,
		storage.EnvelopeStatusActive, "2026-06-02", t4,
		"alice", "", "prop-mandate-1",
		json.RawMessage(`{"id":"default"}`),
	)
	seedRawAuditRevision(t, st, "v1/monthlycloserev", []string{"2026-05"}, 1,
		storage.EnvelopeStatusActive, "2026-05-31", t4,
		"alice", "", "prop-close-1",
		json.RawMessage(`{"month":"2026-05"}`),
	)
	seedRawAuditRevision(t, st, "v1/changeproposalrev", []string{"prop-home-1"}, 1,
		storage.EnvelopeStatusActive, "2026-06-02", t4,
		"alice", "", "prop-home-1",
		json.RawMessage(`{"id":"prop-home-1"}`),
	)
	seedRawAuditRevision(t, st, "v1/exceptionstaterev", []string{"fp-1"}, 1,
		storage.EnvelopeStatusActive, "2026-06-02", t4,
		"alice", "", "",
		json.RawMessage(`{"fingerprint":"fp-1"}`),
	)
	seedRawAuditRevision(t, st, "v1/sourcerecordrev", []string{"src-swipe-1"}, 1,
		storage.EnvelopeStatusActive, "2026-06-02", t4,
		"alice", "", "",
		json.RawMessage(`{"id":"src-swipe-1","fitid":"CANARY_FITID_999"}`),
	)
}

func TestAuditLogViewScopeBackwardCompatibilityAndValidation(t *testing.T) {
	h, st, _ := openAuditLogTestHousehold(t, "memory")
	seedWorkedCase3AuditHousehold(t, st)
	ctx := t.Context()

	// Omitted viewScope and explicit viewScope:"full" produce identical results.
	omittedRes, err := h.AuditLog(ctx, planning.AuditLogRequest{})
	if err != nil {
		t.Fatalf("AuditLog(omitted): %v", err)
	}
	fullRes, err := h.AuditLog(ctx, planning.AuditLogRequest{ViewScope: planning.ViewScopeFull})
	if err != nil {
		t.Fatalf("AuditLog(full): %v", err)
	}
	if !reflect.DeepEqual(omittedRes, fullRes) {
		t.Fatalf("omitted viewScope != explicit full")
	}
	if !reflect.DeepEqual(omittedRes.CoveredDomains, planning.AuditLogCoveredDomains()) {
		t.Fatalf("omitted CoveredDomains != AuditLogCoveredDomains()")
	}

	// JSON decode: omitted viewScope -> empty ViewScope (defaults to full), explicit valid viewScope -> set.
	var reqOmitted planning.AuditLogRequest
	if err := json.Unmarshal([]byte(`{}`), &reqOmitted); err != nil {
		t.Fatalf("Unmarshal({}): %v", err)
	}
	if reqOmitted.ViewScope != "" || reqOmitted.EffectiveViewScope() != planning.ViewScopeFull {
		t.Fatalf("omitted req = %+v, effective=%q", reqOmitted, reqOmitted.EffectiveViewScope())
	}
	var reqCPA planning.AuditLogRequest
	if err := json.Unmarshal([]byte(`{"viewScope":"cpa"}`), &reqCPA); err != nil {
		t.Fatalf("Unmarshal(cpa): %v", err)
	}
	if reqCPA.ViewScope != planning.ViewScopeCPA || reqCPA.EffectiveViewScope() != planning.ViewScopeCPA {
		t.Fatalf("cpa req = %+v", reqCPA)
	}

	// Explicit invalid / blank / null / uppercase / padded viewScope rejected at /viewScope.
	for _, badJSON := range []string{
		`{"viewScope":""}`,
		`{"viewScope":" "}`,
		`{"viewScope":null}`,
		`{"viewScope":"CPA"}`,
		`{"viewScope":" cpa "}`,
		`{"viewScope":"admin"}`,
		`{"viewScope":123}`,
	} {
		var req planning.AuditLogRequest
		err := json.Unmarshal([]byte(badJSON), &req)
		assertAuditInvalidPointer(t, err, "/viewScope")
	}
	for _, badScope := range []planning.ViewScope{"CPA", " cpa", "admin", "null"} {
		_, err := h.AuditLog(ctx, planning.AuditLogRequest{ViewScope: badScope})
		assertAuditInvalidPointer(t, err, "/viewScope")
	}
}

func TestAuditLogViewScopeWorkedCase3AllSixScopes(t *testing.T) {
	canaries := []string{
		"CANARY_MED_POA",
		"CANARY_LOCAL_URI",
		"CANARY_CARD_SWIPE",
		"CANARY_FITID",
		"CANARY_ACCT",
		"CANARY_POL_44210",
		"CANARY_ADVISOR_PRIVATE_NOTE",
		"CANARY_CUSTODY",
	}

	entryKey := func(e planning.AuditLogEntry) string {
		return fmt.Sprintf("%s/%s#%s", e.TargetRef.Domain, strings.Join(e.TargetRef.KeyParts, "/"), e.Revision)
	}

	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			h, st, _ := openAuditLogTestHousehold(t, backend)
			seedWorkedCase3AuditHousehold(t, st)
			ctx := t.Context()

			resByScope := make(map[planning.ViewScope]planning.AuditLogResult, 6)
			keysByScope := make(map[planning.ViewScope]map[string]planning.AuditLogEntry, 6)

			for _, scope := range planning.AllViewScopes() {
				res, err := h.AuditLog(ctx, planning.AuditLogRequest{
					ViewScope: scope,
					Limit:     200,
				})
				if err != nil {
					t.Fatalf("AuditLog(%q): %v", scope, err)
				}
				if err := res.Validate(); err != nil {
					t.Fatalf("AuditLog(%q).Validate(): %v", scope, err)
				}
				if !reflect.DeepEqual(res.CoveredDomains, planning.AuditLogCoveredDomainsForScope(scope)) {
					t.Fatalf("scope %q CoveredDomains = %v, want %v", scope, res.CoveredDomains, planning.AuditLogCoveredDomainsForScope(scope))
				}
				raw, err := json.Marshal(res)
				if err != nil {
					t.Fatalf("Marshal(%q): %v", scope, err)
				}
				for _, c := range canaries {
					if strings.Contains(string(raw), c) {
						t.Fatalf("scope %q AuditLog leaked canary %q", scope, c)
					}
				}
				m := make(map[string]planning.AuditLogEntry, len(res.Entries))
				for _, e := range res.Entries {
					if !planning.ScopeAllowsAuditDomain(scope, e.TargetRef.Domain) {
						t.Fatalf("scope %q emitted disallowed domain %q", scope, e.TargetRef.Domain)
					}
					if !planning.ScopeAllowsAuditProposalID(scope) && e.ProposalID != "" {
						t.Fatalf("external advisor scope %q leaked proposalId %q on %s", scope, e.ProposalID, entryKey(e))
					}
					m[entryKey(e)] = e
				}
				resByScope[scope] = res
				keysByScope[scope] = m
			}

			// Verify CPA scope: sees trusts, tax/deed docs, CPA advisor, tax/retirement decisions,
			// HSA, equity grants, properties, other assets; drops med_poa/fin_poa/will, POA/will/policy_dec docs,
			// insurance policies, ownership edges, currency postings, source records, proposals.
			cpa := keysByScope[planning.ViewScopeCPA]
			for _, mustHave := range []string{
				"household-entity/alice#1",
				"estate-instrument/trust-main#1",
				"document-ref/doc-trust#1",
				"document-ref/doc-deed#1",
				"document-ref/doc-1040#1",
				"advisor-contact/adv-cpa#1",
				"decision-record/dec-tax#1",
				"decision-record/dec-retire#1",
				"other-asset/oa-car#1",
				"other-asset/oa-biz#1",
				"real-estate-property/home#1",
				"real-estate-property/home#2",
				"hsa-receipt/hsa-1#1",
				"equity-grant/grant-1#1",
			} {
				if _, ok := cpa[mustHave]; !ok {
					t.Errorf("cpa missing expected entry %q", mustHave)
				}
			}
			for _, mustOmit := range []string{
				"estate-instrument/med-poa-canary#1",
				"estate-instrument/fin-poa-alice#1",
				"estate-instrument/will-alice#1",
				"document-ref/doc-med-poa#1",
				"document-ref/doc-fin-poa#1",
				"document-ref/doc-will#1",
				"document-ref/doc-policy-dec#1",
				"advisor-contact/adv-attorney#1",
				"advisor-contact/adv-insurance#1",
				"advisor-contact/adv-hr#1",
				"decision-record/dec-estate#1",
				"decision-record/dec-ins#1",
				"decision-record/dec-budget#1",
				"insurance-policy/pol-canary#1",
				"ownership-edge/property:home#1",
				"household-currency-record/posting/swipe-canary#1",
				"source-record/src-swipe-1#1",
				"change-proposal/prop-home-1#1",
				"household-mandate/default#1",
				"monthly-close/2026-05#1",
				"exception-state/fp-1#1",
			} {
				if _, ok := cpa[mustOmit]; ok {
					t.Errorf("cpa leaked excluded entry %q", mustOmit)
				}
			}
			// Check sourceDocId scrubbing and proposalId omission on real-estate-property/home.
			if homeRev1 := cpa["real-estate-property/home#1"]; homeRev1.SourceDocID != "" || homeRev1.ProposalID != "" {
				t.Errorf("cpa home#1 did not scrub excluded sourceDocId/proposalId: %+v", homeRev1)
			}
			if homeRev2 := cpa["real-estate-property/home#2"]; homeRev2.SourceDocID != "doc-deed" || homeRev2.ProposalID != "" {
				t.Errorf("cpa home#2 expected sourceDocId=doc-deed and empty proposalId, got %+v", homeRev2)
			}

			// Verify insurance_broker scope: only insurable other assets, policy_dec doc, insurance advisor/decision/policy, entity, property.
			broker := keysByScope[planning.ViewScopeInsuranceBroker]
			for _, mustHave := range []string{
				"household-entity/alice#1",
				"document-ref/doc-policy-dec#1",
				"advisor-contact/adv-insurance#1",
				"decision-record/dec-ins#1",
				"other-asset/oa-car#1",
				"other-asset/oa-boat#1",
				"other-asset/oa-art#1",
				"insurance-policy/pol-canary#1",
				"real-estate-property/home#1",
				"real-estate-property/home#2",
			} {
				if _, ok := broker[mustHave]; !ok {
					t.Errorf("insurance_broker missing expected entry %q", mustHave)
				}
			}
			for _, mustOmit := range []string{
				"estate-instrument/trust-main#1",
				"estate-instrument/med-poa-canary#1",
				"document-ref/doc-1040#1",
				"document-ref/doc-deed#1",
				"document-ref/doc-med-poa#1",
				"advisor-contact/adv-cpa#1",
				"decision-record/dec-tax#1",
				"other-asset/oa-biz#1",
				"other-asset/oa-crypto#1",
				"other-asset/oa-note#1",
				"equity-grant/grant-1#1",
				"hsa-receipt/hsa-1#1",
				"ownership-edge/property:home#1",
				"household-currency-record/posting/swipe-canary#1",
			} {
				if _, ok := broker[mustOmit]; ok {
					t.Errorf("insurance_broker leaked excluded entry %q", mustOmit)
				}
			}
			if pol := broker["insurance-policy/pol-canary#1"]; pol.SourceDocID != "doc-policy-dec" || pol.ProposalID != "" {
				t.Errorf("insurance_broker pol-canary expected sourceDocId=doc-policy-dec, empty proposalId; got %+v", pol)
			}
			if homeRev2 := broker["real-estate-property/home#2"]; homeRev2.SourceDocID != "" {
				t.Errorf("insurance_broker home#2 leaked non-policy_dec sourceDocId %q", homeRev2.SourceDocID)
			}

			// Verify estate_attorney retains med_poa, ownership-edge, estate docs, estate advisor/decision, and scrubs 1040/swipes/proposals.
			attorney := keysByScope[planning.ViewScopeEstateAttorney]
			for _, mustHave := range []string{
				"estate-instrument/med-poa-canary#1",
				"estate-instrument/will-alice#1",
				"document-ref/doc-med-poa#1",
				"document-ref/doc-deed#1",
				"document-ref/doc-policy-dec#1",
				"advisor-contact/adv-attorney#1",
				"decision-record/dec-estate#1",
				"ownership-edge/property:home#1",
				"insurance-policy/pol-canary#1",
			} {
				if _, ok := attorney[mustHave]; !ok {
					t.Errorf("estate_attorney missing expected entry %q", mustHave)
				}
			}
			for _, mustOmit := range []string{
				"document-ref/doc-1040#1",
				"advisor-contact/adv-cpa#1",
				"decision-record/dec-tax#1",
				"hsa-receipt/hsa-1#1",
				"household-currency-record/posting/swipe-canary#1",
				"source-record/src-swipe-1#1",
			} {
				if _, ok := attorney[mustOmit]; ok {
					t.Errorf("estate_attorney leaked excluded entry %q", mustOmit)
				}
			}
			if homeRev1 := attorney["real-estate-property/home#1"]; homeRev1.SourceDocID != "doc-med-poa" || homeRev1.ProposalID != "" {
				t.Errorf("estate_attorney home#1 expected sourceDocId=doc-med-poa, empty proposalId; got %+v", homeRev1)
			}

			// Verify executor retains med_poa, policy, proposalId, and omits card swipes / source-record / budget decisions.
			exec := keysByScope[planning.ViewScopeExecutor]
			if _, ok := exec["estate-instrument/med-poa-canary#1"]; !ok {
				t.Errorf("executor missing med-poa-canary")
			}
			if _, ok := exec["decision-record/dec-cash#1"]; !ok {
				t.Errorf("executor missing cash_reserve decision")
			}
			if _, ok := exec["decision-record/dec-budget#1"]; ok {
				t.Errorf("executor leaked budget decision")
			}
			if _, ok := exec["household-currency-record/posting/swipe-canary#1"]; ok {
				t.Errorf("executor leaked daily card swipe")
			}
			if homeRev1 := exec["real-estate-property/home#1"]; homeRev1.ProposalID != "prop-home-1" || homeRev1.SourceDocID != "doc-med-poa" {
				t.Errorf("executor home#1 unexpected provenance: %+v", homeRev1)
			}

			// Verify spouse omits daily card swipes and raw connector source records.
			spouse := keysByScope[planning.ViewScopeSpouse]
			if _, ok := spouse["household-currency-record/posting/swipe-canary#1"]; ok {
				t.Errorf("spouse leaked household-currency-record")
			}
			if _, ok := spouse["source-record/src-swipe-1#1"]; ok {
				t.Errorf("spouse leaked source-record")
			}
			if _, ok := spouse["monthly-close/2026-05#1"]; !ok {
				t.Errorf("spouse missing monthly-close")
			}

			// Zero-existence-oracle filter probes under CPA:
			// Probing for excluded sourceDocId, proposalId, excluded domain TargetRef,
			// or excluded mixed-sensitivity TargetRef must return 0 entries (not leak existence).
			probes := []planning.AuditLogRequest{
				{ViewScope: planning.ViewScopeCPA, SourceDocID: "doc-med-poa"},
				{ViewScope: planning.ViewScopeCPA, ProposalID: "prop-home-1"},
				{ViewScope: planning.ViewScopeCPA, TargetRef: &planning.AuditLogTargetRef{Domain: "insurance-policy", KeyParts: []string{"pol-canary"}}},
				{ViewScope: planning.ViewScopeCPA, TargetRef: &planning.AuditLogTargetRef{Domain: "document-ref", KeyParts: []string{"doc-med-poa"}}},
				{ViewScope: planning.ViewScopeCPA, TargetRef: &planning.AuditLogTargetRef{Domain: "estate-instrument", KeyParts: []string{"med-poa-canary"}}},
			}
			for i, probe := range probes {
				got, err := h.AuditLog(ctx, probe)
				if err != nil {
					t.Fatalf("probe[%d] unexpected error: %v", i, err)
				}
				if len(got.Entries) != 0 {
					t.Fatalf("probe[%d] leaked %d entries: %+v", i, len(got.Entries), got.Entries)
				}
			}
		})
	}
}

func TestAuditLogViewScopeZeroExistenceOracleByteIdentity(t *testing.T) {
	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			h, st, _ := openAuditLogTestHousehold(t, backend)
			seedWorkedCase3AuditHousehold(t, st)
			ctx := t.Context()

			cpaBefore, err := h.AuditLog(ctx, planning.AuditLogRequest{ViewScope: planning.ViewScopeCPA, Limit: 200})
			if err != nil {
				t.Fatalf("AuditLog(cpa before): %v", err)
			}
			cpaBeforeJSON, err := json.Marshal(cpaBefore)
			if err != nil {
				t.Fatalf("Marshal(cpaBefore): %v", err)
			}
			cpaPage1Before, err := h.AuditLog(ctx, planning.AuditLogRequest{ViewScope: planning.ViewScopeCPA, Limit: 3})
			if err != nil {
				t.Fatalf("AuditLog(cpa page1 before): %v", err)
			}
			cpaPage1BeforeJSON, err := json.Marshal(cpaPage1Before)
			if err != nil {
				t.Fatalf("Marshal(cpaPage1Before): %v", err)
			}
			brokerBefore, err := h.AuditLog(ctx, planning.AuditLogRequest{ViewScope: planning.ViewScopeInsuranceBroker, Limit: 200})
			if err != nil {
				t.Fatalf("AuditLog(broker before): %v", err)
			}
			brokerBeforeJSON, err := json.Marshal(brokerBefore)
			if err != nil {
				t.Fatalf("Marshal(brokerBefore): %v", err)
			}

			// Mutate store by adding 2 med_poa EstateInstruments + 2 medical POA DocumentRefs
			// + 1 insurance policy + 1 daily card swipe (all excluded under CPA).
			for i := 1; i <= 2; i++ {
				seedRawAuditRevision(t, st, "v1/estateinstrumentrev", []string{fmt.Sprintf("med-poa-extra-%d", i)}, 1,
					storage.EnvelopeStatusActive, "2026-06-10", "2026-06-10T12:00:00Z",
					"alice", fmt.Sprintf("doc-med-poa-extra-%d", i), fmt.Sprintf("prop-extra-%d", i),
					json.RawMessage(fmt.Sprintf(`{"id":"med-poa-extra-%d","kind":"med_poa","subjectRefs":["entity:alice"],"appointments":[]}`, i)),
				)
				seedRawAuditRevision(t, st, "v1/documentrefrev", []string{fmt.Sprintf("doc-med-poa-extra-%d", i)}, 1,
					storage.EnvelopeStatusActive, "2026-06-10", "2026-06-10T12:00:01Z",
					"alice", "", "",
					json.RawMessage(fmt.Sprintf(`{"id":"doc-med-poa-extra-%d","kind":"poa","poaType":"medical","title":"CANARY_MED_POA_EXTRA_%d","uri":"file:///Users/alice/vault/CANARY_LOCAL_URI.pdf","sha256":%q,"effectiveDate":"2026-06-10","linkedRefs":[]}`, i, i, testDocSHA1)),
				)
			}
			seedRawAuditRevision(t, st, "v1/insurancepolicyrev", []string{"pol-extra"}, 1,
				storage.EnvelopeStatusActive, "2026-06-10", "2026-06-10T12:00:02Z",
				"alice", "", "",
				json.RawMessage(`{"id":"pol-extra","policyNumber":"CANARY_POL_EXTRA"}`),
			)
			seedRawAuditRevision(t, st, "v1/currency_rev", []string{"posting", "swipe-extra"}, 1,
				storage.EnvelopeStatusActive, "2026-06-10", "2026-06-10T12:00:03Z",
				"alice", "", "",
				json.RawMessage(`{"id":"swipe-extra","payee":"CANARY_CARD_SWIPE_EXTRA"}`),
			)

			// CPA output (unfiltered and paginated) must be 100% byte-identical!
			cpaAfter, err := h.AuditLog(ctx, planning.AuditLogRequest{ViewScope: planning.ViewScopeCPA, Limit: 200})
			if err != nil {
				t.Fatalf("AuditLog(cpa after): %v", err)
			}
			cpaAfterJSON, err := json.Marshal(cpaAfter)
			if err != nil {
				t.Fatalf("Marshal(cpaAfter): %v", err)
			}
			if !bytes.Equal(cpaBeforeJSON, cpaAfterJSON) {
				t.Fatalf("zero-existence-oracle violated for cpa AuditLog:\nbefore: %s\nafter:  %s", cpaBeforeJSON, cpaAfterJSON)
			}
			cpaPage1After, err := h.AuditLog(ctx, planning.AuditLogRequest{ViewScope: planning.ViewScopeCPA, Limit: 3})
			if err != nil {
				t.Fatalf("AuditLog(cpa page1 after): %v", err)
			}
			cpaPage1AfterJSON, err := json.Marshal(cpaPage1After)
			if err != nil {
				t.Fatalf("Marshal(cpaPage1After): %v", err)
			}
			if !bytes.Equal(cpaPage1BeforeJSON, cpaPage1AfterJSON) {
				t.Fatalf("zero-existence-oracle violated for paginated cpa AuditLog")
			}

			// RedactDocumentRef over a slice with extra medical POAs produces byte-identical CPA JSON.
			baseDocs := []planning.DocumentRef{
				{ID: "doc-1040", Kind: planning.DocumentKind1040, TaxYear: 2025, Title: "1040", URI: "file:///a.pdf", SHA256: testDocSHA1, EffectiveDate: "2026-04-15"},
			}
			extraDocs := append(slices.Clone(baseDocs),
				planning.DocumentRef{ID: "doc-med-1", Kind: planning.DocumentKindPOA, POAType: planning.POATypeMedical, Title: "CANARY_MED_POA_1", URI: "file:///b.pdf", SHA256: testDocSHA2, EffectiveDate: "2026-06-10"},
				planning.DocumentRef{ID: "doc-med-2", Kind: planning.DocumentKindPOA, POAType: planning.POATypeMedical, Title: "CANARY_MED_POA_2", URI: "file:///c.pdf", SHA256: testDocSHA3, EffectiveDate: "2026-06-10"},
			)
			projectDocs := func(docs []planning.DocumentRef) []byte {
				out := make([]planning.ProjectedDocumentRef, 0)
				for _, d := range docs {
					if proj, ok := planning.RedactDocumentRef(d, planning.ViewScopeCPA, map[planning.AssetRef]struct{}{}); ok {
						out = append(out, proj)
					}
				}
				raw, err := json.Marshal(out)
				if err != nil {
					t.Fatalf("Marshal projected docs: %v", err)
				}
				return raw
			}
			if !bytes.Equal(projectDocs(baseDocs), projectDocs(extraDocs)) {
				t.Fatalf("zero-existence-oracle violated for RedactDocumentRef under cpa")
			}

			// Verify insurance_broker is byte-identical when adding private_business + 1040 + med_poa
			// (using a clean store without pol-extra, which IS visible to insurance_broker).
			h2, st2, _ := openAuditLogTestHousehold(t, backend)
			seedWorkedCase3AuditHousehold(t, st2)
			bBefore, err := h2.AuditLog(ctx, planning.AuditLogRequest{ViewScope: planning.ViewScopeInsuranceBroker, Limit: 200})
			if err != nil {
				t.Fatalf("AuditLog(h2 broker before): %v", err)
			}
			bBeforeJSON, _ := json.Marshal(bBefore)
			if !bytes.Equal(bBeforeJSON, brokerBeforeJSON) {
				t.Fatalf("baseline broker JSON differed between fresh stores")
			}
			seedRawAuditRevision(t, st2, "v1/otherassetrev", []string{"oa-biz-extra"}, 1,
				storage.EnvelopeStatusActive, "2026-06-10", "2026-06-10T12:00:00Z",
				"alice", "", "",
				json.RawMessage(`{"id":"oa-biz-extra","kind":"private_business","name":"Secret Co"}`),
			)
			seedRawAuditRevision(t, st2, "v1/documentrefrev", []string{"doc-1040-extra"}, 1,
				storage.EnvelopeStatusActive, "2026-06-10", "2026-06-10T12:00:01Z",
				"alice", "", "",
				json.RawMessage(fmt.Sprintf(`{"id":"doc-1040-extra","kind":"1040","taxYear":2026,"title":"1040","uri":"file:///x.pdf","sha256":%q,"effectiveDate":"2026-06-10","linkedRefs":[]}`, testDocSHA1)),
			)
			bAfter, err := h2.AuditLog(ctx, planning.AuditLogRequest{ViewScope: planning.ViewScopeInsuranceBroker, Limit: 200})
			if err != nil {
				t.Fatalf("AuditLog(h2 broker after): %v", err)
			}
			bAfterJSON, _ := json.Marshal(bAfter)
			if !bytes.Equal(bBeforeJSON, bAfterJSON) {
				t.Fatalf("zero-existence-oracle violated for insurance_broker AuditLog")
			}
		})
	}
}

func TestAuditLogViewScopeCursorBindingAndCrossScopeReplay(t *testing.T) {
	h, st, _ := openAuditLogTestHousehold(t, "memory")
	seedWorkedCase3AuditHousehold(t, st)
	ctx := t.Context()

	// Full pagination under CPA with limit=2 matches unpaginated CPA result losslessly.
	fullCPA, err := h.AuditLog(ctx, planning.AuditLogRequest{ViewScope: planning.ViewScopeCPA, Limit: 200})
	if err != nil || len(fullCPA.Entries) < 4 {
		t.Fatalf("AuditLog(cpa): len=%d err=%v", len(fullCPA.Entries), err)
	}
	var paged []planning.AuditLogEntry
	var cursor string
	var firstCPACursor string
	for step := 0; step < 30; step++ {
		page, err := h.AuditLog(ctx, planning.AuditLogRequest{
			ViewScope: planning.ViewScopeCPA,
			Limit:     2,
			After:     cursor,
		})
		if err != nil {
			t.Fatalf("cpa page %d: %v", step, err)
		}
		paged = append(paged, page.Entries...)
		if page.NextCursor == "" {
			break
		}
		if firstCPACursor == "" {
			firstCPACursor = page.NextCursor
		}
		cursor = page.NextCursor
	}
	if !reflect.DeepEqual(paged, fullCPA.Entries) {
		t.Fatalf("paginated CPA entries mismatch:\ngot:  %+v\nwant: %+v", paged, fullCPA.Entries)
	}

	// Cross-scope cursor replay: CPA cursor rejected under every other scope (including omitted/full) at /after.
	for _, otherScope := range []planning.ViewScope{
		"",
		planning.ViewScopeFull,
		planning.ViewScopeSpouse,
		planning.ViewScopeExecutor,
		planning.ViewScopeEstateAttorney,
		planning.ViewScopeInsuranceBroker,
	} {
		_, err := h.AuditLog(ctx, planning.AuditLogRequest{
			ViewScope: otherScope,
			Limit:     2,
			After:     firstCPACursor,
		})
		assertAuditInvalidPointer(t, err, "/after")
	}

	// Cursor minted under full/omitted is rejected under every restricted scope at /after.
	fullPage1, err := h.AuditLog(ctx, planning.AuditLogRequest{Limit: 2})
	if err != nil || fullPage1.NextCursor == "" {
		t.Fatalf("fullPage1: next=%q err=%v", fullPage1.NextCursor, err)
	}
	for _, restricted := range []planning.ViewScope{
		planning.ViewScopeSpouse,
		planning.ViewScopeCPA,
		planning.ViewScopeExecutor,
		planning.ViewScopeEstateAttorney,
		planning.ViewScopeInsuranceBroker,
	} {
		_, err := h.AuditLog(ctx, planning.AuditLogRequest{
			ViewScope: restricted,
			Limit:     2,
			After:     fullPage1.NextCursor,
		})
		assertAuditInvalidPointer(t, err, "/after")
	}

	// Forged cursor targeting a disallowed domain under CPA is rejected at /after.
	forgedRaw, _ := json.Marshal(map[string]any{
		"v": 1,
		"f": "forged",
		"t": "2026-06-02T10:00:00Z",
		"d": "insurance-policy",
		"k": []string{"pol-canary"},
		"r": 1,
	})
	forgedToken := base64.RawURLEncoding.EncodeToString(forgedRaw)
	_, err = h.AuditLog(ctx, planning.AuditLogRequest{
		ViewScope: planning.ViewScopeCPA,
		After:     forgedToken,
	})
	assertAuditInvalidPointer(t, err, "/after")
}

func TestAuditLogViewScopeErrorSanitizationAndDomainIsolation(t *testing.T) {
	ctx := t.Context()

	// 1. Corrupt row in an EXCLUDED domain (insurance-policy) must NOT break CPA reads,
	//    while full scope still fails closed.
	h1, st1, _ := openAuditLogTestHousehold(t, "memory")
	seedWorkedCase3AuditHousehold(t, st1)
	if err := st1.Update(ctx, func(tx household.Writer) error {
		return tx.Put(
			household.Key{Collection: "v1/insurancepolicyrev", Parts: []string{"CANARY_POL_44210", storage.FormatRevisionKey(1)}},
			[]byte(`not-valid-json`),
		)
	}); err != nil {
		t.Fatalf("Put corrupt insurance-policy: %v", err)
	}
	if _, err := h1.AuditLog(ctx, planning.AuditLogRequest{ViewScope: planning.ViewScopeCPA}); err != nil {
		t.Fatalf("cpa AuditLog should ignore excluded corrupt insurance-policy domain, got %v", err)
	}
	if _, err := h1.AuditLog(ctx, planning.AuditLogRequest{}); err == nil {
		t.Fatalf("full AuditLog expected error on corrupt insurance-policy row")
	}

	// 2. Corrupt row in a PERMITTED domain (document-ref) fails closed under CPA with
	//    a sanitized error containing zero canary bytes.
	h2, st2, _ := openAuditLogTestHousehold(t, "memory")
	if err := st2.Update(ctx, func(tx household.Writer) error {
		return tx.Put(
			household.Key{Collection: "v1/documentrefrev", Parts: []string{"CANARY_MED_POA_DIRECTIVE", storage.FormatRevisionKey(1)}},
			[]byte(`{bad-json`),
		)
	}); err != nil {
		t.Fatalf("Put corrupt document-ref: %v", err)
	}
	_, cpaErr := h2.AuditLog(ctx, planning.AuditLogRequest{ViewScope: planning.ViewScopeCPA})
	if cpaErr == nil {
		t.Fatalf("cpa AuditLog expected error on corrupt document-ref")
	}
	if strings.Contains(cpaErr.Error(), "CANARY_MED_POA_DIRECTIVE") {
		t.Fatalf("cpa error leaked canary key part: %v", cpaErr)
	}
	if cpaErr.Error() != "scoped read failed: corrupt stored metadata" {
		t.Fatalf("cpa error = %q, want generic sanitized message", cpaErr.Error())
	}
	_, fullErr := h2.AuditLog(ctx, planning.AuditLogRequest{})
	if fullErr == nil || !strings.Contains(fullErr.Error(), "CANARY_MED_POA_DIRECTIVE") {
		t.Fatalf("full AuditLog expected detailed diagnostic error, got %v", fullErr)
	}

	// 3. Unsupported future schemaVersion in a permitted domain preserves
	//    ErrUnsupportedSchemaVersion while stripping canary key parts on CPA.
	h3, st3, _ := openAuditLogTestHousehold(t, "memory")
	envV99, err := storage.EncodeEnvelope(storage.VersionedEnvelope[json.RawMessage]{
		SchemaVersion: 99,
		Revision:      "1",
		Status:        storage.EnvelopeStatusActive,
		EffectiveAt:   "2026-06-01",
		RecordedAt:    "2026-06-01T10:00:00Z",
		Payload:       json.RawMessage(`{"id":"CANARY_DOC_V99","kind":"deed"}`),
	})
	if err != nil {
		t.Fatalf("EncodeEnvelope v99: %v", err)
	}
	recV99, _ := json.Marshal(storage.RevisionRecord{Revision: 1, Envelope: string(envV99)})
	if err := st3.Update(ctx, func(tx household.Writer) error {
		return tx.Put(
			household.Key{Collection: "v1/documentrefrev", Parts: []string{"CANARY_DOC_V99", storage.FormatRevisionKey(1)}},
			recV99,
		)
	}); err != nil {
		t.Fatalf("Put v99 document-ref: %v", err)
	}
	_, v99Err := h3.AuditLog(ctx, planning.AuditLogRequest{ViewScope: planning.ViewScopeCPA})
	if !errors.Is(v99Err, planning.ErrUnsupportedSchemaVersion) {
		t.Fatalf("cpa v99 err = %v, want ErrUnsupportedSchemaVersion", v99Err)
	}
	if strings.Contains(v99Err.Error(), "CANARY_DOC_V99") {
		t.Fatalf("cpa v99 err leaked canary key part: %v", v99Err)
	}
}

func TestAuditLogViewScopeTombstonedMixedSensitivityRevisions(t *testing.T) {
	h, st, _ := openAuditLogTestHousehold(t, "memory")
	ctx := t.Context()

	// Allowed deed document archived with preserved payload -> visible under CPA.
	seedRawAuditRevision(t, st, "v1/documentrefrev", []string{"doc-deed"}, 1,
		storage.EnvelopeStatusActive, "2026-06-01", "2026-06-01T10:00:00Z",
		"alice", "", "",
		json.RawMessage(fmt.Sprintf(`{"id":"doc-deed","kind":"deed","title":"Home Deed","uri":"file:///a.pdf","sha256":%q,"effectiveDate":"2026-06-01","linkedRefs":[]}`, testDocSHA1)),
	)
	seedRawAuditRevision(t, st, "v1/documentrefrev", []string{"doc-deed"}, 2,
		storage.EnvelopeStatusTombstoned, "2026-06-02", "2026-06-02T10:00:00Z",
		"alice", "", "",
		json.RawMessage(fmt.Sprintf(`{"id":"doc-deed","kind":"deed","title":"Home Deed","uri":"file:///a.pdf","sha256":%q,"effectiveDate":"2026-06-01","linkedRefs":[]}`, testDocSHA1)),
	)

	// Excluded medical POA archived with preserved payload -> omitted under CPA.
	seedRawAuditRevision(t, st, "v1/documentrefrev", []string{"doc-med"}, 1,
		storage.EnvelopeStatusActive, "2026-06-01", "2026-06-01T11:00:00Z",
		"alice", "", "",
		json.RawMessage(fmt.Sprintf(`{"id":"doc-med","kind":"poa","poaType":"medical","title":"CANARY_MED_POA","uri":"file:///b.pdf","sha256":%q,"effectiveDate":"2026-06-01","linkedRefs":[]}`, testDocSHA2)),
	)
	seedRawAuditRevision(t, st, "v1/documentrefrev", []string{"doc-med"}, 2,
		storage.EnvelopeStatusTombstoned, "2026-06-02", "2026-06-02T11:00:00Z",
		"alice", "", "",
		json.RawMessage(fmt.Sprintf(`{"id":"doc-med","kind":"poa","poaType":"medical","title":"CANARY_MED_POA","uri":"file:///b.pdf","sha256":%q,"effectiveDate":"2026-06-01","linkedRefs":[]}`, testDocSHA2)),
	)

	// Valid C0 tombstone with omitted/empty payload in mixed-sensitivity domain ->
	// fails closed (omitted without error) under CPA, retained under full.
	seedRawAuditRevision(t, st, "v1/documentrefrev", []string{"doc-empty-tomb"}, 1,
		storage.EnvelopeStatusTombstoned, "2026-06-03", "2026-06-03T10:00:00Z",
		"alice", "", "",
		nil,
	)

	cpaRes, err := h.AuditLog(ctx, planning.AuditLogRequest{ViewScope: planning.ViewScopeCPA})
	if err != nil {
		t.Fatalf("AuditLog(cpa): %v", err)
	}
	if len(cpaRes.Entries) != 2 {
		t.Fatalf("cpa entries = %d (%+v), want 2 (doc-deed rev 1 & 2 only)", len(cpaRes.Entries), cpaRes.Entries)
	}
	for _, e := range cpaRes.Entries {
		if e.TargetRef.Domain != "document-ref" || !slices.Equal(e.TargetRef.KeyParts, []string{"doc-deed"}) {
			t.Fatalf("unexpected cpa entry: %+v", e)
		}
	}

	fullRes, err := h.AuditLog(ctx, planning.AuditLogRequest{ViewScope: planning.ViewScopeFull})
	if err != nil {
		t.Fatalf("AuditLog(full): %v", err)
	}
	if len(fullRes.Entries) != 5 {
		t.Fatalf("full entries = %d, want 5", len(fullRes.Entries))
	}
}

func TestAuditLogViewScopeC10PlanningDomainsAndZeroExistenceOracle(t *testing.T) {
	ctx := t.Context()
	c10Domains := []string{"baseline-plan", "household-goal", "household-life-event"}
	deniedScopes := []struct {
		scope          planning.ViewScope
		wantCoveredLen int
	}{
		{planning.ViewScopeExecutor, 10},
		{planning.ViewScopeEstateAttorney, 10},
		{planning.ViewScopeCPA, 11},
		{planning.ViewScopeInsuranceBroker, 7},
	}

	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			h, st, _ := openAuditLogTestHousehold(t, backend)

			// Capture baseline JSON under all denied scopes when 0 C10 rows exist.
			unfilteredBefore := make(map[planning.ViewScope][]byte, len(deniedScopes))
			probeBefore := make(map[string][]byte, len(deniedScopes)*len(c10Domains))
			for _, ds := range deniedScopes {
				res, err := h.AuditLog(ctx, planning.AuditLogRequest{ViewScope: ds.scope, Limit: 200})
				if err != nil {
					t.Fatalf("AuditLog(%q empty): %v", ds.scope, err)
				}
				if len(res.CoveredDomains) != ds.wantCoveredLen {
					t.Fatalf("scope %q CoveredDomains len = %d, want %d: %v", ds.scope, len(res.CoveredDomains), ds.wantCoveredLen, res.CoveredDomains)
				}
				raw, _ := json.Marshal(res)
				unfilteredBefore[ds.scope] = raw
				for _, dom := range c10Domains {
					pRes, err := h.AuditLog(ctx, planning.AuditLogRequest{
						ViewScope: ds.scope,
						TargetRef: &planning.AuditLogTargetRef{Domain: dom, KeyParts: []string{"goal-1"}},
					})
					if err != nil {
						t.Fatalf("probe(%q, %q empty): %v", ds.scope, dom, err)
					}
					if len(pRes.Entries) != 0 {
						t.Fatalf("probe(%q, %q empty) returned %d entries", ds.scope, dom, len(pRes.Entries))
					}
					pRaw, _ := json.Marshal(pRes)
					probeBefore[string(ds.scope)+"/"+dom] = pRaw
				}
			}

			// Populate 5 C10 revisions across all 3 C10 revision collections with sensitive sentinel strings.
			seedRawAuditRevision(t, st, "v1/householdgoalrev", []string{"goal-1"}, 1,
				storage.EnvelopeStatusActive, "2026-07-01", "2026-07-01T10:00:00Z",
				"alice", "", "prop-c10-1",
				json.RawMessage(`{"id":"goal-1","title":"College","notes":"SECRET_GOAL_NOTE","uri":"file:///private/plan.pdf"}`),
			)
			seedRawAuditRevision(t, st, "v1/householdgoalrev", []string{"goal-1"}, 2,
				storage.EnvelopeStatusActive, "2026-07-02", "2026-07-02T10:00:00Z",
				"alice", "", "prop-c10-2",
				json.RawMessage(`{"id":"goal-1","title":"College v2","notes":"SECRET_GOAL_NOTE"}`),
			)
			seedRawAuditRevision(t, st, "v1/householdlifeeventrev", []string{"goal-1"}, 1,
				storage.EnvelopeStatusActive, "2026-07-01", "2026-07-01T11:00:00Z",
				"alice", "", "prop-c10-1",
				json.RawMessage(`{"id":"goal-1","title":"Separation Contingency","notes":"SECRET_EVENT_NOTE"}`),
			)
			seedRawAuditRevision(t, st, "v1/baselineplanrev", []string{"goal-1"}, 1,
				storage.EnvelopeStatusActive, "2026-07-01", "2026-07-01T12:00:00Z",
				"alice", "", "prop-c10-1",
				json.RawMessage(`{"id":"goal-1","title":"Baseline","notes":"SECRET_PLAN_NOTE"}`),
			)
			seedRawAuditRevision(t, st, "v1/baselineplanrev", []string{"default"}, 1,
				storage.EnvelopeStatusActive, "2026-07-03", "2026-07-03T12:00:00Z",
				"alice", "", "prop-c10-3",
				json.RawMessage(`{"id":"default","title":"Baseline Default","notes":"SECRET_PLAN_NOTE"}`),
			)

			// 1. full (28) and spouse (22) see all 5 C10 entries metadata-only with zero sentinel leakage.
			for _, tc := range []struct {
				scope          planning.ViewScope
				wantCoveredLen int
			}{
				{planning.ViewScopeFull, 29},
				{planning.ViewScopeSpouse, 22},
			} {
				res, err := h.AuditLog(ctx, planning.AuditLogRequest{ViewScope: tc.scope, Limit: 200})
				if err != nil {
					t.Fatalf("AuditLog(%q): %v", tc.scope, err)
				}
				if len(res.CoveredDomains) != tc.wantCoveredLen {
					t.Fatalf("scope %q CoveredDomains len = %d, want %d: %v", tc.scope, len(res.CoveredDomains), tc.wantCoveredLen, res.CoveredDomains)
				}
				for _, dom := range c10Domains {
					if !slices.Contains(res.CoveredDomains, dom) {
						t.Fatalf("scope %q CoveredDomains missing %q: %v", tc.scope, dom, res.CoveredDomains)
					}
				}
				if len(res.Entries) != 5 {
					t.Fatalf("scope %q entries = %d, want 5: %+v", tc.scope, len(res.Entries), res.Entries)
				}
				raw, _ := json.Marshal(res)
				for _, secret := range []string{"SECRET_GOAL_NOTE", "SECRET_EVENT_NOTE", "SECRET_PLAN_NOTE", "file:///private/plan.pdf"} {
					if strings.Contains(string(raw), secret) {
						t.Fatalf("scope %q leaked %q: %s", tc.scope, secret, raw)
					}
				}
			}

			// 2. Denied scopes return byte-identical JSON (both unfiltered and targeted TargetRef probes)
			// compared to the 0-row baseline, and statically disclose all 3 C10 tokens in PolicyOmittedDomains.
			for _, ds := range deniedScopes {
				omitted := planning.ScopePolicyOmittedDomains(ds.scope)
				for _, dom := range c10Domains {
					if !slices.Contains(omitted, dom) {
						t.Fatalf("ScopePolicyOmittedDomains(%q) missing %q: %v", ds.scope, dom, omitted)
					}
				}
				res, err := h.AuditLog(ctx, planning.AuditLogRequest{ViewScope: ds.scope, Limit: 200})
				if err != nil {
					t.Fatalf("AuditLog(%q populated): %v", ds.scope, err)
				}
				if len(res.Entries) != 0 {
					t.Fatalf("scope %q leaked C10 entries: %+v", ds.scope, res.Entries)
				}
				for _, dom := range c10Domains {
					if slices.Contains(res.CoveredDomains, dom) {
						t.Fatalf("scope %q CoveredDomains unexpectedly includes %q", ds.scope, dom)
					}
				}
				raw, _ := json.Marshal(res)
				if !bytes.Equal(unfilteredBefore[ds.scope], raw) {
					t.Fatalf("zero-existence-oracle violated for %q unfiltered AuditLog:\nbefore: %s\nafter:  %s", ds.scope, unfilteredBefore[ds.scope], raw)
				}
				for _, dom := range c10Domains {
					pRes, err := h.AuditLog(ctx, planning.AuditLogRequest{
						ViewScope: ds.scope,
						TargetRef: &planning.AuditLogTargetRef{Domain: dom, KeyParts: []string{"goal-1"}},
					})
					if err != nil {
						t.Fatalf("probe(%q, %q populated): %v", ds.scope, dom, err)
					}
					pRaw, _ := json.Marshal(pRes)
					if !bytes.Equal(probeBefore[string(ds.scope)+"/"+dom], pRaw) {
						t.Fatalf("zero-existence-oracle violated for probe(%q, %q):\nbefore: %s\nafter:  %s", ds.scope, dom, probeBefore[string(ds.scope)+"/"+dom], pRaw)
					}
				}
			}

			// 3. Corrupt/unsupported row in an excluded C10 collection proves denied scopes NEVER scan C10 revision tables.
			corruptRec, err := json.Marshal(storage.RevisionRecord{
				Revision: 1,
				Envelope: `{"schemaVersion":99,"revision":"1","status":"active","effectiveAt":"2026-07-03","recordedAt":"2026-07-03T10:00:00Z","payload":{}}`,
			})
			if err != nil {
				t.Fatal(err)
			}
			if err := st.Update(ctx, func(tx household.Writer) error {
				return tx.Put(
					household.Key{Collection: "v1/householdgoalrev", Parts: []string{"goal-corrupt", storage.FormatRevisionKey(1)}},
					corruptRec,
				)
			}); err != nil {
				t.Fatal(err)
			}
			for _, ds := range deniedScopes {
				if _, err := h.AuditLog(ctx, planning.AuditLogRequest{ViewScope: ds.scope}); err != nil {
					t.Fatalf("denied scope %q scanned excluded corrupt v1/householdgoalrev: %v", ds.scope, err)
				}
			}
			for _, allowedScope := range []planning.ViewScope{planning.ViewScopeFull, planning.ViewScopeSpouse} {
				if _, err := h.AuditLog(ctx, planning.AuditLogRequest{ViewScope: allowedScope}); err == nil {
					t.Fatalf("allowed scope %q expected error on corrupt v1/householdgoalrev", allowedScope)
				}
			}
		})
	}
}

func TestAuditLogViewScopeC11TaxDomainsAndZeroExistenceOracle(t *testing.T) {
	ctx := t.Context()
	c11Domains := []string{"private-business-k1", "tax-year-position"}
	allowedScopes := []struct {
		scope          planning.ViewScope
		wantCoveredLen int
	}{
		{planning.ViewScopeFull, 29},
		{planning.ViewScopeSpouse, 22},
		{planning.ViewScopeCPA, 11},
	}
	deniedScopes := []struct {
		scope          planning.ViewScope
		wantCoveredLen int
	}{
		{planning.ViewScopeExecutor, 10},
		{planning.ViewScopeEstateAttorney, 10},
		{planning.ViewScopeInsuranceBroker, 7},
	}

	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			h, st, _ := openAuditLogTestHousehold(t, backend)

			// Capture baseline JSON under all denied scopes when 0 C11 rows exist.
			unfilteredBefore := make(map[planning.ViewScope][]byte, len(deniedScopes))
			probeBefore := make(map[string][]byte, len(deniedScopes)*len(c11Domains))
			for _, ds := range deniedScopes {
				res, err := h.AuditLog(ctx, planning.AuditLogRequest{ViewScope: ds.scope, Limit: 200})
				if err != nil {
					t.Fatalf("AuditLog(%q empty): %v", ds.scope, err)
				}
				if len(res.CoveredDomains) != ds.wantCoveredLen {
					t.Fatalf("scope %q CoveredDomains len = %d, want %d: %v", ds.scope, len(res.CoveredDomains), ds.wantCoveredLen, res.CoveredDomains)
				}
				raw, _ := json.Marshal(res)
				unfilteredBefore[ds.scope] = raw
				for _, dom := range c11Domains {
					keyPart := "2026"
					if dom == "private-business-k1" {
						keyPart = "k1-acme-2026"
					}
					pRes, err := h.AuditLog(ctx, planning.AuditLogRequest{
						ViewScope: ds.scope,
						TargetRef: &planning.AuditLogTargetRef{Domain: dom, KeyParts: []string{keyPart}},
					})
					if err != nil {
						t.Fatalf("probe(%q, %q empty): %v", ds.scope, dom, err)
					}
					if len(pRes.Entries) != 0 {
						t.Fatalf("probe(%q, %q empty) returned %d entries", ds.scope, dom, len(pRes.Entries))
					}
					pRaw, _ := json.Marshal(pRes)
					probeBefore[string(ds.scope)+"/"+dom] = pRaw
				}
			}

			// Populate 3 C11 revisions across both C11 revision collections with sensitive sentinel strings.
			seedRawAuditRevision(t, st, "v1/taxyearpositionrev", []string{"2026"}, 1,
				storage.EnvelopeStatusActive, "2026-04-15", "2026-04-15T10:00:00Z",
				"alice", "", "prop-c11-1",
				json.RawMessage(`{"taxYear":2026,"filingStatus":"married_joint","notes":"SECRET_TAX_POS_NOTE","uri":"file:///private/tax.pdf"}`),
			)
			seedRawAuditRevision(t, st, "v1/taxyearpositionrev", []string{"2026"}, 2,
				storage.EnvelopeStatusActive, "2026-06-15", "2026-06-15T10:00:00Z",
				"alice", "", "prop-c11-2",
				json.RawMessage(`{"taxYear":2026,"filingStatus":"married_joint","notes":"SECRET_TAX_POS_NOTE_2"}`),
			)
			seedRawAuditRevision(t, st, "v1/privatebusinessk1rev", []string{"k1-acme-2026"}, 1,
				storage.EnvelopeStatusActive, "2026-04-15", "2026-04-15T11:00:00Z",
				"alice", "", "prop-c11-1",
				json.RawMessage(`{"id":"k1-acme-2026","assetId":"biz-acme","taxYear":2026,"entityForm":"partnership_1065","status":"final","activityType":"non_passive","items":{},"notes":"SECRET_K1_NOTE"}`),
			)

			// 1. full (26), spouse (22), and cpa (11) see all 3 C11 entries metadata-only with zero sentinel leakage.
			// CPA omits proposalId per ScopeAllowsAuditProposalID.
			for _, tc := range allowedScopes {
				res, err := h.AuditLog(ctx, planning.AuditLogRequest{ViewScope: tc.scope, Limit: 200})
				if err != nil {
					t.Fatalf("AuditLog(%q): %v", tc.scope, err)
				}
				if len(res.CoveredDomains) != tc.wantCoveredLen {
					t.Fatalf("scope %q CoveredDomains len = %d, want %d: %v", tc.scope, len(res.CoveredDomains), tc.wantCoveredLen, res.CoveredDomains)
				}
				for _, dom := range c11Domains {
					if !slices.Contains(res.CoveredDomains, dom) {
						t.Fatalf("scope %q CoveredDomains missing %q: %v", tc.scope, dom, res.CoveredDomains)
					}
				}
				if len(res.Entries) != 3 {
					t.Fatalf("scope %q entries = %d, want 3: %+v", tc.scope, len(res.Entries), res.Entries)
				}
				if tc.scope == planning.ViewScopeCPA {
					for _, e := range res.Entries {
						if e.ProposalID != "" {
							t.Fatalf("cpa scope leaked proposalId %q on %+v", e.ProposalID, e)
						}
					}
				}
				raw, _ := json.Marshal(res)
				for _, secret := range []string{"SECRET_TAX_POS_NOTE", "SECRET_K1_NOTE", "file:///private/tax.pdf"} {
					if strings.Contains(string(raw), secret) {
						t.Fatalf("scope %q leaked %q: %s", tc.scope, secret, raw)
					}
				}
			}

			// 2. Denied scopes return byte-identical JSON (both unfiltered and targeted TargetRef probes)
			// compared to the 0-row baseline, and statically disclose both C11 tokens in PolicyOmittedDomains.
			for _, ds := range deniedScopes {
				omitted := planning.ScopePolicyOmittedDomains(ds.scope)
				for _, dom := range c11Domains {
					if !slices.Contains(omitted, dom) {
						t.Fatalf("ScopePolicyOmittedDomains(%q) missing %q: %v", ds.scope, dom, omitted)
					}
				}
				res, err := h.AuditLog(ctx, planning.AuditLogRequest{ViewScope: ds.scope, Limit: 200})
				if err != nil {
					t.Fatalf("AuditLog(%q populated): %v", ds.scope, err)
				}
				if len(res.Entries) != 0 {
					t.Fatalf("scope %q leaked C11 entries: %+v", ds.scope, res.Entries)
				}
				for _, dom := range c11Domains {
					if slices.Contains(res.CoveredDomains, dom) {
						t.Fatalf("scope %q CoveredDomains unexpectedly includes %q", ds.scope, dom)
					}
				}
				raw, _ := json.Marshal(res)
				if !bytes.Equal(unfilteredBefore[ds.scope], raw) {
					t.Fatalf("zero-existence-oracle violated for %q unfiltered AuditLog:\nbefore: %s\nafter:  %s", ds.scope, unfilteredBefore[ds.scope], raw)
				}
				for _, dom := range c11Domains {
					keyPart := "2026"
					if dom == "private-business-k1" {
						keyPart = "k1-acme-2026"
					}
					pRes, err := h.AuditLog(ctx, planning.AuditLogRequest{
						ViewScope: ds.scope,
						TargetRef: &planning.AuditLogTargetRef{Domain: dom, KeyParts: []string{keyPart}},
					})
					if err != nil {
						t.Fatalf("probe(%q, %q populated): %v", ds.scope, dom, err)
					}
					pRaw, _ := json.Marshal(pRes)
					if !bytes.Equal(probeBefore[string(ds.scope)+"/"+dom], pRaw) {
						t.Fatalf("zero-existence-oracle violated for probe(%q, %q):\nbefore: %s\nafter:  %s", ds.scope, dom, probeBefore[string(ds.scope)+"/"+dom], pRaw)
					}
				}
			}

			// 3. Corrupt/unsupported row in excluded C11 revision collection proves denied scopes NEVER scan C11 revision tables.
			corruptRec, err := json.Marshal(storage.RevisionRecord{
				Revision: 1,
				Envelope: `{"schemaVersion":99,"revision":"1","status":"active","effectiveAt":"2026-07-03","recordedAt":"2026-07-03T10:00:00Z","payload":{}}`,
			})
			if err != nil {
				t.Fatal(err)
			}
			if err := st.Update(ctx, func(tx household.Writer) error {
				return tx.Put(
					household.Key{Collection: "v1/taxyearpositionrev", Parts: []string{"2027", storage.FormatRevisionKey(1)}},
					corruptRec,
				)
			}); err != nil {
				t.Fatal(err)
			}
			for _, ds := range deniedScopes {
				if _, err := h.AuditLog(ctx, planning.AuditLogRequest{ViewScope: ds.scope}); err != nil {
					t.Fatalf("denied scope %q scanned excluded corrupt v1/taxyearpositionrev: %v", ds.scope, err)
				}
			}
			for _, tc := range allowedScopes {
				if _, err := h.AuditLog(ctx, planning.AuditLogRequest{ViewScope: tc.scope}); err == nil {
					t.Fatalf("allowed scope %q expected error on corrupt v1/taxyearpositionrev", tc.scope)
				}
			}
		})
	}
}

func TestAuditLogViewScopeC11EvidenceDomainsAndZeroExistenceOracle(t *testing.T) {
	ctx := t.Context()
	c11EvidenceDomains := []string{"evidence-ref", "extraction-intake"}
	restrictedScopes := []struct {
		scope          planning.ViewScope
		wantCoveredLen int
	}{
		{planning.ViewScopeSpouse, 22},
		{planning.ViewScopeExecutor, 10},
		{planning.ViewScopeEstateAttorney, 10},
		{planning.ViewScopeCPA, 11},
		{planning.ViewScopeInsuranceBroker, 7},
	}

	// Unknown scopes and unknown domains fail closed.
	for _, dom := range c11EvidenceDomains {
		if planning.ScopeAllowsAuditDomain(planning.ViewScope("unknown_role"), dom) {
			t.Fatalf("ScopeAllowsAuditDomain(unknown_role, %q) = true, want false", dom)
		}
		if !planning.ScopeAllowsAuditDomain(planning.ViewScopeFull, dom) {
			t.Fatalf("ScopeAllowsAuditDomain(full, %q) = false, want true", dom)
		}
		for _, rs := range restrictedScopes {
			if planning.ScopeAllowsAuditDomain(rs.scope, dom) {
				t.Fatalf("ScopeAllowsAuditDomain(%q, %q) = true, want false", rs.scope, dom)
			}
		}
	}
	if planning.ScopeAllowsAuditDomain(planning.ViewScopeFull, "nonexistent-c11-domain") {
		t.Fatalf("ScopeAllowsAuditDomain(full, nonexistent-c11-domain) = true, want false")
	}

	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			var rawStore household.Store
			var err error
			if backend == "memory" {
				rawStore = memory.New()
			} else {
				requireSQLite(t)
				rawStore, err = storage.OpenStore(ctx, filepath.Join(t.TempDir(), "c11-viewscope.sqlite"))
				if err != nil {
					t.Fatal(err)
				}
			}
			spy := &scanCountingStore{Store: rawStore}
			h, err := planning.WithStore(spy)
			if err != nil {
				rawStore.Close()
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = h.Close() })

			// Seed mixed-sensitivity C1-A1 baseline records so restricted scopes return realistic non-empty responses.
			seedWorkedCase3AuditHousehold(t, rawStore)

			// Capture baseline JSON under all 5 restricted scopes when 0 C11 evidence rows exist.
			unfilteredBefore := make(map[planning.ViewScope][]byte, len(restrictedScopes))
			probeBefore := make(map[string][]byte, len(restrictedScopes)*len(c11EvidenceDomains))
			for _, rs := range restrictedScopes {
				res, err := h.AuditLog(ctx, planning.AuditLogRequest{ViewScope: rs.scope, Limit: 200})
				if err != nil {
					t.Fatalf("AuditLog(%q empty): %v", rs.scope, err)
				}
				if len(res.CoveredDomains) != rs.wantCoveredLen {
					t.Fatalf("scope %q CoveredDomains len = %d, want %d: %v", rs.scope, len(res.CoveredDomains), rs.wantCoveredLen, res.CoveredDomains)
				}
				raw, _ := json.Marshal(res)
				unfilteredBefore[rs.scope] = raw
				for _, dom := range c11EvidenceDomains {
					keyPart := "ev-canary-1"
					if dom == "extraction-intake" {
						keyPart = "intake-canary-1"
					}
					pRes, err := h.AuditLog(ctx, planning.AuditLogRequest{
						ViewScope: rs.scope,
						TargetRef: &planning.AuditLogTargetRef{Domain: dom, KeyParts: []string{keyPart}},
					})
					if err != nil {
						t.Fatalf("probe(%q, %q empty): %v", rs.scope, dom, err)
					}
					if len(pRes.Entries) != 0 {
						t.Fatalf("probe(%q, %q empty) returned %d entries", rs.scope, dom, len(pRes.Entries))
					}
					pRaw, _ := json.Marshal(pRes)
					probeBefore[string(rs.scope)+"/"+dom] = pRaw
				}
			}

			// Seed C11 evidence-ref and extraction-intake revisions with canary URI, advisor PII, and note strings.
			seedRawAuditRevision(t, rawStore, planning.EvidenceRefRevisionCollection, []string{"ev-canary-1"}, 1,
				storage.EnvelopeStatusActive, "2026-07-01", "2026-07-01T10:00:00Z",
				"alice", "", "prop-ev-canary-1",
				json.RawMessage(`{"id":"ev-canary-1","targetRef":"policy:term-20y","fieldPath":"/coverageAmount","uri":"file:///Users/alex/Private/SecretDeed.pdf","advisor":"attorney@private.example","notes":"CANARY_EXTRACTED_NOTE"}`),
			)
			seedRawAuditRevision(t, rawStore, planning.ExtractionIntakeRevisionCollection, []string{"intake-canary-1"}, 1,
				storage.EnvelopeStatusActive, "2026-07-01", "2026-07-01T11:00:00Z",
				"alice", "", "prop-ev-canary-1",
				json.RawMessage(`{"id":"intake-canary-1","documentRefId":"doc-deed","uri":"file:///Users/alex/Private/SecretDeed.pdf","advisor":"attorney@private.example","notes":"CANARY_EXTRACTED_NOTE"}`),
			)

			// 1. All 5 restricted scopes perform 0 scans of C11 revision collections and return byte-identical JSON
			// (both unfiltered and targeted TargetRef probes) compared to the 0-row baseline.
			for _, rs := range restrictedScopes {
				omitted := planning.ScopePolicyOmittedDomains(rs.scope)
				if !slices.IsSorted(omitted) {
					t.Fatalf("ScopePolicyOmittedDomains(%q) is not sorted: %v", rs.scope, omitted)
				}
				for _, dom := range c11EvidenceDomains {
					if !slices.Contains(omitted, dom) {
						t.Fatalf("ScopePolicyOmittedDomains(%q) missing %q: %v", rs.scope, dom, omitted)
					}
				}
				res, err := h.AuditLog(ctx, planning.AuditLogRequest{ViewScope: rs.scope, Limit: 200})
				if err != nil {
					t.Fatalf("AuditLog(%q populated): %v", rs.scope, err)
				}
				for _, dom := range c11EvidenceDomains {
					if slices.Contains(res.CoveredDomains, dom) {
						t.Fatalf("scope %q CoveredDomains unexpectedly includes %q", rs.scope, dom)
					}
				}
				for _, e := range res.Entries {
					if e.TargetRef.Domain == "evidence-ref" || e.TargetRef.Domain == "extraction-intake" {
						t.Fatalf("scope %q leaked C11 entry: %+v", rs.scope, e)
					}
				}
				raw, _ := json.Marshal(res)
				if !bytes.Equal(unfilteredBefore[rs.scope], raw) {
					t.Fatalf("zero-existence-oracle violated for %q unfiltered AuditLog:\nbefore: %s\nafter:  %s", rs.scope, unfilteredBefore[rs.scope], raw)
				}
				for _, dom := range c11EvidenceDomains {
					keyPart := "ev-canary-1"
					if dom == "extraction-intake" {
						keyPart = "intake-canary-1"
					}
					pRes, err := h.AuditLog(ctx, planning.AuditLogRequest{
						ViewScope: rs.scope,
						TargetRef: &planning.AuditLogTargetRef{Domain: dom, KeyParts: []string{keyPart}},
					})
					if err != nil {
						t.Fatalf("probe(%q, %q populated): %v", rs.scope, dom, err)
					}
					pRaw, _ := json.Marshal(pRes)
					if !bytes.Equal(probeBefore[string(rs.scope)+"/"+dom], pRaw) {
						t.Fatalf("zero-existence-oracle violated for probe(%q, %q):\nbefore: %s\nafter:  %s", rs.scope, dom, probeBefore[string(rs.scope)+"/"+dom], pRaw)
					}
				}
			}

			// Strictly 0 scans of C11 revision collections across all 5 restricted scopes (both unfiltered + targeted probes).
			for _, revCol := range []string{planning.EvidenceRefRevisionCollection, planning.ExtractionIntakeRevisionCollection} {
				if n := spy.count(revCol); n != 0 {
					t.Fatalf("restricted ViewScope AuditLog scanned %s %d times, want 0", revCol, n)
				}
			}

			// 2. ViewScopeFull (28 domains) sees both C11 entries metadata-only with zero canary leakage.
			if len(planning.ScopePolicyOmittedDomains(planning.ViewScopeFull)) != 0 {
				t.Fatalf("ScopePolicyOmittedDomains(full) = %v, want []", planning.ScopePolicyOmittedDomains(planning.ViewScopeFull))
			}
			fullRes, err := h.AuditLog(ctx, planning.AuditLogRequest{ViewScope: planning.ViewScopeFull, Limit: 200})
			if err != nil {
				t.Fatalf("AuditLog(full): %v", err)
			}
			if len(fullRes.CoveredDomains) != 29 {
				t.Fatalf("full CoveredDomains len = %d, want 29: %v", len(fullRes.CoveredDomains), fullRes.CoveredDomains)
			}
			seenC11 := map[string]int{}
			for _, e := range fullRes.Entries {
				if e.TargetRef.Domain == "evidence-ref" || e.TargetRef.Domain == "extraction-intake" {
					seenC11[e.TargetRef.Domain]++
				}
			}
			if seenC11["evidence-ref"] != 1 || seenC11["extraction-intake"] != 1 {
				t.Fatalf("full scope C11 entry counts = %+v, want 1 each", seenC11)
			}
			fullWire, _ := json.Marshal(fullRes)
			for _, canary := range []string{
				"file:///Users/alex/Private/SecretDeed.pdf",
				"attorney@private.example",
				"CANARY_EXTRACTED_NOTE",
			} {
				if strings.Contains(string(fullWire), canary) {
					t.Fatalf("full scope AuditLog leaked canary %q: %s", canary, fullWire)
				}
			}

			// 3. Corrupt/unsupported rows in both C11 revision collections prove restricted scopes NEVER touch them,
			// while ViewScopeFull fails closed.
			corruptRec, err := json.Marshal(storage.RevisionRecord{
				Revision: 1,
				Envelope: `{"schemaVersion":99,"revision":"1","status":"active","effectiveAt":"2026-07-04","recordedAt":"2026-07-04T10:00:00Z","payload":{}}`,
			})
			if err != nil {
				t.Fatal(err)
			}
			if err := rawStore.Update(ctx, func(tx household.Writer) error {
				if err := tx.Put(
					household.Key{Collection: planning.EvidenceRefRevisionCollection, Parts: []string{"ev-corrupt", storage.FormatRevisionKey(1)}},
					corruptRec,
				); err != nil {
					return err
				}
				return tx.Put(
					household.Key{Collection: planning.ExtractionIntakeRevisionCollection, Parts: []string{"intake-corrupt", storage.FormatRevisionKey(1)}},
					corruptRec,
				)
			}); err != nil {
				t.Fatal(err)
			}
			for _, rs := range restrictedScopes {
				if _, err := h.AuditLog(ctx, planning.AuditLogRequest{ViewScope: rs.scope}); err != nil {
					t.Fatalf("restricted scope %q scanned excluded corrupt C11 revision collection: %v", rs.scope, err)
				}
			}
			if _, err := h.AuditLog(ctx, planning.AuditLogRequest{ViewScope: planning.ViewScopeFull}); err == nil {
				t.Fatalf("full scope expected fail-closed error on corrupt C11 revision collection")
			}
		})
	}
}
