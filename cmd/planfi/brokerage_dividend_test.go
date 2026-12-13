package main

import (
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"

	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/planning"
)

type dividendCase struct {
	Payment   planning.PostBrokerageDividendRequest
	Statement planning.SaveInvestmentAccountRequest
}

func TestDividendAcrossStores(t *testing.T) {
	var fixture struct {
		Opening        planning.SaveInvestmentAccountRequest
		Buy            planning.PostBrokerageTradeRequest
		Cash, Reinvest dividendCase
	}
	raw, err := os.ReadFile("../../examples/brokerage-dividends.json")
	if err != nil {
		t.Fatal(err)
	}
	if err = json.Unmarshal(raw, &fixture); err != nil {
		t.Fatal(err)
	}
	for _, backend := range []string{"memory", "sqlite", "postgres"} {
		t.Run(backend, func(t *testing.T) {
			ctx := t.Context()
			check := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			var h *planning.Household
			var target string
			if backend == "memory" {
				h, err = planning.WithStore(memory.New())
			} else {
				if backend == "sqlite" {
					target = filepath.Join(t.TempDir(), "dividend.sqlite")
				} else {
					target = disposablePostgres(t)
				}
				h, err = planning.Open(ctx, target)
			}
			check(err)
			defer func() { check(h.Close()) }()
			const from = "2026-01-02"
			const through = "2026-01-31"
			report := func(ids []string, start, end string) planning.PortfolioPerformanceResult {
				t.Helper()
				p, err := h.PortfolioPerformance(ctx, planning.PortfolioPerformanceRequest{AccountIDs: ids, From: start, Through: end})
				check(err)
				return p
			}
			// The broker can use the same payment ID in two separate accounts.
			for id, c := range map[string]dividendCase{"cash": fixture.Cash, "reinvest": fixture.Reinvest} {
				open := fixture.Opening
				open.Account.ID = id
				_, err = h.SaveInvestmentAccount(ctx, open)
				check(err)
				buy := fixture.Buy
				buy.Account = id
				_, err = h.PostBrokerageTrade(ctx, buy)
				check(err)
				q := c.Payment
				q.Account = id
				// Race two imports of one payment. Both must return the original receipt.
				type result struct {
					d   planning.InvestmentAccountDetail
					err error
				}
				ch := make(chan result, 2)
				for range 2 {
					go func() { d, err := h.PostBrokerageDividend(ctx, q); ch <- result{d, err} }()
				}
				a, b := <-ch, <-ch
				check(a.err)
				check(b.err)
				if !reflect.DeepEqual(a.d, b.d) || a.d.Revision != "3" || a.d.Execution != nil || a.d.Dividend.Dividend.TaxCharacter != "unknown" {
					t.Fatal(a, b)
				}
				interim := report([]string{id}, from, q.Dividend.Date).Household
				if _, known := interim.Closing.Value(); known || interim.RecordedDividendIncome.Cents() != 5000 {
					t.Fatal(interim)
				}
				statement := c.Statement
				statement.Account.ID = id
				_, err = h.SaveInvestmentAccount(ctx, statement)
				check(err)
				if target != "" {
					check(h.Close())
					h, err = planning.Open(ctx, target)
					check(err)
				}
				q.Dividend.TaxCharacter = "unknown"
				replay, err := h.PostBrokerageDividend(ctx, q)
				check(err)
				if !reflect.DeepEqual(a.d, replay) {
					t.Fatal(replay)
				}
				q.Dividend.TaxCharacter = "qualified"
				if _, err = h.PostBrokerageDividend(ctx, q); err == nil {
					t.Fatal("changed classification replayed")
				}
				buy.Trade.ID = q.Dividend.ID
				if _, err = h.PostBrokerageTrade(ctx, buy); err == nil {
					t.Fatal("trade reused dividend ID")
				}
				q.Dividend.ID = fixture.Buy.Trade.ID
				if _, err = h.PostBrokerageDividend(ctx, q); err == nil {
					t.Fatal("dividend reused trade ID")
				}
				hist, err := h.InvestmentValuations(ctx, id)
				check(err)
				if len(hist) != 4 || hist[2].Dividend == nil || hist[3].Dividend != nil {
					t.Fatal(hist)
				}
			}
			combined := report([]string{"cash", "reinvest"}, from, through)
			gain, _ := combined.Household.InvestmentGain.Value()
			if gain.Cents() != 10000 || combined.Household.NetExternalFlow.Cents() != 0 || len(combined.Flows) != 0 || combined.Household.RecordedDividendIncome.Cents() != 10000 {
				t.Fatal(combined)
			}
			benchmark := &planning.PortfolioBenchmark{Name: "Policy", Currency: "USD", Basis: "total_return", Source: "Synthetic reinvested index", Observations: []planning.BenchmarkObservation{{Date: from, Level: 100}, {Date: through, Level: 105}}}
			matched, err := h.PortfolioPerformance(ctx, planning.PortfolioPerformanceRequest{AccountIDs: []string{"cash", "reinvest"}, From: from, Through: through, Benchmark: benchmark})
			check(err)
			if matched.Benchmark.ActiveReturnPoints == nil || *matched.Benchmark.ActiveReturnPoints != 0 || !reflect.DeepEqual(combined.Household, matched.Household) {
				t.Fatalf("The household and its reinvested income benchmark both earned 5%%: %+v", matched)
			}
			for _, account := range combined.Accounts {
				if account.Performance.RecordedDividendIncome.Cents() != 5000 {
					t.Fatal(account)
				}
			}
			if p := report([]string{"cash"}, fixture.Cash.Payment.Dividend.Date, through); p.Household.RecordedDividendIncome.Cents() != 0 {
				t.Fatal(p)
			}
			// A second payment leaves $9 cash and buys a $41 lot (including a $1 fee).
			q := fixture.Reinvest.Payment
			q.Account = "cash"
			q.Revision = "4"
			q.Dividend.ID = "second"
			q.Dividend.Date = through
			q.Dividend.TaxCharacter = "ordinary"
			usd := planning.USDFromCents
			q.Dividend.Reinvestment = &planning.BrokerageReinvestment{Shares: 1, Price: usd(4000), Commission: usd(100)}
			expectFail := func(q planning.PostBrokerageDividendRequest) {
				t.Helper()
				if _, err := h.PostBrokerageDividend(ctx, q); err == nil {
					t.Fatalf("accepted %+v", q)
				}
				hist, err := h.InvestmentValuations(ctx, "cash")
				check(err)
				if len(hist) != 4 || hist[3].Account.Holdings[0].Value.Cents() != 55000 {
					t.Fatal(hist)
				}
			}
			bad := q
			bad.Revision = "3"
			if _, err = h.PostBrokerageDividend(ctx, bad); !errors.Is(err, planning.ErrRevisionConflict) {
				t.Fatal(err)
			}
			bad = q
			bad.Dividend.Date = "2026-01-29"
			expectFail(bad)
			bad = q
			bad.Dividend.TaxCharacter = "return_of_capital"
			expectFail(bad)
			bad = q
			bad.Dividend.Amount = usd(0)
			expectFail(bad)
			bad = q
			bad.Dividend.Reinvestment = &planning.BrokerageReinvestment{Shares: 1, Price: usd(5000), Commission: usd(1)}
			expectFail(bad)
			bad = q
			bad.Dividend.Reinvestment = &planning.BrokerageReinvestment{Price: usd(5000)}
			expectFail(bad)
			bad = q
			bad.Dividend.Reinvestment = &planning.BrokerageReinvestment{Shares: math.MaxInt64, Price: usd(2)}
			expectFail(bad)
			bad = q
			bad.Dividend.Amount = usd(math.MaxInt64)
			expectFail(bad)
			bad = q
			bad.Dividend.TaxCharacter = "capital_gain"
			expectFail(bad)
			d, err := h.PostBrokerageDividend(ctx, q)
			check(err)
			lot := d.Account.Holdings[2]
			if d.Dividend.CashChange.Cents() != 900 || d.Dividend.ReinvestedBasis.Cents() != 4100 || d.Dividend.Dividend.TaxCharacter != "ordinary" || d.Account.Holdings[0].Value.Cents() != 55900 || lot.Lot.Acquired != through || lot.CostBasis.Cents() != 4100 {
				t.Fatal(d)
			}
			// Sell the new lot immediately, then reconcile an independently supplied statement.
			sale := planning.PostBrokerageTradeRequest{Account: "cash", Revision: "5", Trade: planning.BrokerageTrade{ID: "sold-reinvestment", Date: through, Side: "sell", Symbol: "DEMO", LotID: "second", Shares: 1, Price: usd(5000)}}
			fill, err := h.PostBrokerageTrade(ctx, sale)
			check(err)
			if fill.Execution.RealizedGain.Cents() != 900 || fill.Execution.Acquired != through || fill.Execution.Term != "short" {
				t.Fatal(fill)
			}
			statement := fixture.Cash.Statement
			statement.Account.ID = "cash"
			statement.Revision = "6"
			statement.Account.Balance = planning.KnownBalance(usd(110900))
			statement.Account.Holdings = slices.Clone(statement.Account.Holdings)
			statement.Account.Holdings[0].Value = usd(60900)
			_, err = h.SaveInvestmentAccount(ctx, statement)
			check(err)
			// The broker can pay a qualified dividend after the shares were sold.
			q.Revision = "7"
			q.Dividend = planning.BrokerageDividend{ID: "late-qualified", Date: "2026-02-01", Symbol: "FORMER", Amount: usd(743), TaxCharacter: "qualified"}
			qualified, err := h.PostBrokerageDividend(ctx, q)
			check(err)
			if qualified.Dividend.Dividend.TaxCharacter != "qualified" || qualified.Dividend.CashChange.Cents() != 743 {
				t.Fatal(qualified)
			}
			// A balance-only legacy account still supports statements and performance.
			open := fixture.Opening
			open.Account.ID = "summary"
			open.Account.Holdings = nil
			_, err = h.SaveInvestmentAccount(ctx, open)
			check(err)
			q.Account = "summary"
			q.Revision = "1"
			if _, err = h.PostBrokerageDividend(ctx, q); err == nil {
				t.Fatal("accepted a balance-only dividend")
			}
			open.Revision = "1"
			open.Account.AsOf = through
			_, err = h.SaveInvestmentAccount(ctx, open)
			check(err)
			p := report([]string{"summary"}, from, through)
			gain, _ = p.Household.InvestmentGain.Value()
			if gain.Cents() != 0 || p.Household.RecordedDividendIncome.Cents() != 0 {
				t.Fatal(p)
			}
		})
	}
}
