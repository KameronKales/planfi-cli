package main

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/KameronKales/planfi-cli/planning"
)

type legacyBacktestReport struct {
	RequestedMonths           int      `json:"requestedMonths"`
	TotalScenarios            int      `json:"totalScenarios"`
	SuccessfulScenarios       int      `json:"successfulScenarios"`
	FailureRate               float64  `json:"failureRate"`
	AverageYearsLasted        float64  `json:"averageYearsLasted"`
	MedianYearsLasted         float64  `json:"medianYearsLasted"`
	WorstCaseYears            float64  `json:"worstCaseYears"`
	BestCaseYears             float64  `json:"bestCaseYears"`
	WorstMarketDrawdown       float64  `json:"worstMarketDrawdown"`
	MaximumSafeAnnualSpending *float64 `json:"maximumSafeAnnualSpending"`
	HardestWindow             struct {
		StartMonth               string   `json:"startMonth"`
		EndMonth                 string   `json:"endMonth"`
		FirstUnfundedMonth       string   `json:"firstUnfundedMonth"`
		MonthsFunded             int      `json:"monthsFunded"`
		YearsLasted              float64  `json:"yearsLasted"`
		Success                  bool     `json:"success"`
		MaxMarketDrawdown        float64  `json:"maxMarketDrawdown"`
		FirstWithdrawalShortfall float64  `json:"firstWithdrawalShortfall"`
		UnfundedSpending         float64  `json:"unfundedSpending"`
		EndingReserve            float64  `json:"endingReserve"`
		FinalBalance             *float64 `json:"finalBalance"`
	} `json:"hardestWindow"`
}

func assertBacktestParity(t *testing.T, got planning.BacktestSummary, legacy legacyBacktestReport) {
	t.Helper()
	cents := func(v float64) int64 { return int64(math.Round(v * 100)) }
	if got.RequestedMonths != legacy.RequestedMonths ||
		got.TotalScenarios != legacy.TotalScenarios ||
		got.SuccessfulScenarios != legacy.SuccessfulScenarios ||
		got.FailureRate != legacy.FailureRate ||
		got.AverageYearsLasted != legacy.AverageYearsLasted ||
		got.MedianYearsLasted != legacy.MedianYearsLasted ||
		got.WorstCaseYears != legacy.WorstCaseYears ||
		got.BestCaseYears != legacy.BestCaseYears ||
		got.WorstMarketDrawdown != legacy.WorstMarketDrawdown {
		t.Fatalf("summary mismatch:\n ops:    %+v\n legacy: %+v", got, legacy)
	}
	gw, lw := got.HardestWindow, legacy.HardestWindow
	if gw.StartMonth != lw.StartMonth ||
		gw.EndMonth != lw.EndMonth ||
		gw.FirstUnfundedMonth != lw.FirstUnfundedMonth ||
		gw.MonthsFunded != lw.MonthsFunded ||
		gw.YearsLasted != lw.YearsLasted ||
		gw.Success != lw.Success ||
		gw.MaxMarketDrawdown != lw.MaxMarketDrawdown ||
		gw.FirstWithdrawalShortfall.Cents() != cents(lw.FirstWithdrawalShortfall) ||
		gw.UnfundedSpending.Cents() != cents(lw.UnfundedSpending) ||
		gw.EndingReserve.Cents() != cents(lw.EndingReserve) {
		t.Fatalf("hardestWindow mismatch:\n ops:    %+v\n legacy: %+v", gw, lw)
	}
	if lw.FinalBalance != nil {
		fb, ok := gw.FinalBalance.Value()
		if !ok || fb.Cents() != cents(*lw.FinalBalance) {
			t.Fatalf("finalBalance mismatch: ops=%+v legacy=%v", gw.FinalBalance, *lw.FinalBalance)
		}
	}
}

