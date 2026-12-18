package cli_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/cli"
	"github.com/google/jsonschema-go/jsonschema"
)

func init() {
	registerOperationContractSuite("other_assets", runOtherAssetsOperationContracts)
}

func runOtherAssetsOperationContracts(h *contractHarness) {
	t := h.t
	type object = contractObject

	// Seed a C2 DocumentRef so documentRefIds linkage can be exercised.
	h.run("save-document-ref", object{
		"effectiveAt": "2026-06-01",
		"payload": object{
			"id":            "llc-k1-2026",
			"kind":          "statement",
			"title":         "Family Holdings LLC K-1",
			"uri":           "file:///demo/llc-k1-2026.pdf",
			"sha256":        strings.Repeat("a", 64),
			"effectiveDate": "2026-06-01",
			"linkedRefs":    []any{},
		},
	})

	// Exercise published samples for save/get/list/archive.
	saved := h.run("save-other-asset", h.examples["save-other-asset"]).(object)
	if saved["status"] != "active" || saved["revision"] != "1" {
		t.Fatalf("unexpected save-other-asset result: %+v", saved)
	}
	h.run("get-other-asset", h.examples["get-other-asset"])
	listed := h.run("list-other-assets", h.examples["list-other-assets"]).([]any)
	if len(listed) != 1 {
		t.Fatalf("expected 1 listed private_business asset, got %+v", listed)
	}

	// Explicit $0.00 valuation and documentRefIds linkage.
	h.run("save-other-asset", object{
		"effectiveAt": "2026-06-02",
		"payload": object{
			"id":             "boat-1",
			"kind":           "boat",
			"name":           "Lake Skiff",
			"valuationUsd":   object{"currency": "USD", "amount": "0.00"},
			"valuedAsOf":     "2026-06-02",
			"documentRefIds": []any{"llc-k1-2026"},
		},
	})

	// Unvalued asset (both valuationUsd and valuedAsOf omitted).
	h.run("save-other-asset", object{
		"effectiveAt": "2026-06-03",
		"payload": object{
			"id":          "note-1",
			"kind":        "note",
			"name":        "Family Promissory Note",
			"custodyNote": "Signed original held in fireproof safe.",
		},
	})

	allListed := h.run("list-other-assets", object{}).([]any)
	if len(allListed) != 3 {
		t.Fatalf("expected 3 listed other assets, got %+v", allListed)
	}

	// Archive using published sample.
	archived := h.run("archive-other-asset", h.examples["archive-other-asset"]).(object)
	if archived["status"] != "tombstoned" || archived["revision"] != "2" {
		t.Fatalf("unexpected archive-other-asset result: %+v", archived)
	}
}

