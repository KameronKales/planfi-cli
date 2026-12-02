package main

import (
	"encoding/json"
	"fmt"
	engine "github.com/KameronKales/planfi-cli"
	"math"
	"slices"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/internal/specialist"
	"github.com/KameronKales/planfi-cli/internal/validation"
)

func TestEmergencyFundRunway(t *testing.T) {
	cli := isolatedCLI(t)
	input := `{"monthlyEssentialExpenses":2000,"monthlyVariableExpenses":1000,"currentLiquidSavings":12000,"cashAPY":0,"expectedInvestReturn":0.07,"dependents":0,"jobStability":"average","incomeStreams":"dual","incomeVariability":"stable","hasDisabilityInsurance":false}`
	result := cli.must(input, "invest", "calculate", "emergency-fund", "-")
	var answer struct {
		Crisis float64 `json:"currentRunwayMonthsCrisis"`
		Normal float64 `json:"currentRunwayMonthsNormal"`
	}
	if err := json.Unmarshal([]byte(result), &answer); err != nil {
		t.Fatal(err)
	}
	if answer.Crisis != 6 || answer.Normal != 4 {
		t.Fatalf("got crisis runway %v and normal runway %v, want 6 and 4 months", answer.Crisis, answer.Normal)
	}
}

func TestCalculatorInputContracts(t *testing.T) {
	c := isolatedCLI(t)
	rules := specialist.TaxRulesInfo()
	for _, name := range validation.CalculatorNames() {
		t.Run(name, func(t *testing.T) {
			var example map[string]any
			if err := json.Unmarshal([]byte(c.must("", "invest", "example", name)), &example); err != nil {
				t.Fatal(err)
			}
			calculate := func(input any) (envelope, error) {
				t.Helper()
				b, err := json.Marshal(input)
				if err != nil {
					t.Fatal(err)
				}
				out, callErr := c.call(string(b), "--json", "invest", "calculate", name, "-")
				var result envelope
				if err := json.Unmarshal([]byte(out), &result); err != nil {
					t.Fatal(out, err)
				}
				return result, callErr
			}
			reject := func(path string) {
				t.Helper()
				r, err := calculate(example)
				if err == nil || r.OK || r.Error == nil || r.Error.Code != "invalid_input" || r.Error.Path != path {
					t.Fatalf("expected invalid_input at %q, got %+v (%v)", path, r.Error, err)
				}
			}
			base, err := calculate(example)
			if err != nil || !base.OK {
				t.Fatalf("documented example failed: %s", err)
			}

			// Mutate each structured object in the published example separately.
			var probe func(any, string)
			probe = func(value any, path string) {
				switch obj := value.(type) {
				case map[string]any:
					const bad = "unknownAssumption"
					obj[bad] = 1
					reject(path + bad)
					delete(obj, bad)
					for k, v := range obj {
						probe(v, path+k+".")
					}
				case []any:
					for i, v := range obj {
						probe(v, fmt.Sprintf("%s[%d].", strings.TrimSuffix(path, "."), i))
					}
				}
			}
			probe(example, "")

			yearField := validation.CalculatorTaxYearField(name)
			if yearField == "" {
				example["taxYear"] = 2099
				reject("taxYear")
			} else {
				example[yearField] = 2099
				reject(yearField)
				example[yearField] = rules.DefaultTaxYear
				result, err := calculate(example)
				var out struct {
					Meta struct {
						Year    int    `json:"tax_year"`
						Version string `json:"rules_version"`
					} `json:"meta"`
				}
				if err != nil || json.Unmarshal(result.Result, &out) != nil || out.Meta.Year != rules.DefaultTaxYear || out.Meta.Version != rules.RulesVersion {
					t.Fatalf("supported year missing its source edition: %s (%v)", result.Result, err)
				}
			}
			if name == "state-tax" {
				var out struct {
					Meta map[string]any `json:"meta"`
				}
				if err := json.Unmarshal(base.Result, &out); err != nil || out.Meta["state_rules_version"] != "state-estimates-v1" || out.Meta["tax_year"] != nil {
					t.Fatalf("fixed schedule metadata: %s (%v)", base.Result, err)
				}
			}
		})
	}
}

func TestNestedCalculationYearAcrossPublicForecasts(t *testing.T) {
	c := isolatedCLI(t)
	var plan map[string]any
	if err := json.Unmarshal([]byte(c.must("", "invest", "example", "plan")), &plan); err != nil {
		t.Fatal(err)
	}
	rmd := map[string]any{"taxYear": 2099, "currentAge": 73, "traditionalBalance": map[string]string{"currency": "USD", "amount": "50000.00"}}
	plan["rmd"] = rmd
	plan["years"] = 1
	for _, tc := range []struct {
		args    []string
		request any
		path    string
	}{
		{[]string{"ops", "forecast"}, map[string]any{"plan": plan, "months": 1}, "rmd.taxYear"},
		{[]string{"invest", "forecast", "-"}, plan, "rmd.taxYear"},
		{[]string{"invest", "calculate", "comprehensive-plan", "-"}, map[string]any{"model": plan}, "model.rmd.taxYear"},
	} {
		for _, year := range []int{2099, specialist.TaxRulesInfo().DefaultTaxYear} {
			rmd["taxYear"] = year
			body, err := json.Marshal(tc.request)
			if err != nil {
				t.Fatal(err)
			}
			out, callErr := c.call(string(body), append([]string{"--json"}, tc.args...)...)
			var result envelope
			if err := json.Unmarshal([]byte(out), &result); err != nil {
				t.Fatal(err)
			}
			if year == 2099 {
				if callErr == nil || result.Error == nil || result.Error.Code != "invalid_input" || result.Error.Path != tc.path {
					t.Fatalf("%v: unsupported nested year: %+v (%v)", tc.args, result.Error, callErr)
				}
			} else if callErr != nil || !result.OK {
				t.Fatalf("%v: supported year: %+v (%v)", tc.args, result.Error, callErr)
			}
		}
	}
}