func runOpsBacktest(t *testing.T, c cliTest, req string) planning.BacktestSummary {
	t.Helper()
	var summary planning.BacktestSummary
	if err := json.Unmarshal(operationResult(t, c, req, "ops", "backtest"), &summary); err != nil {
		t.Fatalf("unmarshal ops backtest result: %v", err)
	}
	return summary
}

func runLegacyBacktest(t *testing.T, c cliTest, req string, marketFile string) legacyBacktestReport {
	t.Helper()
	args := []string{"invest", "backtest"}
	if marketFile != "" {
		args = append(args, "-market", marketFile)
	}
	args = append(args, "-")
	var report legacyBacktestReport
	if err := json.Unmarshal(operationResult(t, c, req, args...), &report); err != nil {
		t.Fatalf("unmarshal invest backtest result: %v", err)
	}
	return report
}

func TestBacktestOpsBundledAndCustomHistory(t *testing.T) {
	c := isolatedCLI(t)

	// 1. Bundled Shiller history parity ($1,000,000.00 balance, $40,000.00/yr, age 65->90).
	bundledOps := runOpsBacktest(t, c, `{"retirementBalance":{"currency":"USD","amount":"1000000.00"},"annualSpending":{"currency":"USD","amount":"40000.00"},"currentAge":65,"lifeExpectancy":90}`)
	bundledLegacy := runLegacyBacktest(t, c, `{"retirementBalance":1000000,"annualSpending":40000,"currentAge":65,"lifeExpectancy":90}`, "")
	assertBacktestParity(t, bundledOps, bundledLegacy)
	if bundledOps.RequestedMonths != 300 || bundledOps.TotalScenarios != 1570 || bundledOps.SuccessfulScenarios != 1559 {
		t.Fatalf("unexpected bundled Shiller counts: %+v", bundledOps)
	}
	if bundledOps.HardestWindow.StartMonth != "1929-09" || bundledOps.HardestWindow.EndMonth != "1954-08" ||
		bundledOps.HardestWindow.FirstUnfundedMonth != "1946-05" || bundledOps.HardestWindow.MonthsFunded != 200 ||
		bundledOps.HardestWindow.FirstWithdrawalShortfall.String() != "1945.94" ||
		bundledOps.HardestWindow.UnfundedSpending.String() != "331945.94" {
		t.Fatalf("unexpected bundled hardest window: %+v", bundledOps.HardestWindow)
	}

	// 2. Custom flat 12-month history: exact exhaustion ($1,200.00) vs $0.01 shortfall ($1,199.99) vs $0/$0.
	flatMarket := c.write("flat.json", `{"monthlyReturns":[0,0,0,0,0,0,0,0,0,0,0,0],"yearlyDates":["2000-09"]}`)
	flatHistory := `{"source":"synthetic-flat","firstMonth":"2000-09","equityReturns":[0,0,0,0,0,0,0,0,0,0,0,0]}`
	for _, tc := range []struct {
		name      string
		balance   string
		spend     string
		legacyBal float64
		legacySp  float64
		wantOK    bool
		wantMon   int
		wantMiss  string
		wantShort string
		wantUnf   string
	}{
		{"exact_exhaustion", "1200.00", "1200.00", 1200, 1200, true, 12, "", "0.00", "0.00"},
		{"one_cent_shortfall", "1199.99", "1200.00", 1199.99, 1200, false, 11, "2001-08", "0.01", "0.01"},
		{"zero_balance_zero_spend", "0.00", "0.00", 0, 0, true, 12, "", "0.00", "0.00"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			opsReq := fmt.Sprintf(`{"retirementBalance":{"currency":"USD","amount":%q},"annualSpending":{"currency":"USD","amount":%q},"currentAge":65,"lifeExpectancy":66,"history":%s}`, tc.balance, tc.spend, flatHistory)
			got := runOpsBacktest(t, c, opsReq)
			legacyReq := fmt.Sprintf(`{"retirementBalance":%v,"annualSpending":%v,"currentAge":65,"lifeExpectancy":66}`, tc.legacyBal, tc.legacySp)
			legacy := runLegacyBacktest(t, c, legacyReq, flatMarket)
			assertBacktestParity(t, got, legacy)
			hw := got.HardestWindow
			if hw.Success != tc.wantOK || hw.MonthsFunded != tc.wantMon || hw.FirstUnfundedMonth != tc.wantMiss ||
				hw.FirstWithdrawalShortfall.String() != tc.wantShort || hw.UnfundedSpending.String() != tc.wantUnf ||
				hw.EndingReserve.String() != "0.00" {
				t.Fatalf("%s: unexpected hardestWindow %+v", tc.name, hw)
			}
		})
	}

	// 3. Multi-window sequence-of-returns crash: 12 zeros followed by -50%, 0, 0 (4 rolling 12-month windows).
	// Window 1 (2020-01..2020-12): 12 funded. Window 4 (2020-04..2021-03): crash in month 10 ($300->150->50), fails month 11 ($50 short, $150 unfunded).
	crashMarket := c.write("crash.json", `{"monthlyReturns":[0,0,0,0,0,0,0,0,0,0,0,0,-0.5,0,0],"yearlyDates":["2020-01","2021-01"]}`)
	crashOps := runOpsBacktest(t, c, `{"retirementBalance":{"currency":"USD","amount":"1200.00"},"annualSpending":{"currency":"USD","amount":"1200.00"},"currentAge":65,"lifeExpectancy":66,"history":{"source":"synthetic-crash","firstMonth":"2020-01","equityReturns":[0,0,0,0,0,0,0,0,0,0,0,0,-0.5,0,0]}}`)
	crashLegacy := runLegacyBacktest(t, c, `{"retirementBalance":1200,"annualSpending":1200,"currentAge":65,"lifeExpectancy":66}`, crashMarket)
	assertBacktestParity(t, crashOps, crashLegacy)
	if crashOps.TotalScenarios != 4 || crashOps.SuccessfulScenarios != 1 || crashOps.FailureRate != 75 ||
		crashOps.WorstMarketDrawdown != 0.5 ||
		crashOps.HardestWindow.StartMonth != "2020-04" || crashOps.HardestWindow.EndMonth != "2021-03" ||
		crashOps.HardestWindow.FirstUnfundedMonth != "2021-02" || crashOps.HardestWindow.MonthsFunded != 10 ||
		crashOps.HardestWindow.FirstWithdrawalShortfall.String() != "50.00" ||
		crashOps.HardestWindow.UnfundedSpending.String() != "150.00" {
		t.Fatalf("unexpected crash backtest summary: %+v", crashOps)
	}
}

