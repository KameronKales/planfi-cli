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
