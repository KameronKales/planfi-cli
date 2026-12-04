package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"testing"

	"github.com/KameronKales/planfi-cli/planning"
)

func TestHouseholdIRALedger(t *testing.T) {
	c := isolatedCLI(t)
	raw, err := os.ReadFile("../../examples/household-rmd.json")
	if err != nil {
		t.Fatal(err)
	}
	var plan planning.Plan
	if err = json.Unmarshal(raw, &plan); err != nil {
		t.Fatal(err)
	}
	rows, err := planning.Forecast(t.Context(), plan, 13)
	if err != nil {
		t.Fatal(err)
	}
	request, _ := json.Marshal(map[string]any{"plan": plan, "months": 13})
	var wire []planning.MonthBalance
	if err = json.Unmarshal(operationResult(t, c, string(request), "ops", "forecast"), &wire); err != nil {
		t.Fatal(err)
	}
	if len(wire) != len(rows) || len(rows) != 14 {
		t.Fatal("unexpected projection horizon")
	}
	for m, row := range rows {
		if !row.Equal(wire[m]) {
			t.Fatalf("Go and CLI disagree in month %d", m)
		}
		flow := row.RMD
		if flow == nil || flow.Gross.Cents() != flow.FederalTax.Cents()+flow.Spending.Cents()+flow.CashDeposit.Cents() {
			t.Fatalf("unreconciled month %d: %+v", m, flow)
		}
		// Annual balances, federal tax and twelve monthly draws are calculated by hand.
		cash, ira, gross := 0, 26500000, 0
		if m > 0 {
			cash = 880000 - 50000*m
			ira = 25500000
		}
		if m == 1 || m == 13 {
			gross = 1000000
		}
		if m == 13 {
			cash += 880000
			ira -= 1000000
		}
		if row.Cash.Cents() != int64(cash) || flow.AccountBalance.Cents() != int64(ira) || flow.Gross.Cents() != int64(gross) || row.NetWorth.Cents() != int64(cash+ira) {
			t.Fatalf("month %d: %+v", m, row)
		}
	}
	annual := operationResult(t, c, string(raw), "invest", "forecast", "-")
	var report struct {
		Data struct {
			Summary []struct {
				N map[string]float64 `json:"_num"`
			}
		}
	}
	if err = json.Unmarshal(annual, &report); err != nil {
		t.Fatal(err)
	}
	y := report.Data.Summary[1].N
	if y["rmdGross"] != 10000 || y["rmdFederalTax"] != 1200 || y["rmdSpending"] != 500 || y["rmdCashDeposit"] != 8300 || y["totalNetWorth"] != 257800 {
		t.Fatal(y)
	}
	// A second owner born in 1960 first distributes in 2035. Its prior
	// December 31 balance includes a full year of compound growth.
	plan.HouseholdRMD.FirstCalendarYear = 2034
	plan.HouseholdRMD.Accounts = []planning.HouseholdIRA{{BirthYear: 1960, PriorDecemberBalance: planning.USDFromCents(24600000), AnnualReturn: 0.1}}
	rows, err = planning.Forecast(t.Context(), plan, 13)
	if err != nil || rows[1].RMD.Gross.Cents() != 0 || rows[13].RMD.Gross.Cents() != 1100000 {
		t.Fatal("cohort eligibility or prior December balance", err)
	}
}

