package main

import (
	"encoding/json"
	"path/filepath"
	"reflect"
	"slices"
	"testing"

	"github.com/KameronKales/planfi-cli/planning"
)

func TestHouseholdChangesCLI(t *testing.T) {
	db := filepath.Join(t.TempDir(), "changes.sqlite")

	callChanges := func(req any) planning.HouseholdChangesResult {
		t.Helper()
		raw, err := json.Marshal(req)
		if err != nil {
			t.Fatal(err)
		}
		env, err := runCLIJSON(t, db, string(raw), "ops", "household-changes")
		if err != nil || env["ok"] != true {
			t.Fatalf("ops household-changes failed: err=%v env=%+v", err, env)
		}
		resBytes, err := json.Marshal(env["result"])
		if err != nil {
			t.Fatal(err)
		}
		var out planning.HouseholdChangesResult
		if err := json.Unmarshal(resBytes, &out); err != nil {
			t.Fatal(err)
		}
		return out
	}

	// 1. Omitted since returns fullResyncRequired: true and current HouseholdState.
	initial := callChanges(map[string]any{})
	if !initial.FullResyncRequired {
		t.Fatalf("expected fullResyncRequired=true on initial call, got %+v", initial)
	}
	if initial.State.Digest == "" || len(initial.ChangedDomains) != 0 || len(initial.ChangedBudgetKeys) != 0 {
		t.Fatalf("unexpected initial changes payload: %+v", initial)
	}

	// 2. Repeat call with returned state returns empty change lists and fullResyncRequired: false.
	repeatEmpty := callChanges(planning.HouseholdChangesRequest{Since: &initial.State})
	if repeatEmpty.FullResyncRequired || len(repeatEmpty.ChangedDomains) != 0 {
		t.Fatalf("expected clean no-op repeat, got %+v", repeatEmpty)
	}

	// 3. Targeted edits across budget, scenarios, accounts, and quotes via CLI ops.
	cashEnv, err := runCLIJSON(t, db, `{"date":"2026-01-01","amount":{"currency":"USD","amount":"4321.09"}}`, "ops", "set-opening-cash")
	if err != nil || cashEnv["ok"] != true {
		t.Fatalf("set-opening-cash failed: %v %+v", err, cashEnv)
	}
	entryEnv, err := runCLIJSON(t, db, `{"entry":{"id":"internet","name":"Internet","kind":"expense","frequency":"monthly","startDate":"2026-01-01","amount":{"currency":"USD","amount":"89.99"}}}`, "ops", "save-entry")
	if err != nil || entryEnv["ok"] != true {
		t.Fatalf("save-entry failed: %v %+v", err, entryEnv)
	}
	entryRev := entryEnv["result"].(map[string]any)["revision"].(string)

	planRaw, err := json.Marshal(testPlan())
	if err != nil {
		t.Fatal(err)
	}
	createScenReq, err := json.Marshal(map[string]any{"scenario": "main", "plan": json.RawMessage(planRaw)})
	if err != nil {
		t.Fatal(err)
	}
	if scenEnv, err := runCLIJSON(t, db, string(createScenReq), "ops", "create-scenario"); err != nil || scenEnv["ok"] != true {
		t.Fatalf("create-scenario failed: %v %+v", err, scenEnv)
	}
	if acctEnv, err := runCLIJSON(t, db, `{"account":{"id":"broker-1","name":"Brokerage","kind":"brokerage","owners":["Juniper"],"institution":"Example","asOf":"2026-01-31","balance":{"status":"known","value":{"currency":"USD","amount":"15000.00"}}}}`, "ops", "save-investment-account"); err != nil || acctEnv["ok"] != true {
		t.Fatalf("save-investment-account failed: %v %+v", err, acctEnv)
	}
	if quoteEnv, err := runCLIJSON(t, db, `{"items":[{"symbol":"VTI","price":{"currency":"USD","amount":"250.25"},"asOf":"2026-01-31T16:00:00Z","source":"synthetic"}]}`, "ops", "save-quotes"); err != nil || quoteEnv["ok"] != true {
		t.Fatalf("save-quotes failed: %v %+v", err, quoteEnv)
	}

	delta1 := callChanges(planning.HouseholdChangesRequest{Since: &repeatEmpty.State})
	if delta1.FullResyncRequired {
		t.Fatalf("expected fullResyncRequired=false after targeted edits")
	}
	if !slices.Equal(delta1.ChangedDomains, []string{"accounts", "budget", "quotes", "scenarios"}) {
		t.Fatalf("changedDomains = %v, want [accounts budget quotes scenarios]", delta1.ChangedDomains)
	}
	if !slices.Equal(delta1.ChangedScenarioIDs, []string{"main"}) || len(delta1.RemovedScenarioIDs) != 0 {
		t.Fatalf("unexpected scenario delta: changed=%v removed=%v", delta1.ChangedScenarioIDs, delta1.RemovedScenarioIDs)
	}
	if !slices.Equal(delta1.ChangedAccountIDs, []string{"broker-1"}) || len(delta1.RemovedAccountIDs) != 0 {
		t.Fatalf("unexpected account delta: changed=%v removed=%v", delta1.ChangedAccountIDs, delta1.RemovedAccountIDs)
	}
	if !slices.Equal(delta1.ChangedBudgetKeys, []string{"@cash", "internet"}) || len(delta1.RemovedBudgetKeys) != 0 {
		t.Fatalf("unexpected budget delta: changed=%v removed=%v", delta1.ChangedBudgetKeys, delta1.RemovedBudgetKeys)
	}

	// 4. Delete budget entry -> reported exclusively in removedBudgetKeys.
	delReq, _ := json.Marshal(map[string]any{"id": "internet", "revision": entryRev})
	if delEnv, err := runCLIJSON(t, db, string(delReq), "ops", "delete-entry"); err != nil || delEnv["ok"] != true {
		t.Fatalf("delete-entry failed: %v %+v", err, delEnv)
	}
	delta2 := callChanges(planning.HouseholdChangesRequest{Since: &delta1.State})
	if delta2.FullResyncRequired {
		t.Fatalf("expected fullResyncRequired=false after delete-entry")
	}
	if !slices.Equal(delta2.ChangedDomains, []string{"budget"}) ||
		len(delta2.ChangedBudgetKeys) != 0 ||
		!slices.Equal(delta2.RemovedBudgetKeys, []string{"internet"}) ||
		len(delta2.ChangedScenarioIDs) != 0 ||
		len(delta2.ChangedAccountIDs) != 0 {
		t.Fatalf("unexpected delta after delete-entry: %+v", delta2)
	}

	// 5. Repeat call with returned state yields empty change lists and matches Go StateChanges.
	repeatAfter := callChanges(planning.HouseholdChangesRequest{Since: &delta2.State})
	if repeatAfter.FullResyncRequired ||
		len(repeatAfter.ChangedDomains) != 0 ||
		len(repeatAfter.ChangedScenarioIDs) != 0 ||
		len(repeatAfter.RemovedScenarioIDs) != 0 ||
		len(repeatAfter.ChangedAccountIDs) != 0 ||
		len(repeatAfter.RemovedAccountIDs) != 0 ||
		len(repeatAfter.ChangedBudgetKeys) != 0 ||
		len(repeatAfter.RemovedBudgetKeys) != 0 {
		t.Fatalf("expected empty repeat delta, got %+v", repeatAfter)
	}
	h, err := planning.Open(t.Context(), db)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	goRepeat, err := h.StateChanges(t.Context(), planning.HouseholdChangesRequest{Since: &delta2.State})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(repeatAfter, goRepeat) {
		t.Fatalf("CLI vs Go StateChanges mismatch:\nCLI: %+v\nGo:  %+v", repeatAfter, goRepeat)
	}

	// 6. Invalid request payload returns structured invalid_input error and does not mutate state.
	badEnv, err := runCLIJSON(t, db, `{"unexpected":true}`, "ops", "household-changes")
	if err == nil || badEnv["ok"] != false {
		t.Fatalf("expected error for unknown field, got err=%v env=%+v", err, badEnv)
	}
	errObj := badEnv["error"].(map[string]any)
	if errObj["code"] != "invalid_input" {
		t.Fatalf("expected invalid_input code, got %+v", errObj)
	}
	afterErr := callChanges(planning.HouseholdChangesRequest{Since: &repeatAfter.State})
	if !reflect.DeepEqual(afterErr.State, repeatAfter.State) {
		t.Fatalf("household state mutated after invalid request")
	}
}
