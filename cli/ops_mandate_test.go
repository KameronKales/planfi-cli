package cli_test

import (
	"bytes"
	"context"
	"crypto/sha256"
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
	registerOperationContractSuite("mandate", runMandateOperationContracts)
}

func runMandateOperationContracts(h *contractHarness) {
	t := h.t
	type object = contractObject

	// 1. Save singleton mandate using published sample -> active revision 1.
	saved := h.run("save-household-mandate", h.examples["save-household-mandate"]).(object)
	if saved["status"] != "active" || saved["revision"] != "1" {
		t.Fatalf("unexpected save-household-mandate result: %+v", saved)
	}

	// 2. Get mandate using published bi-temporal sample and empty current-state request {}.
	gotAsOf := h.run("get-household-mandate", h.examples["get-household-mandate"]).(object)
	if gotAsOf["status"] != "active" || gotAsOf["revision"] != "1" {
		t.Fatalf("unexpected get-household-mandate(asOf) result: %+v", gotAsOf)
	}
	gotCurrent := h.run("get-household-mandate", object{}).(object)
	if gotCurrent["status"] != "active" || gotCurrent["revision"] != "1" {
		t.Fatalf("unexpected get-household-mandate({}) result: %+v", gotCurrent)
	}

	// 3. Evaluate mandate using published sample -> 5 rules, complete result.
	evalRes := h.run("evaluate-mandate", h.examples["evaluate-mandate"]).(object)
	if evalRes["asOf"] != "2026-06-15" || evalRes["mandateRevision"] != "1" {
		t.Fatalf("unexpected evaluate-mandate result: %+v", evalRes)
	}
	rules, ok := evalRes["rules"].([]any)
	if !ok || len(rules) != planning.MandateRuleCount {
		t.Fatalf("evaluate-mandate rules len = %d, want %d", len(rules), planning.MandateRuleCount)
	}

	// 4. Archive mandate using published sample -> tombstoned revision 2.
	archived := h.run("archive-household-mandate", h.examples["archive-household-mandate"]).(object)
	if archived["status"] != "tombstoned" || archived["revision"] != "2" {
		t.Fatalf("unexpected archive-household-mandate result: %+v", archived)
	}
}

