package cli_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/cli"
	"github.com/KameronKales/planfi-cli/planning"
	"github.com/google/jsonschema-go/jsonschema"
)

func init() {
	registerOperationContractSuite("risk", runRiskOperationContracts)
}

func runRiskOperationContracts(h *contractHarness) {
	t := h.t
	type object = contractObject

	// Seed C1 person entities referenced by published insurance policy samples.
	for _, person := range []struct{ id, name string }{
		{"alex", "Alex Example"},
		{"sam", "Sam Example"},
	} {
		h.run("save-household-entity", object{
			"effectiveAt": "2026-06-01",
			"payload": object{
				"id":          person.id,
				"kind":        "person",
				"displayName": person.name,
			},
		})
	}

	// Seed a C2 DocumentRef and recurring Budget expense so policy linkages validate end-to-end.
	h.run("save-document-ref", object{
		"effectiveAt": "2026-06-01",
		"payload": object{
			"id":            "term-life-dec-2026",
			"kind":          "policy_dec",
			"title":         "Term Life Declarations 2026",
			"uri":           "file:///demo/term-life-dec-2026.pdf",
			"sha256":        strings.Repeat("b", 64),
			"effectiveDate": "2026-06-01",
			"linkedRefs":    []any{},
		},
	})
	h.run("save-entry", object{
		"entry": object{
			"id":        "term-life-premium",
			"name":      "Term Life Annual Premium",
			"kind":      "expense",
			"category":  "insurance",
			"frequency": "annual",
			"startDate": "2026-01-01",
			"amount":    object{"currency": "USD", "amount": "960.00"},
		},
	})

	// 1. Exercise published samples for save/get/list.
	saved := h.run("save-insurance-policy", h.examples["save-insurance-policy"]).(object)
	if saved["status"] != "active" || saved["revision"] != "1" {
		t.Fatalf("unexpected save-insurance-policy result: %+v", saved)
	}
	h.run("get-insurance-policy", h.examples["get-insurance-policy"])
	listed := h.run("list-insurance-policies", h.examples["list-insurance-policies"]).([]any)
	if len(listed) != 1 {
		t.Fatalf("expected 1 listed term_life portable policy, got %+v", listed)
	}

	// 2. Save an employer-sponsored disability policy and an umbrella policy with links.
	h.run("save-insurance-policy", object{
		"effectiveAt": "2026-06-02",
		"payload": object{
			"id":                "ltd-employer",
			"kind":              "disability",
			"carrier":           "Example Group Benefits",
			"policyNumber":      "GRP-LTD-88",
			"employerSponsored": true,
			"insuredEntityId":   "alex",
			"ownerEntityId":     "alex",
			"coverageAmount":    object{"currency": "USD", "amount": "96000.00"},
			"deductible":        object{"currency": "USD", "amount": "0.00"},
			"annualPremium":     object{"currency": "USD", "amount": "0.00"},
			"renewalDate":       "2026-06-01",
		},
	})
	h.run("save-insurance-policy", object{
		"effectiveAt": "2026-06-02",
		"payload": object{
			"id":                "umbrella-1",
			"kind":              "umbrella",
			"carrier":           "Example Excess Mutual",
			"policyNumber":      "UMB-2026-01",
			"employerSponsored": false,
			"insuredEntityId":   "alex",
			"ownerEntityId":     "alex",
			"linkedExpenseId":   "term-life-premium",
			"coverageAmount":    object{"currency": "USD", "amount": "1000000.00"},
			"deductible":        object{"currency": "USD", "amount": "0.00"},
			"annualPremium":     object{"currency": "USD", "amount": "425.00"},
			"renewalDate":       "2026-06-01",
			"documentRefIds":    []any{"term-life-dec-2026"},
		},
	})

	allListed := h.run("list-insurance-policies", object{}).([]any)
	if len(allListed) != 3 {
		t.Fatalf("expected 3 listed policies, got %+v", allListed)
	}
	empListed := h.run("list-insurance-policies", object{"employerSponsored": true}).([]any)
	if len(empListed) != 1 {
		t.Fatalf("expected 1 employerSponsored policy, got %+v", empListed)
	}

	// 3. Exercise published sample for assess-household-risk.
	risk := h.run("assess-household-risk", h.examples["assess-household-risk"]).(object)
	if risk["asOf"] != "2026-06-15" {
		t.Fatalf("unexpected assess-household-risk asOf: %+v", risk["asOf"])
	}
	if _, hasMandate := risk["mandateApplied"]; hasMandate {
		t.Fatalf("expected mandateApplied omitted when no mandate exists: %+v", risk)
	}
	for _, validReq := range []object{
		{"asOf": "2026-06-15", "minUmbrellaCoverageRatioBps": 0},
		{"asOf": "2026-06-15", "minUmbrellaCoverageRatioBps": 15000},
		{"asOf": "2026-06-15", "minUmbrellaCoverageRatioBps": 100000},
	} {
		if err := h.validateRequest("assess-household-risk", validReq); err != nil {
			t.Fatalf("assess-household-risk request schema rejected %+v: %v", validReq, err)
		}
	}
	for _, badReq := range []object{
		{"asOf": "2026-06-15", "minUmbrellaCoverageRatioBps": -1},
		{"asOf": "2026-06-15", "minUmbrellaCoverageRatioBps": 100001},
		{"asOf": "2026-06-15", "minUmbrellaCoverageRatioBps": nil},
	} {
		if err := h.validateRequest("assess-household-risk", badReq); err == nil {
			t.Fatalf("assess-household-risk request schema accepted invalid %+v", badReq)
		}
	}
	riskWithMandate := object{}
	for k, v := range risk {
		riskWithMandate[k] = v
	}
	riskWithMandate["mandateApplied"] = object{
		"revision":       "1",
		"effectiveAt":    "2026-06-01",
		"hydratedFields": []any{"minUmbrellaCoverageRatioBps", "singleStockThresholdBps"},
	}
	if err := h.validateResult("assess-household-risk", riskWithMandate); err != nil {
		t.Fatalf("assess-household-risk result schema rejected valid mandateApplied: %v", err)
	}
	for _, badMandate := range []object{
		{"revision": "1", "effectiveAt": "2026-06-01", "hydratedFields": []any{}},
		{"revision": "1", "effectiveAt": "2026-06-01", "hydratedFields": []any{"reserveFloor"}},
		{"revision": "0", "effectiveAt": "2026-06-01", "hydratedFields": []any{"singleStockThresholdBps"}},
		{"revision": "1", "effectiveAt": "2026-06-01", "hydratedFields": []any{"singleStockThresholdBps"}, "extra": true},
	} {
		riskWithMandate["mandateApplied"] = badMandate
		if err := h.validateResult("assess-household-risk", riskWithMandate); err == nil {
			t.Fatalf("assess-household-risk result schema accepted malformed mandateApplied %+v", badMandate)
		}
	}

	// 4. Archive using published sample.
	archived := h.run("archive-insurance-policy", h.examples["archive-insurance-policy"]).(object)
	if archived["status"] != "tombstoned" || archived["revision"] != "2" {
		t.Fatalf("unexpected archive-insurance-policy result: %+v", archived)
	}
}

