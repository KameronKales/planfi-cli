package main

import (
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/planning"
)

func TestBrokerageSplitAcrossStores(t *testing.T) {
	raw, err := os.ReadFile("../../examples/brokerage-dividends.json")
	if err != nil {
		t.Fatal(err)
	}
	for _, backend := range []string{"memory", "sqlite", "postgres"} {
		t.Run(backend, func(t *testing.T) {
			check := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			var fixture struct {
				Opening planning.SaveInvestmentAccountRequest
				Buy     planning.PostBrokerageTradeRequest
			}
			check(json.Unmarshal(raw, &fixture))
			ctx := t.Context()
			var h *planning.Household
			var target string
			if backend == "memory" {
				h, err = planning.WithStore(memory.New())
			} else {
				if backend == "sqlite" {
					target = filepath.Join(t.TempDir(), "split.sqlite")
				} else {
					target = disposablePostgres(t)
				}
				h, err = planning.Open(ctx, target)
			}
			check(err)
			defer func() { check(h.Close()) }()
			usd := planning.USDFromCents
			quantity := func(s string) planning.ShareQuantity {
				t.Helper()
				v, err := planning.ParseShareQuantity(s)
				check(err)
				return v
			}
			// An unrelated security increases the opening account value by $40.
			open := fixture.Opening
			otherBasis := usd(4000)
			open.Account.Balance = planning.KnownBalance(usd(104000))
			open.Account.Holdings = append(open.Account.Holdings, planning.InvestmentHolding{Name: "Other", Symbol: "OTHER", AssetClass: "us_equity", Value: usd(4000), CostBasis: &otherBasis, Lot: &planning.BrokerageLot{ID: "prior", Acquired: "2025-01-01", Shares: 2}})
			_, err = h.SaveInvestmentAccount(ctx, open)
			check(err)
			buy := fixture.Buy
			buy.Trade.Price = usd(4000)
			buy.Trade.Shares = 3
			firstBuy, err := h.PostBrokerageTrade(ctx, buy)
			check(err)
			buy.Revision = "2"
			buy.Trade.ID = "buy-2"
			buy.Trade.Date = "2026-01-06"
			buy.Trade.SetQuantity(quantity("1.5"))
			before, err := h.PostBrokerageTrade(ctx, buy)
			check(err)
			q := planning.PostBrokerageSplitRequest{Account: "juniper", Revision: "3", Split: planning.BrokerageSplit{ID: "issuer", Date: "2026-01-15", Symbol: "DEMO", NewShares: 2, OldShares: 1}}
			fail := func(bad planning.PostBrokerageSplitRequest) {
				t.Helper()
				if _, err := h.PostBrokerageSplit(ctx, bad); err == nil {
					t.Fatalf("accepted %+v", bad)
				}
				account, err := h.InvestmentAccount(ctx, "juniper")
				check(err)
				history, err := h.InvestmentValuations(ctx, "juniper")
				check(err)
				if !reflect.DeepEqual(account, before) || len(history) != 3 {
					t.Fatal("failed action wrote a partial result", account)
				}
			}
			bad := q
			bad.Revision = "2"
			if _, err = h.PostBrokerageSplit(ctx, bad); !errors.Is(err, planning.ErrRevisionConflict) {
				t.Fatal(err)
			}
			for _, invalid := range []planning.BrokerageSplit{
				{ID: "issuer", Date: "2026-01-15", Symbol: "DEMO", NewShares: 1, OldShares: 64}, // first lot fits, second does not
				{ID: "issuer", Date: "2026-01-15", Symbol: "DEMO", NewShares: math.MaxInt64, OldShares: 1},
				{ID: "issuer", Date: "2026-01-15", Symbol: "MISSING", NewShares: 2, OldShares: 1},
				{ID: "issuer", Date: "2026-01-15", Symbol: "DEMO", NewShares: 2, OldShares: 2},
				{ID: "issuer", Date: "2026-01-15", Symbol: "DEMO", NewShares: 0, OldShares: 1},
				{ID: "issuer", Date: "2026-01-15", Symbol: "DEMO", NewShares: 1, OldShares: -1},
				{ID: "buy-2", Date: "2026-01-15", Symbol: "DEMO", NewShares: 2, OldShares: 1},
				{ID: "issuer", Date: "2026-01-05", Symbol: "DEMO", NewShares: 2, OldShares: 1},
			} {
				bad = q
				bad.Split = invalid
				fail(bad)
			}
			type response struct {
				d   planning.InvestmentAccountDetail
				err error
			}
			done := make(chan response, 2)
			for range 2 {
				go func() { d, err := h.PostBrokerageSplit(ctx, q); done <- response{d, err} }()
			}
			x, y := <-done, <-done
			check(x.err)
			check(y.err)
			d := x.d
			if !reflect.DeepEqual(d, y.d) || d.Revision != "4" || d.Execution != nil || d.Dividend != nil || len(d.Split.Lots) != 2 {
				t.Fatal(x, y)
			}
			cash, other, first, second := d.Account.Holdings[0], d.Account.Holdings[1], d.Account.Holdings[2], d.Account.Holdings[3]
			if cash.Value.Cents() != 82000 || !reflect.DeepEqual(other, before.Account.Holdings[1]) || first.Lot.Quantity().String() != "6" || second.Lot.Quantity().String() != "3" || first.CostBasis.Cents() != 12000 || second.CostBasis.Cents() != 6000 || first.Lot.Acquired != "2026-01-05" || second.Lot.Acquired != "2026-01-06" {
				t.Fatal(d)
			}
			if d.Split.Lots[1].Before.String() != "1.5" || d.Split.Lots[1].After.String() != "3" || d.Split.Lots[1].LotID != "buy-2" {
				t.Fatal(d.Split)
			}
			report := func(end string) planning.PortfolioPerformanceResult {
				t.Helper()
				p, err := h.PortfolioPerformance(ctx, planning.PortfolioPerformanceRequest{AccountIDs: []string{"juniper"}, From: "2026-01-02", Through: end})
				check(err)
				return p
			}
			if _, known := report(q.Split.Date).Household.Closing.Value(); known {
				t.Fatal("split estimate became a statement close")
			}
			plan, err := os.ReadFile("../../examples/plan.json")
			check(err)
			_, err = h.CreateScenarioDocument(ctx, "test", plan)
			check(err)
			f, err := h.ForecastWithAccounts(ctx, planning.InventoryForecastRequest{Scenario: "test", Months: 1, AccountIDs: []string{"juniper"}})
			check(err)
			if f.Sources[0].Kind != "split-estimate" {
				t.Fatal(f.Sources)
			}
			statement := planning.SaveInvestmentAccountRequest{Account: d.Account, Revision: "4", ReconcileTrades: true}
			statement.Account.AsOf = "2026-01-31"
			_, err = h.SaveInvestmentAccount(ctx, statement)
			check(err)
			p := report("2026-01-31")
			gain, _ := p.Household.InvestmentGain.Value()
			if gain.Cents() != 0 || p.Household.NetExternalFlow.Cents() != 0 || p.Household.RecordedDividendIncome.Cents() != 0 || len(p.Flows) != 0 {
				t.Fatal(p)
			}
			if target != "" {
				check(h.Close())
				h, err = planning.Open(ctx, target)
				check(err)
			}
			q.Split.NewShares = 4
			q.Split.OldShares = 2
			replay, err := h.PostBrokerageSplit(ctx, q)
			check(err)
			if !reflect.DeepEqual(replay, d) {
				t.Fatal("equivalent ratio did not replay the original revision")
			}
			bad = q
			bad.Split.NewShares = 3
			if _, err = h.PostBrokerageSplit(ctx, bad); err == nil {
				t.Fatal("conflicting ratio replayed")
			}
			initial := fixture.Buy
			initial.Trade.Shares = 3
			initial.Trade.Price = usd(4000)
			old, err := h.PostBrokerageTrade(ctx, initial)
			check(err)
			if !reflect.DeepEqual(old, firstBuy) || old.Execution.Acquired != "" || old.Execution.Term != "" {
				t.Fatal(old)
			}
			trade := planning.PostBrokerageTradeRequest{Account: "juniper", Revision: "5", Trade: planning.BrokerageTrade{ID: "issuer", Date: "2026-02-02", Side: "sell", Symbol: "DEMO", LotID: "buy-2", Price: usd(2200)}}
			trade.Trade.SetQuantity(quantity("1.5"))
			if _, err = h.PostBrokerageTrade(ctx, trade); err == nil {
				t.Fatal("sale reused split ID")
			}
			div := planning.PostBrokerageDividendRequest{Account: "juniper", Revision: "5", Dividend: planning.BrokerageDividend{ID: "issuer", Date: "2026-02-02", Symbol: "DEMO", Amount: usd(1)}}
			if _, err = h.PostBrokerageDividend(ctx, div); err == nil {
				t.Fatal("dividend reused split ID")
			}
			trade.Trade.ID = "sell"
			sold, err := h.PostBrokerageTrade(ctx, trade)
			check(err)
			if sold.Revision != "6" || sold.Execution.AllocatedBasis.Cents() != 3000 || sold.Execution.RealizedGain.Cents() != 300 ||
				sold.Execution.Acquired != "2026-01-06" || sold.Execution.Term != "short" {
				t.Fatal(sold)
			}
			reverse := q
			reverse.Revision = "6"
			reverse.Split = planning.BrokerageSplit{ID: "reverse", Date: "2026-02-02", Symbol: "DEMO", NewShares: 1, OldShares: 2}
			r, err := h.PostBrokerageSplit(ctx, reverse)
			check(err)
			if r.Account.Holdings[2].Lot.Quantity().String() != "3" || r.Account.Holdings[3].Lot.Quantity().String() != "0.75" || r.Account.Holdings[3].CostBasis.Cents() != 3000 {
				t.Fatal(r)
			}
		})
	}
}
