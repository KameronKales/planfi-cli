package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/KameronKales/planfi-cli/planning"
)

func operationResult(t *testing.T, c cliTest, body string, args ...string) json.RawMessage {
	t.Helper()
	out := c.must(body, append([]string{"--json"}, args...)...)
	var e envelope
	if err := json.Unmarshal([]byte(out), &e); err != nil || !e.OK || e.APIVersion != 1 || e.Error != nil || len(e.Result) == 0 {
		t.Fatalf("%v: invalid success envelope %s", args, out)
	}
	return e.Result
}

func field[T any](t *testing.T, object json.RawMessage, name string) T {
	t.Helper()
	var fields map[string]json.RawMessage
	var value T
	if err := json.Unmarshal(object, &fields); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(fields[name], &value); err != nil {
		t.Fatalf("field %s absent or wrong type: %v", name, err)
	}
	return value
}

func testPlan() planning.Plan {
	return planning.Plan{Age: 40, RetirementAge: 65, Years: 10, LifeExpectancy: 90, AnnualSpendingUSD: 36000, WithdrawalRate: .04, InflationRate: .02,
		Stocks: planning.Account{InitialUSD: 1200, MonthlyContributionUSD: 75}, Cash: planning.Account{InitialUSD: 900, MonthlyContributionUSD: 25}}
}

func TestForecastOperationV1(t *testing.T) {
	c := isolatedCLI(t)
	plan := testPlan()
	input, err := json.Marshal(plan)
	if err != nil {
		t.Fatal(err)
	}
	rows, err := planning.Forecast(t.Context(), plan, 12)
	if err != nil {
		t.Fatal(err)
	}
	report := operationResult(t, c, string(input), "invest", "forecast", "-monthly", "-months", "12", "-")
	data := field[json.RawMessage](t, report, "data")
	wire := field[[]json.RawMessage](t, data, "summary")
	if len(rows) != 13 || len(wire) != 13 {
		t.Fatalf("rows Go %d CLI %d", len(rows), len(wire))
	}
	for i, row := range rows {
		// Zero growth and $100 in contributions per month make this independent of the engine.
		want := 2100 + float64(i)*100
		cash := 900 + float64(i)*25
		num := field[json.RawMessage](t, wire[i], "_num")
		if row.Month != i || row.NetWorthUSD != want || row.LiquidNetWorthUSD != want || row.CashUSD != cash ||
			field[float64](t, num, "totalNetWorth") != want || field[float64](t, num, "liquidNetWorth") != want || field[float64](t, num, "cashValue") != cash {
			t.Fatalf("month %d: Go %+v, CLI %s", i, row, num)
		}
	}
	if _, err := os.Stat(os.Getenv("PLANFI_DB")); !os.IsNotExist(err) {
		t.Fatalf("stateless forecast touched the household database: %v", err)
	}
	for _, months := range []int{-1, 0, 1441} {
		if _, err := planning.Forecast(t.Context(), plan, months); err == nil {
			t.Fatalf("accepted horizon %d", months)
		}
	}
	if _, err := planning.ForecastDocument(t.Context(), json.RawMessage(`{"age":"forty"}`), 1); err == nil {
		t.Fatal("accepted invalid plan")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := planning.Forecast(ctx, plan, 12); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation: %v", err)
	}
}

