package planning_test

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"testing"

	"github.com/KameronKales/planfi-cli/planning"
)

func TestLinkedBudgetExpensesThroughSavedForecast(t *testing.T) {
	requireSQLite(t)
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "house.sqlite")
	h, err := planning.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	const detached = `{"age":65,"retirementAge":65,"years":2,"lifeExpectancy":90,"desiredAnnualSpend":{"currency":"USD","amount":"120.00"},"safeWithdrawalRate":0.04,"cash":{"initialValue":{"currency":"USD","amount":"3000.00"},"monthlyContribution":{"currency":"USD","amount":"0.00"},"annualAppreciationRate":0},"stocks":{"initialValue":{"currency":"USD","amount":"0.00"},"monthlyContribution":{"currency":"USD","amount":"0.00"},"annualAppreciationRate":0}}`
	var plan planning.Plan
	if err := json.Unmarshal([]byte(detached), &plan); err != nil {
		t.Fatal(err)
	}
	link := planning.BudgetExpenseElection{EntryID: "dues", FromDate: "2026-03-01", ThroughDate: "2026-04-30"}
	plan.BudgetExpenseLinks = &planning.BudgetExpenseLinks{FirstMonth: "2026-02", Entries: []planning.BudgetExpenseElection{link}}
	if _, err := h.CreateScenario(ctx, "retire", plan); err != nil {
		t.Fatal(err)
	}
	q := planning.InventoryForecastRequest{Scenario: "retire", Months: 4}
	if _, err := h.ForecastWithAccounts(ctx, q); err == nil {
		t.Fatal("accepted a missing expense")
	}
	bill := planning.Entry{ID: "dues", Name: "Dues", Kind: planning.Expense, Frequency: planning.Monthly, StartDate: "2026-02-05", Amount: planning.USDFromCents(10037)}
	rev, err := h.SaveEntry(ctx, bill, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := h.Close(); err != nil {
		t.Fatal(err)
	}
	h, err = planning.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { h.Close() })
	preview, err := h.ForecastWithAccounts(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	// $10 manual each month, plus two selected $100.37 payments in March/April only.
	want := []int64{300000, 299000, 287963, 276926, 275926}
	for i, row := range preview.Rows {
		if row.Cash.Cents() != want[i] {
			t.Fatal(i, row.Cash)
		}
	}
	src := preview.BudgetExpenseSchedule.Bills[0]
	if src.Revision != rev.String() || len(src.Occurrences) != 2 || src.Occurrences[0].Date != "2026-03-05" {
		t.Fatal(src)
	}
	q.ExpectedSourceVersion = &preview.SourceVersion
	receipt, err := h.ForecastWithAccountsReceipt(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	bill.Amount = planning.USDFromCents(20037)
	if _, err = h.SaveEntry(ctx, bill, rev); err != nil {
		t.Fatal(err)
	}
	if _, err = h.ForecastWithAccountsReceipt(ctx, q); !errors.Is(err, planning.ErrRevisionConflict) {
		t.Fatal(err)
	}
	rows, err := planning.ReplayForecast(ctx, receipt)
	if err != nil || !slices.EqualFunc(rows, preview.Rows, planning.MonthBalance.Equal) {
		t.Fatal(rows, err)
	}
	live, err := h.Forecast(ctx, "retire", 4)
	if err != nil || live[4].Cash.Cents() != 255926 {
		t.Fatal(live, err)
	}
	plan.BudgetExpenseLinks.Entries = append(plan.BudgetExpenseLinks.Entries, link)
	if _, err := h.CreateScenario(ctx, "overlap", plan); err == nil {
		t.Fatal("accepted overlapping elections")
	}
}