func TestNestedErrorPointers(t *testing.T) {
	c := isolatedCLI(t)
	original := `{"date":"2026-01-01","amount":{"currency":"USD","amount":"0.00"}}`
	c.must(original, "--json", "ops", "set-opening-cash")
	for _, tc := range []struct{ op, body, pointer string }{
		{"set-opening-cash", `{"date":"2026-01-01","amount":{"currency":"USD","amount":"10.007"}}`, "/amount/amount"},
		{"set-opening-cash", `{"date":"2026-01-01","amount":{"currency":"GBP","amount":"0"}}`, "/amount/currency"},
		{"set-opening-cash", `{"date":"2026-01-01","amount":{"currency":"USD"}}`, "/amount/amount"},
		{"set-opening-cash", `{"a~/b":false}`, "/a~0~1b"},
		{"project-cash-calendar", `{"month":"2026-01","reserveFloor":{"currency":"USD","amount":"0"},"entries":[{"id":"a","name":"A","kind":"income","startDate":"2026-01-01","frequency":"once","amount":{"currency":"USD","amount":"1"}},{"id":"b","name":"B","kind":"income","startDate":"2026-01-01","frequency":"once","amount":{"currency":"USD","amount":"2.001"}}]}`, "/entries/1/amount/amount"},
		{"forecast", `{"plan":{"stocks":{"initialValue":{"amount":"0.001","currency":"USD"}}},"months":1}`, "/plan/stocks/initialValue/amount"},
	} {
		output, err := c.call(tc.body, "--json", "ops", tc.op)
		if err == nil {
			t.Fatal("accepted invalid request")
		}
		var response struct {
			Error struct{ Code, Pointer string }
		}
		if json.Unmarshal([]byte(output), &response) != nil || response.Error.Pointer != tc.pointer || response.Error.Code != "invalid_input" {
			t.Fatalf("%s: %s", tc.pointer, output)
		}
	}
	var q planning.CashCalendarRequest
	err := json.Unmarshal([]byte(`{"month":"2026-01","reserveFloor":{"amount":"7.003","currency":"USD"},"entries":[]}`), &q)
	ptr, ok := planning.InputPointer(fmt.Errorf("request: %w", err))
	if !ok || ptr != "/reserveFloor/amount" || !errors.Is(err, planning.ErrInvalidInput) {
		t.Fatalf("wrapped Go error %v, %q", err, ptr)
	}
}

func TestWorkplaceContributionsFundOneAccount(t *testing.T) {
	// $12,000 employee + $2,400 employer belong to the linked account.
	// A separate $1,200 HSA stays in the existing investment projection.
	var plan planning.Plan
	raw, err := os.ReadFile("../../examples/household-rmd.json")
	if err != nil {
		t.Fatal(err)
	}
	if err = json.Unmarshal(raw, &plan); err != nil {
		t.Fatal(err)
	}
	earners := `[{"id":"member-a","age":40,"annualSalary":{"currency":"USD","amount":"90000"},
	"taxAdvantagedAccounts":{"has401k":true,"employee401kContribution":{"currency":"USD","amount":"12000"},
	"employerMatchFormula":"custom","employerMatch401k":{"currency":"USD","amount":"2400"},
	"hasHSA":true,"hsaContribution":{"currency":"USD","amount":"1200"}}},
	{"id":"member-b","age":40,"annualSalary":{"currency":"USD","amount":"90000"}}]`
	if err = json.Unmarshal([]byte(earners), &plan.Earners); err != nil {
		t.Fatal(err)
	}
	age, retirement := 40., 65.
	plan.Age, plan.RetirementAge = &age, &retirement
	plan.DesiredAnnualSpend = new(planning.USD)
	a := &plan.HouseholdRMD.Accounts[0]
	a.BirthYear = 1986
	a.PriorDecemberBalance = planning.USDFromCents(0)
	firstID := "member-a"
	forecast := func() planning.MonthBalance {
		t.Helper()
		rows, err := planning.Forecast(t.Context(), plan, 12)
		if err != nil {
			t.Fatal(err)
		}
		return rows[12]
	}
	for _, size := range []int{2, 1} {
		plan.Earners = plan.Earners[:size]
		a.SourceEarnerID = nil
		baseline := forecast()
		a.SourceEarnerID = &firstID
		linked := forecast()
		if baseline.NetWorth.Cents() != 1560000 || baseline.NetWorth != linked.NetWorth ||
			linked.LiquidNetWorth.Cents() != 120000 || linked.RMD.AccountBalance.Cents() != 1440000 ||
			linked.RMD.EmployeeContribution.Cents() != 100000 || linked.RMD.EmployerContribution.Cents() != 20000 {
			t.Fatalf("household size %d: baseline %+v, linked %+v (%+v)", size, baseline, linked, linked.RMD)
		}
		if size == 2 {
			plan.Earners[0], plan.Earners[1] = plan.Earners[1], plan.Earners[0]
			if reordered := forecast(); !reordered.Equal(linked) {
				t.Fatal("earner order changed account attribution")
			}
			plan.Earners[0], plan.Earners[1] = plan.Earners[1], plan.Earners[0]
		}
	}
	baseYear := planning.Integer(2026)
	rate := 0.1
	a.Contributions = []planning.RetirementContributionSchedule{{StartYear: 2027, EndYear: 2027, AmountBaseYear: &baseYear, AnnualIncreaseRate: &rate, AnnualEmployee: planning.USDFromCents(2400000), AnnualEmployer: planning.USDFromCents(600000)}}
	rows, err := planning.Forecast(t.Context(), plan, 24)
	if err != nil {
		t.Fatal(err)
	}
	if rows[12].NetWorth.Cents() != 120000 || rows[24].RMD.AccountBalance.Cents() != 3300000 || rows[24].LiquidNetWorth.Cents() != 240000 ||
		rows[24].RMD.EmployeeContribution.Cents() != 220000 || rows[24].RMD.EmployerContribution.Cents() != 55000 {
		t.Fatalf("explicit schedule did not replace the workplace election: %+v", rows[24].RMD)
	}
	baseYear = 2028
	_, err = planning.Forecast(t.Context(), plan, 1)
	if ptr, _ := planning.InputPointer(err); ptr != "/householdRmd/accounts/0/contributions/0/amountBaseYear" {
		t.Fatalf("invalid base year: %s, %v", ptr, err)
	}
	baseYear = 2026
	a.Contributions[0].EndYear = 2026
	_, err = planning.Forecast(t.Context(), plan, 1)
	if ptr, _ := planning.InputPointer(err); ptr != "/householdRmd/accounts/0/contributions/0/endYear" {
		t.Fatalf("invalid schedule: %s, %v", ptr, err)
	}
	a.Contributions = nil
	firstID = "missing"
	_, err = planning.Forecast(t.Context(), plan, 1)
	if ptr, _ := planning.InputPointer(err); ptr != "/householdRmd/accounts/0/sourceEarnerId" {
		t.Fatalf("invalid earner: %s, %v", ptr, err)
	}
}

