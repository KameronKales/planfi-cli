package cli_test

import (
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/cli"
	"github.com/KameronKales/planfi-cli/planning"
)

func TestAdvancedPlanAcrossGoCLIAndSavedHousehold(t *testing.T) {
	requireSQLite(t)
	payload, err := os.ReadFile("../examples/advanced-plan.json")
	if err != nil {
		t.Fatal(err)
	}
	var request struct {
		Plan   planning.Plan
		Months int
	}
	if err := json.Unmarshal(payload, &request); err != nil {
		t.Fatal(err)
	}
	result, err := planning.Forecast(t.Context(), request.Plan, request.Months)
	if err != nil {
		t.Fatal(err)
	}
	// Opening: 10,000 stocks + 5,000 cash + 200,000 home - 12,000 mortgage - 1,200 loan.
	// Month 1: spend 1,000 including scheduled payments, receive 500.25 pension,
	// and retire 100 of principal on each loan.
	if result[0].NetWorth.String() != "201800.00" || result[1].NetWorth.String() != "201500.25" {
		t.Fatal(result[:2])
	}
	var rows []planning.MonthBalance
	cfg := cli.Config{}
	db := filepath.Join(t.TempDir(), "household.sqlite")
	if err := json.Unmarshal(mustCommand(t, cfg, db, string(payload), "ops", "forecast"), &rows); err != nil || !reflect.DeepEqual(rows, result) {
		t.Fatal(rows, err)
	}
	body, err := json.Marshal(map[string]any{"scenario": "advanced", "plan": request.Plan})
	if err != nil {
		t.Fatal(err)
	}
	mustCommand(t, cfg, db, string(body), "ops", "create-scenario")
	if err := json.Unmarshal(mustCommand(t, cfg, db, `{"scenario":"advanced","months":12}`, "ops", "saved-forecast"), &rows); err != nil || !reflect.DeepEqual(result, rows) {
		t.Fatal(rows, err)
	}
	// Paying off the mortgage leaves no debt and preserves cent precision.
	request.Plan.RealEstate[0].Mortgage.Principal = planning.USDFromCents(0)
	request.Plan.RealEstate[0].InitialValue = planning.USDFromCents(20000007)
	rows, err = planning.Forecast(t.Context(), request.Plan, 1)
	if err != nil || rows[0].NetWorth.String() != "213800.07" {
		t.Fatal(rows, err)
	}
	for _, item := range []struct{ old, new string }{
		{`"500.25"`, `"500.251"`}, {`"years": 10`, `"years": 0`},
		{`"pensionCola": 0`, `"pensionCola": null`}, {`"rate": 0`, `"rate": 0, "unknown": 3`},
		{`"200000.00"`, `"9007199254740992.01"`},
	} {
		r, err := command(t, cfg, db, strings.Replace(string(payload), item.old, item.new, 1), "ops", "forecast")
		if !errors.Is(err, planning.ErrInvalidInput) || r.Error == nil || r.Error.Code != "invalid_input" {
			t.Errorf("%q: %v %+v", item.new, err, r)
		}
	}
}