func TestFindCalculatorAndRunExample(t *testing.T) {
	c := isolatedCLI(t)
	var names []string
	if err := json.Unmarshal([]byte(c.must("", "invest", "calculators")), &names); err != nil || !slices.Equal(names, validation.CalculatorNames()) {
		t.Fatalf("catalog: %v %v", names, err)
	}
	if help := c.must("", "invest", "help", "calculators"); !strings.Contains(help, "-search") {
		t.Fatal(help)
	}
	for _, query := range []string{"PENSION", "guaranteed-income"} {
		var matches []struct {
			Name           string
			MatchingFields []string
			ExampleCommand string
		}
		if err := json.Unmarshal([]byte(c.must("", "invest", "calculators", "-search", query)), &matches); err != nil {
			t.Fatal(err)
		}
		found := false
		for _, match := range matches {
			if match.Name != "guaranteed-income" {
				continue
			}
			found = true
			if query == "PENSION" && !slices.Contains(match.MatchingFields, "pensionMonthly") {
				t.Fatal(match)
			}
			left, right, ok := strings.Cut(match.ExampleCommand, " | ")
			if !ok {
				t.Fatal(match.ExampleCommand)
			}
			example := c.must("", strings.Fields(left)[1:]...)
			c.must(example, strings.Fields(right)[1:]...)
		}
		if !found {
			t.Fatalf("missing guaranteed-income for %q", query)
		}
	}
	if got := strings.TrimSpace(c.must("", "invest", "calculators", "-search", "noSuchFieldXYZ")); got != "[]" {
		t.Fatal(got)
	}
	if _, err := c.call("", "invest", "calculators", "-search", " "); err == nil {
		t.Fatal("accepted empty search")
	}
}

// Run a synthetic specialist request through both public interfaces.
func checkSpecialist(t *testing.T, name, input string, check func(map[string]any)) {
	t.Helper()
	out, err := (engine.History{}).Calculate(name, json.RawMessage(input))
	if err != nil {
		t.Fatal(err)
	}
	wire, err := json.Marshal(out)
	if err != nil {
		t.Fatal(err)
	}
	c := isolatedCLI(t)
	for _, raw := range [][]byte{wire, operationResult(t, c, input, "invest", "calculate", name, "-")} {
		var result map[string]any
		if err := json.Unmarshal(raw, &result); err != nil {
			t.Fatal(err)
		}
		check(result)
	}
}

func TestMortgageFinalInstallment(t *testing.T) {
	for _, c := range []struct {
		rate, extra, lump, want float64
		saved                   int
	}{
		{.12, 50, 0, .50, 0}, {.12, 0, 201, 3.02, 2}, {.12, 0, 0, 0, 0}, {0, 50, 0, 0, 0},
	} {
		input := fmt.Sprintf(`{"principal":201,"remainingMonths":2,"mortgageRate":%g,"extraMonthly":%g,"lumpSum":%g,"expectedInvestmentReturn":0,"itemizesDeductions":false,"marginalTaxRate":0}`, c.rate, c.extra, c.lump)
		checkSpecialist(t, "mortgage-prepay", input, func(r map[string]any) {
			if math.Abs(r["interestSaved"].(float64)-c.want) > 1e-8 || r["monthsSaved"] != float64(c.saved) {
				t.Fatalf("input %s: %v", input, r)
			}
		})
	}
}

func TestIBondPurchaseLimit(t *testing.T) {
	for _, tc := range []struct{ owners, target, bought, excess int }{{1, 15000, 10000, 5000}, {2, 21000, 20000, 1000}, {1, 9999, 9999, 0}} {
		q := fmt.Sprintf(`{"spouses":%d,"annualPurchaseTarget":%d,"holdYears":5}`, tc.owners, tc.target)
		checkSpecialist(t, "ibond-ladder", q, func(r map[string]any) {
			cap := r["cap"].(map[string]any)
			rung := r["ladder"].([]any)[0].(map[string]any)
			if cap["paperPerYear"] != 0.0 || cap["totalPerYear"] != float64(10000*tc.owners) || rung["purchased"] != float64(tc.bought) || rung["overCapAmount"] != float64(tc.excess) || strings.Contains(r["recommendation"].(map[string]any)["suggestedSpread"].(string), "paper") {
				t.Fatal(r)
			}
		})
	}
}