func TestBacktestOpsBondsFeesAndSWR(t *testing.T) {
	c := isolatedCLI(t)

	// 1. Annual fee: $10,000.00 flat 12-month history with 1% annual fee and $0 spending -> exact $9,900.00.
	flatMarket := c.write("flat.json", `{"monthlyReturns":[0,0,0,0,0,0,0,0,0,0,0,0],"yearlyDates":["2000-09"]}`)
	feeOps := runOpsBacktest(t, c, `{"retirementBalance":{"currency":"USD","amount":"10000.00"},"annualSpending":{"currency":"USD","amount":"0.00"},"currentAge":65,"lifeExpectancy":66,"annualFee":0.01,"history":{"source":"synthetic-flat","firstMonth":"2000-09","equityReturns":[0,0,0,0,0,0,0,0,0,0,0,0]}}`)
	feeLegacy := runLegacyBacktest(t, c, `{"retirementBalance":10000,"annualSpending":0,"currentAge":65,"lifeExpectancy":66,"options":{"annualFee":0.01}}`, flatMarket)
	assertBacktestParity(t, feeOps, feeLegacy)
	if feeOps.HardestWindow.EndingReserve.String() != "9900.00" {
		t.Fatalf("expected $9,900.00 after 1%% annual fee, got %s", feeOps.HardestWindow.EndingReserve)
	}

	// 2. Bonds + cash allocation: 60/40 equity/bond with month-1 +10% bond return, 25% cash at 0% -> 1 + 0.75*(0.4*0.10) = 1.03 -> $1,030.00.
	bondMarket := c.write("bond.json", `{"monthlyReturns":[0,0,0,0,0,0,0,0,0,0,0,0],"bondMonthlyReturns":[0.1,0,0,0,0,0,0,0,0,0,0,0],"yearlyDates":["2000-09"]}`)
	bondOps := runOpsBacktest(t, c, `{"retirementBalance":{"currency":"USD","amount":"1000.00"},"annualSpending":{"currency":"USD","amount":"0.00"},"currentAge":65,"lifeExpectancy":66,"equityAllocation":0.6,"cashFraction":0.25,"history":{"source":"synthetic-bond","firstMonth":"2000-09","equityReturns":[0,0,0,0,0,0,0,0,0,0,0,0],"bondReturns":[0.1,0,0,0,0,0,0,0,0,0,0,0]}}`)
	bondLegacy := runLegacyBacktest(t, c, `{"retirementBalance":1000,"annualSpending":0,"currentAge":65,"lifeExpectancy":66,"options":{"equityAllocation":0.6,"cashFraction":0.25}}`, bondMarket)
	assertBacktestParity(t, bondOps, bondLegacy)
	if bondOps.HardestWindow.EndingReserve.String() != "1030.00" {
		t.Fatalf("expected $1,030.00 with 60/40 bonds and 25%% cash, got %s", bondOps.HardestWindow.EndingReserve)
	}

	// 3. 100% cash with 12% annual real return requires no bondReturns and compounds to exact $1,120.00.
	cashOps := runOpsBacktest(t, c, `{"retirementBalance":{"currency":"USD","amount":"1000.00"},"annualSpending":{"currency":"USD","amount":"0.00"},"currentAge":65,"lifeExpectancy":66,"equityAllocation":0.6,"cashFraction":1,"cashAnnualRealReturn":0.12,"history":{"source":"synthetic-flat","firstMonth":"2000-09","equityReturns":[0,0,0,0,0,0,0,0,0,0,0,0]}}`)
	cashLegacy := runLegacyBacktest(t, c, `{"retirementBalance":1000,"annualSpending":0,"currentAge":65,"lifeExpectancy":66,"options":{"equityAllocation":0.6,"cashFraction":1,"cashAnnualRealReturn":0.12}}`, flatMarket)
	assertBacktestParity(t, cashOps, cashLegacy)
	if cashOps.HardestWindow.EndingReserve.String() != "1120.00" {
		t.Fatalf("expected $1,120.00 for 100%% cash at 12%% real return, got %s", cashOps.HardestWindow.EndingReserve)
	}

	// 4. SWR boundary verification: verify invest backtest's SWR solver ($1,200 on flat; $44,928 on bundled Shiller at 95%)
	// against ops backtest at SWR (meets funding share) vs SWR+$1 (drops below funding share).
	flatSWR := runLegacyBacktest(t, c, `{"retirementBalance":1200,"annualSpending":1200,"currentAge":65,"lifeExpectancy":66,"options":{"includeMaxSafeSpending":true,"safeSpendingFundingShare":1}}`, flatMarket)
	if flatSWR.MaximumSafeAnnualSpending == nil || *flatSWR.MaximumSafeAnnualSpending != 1200 {
		t.Fatalf("expected flat SWR $1,200, got %+v", flatSWR.MaximumSafeAnnualSpending)
	}
	atFlatSWR := runOpsBacktest(t, c, `{"retirementBalance":{"currency":"USD","amount":"1200.00"},"annualSpending":{"currency":"USD","amount":"1200.00"},"currentAge":65,"lifeExpectancy":66,"history":{"source":"synthetic-flat","firstMonth":"2000-09","equityReturns":[0,0,0,0,0,0,0,0,0,0,0,0]}}`)
	aboveFlatSWR := runOpsBacktest(t, c, `{"retirementBalance":{"currency":"USD","amount":"1200.00"},"annualSpending":{"currency":"USD","amount":"1201.00"},"currentAge":65,"lifeExpectancy":66,"history":{"source":"synthetic-flat","firstMonth":"2000-09","equityReturns":[0,0,0,0,0,0,0,0,0,0,0,0]}}`)
	if atFlatSWR.SuccessfulScenarios != 1 || aboveFlatSWR.SuccessfulScenarios != 0 {
		t.Fatalf("expected flat SWR boundary (1 vs 0 funded), got %d vs %d", atFlatSWR.SuccessfulScenarios, aboveFlatSWR.SuccessfulScenarios)
	}

	bundledSWR := runLegacyBacktest(t, c, `{"retirementBalance":1000000,"annualSpending":40000,"currentAge":65,"lifeExpectancy":90,"options":{"includeMaxSafeSpending":true}}`, "")
	if bundledSWR.MaximumSafeAnnualSpending == nil || *bundledSWR.MaximumSafeAnnualSpending != 44928 {
		t.Fatalf("expected bundled Shiller 95%% SWR $44,928, got %+v", bundledSWR.MaximumSafeAnnualSpending)
	}
	atBundledSWR := runOpsBacktest(t, c, `{"retirementBalance":{"currency":"USD","amount":"1000000.00"},"annualSpending":{"currency":"USD","amount":"44928.00"},"currentAge":65,"lifeExpectancy":90}`)
	aboveBundledSWR := runOpsBacktest(t, c, `{"retirementBalance":{"currency":"USD","amount":"1000000.00"},"annualSpending":{"currency":"USD","amount":"44929.00"},"currentAge":65,"lifeExpectancy":90}`)
	if float64(atBundledSWR.SuccessfulScenarios)/float64(atBundledSWR.TotalScenarios) < 0.95 {
		t.Fatalf("expected >=95%% funded at $44,928, got %d/%d", atBundledSWR.SuccessfulScenarios, atBundledSWR.TotalScenarios)
	}
	if float64(aboveBundledSWR.SuccessfulScenarios)/float64(aboveBundledSWR.TotalScenarios) >= 0.95 {
		t.Fatalf("expected <95%% funded at $44,929, got %d/%d", aboveBundledSWR.SuccessfulScenarios, aboveBundledSWR.TotalScenarios)
	}

	// When ops backtest exposes includeMaxSafeSpending in its schema (slice #536), verify typed SWR parity directly too.
	var schema struct {
		Request struct {
			Properties map[string]any `json:"properties"`
		} `json:"request"`
	}
	if err := json.Unmarshal(operationResult(t, c, "", "ops", "schema", "backtest"), &schema); err != nil {
		t.Fatal(err)
	}
	if _, hasSWR := schema.Request.Properties["includeMaxSafeSpending"]; hasSWR {
		var typedSWR struct {
			MaximumSafeAnnualSpending *planning.USD `json:"maximumSafeAnnualSpending"`
		}
		raw := operationResult(t, c, `{"retirementBalance":{"currency":"USD","amount":"1000000.00"},"annualSpending":{"currency":"USD","amount":"40000.00"},"currentAge":65,"lifeExpectancy":90,"includeMaxSafeSpending":true}`, "ops", "backtest")
		if err := json.Unmarshal(raw, &typedSWR); err != nil {
			t.Fatal(err)
		}
		if typedSWR.MaximumSafeAnnualSpending == nil || typedSWR.MaximumSafeAnnualSpending.String() != "44928.00" {
			t.Fatalf("expected ops backtest maximumSafeAnnualSpending $44,928.00, got %+v", typedSWR.MaximumSafeAnnualSpending)
		}
	}
}