func TestRiskOperationsCatalogSchemaAndErrors(t *testing.T) {
	requireSQLite(t)
	cfg := cli.Config{}

	wantAccess := map[string]string{
		"archive-insurance-policy": "write",
		"assess-household-risk":    "read",
		"get-insurance-policy":     "read",
		"list-insurance-policies":  "read",
		"save-insurance-policy":    "write",
	}

	var catalog []struct {
		Name            string `json:"name"`
		Domain          string `json:"domain"`
		HouseholdAccess string `json:"householdAccess"`
	}
	if err := json.Unmarshal(mustCommand(t, cfg, "", "", "ops", "catalog", "-domain", "risk"), &catalog); err != nil {
		t.Fatal(err)
	}
	if len(catalog) != len(wantAccess) {
		t.Fatalf("risk catalog len = %d, want %d: %+v", len(catalog), len(wantAccess), catalog)
	}
	for _, entry := range catalog {
		if entry.Domain != "risk" {
			t.Errorf("catalog entry %q domain = %q, want risk", entry.Name, entry.Domain)
		}
		if want, ok := wantAccess[entry.Name]; !ok || entry.HouseholdAccess != want {
			t.Errorf("catalog entry %q access = %q, want %q", entry.Name, entry.HouseholdAccess, want)
		}
	}

	// Verify all 5 published samples are privacy-safe synthetic records.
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
	saveReq, _ := loadSchema("save-insurance-policy")
	getReq, _ := loadSchema("get-insurance-policy")
	listReq, _ := loadSchema("list-insurance-policies")
	archiveReq, _ := loadSchema("archive-insurance-policy")
	assessReq, _ := loadSchema("assess-household-risk")

	basePolicy := func() object {
		return object{
			"id":                "pol-1",
			"kind":              "umbrella",
			"carrier":           "Example Mutual",
			"policyNumber":      "UMB-001",
			"employerSponsored": false,
			"insuredEntityId":   "alex",
			"ownerEntityId":     "alex",
			"coverageAmount":    object{"currency": "USD", "amount": "1000000.00"},
			"deductible":        object{"currency": "USD", "amount": "0.00"},
			"annualPremium":     object{"currency": "USD", "amount": "400.00"},
			"renewalDate":       "2026-06-01",
		}
	}
	withPolicy := func(mutate func(p object)) object {
		p := basePolicy()
		mutate(p)
		return object{"effectiveAt": "2026-06-01", "payload": p}
	}

	invalidCases := []struct {
		name   string
		schema *jsonschema.Resolved
		body   object
	}{
		{"unknown top-level field", saveReq, object{"effectiveAt": "2026-06-01", "payload": basePolicy(), "extra": true}},
		{"missing employerSponsored", saveReq, withPolicy(func(p object) { delete(p, "employerSponsored") })},
		{"invalid kind", saveReq, withPolicy(func(p object) { p["kind"] = "flood" })},
		{"uppercase slug id", saveReq, withPolicy(func(p object) { p["id"] = "BadPolicyID" })},
		{"term_life missing termEndDate", saveReq, withPolicy(func(p object) { p["kind"] = "term_life" })},
		{"perm_life with termEndDate", saveReq, withPolicy(func(p object) { p["kind"] = "perm_life"; p["termEndDate"] = "2040-01-01" })},
		{"zero coverageAmount", saveReq, withPolicy(func(p object) { p["coverageAmount"] = object{"currency": "USD", "amount": "0.00"} })},
		{"negative deductible", saveReq, withPolicy(func(p object) { p["deductible"] = object{"currency": "USD", "amount": "-1.00"} })},
		{"negative annualPremium", saveReq, withPolicy(func(p object) { p["annualPremium"] = object{"currency": "USD", "amount": "-0.01"} })},
		{"invalid linkedAssetRef prefix", saveReq, withPolicy(func(p object) { p["linkedAssetRef"] = "entity:alex" })},
		{"beneficiary bps zero", saveReq, withPolicy(func(p object) { p["beneficiaries"] = object{"primary": []any{object{"entityId": "sam", "bps": 0}}} })},
		{"beneficiary bps over 10000", saveReq, withPolicy(func(p object) { p["beneficiaries"] = object{"primary": []any{object{"entityId": "sam", "bps": 10001}}} })},
		{"beneficiaries empty primary", saveReq, withPolicy(func(p object) { p["beneficiaries"] = object{"primary": []any{}} })},
		{"duplicate documentRefIds", saveReq, withPolicy(func(p object) { p["documentRefIds"] = []any{"d1", "d1"} })},
		{"get invalid id", getReq, object{"id": "BAD"}},
		{"list invalid kind", listReq, object{"kind": "pet"}},
		{"list non-bool employerSponsored", listReq, object{"employerSponsored": "true"}},
		{"archive missing expectedRevision", archiveReq, object{"id": "pol-1", "effectiveAt": "2026-06-15"}},
		{"archive zero expectedRevision", archiveReq, object{"id": "pol-1", "effectiveAt": "2026-06-15", "expectedRevision": "0"}},
		{"assess missing asOf", assessReq, object{}},
		{"assess unknown field", assessReq, object{"asOf": "2026-06-15", "extra": 1}},
		{"assess invalid realEstateMarketValues key", assessReq, object{"asOf": "2026-06-15", "realEstateMarketValues": object{"BadKey": object{"currency": "USD", "amount": "100.00"}}}},
		{"assess zero umbrellaStepUsd", assessReq, object{"asOf": "2026-06-15", "umbrellaStepUsd": object{"currency": "USD", "amount": "0.00"}}},
		{"assess zero baselineMonthlySpendUsd", assessReq, object{"asOf": "2026-06-15", "baselineMonthlySpendUsd": object{"currency": "USD", "amount": "0.00"}}},
		{"assess singleStockThresholdBps 0", assessReq, object{"asOf": "2026-06-15", "singleStockThresholdBps": 0}},
		{"assess employerEquityThresholdBps 10001", assessReq, object{"asOf": "2026-06-15", "employerEquityThresholdBps": 10001}},
		{"assess targetRunwayMonths 37", assessReq, object{"asOf": "2026-06-15", "targetRunwayMonths": 37}},
		{"assess discretionaryReductionBps 10000", assessReq, object{"asOf": "2026-06-15", "discretionaryReductionBps": 10000}},
		{"assess minUmbrellaCoverageRatioBps -1", assessReq, object{"asOf": "2026-06-15", "minUmbrellaCoverageRatioBps": -1}},
		{"assess minUmbrellaCoverageRatioBps 100001", assessReq, object{"asOf": "2026-06-15", "minUmbrellaCoverageRatioBps": 100001}},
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
		{"get-insurance-policy", `{"id":"pol-1"}`},
		{"list-insurance-policies", `{}`},
		{"assess-household-risk", `{"asOf":"2026-06-15"}`},
	} {
		r, err := command(t, cfg, missingDB, tc.body, "ops", tc.op)
		if err == nil || r.Error == nil {
			t.Fatalf("%s on missing DB unexpectedly succeeded: %+v", tc.op, r)
		}
		if _, statErr := os.Stat(missingDB); !os.IsNotExist(statErr) {
			t.Fatalf("%s created missing DB file: %v", tc.op, statErr)
		}
	}

	// Live CLI JSON error envelopes: secret rejection, bad bps sum, already_exists, revision_conflict, not_found.
	db := filepath.Join(t.TempDir(), "risk-errors.sqlite")
	mustCommand(t, cfg, db, `{"effectiveAt":"2026-06-01","payload":{"id":"alex","kind":"person","displayName":"Alex Example"}}`, "ops", "save-household-entity")
	mustCommand(t, cfg, db, `{"effectiveAt":"2026-06-01","payload":{"id":"sam","kind":"person","displayName":"Sam Example"}}`, "ops", "save-household-entity")

	validCreate := `{
		"effectiveAt":"2026-06-01",
		"payload":{
			"id":"umb-1",
			"kind":"umbrella",
			"carrier":"Example Excess Mutual",
			"policyNumber":"UMB-2026-01",
			"employerSponsored":false,
			"insuredEntityId":"alex",
			"ownerEntityId":"alex",
			"coverageAmount":{"currency":"USD","amount":"1000000.00"},
			"deductible":{"currency":"USD","amount":"0.00"},
			"annualPremium":{"currency":"USD","amount":"425.00"},
			"renewalDate":"2026-06-01"
		}
	}`
	mustCommand(t, cfg, db, validCreate, "ops", "save-insurance-policy")

	// Secret material in policyNumber fails closed with zero secret echo.
	hexSecret := "0x" + strings.Repeat("ab", 32)
	r, err := command(t, cfg, db, `{
		"effectiveAt":"2026-06-01",
		"payload":{
			"id":"bad-secret",
			"kind":"umbrella",
			"carrier":"Example Mutual",
			"policyNumber":"`+hexSecret+`",
			"employerSponsored":false,
			"insuredEntityId":"alex",
			"ownerEntityId":"alex",
			"coverageAmount":{"currency":"USD","amount":"1000000.00"},
			"deductible":{"currency":"USD","amount":"0.00"},
			"annualPremium":{"currency":"USD","amount":"400.00"},
			"renewalDate":"2026-06-01"
		}
	}`, "ops", "save-insurance-policy")
	if err == nil || r.Error == nil || r.Error.Code != "invalid_input" || r.Error.Pointer != "/payload/policyNumber" {
		t.Fatalf("secret rejection = %+v (err=%v), want invalid_input at /payload/policyNumber", r.Error, err)
	}
	if strings.Contains(r.Error.Message, strings.Repeat("ab", 8)) {
		t.Fatalf("secret rejection echoed secret material: %q", r.Error.Message)
	}

	// Beneficiary bps summing to 9999 fails closed.
	r, err = command(t, cfg, db, `{
		"effectiveAt":"2026-06-01",
		"payload":{
			"id":"bad-bps",
			"kind":"term_life",
			"carrier":"Example Mutual",
			"policyNumber":"TL-9999",
			"employerSponsored":false,
			"insuredEntityId":"alex",
			"ownerEntityId":"alex",
			"coverageAmount":{"currency":"USD","amount":"1000000.00"},
			"deductible":{"currency":"USD","amount":"0.00"},
			"annualPremium":{"currency":"USD","amount":"900.00"},
			"renewalDate":"2026-06-01",
			"termEndDate":"2036-06-01",
			"beneficiaries":{"primary":[{"entityId":"sam","bps":9999}]}
		}
	}`, "ops", "save-insurance-policy")
	if err == nil || r.Error == nil || r.Error.Code != "invalid_input" || r.Error.Pointer != "/payload/beneficiaries/primary" {
		t.Fatalf("bad bps rejection = %+v (err=%v), want invalid_input at /payload/beneficiaries/primary", r.Error, err)
	}

	// Duplicate create -> already_exists.
	r, err = command(t, cfg, db, validCreate, "ops", "save-insurance-policy")
	if err == nil || r.Error == nil || r.Error.Code != "already_exists" {
		t.Fatalf("duplicate create = %+v (err=%v), want already_exists", r.Error, err)
	}

	// Stale archive revision -> revision_conflict.
	r, err = command(t, cfg, db, `{"id":"umb-1","effectiveAt":"2026-06-15","expectedRevision":"99"}`, "ops", "archive-insurance-policy")
	if err == nil || r.Error == nil || r.Error.Code != "revision_conflict" {
		t.Fatalf("stale archive = %+v (err=%v), want revision_conflict", r.Error, err)
	}

	// Missing policy -> not_found.
	r, err = command(t, cfg, db, `{"id":"missing-policy"}`, "ops", "get-insurance-policy")
	if err == nil || r.Error == nil || r.Error.Code != "not_found" {
		t.Fatalf("missing get = %+v (err=%v), want not_found", r.Error, err)
	}

	// Verify none of the rejected writes persisted.
	var remaining []struct {
		Payload struct {
			ID string `json:"id"`
		} `json:"payload"`
	}
	if err := json.Unmarshal(mustCommand(t, cfg, db, `{}`, "ops", "list-insurance-policies"), &remaining); err != nil {
		t.Fatal(err)
	}
	if len(remaining) != 1 || remaining[0].Payload.ID != "umb-1" {
		t.Fatalf("unexpected persisted policies after rejected writes: %+v", remaining)
	}
}