func TestIBondRedemption(t *testing.T) {
	for _, tc := range []struct {
		infl       float64
		years      int
		gross, net float64
	}{{0, 1, 1040.40, 1030.10}, {-.05, 1, 1000, 1000}, {0, 5, 1218.9, 1218.9}} {
		q := fmt.Sprintf(`{"annualPurchaseTarget":1000,"holdYears":%d,"ladderYears":%d,"ibondFixedRate":0.04,"assumedInflation":%g,"stateFlatRate":0.05}`, tc.years, tc.years, tc.infl)
		checkSpecialist(t, "ibond-ladder", q, func(r map[string]any) {
			row := r["accrual"].([]any)[tc.years-1].(map[string]any)
			if row["lockedNotRedeemable"] != false || row["ibondValue"] != tc.gross || row["redemptionValueNet"] != tc.net || math.Abs(r["tax"].(map[string]any)["stateTaxSaved"].(float64)-(tc.net-1000)*.05) > 1e-8 {
				t.Fatal(r)
			}
		})
		q = fmt.Sprintf(`{"vehicle":"ibond","ibondPurchase":1000,"ibondFixedRate":0.04,"ibondSemiInflation":%g,"holdYears":%d}`, tc.infl/2, tc.years)
		checkSpecialist(t, "cash-ladder", q, func(r map[string]any) {
			row := r["savingsBonds"].(map[string]any)["ibond"].(map[string]any)
			if row["valueAtHold"] != tc.gross || row["redemptionValueNet"] != tc.net {
				t.Fatal(row)
			}
		})
	}
}
func TestIBondRedemptionHorizon(t *testing.T) {
	for _, tc := range []struct {
		override string
		net      float64
	}{{"", 1030.10}, {`,"redeemAtYear":5`, 1218.90}} {
		q := fmt.Sprintf(`{"annualPurchaseTarget":1000,"holdYears":1,"ladderYears":2,"ibondFixedRate":0.04,"assumedInflation":0,"stateFlatRate":0.05%s}`, tc.override)
		checkSpecialist(t, "ibond-ladder", q, func(r map[string]any) {
			if got := r["tax"].(map[string]any)["stateTaxSaved"].(float64); math.Abs(got-(tc.net-1000)*.05) > 1e-8 {
				t.Fatal(got)
			}
		})
	}
}

func TestBondLadderSummaries(t *testing.T) {
	for _, tc := range []struct {
		kind, schedule            string
		cost, realFloor, interest float64
	}{
		{"tips", `,"spendSchedule":[30000,60000]`, 90000, 30000, 0},
		{"nominal", "", 1000/1.05 + 1000/(1.05*1.05), 0, (1000/1.05 + 1000/(1.05*1.05)) * .05},
		{"mixed", `,"spendSchedule":[1000,1102.5]`, 2000, 0, 50},
	} {
		q := fmt.Sprintf(`{"annualSpend":1000,"years":2,"realYield":0,"nominalYield":0.05,"inflation":0,"ladderType":"%s"%s}`, tc.kind, tc.schedule)
		checkSpecialist(t, "bond-ladder", q, func(r map[string]any) {
			vs := r["vsMarketDraw"].(map[string]any)
			tax := r["taxOnCoupons"].(map[string]any)
			if math.Abs(r["totalCost"].(float64)-tc.cost) > 1e-6 || math.Abs(vs["floorCoversPctOfSwr"].(float64)-tc.realFloor/(tc.cost*.04)) > 1e-8 || math.Abs(tax["annualInterestApprox"].(float64)-tc.interest) > 1e-8 {
				t.Fatal(r)
			}
		})
	}
	checkSpecialist(t, "bond-ladder", `{"ladderType":"tips","years":1,"annualSpend":1020,"realYield":0.02,"inflation":0.03}`, func(r map[string]any) {
		if got := r["taxOnCoupons"].(map[string]any)["annualInterestApprox"].(float64); math.Abs(got-50.6) > 1e-8 {
			t.Fatal(got)
		}
	})
}

func TestHistoricalAssetFee(t *testing.T) {
	for _, tc := range []struct {
		name                   string
		first, cash, fee, want float64
		months                 int
	}{
		{"flat", 0, 0, .01, 9900, 12}, {"total equity loss", -1, .2, .01, 2000, 1}, {"cash only", -.8, 1, .8, 10000, 12}, {"full fee", .5, 0, 1, 0, 1}, {"zero fee", .10, 0, 0, 11000, 12},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := isolatedCLI(t)
			returns := make([]float64, tc.months)
			returns[0] = tc.first
			h := engine.History{MonthlyReturns: returns, YearlyDates: []string{"2000-01"}}
			life := 65 + float64(tc.months)/12
			q := engine.BacktestInput{RetirementBalance: 10000, CurrentAge: 65, LifeExpectancy: &life, Options: engine.BacktestOptions{AnnualFee: tc.fee, CashFraction: tc.cash}}
			got, err := h.BacktestJSON(q)
			if err != nil {
				t.Fatal(err)
			}
			market, _ := json.Marshal(h)
			path := c.write("fee.json", string(market))
			input, _ := json.Marshal(q)
			var report engine.BacktestResult
			if err := json.Unmarshal(operationResult(t, c, string(input), "invest", "backtest", "-market", path, "-"), &report); err != nil {
				t.Fatal(err)
			}
			for _, r := range []*engine.BacktestResult{got.(*engine.BacktestResult), &report} {
				if math.Abs(r.HardestWindow.EndingReserve-tc.want) > 1e-7 {
					t.Fatal(r.HardestWindow)
				}
			}
			q.Options.AnnualFee = 1.01
			if _, err := h.BacktestJSON(q); err == nil {
				t.Fatal("accepted fee over 100%")
			}
			input, _ = json.Marshal(q)
			if _, err := c.call(string(input), "invest", "backtest", "-market", path, "-"); err == nil {
				t.Fatal("CLI accepted fee over 100%")
			}
		})
	}
}

