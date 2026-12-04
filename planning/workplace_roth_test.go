package planning_test

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/planning"
)

func workplaceRothPlan(t *testing.T) planning.Plan {
	t.Helper()
	data, err := os.ReadFile("../examples/workplace-roth-tax.json")
	if err != nil {
		t.Fatal(err)
	}
	var req struct{ Plan planning.Plan }
	if err := json.Unmarshal(data, &req); err != nil {
		t.Fatal(err)
	}
	return req.Plan
}

func TestDesignatedRothWorkplaceProjection(t *testing.T) {
	ctx := t.Context()
	usd := planning.USDFromCents
	for _, tc := range []struct {
		name                       string
		roth, required, year2, tax int64
	}{{"pre-tax", 0, 100000, 99578, 12000}, {"mixed", 1230000, 50000, 49789, 6000}, {"Roth", 2460000, 0, 0, 0}} {
		t.Run(tc.name, func(t *testing.T) {
			p := workplaceRothPlan(t)
			account := &p.HouseholdBenefits.Accounts[0]
			account.Events = nil
			account.DesignatedRoth.OpeningBalance = usd(tc.roth)
			rows, err := planning.Forecast(ctx, p, 24)
			if err != nil {
				t.Fatal(err)
			}
			first := rows[12].Benefits.Accounts[0]
			if first.Required != usd(tc.required) || first.Tax != usd(tc.tax) || first.DesignatedRoth.Balance != usd(tc.roth) || first.DesignatedRoth.PreTaxBalance.Cents() != 2460000-tc.roth-tc.required || rows[24].Benefits.Accounts[0].Required != usd(tc.year2) {
				t.Fatalf("year one %+v; year two %+v", first, rows[24].Benefits.Accounts[0])
			}
		})
	}
	p := workplaceRothPlan(t)
	r, err := planning.Forecast(ctx, p, 12)
	if err != nil {
		t.Fatal(err)
	}
	jan := r[1].Benefits.Accounts[0]
	if jan.CashChange != usd(50000) || jan.Taxable != usd(0) || jan.Penalty != usd(0) || jan.DesignatedRoth.Withdrawal != usd(50000) || r[12].Benefits.Accounts[0].Required != usd(50000) {
		t.Fatal(jan, r[12].Benefits.Accounts[0])
	}
}

func TestDesignatedRothEvidenceAndContributionLimits(t *testing.T) {
	usd := planning.USDFromCents
	p := workplaceRothPlan(t)
	a := &p.HouseholdBenefits.Accounts[0]
	p.HouseholdRMD = nil
	p.HouseholdBenefits.OrdinaryMarginalRate = new(0.)
	a.BirthDate = "1966-08-31"
	a.DesignatedRoth.FirstContributionYear = new(planning.Integer(2021))
	a.Events[0].Month = 2
	rows, err := planning.Forecast(t.Context(), p, 2)
	if err != nil || rows[2].Benefits.Accounts[0].DesignatedRoth.Withdrawal != usd(50000) {
		t.Fatal(err)
	}
	a.Events[0].Month = 1
	if _, err = planning.Forecast(t.Context(), p, 1); err == nil || !strings.Contains(err.Error(), "rothWithdrawal") {
		t.Fatal("before age 59½", err)
	}
	a.Events[0].Month = 2
	for _, year := range []*planning.Integer{nil, new(planning.Integer(2022))} {
		a.DesignatedRoth.FirstContributionYear = year
		if _, err = planning.Forecast(t.Context(), p, 2); err == nil || !strings.Contains(err.Error(), "five taxable years") {
			t.Fatal("unknown/recent first contribution", err)
		}
	}
	a.DesignatedRoth.FirstContributionYear = new(planning.Integer(2021))
	a.Employment = new(planning.HouseholdBenefitsAccountsEmploymentKindCurrent)
	if _, err = planning.Forecast(t.Context(), p, 2); err == nil || !strings.Contains(err.Error(), "in-service permission") {
		t.Fatal("in-service restriction", err)
	}
	a.AllowInService = new(true)
	if _, err = planning.Forecast(t.Context(), p, 2); err != nil {
		t.Fatal(err)
	}
	a.OpeningBalance = usd(0)
	a.DesignatedRoth.OpeningBalance = usd(0)
	a.Compensation = new(usd(10000000))
	p.Cash.InitialValue = usd(10000000)
	a.Events = []planning.BenefitAccountEvent{{Year: 2026, Month: 1, Employee: new(usd(1200000)), RothEmployee: new(usd(1250000)), Employer: new(usd(100000))}}
	rows, err = planning.Forecast(t.Context(), p, 1)
	if err != nil {
		t.Fatal(err)
	}
	r := rows[1].Benefits.Accounts[0]
	if r.Balance != usd(2550000) || r.Employee != usd(2450000) || r.DesignatedRoth.Employee != usd(1250000) || r.DesignatedRoth.PreTaxBalance != usd(1300000) || r.CashChange != usd(-2450000) {
		t.Fatal(r)
	}
	a.Events[0].RothEmployee = new(usd(1250001))
	if _, err = planning.Forecast(t.Context(), p, 1); err == nil || !strings.Contains(err.Error(), "deferrals exceed") {
		t.Fatal("shared participant limit", err)
	}
}

