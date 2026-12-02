package planning_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/KameronKales/planfi-cli/planning"
)

func TestForecastWithAccountStatementSelection(t *testing.T) {
	ctx := t.Context()
	h, err := planning.Open(ctx, filepath.Join(t.TempDir(), "account.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { h.Close() })
	planRaw, err := os.ReadFile("../examples/plan.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := h.CreateScenarioDocument(ctx, "base", planRaw); err != nil {
		t.Fatal(err)
	}
	// Budget cash is an independent source and is read in the same snapshot.
	if _, err := h.SetOpeningCash(ctx, "2025-12-01", planning.USDFromCents(10001), ""); err != nil {
		t.Fatal(err)
	}
	if _, err := h.UseBudgetCash(ctx, planning.BudgetCashRequest{Scenario: "base", Revision: 1, Action: planning.LinkBudgetCash, Month: "2025-12"}); err != nil {
		t.Fatal(err)
	}

	save := func(id, kind, date string, balance planning.Balance) planning.InvestmentAccountDetail {
		t.Helper()
		d, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{Account: planning.InvestmentAccount{
			ID: id, Name: id, Kind: kind, Institution: "Spruce", Owners: []string{"Juniper"}, AsOf: date, Balance: balance,
		}})
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	known := func(cents int64) planning.Balance { return planning.KnownBalance(planning.USDFromCents(cents)) }
	first := save("maple", "brokerage", "2025-12-31", known(100007))
	save("aspen", "brokerage", "2025-12-31", known(20012))
	save("closed", "brokerage", "2025-12-31", known(0))
	save("no-statement", "brokerage", "", planning.Balance{})
	save("summer", "brokerage", "2025-06-30", known(7))
	save("health", "hsa", "2025-12-31", known(3))
	save("work", "401k", "2025-12-31", known(11))
	save("traditional", "traditional-ira", "2025-12-31", known(700001))
	save("roth", "roth-ira", "2025-12-31", known(234567))
	selectAccounts := func(scenario string, ids ...string) (planning.InventoryForecastResult, error) {
		return h.ForecastWithAccounts(ctx, planning.InventoryForecastRequest{Scenario: scenario, AccountIDs: ids, Months: 1})
	}
	rows, err := selectAccounts("base", "maple", "aspen")
	if err != nil {
		t.Fatal(err)
	}
	if rows.ScenarioRevision != 2 || len(rows.Sources) != 2 || rows.Sources[0].Target != "/stocks/initialValue" || rows.Sources[0].Revision != 1 || rows.Sources[0].AsOf != "2025-12-31" || rows.Rows[0].Cash.Cents() != 10001 || rows.Rows[0].NetWorth.Cents() != 130020 {
		t.Fatalf("source selection: %+v", rows)
	}
	if next, err := selectAccounts("base", "closed"); err != nil || next.Rows[0].NetWorth.Cents() != 10001 {
		t.Fatal(next, err)
	}
	for _, ids := range [][]string{nil, {"maple", "maple"}, {"maple", "summer"}, {"absent"}, {"no-statement"}, {"health"}, {"work"}, {"roth"}} {
		if _, err := selectAccounts("base", ids...); err == nil {
			t.Fatal("accepted invalid selection", ids)
		}
	}
	first.Account.Balance = known(50007)
	if _, err = h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{Account: first.Account, Revision: first.Revision}); err != nil {
		t.Fatal(err)
	}
	if next, err := selectAccounts("base", "maple", "aspen"); err != nil || next.Sources[0].Revision != 2 || next.Rows[0].NetWorth.Cents() != 80020 {
		t.Fatal(next, err)
	}
	if baseline, err := h.Forecast(ctx, "base", 1); err != nil || baseline[0].NetWorth.Cents() != 2510001 {
		t.Fatal(baseline, err)
	}

	raw, err := os.ReadFile("../examples/roth-posting.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixture struct{ Plan planning.Plan }
	if err = json.Unmarshal(raw, &fixture); err != nil {
		t.Fatal(err)
	}
	fixture.Plan.HouseholdRMD.Conversions = nil
	if err = h.CreateScenario(ctx, "iras", fixture.Plan); err != nil {
		t.Fatal(err)
	}
	iras, err := selectAccounts("iras", "traditional", "roth")
	if err != nil {
		t.Fatal(err)
	}
	// $10,000 cash + $7,000.01 traditional + $2,345.67 Roth.
	if iras.Rows[0].NetWorth.Cents() != 1934568 || iras.Rows[0].RMD.AccountBalance.Cents() != 700001 || iras.Rows[0].RMD.RothAccounts[0].Balance.Cents() != 234567 || iras.Sources[0].Target != "/householdRmd/accounts/0/priorDecemberBalance" || iras.Sources[1].Target != "/householdRmd/rothAccounts/0/openingBalance" {
		t.Fatal(iras)
	}
	trad := fixture.Plan.HouseholdRMD.Accounts[0]
	trad.OwnerID = new("Aster")
	fixture.Plan.HouseholdRMD.Accounts[0] = trad
	if err = h.CreateScenario(ctx, "other-owner", fixture.Plan); err != nil {
		t.Fatal(err)
	}
	if _, err = selectAccounts("other-owner", "traditional"); err == nil {
		t.Fatal("accepted wrong IRA owner")
	}
	fixture.Plan.HouseholdRMD.FirstCalendarYear = 2027
	if err = h.CreateScenario(ctx, "next-year", fixture.Plan); err != nil {
		t.Fatal(err)
	}
	if _, err = selectAccounts("next-year", "roth"); err == nil {
		t.Fatal("accepted stale December statement")
	}
	fixture.Plan.Stocks.BudgetTransferAsOf = new("2025-12-31")
	if err = h.CreateScenario(ctx, "posted-transfer", fixture.Plan); err != nil {
		t.Fatal(err)
	}
	if _, err = selectAccounts("posted-transfer", "maple"); err == nil {
		t.Fatal("discarded separately posted brokerage transfers")
	}
}