func TestRebalanceInstructionValidation(t *testing.T) {
	c := isolatedCLI(t)
	var q map[string]any
	if err := json.Unmarshal([]byte(c.must("", "invest", "example", "portfolio-rebalance")), &q); err != nil {
		t.Fatal(err)
	}
	h := q["holdings"].([]any)[0].(map[string]any)
	h["recentPurchaseDates"] = []string{"2025-12-15", "2026-01-31"}
	good, _ := json.Marshal(q)
	checkSpecialist(t, "portfolio-rebalance", string(good), func(r map[string]any) {
		if len(r["wash_sale_lots"].([]any)) != 1 {
			t.Fatal(r)
		}
	})
	for _, tc := range []struct {
		path string
		set  func()
	}{
		{"holdings[0].recentPurchaseDates[1]", func() { h["recentPurchaseDates"] = []string{"2026-01-01", "2026-02-30"} }},
		{"rebalanceDate", func() { delete(h, "recentPurchaseDates"); q["rebalanceDate"] = "2026-13-01" }},
		{"targets[1].assetClass", func() {
			q["rebalanceDate"] = "2026-01-01"
			q["targets"].([]any)[1].(map[string]any)["assetClass"] = "us_equity"
		}},
	} {
		tc.set()
		raw, _ := json.Marshal(q)
		if _, err := (engine.History{}).Calculate("portfolio-rebalance", raw); err == nil || !strings.Contains(err.Error(), tc.path) {
			t.Fatal(tc.path, err)
		}
		out, err := c.call(string(raw), "--json", "invest", "calculate", "portfolio-rebalance", "-")
		var result envelope
		if json.Unmarshal([]byte(out), &result) != nil || err == nil || result.Error == nil || result.Error.Path != tc.path {
			t.Fatal(out)
		}
	}
}

func TestRebalanceUsesCashInSellingAccount(t *testing.T) {
	for _, tc := range []struct {
		ira, taxable, bonds  int
		wantIRA, wantTaxable int
	}{{8000, 0, 2000, 3000, 0}, {1000, 7000, 2000, 1000, 2000}, {5000, 0, 5000, 0, 0}} {
		q := fmt.Sprintf(`{"filingStatus":"single","ordinaryTaxableIncome":0,"holdings":[{"assetClass":"us_equity","account":"traditional_ira","marketValue":%d,"costBasis":%d},{"assetClass":"us_equity","account":"taxable","marketValue":%d,"costBasis":%d},{"assetClass":"bonds","account":"taxable","marketValue":%d,"costBasis":%d}],"targets":[{"assetClass":"us_equity","targetPct":0.5},{"assetClass":"bonds","targetPct":0.5}]}`, tc.ira, tc.ira, tc.taxable, tc.taxable, tc.bonds, tc.bonds)
		checkSpecialist(t, "portfolio-rebalance", q, func(r map[string]any) {
			balances := map[string]float64{}
			buys := map[string]float64{}
			for _, item := range r["trades"].([]any) {
				row := item.(map[string]any)
				a := row["account"].(string)
				v := row["amount"].(float64)
				if row["action"] == "sell" {
					balances[a] += v
				} else {
					balances[a] -= v
					buys[a] += v
				}
			}
			if buys["traditional_ira"] != float64(tc.wantIRA) || buys["taxable"] != float64(tc.wantTaxable) {
				t.Fatal(r)
			}
			for a, v := range balances {
				rem, _ := r["remaining_sale_proceeds"].(map[string]any)[a].(float64)
				if rem != v || v < 0 {
					t.Fatal(r)
				}
			}
		})
	}
}

func TestRebalanceFundsTargetsBeforeSelling(t *testing.T) {
	for _, tc := range []struct{ stocks, bonds, target, deposit, equity, bond, sell float64 }{{6000, 4000, .6, 1000, 600, 400, 0}, {6000, 4000, .5, 2000, 0, 2000, 0}, {8000, 2000, .5, 1000, 0, 1000, 2500}, {8000, 2000, .5, 0, 0, 0, 3000}, {5000, 5000, .5, 1.01, .51, .50, 0}} {
		q := fmt.Sprintf(`{"filingStatus":"single","ordinaryTaxableIncome":0,"holdings":[{"assetClass":"us_equity","account":"taxable","marketValue":%v,"costBasis":0},{"assetClass":"bonds","account":"taxable","marketValue":%v,"costBasis":0}],"targets":[{"assetClass":"us_equity","targetPct":%v},{"assetClass":"bonds","targetPct":%v}],"newContributions":%v}`, tc.stocks, tc.bonds, tc.target, 1-tc.target, tc.deposit)
		checkSpecialist(t, "portfolio-rebalance", q, func(r map[string]any) {
			allocations := map[string]float64{}
			var sells float64
			for _, item := range r["contributions_directed"].([]any) {
				row := item.(map[string]any)
				allocations[row["assetClass"].(string)] += row["amount"].(float64)
			}
			for _, item := range r["trades"].([]any) {
				row := item.(map[string]any)
				if row["action"] == "sell" {
					sells += row["amount"].(float64)
				}
			}
			after := r["post_contribution_drift"].([]any)[0].(map[string]any)
			if allocations["us_equity"] != tc.equity || allocations["bonds"] != tc.bond || sells != tc.sell || r["needs_rebalancing"] != (tc.sell > 0) || r["total_portfolio_value"] != tc.stocks+tc.bonds || r["post_contribution_value"] != tc.stocks+tc.bonds+tc.deposit || math.Abs(after["currentPct"].(float64)-(tc.stocks+tc.equity)/(tc.stocks+tc.bonds+tc.deposit)) > 1e-8 {
				t.Fatal(r)
			}
		})
	}
}

