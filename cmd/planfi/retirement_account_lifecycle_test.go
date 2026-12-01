package main

import (
	"encoding/json"
	"testing"

	"github.com/KameronKales/planfi-cli/planning"
)

// Start each forecast with only the traditional accounts explicitly supplied.
// Zero brokerage, cash, return and other income make transfers observable.
func lifecyclePlan(t *testing.T, household string) planning.Plan {
	t.Helper()
	p := planning.Plan{
		Age: new(55.0), RetirementAge: new(56.0), LifeExpectancy: new(100.0),
		Years: 23, InflationRate: new(0.0), SafeWithdrawalRate: new(0.04),
		DesiredAnnualSpend: new(planning.USDFromCents(1_200_000)), Cash: &planning.Cash{},
		HouseholdRMD: new(planning.HouseholdRMD),
	}
	if err := json.Unmarshal([]byte(household), p.HouseholdRMD); err != nil {
		t.Fatal(err)
	}
	return p
}

func lifecycleForecast(t *testing.T, p planning.Plan, months int) []planning.MonthBalance {
	t.Helper()
	rows, err := planning.Forecast(t.Context(), p, months)
	if err != nil {
		t.Fatal(err)
	}
	req, err := json.Marshal(map[string]any{"plan": p, "months": months})
	if err != nil {
		t.Fatal(err)
	}
	var wire []planning.MonthBalance
	if err := json.Unmarshal(operationResult(t, isolatedCLI(t), string(req), "ops", "forecast"), &wire); err != nil {
		t.Fatal(err)
	}
	if len(rows) != months+1 || len(wire) != len(rows) {
		t.Fatalf("requested %d months, got %d Go rows and %d CLI rows", months, len(rows), len(wire))
	}
	for i := range rows {
		if !rows[i].Equal(wire[i]) || rows[i].RMD == nil {
			t.Fatalf("missing or inconsistent retirement ledger in month %d", i)
		}
	}
	return rows
}

