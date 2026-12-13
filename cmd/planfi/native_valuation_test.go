package main

import (
	"errors"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/KameronKales/planfi-cli/internal/storage"
	"github.com/KameronKales/planfi-cli/planning"
)

// Called for every inventory backend, including PostgreSQL when configured.
func testNativeStatementHistory(t *testing.T, h *planning.Household, target string) {
	t.Helper()
	ctx := t.Context()
	usd := planning.USDFromCents
	q := bankFixture[planning.SaveInvestmentAccountRequest](t, "native-currency-statement")
	q.Account.Owners = []string{"FX trial", "Partner"}
	q.Account.Holdings = []planning.InvestmentHolding{{Name: "USD holding included in statement", Value: usd(3011)}}
	save := func(s planning.SaveInvestmentAccountRequest) planning.InvestmentAccountDetail {
		t.Helper()
		r, err := h.SaveInvestmentAccount(ctx, s)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	domestic := q.Account
	domestic.ID = "domestic-fx"
	domestic.Holdings = nil
	domestic.Balance = planning.KnownBalance(usd(1000))
	save(planning.SaveInvestmentAccountRequest{Account: domestic})
	first := save(q)
	if first.Account.Balance != planning.KnownBalance(usd(11000)) || first.UnitemizedBalance != planning.KnownBalance(usd(7989)) || first.NativeStatement.Quote.Source != "Synthetic custodian closing quote" {
		t.Fatal(first)
	}
	if _, supplied := q.Account.Balance.Value(); supplied {
		t.Fatal("modified caller's input")
	}
	q.Revision = first.Revision
	q.Account.AsOf = "2026-02-28"
	quote := *q.NativeStatement.Quote
	quote.Date, quote.Rate = "2026-02-27", "1.20"
	native := *q.NativeStatement
	native.Quote = &quote
	q.NativeStatement = &native
	second := save(q)
	// The foreign statement must change the USD investment mark and leave all
	// external flow, interest and brokerage transaction ledgers untouched.
	perf, err := h.PortfolioPerformance(ctx, planning.PortfolioPerformanceRequest{AccountIDs: []string{q.Account.ID}, From: "2026-01-31", Through: "2026-02-28"})
	if err != nil || perf.Household.NetExternalFlow.Cents() != 0 || len(perf.Flows) != 0 || perf.Household.InvestmentGain != planning.KnownBalance(usd(1000)) {
		t.Fatal(perf, err)
	}
	check := func(house *planning.Household, date string, total int64, unknown, wantCount int) {
		t.Helper()
		inv, err := house.InvestmentAccounts(ctx, planning.InvestmentAccountFilter{Owner: "FX trial", AsOf: date})
		if err != nil || inv.KnownBalanceTotal.Cents() != total || inv.UnknownBalanceCount != unknown || len(inv.Accounts) != wantCount {
			t.Fatal(date, inv, err)
		}
	}
	check(h, "2026-01-30", 0, 0, 0)
	check(h, "2026-01-31", 12000, 0, 2)
	check(h, "2026-02-15", 12000, 0, 2)
	check(h, "2026-02-28", 13000, 0, 2)
	q.Account.AsOf = "2026-03-31"
	q.Revision = second.Revision
	q.NativeStatement = &planning.NativeStatementBalance{Currency: "EUR", Amount: "100.00"}
	if v := save(q); v.Account.Balance != (planning.Balance{}) || v.NativeStatement.Quote != nil {
		t.Fatal(v)
	}
	check(h, "2026-03-31", 1000, 1, 2)
	q.Account.AsOf = "2026-04-30"
	q.NativeStatement = &planning.NativeStatementBalance{Currency: "EUR", Amount: "0.00"}
	q.Revision = "3"
	save(q)
	check(h, "2026-04-30", 1000, 0, 2)
	q.Account.AsOf = "2026-03-31" // Later-recorded correction to March only.
	correction := quote
	correction.BaseCurrency, correction.QuoteCurrency, correction.Rate = "USD", "EUR", "0.90"
	q.NativeStatement = &planning.NativeStatementBalance{Currency: "EUR", Amount: "100.00", Quote: &correction}
	q.Revision = "4"
	save(q)
	check(h, "2026-03-31", 12111, 0, 2)
	check(h, "2026-04-30", 1000, 0, 2)
	if _, err = h.SaveInvestmentAccount(ctx, q); !errors.Is(err, planning.ErrRevisionConflict) {
		t.Fatal(err)
	}
	q.Revision = "5"
	q.Account.Balance = planning.KnownBalance(usd(12001))
	if _, err = h.SaveInvestmentAccount(ctx, q); err == nil {
		t.Fatal("conflicting USD value accepted")
	}
	history, err := h.InvestmentValuations(ctx, q.Account.ID)
	if err != nil || len(history) != 5 || !reflect.DeepEqual(history[0], first) || !reflect.DeepEqual(history[1], second) || !reflect.DeepEqual(history[4].NativeStatement.Quote, &correction) {
		t.Fatal(history, err)
	}
	if _, err = h.InvestmentAccounts(ctx, planning.InvestmentAccountFilter{AsOf: "2026-02-31"}); err == nil {
		t.Fatal("invalid as-of accepted")
	}
	if target != "" {
		copyPath := filepath.Join(t.TempDir(), "native-backup.sqlite")
		if err := storage.Copy(ctx, target, copyPath); err != nil {
			t.Fatal(err)
		}
		copyHouse, err := planning.Open(ctx, copyPath)
		if err != nil {
			t.Fatal(err)
		}
		defer copyHouse.Close()
		copied, err := copyHouse.InvestmentValuations(ctx, q.Account.ID)
		if err != nil || !reflect.DeepEqual(copied, history) {
			t.Fatal(copied, err)
		}
		check(copyHouse, "2026-01-31", 12000, 0, 2)
	}
}
