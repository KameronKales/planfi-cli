package engine

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"github.com/KameronKales/planfi-cli/internal/planwire"
	"math"
	"math/rand"
	"os"
	"strconv"
	"testing"

	"github.com/KameronKales/planfi-cli/internal/validation"
)

// Compare the optimized execution path to the complete generated projection.
// Canonical encoding accounts for Go structs and maps representing the same JSON.
func compareForecastPaths(t *testing.T, raw json.RawMessage, monthly bool, months int, history History) {
	t.Helper()
	normalized, err := validation.Parse("NetWorthInputSchema", raw)
	if err != nil {
		t.Fatal(err)
	}
	input := forecastObject(normalized.(map[string]any))
	fast, err := Project(planwire.Projection{Numeric: raw, Reported: raw}, monthly, months, true, history)
	if err != nil {
		t.Fatal(err)
	}
	full, err := generatedForecast(input, raw, monthly, months, true, history)
	if err != nil {
		t.Fatal(err)
	}
	canonical := func(v any) []byte {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		var obj any
		if err = json.Unmarshal(b, &obj); err != nil {
			t.Fatal(err)
		}
		b, err = json.Marshal(obj)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	got, want := canonical(fast), canonical(full)
	if !bytes.Equal(got, want) {
		i := 0
		for i < min(len(got), len(want)) && got[i] == want[i] {
			i++
		}
		start := max(0, i-65)
		t.Fatalf("first difference at JSON byte %d\ntyped     %s\ngenerated %s", i, got[start:min(i+105, len(got))], want[start:min(i+105, len(want))])
	}
}

func TestForecastBacktestPaths(t *testing.T) {
	file, err := os.Open("testdata/forecast-history.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	// Dates are present for the full test horizon, with enough windows to exercise
	// maximum safe spending, repeated row cache keys and fractional horizons.
	h := History{}
	for i := range 360 {
		h.MonthlyReturns = append(h.MonthlyReturns, float64(i%13-5)/200)
		h.BondReturns = append(h.BondReturns, float64(i%7-2)/300)
		if i%12 == 0 {
			h.YearlyDates = append(h.YearlyDates, fmt.Sprintf("%04d-01", 1990+i/12))
		}
	}
	lines := bufio.NewScanner(file)
	for n := 0; lines.Scan(); n++ {
		var r struct {
			Input   json.RawMessage
			Monthly bool
			Months  int
		}
		if err = json.Unmarshal(lines.Bytes(), &r); err != nil {
			t.Fatal(err)
		}
		t.Run(strconv.Itoa(n), func(t *testing.T) { compareForecastPaths(t, r.Input, r.Monthly, r.Months, h) })
	}
	if err = lines.Err(); err != nil {
		t.Fatal(err)
	}
}

// Vary non-round balances, earnings, phase changes and cash/debt timing together.
// The small horizons keep this practical for a normal package test run.
func TestForecastHouseholdPaths(t *testing.T) {
	rng := rand.New(rand.NewSource(79431))
	for trial := range 20 {
		age := float64(35 + trial%5)
		account := func() forecastObject {
			return forecastObject{"initialValue": rng.Float64() * 80000, "monthlyContribution": rng.Float64() * 750, "annualAppreciationRate": rng.Float64() * .09}
		}
		stocks, cash := account(), account()
		stocks["contributionSchedule"] = []any{forecastObject{"startAge": age + 1, "amount": rng.Float64() * 11500}}
		stocks["individualHoldings"] = []any{forecastObject{"ticker": "SYN", "shares": 32.5}}
		earnings := func(name string, retire float64) forecastObject {
			return forecastObject{"id": name, "name": name, "age": age, "retirementAge": retire, "annualSalary": rng.Float64() * 130000, "annualSalaryGrowthRate": .033, "workStatus": "full_time", "taxAdvantagedAccounts": forecastObject{"has401k": true, "employee401kContribution": rng.Float64() * 15000, "employerMatchFormula": "100_3_50_5", "employerMatch401k": 0, "hasIRA": true, "iraType": "both", "iraContribution": rng.Float64() * 4500}}
		}
		input := forecastObject{
			"age": age, "retirementAge": age + 3, "years": 4, "lifeExpectancy": 92, "desiredAnnualSpend": 53000 + float64(trial), "safeWithdrawalRate": .04, "stocks": stocks, "cash": cash,
			"earners":            []any{earnings("One", age+3), earnings("Two", age+1)},
			"spendingAllocation": forecastObject{"method": "proportional"},
			"lifeEvents":         []any{forecastObject{"id": "career", "name": "Reduced hours", "type": "part_time", "earnerIndex": 0, "year": 1, "parameters": forecastObject{"partTimePercent": 83}}},
			"lumpSumIncomes":     []any{forecastObject{"year": 1, "amount": rng.Float64() * 500, "stocksPercent": 30.5, "type": "bonus", "name": "Bonus"}},
			"debts":              []any{forecastObject{"name": "Loan", "balance": rng.Float64() * 5000, "rate": .06, "minPayment": 225, "extraPayment": 40.27, "assetValue": 4500}},
		}
		raw, err := json.Marshal(input)
		if err != nil {
			t.Fatal(err)
		}
		t.Run(strconv.Itoa(trial), func(t *testing.T) {
			compareForecastPaths(t, raw, trial%2 == 1, 48, History{Prices: map[string]float64{"SYN": 3.17}})
		})
	}
}

// Independently check posting dates and period totals on both calculation paths.
// Matching a second implementation alone cannot detect a shared arithmetic bug.
func TestCashFlowsAtReportingBoundaries(t *testing.T) {
	raw := json.RawMessage(`{"age":40,"years":2,"hasInheritance":true,"inheritanceAmount":100000,"inheritanceYear":1,"stocks":{"initialValue":0,"monthlyContribution":0,"annualAppreciationRate":0.1},"cash":{"initialValue":0,"monthlyContribution":100,"annualAppreciationRate":0},"extension":{"identifier":9007199254740993}}`)
	normalized, err := validation.Parse("NetWorthInputSchema", raw)
	if err != nil {
		t.Fatal(err)
	}
	calculators := map[string]func(bool, int) (any, error){
		"typed": func(monthly bool, months int) (any, error) {
			return Project(planwire.Projection{Numeric: raw, Reported: raw}, monthly, months, false, History{})
		},
		"specialist": func(monthly bool, months int) (any, error) {
			return generatedForecast(forecastObject(normalized.(map[string]any)), raw, monthly, months, false, History{})
		},
	}
	for name, calculate := range calculators {
		t.Run(name, func(t *testing.T) {
			type row struct {
				Year      int
				FmtChange string             `json:"netWorthChange"`
				Numeric   map[string]float64 `json:"_num"`
			}
			read := func(monthly bool) []row {
				t.Helper()
				result, err := calculate(monthly, 24)
				if err != nil {
					t.Fatal(err)
				}
				encoded, err := json.Marshal(result)
				if err != nil {
					t.Fatal(err)
				}
				var report struct {
					Data struct {
						Summary []row
						Input   json.RawMessage
						Monthly bool
					}
				}
				if err = json.Unmarshal(encoded, &report); err != nil {
					t.Fatal(err)
				}
				if !bytes.Equal(report.Data.Input, raw) || report.Data.Monthly != monthly {
					t.Fatal("wrong input echo or granularity", string(report.Data.Input))
				}
				return report.Data.Summary
			}
			annual, monthly := read(false), read(true)
			if len(annual) != 3 || len(monthly) != 25 {
				t.Fatal(len(annual), len(monthly))
			}
			if got := annual[0].Numeric["financialIndependenceTarget"]; got != 1250000 {
				t.Fatalf("default spending/withdrawal target %v", got)
			}
			if got := annual[0].Numeric["totalMonthlyContributions"]; got != 100 {
				t.Fatalf("monthly cash contribution missing: %v", got)
			}
			if got := monthly[11].Numeric["stockValue"]; got != 0 {
				t.Fatal("early inheritance", got)
			}
			if got := monthly[12].Numeric["stockValue"]; got != 100000 {
				t.Fatal("incorrect inheritance on receipt", got)
			}
			for i := 1; i < len(annual); i++ {
				expected := monthly[i*12].Numeric["totalNetWorth"]
				if annual[i].Year != i || annual[i].Numeric["totalNetWorth"] != expected {
					t.Fatal("annual closing balance", i, expected, annual[i])
				}
				change := expected - annual[i-1].Numeric["totalNetWorth"]
				if annual[i].Numeric["netWorthChange"] != change || annual[i].FmtChange != forecastMoney(change) {
					t.Fatal("yearly change", i, annual[i])
				}
				var growth float64
				for _, m := range monthly[(i-1)*12+1 : i*12+1] {
					growth += m.Numeric["investmentGrowth"]
				}
				if annual[i].Numeric["investmentGrowth"] != growth {
					t.Fatal("yearly growth", i, annual[i])
				}
			}
		})
	}
}

func TestGoalAndRetirementPostingDates(t *testing.T) {
	raw := json.RawMessage(`{"age":40,"retirementAge":41,"years":2,"desiredAnnualSpend":1200,"stocks":{"initialValue":100000,"monthlyContribution":0,"annualAppreciationRate":0.1},"familyGoals":{"lifestyleGoals":[{"id":"repair","type":"renovation","totalCost":10000,"purchaseAge":41}]}}`)
	normalized, err := validation.Parse("NetWorthInputSchema", raw)
	if err != nil {
		t.Fatal(err)
	}
	for _, monthly := range []bool{false, true} {
		typed, err := Project(planwire.Projection{Numeric: raw, Reported: raw}, monthly, 24, false, History{})
		if err != nil {
			t.Fatal(err)
		}
		full, err := generatedForecast(forecastObject(normalized.(map[string]any)), raw, monthly, 24, false, History{})
		if err != nil {
			t.Fatal(err)
		}
		for _, result := range []any{typed, full} {
			encoded, err := json.Marshal(result)
			if err != nil {
				t.Fatal(err)
			}
			var r struct {
				Data struct {
					Summary []struct {
						Num struct{ StockValue float64 } `json:"_num"`
					}
				}
			}
			if err = json.Unmarshal(encoded, &r); err != nil {
				t.Fatal(err)
			}
			periods := 1
			if monthly {
				periods = 12
			}
			balance := r.Data.Summary[periods].Num.StockValue
			// First year's return is earned before the $10,000 renovation posts.
			if math.Abs(balance-100000) > .00001 {
				t.Fatalf("first year %f", balance)
			}
			factor := math.Pow(1.1, 1.0/12)
			// The second year has twelve $100 withdrawals after monthly growth.
			expected := 100000.*1.1 - 100*(1.1-1)/(factor-1)
			if end := r.Data.Summary[2*periods].Num.StockValue; math.Abs(end-expected) > .00001 {
				t.Fatalf("second year %f; want %f", end, expected)
			}
		}
	}
}

func TestDatedBudgetExpensesOnBothProjectionPaths(t *testing.T) {
	raw := json.RawMessage(`{"age":65,"retirementAge":65,"years":2,"desiredAnnualSpend":120,"safeWithdrawalRate":0.04,"stocks":{"initialValue":0,"monthlyContribution":0,"annualAppreciationRate":0},"cash":{"initialValue":12000,"monthlyContribution":0,"annualAppreciationRate":0},"budgetExpenseSchedule":{"firstMonth":"2026-02","bills":[{"entryId":"dues","name":"Building dues","revision":"r1","fromDate":"2026-02-01","throughDate":"2026-04-30","occurrences":[{"date":"2026-02-01","amount":100.37},{"date":"2026-04-01","amount":0}]}]}}`)
	compareForecastPaths(t, raw, true, 4, History{})
	compareForecastPaths(t, raw, false, 0, History{})
}