func TestTraditionalAccountSavingThroughBothOwnersRMDs(t *testing.T) {
	plan := lifecyclePlan(t, `{
		"firstCalendarYear":2026,"filingStatus":"married_joint","otherOrdinaryIncome":{"currency":"USD","amount":"0"},
		"withdrawals":{"startYear":2027,"endYear":2047,"annualGrossTarget":{"currency":"USD","amount":"12000"}},
		"accounts":[
			{"id":"A","birthYear":1971,"annualReturn":0,"priorDecemberBalance":{"currency":"USD","amount":"357600"},
			 "contributions":[{"startYear":2026,"endYear":2026,"annualEmployee":{"currency":"USD","amount":"1800"},"annualEmployer":{"currency":"USD","amount":"600"}}]},
			{"id":"B","birthYear":1972,"annualReturn":0,"priorDecemberBalance":{"currency":"USD","amount":"357600"},
			 "contributions":[{"startYear":2026,"endYear":2026,"annualEmployee":{"currency":"USD","amount":"1800"},"annualEmployer":{"currency":"USD","amount":"600"}}]}]
	}`)
	rows := lifecycleForecast(t, plan, 253)
	// Each owner contributes $1,800 and receives a $600 employer match in 2026:
	// $357,600 + $2,400 = $360,000. The household then draws $12,000/year
	// for 19 years, so each account reaches $360,000 - 19 × $6,000 = $246,000.
	for _, tc := range []struct {
		month   int
		balance int64
	}{{0, 35_760_000}, {12, 36_000_000}, {240, 24_600_000}} {
		flow := rows[tc.month].RMD
		if len(flow.Accounts) != 2 || flow.Accounts[0].AccountBalance.Cents() != tc.balance || flow.Accounts[1].AccountBalance.Cents() != tc.balance {
			t.Fatalf("month %d: want %d cents per account, got %+v", tc.month, tc.balance, flow)
		}
	}
	for m := 1; m < len(rows); m++ {
		row, prev := rows[m], rows[m-1]
		f := row.RMD
		if m <= 240 && f.Gross.Cents() != 0 {
			t.Fatalf("required a distribution before either owner was eligible in month %d", m)
		}
		if f.Gross.Cents()+f.VoluntaryWithdrawal.Cents() != f.FederalTax.Cents()+f.Spending.Cents()+f.CashDeposit.Cents() {
			t.Fatalf("distribution does not reconcile in month %d: %+v", m, f)
		}
		if row.NetWorth.Cents() != f.AccountBalance.Cents()+row.Cash.Cents() ||
			row.NetWorth.Cents()-prev.NetWorth.Cents() != f.EmployeeContribution.Cents()+f.EmployerContribution.Cents()-row.RetirementSpending.Funded.Cents()-f.FederalTax.Cents() {
			t.Fatalf("unexplained net worth change in month %d: previous %+v, current %+v", m, prev, row)
		}
	}
	first := rows[241].RMD
	if first.Gross.Cents() != 1_000_000 || first.Accounts[0].Gross.Cents() != 1_000_000 || first.Accounts[1].Gross.Cents() != 0 || first.GrossToday != first.Gross {
		t.Fatalf("age 75, $246,000 / 24.6 = $10,000 for owner A: %+v", first)
	}
	var gross, voluntary int64
	for _, row := range rows[241:253] {
		gross += row.RMD.Gross.Cents()
		voluntary += row.RMD.VoluntaryWithdrawal.Cents()
		if row.RMD.UnmetWithdrawalTarget.Cents() != 0 || row.RetirementSpending.Unmet.Cents() != 0 {
			t.Fatalf("funded household reported a shortfall in month %d: %+v", row.Month, row)
		}
	}
	if gross != 1_000_000 || voluntary != 200_000 {
		t.Fatalf("the $10,000 RMD leaves $2,000 of the annual $12,000 target: gross %d, voluntary %d", gross, voluntary)
	}
	// Table III ages 76 and 75, respectively. Integer arithmetic rounds each
	// owner's December balance divided by its divisor to the nearest cent.
	next := rows[253].RMD
	var total int64
	for i, divisorTimesTen := range []int64{237, 246} {
		cents := rows[252].RMD.Accounts[i].AccountBalance.Cents()
		want := (10*cents + divisorTimesTen/2) / divisorTimesTen
		if next.Accounts[i].Gross.Cents() != want {
			t.Fatalf("second January, owner %d: want %d cents; got %+v", i, want, next.Accounts[i])
		}
		total += want
	}
	if next.Gross.Cents() != total || next.VoluntaryWithdrawal.Cents() != 0 {
		t.Fatalf("mandatory distributions above the household target: %+v", next)
	}
	// The annual Invest command must show the same December closes and total
	// flows, including each owner's January RMD and the later voluntary draws.
	input, err := json.Marshal(plan)
	if err != nil {
		t.Fatal(err)
	}
	report := operationResult(t, isolatedCLI(t), string(input), "invest", "forecast", "-")
	data := field[json.RawMessage](t, report, "data")
	annual := field[[]json.RawMessage](t, data, "summary")
	if len(annual) <= 21 {
		t.Fatalf("only %d annual rows", len(annual))
	}
	year := field[json.RawMessage](t, annual[21], "_num")
	accounts := field[[]json.RawMessage](t, annual[21], "rmdAccounts")
	if field[int](t, year, "rmdCalendarYear") != 2046 || field[float64](t, year, "rmdGross") != 10_000 ||
		field[float64](t, year, "rmdVoluntaryWithdrawal") != 2_000 || len(accounts) != 2 ||
		field[float64](t, accounts[0], "gross") != 10_000 || field[float64](t, accounts[1], "gross") != 0 {
		t.Fatalf("annual report disagrees with monthly account ledger: %s, %s", year, accounts)
	}

}

func TestTraditionalAccountSchedulesAndPurchasingPower(t *testing.T) {
	plan := lifecyclePlan(t, `{
		"firstCalendarYear":2034,"filingStatus":"married_joint","otherOrdinaryIncome":{"currency":"USD","amount":"0"},
		"accounts":[{"id":"A","birthYear":1960,"annualReturn":0.10,"priorDecemberBalance":{"currency":"USD","amount":"246000"}}]
	}`)
	plan.InflationRate = new(0.10)
	rows := lifecycleForecast(t, plan, 13)
	// The same 10% for one year's investment growth and price inflation means
	// $270,600 / 24.6 = $11,000 nominal and $10,000 in the starting year's dollars.
	f := rows[13].RMD
	if f.Gross.Cents() != 1_100_000 || f.GrossToday.Cents() != 1_000_000 || len(f.Accounts) != 1 || f.Accounts[0].GrossToday != f.GrossToday {
		t.Fatalf("first January after 10%% inflation: %+v", f)
	}
}

