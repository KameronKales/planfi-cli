package cli_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/cli"
	"github.com/google/jsonschema-go/jsonschema"
)

func init() {
	registerOperationContractSuite("ownership", runOwnershipOperationContracts)
}

func runOwnershipOperationContracts(h *contractHarness) {
	t := h.t
	type object = contractObject

	// Seed prerequisite native property and supporting entities so all 13 published
	// ownership samples execute cleanly in dependency order.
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

	// Execute published save-household-entity sample (alex), plus ren, jo, elm prerequisites.
	h.run("save-household-entity", h.examples["save-household-entity"])
	h.run("save-household-entity", object{
		"effectiveAt": "2026-06-01",
		"payload": object{
			"id":          "ren",
			"kind":        "person",
			"displayName": "Ren Rivera",
		},
	})
	h.run("save-household-entity", object{
		"effectiveAt": "2026-06-01",
		"payload": object{
			"id":          "jo",
			"kind":        "person",
			"displayName": "Jo Rivera",
		},
	})
	h.run("save-household-entity", object{
		"effectiveAt": "2026-06-01",
		"payload": object{
			"id":          "elm",
			"kind":        "trust",
			"displayName": "Elm Family Revocable Trust",
		},
	})

	// Read entity ops using published samples.
	h.run("get-household-entity", h.examples["get-household-entity"])
	h.run("list-household-entities", h.examples["list-household-entities"])

	// Estate instrument ops using published samples.
	h.run("save-estate-instrument", h.examples["save-estate-instrument"])
	h.run("get-estate-instrument", h.examples["get-estate-instrument"])
	h.run("list-estate-instruments", h.examples["list-estate-instruments"])

	// Ownership edge ops using published samples.
	h.run("save-ownership-edge", h.examples["save-ownership-edge"])
	h.run("get-ownership-edge", h.examples["get-ownership-edge"])
	h.run("list-ownership-edges", h.examples["list-ownership-edges"])

	// Audit ownership on pending trust funding (June 1).
	auditRes := h.run("audit-ownership", h.examples["audit-ownership"]).(object)
	if auditRes["complete"] != true || auditRes["assetsReviewed"] != float64(1) {
		t.Fatalf("unexpected audit-ownership result: %+v", auditRes)
	}
	findings := auditRes["findings"].([]any)
	if len(findings) != 1 {
		t.Fatalf("expected 1 pending finding, got %+v", findings)
	}
	f0 := findings[0].(object)
	if f0["ref"] != "property:home" || f0["code"] != "pending_trust_retitling" || f0["path"] != "/currentTitling" {
		t.Fatalf("unexpected finding: %+v", f0)
	}

	// Archive edge, then instrument, then entity using published samples.
	h.run("archive-ownership-edge", h.examples["archive-ownership-edge"])
	h.run("archive-estate-instrument", h.examples["archive-estate-instrument"])
	h.run("archive-household-entity", h.examples["archive-household-entity"])
}

