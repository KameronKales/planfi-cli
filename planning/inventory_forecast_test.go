package planning_test

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/planning"
)

func TestForecastWithAccountStatementSelection(t *testing.T) {
	requireSQLite(t)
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
	created, err := h.CreateScenarioDocument(ctx, "base", planRaw)
	if err != nil {
		t.Fatal(err)
	}
	// Budget cash is an independent source and is read in the same snapshot.
	if _, err := h.SetOpeningCash(ctx, "2025-12-01", planning.USDFromCents(10001), ""); err != nil {
		t.Fatal(err)
	}
	if _, err := h.UseBudgetCash(ctx, planning.BudgetCashRequest{Scenario: "base", Revision: created.Revision, Action: planning.LinkBudgetCash, Month: "2025-12"}); err != nil {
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
	if rows.ScenarioRevision != "2" || len(rows.Sources) != 2 || rows.Sources[0].Target != "/stocks/initialValue" || rows.Sources[0].Revision != "1" || rows.Sources[0].AsOf != "2025-12-31" || rows.Rows[0].Cash.Cents() != 10001 || rows.Rows[0].NetWorth.Cents() != 130020 {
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
	if next, err := selectAccounts("base", "maple", "aspen"); err != nil || next.Sources[0].Revision != "2" || next.Rows[0].NetWorth.Cents() != 80020 {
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
	if _, err = h.CreateScenario(ctx, "iras", fixture.Plan); err != nil {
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
	if _, err = h.CreateScenario(ctx, "other-owner", fixture.Plan); err != nil {
		t.Fatal(err)
	}
	if _, err = selectAccounts("other-owner", "traditional"); err == nil {
		t.Fatal("accepted wrong IRA owner")
	}
	fixture.Plan.HouseholdRMD.FirstCalendarYear = 2027
	if _, err = h.CreateScenario(ctx, "next-year", fixture.Plan); err != nil {
		t.Fatal(err)
	}
	if _, err = selectAccounts("next-year", "roth"); err == nil {
		t.Fatal("accepted stale December statement")
	}
	fixture.Plan.Stocks.BudgetTransferAsOf = new("2025-12-31")
	if _, err = h.CreateScenario(ctx, "posted-transfer", fixture.Plan); err != nil {
		t.Fatal(err)
	}
	if _, err = selectAccounts("posted-transfer", "maple"); err == nil {
		t.Fatal("discarded separately posted brokerage transfers")
	}
}

func TestDatedInventoryCashAndReceipt(t *testing.T) {
	h, err := planning.WithStore(memory.New())
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	ctx := t.Context()
	data, err := os.ReadFile("../examples/plan.json")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.CreateScenarioDocument(ctx, "finch", data); err != nil {
		t.Fatal(err)
	}
	opening, err := h.SetOpeningCash(ctx, "2024-01-01", planning.USDFromCents(100000), "")
	if err != nil {
		t.Fatal(err)
	}
	_, err = h.ImportBankStatement(ctx, planning.BankStatementRequest{BankID: "demo", AccountID: "A", Destination: "checking", Statement: `<OFX><BANKMSGSRSV1><STMTTRNRS><STMTRS><CURDEF>USD</CURDEF><BANKACCTFROM><BANKID>demo</BANKID><ACCTID>A</ACCTID><ACCTTYPE>CHECKING</ACCTTYPE></BANKACCTFROM><BANKTRANLIST><STMTTRN><TRNTYPE>DEBIT</TRNTYPE><DTPOSTED>20240202</DTPOSTED><TRNAMT>-500.00</TRNAMT><FITID>wire1</FITID><NAME>Broker funding</NAME></STMTTRN></BANKTRANLIST></STMTRS></STMTTRNRS></BANKMSGSRSV1></OFX>`})
	if err != nil {
		t.Fatal(err)
	}
	account := planning.InvestmentAccount{ID: "broker", Kind: "brokerage", Name: "Broker", Owners: []string{"Finch"}, Institution: "Test", AsOf: "2024-02-29", Balance: planning.KnownBalance(planning.USDFromCents(50000))}
	detail, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{Account: account})
	if err != nil {
		t.Fatal(err)
	}
	selectCash := func(action planning.BudgetCashAction, month string) {
		t.Helper()
		sc, err := h.GetScenario(ctx, "finch")
		if err != nil {
			t.Fatal(err)
		}
		_, err = h.UseBudgetCash(ctx, planning.BudgetCashRequest{Scenario: "finch", Revision: sc.Revision, Action: action, Month: month})
		if err != nil {
			t.Fatal(err)
		}
	}
	q := planning.InventoryForecastRequest{Scenario: "finch", AccountIDs: []string{"broker"}, Months: 12}
	// A copied plan can arrive with a changed independent balance and stale source metadata.
	// Its Budget status and forecast receipt should both treat the source as unknown.
	var imported planning.Plan
	if err := json.Unmarshal(data, &imported); err != nil {
		t.Fatal(err)
	}
	imported.Cash.InitialValue = planning.USDFromCents(90000)
	imported.Cash.BudgetObservation = &planning.PlanBudgetObservation{
		Selector: "2024-01", Kind: "projected", AsOf: "2024-01-31", AmountCents: 50000,
	}
	if _, err := h.CreateScenario(ctx, "imported", imported); err != nil {
		t.Fatal(err)
	}
	independent := q
	independent.Scenario = "imported"
	receipt, err := h.ForecastWithAccountsReceipt(ctx, independent)
	if err != nil || receipt.BudgetCashSource != nil || receipt.Rows[0].Cash.Cents() != 90000 {
		t.Fatalf("independent opening cash with stale evidence: source=%v err=%v", receipt.BudgetCashSource, err)
	}
	for _, action := range []planning.BudgetCashAction{planning.CopyBudgetCash, planning.LinkBudgetCash} {
		selectCash(action, "2024-01")
		_, err = h.ForecastWithAccountsReceipt(ctx, q)
		if !errors.Is(err, planning.ErrInvalidInput) || !strings.Contains(err.Error(), "2024-01-31") || !strings.Contains(err.Error(), "2024-02-29") {
			t.Fatalf("%s: %v", action, err)
		}
	}
	selectCash(planning.LinkBudgetCash, "2024-02")
	correct, err := h.ForecastWithAccounts(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	if correct.Rows[0].NetWorth.Cents() != 100000 || correct.BudgetCashSource.Amount.Cents() != 50000 || correct.BudgetCashSource.Revision == "" {
		t.Fatal(correct)
	}
	account.Balance = planning.KnownBalance(planning.USDFromCents(80000))
	detail, err = h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{Account: account, Revision: detail.Revision})
	if err != nil {
		t.Fatal(err)
	}
	captured, err := h.ForecastWithAccountsReceipt(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	if captured.Rows[0].NetWorth.Cents() != 130000 || captured.ReceiptVersion != 5 || captured.AccountSources[0].Revision != detail.Revision || *captured.BudgetCashSource != *correct.BudgetCashSource {
		t.Fatal(captured.AccountSources)
	}
	if _, err = h.SetOpeningCash(ctx, "2024-01-01", planning.USDFromCents(50000), opening); err != nil {
		t.Fatal(err)
	}
	account.Balance = planning.KnownBalance(planning.USDFromCents(0))
	if _, err = h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{Account: account, Revision: detail.Revision}); err != nil {
		t.Fatal(err)
	}
	live, err := h.ForecastWithAccounts(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	if live.Rows[0].NetWorth.Cents() != 0 || live.BudgetCashSource == nil || live.BudgetCashSource.Amount.Cents() != 0 || live.BudgetCashSource.Revision == captured.BudgetCashSource.Revision {
		t.Fatal(live)
	}
	replay, err := planning.ReplayForecast(ctx, captured)
	if err != nil || len(replay) != 13 || !slices.EqualFunc(replay, captured.Rows, planning.MonthBalance.Equal) {
		t.Fatalf("replay: %v", err)
	}
	captured.AccountSources[0].Revision = "99"
	if _, err = planning.ReplayForecast(ctx, captured); err == nil {
		t.Fatal("accepted altered inventory evidence")
	}
}

func TestBrokerageCashAllocationForecast(t *testing.T) {
	ctx := t.Context()
	h, err := planning.WithStore(memory.New())
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	raw, err := os.ReadFile("../examples/plan.json")
	if err != nil {
		t.Fatal(err)
	}
	var plan planning.Plan
	if err := json.Unmarshal(raw, &plan); err != nil {
		t.Fatal(err)
	}
	usd := planning.USDFromCents
	plan.Stocks.InitialValue = usd(0)
	plan.Stocks.MonthlyContribution = usd(0)
	plan.Stocks.AnnualAppreciationRate = 0.1
	plan.Cash.MonthlyContribution = usd(0)
	plan.Cash.AnnualAppreciationRate = 0
	created, err := h.CreateScenario(ctx, "growth", plan)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.SetOpeningCash(ctx, "2026-01-01", usd(170037), ""); err != nil {
		t.Fatal(err)
	}
	if _, err := h.UseBudgetCash(ctx, planning.BudgetCashRequest{Scenario: "growth", Revision: created.Revision, Action: planning.LinkBudgetCash, Month: "2026-01"}); err != nil {
		t.Fatal(err)
	}
	a := planning.InvestmentAccount{ID: "taxable", Name: "Taxable", Kind: "brokerage", Owners: []string{"Avery"}, Institution: "Pine", AsOf: "2026-01-31", Balance: planning.KnownBalance(usd(1000000)), Holdings: []planning.InvestmentHolding{
		{Name: "Sweep", AssetClass: planning.RebalancingHoldingsAssetClassKindCash, Value: usd(400000)},
		{Name: "Direct equities", AssetClass: planning.RebalancingHoldingsAssetClassKindUsEquity, Value: usd(405000)},
		{Name: "Money market security", Symbol: "MFXX", AssetClass: planning.RebalancingHoldingsAssetClassKindCash, Value: usd(95000)},
		{Name: "Unclassified fund", Value: usd(50000)},
	}}
	d, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{Account: a})
	if err != nil {
		t.Fatal(err)
	}
	q := planning.InventoryForecastRequest{Scenario: "growth", AccountIDs: []string{a.ID}, Months: 24, BrokerageAllocation: &planning.BrokerageAllocationPolicy{}}
	got, err := h.ForecastWithAccounts(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	source := got.Sources[0].BrokerageAllocation
	if source == nil || source.SettledCash != usd(400000) || source.Invested != usd(600000) || source.Unclassified != usd(100000) {
		t.Fatalf("opening %+v", source)
	}
	for month, want := range map[int]int64{0: 1170037, 12: 1230037, 24: 1296037} {
		row := got.Rows[month]
		if row.BrokerageCash == nil || *row.BrokerageCash != usd(400000) || row.Cash != usd(170037) || row.NetWorth != usd(want) {
			t.Fatalf("month %d: %+v", month, row)
		}
	}
	q.ExpectedSourceVersion = &got.SourceVersion
	receipt, err := h.ForecastWithAccountsReceipt(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	if rows, err := planning.ReplayForecast(ctx, receipt); err != nil || !rows[24].Equal(got.Rows[24]) {
		t.Fatal("receipt replay", err)
	}
	q.BrokerageAllocation.CashAnnualReturn = .05
	if _, err := h.ForecastWithAccounts(ctx, q); !errors.Is(err, planning.ErrRevisionConflict) {
		t.Fatalf("changed rate accepted: %v", err)
	}
	q.BrokerageAllocation.CashAnnualReturn = 0
	a.Holdings[0].Value = usd(300000)
	if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{Revision: d.Revision, Account: a}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.ForecastWithAccounts(ctx, q); !errors.Is(err, planning.ErrRevisionConflict) {
		t.Fatalf("changed allocation accepted: %v", err)
	}
	q.ExpectedSourceVersion = nil
	a.Balance = planning.KnownBalance(usd(1))
	if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{Revision: "2", Account: a}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.ForecastWithAccounts(ctx, q); err == nil || !strings.Contains(err.Error(), "exceed the statement balance") {
		t.Fatal("unreconciled holdings", err)
	}
	q.BrokerageAllocation.CashAnnualReturn = 1.2
	if _, err := h.ForecastWithAccounts(ctx, q); err == nil || !strings.Contains(err.Error(), "decimal cash annual return") {
		t.Fatal("invalid cash rate", err)
	}
}

func TestBrokerageCashFundsSpendingInBothProjections(t *testing.T) {
	raw, err := os.ReadFile("../examples/plan.json")
	if err != nil {
		t.Fatal(err)
	}
	var plan planning.Plan
	if err := json.Unmarshal(raw, &plan); err != nil {
		t.Fatal(err)
	}
	usd := planning.USDFromCents
	plan.Age = new(65.0)
	plan.RetirementAge = new(65.0)
	plan.DesiredAnnualSpend = new(usd(120000))
	plan.Stocks.InitialValue = usd(50000)
	plan.Stocks.MonthlyContribution = usd(0)
	plan.Stocks.AnnualAppreciationRate = 0
	plan.Stocks.SettledCash = &planning.StocksSettledCash{OpeningBalance: usd(5099)}
	plan.Cash.InitialValue = usd(27513)
	plan.Cash.MonthlyContribution = usd(0)
	plan.Cash.AnnualAppreciationRate = 0
	for _, specialist := range []bool{false, true} {
		if specialist {
			plan.PortfolioStrategy = &planning.PortfolioStrategy{UseTargetAllocation: new(false)}
		}
		rows, err := planning.Forecast(t.Context(), plan, 1)
		if err != nil {
			t.Fatal(err)
		}
		last := rows[1]
		if last.NetWorth != usd(67513) || last.BrokerageCash == nil || *last.BrokerageCash != usd(0) || last.Cash != usd(27513) || last.RetirementSpending.Funded != usd(10000) {
			t.Fatalf("specialist %t: %+v", specialist, last)
		}
	}
	plan.Stocks.SettledCash.OpeningBalance = usd(50001)
	if _, err := planning.Forecast(t.Context(), plan, 1); err == nil || !strings.Contains(err.Error(), "cannot exceed") {
		t.Fatal("accepted excess cash", err)
	}
}
