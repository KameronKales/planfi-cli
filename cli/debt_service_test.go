package cli_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/cli"
	"github.com/KameronKales/planfi-cli/planning"
)

func TestHouseholdDebtService(t *testing.T) {
	sample, err := os.ReadFile("../examples/advanced-plan.json")
	if err != nil {
		t.Fatal(err)
	}
	db := filepath.Join(t.TempDir(), "debt.sqlite")
	dollars := func(n int64) planning.USD { return planning.USDFromCents(100 * n) }
	type control struct {
		name                                                                          string
		months                                                                        int
		retired, home                                                                 bool
		cash, stocks, spending, balance, minimum, extra                               int64
		rate                                                                          float64
		salary                                                                        *planning.USD
		settleAtYear                                                                  bool
		wantDebt, wantPaid, wantInterest, wantExtra, wantArrears, wantCash, wantWorth string
	}
	for _, full := range []bool{false, true} {
		for _, tc := range []control{
			{"unfunded retirement", 2, true, false, 0, 0, 0, 1000, 100, 50, .12, nil, false, "1020.10", "0.00", "10.10", "0.00", "200.00", "0.00", "-1020.10"},
			{"partial minimum", 1, true, false, 50, 0, 0, 1000, 100, 50, .12, nil, false, "960.00", "50.00", "10.00", "0.00", "50.00", "0.00", "-960.00"},
			{"funded minimum and extra", 1, true, false, 150, 0, 0, 1000, 100, 50, .12, nil, false, "860.00", "150.00", "10.00", "50.00", "0.00", "0.00", "-860.00"},
			{"mortgage then unsecured minimum before extras", 1, true, true, 0, 200, 2400, 1000, 100, 500, 0, nil, false, "900.00", "100.00", "0.00", "0.00", "0.00", "0.00", "187200.00"},
			{"arrears caught up with cash", 12, true, false, 0, 0, 0, 1200, 100, 25, 0, nil, true, "0.00", "1200.00", "0.00", "0.00", "0.00", "0.00", "0.00"},
			{"known zero working earnings", 4, false, false, 0, 0, 0, 100, 50, 200, 0, new(dollars(0)), false, "100.00", "0.00", "0.00", "0.00", "100.00", "0.00", "-100.00"},
			{"partial wages", 1, false, false, 0, 0, 0, 1000, 100, 100, 0, new(dollars(900)), false, "925.00", "75.00", "0.00", "0.00", "25.00", "0.00", "-925.00"},
			{"working extra from brokerage", 1, false, false, 0, 1000, 0, 250, 100, 25, 0, nil, false, "125.00", "125.00", "0.00", "25.00", "0.00", "0.00", "850.00"},
			{"only released minimum creates a deposit", 3, false, false, 0, 1000, 0, 250, 100, 25, 0, nil, false, "0.00", "0.00", "0.00", "0.00", "0.00", "0.00", "1050.00"},
		} {
			var req struct {
				Plan   planning.Plan `json:"plan"`
				Months int           `json:"months"`
			}
			if err := json.Unmarshal(sample, &req); err != nil {
				t.Fatal(err)
			}
			p := &req.Plan
			p.GuaranteedIncome = nil
			p.Stocks.InitialValue = dollars(tc.stocks)
			p.Cash.InitialValue = dollars(tc.cash)
			p.DesiredAnnualSpend = new(dollars(tc.spending))
			p.AnnualSalary = tc.salary
			if !tc.retired {
				p.RetirementAge = new(70.0)
			}
			if !tc.home {
				p.RealEstate = nil
			} else {
				p.RealEstate[0].Mortgage.ExtraMonthlyPayment = new(dollars(500))
			}
			p.Debts = []planning.Debt{{Name: "installment", Balance: dollars(tc.balance), Rate: tc.rate, MinPayment: dollars(tc.minimum), ExtraPayment: new(dollars(tc.extra))}}
			if tc.settleAtYear {
				p.LumpSumIncomes = []planning.LumpSumIncome{{Name: "cash gift", Year: 1, Amount: dollars(1200), StocksPercent: new(0.0)}}
			}
			if full {
				p.MortgagePrepay = &planning.MortgagePrepay{}
			}
			req.Months = tc.months
			body, err := json.Marshal(req)
			if err != nil {
				t.Fatal(err)
			}
			typed, err := planning.Forecast(t.Context(), *p, tc.months)
			if err != nil {
				t.Fatal(err)
			}
			report, err := command(t, cli.Config{}, db, string(body), "ops", "forecast")
			if err != nil {
				t.Fatal(err)
			}
			var rows []planning.MonthBalance
			if err = json.Unmarshal(report.Result, &rows); err != nil {
				t.Fatal(err)
			}
			r := rows[tc.months]
			g := r.DebtService
			actual := [7]string{g.Balance.String(), g.Paid.String(), g.Interest.String(), g.ExtraPaid.String(), g.Arrears.String(), r.Cash.String(), r.NetWorth.String()}
			expected := [7]string{tc.wantDebt, tc.wantPaid, tc.wantInterest, tc.wantExtra, tc.wantArrears, tc.wantCash, tc.wantWorth}
			if !r.Equal(typed[tc.months]) || actual != expected {
				t.Errorf("%s full=%v: got %v; want %v", tc.name, full, actual, expected)
			}
		}
	}
}

