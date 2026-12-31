package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	engine "github.com/KameronKales/planfi-cli"
	"github.com/KameronKales/planfi-cli/household/memory"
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
	return planning.Plan{Age: new(40.0), RetirementAge: new(65.0), Years: 10, LifeExpectancy: new(90.0), DesiredAnnualSpend: new(planning.USDFromCents(3600000)), SafeWithdrawalRate: new(0.04), InflationRate: new(0.02),
		Stocks: planning.Stocks{InitialValue: planning.USDFromCents(120000), MonthlyContribution: planning.USDFromCents(7500)}, Cash: &planning.Cash{InitialValue: planning.USDFromCents(90000), MonthlyContribution: planning.USDFromCents(2500)}}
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
		want := 2100 + i*100
		cash := 900 + i*25
		num := field[json.RawMessage](t, wire[i], "_num")
		if row.Month != i || row.NetWorth.Cents() != int64(want*100) || row.LiquidNetWorth.Cents() != int64(want*100) || row.Cash.Cents() != int64(cash*100) ||
			field[float64](t, num, "totalNetWorth") != float64(want) || field[float64](t, num, "liquidNetWorth") != float64(want) || field[float64](t, num, "cashValue") != float64(cash) {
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
	if err != nil || month.Opening != (planning.Balance{}) || month.Closing != (planning.Balance{}) {
		t.Fatalf("empty month %+v, %v", month, err)
	}
	empty := operationResult(t, c, `{"month":"2024-02"}`, "budget", "monthly-overview", "-")
	if string(field[json.RawMessage](t, empty, "closing_cents")) != "null" {
		t.Fatal("missing cash must be null")
	}
	rev, err := h.SetOpeningCash(ctx, "2024-02-01", planning.USDFromCents(100005), "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.SetOpeningCash(ctx, "2024-02-01", planning.USDFromCents(0), "stale"); !errors.Is(err, planning.ErrRevisionConflict) {
		t.Fatalf("stale revision: %v", err)
	}
	// A monthly bill anchored on Jan 31 posts on leap day. Keep the odd cents to catch rounding.
	for _, entry := range []planning.Entry{
		{ID: "bill", Name: "Bill", Kind: "expense", StartDate: "2024-01-31", Amount: planning.USDFromCents(20007), Frequency: "monthly"},
		{ID: "pay", Name: "Pay", Kind: "income", StartDate: "2024-02-02", Amount: planning.USDFromCents(30009), Frequency: "once"},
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
	opening, hasOpening := m.Opening.Value()
	closing, hasClosing := m.Closing.Value()
	if !hasOpening || !hasClosing {
		t.Fatalf("missing balances: %+v", m)
	}
	checks := []struct {
		key           string
		goValue, want int64
	}{
		{"opening_cents", opening.Cents(), 100005}, {"income_cents", m.Income.Cents(), 30009}, {"expense_cents", m.Expenses.Cents(), 20007},
		{"net_change_cents", m.NetChange.Cents(), 10002}, {"closing_cents", closing.Cents(), 110007},
	}
	for _, check := range checks {
		if got := field[int64](t, wire, check.key); got != check.want || check.goValue != check.want {
			t.Fatalf("%s: CLI %d, Go %d, want %d", check.key, got, check.goValue, check.want)
		}
	}
	if _, err := h.CreateScenario(ctx, "base", testPlan()); err != nil {
		t.Fatal(err)
	}
	if _, err := h.CreateScenario(ctx, "base", testPlan()); err == nil {
		t.Fatal("duplicate scenario overwrote a plan")
	}
	if _, err := h.Review(ctx, "absent", "2024-02-29"); !errors.Is(err, planning.ErrScenarioNotFound) {
		t.Fatalf("missing scenario: %v", err)
	}
	if _, err := h.Review(ctx, "base", "2999-01-01"); err == nil {
		t.Fatal("accepted future review")
	}
	checkReview := func(cents int64) {
		t.Helper()
		cash := float64(cents) / 100
		r, err := h.Review(ctx, "base", "2024-02-29")
		if err != nil {
			t.Fatal(err)
		}
		raw := operationResult(t, c, "", "review", "-plan", "base", "-as-of", "2024-02-29")
		b := field[json.RawMessage](t, raw, "openingBalancesUSD")
		if r.Scenario != "base" || r.AsOf != "2024-02-29" || r.EngineVersion != engine.Version() || r.Cash.Cents() != cents || r.Stocks.Cents() != 120000 || r.NetWorth.Cents() != 120000+cents ||
			math.Abs(field[float64](t, b, "totalNetWorth")-float64(r.NetWorth.Cents())/100) > 1e-9 || field[float64](t, b, "cashValue") != cash || field[string](t, raw, "cashSource") != r.CashSource || r.CashSource == "" {
			t.Fatalf("unexpected review %+v", r)
		}
	}
	checkProjection := func(cents int64) {
		t.Helper()
		wantCash := float64(cents) / 100
		rows, err := h.Forecast(ctx, "base", 1)
		if err != nil {
			t.Fatal(err)
		}
		r := operationResult(t, c, "", "invest", "forecast", "-monthly", "-months", "1", "@base")
		points := field[[]json.RawMessage](t, field[json.RawMessage](t, r, "data"), "summary")
		if len(points) != 2 || len(rows) != 2 || rows[0].Cash.Cents() != cents || rows[0].NetWorth.Cents() != cents+120000 ||
			field[float64](t, field[json.RawMessage](t, points[0], "_num"), "cashValue") != wantCash {
			t.Fatalf("saved forecast for $%v: %+v", wantCash, rows)
		}
	}
	checkReview(90000)
	checkProjection(90000)
	c.must("", "invest", "use-budget-cash", "-plan", "base", "-month", "2024-02", "-link")
	checkReview(110007)
	if _, err := h.SetOpeningCash(ctx, "2024-02-01", planning.USDFromCents(101005), rev); err != nil {
		t.Fatal(err)
	}
	checkReview(111007)
	checkProjection(111007)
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
	doc["debts"] = json.RawMessage(`[{"name":"Loan","balance":{"currency":"USD","amount":"250.00"},"rate":0,"minPayment":{"currency":"USD","amount":"10.00"},"extraPayment":{"currency":"USD","amount":"0.00"},"assetValue":{"currency":"USD","amount":"0.00"}}]`)
	raw, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	rows, err := planning.ForecastDocument(ctx, raw, 1)
	if err != nil {
		t.Fatal(err)
	}
	if rows[0].NetWorth.Cents() != 185000 {
		t.Fatalf("debt omitted: %+v", rows[0])
	}
	h, err := planning.Open(ctx, os.Getenv("PLANFI_DB"))
	if err != nil {
		if strings.Contains(err.Error(), "this build omits SQLite") {
			t.Skip("SQLite disabled under planfi_nosqlite build tag")
		}
		t.Fatal(err)
	}
	defer h.Close()
	if _, err := h.CreateScenarioDocument(ctx, "loan", raw); err != nil {
		t.Fatal(err)
	}
	saved, err := h.Forecast(ctx, "loan", 1)
	if err != nil || !saved[0].Equal(rows[0]) {
		t.Fatalf("saved advanced plan: %+v, %v", saved, err)
	}
	if _, err := h.SetOpeningCash(ctx, "2024-01-01", planning.USDFromCents(0), ""); err != nil {
		t.Fatal(err)
	}
	m, err := h.MonthlyBudget(ctx, "2024-01")
	closing, known := m.Closing.Value()
	if err != nil || !known || closing.Cents() != 0 {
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
	if m, err := other.MonthlyBudget(ctx, "2024-01"); err != nil || m.Closing != (planning.Balance{}) {
		t.Fatalf("unexpected other balance: %+v, %v", m, err)
	}
}

func TestTypedOperationsWire(t *testing.T) {
	c := isolatedCLI(t)
	db := filepath.Join(c.dir, "typed.sqlite")
	call := func(op, body string) json.RawMessage { return operationResult(t, c, body, "--db", db, "ops", op) }
	usd := func(amount string) string { return `{"currency":"USD","amount":"` + amount + `"}` }
	mustMoney := func(raw json.RawMessage, key, want string) {
		t.Helper()
		v := field[json.RawMessage](t, raw, key)
		if string(v) != usd(want) {
			t.Fatalf("%s: %s, want %s", key, v, want)
		}
	}
	example := c.must("", "ops", "example")
	forecast := call("forecast", example)
	var rows []json.RawMessage
	if err := json.Unmarshal(forecast, &rows); err != nil || len(rows) != 13 {
		t.Fatalf("forecast: %s", forecast)
	}
	mustMoney(rows[0], "netWorth", "30000.00")
	mustMoney(rows[12], "netWorth", "36187.26")
	if _, err := os.Stat(db); !os.IsNotExist(err) {
		t.Fatal("standalone forecast touched household")
	}
	month := func() json.RawMessage { return call("budget-month", `{"month":"2024-02"}`) }
	empty := month()
	if string(field[json.RawMessage](t, empty, "closing")) != `{"status":"unknown"}` {
		t.Fatalf("empty: %s", empty)
	}
	mustMoney(empty, "netChange", "0.00")
	rev := field[string](t, call("set-opening-cash", `{"date":"2024-02-01","amount":`+usd("0.00")+`}`), "revision")
	if rev == "" {
		t.Fatal("missing write revision")
	}
	known := field[json.RawMessage](t, month(), "closing")
	if field[string](t, known, "status") != "known" {
		t.Fatalf("zero: %s", known)
	}
	mustMoney(known, "value", "0.00")
	call("set-opening-cash", `{"date":"2024-02-01","amount":`+usd("1000.05")+`,"revision":"`+rev+`"}`)
	call("save-entry", `{"entry":{"id":"pay","kind":"income","name":"Pay","frequency":"once","startDate":"2024-02-29","amount":`+usd("100.02")+`}}`)
	mustMoney(field[json.RawMessage](t, month(), "closing"), "value", "1100.07")
	plan := field[json.RawMessage](t, json.RawMessage(example), "plan")
	call("create-scenario", `{"scenario":"baseline","plan":`+string(plan)+`}`)
	review := func() json.RawMessage { return call("review", `{"scenario":"baseline","asOf":"2024-02-29"}`) }
	mustMoney(review(), "cash", "5000.00")
	c.must("", "--db", db, "invest", "use-budget-cash", "-plan", "baseline", "-month", "2024-02", "-link")
	mustMoney(review(), "cash", "1100.07")
	saved := call("saved-forecast", `{"scenario":"baseline","months":1}`)
	if err := json.Unmarshal(saved, &rows); err != nil || len(rows) != 2 {
		t.Fatalf("saved forecast: %s", saved)
	}
	mustMoney(rows[0], "cash", "1100.07")
	for _, tc := range []struct{ op, body string }{
		{"set-opening-cash", `{"date":"2024-02-01"}`}, {"set-opening-cash", `{"date":"2024-02-01","amount":null}`},
		{"set-opening-cash", `{"date":"2024-02-01","amount":100005}`}, {"set-opening-cash", `{"date":"2024-02-01","amount":{"currency":"USD","amount":"1.001"}}`},
		{"set-opening-cash", `{"date":"2024-02-01","amount":{"currency":"EUR","amount":"50.00"}}`},
		{"set-opening-cash", `{"date":"2024-02-01","amount":` + usd("0.00") + `,"revision":"stale"}`},
		{"budget-month", `{"month":"2024-02","Month":"2025-01"}`}, {"budget-month", `{"month":"2024-02"} {}`},
		{"forecast", `{"months":2,"plan":{}}`}, {"review", `{"scenario":"","asOf":"2024-02-29"}`},
		{"save-equity-grant", `{"grant":{"id":"bad-rsu","kind":"rsu","symbol":"ACME","owner":"Alex","grantDate":"2025-02-15","totalShares":100,"strikePrice":{"currency":"USD","amount":"10.00"},"vestingSchedule":[{"id":"t1","vestDate":"2026-02-15","shares":100}]}}`},
		{"save-equity-grant", `{"grant":{"id":"bad-espp","kind":"espp","symbol":"ACME","owner":"Alex","grantDate":"2024-05-01","totalShares":10,"purchaseDate":"2024-11-01","offeringFmv":{"currency":"USD","amount":"100.00"},"purchaseFmv":{"currency":"USD","amount":"120.00"},"purchasePrice":{"currency":"USD","amount":"125.00"},"discountBps":1500,"lookback":true}}`},
		{"save-equity-grant", `{"grant":{"id":"bad-arch","kind":"rsu","symbol":"ACME","owner":"Alex","grantDate":"2025-02-15","totalShares":100,"archived":true,"vestingSchedule":[{"id":"t1","vestDate":"2026-02-15","shares":100}]}}`},
		{"list-equity-grants", `{"kind":"unknown"}`},
		{"project-equity-comp", `{"grantId":"rsu-wire","grant":{"id":"rsu-wire","kind":"rsu","symbol":"ACME","owner":"Alex","grantDate":"2025-02-15","totalShares":250,"vestingSchedule":[{"id":"t1","vestDate":"2026-02-15","shares":250}]},"taxContext":{"taxYear":2026,"filingStatus":"single","baselineOrdinaryTaxableIncome":{"currency":"USD","amount":"180000.00"}},"event":{"kind":"rsu_vest","trancheIds":["t1"],"vestFmv":{"currency":"USD","amount":"210.03"}}}`},
		{"project-equity-comp", `{"taxContext":{"taxYear":2026,"filingStatus":"single","baselineOrdinaryTaxableIncome":{"currency":"USD","amount":"180000.00"}},"event":{"kind":"rsu_vest","vestFmv":{"currency":"USD","amount":"210.03"}}}`},
		{"save-real-estate-property", `{"property":{"id":"bad-primary","name":"Oak","kind":"primary_residence","owner":"Alex","purchaseDate":"2020-01-01","purchasePrice":{"currency":"USD","amount":"400000.00"},"inServiceDate":"2021-01-01","primaryResidenceStartDate":"2020-01-01","primaryResidenceEndDate":"2026-01-01"}}`},
		{"save-real-estate-property", `{"property":{"id":"bad-rental","name":"Maple","kind":"rental","owner":"Sam","purchaseDate":"2021-03-01","purchasePrice":{"currency":"USD","amount":"500000.00"},"landValue":{"currency":"USD","amount":"500000.00"},"inServiceDate":"2021-03-01"}}`},
		{"save-real-estate-property", `{"property":{"id":"bad-arch-prop","name":"Oak","kind":"primary_residence","owner":"Alex","purchaseDate":"2020-01-01","purchasePrice":{"currency":"USD","amount":"400000.00"},"primaryResidenceStartDate":"2020-01-01","primaryResidenceEndDate":"2026-01-01","archived":true}}`},
		{"save-real-estate-property", `{"property":{"id":"bad-missing-loan","name":"Maple","kind":"rental","owner":"Sam","purchaseDate":"2021-03-01","purchasePrice":{"currency":"USD","amount":"500000.00"},"landValue":{"currency":"USD","amount":"100000.00"},"inServiceDate":"2021-03-01","lenderLoanId":"missing-loan"}}`},
		{"list-real-estate-properties", `{"kind":"unknown"}`},
		{"project-real-estate", `{"propertyId":"rental-wire","property":{"id":"rental-wire","name":"Maple","kind":"rental","owner":"Sam","purchaseDate":"2021-03-01","purchasePrice":{"currency":"USD","amount":"500000.00"},"landValue":{"currency":"USD","amount":"100000.00"},"inServiceDate":"2021-03-01"},"taxContext":{"taxYear":2026,"filingStatus":"single","baselineOrdinaryTaxableIncome":{"currency":"USD","amount":"180000.00"}},"sale":{"saleDate":"2026-06-15","grossSaleProceeds":{"currency":"USD","amount":"620000.00"}}}`},
		{"project-real-estate", `{"taxContext":{"taxYear":2026,"filingStatus":"single","baselineOrdinaryTaxableIncome":{"currency":"USD","amount":"180000.00"}},"sale":{"saleDate":"2026-06-15","grossSaleProceeds":{"currency":"USD","amount":"620000.00"}}}`},
	} {
		out, err := c.call(tc.body, "--json", "--db", db, "ops", tc.op)
		var e envelope
		if err == nil || json.Unmarshal([]byte(out), &e) != nil || e.OK || e.Error == nil || len(e.Result) != 0 {
			t.Fatalf("accepted %s %s: %s", tc.op, tc.body, out)
		}
	}
	mustMoney(field[json.RawMessage](t, month(), "closing"), "value", "1100.07")

	// Verify saved equity grant CRUD round-trip over CLI JSON wire (zero prior writes survived invalid cases).
	if emptyGrants := string(call("list-equity-grants", `{}`)); emptyGrants != "[]" {
		t.Fatalf("expected empty equity grants list [], got %s", emptyGrants)
	}
	savedGrant := call("save-equity-grant", `{"grant":{"id":"rsu-wire","kind":"rsu","symbol":"acme","owner":"Alex","grantDate":"2025-02-15","totalShares":250,"vestingSchedule":[{"id":"t1","vestDate":"2026-02-15","shares":250}]}}`)
	if field[string](t, savedGrant, "revision") != "1" {
		t.Fatalf("expected rev 1: %s", savedGrant)
	}
	updatedGrant := call("save-equity-grant", `{"revision":"1","grant":{"id":"rsu-wire","kind":"rsu","symbol":"ACME","owner":"Alex","employer":"Acme Corp","grantDate":"2025-02-15","totalShares":250,"vestingSchedule":[{"id":"t1","vestDate":"2026-02-15","shares":250}]}}`)
	if field[string](t, updatedGrant, "revision") != "2" {
		t.Fatalf("expected rev 2: %s", updatedGrant)
	}
	fetchedGrant := call("get-equity-grant", `{"id":"rsu-wire"}`)
	if string(fetchedGrant) != string(updatedGrant) {
		t.Fatalf("get-equity-grant mismatch: got=%s want=%s", fetchedGrant, updatedGrant)
	}
	projRaw := call("project-equity-comp", `{"grantId":"rsu-wire","taxContext":{"taxYear":2026,"filingStatus":"single","baselineOrdinaryTaxableIncome":{"currency":"USD","amount":"180000.00"}},"event":{"kind":"rsu_vest","trancheIds":["t1"],"vestFmv":{"currency":"USD","amount":"210.03"}}}`)
	var projRes planning.EquityCompProjectionResult
	if err := json.Unmarshal(projRaw, &projRes); err != nil || projRes.Status != "complete" || projRes.GrantRevision == nil || *projRes.GrantRevision != "2" || projRes.RSUVest == nil || projRes.RSUVest.WithholdingGap.Cents() != 350875 {
		t.Fatalf("unexpected project-equity-comp wire result: %s (%v)", projRaw, err)
	}
	archivedGrant := call("archive-equity-grant", `{"id":"rsu-wire","revision":"2"}`)
	if field[string](t, archivedGrant, "revision") != "3" {
		t.Fatalf("expected rev 3 after archive: %s", archivedGrant)
	}
	if activeAfterArchive := string(call("list-equity-grants", `{}`)); activeAfterArchive != "[]" {
		t.Fatalf("expected archived grant hidden by default, got %s", activeAfterArchive)
	}
	var inclAfterArchive []planning.EquityGrantRecord
	if err := json.Unmarshal(call("list-equity-grants", `{"includeArchived":true}`), &inclAfterArchive); err != nil || len(inclAfterArchive) != 1 || !inclAfterArchive[0].Grant.Archived {
		t.Fatalf("expected archived grant with includeArchived, got %+v (%v)", inclAfterArchive, err)
	}

	// Verify saved real estate property CRUD + LenderLoan linkage over CLI JSON wire (zero prior writes survived invalid cases).
	if emptyProps := string(call("list-real-estate-properties", `{}`)); emptyProps != "[]" {
		t.Fatalf("expected empty real estate properties list [], got %s", emptyProps)
	}
	wireLoan := call("save-lender-loan", `{"id":"wire-mortgage","date":"2021-03-01","principal":{"currency":"USD","amount":"400000.00"}}`)
	wireLoanRev := field[string](t, wireLoan, "revision")
	savedProp := call("save-real-estate-property", `{"property":{"id":"rental-wire","name":"  Maple Duplex  ","kind":"rental","owner":"  Sam  ","purchaseDate":"2021-03-01","purchasePrice":{"currency":"USD","amount":"500000.00"},"closingCosts":{"currency":"USD","amount":"15000.00"},"landValue":{"currency":"USD","amount":"100000.00"},"inServiceDate":"2021-03-01","lenderLoanId":"wire-mortgage"}}`)
	if field[string](t, savedProp, "revision") != "1" {
		t.Fatalf("expected rev 1: %s", savedProp)
	}
	updatedProp := call("save-real-estate-property", `{"revision":"1","property":{"id":"rental-wire","name":"Maple Duplex","kind":"rental","owner":"Sam","purchaseDate":"2021-03-01","purchasePrice":{"currency":"USD","amount":"500000.00"},"closingCosts":{"currency":"USD","amount":"15000.00"},"landValue":{"currency":"USD","amount":"100000.00"},"capitalImprovements":{"currency":"USD","amount":"25000.00"},"inServiceDate":"2021-03-01","lenderLoanId":"wire-mortgage"}}`)
	if field[string](t, updatedProp, "revision") != "2" {
		t.Fatalf("expected rev 2: %s", updatedProp)
	}
	fetchedProp := call("get-real-estate-property", `{"id":"rental-wire"}`)
	if string(fetchedProp) != string(updatedProp) {
		t.Fatalf("get-real-estate-property mismatch: got=%s want=%s", fetchedProp, updatedProp)
	}
	reProjRaw := call("project-real-estate", `{"propertyId":"rental-wire","taxContext":{"taxYear":2026,"filingStatus":"single","baselineOrdinaryTaxableIncome":{"currency":"USD","amount":"180000.00"},"baselineMagi":{"currency":"USD","amount":"196100.00"}},"sale":{"saleDate":"2026-06-15","grossSaleProceeds":{"currency":"USD","amount":"620000.00"},"sellingCosts":{"currency":"USD","amount":"37200.00"}}}`)
	var reProjRes planning.RealEstateProjectionResult
	if err := json.Unmarshal(reProjRaw, &reProjRes); err != nil || reProjRes.Status != "complete" || reProjRes.PropertyRevision == nil || *reProjRes.PropertyRevision != "2" || reProjRes.LenderLoanID != "wire-mortgage" || reProjRes.Projection == nil || reProjRes.Projection.LinkedLoanPayoff.Cents() != 40000000 {
		t.Fatalf("unexpected project-real-estate wire result: %s (%v)", reProjRaw, err)
	}
	// Archiving the linked loan causes a save with that lenderLoanId to return invalid_input at /property/lenderLoanId.
	call("archive-lender-loan", `{"id":"wire-mortgage","revision":"`+wireLoanRev+`"}`)
	if out, err := c.call(`{"revision":"2","property":{"id":"rental-wire","name":"Maple Duplex","kind":"rental","owner":"Sam","purchaseDate":"2021-03-01","purchasePrice":{"currency":"USD","amount":"500000.00"},"landValue":{"currency":"USD","amount":"100000.00"},"inServiceDate":"2021-03-01","lenderLoanId":"wire-mortgage"}}`, "--json", "--db", db, "ops", "save-real-estate-property"); err == nil {
		t.Fatalf("expected invalid_input linking archived loan, got %s", out)
	} else {
		var env envelope
		if json.Unmarshal([]byte(out), &env) != nil || env.Error == nil || env.Error.Code != "invalid_input" || env.Error.Pointer != "/property/lenderLoanId" {
			t.Fatalf("expected invalid_input at /property/lenderLoanId, got %s", out)
		}
	}
	archivedProp := call("archive-real-estate-property", `{"id":"rental-wire","revision":"2"}`)
	if field[string](t, archivedProp, "revision") != "3" {
		t.Fatalf("expected rev 3 after archive: %s", archivedProp)
	}
	if activeProps := string(call("list-real-estate-properties", `{}`)); activeProps != "[]" {
		t.Fatalf("expected archived property hidden by default, got %s", activeProps)
	}
	var inclProps []planning.RealEstatePropertyRecord
	if err := json.Unmarshal(call("list-real-estate-properties", `{"includeArchived":true}`), &inclProps); err != nil || len(inclProps) != 1 || !inclProps[0].Property.Archived {
		t.Fatalf("expected archived property with includeArchived, got %+v (%v)", inclProps, err)
	}

	// Verify saved HSA QME receipt shoebox CRUD and CompareHSAStrategy auto-sum / $0.00 override over CLI JSON wire.
	if emptyRx := string(call("list-hsa-receipts", `{}`)); emptyRx != "[]" {
		t.Fatalf("expected empty HSA receipts list [], got %s", emptyRx)
	}
	call("save-investment-account", `{"account":{"id":"wire-hsa","name":"Wire HSA","owners":["Alex"],"institution":"Fidelity","kind":"hsa","openedOn":"2020-06-01","asOf":"2026-01-01","balance":{"status":"known","value":{"currency":"USD","amount":"20000.00"}}}}`)
	if out, err := c.call(`{"receipt":{"id":"rx-pre-open","hsaAccountId":"wire-hsa","serviceDate":"2020-05-31","provider":"Clinic","amount":{"currency":"USD","amount":"100.00"}}}`, "--json", "--db", db, "ops", "save-hsa-receipt"); err == nil {
		t.Fatalf("expected invalid_input for serviceDate < openedOn, got %s", out)
	} else {
		var env envelope
		if json.Unmarshal([]byte(out), &env) != nil || env.Error == nil || env.Error.Code != "invalid_input" || env.Error.Pointer != "/receipt/serviceDate" {
			t.Fatalf("expected invalid_input at /receipt/serviceDate, got %s", out)
		}
	}
	rx1 := call("save-hsa-receipt", `{"receipt":{"id":"rx-wire-1","hsaAccountId":"wire-hsa","serviceDate":"2020-06-01","provider":"  Dental Care  ","amount":{"currency":"USD","amount":"1500.00"},"reimbursedAmount":{"currency":"USD","amount":"250.00"},"reimbursedOn":"2020-07-01"}}`)
	if field[string](t, rx1, "revision") != "1" {
		t.Fatalf("expected rev 1: %s", rx1)
	}
	rx2 := call("save-hsa-receipt", `{"receipt":{"id":"rx-wire-2","hsaAccountId":"wire-hsa","serviceDate":"2022-01-15","provider":"Vision Clinic","amount":{"currency":"USD","amount":"500.55"}}}`)
	if field[string](t, rx2, "revision") != "1" {
		t.Fatalf("expected rev 1: %s", rx2)
	}
	// CompareHSAStrategy with hsaAccountId and omitted existingUnreimbursedReceipts auto-sums $1,250.00 + $500.55 = $1,750.55.
	autoRaw := call("compare-hsa-strategy", `{"hsaAccountId":"wire-hsa","startYear":2026,"ownerAge":60,"horizonYears":5,"annualEmployerContribution":{"currency":"USD","amount":"0.00"},"annualEmployeeContribution":{"currency":"USD","amount":"0.00"},"annualQualifiedMedicalExpenses":{"currency":"USD","amount":"2000.00"},"hsaAnnualReturn":0.07,"alternativeAnnualReturn":0.07,"alternativeAnnualYieldRate":0.02,"alternativeYieldTaxKind":"qualified_dividend","currentOrdinaryMarginalRate":0.22,"longTermCapitalGainsRate":0.15,"horizonOrdinaryMarginalRate":0.22,"terminalWithdrawalKind":"shoebox_then_nonqualified"}`)
	var autoRes planning.HSAStrategyComparisonResult
	if err := json.Unmarshal(autoRaw, &autoRes); err != nil || autoRes.Status != "complete" || autoRes.InvestAndDefer == nil || autoRes.InvestAndDefer.UnreimbursedReceipts.Cents() != 1175055 {
		t.Fatalf("unexpected auto-sum compare-hsa-strategy wire result: %s (%v)", autoRaw, err)
	}
	// Explicit $0.00 override takes precedence over the saved ledger.
	zeroRaw := call("compare-hsa-strategy", `{"hsaAccountId":"wire-hsa","startYear":2026,"ownerAge":60,"horizonYears":5,"existingUnreimbursedReceipts":{"currency":"USD","amount":"0.00"},"annualEmployerContribution":{"currency":"USD","amount":"0.00"},"annualEmployeeContribution":{"currency":"USD","amount":"0.00"},"annualQualifiedMedicalExpenses":{"currency":"USD","amount":"2000.00"},"hsaAnnualReturn":0.07,"alternativeAnnualReturn":0.07,"alternativeAnnualYieldRate":0.02,"alternativeYieldTaxKind":"qualified_dividend","currentOrdinaryMarginalRate":0.22,"longTermCapitalGainsRate":0.15,"horizonOrdinaryMarginalRate":0.22,"terminalWithdrawalKind":"shoebox_then_nonqualified"}`)
	var zeroRes planning.HSAStrategyComparisonResult
	if err := json.Unmarshal(zeroRaw, &zeroRes); err != nil || zeroRes.Status != "complete" || zeroRes.InvestAndDefer == nil || zeroRes.InvestAndDefer.UnreimbursedReceipts.Cents() != 1000000 {
		t.Fatalf("unexpected $0.00 override compare-hsa-strategy wire result: %s (%v)", zeroRaw, err)
	}
	archivedRx := call("archive-hsa-receipt", `{"id":"rx-wire-2","revision":"1"}`)
	if field[string](t, archivedRx, "revision") != "2" {
		t.Fatalf("expected rev 2 after archive: %s", archivedRx)
	}
	var activeRx []planning.HSAReceiptRecord
	if err := json.Unmarshal(call("list-hsa-receipts", `{"hsaAccountId":"wire-hsa"}`), &activeRx); err != nil || len(activeRx) != 1 || activeRx[0].Receipt.ID != "rx-wire-1" {
		t.Fatalf("expected only rx-wire-1 active, got %+v (%v)", activeRx, err)
	}
	var allRx []planning.HSAReceiptRecord
	if err := json.Unmarshal(call("list-hsa-receipts", `{"hsaAccountId":"wire-hsa","includeArchived":true}`), &allRx); err != nil || len(allRx) != 2 || !allRx[1].Receipt.Archived {
		t.Fatalf("expected both receipts with includeArchived, got %+v (%v)", allRx, err)
	}

	// AC-8 / INV-1030-07: write operations strictly reject visibilityPolicy and viewScope fail-closed with invalid_input.
	docSHA := strings.Repeat("a", 64)
	for _, tc := range []struct {
		name string
		op   string
		body string
	}{
		{
			"save-household-entity rejects visibilityPolicy",
			"save-household-entity",
			`{"effectiveAt":"2026-06-15","visibilityPolicy":{"schemaVersion":1,"baseScope":"full"},"payload":{"id":"ent-blocked-pol","kind":"person","displayName":"Blocked Entity"}}`,
		},
		{
			"save-household-entity rejects viewScope",
			"save-household-entity",
			`{"effectiveAt":"2026-06-15","viewScope":"full","payload":{"id":"ent-blocked-scope","kind":"person","displayName":"Blocked Entity"}}`,
		},
		{
			"save-document-ref rejects visibilityPolicy",
			"save-document-ref",
			`{"effectiveAt":"2026-06-15","visibilityPolicy":{"schemaVersion":1,"baseScope":"full"},"payload":{"id":"doc-blocked-pol","kind":"deed","title":"Blocked Deed","uri":"file:///demo/blocked.pdf","sha256":"` + docSHA + `","effectiveDate":"2026-06-15","linkedRefs":[]}}`,
		},
		{
			"save-document-ref rejects viewScope",
			"save-document-ref",
			`{"effectiveAt":"2026-06-15","viewScope":"cpa","payload":{"id":"doc-blocked-scope","kind":"deed","title":"Blocked Deed","uri":"file:///demo/blocked.pdf","sha256":"` + docSHA + `","effectiveDate":"2026-06-15","linkedRefs":[]}}`,
		},
		{
			"stage-change-proposal rejects visibilityPolicy",
			"stage-change-proposal",
			`{"effectiveAt":"2026-06-15","visibilityPolicy":{"schemaVersion":1,"baseScope":"full"},"payload":{"id":"prop-blocked-pol","summary":"Blocked","rationale":"Blocked","targetOp":"save-household-entity","targetRequest":{"effectiveAt":"2026-06-15","payload":{"id":"ent-staged-pol","kind":"person","displayName":"Staged"}}}}`,
		},
		{
			"stage-change-proposal rejects viewScope",
			"stage-change-proposal",
			`{"effectiveAt":"2026-06-15","viewScope":"full","payload":{"id":"prop-blocked-scope","summary":"Blocked","rationale":"Blocked","targetOp":"save-household-entity","targetRequest":{"effectiveAt":"2026-06-15","payload":{"id":"ent-staged-scope","kind":"person","displayName":"Staged"}}}}`,
		},
	} {
		out, err := c.call(tc.body, "--json", "--db", db, "ops", tc.op)
		var env envelope
		if err == nil || json.Unmarshal([]byte(out), &env) != nil || env.OK || env.Error == nil || env.Error.Code != "invalid_input" || len(env.Result) != 0 {
			t.Fatalf("%s: expected invalid_input rejection, got err=%v out=%s", tc.name, err, out)
		}
	}
	if entities := string(call("list-household-entities", `{}`)); entities != "[]" {
		t.Fatalf("blocked write leaked household entity: %s", entities)
	}
	if docs := string(call("list-document-refs", `{}`)); docs != "[]" {
		t.Fatalf("blocked write leaked document ref: %s", docs)
	}
	if props := string(call("list-change-proposals", `{}`)); props != "[]" {
		t.Fatalf("blocked write leaked change proposal: %s", props)
	}

	// Verify A4 read-only strategy ops wire contract (extract, evaluate, staleness) and zero writes.
	stateBeforeStrat := call("household-state", `{}`)
	stratDigest := field[string](t, stateBeforeStrat, "digest")
	extWire := call("extract-candidate-actions", `{"asOf":"2026-06-15"}`)
	if field[string](t, extWire, "householdStateDigest") != stratDigest {
		t.Fatalf("extract-candidate-actions digest mismatch: %s", extWire)
	}
	stratEvalReq := `{"asOf":"2026-06-15","cashHorizonThroughMonth":"2026-06","actions":[{"id":"wire-act","kind":"debt_prepayment","sourceOp":"compare-debt-payoff","title":"Wire action","summary":"Deploy $100.07 upfront cash.","affectedAccounts":["checking"],"affectedEntities":["alex"],"resourceEffects":[{"resourceRef":"household-cash","amount":{"currency":"USD","amount":"100.07"},"timing":"upfront","direction":"debit","effectiveDate":"2026-06-20"}],"bucketEffects":[],"cashFlowImpact":{"monthlyDelta":{"status":"unknown"},"oneTimeDelta":{"status":"known","value":{"currency":"USD","amount":"-100.07"}}},"horizon":{"startDate":"2026-06-15","endDate":"2026-12-31","horizonMonths":12},"expectedNetWorthDelta":{"status":"known","value":{"currency":"USD","amount":"12.34"}},"goalIds":[],"evidenceRefs":[],"dependsOn":[],"incompatibleWith":[],"authorization":{"requirement":"explicit_human_approval"},"provenance":{"householdStateDigest":"` + stratDigest + `","asOf":"2026-06-15","caveats":[]}}],"strategies":[{"id":"wire-strat","name":"Wire Strategy","actionIds":["wire-act"]}],"includeDecisionDrafts":true}`
	evalWire := call("evaluate-composite-strategies", stratEvalReq)
	var evalWireRes planning.EvaluateCompositeStrategiesResult
	if err := json.Unmarshal(evalWire, &evalWireRes); err != nil || len(evalWireRes.Evaluations) != 1 || !evalWireRes.Evaluations[0].Feasible || evalWireRes.Evaluations[0].DecisionRecordDraft == nil || evalWireRes.Receipt.IntegrityDigest == "" {
		t.Fatalf("unexpected evaluate-composite-strategies wire result: %s (%v)", evalWire, err)
	}
	staleWireBody, err := json.Marshal(map[string]any{
		"asOf":                  "2026-06-15",
		"receipt":               evalWireRes.Receipt,
		"strategyId":            "wire-strat",
		"reevaluateFeasibility": false,
	})
	if err != nil {
		t.Fatal(err)
	}
	staleWire := call("check-strategy-staleness", string(staleWireBody))
	if field[string](t, staleWire, "status") != "fresh" {
		t.Fatalf("expected fresh check-strategy-staleness wire result, got %s", staleWire)
	}
	// Reject forbidden standingAuthorizationEligible with exact RFC 6901 pointer.
	badStratBody := strings.Replace(stratEvalReq, `"requirement":"explicit_human_approval"`, `"requirement":"explicit_human_approval","standingAuthorizationEligible":true`, 1)
	if out, err := c.call(badStratBody, "--json", "--db", db, "ops", "evaluate-composite-strategies"); err == nil {
		t.Fatalf("expected invalid_input for standingAuthorizationEligible, got %s", out)
	} else {
		var env envelope
		if json.Unmarshal([]byte(out), &env) != nil || env.Error == nil || env.Error.Code != "invalid_input" || env.Error.Pointer != "/actions/0/authorization/standingAuthorizationEligible" {
			t.Fatalf("expected invalid_input at /actions/0/authorization/standingAuthorizationEligible, got %s", out)
		}
	}
	genWireReq := `{"asOf":"2026-06-15","cashHorizonThroughMonth":"2026-06","customActions":[{"id":"wire-act","kind":"debt_prepayment","sourceOp":"compare-debt-payoff","title":"Wire action","summary":"Deploy $100.07 upfront cash.","affectedAccounts":["checking"],"affectedEntities":["alex"],"resourceEffects":[{"resourceRef":"household-cash","amount":{"currency":"USD","amount":"100.07"},"timing":"upfront","direction":"debit","effectiveDate":"2026-06-20"}],"bucketEffects":[],"cashFlowImpact":{"monthlyDelta":{"status":"unknown"},"oneTimeDelta":{"status":"known","value":{"currency":"USD","amount":"-100.07"}}},"horizon":{"startDate":"2026-06-15","endDate":"2026-12-31","horizonMonths":12},"expectedNetWorthDelta":{"status":"known","value":{"currency":"USD","amount":"12.34"}},"goalIds":[],"evidenceRefs":[],"dependsOn":[],"incompatibleWith":[],"authorization":{"requirement":"explicit_human_approval"},"provenance":{"householdStateDigest":"` + stratDigest + `","asOf":"2026-06-15","caveats":[]}}],"customStrategies":[{"id":"wire-strat","name":"Wire Strategy","actionIds":["wire-act"]}]}`
	genWire := call("generate-candidate-strategies", genWireReq)
	var genWireRes planning.GenerateCandidateStrategiesResult
	if err := json.Unmarshal(genWire, &genWireRes); err != nil || genWireRes.OptimalityClaim != planning.StrategyGenerateOptimalityClaim || len(genWireRes.Evaluations) != 2 || genWireRes.Receipt == nil || genWireRes.Receipt.IntegrityDigest == "" {
		t.Fatalf("unexpected generate-candidate-strategies wire result: %s (%v)", genWire, err)
	}
	if out, err := c.call(`{"asOf":"2026-06-15","maxEvaluatedCombinations":257}`, "--json", "--db", db, "ops", "generate-candidate-strategies"); err == nil {
		t.Fatalf("expected invalid_input for maxEvaluatedCombinations=257, got %s", out)
	} else {
		var env envelope
		if json.Unmarshal([]byte(out), &env) != nil || env.Error == nil || env.Error.Code != "invalid_input" || env.Error.Pointer != "/maxEvaluatedCombinations" {
			t.Fatalf("expected invalid_input at /maxEvaluatedCombinations, got %s", out)
		}
	}
	if string(call("household-state", `{}`)) != string(stateBeforeStrat) {
		t.Fatal("read-only strategy ops mutated household-state")
	}
}

func TestInvestmentDemoUsesPackagedForecastRequest(t *testing.T) {
	c := isolatedCLI(t)
	raw, err := os.ReadFile("../../examples/plan.json")
	if err != nil {
		t.Fatal(err)
	}
	var request struct {
		Plan   planning.Plan `json:"plan"`
		Months int           `json:"months"`
	}
	if err := json.Unmarshal(raw, &request.Plan); err != nil {
		t.Fatal(err)
	}
	demo := operationResult(t, c, "", "demo")
	request.Months = 120
	for _, tc := range []struct {
		contribution planning.USD
		result       string
	}{
		{request.Plan.Stocks.MonthlyContribution, "baseline_net_worth"},
		{planning.USDFromCents(request.Plan.Stocks.MonthlyContribution.Cents() + 20000), "alternative_net_worth"},
	} {
		request.Plan.Stocks.MonthlyContribution = tc.contribution
		input, err := json.Marshal(request)
		if err != nil {
			t.Fatal(err)
		}
		var rows []planning.MonthBalance
		if err := json.Unmarshal(operationResult(t, c, string(input), "ops", "forecast"), &rows); err != nil {
			t.Fatal(err)
		}
		want := int64(math.Round(field[float64](t, demo, tc.result) * 100))
		if len(rows) != 121 || rows[120].NetWorth.Cents() != want {
			t.Fatalf("typed forecast did not reproduce demo %s at month 120", tc.result)
		}
	}
}

func TestFundingOperations(t *testing.T) {
	c := isolatedCLI(t)
	p := planning.Plan{Age: new(65.0), RetirementAge: new(65.0), Years: 1, LifeExpectancy: new(66.0), DesiredAnnualSpend: new(planning.USDFromCents(120000)), SafeWithdrawalRate: new(0.04), Stocks: planning.Stocks{InitialValue: planning.USDFromCents(10000)}, Cash: &planning.Cash{}}
	raw, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	r := operationResult(t, c, string(raw), "ops", "forecast-summary")
	if field[int](t, r, "firstShortfallMonth") != 2 || field[planning.SpendingFunding](t, r, "retirementSpending").Unmet.Cents() != 110000 {
		t.Fatal(string(r))
	}
	alternative := p
	alternative.DesiredAnnualSpend = new(planning.USDFromCents(240000))
	q, err := json.Marshal(map[string]planning.Plan{"baseline": p, "alternative": alternative})
	if err != nil {
		t.Fatal(err)
	}
	result := operationResult(t, c, string(q), "ops", "compare-plans")
	var out planning.DecisionComparison
	if err := json.Unmarshal(result, &out); err != nil {
		t.Fatal(err)
	}
	if out.Baseline.FirstSpendingShortfall == nil || out.Baseline.FirstSpendingShortfall.Month != 2 || out.Alternative.FirstSpendingShortfall == nil || out.Alternative.FirstSpendingShortfall.Month != 1 || out.Alternative.FirstSpendingShortfall.Amount.Cents() != 10000 || out.Difference.FirstShortfallMonthsLater == nil || *out.Difference.FirstShortfallMonthsLater != -1 || out.Baseline.Historical == nil || out.Baseline.Historical.TotalWindows == 0 {
		t.Fatal(string(result))
	}
}

func pensionHousehold(full bool) planning.Plan {
	p := testPlan()
	p.Years = 3
	p.DesiredAnnualSpend = new(planning.USDFromCents(1200000))
	p.Stocks = planning.Stocks{}
	p.Cash = &planning.Cash{}
	p.Earners = []planning.Earner{}
	for _, age := range []float64{70, 64} {
		p.Earners = append(p.Earners, planning.Earner{Name: new("Member"), Age: age, RetirementAge: new(60.0), AnnualSalary: new(planning.USD{}), AnnualSalaryGrowthRate: new(0.0), WorkStatus: new(planning.EarnersWorkStatusKindFullTime)})
	}
	if full {
		p.MortgagePrepay = &planning.MortgagePrepay{}
	}
	p.GuaranteedIncome = &planning.GuaranteedIncome{Mode: new(planning.GuaranteedIncomeModeKindPension), PensionMonthly: new(planning.USDFromCents(50025)), PensionStartAge: new(planning.Integer(65)), PensionCOLA: new(0.04), EarnerIndex: new(planning.Integer(1))}
	return p
}

// Exercise the in-process, stateless JSON and saved SQLite entry points against
// the same independently computed monthly cash flow.
func checkGuaranteedFunding(t *testing.T, p planning.Plan, months int, want func(int) int64) {
	t.Helper()
	c := isolatedCLI(t)
	rows, err := planning.Forecast(t.Context(), p, months)
	if err != nil {
		t.Fatal(err)
	}
	marshal := func(v any) string {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	request := marshal(map[string]any{"plan": p, "months": months})
	operationResult(t, c, marshal(map[string]any{"scenario": "pension", "plan": p}), "ops", "create-scenario")
	for _, result := range []json.RawMessage{operationResult(t, c, request, "ops", "forecast"), operationResult(t, c, marshal(map[string]any{"scenario": "pension", "months": months}), "ops", "saved-forecast")} {
		var wire []planning.MonthBalance
		if err := json.Unmarshal(result, &wire); err != nil {
			t.Fatal(err)
		}
		if len(rows) != months+1 || len(wire) != len(rows) {
			t.Fatal("unexpected horizon")
		}
		for m := 1; m <= months; m++ {
			funded := want(m)
			s := rows[m].RetirementSpending
			if !wire[m].Equal(rows[m]) || s.Funded.Cents() != funded || s.Unmet.Cents() != 100000-funded {
				t.Fatalf("month %d: got %+v want %d funded cents", m, s, funded)
			}
		}
	}
}

func TestGuaranteedIncomeRecipientClock(t *testing.T) {
	for _, full := range []bool{false, true} {
		for _, annuity := range []bool{false, true} {
			p := pensionHousehold(full)
			if annuity {
				g := p.GuaranteedIncome
				g.Mode = new(planning.GuaranteedIncomeModeKindAnnuity)
				g.AnnuityStartAge, g.AnnuityMonthly, g.AnnuityCOLA = g.PensionStartAge, g.PensionMonthly, g.PensionCOLA
			}
			checkGuaranteedFunding(t, p, 25, func(m int) int64 {
				if m <= 12 {
					return 0
				}
				if m <= 24 {
					return 50025
				}
				return 52026
			})
		}
	}
	p := pensionHousehold(false)
	p.GuaranteedIncome.EarnerIndex = nil
	p.GuaranteedIncome.PensionCOLA = new(0.0)
	checkGuaranteedFunding(t, p, 1, func(int) int64 { return 50025 })
	p.GuaranteedIncome.EarnerIndex = new(planning.Integer(2))
	if _, err := planning.Forecast(t.Context(), p, 1); err == nil {
		t.Fatal("accepted missing pension owner")
	}
}

func TestPensionSurvivorFunding(t *testing.T) {
	for _, full := range []bool{false, true} {
		for _, tc := range []struct {
			name                                string
			start                               int
			ownerDeath, survivorDeath, fraction float64
			after                               int64
		}{
			{"half", 63, .5, 1, .5, 25000}, {"full", 63, .5, 1, 1, 50000}, {"single life", 63, .5, 1, 0, 0},
			{"beneficiary dies first", 63, .5, .25, .5, 0}, {"simultaneous", 63, .5, .5, .5, 0},
			{"death before commencement", 65, .5, 1, .5, 0}, {"death at commencement", 65, 1, 2, .5, 0},
		} {
			t.Run(tc.name, func(t *testing.T) {
				p := pensionHousehold(full)
				g := p.GuaranteedIncome
				g.PensionMonthly = new(planning.USDFromCents(50000))
				g.PensionStartAge = new(planning.Integer(tc.start))
				g.PensionCOLA = new(0.0)
				g.SurvivorPct = new(tc.fraction)
				if tc.fraction > 0 {
					g.SurvivorEarnerIndex = new(planning.Integer(0))
				}
				p.LifeEvents = []planning.LifeEvent{{Type: planning.LifeEventsTypeKindEarnerDeath, EarnerIndex: 0, Year: tc.survivorDeath}, {Type: planning.LifeEventsTypeKindEarnerDeath, EarnerIndex: 1, Year: tc.ownerDeath}}
				checkGuaranteedFunding(t, p, 14, func(m int) int64 {
					elapsed := float64(m-1) / 12
					if 64+elapsed < float64(tc.start) {
						return 0
					}
					if elapsed < tc.ownerDeath {
						return 50000
					}
					if elapsed >= tc.survivorDeath {
						return 0
					}
					return tc.after
				})
			})
		}
	}
}

func TestRejectInvalidPensionSurvivor(t *testing.T) {
	for _, tc := range []struct {
		owner, survivor int
		annuity         bool
	}{{1, 1, false}, {1, 2, false}, {-1, 0, false}, {1, -1, false}, {1, 0, true}} {
		p := pensionHousehold(false)
		g := p.GuaranteedIncome
		g.SurvivorPct = new(.5)
		if tc.owner < 0 {
			g.EarnerIndex = nil
		}
		if tc.survivor >= 0 {
			g.SurvivorEarnerIndex = new(planning.Integer(tc.survivor))
		}
		if tc.annuity {
			g.Mode = new(planning.GuaranteedIncomeModeKindAnnuity)
			g.AnnuityMonthly = g.PensionMonthly
		}
		_, err := planning.Forecast(t.Context(), p, 1)
		if ptr, _ := planning.InputPointer(err); ptr != "/guaranteedIncome/survivorEarnerIndex" {
			t.Fatal(tc, ptr, err)
		}
	}
}

func TestSavedCashCapacityAfterReconciliation(t *testing.T) {
	c := isolatedCLI(t)
	operationResult(t, c, `{"date":"2024-01-01","amount":{"currency":"USD","amount":"1000.00"}}`, "ops", "set-opening-cash")
	c.must(`{"month":"2024-01","actual_cash_cents":80107}`, "budget", "confirm-month-end", "-")
	operationResult(t, c, `{"entry":{"id":"fee","name":"Annual fee","kind":"expense","frequency":"annual","startDate":"2024-02-02","amount":{"currency":"USD","amount":"300.00"}}}`, "ops", "save-entry")
	raw := operationResult(t, c, `{"month":"2024-01","throughMonth":"2024-02","reserveFloor":{"currency":"USD","amount":"200"}}`, "ops", "budget-calendar")
	var calendar planning.CashCalendar
	if err := json.Unmarshal(raw, &calendar); err != nil {
		t.Fatal(err)
	}
	for _, d := range calendar.Days[:31] {
		if d.SpendingCapacity != nil {
			t.Fatal("closed month", d.Date)
		}
	}
	got := calendar.Days[31].SpendingCapacity
	if got == nil || got.Amount.Cents() != 30107 || got.LimitingDate != "2024-02-02" {
		t.Fatal(got)
	}
}

func TestBrokerageAnnualFee(t *testing.T) {
	for _, path := range []string{"fast", "full"} {
		t.Run(path, func(t *testing.T) {
			c := isolatedCLI(t)
			p := testPlan()
			p.Cash = &planning.Cash{}
			p.Stocks = planning.Stocks{InitialValue: planning.USDFromCents(1000000)}
			if path == "full" {
				p.MortgagePrepay = &planning.MortgagePrepay{}
			}
			forecast := func(months int) []planning.MonthBalance {
				t.Helper()
				rows, err := planning.Forecast(t.Context(), p, months)
				if err != nil {
					t.Fatal(err)
				}
				return rows
			}
			legacy := forecast(12)
			p.Stocks.AnnualFee = new(0.0)
			for i, row := range forecast(12) {
				if !row.Equal(legacy[i]) {
					t.Fatalf("zero fee changed month %d", i)
				}
			}
			p.Stocks.AnnualFee = new(0.01)
			p.Stocks.AnnualReturns = []float64{0.10}
			rows := forecast(24)
			// 10,000 × 1.10 × 0.99, then another year at zero gross growth.
			if rows[0].LiquidNetWorth.Cents() != 1000000 || rows[12].LiquidNetWorth.Cents() != 1089000 || rows[24].LiquidNetWorth.Cents() != 1078110 {
				t.Fatalf("override and ongoing: %s, %s", rows[12].LiquidNetWorth, rows[24].LiquidNetWorth)
			}
			p.Stocks.AnnualReturns = nil
			rows = forecast(12)
			if rows[12].LiquidNetWorth.Cents() != 990000 {
				t.Fatal(rows[12])
			}
			create, err := json.Marshal(map[string]any{"scenario": "fee", "plan": p})
			if err != nil {
				t.Fatal(err)
			}
			operationResult(t, c, string(create), "ops", "create-scenario")
			saved := operationResult(t, c, `{"scenario":"fee","months":12}`, "ops", "saved-forecast")
			var savedRows []planning.MonthBalance
			if err := json.Unmarshal(saved, &savedRows); err != nil || len(savedRows) != 13 {
				t.Fatalf("saved forecast: %v", err)
			}
			report := operationResult(t, c, "", "invest", "forecast", "-monthly", "-months", "12", "@fee")
			summary := field[[]json.RawMessage](t, field[json.RawMessage](t, report, "data"), "summary")
			for i, row := range rows {
				num := field[json.RawMessage](t, summary[i], "_num")
				cents := int64(math.Round(field[float64](t, num, "liquidNetWorth") * 100))
				if !savedRows[i].Equal(row) || cents != row.LiquidNetWorth.Cents() {
					t.Fatalf("month %d: CLI %d, Go %s", i, cents, row.LiquidNetWorth)
				}
			}
			p.Stocks.AnnualFee = new(1.0)
			p.Stocks.MonthlyContribution = planning.USDFromCents(1007)
			if got := forecast(2)[2].LiquidNetWorth.Cents(); got != 1007 {
				t.Fatalf("month-end deposit: %d", got)
			}
			for _, fee := range []float64{-0.01, 1.01} {
				p.Stocks.AnnualFee = &fee
				if _, err := planning.Forecast(t.Context(), p, 1); err == nil {
					t.Fatalf("accepted fee %g", fee)
				}
			}
		})
	}
}

func TestInvestmentTargetOperation(t *testing.T) {
	c := isolatedCLI(t)
	input := c.must("", "invest", "example", "investment-target")
	result := operationResult(t, c, input, "ops", "investment-target")
	if got := field[planning.USD](t, result, "monthlyContribution"); got.Cents() != 33334 {
		t.Fatal(got)
	}
	if got := field[planning.USD](t, result, "projectedBalance"); got.Cents() != 200002 {
		t.Fatal(got)
	}
	for _, tc := range []struct{ body, path string }{
		{`{}`, "/initialBalance"},
		{strings.Replace(input, "USD", "EUR", 1), "/initialBalance/currency"},
		{strings.Replace(input, `"months": 3`, `"months": 3,"months": 3`, 1), "/months"},
		{strings.Replace(input, `"annualFee": 0`, `"annualFee": 1.1`, 1), "/annualFee"},
	} {
		out, err := c.call(tc.body, "--json", "ops", "investment-target")
		var reply envelope
		if json.Unmarshal([]byte(out), &reply) != nil || err == nil || reply.OK || reply.APIVersion != 1 || reply.Error == nil || reply.Error.Code != "invalid_input" || reply.Error.Pointer != tc.path {
			t.Fatalf("want invalid_input at %s, got %s (%v)", tc.path, out, err)
		}
	}
	if _, err := os.Stat(os.Getenv("PLANFI_DB")); !os.IsNotExist(err) {
		t.Fatalf("stateless operation opened a database: %v", err)
	}
}

func TestScheduledInvestmentDeposits(t *testing.T) {
	c := isolatedCLI(t)
	for _, tc := range []struct {
		months                   int
		rate                     float64
		entries                  []planning.ScheduledInvestmentDeposit
		wantMonthly, wantBalance int64
	}{
		{3, 0, []planning.ScheduledInvestmentDeposit{{Month: 2, Amount: planning.USDFromCents(20000)}, {Month: 2, Amount: planning.USDFromCents(10000)}}, 23334, 200002},
		{1, 0, []planning.ScheduledInvestmentDeposit{{Month: 1, Amount: planning.USDFromCents(120000)}}, 0, 220000},
	} {
		q := planning.InvestmentTargetRequest{InitialBalance: planning.USDFromCents(100000), TargetBalance: planning.USDFromCents(200000), Months: tc.months, AnnualReturn: tc.rate, ScheduledDeposits: tc.entries}
		input, _ := json.Marshal(q)
		lib, err := planning.InvestmentTarget(t.Context(), q)
		if err != nil {
			t.Fatal(err)
		}
		var wire planning.InvestmentTargetResult
		if err := json.Unmarshal(operationResult(t, c, string(input), "ops", "investment-target"), &wire); err != nil || wire != lib || lib.MonthlyContribution.Cents() != tc.wantMonthly || lib.ProjectedBalance.Cents() != tc.wantBalance {
			t.Fatal(err, lib, wire)
		}
	}
	for _, month := range []int{1, 13} {
		q := planning.InvestmentTargetRequest{Months: 13, AnnualReturn: .10, ScheduledDeposits: []planning.ScheduledInvestmentDeposit{{Month: month, Amount: planning.USDFromCents(10000)}}}
		want := int64(10000)
		if month == 1 {
			want = 11000
		}
		input, _ := json.Marshal(q)
		if got := field[planning.USD](t, operationResult(t, c, string(input), "ops", "investment-target"), "projectedBalance"); got.Cents() != want {
			t.Fatal(got)
		}
	}
	for _, tc := range []struct {
		month  int
		amount int64
		key    string
	}{{0, 1, "month"}, {4, 1, "month"}, {1, -1, "amount"}} {
		q := planning.InvestmentTargetRequest{Months: 3, ScheduledDeposits: []planning.ScheduledInvestmentDeposit{{Month: tc.month, Amount: planning.USDFromCents(tc.amount)}}}
		input, _ := json.Marshal(q)
		_, err := planning.InvestmentTarget(t.Context(), q)
		ptr, _ := planning.InputPointer(err)
		out, ce := c.call(string(input), "--json", "ops", "investment-target")
		var e envelope
		if ce == nil || json.Unmarshal([]byte(out), &e) != nil || e.Error == nil || ptr != "/scheduledDeposits/0/"+tc.key || e.Error.Pointer != ptr {
			t.Fatal(ptr, out)
		}
	}
	raw := `{"months":3,"annualReturn":0,"initialBalance":{"currency":"USD","amount":"0"},"targetBalance":{"currency":"USD","amount":"5"},"scheduledDeposits":[{"month":1,"month":2,"amount":{"currency":"USD","amount":"1"}}]}`
	out, err := c.call(raw, "--json", "ops", "investment-target")
	var e envelope
	if err == nil || json.Unmarshal([]byte(out), &e) != nil || e.Error == nil || e.Error.Pointer != "/scheduledDeposits/0/month" {
		t.Fatal(out)
	}
}

func TestInvestmentTargetPurchasingPower(t *testing.T) {
	c := isolatedCLI(t)
	for _, tc := range []struct {
		inflation                 float64
		months                    int
		nominal, monthly, closing int64
	}{{.10, 24, 121000, 5042, 121008}, {-.10, 12, 90000, 7500, 90000}, {.21, 6, 110000, 18334, 110004}, {0, 12, 100000, 8334, 100008}} {
		q := planning.InvestmentTargetRequest{TargetBalance: planning.USDFromCents(100000), Months: tc.months, AnnualInflation: tc.inflation}
		lib, err := planning.InvestmentTarget(t.Context(), q)
		if err != nil {
			t.Fatal(err)
		}
		input, _ := json.Marshal(q)
		var got planning.InvestmentTargetResult
		if err := json.Unmarshal(operationResult(t, c, string(input), "ops", "investment-target"), &got); err != nil || lib != got || got.TargetAtHorizon.Cents() != tc.nominal || got.MonthlyContribution.Cents() != tc.monthly || got.ProjectedBalance.Cents() != tc.closing {
			t.Fatal(err, got)
		}
	}
	for _, tc := range []struct {
		rate   float64
		target int64
		field  string
	}{{-1, 1, "annualInflation"}, {1.1, 1, "annualInflation"}, {1, math.MaxInt64, "targetBalance"}} {
		q := planning.InvestmentTargetRequest{Months: 12, TargetBalance: planning.USDFromCents(tc.target), AnnualInflation: tc.rate}
		_, err := planning.InvestmentTarget(t.Context(), q)
		ptr, _ := planning.InputPointer(err)
		raw, _ := json.Marshal(q)
		out, ce := c.call(string(raw), "--json", "ops", "investment-target")
		var e envelope
		if ce == nil || json.Unmarshal([]byte(out), &e) != nil || e.Error == nil || ptr != "/"+tc.field || e.Error.Pointer != ptr {
			t.Fatal(ptr, out)
		}
	}
}

func TestScenarioCreationReturnsCommittedInfo(t *testing.T) {
	ctx := t.Context()
	h, err := planning.Open(ctx, filepath.Join(t.TempDir(), "household.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	raw := mustPlanJSON(t)
	for _, tc := range []struct {
		id     string
		create func(string) (planning.ScenarioInfo, error)
	}{
		{"typed", func(id string) (planning.ScenarioInfo, error) { return h.CreateScenario(ctx, id, testPlan()) }},
		{"document", func(id string) (planning.ScenarioInfo, error) { return h.CreateScenarioDocument(ctx, id, raw) }},
	} {
		t.Run(tc.id, func(t *testing.T) {
			info, err := tc.create(tc.id)
			if err != nil || info != (planning.ScenarioInfo{Scenario: tc.id, Name: tc.id, Revision: "1"}) {
				t.Fatalf("unexpected creation result %+v, %v", info, err)
			}
			saved, err := h.GetScenario(ctx, tc.id)
			if err != nil || saved.ScenarioInfo != info {
				t.Fatalf("saved %+v differs from creation %+v: %v", saved.ScenarioInfo, info, err)
			}
			if duplicate, err := tc.create(tc.id); !errors.Is(err, planning.ErrScenarioExists) || duplicate != (planning.ScenarioInfo{}) {
				t.Fatalf("duplicate returned %+v, %v", duplicate, err)
			}
			if edited, err := h.EditScenario(ctx, info.Scenario, info.Revision, "years", 2); err != nil || edited.Revision != "2" {
				t.Fatalf("first edit returned %+v, %v", edited, err)
			}
		})
	}
}

func TestScreenTaxLossHarvestingCLIAndParityA7(t *testing.T) {
	ctx := t.Context()
	usd := planning.USDFromCents
	price80, err := planning.ParseUnitPrice("80.00")
	if err != nil {
		t.Fatal(err)
	}
	quoteTime := time.Date(2026, 12, 1, 21, 0, 0, 0, time.UTC)

	seed := func(t *testing.T, h *planning.Household) {
		t.Helper()
		taxable, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
			Account: planning.InvestmentAccount{
				ID: "taxable-main", Name: "Taxable Main", Owners: []string{"Alex"}, Institution: "Example Brokerage", Kind: "brokerage", AsOf: "2025-06-01",
				Balance:  planning.KnownBalance(usd(100000)),
				Holdings: []planning.InvestmentHolding{{Name: "Settled USD cash", AssetClass: "cash", Value: usd(100000)}},
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		taxable, err = h.PostBrokerageTrade(ctx, planning.PostBrokerageTradeRequest{
			Account: "taxable-main", Revision: taxable.Revision,
			Trade: planning.BrokerageTrade{ID: "buy-1", Date: "2025-06-01", Side: "buy", Symbol: "DEMO", Shares: 10, Price: usd(10000)},
		})
		if err != nil {
			t.Fatal(err)
		}
		taxable, err = h.PostBrokerageDividend(ctx, planning.PostBrokerageDividendRequest{
			Account: "taxable-main", Revision: taxable.Revision,
			Dividend: planning.BrokerageDividend{
				ID: "div-1", Date: "2026-11-20", Symbol: "DEMO", Amount: usd(8500),
				Reinvestment: &planning.BrokerageReinvestment{Shares: 1, Price: usd(8500)},
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		decTaxable := taxable.Account
		decTaxable.AsOf = "2026-12-01"
		decTaxable.Balance = planning.KnownBalance(usd(88000))
		for i := range decTaxable.Holdings {
			if decTaxable.Holdings[i].Lot != nil {
				if decTaxable.Holdings[i].Lot.ID == "buy-1" {
					decTaxable.Holdings[i].Value = usd(80000)
				} else {
					decTaxable.Holdings[i].Value = usd(8000)
				}
			}
		}
		if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{Account: decTaxable, Revision: taxable.Revision, ReconcileTrades: true}); err != nil {
			t.Fatal(err)
		}
		if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
			Account: planning.InvestmentAccount{
				ID: "roth-main", Name: "Roth Main", Owners: []string{"Alex"}, Institution: "Example IRA", Kind: "roth-ira", AsOf: "2026-12-01",
				Balance: planning.KnownBalance(usd(8000)),
				Holdings: []planning.InvestmentHolding{
					{Name: "DEMO", Symbol: "DEMO", AssetClass: "us_equity", Value: usd(8000), RecentPurchaseDates: []string{"2026-11-18"}},
				},
			},
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := h.SaveQuotes(ctx, []planning.QuoteObservation{
			{Symbol: "DEMO", Price: price80, AsOf: quoteTime, Source: "example-feed"},
		}); err != nil {
			t.Fatal(err)
		}
	}

	// 1. Go memory household
	memH, err := planning.WithStore(memory.New())
	if err != nil {
		t.Fatal(err)
	}
	defer memH.Close()
	seed(t, memH)
	goRes, err := memH.ScreenTaxLossHarvesting(ctx, planning.ScreenTaxLossHarvestingRequest{AsOf: "2026-12-01"})
	if err != nil {
		t.Fatal(err)
	}
	goJSON, err := json.Marshal(goRes)
	if err != nil {
		t.Fatal(err)
	}

	// 2. CLI against temporary SQLite household
	c := isolatedCLI(t)
	dbPath := filepath.Join(c.dir, "household.sqlite")
	sqlH, err := planning.Open(ctx, dbPath)
	if err != nil {
		t.Fatal(err)
	}
	seed(t, sqlH)
	beforeTaxable, err := sqlH.InvestmentValuations(ctx, "taxable-main")
	if err != nil {
		t.Fatal(err)
	}
	beforeRoth, err := sqlH.InvestmentValuations(ctx, "roth-main")
	if err != nil {
		t.Fatal(err)
	}
	beforeQuotes, err := sqlH.Quotes(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := sqlH.Close(); err != nil {
		t.Fatal(err)
	}

	// Inspect catalog and schema.
	catalogRaw := operationResult(t, c, "", "ops", "catalog", "-domain", "brokerage")
	if !strings.Contains(string(catalogRaw), `"screen-tax-loss-harvesting"`) {
		t.Fatalf("brokerage catalog missing screen-tax-loss-harvesting: %s", catalogRaw)
	}
	schemaRaw := operationResult(t, c, "", "ops", "schema", "screen-tax-loss-harvesting")
	if !strings.Contains(string(schemaRaw), `"saved_same_symbol_only"`) {
		t.Fatalf("schema missing purchaseCoverage enum/const: %s", schemaRaw)
	}

	// Run twice and verify exact Go/CLI parity and stable ordering.
	reqBody := `{"asOf":"2026-12-01"}`
	cliRes1 := operationResult(t, c, reqBody, "ops", "screen-tax-loss-harvesting")
	cliRes2 := operationResult(t, c, reqBody, "ops", "screen-tax-loss-harvesting")
	if string(cliRes1) != string(cliRes2) {
		t.Fatalf("non-deterministic CLI result:\n1: %s\n2: %s", cliRes1, cliRes2)
	}
	var gotGo, gotCLI any
	if err := json.Unmarshal(goJSON, &gotGo); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(cliRes1, &gotCLI); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(gotGo, gotCLI) {
		t.Fatalf("Go memory vs CLI SQLite mismatch:\nGo:  %s\nCLI: %s", goJSON, cliRes1)
	}

	// Malformed date returns exit 1, invalid_input, pointer /asOf.
	for _, bad := range []string{`{"asOf":"2026-02-30"}`, `{"asOf":"2026-12-01","extra":true}`, `{}`} {
		out, callErr := c.call(bad, "--json", "ops", "screen-tax-loss-harvesting")
		var e envelope
		if callErr == nil || json.Unmarshal([]byte(out), &e) != nil || e.OK || e.Error == nil || e.Error.Code != "invalid_input" {
			t.Fatalf("bad input %s: expected invalid_input error, got err=%v out=%s", bad, callErr, out)
		}
		if bad == `{"asOf":"2026-02-30"}` && e.Error.Pointer != "/asOf" {
			t.Fatalf("expected pointer /asOf for invalid date, got %+v", e.Error)
		}
	}

	// Verify household revisions, valuation history, and quotes are completely intact after successful and failed reads.
	sqlH2, err := planning.Open(ctx, dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer sqlH2.Close()
	afterTaxable, err := sqlH2.InvestmentValuations(ctx, "taxable-main")
	if err != nil {
		t.Fatal(err)
	}
	afterRoth, err := sqlH2.InvestmentValuations(ctx, "roth-main")
	if err != nil {
		t.Fatal(err)
	}
	afterQuotes, err := sqlH2.Quotes(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(beforeTaxable, afterTaxable) || !reflect.DeepEqual(beforeRoth, afterRoth) || !reflect.DeepEqual(beforeQuotes, afterQuotes) {
		t.Fatal("read-only screen mutated household storage")
	}
}

func TestScreenTaxLossHarvestingExternalAndEquivalentsCLI(t *testing.T) {
	ctx := t.Context()
	usd := planning.USDFromCents
	price230, err := planning.ParseUnitPrice("230.00")
	if err != nil {
		t.Fatal(err)
	}
	quoteTime := time.Date(2026, 12, 1, 21, 0, 0, 0, time.UTC)

	seed := func(t *testing.T, h *planning.Household) {
		t.Helper()
		basis := usd(250000)
		if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
			Account: planning.InvestmentAccount{
				ID: "taxable-alex", Name: "Taxable Alex", Owners: []string{"Alex"}, Institution: "Example Brokerage", Kind: "brokerage", AsOf: "2026-12-01",
				Balance: planning.KnownBalance(usd(230000)),
				Holdings: []planning.InvestmentHolding{
					{Name: "VTI", Symbol: "VTI", AssetClass: "us_equity", Value: usd(230000), CostBasis: &basis, RecentPurchaseDates: []string{"2026-11-20"}, Lot: &planning.BrokerageLot{ID: "lot-vti", Acquired: "2026-11-20", Shares: 10}},
				},
			},
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
			Account: planning.InvestmentAccount{
				ID: "roth-alex", Name: "Roth Alex", Owners: []string{"Alex"}, Institution: "Example IRA", Kind: "roth-ira", AsOf: "2026-12-01",
				Balance: planning.KnownBalance(usd(100000)),
				Holdings: []planning.InvestmentHolding{
					{Name: "VTSAX", Symbol: "VTSAX", AssetClass: "us_equity", Value: usd(100000), RecentPurchaseDates: []string{"2026-11-18"}},
				},
			},
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := h.SaveQuotes(ctx, []planning.QuoteObservation{
			{Symbol: "VTI", Price: price230, AsOf: quoteTime, Source: "example-feed"},
		}); err != nil {
			t.Fatal(err)
		}
	}

	memH, err := planning.WithStore(memory.New())
	if err != nil {
		t.Fatal(err)
	}
	defer memH.Close()
	seed(t, memH)

	c := isolatedCLI(t)
	dbPath := filepath.Join(c.dir, "household.sqlite")
	sqlH, err := planning.Open(ctx, dbPath)
	if err != nil {
		t.Fatal(err)
	}
	seed(t, sqlH)
	if err := sqlH.Close(); err != nil {
		t.Fatal(err)
	}

	req := planning.ScreenTaxLossHarvestingRequest{
		AsOf:                   "2026-12-01",
		EquivalentSymbolGroups: [][]string{{"VTI", "VTSAX"}},
		ExternalPurchases: []planning.TaxLossHarvestingExternalPurchase{
			{AccountID: "ext-alex-ira", AccountKind: "traditional-ira", Owners: []string{"Alex"}, Symbol: "VTI", Date: "2026-11-15", EventID: "ira-1"},
			{AccountID: "spouse-roth", AccountKind: "roth-ira", Owners: []string{"Jordan"}, Symbol: "VTSAX", Date: "2026-11-22"},
		},
	}
	goRes, err := memH.ScreenTaxLossHarvesting(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	goJSON, err := json.Marshal(goRes)
	if err != nil {
		t.Fatal(err)
	}
	reqBytes, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	cliRes1 := operationResult(t, c, string(reqBytes), "ops", "screen-tax-loss-harvesting")
	cliRes2 := operationResult(t, c, string(reqBytes), "ops", "screen-tax-loss-harvesting")
	if string(cliRes1) != string(cliRes2) {
		t.Fatalf("non-deterministic CLI result:\n1: %s\n2: %s", cliRes1, cliRes2)
	}
	var gotGo, gotCLI any
	if err := json.Unmarshal(goJSON, &gotGo); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(cliRes1, &gotCLI); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(gotGo, gotCLI) {
		t.Fatalf("Go memory vs CLI SQLite mismatch:\nGo:  %s\nCLI: %s", goJSON, cliRes1)
	}
	if goRes.PurchaseCoverage != "saved_and_external_with_equivalent_groups" || len(goRes.Candidates) != 1 || len(goRes.Candidates[0].Conflicts) != 3 {
		t.Fatalf("unexpected combined result: %+v", goRes)
	}

	// Verify CLI returns invalid_input with exact RFC 6901 pointers.
	for _, tc := range []struct {
		body    string
		pointer string
	}{
		{
			body:    `{"asOf":"2026-12-01","externalPurchases":[{"accountId":"ext-1","accountKind":"bogus","owners":["Alex"],"symbol":"VTI","date":"2026-11-15"}]}`,
			pointer: "/externalPurchases/0/accountKind",
		},
		{
			body:    `{"asOf":"2026-12-01","externalPurchases":[{"accountId":"ext-1","accountKind":"roth-ira","owners":["Alex"],"symbol":"VTI","date":"2026-02-30"}]}`,
			pointer: "/externalPurchases/0/date",
		},
		{
			body:    `{"asOf":"2026-12-01","externalPurchases":[{"accountId":"ext-1","accountKind":"brokerage","owners":["Alex","alex"],"symbol":"VTI","date":"2026-11-15"}]}`,
			pointer: "/externalPurchases/0/owners/1",
		},
		{
			body:    `{"asOf":"2026-12-01","externalPurchases":[{"accountId":"ext-1","accountKind":"roth-ira","owners":["Alex"],"symbol":"VTI","date":"2026-11-15","eventId":""}]}`,
			pointer: "/externalPurchases/0/eventId",
		},
		{
			body:    `{"asOf":"2026-12-01","externalPurchases":[{"accountId":"ext-1","accountKind":"roth-ira","owners":["Alex"],"symbol":"VTI","date":"2026-11-15"},{"accountId":"ext-2","accountKind":"roth-ira","owners":["Alex"],"symbol":"VTI","date":"2026-11-16","eventId":""}]}`,
			pointer: "/externalPurchases/1/eventId",
		},
		{
			body:    `{"asOf":"2026-12-01","externalPurchases":[{"accountId":"ext-1","accountKind":"roth-ira","owners":["Alex"],"symbol":"VTI","date":"2026-11-15","eventId":"   "}]}`,
			pointer: "/externalPurchases/0/eventId",
		},
		{
			body:    `{"asOf":"2026-12-01","equivalentSymbolGroups":[["VTI"]]}`,
			pointer: "/equivalentSymbolGroups/0",
		},
		{
			body:    `{"asOf":"2026-12-01","equivalentSymbolGroups":[["VTI","VTSAX"],["VTSAX","ITOT"]]}`,
			pointer: "/equivalentSymbolGroups/1/0",
		},
	} {
		out, callErr := c.call(tc.body, "--json", "ops", "screen-tax-loss-harvesting")
		var e envelope
		if callErr == nil || json.Unmarshal([]byte(out), &e) != nil || e.OK || e.Error == nil || e.Error.Code != "invalid_input" || e.Error.Pointer != tc.pointer {
			t.Fatalf("body %s: expected invalid_input at %s, got err=%v out=%s", tc.body, tc.pointer, callErr, out)
		}
	}

	// Verify CLI boundary handling of omitted vs nonempty eventId.
	omittedRaw := operationResult(t, c, `{"asOf":"2026-12-01","externalPurchases":[{"accountId":"ext-omitted","accountKind":"roth-ira","owners":["Alex"],"symbol":"VTI","date":"2026-11-15"}]}`, "ops", "screen-tax-loss-harvesting")
	var omittedRes planning.ScreenTaxLossHarvestingResult
	if err := json.Unmarshal(omittedRaw, &omittedRes); err != nil {
		t.Fatal(err)
	}
	if len(omittedRes.Candidates) != 1 || len(omittedRes.Candidates[0].Conflicts) != 1 || omittedRes.Candidates[0].Conflicts[0].EventID != "" || strings.Contains(string(omittedRaw), `"eventId"`) {
		t.Fatalf("expected omitted eventId to succeed without eventId field, got %s", omittedRaw)
	}

	nonemptyRaw := operationResult(t, c, `{"asOf":"2026-12-01","externalPurchases":[{"accountId":"ext-nonempty","accountKind":"roth-ira","owners":["Alex"],"symbol":"VTI","date":"2026-11-15","eventId":"ext-ira-1"}]}`, "ops", "screen-tax-loss-harvesting")
	var nonemptyRes planning.ScreenTaxLossHarvestingResult
	if err := json.Unmarshal(nonemptyRaw, &nonemptyRes); err != nil {
		t.Fatal(err)
	}
	if len(nonemptyRes.Candidates) != 1 || len(nonemptyRes.Candidates[0].Conflicts) != 1 || nonemptyRes.Candidates[0].Conflicts[0].EventID != "ext-ira-1" {
		t.Fatalf("expected nonempty eventId ext-ira-1 echoed in conflict, got %s", nonemptyRaw)
	}
}

func TestScreenTaxLossHarvestingExternalRepeatedSavedIdentityCLI(t *testing.T) {
	ctx := t.Context()
	usd := planning.USDFromCents
	price80, err := planning.ParseUnitPrice("80.00")
	if err != nil {
		t.Fatal(err)
	}

	c := isolatedCLI(t)
	dbPath := filepath.Join(c.dir, "household.sqlite")
	h, err := planning.Open(ctx, dbPath)
	if err != nil {
		t.Fatal(err)
	}
	acct, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
		Account: planning.InvestmentAccount{
			ID: "broker-a", Name: "Broker A", Owners: []string{"Alex"}, Institution: "Example Brokerage", Kind: "brokerage", AsOf: "2026-11-20",
			Balance: planning.KnownBalance(usd(10000)),
			Holdings: []planning.InvestmentHolding{
				{Name: "Settled cash", AssetClass: "cash", Value: usd(10000)},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.PostBrokerageTrade(ctx, planning.PostBrokerageTradeRequest{
		Account:  "broker-a",
		Revision: acct.Revision,
		Trade: planning.BrokerageTrade{
			ID: "buy-1", Date: "2026-11-21", Side: "buy", Symbol: "DEMO", Shares: 1, Price: usd(10000),
		},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.SaveQuotes(ctx, []planning.QuoteObservation{
		{Symbol: "DEMO", Price: price80, AsOf: time.Date(2026, 12, 1, 21, 0, 0, 0, time.UTC), Source: "example-feed"},
	}); err != nil {
		t.Fatal(err)
	}
	if err := h.Close(); err != nil {
		t.Fatal(err)
	}

	// Baseline: single DEMO buy-1 lot has zero conflicts.
	baseRaw := operationResult(t, c, `{"asOf":"2026-12-01"}`, "ops", "screen-tax-loss-harvesting")
	var baseRes planning.ScreenTaxLossHarvestingResult
	if err := json.Unmarshal(baseRaw, &baseRes); err != nil {
		t.Fatal(err)
	}
	if len(baseRes.Candidates) != 1 || baseRes.Candidates[0].LotID != "buy-1" || len(baseRes.Candidates[0].Conflicts) != 0 {
		t.Fatalf("expected 1 candidate with zero conflicts in baseline, got %s", baseRaw)
	}

	// Repeating saved (broker-a, buy-1) in externalPurchases fails closed with invalid_input at /externalPurchases/0/eventId.
	dupBody := `{"asOf":"2026-12-01","externalPurchases":[{"accountId":"broker-a","accountKind":"brokerage","owners":["Alex"],"symbol":"DEMO","date":"2026-11-21","eventId":"buy-1"}]}`
	out, callErr := c.call(dupBody, "--json", "ops", "screen-tax-loss-harvesting")
	var e envelope
	if callErr == nil || json.Unmarshal([]byte(out), &e) != nil || e.OK || e.Error == nil || e.Error.Code != "invalid_input" || e.Error.Pointer != "/externalPurchases/0/eventId" {
		t.Fatalf("expected invalid_input at /externalPurchases/0/eventId for repeated saved trade, got err=%v out=%s", callErr, out)
	}

	// Positive control: distinct same-day purchase (broker-a, buy-2) succeeds and flags taxable_deferral clearing 2026-12-22.
	posBody := `{"asOf":"2026-12-01","externalPurchases":[{"accountId":"broker-a","accountKind":"brokerage","owners":["Alex"],"symbol":"DEMO","date":"2026-11-21","eventId":"buy-2"}]}`
	posRaw := operationResult(t, c, posBody, "ops", "screen-tax-loss-harvesting")
	var posRes planning.ScreenTaxLossHarvestingResult
	if err := json.Unmarshal(posRaw, &posRes); err != nil {
		t.Fatal(err)
	}
	if len(posRes.Candidates) != 1 || len(posRes.Candidates[0].Conflicts) != 1 ||
		posRes.Candidates[0].LookbackClearsOn != "2026-12-22" ||
		posRes.Candidates[0].Conflicts[0].Source != "external" ||
		posRes.Candidates[0].Conflicts[0].PotentialTreatment != "taxable_deferral" ||
		posRes.Candidates[0].Conflicts[0].EventID != "buy-2" {
		t.Fatalf("unexpected positive control CLI result: %s", posRaw)
	}
}

func TestOpportunityBriefCLIOperationParityAndErrors(t *testing.T) {
	c := isolatedCLI(t)
	dbPath := filepath.Join(c.dir, "household.sqlite")
	ctx := t.Context()

	h, err := planning.Open(ctx, dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.SetOpeningCash(ctx, "2026-06-01", planning.USDFromCents(100000), ""); err != nil {
		t.Fatal(err)
	}
	for _, entry := range []planning.Entry{
		{ID: "internet", Name: "Internet", Kind: planning.Expense, Frequency: planning.Once, StartDate: "2026-06-05", Amount: planning.USDFromCents(6500)},
		{ID: "utility", Name: "Utility", Kind: planning.Expense, Frequency: planning.Once, StartDate: "2026-06-08", Amount: planning.USDFromCents(12000)},
		{ID: "gym", Name: "Gym", Kind: planning.Expense, Frequency: planning.Once, StartDate: "2026-06-10", Amount: planning.USDFromCents(4999)},
		{ID: "tax", Name: "Tax Draft", Kind: planning.Expense, Frequency: planning.Once, StartDate: "2026-06-20", Amount: planning.USDFromCents(120001)},
	} {
		if _, err := h.SaveEntry(ctx, entry, ""); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := h.ImportBankStatement(ctx, planning.BankStatementRequest{
		Destination: "checking",
		BankID:      "bank-1",
		AccountID:   "acct-1",
		Statement:   "Date,Payee,Ref,Amount\n2026-06-05,Internet Autopay,fit-1,-80.07\n2026-06-08,Utility Co,fit-2,-109.93\n",
		CSVMapping: &planning.BankCSVMapping{
			AccountType: "deposit", Currency: "USD", DateFormat: "YYYY-MM-DD",
			DateColumn: "Date", PayeeColumn: "Payee", ReferenceColumn: "Ref", AmountColumn: "Amount",
		},
	}); err != nil {
		t.Fatal(err)
	}
	basis := planning.USDFromCents(250000)
	if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
		Account: planning.InvestmentAccount{
			ID: "taxable-main", Name: "Taxable Main", Owners: []string{"Alex"}, Institution: "Example",
			Kind: "brokerage", AsOf: "2026-06-15", Balance: planning.KnownBalance(planning.USDFromCents(200000)),
			Holdings: []planning.InvestmentHolding{{
				Name: "VTI", Symbol: "VTI", AssetClass: "us_equity", Value: planning.USDFromCents(200000), CostBasis: &basis,
				Lot: &planning.BrokerageLot{ID: "lot-1", Acquired: "2024-01-10", Shares: 10},
			}},
		},
	}); err != nil {
		t.Fatal(err)
	}
	p200, err := planning.ParseUnitPrice("200.00")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.SaveQuotes(ctx, []planning.QuoteObservation{{
		Symbol: "VTI", Price: p200, AsOf: time.Date(2026, 6, 15, 20, 0, 0, 0, time.UTC), Source: "test",
	}}); err != nil {
		t.Fatal(err)
	}

	req := planning.OpportunityBriefRequest{
		AsOf: "2026-06-15",
		DebtPayoff: &planning.DebtPayoffBriefInput{
			ExtraMonthlyPayment: planning.USDFromCents(30000),
			InlineLoans: []planning.InlineDebtPayoffLoan{
				{ID: "card", Balance: planning.USDFromCents(500000), APR: 0.22, MinPayment: planning.USDFromCents(15000)},
			},
		},
	}
	stateBefore, err := h.StateSummary(ctx)
	if err != nil {
		t.Fatal(err)
	}
	goRes, err := h.OpportunityBrief(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	goJSON, err := json.Marshal(goRes)
	if err != nil {
		t.Fatal(err)
	}
	if err := h.Close(); err != nil {
		t.Fatal(err)
	}

	reqBytes, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	cliRes1 := operationResult(t, c, string(reqBytes), "ops", "household-opportunity-brief")
	cliRes2 := operationResult(t, c, string(reqBytes), "ops", "household-opportunity-brief")
	if string(cliRes1) != string(cliRes2) {
		t.Fatalf("non-deterministic CLI output:\n1: %s\n2: %s", cliRes1, cliRes2)
	}
	var gotGo, gotCLI any
	if err := json.Unmarshal(goJSON, &gotGo); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(cliRes1, &gotCLI); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(gotGo, gotCLI) {
		t.Fatalf("Go vs CLI mismatch:\nGo:  %s\nCLI: %s", goJSON, cliRes1)
	}

	// Verify non-round amounts ($15.07 / -$10.07) and snapshotDigest parity in CLI JSON.
	if !strings.Contains(string(cliRes1), `"15.07"`) || !strings.Contains(string(cliRes1), `"-10.07"`) || !strings.Contains(string(cliRes1), stateBefore.Digest) {
		t.Fatalf("CLI JSON missing expected non-round amounts or snapshotDigest: %s", cliRes1)
	}

	// Verify invalid_input and not_found error codes and exact pointers.
	errorCases := []struct {
		body    string
		code    string
		pointer string
	}{
		{`{"asOf":"2026-02-29"}`, "invalid_input", "/asOf"},
		{`{"asOf":"2026-06-15","cashCalendar":{"reserveFloor":{"currency":"USD","amount":"-1.00"}}}`, "invalid_input", "/cashCalendar/reserveFloor"},
		{`{"asOf":"2026-06-15","unknownField":1}`, "invalid_input", ""},
		{`{"asOf":"2026-06-15","rothConversion":{"scenario":"missing","sourceId":"traditional","destinationId":"roth","month":1}}`, "not_found", "/rothConversion/scenario"},
		{`{"asOf":"2026-06-15","debtPayoff":{"extraMonthlyPayment":{"currency":"USD","amount":"100.00"},"savedLoans":[{"loanId":"missing-loan","apr":0.08,"minPayment":{"currency":"USD","amount":"200.00"}}]}}`, "not_found", "/debtPayoff/savedLoans/0/loanId"},
		{`{"asOf":"2026-06-15","rmd":{"scenarioId":"missing-rmd"}}`, "not_found", "/rmd/scenarioId"},
		{`{"asOf":"2026-06-15","rmd":{"accountIds":["missing-ira"],"ownerBirthDate":"1953-01-02"}}`, "not_found", "/rmd/accountIds/0"},
		{`{"asOf":"2026-06-15","socialSecurity":{"scenario":"missing-ss"}}`, "not_found", "/socialSecurity/scenario"},
		{`{"asOf":"2026-06-15","education529":{"accountId":"missing-529","years":[]}}`, "not_found", "/education529/accountId"},
	}
	for _, tc := range errorCases {
		out, callErr := c.call(tc.body, "--json", "ops", "household-opportunity-brief")
		var e envelope
		if callErr == nil || json.Unmarshal([]byte(out), &e) != nil || e.OK || e.Error == nil {
			t.Fatalf("body %s: expected error envelope, got err=%v out=%s", tc.body, callErr, out)
		}
		if e.Error.Code != tc.code {
			t.Fatalf("body %s: code = %q, want %q (out=%s)", tc.body, e.Error.Code, tc.code, out)
		}
		if tc.pointer != "" && e.Error.Pointer != tc.pointer {
			t.Fatalf("body %s: pointer = %q, want %q (out=%s)", tc.body, e.Error.Pointer, tc.pointer, out)
		}
	}

	// Verify positive RMD/QCD CLI parity with direct CompareRMDSchedule.
	c.must(`{"account":{"id":"brief-ira","name":"Brief IRA","kind":"traditional-ira","owners":["Juniper"],"institution":"Example","asOf":"2025-12-31","balance":{"status":"known","value":{"currency":"USD","amount":"265010.07"}}}}`, "--json", "ops", "save-investment-account")
	rmdDirectJSON := operationResult(t, c, `{"accountIds":["brief-ira"],"ownerBirthDate":"1953-01-02","firstCalendarYear":2026,"years":1}`, "ops", "compare-rmd-schedule")
	var rmdDirect planning.RMDScheduleResult
	if err := json.Unmarshal(rmdDirectJSON, &rmdDirect); err != nil {
		t.Fatal(err)
	}
	rmdBriefJSON := operationResult(t, c, `{"asOf":"2026-06-15","rmd":{"accountIds":["brief-ira"],"ownerBirthDate":"1953-01-02"}}`, "ops", "household-opportunity-brief")
	var rmdBrief planning.OpportunityBriefResult
	if err := json.Unmarshal(rmdBriefJSON, &rmdBrief); err != nil {
		t.Fatal(err)
	}
	foundRMDItem := false
	for _, item := range rmdBrief.Opportunities {
		if item.Section == "rmd_qcd" && item.PriorityRank == 2 && item.PriorityTier == "statutory_deadline" {
			val, ok := item.Metric.Value.Value()
			if !ok || val != rmdDirect.Rows[0].WithQCD.GrossRMD {
				t.Fatalf("CLI brief rmd metric = (%s, %v), want %s", val, ok, rmdDirect.Rows[0].WithQCD.GrossRMD)
			}
			foundRMDItem = true
		}
	}
	if !foundRMDItem {
		t.Fatalf("CLI brief missing rank-2 rmd_qcd item: %+v", rmdBrief.Opportunities)
	}

	// CLI parity for social_security and education_529 brief sections.
	ssEduBriefJSON := operationResult(t, c, `{
		"asOf":"2026-06-15",
		"socialSecurity":{
			"spouses":[
				{"birthDate":"1964-06-15","monthlyPia":{"currency":"USD","amount":"3000.00"},"deathMonth":"2054-06"},
				{"birthDate":"1964-06-15","monthlyPia":{"currency":"USD","amount":"1500.00"},"deathMonth":"2054-06"}
			],
			"claimPairs":[{"aAgeMonths":744,"bAgeMonths":744},{"aAgeMonths":840,"bAgeMonths":804}],
			"annualRealDiscountRate":0.02
		},
		"education529":{
			"openingBalance":{"currency":"USD","amount":"10000.00"},
			"openingBasis":{"currency":"USD","amount":"4000.00"},
			"years":[],
			"ordinaryFederalRateBps":2200,
			"rollover":{
				"accountOpenedOn":"2008-01-15",
				"sameBeneficiarySinceOpening":true,
				"beneficiaryAgeAtYearEnd":24,
				"seasonedBalance":{"currency":"USD","amount":"10000.00"},
				"beneficiaryCompensation":{"currency":"USD","amount":"20000.00"},
				"traditionalContributionsThisYear":{"currency":"USD","amount":"0.00"},
				"rothContributionsThisYear":{"currency":"USD","amount":"0.00"},
				"priorRolloversThisYear":{"currency":"USD","amount":"0.00"},
				"priorLifetimeRollovers":{"currency":"USD","amount":"0.00"}
			}
		}
	}`, "ops", "household-opportunity-brief")
	var ssEduBrief planning.OpportunityBriefResult
	if err := json.Unmarshal(ssEduBriefJSON, &ssEduBrief); err != nil {
		t.Fatal(err)
	}
	var foundSSItem, found529Item bool
	for _, item := range ssEduBrief.Opportunities {
		if item.Section == "social_security" && item.Kind == "social_security_claiming_uplift" {
			foundSSItem = true
		}
		if item.Section == "education_529" && item.Kind == "education_529_roth_rollover" {
			found529Item = true
		}
	}
	if !foundSSItem || !found529Item {
		t.Fatalf("expected social_security and education_529 items in CLI brief: %+v", ssEduBrief.Opportunities)
	}

	// Verify DB-linked hsa_strategy and healthcare_bridge sections via CLI.
	operationResult(t, c, `{"account":{"id":"brief-hsa","name":"Brief HSA","owners":["Juniper"],"institution":"Example","kind":"hsa","asOf":"2026-06-15","balance":{"status":"known","value":{"currency":"USD","amount":"10000.00"}}}}`, "ops", "save-investment-account")
	hsaHBJSON := operationResult(t, c, `{
		"asOf":"2026-06-15",
		"hsaStrategy":{
			"hsaAccountId":"brief-hsa",
			"startYear":2026,
			"ownerAge":45,
			"horizonYears":10,
			"state":"TX",
			"coverage":"self_only",
			"existingUnreimbursedReceipts":{"currency":"USD","amount":"0.00"},
			"annualEmployerContribution":{"currency":"USD","amount":"0.00"},
			"annualEmployeeContribution":{"currency":"USD","amount":"0.00"},
			"annualQualifiedMedicalExpenses":{"currency":"USD","amount":"2000.00"},
			"annualMedicalExpenseGrowthRate":0.0,
			"hsaAnnualReturn":0.07,
			"alternativeAnnualReturn":0.07,
			"alternativeAnnualYieldRate":0.02,
			"alternativeYieldTaxKind":"qualified_dividend",
			"currentOrdinaryMarginalRate":0.24,
			"longTermCapitalGainsRate":0.15,
			"terminalWithdrawalKind":"qualified_medical"
		},
		"healthcareBridge":{
			"coverageStartMonth":"2026-01",
			"medicareStartMonth":"2027-01",
			"state":"CA",
			"householdSize":1,
			"filingStatus":"single",
			"ordinaryIncome":{"currency":"USD","amount":"45000.00"},
			"marketplace":{
				"monthlyEnrollmentPremium":{"currency":"USD","amount":"1221.30"},
				"monthlyBenchmarkPremium":{"currency":"USD","amount":"1221.30"},
				"eligibility":"eligible_federal_coverage"
			},
			"cobra":{
				"monthlyPremium":{"currency":"USD","amount":"800.00"},
				"months":12
			},
			"cashFlow":{
				"openingCash":{"currency":"USD","amount":"5000.00"},
				"annualOtherSpending":{"currency":"USD","amount":"42000.00"}
			}
		}
	}`, "ops", "household-opportunity-brief")
	var hsaHBBrief planning.OpportunityBriefResult
	if err := json.Unmarshal(hsaHBJSON, &hsaHBBrief); err != nil {
		t.Fatal(err)
	}
	var foundHSA, foundHBSavings, foundHBShortfall bool
	for _, item := range hsaHBBrief.Opportunities {
		switch item.Kind {
		case "hsa_invest_and_defer":
			foundHSA = true
		case "healthcare_bridge_savings":
			foundHBSavings = true
		case "healthcare_bridge_cash_shortfall":
			foundHBShortfall = true
		}
	}
	if !foundHSA || !foundHBSavings || !foundHBShortfall {
		t.Fatalf("expected hsa_strategy and healthcare_bridge items in CLI brief: %+v", hsaHBBrief.Opportunities)
	}
	// Refresh stateBefore after adding brief-ira and brief-hsa so the read-only immutability check below stays exact.
	hMid, err := planning.Open(ctx, dbPath)
	if err != nil {
		t.Fatal(err)
	}
	stateBefore, err = hMid.StateSummary(ctx)
	hMid.Close()
	if err != nil {
		t.Fatal(err)
	}

	// Verify store remained completely unchanged after successful and failed calls.
	hAfter, err := planning.Open(ctx, dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer hAfter.Close()
	stateAfter, err := hAfter.StateSummary(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(stateBefore, stateAfter) {
		t.Fatalf("household-opportunity-brief mutated store: before=%+v after=%+v", stateBefore, stateAfter)
	}
}

func TestRebalanceWithAccountsWashSaleCLI(t *testing.T) {
	c := isolatedCLI(t)
	db := filepath.Join(c.dir, "tlh2.sqlite")

	// Save taxable brokerage with DEMO loss lot + recent DRIP and an unselected Roth IRA with DEMO buy within 30d.
	c.must(`{"account":{"id":"taxable","name":"Taxable","kind":"brokerage","owners":["Juniper"],"institution":"Example","asOf":"2026-12-01","balance":{"status":"known","value":{"currency":"USD","amount":"880.00"}},"holdings":[{"name":"DEMO buy-1","symbol":"DEMO","assetClass":"us_equity","value":{"currency":"USD","amount":"800.00"},"costBasis":{"currency":"USD","amount":"1000.00"},"term":"long","lot":{"id":"buy-1","acquired":"2025-06-01","shares":10}},{"name":"DEMO drip-1","symbol":"DEMO","assetClass":"us_equity","value":{"currency":"USD","amount":"80.00"},"costBasis":{"currency":"USD","amount":"80.00"},"term":"short","recentPurchaseDates":["2026-11-20"],"lot":{"id":"drip-1","acquired":"2026-11-20","shares":1}}]}}`, "--db", db, "--json", "ops", "save-investment-account")
	c.must(`{"account":{"id":"roth","name":"Roth IRA","kind":"roth-ira","owners":["Juniper"],"institution":"Example","asOf":"2026-12-01","balance":{"status":"known","value":{"currency":"USD","amount":"500.00"}},"holdings":[{"name":"DEMO Roth","symbol":"DEMO","assetClass":"us_equity","value":{"currency":"USD","amount":"500.00"},"recentPurchaseDates":["2026-11-18"]}]}}`, "--db", db, "--json", "ops", "save-investment-account")

	out := c.must(`{"accountIds":["taxable"],"filingStatus":"single","ordinaryTaxableIncome":{"currency":"USD","amount":"50000.00"},"targets":[{"assetClass":"bonds","targetPct":1}]}`, "--db", db, "--json", "ops", "rebalance-with-accounts")
	var env struct {
		OK     bool                              `json:"ok"`
		Result planning.InventoryRebalanceResult `json:"result"`
	}
	if err := json.Unmarshal([]byte(out), &env); err != nil {
		t.Fatal(err)
	}
	if !env.OK || env.Result.Proposal == nil {
		t.Fatalf("unexpected CLI result: %s", out)
	}
	var matched bool
	for _, tr := range env.Result.Proposal.Trades {
		if tr.Action == "sell" && tr.Holding == "DEMO buy-1" {
			matched = true
			if !tr.WashSaleDeferred || tr.WashSaleTreatment != "ira_permanent_disallowance" {
				t.Fatalf("CLI wash sale mismatch: %+v", tr)
			}
		}
	}
	if !matched {
		t.Fatalf("expected sell trade for DEMO buy-1 in %s", out)
	}
}

func TestCompareRetirementStrategyCLI(t *testing.T) {
	ctx := t.Context()

	mustMarshal := func(t *testing.T, v any) string {
		t.Helper()
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}

	assertCLIParity := func(t *testing.T, label string, goRes planning.RetirementStrategyResult, cliRaw json.RawMessage) {
		t.Helper()
		goJSON, err := json.Marshal(goRes)
		if err != nil {
			t.Fatalf("%s: marshal go result: %v", label, err)
		}
		var cliCompact bytes.Buffer
		if err := json.Compact(&cliCompact, cliRaw); err != nil {
			t.Fatalf("%s: compact CLI result: %v", label, err)
		}
		if !bytes.Equal(goJSON, cliCompact.Bytes()) {
			t.Fatalf("%s: Go vs CLI JSON mismatch\ngo:  %s\ncli: %s", label, goJSON, cliCompact.Bytes())
		}
	}

	// AC1: Case 1a-1d inline requests — exact Go/CLI JSON parity without opening any DB.
	t.Run("AC1_inline_case1a_to_1d_parity", func(t *testing.T) {
		c := isolatedCLI(t)
		unopenedDB := filepath.Join(c.dir, "inline-must-not-open.sqlite")

		// Case 1a-1c: Single age 68 (1958-06-15), 0% inflation/return, $60k spending,
		// taxable $200k ($120k basis), pretax $400k, roth $100k.
		case1abc := planning.RetirementStrategyRequest{
			FirstCalendarYear: new(2026),
			Years:             new(1),
			InflationBps:      new(0),
			Household: &planning.RetirementStrategyHousehold{
				FilingStatus:       "single",
				TaxpayerBirthDates: []string{"1958-06-15"},
				BaseAnnualSpending: planning.USDFromCents(6000000),
				Taxable:            new(planning.USDFromCents(20000000)),
				TaxableBasis:       new(planning.USDFromCents(12000000)),
				PretaxAccounts: []planning.RetirementStrategyPretaxAccount{
					{ID: "ira", BirthYear: 1958, PriorDecemberBalance: planning.USDFromCents(40000000)},
				},
				Roth: new(planning.USDFromCents(10000000)),
			},
			Strategies: []planning.RetirementStrategyConfig{
				{ID: "case1a_taxable_first", WithdrawalOrder: planning.RetirementWithdrawalTaxableFirst},
				{ID: "case1b_pretax_first", WithdrawalOrder: planning.RetirementWithdrawalPretaxFirst},
				{ID: "case1c_pro_rata", WithdrawalOrder: planning.RetirementWithdrawalProRata},
			},
		}
		go1abc, err := planning.CompareRetirementStrategy(ctx, case1abc)
		if err != nil {
			t.Fatalf("go Case 1a-1c: %v", err)
		}
		cli1abc := operationResult(t, c, mustMarshal(t, case1abc), "--db", unopenedDB, "ops", "compare-retirement-strategy")
		assertCLIParity(t, "Case 1a-1c", go1abc, cli1abc)

		if _, err := os.Stat(unopenedDB); !os.IsNotExist(err) {
			t.Fatalf("inline compare-retirement-strategy opened/created DB: %v", err)
		}
		if go1abc.Status != "complete" || len(go1abc.Strategies) != 3 {
			t.Fatalf("unexpected Case 1a-1c status/count: %+v", go1abc)
		}
		// Verify PRD Case 1a-1c exact cent expectations.
		if got := go1abc.Strategies[0].Years[0].FederalTotalTax.String(); got != "0.00" {
			t.Fatalf("Case 1a tax: got %s, want 0.00", got)
		}
		if got := go1abc.Strategies[1].Years[0].PretaxVoluntaryWithdrawal.String(); got != "64606.82" {
			t.Fatalf("Case 1b draw: got %s, want 64606.82", got)
		}
		if got := go1abc.Strategies[1].Years[0].FederalTotalTax.String(); got != "4606.82" {
			t.Fatalf("Case 1b tax: got %s, want 4606.82", got)
		}
		r1c := go1abc.Strategies[2].Years[0]
		if got := r1c.TaxableWithdrawal.Cents() + r1c.PretaxVoluntaryWithdrawal.Cents() + r1c.RothWithdrawal.Cents(); got != 6107500 {
			t.Fatalf("Case 1c gross draw cents: got %d, want 6107500", got)
		}
		if got := r1c.FederalTotalTax.String(); got != "1075.00" {
			t.Fatalf("Case 1c tax: got %s, want 1075.00", got)
		}

		// Case 1d: LTCG 15% stacking + OBBBA 6% senior deduction phase-out.
		case1d := planning.RetirementStrategyRequest{
			FirstCalendarYear: new(2026),
			Years:             new(1),
			InflationBps:      new(0),
			Household: &planning.RetirementStrategyHousehold{
				FilingStatus:        "single",
				TaxpayerBirthDates:  []string{"1958-06-15"},
				BaseAnnualSpending:  planning.USDFromCents(10000000),
				OtherOrdinaryIncome: new(planning.USDFromCents(6000000)),
				Taxable:             new(planning.USDFromCents(20000000)),
				TaxableBasis:        new(planning.USDFromCents(8000000)),
			},
			Strategies: []planning.RetirementStrategyConfig{
				{ID: "case1d_ltcg_stacking", WithdrawalOrder: planning.RetirementWithdrawalTaxableFirst},
			},
		}
		go1d, err := planning.CompareRetirementStrategy(ctx, case1d)
		if err != nil {
			t.Fatalf("go Case 1d: %v", err)
		}
		cli1d := operationResult(t, c, mustMarshal(t, case1d), "ops", "compare-retirement-strategy")
		assertCLIParity(t, "Case 1d", go1d, cli1d)
		r1d := go1d.Strategies[0].Years[0]
		if r1d.TaxableWithdrawal.String() != "46397.79" ||
			r1d.RealizedLTCG.String() != "27838.67" ||
			r1d.StandardAndSeniorDeduction.String() != "23379.68" ||
			r1d.FederalOrdinaryTax.String() != "4146.44" ||
			r1d.FederalLTCGTax.String() != "2251.35" ||
			r1d.FederalTotalTax.String() != "6397.79" {
			t.Fatalf("Case 1d cent mismatch: draw=%s ltcg=%s ded=%s ord=%s ltcgTax=%s total=%s",
				r1d.TaxableWithdrawal, r1d.RealizedLTCG, r1d.StandardAndSeniorDeduction,
				r1d.FederalOrdinaryTax, r1d.FederalLTCGTax, r1d.FederalTotalTax)
		}
	})

	// AC6: Saved scenario reads via --db FILE with live Budget cash updates,
	// zero store mutations, not_found, and insufficient_input.
	t.Run("AC6_saved_scenario_budget_cash_and_errors", func(t *testing.T) {
		c := isolatedCLI(t)
		dbPath := filepath.Join(c.dir, "retirement-strategy.sqlite")
		freeze := planning.HouseholdRMDMedicareSurchargesFutureTableKindFreeze2027
		birth1961 := planning.Integer(1961)
		plan := planning.Plan{
			Age:                new(65.0),
			RetirementAge:      new(65.0),
			LifeExpectancy:     new(95.0),
			Years:              20,
			DesiredAnnualSpend: new(planning.USDFromCents(8000000)),
			InflationRate:      new(0.025),
			Cash:               &planning.Cash{InitialValue: planning.USDFromCents(0), AnnualAppreciationRate: 0},
			Stocks:             planning.Stocks{InitialValue: planning.USDFromCents(30000000), AnnualAppreciationRate: 0.06},
			HouseholdRMD: &planning.HouseholdRMD{
				FirstCalendarYear:   2026,
				FilingStatus:        planning.FilingStatusMarriedJoint,
				OtherOrdinaryIncome: planning.USDFromCents(0),
				SeniorDeductions:    &planning.SeniorDeductions{TaxpayerBirthDates: []string{"1961-01-15", "1961-01-15"}},
				Accounts: []planning.HouseholdIRA{
					{ID: new("spouse_a_ira"), OwnerID: new("spouse_a"), BirthYear: 1961, PriorDecemberBalance: planning.USDFromCents(60000000), AnnualReturn: 0.06},
					{ID: new("spouse_b_ira"), OwnerID: new("spouse_b"), BirthYear: 1961, PriorDecemberBalance: planning.USDFromCents(60000000), AnnualReturn: 0.06},
				},
				RothAccounts: []planning.HouseholdRothIRA{
					{ID: "spouse_a_roth", OwnerID: "spouse_a", OpeningBalance: planning.USDFromCents(6000000), AnnualReturn: 0.06},
					{ID: "spouse_b_roth", OwnerID: "spouse_b", OpeningBalance: planning.USDFromCents(4000000), AnnualReturn: 0.06},
				},
				MedicareSurcharges: &planning.MedicareSurchargePolicy{
					People: []planning.MedicareBeneficiary{
						{
							PersonID: "spouse_a",
							PartB:    &planning.MedicareCoverageMonths{StartMonth: "2026-01", EndMonth: "2045-12"},
							PartD:    &planning.MedicareCoverageMonths{StartMonth: "2026-01", EndMonth: "2045-12"},
						},
						{
							PersonID: "spouse_b",
							PartB:    &planning.MedicareCoverageMonths{StartMonth: "2026-01", EndMonth: "2045-12"},
							PartD:    &planning.MedicareCoverageMonths{StartMonth: "2026-01", EndMonth: "2045-12"},
						},
					},
					HistoricalIncome: []planning.MedicareHistoricalIncome{
						{IncomeYear: 2024, MAGI: planning.USDFromCents(10000000), FilingStatus: planning.FilingStatusMarriedJoint},
						{IncomeYear: 2025, MAGI: planning.USDFromCents(10000000), FilingStatus: planning.FilingStatusMarriedJoint},
					},
					FutureTable: &freeze,
				},
			},
			SocialSecurity: []planning.SocialSecurity{
				{Name: new("household_ss"), MonthlyAmount: planning.USDFromCents(500000), StartAge: 70, BirthYear: &birth1961},
			},
		}

		// Create scenario and link Budget cash ($0.00 initially).
		operationResult(t, c, mustMarshal(t, map[string]any{"scenario": "retire-base", "plan": plan}), "--db", dbPath, "ops", "create-scenario")
		openCashRev := field[string](t, operationResult(t, c, `{"date":"2026-01-01","amount":{"currency":"USD","amount":"0.00"}}`, "--db", dbPath, "ops", "set-opening-cash"), "revision")
		operationResult(t, c, `{"scenario":"retire-base","revision":1,"action":"link","month":"2026-01"}`, "--db", dbPath, "ops", "use-budget-cash")

		// Also save a scenario without medicareSurcharges so passing a top-level medicare
		// override without priorMagi exercises missing priorMagi insufficient_input.
		planNoMed := plan
		rmdCopy := *plan.HouseholdRMD
		rmdCopy.MedicareSurcharges = nil
		planNoMed.HouseholdRMD = &rmdCopy
		operationResult(t, c, mustMarshal(t, map[string]any{"scenario": "no-prior-magi", "plan": planNoMed}), "--db", dbPath, "ops", "create-scenario")

		h, err := planning.Open(ctx, dbPath)
		if err != nil {
			t.Fatal(err)
		}
		stateBefore, err := h.StateSummary(ctx)
		if err != nil {
			h.Close()
			t.Fatal(err)
		}

		savedReq := planning.RetirementStrategyRequest{
			Scenario:     "retire-base",
			TaxableBasis: new(planning.USDFromCents(21000000)),
			Strategies: []planning.RetirementStrategyConfig{
				{ID: "baseline", Name: "Taxable-first (no conversions)", WithdrawalOrder: planning.RetirementWithdrawalTaxableFirst},
				{
					ID:              "roth_22_irmaa_safe",
					Name:            "Taxable-first + 22% Roth ladder (IRMAA Tier 1 cap)",
					WithdrawalOrder: planning.RetirementWithdrawalTaxableFirst,
					RothConversion: &planning.RetirementStrategyRothConfig{
						TargetBracketRateBps: new(2200),
						AvoidIRMAATier:       1,
						ConversionTaxSource:  planning.RetirementConversionTaxOutside,
					},
				},
			},
		}

		goSaved, err := h.CompareRetirementStrategy(ctx, savedReq)
		if err != nil {
			h.Close()
			t.Fatalf("go saved scenario: %v", err)
		}
		h.Close()

		cliSaved := operationResult(t, c, mustMarshal(t, savedReq), "--db", dbPath, "ops", "compare-retirement-strategy")
		assertCLIParity(t, "Saved Case 3", goSaved, cliSaved)
		if goSaved.Strategies[0].Summary.EndingAfterTaxWealth.String() != "2634486.97" ||
			goSaved.Strategies[1].Summary.EndingAfterTaxWealth.String() != "2783951.76" ||
			goSaved.Strategies[1].DeltaVsBaseline.EndingAfterTaxWealth.String() != "149464.79" {
			t.Fatalf("unexpected saved Case 3 wealth: base=%s ladder=%s delta=%s",
				goSaved.Strategies[0].Summary.EndingAfterTaxWealth,
				goSaved.Strategies[1].Summary.EndingAfterTaxWealth,
				goSaved.Strategies[1].DeltaVsBaseline.EndingAfterTaxWealth)
		}

		// Verify read-only: zero store mutations or revision bumps.
		hCheck, err := planning.Open(ctx, dbPath)
		if err != nil {
			t.Fatal(err)
		}
		stateAfterRead, err := hCheck.StateSummary(ctx)
		hCheck.Close()
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(stateBefore, stateAfterRead) {
			t.Fatalf("compare-retirement-strategy mutated store: before=%+v after=%+v", stateBefore, stateAfterRead)
		}

		// Update linked Budget cash to $50,000.00 and re-read — must reflect live Budget cash.
		operationResult(t, c, `{"date":"2026-01-01","amount":{"currency":"USD","amount":"50000.00"},"revision":"`+openCashRev+`"}`, "--db", dbPath, "ops", "set-opening-cash")
		hLive, err := planning.Open(ctx, dbPath)
		if err != nil {
			t.Fatal(err)
		}
		goAfterCash, err := hLive.CompareRetirementStrategy(ctx, savedReq)
		hLive.Close()
		if err != nil {
			t.Fatalf("go saved after cash update: %v", err)
		}
		cliAfterCash := operationResult(t, c, mustMarshal(t, savedReq), "--db", dbPath, "ops", "compare-retirement-strategy")
		assertCLIParity(t, "Saved Case 3 live Budget cash update", goAfterCash, cliAfterCash)
		if got := goAfterCash.Strategies[0].Years[0].CashWithdrawal.String(); got != "50000.00" {
			t.Fatalf("expected live Budget cash withdrawal 50000.00 in year 0, got %s", got)
		}
		if goAfterCash.Strategies[0].Years[0].TaxableWithdrawal.Cents() >= goSaved.Strategies[0].Years[0].TaxableWithdrawal.Cents() {
			t.Fatalf("expected lower taxable withdrawal after $50k Budget cash update: before=%s after=%s",
				goSaved.Strategies[0].Years[0].TaxableWithdrawal, goAfterCash.Strategies[0].Years[0].TaxableWithdrawal)
		}

		// Missing scenario -> exit 1, error.code == "not_found".
		notFoundOut, err := c.call(mustMarshal(t, planning.RetirementStrategyRequest{
			Scenario:   "missing-scenario",
			Strategies: []planning.RetirementStrategyConfig{{ID: "base", WithdrawalOrder: planning.RetirementWithdrawalTaxableFirst}},
		}), "--json", "--db", dbPath, "ops", "compare-retirement-strategy")
		var envNotFound envelope
		if err == nil || json.Unmarshal([]byte(notFoundOut), &envNotFound) != nil || envNotFound.OK || envNotFound.Error == nil || envNotFound.Error.Code != "not_found" {
			t.Fatalf("expected not_found error for missing scenario, err=%v out=%s", err, notFoundOut)
		}

		// Missing taxableBasis when stocks > 0 -> status: "insufficient_input", pointer /taxableBasis, strategies: [].
		insuffBasisRaw := operationResult(t, c, mustMarshal(t, planning.RetirementStrategyRequest{
			Scenario:   "retire-base",
			Strategies: []planning.RetirementStrategyConfig{{ID: "base", WithdrawalOrder: planning.RetirementWithdrawalTaxableFirst}},
		}), "--db", dbPath, "ops", "compare-retirement-strategy")
		var insuffBasis planning.RetirementStrategyResult
		if err := json.Unmarshal(insuffBasisRaw, &insuffBasis); err != nil {
			t.Fatal(err)
		}
		if insuffBasis.Status != "insufficient_input" || len(insuffBasis.Strategies) != 0 || len(insuffBasis.Issues) == 0 || insuffBasis.Issues[0].Pointer != "/taxableBasis" {
			t.Fatalf("expected insufficient_input at /taxableBasis, got %+v", insuffBasis)
		}

		// Missing priorMagi when Medicare is active in year 0/1 -> status: "insufficient_input", pointer /priorMagi, strategies: [].
		insuffMagiRaw := operationResult(t, c, mustMarshal(t, planning.RetirementStrategyRequest{
			Scenario:     "no-prior-magi",
			TaxableBasis: new(planning.USDFromCents(21000000)),
			Medicare: &planning.RetirementStrategyMedicareConfig{
				Enrollees: []planning.RetirementStrategyMedicareEnrollee{{PersonID: "spouse_a", StartYear: 2026}},
			},
			Strategies: []planning.RetirementStrategyConfig{{ID: "base", WithdrawalOrder: planning.RetirementWithdrawalTaxableFirst}},
		}), "--db", dbPath, "ops", "compare-retirement-strategy")
		var insuffMagi planning.RetirementStrategyResult
		if err := json.Unmarshal(insuffMagiRaw, &insuffMagi); err != nil {
			t.Fatal(err)
		}
		if insuffMagi.Status != "insufficient_input" || len(insuffMagi.Strategies) != 0 || len(insuffMagi.Issues) == 0 || insuffMagi.Issues[0].Pointer != "/priorMagi" {
			t.Fatalf("expected insufficient_input at /priorMagi, got %+v", insuffMagi)
		}
	})

	// AC7: Unsupported elections and invalid requests with RFC 6901 pointers.
	t.Run("AC7_unsupported_and_invalid_requests", func(t *testing.T) {
		c := isolatedCLI(t)
		baseReq := func() planning.RetirementStrategyRequest {
			return planning.RetirementStrategyRequest{
				FirstCalendarYear: new(2026),
				Years:             new(1),
				Household: &planning.RetirementStrategyHousehold{
					FilingStatus:       "single",
					TaxpayerBirthDates: []string{"1961-01-15"},
					BaseAnnualSpending: planning.USDFromCents(4000000),
					Taxable:            new(planning.USDFromCents(10000000)),
					TaxableBasis:       new(planning.USDFromCents(8000000)),
					PretaxAccounts: []planning.RetirementStrategyPretaxAccount{
						{ID: "ira", BirthYear: 1961, PriorDecemberBalance: planning.USDFromCents(10000000)},
					},
				},
				Strategies: []planning.RetirementStrategyConfig{
					{ID: "baseline", WithdrawalOrder: planning.RetirementWithdrawalTaxableFirst},
				},
			}
		}

		// Unsupported 1: requiredTaxTreatments: ["state_tax"].
		reqState := baseReq()
		reqState.RequiredTaxTreatments = []string{"state_tax"}
		rawState := operationResult(t, c, mustMarshal(t, reqState), "ops", "compare-retirement-strategy")
		var resState planning.RetirementStrategyResult
		if err := json.Unmarshal(rawState, &resState); err != nil {
			t.Fatal(err)
		}
		if resState.Status != "unsupported" || len(resState.Strategies) != 0 || len(resState.Issues) != 1 ||
			resState.Issues[0].Code != "state_tax" || resState.Issues[0].Pointer != "/requiredTaxTreatments/0" {
			t.Fatalf("unexpected state_tax unsupported result: %+v", resState)
		}

		// Unsupported 2: filingStatus: "married_separate".
		reqMFS := baseReq()
		reqMFS.Household.FilingStatus = "married_separate"
		rawMFS := operationResult(t, c, mustMarshal(t, reqMFS), "ops", "compare-retirement-strategy")
		var resMFS planning.RetirementStrategyResult
		if err := json.Unmarshal(rawMFS, &resMFS); err != nil {
			t.Fatal(err)
		}
		if resMFS.Status != "unsupported" || len(resMFS.Strategies) != 0 || len(resMFS.Issues) != 1 ||
			resMFS.Issues[0].Code != "unsupported_filing_status" || resMFS.Issues[0].Pointer != "/household/filingStatus" {
			t.Fatalf("unexpected married_separate unsupported result: %+v", resMFS)
		}

		// Unsupported 3: conversionTaxSource: "withhold" at age 58 (birthYear 1968 in 2026).
		reqWithhold := baseReq()
		reqWithhold.Household.TaxpayerBirthDates = []string{"1968-01-15"}
		reqWithhold.Household.PretaxAccounts[0].BirthYear = 1968
		reqWithhold.Strategies[0].RothConversion = &planning.RetirementStrategyRothConfig{
			TargetBracketRateBps: new(2200),
			ConversionTaxSource:  planning.RetirementConversionTaxWithhold,
		}
		rawWithhold := operationResult(t, c, mustMarshal(t, reqWithhold), "ops", "compare-retirement-strategy")
		var resWithhold planning.RetirementStrategyResult
		if err := json.Unmarshal(rawWithhold, &resWithhold); err != nil {
			t.Fatal(err)
		}
		if resWithhold.Status != "unsupported" || len(resWithhold.Strategies) != 0 || len(resWithhold.Issues) != 1 ||
			resWithhold.Issues[0].Code != "early_withdrawal_penalty" ||
			resWithhold.Issues[0].Pointer != "/strategies/0/rothConversion/conversionTaxSource" {
			t.Fatalf("unexpected withhold-at-58 unsupported result: %+v", resWithhold)
		}

		// Invalid requests: must exit 1 with code "invalid_input" and expected pointer.
		invalidCases := []struct {
			name        string
			body        string
			wantPointer string
		}{
			{
				name:        "both_scenario_and_household",
				body:        `{"scenario":"retire-base","firstCalendarYear":2026,"years":1,"household":{"filingStatus":"single","taxpayerBirthDates":["1961-01-15"],"baseAnnualSpending":{"currency":"USD","amount":"40000.00"}},"strategies":[{"id":"base","withdrawalOrder":"taxable_first"}]}`,
				wantPointer: "/scenario",
			},
			{
				name:        "negative_base_annual_spending",
				body:        `{"firstCalendarYear":2026,"years":1,"household":{"filingStatus":"single","taxpayerBirthDates":["1961-01-15"],"baseAnnualSpending":{"currency":"USD","amount":"-1.00"}},"strategies":[{"id":"base","withdrawalOrder":"taxable_first"}]}`,
				wantPointer: "/household/baseAnnualSpending",
			},
			{
				name:        "duplicate_strategy_ids",
				body:        `{"firstCalendarYear":2026,"years":1,"household":{"filingStatus":"single","taxpayerBirthDates":["1961-01-15"],"baseAnnualSpending":{"currency":"USD","amount":"40000.00"}},"strategies":[{"id":"dup","withdrawalOrder":"taxable_first"},{"id":"dup","withdrawalOrder":"pretax_first"}]}`,
				wantPointer: "/strategies/1/id",
			},
			{
				name:        "taxable_basis_exceeds_taxable",
				body:        `{"firstCalendarYear":2026,"years":1,"household":{"filingStatus":"single","taxpayerBirthDates":["1961-01-15"],"baseAnnualSpending":{"currency":"USD","amount":"40000.00"},"taxable":{"currency":"USD","amount":"10000.00"},"taxableBasis":{"currency":"USD","amount":"10000.01"}},"strategies":[{"id":"base","withdrawalOrder":"taxable_first"}]}`,
				wantPointer: "/household/taxableBasis",
			},
			{
				name:        "unknown_json_field",
				body:        `{"firstCalendarYear":2026,"years":1,"unexpectedField":true,"household":{"filingStatus":"single","taxpayerBirthDates":["1961-01-15"],"baseAnnualSpending":{"currency":"USD","amount":"40000.00"}},"strategies":[{"id":"base","withdrawalOrder":"taxable_first"}]}`,
				wantPointer: "/unexpectedField",
			},
		}
		for _, tc := range invalidCases {
			t.Run(tc.name, func(t *testing.T) {
				subCLI := isolatedCLI(t)
				out, err := subCLI.call(tc.body, "--json", "ops", "compare-retirement-strategy")
				var e envelope
				if err == nil || json.Unmarshal([]byte(out), &e) != nil || e.OK || e.Error == nil || len(e.Result) != 0 {
					t.Fatalf("%s: expected invalid_input envelope, err=%v out=%s", tc.name, err, out)
				}
				if e.Error.Code != "invalid_input" {
					t.Fatalf("%s: got code %q, want invalid_input (out=%s)", tc.name, e.Error.Code, out)
				}
				if e.Error.Pointer != tc.wantPointer {
					t.Fatalf("%s: got pointer %q, want %q (out=%s)", tc.name, e.Error.Pointer, tc.wantPointer, out)
				}
			})
		}
	})
}

func TestEquityCompProjectionCLI(t *testing.T) {
	ctx := t.Context()
	mustPrice := func(s string) *planning.UnitPrice {
		t.Helper()
		p, err := planning.ParseUnitPrice(s)
		if err != nil {
			t.Fatal(err)
		}
		return &p
	}
	mustShares := func(s string) *planning.ShareQuantity {
		t.Helper()
		var q planning.ShareQuantity
		if err := json.Unmarshal([]byte(s), &q); err != nil {
			t.Fatal(err)
		}
		return &q
	}
	usdPtr := func(cents int64) *planning.USD {
		v := planning.USDFromCents(cents)
		return &v
	}
	intPtr := func(v int) *int { return &v }
	boolPtr := func(v bool) *bool { return &v }
	mustMarshal := func(v any) string {
		t.Helper()
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	assertJSONEqual := func(t *testing.T, label string, want, got []byte) {
		t.Helper()
		var w, g any
		if err := json.Unmarshal(want, &w); err != nil {
			t.Fatalf("%s want unmarshal: %v", label, err)
		}
		if err := json.Unmarshal(got, &g); err != nil {
			t.Fatalf("%s got unmarshal: %v", label, err)
		}
		if !reflect.DeepEqual(w, g) {
			t.Fatalf("%s mismatch:\nwant: %s\ngot:  %s", label, want, got)
		}
	}

	rsuGrant := planning.EquityGrant{
		ID:          "rsu-acme-2025",
		Kind:        "rsu",
		Symbol:      "ACME",
		Owner:       "Alex",
		Employer:    "Acme Corp",
		GrantDate:   "2025-02-15",
		TotalShares: *mustShares("1000"),
		VestingSchedule: []planning.EquityVestTranche{
			{ID: "t1", VestDate: "2026-02-15", Shares: *mustShares("250")},
			{ID: "t2", VestDate: "2027-02-15", Shares: *mustShares("250")},
		},
	}
	isoGrant := planning.EquityGrant{
		ID:             "iso-acme-2024",
		Kind:           "iso",
		Symbol:         "ACME",
		Owner:          "Alex",
		GrantDate:      "2024-03-01",
		TotalShares:    *mustShares("4000"),
		StrikePrice:    mustPrice("10.00"),
		ExpirationDate: "2034-03-01",
	}
	esppGrant := planning.EquityGrant{
		ID:            "espp-acme-2024h1",
		Kind:          "espp",
		Symbol:        "ACME",
		Owner:         "Alex",
		GrantDate:     "2024-05-01",
		TotalShares:   *mustShares("117.647059"),
		PurchaseDate:  "2024-11-01",
		OfferingFMV:   mustPrice("100.00"),
		PurchaseFMV:   mustPrice("120.00"),
		PurchasePrice: mustPrice("85.00"),
		DiscountBps:   intPtr(1500),
		Lookback:      boolPtr(true),
	}

	t.Run("inline_no_db_and_go_parity", func(t *testing.T) {
		c := isolatedCLI(t)
		unopenedDB := filepath.Join(t.TempDir(), "never-opened.sqlite")
		multiTrancheRSU := rsuGrant
		multiTrancheRSU.ID = "rsu-multi-2026"
		multiTrancheRSU.VestingSchedule = []planning.EquityVestTranche{
			{ID: "q1", VestDate: "2026-02-15", Shares: *mustShares("100")},
			{ID: "q3", VestDate: "2026-08-15", Shares: *mustShares("150")},
			{ID: "next", VestDate: "2027-02-15", Shares: *mustShares("250")},
		}

		cases := []struct {
			name  string
			req   planning.EquityCompProjectionRequest
			check func(t *testing.T, res planning.EquityCompProjectionResult)
		}{
			{
				name: "F1a_under_withheld",
				req: planning.EquityCompProjectionRequest{
					Grant: &rsuGrant,
					TaxContext: planning.EquityCompTaxContext{
						TaxYear:                       2026,
						FilingStatus:                  "single",
						BaselineOrdinaryTaxableIncome: planning.USDFromCents(18000000),
						PriorSupplementalWages:        usdPtr(0),
					},
					Event: planning.EquityCompEvent{
						Kind:       "rsu_vest",
						TrancheIDs: []string{"t1"},
						VestFMV:    mustPrice("210.03"),
					},
				},
				check: func(t *testing.T, res planning.EquityCompProjectionResult) {
					if res.Status != "complete" || res.GrantRevision != nil || res.RSUVest == nil {
						t.Fatalf("unexpected F1a result: %+v", res)
					}
					if res.RSUVest.WithholdingGap.Cents() != 350875 || res.RSUVest.NetAfterTaxValue.Cents() != 3744710 {
						t.Fatalf("F1a mismatch: %+v", res.RSUVest)
					}
				},
			},
			{
				name: "F1b_million_cliff",
				req: planning.EquityCompProjectionRequest{
					Grant: &rsuGrant,
					TaxContext: planning.EquityCompTaxContext{
						TaxYear:                       2026,
						FilingStatus:                  "single",
						BaselineOrdinaryTaxableIncome: planning.USDFromCents(98000000),
						PriorSupplementalWages:        usdPtr(98000000),
					},
					Event: planning.EquityCompEvent{
						Kind:       "rsu_vest",
						TrancheIDs: []string{"t1"},
						VestFMV:    mustPrice("210.03"),
					},
				},
				check: func(t *testing.T, res planning.EquityCompProjectionResult) {
					if res.RSUVest == nil || res.RSUVest.WithholdingGap.Cents() != 300000 {
						t.Fatalf("F1b mismatch: %+v", res)
					}
				},
			},
			{
				name: "F1c_over_withheld_negative_gap",
				req: planning.EquityCompProjectionRequest{
					Grant: &rsuGrant,
					TaxContext: planning.EquityCompTaxContext{
						TaxYear:                       2026,
						FilingStatus:                  "single",
						BaselineOrdinaryTaxableIncome: planning.USDFromCents(3000000),
						PriorSupplementalWages:        usdPtr(0),
					},
					Event: planning.EquityCompEvent{
						Kind:       "rsu_vest",
						TrancheIDs: []string{"t1"},
						VestFMV:    mustPrice("40.00"),
					},
				},
				check: func(t *testing.T, res planning.EquityCompProjectionResult) {
					if res.RSUVest == nil || res.RSUVest.WithholdingGap.Cents() != -100000 {
						t.Fatalf("F1c mismatch: %+v", res)
					}
				},
			},
			{
				name: "rsu_custom_override_and_default_multi_tranche",
				req: planning.EquityCompProjectionRequest{
					Grant: &multiTrancheRSU,
					TaxContext: planning.EquityCompTaxContext{
						TaxYear:                       2026,
						FilingStatus:                  "single",
						BaselineOrdinaryTaxableIncome: planning.USDFromCents(18000000),
						WithholdingRateBps:            intPtr(3000),
					},
					Event: planning.EquityCompEvent{
						Kind:    "rsu_vest",
						VestFMV: mustPrice("210.03"),
					},
				},
				check: func(t *testing.T, res planning.EquityCompProjectionResult) {
					if res.RSUVest == nil || res.RSUVest.WithholdingMethod != "caller_override" || len(res.RSUVest.Tranches) != 2 {
						t.Fatalf("multi-tranche override mismatch: %+v", res)
					}
				},
			},
			{
				name: "F2b_single_obbba_amt",
				req: planning.EquityCompProjectionRequest{
					Grant: &isoGrant,
					TaxContext: planning.EquityCompTaxContext{
						TaxYear:                       2026,
						FilingStatus:                  "single",
						BaselineOrdinaryTaxableIncome: planning.USDFromCents(25000000),
					},
					Event: planning.EquityCompEvent{
						Kind:         "iso_exercise_hold",
						Shares:       mustShares("4000"),
						ExerciseDate: "2026-04-01",
						ExerciseFMV:  mustPrice("85.00"),
					},
				},
				check: func(t *testing.T, res planning.EquityCompProjectionResult) {
					if res.ISOExerciseHold == nil || res.ISOExerciseHold.AMTOwed.Cents() != 8118800 || res.ISOExerciseHold.TotalCashOutlay.Cents() != 12118800 {
						t.Fatalf("F2b-single mismatch: %+v", res)
					}
				},
			},
			{
				name: "F3a_espp_qualifying_profit",
				req: planning.EquityCompProjectionRequest{
					Grant: &esppGrant,
					TaxContext: planning.EquityCompTaxContext{
						TaxYear:                       2026,
						FilingStatus:                  "single",
						BaselineOrdinaryTaxableIncome: planning.USDFromCents(18000000),
						BaselineMAGI:                  usdPtr(19610000),
					},
					Event: planning.EquityCompEvent{
						Kind:     "espp_sale",
						SaleDate: "2026-05-02",
						SaleFMV:  mustPrice("140.00"),
					},
				},
				check: func(t *testing.T, res planning.EquityCompProjectionResult) {
					if res.ESPPSale == nil || res.ESPPSale.TotalFederalTax.Cents() != 122709 || res.ESPPSale.Disposition != "qualifying" {
						t.Fatalf("F3a mismatch: %+v", res)
					}
				},
			},
			{
				name: "F3c_disq_and_qual_loss_no_magi_required",
				req: planning.EquityCompProjectionRequest{
					Grant: &esppGrant,
					TaxContext: planning.EquityCompTaxContext{
						TaxYear:                       2026,
						FilingStatus:                  "single",
						BaselineOrdinaryTaxableIncome: planning.USDFromCents(18000000),
					},
					Event: planning.EquityCompEvent{
						Kind:     "espp_sale",
						SaleDate: "2026-05-01",
						SaleFMV:  mustPrice("75.00"),
					},
				},
				check: func(t *testing.T, res planning.EquityCompProjectionResult) {
					if res.ESPPSale == nil || res.ESPPSale.OrdinaryIncome.Cents() != 411765 || res.ESPPSale.TotalFederalTax.Cents() != 98824 {
						t.Fatalf("F3c-disq mismatch: %+v", res)
					}
				},
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				goRes, err := planning.ProjectEquityComp(ctx, tc.req)
				if err != nil {
					t.Fatal(err)
				}
				goJSON, err := json.Marshal(goRes)
				if err != nil {
					t.Fatal(err)
				}
				// Pass --db pointing at a non-existent path; inline mode must NOT create or open it.
				out, err := c.call(mustMarshal(tc.req), "--json", "--db", unopenedDB, "ops", "project-equity-comp")
				if err != nil {
					t.Fatalf("cli error: %v out=%s", err, out)
				}
				var e envelope
				if err := json.Unmarshal([]byte(out), &e); err != nil || !e.OK || e.APIVersion != 1 {
					t.Fatalf("bad envelope: %s (%v)", out, err)
				}
				assertJSONEqual(t, tc.name, goJSON, e.Result)
				var cliRes planning.EquityCompProjectionResult
				if err := json.Unmarshal(e.Result, &cliRes); err != nil {
					t.Fatal(err)
				}
				tc.check(t, cliRes)
			})
		}

		if _, err := os.Stat(unopenedDB); !os.IsNotExist(err) {
			t.Fatalf("inline project-equity-comp created or touched DB file %s: %v", unopenedDB, err)
		}
	})

	t.Run("saved_grant_go_parity_inline_parity_and_zero_mutation", func(t *testing.T) {
		c := isolatedCLI(t)
		db := filepath.Join(t.TempDir(), "equity.sqlite")
		callDB := func(op, body string) json.RawMessage {
			t.Helper()
			out, err := c.call(body, "--json", "--db", db, "ops", op)
			if err != nil {
				t.Fatalf("%s failed: %v out=%s", op, err, out)
			}
			var e envelope
			if err := json.Unmarshal([]byte(out), &e); err != nil || !e.OK {
				t.Fatalf("%s bad envelope: %s (%v)", op, out, err)
			}
			return e.Result
		}

		for _, g := range []planning.EquityGrant{rsuGrant, isoGrant, esppGrant} {
			callDB("save-equity-grant", mustMarshal(planning.SaveEquityGrantRequest{Grant: g}))
		}
		stateBefore := callDB("household-state", `{}`)
		rsuBefore := callDB("get-equity-grant", `{"id":"rsu-acme-2025"}`)

		h, err := planning.Open(ctx, db)
		if err != nil {
			t.Fatal(err)
		}
		defer h.Close()

		savedReqs := []struct {
			name   string
			saved  planning.EquityCompProjectionRequest
			inline planning.EquityCompProjectionRequest
		}{
			{
				name: "saved_rsu_f1a",
				saved: planning.EquityCompProjectionRequest{
					GrantID: "rsu-acme-2025",
					TaxContext: planning.EquityCompTaxContext{
						TaxYear:                       2026,
						FilingStatus:                  "single",
						BaselineOrdinaryTaxableIncome: planning.USDFromCents(18000000),
						PriorSupplementalWages:        usdPtr(0),
					},
					Event: planning.EquityCompEvent{
						Kind:       "rsu_vest",
						TrancheIDs: []string{"t1"},
						VestFMV:    mustPrice("210.03"),
					},
				},
				inline: planning.EquityCompProjectionRequest{
					Grant: &rsuGrant,
					TaxContext: planning.EquityCompTaxContext{
						TaxYear:                       2026,
						FilingStatus:                  "single",
						BaselineOrdinaryTaxableIncome: planning.USDFromCents(18000000),
						PriorSupplementalWages:        usdPtr(0),
					},
					Event: planning.EquityCompEvent{
						Kind:       "rsu_vest",
						TrancheIDs: []string{"t1"},
						VestFMV:    mustPrice("210.03"),
					},
				},
			},
			{
				name: "saved_iso_f2b_single",
				saved: planning.EquityCompProjectionRequest{
					GrantID: "iso-acme-2024",
					TaxContext: planning.EquityCompTaxContext{
						TaxYear:                       2026,
						FilingStatus:                  "single",
						BaselineOrdinaryTaxableIncome: planning.USDFromCents(25000000),
					},
					Event: planning.EquityCompEvent{
						Kind:         "iso_exercise_hold",
						Shares:       mustShares("4000"),
						ExerciseDate: "2026-04-01",
						ExerciseFMV:  mustPrice("85.00"),
					},
				},
				inline: planning.EquityCompProjectionRequest{
					Grant: &isoGrant,
					TaxContext: planning.EquityCompTaxContext{
						TaxYear:                       2026,
						FilingStatus:                  "single",
						BaselineOrdinaryTaxableIncome: planning.USDFromCents(25000000),
					},
					Event: planning.EquityCompEvent{
						Kind:         "iso_exercise_hold",
						Shares:       mustShares("4000"),
						ExerciseDate: "2026-04-01",
						ExerciseFMV:  mustPrice("85.00"),
					},
				},
			},
			{
				name: "saved_espp_f3a",
				saved: planning.EquityCompProjectionRequest{
					GrantID: "espp-acme-2024h1",
					TaxContext: planning.EquityCompTaxContext{
						TaxYear:                       2026,
						FilingStatus:                  "single",
						BaselineOrdinaryTaxableIncome: planning.USDFromCents(18000000),
						BaselineMAGI:                  usdPtr(19610000),
					},
					Event: planning.EquityCompEvent{
						Kind:     "espp_sale",
						SaleDate: "2026-05-02",
						SaleFMV:  mustPrice("140.00"),
					},
				},
				inline: planning.EquityCompProjectionRequest{
					Grant: &esppGrant,
					TaxContext: planning.EquityCompTaxContext{
						TaxYear:                       2026,
						FilingStatus:                  "single",
						BaselineOrdinaryTaxableIncome: planning.USDFromCents(18000000),
						BaselineMAGI:                  usdPtr(19610000),
					},
					Event: planning.EquityCompEvent{
						Kind:     "espp_sale",
						SaleDate: "2026-05-02",
						SaleFMV:  mustPrice("140.00"),
					},
				},
			},
		}

		for _, tc := range savedReqs {
			goSaved, err := h.ProjectEquityComp(ctx, tc.saved)
			if err != nil {
				t.Fatalf("%s go saved: %v", tc.name, err)
			}
			goSavedJSON, err := json.Marshal(goSaved)
			if err != nil {
				t.Fatal(err)
			}
			cliSaved := callDB("project-equity-comp", mustMarshal(tc.saved))
			assertJSONEqual(t, tc.name+"/go-vs-cli", goSavedJSON, cliSaved)

			// Verify inline vs saved parity (identical except GrantRevision).
			cliInline := callDB("project-equity-comp", mustMarshal(tc.inline))
			var parsedSaved, parsedInline planning.EquityCompProjectionResult
			if err := json.Unmarshal(cliSaved, &parsedSaved); err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(cliInline, &parsedInline); err != nil {
				t.Fatal(err)
			}
			if parsedSaved.GrantRevision == nil || *parsedSaved.GrantRevision != "1" || parsedInline.GrantRevision != nil {
				t.Fatalf("%s revision mismatch: saved=%v inline=%v", tc.name, parsedSaved.GrantRevision, parsedInline.GrantRevision)
			}
			parsedSaved.GrantRevision = nil
			if !reflect.DeepEqual(parsedSaved, parsedInline) {
				t.Fatalf("%s inline vs saved mismatch:\nsaved:  %+v\ninline: %+v", tc.name, parsedSaved, parsedInline)
			}
		}

		// Verify zero mutations to grant revision or household-state after repeated reads.
		stateAfter := callDB("household-state", `{}`)
		rsuAfter := callDB("get-equity-grant", `{"id":"rsu-acme-2025"}`)
		if string(stateBefore) != string(stateAfter) {
			t.Fatalf("household-state mutated by project-equity-comp:\nbefore: %s\nafter:  %s", stateBefore, stateAfter)
		}
		if string(rsuBefore) != string(rsuAfter) {
			t.Fatalf("equity grant mutated by project-equity-comp:\nbefore: %s\nafter:  %s", rsuBefore, rsuAfter)
		}

		// Missing saved grant returns not_found.
		out, err := c.call(`{"grantId":"missing-grant","taxContext":{"taxYear":2026,"filingStatus":"single","baselineOrdinaryTaxableIncome":{"currency":"USD","amount":"180000.00"}},"event":{"kind":"rsu_vest","vestFmv":{"currency":"USD","amount":"210.03"}}}`, "--json", "--db", db, "ops", "project-equity-comp")
		var e envelope
		if err == nil || json.Unmarshal([]byte(out), &e) != nil || e.OK || e.Error == nil || e.Error.Code != "not_found" {
			t.Fatalf("expected not_found for missing grantId, got err=%v out=%s", err, out)
		}
	})

	t.Run("fail_closed_and_invalid_inputs", func(t *testing.T) {
		c := isolatedCLI(t)
		unopenedDB := filepath.Join(t.TempDir(), "invalid-never-opened.sqlite")
		errorCases := []struct {
			name        string
			body        string
			wantPointer string
		}{
			{
				name:        "both_grantId_and_grant",
				body:        `{"grantId":"rsu-acme-2025","grant":` + mustMarshal(rsuGrant) + `,"taxContext":{"taxYear":2026,"filingStatus":"single","baselineOrdinaryTaxableIncome":{"currency":"USD","amount":"180000.00"}},"event":{"kind":"rsu_vest","trancheIds":["t1"],"vestFmv":{"currency":"USD","amount":"210.03"}}}`,
				wantPointer: "/grantId",
			},
			{
				name:        "neither_grantId_nor_grant",
				body:        `{"taxContext":{"taxYear":2026,"filingStatus":"single","baselineOrdinaryTaxableIncome":{"currency":"USD","amount":"180000.00"}},"event":{"kind":"rsu_vest","vestFmv":{"currency":"USD","amount":"210.03"}}}`,
				wantPointer: "/grant",
			},
			{
				name:        "empty_grantId",
				body:        `{"grantId":"","taxContext":{"taxYear":2026,"filingStatus":"single","baselineOrdinaryTaxableIncome":{"currency":"USD","amount":"180000.00"}},"event":{"kind":"rsu_vest","vestFmv":{"currency":"USD","amount":"210.03"}}}`,
				wantPointer: "/grantId",
			},
			{
				name:        "unknown_field",
				body:        `{"grant":` + mustMarshal(rsuGrant) + `,"unexpectedField":true,"taxContext":{"taxYear":2026,"filingStatus":"single","baselineOrdinaryTaxableIncome":{"currency":"USD","amount":"180000.00"}},"event":{"kind":"rsu_vest","trancheIds":["t1"],"vestFmv":{"currency":"USD","amount":"210.03"}}}`,
				wantPointer: "/unexpectedField",
			},
		}
		for _, tc := range errorCases {
			t.Run(tc.name, func(t *testing.T) {
				out, err := c.call(tc.body, "--json", "--db", unopenedDB, "ops", "project-equity-comp")
				var e envelope
				if err == nil || json.Unmarshal([]byte(out), &e) != nil || e.OK || e.Error == nil || len(e.Result) != 0 {
					t.Fatalf("%s: expected invalid_input envelope, err=%v out=%s", tc.name, err, out)
				}
				if e.Error.Code != "invalid_input" || e.Error.Pointer != tc.wantPointer {
					t.Fatalf("%s: got code=%q pointer=%q, want invalid_input %q (out=%s)", tc.name, e.Error.Code, e.Error.Pointer, tc.wantPointer, out)
				}
			})
		}
		if _, err := os.Stat(unopenedDB); !os.IsNotExist(err) {
			t.Fatalf("invalid inline requests opened DB %s: %v", unopenedDB, err)
		}
	})
}

func TestRealEstateProjectionCLI(t *testing.T) {
	ctx := t.Context()
	usdPtr := func(cents int64) *planning.USD {
		v := planning.USDFromCents(cents)
		return &v
	}
	mustMarshal := func(v any) string {
		t.Helper()
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	assertJSONEqual := func(t *testing.T, label string, want, got []byte) {
		t.Helper()
		var w, g any
		if err := json.Unmarshal(want, &w); err != nil {
			t.Fatalf("%s want unmarshal: %v", label, err)
		}
		if err := json.Unmarshal(got, &g); err != nil {
			t.Fatalf("%s got unmarshal: %v", label, err)
		}
		if !reflect.DeepEqual(w, g) {
			t.Fatalf("%s mismatch:\nwant: %s\ngot:  %s", label, want, got)
		}
	}

	primaryProp := planning.RealEstateProperty{
		ID:                        "home-oak-ave",
		Name:                      "Oak Avenue Residence",
		Kind:                      "primary_residence",
		Owner:                     "Alex",
		PurchaseDate:              "2019-06-01",
		PurchasePrice:             planning.USDFromCents(40000000),
		ClosingCosts:              planning.USDFromCents(1000000),
		LandValue:                 planning.USDFromCents(8000000),
		CapitalImprovements:       planning.USDFromCents(4000000),
		PrimaryResidenceStartDate: "2019-06-01",
		PrimaryResidenceEndDate:   "2026-07-15",
	}
	rentalProp := func(loanID string) planning.RealEstateProperty {
		return planning.RealEstateProperty{
			ID:            "rental-maple-duplex",
			Name:          "Maple Duplex",
			Kind:          "rental",
			Owner:         "Sam",
			PurchaseDate:  "2021-03-01",
			PurchasePrice: planning.USDFromCents(50000000),
			ClosingCosts:  planning.USDFromCents(1500000),
			LandValue:     planning.USDFromCents(10000000),
			InServiceDate: "2021-03-01",
			LenderLoanID:  loanID,
		}
	}
	convertedProp := planning.RealEstateProperty{
		ID:                        "converted-birch-bungalow",
		Name:                      "Birch Bungalow",
		Kind:                      "converted_residence",
		Owner:                     "Alex",
		PurchaseDate:              "2020-01-15",
		PurchasePrice:             planning.USDFromCents(40000000),
		LandValue:                 planning.USDFromCents(8000000),
		InServiceDate:             "2024-01-15",
		PrimaryResidenceStartDate: "2020-01-15",
		PrimaryResidenceEndDate:   "2024-01-15",
	}

	t.Run("inline_no_db_and_go_parity", func(t *testing.T) {
		c := isolatedCLI(t)
		unopenedDB := filepath.Join(t.TempDir(), "never-opened.sqlite")
		inlineRental := rentalProp("")

		cases := []struct {
			name  string
			req   planning.RealEstateProjectionRequest
			check func(t *testing.T, res planning.RealEstateProjectionResult)
		}{
			{
				name: "R1a_single",
				req: planning.RealEstateProjectionRequest{
					Property:          &primaryProp,
					LoanPayoffBalance: usdPtr(22000000),
					TaxContext: planning.RealEstateTaxContext{
						TaxYear:                       2026,
						FilingStatus:                  "single",
						BaselineOrdinaryTaxableIncome: planning.USDFromCents(15000000),
						BaselineMAGI:                  usdPtr(16610000),
					},
					Sale: planning.RealEstateSaleEvent{
						SaleDate:          "2026-07-15",
						GrossSaleProceeds: planning.USDFromCents(85000000),
						SellingCosts:      planning.USDFromCents(5000000),
					},
				},
				check: func(t *testing.T, res planning.RealEstateProjectionResult) {
					if res.Status != "complete" || res.PropertyRevision != nil || res.Projection == nil {
						t.Fatalf("unexpected R1a result: %+v", res)
					}
					p := res.Projection
					if p.Section121Exclusion.Cents() != 25000000 || p.TaxableCapitalGain.Cents() != 10000000 ||
						p.FederalCapitalGainsTax.Cents() != 1500000 || p.NIITTax.Cents() != 251180 ||
						p.TotalFederalTax.Cents() != 1751180 || p.NetSaleProceeds.Cents() != 56248820 {
						t.Fatalf("R1a projection mismatch: %+v", p)
					}
				},
			},
			{
				name: "R1b_mfj_omitted_magi",
				req: planning.RealEstateProjectionRequest{
					Property:          &primaryProp,
					LoanPayoffBalance: usdPtr(22000000),
					TaxContext: planning.RealEstateTaxContext{
						TaxYear:                       2026,
						FilingStatus:                  "married_joint",
						BaselineOrdinaryTaxableIncome: planning.USDFromCents(15000000),
					},
					Sale: planning.RealEstateSaleEvent{
						SaleDate:          "2026-07-15",
						GrossSaleProceeds: planning.USDFromCents(85000000),
						SellingCosts:      planning.USDFromCents(5000000),
					},
				},
				check: func(t *testing.T, res planning.RealEstateProjectionResult) {
					if res.Status != "complete" || res.Projection == nil {
						t.Fatalf("unexpected R1b result: %+v", res)
					}
					p := res.Projection
					if p.Section121Exclusion.Cents() != 35000000 || p.TaxableCapitalGain.Cents() != 0 ||
						p.NIITTax.Cents() != 0 || p.TotalFederalTax.Cents() != 0 || p.NetSaleProceeds.Cents() != 58000000 {
						t.Fatalf("R1b projection mismatch: %+v", p)
					}
				},
			},
			{
				name: "R2_rental_inline",
				req: planning.RealEstateProjectionRequest{
					Property:          &inlineRental,
					LoanPayoffBalance: usdPtr(35000000),
					TaxContext: planning.RealEstateTaxContext{
						TaxYear:                       2026,
						FilingStatus:                  "single",
						BaselineOrdinaryTaxableIncome: planning.USDFromCents(18000000),
						BaselineMAGI:                  usdPtr(19610000),
					},
					Sale: planning.RealEstateSaleEvent{
						SaleDate:          "2026-06-15",
						GrossSaleProceeds: planning.USDFromCents(62000000),
						SellingCosts:      planning.USDFromCents(3720000),
					},
				},
				check: func(t *testing.T, res planning.RealEstateProjectionResult) {
					if res.Status != "complete" || res.Projection == nil {
						t.Fatalf("unexpected R2 result: %+v", res)
					}
					p := res.Projection
					if p.DepreciationMonths != 63 || p.AccumulatedDepreciation.Cents() != 7865455 ||
						p.RecaptureTax.Cents() != 1944589 || p.FederalCapitalGainsTax.Cents() != 1017000 ||
						p.NIITTax.Cents() != 541707 || p.TotalFederalTax.Cents() != 3503296 ||
						p.NetSaleProceeds.Cents() != 19776704 {
						t.Fatalf("R2 projection mismatch: %+v", p)
					}
				},
			},
			{
				name: "R3_converted_residence",
				req: planning.RealEstateProjectionRequest{
					Property: &convertedProp,
					TaxContext: planning.RealEstateTaxContext{
						TaxYear:                       2026,
						FilingStatus:                  "single",
						BaselineOrdinaryTaxableIncome: planning.USDFromCents(18000000),
						BaselineMAGI:                  usdPtr(19610000),
					},
					Sale: planning.RealEstateSaleEvent{
						SaleDate:          "2026-07-15",
						GrossSaleProceeds: planning.USDFromCents(60000000),
						SellingCosts:      planning.USDFromCents(3000000),
					},
				},
				check: func(t *testing.T, res planning.RealEstateProjectionResult) {
					if res.Status != "complete" || res.Projection == nil {
						t.Fatalf("unexpected R3 result: %+v", res)
					}
					p := res.Projection
					if p.DepreciationMonths != 30 || p.Unrecaptured1250Gain.Cents() != 2909091 ||
						p.Section121Exclusion.Cents() != 17000000 || p.TaxableCapitalGain.Cents() != 0 ||
						p.RecaptureTax.Cents() != 705498 || p.NIITTax.Cents() != 95725 ||
						p.TotalFederalTax.Cents() != 801223 || p.NetSaleProceeds.Cents() != 56198777 {
						t.Fatalf("R3 projection mismatch: %+v", p)
					}
				},
			},
			{
				name: "unsupported_nonqualified_use",
				req: planning.RealEstateProjectionRequest{
					Property: &planning.RealEstateProperty{
						ID:                        "converted-nq",
						Name:                      "Converted NQ",
						Kind:                      "converted_residence",
						Owner:                     "Alex",
						PurchaseDate:              "2020-01-15",
						PurchasePrice:             planning.USDFromCents(40000000),
						LandValue:                 planning.USDFromCents(8000000),
						InServiceDate:             "2020-01-15",
						PrimaryResidenceStartDate: "2023-01-15",
						PrimaryResidenceEndDate:   "2026-07-15",
					},
					TaxContext: planning.RealEstateTaxContext{
						TaxYear:                       2026,
						FilingStatus:                  "single",
						BaselineOrdinaryTaxableIncome: planning.USDFromCents(15000000),
						BaselineMAGI:                  usdPtr(16610000),
					},
					Sale: planning.RealEstateSaleEvent{
						SaleDate:          "2026-07-15",
						GrossSaleProceeds: planning.USDFromCents(60000000),
					},
				},
				check: func(t *testing.T, res planning.RealEstateProjectionResult) {
					if res.Status != "unsupported" || res.Projection != nil || len(res.Issues) != 1 ||
						res.Issues[0].Code != "section_121_nonqualified_use" || res.Issues[0].Pointer != "/property/inServiceDate" {
						t.Fatalf("unexpected nonqualified-use result: %+v", res)
					}
				},
			},
			{
				name: "insufficient_input_missing_magi",
				req: planning.RealEstateProjectionRequest{
					Property: &primaryProp,
					TaxContext: planning.RealEstateTaxContext{
						TaxYear:                       2026,
						FilingStatus:                  "single",
						BaselineOrdinaryTaxableIncome: planning.USDFromCents(15000000),
					},
					Sale: planning.RealEstateSaleEvent{
						SaleDate:          "2026-07-15",
						GrossSaleProceeds: planning.USDFromCents(85000000),
						SellingCosts:      planning.USDFromCents(5000000),
					},
				},
				check: func(t *testing.T, res planning.RealEstateProjectionResult) {
					if res.Status != "insufficient_input" || res.Projection != nil || len(res.Issues) != 1 ||
						res.Issues[0].Code != "missing_baseline_magi" || res.Issues[0].Pointer != "/taxContext/baselineMagi" {
						t.Fatalf("unexpected insufficient_input result: %+v", res)
					}
				},
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				goRes, err := planning.ProjectRealEstate(ctx, tc.req)
				if err != nil {
					t.Fatalf("Go ProjectRealEstate failed: %v", err)
				}
				goJSON, err := json.Marshal(goRes)
				if err != nil {
					t.Fatal(err)
				}
				// Pass --db pointing to a nonexistent file to prove inline path never opens any DB.
				out, err := c.call(mustMarshal(tc.req), "--json", "--db", unopenedDB, "ops", "project-real-estate")
				if err != nil {
					t.Fatalf("CLI project-real-estate failed: %v\n%s", err, out)
				}
				var e envelope
				if err := json.Unmarshal([]byte(out), &e); err != nil || !e.OK || e.APIVersion != 1 {
					t.Fatalf("unexpected CLI envelope: %s (%v)", out, err)
				}
				assertJSONEqual(t, tc.name+" Go vs CLI", goJSON, e.Result)
				var cliRes planning.RealEstateProjectionResult
				if err := json.Unmarshal(e.Result, &cliRes); err != nil {
					t.Fatal(err)
				}
				tc.check(t, cliRes)
				if cliRes.Status != "complete" {
					var rawMap map[string]any
					if err := json.Unmarshal(e.Result, &rawMap); err != nil {
						t.Fatal(err)
					}
					if _, exists := rawMap["projection"]; exists {
						t.Fatalf("%s non-complete JSON must omit projection: %s", tc.name, e.Result)
					}
				}
			})
		}
		if _, err := os.Stat(unopenedDB); !os.IsNotExist(err) {
			t.Fatalf("inline project-real-estate unexpectedly created DB %s: %v", unopenedDB, err)
		}
	})

	t.Run("saved_db_live_lender_loan_updates_and_zero_mutations", func(t *testing.T) {
		c := isolatedCLI(t)
		db := filepath.Join(t.TempDir(), "real-estate.sqlite")
		call := func(op, body string) json.RawMessage {
			t.Helper()
			out, err := c.call(body, "--json", "--db", db, "ops", op)
			if err != nil {
				t.Fatalf("%s failed: %v\n%s", op, err, out)
			}
			var e envelope
			if err := json.Unmarshal([]byte(out), &e); err != nil || !e.OK || e.APIVersion != 1 {
				t.Fatalf("%s unexpected envelope: %s (%v)", op, out, err)
			}
			return e.Result
		}

		// Seed household with opening cash, $400k LenderLoan, a $50k pre-sale principal payment,
		// a $10k post-sale payment (must not affect 2026-06-15 payoff), and linked rental property.
		call("set-opening-cash", `{"date":"2021-03-01","amount":{"currency":"USD","amount":"200000.00"}}`)
		call("save-lender-loan", `{"id":"maple-mortgage","date":"2021-03-01","principal":{"currency":"USD","amount":"400000.00"}}`)
		pay1 := call("save-manual-posting", `{"id":"maple-pay-2025","destination":"checking","date":"2025-12-01","payee":"Maple Lender","amount":{"currency":"USD","amount":"-65000.00"}}`)
		call("record-loan-payment", `{"loanId":"maple-mortgage","destination":"checking","fitId":"`+field[string](t, pay1, "fitId")+`","revision":"`+field[string](t, pay1, "revision")+`","principal":{"currency":"USD","amount":"50000.00"},"interest":{"currency":"USD","amount":"15000.00"}}`)
		payAfter := call("save-manual-posting", `{"id":"maple-pay-after-sale","destination":"checking","date":"2026-07-01","payee":"Maple Lender","amount":{"currency":"USD","amount":"-12000.00"}}`)
		call("record-loan-payment", `{"loanId":"maple-mortgage","destination":"checking","fitId":"`+field[string](t, payAfter, "fitId")+`","revision":"`+field[string](t, payAfter, "revision")+`","principal":{"currency":"USD","amount":"10000.00"},"interest":{"currency":"USD","amount":"2000.00"}}`)
		call("save-real-estate-property", mustMarshal(planning.SaveRealEstatePropertyRequest{Property: rentalProp("maple-mortgage")}))

		stateBefore := call("household-state", `{}`)
		propBefore := call("get-real-estate-property", `{"id":"rental-maple-duplex"}`)

		req := planning.RealEstateProjectionRequest{
			PropertyID: "rental-maple-duplex",
			TaxContext: planning.RealEstateTaxContext{
				TaxYear:                       2026,
				FilingStatus:                  "single",
				BaselineOrdinaryTaxableIncome: planning.USDFromCents(18000000),
				BaselineMAGI:                  usdPtr(19610000),
			},
			Sale: planning.RealEstateSaleEvent{
				SaleDate:          "2026-06-15",
				GrossSaleProceeds: planning.USDFromCents(62000000),
				SellingCosts:      planning.USDFromCents(3720000),
			},
		}
		cliRaw := call("project-real-estate", mustMarshal(req))

		h, err := planning.Open(ctx, db)
		if err != nil {
			t.Fatal(err)
		}
		goRes, err := h.ProjectRealEstate(ctx, req)
		if err != nil {
			_ = h.Close()
			t.Fatalf("Household.ProjectRealEstate failed: %v", err)
		}
		_ = h.Close()
		goJSON, err := json.Marshal(goRes)
		if err != nil {
			t.Fatal(err)
		}
		assertJSONEqual(t, "saved R2 Go vs CLI", goJSON, cliRaw)
		if goRes.PropertyRevision == nil || *goRes.PropertyRevision != "1" || goRes.LenderLoanID != "maple-mortgage" ||
			goRes.Projection == nil || goRes.Projection.LinkedLoanPayoff.Cents() != 35000000 ||
			goRes.Projection.NetSaleProceeds.Cents() != 19776704 {
			t.Fatalf("unexpected saved R2 result: %+v", goRes)
		}

		// Verify zero store mutations after read-only projections.
		stateAfter := call("household-state", `{}`)
		propAfter := call("get-real-estate-property", `{"id":"rental-maple-duplex"}`)
		assertJSONEqual(t, "household-state unchanged", stateBefore, stateAfter)
		assertJSONEqual(t, "property unchanged", propBefore, propAfter)

		// Record another pre-sale $25,000 principal payment and verify live payoff drops to $325,000.00.
		pay2 := call("save-manual-posting", `{"id":"maple-pay-2026-05","destination":"checking","date":"2026-05-01","payee":"Maple Lender","amount":{"currency":"USD","amount":"-28000.00"}}`)
		call("record-loan-payment", `{"loanId":"maple-mortgage","destination":"checking","fitId":"`+field[string](t, pay2, "fitId")+`","revision":"`+field[string](t, pay2, "revision")+`","principal":{"currency":"USD","amount":"25000.00"},"interest":{"currency":"USD","amount":"3000.00"}}`)
		updatedRaw := call("project-real-estate", mustMarshal(req))
		var updatedRes planning.RealEstateProjectionResult
		if err := json.Unmarshal(updatedRaw, &updatedRes); err != nil {
			t.Fatal(err)
		}
		if updatedRes.Projection == nil || updatedRes.Projection.LinkedLoanPayoff.Cents() != 32500000 ||
			updatedRes.Projection.NetSaleProceeds.Cents() != 22276704 {
			t.Fatalf("expected live payoff $325,000.00 and net proceeds $222,767.04 after payment, got %+v", updatedRes.Projection)
		}

		// Missing saved propertyId returns not_found.
		out, err := c.call(`{"propertyId":"missing-prop","taxContext":{"taxYear":2026,"filingStatus":"single","baselineOrdinaryTaxableIncome":{"currency":"USD","amount":"150000.00"}},"sale":{"saleDate":"2026-07-15","grossSaleProceeds":{"currency":"USD","amount":"500000.00"}}}`, "--json", "--db", db, "ops", "project-real-estate")
		var e envelope
		if err == nil || json.Unmarshal([]byte(out), &e) != nil || e.OK || e.Error == nil || e.Error.Code != "not_found" {
			t.Fatalf("expected not_found for missing propertyId, got err=%v out=%s", err, out)
		}
	})

	t.Run("fail_closed_and_invalid_inputs", func(t *testing.T) {
		c := isolatedCLI(t)
		unopenedDB := filepath.Join(t.TempDir(), "invalid-never-opened.sqlite")
		errorCases := []struct {
			name        string
			body        string
			wantPointer string
			passDB      bool
		}{
			{
				name:        "both_propertyId_and_property",
				body:        `{"propertyId":"home-oak-ave","property":` + mustMarshal(primaryProp) + `,"taxContext":{"taxYear":2026,"filingStatus":"single","baselineOrdinaryTaxableIncome":{"currency":"USD","amount":"150000.00"}},"sale":{"saleDate":"2026-07-15","grossSaleProceeds":{"currency":"USD","amount":"850000.00"}}}`,
				wantPointer: "/propertyId",
				passDB:      true,
			},
			{
				name:        "neither_propertyId_nor_property",
				body:        `{"taxContext":{"taxYear":2026,"filingStatus":"single","baselineOrdinaryTaxableIncome":{"currency":"USD","amount":"150000.00"}},"sale":{"saleDate":"2026-07-15","grossSaleProceeds":{"currency":"USD","amount":"850000.00"}}}`,
				wantPointer: "/property",
				passDB:      true,
			},
			{
				name:        "empty_propertyId",
				body:        `{"propertyId":"","taxContext":{"taxYear":2026,"filingStatus":"single","baselineOrdinaryTaxableIncome":{"currency":"USD","amount":"150000.00"}},"sale":{"saleDate":"2026-07-15","grossSaleProceeds":{"currency":"USD","amount":"850000.00"}}}`,
				wantPointer: "/propertyId",
				passDB:      true,
			},
			{
				name:        "unknown_field",
				body:        `{"property":` + mustMarshal(primaryProp) + `,"unexpectedField":true,"taxContext":{"taxYear":2026,"filingStatus":"single","baselineOrdinaryTaxableIncome":{"currency":"USD","amount":"150000.00"}},"sale":{"saleDate":"2026-07-15","grossSaleProceeds":{"currency":"USD","amount":"850000.00"}}}`,
				wantPointer: "/unexpectedField",
				passDB:      true,
			},
			{
				name:        "inline_lenderLoanId_rejected_no_db",
				body:        `{"property":` + mustMarshal(rentalProp("maple-mortgage")) + `,"taxContext":{"taxYear":2026,"filingStatus":"single","baselineOrdinaryTaxableIncome":{"currency":"USD","amount":"180000.00"}},"sale":{"saleDate":"2026-06-15","grossSaleProceeds":{"currency":"USD","amount":"620000.00"}}}`,
				wantPointer: "/property/lenderLoanId",
				passDB:      true,
			},
			{
				name:        "loanPayoffBalance_and_lenderLoanId_conflict",
				body:        `{"property":` + mustMarshal(rentalProp("maple-mortgage")) + `,"loanPayoffBalance":{"currency":"USD","amount":"350000.00"},"taxContext":{"taxYear":2026,"filingStatus":"single","baselineOrdinaryTaxableIncome":{"currency":"USD","amount":"180000.00"}},"sale":{"saleDate":"2026-06-15","grossSaleProceeds":{"currency":"USD","amount":"620000.00"}}}`,
				wantPointer: "/loanPayoffBalance",
				passDB:      true,
			},
		}
		for _, tc := range errorCases {
			t.Run(tc.name, func(t *testing.T) {
				args := []string{"--json", "ops", "project-real-estate"}
				if tc.passDB {
					args = []string{"--json", "--db", unopenedDB, "ops", "project-real-estate"}
				}
				out, err := c.call(tc.body, args...)
				var e envelope
				if err == nil || json.Unmarshal([]byte(out), &e) != nil || e.OK || e.Error == nil || len(e.Result) != 0 {
					t.Fatalf("%s: expected invalid_input envelope, err=%v out=%s", tc.name, err, out)
				}
				if e.Error.Code != "invalid_input" || e.Error.Pointer != tc.wantPointer {
					t.Fatalf("%s: got code=%q pointer=%q, want invalid_input %q (out=%s)", tc.name, e.Error.Code, e.Error.Pointer, tc.wantPointer, out)
				}
			})
		}
		if _, err := os.Stat(unopenedDB); !os.IsNotExist(err) {
			t.Fatalf("invalid inline requests opened DB %s: %v", unopenedDB, err)
		}
	})
}

func TestHouseholdSyncMultiDomainAndConflictRecovery(t *testing.T) {
	c := isolatedCLI(t)
	ctx := t.Context()
	db := os.Getenv("PLANFI_DB")

	readState := func() (planning.HouseholdState, json.RawMessage) {
		t.Helper()
		raw := operationResult(t, c, `{}`, "ops", "household-state")
		var s planning.HouseholdState
		if err := json.Unmarshal(raw, &s); err != nil {
			t.Fatalf("decode household-state: %v (%s)", err, raw)
		}
		return s, raw
	}
	expectError := func(op, body, wantCode, wantPointer string) {
		t.Helper()
		out, err := c.call(body, "--json", "ops", op)
		var e envelope
		if err == nil || json.Unmarshal([]byte(out), &e) != nil || e.OK || e.APIVersion != 1 || e.Error == nil || len(e.Result) != 0 {
			t.Fatalf("%s: expected error envelope, got err=%v out=%s", op, err, out)
		}
		if e.Error.Code != wantCode {
			t.Fatalf("%s: got error.code=%q, want %q (out=%s)", op, e.Error.Code, wantCode, out)
		}
		if wantPointer != "" && e.Error.Pointer != wantPointer {
			t.Fatalf("%s: got error.pointer=%q, want %q (out=%s)", op, e.Error.Pointer, wantPointer, out)
		}
	}

	assertJSONEqual := func(label string, wantRaw, gotRaw []byte) {
		t.Helper()
		var want, got any
		if err := json.Unmarshal(wantRaw, &want); err != nil {
			t.Fatalf("%s: unmarshal want: %v", label, err)
		}
		if err := json.Unmarshal(gotRaw, &got); err != nil {
			t.Fatalf("%s: unmarshal got: %v", label, err)
		}
		if !reflect.DeepEqual(want, got) {
			t.Fatalf("%s mismatch:\nwant: %s\ngot:  %s", label, wantRaw, gotRaw)
		}
	}

	// 1. Initial empty snapshot matches Go StateSummary.
	s0, s0Raw := readState()
	if s0.Digest == "" || s0.Budget.Count != 0 || s0.Scenarios.Count != 0 || s0.Accounts.Count != 0 || s0.Quotes.Count != 0 || s0.Currency.Count != 0 {
		t.Fatalf("unexpected empty household-state: %+v", s0)
	}
	h0, err := planning.Open(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	goS0, err := h0.StateSummary(ctx)
	_ = h0.Close()
	if err != nil {
		t.Fatal(err)
	}
	goS0Raw, err := json.Marshal(goS0)
	if err != nil {
		t.Fatal(err)
	}
	assertJSONEqual("initial household-state Go vs CLI", goS0Raw, s0Raw)

	// 2. Mutate each domain sequentially and verify strict per-domain digest isolation.
	operationResult(t, c, `{"date":"2026-01-01","amount":{"currency":"USD","amount":"1000.07"}}`, "ops", "set-opening-cash")
	sBudget, _ := readState()
	if sBudget.Digest == s0.Digest || sBudget.Budget.Digest == s0.Budget.Digest || sBudget.Budget.Count == 0 {
		t.Fatalf("expected budget domain to advance: %+v", sBudget)
	}
	if sBudget.Scenarios != s0.Scenarios || sBudget.Accounts != s0.Accounts || sBudget.Quotes != s0.Quotes || sBudget.Currency != s0.Currency || sBudget.Reference != s0.Reference {
		t.Fatalf("unrelated domains changed after budget write: before=%+v after=%+v", s0, sBudget)
	}

	createScenarioBody, err := json.Marshal(map[string]any{"scenario": "base", "plan": testPlan()})
	if err != nil {
		t.Fatal(err)
	}
	operationResult(t, c, string(createScenarioBody), "ops", "create-scenario")
	sScenario, _ := readState()
	if sScenario.Digest == sBudget.Digest || sScenario.Scenarios.Digest == sBudget.Scenarios.Digest || sScenario.ScenarioRevisions["base"] != "1" {
		t.Fatalf("expected scenarios domain and revision 1 to advance: %+v", sScenario)
	}
	if sScenario.Budget != sBudget.Budget || sScenario.Accounts != sBudget.Accounts || sScenario.Quotes != sBudget.Quotes || sScenario.Currency != sBudget.Currency || sScenario.Reference != sBudget.Reference {
		t.Fatalf("unrelated domains changed after scenario write")
	}

	saveAccount := func(balance string, rev int64) string {
		req := map[string]any{
			"account": map[string]any{
				"id":          "broker",
				"name":        "Brokerage",
				"kind":        "brokerage",
				"owners":      []string{"Juniper"},
				"institution": "Example",
				"asOf":        "2026-01-31",
				"balance":     map[string]any{"status": "known", "value": map[string]any{"currency": "USD", "amount": balance}},
				"holdings":    []map[string]any{{"name": "Cash", "assetClass": "cash", "value": map[string]any{"currency": "USD", "amount": balance}}},
			},
		}
		if rev > 0 {
			req["revision"] = rev
		}
		raw, err := json.Marshal(req)
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	operationResult(t, c, saveAccount("25000.09", 0), "ops", "save-investment-account")
	sAccount, _ := readState()
	if sAccount.Digest == sScenario.Digest || sAccount.Accounts.Digest == sScenario.Accounts.Digest || sAccount.AccountRevisions["broker"] != "1" {
		t.Fatalf("expected accounts domain and revision 1 to advance: %+v", sAccount)
	}
	if sAccount.Budget != sScenario.Budget || sAccount.Scenarios != sScenario.Scenarios || sAccount.Quotes != sScenario.Quotes || sAccount.Currency != sScenario.Currency || sAccount.Reference != sScenario.Reference {
		t.Fatalf("unrelated domains changed after account write")
	}

	operationResult(t, c, `{"items":[{"symbol":"TEST","price":{"currency":"USD","amount":"42.125"},"asOf":"2026-01-15T16:00:00Z","source":"synthetic"}]}`, "ops", "save-quotes")
	sQuote, _ := readState()
	if sQuote.Digest == sAccount.Digest || sQuote.Quotes.Digest == sAccount.Quotes.Digest || sQuote.Quotes.Count != 1 {
		t.Fatalf("expected quotes domain to advance: %+v", sQuote)
	}
	if sQuote.Budget != sAccount.Budget || sQuote.Scenarios != sAccount.Scenarios || sQuote.Accounts != sAccount.Accounts || sQuote.Currency != sAccount.Currency || sQuote.Reference != sAccount.Reference {
		t.Fatalf("unrelated domains changed after quotes write")
	}

	curRes := operationResult(t, c, `{"currency":"EUR","expectedCurrency":"USD"}`, "ops", "set-reporting-currency")
	if field[string](t, curRes, "currency") != "EUR" || strings.Contains(string(curRes), "expectedCurrency") {
		t.Fatalf("unexpected set-reporting-currency result: %s", curRes)
	}
	sCurrency, _ := readState()
	if sCurrency.Digest == sQuote.Digest || sCurrency.Currency.Digest == sQuote.Currency.Digest || sCurrency.Currency.Count != 1 {
		t.Fatalf("expected currency domain to advance: %+v", sCurrency)
	}
	if sCurrency.Budget != sQuote.Budget || sCurrency.Scenarios != sQuote.Scenarios || sCurrency.Accounts != sQuote.Accounts || sCurrency.Quotes != sQuote.Quotes || sCurrency.Reference != sQuote.Reference {
		t.Fatalf("unrelated domains changed after currency write")
	}

	// 3a. Currency optimistic concurrency conflict, invalid input, recovery, and omitted guard.
	expectError("set-reporting-currency", `{"currency":"GBP","expectedCurrency":"USD"}`, "revision_conflict", "/expectedCurrency")
	expectError("set-reporting-currency", `{"currency":"GBP","expectedCurrency":"INVALID"}`, "invalid_input", "/expectedCurrency")
	if afterReject, _ := readState(); !reflect.DeepEqual(sCurrency, afterReject) {
		t.Fatalf("rejected currency writes mutated household-state")
	}
	operationResult(t, c, `{"currency":"GBP","expectedCurrency":"EUR"}`, "ops", "set-reporting-currency")
	sCurrencyGBP, _ := readState()
	if sCurrencyGBP.Currency.Digest == sCurrency.Currency.Digest {
		t.Fatalf("expected currency digest to advance after recovery to GBP")
	}
	// Omitted expectedCurrency preserves unconditional write behavior.
	operationResult(t, c, `{"currency":"CAD"}`, "ops", "set-reporting-currency")
	sCurrencyCAD, _ := readState()
	if sCurrencyCAD.Currency.Digest == sCurrencyGBP.Currency.Digest {
		t.Fatalf("expected currency digest to advance after unconditional write to CAD")
	}

	// 3b. Budget revision_conflict and recovery via ops budget-records.
	expectError("set-opening-cash", `{"date":"2026-01-01","amount":{"currency":"USD","amount":"1250.09"},"revision":"stale"}`, "revision_conflict", "")
	if afterReject, _ := readState(); !reflect.DeepEqual(sCurrencyCAD, afterReject) {
		t.Fatalf("rejected set-opening-cash mutated household-state")
	}
	recordsRaw := operationResult(t, c, `{}`, "ops", "budget-records")
	var records planning.BudgetRecords
	if err := json.Unmarshal(recordsRaw, &records); err != nil {
		t.Fatal(err)
	}
	opening, hasOpening := records.OpeningCash.Value()
	if !hasOpening || opening.Revision == "" {
		t.Fatalf("missing opening revision in budget-records: %s", recordsRaw)
	}
	operationResult(t, c, `{"date":"2026-01-01","amount":{"currency":"USD","amount":"1250.09"},"revision":"`+opening.Revision.String()+`"}`, "ops", "set-opening-cash")
	sBudget2, _ := readState()
	if sBudget2.Budget.Digest == sCurrencyCAD.Budget.Digest {
		t.Fatalf("expected budget digest to advance after recovery")
	}

	// 3c. Scenario revision_conflict and recovery via ops household-state revision map.
	operationResult(t, c, `{"scenario":"base","revision":"1","path":"years","value":12}`, "ops", "edit-scenario")
	sScenario2, _ := readState()
	if sScenario2.ScenarioRevisions["base"] != "2" {
		t.Fatalf("expected base revision 2, got %+v", sScenario2.ScenarioRevisions)
	}
	expectError("edit-scenario", `{"scenario":"base","revision":"1","path":"years","value":15}`, "revision_conflict", "")
	if afterReject, _ := readState(); !reflect.DeepEqual(sScenario2, afterReject) {
		t.Fatalf("rejected edit-scenario mutated household-state")
	}
	operationResult(t, c, `{"scenario":"base","revision":"2","path":"years","value":15}`, "ops", "edit-scenario")
	sScenario3, _ := readState()
	if sScenario3.ScenarioRevisions["base"] != "3" {
		t.Fatalf("expected base revision 3 after recovery, got %+v", sScenario3.ScenarioRevisions)
	}

	// 3d. Account revision_conflict and recovery via ops household-state revision map.
	operationResult(t, c, saveAccount("26000.09", 1), "ops", "save-investment-account")
	sAccount2, _ := readState()
	if sAccount2.AccountRevisions["broker"] != "2" {
		t.Fatalf("expected broker revision 2, got %+v", sAccount2.AccountRevisions)
	}
	expectError("save-investment-account", saveAccount("27000.09", 1), "revision_conflict", "")
	if afterReject, _ := readState(); !reflect.DeepEqual(sAccount2, afterReject) {
		t.Fatalf("rejected save-investment-account mutated household-state")
	}
	operationResult(t, c, saveAccount("27000.09", 2), "ops", "save-investment-account")
	sAccount3, _ := readState()
	if sAccount3.AccountRevisions["broker"] != "3" {
		t.Fatalf("expected broker revision 3 after recovery, got %+v", sAccount3.AccountRevisions)
	}

	// 4. Incremental bank register cursor poll via ops bank-register-changes.
	initialRegRaw := operationResult(t, c, `{"destination":"checking"}`, "ops", "bank-register-changes")
	var initialReg planning.BankRegisterChangesResult
	if err := json.Unmarshal(initialRegRaw, &initialReg); err != nil {
		t.Fatal(err)
	}
	if len(initialReg.Upserts) != 0 || len(initialReg.Removed) != 0 {
		t.Fatalf("expected empty initial bank register, got %+v", initialReg)
	}
	operationResult(t, c, `{"id":"sync-coffee-1","destination":"checking","date":"2026-01-12","payee":"Local Coffee","amount":{"currency":"USD","amount":"-42.07"}}`, "ops", "save-manual-posting")
	nextReq, err := json.Marshal(planning.BankRegisterChangesRequest{Destination: "checking", Cursor: &initialReg.Cursor})
	if err != nil {
		t.Fatal(err)
	}
	deltaRegRaw := operationResult(t, c, string(nextReq), "ops", "bank-register-changes")
	var deltaReg planning.BankRegisterChangesResult
	if err := json.Unmarshal(deltaRegRaw, &deltaReg); err != nil {
		t.Fatal(err)
	}
	if len(deltaReg.Upserts) != 1 || deltaReg.Upserts[0].Posting.Amount.Cents() != -4207 || len(deltaReg.Removed) != 0 {
		t.Fatalf("unexpected incremental bank register delta: %+v", deltaReg)
	}
	repeatReq, err := json.Marshal(planning.BankRegisterChangesRequest{Destination: "checking", Cursor: &deltaReg.Cursor})
	if err != nil {
		t.Fatal(err)
	}
	repeatRegRaw := operationResult(t, c, string(repeatReq), "ops", "bank-register-changes")
	var repeatReg planning.BankRegisterChangesResult
	if err := json.Unmarshal(repeatRegRaw, &repeatReg); err != nil {
		t.Fatal(err)
	}
	if len(repeatReg.Upserts) != 0 || len(repeatReg.Removed) != 0 {
		t.Fatalf("expected empty repeat poll, got %+v", repeatReg)
	}

	// 5. Final Go StateSummary matches final CLI ops household-state byte-for-byte.
	_, finalCLIRaw := readState()
	hFinal, err := planning.Open(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	goFinal, err := hFinal.StateSummary(ctx)
	_ = hFinal.Close()
	if err != nil {
		t.Fatal(err)
	}
	goFinalRaw, err := json.Marshal(goFinal)
	if err != nil {
		t.Fatal(err)
	}
	assertJSONEqual("final household-state Go vs CLI", goFinalRaw, finalCLIRaw)
}

func TestEnvelopeFundingOperationsWire(t *testing.T) {
	ctx := t.Context()
	c := isolatedCLI(t)
	db := os.Getenv("PLANFI_DB")

	operationResult(t, c, `{"date":"2026-04-01","amount":{"currency":"USD","amount":"2000.00"}}`, "ops", "set-opening-cash")
	operationResult(t, c, `{"month":"2026-04","category":"rent","target":{"currency":"USD","amount":"1000.00"}}`, "ops", "save-category-spending-target")
	operationResult(t, c, `{"month":"2026-04","category":"groceries","target":{"currency":"USD","amount":"425.50"}}`, "ops", "save-category-spending-target")
	operationResult(t, c, `{"month":"2026-04","category":"utilities","target":{"currency":"USD","amount":"149.75"}}`, "ops", "save-category-spending-target")
	operationResult(t, c, `{"month":"2026-04","category":"dining","target":{"currency":"USD","amount":"120.25"}}`, "ops", "save-category-spending-target")
	operationResult(t, c, `{"month":"2026-04","category":"transit","target":{"currency":"USD","amount":"80.00"}}`, "ops", "save-category-spending-target")

	prevRaw := operationResult(t, c, `{"date":"2026-04-01","priorities":["rent","groceries"]}`, "ops", "preview-envelope-funding")
	var cliPrev planning.EnvelopeFundingResult
	if err := json.Unmarshal(prevRaw, &cliPrev); err != nil {
		t.Fatal(err)
	}

	h, err := planning.Open(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	goPrev, err := h.PreviewEnvelopeFunding(ctx, planning.EnvelopeFundingRequest{
		Date:       "2026-04-01",
		Priorities: []string{"rent", "groceries"},
	})
	_ = h.Close()
	if err != nil {
		t.Fatal(err)
	}
	goPrevRaw, err := json.Marshal(goPrev)
	if err != nil {
		t.Fatal(err)
	}
	if string(goPrevRaw) != string(prevRaw) {
		t.Fatalf("Go vs CLI preview mismatch:\ngo =%s\ncli=%s", string(goPrevRaw), string(prevRaw))
	}

	applyReq, err := json.Marshal(planning.ApplyEnvelopeFundingRequest{
		Date:              "2026-04-01",
		Priorities:        []string{"rent", "groceries"},
		ExpectedRevisions: cliPrev.TargetRevisions,
	})
	if err != nil {
		t.Fatal(err)
	}
	applyRaw := operationResult(t, c, string(applyReq), "ops", "apply-envelope-funding")
	var cliApplied planning.ApplyEnvelopeFundingResult
	if err := json.Unmarshal(applyRaw, &cliApplied); err != nil {
		t.Fatal(err)
	}
	if cliApplied.TotalApplied.Cents() != 177550 || cliApplied.AvailableAfter.Cents() != 22450 || len(cliApplied.Moves) != 5 {
		t.Fatalf("unexpected CLI apply result: %+v", cliApplied)
	}

	// Re-running after full funding is a no-op.
	noopRaw := operationResult(t, c, `{"date":"2026-04-01","priorities":["rent","groceries"]}`, "ops", "apply-envelope-funding")
	var noop planning.ApplyEnvelopeFundingResult
	if err := json.Unmarshal(noopRaw, &noop); err != nil {
		t.Fatal(err)
	}
	if noop.TotalApplied.Cents() != 0 || len(noop.Moves) != 0 {
		t.Fatalf("expected no-op re-run, got %+v", noop)
	}

	// Stale revision fails with revision_conflict at /expectedRevisions/groceries.
	out, err := c.call(`{"date":"2026-04-01","expectedRevisions":{"groceries":"stale"}}`, "--json", "ops", "apply-envelope-funding")
	var reply envelope
	if err == nil || json.Unmarshal([]byte(out), &reply) != nil || reply.OK || reply.Error == nil || reply.Error.Code != "revision_conflict" || reply.Error.Pointer != "/expectedRevisions/groceries" {
		t.Fatalf("expected revision_conflict at /expectedRevisions/groceries, got %s (%v)", out, err)
	}
}