func TestDistributionTaxCalendarYears(t *testing.T) {
	raw, err := os.ReadFile("../../examples/household-rmd.json")
	if err != nil {
		t.Fatal(err)
	}
	var p planning.Plan
	if err := json.Unmarshal(raw, &p); err != nil {
		t.Fatal(err)
	}
	p.HouseholdRMD.AnnualTaxAssumptions = []planning.DistributionTaxYear{
		{Year: 2027, OtherOrdinaryIncome: new(planning.USD{})},
	}
	// With a $10,000 distribution, no other income and the $16,100 base
	// standard deduction, taxable ordinary income is zero in 2027. The next
	// year reverts to 12% on $245,000 / 24.6, or $1,195.12 in tax.
	rows := lifecycleForecast(t, p, 25)
	if rows[1].RMD.FederalTax.Cents() != 120000 || rows[13].RMD.FederalTax.Cents() != 0 || rows[13].RMD.CashDeposit.Cents() != 950000 || rows[25].RMD.FederalTax.Cents() != 119512 {
		t.Fatal(rows[1].RMD, rows[13].RMD, rows[25].RMD)
	}
	// Single with $30,000 other income puts this full $10,000 in the 12%
	// bracket. For a joint return only $7,800 exceeds the $32,200 deduction.
	p.HouseholdRMD.OtherOrdinaryIncome = planning.USDFromCents(3000000)
	p.HouseholdRMD.AnnualTaxAssumptions[0] = planning.DistributionTaxYear{Year: 2027, FilingStatus: new(planning.FilingStatusMarriedJoint)}
	rows = lifecycleForecast(t, p, 13)
	if rows[1].RMD.FederalTax.Cents() != 120000 || rows[13].RMD.FederalTax.Cents() != 78000 {
		t.Fatal(rows[1].RMD, rows[13].RMD)
	}
	c := isolatedCLI(t)
	request, err := json.Marshal(map[string]any{"scenario": "survivor", "plan": p})
	if err != nil {
		t.Fatal(err)
	}
	operationResult(t, c, string(request), "ops", "create-scenario")
	var saved []planning.MonthBalance
	err = json.Unmarshal(operationResult(t, c, `{"scenario":"survivor","months":13}`, "ops", "saved-forecast"), &saved)
	if err != nil || len(saved) != len(rows) {
		t.Fatal(err, len(saved))
	}
	for m, row := range rows {
		if !row.Equal(saved[m]) {
			t.Fatal("saved forecast differed in month", m)
		}
	}
	for _, tc := range []struct {
		years   []planning.DistributionTaxYear
		pointer string
	}{
		{[]planning.DistributionTaxYear{{Year: 2027}}, "/householdRmd/annualTaxAssumptions/0"},
		{[]planning.DistributionTaxYear{{Year: 2025, OtherOrdinaryIncome: new(planning.USD{})}}, "/householdRmd/annualTaxAssumptions/0/year"},
		{[]planning.DistributionTaxYear{{Year: 2027, OtherOrdinaryIncome: new(planning.USD{})}, {Year: 2027, OtherOrdinaryIncome: new(planning.USD{})}}, "/householdRmd/annualTaxAssumptions/1/year"},
	} {
		p.HouseholdRMD.AnnualTaxAssumptions = tc.years
		_, err := planning.Forecast(t.Context(), p, 1)
		if ptr, _ := planning.InputPointer(err); ptr != tc.pointer {
			t.Fatal(ptr, err)
		}
	}
}