func TestMandateOperationsCatalogSchemaAndErrors(t *testing.T) {
	requireSQLite(t)
	cfg := cli.Config{}

	// 1. Verify catalog counts include mandate operations (at least 178 canonical ops via -exclude-deprecated,
	//    plus 7 deprecated aliases in the full catalog) and exact mandate domain membership/access tags.
	var canonicalCatalog []struct {
		Name            string `json:"name"`
		Domain          string `json:"domain"`
		HouseholdAccess string `json:"householdAccess"`
	}
	if err := json.Unmarshal(mustCommand(t, cfg, "", "", "ops", "catalog", "-exclude-deprecated"), &canonicalCatalog); err != nil {
		t.Fatal(err)
	}
	if len(canonicalCatalog) < 178 {
		t.Fatalf("canonical catalog (-exclude-deprecated) len = %d, want >= 178", len(canonicalCatalog))
	}
	var fullCatalog []struct {
		Name            string `json:"name"`
		Domain          string `json:"domain"`
		HouseholdAccess string `json:"householdAccess"`
	}
	if err := json.Unmarshal(mustCommand(t, cfg, "", "", "ops", "catalog"), &fullCatalog); err != nil {
		t.Fatal(err)
	}
	if len(fullCatalog) != len(canonicalCatalog)+7 {
		t.Fatalf("full catalog len = %d, want %d (%d canonical + 7 deprecated aliases)", len(fullCatalog), len(canonicalCatalog)+7, len(canonicalCatalog))
	}

	wantAccess := map[string]string{
		"archive-household-mandate": "write",
		"evaluate-mandate":          "read",
		"get-household-mandate":     "read",
		"save-household-mandate":    "write",
	}
	var mandateCatalog []struct {
		Name            string `json:"name"`
		Domain          string `json:"domain"`
		HouseholdAccess string `json:"householdAccess"`
	}
	if err := json.Unmarshal(mustCommand(t, cfg, "", "", "ops", "catalog", "-domain", "mandate"), &mandateCatalog); err != nil {
		t.Fatal(err)
	}
	if len(mandateCatalog) != len(wantAccess) {
		t.Fatalf("mandate catalog len = %d, want %d: %+v", len(mandateCatalog), len(wantAccess), mandateCatalog)
	}
	for _, entry := range mandateCatalog {
		if entry.Domain != "mandate" {
			t.Errorf("catalog entry %q domain = %q, want mandate", entry.Name, entry.Domain)
		}
		if want, ok := wantAccess[entry.Name]; !ok || entry.HouseholdAccess != want {
			t.Errorf("catalog entry %q access = %q, want %q", entry.Name, entry.HouseholdAccess, want)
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
	saveReq, _ := loadSchema("save-household-mandate")
	getReq, _ := loadSchema("get-household-mandate")
	archiveReq, _ := loadSchema("archive-household-mandate")
	evalReq, _ := loadSchema("evaluate-mandate")

	basePayload := func() object {
		return object{
			"cashReserveFloor":    object{"currency": "USD", "amount": "30000.00"},
			"cashReserveTarget":   object{"currency": "USD", "amount": "45000.00"},
			"monthlyInvestTarget": object{"currency": "USD", "amount": "2500.00"},
			"allocationTargets": []any{
				object{"assetClass": "bonds", "targetBps": 4000, "bandBps": 500},
				object{"assetClass": "us_equity", "targetBps": 6000, "bandBps": 500},
			},
			"maxSingleStockBps":           1000,
			"minUmbrellaCoverageRatioBps": 10000,
			"taxPriorityOrder":            []any{"emergency_cash", "401k_match", "hsa"},
			"alertMaterialityUsd":         object{"currency": "USD", "amount": "500.00"},
			"familyPriorities":            []any{},
		}
	}

	// Valid requests pass Draft 2020-12 requestSchema.
	if err := saveReq.Validate(object{"effectiveAt": "2026-06-01", "payload": basePayload()}); err != nil {
		t.Fatalf("saveReq rejected valid request: %v", err)
	}
	if err := getReq.Validate(object{}); err != nil {
		t.Fatalf("getReq rejected empty object: %v", err)
	}
	if err := getReq.Validate(object{"asOf": "2026-06-15"}); err != nil {
		t.Fatalf("getReq rejected valid asOf: %v", err)
	}
	if err := archiveReq.Validate(object{"effectiveAt": "2026-06-30", "expectedRevision": "1"}); err != nil {
		t.Fatalf("archiveReq rejected valid request: %v", err)
	}
	if err := evalReq.Validate(object{
		"asOf":                      "2026-06-15",
		"month":                     "2026-05",
		"accountIds":                []any{"taxable-main"},
		"realEstateMarketValues":    object{"main-home": object{"currency": "USD", "amount": "650000.00"}},
		"netWorthOverrideUsd":       object{"currency": "USD", "amount": "1200000.00"},
		"symbolPrices":              object{"ACME": object{"currency": "USD", "amount": "150.25"}},
		"employerSymbols":           []any{"ACME"},
		"excludeDiversifiedSymbols": []any{"VTI"},
		"liquidCashOverrideUsd":     object{"currency": "USD", "amount": "45000.00"},
	}); err != nil {
		t.Fatalf("evalReq rejected valid full request: %v", err)
	}

	// Negative Draft 2020-12 schema checks: unknown fields, bad bps, bad enum tokens, bad dates, null arrays.
	saveNegativeCases := []struct {
		name string
		req  object
	}{
		{
			name: "unknown top-level field",
			req:  object{"effectiveAt": "2026-06-01", "payload": basePayload(), "extra": true},
		},
		{
			name: "unknown payload field",
			req: func() object {
				p := basePayload()
				p["rogue"] = 1
				return object{"effectiveAt": "2026-06-01", "payload": p}
			}(),
		},
		{
			name: "invalid assetClass token",
			req: func() object {
				p := basePayload()
				p["allocationTargets"] = []any{object{"assetClass": "crypto", "targetBps": 10000, "bandBps": 500}}
				return object{"effectiveAt": "2026-06-01", "payload": p}
			}(),
		},
		{
			name: "targetBps above 10000",
			req: func() object {
				p := basePayload()
				p["allocationTargets"] = []any{object{"assetClass": "us_equity", "targetBps": 10001, "bandBps": 500}}
				return object{"effectiveAt": "2026-06-01", "payload": p}
			}(),
		},
		{
			name: "maxSingleStockBps zero",
			req: func() object {
				p := basePayload()
				p["maxSingleStockBps"] = 0
				return object{"effectiveAt": "2026-06-01", "payload": p}
			}(),
		},
		{
			name: "minUmbrellaCoverageRatioBps above 100000",
			req: func() object {
				p := basePayload()
				p["minUmbrellaCoverageRatioBps"] = 100001
				return object{"effectiveAt": "2026-06-01", "payload": p}
			}(),
		},
		{
			name: "invalid taxPriorityOrder token",
			req: func() object {
				p := basePayload()
				p["taxPriorityOrder"] = []any{"emergency_cash", "crypto_staking"}
				return object{"effectiveAt": "2026-06-01", "payload": p}
			}(),
		},
		{
			name: "duplicate taxPriorityOrder token",
			req: func() object {
				p := basePayload()
				p["taxPriorityOrder"] = []any{"hsa", "hsa"}
				return object{"effectiveAt": "2026-06-01", "payload": p}
			}(),
		},
		{
			name: "empty taxPriorityOrder",
			req: func() object {
				p := basePayload()
				p["taxPriorityOrder"] = []any{}
				return object{"effectiveAt": "2026-06-01", "payload": p}
			}(),
		},
		{
			name: "null familyPriorities array",
			req: func() object {
				p := basePayload()
				p["familyPriorities"] = nil
				return object{"effectiveAt": "2026-06-01", "payload": p}
			}(),
		},
		{
			name: "bad effectiveAt date",
			req:  object{"effectiveAt": "2026/06/01", "payload": basePayload()},
		},
		{
			name: "bad expectedRevision zero",
			req:  object{"effectiveAt": "2026-06-01", "expectedRevision": "0", "payload": basePayload()},
		},
		{
			name: "negative cashReserveFloor",
			req: func() object {
				p := basePayload()
				p["cashReserveFloor"] = object{"currency": "USD", "amount": "-1.00"}
				return object{"effectiveAt": "2026-06-01", "payload": p}
			}(),
		},
	}
	for _, tc := range saveNegativeCases {
		if err := saveReq.Validate(tc.req); err == nil {
			t.Errorf("save-household-mandate schema accepted invalid case %q: %+v", tc.name, tc.req)
		}
	}

	for _, bad := range []object{
		{"asOf": "2026-13-01"},
		{"asOf": ""},
		{"extra": true},
	} {
		if err := getReq.Validate(bad); err == nil {
			t.Errorf("get-household-mandate schema accepted invalid %+v", bad)
		}
	}
	for _, bad := range []object{
		{"effectiveAt": "2026-06-30"},
		{"expectedRevision": "1"},
		{"effectiveAt": "2026-06-30", "expectedRevision": "0"},
		{"effectiveAt": "2026-06-30", "expectedRevision": "1", "extra": true},
	} {
		if err := archiveReq.Validate(bad); err == nil {
			t.Errorf("archive-household-mandate schema accepted invalid %+v", bad)
		}
	}
	for _, bad := range []object{
		{},
		{"asOf": "2026-06-15", "month": "2026-13"},
		{"asOf": "2026-06-15", "accountIds": []any{}},
		{"asOf": "2026-06-15", "accountIds": []any{"a", "a"}},
		{"asOf": "2026-06-15", "liquidCashOverrideUsd": object{"currency": "USD", "amount": "-0.01"}},
		{"asOf": "2026-06-15", "extra": true},
	} {
		if err := evalReq.Validate(bad); err == nil {
			t.Errorf("evaluate-mandate schema accepted invalid %+v", bad)
		}
	}

	// Runtime structured error + pointer checks with zero partial writes.
	missingDB := filepath.Join(t.TempDir(), "does-not-exist.sqlite")
	if _, err := command(t, cfg, missingDB, `{}`, "ops", "get-household-mandate"); err == nil {
		t.Fatal("get-household-mandate on nonexistent db unexpectedly succeeded")
	}
	if _, err := os.Stat(missingDB); !os.IsNotExist(err) {
		t.Fatalf("read-only get-household-mandate created nonexistent db file: stat err=%v", err)
	}

	db := filepath.Join(t.TempDir(), "mandate-errors.sqlite")
	hInit, err := planning.Open(context.Background(), db)
	if err != nil {
		t.Fatalf("initialize empty db: %v", err)
	}
	if err := hInit.Close(); err != nil {
		t.Fatalf("close empty db: %v", err)
	}

	// Missing mandate on read/evaluate returns not_found without mutating DB.
	r, err := command(t, cfg, db, `{}`, "ops", "get-household-mandate")
	if err == nil || r.Error == nil || r.Error.Code != "not_found" {
		t.Fatalf("get-household-mandate on empty db = err:%v reply:%+v, want not_found", err, r)
	}
	r, err = command(t, cfg, db, `{"asOf":"2026-06-15"}`, "ops", "evaluate-mandate")
	if err == nil || r.Error == nil || r.Error.Code != "not_found" {
		t.Fatalf("evaluate-mandate on empty db = err:%v reply:%+v, want not_found", err, r)
	}

	// Invalid bps sum (9999) returns invalid_input at /payload/allocationTargets with zero writes.
	badSum := basePayload()
	badSum["allocationTargets"] = []any{
		object{"assetClass": "bonds", "targetBps": 3999, "bandBps": 500},
		object{"assetClass": "us_equity", "targetBps": 6000, "bandBps": 500},
	}
	rawBadSum, _ := json.Marshal(object{"effectiveAt": "2026-06-01", "payload": badSum})
	r, err = command(t, cfg, db, string(rawBadSum), "ops", "save-household-mandate")
	if err == nil || r.Error == nil || r.Error.Code != "invalid_input" || r.Error.Pointer != "/payload/allocationTargets" {
		t.Fatalf("bad bps sum = err:%v reply:%+v, want invalid_input at /payload/allocationTargets", err, r)
	}

	// Secret material (12-word BIP-39 mnemonic) in familyPriorities fails closed at /payload/familyPriorities/0 without echoing.
	badSecret := basePayload()
	badSecret["familyPriorities"] = []any{"abandon ability able about above absent absorb abstract absurd abuse access accident"}
	rawBadSecret, _ := json.Marshal(object{"effectiveAt": "2026-06-01", "payload": badSecret})
	r, err = command(t, cfg, db, string(rawBadSecret), "ops", "save-household-mandate")
	if err == nil || r.Error == nil || r.Error.Code != "invalid_input" || r.Error.Pointer != "/payload/familyPriorities/0" {
		t.Fatalf("secret in familyPriorities = err:%v reply:%+v, want invalid_input at /payload/familyPriorities/0", err, r)
	}
	if strings.Contains(r.Error.Message, "abandon") {
		t.Fatalf("secret rejection echoed secret material: %q", r.Error.Message)
	}

	// Verify failed writes left zero saved mandate.
	r, err = command(t, cfg, db, `{}`, "ops", "get-household-mandate")
	if err == nil || r.Error == nil || r.Error.Code != "not_found" {
		t.Fatalf("expected not_found after rejected writes, got err:%v reply:%+v", err, r)
	}

	// Month after asOf returns invalid_input at /month.
	r, err = command(t, cfg, db, `{"asOf":"2026-06-15","month":"2026-07"}`, "ops", "evaluate-mandate")
	if err == nil || r.Error == nil || r.Error.Code != "invalid_input" || r.Error.Pointer != "/month" {
		t.Fatalf("month > asOf = err:%v reply:%+v, want invalid_input at /month", err, r)
	}
}

func TestMandateEndToEndLifecycleBiTemporalAndGoParity(t *testing.T) {
	requireSQLite(t)
	ctx := context.Background()
	db := filepath.Join(t.TempDir(), "mandate-e2e.sqlite")
	cfg := cli.Config{}

	// Seed a synthetic household supporting all 5 mandate rules + all 5 hydrated advisor ops.
	h, err := planning.Open(ctx, db)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if _, err := h.SaveHouseholdEntity(ctx, planning.SaveHouseholdEntityRequest{
		EffectiveAt: "2026-01-01",
		Payload: planning.HouseholdEntity{
			ID:          "alex",
			Kind:        planning.HouseholdEntityPerson,
			DisplayName: "Alex Rivera",
		},
	}); err != nil {
		t.Fatalf("SaveHouseholdEntity: %v", err)
	}
	if _, err := h.SetOpeningCash(ctx, "2026-05-01", planning.USDFromCents(40_000_00), ""); err != nil {
		t.Fatalf("SetOpeningCash: %v", err)
	}
	if _, err := h.SaveEntry(ctx, planning.Entry{
		ID:        "rent",
		Name:      "Housing",
		Kind:      planning.Expense,
		Category:  "housing",
		Frequency: planning.Monthly,
		StartDate: "2026-05-15",
		Amount:    planning.USDFromCents(2_000_00),
	}, ""); err != nil {
		t.Fatalf("SaveEntry: %v", err)
	}
	if _, err := h.ReconcileMonth(ctx, "2026-05", planning.USDFromCents(38_000_00), ""); err != nil {
		t.Fatalf("ReconcileMonth: %v", err)
	}
	if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
		Account: planning.InvestmentAccount{
			ID:          "taxable-main",
			Name:        "Taxable Brokerage",
			Owners:      []string{"Alex"},
			Institution: "Example Brokerage",
			Kind:        "brokerage",
			AsOf:        "2026-06-15",
			Balance:     planning.KnownBalance(planning.USDFromCents(100_000_00)),
			Holdings: []planning.InvestmentHolding{
				{Name: "Total US Stock ETF", Symbol: "VTI", AssetClass: "us_equity", Value: planning.USDFromCents(60_000_00)},
				{Name: "Total Bond ETF", Symbol: "BND", AssetClass: "bonds", Value: planning.USDFromCents(25_000_00)},
				{Name: "Acme Corp", Symbol: "ACME", AssetClass: "us_equity", Value: planning.USDFromCents(15_000_00)},
			},
		},
	}); err != nil {
		t.Fatalf("SaveInvestmentAccount: %v", err)
	}
	if _, err := h.SaveInvestmentFlow(ctx, planning.InvestmentFlow{
		ID:        "jun-contrib",
		Date:      "2026-06-05",
		ToAccount: "taxable-main",
		Amount:    planning.USDFromCents(2_500_00),
	}); err != nil {
		t.Fatalf("SaveInvestmentFlow: %v", err)
	}
	if _, err := h.SaveInsurancePolicy(ctx, planning.SaveInsurancePolicyRequest{
		EffectiveAt: "2026-01-01",
		Payload: planning.InsurancePolicy{
			ID:                "umb-1",
			Kind:              planning.InsurancePolicyUmbrella,
			Carrier:           "Example Excess Mutual",
			PolicyNumber:      "UMB-2026-01",
			EmployerSponsored: false,
			InsuredEntityID:   "alex",
			OwnerEntityID:     "alex",
			CoverageAmount:    planning.USDFromCents(1_000_000_00),
			Deductible:        planning.USDFromCents(0),
			AnnualPremium:     planning.USDFromCents(425_00),
			RenewalDate:       "2026-01-01",
		},
	}); err != nil {
		t.Fatalf("SaveInsurancePolicy: %v", err)
	}
	if err := h.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	// 1. Save rev 1 (effective 2026-01-01) via CLI -> verify canonicalization + active rev 1.
	rev1Req := `{
		"effectiveAt": "2026-01-01",
		"payload": {
			"cashReserveFloor": {"currency": "USD", "amount": "20000.00"},
			"cashReserveTarget": {"currency": "USD", "amount": "30000.00"},
			"monthlyInvestTarget": {"currency": "USD", "amount": "2000.00"},
			"allocationTargets": [
				{"assetClass": "us_equity", "targetBps": 7000, "bandBps": 500},
				{"assetClass": "bonds", "targetBps": 3000, "bandBps": 500}
			],
			"maxSingleStockBps": 2000,
			"minUmbrellaCoverageRatioBps": 10000,
			"taxPriorityOrder": ["emergency_cash", "401k_match", "hsa"],
			"alertMaterialityUsd": {"currency": "USD", "amount": "500.00"},
			"familyPriorities": ["Build reserve first"]
		}
	}`
	save1Raw := mustCommand(t, cfg, db, rev1Req, "ops", "save-household-mandate")
	var save1Env planning.VersionedEnvelope[planning.HouseholdMandate]
	if err := json.Unmarshal(save1Raw, &save1Env); err != nil {
		t.Fatalf("unmarshal save1: %v", err)
	}
	if save1Env.Status != planning.EnvelopeStatusActive || save1Env.Revision != "1" || save1Env.Payload.AllocationTargets[0].AssetClass != "bonds" {
		t.Fatalf("unexpected save1 envelope: %+v", save1Env)
	}

	// 2. Replace with rev 2 (effective 2026-06-01, tighter cash floor/target + 1000 bps single-stock cap + 15000 bps umbrella ratio).
	rev2Req := `{
		"effectiveAt": "2026-06-01",
		"expectedRevision": "1",
		"payload": {
			"cashReserveFloor": {"currency": "USD", "amount": "30000.00"},
			"cashReserveTarget": {"currency": "USD", "amount": "45000.00"},
			"monthlyInvestTarget": {"currency": "USD", "amount": "2500.00"},
			"allocationTargets": [
				{"assetClass": "bonds", "targetBps": 4000, "bandBps": 500},
				{"assetClass": "us_equity", "targetBps": 6000, "bandBps": 500}
			],
			"maxSingleStockBps": 1000,
			"minUmbrellaCoverageRatioBps": 15000,
			"taxPriorityOrder": ["emergency_cash", "hsa", "401k_match", "401k_max"],
			"alertMaterialityUsd": {"currency": "USD", "amount": "500.00"},
			"familyPriorities": ["Maintain 6-month liquid reserve", "Reduce single-stock risk"]
		}
	}`
	save2Raw := mustCommand(t, cfg, db, rev2Req, "ops", "save-household-mandate")
	var save2Env planning.VersionedEnvelope[planning.HouseholdMandate]
	if err := json.Unmarshal(save2Raw, &save2Env); err != nil {
		t.Fatalf("unmarshal save2: %v", err)
	}
	if save2Env.Status != planning.EnvelopeStatusActive || save2Env.Revision != "2" {
		t.Fatalf("unexpected save2 envelope: %+v", save2Env)
	}

	// 3. Stale revision conflict leaves rev 2 untouched.
	r, err := command(t, cfg, db, rev2Req, "ops", "save-household-mandate")
	if err == nil || r.Error == nil || r.Error.Code != "revision_conflict" {
		t.Fatalf("expected revision_conflict on stale rev 1, got err:%v reply:%+v", err, r)
	}

	// 4. Snapshot DB hash before read-only CLI ops and verify Go/CLI byte-for-byte parity across:
	//    - get-household-mandate (current & bi-temporal asOf)
	//    - evaluate-mandate (asOf 2026-03-15 -> rev 1; asOf 2026-06-15 -> rev 2)
	//    - all 5 hydrated advisor ops (household-opportunity-brief, month-end-sweep-review, rebalance-with-accounts, assess-household-risk, check-paycheck-pace)
	beforeReads, err := os.ReadFile(db)
	if err != nil {
		t.Fatal(err)
	}
	beforeReadsHash := sha256.Sum256(beforeReads)

	hRead, err := planning.Open(ctx, db)
	if err != nil {
		t.Fatalf("Open read: %v", err)
	}

	assertByteParity := func(label string, goVal any, cliRaw []byte, opName string) {
		t.Helper()
		goRaw, err := json.Marshal(goVal)
		if err != nil {
			t.Fatalf("%s marshal Go: %v", label, err)
		}
		if !bytes.Equal(bytes.TrimSpace(goRaw), bytes.TrimSpace(cliRaw)) {
			t.Fatalf("%s Go/CLI byte mismatch:\nGo : %s\nCLI: %s", label, goRaw, cliRaw)
		}
		_, resSchema := resolveOpSchemas(t, cfg, opName)
		var decoded any
		if err := json.Unmarshal(cliRaw, &decoded); err != nil {
			t.Fatalf("%s unmarshal CLI json: %v", label, err)
		}
		if err := resSchema.Validate(decoded); err != nil {
			t.Fatalf("%s CLI result failed Draft 2020-12 resultSchema: %v", label, err)
		}
	}

	// 4a. get-household-mandate current & bi-temporal asOf
	goCur, err := hRead.GetHouseholdMandate(ctx, planning.GetHouseholdMandateRequest{})
	if err != nil {
		t.Fatalf("Go GetHouseholdMandate({}): %v", err)
	}
	assertByteParity("get-household-mandate({})", goCur, mustCommand(t, cfg, db, `{}`, "ops", "get-household-mandate"), "get-household-mandate")

	goMar, err := hRead.GetHouseholdMandate(ctx, planning.GetHouseholdMandateRequest{AsOf: "2026-03-15"})
	if err != nil {
		t.Fatalf("Go GetHouseholdMandate(2026-03-15): %v", err)
	}
	if goMar.Revision != "1" {
		t.Fatalf("bi-temporal asOf 2026-03-15 resolved rev %q, want 1", goMar.Revision)
	}
	assertByteParity("get-household-mandate(2026-03-15)", goMar, mustCommand(t, cfg, db, `{"asOf":"2026-03-15"}`, "ops", "get-household-mandate"), "get-household-mandate")

	goJun, err := hRead.GetHouseholdMandate(ctx, planning.GetHouseholdMandateRequest{AsOf: "2026-06-15"})
	if err != nil {
		t.Fatalf("Go GetHouseholdMandate(2026-06-15): %v", err)
	}
	if goJun.Revision != "2" {
		t.Fatalf("bi-temporal asOf 2026-06-15 resolved rev %q, want 2", goJun.Revision)
	}
	assertByteParity("get-household-mandate(2026-06-15)", goJun, mustCommand(t, cfg, db, `{"asOf":"2026-06-15"}`, "ops", "get-household-mandate"), "get-household-mandate")

	// Before first effectiveAt returns not_found.
	r, err = command(t, cfg, db, `{"asOf":"2025-12-31"}`, "ops", "get-household-mandate")
	if err == nil || r.Error == nil || r.Error.Code != "not_found" {
		t.Fatalf("get-household-mandate(2025-12-31) = err:%v reply:%+v, want not_found", err, r)
	}

	// 4b. evaluate-mandate as of 2026-06-15 (rev 2) with full parity + breach detection.
	netWorth1M := planning.USDFromCents(1_000_000_00)
	evalReqObj := planning.EvaluateMandateRequest{
		AsOf:                      "2026-06-15",
		NetWorthOverrideUSD:       &netWorth1M,
		ExcludeDiversifiedSymbols: []string{"VTI", "BND"},
	}
	evalReqBytes, _ := json.Marshal(evalReqObj)
	goEval, err := hRead.EvaluateMandate(ctx, evalReqObj)
	if err != nil {
		t.Fatalf("Go EvaluateMandate: %v", err)
	}
	if goEval.MandateRevision != "2" || !goEval.Complete || goEval.OverallStatus != planning.MandateStatusBreach {
		t.Fatalf("unexpected EvaluateMandate outcome: rev=%s complete=%v overall=%s summary=%+v", goEval.MandateRevision, goEval.Complete, goEval.OverallStatus, goEval.Summary)
	}
	assertByteParity("evaluate-mandate(2026-06-15)", goEval, mustCommand(t, cfg, db, string(evalReqBytes), "ops", "evaluate-mandate"), "evaluate-mandate")

	// 4c. Hydrated advisor ops byte-for-byte parity + mandateApplied check.
	// (i) household-opportunity-brief
	briefReq := planning.OpportunityBriefRequest{AsOf: "2026-06-15"}
	goBrief, err := hRead.OpportunityBrief(ctx, briefReq)
	if err != nil {
		t.Fatalf("Go OpportunityBrief: %v", err)
	}
	if goBrief.MandateApplied == nil || goBrief.MandateApplied.Revision != "2" {
		t.Fatalf("expected hydrated OpportunityBrief mandateApplied rev 2, got %+v", goBrief.MandateApplied)
	}
	assertByteParity("household-opportunity-brief", goBrief, mustCommand(t, cfg, db, `{"asOf":"2026-06-15"}`, "ops", "household-opportunity-brief"), "household-opportunity-brief")

	// (ii) assess-household-risk
	riskReq := planning.AssessHouseholdRiskRequest{
		AsOf:                      "2026-06-15",
		NetWorthOverrideUSD:       &netWorth1M,
		ExcludeDiversifiedSymbols: []string{"VTI", "BND"},
	}
	riskReqBytes, _ := json.Marshal(riskReq)
	goRisk, err := hRead.AssessHouseholdRisk(ctx, riskReq)
	if err != nil {
		t.Fatalf("Go AssessHouseholdRisk: %v", err)
	}
	if goRisk.MandateApplied == nil || goRisk.MandateApplied.Revision != "2" || !slices.Equal(goRisk.MandateApplied.HydratedFields, []string{"minUmbrellaCoverageRatioBps", "singleStockThresholdBps"}) {
		t.Fatalf("expected hydrated AssessHouseholdRisk mandateApplied, got %+v", goRisk.MandateApplied)
	}
	assertByteParity("assess-household-risk", goRisk, mustCommand(t, cfg, db, string(riskReqBytes), "ops", "assess-household-risk"), "assess-household-risk")

	// (iii) month-end-sweep-review
	shareBps5000 := 5000
	sweepReq := planning.MonthEndSweepReviewRequest{
		Month:       "2026-05",
		ThroughDate: "2026-06-30",
		AccountID:   "taxable-main",
		ShareBps:    &shareBps5000,
	}
	sweepReqBytes, _ := json.Marshal(sweepReq)
	goSweep, err := hRead.MonthEndSweepReview(ctx, sweepReq)
	if err != nil {
		t.Fatalf("Go MonthEndSweepReview: %v", err)
	}
	if goSweep.MandateApplied == nil || goSweep.MandateApplied.Revision != "2" || !slices.Equal(goSweep.MandateApplied.HydratedFields, []string{"reserveFloor"}) {
		t.Fatalf("expected hydrated MonthEndSweepReview mandateApplied, got %+v", goSweep.MandateApplied)
	}
	assertByteParity("month-end-sweep-review", goSweep, mustCommand(t, cfg, db, string(sweepReqBytes), "ops", "month-end-sweep-review"), "month-end-sweep-review")

	// (iv) rebalance-with-accounts
	rebalReq := planning.InventoryRebalanceRequest{
		AccountIDs:            []string{"taxable-main"},
		FilingStatus:          "single",
		OrdinaryTaxableIncome: planning.USDFromCents(120_000_00),
	}
	rebalReqBytes, _ := json.Marshal(rebalReq)
	goRebal, err := hRead.RebalanceWithAccounts(ctx, rebalReq)
	if err != nil {
		t.Fatalf("Go RebalanceWithAccounts: %v", err)
	}
	if goRebal.MandateApplied == nil || goRebal.MandateApplied.Revision != "2" {
		t.Fatalf("expected hydrated RebalanceWithAccounts mandateApplied, got %+v", goRebal.MandateApplied)
	}
	assertByteParity("rebalance-with-accounts", goRebal, mustCommand(t, cfg, db, string(rebalReqBytes), "ops", "rebalance-with-accounts"), "rebalance-with-accounts")

	// (v) check-paycheck-pace
	paceSampleRaw := mustCommand(t, cfg, "", "", "ops", "sample", "check-paycheck-pace")
	var paceReq planning.PaycheckPaceRequest
	if err := json.Unmarshal(paceSampleRaw, &paceReq); err != nil {
		t.Fatalf("unmarshal check-paycheck-pace sample: %v", err)
	}
	goPace, err := hRead.CheckPaycheckPace(ctx, paceReq)
	if err != nil {
		t.Fatalf("Go CheckPaycheckPace: %v", err)
	}
	if goPace.MandateApplied == nil || goPace.MandateApplied.Revision != "2" || goPace.MandateGuidance == nil {
		t.Fatalf("expected hydrated CheckPaycheckPace mandateApplied+mandateGuidance, got applied=%+v guidance=%+v", goPace.MandateApplied, goPace.MandateGuidance)
	}
	assertByteParity("check-paycheck-pace", goPace, mustCommand(t, cfg, db, string(paceSampleRaw), "ops", "check-paycheck-pace"), "check-paycheck-pace")

	if err := hRead.Close(); err != nil {
		t.Fatalf("Close read: %v", err)
	}

	// Verify read-only operations never modified the SQLite file bytes.
	afterReads, err := os.ReadFile(db)
	if err != nil {
		t.Fatal(err)
	}
	if sha256.Sum256(afterReads) != beforeReadsHash {
		t.Fatal("read-only mandate/advisor CLI ops mutated SQLite file bytes")
	}

	// 5. Archive rev 2 via CLI -> tombstoned rev 3; current get returns not_found, historical asOf still returns rev 2.
	archRaw := mustCommand(t, cfg, db, `{"effectiveAt":"2026-06-30","expectedRevision":"2"}`, "ops", "archive-household-mandate")
	var archEnv planning.VersionedEnvelope[planning.HouseholdMandate]
	if err := json.Unmarshal(archRaw, &archEnv); err != nil {
		t.Fatalf("unmarshal archive: %v", err)
	}
	if archEnv.Status != planning.EnvelopeStatusTombstoned || archEnv.Revision != "3" {
		t.Fatalf("unexpected archive envelope: %+v", archEnv)
	}
	r, err = command(t, cfg, db, `{}`, "ops", "get-household-mandate")
	if err == nil || r.Error == nil || r.Error.Code != "not_found" {
		t.Fatalf("expected not_found after archive, got err:%v reply:%+v", err, r)
	}
	gotHistorical := mustCommand(t, cfg, db, `{"asOf":"2026-06-15"}`, "ops", "get-household-mandate")
	var histEnv planning.VersionedEnvelope[planning.HouseholdMandate]
	if err := json.Unmarshal(gotHistorical, &histEnv); err != nil {
		t.Fatalf("unmarshal historical get: %v", err)
	}
	if histEnv.Revision != "2" || histEnv.Status != planning.EnvelopeStatusActive {
		t.Fatalf("bi-temporal get before tombstone = %+v, want active rev 2", histEnv)
	}

	// 6. Verify Go/CLI byte parity for idempotent save-household-mandate (re-adopt rev 4, then identical save returns same RecordedAt byte-for-byte!).
	readoptRaw := mustCommand(t, cfg, db, `{
		"effectiveAt": "2026-07-01",
		"payload": {
			"cashReserveFloor": {"currency": "USD", "amount": "30000.00"},
			"cashReserveTarget": {"currency": "USD", "amount": "45000.00"},
			"monthlyInvestTarget": {"currency": "USD", "amount": "2500.00"},
			"allocationTargets": [
				{"assetClass": "bonds", "targetBps": 4000, "bandBps": 500},
				{"assetClass": "us_equity", "targetBps": 6000, "bandBps": 500}
			],
			"maxSingleStockBps": 1000,
			"minUmbrellaCoverageRatioBps": 15000,
			"taxPriorityOrder": ["emergency_cash", "hsa", "401k_match", "401k_max"],
			"alertMaterialityUsd": {"currency": "USD", "amount": "500.00"},
			"familyPriorities": ["Maintain 6-month liquid reserve"]
		}
	}`, "ops", "save-household-mandate")
	var readoptEnv planning.VersionedEnvelope[planning.HouseholdMandate]
	if err := json.Unmarshal(readoptRaw, &readoptEnv); err != nil {
		t.Fatalf("unmarshal readopt: %v", err)
	}
	if readoptEnv.Revision != "4" || readoptEnv.Status != planning.EnvelopeStatusActive {
		t.Fatalf("re-adopt envelope = %+v, want active rev 4", readoptEnv)
	}
	idempotentReq := planning.SaveHouseholdMandateRequest{
		EffectiveAt:      "2026-07-01",
		ExpectedRevision: "4",
		Payload:          readoptEnv.Payload,
	}
	idempotentReqBytes, _ := json.Marshal(idempotentReq)
	hIdem, err := planning.Open(ctx, db)
	if err != nil {
		t.Fatalf("Open idempotent: %v", err)
	}
	goIdem, err := hIdem.SaveHouseholdMandate(ctx, idempotentReq)
	if err != nil {
		hIdem.Close()
		t.Fatalf("Go SaveHouseholdMandate(idempotent): %v", err)
	}
	if err := hIdem.Close(); err != nil {
		t.Fatal(err)
	}
	assertByteParity("save-household-mandate(idempotent)", goIdem, mustCommand(t, cfg, db, string(idempotentReqBytes), "ops", "save-household-mandate"), "save-household-mandate")

	// 7. Verify archive-household-mandate CLI JSON matches Go ArchiveHouseholdMandate schema & structural payload cleanly on two identical DB clones.
	cliArchiveDB := filepath.Join(t.TempDir(), "mandate-arch-cli.sqlite")
	goArchiveDB := filepath.Join(t.TempDir(), "mandate-arch-go.sqlite")
	dbSnapshot, err := os.ReadFile(db)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cliArchiveDB, dbSnapshot, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(goArchiveDB, dbSnapshot, 0o600); err != nil {
		t.Fatal(err)
	}
	archReq := planning.ArchiveHouseholdMandateRequest{
		EffectiveAt:      "2026-07-15",
		ExpectedRevision: "4",
	}
	archReqBytes, _ := json.Marshal(archReq)
	cliArchCloneRaw := mustCommand(t, cfg, cliArchiveDB, string(archReqBytes), "ops", "archive-household-mandate")
	hArch, err := planning.Open(ctx, goArchiveDB)
	if err != nil {
		t.Fatal(err)
	}
	goArchClone, err := hArch.ArchiveHouseholdMandate(ctx, archReq)
	if err != nil {
		hArch.Close()
		t.Fatalf("Go ArchiveHouseholdMandate: %v", err)
	}
	if err := hArch.Close(); err != nil {
		t.Fatal(err)
	}
	var cliArchClone planning.VersionedEnvelope[planning.HouseholdMandate]
	if err := json.Unmarshal(cliArchCloneRaw, &cliArchClone); err != nil {
		t.Fatal(err)
	}
	// Normalize RecordedAt (wall-clock UTC timestamp) before asserting byte-for-byte serialization parity.
	goArchClone.RecordedAt = cliArchClone.RecordedAt
	assertByteParity("archive-household-mandate(normalized RecordedAt)", goArchClone, cliArchCloneRaw, "archive-household-mandate")
}

