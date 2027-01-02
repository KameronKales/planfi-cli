package cli_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/KameronKales/planfi-cli/cli"
	"github.com/KameronKales/planfi-cli/planning"
	"github.com/google/jsonschema-go/jsonschema"
)

func init() {
	registerOperationContractSuite("close", runCloseOperationContracts)
}

func runCloseOperationContracts(h *contractHarness) {
	t := h.t
	type object = contractObject

	// Seed synthetic household state so all 4 published close samples execute
	// cleanly in dependency order and validate against Draft 2020-12 schemas.
	h.run("save-household-entity", object{
		"effectiveAt": "2026-05-01",
		"payload": object{
			"id":          "alex",
			"kind":        "person",
			"displayName": "Alex Rivera",
		},
	})
	h.run("set-opening-cash", object{
		"date":   "2026-05-01",
		"amount": object{"currency": "USD", "amount": "15000.00"},
	})
	h.run("save-entry", object{
		"entry": object{
			"id":        "rent",
			"kind":      "expense",
			"name":      "Apartment Rent",
			"amount":    object{"currency": "USD", "amount": "2000.00"},
			"frequency": "monthly",
			"startDate": "2026-05-01",
		},
	})
	h.run("reconcile-month", object{
		"month":  "2026-05",
		"actual": object{"currency": "USD", "amount": "13000.00"},
	})
	h.run("reconcile-month", object{
		"month":  "2026-06",
		"actual": object{"currency": "USD", "amount": "11000.00"},
	})

	// 1. monthly-close-status (ready before close)
	statusBefore := h.run("monthly-close-status", h.examples["monthly-close-status"]).(object)
	if statusBefore["status"] != planning.MonthlyCloseStatusReady || statusBefore["canClose"] != true {
		t.Fatalf("unexpected monthly-close-status before close: %+v", statusBefore)
	}

	// 2. close-month (persists immutable revision-1 VersionedEnvelope[MonthlyClose])
	closed := h.run("close-month", h.examples["close-month"]).(object)
	if closed["status"] != "active" || closed["revision"] != "1" || closed["effectiveAt"] != "2026-06-30" {
		t.Fatalf("unexpected close-month result: %+v", closed)
	}

	// 3. net-worth-bridge (date mode sample)
	bridge := h.run("net-worth-bridge", h.examples["net-worth-bridge"]).(object)
	if bridge["reconciledToCent"] != true || bridge["currency"] != "USD" {
		t.Fatalf("unexpected net-worth-bridge result: %+v", bridge)
	}

	// 4. household-deadlines (10-category aggregator sample)
	deadlines := h.run("household-deadlines", h.examples["household-deadlines"]).(object)
	if deadlines["from"] != "2026-06-01" || deadlines["through"] != "2026-12-31" {
		t.Fatalf("unexpected household-deadlines result: %+v", deadlines)
	}
}