func TestFirstRMDDeferral(t *testing.T) {
	c := isolatedCLI(t)
	raw, err := os.ReadFile("../../examples/household-rmd.json")
	if err != nil {
		t.Fatal(err)
	}
	var plan planning.Plan
	if err := json.Unmarshal(raw, &plan); err != nil {
		t.Fatal(err)
	}
	account := &plan.HouseholdRMD.Accounts[0]
	account.DeferFirstRMD = new(true)
	rows := lifecycleForecast(t, plan, 25)
	request, err := json.Marshal(map[string]any{"plan": plan, "months": 25})
	if err != nil {
		t.Fatal(err)
	}
	var wire []planning.MonthBalance
	if err := json.Unmarshal(operationResult(t, c, string(request), "ops", "forecast"), &wire); err != nil {
		t.Fatal(err)
	}
	if len(wire) != len(rows) {
		t.Fatal(len(wire), len(rows))
	}
	for m, r := range rows {
		if !r.Equal(wire[m]) {
			t.Fatalf("Go/CLI differ at month %d", m)
		}
		f := r.RMD
		if f.Gross.Cents()+f.VoluntaryWithdrawal.Cents() != f.FederalTax.Cents()+f.CashDeposit.Cents()+f.Spending.Cents() {
			t.Fatalf("unreconciled month %d: %+v", m, f)
		}
		if m > 0 && m < 25 && m != 16 && (f.Gross.Cents() != 0 || f.FederalTax.Cents() != 0) {
			t.Fatalf("unexpected distribution in month %d", m)
		}
	}
	first := rows[1].RMD.Obligations[0]
	if first.DistributionYear != 2026 || first.DueDate != "2027-04-01" || first.Amount.Cents() != 1000000 || first.Remaining != first.Amount || first.Applied.Cents() != 0 {
		t.Fatal(first)
	}
	april := rows[16].RMD
	if april.CalendarYear != 2027 || april.Gross.Cents() != 2039216 || april.FederalTax.Cents() != 333628 || april.AccountBalance.Cents() != 24460784 || len(april.Obligations) != 2 || april.Obligations[0].Applied.Cents() != 1000000 || april.Obligations[1].Applied.Cents() != 1039216 || april.Obligations[1].DueDate != "2027-12-31" {
		t.Fatal(april)
	}
	if f := rows[25].RMD; f.Gross.Cents() != 994341 || len(f.Obligations) != 1 || f.Obligations[0].DistributionYear != 2028 {
		t.Fatal(f)
	}
	// The annual detailed report sums payments and uses December's remaining balance.
	raw, err = json.Marshal(plan)
	if err != nil {
		t.Fatal(err)
	}
	var report struct {
		Data struct {
			Summary []struct {
				Obligations []struct {
					DistributionYear           int
					Amount, Applied, Remaining float64
				} `json:"rmdObligations"`
			}
		}
	}
	if err := json.Unmarshal(operationResult(t, c, string(raw), "invest", "forecast", "-"), &report); err != nil {
		t.Fatal(err)
	}
	o := report.Data.Summary[2].Obligations
	if len(o) != 2 || o[0].DistributionYear != 2026 || o[0].Applied != 10000 || o[1].Applied != 10392.16 || o[0].Remaining+o[1].Remaining != 0 {
		t.Fatal(o)
	}

	plan.HouseholdRMD.Withdrawals = &planning.RetirementWithdrawalSchedule{StartYear: 2026, EndYear: 2027, AnnualGrossTarget: planning.USDFromCents(600000)}
	rows = lifecycleForecast(t, plan, 16)
	if f := rows[12].RMD; f.Obligations[0].Remaining.Cents() != 400000 || f.AccountBalance.Cents() != 25900000 {
		t.Fatal(f)
	}
	// January through March voluntary draws pay $1,500 against the first year.
	f := rows[16].RMD
	if rows[15].RMD.Obligations[0].Remaining.Cents() != 250000 || f.Obligations[0].Applied.Cents() != 250000 || f.Obligations[1].Applied.Cents() != 1015686 || f.Gross.Cents() != 1265686 || f.VoluntaryWithdrawal.Cents() != 0 {
		t.Fatal(f)
	}

	plan.HouseholdRMD.Withdrawals.AnnualGrossTarget = planning.USDFromCents(1200000)
	rows = lifecycleForecast(t, plan, 16)
	// First obligation satisfied in October. A $1,000 November draw cannot prepay next year's RMD.
	if rows[10].RMD.Obligations[0].Remaining.Cents() != 0 || rows[11].RMD.Obligations[0].Applied.Cents() != 0 || len(rows[13].RMD.Obligations) != 1 || rows[16].RMD.Gross.Cents() != 692157 {
		t.Fatal(rows[16].RMD)
	}
	plan.HouseholdRMD.Withdrawals = nil
	account.AnnualReturn = -1
	rows = lifecycleForecast(t, plan, 25)
	if f := rows[16].RMD; f.Gross.Cents() != 0 || f.AccountBalance.Cents() != 0 || f.FederalTax.Cents() != 0 || f.Obligations[0].Remaining.Cents() != 1000000 || rows[25].RMD.Obligations[0].Remaining.Cents() != 1000000 {
		t.Fatal(f)
	}

	account.AnnualReturn = 0
	account.BirthYear = 1960
	plan.HouseholdRMD.FirstCalendarYear = 2034
	plan.HouseholdRMD.Accounts = append(plan.HouseholdRMD.Accounts, planning.HouseholdIRA{BirthYear: 1961, PriorDecemberBalance: planning.USDFromCents(24600000)})
	rows = lifecycleForecast(t, plan, 28)
	if len(rows[1].RMD.Obligations) != 0 || rows[13].RMD.Gross.Cents() != 0 || rows[25].RMD.Accounts[1].Gross.Cents() != 1000000 || rows[28].RMD.Accounts[0].Gross.Cents() == 0 || rows[28].RMD.Accounts[1].Gross.Cents() != 0 {
		t.Fatal("age-75 election or owner isolation")
	}
	plan.HouseholdRMD.FirstCalendarYear = 2036
	_, err = planning.Forecast(t.Context(), plan, 1)
	if ptr, _ := planning.InputPointer(err); ptr != "/householdRmd/accounts/0/deferFirstRmd" {
		t.Fatal(ptr, err)
	}
}

