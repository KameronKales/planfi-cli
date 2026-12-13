package cli_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/KameronKales/planfi-cli/cli"
	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/planning"
	"github.com/KameronKales/planfi-cli/quotes"
)

type reply struct {
	Result json.RawMessage
	Error  *struct{ Code, Message, Path, Pointer string }
}

func command(t *testing.T, cfg cli.Config, db, body string, args ...string) (reply, error) {
	t.Helper()
	var out bytes.Buffer
	rargs := []string{"--json"}
	if db != "" {
		rargs = append(rargs, "--db", db)
	}
	err := cfg.Run(t.Context(), append(rargs, args...), strings.NewReader(body), &out)
	var r reply
	if e := json.Unmarshal(out.Bytes(), &r); e != nil {
		t.Fatalf("reading %v: %q: %v", args, out.String(), e)
	}
	return r, err
}
func mustCommand(t *testing.T, cfg cli.Config, db, body string, args ...string) json.RawMessage {
	t.Helper()
	r, err := command(t, cfg, db, body, args...)
	if err != nil {
		t.Fatalf("%v: %v", args, err)
	}
	return r.Result
}
func TestPublicBudgetReadAndEdit(t *testing.T) {
	requireSQLite(t)
	db := filepath.Join(t.TempDir(), "household.sqlite")
	ctx := t.Context()
	h, err := planning.Open(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	cfg := cli.Config{}
	empty, err := h.BudgetRecords(ctx)
	_, known := empty.OpeningCash.Value()
	if err != nil || known || len(empty.Entries) != 0 {
		t.Fatal(empty, err)
	}
	rev, err := h.SetOpeningCash(ctx, "2024-02-01", planning.USDFromCents(0), "")
	if err != nil {
		t.Fatal(err)
	}
	entry := planning.Entry{ID: "pay", Name: "Salary", Kind: planning.Income, Frequency: planning.Semimonthly, StartDate: "2024-02-01", PayDays: []int{1, 15}, PreviousWeekday: true, Amount: planning.USDFromCents(10002)}
	entryRev, err := h.SaveEntry(ctx, entry, "")
	if err != nil {
		t.Fatal(err)
	}
	view := mustCommand(t, cfg, db, "{}", "ops", "budget-records")
	var records planning.BudgetRecords
	if err := json.Unmarshal(view, &records); err != nil {
		t.Fatal(err)
	}
	opening, known := records.OpeningCash.Value()
	if !known || opening.Amount.Cents() != 0 || opening.Revision != rev || len(records.Entries) != 1 || records.Entries[0].Revision != entryRev || len(records.Entries[0].Entry.PayDays) != 2 || !records.Entries[0].Entry.PreviousWeekday {
		t.Fatal(string(view))
	}
	edit := records.Entries[0]
	edit.Entry.Amount = planning.USDFromCents(15002)
	payload, err := json.Marshal(edit)
	if err != nil {
		t.Fatal(err)
	}
	mustCommand(t, cfg, db, string(payload), "ops", "save-entry")
	conflict, err := command(t, cfg, db, string(payload), "ops", "save-entry")
	if !errors.Is(err, planning.ErrRevisionConflict) || conflict.Error.Code != "revision_conflict" {
		t.Fatal(conflict, err)
	}
	current, err := h.BudgetRecords(ctx)
	if err != nil || current.Entries[0].Revision == entryRev || current.Entries[0].Entry.Amount.Cents() != 15002 {
		t.Fatal(current, err)
	}
	updated := current.Entries[0]
	updated.Entry.Name = "New label"
	if _, err := h.SaveEntry(ctx, updated.Entry, updated.Revision); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct{ op, body, code string }{
		{"set-opening-cash", `{"date":"2024-02-01","amount":{"currency":"USD","amount":"10.007"}}`, "invalid_input"},
		{"saved-forecast", `{"scenario":"unknown","months":1}`, "not_found"},
		{"budget-month", `{"month":"2024-30"}`, "invalid_input"},
	} {
		r, err := command(t, cfg, db, test.body, "ops", test.op)
		if err == nil || r.Error.Code != test.code {
			t.Fatalf("%s: %+v %v", test.op, r, err)
		}
	}
}

type syntheticFeed struct {
	symbol string
	price  float64
	stamp  time.Time
	calls  int
}

func (f *syntheticFeed) Quotes(ctx context.Context, symbols []string) ([]quotes.Quote, error) {
	f.calls++
	return []quotes.Quote{{Symbol: f.symbol, Price: f.price, Source: "local-fixture", AsOf: f.stamp}}, ctx.Err()
}

func TestExternalQuoteResolverAndPortableForecastReceipt(t *testing.T) {
	requireSQLite(t)
	dir := t.TempDir()
	db := filepath.Join(dir, "household.sqlite")
	ctx := t.Context()
	feed := &syntheticFeed{"EXAMPLE", 100, time.Date(2024, 2, 1, 15, 0, 0, 0, time.UTC), 0}
	cfg := cli.Config{QuoteResolver: func(name, location string) (quotes.Provider, error) {
		if name == "alternate" {
			return feed, nil
		}
		return nil, nil
	}}
	builtin := filepath.Join(dir, "other.json")
	if err := os.WriteFile(builtin, []byte(`{"currency":"USD","quotes":[{"symbol":"OTHER","price":10,"asOf":"2024-01-01T12:00:00Z","source":"fixture"}]}`), 0600); err != nil {
		t.Fatal(err)
	}
	mustCommand(t, cfg, db, "", "data", "quotes", "-file", builtin)
	mustCommand(t, cfg, db, "", "data", "quotes", "-provider", "alternate", "-symbols", "EXAMPLE")
	plan, err := os.ReadFile("../examples/plan.json")
	if err != nil {
		t.Fatal(err)
	}
	var input planning.Plan
	if err := json.Unmarshal(plan, &input); err != nil {
		t.Fatal(err)
	}
	input.Stocks.IndividualHoldings = []planning.Holding{{Ticker: "EXAMPLE", Shares: 10}}
	doc, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	mustCommand(t, cfg, db, string(doc), "data", "migrate", "-")
	series := filepath.Join(dir, "series.json")
	if err := os.WriteFile(series, []byte(`{"monthlyReturns":[0.01,0.02,-0.01],"yearlyDates":["2024-01"]}`), 0600); err != nil {
		t.Fatal(err)
	}
	mustCommand(t, cfg, db, "", "data", "history", "-file", series)
	mustCommand(t, cfg, db, "", "data", "rentals", "-file", "../examples/rentals.json")
	q := `{"scenario":"default","months":12}`
	raw := mustCommand(t, cfg, db, q, "ops", "saved-forecast-receipt")
	var receipt planning.ForecastReceipt
	if err := json.Unmarshal(raw, &receipt); err != nil {
		t.Fatal(err)
	}
	mark := receipt.Quotes["EXAMPLE"]
	if receipt.ReceiptVersion != 6 || receipt.Rows[0].NetWorth.String() != "31000.00" || len(receipt.Quotes) != 1 || mark.PriceUSD != 100 || mark.AsOf == nil || mark.Source != "local-fixture" || receipt.HistorySource != "file" || len(receipt.RentalMarkets) != 1 || receipt.EngineVersion == "" || receipt.ScenarioRevision != "1" {
		t.Fatal(mark, receipt.Rows[0], receipt.EngineVersion, receipt.ReceiptVersion, receipt.ScenarioRevision)
	}
	if !strings.Contains(string(receipt.History), "0.02") {
		t.Fatalf("custom return series missing: %s", receipt.History)
	}
	mustCommand(t, cfg, db, "", "data", "history", "-reset")
	mustCommand(t, cfg, db, "", "data", "rentals", "-reset")
	feed.price = 120
	feed.stamp = feed.stamp.Add(24 * time.Hour)
	mustCommand(t, cfg, db, "", "data", "quotes", "-provider", "alternate", "-symbols", "EXAMPLE")
	h, err := planning.Open(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	current, err := h.Forecast(ctx, "default", 12)
	if closeErr := h.Close(); closeErr != nil {
		t.Fatal(closeErr)
	}
	if err != nil || current[0].NetWorth.String() != "31200.00" {
		t.Fatal(current, err)
	}
	// An unusable database target also proves replay performs no household reads.
	t.Setenv("PLANFI_DB", "unknown-store://offline")
	replayed := mustCommand(t, cfg, "", string(raw), "ops", "replay-forecast")
	var rows []planning.MonthBalance
	if err := json.Unmarshal(replayed, &rows); err != nil || !rows[0].Equal(receipt.Rows[0]) || feed.calls != 2 {
		t.Fatal(err, rows, feed.calls)
	}
	for _, test := range []struct {
		name string
		edit func(map[string]any)
	}{
		{"missing zero debt", func(row map[string]any) { delete(row, "debtBalance") }},
		{"missing working care", func(row map[string]any) { delete(row, "workingCareSpending") }},
		{"missing zero required retirement spending", func(row map[string]any) { delete(row["retirementSpending"].(map[string]any), "required") }},
		{"null purchase loans", func(row map[string]any) { row["purchaseLoans"] = nil }},
		{"unknown row key", func(row map[string]any) { row["unrecognized"] = 0 }},
	} {
		t.Run(test.name, func(t *testing.T) {
			var receipt map[string]any
			if err := json.Unmarshal(raw, &receipt); err != nil {
				t.Fatal(err)
			}
			test.edit(receipt["rows"].([]any)[0].(map[string]any))
			b, err := json.Marshal(receipt)
			if err != nil {
				t.Fatal(err)
			}
			r, err := command(t, cfg, "", string(b), "ops", "replay-forecast")
			if !errors.Is(err, planning.ErrInvalidInput) || r.Error.Code != "invalid_input" {
				t.Fatal(err, r)
			}
		})
	}
	// Digest mismatches, including evidence that cannot change balances, fail replay.
	for _, change := range []func(*planning.ForecastReceipt){
		func(r *planning.ForecastReceipt) { r.Scenario = "different-label" },
		func(r *planning.ForecastReceipt) { r.ScenarioRevision = "2" },
		func(r *planning.ForecastReceipt) { r.CalculatedAt = r.CalculatedAt.Add(time.Hour) },
		func(r *planning.ForecastReceipt) { r.HistorySource = "different feed" },
		func(r *planning.ForecastReceipt) { r.IntegrityDigest = "sha256:changed" },
		func(r *planning.ForecastReceipt) {
			r.Quotes = map[string]planning.ForecastQuote{"EXAMPLE": {PriceUSD: 100, Source: "different source"}}
		},
	} {
		changed := receipt
		change(&changed)
		if _, err := planning.ReplayForecast(ctx, changed); !errors.Is(err, planning.ErrInvalidInput) || !strings.Contains(err.Error(), "digest") {
			t.Fatal(err)
		}
	}
	altered := receipt
	badDate := "not-a-date"
	altered.Quotes = map[string]planning.ForecastQuote{"EXAMPLE": {PriceUSD: 100, Source: "local-fixture", AsOf: &badDate}}
	if _, err := planning.ReplayForecast(ctx, altered); !errors.Is(err, planning.ErrInvalidInput) || !strings.Contains(err.Error(), "timestamp") {
		t.Fatal(err)
	}
	// Reordering nested object keys and reformatting decimals are harmless.
	refreshed := receipt
	refreshed.History = json.RawMessage(`{ "yearlyDates": ["2024-01"], "monthlyReturns": [1e-2, 0.0200,-0.01] }`)
	if _, err := planning.ReplayForecast(ctx, refreshed); err != nil {
		t.Fatal(err)
	}
	receipt.Rows[0].Cash = planning.USDFromCents(1)
	if _, err := planning.ReplayForecast(ctx, receipt); !errors.Is(err, planning.ErrInvalidInput) {
		t.Fatal(err)
	}
	receipt.EngineVersion = "other"
	bad, err := json.Marshal(receipt)
	if err != nil {
		t.Fatal(err)
	}
	// Earlier versions may lack fields that are required in today's rows.
	var older map[string]any
	if err := json.Unmarshal(bad, &older); err != nil {
		t.Fatal(err)
	}
	older["receiptVersion"] = 3
	older["engineVersion"] = "0.1.0-rc.19"
	delete(older["rows"].([]any)[0].(map[string]any), "workingCareSpending")
	bad, err = json.Marshal(older)
	if err != nil {
		t.Fatal(err)
	}
	r, err := command(t, cfg, "", string(bad), "ops", "replay-forecast")
	if !errors.Is(err, planning.ErrIncompatibleReceipt) || r.Error.Code != "incompatible_version" {
		t.Fatal(err, r)
	}

}

// Count the views to catch a provenance lookup taken after the forecast snapshot.
type countingStore struct {
	household.Store
	views int
}

func (s *countingStore) View(ctx context.Context, fn func(household.Reader) error) error {
	s.views++
	return s.Store.View(ctx, fn)
}

func TestForecastReceiptUsesOneHouseholdSnapshot(t *testing.T) {
	s := &countingStore{Store: memory.New()}
	h, err := planning.WithStore(s)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	input, err := os.ReadFile("../examples/plan.json")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.CreateScenarioDocument(t.Context(), "base", input); err != nil {
		t.Fatal(err)
	}
	receipt, err := h.ForecastWithReceipt(t.Context(), "base", 4)
	if err != nil || s.views != 1 {
		t.Fatalf("snapshot views=%d err=%v", s.views, err)
	}
	_, err = planning.ReplayForecast(t.Context(), receipt)
	if err != nil || s.views != 1 {
		t.Fatalf("replay views=%d err=%v", s.views, err)
	}
}

func TestBudgetCashActions(t *testing.T) {
	requireSQLite(t)
	cfg := cli.Config{}
	db := filepath.Join(t.TempDir(), "trial.sqlite")
	example := mustCommand(t, cfg, db, "", "ops", "example")
	var q struct{ Plan planning.Plan }
	if err := json.Unmarshal(example, &q); err != nil {
		t.Fatal(err)
	}
	body, err := json.Marshal(map[string]any{"scenario": "sample", "plan": q.Plan})
	if err != nil {
		t.Fatal(err)
	}
	mustCommand(t, cfg, db, string(body), "ops", "create-scenario")
	revision := planning.Revision("1")
	selectCash := func(action, month string) planning.BudgetCashSelection {
		t.Helper()
		req := planning.BudgetCashRequest{Scenario: "sample", Action: planning.BudgetCashAction(action), Month: month}
		if action != "status" {
			req.Revision = revision
		}
		payload, err := json.Marshal(req)
		if err != nil {
			t.Fatal(err)
		}
		var sel planning.BudgetCashSelection
		if err := json.Unmarshal(mustCommand(t, cfg, db, string(payload), "ops", "use-budget-cash"), &sel); err != nil {
			t.Fatal(err)
		}
		revision = sel.Revision
		return sel
	}
	check := func(sel planning.BudgetCashSelection, linked bool, cents int64) {
		t.Helper()
		v, known := sel.Observation.Value()
		if !known || sel.Linked != linked || v.Amount.Cents() != cents || v.AsOf != "2024-01-31" {
			t.Fatal(sel)
		}
	}
	if _, known := selectCash("status", "").Observation.Value(); known {
		t.Fatal("absent cash reported as known")
	}
	h, err := planning.Open(t.Context(), db)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	rev, err := h.SetOpeningCash(t.Context(), "2024-01-01", planning.USDFromCents(0), "")
	if err != nil {
		t.Fatal(err)
	}
	check(selectCash("link", "2024-01"), true, 0)
	native, err := command(t, cfg, db, "", "invest", "use-budget-cash", "-plan", "sample", "-unlink", "-revision", "1")
	if !errors.Is(err, planning.ErrRevisionConflict) {
		t.Fatal("native conditional unlink", native, err)
	}
	if revision != "2" {
		t.Fatal("unexpected linked revision", revision)
	}
	for _, action := range []planning.BudgetCashAction{planning.UnlinkBudgetCash, planning.CopyBudgetCash, planning.LinkBudgetCash} {
		req := planning.BudgetCashRequest{Scenario: "sample", Action: action, Revision: "1"}
		if action != planning.UnlinkBudgetCash {
			req.Month = "opening"
		}
		if _, err := h.UseBudgetCash(t.Context(), req); !errors.Is(err, planning.ErrRevisionConflict) {
			t.Fatal(action, err)
		}
	}
	rev, err = h.SetOpeningCash(t.Context(), "2024-01-01", planning.USDFromCents(127543), rev)
	if err != nil {
		t.Fatal(err)
	}
	check(selectCash("status", ""), true, 127543)
	for _, bad := range []string{
		`{"scenario":"sample","action":"bad"}`, `{"scenario":"sample","action":"unlink","month":"opening","revision":2}`,
		`{"scenario":"sample","action":"copy","month":"2024-13","revision":2}`, `{"scenario":"sample","action":"link","month":null}`,
	} {
		r, err := command(t, cfg, db, bad, "ops", "use-budget-cash")
		if err == nil || r.Error == nil || r.Error.Code != "invalid_input" {
			t.Fatal(bad, r, err)
		}
	}
	check(selectCash("status", ""), true, 127543)
	r, err := command(t, cfg, db, `{"scenario":"missing","action":"link","month":"opening","revision":1}`, "ops", "use-budget-cash")
	if err == nil || r.Error == nil || r.Error.Code != "not_found" {
		t.Fatal(r, err)
	}
	unlinked := selectCash("unlink", "")
	if _, known := unlinked.Observation.Value(); unlinked.Linked || known {
		t.Fatal(unlinked)
	}
	rows, err := h.Forecast(t.Context(), "sample", 1)
	if err != nil || rows[0].Cash != q.Plan.Cash.InitialValue {
		t.Fatal(rows, err)
	}
	check(selectCash("copy", "2024-01"), false, 127543)
	if _, err = h.SetOpeningCash(t.Context(), "2024-01-01", planning.USDFromCents(200000), rev); err != nil {
		t.Fatal(err)
	}
	check(selectCash("status", ""), false, 127543)
	rows, err = h.Forecast(t.Context(), "sample", 1)
	if err != nil || rows[0].Cash.Cents() != 127543 {
		t.Fatal(rows, err)
	}
}

func TestPartialCalendarMonthsAndReconciliation(t *testing.T) {
	requireSQLite(t)
	ctx := t.Context()
	cfg := cli.Config{}
	db := filepath.Join(t.TempDir(), "partial.sqlite")
	h, err := planning.Open(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	if _, err = h.SetOpeningCash(ctx, "2024-01-15", planning.USDFromCents(100000), ""); err != nil {
		t.Fatal(err)
	}
	for _, e := range []struct {
		id, date string
		cents    int64
	}{{"early", "2024-01-05", 40000}, {"late", "2024-01-20", 7500}, {"future", "2034-01-20", 25000}} {
		_, err := h.SaveEntry(ctx, planning.Entry{ID: e.id, Name: e.id, Kind: planning.Expense, Frequency: planning.Once, Amount: planning.USDFromCents(e.cents), StartDate: e.date}, "")
		if err != nil {
			t.Fatal(err)
		}
	}
	read := func(month string) planning.BudgetMonth {
		t.Helper()
		b, err := h.MonthlyBudget(ctx, month)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	jan := read("2024-01")
	_, openingKnown := jan.Opening.Value()
	close, closeKnown := jan.Closing.Value()
	if openingKnown || !closeKnown || close.Cents() != 92500 || jan.ClosingSource != "projected" || jan.Reconciliation != nil || jan.Expenses.Cents() != 47500 || jan.NetChange.Cents() != -47500 || jan.Coverage == nil || jan.Coverage.From != "2024-01-15" || jan.Coverage.Through != "2024-01-31" || jan.Coverage.Opening.Cents() != 100000 || jan.Coverage.Expenses.Cents() != 7500 || jan.Coverage.NetChange.Cents() != -7500 {
		t.Fatalf("opening month: %+v", jan)
	}
	mustCommand(t, cfg, db, `{"month":"2024-01","actual_cash_cents":70000}`, "budget", "confirm-month-end", "-")
	confirmed := read("2024-01")
	close, _ = confirmed.Closing.Value()
	r := confirmed.Reconciliation
	if close.Cents() != 70000 || confirmed.ClosingSource != "reconciled" || r == nil || r.Variance.Cents() != -22500 || r.Actual.Cents() != 70000 || r.OriginalProjection.Cents() != 92500 {
		t.Fatalf("confirmed: %+v", confirmed)
	}
	daily, err := h.CashCalendar(ctx, planning.CashCalendarPeriod{Month: "2024-01", ThroughMonth: "2024-02", ReserveFloor: planning.USDFromCents(80000)})
	if err != nil {
		t.Fatal(err)
	}
	last, next := daily.Days[30], daily.Days[31]
	carry, known := next.Opening.Value()
	if last.Reconciliation == nil || *last.Reconciliation != *r || last.ClosingSource != "reconciled" || !known || carry.Cents() != 70000 || daily.Reserve.Breaches[0].From != "2024-01-31" || daily.Reserve.DaysBelow != 30 {
		t.Fatal("reconciled daily calendar", daily.Reserve, last, next)
	}
	final := read("2034-01")
	_, closeKnown = final.Closing.Value()
	if closeKnown || final.ClosingSource != "unknown" || final.Coverage == nil || final.Coverage.Through != "2034-01-15" || final.Coverage.Closing.Cents() != 70000 || final.Expenses.Cents() != 25000 {
		t.Fatalf("cutoff: %+v", final)
	}
	for _, month := range []string{"2023-12", "2034-02"} {
		b := read(month)
		if b.Coverage != nil || b.ClosingSource != "unknown" {
			t.Fatal(b)
		}
	}
}