func seedCloseTestHousehold(t *testing.T, dbPath string) {
	t.Helper()
	ctx := context.Background()
	h, err := planning.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer h.Close()

	if _, err := h.SaveHouseholdEntity(ctx, planning.SaveHouseholdEntityRequest{
		EffectiveAt: "2026-05-01",
		Payload: planning.HouseholdEntity{
			ID:          "alex",
			Kind:        planning.HouseholdEntityPerson,
			DisplayName: "Alex Rivera",
		},
	}); err != nil {
		t.Fatalf("SaveHouseholdEntity: %v", err)
	}
	if _, err := h.SetOpeningCash(ctx, "2026-05-01", planning.USDFromCents(20000_00), ""); err != nil {
		t.Fatalf("SetOpeningCash: %v", err)
	}
	if _, err := h.SaveEntry(ctx, planning.Entry{
		ID:        "salary",
		Kind:      planning.Income,
		Name:      "Monthly Salary",
		Amount:    planning.USDFromCents(6000_00),
		Frequency: planning.Monthly,
		StartDate: "2026-05-01",
	}, ""); err != nil {
		t.Fatalf("SaveEntry(salary): %v", err)
	}
	if _, err := h.SaveEntry(ctx, planning.Entry{
		ID:        "rent",
		Kind:      planning.Expense,
		Name:      "Monthly Rent",
		Amount:    planning.USDFromCents(2500_00),
		Frequency: planning.Monthly,
		StartDate: "2026-05-05",
	}, ""); err != nil {
		t.Fatalf("SaveEntry(rent): %v", err)
	}
	if _, err := h.ReconcileMonth(ctx, "2026-05", planning.USDFromCents(23500_00), ""); err != nil {
		t.Fatalf("ReconcileMonth(2026-05): %v", err)
	}
	if _, err := h.ReconcileMonth(ctx, "2026-06", planning.USDFromCents(27000_00), ""); err != nil {
		t.Fatalf("ReconcileMonth(2026-06): %v", err)
	}
	if _, err := h.SaveInsurancePolicy(ctx, planning.SaveInsurancePolicyRequest{
		EffectiveAt: "2026-05-01",
		Payload: planning.InsurancePolicy{
			ID:              "auto-2026",
			Kind:            planning.InsurancePolicyAuto,
			Carrier:         "Synthetic Mutual",
			PolicyNumber:    "AUTO-1001",
			InsuredEntityID: "alex",
			OwnerEntityID:   "alex",
			CoverageAmount:  planning.USDFromCents(500000_00),
			Deductible:      planning.USDFromCents(1000_00),
			AnnualPremium:   planning.USDFromCents(1200_00),
			RenewalDate:     "2026-10-01",
		},
	}); err != nil {
		t.Fatalf("SaveInsurancePolicy: %v", err)
	}
}