func TestDebtServiceAnnualReconcilesToTypedMonths(t *testing.T) {
	sample, err := os.ReadFile("../examples/advanced-plan.json")
	if err != nil {
		t.Fatal(err)
	}
	db := filepath.Join(t.TempDir(), "annual-debt.sqlite")
	for _, full := range []bool{false, true} {
		var req struct{ Plan planning.Plan }
		if err := json.Unmarshal(sample, &req); err != nil {
			t.Fatal(err)
		}
		p := req.Plan
		p.RealEstate = nil
		p.GuaranteedIncome = nil
		p.Stocks.InitialValue = planning.USD{}
		p.Cash.InitialValue = planning.USDFromCents(18523)
		p.DesiredAnnualSpend = new(planning.USD{})
		p.Debts = []planning.Debt{{Name: "loan", Balance: planning.USDFromCents(105037), Rate: .119, MinPayment: planning.USDFromCents(9377), ExtraPayment: new(planning.USDFromCents(737))}}
		if full {
			p.MortgagePrepay = &planning.MortgagePrepay{}
		}
		halfCent := p
		halfCent.Cash = &planning.Cash{}
		halfCent.Debts = []planning.Debt{{Name: "half cent", Balance: planning.USDFromCents(120), Rate: .15, MinPayment: planning.USDFromCents(1)}}
		tie, err := planning.Forecast(t.Context(), halfCent, 1)
		if err != nil || tie[1].DebtService.Interest.Cents() != 2 {
			t.Fatal("half-cent interest", full, tie, err)
		}
		months, err := planning.Forecast(t.Context(), p, 12)
		if err != nil {
			t.Fatal(err)
		}
		// Independent integer-cent ledger; APR 11.9% / 12 = 119/12000.
		opening, cash, paid, interest, extra, arrears := int64(105037), int64(18523), int64(0), int64(0), int64(0), int64(0)
		for _, m := range months[1:] {
			charged := (opening*119 + 6000) / 12000
			owed := opening + charged
			due := min(owed, 9377+arrears)
			minPaid := min(cash, due)
			cash -= minPaid
			optional := min(cash, 737, owed-minPaid)
			cash -= optional
			opening = owed - minPaid - optional
			arrears = due - minPaid
			paid += minPaid + optional
			interest += charged
			extra += optional
			s := m.DebtService
			if s.Balance.Cents() != opening || s.Arrears.Cents() != arrears || s.Interest.Cents() != charged || s.Paid.Cents() != minPaid+optional || s.ExtraPaid.Cents() != optional {
				t.Fatal(full, m.Month, s)
			}
		}
		body, err := json.Marshal(p)
		if err != nil {
			t.Fatal(err)
		}
		var annual struct {
			Data struct {
				Summary []struct {
					Numeric map[string]float64 `json:"_num"`
				}
			}
		}
		if err := json.Unmarshal(mustCommand(t, cli.Config{}, db, string(body), "invest", "forecast", "-"), &annual); err != nil {
			t.Fatal(err)
		}
		if len(annual.Data.Summary) != 2 {
			t.Fatal(annual)
		}
		n := annual.Data.Summary[1].Numeric
		for key, want := range map[string]int64{"installmentDebtBalance": opening, "installmentDebtArrears": arrears, "debtPayments": paid, "installmentDebtInterest": interest, "debtExtraPayments": extra} {
			if got := int64(math.Round(n[key] * 100)); got != want {
				t.Fatalf("full=%v %s got %d want %d", full, key, got, want)
			}
		}
	}
}