func TestSeniorIRATaxForecastAndReplay(t *testing.T) {
	raw, err := os.ReadFile("../../examples/household-rmd.json")
	if err != nil {
		t.Fatal(err)
	}
	var p planning.Plan
	if err = json.Unmarshal(raw, &p); err != nil {
		t.Fatal(err)
	}
	p.HouseholdRMD.OtherOrdinaryIncome = planning.USDFromCents(6000000)
	p.HouseholdRMD.SeniorDeductions = &planning.SeniorDeductions{TaxpayerBirthDates: []string{"1953-06-15"}}
	joint := planning.FilingStatusMarriedJoint
	p.HouseholdRMD.AnnualTaxAssumptions = []planning.DistributionTaxYear{{Year: 2027, FilingStatus: &joint, OtherOrdinaryIncome: new(planning.USDFromCents(15000000)), SeniorDeductions: &planning.SeniorDeductions{TaxpayerBirthDates: []string{"1953-06-15", "1954-09-01"}}}}
	rows := lifecycleForecast(t, p, 13)
	for _, tc := range []struct {
		month int
		cents int64
	}{{0, 0}, {1, 120000}, {13, 246400}} {
		row := rows[tc.month].RMD
		if row.TaxTreatment != "age_aware_2026" || row.FederalTax.Cents() != tc.cents {
			t.Fatal(tc.month, row)
		}
	}
	h, err := planning.Open(t.Context(), t.TempDir()+"/senior.sqlite")
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	if _, err = h.CreateScenario(t.Context(), "senior", p); err != nil {
		t.Fatal(err)
	}
	receipt, err := h.ForecastWithReceipt(t.Context(), "senior", 13)
	if err != nil {
		t.Fatal(err)
	}
	if receipt.TaxRulesVersion != "2026.7" {
		t.Fatal(receipt.TaxRulesVersion)
	}
	replay, err := planning.ReplayForecast(t.Context(), receipt)
	if err != nil {
		t.Fatal(err)
	}
	for i := range rows {
		if !rows[i].Equal(replay[i]) || !rows[i].Equal(receipt.Rows[i]) {
			t.Fatal("receipt mismatch in month", i)
		}
	}
	p.HouseholdRMD.AnnualTaxAssumptions[0].SeniorDeductions = nil
	_, err = planning.Forecast(t.Context(), p, 1)
	if ptr, _ := planning.InputPointer(err); ptr != "/householdRmd/annualTaxAssumptions/0/seniorDeductions/taxpayerBirthDates" {
		t.Fatal(ptr, err)
	}
	p.HouseholdRMD.AnnualTaxAssumptions = nil
	p.HouseholdRMD.SeniorDeductions.TaxpayerBirthDates = []string{"1953-02-29"}
	_, err = planning.Forecast(t.Context(), p, 1)
	if ptr, _ := planning.InputPointer(err); ptr != "/householdRmd/seniorDeductions/taxpayerBirthDates/0" {
		t.Fatal(ptr, err)
	}
}