func TestCloseOperationsCatalogSchemaAndErrors(t *testing.T) {
	requireSQLite(t)
	cfg := cli.Config{}

	// 1. Verify catalog counts include close operations (at least 197 canonical ops via -exclude-deprecated,
	//    plus 7 deprecated aliases in the full catalog).
	var canonicalCatalog []struct {
		Name            string `json:"name"`
		Domain          string `json:"domain"`
		HouseholdAccess string `json:"householdAccess"`
	}
	if err := json.Unmarshal(mustCommand(t, cfg, "", "", "ops", "catalog", "-exclude-deprecated"), &canonicalCatalog); err != nil {
		t.Fatal(err)
	}
	if len(canonicalCatalog) < 197 {
		t.Fatalf("canonical catalog (-exclude-deprecated) len = %d, want >= 197", len(canonicalCatalog))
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

	// 2. Verify all 14 close operations in exact alphabetical order with read/write/action-dependent householdAccess.
	wantOps := []struct {
		name   string
		access string
	}{
		{"archive-close-policy", "write"},
		{"assess-financial-completeness", "read"},
		{"close-month", "write"},
		{"get-close-policy", "read"},
		{"household-deadlines", "read"},
		{"monthly-close-status", "read"},
		{"monthly-close-summary", "read"},
		{"net-worth-bridge", "read"},
		{"preview-household-reconciliation", "read"},
		{"preview-restatement", "read"},
		{"reconcile-household", "write"},
		{"restate-month", "write"},
		{"run-autonomous-cycle", "action-dependent"},
		{"save-close-policy", "write"},
	}
	var closeCatalog []struct {
		Name            string `json:"name"`
		Domain          string `json:"domain"`
		HouseholdAccess string `json:"householdAccess"`
	}
	if err := json.Unmarshal(mustCommand(t, cfg, "", "", "ops", "catalog", "-domain", "close"), &closeCatalog); err != nil {
		t.Fatal(err)
	}
	if len(closeCatalog) != len(wantOps) {
		t.Fatalf("close catalog len = %d, want %d: %+v", len(closeCatalog), len(wantOps), closeCatalog)
	}
	for i, want := range wantOps {
		got := closeCatalog[i]
		if got.Name != want.name || got.Domain != "close" || got.HouseholdAccess != want.access {
			t.Errorf("close catalog[%d] = %+v, want {Name:%s Domain:close HouseholdAccess:%s}", i, got, want.name, want.access)
		}
	}

	// 3. Load Draft 2020-12 schemas (both full and compact) and validate all 4 published samples.
	loadSchema := func(name string) (*jsonschema.Resolved, *jsonschema.Resolved) {
		t.Helper()
		var contract struct {
			RequestSchema json.RawMessage `json:"requestSchema"`
			ResultSchema  json.RawMessage `json:"resultSchema"`
		}
		if err := json.Unmarshal(mustCommand(t, cfg, "", "", "ops", "schema", name), &contract); err != nil {
			t.Fatalf("ops schema %s: %v", name, err)
		}
		// Ensure compact schema also emits cleanly.
		mustCommand(t, cfg, "", "", "ops", "schema", "-compact", name)

		var reqS, resS jsonschema.Schema
		if err := json.Unmarshal(contract.RequestSchema, &reqS); err != nil {
			t.Fatalf("%s requestSchema unmarshal: %v", name, err)
		}
		if err := json.Unmarshal(contract.ResultSchema, &resS); err != nil {
			t.Fatalf("%s resultSchema unmarshal: %v", name, err)
		}
		reqResolved, err := reqS.Resolve(nil)
		if err != nil {
			t.Fatalf("%s requestSchema resolve: %v", name, err)
		}
		resResolved, err := resS.Resolve(nil)
		if err != nil {
			t.Fatalf("%s resultSchema resolve: %v", name, err)
		}
		return reqResolved, resResolved
	}

	reqSchemas := make(map[string]*jsonschema.Resolved, len(wantOps))
	resSchemas := make(map[string]*jsonschema.Resolved, len(wantOps))
	for _, op := range wantOps {
		reqSchemas[op.name], resSchemas[op.name] = loadSchema(op.name)
		var sample any
		sampleRaw := mustCommand(t, cfg, "", "", "ops", "sample", op.name)
		if err := json.Unmarshal(sampleRaw, &sample); err != nil {
			t.Fatalf("%s sample decode: %v", op.name, err)
		}
		if err := reqSchemas[op.name].Validate(sample); err != nil {
			t.Fatalf("%s sample failed Draft 2020-12 requestSchema: %v", op.name, err)
		}
	}

	// 4. Schema-level rejection of malformed requests across all 4 close ops.
	badSchemaCases := []struct {
		op   string
		body string
	}{
		{"monthly-close-status", `{"month":"2026-13","asOf":"2026-07-02"}`},
		{"monthly-close-status", `{"month":"2026-06","asOf":"2026-07-02","quoteMaxAgeDays":91}`},
		{"monthly-close-status", `{"month":"2026-06","asOf":"2026-07-02","unknownField":true}`},
		{"close-month", `{"month":"2026-06","asOf":"bad-date"}`},
		{"close-month", `{"month":"2026-06","asOf":"2026-07-02","sweepShareBps":10001}`},
		{"net-worth-bridge", `{"fromDate":"2026-05-31","toDate":"2026-06-30","fromCloseMonth":"2026-05","toCloseMonth":"2026-06"}`},
		{"net-worth-bridge", `{"fromCloseMonth":"2026-05","toCloseMonth":"2026-06","fromRealEstateMarketValues":{"home":{"currency":"USD","amount":"500000.00"}}}`},
		{"net-worth-bridge", `{}`},
		{"household-deadlines", `{"from":"2026-06-01","through":"2026-12-31","categories":["unknown_category"]}`},
		{"household-deadlines", `{"from":"2026-06-01","through":"2026-12-31","estateReviewIntervalYears":11}`},
		{"household-deadlines", `{"from":"2026-06-01","through":"2026-12-31","unknownField":1}`},
	}
	for _, tc := range badSchemaCases {
		var val any
		if err := json.Unmarshal([]byte(tc.body), &val); err != nil {
			t.Fatalf("bad test JSON %s: %v", tc.body, err)
		}
		if err := reqSchemas[tc.op].Validate(val); err == nil {
			t.Errorf("%s requestSchema unexpectedly accepted malformed payload: %s", tc.op, tc.body)
		}
	}

	// 5. Seed synthetic household and verify live CLI execution, Draft 2020-12 validation,
	//    invalid-input RFC 6901 pointers, duplicate close-month already_exists, and Go/CLI JSON parity.
	db := filepath.Join(t.TempDir(), "close-ops.sqlite")
	seedCloseTestHousehold(t, db)
	ctx := context.Background()

	validateLive := func(op, reqJSON string) json.RawMessage {
		t.Helper()
		var reqAny any
		if err := json.Unmarshal([]byte(reqJSON), &reqAny); err != nil {
			t.Fatalf("%s req unmarshal: %v", op, err)
		}
		if err := reqSchemas[op].Validate(reqAny); err != nil {
			t.Fatalf("%s request failed schema: %v", op, err)
		}
		raw := mustCommand(t, cfg, db, reqJSON, "ops", op)
		var resAny any
		if err := json.Unmarshal(raw, &resAny); err != nil {
			t.Fatalf("%s res unmarshal: %v", op, err)
		}
		if err := resSchemas[op].Validate(resAny); err != nil {
			t.Fatalf("%s live response failed Draft 2020-12 resultSchema: %v\nresponse=%s", op, err, string(raw))
		}
		return raw
	}

	// 5a. monthly-close-status: open -> ready -> closed -> post-close drift, plus Go/CLI JSON parity.
	openRaw := validateLive("monthly-close-status", `{"month":"2026-06","asOf":"2026-06-15"}`)
	var openRes planning.MonthlyCloseStatusResult
	if err := json.Unmarshal(openRaw, &openRes); err != nil {
		t.Fatal(err)
	}
	if openRes.Status != planning.MonthlyCloseStatusOpen || openRes.CanClose {
		t.Fatalf("open status = %+v, want open/canClose=false", openRes)
	}

	readyReqJSON := `{"month":"2026-06","asOf":"2026-07-02","quoteMaxAgeDays":7}`
	readyRaw := validateLive("monthly-close-status", readyReqJSON)
	var readyRes planning.MonthlyCloseStatusResult
	if err := json.Unmarshal(readyRaw, &readyRes); err != nil {
		t.Fatal(err)
	}
	if readyRes.Status != planning.MonthlyCloseStatusReady || !readyRes.CanClose {
		t.Fatalf("ready status = %+v, want ready/canClose=true", readyRes)
	}

	hRead, err := planning.OpenReadOnly(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	var readyReq planning.MonthlyCloseStatusRequest
	if err := json.Unmarshal([]byte(readyReqJSON), &readyReq); err != nil {
		t.Fatal(err)
	}
	goReady, err := hRead.MonthlyCloseStatus(ctx, readyReq)
	_ = hRead.Close()
	if err != nil {
		t.Fatalf("Go MonthlyCloseStatus: %v", err)
	}
	assertCloseJSONParity(t, "monthly-close-status(ready)", readyRaw, goReady)

	// 5b. close-month: reject when open (asOf < monthEnd), succeed for 2026-05 and 2026-06,
	//     and deterministically map duplicate close-month ErrAlreadyExists -> already_exists.
	openCloseEnv, openCloseErr := command(t, cfg, db, `{"month":"2026-06","asOf":"2026-06-15"}`, "ops", "close-month")
	if openCloseErr == nil || openCloseEnv.Error == nil || openCloseEnv.Error.Code != "invalid_input" || openCloseEnv.Error.Pointer != "/asOf" {
		t.Fatalf("early close-month = env:%+v err:%v, want invalid_input at /asOf", openCloseEnv, openCloseErr)
	}

	// Close 2026-05 and 2026-06 cleanly.
	validateLive("close-month", `{"month":"2026-05","asOf":"2026-06-02","actorEntityId":"alex","notes":"Synthetic May 2026 close"}`)
	closedJuneRaw := validateLive("close-month", `{"month":"2026-06","asOf":"2026-07-02","actorEntityId":"alex","notes":"Synthetic June 2026 close"}`)
	var closedJune planning.VersionedEnvelope[planning.MonthlyClose]
	if err := json.Unmarshal(closedJuneRaw, &closedJune); err != nil {
		t.Fatal(err)
	}
	if closedJune.Revision != "1" || closedJune.Status != planning.EnvelopeStatusActive || closedJune.Payload.Month != "2026-06" {
		t.Fatalf("unexpected close-month envelope: %+v", closedJune)
	}

	// Duplicate close-month -> already_exists (wraps planning.ErrAlreadyExists) with zero mutation.
	dupEnv, dupErr := command(t, cfg, db, `{"month":"2026-06","asOf":"2026-07-03","actorEntityId":"alex"}`, "ops", "close-month")
	if !errors.Is(dupErr, planning.ErrAlreadyExists) || dupEnv.Error == nil || dupEnv.Error.Code != "already_exists" {
		t.Fatalf("duplicate close-month = env:%+v err:%v, want ErrAlreadyExists / already_exists", dupEnv, dupErr)
	}

	// monthly-close-status after close returns status="closed" with populated closedRecord and zero drift.
	closedStatusRaw := validateLive("monthly-close-status", readyReqJSON)
	var closedStatus planning.MonthlyCloseStatusResult
	if err := json.Unmarshal(closedStatusRaw, &closedStatus); err != nil {
		t.Fatal(err)
	}
	if closedStatus.Status != planning.MonthlyCloseStatusClosed || closedStatus.CanClose || closedStatus.ClosedRecord == nil || closedStatus.ChangedSinceClose {
		t.Fatalf("closed status = %+v, want closed with closedRecord and changedSinceClose=false", closedStatus)
	}
	hRead2, err := planning.OpenReadOnly(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	goClosedStatus, err := hRead2.MonthlyCloseStatus(ctx, readyReq)
	_ = hRead2.Close()
	if err != nil {
		t.Fatal(err)
	}
	assertCloseJSONParity(t, "monthly-close-status(closed)", closedStatusRaw, goClosedStatus)

	// 5c. net-worth-bridge: date mode AND saved-close mode, exact-cent identity, Go/CLI JSON parity.
	dateBridgeReqJSON := `{"fromDate":"2026-05-31","toDate":"2026-06-30","extraTaxAndFeeCategories":["estimated-tax"]}`
	dateBridgeRaw := validateLive("net-worth-bridge", dateBridgeReqJSON)
	var dateBridgeReq planning.NetWorthBridgeRequest
	if err := json.Unmarshal([]byte(dateBridgeReqJSON), &dateBridgeReq); err != nil {
		t.Fatal(err)
	}
	hRead3, err := planning.OpenReadOnly(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	goDateBridge, err := hRead3.NetWorthBridge(ctx, dateBridgeReq)
	_ = hRead3.Close()
	if err != nil {
		t.Fatalf("Go NetWorthBridge(date): %v", err)
	}
	assertCloseJSONParity(t, "net-worth-bridge(date)", dateBridgeRaw, goDateBridge)

	closeBridgeReqJSON := `{"fromCloseMonth":"2026-05","toCloseMonth":"2026-06"}`
	closeBridgeRaw := validateLive("net-worth-bridge", closeBridgeReqJSON)
	var closeBridgeReq planning.NetWorthBridgeRequest
	if err := json.Unmarshal([]byte(closeBridgeReqJSON), &closeBridgeReq); err != nil {
		t.Fatal(err)
	}
	hRead4, err := planning.OpenReadOnly(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	goCloseBridge, err := hRead4.NetWorthBridge(ctx, closeBridgeReq)
	_ = hRead4.Close()
	if err != nil {
		t.Fatalf("Go NetWorthBridge(close): %v", err)
	}
	assertCloseJSONParity(t, "net-worth-bridge(saved-close)", closeBridgeRaw, goCloseBridge)

	// 5d. household-deadlines: live response validation and Go/CLI JSON parity.
	deadlinesReqJSON := `{"from":"2026-06-01","through":"2026-12-31","asOf":"2026-06-15","owners":[{"id":"alex","birthDate":"1953-04-15"}],"includeStatutoryDefaults":true,"estateReviewIntervalYears":3}`
	deadlinesRaw := validateLive("household-deadlines", deadlinesReqJSON)
	var deadlinesReq planning.HouseholdDeadlinesRequest
	if err := json.Unmarshal([]byte(deadlinesReqJSON), &deadlinesReq); err != nil {
		t.Fatal(err)
	}
	hRead5, err := planning.OpenReadOnly(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	goDeadlines, err := hRead5.HouseholdDeadlines(ctx, deadlinesReq)
	_ = hRead5.Close()
	if err != nil {
		t.Fatalf("Go HouseholdDeadlines: %v", err)
	}
	assertCloseJSONParity(t, "household-deadlines", deadlinesRaw, goDeadlines)

	// 5e. Post-close drift detection triggers changedSinceClose=true while still validating under Draft 2020-12.
	mustCommand(t, cfg, db, `{"effectiveAt":"2026-07-05","payload":{"id":"ren","kind":"person","displayName":"Ren Rivera"}}`, "ops", "save-household-entity")
	driftedRaw := validateLive("monthly-close-status", readyReqJSON)
	var drifted planning.MonthlyCloseStatusResult
	if err := json.Unmarshal(driftedRaw, &drifted); err != nil {
		t.Fatal(err)
	}
	if !drifted.ChangedSinceClose || len(drifted.ChangedDomainsSinceClose) == 0 {
		t.Fatalf("expected changedSinceClose=true after post-close entity save, got %+v", drifted)
	}

	// Reconcile 2026-07 so actorEntityId provenance rejection runs after readiness passes,
	// while leaving 2026-08 unreconciled to verify blocking-gate rejection.
	mustCommand(t, cfg, db, `{"month":"2026-07","actual":{"currency":"USD","amount":"30500.00"}}`, "ops", "reconcile-month")

	// 6. Live CLI invalid-input rejection with RFC 6901 pointers across all 4 close ops.
	invalidLiveCases := []struct {
		op      string
		body    string
		code    string
		pointer string
	}{
		{"monthly-close-status", `{"month":"2026-13","asOf":"2026-07-02"}`, "invalid_input", "/month"},
		{"monthly-close-status", `{"month":"2026-06","asOf":"2026-07-02","quoteMaxAgeDays":91}`, "invalid_input", "/quoteMaxAgeDays"},
		{"close-month", `{"month":"2026-07","asOf":"2026-08-01","notes":"-----BEGIN PRIVATE KEY-----"}`, "invalid_input", "/notes"},
		{"close-month", `{"month":"2026-07","asOf":"2026-08-01","actorEntityId":"missing-entity"}`, "invalid_input", "/actorEntityId"},
		{"close-month", `{"month":"2026-08","asOf":"2026-09-01"}`, "invalid_input", ""},
		{"net-worth-bridge", `{"fromDate":"2026-06-30","toDate":"2026-05-31"}`, "invalid_input", "/toDate"},
		{"net-worth-bridge", `{"fromDate":"2026-05-31","toDate":"2026-06-30","fromCloseMonth":"2026-05","toCloseMonth":"2026-06"}`, "invalid_input", ""},
		{"net-worth-bridge", `{"fromCloseMonth":"2026-05","toCloseMonth":"2026-06","fromRealEstateMarketValues":{"home":{"currency":"USD","amount":"100000.00"}}}`, "invalid_input", "/fromRealEstateMarketValues"},
		{"household-deadlines", `{"from":"2026-12-31","through":"2026-06-01"}`, "invalid_input", "/through"},
		{"household-deadlines", `{"from":"2026-06-01","through":"2026-12-31","categories":["bogus"]}`, "invalid_input", "/categories/0"},
		{"household-deadlines", `{"from":"2026-06-01","through":"2026-12-31","estateReviewIntervalYears":0}`, "invalid_input", "/estateReviewIntervalYears"},
	}
	for _, tc := range invalidLiveCases {
		env, err := command(t, cfg, db, tc.body, "ops", tc.op)
		if err == nil || env.Error == nil || env.Error.Code != tc.code {
			t.Errorf("%s(%s): got env=%+v err=%v, want code=%s", tc.op, tc.body, env, err, tc.code)
			continue
		}
		if tc.pointer != "" && env.Error.Pointer != tc.pointer {
			t.Errorf("%s(%s): got pointer=%q, want %q (msg=%s)", tc.op, tc.body, env.Error.Pointer, tc.pointer, env.Error.Message)
		}
	}

	// 7. Read ops open via OpenReadOnly and never auto-create a missing SQLite database file.
	missingDB := filepath.Join(t.TempDir(), "never-created.sqlite")
	for _, tc := range []struct {
		op   string
		body string
	}{
		{"monthly-close-status", `{"month":"2026-06","asOf":"2026-07-02"}`},
		{"net-worth-bridge", `{"fromDate":"2026-05-31","toDate":"2026-06-30"}`},
		{"household-deadlines", `{"from":"2026-06-01","through":"2026-12-31"}`},
	} {
		if _, err := command(t, cfg, missingDB, tc.body, "ops", tc.op); err == nil {
			t.Fatalf("%s on missing DB unexpectedly succeeded", tc.op)
		}
		if _, statErr := os.Stat(missingDB); !os.IsNotExist(statErr) {
			t.Fatalf("%s created missing SQLite file %s", tc.op, missingDB)
		}
	}
}

func assertCloseJSONParity(t *testing.T, label string, cliRaw json.RawMessage, goVal any) {
	t.Helper()
	goBytes, err := json.Marshal(goVal)
	if err != nil {
		t.Fatalf("%s marshal Go value: %v", label, err)
	}
	var cliCompact, goCompact bytes.Buffer
	if err := json.Compact(&cliCompact, cliRaw); err != nil {
		t.Fatalf("%s compact CLI JSON: %v", label, err)
	}
	if err := json.Compact(&goCompact, goBytes); err != nil {
		t.Fatalf("%s compact Go JSON: %v", label, err)
	}
	if !bytes.Equal(cliCompact.Bytes(), goCompact.Bytes()) {
		t.Fatalf("%s Go/CLI JSON mismatch:\nCLI: %s\nGo:  %s", label, cliCompact.String(), goCompact.String())
	}
}

func TestCloseHouseholdDeadlinesTaxYearPositionReconciliationSchema(t *testing.T) {
	requireSQLite(t)
	cfg := cli.Config{}
	db := filepath.Join(t.TempDir(), "close-deadlines-wc5.sqlite")
	ctx := t.Context()

	var contract struct {
		ResultSchema json.RawMessage `json:"resultSchema"`
	}
	if err := json.Unmarshal(mustCommand(t, cfg, "", "", "ops", "schema", "household-deadlines"), &contract); err != nil {
		t.Fatalf("ops schema household-deadlines: %v", err)
	}
	var resS jsonschema.Schema
	if err := json.Unmarshal(contract.ResultSchema, &resS); err != nil {
		t.Fatalf("unmarshal resultSchema: %v", err)
	}
	resSchema, err := resS.Resolve(nil)
	if err != nil {
		t.Fatalf("resolve resultSchema: %v", err)
	}

	h, err := planning.Open(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	posEnv, err := h.SaveTaxYearPosition(ctx, planning.SaveTaxYearPositionRequest{
		EffectiveAt: "2026-01-15",
		Payload: planning.TaxYearPosition{
			TaxYear:      2026,
			FilingStatus: planning.TaxYearFilingStatusSingle,
			PriorYearSafeHarbor: &planning.PriorYearSafeHarborAnchor{
				ReturnFiled: true,
				AGI:         planning.USDFromCents(120_000_00),
				TotalTax:    planning.USDFromCents(20_000_00),
			},
			EstimatedTaxPayments: []planning.EstimatedTaxPaymentRecord{
				{ID: "q1", Jurisdiction: planning.TaxJurisdictionFederal, Quarter: 1, PaymentDate: "2026-04-14", Amount: planning.USDFromCents(5_000_00)},
				{ID: "q2", Jurisdiction: planning.TaxJurisdictionFederal, Quarter: 2, PaymentDate: "2026-06-15", Amount: planning.USDFromCents(3_250_00)},
			},
		},
	})
	if err != nil {
		_ = h.Close()
		t.Fatal(err)
	}
	_ = h.Close()

	reqJSON := `{"from":"2026-01-01","through":"2027-01-31","asOf":"2026-06-20","categories":["estimated_tax"]}`
	raw := mustCommand(t, cfg, db, reqJSON, "ops", "household-deadlines")
	var anyObj map[string]any
	if err := json.Unmarshal(raw, &anyObj); err != nil {
		t.Fatal(err)
	}
	if err := resSchema.Validate(anyObj); err != nil {
		t.Fatalf("Worked Case 5 household-deadlines failed Draft 2020-12 schema: %v\n%s", err, raw)
	}
	var res planning.HouseholdDeadlinesResult
	if err := json.Unmarshal(raw, &res); err != nil {
		t.Fatal(err)
	}
	byID := make(map[string]planning.HouseholdDeadlineItem, len(res.Deadlines))
	for _, d := range res.Deadlines {
		byID[d.ID] = d
	}
	if q1 := byID["estimated-tax:2026-q1"]; q1.PaymentStatus != planning.DeadlinePaymentStatusPaid || q1.Severity != planning.DeadlineSeverityInfo || q1.Status != planning.DeadlineStatusOverdue {
		t.Fatalf("CLI Worked Case 5 Q1 = %+v", q1)
	}
	if q2 := byID["estimated-tax:2026-q2"]; q2.PaymentStatus != planning.DeadlinePaymentStatusPartial || q2.Severity != planning.DeadlineSeverityCritical || q2.RemainingAmount == nil || q2.RemainingAmount.Cents() != 1_750_00 {
		t.Fatalf("CLI Worked Case 5 Q2 = %+v", q2)
	}

	// Unknown-target control validates cleanly against Draft 2020-12 schema with remainingAmount omitted.
	h2, err := planning.Open(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h2.SaveTaxYearPosition(ctx, planning.SaveTaxYearPositionRequest{
		EffectiveAt:      "2026-06-20",
		ExpectedRevision: posEnv.Revision,
		Payload: planning.TaxYearPosition{
			TaxYear: 2026,
			EstimatedTaxPayments: []planning.EstimatedTaxPaymentRecord{
				{ID: "q1", Jurisdiction: planning.TaxJurisdictionFederal, Quarter: 1, PaymentDate: "2026-04-14", Amount: planning.USDFromCents(5_000_00)},
			},
		},
	}); err != nil {
		_ = h2.Close()
		t.Fatal(err)
	}
	_ = h2.Close()

	rawUnknown := mustCommand(t, cfg, db, reqJSON, "ops", "household-deadlines")
	var unkObj map[string]any
	if err := json.Unmarshal(rawUnknown, &unkObj); err != nil {
		t.Fatal(err)
	}
	if err := resSchema.Validate(unkObj); err != nil {
		t.Fatalf("unknown-target household-deadlines failed Draft 2020-12 schema: %v\n%s", err, rawUnknown)
	}
}