func TestBacktestOpsPointersAndZeroDBCreation(t *testing.T) {
	dir := t.TempDir()
	unopenedDB := filepath.Join(dir, "never-created.sqlite")

	// 1. Verify ops catalog declares householdAccess: "none" for backtest and calculate.
	catalogEnv, err := runCLIJSON(t, unopenedDB, "", "ops", "catalog")
	if err != nil || catalogEnv["ok"] != true {
		t.Fatalf("ops catalog failed: %v %+v", err, catalogEnv)
	}
	catalogRaw, _ := json.Marshal(catalogEnv["result"])
	var catalog []struct {
		Name            string `json:"name"`
		HouseholdAccess string `json:"householdAccess"`
	}
	if err := json.Unmarshal(catalogRaw, &catalog); err != nil {
		t.Fatal(err)
	}
	found := map[string]string{}
	for _, op := range catalog {
		if op.Name == "backtest" || op.Name == "calculate" {
			found[op.Name] = op.HouseholdAccess
		}
	}
	if found["backtest"] != "none" || found["calculate"] != "none" {
		t.Fatalf("expected householdAccess=none for backtest and calculate, got %+v", found)
	}

	// 2. Verify RFC 6901 error pointers for ops backtest.
	for _, tc := range []struct {
		name    string
		req     string
		wantPtr string
	}{
		{"negative_balance", `{"retirementBalance":{"currency":"USD","amount":"-1.00"},"annualSpending":{"currency":"USD","amount":"1200.00"},"currentAge":65,"lifeExpectancy":66}`, "/retirementBalance"},
		{"missing_balance", `{"annualSpending":{"currency":"USD","amount":"1200.00"},"currentAge":65,"lifeExpectancy":66}`, "/retirementBalance"},
		{"negative_spending", `{"retirementBalance":{"currency":"USD","amount":"1200.00"},"annualSpending":{"currency":"USD","amount":"-0.01"},"currentAge":65,"lifeExpectancy":66}`, "/annualSpending"},
		{"age_out_of_range", `{"retirementBalance":{"currency":"USD","amount":"1200.00"},"annualSpending":{"currency":"USD","amount":"1200.00"},"currentAge":121}`, "/currentAge"},
		{"life_expectancy_not_above_age", `{"retirementBalance":{"currency":"USD","amount":"1200.00"},"annualSpending":{"currency":"USD","amount":"1200.00"},"currentAge":65,"lifeExpectancy":65}`, "/lifeExpectancy"},
		{"equity_allocation_above_one", `{"retirementBalance":{"currency":"USD","amount":"1200.00"},"annualSpending":{"currency":"USD","amount":"1200.00"},"currentAge":65,"lifeExpectancy":66,"equityAllocation":1.5}`, "/equityAllocation"},
		{"cash_fraction_negative", `{"retirementBalance":{"currency":"USD","amount":"1200.00"},"annualSpending":{"currency":"USD","amount":"1200.00"},"currentAge":65,"lifeExpectancy":66,"cashFraction":-0.1}`, "/cashFraction"},
		{"cash_return_out_of_range", `{"retirementBalance":{"currency":"USD","amount":"1200.00"},"annualSpending":{"currency":"USD","amount":"1200.00"},"currentAge":65,"lifeExpectancy":66,"cashAnnualRealReturn":1.5}`, "/cashAnnualRealReturn"},
		{"annual_fee_out_of_range", `{"retirementBalance":{"currency":"USD","amount":"1200.00"},"annualSpending":{"currency":"USD","amount":"1200.00"},"currentAge":65,"lifeExpectancy":66,"annualFee":1.1}`, "/annualFee"},
		{"unknown_field", `{"retirementBalance":{"currency":"USD","amount":"1200.00"},"annualSpending":{"currency":"USD","amount":"1200.00"},"currentAge":65,"extraField":1}`, "/extraField"},
		{"history_missing_source", `{"retirementBalance":{"currency":"USD","amount":"1200.00"},"annualSpending":{"currency":"USD","amount":"1200.00"},"currentAge":65,"lifeExpectancy":66,"history":{"firstMonth":"2000-09","equityReturns":[0,0,0,0,0,0,0,0,0,0,0,0]}}`, "/history/source"},
		{"history_missing_bond_returns", `{"retirementBalance":{"currency":"USD","amount":"1200.00"},"annualSpending":{"currency":"USD","amount":"1200.00"},"currentAge":65,"lifeExpectancy":66,"equityAllocation":0.6,"history":{"source":"synthetic","firstMonth":"2000-09","equityReturns":[0,0,0,0,0,0,0,0,0,0,0,0]}}`, "/history/bondReturns"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env, err := runCLIJSON(t, unopenedDB, tc.req, "ops", "backtest")
			if err == nil || env["ok"] != false {
				t.Fatalf("%s: expected error, got %+v", tc.name, env)
			}
			errObj, _ := env["error"].(map[string]any)
			if errObj["code"] != "invalid_input" || errObj["pointer"] != tc.wantPtr {
				t.Fatalf("%s: expected invalid_input at %q, got %+v", tc.name, tc.wantPtr, errObj)
			}
		})
	}

	// Short history fails with invalid_input.
	shortEnv, err := runCLIJSON(t, unopenedDB, `{"retirementBalance":{"currency":"USD","amount":"1200.00"},"annualSpending":{"currency":"USD","amount":"1200.00"},"currentAge":65,"lifeExpectancy":66,"history":{"source":"short","firstMonth":"2000-09","equityReturns":[0,0,0,0,0,0]}}`, "ops", "backtest")
	if err == nil || shortEnv["ok"] != false {
		t.Fatalf("short history: expected error, got %+v", shortEnv)
	}
	if errObj, _ := shortEnv["error"].(map[string]any); errObj["code"] != "invalid_input" {
		t.Fatalf("short history: expected invalid_input, got %+v", errObj)
	}

	// 3. Run successful ops backtest and ops calculate with explicit --db and verify zero DB creation.
	okBacktest, err := runCLIJSON(t, unopenedDB, `{"retirementBalance":{"currency":"USD","amount":"1200.00"},"annualSpending":{"currency":"USD","amount":"1200.00"},"currentAge":65,"lifeExpectancy":66,"history":{"source":"synthetic","firstMonth":"2000-09","equityReturns":[0,0,0,0,0,0,0,0,0,0,0,0]}}`, "ops", "backtest")
	if err != nil || okBacktest["ok"] != true {
		t.Fatalf("ops backtest failed: %v %+v", err, okBacktest)
	}
	okCalc, err := runCLIJSON(t, unopenedDB, `{"calculator":"debt-payoff","input":{"debts":[{"balance":1000,"rate":0.12,"min_payment":1010,"name":"Loan"}],"extraMonthlyPayment":0}}`, "ops", "calculate")
	if err != nil || okCalc["ok"] != true {
		t.Fatalf("ops calculate failed: %v %+v", err, okCalc)
	}
	if _, statErr := os.Stat(unopenedDB); !os.IsNotExist(statErr) {
		t.Fatalf("expected zero DB creation at %s, stat err=%v", unopenedDB, statErr)
	}
}