func TestCashLadderFDICPrincipal(t *testing.T) {
	for _, tc := range []struct {
		vehicle                           string
		principal, other, insured, excess int
	}{{"cd", 50000, 0, 150000, 0}, {"cd", 100000, 0, 250000, 50000}, {"cd", 50000, 100000, 150000, 0}, {"mixed", 100000, 60000, 190000, 110000}, {"cd", 1000, 300000, 0, 3000}, {"ibond", 1000, 0, 0, 0}, {"ee", 1000, 0, 0, 0}} {
		q := fmt.Sprintf(`{"vehicle":%q,"rungs":3,"amountPerRung":%d,"otherDepositsAtBank":%d,"ibondPurchase":1000,"eePurchase":2000}`, tc.vehicle, tc.principal, tc.other)
		checkSpecialist(t, "cash-ladder", q, func(r map[string]any) {
			if tc.vehicle == "ibond" || tc.vehicle == "ee" {
				if r["fdicCoverage"] != nil || r["fdicInsured"] != false {
					t.Fatal(r)
				}
				return
			}
			c := r["fdicCoverage"].(map[string]any)
			if c["limit"] != float64(250000) || c["cdPrincipal"] != float64(3*tc.principal) || c["insuredPrincipal"] != float64(tc.insured) || c["uninsuredPrincipal"] != float64(tc.excess) || c["otherDepositsAtBank"] != float64(tc.other) || r["fdicInsured"] != true {
				t.Fatal(r)
			}
		})
	}
	checkSpecialist(t, "cash-ladder", `{"rungs":3,"amountPerRung":10.11,"otherDepositsAtBank":249999.99}`, func(r map[string]any) {
		c := r["fdicCoverage"].(map[string]any)
		if c["insuredPrincipal"] != 0.01 || c["uninsuredPrincipal"] != 30.32 {
			t.Fatal(c)
		}
	})
	q := `{"otherDepositsAtBank":-1}`
	if _, err := (engine.History{}).Calculate("cash-ladder", json.RawMessage(q)); err == nil || !strings.Contains(err.Error(), "otherDepositsAtBank") {
		t.Fatal(err)
	}
	out, err := isolatedCLI(t).call(q, "--json", "invest", "calculate", "cash-ladder", "-")
	var e envelope
	if err == nil || json.Unmarshal([]byte(out), &e) != nil || e.Error == nil || e.Error.Path != "otherDepositsAtBank" {
		t.Fatal(out, err)
	}
}

func TestPublicCalculatorCatalog(t *testing.T) {
	c := isolatedCLI(t)
	names := validation.CalculatorNames()
	all, err := engine.FindCalculators("")
	if err != nil || len(all) != len(names) {
		t.Fatal(len(all), err)
	}
	var e envelope
	if err := json.Unmarshal([]byte(c.must("", "--json", "invest", "calculators", "-catalog")), &e); err != nil || !e.OK || e.APIVersion == 0 {
		t.Fatal(err)
	}
	var decoded []engine.CalculatorMatch
	if err := json.Unmarshal(e.Result, &decoded); err != nil {
		t.Fatal(err)
	}
	if !slices.EqualFunc(all, decoded, func(a, b engine.CalculatorMatch) bool {
		return a.Name == b.Name && a.ExampleCommand == b.ExampleCommand && slices.Equal(a.MatchingFields, b.MatchingFields)
	}) {
		t.Fatal("catalog differs")
	}
	for i, m := range all {
		if m.Name != names[i] || len(m.MatchingFields) == 0 || !slices.IsSorted(m.MatchingFields) || len(slices.Compact(slices.Clone(m.MatchingFields))) != len(m.MatchingFields) {
			t.Fatal(m)
		}
	}
	for _, tc := range []struct{ query, name, path string }{{" oThErDepositsAtBank ", "cash-ladder", "otherDepositsAtBank"}, {"recentPurchaseDates", "portfolio-rebalance", "holdings.0.recentPurchaseDates.0"}, {"monthlyContribution.amount", "comprehensive-plan", "model.stocks.monthlyContribution.amount"}} {
		matches, err := engine.FindCalculators(tc.query)
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, m := range matches {
			if m.Name == tc.name && slices.Contains(m.MatchingFields, tc.path) {
				found = true
			}
		}
		if !found {
			t.Fatal(tc.query, matches)
		}
	}
	missed, err := engine.FindCalculators("field-does-not-exist")
	if err != nil || missed == nil || len(missed) != 0 {
		t.Fatal(missed, err)
	}
}

func TestMortgageAlternativeUsesActualPrepayments(t *testing.T) {
	for _, tc := range []struct {
		principal, lump, extra, rate, used, growth float64
		months                                     int
	}{
		{1000, 5000, 0, .10, 1000, 100, 12}, {1000, 5000, 1000, -.10, 1000, -100, 12}, {120, 0, 100, 0, 100, 0, 12}, {100, 0, 1000, .21, 50, 50 * (math.Pow(1.21, 1.0/12) - 1), 2}, {0, 100, 100, .1, 0, 0, 12}, {1000, 0, 0, .1, 0, 0, 12},
	} {
		q := fmt.Sprintf(`{"principal":%v,"remainingMonths":%d,"mortgageRate":0,"expectedInvestmentReturn":%v,"marginalTaxRate":0,"itemizesDeductions":false,"lumpSum":%v,"extraMonthly":%v}`, tc.principal, tc.months, tc.rate, tc.lump, tc.extra)
		checkSpecialist(t, "mortgage-prepay", q, func(r map[string]any) {
			for key, want := range map[string]float64{"prepaidPrincipal": tc.used, "investmentGrowthOnPrepayments": tc.growth, "opportunityCost": max(0, tc.growth)} {
				if math.Abs(r[key].(float64)-want) > 1e-7 {
					t.Fatalf("%s got %v want %v", key, r[key], want)
				}
			}
		})
	}
}