func TestAssessHouseholdRiskMandateHydrationCLI(t *testing.T) {
	requireSQLite(t)
	db := filepath.Join(t.TempDir(), "risk-mandate.sqlite")
	cfg := cli.Config{}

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
	reqSchema, resSchema := loadSchema("assess-household-risk")

	// Seed a brokerage account with 9% ACME ($9,000 of $100,000) + $91,000 VTI.
	mustCommand(t, cfg, db, `{
		"account": {
			"id": "taxable-main",
			"name": "Taxable Main",
			"kind": "brokerage",
			"owners": ["Alex"],
			"institution": "Example",
			"asOf": "2026-06-01",
			"balance": {"status": "known", "value": {"currency": "USD", "amount": "100000.00"}},
			"holdings": [
				{"name": "Acme Corp", "symbol": "ACME", "assetClass": "us_equity", "value": {"currency": "USD", "amount": "9000.00"}},
				{"name": "Total Market", "symbol": "VTI", "assetClass": "us_equity", "value": {"currency": "USD", "amount": "91000.00"}}
			]
		}
	}`, "ops", "save-investment-account")

	// Mode 1: No mandate -> defaults 1000 bps single stock, 10000 bps umbrella ratio, mandateApplied omitted.
	baseReq := `{"asOf":"2026-06-15","netWorthOverrideUsd":{"currency":"USD","amount":"1000000.00"}}`
	var baseReqAny any
	if err := json.Unmarshal([]byte(baseReq), &baseReqAny); err != nil {
		t.Fatal(err)
	}
	if err := reqSchema.Validate(baseReqAny); err != nil {
		t.Fatalf("base request schema: %v", err)
	}
	baseRaw := mustCommand(t, cfg, db, baseReq, "ops", "assess-household-risk")
	var baseAny map[string]any
	if err := json.Unmarshal(baseRaw, &baseAny); err != nil {
		t.Fatal(err)
	}
	if err := resSchema.Validate(baseAny); err != nil {
		t.Fatalf("base result schema: %v", err)
	}
	if _, hasMandate := baseAny["mandateApplied"]; hasMandate {
		t.Fatalf("expected mandateApplied omitted without mandate: %s", baseRaw)
	}
	var baseRes planning.AssessHouseholdRiskResult
	if err := json.Unmarshal(baseRaw, &baseRes); err != nil {
		t.Fatal(err)
	}
	if baseRes.Concentration.SingleStockThresholdBps != 1000 {
		t.Fatalf("baseline singleStockThresholdBps = %d, want 1000", baseRes.Concentration.SingleStockThresholdBps)
	}
	if rec, ok := baseRes.Umbrella.RecommendedCoverageUSD.Value(); !ok || rec.Cents() != 100_000_000 {
		t.Fatalf("baseline umbrella recommended = %+v, want $1,000,000.00", baseRes.Umbrella.RecommendedCoverageUSD)
	}

	// Save active mandate effective 2026-06-01 with maxSingleStockBps=800 and minUmbrellaCoverageRatioBps=15000 (1.50x -> $2M stepped).
	h, err := planning.Open(t.Context(), db)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.SaveHouseholdMandate(context.Background(), planning.SaveHouseholdMandateRequest{
		EffectiveAt: "2026-06-01",
		Payload: planning.HouseholdMandate{
			CashReserveFloor:    planning.USDFromCents(20_000_00),
			CashReserveTarget:   planning.USDFromCents(30_000_00),
			MonthlyInvestTarget: planning.USDFromCents(2_500_00),
			AllocationTargets: []planning.MandateAllocationTarget{
				{AssetClass: "us_equity", TargetBps: 7000, BandBps: 500},
				{AssetClass: "bonds", TargetBps: 3000, BandBps: 500},
			},
			MaxSingleStockBps:           800,
			MinUmbrellaCoverageRatioBps: 15000,
			TaxPriorityOrder:            []string{planning.TaxPriorityEmergencyCash},
			AlertMaterialityUSD:         planning.USDFromCents(500_00),
			FamilyPriorities:            []string{},
		},
	}); err != nil {
		_ = h.Close()
		t.Fatal(err)
	}
	if err := h.Close(); err != nil {
		t.Fatal(err)
	}

	// Mode 2: Active mandate as of 2026-06-15 -> hydrates both fields and validates against schema.
	hydRaw := mustCommand(t, cfg, db, baseReq, "ops", "assess-household-risk")
	var hydAny map[string]any
	if err := json.Unmarshal(hydRaw, &hydAny); err != nil {
		t.Fatal(err)
	}
	if err := resSchema.Validate(hydAny); err != nil {
		t.Fatalf("hydrated result schema: %v", err)
	}
	var hydRes planning.AssessHouseholdRiskResult
	if err := json.Unmarshal(hydRaw, &hydRes); err != nil {
		t.Fatal(err)
	}
	if hydRes.MandateApplied == nil || hydRes.MandateApplied.Revision != "1" || hydRes.MandateApplied.EffectiveAt != "2026-06-01" ||
		!slices.Equal(hydRes.MandateApplied.HydratedFields, []string{"minUmbrellaCoverageRatioBps", "singleStockThresholdBps"}) {
		t.Fatalf("unexpected mandateApplied: %+v", hydRes.MandateApplied)
	}
	if hydRes.Concentration.SingleStockThresholdBps != 800 {
		t.Fatalf("hydrated singleStockThresholdBps = %d, want 800", hydRes.Concentration.SingleStockThresholdBps)
	}
	if rec, ok := hydRes.Umbrella.RecommendedCoverageUSD.Value(); !ok || rec.Cents() != 200_000_000 {
		t.Fatalf("hydrated umbrella recommended = %+v, want $2,000,000.00", hydRes.Umbrella.RecommendedCoverageUSD)
	}

	// Mode 3: Explicit overrides (including 0) -> honors 100%, omits mandateApplied.
	overrideReq := `{"asOf":"2026-06-15","netWorthOverrideUsd":{"currency":"USD","amount":"1000000.00"},"singleStockThresholdBps":2000,"minUmbrellaCoverageRatioBps":0}`
	var overrideReqAny any
	if err := json.Unmarshal([]byte(overrideReq), &overrideReqAny); err != nil {
		t.Fatal(err)
	}
	if err := reqSchema.Validate(overrideReqAny); err != nil {
		t.Fatalf("override request schema: %v", err)
	}
	overrideRaw := mustCommand(t, cfg, db, overrideReq, "ops", "assess-household-risk")
	var overrideAny map[string]any
	if err := json.Unmarshal(overrideRaw, &overrideAny); err != nil {
		t.Fatal(err)
	}
	if err := resSchema.Validate(overrideAny); err != nil {
		t.Fatalf("override result schema: %v", err)
	}
	if _, hasMandate := overrideAny["mandateApplied"]; hasMandate {
		t.Fatalf("expected mandateApplied omitted on full explicit override: %s", overrideRaw)
	}
	var overrideRes planning.AssessHouseholdRiskResult
	if err := json.Unmarshal(overrideRaw, &overrideRes); err != nil {
		t.Fatal(err)
	}
	if overrideRes.Concentration.SingleStockThresholdBps != 2000 {
		t.Fatalf("override singleStockThresholdBps = %d, want 2000", overrideRes.Concentration.SingleStockThresholdBps)
	}
	if overrideRes.Umbrella.Status != planning.RiskStatusNotApplicable {
		t.Fatalf("override umbrella status = %q, want not_applicable", overrideRes.Umbrella.Status)
	}
}