func TestTraditionalAccountIndexedAndOverlappingSchedules(t *testing.T) {
	plan := lifecyclePlan(t, "{}")
	plan.HouseholdRMD = &planning.HouseholdRMD{
		FirstCalendarYear: 2032, FilingStatus: planning.FilingStatusSingle,
		Withdrawals: &planning.RetirementWithdrawalSchedule{
			StartYear: 2034, EndYear: 2034, AnnualGrossTarget: planning.USDFromCents(120_000),
		},
		Accounts: []planning.HouseholdIRA{{
			BirthYear: 1977,
			Contributions: []planning.RetirementContributionSchedule{
				{StartYear: 2033, EndYear: 2034, AnnualEmployee: planning.USDFromCents(120_000),
					AnnualEmployer: planning.USDFromCents(60_000), AnnualIncreaseRate: new(0.10)},
				{StartYear: 2034, EndYear: 2034, AnnualEmployee: planning.USDFromCents(120_000)},
			},
		}},
	}
	plan.InflationRate = new(0.10)
	plan.RetirementAge = new(57.0)
	rows := lifecycleForecast(t, plan, 37)
	// The delayed schedule uses 2032 dollars. Its first month pays $110 employee
	// and $55 employer. The last year also adds a fixed $100 monthly catch-up.
	for _, tc := range []struct {
		month                         int
		employee, employer, voluntary int64
	}{
		{1, 0, 0, 0}, {12, 0, 0, 0}, {13, 11_000, 5_500, 0}, {24, 11_000, 5_500, 0},
		{25, 22_100, 6_050, 12_100}, {36, 22_100, 6_050, 12_100}, {37, 0, 0, 0},
	} {
		f := rows[tc.month].RMD
		if f.EmployeeContribution.Cents() != tc.employee || f.EmployerContribution.Cents() != tc.employer || f.VoluntaryWithdrawal.Cents() != tc.voluntary {
			t.Fatalf("month %d, expected employee/employer/withdrawal %d/%d/%d cents: %+v", tc.month, tc.employee, tc.employer, tc.voluntary, f)
		}
	}
}

func TestTraditionalAccountExhaustionAndGrossSpending(t *testing.T) {
	plan := lifecyclePlan(t, `{
		"firstCalendarYear":2026,"filingStatus":"single","otherOrdinaryIncome":{"currency":"USD","amount":"55000"},
		"withdrawals":{"startYear":2026,"endYear":2026,"annualGrossTarget":{"currency":"USD","amount":"12012.84"}},
		"accounts":[{"birthYear":1964,"annualReturn":0,"priorDecemberBalance":{"currency":"USD","amount":"1001.07"}}]
	}`)
	plan.Age = new(62.0)
	plan.RetirementAge = new(62.0)
	rows := lifecycleForecast(t, plan, 2)
	// The first $1,001.07 distribution is wholly inside the 12% bracket.
	// Its $120.13 tax leaves $880.94 for the household's $1,000 monthly need.
	first, second := rows[1], rows[2]
	if first.RMD.VoluntaryWithdrawal.Cents() != 100_107 || first.RMD.FederalTax.Cents() != 12_013 ||
		first.RMD.Spending.Cents() != 88_094 || first.RMD.AccountBalance.Cents() != 0 ||
		first.RetirementSpending.Funded.Cents() != 88_094 || first.RetirementSpending.Unmet.Cents() != 11_906 {
		t.Fatalf("first month gross withdrawal vs spendable cash: %+v, %+v", first.RMD, first.RetirementSpending)
	}
	if second.RMD.VoluntaryWithdrawal.Cents() != 0 || second.RMD.UnmetWithdrawalTarget.Cents() != 100_107 ||
		second.RMD.AccountBalance.Cents() != 0 || second.RetirementSpending.Unmet.Cents() != 100_000 || second.NetWorth.Cents() != 0 {
		t.Fatalf("exhausted account should report both a gross draw shortfall and missed spending: %+v, %+v", second.RMD, second.RetirementSpending)
	}
}