func TestEvaluateMandateGoalAlignmentCLISchemaAndParity(t *testing.T) {
	requireSQLite(t)
	ctx := t.Context()
	cfg := cli.Config{}
	db := filepath.Join(t.TempDir(), "mandate-goal-align.sqlite")

	_, resSchema := resolveOpSchemas(t, cfg, "evaluate-mandate")
	briefReqSchema, briefResSchema := resolveOpSchemas(t, cfg, "household-opportunity-brief")

	// Save entity, mandate, and an active emergency_reserve goal via CLI ops.
	mustCommand(t, cfg, db, `{"effectiveAt":"2026-01-01","payload":{"id":"pat","kind":"person","displayName":"Pat"}}`, "ops", "save-household-entity")
	mustCommand(t, cfg, db, `{
		"effectiveAt":"2026-01-01",
		"payload":{
			"cashReserveFloor":{"currency":"USD","amount":"15000.00"},
			"cashReserveTarget":{"currency":"USD","amount":"30000.00"},
			"monthlyInvestTarget":{"currency":"USD","amount":"2000.00"},
			"allocationTargets":[{"assetClass":"us_equity","targetBps":10000,"bandBps":500}],
			"maxSingleStockBps":1500,
			"minUmbrellaCoverageRatioBps":0,
			"taxPriorityOrder":["emergency_cash","401k_match","taxable_brokerage"],
			"alertMaterialityUsd":{"currency":"USD","amount":"500.00"},
			"familyPriorities":["Emergency reserve"]
		}
	}`, "ops", "save-household-mandate")

	evalReq := `{"asOf":"2026-06-30","liquidCashOverrideUsd":{"currency":"USD","amount":"30000.00"}}`

	// 1. Without active goals: goalAlignment omitted and schema validates cleanly.
	rawNoGoals := mustCommand(t, cfg, db, evalReq, "ops", "evaluate-mandate")
	var noGoalsObj map[string]any
	if err := json.Unmarshal(rawNoGoals, &noGoalsObj); err != nil {
		t.Fatal(err)
	}
	if err := resSchema.Validate(noGoalsObj); err != nil {
		t.Fatalf("evaluate-mandate (0 goals) failed schema: %v", err)
	}
	if _, exists := noGoalsObj["goalAlignment"]; exists {
		t.Fatalf("expected goalAlignment omitted when 0 active goals exist")
	}

	// 2. Save active goal via CLI op and re-run evaluate-mandate.
	mustCommand(t, cfg, db, `{
		"effectiveAt":"2026-06-01",
		"payload":{
			"id":"goal-er",
			"name":"Emergency Reserve",
			"category":"emergency_reserve",
			"status":"active",
			"priority":"essential",
			"priorityRank":1,
			"cadence":"one_time",
			"targetAmount":{"status":"known","value":{"currency":"USD","amount":"25000.00"}},
			"targetAmountBasis":"nominal",
			"targetDate":"2026-12-31",
			"flexibility":{"amountFlexibility":"fixed","timingFlexibility":"fixed","maxDelayMonths":0},
			"ownerEntityIds":["pat"],
			"beneficiaryEntityIds":[],
			"fundingSources":[{"sourceKind":"budget_cash","sourceRef":"household-cash","allocationBps":10000,"plannedMonthlyContribution":{"currency":"USD","amount":"500.00"}}],
			"dependsOnGoalIds":[]
		}
	}`, "ops", "save-household-goal")

	rawWithGoals := mustCommand(t, cfg, db, evalReq, "ops", "evaluate-mandate")
	var withGoalsObj map[string]any
	if err := json.Unmarshal(rawWithGoals, &withGoalsObj); err != nil {
		t.Fatal(err)
	}
	if err := resSchema.Validate(withGoalsObj); err != nil {
		t.Fatalf("evaluate-mandate (with goals) failed schema: %v\n%s", err, rawWithGoals)
	}

	// Verify Go vs CLI exact byte-for-byte parity.
	h, err := planning.Open(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	cash30k, _ := planning.ParseUSD("30000.00")
	goRes, err := h.EvaluateMandate(ctx, planning.EvaluateMandateRequest{
		AsOf:                  "2026-06-30",
		LiquidCashOverrideUSD: &cash30k,
	})
	if err != nil {
		t.Fatalf("Go EvaluateMandate: %v", err)
	}
	goBytes, err := json.Marshal(goRes)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(bytes.TrimSpace(goBytes), bytes.TrimSpace(rawWithGoals)) {
		t.Fatalf("Go vs CLI evaluate-mandate mismatch:\nGo:  %s\nCLI: %s", goBytes, rawWithGoals)
	}
	if goRes.GoalAlignment == nil || goRes.GoalAlignment.EmergencyReserveAlignment != planning.MandateGoalAlignmentBelowTarget ||
		goRes.GoalAlignment.MonthlyInvestAlignment != planning.MandateGoalAlignmentBelowTarget {
		t.Fatalf("unexpected GoalAlignment: %+v", goRes.GoalAlignment)
	}

	// 3. Validate household-opportunity-brief Draft 2020-12 schema with goalFeasibility input & 13 sections.
	validBriefReq := map[string]any{
		"asOf": "2026-06-30",
		"goalFeasibility": map[string]any{
			"planId":  "default",
			"goalIds": []any{"goal-er"},
			"assumptionSensitivity": map[string]any{
				"returnDeltaBps": -200,
			},
		},
	}
	if err := briefReqSchema.Validate(validBriefReq); err != nil {
		t.Fatalf("household-opportunity-brief requestSchema rejected valid goalFeasibility: %v", err)
	}
	badBriefReq := map[string]any{
		"asOf": "2026-06-30",
		"goalFeasibility": map[string]any{
			"assumptionSensitivity": map[string]any{
				"returnDeltaBps": 9999,
			},
		},
	}
	if err := briefReqSchema.Validate(badBriefReq); err == nil {
		t.Fatalf("household-opportunity-brief requestSchema accepted out-of-range returnDeltaBps")
	}
	briefRaw := mustCommand(t, cfg, db, `{"asOf":"2026-06-30"}`, "ops", "household-opportunity-brief")
	var briefObj map[string]any
	if err := json.Unmarshal(briefRaw, &briefObj); err != nil {
		t.Fatal(err)
	}
	if err := briefResSchema.Validate(briefObj); err != nil {
		t.Fatalf("household-opportunity-brief resultSchema failed on 13-section output: %v\n%s", err, briefRaw)
	}
}
