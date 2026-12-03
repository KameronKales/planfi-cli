package cli_test

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"testing"

	"github.com/KameronKales/planfi-cli/cli"
	"github.com/KameronKales/planfi-cli/planning"
)

func TestZeroBillOverrideAndDeletedSource(t *testing.T) {
	db := filepath.Join(t.TempDir(), "dues.sqlite")
	run := func(body string, args ...string) json.RawMessage {
		return mustCommand(t, cli.Config{}, db, body, args...)
	}
	var entry struct {
		Revision string `json:"revision"`
	}
	saved := run(`{"entry":{"id":"dues","name":"Dues","kind":"expense","frequency":"monthly","startDate":"2026-02-01","amount":{"currency":"USD","amount":"100.37"}}}`, "ops", "save-entry")
	if err := json.Unmarshal(saved, &entry); err != nil {
		t.Fatal(err)
	}
	run(`{"scenario":"home","plan":{"age":65,"retirementAge":65,"years":2,"desiredAnnualSpend":{"currency":"USD","amount":"0.00"},"safeWithdrawalRate":0.04,"cash":{"initialValue":{"currency":"USD","amount":"500.00"},"monthlyContribution":{"currency":"USD","amount":"0.00"},"annualAppreciationRate":0},"stocks":{"initialValue":{"currency":"USD","amount":"0.00"},"monthlyContribution":{"currency":"USD","amount":"0.00"},"annualAppreciationRate":0},"budgetExpenseLinks":{"firstMonth":"2026-02","entries":[{"entryId":"dues","fromDate":"2026-02-01","throughDate":"2026-02-28"}]}}}`, "ops", "create-scenario")
	adjusted := run(fmt.Sprintf(`{"id":"dues","month":"2026-02","amount_cents":0,"revision":%q}`, entry.Revision), "budget", "set-bill-override", "-")
	if err := json.Unmarshal(adjusted, &entry); err != nil {
		t.Fatal(err)
	}
	query := planning.InventoryForecastRequest{Scenario: "home", Months: 1}
	raw, _ := json.Marshal(query)
	var preview planning.InventoryForecastResult
	if err := json.Unmarshal(run(string(raw), "ops", "forecast-with-accounts"), &preview); err != nil {
		t.Fatal(err)
	}
	if preview.Rows[1].Cash.Cents() != 50000 || len(preview.BudgetExpenseSchedule.Bills[0].Occurrences) != 1 || preview.BudgetExpenseSchedule.Bills[0].Occurrences[0].Amount.Cents() != 0 {
		t.Fatal(preview)
	}
	run(fmt.Sprintf(`{"id":"dues","revision":%q}`, entry.Revision), "budget", "remove-entry", "-")
	r, err := command(t, cli.Config{}, db, string(raw), "ops", "saved-forecast")
	if err == nil || r.Error.Code != "invalid_input" {
		t.Fatal(r, err)
	}
	query.ExpectedSourceVersion = &preview.SourceVersion
	raw, _ = json.Marshal(query)
	r, err = command(t, cli.Config{}, db, string(raw), "ops", "saved-forecast-receipt")
	if err == nil || r.Error.Code != "revision_conflict" {
		t.Fatal(r, err)
	}
}
