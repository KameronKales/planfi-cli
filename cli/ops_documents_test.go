package cli_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/cli"
	"github.com/KameronKales/planfi-cli/planning"
	"github.com/google/jsonschema-go/jsonschema"
)

func init() {
	registerOperationContractSuite("documents", runDocumentsOperationContracts)
}

func runDocumentsOperationContracts(h *contractHarness) {
	t := h.t
	type object = contractObject

	// Seed prerequisite native property so all 10 published document, advisor,
	// freshness, and audit-log samples execute cleanly in dependency order.
	h.run("save-real-estate-property", object{
		"property": object{
			"id":                        "home",
			"name":                      "Elm Street Home",
			"kind":                      "primary_residence",
			"owner":                     "Alex & Ren",
			"purchaseDate":              "2020-05-01",
			"purchasePrice":             object{"currency": "USD", "amount": "550000.00"},
			"primaryResidenceStartDate": "2020-05-01",
			"primaryResidenceEndDate":   "2026-06-01",
		},
	})

	// DocumentRef CRUD reads/writes using published samples.
	h.run("save-document-ref", h.examples["save-document-ref"])
	h.run("get-document-ref", h.examples["get-document-ref"])
	h.run("list-document-refs", h.examples["list-document-refs"])

	// AdvisorContact CRUD reads/writes using published samples.
	h.run("save-advisor-contact", h.examples["save-advisor-contact"])
	h.run("get-advisor-contact", h.examples["get-advisor-contact"])
	h.run("list-advisor-contacts", h.examples["list-advisor-contacts"])

	// CheckDocuments using published sample.
	checkRes := h.run("check-documents", h.examples["check-documents"]).(object)
	if checkRes["complete"] != true || checkRes["asOf"] != "2026-06-15" {
		t.Fatalf("unexpected check-documents result: %+v", checkRes)
	}
	checks := checkRes["checks"].([]any)
	if len(checks) != 1 {
		t.Fatalf("expected 1 check row, got %+v", checks)
	}
	row0 := checks[0].(object)
	if row0["status"] != "current" {
		t.Fatalf("unexpected check-documents row: %+v", row0)
	}

	// AuditLog using published sample (preset-only; scopeMeta omitted for C8 preset parity).
	auditRes := h.run("audit-log", h.examples["audit-log"]).(object)
	entries := auditRes["entries"].([]any)
	if len(entries) != 1 {
		t.Fatalf("expected 1 audit-log entry, got %+v", entries)
	}
	covered := auditRes["coveredDomains"].([]any)
	if len(covered) != 31 {
		t.Fatalf("expected 31 coveredDomains, got %+v", covered)
	}
	if _, hasScopeMeta := auditRes["scopeMeta"]; hasScopeMeta {
		t.Fatalf("preset audit-log should omit scopeMeta, got %+v", auditRes["scopeMeta"])
	}

	// AuditLog with custom VisibilityPolicy/v1 (validates request + ScopeProjectionMeta result against Draft 2020-12 and sdk/go round-trip).
	customAuditRes := h.run("audit-log", object{
		"limit": 10,
		"visibilityPolicy": object{
			"schemaVersion":  1,
			"baseScope":      "cpa",
			"allowDomains":   []any{"evidence-ref"},
			"allowAssetRefs": []any{"property:home"},
			"effectiveRange": object{"from": "2026-01-01T00:00:00Z"},
		},
	}).(object)
	if sm, ok := customAuditRes["scopeMeta"].(object); !ok || sm["viewScope"] != "custom" {
		t.Fatalf("unexpected custom audit-log scopeMeta: %+v", customAuditRes["scopeMeta"])
	} else if digest, ok := sm["policyDigest"].(string); !ok || len(digest) != 64 {
		t.Fatalf("unexpected custom audit-log policyDigest: %+v", sm["policyDigest"])
	}

	// Negative audit-log VisibilityPolicy/v1 and ScopeProjectionMeta/v1 fixtures.
	for _, tc := range []struct {
		name string
		body object
	}{
		{"audit-log custom viewScope input", object{"viewScope": "custom"}},
		{"audit-log simultaneous viewScope+visibilityPolicy", object{"viewScope": "cpa", "visibilityPolicy": object{"schemaVersion": 1, "baseScope": "cpa"}}},
		{"audit-log unknown policy property", object{"visibilityPolicy": object{"schemaVersion": 1, "extra": true}}},
		{"audit-log custom baseScope", object{"visibilityPolicy": object{"schemaVersion": 1, "baseScope": "custom"}}},
	} {
		if err := h.validateRequest("audit-log", tc.body); err == nil {
			t.Errorf("%s: audit-log request schema unexpectedly accepted %+v", tc.name, tc.body)
		}
	}
	for _, tc := range []struct {
		name string
		meta object
	}{
		{"audit-log custom missing policyDigest", object{"viewScope": "custom", "policyOmittedDomains": []any{}, "authorizationBoundaryNotice": planning.ViewScopeAuthorizationBoundaryNotice}},
		{"audit-log preset with policyDigest", object{"viewScope": "cpa", "policyDigest": strings.Repeat("a", 64), "policyOmittedDomains": []any{}, "authorizationBoundaryNotice": planning.ViewScopeAuthorizationBoundaryNotice}},
	} {
		badResult := object{
			"entries":        []any{},
			"coveredDomains": []any{},
			"scopeMeta":      tc.meta,
		}
		if err := h.validateResult("audit-log", badResult); err == nil {
			t.Errorf("%s: audit-log result schema unexpectedly accepted %+v", tc.name, badResult)
		}
	}

	// Archive advisor contact and document ref using published samples.
	h.run("archive-advisor-contact", h.examples["archive-advisor-contact"])
	h.run("archive-document-ref", h.examples["archive-document-ref"])
}