func TestOwnerBasisForecastAndInvalidGrouping(t *testing.T) {
	raw, err := os.ReadFile("../../examples/household-rmd.json")
	if err != nil {
		t.Fatal(err)
	}
	var plan planning.Plan
	if err = json.Unmarshal(raw, &plan); err != nil {
		t.Fatal(err)
	}
	id := "Juniper"
	basis := planning.USDFromCents(5300000)
	account := &plan.HouseholdRMD.Accounts[0]
	account.OwnerID = &id
	account.OpeningNondeductibleBasis = &basis
	rows, err := planning.Forecast(t.Context(), plan, 13)
	if err != nil {
		t.Fatal(err)
	}
	january := rows[1].RMD
	if january.Basis[0].Taxable.Cents() != 800000 || january.Basis[0].Remaining.Cents() != 5100000 || january.FederalTax.Cents() != 96000 || rows[13].RMD.Basis[0].Remaining.Cents() != 4900000 {
		t.Fatal(january, rows[13].RMD)
	}
	plan.HouseholdRMD.Accounts = append(plan.HouseholdRMD.Accounts, *account)
	if _, err := planning.Forecast(t.Context(), plan, 1); err == nil {
		t.Fatal("accepted duplicate opening basis")
	}
}

func TestRothConversionTransferAndFunding(t *testing.T) {
	data, err := os.ReadFile("../../examples/roth-posting.json")
	if err != nil {
		t.Fatal(err)
	}
	var request struct{ Plan planning.Plan }
	if err := json.Unmarshal(data, &request); err != nil {
		t.Fatal(err)
	}
	plan := request.Plan
	rows, err := planning.Forecast(t.Context(), plan, 1)
	if err != nil {
		t.Fatal(err)
	}
	flow := rows[1].RMD
	if flow.Converted.Cents() != 1000000 || flow.ConversionTaxFromCash.Cents() != 120000 || flow.AccountBalance.Cents() != 9000000 || flow.RothAccounts[0].Balance.Cents() != 1000000 {
		t.Fatal(flow)
	}
	plan.HouseholdRMD.RothAccounts[0].OwnerID = "another owner"
	if _, err := planning.Forecast(t.Context(), plan, 1); err == nil {
		t.Fatal("accepted transfer between owners")
	}
	plan.HouseholdRMD.RothAccounts[0].OwnerID = "Juniper"
	plan.Cash.InitialValue = planning.USDFromCents(0)
	if _, err := planning.Forecast(t.Context(), plan, 1); err == nil {
		t.Fatal("accepted an unfunded outside tax payment")
	}
	plan.HouseholdRMD.Accounts[0].BirthYear = 1953
	plan.HouseholdRMD.Accounts[0].DeferFirstRMD = new(true)
	rows, err = planning.Forecast(t.Context(), plan, 1)
	if err != nil {
		t.Fatal(err)
	}
	if flow := rows[1].RMD; flow.Converted.Cents() != 0 || flow.Unconverted.Cents() != 1000000 {
		t.Fatal(flow)
	}
}

