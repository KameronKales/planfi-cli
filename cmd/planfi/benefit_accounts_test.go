package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/KameronKales/planfi-cli/planning"
)

func benefitPlan(t *testing.T) planning.Plan {
	t.Helper()
	raw, err := os.ReadFile("../../examples/household-benefits.json")
	if err != nil {
		t.Fatal(err)
	}
	var p planning.Plan
	if err = json.Unmarshal(raw, &p); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestBenefitAccountsMonthlyAnnualAndSharedBrackets(t *testing.T) {
	p := benefitPlan(t)
	c := isolatedCLI(t)
	wire := func(v any) string {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	rows, err := planning.Forecast(t.Context(), p, 12)
	if err != nil {
		t.Fatal(err)
	}
	var cliRows []planning.MonthBalance
	err = json.Unmarshal(operationResult(t, c, wire(map[string]any{"plan": p, "months": 12}), "ops", "forecast"), &cliRows)
	if err != nil || len(cliRows) != 13 {
		t.Fatal(len(cliRows), err)
	}
	for i := range rows {
		if !rows[i].Equal(cliRows[i]) {
			t.Fatal("Go/CLI mismatch", i)
		}
	}
	for _, tc := range []struct {
		index       int
		cash, worth int64
	}{{0, 25000, 3725000}, {1, 30000, 3745000}, {2, 20000, 3750000}, {12, 98000, 3728000}} {
		r := rows[tc.index]
		if r.Cash.Cents() != tc.cash || r.NetWorth.Cents() != tc.worth {
			t.Fatalf("month %d cash %s net worth %s", tc.index, r.Cash, r.NetWorth)
		}
	}
	b := rows[12].Benefits.Accounts
	if b[0].Balance.Cents() != 1015000 || b[0].Required.Cents() != 0 || b[1].Required.Cents() != 100000 || b[1].Tax.Cents() != 22000 || b[2].Balance.Cents() != 90000 || b[3].Balance.Cents() != 75000 {
		t.Fatal(b)
	}
	var annual struct {
		Data struct {
			Summary []struct {
				Benefits []struct {
					ID                                                                string
					Balance, Required, Qualified, Employee, Employer, CashChange, Tax float64
				} `json:"benefitAccounts"`
				Numeric map[string]float64 `json:"_num"`
			}
		}
	}
	if err = json.Unmarshal(operationResult(t, c, wire(p), "invest", "forecast", "-"), &annual); err != nil {
		t.Fatal(err)
	}
	last := annual.Data.Summary[1]
	if last.Numeric["totalNetWorth"] != 37280 || len(last.Benefits) != 4 || last.Benefits[0].Employee != 100 || last.Benefits[0].Employer != 50 || last.Benefits[1].Required != 1000 || last.Benefits[1].CashChange != 780 || last.Benefits[2].Qualified != 100 || last.Benefits[3].Employer != 200 {
		t.Fatal(last)
	}
	// Income of $66,000 less the $16,100 standard deduction leaves $49,900
	// taxable. A $1,000 IRA withdrawal crosses the single $50,400 boundary,
	// owing $60 + $110. The following $1,000 HSA withdrawal is all at 22%.
	raw, err := os.ReadFile("../../examples/household-rmd.json")
	if err != nil {
		t.Fatal(err)
	}
	var original planning.Plan
	if err = json.Unmarshal(raw, &original); err != nil {
		t.Fatal(err)
	}
	p.HouseholdRMD = original.HouseholdRMD
	p.HouseholdRMD.OtherOrdinaryIncome = planning.USDFromCents(6600000)
	p.HouseholdRMD.Accounts[0].PriorDecemberBalance = planning.USDFromCents(2650000)
	p.HouseholdBenefits.OrdinaryMarginalRate = nil
	hsa := p.HouseholdBenefits.Accounts[2]
	hsa.Events = []planning.BenefitAccountEvent{{Year: 2026, Month: 2, OtherWithdrawal: new(planning.USDFromCents(100000))}}
	p.HouseholdBenefits.Accounts = []planning.BenefitAccount{hsa}
	rows, err = planning.Forecast(t.Context(), p, 2)
	if err != nil {
		t.Fatal(err)
	}
	if rows[1].RMD.FederalTax.Cents() != 17000 || rows[2].Benefits.Accounts[0].Tax.Cents() != 22000 || rows[2].Cash.Cents() != 186000 {
		t.Fatal(rows[1].RMD, rows[2])
	}
}

func TestSelectedBenefitAccountBalancesAndRevisions(t *testing.T) {
	ctx := t.Context()
	p := benefitPlan(t)
	h, err := planning.Open(ctx, filepath.Join(t.TempDir(), "benefits.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	if _, err = h.CreateScenario(ctx, "base", p); err != nil {
		t.Fatal(err)
	}
	q := planning.InventoryForecastRequest{Scenario: "base", Months: 12, ExpectedRevisions: map[string]planning.Revision{}}
	for i, a := range p.HouseholdBenefits.Accounts {
		value := a.OpeningBalance.Cents() + int64(i) + 1
		record := planning.InvestmentAccount{ID: a.ID, Name: a.ID, Kind: string(a.Kind), Institution: "Cedar", Owners: []string{a.OwnerID}, Balance: planning.KnownBalance(planning.USDFromCents(value)), AsOf: "2025-12-31"}
		if a.Employer != nil {
			record.Employer = *a.Employer
		}
		_, err = h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{Account: record})
		if err != nil {
			t.Fatal(err)
		}
		q.AccountIDs = append(q.AccountIDs, a.ID)
		q.ExpectedRevisions[a.ID] = "1"
	}
	result, err := h.ForecastWithAccounts(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	if result.Rows[0].NetWorth.Cents() != 3725010 || result.Sources[0].Employer != "Spruce Group" || result.Sources[1].Target != "/householdBenefits/accounts/1/openingBalance" || result.Rows[0].Benefits.Accounts[2].Balance.Cents() != 100003 {
		t.Fatal(result)
	}
	q.ExpectedRevisions[q.AccountIDs[0]] = "2"
	if _, err = h.ForecastWithAccounts(ctx, q); err == nil {
		t.Fatal("stale revision accepted")
	}
	q.ExpectedRevisions = nil
	original, err := h.Forecast(ctx, "base", 1)
	if err != nil || original[0].NetWorth.Cents() != 3725000 {
		t.Fatal(original, err)
	}
	base := p.HouseholdBenefits.Accounts[0]
	for _, field := range []string{"owner", "employer", "kind", "date", "unknown"} {
		a := planning.InvestmentAccount{ID: base.ID, Name: base.ID, Kind: "401k", Employer: *base.Employer, Institution: "Cedar", Owners: []string{base.OwnerID}, Balance: planning.KnownBalance(base.OpeningBalance), AsOf: "2025-12-31"}
		switch field {
		case "owner":
			a.Owners = []string{"Different"}
		case "employer":
			a.Employer = "Different"
		case "kind":
			a.Kind = "403b"
		case "date":
			a.AsOf = "2025-12-30"
		case "unknown":
			a.Balance = planning.Balance{}
		}
		d, err := h.InvestmentAccount(ctx, base.ID)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{Account: a, Revision: d.Revision}); err != nil {
			t.Fatal(err)
		}
		if _, err = h.ForecastWithAccounts(ctx, q); err == nil {
			t.Fatal("accepted mismatched", field)
		}
	}
}

func TestBenefitAccountRejectsUnfundedAndOverlappingSources(t *testing.T) {
	plan := benefitPlan(t)
	plan.Cash.InitialValue = planning.USDFromCents(0)
	// No January reimbursement or employer deposit can hide this cash shortage.
	plan.HouseholdBenefits.Accounts = plan.HouseholdBenefits.Accounts[:1]
	if _, err := planning.Forecast(t.Context(), plan, 2); err == nil {
		t.Fatal("unfunded employee contribution accepted")
	}
	plan = benefitPlan(t)
	plan.HouseholdBenefits.Accounts[1].ID = plan.HouseholdBenefits.Accounts[0].ID
	if _, err := planning.Forecast(t.Context(), plan, 1); err == nil {
		t.Fatal("two plans accepted with one source ID")
	}
	plan = benefitPlan(t)
	plan.HouseholdBenefits.OrdinaryMarginalRate = nil
	if _, err := planning.Forecast(t.Context(), plan, 1); err == nil {
		t.Fatal("ordinary distributions forecast without a tax assumption")
	}
}

func TestNamedHSAConflictsWithAggregateHSABalance(t *testing.T) {
	plan := benefitPlan(t)
	const aggregate = `{"currentAge":46,"retirementAge":47,"currentHsaBalance":{"currency":"USD","amount":"2300.00"},"annualContribution":{"currency":"USD","amount":"0.00"},"contributeMax":false,"expectedReturn":0,"coverageType":"individual","filingStatus":"single","annualQualifiedMedicalSpend":{"currency":"USD","amount":"0.00"},"currentTaxableIncome":{"currency":"USD","amount":"35000.00"},"retirementTaxableIncome":{"currency":"USD","amount":"35000.00"},"taxYear":2026}`
	if err := json.Unmarshal([]byte(aggregate), &plan.HSARetirement); err != nil {
		t.Fatal(err)
	}
	_, err := planning.Forecast(t.Context(), plan, 12)
	if pointer, _ := planning.InputPointer(err); pointer != "/householdBenefits/accounts/2/kind" {
		t.Fatalf("overlap should identify named HSA, got %q: %v", pointer, err)
	}
	// The legacy aggregate is a projection to retirement, with its balance
	// transferred into brokerage at the retirement transition. Named accounts
	// instead carry statement principal from opening month zero.
	plan.HouseholdBenefits = nil
	plan.Age, plan.RetirementAge = new(46.0), new(47.0)
	plan.DesiredAnnualSpend = new(planning.USDFromCents(0))
	rows, err := planning.Forecast(t.Context(), plan, 13)
	if err != nil {
		t.Fatal(err)
	}
	if rows[0].NetWorth.Cents() != 25000 || rows[11].NetWorth.Cents() != 25000 || rows[12].NetWorth.Cents() != 255000 || rows[13].NetWorth.Cents() != 255000 {
		t.Fatal(rows[0], rows[11], rows[12], rows[13])
	}

}
