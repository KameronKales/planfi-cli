package cli_test

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/KameronKales/planfi-cli/cli"
	"github.com/KameronKales/planfi-cli/planning"
	"github.com/google/jsonschema-go/jsonschema"
)

func TestOpportunityBriefQuietModeContractAndSchema(t *testing.T) {
	requireSQLite(t)
	cfg := cli.Config{}
	db := filepath.Join(t.TempDir(), "brief-quiet.sqlite")

	// Fetch live Draft 2020-12 request and result schemas.
	schemaRaw := mustCommand(t, cfg, "", "", "ops", "schema", "household-opportunity-brief")
	var spec struct {
		RequestSchema jsonschema.Schema `json:"requestSchema"`
		ResultSchema  jsonschema.Schema `json:"resultSchema"`
	}
	if err := json.Unmarshal(schemaRaw, &spec); err != nil {
		t.Fatalf("decode schema: %v", err)
	}
	reqSchema, err := spec.RequestSchema.Resolve(nil)
	if err != nil {
		t.Fatalf("resolve requestSchema: %v", err)
	}
	resSchema, err := spec.ResultSchema.Resolve(nil)
	if err != nil {
		t.Fatalf("resolve resultSchema: %v", err)
	}

	// 1. Validate request schema accepts valid quietMode / includeSuppressed combinations.
	for _, validReq := range []string{
		`{"asOf":"2026-06-30"}`,
		`{"asOf":"2026-06-30","quietMode":false}`,
		`{"asOf":"2026-06-30","quietMode":false,"includeSuppressed":false}`,
		`{"asOf":"2026-06-30","quietMode":true}`,
		`{"asOf":"2026-06-30","quietMode":true,"includeSuppressed":false}`,
		`{"asOf":"2026-06-30","quietMode":true,"includeSuppressed":true}`,
	} {
		var v any
		if err := json.Unmarshal([]byte(validReq), &v); err != nil {
			t.Fatal(err)
		}
		if err := reqSchema.Validate(v); err != nil {
			t.Fatalf("requestSchema rejected valid request %s: %v", validReq, err)
		}
	}

	// 2. Validate request schema rejects invalid combinations and bad types.
	for _, badReq := range []string{
		`{"asOf":"2026-06-30","includeSuppressed":true}`,
		`{"asOf":"2026-06-30","quietMode":false,"includeSuppressed":true}`,
		`{"asOf":"2026-06-30","quietMode":"true"}`,
		`{"asOf":"2026-06-30","includeSuppressed":"false"}`,
		`{"asOf":"2026-06-30","quietMode":null}`,
	} {
		var v any
		if err := json.Unmarshal([]byte(badReq), &v); err != nil {
			t.Fatal(err)
		}
		if err := reqSchema.Validate(v); err == nil {
			t.Fatalf("requestSchema accepted invalid request %s", badReq)
		}
	}

	// 3. Seed Worked Case F-4 household via CLI ops + planning API for mandate & exception state.
	mustCommand(t, cfg, db, `{"date":"2026-06-01","amount":{"currency":"USD","amount":"2199.99"}}`, "ops", "set-opening-cash")
	for _, entryReq := range []string{
		`{"entry":{"id":"utility","name":"Utility Bill","kind":"expense","category":"utilities","frequency":"once","startDate":"2026-06-10","amount":{"currency":"USD","amount":"100.00"}}}`,
		`{"entry":{"id":"insurance","name":"Insurance Bill","kind":"expense","category":"insurance","frequency":"once","startDate":"2026-06-12","amount":{"currency":"USD","amount":"100.00"}}}`,
		`{"entry":{"id":"rent","name":"Rent Payment","kind":"expense","category":"housing","frequency":"once","startDate":"2026-06-20","amount":{"currency":"USD","amount":"920.00"}}}`,
	} {
		mustCommand(t, cfg, db, entryReq, "ops", "save-entry")
	}
	mustCommand(t, cfg, db, `{
		"destination": "checking",
		"bankId": "bank-1",
		"accountId": "acct-1",
		"statement": "Date,Payee,Ref,Amount\n2026-06-10,Utility Bill,u-1,-599.99\n2026-06-12,Insurance Bill,i-1,-600.00\n2026-06-20,Rent Payment,r-1,-920.00\n",
		"csvMapping": {
			"accountType": "deposit",
			"currency": "USD",
			"dateFormat": "YYYY-MM-DD",
			"dateColumn": "Date",
			"payeeColumn": "Payee",
			"referenceColumn": "Ref",
			"amountColumn": "Amount"
		}
	}`, "ops", "import-bank-statement")

	h, err := planning.Open(t.Context(), db)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.SaveHouseholdMandate(context.Background(), planning.SaveHouseholdMandateRequest{
		EffectiveAt: "2026-06-01",
		Payload: planning.HouseholdMandate{
			CashReserveFloor:    planning.USDFromCents(0),
			CashReserveTarget:   planning.USDFromCents(20_000_00),
			MonthlyInvestTarget: planning.USDFromCents(1_000_00),
			AllocationTargets: []planning.MandateAllocationTarget{
				{AssetClass: "us_equity", TargetBps: 7000, BandBps: 500},
				{AssetClass: "bonds", TargetBps: 3000, BandBps: 500},
			},
			MaxSingleStockBps:           1500,
			MinUmbrellaCoverageRatioBps: 10000,
			TaxPriorityOrder:            []string{planning.TaxPriorityEmergencyCash},
			AlertMaterialityUSD:         planning.USDFromCents(500_00),
			FamilyPriorities:            []string{},
		},
	}); err != nil {
		_ = h.Close()
		t.Fatal(err)
	}
	if _, err := h.SaveExceptionState(context.Background(), planning.SaveExceptionStateRequest{
		EffectiveAt: "2026-06-15",
		Payload: planning.ExceptionState{
			Fingerprint:  "household_risk:umbrella_liability_gap",
			Status:       planning.ExceptionStatusSnoozed,
			SnoozedUntil: "2026-07-01",
			Note:         "Waiting for broker umbrella quote",
		},
	}); err != nil {
		_ = h.Close()
		t.Fatal(err)
	}
	if err := h.Close(); err != nil {
		t.Fatal(err)
	}

	// 4. Live CLI rejects includeSuppressed: true without quietMode: true at /includeSuppressed.
	for _, badCLIReq := range []string{
		`{"asOf":"2026-06-30","includeSuppressed":true}`,
		`{"asOf":"2026-06-30","quietMode":false,"includeSuppressed":true}`,
	} {
		rep, err := command(t, cfg, db, badCLIReq, "ops", "household-opportunity-brief")
		if err == nil {
			t.Fatalf("expected error for %s, got result=%s", badCLIReq, rep.Result)
		}
		if rep.Error == nil || rep.Error.Code != "invalid_input" || rep.Error.Pointer != "/includeSuppressed" {
			t.Fatalf("unexpected CLI error for %s: %+v", badCLIReq, rep.Error)
		}
	}

	// 5. Default vs quietMode: false produce 100% byte-identical live JSON responses validating under Draft 2020-12.
	defaultReq := `{"asOf":"2026-06-30","householdRisk":{"netWorthOverrideUsd":{"currency":"USD","amount":"1000000.00"}}}`
	falseReq := `{"asOf":"2026-06-30","quietMode":false,"householdRisk":{"netWorthOverrideUsd":{"currency":"USD","amount":"1000000.00"}}}`
	defaultRaw := mustCommand(t, cfg, db, defaultReq, "ops", "household-opportunity-brief")
	falseRaw := mustCommand(t, cfg, db, falseReq, "ops", "household-opportunity-brief")
	if !bytes.Equal(defaultRaw, falseRaw) {
		t.Fatalf("quietMode:false response differs from default:\ndefault: %s\nfalse:   %s", defaultRaw, falseRaw)
	}
	var defaultAny map[string]any
	if err := json.Unmarshal(defaultRaw, &defaultAny); err != nil {
		t.Fatal(err)
	}
	if err := resSchema.Validate(defaultAny); err != nil {
		t.Fatalf("default resultSchema validation failed: %v", err)
	}
	if _, ok := defaultAny["quietSummary"]; ok {
		t.Fatalf("expected quietSummary omitted in default result: %s", defaultRaw)
	}
	if _, ok := defaultAny["suppressedOpportunities"]; ok {
		t.Fatalf("expected suppressedOpportunities omitted in default result: %s", defaultRaw)
	}

	// 6. quietMode: true (includeSuppressed omitted) validates under Draft 2020-12 and omits suppressedOpportunities.
	quietReq := `{"asOf":"2026-06-30","quietMode":true,"householdRisk":{"netWorthOverrideUsd":{"currency":"USD","amount":"1000000.00"}}}`
	quietRaw := mustCommand(t, cfg, db, quietReq, "ops", "household-opportunity-brief")
	var quietAny map[string]any
	if err := json.Unmarshal(quietRaw, &quietAny); err != nil {
		t.Fatal(err)
	}
	if err := resSchema.Validate(quietAny); err != nil {
		t.Fatalf("quietMode=true resultSchema validation failed: %v", err)
	}
	if _, ok := quietAny["suppressedOpportunities"]; ok {
		t.Fatalf("expected suppressedOpportunities omitted when includeSuppressed is omitted: %s", quietRaw)
	}

	// 7. quietMode: true + includeSuppressed: true on 2026-06-30 (Worked Case F-4).
	quietIncReq := `{"asOf":"2026-06-30","quietMode":true,"includeSuppressed":true,"householdRisk":{"netWorthOverrideUsd":{"currency":"USD","amount":"1000000.00"}}}`
	var quietIncReqAny any
	if err := json.Unmarshal([]byte(quietIncReq), &quietIncReqAny); err != nil {
		t.Fatal(err)
	}
	if err := reqSchema.Validate(quietIncReqAny); err != nil {
		t.Fatalf("quietIncReq failed requestSchema: %v", err)
	}
	quietIncRaw := mustCommand(t, cfg, db, quietIncReq, "ops", "household-opportunity-brief")
	var quietIncAny map[string]any
	if err := json.Unmarshal(quietIncRaw, &quietIncAny); err != nil {
		t.Fatal(err)
	}
	if err := resSchema.Validate(quietIncAny); err != nil {
		t.Fatalf("quietInc resultSchema validation failed: %v", err)
	}
	var quietIncRes planning.OpportunityBriefResult
	if err := json.Unmarshal(quietIncRaw, &quietIncRes); err != nil {
		t.Fatal(err)
	}
	if len(quietIncRes.Sections) != 14 {
		t.Fatalf("sections len = %d, want 14", len(quietIncRes.Sections))
	}
	sumSec := 0
	for _, s := range quietIncRes.Sections {
		sumSec += s.OpportunityCount
	}
	if sumSec != len(quietIncRes.Opportunities) || len(quietIncRes.Opportunities) != 2 {
		t.Fatalf("section sum=%d, len(opportunities)=%d, want 2", sumSec, len(quietIncRes.Opportunities))
	}
	if quietIncRes.QuietSummary == nil || quietIncRes.QuietSummary.TotalBeforeFiltering != 4 || quietIncRes.QuietSummary.RemainingCount != 2 || quietIncRes.QuietSummary.SuppressedCount != 2 || quietIncRes.QuietSummary.SuppressedBySnooze != 1 || quietIncRes.QuietSummary.SuppressedByMateriality != 1 {
		t.Fatalf("unexpected quietSummary: %+v", quietIncRes.QuietSummary)
	}
	if len(quietIncRes.SuppressedOpportunities) != 2 {
		t.Fatalf("suppressedOpportunities len = %d, want 2", len(quietIncRes.SuppressedOpportunities))
	}

	// 8. Wake-up on asOf == snoozedUntil ("2026-07-01") validates under Draft 2020-12.
	wakeReq := `{"asOf":"2026-07-01","quietMode":true,"includeSuppressed":true,"householdRisk":{"netWorthOverrideUsd":{"currency":"USD","amount":"1000000.00"}}}`
	wakeRaw := mustCommand(t, cfg, db, wakeReq, "ops", "household-opportunity-brief")
	var wakeAny map[string]any
	if err := json.Unmarshal(wakeRaw, &wakeAny); err != nil {
		t.Fatal(err)
	}
	if err := resSchema.Validate(wakeAny); err != nil {
		t.Fatalf("wake-up resultSchema validation failed: %v", err)
	}
	var wakeRes planning.OpportunityBriefResult
	if err := json.Unmarshal(wakeRaw, &wakeRes); err != nil {
		t.Fatal(err)
	}
	if wakeRes.QuietSummary == nil || wakeRes.QuietSummary.SuppressedBySnooze != 0 {
		t.Fatalf("expected suppressedBySnooze=0 on 2026-07-01, got %+v", wakeRes.QuietSummary)
	}

	// 9. Negative result schema assertions for strict Draft 2020-12 invariants.
	clone := func(src map[string]any) map[string]any {
		raw, err := json.Marshal(src)
		if err != nil {
			t.Fatal(err)
		}
		var dst map[string]any
		if err := json.Unmarshal(raw, &dst); err != nil {
			t.Fatal(err)
		}
		return dst
	}

	// (a) suppressedOpportunities without quietSummary rejected.
	noSummary := clone(quietIncAny)
	delete(noSummary, "quietSummary")
	if err := resSchema.Validate(noSummary); err == nil {
		t.Fatalf("resultSchema accepted suppressedOpportunities without quietSummary")
	}

	// (b) quietSummary.enabled == false rejected.
	badEnabled := clone(quietIncAny)
	badEnabled["quietSummary"].(map[string]any)["enabled"] = false
	if err := resSchema.Validate(badEnabled); err == nil {
		t.Fatalf("resultSchema accepted quietSummary.enabled=false")
	}

	// (c) exception_snoozed without snoozedUntil rejected.
	missingSnooze := clone(quietIncAny)
	delete(missingSnooze["suppressedOpportunities"].([]any)[1].(map[string]any), "snoozedUntil")
	if err := resSchema.Validate(missingSnooze); err == nil {
		t.Fatalf("resultSchema accepted exception_snoozed without snoozedUntil")
	}

	// (d) exception_resolved with snoozedUntil rejected.
	resolvedWithSnooze := clone(quietIncAny)
	resolvedWithSnooze["suppressedOpportunities"].([]any)[1].(map[string]any)["reason"] = "exception_resolved"
	if err := resSchema.Validate(resolvedWithSnooze); err == nil {
		t.Fatalf("resultSchema accepted exception_resolved with snoozedUntil")
	}

	// (e) below_materiality with exceptionNote rejected.
	matWithNote := clone(quietIncAny)
	matWithNote["suppressedOpportunities"].([]any)[0].(map[string]any)["exceptionNote"] = "should be rejected"
	if err := resSchema.Validate(matWithNote); err == nil {
		t.Fatalf("resultSchema accepted below_materiality with exceptionNote")
	}

	// (f) unknown suppression reason rejected.
	badReason := clone(quietIncAny)
	badReason["suppressedOpportunities"].([]any)[0].(map[string]any)["reason"] = "muted_unknown"
	if err := resSchema.Validate(badReason); err == nil {
		t.Fatalf("resultSchema accepted unknown suppression reason")
	}
}