func TestOwnershipOperationsCatalogSchemaAndErrors(t *testing.T) {
	requireSQLite(t)
	cfg := cli.Config{}

	wantAccess := map[string]string{
		"save-household-entity":     "write",
		"get-household-entity":      "read",
		"list-household-entities":   "read",
		"archive-household-entity":  "write",
		"save-estate-instrument":    "write",
		"get-estate-instrument":     "read",
		"list-estate-instruments":   "read",
		"archive-estate-instrument": "write",
		"save-ownership-edge":       "write",
		"get-ownership-edge":        "read",
		"list-ownership-edges":      "read",
		"archive-ownership-edge":    "write",
		"audit-ownership":           "read",
	}

	var catalog []struct {
		Name            string `json:"name"`
		Domain          string `json:"domain"`
		HouseholdAccess string `json:"householdAccess"`
	}
	if err := json.Unmarshal(mustCommand(t, cfg, "", "", "ops", "catalog", "-domain", "ownership"), &catalog); err != nil {
		t.Fatal(err)
	}
	if len(catalog) != len(wantAccess) {
		t.Fatalf("ownership catalog count = %d, want %d: %+v", len(catalog), len(wantAccess), catalog)
	}
	for _, entry := range catalog {
		if entry.Domain != "ownership" {
			t.Errorf("catalog entry %q domain = %q, want ownership", entry.Name, entry.Domain)
		}
		if want, ok := wantAccess[entry.Name]; !ok || entry.HouseholdAccess != want {
			t.Errorf("catalog entry %q householdAccess = %q, want %q", entry.Name, entry.HouseholdAccess, want)
		}
	}

	// Load resolved schemas for negative validation checks.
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
	saveEntityReq, _ := loadSchema("save-household-entity")
	saveInstReq, _ := loadSchema("save-estate-instrument")
	saveEdgeReq, _ := loadSchema("save-ownership-edge")
	getEdgeReq, _ := loadSchema("get-ownership-edge")
	_, auditResSchema := loadSchema("audit-ownership")

	invalidByOp := []struct {
		name   string
		schema *jsonschema.Resolved
		body   object
	}{
		{"entity unknown field", saveEntityReq, object{"effectiveAt": "2026-06-01", "payload": object{"id": "a", "kind": "person", "displayName": "A"}, "extra": true}},
		{"entity bad kind", saveEntityReq, object{"effectiveAt": "2026-06-01", "payload": object{"id": "a", "kind": "joint", "displayName": "A"}}},
		{"entity bad date", saveEntityReq, object{"effectiveAt": "2026/06/01", "payload": object{"id": "a", "kind": "person", "displayName": "A"}}},
		{"entity leading whitespace id", saveEntityReq, object{"effectiveAt": "2026-06-01", "payload": object{"id": " a", "kind": "person", "displayName": "A"}}},
		{"instrument guardian missing wardRef", saveInstReq, object{"effectiveAt": "2026-06-01", "payload": object{"id": "w1", "kind": "will", "subjectRefs": []any{"entity:alex"}, "appointments": []any{object{"role": "guardian", "entityRef": "entity:jo", "priority": 1}}}}},
		{"instrument executor with wardRef", saveInstReq, object{"effectiveAt": "2026-06-01", "payload": object{"id": "w1", "kind": "will", "subjectRefs": []any{"entity:alex"}, "appointments": []any{object{"role": "executor", "entityRef": "entity:jo", "priority": 1, "wardRef": "entity:kit"}}}}},
		{"instrument trust with 2 subjectRefs", saveInstReq, object{"effectiveAt": "2026-06-01", "payload": object{"id": "t1", "kind": "revocable_trust", "subjectRefs": []any{"entity:elm", "entity:oak"}, "appointments": []any{}}}},
		{"instrument trust with executor role", saveInstReq, object{"effectiveAt": "2026-06-01", "payload": object{"id": "t1", "kind": "revocable_trust", "subjectRefs": []any{"entity:elm"}, "appointments": []any{object{"role": "executor", "entityRef": "entity:alex", "priority": 1}}}}},
		{"instrument priority 0", saveInstReq, object{"effectiveAt": "2026-06-01", "payload": object{"id": "p1", "kind": "fin_poa", "subjectRefs": []any{"entity:alex"}, "appointments": []any{object{"role": "agent", "entityRef": "entity:ren", "priority": 0}}}}},
		{"edge entity prefix in assetRef", saveEdgeReq, object{"effectiveAt": "2026-06-01", "payload": object{"assetRef": "entity:alex", "currentTitling": object{"kind": "individual", "holderRefs": []any{"entity:alex"}}, "targetTitling": object{"kind": "individual", "holderRefs": []any{"entity:alex"}}, "fundingStatus": "intentionally_outside", "owners": []any{object{"entityRef": "entity:alex", "bps": 10000}}}}},
		{"edge lowercase percent escape", saveEdgeReq, object{"effectiveAt": "2026-06-01", "payload": object{"assetRef": "account:A%3ab", "currentTitling": object{"kind": "individual", "holderRefs": []any{"entity:alex"}}, "targetTitling": object{"kind": "individual", "holderRefs": []any{"entity:alex"}}, "fundingStatus": "intentionally_outside", "owners": []any{object{"entityRef": "entity:alex", "bps": 10000}}}}},
		{"edge bps 0", saveEdgeReq, object{"effectiveAt": "2026-06-01", "payload": object{"assetRef": "policy:life", "currentTitling": object{"kind": "individual", "holderRefs": []any{"entity:alex"}}, "targetTitling": object{"kind": "individual", "holderRefs": []any{"entity:alex"}}, "fundingStatus": "intentionally_outside", "owners": []any{object{"entityRef": "entity:alex", "bps": 0}}}}},
		{"edge bps 10001", saveEdgeReq, object{"effectiveAt": "2026-06-01", "payload": object{"assetRef": "policy:life", "currentTitling": object{"kind": "individual", "holderRefs": []any{"entity:alex"}}, "targetTitling": object{"kind": "individual", "holderRefs": []any{"entity:alex"}}, "fundingStatus": "intentionally_outside", "owners": []any{object{"entityRef": "entity:alex", "bps": 10001}}}}},
		{"edge ugma missing custodianRef", saveEdgeReq, object{"effectiveAt": "2026-06-01", "payload": object{"assetRef": "policy:life", "currentTitling": object{"kind": "ugma", "holderRefs": []any{"entity:kit"}}, "targetTitling": object{"kind": "ugma", "holderRefs": []any{"entity:kit"}}, "fundingStatus": "intentionally_outside", "owners": []any{object{"entityRef": "entity:kit", "bps": 10000}}}}},
		{"edge joint with 1 holder", saveEdgeReq, object{"effectiveAt": "2026-06-01", "payload": object{"assetRef": "policy:life", "currentTitling": object{"kind": "joint", "holderRefs": []any{"entity:alex"}}, "targetTitling": object{"kind": "joint", "holderRefs": []any{"entity:alex"}}, "fundingStatus": "intentionally_outside", "owners": []any{object{"entityRef": "entity:alex", "bps": 10000}}}}},
		{"edge funded with non-trust current", saveEdgeReq, object{"effectiveAt": "2026-06-01", "payload": object{"assetRef": "policy:life", "currentTitling": object{"kind": "individual", "holderRefs": []any{"entity:alex"}}, "targetTitling": object{"kind": "trust", "holderRefs": []any{"entity:elm"}}, "fundingStatus": "funded", "owners": []any{object{"entityRef": "entity:alex", "bps": 10000}}}}},
		{"edge not_applicable with primary shares", saveEdgeReq, object{"effectiveAt": "2026-06-01", "payload": object{"assetRef": "policy:life", "currentTitling": object{"kind": "individual", "holderRefs": []any{"entity:alex"}}, "targetTitling": object{"kind": "individual", "holderRefs": []any{"entity:alex"}}, "fundingStatus": "intentionally_outside", "owners": []any{object{"entityRef": "entity:alex", "bps": 10000}}, "beneficiaries": object{"applicability": "not_applicable", "primary": []any{object{"entityRef": "entity:ren", "bps": 10000}}}}}},
		{"get edge raw colon", getEdgeReq, object{"assetRef": "account:A:B"}},
		{"audit bad finding code", auditResSchema, object{"complete": false, "assetsReviewed": 1, "findings": []any{object{"ref": "property:home", "code": "unknown_code", "path": ""}}}},
		{"audit bad finding path", auditResSchema, object{"complete": false, "assetsReviewed": 1, "findings": []any{object{"ref": "property:home", "code": "pending_trust_retitling", "path": "no-leading-slash"}}}},
	}
	for _, tc := range invalidByOp {
		if err := tc.schema.Validate(tc.body); err == nil {
			t.Errorf("schema unexpectedly accepted invalid case %q: %+v", tc.name, tc.body)
		}
	}

	// Read-only DB isolation: calling read ops on a nonexistent DB must not create the file.
	missingDB := filepath.Join(t.TempDir(), "never-created.sqlite")
	for _, tc := range []struct {
		op   string
		body string
	}{
		{"list-household-entities", `{}`},
		{"get-household-entity", `{"id":"alex"}`},
		{"list-estate-instruments", `{}`},
		{"get-estate-instrument", `{"id":"elm-trust-2026"}`},
		{"list-ownership-edges", `{}`},
		{"get-ownership-edge", `{"assetRef":"property:home"}`},
		{"audit-ownership", `{}`},
	} {
		r, err := command(t, cfg, missingDB, tc.body, "ops", tc.op)
		if err == nil || r.Error == nil {
			t.Fatalf("%s on missing DB unexpectedly succeeded: %+v", tc.op, r)
		}
		if _, statErr := os.Stat(missingDB); !os.IsNotExist(statErr) {
			t.Fatalf("%s created missing DB file: %v", tc.op, statErr)
		}
	}

	// Live JSON CLI error envelopes: already_exists, not_found, revision_conflict, invalid_input + JSON Pointer.
	db := filepath.Join(t.TempDir(), "ownership-errors.sqlite")
	mustCommand(t, cfg, db, `{"effectiveAt":"2026-06-01","payload":{"id":"alex","kind":"person","displayName":"Alex Rivera"}}`, "ops", "save-household-entity")

	// Duplicate create -> already_exists
	r, err := command(t, cfg, db, `{"effectiveAt":"2026-06-01","payload":{"id":"alex","kind":"person","displayName":"Alex Rivera"}}`, "ops", "save-household-entity")
	if err == nil || r.Error == nil || r.Error.Code != "already_exists" {
		t.Fatalf("duplicate save-household-entity = %+v, %v; want already_exists", r, err)
	}

	// Missing get -> not_found
	r, err = command(t, cfg, db, `{"id":"missing"}`, "ops", "get-household-entity")
	if err == nil || r.Error == nil || r.Error.Code != "not_found" {
		t.Fatalf("missing get-household-entity = %+v, %v; want not_found", r, err)
	}

	// Stale replace -> revision_conflict
	r, err = command(t, cfg, db, `{"effectiveAt":"2026-06-02","expectedRevision":"99","payload":{"id":"alex","kind":"person","displayName":"Alex Updated"}}`, "ops", "save-household-entity")
	if err == nil || r.Error == nil || r.Error.Code != "revision_conflict" {
		t.Fatalf("stale save-household-entity = %+v, %v; want revision_conflict", r, err)
	}

	// Invalid bps sum (9999) -> invalid_input with exact JSON Pointer /payload/owners
	r, err = command(t, cfg, db, `{
		"effectiveAt":"2026-06-01",
		"payload":{
			"assetRef":"policy:life-1",
			"currentTitling":{"kind":"individual","holderRefs":["entity:alex"]},
			"targetTitling":{"kind":"individual","holderRefs":["entity:alex"]},
			"fundingStatus":"intentionally_outside",
			"owners":[{"entityRef":"entity:alex","bps":9999}]
		}
	}`, "ops", "save-ownership-edge")
	if err == nil || r.Error == nil || r.Error.Code != "invalid_input" || r.Error.Pointer != "/payload/owners" {
		t.Fatalf("9999 bps save-ownership-edge = %+v, %v; want invalid_input at /payload/owners", r, err)
	}

	// Invalid AssetRef in get-ownership-edge -> invalid_input at /assetRef
	r, err = command(t, cfg, db, `{"assetRef":"entity:alex"}`, "ops", "get-ownership-edge")
	if err == nil || r.Error == nil || r.Error.Code != "invalid_input" || r.Error.Pointer != "/assetRef" {
		t.Fatalf("entity ref get-ownership-edge = %+v, %v; want invalid_input at /assetRef", r, err)
	}
}