func TestBudgetAndReviewOperationsV1(t *testing.T) {
	c := isolatedCLI(t)
	ctx := t.Context()
	h, err := planning.Open(ctx, os.Getenv("PLANFI_DB"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { h.Close() })
	month, err := h.MonthlyBudget(ctx, "2024-02")
	if err != nil || month.OpeningCents != nil || month.ClosingCents != nil {
		t.Fatalf("empty month %+v, %v", month, err)
	}
	empty := operationResult(t, c, `{"month":"2024-02"}`, "budget", "monthly-overview", "-")
	if string(field[json.RawMessage](t, empty, "closing_cents")) != "null" {
		t.Fatal("missing cash must be null")
	}
	rev, err := h.SetOpeningCash(ctx, "2024-02-01", 100005, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.SetOpeningCash(ctx, "2024-02-01", 0, "stale"); !errors.Is(err, planning.ErrRevisionConflict) {
		t.Fatalf("stale revision: %v", err)
	}
	// A monthly bill anchored on Jan 31 posts on leap day. Keep the odd cents to catch rounding.
	for _, entry := range []planning.Entry{
		{ID: "bill", Name: "Bill", Kind: "expense", StartDate: "2024-01-31", AmountCents: 20007, Frequency: "monthly"},
		{ID: "pay", Name: "Pay", Kind: "income", StartDate: "2024-02-02", AmountCents: 30009, Frequency: "once"},
	} {
		if _, err := h.SaveEntry(ctx, entry, ""); err != nil {
			t.Fatal(err)
		}
	}
	m, err := h.MonthlyBudget(ctx, "2024-02")
	if err != nil {
		t.Fatal(err)
	}
	wire := operationResult(t, c, `{"month":"2024-02"}`, "budget", "monthly-overview", "-")
	if m.OpeningCents == nil || m.ClosingCents == nil {
		t.Fatalf("missing balances: %+v", m)
	}
	checks := []struct {
		key           string
		goValue, want int64
	}{
		{"opening_cents", *m.OpeningCents, 100005}, {"income_cents", m.IncomeCents, 30009}, {"expense_cents", m.ExpenseCents, 20007},
		{"net_change_cents", m.NetChangeCents, 10002}, {"closing_cents", *m.ClosingCents, 110007},
	}
	for _, check := range checks {
		if got := field[int64](t, wire, check.key); got != check.want || check.goValue != check.want {
			t.Fatalf("%s: CLI %d, Go %d, want %d", check.key, got, check.goValue, check.want)
		}
	}
	if err := h.CreateScenario(ctx, "base", testPlan()); err != nil {
		t.Fatal(err)
	}
	if err := h.CreateScenario(ctx, "base", testPlan()); err == nil {
		t.Fatal("duplicate scenario overwrote a plan")
	}
	if _, err := h.Review(ctx, "absent", "2024-02-29"); !errors.Is(err, planning.ErrScenarioNotFound) {
		t.Fatalf("missing scenario: %v", err)
	}
	if _, err := h.Review(ctx, "base", "2999-01-01"); err == nil {
		t.Fatal("accepted future review")
	}
	checkReview := func(cash float64) {
		t.Helper()
		r, err := h.Review(ctx, "base", "2024-02-29")
		if err != nil {
			t.Fatal(err)
		}
		raw := operationResult(t, c, "", "review", "-plan", "base", "-as-of", "2024-02-29")
		b := field[json.RawMessage](t, raw, "openingBalancesUSD")
		if r.Scenario != "base" || r.AsOf != "2024-02-29" || r.EngineVersion != releaseVersion || r.CashUSD != cash || r.StocksUSD != 1200 || r.NetWorthUSD != 1200+cash ||
			field[float64](t, b, "totalNetWorth") != r.NetWorthUSD || field[float64](t, b, "cashValue") != cash || field[string](t, raw, "cashSource") != r.CashSource || r.CashSource == "" {
			t.Fatalf("unexpected review %+v", r)
		}
	}
	checkProjection := func(wantCash float64) {
		t.Helper()
		rows, err := h.Forecast(ctx, "base", 1)
		if err != nil {
			t.Fatal(err)
		}
		r := operationResult(t, c, "", "invest", "forecast", "-monthly", "-months", "1", "@base")
		points := field[[]json.RawMessage](t, field[json.RawMessage](t, r, "data"), "summary")
		if len(points) != 2 || len(rows) != 2 || rows[0].CashUSD != wantCash || rows[0].NetWorthUSD != wantCash+1200 ||
			field[float64](t, field[json.RawMessage](t, points[0], "_num"), "cashValue") != wantCash {
			t.Fatalf("saved forecast for $%v: %+v", wantCash, rows)
		}
	}
	checkReview(900)
	checkProjection(900)
	c.must("", "invest", "use-budget-cash", "-plan", "base", "-month", "2024-02", "-link")
	checkReview(1100.07)
	if _, err := h.SetOpeningCash(ctx, "2024-02-01", 101005, rev); err != nil {
		t.Fatal(err)
	}
	checkReview(1110.07)
	checkProjection(1110.07)
	dates := operationResult(t, c, "", "review", "-plan", "base", "-list")
	if string(dates) != "[]" {
		t.Fatalf("preview saved a review: %s", dates)
	}
}

func TestOperationFailuresV1(t *testing.T) {
	c := isolatedCLI(t)
	for _, tc := range []struct {
		args []string
		body string
	}{
		{[]string{"invest", "forecast", "-monthly", "-months", "1441", "-"}, string(mustPlanJSON(t))},
		{[]string{"budget", "monthly-overview", "-"}, `{"month":"2024-13"}`},
		{[]string{"review", "-plan", "missing", "-as-of", "2024-02-29"}, ""},
	} {
		out, err := c.call(tc.body, append([]string{"--json"}, tc.args...)...)
		var e envelope
		if err == nil || json.Unmarshal([]byte(out), &e) != nil || e.OK || e.APIVersion != 1 || e.Error == nil || e.Error.Code != "command_failed" || len(e.Result) != 0 {
			t.Fatalf("%v: %s, %v", tc.args, out, err)
		}
	}
	if _, err := planning.Open(t.Context(), ""); err == nil {
		t.Fatal("library implicitly opened default household")
	}
	h, err := planning.Open(t.Context(), filepath.Join(c.dir, "other.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	if _, err := h.MonthlyBudget(t.Context(), "2024-13"); err == nil {
		t.Fatal("accepted invalid month")
	}
}

func mustPlanJSON(t *testing.T) []byte {
	t.Helper()
	raw, err := json.Marshal(testPlan())
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestAdvancedForecastDocumentAndZeroCash(t *testing.T) {
	c := isolatedCLI(t)
	ctx := t.Context()
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(mustPlanJSON(t), &doc); err != nil {
		t.Fatal(err)
	}
	doc["debts"] = json.RawMessage(`[{"name":"Loan","balance":250,"rate":0,"minPayment":10,"extraPayment":0,"assetValue":0}]`)
	raw, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	rows, err := planning.ForecastDocument(ctx, raw, 1)
	if err != nil {
		t.Fatal(err)
	}
	if rows[0].NetWorthUSD != 1850 {
		t.Fatalf("debt omitted: %+v", rows[0])
	}
	h, err := planning.Open(ctx, os.Getenv("PLANFI_DB"))
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	if err := h.CreateScenarioDocument(ctx, "loan", raw); err != nil {
		t.Fatal(err)
	}
	saved, err := h.Forecast(ctx, "loan", 1)
	if err != nil || saved[0] != rows[0] {
		t.Fatalf("saved advanced plan: %+v, %v", saved, err)
	}
	if _, err := h.SetOpeningCash(ctx, "2024-01-01", 0, ""); err != nil {
		t.Fatal(err)
	}
	m, err := h.MonthlyBudget(ctx, "2024-01")
	if err != nil || m.ClosingCents == nil || *m.ClosingCents != 0 {
		t.Fatalf("known zero %+v, %v", m, err)
	}
	// A second household opened alongside this one cannot see its saved plan or cash.
	other, err := planning.Open(ctx, filepath.Join(c.dir, "independent.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	if _, err := other.Forecast(ctx, "loan", 1); !errors.Is(err, planning.ErrScenarioNotFound) {
		t.Fatalf("independent household: %v", err)
	}
	if m, err := other.MonthlyBudget(ctx, "2024-01"); err != nil || m.ClosingCents != nil {
		t.Fatalf("unexpected other balance: %+v, %v", m, err)
	}
}