func TestOtherAssetsOperationsCatalogSchemaAndErrors(t *testing.T) {
	requireSQLite(t)
	cfg := cli.Config{}

	wantAccess := map[string]string{
		"save-other-asset":    "write",
		"get-other-asset":     "read",
		"list-other-assets":   "read",
		"archive-other-asset": "write",
	}

	var catalog []struct {
		Name            string `json:"name"`
		Domain          string `json:"domain"`
		HouseholdAccess string `json:"householdAccess"`
	}
	if err := json.Unmarshal(mustCommand(t, cfg, "", "", "ops", "catalog", "-domain", "brokerage"), &catalog); err != nil {
		t.Fatal(err)
	}
	found := map[string]string{}
	for _, entry := range catalog {
		if _, ok := wantAccess[entry.Name]; ok {
			if entry.Domain != "brokerage" {
				t.Errorf("catalog entry %q domain = %q, want brokerage", entry.Name, entry.Domain)
			}
			found[entry.Name] = entry.HouseholdAccess
		}
	}
	for name, want := range wantAccess {
		if got, ok := found[name]; !ok || got != want {
			t.Errorf("catalog entry %q access = %q (found=%v), want %q", name, got, ok, want)
		}
	}

	// Verify all 4 published samples are privacy-safe synthetic records.
	for opName := range wantAccess {
		rawSample := string(mustCommand(t, cfg, "", "", "ops", "sample", opName))
		for _, forbidden := range []string{"/Users/", "/home/", `C:\Users\`, "@gmail.com"} {
			if strings.Contains(rawSample, forbidden) {
				t.Errorf("sample %q contains forbidden pattern %q: %s", opName, forbidden, rawSample)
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
	saveReq, _ := loadSchema("save-other-asset")
	getReq, _ := loadSchema("get-other-asset")
	listReq, _ := loadSchema("list-other-assets")
	archiveReq, _ := loadSchema("archive-other-asset")

	invalidCases := []struct {
		name   string
		schema *jsonschema.Resolved
		body   object
	}{
		{"unknown top-level field", saveReq, object{"effectiveAt": "2026-06-01", "payload": object{"id": "a1", "kind": "vehicle", "name": "Car"}, "extra": true}},
		{"unknown secret seedPhrase field", saveReq, object{"effectiveAt": "2026-06-01", "payload": object{"id": "a1", "kind": "crypto_custody", "name": "Vault", "seedPhrase": "none"}}},
		{"invalid uppercase id", saveReq, object{"effectiveAt": "2026-06-01", "payload": object{"id": "BadID", "kind": "vehicle", "name": "Car"}}},
		{"invalid kind", saveReq, object{"effectiveAt": "2026-06-01", "payload": object{"id": "a1", "kind": "real_estate", "name": "House"}}},
		{"blank name", saveReq, object{"effectiveAt": "2026-06-01", "payload": object{"id": "a1", "kind": "vehicle", "name": "   "}}},
		{"valuationUsd without valuedAsOf", saveReq, object{"effectiveAt": "2026-06-01", "payload": object{"id": "a1", "kind": "vehicle", "name": "Car", "valuationUsd": object{"currency": "USD", "amount": "100.00"}}}},
		{"valuedAsOf without valuationUsd", saveReq, object{"effectiveAt": "2026-06-01", "payload": object{"id": "a1", "kind": "vehicle", "name": "Car", "valuedAsOf": "2026-06-01"}}},
		{"negative valuationUsd", saveReq, object{"effectiveAt": "2026-06-01", "payload": object{"id": "a1", "kind": "vehicle", "name": "Car", "valuationUsd": object{"currency": "USD", "amount": "-1.00"}, "valuedAsOf": "2026-06-01"}}},
		{"negative costBasisUsd", saveReq, object{"effectiveAt": "2026-06-01", "payload": object{"id": "a1", "kind": "vehicle", "name": "Car", "costBasisUsd": object{"currency": "USD", "amount": "-1.00"}}}},
		{"duplicate documentRefIds", saveReq, object{"effectiveAt": "2026-06-01", "payload": object{"id": "a1", "kind": "vehicle", "name": "Car", "documentRefIds": []any{"d1", "d1"}}}},
		{"custodyNote too long", saveReq, object{"effectiveAt": "2026-06-01", "payload": object{"id": "a1", "kind": "vehicle", "name": "Car", "custodyNote": strings.Repeat("x", 2049)}}},
		{"get invalid id", getReq, object{"id": "BAD"}},
		{"list invalid kind", listReq, object{"kind": "stock"}},
		{"archive missing expectedRevision", archiveReq, object{"id": "a1", "effectiveAt": "2026-06-15"}},
		{"archive zero expectedRevision", archiveReq, object{"id": "a1", "effectiveAt": "2026-06-15", "expectedRevision": "0"}},
	}
	for _, tc := range invalidCases {
		if err := tc.schema.Validate(tc.body); err == nil {
			t.Errorf("schema unexpectedly accepted invalid case %q: %+v", tc.name, tc.body)
		}
	}

	// Read-only DB isolation: calling read ops on a nonexistent DB must not create the file.
	missingDB := filepath.Join(t.TempDir(), "never-created.sqlite")
	for _, tc := range []struct {
		op, body string
	}{
		{"get-other-asset", `{"id":"llc-1"}`},
		{"list-other-assets", `{}`},
	} {
		r, err := command(t, cfg, missingDB, tc.body, "ops", tc.op)
		if err == nil || r.Error == nil {
			t.Fatalf("%s on missing DB unexpectedly succeeded: %+v", tc.op, r)
		}
		if _, statErr := os.Stat(missingDB); !os.IsNotExist(statErr) {
			t.Fatalf("%s created missing DB file: %v", tc.op, statErr)
		}
	}

	// Live CLI JSON error envelopes: secret rejection (F-2), already_exists, not_found, revision_conflict.
	db := filepath.Join(t.TempDir(), "other-assets-errors.sqlite")
	mustCommand(t, cfg, db, `{
		"effectiveAt":"2026-06-01",
		"payload":{
			"id":"hw-vault",
			"kind":"crypto_custody",
			"name":"Hardware Multisig Vault",
			"custodyNote":"2-of-3 hardware signers; steel backup locations documented in estate binder."
		}
	}`, "ops", "save-other-asset")

	// BIP-39 12-word test phrase must fail closed with sanitized message (zero secret echo).
	bip39 := "abandon ability able about above absent absorb abstract absurd abuse access accident"
	r, err := command(t, cfg, db, `{
		"effectiveAt":"2026-06-01",
		"payload":{
			"id":"bad-bip39",
			"kind":"crypto_custody",
			"name":"Leaked Seed",
			"custodyNote":"`+bip39+`"
		}
	}`, "ops", "save-other-asset")
	if err == nil || r.Error == nil || r.Error.Code != "invalid_input" || r.Error.Pointer != "/payload/custodyNote" {
		t.Fatalf("BIP-39 rejection = %+v (err=%v), want invalid_input at /payload/custodyNote", r.Error, err)
	}
	if strings.Contains(r.Error.Message, "abandon") || strings.Contains(r.Error.Message, "accident") {
		t.Fatalf("BIP-39 error message echoed rejected words: %q", r.Error.Message)
	}

	// Raw 0x 256-bit hex private key must fail closed with sanitized message.
	hexKey := "0x" + strings.Repeat("ab", 32)
	r, err = command(t, cfg, db, `{
		"effectiveAt":"2026-06-01",
		"payload":{
			"id":"bad-hex",
			"kind":"crypto_custody",
			"name":"Leaked Hex",
			"custodyNote":"key `+hexKey+`"
		}
	}`, "ops", "save-other-asset")
	if err == nil || r.Error == nil || r.Error.Code != "invalid_input" || r.Error.Pointer != "/payload/custodyNote" {
		t.Fatalf("hex key rejection = %+v (err=%v), want invalid_input at /payload/custodyNote", r.Error, err)
	}
	if strings.Contains(r.Error.Message, strings.Repeat("ab", 8)) {
		t.Fatalf("hex key error message echoed rejected token: %q", r.Error.Message)
	}

	// Duplicate create -> already_exists.
	r, err = command(t, cfg, db, `{
		"effectiveAt":"2026-06-02",
		"payload":{"id":"hw-vault","kind":"crypto_custody","name":"Dup"}
	}`, "ops", "save-other-asset")
	if err == nil || r.Error == nil || r.Error.Code != "already_exists" {
		t.Fatalf("duplicate create = %+v (err=%v), want already_exists", r.Error, err)
	}

	// Stale revision -> revision_conflict.
	r, err = command(t, cfg, db, `{
		"id":"hw-vault",
		"effectiveAt":"2026-06-02",
		"expectedRevision":"99"
	}`, "ops", "archive-other-asset")
	if err == nil || r.Error == nil || r.Error.Code != "revision_conflict" {
		t.Fatalf("stale archive = %+v (err=%v), want revision_conflict", r.Error, err)
	}

	// Missing asset -> not_found.
	r, err = command(t, cfg, db, `{"id":"missing-asset"}`, "ops", "get-other-asset")
	if err == nil || r.Error == nil || r.Error.Code != "not_found" {
		t.Fatalf("missing get = %+v (err=%v), want not_found", r.Error, err)
	}

	// Verify none of the rejected writes persisted.
	var remaining []struct {
		Payload struct {
			ID string `json:"id"`
		} `json:"payload"`
	}
	if err := json.Unmarshal(mustCommand(t, cfg, db, `{}`, "ops", "list-other-assets"), &remaining); err != nil {
		t.Fatal(err)
	}
	if len(remaining) != 1 || remaining[0].Payload.ID != "hw-vault" {
		t.Fatalf("unexpected persisted assets after rejected writes: %+v", remaining)
	}
}