func TestLoanArrearsAcrossPublicReports(t *testing.T) {
	folder := t.TempDir()
	db := filepath.Join(folder, "arrears.sqlite")
	usd := func(cents int64) planning.USD { return planning.USDFromCents(cents) }
	for _, full := range []bool{false, true} {
		var p planning.Plan
		data, err := os.ReadFile("../examples/advanced-plan.json")
		if err != nil {
			t.Fatal(err)
		}
		var sample struct{ Plan planning.Plan }
		if err = json.Unmarshal(data, &sample); err != nil {
			t.Fatal(err)
		}
		p = sample.Plan
		p.Stocks.InitialValue = usd(0)
		p.Cash.InitialValue = usd(0)
		p.DesiredAnnualSpend = new(usd(120000))
		p.GuaranteedIncome.PensionMonthly = new(usd(10000))
		p.Debts[0].MinPayment = usd(5000)
		if full {
			p.MortgagePrepay = &planning.MortgagePrepay{}
		}
		// Finance a $1,200 purchase at zero interest with twelve $100 installments.
		if err = json.Unmarshal([]byte(`{"lifestyleGoals":[{"id":"car","name":"Car","type":"vehicle","totalCost":{"currency":"USD","amount":"1200.00"},"downPayment":{"currency":"USD","amount":"0.00"},"annualInsuranceMaintenance":{"currency":"USD","amount":"0.00"},"purchaseAge":65,"loanRate":0,"loanTermYears":1,"depreciationRate":0}]}`), &p.FamilyGoals); err != nil {
			t.Fatal(err)
		}
		// A $100 monthly pension funds all $100 of spending and the plan applies
		// it to the mortgage. Consumer and vehicle loans fall behind $150/month.
		cured := p
		cured.LumpSumIncomes = []planning.LumpSumIncome{{Name: "cash at year end", Year: 1, Amount: usd(180000), StocksPercent: new(0.0)}}
		type scenario struct {
			p             planning.Plan
			peak, closing int64
		}
		for i, c := range []scenario{{p, 180000, 180000}, {cured, 165000, 0}} {
			rows, err := planning.Forecast(t.Context(), c.p, 12)
			if err != nil {
				t.Fatal(err)
			}
			if len(rows[1].PurchaseLoans) != 1 || rows[1].PurchaseLoans[0].Arrears.Cents() != 10000 || rows[1].DebtService.Arrears.Cents() != 5000 || rows[1].MortgageArrears.Cents() != 0 {
				t.Fatal(full, rows[1])
			}
			summary, err := planning.SummarizeForecast(rows)
			if err != nil {
				t.Fatal(err)
			}
			raw, err := json.Marshal(c.p)
			if err != nil {
				t.Fatal(err)
			}
			sa := mustCommand(t, cli.Config{}, db, string(raw), "ops", "forecast-summary")
			var wire planning.ForecastSummary
			if err = json.Unmarshal(sa, &wire); err != nil {
				t.Fatal(err)
			}
			for _, s := range []planning.ForecastSummary{summary, wire} {
				a := s.LoanArrears
				if s.RetirementSpending.Required.Cents() != 120000 || s.RetirementSpending.Unmet.Cents() != 0 || s.FirstShortfallMonth != nil || a.FirstPastDueMonth == nil || *a.FirstPastDueMonth != 1 || a.Peak.Cents() != c.peak || a.Closing.Cents() != c.closing {
					t.Fatal(full, i, s)
				}
			}
			if err = os.WriteFile(filepath.Join(folder, fmt.Sprintf("case%d.json", i)), raw, 0600); err != nil {
				t.Fatal(err)
			}
		}
		payload, err := json.Marshal(map[string]any{"baseline": p, "alternative": cured})
		if err != nil {
			t.Fatal(err)
		}
		res := mustCommand(t, cli.Config{}, db, string(payload), "ops", "compare-plans")
		var output planning.DecisionComparison
		if err = json.Unmarshal(res, &output); err != nil {
			t.Fatal(err)
		}
		for i, r := range []planning.DecisionReport{output.Baseline, output.Alternative} {
			a := r.LoanArrears
			if r.FirstSpendingShortfall != nil || r.RetirementGoal == nil || r.RetirementGoal.FullyFundedMonths != 12 || a.FirstPastDueMonth == nil || *a.FirstPastDueMonth != 1 || a.Peak.Cents() != []int64{180000, 165000}[i] || a.Closing.Cents() != []int64{180000, 0}[i] {
				t.Fatal(full, i, r)
			}
		}
		// With no spending or cash to service the mortgage, the $100
		// installment joins the $50 consumer and $100 vehicle installments.
		zero := p
		zero.GuaranteedIncome = nil
		zero.DesiredAnnualSpend = new(usd(0))
		zeroRows, err := planning.Forecast(t.Context(), zero, 12)
		if err != nil {
			t.Fatal(err)
		}
		zeroSummary, err := planning.SummarizeForecast(zeroRows)
		if err != nil || zeroSummary.FirstShortfallMonth != nil || zeroSummary.LoanArrears.Closing.Cents() != 300000 || zeroRows[12].MortgageArrears.Cents() != 120000 {
			t.Fatal(full, zeroSummary, err)
		}
		clear := p
		clear.Cash = new(*p.Cash)
		clear.Cash.InitialValue = usd(180000)
		current, err := planning.ComparePlans(t.Context(), clear, zero)
		if err != nil || current.Baseline.LoanArrears.FirstPastDueMonth != nil || current.Baseline.LoanArrears.Peak.Cents() != 0 || current.Alternative.LoanArrears.Peak.Cents() != 300000 || current.Alternative.FirstSpendingShortfall != nil {
			t.Fatal(full, current, err)
		}
		var text bytes.Buffer
		err = (cli.Config{}).Run(t.Context(), []string{"--db", db, "invest", "compare", "-decision", "-text", filepath.Join(folder, "case0.json"), filepath.Join(folder, "case1.json")}, strings.NewReader(""), &text)
		if err != nil || !strings.Contains(text.String(), "Peak arrears $1800.00. Closing arrears $1800.00.") || !strings.Contains(text.String(), "Peak arrears $1650.00. Closing arrears $0.00.") {
			t.Fatal(err, text.String())
		}
	}
}