func TestObservedWorkplaceRothBreakdown(t *testing.T) {
	ctx := t.Context()
	usd := planning.USDFromCents
	h, err := planning.WithStore(memory.New())
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	p := workplaceRothPlan(t)
	a := &p.HouseholdBenefits.Accounts[0]
	if _, err := h.CreateScenario(ctx, "mixed", p); err != nil {
		t.Fatal(err)
	}
	statement := planning.InvestmentAccount{ID: a.ID, Name: "Plan", Institution: "Custodian", Owners: []string{a.OwnerID}, Employer: *a.Employer, AsOf: "2025-12-31", Kind: "401k", Balance: planning.KnownBalance(usd(2460017)), DesignatedRothBalance: new(usd(1230001))}
	d, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{Account: statement})
	if err != nil {
		t.Fatal(err)
	}
	query := planning.InventoryForecastRequest{Scenario: "mixed", AccountIDs: []string{a.ID}, Months: 12}
	preview, err := h.ForecastWithAccounts(ctx, query)
	if err != nil {
		t.Fatal(err)
	}
	open := preview.Rows[0].Benefits.Accounts[0]
	if open.Balance != usd(2460017) || open.DesignatedRoth.PreTaxBalance != usd(1230016) || *preview.Sources[0].DesignatedRothBalance != usd(1230001) {
		t.Fatal(preview.Sources, open)
	}
	query.ExpectedSourceVersion = &preview.SourceVersion
	receipt, err := h.ForecastWithAccountsReceipt(ctx, query)
	if err != nil {
		t.Fatal(err)
	}
	statement.DesignatedRothBalance = nil
	if _, err = h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{Account: statement, Revision: d.Revision}); err != nil {
		t.Fatal(err)
	}
	query.ExpectedSourceVersion = nil
	if _, err = h.ForecastWithAccounts(ctx, query); err == nil || !strings.Contains(err.Error(), "designatedRothBalance") {
		t.Fatal("ambiguous observed breakdown", err)
	}
	replay, err := planning.ReplayForecast(ctx, receipt)
	if err != nil || !replay[12].Equal(preview.Rows[12]) {
		t.Fatal("frozen plan replay", err)
	}
}

func TestDesignatedRothRejectsInconsistentTotals(t *testing.T) {
	ctx := t.Context()
	p := workplaceRothPlan(t)
	a := &p.HouseholdBenefits.Accounts[0]
	a.DesignatedRoth.OpeningBalance = planning.USDFromCents(a.OpeningBalance.Cents() + 1)
	if _, err := planning.Forecast(ctx, p, 1); err == nil || !strings.Contains(err.Error(), "combined statement") {
		t.Fatal("modeled Roth balance exceeds total", err)
	}
	h, err := planning.WithStore(memory.New())
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	statement := planning.InvestmentAccount{ID: a.ID, Name: "Plan", Institution: "Custodian", Owners: []string{a.OwnerID}, Employer: *a.Employer, AsOf: "2025-12-31", Kind: "401k", Balance: planning.KnownBalance(a.OpeningBalance), DesignatedRothBalance: &a.DesignatedRoth.OpeningBalance}
	if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{Account: statement}); err == nil || !strings.Contains(err.Error(), "plan total") {
		t.Fatal("statement Roth balance exceeds total", err)
	}
}