func TestTraditionalAccountReportedBalancesReconcileToTheCent(t *testing.T) {
	plan := lifecyclePlan(t, `{
		"firstCalendarYear":2026,"filingStatus":"married_joint","otherOrdinaryIncome":{"currency":"USD","amount":"0"},
		"accounts":[
			{"id":"A","birthYear":1971,"annualReturn":0.06,"priorDecemberBalance":{"currency":"USD","amount":"100"}},
			{"id":"B","birthYear":1972,"annualReturn":0.06,"priorDecemberBalance":{"currency":"USD","amount":"100"}}
		]
	}`)
	rows := lifecycleForecast(t, plan, 1)
	row := rows[1]
	for _, account := range row.RMD.Accounts {
		if account.AccountBalance.Cents() != 10_049 {
			t.Fatalf("each independently held account has $100 × 1.06^(1/12), or $100.49: %+v", account)
		}
	}
	if row.RMD.AccountBalance.Cents() != 20_098 || row.NetWorth != row.RMD.AccountBalance {
		t.Fatalf("the household owns two accounts worth $100.49 each: %+v, %+v", row.RMD, row.NetWorth)
	}
}

func TestTraditionalAccountElectionAndKnownZero(t *testing.T) {
	plan := lifecyclePlan(t, `{
		"firstCalendarYear":2026,"filingStatus":"single","otherOrdinaryIncome":{"currency":"USD","amount":"0"},
		"accounts":[{"birthYear":1950,"annualReturn":0,"priorDecemberBalance":{"currency":"USD","amount":"0"}}]
	}`)
	rows := lifecycleForecast(t, plan, 1)
	if len(rows[1].RMD.Accounts) != 1 || rows[1].RMD.Accounts[0].Gross.Cents() != 0 || rows[1].RMD.Accounts[0].AccountBalance.Cents() != 0 {
		t.Fatalf("known zero account and RMD: %+v", rows[1].RMD)
	}
	plan.HouseholdRMD = nil
	req, err := json.Marshal(map[string]any{"plan": plan, "months": 1})
	if err != nil {
		t.Fatal(err)
	}
	var wire []map[string]json.RawMessage
	if err := json.Unmarshal(operationResult(t, isolatedCLI(t), string(req), "ops", "forecast"), &wire); err != nil {
		t.Fatal(err)
	}
	for i, row := range wire {
		if _, present := row["rmd"]; present {
			t.Fatalf("unelected RMD ledger appeared in month %d", i)
		}
	}
}

func TestTraditionalAccountLinkedPayrollMidyearRetirement(t *testing.T) {
	plan := lifecyclePlan(t, `{
		"firstCalendarYear":2026,"filingStatus":"married_joint","otherOrdinaryIncome":{"currency":"USD","amount":"0"},
		"accounts":[{"id":"workplace","sourceEarnerId":"retiring","birthYear":1963,"annualReturn":0,"priorDecemberBalance":{"currency":"USD","amount":"0"}}]
	}`)
	plan.DesiredAnnualSpend = new(planning.USD{})
	plan.Earners = []planning.Earner{
		{ID: new("retiring"), Age: 63.5, RetirementAge: new(64.0), AnnualSalary: new(planning.USDFromCents(6_000_000)),
			TaxAdvantagedAccounts: &planning.EarnersTaxAdvantagedAccounts{Has401K: new(true),
				Employee401KContribution: new(planning.USDFromCents(120_000)), EmployerMatch401K: new(planning.USDFromCents(60_000)),
				EmployerMatchFormula: new(planning.EarnersTaxAdvantagedAccountsEmployerMatchFormulaKindCustom)}},
		{ID: new("working"), Age: 52, RetirementAge: new(65.0), AnnualSalary: new(planning.USDFromCents(6_000_000)),
			TaxAdvantagedAccounts: &planning.EarnersTaxAdvantagedAccounts{Has401K: new(true), Employee401KContribution: new(planning.USDFromCents(240_000))}},
	}
	rows := lifecycleForecast(t, plan, 12)
	plan.HouseholdRMD = nil
	ordinary, err := planning.Forecast(t.Context(), plan, 12)
	if err != nil {
		t.Fatal(err)
	}
	for m, row := range rows {
		// The retiring earner adds $100 from pay and $50 from the employer
		// for six months. The second earner adds $200 every month to brokerage.
		ira := int64(min(m, 6)) * 15_000
		liquid := int64(m) * 20_000
		if row.RMD.AccountBalance.Cents() != ira || row.LiquidNetWorth.Cents() != liquid || row.NetWorth.Cents() != ira+liquid || row.NetWorth != ordinary[m].NetWorth {
			t.Fatalf("month %d: account %v, liquid %v, net worth %v (before routing %v)", m, row.RMD.AccountBalance, row.LiquidNetWorth, row.NetWorth, ordinary[m].NetWorth)
		}
	}
}