func TestBaselineIncomeTaxFunding(t *testing.T) {
	data, err := os.ReadFile("../../examples/baseline-income-tax.json")
	if err != nil {
		t.Fatal(err)
	}
	var request struct {
		Plan   planning.Plan
		Months int
	}
	if err = json.Unmarshal(data, &request); err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	forecast := func(months int) []planning.MonthBalance {
		t.Helper()
		rows, err := planning.Forecast(ctx, request.Plan, months)
		if err != nil {
			t.Fatal(err)
		}
		return rows
	}
	rows := forecast(12)
	var wire []planning.MonthBalance
	if err := json.Unmarshal(operationResult(t, isolatedCLI(t), string(data), "ops", "forecast"), &wire); err != nil {
		t.Fatal(err)
	}
	for i, row := range rows {
		if !row.Equal(wire[i]) {
			t.Fatalf("different CLI ledger in month %d", i)
		}
	}
	if rows[0].Cash.Cents() != 1000000 || rows[1].RMD.FederalTax.Cents() != 120000 || rows[12].RMD.IncomeTax.BaselineLiability.Cents() != 345400 || rows[12].Cash.Cents() != 534600 {
		t.Fatal(rows[12])
	}
	rmd := request.Plan.HouseholdRMD
	rmd.IncomeTaxFunding.AnnualFederalWithholding = planning.USDFromCents(300001)
	gross := forecast(12)
	rmd.IncomeTaxFunding.IncomeBasis = planning.IncomeBasisNet
	rmd.OtherOrdinaryIncome = planning.USDFromCents(5199999)
	net := forecast(12)
	var withheld, income int64
	for i, row := range net {
		if row.Cash != gross[i].Cash || row.RMD.IncomeTax.NetIncome != gross[i].RMD.IncomeTax.NetIncome {
			t.Fatalf("different equivalent income in month %d", i)
		}
		withheld += row.RMD.IncomeTax.Withholding.Cents()
		income += row.RMD.IncomeTax.NetIncome.Cents()
	}
	if withheld != 300001 || income != 5199999 || net[12].RMD.IncomeTax.SettlementPaid.Cents() != 45399 || net[12].Cash.Cents() != 534600 {
		t.Fatal(net[12])
	}
	// A one-cent December shortfall is a debt. January's new unspent
	// income can pay it without recognizing last year's liability again.
	request.Plan.Cash.InitialValue = planning.USDFromCents(465399)
	rmd.AnnualTaxAssumptions = []planning.DistributionTaxYear{{Year: 2027, OtherOrdinaryIncome: new(planning.USDFromCents(6500000))}}
	short := forecast(13)
	if short[12].DebtBalance.Cents() != 1 || short[12].Cash.Cents() != 0 || short[12].RMD.IncomeTax.UnpaidBalance.Cents() != 1 || short[13].RMD.IncomeTax.SettlementPaid.Cents() != 1 || short[13].RMD.IncomeTax.BaselineLiability.Cents() != 0 || short[13].DebtBalance.Cents() != 0 {
		t.Fatalf("December %+v / January %+v", short[12].RMD.IncomeTax, short[13].RMD.IncomeTax)
	}
	rmd.IncomeTaxFunding.IncomeBasis = planning.IncomeBasisGross
	rmd.IncomeTaxFunding.AnnualFederalWithholding = planning.USDFromCents(9000000)
	if _, err := planning.Forecast(ctx, request.Plan, 12); err == nil {
		t.Fatal("accepted withholding above gross income")
	}
}

func TestIncomeTaxBudgetObservationDateAndRecovery(t *testing.T) {
	raw, err := os.ReadFile("../../examples/baseline-income-tax.json")
	if err != nil {
		t.Fatal(err)
	}
	var request struct{ Plan planning.Plan }
	if err := json.Unmarshal(raw, &request); err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	plan := request.Plan
	plan.Cash.InitialValue = planning.USDFromCents(120005)
	plan.HouseholdRMD.AnnualTaxAssumptions = []planning.DistributionTaxYear{{Year: 2027, OtherOrdinaryIncome: new(planning.USDFromCents(5656000))}}
	rows, err := planning.Forecast(ctx, plan, 13)
	if err != nil {
		t.Fatal(err)
	}
	if rows[12].RMD.IncomeTax.UnpaidBalance.Cents() != 345395 || rows[13].RMD.IncomeTax.SettlementPaid.Cents() != 13000 || rows[13].RMD.IncomeTax.UnpaidBalance.Cents() != 332395 || rows[13].Cash.Cents() != 0 {
		t.Fatalf("December %+v / January %+v cash %s", rows[12].RMD.IncomeTax, rows[13].RMD.IncomeTax, rows[13].Cash)
	}
	h, err := planning.Open(ctx, t.TempDir()+"/ledger.sqlite")
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	created, err := h.CreateScenario(ctx, "dated", request.Plan)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.SetOpeningCash(ctx, "2026-01-01", planning.USDFromCents(1000000), ""); err != nil {
		t.Fatal(err)
	}
	if _, err := h.SaveEntry(ctx, planning.Entry{ID: "prior-tax", Name: "2026 federal baseline paid", Kind: planning.Expense, Frequency: planning.Once, StartDate: "2026-12-15", Amount: planning.USDFromCents(345400)}, ""); err != nil {
		t.Fatal(err)
	}
	for _, action := range []planning.BudgetCashAction{planning.CopyBudgetCash, planning.LinkBudgetCash} {
		_, err := h.UseBudgetCash(ctx, planning.BudgetCashRequest{Scenario: "dated", Revision: created.Revision, Month: "2026-12", Action: action})
		if !errors.Is(err, planning.ErrInvalidInput) {
			t.Fatalf("%s accepted overlapping close or unexpected error: %v", action, err)
		}
	}
	if _, err := h.UseBudgetCash(ctx, planning.BudgetCashRequest{Scenario: "dated", Revision: created.Revision, Month: "opening", Action: planning.LinkBudgetCash}); err != nil {
		t.Fatal(err)
	}
	receipt, err := h.ForecastWithReceipt(ctx, "dated", 12)
	if err != nil || receipt.Rows[12].Cash.Cents() != 534600 {
		t.Fatalf("January opening: %v", err)
	}
	// A copied/exported observation must get the same date guard as a live link.
	plan.Cash.BudgetObservation = &planning.PlanBudgetObservation{Kind: "projected", Selector: "2026-12", AsOf: "2026-12-31", AmountCents: 120005}
	if _, err := planning.Forecast(ctx, plan, 12); !errors.Is(err, planning.ErrInvalidInput) {
		t.Fatalf("accepted exported overlap: %v", err)
	}
}

