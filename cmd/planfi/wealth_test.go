package main

import (
	"encoding/json"
	"testing"

	"github.com/KameronKales/planfi-cli/planning"
)

func TestWealthTaxLotSale(t *testing.T) {
	c := isolatedCLI(t)
	type lot struct {
		ID       string  `json:"id"`
		Quantity float64 `json:"quantity"`
		Cost     float64 `json:"costBasis"`
		Date     string  `json:"acquireDate"`
	}
	sale := func(lots []lot, ord, qty, price float64, extra map[string]any) string {
		m := map[string]any{"filingStatus": "single", "ordinaryTaxableIncome": ord, "lots": lots, "saleQuantity": qty, "currentPrice": price, "saleDate": "2026-06-01", "method": "FIFO", "taxYear": 2026}
		for k, v := range extra {
			m[k] = v
		}
		b, err := json.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	run := func(body string) json.RawMessage {
		return operationResult(t, c, body, "invest", "calculate", "tax-lots", "-")
	}
	one := []lot{{"short", 1, 1000, "2026-01-02"}}
	// IRS Schedule X: tax(110000) - tax(10000) = 18998 - 1000.
	for _, tc := range []struct {
		body     string
		proceeds float64
	}{
		{sale(one, 10000, 1, 101000, nil), 83002},
		{sale(one, 10000, 1, 2000, nil), 1900},
		// A trade crossing $200k MAGI owes NIIT on the $500 excess.
		{sale(one, 199500, 1, 2000, nil), 1741},
		{sale(one, 199500, 1, 2000, map[string]any{"magi": 199900}), 1760},
		// $5,000 ST crosses the 12/22% boundary; the $1,000 LT stacks above it.
		{sale([]lot{{"short", 1, 1000, "2026-01-02"}, {"long", 1, 5000, "2020-04-01"}}, 48000, 2, 6000, nil), 10990},
	} {
		if got := field[float64](t, run(tc.body), "afterTaxProceeds"); got != tc.proceeds {
			t.Fatalf("after-tax proceeds %v, want %v", got, tc.proceeds)
		}
	}
	for _, tc := range []struct {
		buy, sell string
		long      bool
	}{
		{"2023-03-01", "2024-03-01", false}, {"2023-03-01", "2024-03-02", true},
		{"2024-02-29", "2025-02-28", false}, {"2024-02-29", "2025-03-01", true},
	} {
		r := run(sale([]lot{{"lot", 1, 1000, tc.buy}}, 10000, 1, 2000, map[string]any{"saleDate": tc.sell}))
		if got := field[float64](t, r, "realizedLongTermGain"); (got == 1000) != tc.long {
			t.Fatalf("%s to %s: LT %v", tc.buy, tc.sell, got)
		}
	}
	for _, tc := range []struct{ body, path string }{
		{sale(one, 0, 5, 1010, nil), "saleQuantity"},
		{sale([]lot{{"first", .25, 1, "2024-01-01"}, {"second", .75, 1, "2024-03-01"}}, 0, .5, 1010, map[string]any{"method": "SPECIFIC", "specificLotIds": []string{"first"}}), "saleQuantity"},
		{sale(one, 0, 1, 1010, map[string]any{"saleDate": "2025-01-01"}), "lots[0].acquireDate"},
		{sale(one, 0, 1, 1010, map[string]any{"saleDate": "2026-02-30"}), "saleDate"},
		{sale(one, 0, 1, 1010, map[string]any{"method": "SPECIFIC", "specificLotIds": []string{"absent"}}), "specificLotIds[0]"},
	} {
		out, err := c.call(tc.body, "--json", "invest", "calculate", "tax-lots", "-")
		var e envelope
		if err == nil || json.Unmarshal([]byte(out), &e) != nil || e.Error == nil || e.Error.Code != "invalid_input" || e.Error.Path != tc.path {
			t.Fatal(tc.path, out, err)
		}
	}
	// IRS Pub 550: 100 shares sold for $750 with $1,000 basis, 100
	// replacement shares for $800. The replacement position now has $1,050 basis.
	old := []lot{{"old", 100, 1000, "2025-01-01"}}
	buy := map[string]any{"date": "2026-06-10", "quantity": 100, "costBasis": 800}
	wash := func(purchases ...map[string]any) []map[string]float64 {
		r := run(sale(old, 10000, 100, 7.5, map[string]any{"recentPurchases": purchases}))
		rows := field[[]json.RawMessage](t, r, "replacementAdjustments")
		result := make([]map[string]float64, len(rows))
		for i, row := range rows {
			var item map[string]any
			if err := json.Unmarshal(row, &item); err != nil {
				t.Fatal(err)
			}
			result[i] = map[string]float64{}
			for k, v := range item {
				if n, ok := v.(float64); ok {
					result[i][k] = n
				}
			}
		}
		return result
	}
	matched := wash(buy)
	if len(matched) != 1 || matched[0]["adjustedReplacementBasis"] != 1050 || matched[0]["basisAdjustment"] != 250 {
		t.Fatal(matched)
	}
	delete(buy, "costBasis")
	matched = wash(buy)
	if _, ok := matched[0]["adjustedReplacementBasis"]; ok {
		t.Fatal("unknown basis fabricated", matched)
	}
	// Match by date, allocating 60 and then 40 shares to two replacements.
	matched = wash(map[string]any{"date": "2026-06-09", "quantity": 70, "costBasis": 700}, map[string]any{"date": "2026-05-29", "quantity": 60, "costBasis": 480})
	if len(matched) != 2 || matched[0]["purchaseIndex"] != 1 || matched[0]["adjustedReplacementBasis"] != 630 || matched[1]["matchedQuantity"] != 40 || matched[1]["adjustedReplacementBasis"] != 800 {
		t.Fatal(matched)
	}
}

func TestWealthRetirementDistributionsAreNotExpenses(t *testing.T) {
	c := isolatedCLI(t)
	for _, annual := range []int64{40000, 20000} {
		p := planning.Plan{Age: new(73.0), RetirementAge: new(73.0), Years: 1, DesiredAnnualSpend: new(planning.USDFromCents(annual * 100)), SafeWithdrawalRate: new(.04), Stocks: planning.Stocks{InitialValue: planning.USDFromCents(100000000)},
			SpendingStrategy: &planning.SpendingStrategy{Strategy: new(planning.SpendingStrategyStrategyKindConstantPct), CurrentAge: new(planning.Integer(73)), BirthYear: new(planning.Integer(1953)), LifeExpectancy: new(planning.Integer(95)), PortfolioValue: planning.USDFromCents(100000000), InitialWithdrawalRate: new(float64(annual) / 1000000)}}
		rows, err := planning.Forecast(t.Context(), p, 12)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range rows[1:] {
			if m.RetirementSpending.Required.Cents() != (annual*100+6)/12 || m.RetirementSpending.Unmet.Cents() != 0 {
				t.Fatal(m)
			}
		}
		if got := rows[12].NetWorth.Cents(); got != 100*(1000000-annual) {
			t.Fatal(got)
		}
	}
	r := operationResult(t, c, `{"birthYear":1953,"currentAge":73,"filingStatus":"single","growthRate":0,"otherTaxableIncome":0,"traditionalBalance":265000,"taxYear":2026}`, "invest", "calculate", "rmd-projection", "-")
	if got := field[float64](t, r, "first_rmd_amount"); got != 10000 {
		t.Fatal(got)
	}
}