func TestOwnershipOperationsSDKCodegen(t *testing.T) {
	cfg := cli.Config{}

	var tsOut bytes.Buffer
	if err := cfg.Run(t.Context(), []string{"ops", "typescript", "-domain", "ownership"}, strings.NewReader(""), &tsOut); err != nil {
		t.Fatalf("ops typescript -domain ownership: %v", err)
	}
	tsCode := tsOut.String()
	for _, want := range []string{
		"export interface OperationMap {",
		`"save-household-entity"`,
		`"get-household-entity"`,
		`"list-household-entities"`,
		`"archive-household-entity"`,
		`"save-estate-instrument"`,
		`"get-estate-instrument"`,
		`"list-estate-instruments"`,
		`"archive-estate-instrument"`,
		`"save-ownership-edge"`,
		`"get-ownership-edge"`,
		`"list-ownership-edges"`,
		`"archive-ownership-edge"`,
		`"audit-ownership"`,
		`"pending_trust_retitling"`,
		`"individual_designation_recorded"`,
	} {
		if !strings.Contains(tsCode, want) {
			t.Errorf("TypeScript ownership domain bundle missing %q", want)
		}
	}

	var pyOut bytes.Buffer
	if err := cfg.Run(t.Context(), []string{"ops", "python", "-domain", "ownership"}, strings.NewReader(""), &pyOut); err != nil {
		t.Fatalf("ops python -domain ownership: %v", err)
	}
	pyCode := pyOut.String()
	for _, want := range []string{
		"OperationMap",
		`"save-household-entity"`,
		`"list-household-entities"`,
		`"save-estate-instrument"`,
		`"list-estate-instruments"`,
		`"save-ownership-edge"`,
		`"list-ownership-edges"`,
		`"audit-ownership"`,
		"AuditOwnershipResult",
		"SaveOwnershipEdgeRequest",
	} {
		if !strings.Contains(pyCode, want) {
			t.Errorf("Python ownership domain bundle missing %q", want)
		}
	}
}
