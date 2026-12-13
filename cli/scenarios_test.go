package cli_test

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/cli"
	"github.com/KameronKales/planfi-cli/planning"
)

func TestScenarioOperationsRoundTrip(t *testing.T) {
	requireSQLite(t)
	db := filepath.Join(t.TempDir(), "household.sqlite")
	cfg := cli.Config{}
	ok := func(op, body string) json.RawMessage { t.Helper(); return mustCommand(t, cfg, db, body, "ops", op) }
	fail := func(op, body, code string) {
		t.Helper()
		r, err := command(t, cfg, db, body, "ops", op)
		if err == nil || r.Error == nil || r.Error.Code != code {
			t.Fatal(op, r, err)
		}
	}
	if string(ok("list-scenarios", "{}")) != "[]" {
		t.Fatal("expected empty list")
	}
	r := ok("create-scenario", `{"scenario":"baseline","plan":{"years":1,"stocks":{"initialValue":{"currency":"USD","amount":"100.01"},"monthlyContribution":{"currency":"USD","amount":"0.00"},"annualAppreciationRate":0}}}`)
	var created map[string]json.RawMessage
	if json.Unmarshal(r, &created) != nil || len(created) != 2 || string(created["scenario"]) != `"baseline"` || string(created["revision"]) != `"1"` {
		t.Fatal(string(r))
	}
	ok("fork-scenario", `{"source":"baseline","target":"saver","revision":"1"}`)
	fail("edit-scenario", `{"scenario":"saver","revision":"1","path":"stocks.initialVal","value":{"currency":"USD","amount":"200.03"}}`, "invalid_input")
	ok("edit-scenario", `{"scenario":"saver","revision":"1","path":"stocks.initialValue","value":{"currency":"USD","amount":"200.03"}}`)
	fail("edit-scenario", `{"scenario":"saver","revision":"1","path":"years","value":100}`, "revision_conflict")
	var saved planning.ScenarioRecord
	if err := json.Unmarshal(ok("get-scenario", `{"scenario":"saver"}`), &saved); err != nil || saved.Plan.Stocks.InitialValue.Cents() != 20003 || saved.Revision != "2" {
		t.Fatal(saved, err)
	}
	var extracted planning.Plan
	if err := json.Unmarshal(ok("extract-scenario", `{"scenario":"saver"}`), &extracted); err != nil || extracted.Stocks.InitialValue.Cents() != 20003 {
		t.Fatal(extracted.Stocks, err)
	}
	var comparison planning.ForecastComparison
	if err := json.Unmarshal(ok("compare-scenarios", `{"baseline":"baseline","alternative":"saver","months":1}`), &comparison); err != nil || comparison.Difference.ClosingNetWorth.Cents() != 10002 {
		t.Fatal(comparison, err)
	}
	ok("archive-scenario", `{"scenario":"saver","revision":"2"}`)
	fail("saved-forecast", `{"scenario":"saver","months":1}`, "not_found")
	for _, args := range [][]string{{"data", "list"}, {"invest", "plans", "-saved"}} {
		if raw := mustCommand(t, cfg, db, "", args...); strings.Contains(string(raw), `"saver"`) {
			t.Fatal(args, string(raw))
		}
	}
	// Importing a new document onto an archived ID and forking onto it from native Invest must fail atomically.
	planFile := filepath.Join(t.TempDir(), "plan.json")
	planBytes, err := json.Marshal(extracted)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(planFile, planBytes, 0600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"data", "migrate", "-plan", "saver", planFile}, {"invest", "edit", "-plan", "baseline", "-as", "saver", "years", "2"}} {
		_, err := command(t, cfg, db, "", args...)
		if !errors.Is(err, planning.ErrScenarioExists) {
			t.Fatal(args, err)
		}
	}
	for _, args := range [][]string{{"invest", "forecast", "@saver"}, {"invest", "extract", "@saver"}, {"invest", "edit", "-plan", "saver", "years", "2"}} {
		_, err := command(t, cfg, db, "", args...)
		if !errors.Is(err, planning.ErrScenarioNotFound) || !strings.Contains(err.Error(), "archived") {
			t.Fatal(args, err)
		}
	}
	copyPath := filepath.Join(t.TempDir(), "copy.sqlite")
	mustCommand(t, cfg, db, "", "data", "copy", copyPath)
	var copied planning.ScenarioRecord
	if err := json.Unmarshal(mustCommand(t, cfg, copyPath, `{"scenario":"saver"}`, "ops", "get-scenario"), &copied); err != nil || !copied.Archived || copied.Revision != "3" || copied.Plan.Stocks.InitialValue.Cents() != 20003 {
		t.Fatal(copied, err)
	}
	var list []planning.ScenarioInfo
	if err := json.Unmarshal(ok("list-scenarios", `{"includeArchived":true}`), &list); err != nil || len(list) != 2 || !list[1].Archived || list[1].Revision != "3" {
		t.Fatal(list, err)
	}
}
