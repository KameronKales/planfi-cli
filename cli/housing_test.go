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

func TestHousingFundingAcrossInterfaces(t *testing.T) {
	sample, err := os.ReadFile("../examples/advanced-plan.json")
	if err != nil {
		t.Fatal(err)
	}
	db := filepath.Join(t.TempDir(), "housing.sqlite")
	for _, full := range []bool{false, true} {
		for _, tc := range []struct {
			name                                string
			opening, spend, principal           int64 // whole USD
			rate                                float64
			future                              bool
			months                              int
			cash, debt, arrears, worth, failure string
		}{
			{"missed installments", 0, 1200, 12000, 0, false, 12, "0.00", "12000.00", "1200.00", "188000.00", ""},
			{"funded installments", 1200, 1200, 12000, 0, false, 12, "0.00", "10800.00", "0.00", "189200.00", ""},
			{"part payment", 50, 1200, 12000, 0, false, 1, "0.00", "11950.00", "50.00", "188050.00", ""},
			{"interest on unpaid principal", 0, 1200, 12000, .12, false, 2, "0.00", "12240.00", "344.33", "187760.00", ""},
			{"before closing", 100000, 0, 150000, 0, true, 11, "100000.00", "0.00", "0.00", "100000.00", ""},
			{"at closing", 100000, 0, 150000, 0, true, 12, "50000.00", "150000.00", "0.00", "100000.00", ""},
			{"fully financed", 0, 0, 200000, 0, true, 12, "0.00", "200000.00", "0.00", "0.00", ""},
			{"cash purchase", 200000, 0, 0, 0, true, 12, "0.00", "0.00", "0.00", "200000.00", ""},
			{"missing equity", 0, 0, 150000, 0, true, 12, "", "", "", "", "month 12: purchase requires 50000.00 USD of cash equity; 0.00 USD available"},
		} {
			var req struct {
				Plan   planning.Plan `json:"plan"`
				Months int           `json:"months"`
			}
			if err := json.Unmarshal(sample, &req); err != nil {
				t.Fatal(err)
			}
			p := &req.Plan
			p.Debts = nil
			p.GuaranteedIncome = nil
			p.Stocks.InitialValue = planning.USD{}
			p.Cash.InitialValue = planning.USDFromCents(tc.opening * 100)
			*p.DesiredAnnualSpend = planning.USDFromCents(tc.spend * 100)
			if full {
				p.MortgagePrepay = &planning.MortgagePrepay{}
			}
			prop := &p.RealEstate[0]
			prop.Mortgage.Principal = planning.USDFromCents(tc.principal * 100)
			prop.Mortgage.AnnualInterestRate = tc.rate
			if tc.future {
				y := 1.0
				prop.PurchaseYearsFromNow = &y
			}
			req.Months = tc.months
			raw, err := json.Marshal(req)
			if err != nil {
				t.Fatal(err)
			}
			goRows, goErr := planning.Forecast(t.Context(), *p, tc.months)
			cliResult, cliErr := command(t, cli.Config{}, db, string(raw), "ops", "forecast")
			if tc.failure != "" {
				for _, err := range []error{goErr, cliErr} {
					if !errors.Is(err, planning.ErrInvalidInput) || !strings.Contains(err.Error(), tc.failure) {
						t.Fatalf("%s full=%v: %v", tc.name, full, err)
					}
				}
				continue
			}
			if goErr != nil || cliErr != nil {
				t.Fatal(tc.name, full, goErr, cliErr)
			}
			var cliRows []planning.MonthBalance
			if err = json.Unmarshal(cliResult.Result, &cliRows); err != nil {
				t.Fatal(err)
			}
			for _, rows := range [][]planning.MonthBalance{goRows, cliRows} {
				r := rows[tc.months]
				if r.Cash.String() != tc.cash || r.DebtBalance.String() != tc.debt || r.MortgageArrears.String() != tc.arrears || r.NetWorth.String() != tc.worth {
					t.Errorf("%s full=%v month %d cash %s debt %s arrears %s worth %s", tc.name, full, tc.months, r.Cash, r.DebtBalance, r.MortgageArrears, r.NetWorth)
				}
			}
		}
	}
}