func TestBacktestOpsCalculateParityAndPointers(t *testing.T) {
	c := isolatedCLI(t)

	// 1. Exact output parity between ops calculate and invest calculate across specialist calculators.
	cases := []struct {
		name  string
		input string
	}{
		{
			name:  "mortgage-prepay",
			input: `{"principal":100000,"mortgageRate":0.06,"remainingMonths":360,"extraMonthly":500,"expectedInvestmentReturn":0.07,"marginalTaxRate":0.32,"itemizesDeductions":false}`,
		},
		{
			name:  "debt-payoff",
			input: `{"debts":[{"balance":1000,"rate":0.12,"min_payment":1010,"name":"Loan"}],"extraMonthlyPayment":0}`,
		},
		{
			name:  "emergency-fund",
			input: `{"cashAPY":0.04,"currentLiquidSavings":10000,"dependents":0,"expectedInvestReturn":0.07,"hasDisabilityInsurance":false,"incomeStreams":"dual","incomeVariability":"stable","jobStability":"average","monthlyEssentialExpenses":4000,"monthlyVariableExpenses":1000}`,
		},
		{
			name:  "rmd-projection",
			input: `{"birthYear":1953,"currentAge":73,"filingStatus":"single","growthRate":0,"otherTaxableIncome":0,"traditionalBalance":265000,"taxYear":2026}`,
		},
	}
	for _, tc := range cases {
		t.Run("parity_"+tc.name, func(t *testing.T) {
			opsReq := fmt.Sprintf(`{"calculator":%q,"input":%s}`, tc.name, tc.input)
			var opsRes struct {
				Calculator string `json:"calculator"`
				Output     any    `json:"output"`
			}
			if err := json.Unmarshal(operationResult(t, c, opsReq, "ops", "calculate"), &opsRes); err != nil {
				t.Fatalf("unmarshal ops calculate %s: %v", tc.name, err)
			}
			if opsRes.Calculator != tc.name {
				t.Fatalf("expected calculator=%q, got %q", tc.name, opsRes.Calculator)
			}
			var legacyOut any
			if err := json.Unmarshal(operationResult(t, c, tc.input, "invest", "calculate", tc.name, "-"), &legacyOut); err != nil {
				t.Fatalf("unmarshal invest calculate %s: %v", tc.name, err)
			}
			if !reflect.DeepEqual(opsRes.Output, legacyOut) {
				t.Fatalf("ops calculate %s output mismatch:\n ops:    %#v\n legacy: %#v", tc.name, opsRes.Output, legacyOut)
			}
		})
	}

	// 2. Verify /calculator, /input, and nested /input/... RFC 6901 error pointers.
	unopenedDB := filepath.Join(c.dir, "calc-never-created.sqlite")
	for _, tc := range []struct {
		name    string
		req     string
		wantPtr string
	}{
		{"unknown_calculator", `{"calculator":"not-a-calculator","input":{}}`, "/calculator"},
		{"missing_input", `{"calculator":"mortgage-prepay"}`, "/input"},
		{"unknown_top_level_field", `{"calculator":"mortgage-prepay","input":{},"extra":1}`, "/extra"},
		{"typo_nested_input_field", `{"calculator":"mortgage-prepay","input":{"principal":100000,"mortgageRate":0.06,"remainingMonths":360,"extraMontly":500,"expectedInvestmentReturn":0.07,"marginalTaxRate":0.32,"itemizesDeductions":false}}`, "/input/extraMontly"},
		{"invalid_nested_rate", `{"calculator":"mortgage-prepay","input":{"principal":100000,"mortgageRate":-0.05,"remainingMonths":360,"extraMonthly":500,"expectedInvestmentReturn":0.07,"marginalTaxRate":0.32,"itemizesDeductions":false}}`, "/input/mortgageRate"},
		{"invalid_array_element_field", `{"calculator":"debt-payoff","input":{"debts":[{"balance":-100,"rate":0.12,"min_payment":50,"name":"Card"}],"extraMonthlyPayment":0}}`, "/input/debts/0/balance"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env, err := runCLIJSON(t, unopenedDB, tc.req, "ops", "calculate")
			if err == nil || env["ok"] != false {
				t.Fatalf("%s: expected error, got %+v", tc.name, env)
			}
			errObj, _ := env["error"].(map[string]any)
			if errObj["code"] != "invalid_input" || errObj["pointer"] != tc.wantPtr {
				t.Fatalf("%s: expected invalid_input at %q, got %+v", tc.name, tc.wantPtr, errObj)
			}
		})
	}
	if _, statErr := os.Stat(unopenedDB); !os.IsNotExist(statErr) {
		t.Fatalf("expected zero DB creation for ops calculate errors at %s, stat err=%v", unopenedDB, statErr)
	}
}