func TestHouseholdSocialSecurityCashAndReceipt(t *testing.T) {
	data, e := os.ReadFile("../../examples/social-security-tax.json")
	if e != nil {
		t.Fatal(e)
	}
	var q struct{ Plan planning.Plan }
	if e = json.Unmarshal(data, &q); e != nil {
		t.Fatal(e)
	}
	ctx := t.Context()
	rows, e := planning.Forecast(ctx, q.Plan, 12)
	if e != nil {
		t.Fatal(e)
	}
	ss := rows[1].RMD.IncomeTax.SocialSecurity
	if ss == nil || ss.GrossBenefits.Cents() != 200000 || ss.ProvisionalIncome.Cents() != 3400000 || ss.TaxableBenefits.Cents() != 450000 || rows[1].RMD.ConversionTaxFromCash.Cents() != 15000 || rows[12].Cash.Cents() != 976500 {
		t.Fatal(rows[1], rows[12])
	}
	h, e := planning.Open(ctx, t.TempDir()+"/book.sqlite")
	if e != nil {
		t.Fatal(e)
	}
	defer h.Close()
	if _, e = h.CreateScenario(ctx, "ss", q.Plan); e != nil {
		t.Fatal(e)
	}
	receipt, e := h.ForecastWithReceipt(ctx, "ss", 12)
	if e != nil {
		t.Fatal(e)
	}
	b, e := json.Marshal(receipt)
	if e != nil {
		t.Fatal(e)
	}
	var saved planning.ForecastReceipt
	if e = json.Unmarshal(b, &saved); e != nil {
		t.Fatal(e)
	}
	replay, e := planning.ReplayForecast(ctx, saved)
	if e != nil {
		t.Fatal(e)
	}
	for i := range rows {
		if !rows[i].Equal(replay[i]) {
			t.Fatalf("replay differs at %d", i)
		}
	}
	// A July claim supplies six checks; a January-only forecast must still use
	// the right calendar-year estimate. Surplus benefits must enter cash once.
	q.Plan.DesiredAnnualSpend = new(planning.USDFromCents(0))
	q.Plan.SocialSecurity[0].StartAge = 65.5
	q.Plan.HouseholdRMD.Conversions = nil
	rows, e = planning.Forecast(ctx, q.Plan, 12)
	if e != nil {
		t.Fatal(e)
	}
	if rows[1].RMD.IncomeTax.SocialSecurity.AnnualBenefits.Cents() != 1200000 || rows[1].RMD.IncomeTax.SocialSecurity.GrossBenefits.Cents() != 0 || rows[7].RMD.IncomeTax.SocialSecurity.GrossBenefits.Cents() != 200000 || rows[12].Cash.Cents() != 4300000 {
		t.Fatal(rows[1], rows[7], rows[12])
	}
	q.Plan.HouseholdRMD.IncomeTaxFunding.SocialSecurityTax = nil
	rows, e = planning.Forecast(ctx, q.Plan, 12)
	if e != nil || rows[12].RMD.IncomeTax.SocialSecurity != nil || rows[12].Cash.Cents() != 3100000 {
		t.Fatalf("legacy results: %v %+v", e, rows)
	}
}