func TestRebalanceCumulativeTax(t *testing.T) {
	for _, tc := range []struct {
		term, account      string
		income, magi, want int
	}{{"short", "taxable", 12000, 0, 352}, {"long", "taxable", 0, 199000, 76}, {"short", "taxable", 12000, 199000, 428}, {"long", "traditional_ira", 0, 199000, 0}} {
		q := fmt.Sprintf(`{"filingStatus":"single","ordinaryTaxableIncome":%d,"magi":%d,"holdings":[{"assetClass":"us_equity","account":%q,"marketValue":8000,"costBasis":0,"term":%q},{"assetClass":"bonds","account":"taxable","marketValue":2000,"costBasis":2000}],"targets":[{"assetClass":"us_equity","targetPct":0.5},{"assetClass":"bonds","targetPct":0.5}]}`, tc.income, tc.magi, tc.account, tc.term)
		checkSpecialist(t, "portfolio-rebalance", q, func(r map[string]any) {
			if r["estimated_tax_cost"] != float64(tc.want) {
				t.Fatal(r)
			}
		})
	}
	for _, wash := range []bool{false, true} {
		dates := "[]"
		want := 0.
		if wash {
			dates = `["2026-01-10"]`
			want = 352
		}
		q := fmt.Sprintf(`{"rebalanceDate":"2026-01-20","filingStatus":"single","ordinaryTaxableIncome":12000,"holdings":[{"assetClass":"us_equity","account":"taxable","marketValue":3000,"costBasis":0,"term":"short"},{"assetClass":"us_equity","account":"taxable","marketValue":3000,"costBasis":6000,"term":"long","recentPurchaseDates":%s}],"targets":[{"assetClass":"bonds","targetPct":1}]}`, dates)
		checkSpecialist(t, "portfolio-rebalance", q, func(r map[string]any) {
			if r["estimated_tax_cost"] != want {
				t.Fatal(r)
			}
		})
	}
}

func checkHistorical(t *testing.T, returns []float64, months int, options engine.BacktestOptions, opening, annualSpend float64, check func(engine.BacktestResult)) {
	t.Helper()
	h := engine.History{MonthlyReturns: returns, YearlyDates: []string{"2000-01"}}
	life := 65 + float64(months)/12
	q := engine.BacktestInput{RetirementBalance: opening, CurrentAge: 65, AnnualSpending: annualSpend, LifeExpectancy: &life, Options: options}
	out, err := h.BacktestJSON(q)
	if err != nil {
		t.Fatal(err)
	}
	check(*out.(*engine.BacktestResult))
	c := isolatedCLI(t)
	market, _ := json.Marshal(h)
	path := c.write("history.json", string(market))
	input, _ := json.Marshal(q)
	var report engine.BacktestResult
	if err := json.Unmarshal(operationResult(t, c, string(input), "invest", "backtest", "-market", path, "-"), &report); err != nil {
		t.Fatal(err)
	}
	check(report)
}
func TestHistoricalMarketDrawdown(t *testing.T) {
	for _, tc := range []struct {
		r          []float64
		months     int
		cash, want float64
	}{{[]float64{-.5, 1}, 2, 0, .5}, {[]float64{.2, -.2, -.2}, 3, 0, .36}, {[]float64{-1, .5}, 2, 0, 1}, {[]float64{-.5, 1}, 2, 1, 0}, {[]float64{.2, .1}, 2, 0, 0}, {[]float64{.1, -.3, -.1}, 2, 0, .37}} {
		checkHistorical(t, tc.r, tc.months, engine.BacktestOptions{CashFraction: tc.cash}, 100, 2400, func(r engine.BacktestResult) {
			if math.Abs(r.WorstMarketDrawdown-tc.want) > 1e-10 {
				t.Fatal(r)
			}
			maxDD := 0.
			for _, s := range r.Scenarios {
				maxDD = max(maxDD, s.MaxMarketDrawdown)
			}
			if maxDD != r.WorstMarketDrawdown {
				t.Fatal(r)
			}
			if len(r.Scenarios) == 2 && math.Abs(r.Scenarios[0].MaxMarketDrawdown-.3) > 1e-10 {
				t.Fatal(r)
			}
		})
	}
}

func TestHistoricalWithdrawalShortfall(t *testing.T) {
	for _, tc := range []struct {
		opening, first, total float64
		funded                int
	}{{300, 0, 0, 3}, {250, 50, 50, 2}, {50, 50, 250, 0}, {0, 100, 300, 0}, {299.99, .01, .01, 2}} {
		checkHistorical(t, []float64{0, 0, 0}, 3, engine.BacktestOptions{}, tc.opening, 1200, func(r engine.BacktestResult) {
			for _, w := range []engine.Scenario{r.Scenarios[0], r.HardestWindow} {
				if w.MonthsFunded != tc.funded || math.Abs(w.FirstWithdrawalShortfall-tc.first) > 1e-8 || math.Abs(w.UnfundedSpending-tc.total) > 1e-8 {
					t.Fatal(w)
				}
			}
		})
	}
	checkHistorical(t, []float64{0, -.5}, 1, engine.BacktestOptions{}, 50, 1200, func(r engine.BacktestResult) {
		if r.HardestWindow.StartMonth != "2000-02" || r.HardestWindow.UnfundedSpending != 75 {
			t.Fatal(r)
		}
	})
	h := engine.History{MonthlyReturns: make([]float64, 24), YearlyDates: []string{"2000-01"}}
	q := engine.BacktestInput{AnnualSpending: math.MaxFloat64, CurrentAge: 65, LifeExpectancy: new(67.)}
	if _, err := h.BacktestJSON(q); err == nil {
		t.Fatal("unrepresentable total shortfall")
	}
}