func TestDocumentsOperationsCatalogSchemaAndErrors(t *testing.T) {
	requireSQLite(t)
	cfg := cli.Config{}

	wantAccess := map[string]string{
		"save-document-ref":       "write",
		"get-document-ref":        "read",
		"list-document-refs":      "read",
		"archive-document-ref":    "write",
		"save-advisor-contact":    "write",
		"get-advisor-contact":     "read",
		"list-advisor-contacts":   "read",
		"archive-advisor-contact": "write",
		"check-documents":         "read",
		"audit-log":               "read",
	}

	var catalog []struct {
		Name            string `json:"name"`
		Domain          string `json:"domain"`
		HouseholdAccess string `json:"householdAccess"`
	}
	if err := json.Unmarshal(mustCommand(t, cfg, "", "", "ops", "catalog", "-domain", "documents"), &catalog); err != nil {
		t.Fatal(err)
	}
	if len(catalog) != len(wantAccess) {
		t.Fatalf("documents catalog count = %d, want %d: %+v", len(catalog), len(wantAccess), catalog)
	}
	for _, entry := range catalog {
		if entry.Domain != "documents" {
			t.Errorf("catalog entry %q domain = %q, want documents", entry.Name, entry.Domain)
		}
		if want, ok := wantAccess[entry.Name]; !ok || entry.HouseholdAccess != want {
			t.Errorf("catalog entry %q householdAccess = %q, want %q", entry.Name, entry.HouseholdAccess, want)
		}
	}

	// Verify all 10 published samples are privacy-safe synthetic records.
	for opName := range wantAccess {
		rawSample := string(mustCommand(t, cfg, "", "", "ops", "sample", opName))
		for _, forbidden := range []string{"/Users/", "/home/", `C:\Users\`, "https://", "http://", "@gmail.com"} {
			if strings.Contains(rawSample, forbidden) {
				t.Errorf("sample %q contains forbidden private pattern %q: %s", opName, forbidden, rawSample)
			}
		}
	}

	loadSchema := func(name string) (*jsonschema.Resolved, *jsonschema.Resolved) {
		t.Helper()
		var spec struct {
			RequestSchema jsonschema.Schema `json:"requestSchema"`
			ResultSchema  jsonschema.Schema `json:"resultSchema"`
		}
		if err := json.Unmarshal(mustCommand(t, cfg, "", "", "ops", "schema", name), &spec); err != nil {
			t.Fatalf("schema %s: %v", name, err)
		}
		req, err := spec.RequestSchema.Resolve(nil)
		if err != nil {
			t.Fatalf("resolve requestSchema %s: %v", name, err)
		}
		res, err := spec.ResultSchema.Resolve(nil)
		if err != nil {
			t.Fatalf("resolve resultSchema %s: %v", name, err)
		}
		return req, res
	}

	type object = map[string]any
	saveDocReq, _ := loadSchema("save-document-ref")
	listDocsReq, _ := loadSchema("list-document-refs")
	saveAdvReq, _ := loadSchema("save-advisor-contact")
	checkDocsReq, checkDocsRes := loadSchema("check-documents")
	auditLogReq, auditLogRes := loadSchema("audit-log")
	archiveDocReq, _ := loadSchema("archive-document-ref")

	validSHA := strings.Repeat("a", 64)
	baseDocPayload := func() object {
		return object{
			"id":            "doc-1",
			"kind":          "deed",
			"title":         "Home Deed",
			"uri":           "file:///demo/home-deed.pdf",
			"sha256":        validSHA,
			"effectiveDate": "2026-06-01",
			"linkedRefs":    []any{"property:home"},
		}
	}

	invalidByOp := []struct {
		name   string
		schema *jsonschema.Resolved
		body   object
	}{
		{"doc unknown field", saveDocReq, object{"effectiveAt": "2026-06-01", "payload": baseDocPayload(), "extra": true}},
		{"doc attachment blob field", saveDocReq, object{"effectiveAt": "2026-06-01", "payload": object{"id": "d1", "kind": "deed", "title": "Deed", "uri": "file:///demo/a.pdf", "sha256": validSHA, "effectiveDate": "2026-06-01", "linkedRefs": []any{}, "contentBase64": "AAAA"}}},
		{"doc https uri", saveDocReq, object{"effectiveAt": "2026-06-01", "payload": object{"id": "d1", "kind": "deed", "title": "Deed", "uri": "https://example.invalid/a.pdf", "sha256": validSHA, "effectiveDate": "2026-06-01", "linkedRefs": []any{}}}},
		{"doc remote file authority", saveDocReq, object{"effectiveAt": "2026-06-01", "payload": object{"id": "d1", "kind": "deed", "title": "Deed", "uri": "file://server/share/a.pdf", "sha256": validSHA, "effectiveDate": "2026-06-01", "linkedRefs": []any{}}}},
		{"doc UNC path", saveDocReq, object{"effectiveAt": "2026-06-01", "payload": object{"id": "d1", "kind": "deed", "title": "Deed", "uri": "file:////server/share/a.pdf", "sha256": validSHA, "effectiveDate": "2026-06-01", "linkedRefs": []any{}}}},
		{"doc uppercase sha256", saveDocReq, object{"effectiveAt": "2026-06-01", "payload": object{"id": "d1", "kind": "deed", "title": "Deed", "uri": "file:///demo/a.pdf", "sha256": strings.Repeat("A", 64), "effectiveDate": "2026-06-01", "linkedRefs": []any{}}}},
		{"doc short sha256", saveDocReq, object{"effectiveAt": "2026-06-01", "payload": object{"id": "d1", "kind": "deed", "title": "Deed", "uri": "file:///demo/a.pdf", "sha256": "abcd", "effectiveDate": "2026-06-01", "linkedRefs": []any{}}}},
		{"doc 1040 missing taxYear", saveDocReq, object{"effectiveAt": "2026-06-01", "payload": object{"id": "t1", "kind": "1040", "title": "Return", "uri": "file:///demo/1040.pdf", "sha256": validSHA, "effectiveDate": "2026-06-01", "linkedRefs": []any{}}}},
		{"doc k1 missing taxYear", saveDocReq, object{"effectiveAt": "2026-06-01", "payload": object{"id": "k1", "kind": "k1", "title": "K-1", "uri": "file:///demo/k1.pdf", "sha256": validSHA, "effectiveDate": "2026-06-01", "linkedRefs": []any{}}}},
		{"doc 1099 missing taxYear", saveDocReq, object{"effectiveAt": "2026-06-01", "payload": object{"id": "f1", "kind": "1099", "title": "1099", "uri": "file:///demo/1099.pdf", "sha256": validSHA, "effectiveDate": "2026-06-01", "linkedRefs": []any{}}}},
		{"doc estimated_tax_receipt missing taxYear", saveDocReq, object{"effectiveAt": "2026-06-01", "payload": object{"id": "e1", "kind": "estimated_tax_receipt", "title": "EFTPS", "uri": "file:///demo/est.pdf", "sha256": validSHA, "effectiveDate": "2026-06-01", "linkedRefs": []any{}}}},
		{"doc k1 with poaType", saveDocReq, object{"effectiveAt": "2026-06-01", "payload": object{"id": "k1", "kind": "k1", "title": "K-1", "uri": "file:///demo/k1.pdf", "sha256": validSHA, "effectiveDate": "2026-06-01", "taxYear": 2026, "poaType": "financial", "linkedRefs": []any{}}}},
		{"doc w2 with poaType", saveDocReq, object{"effectiveAt": "2026-06-01", "payload": object{"id": "w1", "kind": "w2", "title": "W-2", "uri": "file:///demo/w2.pdf", "sha256": validSHA, "effectiveDate": "2026-06-01", "taxYear": 2026, "poaType": "financial", "linkedRefs": []any{}}}},
		{"doc deed with taxYear", saveDocReq, object{"effectiveAt": "2026-06-01", "payload": object{"id": "d1", "kind": "deed", "title": "Deed", "uri": "file:///demo/a.pdf", "sha256": validSHA, "effectiveDate": "2026-06-01", "taxYear": 2025, "linkedRefs": []any{}}}},
		{"doc trust with taxYear", saveDocReq, object{"effectiveAt": "2026-06-01", "payload": object{"id": "tr1", "kind": "trust", "title": "Trust", "uri": "file:///demo/t.pdf", "sha256": validSHA, "effectiveDate": "2026-06-01", "taxYear": 2025, "linkedRefs": []any{}}}},
		{"doc poa missing poaType", saveDocReq, object{"effectiveAt": "2026-06-01", "payload": object{"id": "p1", "kind": "poa", "title": "POA", "uri": "file:///demo/poa.pdf", "sha256": validSHA, "effectiveDate": "2026-06-01", "linkedRefs": []any{}}}},
		{"doc deed with poaType", saveDocReq, object{"effectiveAt": "2026-06-01", "payload": object{"id": "d1", "kind": "deed", "title": "Deed", "uri": "file:///demo/a.pdf", "sha256": validSHA, "effectiveDate": "2026-06-01", "poaType": "financial", "linkedRefs": []any{}}}},
		{"doc verifiedAt non-UTC offset", saveDocReq, object{"effectiveAt": "2026-06-01", "payload": object{"id": "d1", "kind": "deed", "title": "Deed", "uri": "file:///demo/a.pdf", "sha256": validSHA, "effectiveDate": "2026-06-01", "verifiedAt": "2026-06-01T15:00:00-04:00", "linkedRefs": []any{}}}},
		{"list-document-refs invalid taxYear", listDocsReq, object{"taxYear": 999}},
		{"check-documents non-core kind k1", checkDocsReq, object{"asOf": "2026-06-15", "requirements": []any{object{"kind": "k1", "linkedRef": "entity:alex", "taxYear": 2026}}}},
		{"archive doc missing expectedRevision", archiveDocReq, object{"id": "doc-1", "effectiveAt": "2026-06-15"}},
		{"advisor bad role", saveAdvReq, object{"effectiveAt": "2026-06-01", "payload": object{"id": "adv-1", "role": "realtor", "name": "Pat", "linkedRefs": []any{}}}},
		{"advisor notes too long", saveAdvReq, object{"effectiveAt": "2026-06-01", "payload": object{"id": "adv-1", "role": "cpa", "name": "Pat", "notes": strings.Repeat("x", 4097), "linkedRefs": []any{}}}},
		{"check-documents empty requirements", checkDocsReq, object{"asOf": "2026-06-15", "requirements": []any{}}},
		{"check-documents non-core kind w2", checkDocsReq, object{"asOf": "2026-06-15", "requirements": []any{object{"kind": "w2", "linkedRef": "entity:alex"}}}},
		{"check-documents 1040 missing taxYear", checkDocsReq, object{"asOf": "2026-06-15", "requirements": []any{object{"kind": "1040", "linkedRef": "entity:alex"}}}},
		{"check-documents poa missing poaType", checkDocsReq, object{"asOf": "2026-06-15", "requirements": []any{object{"kind": "poa", "linkedRef": "entity:alex"}}}},
		{"check-documents result missing with docId", checkDocsRes, object{"asOf": "2026-06-15", "complete": false, "checks": []any{object{"requirement": object{"kind": "deed", "linkedRef": "property:home"}, "status": "missing", "documentIds": []any{"home-deed"}}}}},
		{"audit-log unknown domain", auditLogReq, object{"targetRef": object{"domain": "not-a-domain", "keyParts": []any{"id1"}}}},
		{"audit-log empty keyParts", auditLogReq, object{"targetRef": object{"domain": "document-ref", "keyParts": []any{}}}},
		{"audit-log limit 0", auditLogReq, object{"limit": 0}},
		{"audit-log limit 201", auditLogReq, object{"limit": 201}},
		{"audit-log bad recordedFrom", auditLogReq, object{"recordedFrom": "2026-06-01"}},
		{"audit-log blank proposalId", auditLogReq, object{"proposalId": "   "}},
		{"audit-log custom viewScope input", auditLogReq, object{"viewScope": "custom"}},
		{"audit-log simultaneous viewScope+visibilityPolicy", auditLogReq, object{"viewScope": "cpa", "visibilityPolicy": object{"schemaVersion": 1, "baseScope": "cpa"}}},
		{"audit-log visibilityPolicy unknown key", auditLogReq, object{"visibilityPolicy": object{"schemaVersion": 1, "extra": true}}},
		{"audit-log visibilityPolicy custom baseScope", auditLogReq, object{"visibilityPolicy": object{"schemaVersion": 1, "baseScope": "custom"}}},
		{"audit-log visibilityPolicy empty taxYears", auditLogReq, object{"visibilityPolicy": object{"schemaVersion": 1, "taxYears": []any{}}}},
		{"audit-log visibilityPolicy empty effectiveRange", auditLogReq, object{"visibilityPolicy": object{"schemaVersion": 1, "effectiveRange": object{}}}},
		{"audit-log result custom missing policyDigest", auditLogRes, object{"entries": []any{}, "coveredDomains": []any{}, "scopeMeta": object{"viewScope": "custom", "policyOmittedDomains": []any{}, "authorizationBoundaryNotice": planning.ViewScopeAuthorizationBoundaryNotice}}},
		{"audit-log result preset with policyDigest", auditLogRes, object{"entries": []any{}, "coveredDomains": []any{}, "scopeMeta": object{"viewScope": "cpa", "policyDigest": validSHA, "policyOmittedDomains": []any{}, "authorizationBoundaryNotice": planning.ViewScopeAuthorizationBoundaryNotice}}},
	}
	for _, tc := range invalidByOp {
		if err := tc.schema.Validate(tc.body); err == nil {
			t.Errorf("schema unexpectedly accepted invalid case %q: %+v", tc.name, tc.body)
		}
	}
	for _, validDoc := range []object{
		{"effectiveAt": "2026-06-01", "payload": object{"id": "k1-1", "kind": "k1", "title": "2026 K-1", "uri": "file:///demo/k1.pdf", "sha256": validSHA, "effectiveDate": "2026-06-01", "taxYear": 2026, "linkedRefs": []any{}}},
		{"effectiveAt": "2026-06-01", "payload": object{"id": "f1099-1", "kind": "1099", "title": "2026 1099", "uri": "file:///demo/1099.pdf", "sha256": validSHA, "effectiveDate": "2026-06-01", "taxYear": 2026, "linkedRefs": []any{}}},
		{"effectiveAt": "2026-06-01", "payload": object{"id": "est-1", "kind": "estimated_tax_receipt", "title": "Q1 Receipt", "uri": "file:///demo/est.pdf", "sha256": validSHA, "effectiveDate": "2026-06-01", "taxYear": 2026, "linkedRefs": []any{}}},
		{"effectiveAt": "2026-06-01", "payload": object{"id": "w2-with-yr", "kind": "w2", "title": "2026 W-2", "uri": "file:///demo/w2.pdf", "sha256": validSHA, "effectiveDate": "2026-06-01", "taxYear": 2026, "linkedRefs": []any{}}},
		{"effectiveAt": "2026-06-01", "payload": object{"id": "w2-no-yr", "kind": "w2", "title": "W-2", "uri": "file:///demo/w2.pdf", "sha256": validSHA, "effectiveDate": "2026-06-01", "linkedRefs": []any{}}},
		{"effectiveAt": "2026-06-01", "payload": object{"id": "ci-with-yr", "kind": "capital_improvement", "title": "Roof", "uri": "file:///demo/roof.pdf", "sha256": validSHA, "effectiveDate": "2026-06-01", "taxYear": 2026, "linkedRefs": []any{}}},
	} {
		if err := saveDocReq.Validate(validDoc); err != nil {
			t.Errorf("save-document-ref schema rejected valid DocumentRef/v1.1 request %+v: %v", validDoc, err)
		}
	}
	for _, validList := range []object{
		{},
		{"taxYear": 2026},
		{"linkedRef": "property:home", "taxYear": 2026},
	} {
		if err := listDocsReq.Validate(validList); err != nil {
			t.Errorf("list-document-refs schema rejected valid request %+v: %v", validList, err)
		}
	}
	for _, validAudit := range []object{
		{"proposalId": "prop-2026-01"},
		{"targetRef": object{"domain": "change-proposal", "keyParts": []any{"prop-2026-01"}}},
		{"targetRef": object{"domain": "decision-record", "keyParts": []any{"dec-2026-01"}}},
		{"targetRef": object{"domain": "exception-state", "keyParts": []any{"opp:cash-reserve/2026"}}},
		{"targetRef": object{"domain": "monthly-close", "keyParts": []any{"2026-05"}}},
		{"targetRef": object{"domain": "data-source", "keyParts": []any{"src-agg"}}},
		{"targetRef": object{"domain": "source-record", "keyParts": []any{"src-agg|transactions|ext-1"}}},
		{"targetRef": object{"domain": "sync-coverage", "keyParts": []any{"src-agg|transactions|bank:checking-1"}}},
		{"targetRef": object{"domain": "baseline-plan", "keyParts": []any{"default"}}},
		{"targetRef": object{"domain": "household-goal", "keyParts": []any{"goal-retirement"}}},
		{"targetRef": object{"domain": "household-life-event", "keyParts": []any{"ev-parental-leave"}}},
		{"targetRef": object{"domain": "private-business-k1", "keyParts": []any{"k1-acme-2026"}}},
		{"targetRef": object{"domain": "tax-year-position", "keyParts": []any{"2026"}}},
		{"targetRef": object{"domain": "evidence-ref", "keyParts": []any{"ev-pol-1"}}},
		{"targetRef": object{"domain": "extraction-intake", "keyParts": []any{"intake-pol-1"}}},
		{"targetRef": object{"domain": "standing-authorization", "keyParts": []any{"grant-1"}}},
		{"targetRef": object{"domain": "standing-authorization-usage", "keyParts": []any{"sau-0123456789abcdef0123456789abcdef"}}},
		{"visibilityPolicy": object{"schemaVersion": 1, "baseScope": "cpa", "allowDomains": []any{"evidence-ref"}, "taxYears": []any{2026}, "effectiveRange": object{"from": "2026-01-01", "until": "2026-12-31T23:59:59Z"}}},
	} {
		if err := auditLogReq.Validate(validAudit); err != nil {
			t.Errorf("audit-log schema rejected valid request %+v: %v", validAudit, err)
		}
	}
	if err := auditLogRes.Validate(object{
		"entries":        []any{},
		"coveredDomains": []any{"document-ref"},
		"scopeMeta": object{
			"viewScope":                   "custom",
			"policyDigest":                validSHA,
			"policyOmittedDomains":        []any{"asset-ref-subset"},
			"authorizationBoundaryNotice": planning.ViewScopeAuthorizationBoundaryNotice,
		},
	}); err != nil {
		t.Errorf("audit-log result schema rejected valid custom scopeMeta: %v", err)
	}

	// Read-only DB isolation: calling all 6 read ops on a nonexistent DB must not create the file.
	missingDB := filepath.Join(t.TempDir(), "never-created.sqlite")
	for _, tc := range []struct {
		op   string
		body string
	}{
		{"get-document-ref", `{"id":"home-deed-2026"}`},
		{"list-document-refs", `{}`},
		{"get-advisor-contact", `{"id":"cpa-pat"}`},
		{"list-advisor-contacts", `{}`},
		{"check-documents", `{"asOf":"2026-06-15","requirements":[{"kind":"deed","linkedRef":"property:home"}]}`},
		{"audit-log", `{}`},
	} {
		r, err := command(t, cfg, missingDB, tc.body, "ops", tc.op)
		if err == nil || r.Error == nil {
			t.Fatalf("%s on missing DB unexpectedly succeeded: %+v", tc.op, r)
		}
		if _, statErr := os.Stat(missingDB); !os.IsNotExist(statErr) {
			t.Fatalf("%s created missing DB file: %v", tc.op, statErr)
		}
	}

	// Live JSON CLI error envelopes: already_exists, not_found, revision_conflict, invalid_input + JSON Pointers.
	db := filepath.Join(t.TempDir(), "documents-errors.sqlite")
	mustCommand(t, cfg, db, `{
		"effectiveAt":"2026-06-01",
		"payload":{
			"id":"policy-home-2026",
			"kind":"policy_dec",
			"title":"Homeowners Policy Dec",
			"uri":"file:///demo/home-policy.pdf",
			"sha256":"`+validSHA+`",
			"effectiveDate":"2026-06-01",
			"expiresOn":"2026-06-30",
			"linkedRefs":["policy:home"]
		}
	}`, "ops", "save-document-ref")

	// Duplicate create -> already_exists.
	r, err := command(t, cfg, db, `{
		"effectiveAt":"2026-06-01",
		"payload":{
			"id":"policy-home-2026",
			"kind":"policy_dec",
			"title":"Dup Policy",
			"uri":"file:///demo/home-policy.pdf",
			"sha256":"`+validSHA+`",
			"effectiveDate":"2026-06-01",
			"linkedRefs":["policy:home"]
		}
	}`, "ops", "save-document-ref")
	if err == nil || r.Error == nil || r.Error.Code != "already_exists" {
		t.Fatalf("duplicate save-document-ref = %+v, %v; want already_exists", r, err)
	}

	// Missing get -> not_found.
	r, err = command(t, cfg, db, `{"id":"missing-doc"}`, "ops", "get-document-ref")
	if err == nil || r.Error == nil || r.Error.Code != "not_found" {
		t.Fatalf("missing get-document-ref = %+v, %v; want not_found", r, err)
	}

	// Stale replace -> revision_conflict.
	r, err = command(t, cfg, db, `{
		"effectiveAt":"2026-06-02",
		"expectedRevision":"99",
		"payload":{
			"id":"policy-home-2026",
			"kind":"policy_dec",
			"title":"Updated Policy",
			"uri":"file:///demo/home-policy.pdf",
			"sha256":"`+validSHA+`",
			"effectiveDate":"2026-06-01",
			"linkedRefs":["policy:home"]
		}
	}`, "ops", "save-document-ref")
	if err == nil || r.Error == nil || r.Error.Code != "revision_conflict" {
		t.Fatalf("stale save-document-ref = %+v, %v; want revision_conflict", r, err)
	}

	// Traversal URI -> invalid_input at /payload/uri.
	r, err = command(t, cfg, db, `{
		"effectiveAt":"2026-06-01",
		"payload":{
			"id":"bad-uri",
			"kind":"deed",
			"title":"Bad URI",
			"uri":"file:///demo/../secret.pdf",
			"sha256":"`+validSHA+`",
			"effectiveDate":"2026-06-01",
			"linkedRefs":[]
		}
	}`, "ops", "save-document-ref")
	if err == nil || r.Error == nil || r.Error.Code != "invalid_input" || r.Error.Pointer != "/payload/uri" {
		t.Fatalf("traversal URI = %+v, %v; want invalid_input at /payload/uri", r, err)
	}

	// Malformed audit-log cursor -> invalid_input at /after.
	r, err = command(t, cfg, db, `{"after":"not-valid-base64!!!"}`, "ops", "audit-log")
	if err == nil || r.Error == nil || r.Error.Code != "invalid_input" || r.Error.Pointer != "/after" {
		t.Fatalf("malformed audit-log cursor = %+v, %v; want invalid_input at /after", r, err)
	}

	// Non-core requirement in check-documents -> invalid_input at /requirements/0/kind.
	r, err = command(t, cfg, db, `{"asOf":"2026-06-15","requirements":[{"kind":"w2","linkedRef":"entity:alex"}]}`, "ops", "check-documents")
	if err == nil || r.Error == nil || r.Error.Code != "invalid_input" || r.Error.Pointer != "/requirements/0/kind" {
		t.Fatalf("non-core check-documents = %+v, %v; want invalid_input at /requirements/0/kind", r, err)
	}

	// DocumentRef/v1.1 live CLI save + conjunctive list-document-refs filtering by taxYear and linkedRef.
	mustCommand(t, cfg, db, `{
		"effectiveAt":"2026-04-15",
		"payload":{
			"id":"eftps-q1-2026",
			"kind":"estimated_tax_receipt",
			"title":"2026 Q1 Estimated Tax Receipt",
			"uri":"file:///demo/eftps-q1-2026.pdf",
			"sha256":"`+validSHA+`",
			"effectiveDate":"2026-04-15",
			"taxYear":2026,
			"linkedRefs":["policy:home"]
		}
	}`, "ops", "save-document-ref")
	var filteredDocs []struct {
		Payload struct {
			ID      string `json:"id"`
			Kind    string `json:"kind"`
			TaxYear int    `json:"taxYear"`
		} `json:"payload"`
	}
	if err := json.Unmarshal(mustCommand(t, cfg, db, `{"taxYear":2026,"linkedRef":"policy:home"}`, "ops", "list-document-refs"), &filteredDocs); err != nil {
		t.Fatalf("unmarshal list-document-refs filtered: %v", err)
	}
	if len(filteredDocs) != 1 || filteredDocs[0].Payload.ID != "eftps-q1-2026" || filteredDocs[0].Payload.TaxYear != 2026 {
		t.Fatalf("unexpected filtered list-document-refs result: %+v", filteredDocs)
	}
}

func TestDocumentsOperationsSDKCodegen(t *testing.T) {
	cfg := cli.Config{}

	var tsOut bytes.Buffer
	if err := cfg.Run(t.Context(), []string{"ops", "typescript", "-domain", "documents"}, strings.NewReader(""), &tsOut); err != nil {
		t.Fatalf("ops typescript -domain documents: %v", err)
	}
	tsCode := tsOut.String()
	for _, want := range []string{
		"export interface OperationMap {",
		`"save-document-ref"`,
		`"get-document-ref"`,
		`"list-document-refs"`,
		`"archive-document-ref"`,
		`"save-advisor-contact"`,
		`"get-advisor-contact"`,
		`"list-advisor-contacts"`,
		`"archive-advisor-contact"`,
		`"check-documents"`,
		`"audit-log"`,
		`"unknown_target"`,
		`"estate_attorney"`,
	} {
		if !strings.Contains(tsCode, want) {
			t.Errorf("TypeScript documents domain bundle missing %q", want)
		}
	}

	var pyOut bytes.Buffer
	if err := cfg.Run(t.Context(), []string{"ops", "python", "-domain", "documents"}, strings.NewReader(""), &pyOut); err != nil {
		t.Fatalf("ops python -domain documents: %v", err)
	}
	pyCode := pyOut.String()
	for _, want := range []string{
		"OperationMap",
		`"save-document-ref"`,
		`"get-document-ref"`,
		`"list-document-refs"`,
		`"archive-document-ref"`,
		`"save-advisor-contact"`,
		`"get-advisor-contact"`,
		`"list-advisor-contacts"`,
		`"archive-advisor-contact"`,
		`"check-documents"`,
		`"audit-log"`,
		"CheckDocumentsResult",
		"AuditLogResult",
		"SaveDocumentRefRequest",
		"SaveAdvisorContactRequest",
	} {
		if !strings.Contains(pyCode, want) {
			t.Errorf("Python documents domain bundle missing %q", want)
		}
	}
}

func TestDocumentsOpsAuditLogVisibilityPolicy(t *testing.T) {
	requireSQLite(t)
	ctx := t.Context()
	db := filepath.Join(t.TempDir(), "documents-audit-vis-policy.sqlite")
	cfg := cli.Config{}
	validSHA := strings.Repeat("a", 64)

	// Seed synthetic records via CLI ops: two properties, a deed linked to home,
	// a 2026 tax position, and an evidence-ref targeting property:home.
	mustCommand(t, cfg, db, `{
		"property":{
			"id":"home",
			"name":"Elm Street Home",
			"kind":"primary_residence",
			"owner":"Alex & Ren",
			"purchaseDate":"2020-05-01",
			"purchasePrice":{"currency":"USD","amount":"550000.00"},
			"primaryResidenceStartDate":"2020-05-01",
			"primaryResidenceEndDate":"2026-06-01"
		}
	}`, "ops", "save-real-estate-property")
	mustCommand(t, cfg, db, `{
		"property":{
			"id":"cabin",
			"name":"Lake Cabin",
			"kind":"rental",
			"owner":"Alex & Ren",
			"purchaseDate":"2022-05-01",
			"purchasePrice":{"currency":"USD","amount":"275000.00"},
			"inServiceDate":"2022-05-01"
		}
	}`, "ops", "save-real-estate-property")
	mustCommand(t, cfg, db, `{
		"effectiveAt":"2026-06-01",
		"payload":{
			"id":"home-deed",
			"kind":"deed",
			"title":"Home Deed",
			"uri":"file:///demo/home-deed.pdf",
			"sha256":"`+validSHA+`",
			"effectiveDate":"2026-06-01",
			"linkedRefs":["property:home"]
		}
	}`, "ops", "save-document-ref")
	mustCommand(t, cfg, db, `{
		"effectiveAt":"2026-06-01",
		"payload":{
			"id":"ev-home-price",
			"targetRef":"property:home",
			"fieldPath":"/purchasePrice",
			"value":{"kind":"usd","usd":{"currency":"USD","amount":"550000.00"}},
			"documentRefId":"home-deed",
			"locator":{"pageStart":1,"section":"Settlement"},
			"effectiveDate":"2026-06-01",
			"observedAt":"2026-06-01T10:00:00Z",
			"extractionMethod":"structured_parser",
			"qualityState":"unverified_extraction",
			"verificationStatus":"unverified"
		}
	}`, "ops", "save-evidence-ref")

	// Custom policy allowing evidence-ref opt-in scoped to property:home.
	goReq := planning.AuditLogRequest{
		Limit: 2,
		VisibilityPolicy: &planning.VisibilityPolicy{
			SchemaVersion:  planning.VisibilityPolicySchemaVersion,
			BaseScope:      planning.ViewScopeCPA,
			AllowDomains:   []string{"evidence-ref"},
			AllowAssetRefs: []planning.AssetRef{"property:home"},
		},
	}
	hRO, err := planning.OpenReadOnly(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = hRO.Close() }()
	goRes, err := hRO.AuditLog(ctx, goReq)
	if err != nil {
		t.Fatalf("Go AuditLog(visibilityPolicy): %v", err)
	}
	reqBytes, err := json.Marshal(goReq)
	if err != nil {
		t.Fatal(err)
	}
	cliRaw := mustCommand(t, cfg, db, string(reqBytes), "ops", "audit-log")
	var cliRes planning.AuditLogResult
	if err := json.Unmarshal(cliRaw, &cliRes); err != nil {
		t.Fatalf("unmarshal CLI audit-log: %v", err)
	}
	if !reflect.DeepEqual(goRes, cliRes) {
		t.Fatalf("Go vs CLI audit-log visibilityPolicy mismatch:\ngo:  %+v\ncli: %+v", goRes, cliRes)
	}
	if cliRes.ScopeMeta == nil || cliRes.ScopeMeta.ViewScope != planning.ViewScopeCustom || len(cliRes.ScopeMeta.PolicyDigest) != 64 {
		t.Fatalf("unexpected CLI scopeMeta: %+v", cliRes.ScopeMeta)
	}
	if err := cliRes.Validate(); err != nil {
		t.Fatalf("cliRes.Validate(): %v", err)
	}
	if len(cliRes.Entries) != 2 || cliRes.NextCursor == "" {
		t.Fatalf("expected 2 entries and nextCursor, got len=%d nextCursor=%q", len(cliRes.Entries), cliRes.NextCursor)
	}
	if strings.Contains(string(cliRaw), "cabin") || strings.Contains(string(cliRaw), "file:///demo/home-deed.pdf") {
		t.Fatalf("CLI audit-log leaked excluded property or URI: %s", cliRaw)
	}

	// Replaying the custom-policy cursor under a different policy fails closed at /after.
	replayBody := `{
		"after":"` + cliRes.NextCursor + `",
		"visibilityPolicy":{
			"schemaVersion":1,
			"baseScope":"cpa",
			"allowAssetRefs":["property:home"]
		}
	}`
	rep, err := command(t, cfg, db, replayBody, "ops", "audit-log")
	if err == nil || rep.Error == nil || rep.Error.Code != "invalid_input" || rep.Error.Pointer != "/after" {
		t.Fatalf("expected invalid_input at /after on cross-policy cursor replay, got rep=%+v err=%v", rep, err)
	}

	// Simultaneous viewScope + visibilityPolicy fails closed at /visibilityPolicy.
	rep, err = command(t, cfg, db, `{"viewScope":"cpa","visibilityPolicy":{"schemaVersion":1,"baseScope":"cpa"}}`, "ops", "audit-log")
	if err == nil || rep.Error == nil || rep.Error.Code != "invalid_input" || rep.Error.Pointer != "/visibilityPolicy" {
		t.Fatalf("expected invalid_input at /visibilityPolicy, got rep=%+v err=%v", rep, err)
	}
}