func TestStockReturnBoundsAcrossForecasts(t *testing.T) {
	sample, err := os.ReadFile("../examples/one-year-stock-loss.json")
	if err != nil {
		t.Fatal(err)
	}
	db := filepath.Join(t.TempDir(), "example.sqlite")
	cfg := cli.Config{}
	for _, tc := range []struct {
		rate    float64
		closing string
	}{
		{-1, "5000.00"}, {-.2, "25000.00"}, {0, "30000.00"}, {1, "55000.00"},
	} {
		var plan planning.Plan
		if err := json.Unmarshal(sample, &plan); err != nil {
			t.Fatal(err)
		}
		plan.Stocks.AnnualAppreciationRate = tc.rate
		for _, full := range []bool{false, true} {
			if full {
				plan.MortgagePrepay = &planning.MortgagePrepay{}
			}
			goRows, err := planning.Forecast(t.Context(), plan, 12)
			if err != nil {
				t.Fatal(tc.rate, full, err)
			}
			raw, err := json.Marshal(plan)
			if err != nil {
				t.Fatal(err)
			}
			var typed []planning.MonthBalance
			if err = json.Unmarshal(mustCommand(t, cfg, db, string(raw), "ops", "forecast"), &typed); err != nil {
				t.Fatal(err)
			}
			var detail struct {
				Data struct {
					Summary []struct {
						Numeric struct {
							Stocks float64 `json:"stockValue"`
						} `json:"_num"`
					}
				}
			}
			if err = json.Unmarshal(mustCommand(t, cfg, db, string(raw), "invest", "forecast", "-monthly", "-months", "12", "-"), &detail); err != nil {
				t.Fatal(err)
			}
			if len(typed) != 13 || len(detail.Data.Summary) != 13 || !reflect.DeepEqual(goRows, typed) || typed[12].NetWorth.String() != tc.closing {
				t.Fatal(tc.rate, full, typed)
			}
			for month, row := range typed {
				if math.Abs(detail.Data.Summary[month].Numeric.Stocks+5000-float64(row.NetWorth.Cents())/100) > .005001 {
					t.Fatal(tc.rate, full, month, row)
				}
			}
			if typed[12].PurchaseLoans == nil || typed[12].DebtBalance.Cents() != 0 {
				t.Fatal(typed[12])
			}
		}
	}
	for _, rate := range []string{"-1.01", "1.01"} {
		bad := strings.Replace(string(sample), "-0.2", rate, 1)
		var messages []string
		for _, cmd := range [][]string{{"ops", "forecast"}, {"invest", "forecast", "-monthly", "-"}} {
			res, err := command(t, cfg, db, bad, cmd...)
			if !errors.Is(err, planning.ErrInvalidInput) || res.Error == nil || res.Error.Code != "invalid_input" || !strings.Contains(res.Error.Message, "stocks.annualAppreciationRate") || !strings.Contains(res.Error.Message, "-0.20") {
				t.Fatal(cmd, rate, res, err)
			}
			messages = append(messages, res.Error.Message)
		}
		if messages[0] != messages[1] {
			t.Fatal(messages)
		}
	}
}

func TestCarLoanAlongsideOtherDebts(t *testing.T) {
	car, err := os.ReadFile("../examples/financial-cases/retire-and-buy.json")
	if err != nil {
		t.Fatal(err)
	}
	var plan planning.Plan
	if err = json.Unmarshal(car, &plan); err != nil {
		t.Fatal(err)
	}
	advanced, err := os.ReadFile("../examples/advanced-plan.json")
	if err != nil {
		t.Fatal(err)
	}
	var home struct{ Plan planning.Plan }
	if err = json.Unmarshal(advanced, &home); err != nil {
		t.Fatal(err)
	}
	plan.RealEstate = home.Plan.RealEstate
	plan.Debts = home.Plan.Debts
	// Let the installment loan stay outstanding, alongside the car and mortgage.
	plan.Debts[0].Balance = planning.USDFromCents(300000)
	for _, full := range []bool{false, true} {
		if full {
			plan.MortgagePrepay = &planning.MortgagePrepay{}
		}
		rows, err := planning.Forecast(t.Context(), plan, 13)
		if err != nil {
			t.Fatal(err)
		}
		for _, tc := range []struct {
			m          int
			total, car string
		}{{0, "15000.00", ""}, {12, "20600.00", "8000.00"}, {13, "20266.67", "7866.67"}} {
			row := rows[tc.m]
			if row.DebtBalance.String() != tc.total {
				t.Fatal(full, tc, row)
			}
			if tc.car == "" {
				if row.PurchaseLoans == nil || len(row.PurchaseLoans) != 0 {
					t.Fatal(row)
				}
			} else if len(row.PurchaseLoans) != 1 || row.PurchaseLoans[0].GoalID != "car" || row.PurchaseLoans[0].Balance.String() != tc.car {
				t.Fatal(row)
			}
		}
	}
}