func TestHistoricalSafeSpendingFundingShare(t *testing.T) {
	for _, tc := range []struct {
		share         *float64
		applied, want float64
	}{{nil, .95, 600}, {new(1.), 1, 600}, {new(2. / 3), 2. / 3, 1200}, {new(1. / 3), 1. / 3, 2400}, {new(.667), .667, 600}} {
		checkHistorical(t, []float64{-.5, 0, 1}, 1, engine.BacktestOptions{ScenarioCount: new(1), IncludeMaxSafeSpending: true, SafeSpendingFundingShare: tc.share}, 100, 0, func(r engine.BacktestResult) {
			if r.MaximumSafeAnnualSpending == nil || *r.MaximumSafeAnnualSpending != tc.want || r.SafeSpendingFundingShare != tc.applied {
				t.Fatal(r)
			}
		})
	}
	c := isolatedCLI(t)
	h := engine.History{MonthlyReturns: []float64{0}, YearlyDates: []string{"2000-01"}}
	market, _ := json.Marshal(h)
	path := c.write("share.json", string(market))
	for _, bad := range []float64{-1, 0, 1.01} {
		q := engine.BacktestInput{CurrentAge: 65, LifeExpectancy: new(65. + 1./12), Options: engine.BacktestOptions{SafeSpendingFundingShare: &bad}}
		if _, err := h.BacktestJSON(q); err == nil {
			t.Fatal(bad)
		}
		input, _ := json.Marshal(q)
		if _, err := c.call(string(input), "invest", "backtest", "-market", path, "-"); err == nil {
			t.Fatal(bad)
		}
	}
}

func TestHistoricalCashReturn(t *testing.T) {
	for _, tc := range []struct {
		months                       int
		cash, rate, fee, stock, want float64
	}{{12, 1, .05, .8, 0, 10500}, {12, 1, -.02, 0, 0, 9800}, {1, .5, .12, 0, .10, 5000*math.Pow(1.12, 1./12) + 5500}, {1, .5, -1, 0, 0, 5000}, {1, 0, .8, 0, .10, 11000}, {12, 1, 0, .99, 0, 10000}} {
		rets := make([]float64, tc.months)
		rets[0] = tc.stock
		checkHistorical(t, rets, tc.months, engine.BacktestOptions{CashFraction: tc.cash, CashAnnualRealReturn: tc.rate, AnnualFee: tc.fee}, 10000, 0, func(r engine.BacktestResult) {
			if math.Abs(r.HardestWindow.EndingReserve-tc.want) > 1e-7 {
				t.Fatal(r)
			}
		})
	}
	h := engine.History{MonthlyReturns: []float64{0}, YearlyDates: []string{"2000-01"}}
	c := isolatedCLI(t)
	market, _ := json.Marshal(h)
	path := c.write("cash-yield.json", string(market))
	for _, bad := range []float64{1.01, -1.01} {
		q := engine.BacktestInput{CurrentAge: 65, LifeExpectancy: new(65. + 1./12), Options: engine.BacktestOptions{CashAnnualRealReturn: bad}}
		if _, err := h.BacktestJSON(q); err == nil {
			t.Fatal(bad)
		}
		raw, _ := json.Marshal(q)
		if _, err := c.call(string(raw), "invest", "backtest", "-market", path, "-"); err == nil {
			t.Fatal(bad)
		}
	}
}

func TestPropertyConventionalIRR(t *testing.T) {
	for _, tc := range []struct {
		years            int
		rent, sale, want float64
	}{{2, 200, 100, 2}, {1, 0, .5, -.995}, {1, 0, 100, 0}, {2, 0, 121, .10}} {
		q := fmt.Sprintf(`{"purchasePrice":100,"downPaymentPercent":1,"closingCostsPercent":0,"sellingCostPct":0,"annualNetCashFlow":%v,"holdYears":%d,"salePriceOverride":%v}`, tc.rent, tc.years, tc.sale)
		checkSpecialist(t, "property-return", q, func(r map[string]any) {
			b := r["opportunityCost"].(map[string]any)["breakevenIndexReturn"]
			if r["annualizedMethod"] != "IRR" || b == nil || math.Abs(b.(float64)-tc.want) > 1e-9 || math.Abs(r["annualizedReturnPct"].(float64)-tc.want) > 1e-9 {
				t.Fatal(r)
			}
		})
	}
	for _, q := range []string{`{"purchasePrice":100,"downPaymentPercent":1,"closingCostsPercent":0,"salePriceOverride":0,"holdYears":1,"annualNetCashFlow":0}`, `{"purchasePrice":1000,"downPaymentPercent":0.1,"closingCostsPercent":0,"mortgageRate":0,"mortgageTermYears":30,"holdYears":2,"annualNetCashFlow":300,"sellingCostPct":0,"salePriceOverride":340}`} {
		checkSpecialist(t, "property-return", q, func(r map[string]any) {
			if r["annualizedMethod"] != "CAGR" || r["opportunityCost"].(map[string]any)["breakevenIndexReturn"] != nil {
				t.Fatal(r)
			}
		})
	}
}