func TestMortgageFundingSources(t *testing.T) {
	sample, err := os.ReadFile("../examples/advanced-plan.json")
	if err != nil {
		t.Fatal(err)
	}
	db := filepath.Join(t.TempDir(), "housing.sqlite")
	money := func(dollars int64) *planning.USD { return new(planning.USDFromCents(100 * dollars)) }
	for _, full := range []bool{false, true} {
		for _, tc := range []struct {
			name                   string
			working                bool
			wages                  *planning.USD
			cash, principal, extra int64
			years                  float64
			loans, months          int
			debt, arrears, worth   string
		}{
			{"skip optional amount", false, nil, 100, 12000, 500, 10, 1, 1, "11900.00", "0.00", "188100.00"},
			{"only installments become overdue", false, nil, 0, 12000, 500, 10, 1, 2, "12000.00", "200.00", "188000.00"},
			{"two required installments before extra", false, nil, 200, 12000, 500, 10, 2, 1, "23800.00", "0.00", "376200.00"},
			{"missing earnings assume net savings", true, nil, 0, 12000, 0, 10, 1, 12, "10800.00", "0.00", "189200.00"},
			{"entered zero earnings", true, money(0), 0, 12000, 0, 10, 1, 12, "12000.00", "1200.00", "188000.00"},
			{"limited earnings cover half", true, money(600), 0, 12000, 0, 10, 1, 12, "11400.00", "600.00", "188600.00"},
			{"income cap across mortgages", true, money(1200), 0, 12000, 0, 10, 2, 1, "23900.00", "100.00", "376100.00"},
			{"zero earnings after nominal early payoff", true, money(0), 0, 12000, 12000, 10, 1, 12, "12000.00", "1200.00", "188000.00"},
			{"released wages capped after payoff", true, money(1200), 0, 100, 99, 1, 1, 2, "0.00", "0.00", "200100.00"},
			{"fractional contractual term", false, nil, 0, 1212, 0, 1.01, 1, 1, "1212.00", "100.00", "198788.00"},
		} {
			var req struct {
				Plan   planning.Plan `json:"plan"`
				Months int           `json:"months"`
			}
			if err := json.Unmarshal(sample, &req); err != nil {
				t.Fatal(err)
			}
			p := &req.Plan
			p.Debts = nil
			p.GuaranteedIncome = nil
			p.Stocks.InitialValue = planning.USD{}
			p.Cash.InitialValue = *money(tc.cash)
			p.DesiredAnnualSpend = money(1200)
			p.AnnualSalary = tc.wages
			if tc.working {
				p.RetirementAge = new(70.0)
			}
			if full {
				p.MortgagePrepay = &planning.MortgagePrepay{}
			}
			loan := &p.RealEstate[0].Mortgage
			loan.Principal = *money(tc.principal)
			loan.Years = tc.years
			loan.ExtraMonthlyPayment = money(tc.extra)
			if tc.loans == 2 {
				p.RealEstate = append(p.RealEstate, p.RealEstate[0])
			}
			req.Months = tc.months
			raw, err := json.Marshal(req)
			if err != nil {
				t.Fatal(err)
			}
			res, err := command(t, cli.Config{}, db, string(raw), "ops", "forecast")
			if err != nil {
				t.Fatal(tc.name, full, err)
			}
			var rows []planning.MonthBalance
			if err := json.Unmarshal(res.Result, &rows); err != nil {
				t.Fatal(err)
			}
			if tc.name == "entered zero earnings" || tc.name == "missing earnings assume net savings" {
				// The comprehensive calculator also projects its embedded plan through
				// the full engine after applying the calculator's own input defaults.
				body, err := json.Marshal(map[string]any{"model": p})
				if err != nil {
					t.Fatal(err)
				}
				report, err := command(t, cli.Config{}, db, string(body), "invest", "calculate", "comprehensive-plan", "-")
				if err != nil {
					t.Fatal(err)
				}
				var summary struct {
					Retirement struct{ FinalNetWorth float64 }
				}
				if err := json.Unmarshal(report.Result, &summary); err != nil {
					t.Fatal(err)
				}
				if summary.Retirement.FinalNetWorth != float64(rows[len(rows)-1].NetWorth.Cents())/100 {
					t.Fatalf("calculator %s: net worth %v, expected %s", tc.name, summary.Retirement.FinalNetWorth, rows[len(rows)-1].NetWorth)
				}
			}
			last := rows[len(rows)-1]
			if last.DebtBalance.String() != tc.debt || last.MortgageArrears.String() != tc.arrears || last.NetWorth.String() != tc.worth {
				t.Errorf("%s full=%v: debt %s arrears %s worth %s", tc.name, full, last.DebtBalance, last.MortgageArrears, last.NetWorth)
			}
		}
	}
}