func TestTaxLotIRAReplacement(t *testing.T) {
	for _, tc := range []struct {
		account, asset, date string
		enable               bool
		basis, permanent     float64
	}{{"traditional_ira", "equity", "2026-05-02", false, 40, 60}, {"roth_ira", "equity", "2026-07-01", false, 40, 60}, {"taxable", "equity", "2026-06-01", false, 100, 0}, {"roth_ira", "equity", "2026-07-02", false, 40, 0}, {"roth_ira", "crypto", "2026-06-01", false, 0, 0}, {"roth_ira", "crypto", "2026-06-01", true, 40, 60}} {
		q := fmt.Sprintf(`{"assetType":%q,"filingStatus":"single","ordinaryTaxableIncome":0,"lots":[{"id":"A","acquireDate":"2024-01-01","quantity":10,"costBasis":200}],"saleDate":"2026-06-01","saleQuantity":10,"currentPrice":10,"method":"FIFO","applyCryptoWashSale":%v,"recentPurchases":[{"date":"2026-06-01","quantity":4,"costBasis":40},{"date":%q,"quantity":6,"account":%q,"costBasis":60}]}`, tc.asset, tc.enable, tc.date, tc.account)
		checkSpecialist(t, "tax-lots", q, func(r map[string]any) {
			if r["basisAdjustment"] != tc.basis || r["permanentlyDisallowedLoss"] != tc.permanent || r["washSaleDisallowedLoss"] != tc.basis+tc.permanent {
				t.Fatal(r)
			}
			var basis, perm float64
			for _, row := range r["replacementAdjustments"].([]any) {
				v := row.(map[string]any)
				basis += v["basisAdjustment"].(float64)
				perm += v["permanentlyDisallowedLoss"].(float64)
				if v["account"] != "taxable" && v["adjustedReplacementBasis"] != nil {
					t.Fatal(v)
				}
			}
			if basis != tc.basis || perm != tc.permanent {
				t.Fatal(r)
			}
		})
	}
	c := isolatedCLI(t)
	q := strings.Replace(c.must("", "invest", "example", "tax-lots"), `"date": "2026-06-10"`, `"date": "2026-06-10","account":"unknown"`, 1)
	if _, err := (engine.History{}).Calculate("tax-lots", json.RawMessage(q)); err == nil {
		t.Fatal("accepted unknown account")
	}
	out, err := c.call(q, "--json", "invest", "calculate", "tax-lots", "-")
	var e envelope
	if err == nil || json.Unmarshal([]byte(out), &e) != nil || e.Error == nil || e.Error.Pointer != "/recentPurchases/0/account" {
		t.Fatal(out)
	}
}

func TestInclusiveRebalancingBands(t *testing.T) {
	for _, tc := range []struct {
		name                         string
		stocks, bonds, deposit       float64
		openingOutside, finalOutside bool
		trades                       int
	}{
		{"upper endpoint", 55000, 45000, 0, false, false, 0},
		{"lower endpoint", 45000, 55000, 0, false, false, 0},
		{"inside", 54999, 45001, 0, false, false, 0},
		{"one dollar above", 55001, 44999, 0, true, true, 2},
		{"one dollar below", 44999, 55001, 0, true, true, 2},
		{"one cent outside", 55000.01, 44999.99, 0, true, true, 2},
		{"smaller exact boundary", 55, 45, 0, false, false, 0},
		{"deposit reaches endpoint", 55000, 44000, 1000, true, false, 0},
		{"deposit still outside", 55001, 43999, 1000, true, true, 2},
		{"at target", 50000, 50000, 0, false, false, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			q := fmt.Sprintf(`{"filingStatus":"single","ordinaryTaxableIncome":0,"rebalanceBandPct":0.05,"holdings":[{"assetClass":"us_equity","account":"taxable","marketValue":%v,"costBasis":%v},{"assetClass":"bonds","account":"taxable","marketValue":%v,"costBasis":%v}],"targets":[{"assetClass":"us_equity","targetPct":0.5},{"assetClass":"bonds","targetPct":0.5}],"newContributions":%v}`, tc.stocks, tc.stocks, tc.bonds, tc.bonds, tc.deposit)
			checkSpecialist(t, "portfolio-rebalance", q, func(r map[string]any) {
				for field, want := range map[string]bool{"drift": tc.openingOutside, "post_contribution_drift": tc.finalOutside} {
					for _, v := range r[field].([]any) {
						if v.(map[string]any)["beyondBand"] != want {
							t.Fatalf("%s: %v", field, v)
						}
					}
				}
				if r["needs_rebalancing"] != tc.finalOutside || len(r["trades"].([]any)) != tc.trades {
					t.Fatal(r)
				}
			})
		})
	}
}

func TestSeppRatePermittedAboveTenPercent(t *testing.T) {
	input := `{"accountBalance":100000,"age":50,"method":"amortization","interestRate":0.101,"priorMonth120PercentMidtermRate":0.101,"secondPriorMonth120PercentMidtermRate":0.1}`
	checkSpecialist(t, "72t-sepp", input, func(r map[string]any) {
		if r["interestRateOk"] != true || r["maxInterestRate"] != 0.101 {
			t.Fatal(r)
		}
	})
}
