package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/planning"
)

func TestBrokerageTradeAcrossStores(t *testing.T) {
	for _, backend := range []string{"memory", "sqlite", "postgres"} {
		t.Run(backend, func(t *testing.T) {
			ctx := t.Context()
			var h *planning.Household
			var target string
			var err error
			if backend == "memory" {
				h, err = planning.WithStore(memory.New())
			} else {
				if backend == "sqlite" {
					target = filepath.Join(t.TempDir(), "brokerage.sqlite")
				} else {
					target = disposablePostgres(t)
				}
				h, err = planning.Open(ctx, target)
			}
			check := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			check(err)
			defer func() { check(h.Close()) }()
			var fixture struct {
				Opening, Statement planning.SaveInvestmentAccountRequest
				Buy, Sale          planning.PostBrokerageTradeRequest
			}
			raw, err := os.ReadFile("../../examples/brokerage-trades.json")
			check(err)
			check(json.Unmarshal(raw, &fixture))
			_, err = h.SaveInvestmentAccount(ctx, fixture.Opening)
			check(err)
			buy, err := h.PostBrokerageTrade(ctx, fixture.Buy)
			check(err)
			lot := buy.Account.Holdings[1]
			if lot.Lot.ID != "buy-1" || lot.Lot.Acquired != "2026-01-05" || lot.CostBasis.Cents() != 50500 || lot.Lot.Shares != 10 || buy.Account.Holdings[0].Value.Cents() != 49500 {
				t.Fatal(buy)
			}
			fail := func(q planning.PostBrokerageTradeRequest) {
				t.Helper()
				if _, err := h.PostBrokerageTrade(ctx, q); err == nil {
					t.Fatalf("accepted %+v", q)
				}
				d, err := h.InvestmentAccount(ctx, q.Account)
				check(err)
				if !reflect.DeepEqual(d, buy) {
					t.Fatal("failed trade changed inventory", d)
				}
			}
			q := fixture.Sale
			q.Trade.Shares = 11
			fail(q)
			q = fixture.Sale
			q.Trade.LotID = "missing"
			fail(q)
			q = fixture.Sale
			q.Trade.Symbol = "OTHER"
			fail(q)
			q = fixture.Sale
			q.Trade.Date = "2026-01-04"
			fail(q)
			q = fixture.Buy
			q.Trade.Price = planning.USDFromCents(5100)
			fail(q)
			q = fixture.Buy
			q.Trade.ID = "new-buy"
			q.Revision = "2"
			fail(q)
			q = fixture.Sale
			q.Revision = "1"
			if _, err = h.PostBrokerageTrade(ctx, q); !errors.Is(err, planning.ErrRevisionConflict) {
				t.Fatal(err)
			}
			// Two consumers retry the same import concurrently. Both read exactly one execution.
			type response struct {
				d   planning.InvestmentAccountDetail
				err error
			}
			start := make(chan struct{})
			done := make(chan response, 2)
			for range 2 {
				go func() { <-start; d, e := h.PostBrokerageTrade(ctx, fixture.Sale); done <- response{d, e} }()
			}
			close(start)
			first, second := <-done, <-done
			check(first.err)
			check(second.err)
			if !reflect.DeepEqual(first.d, second.d) {
				t.Fatal(first, second)
			}
			sale := first.d
			e := sale.Execution
			if sale.Revision != "3" || e.CashChange.Cents() != 23800 || e.AllocatedBasis.Cents() != 20200 || e.RealizedGain.Cents() != 3600 || sale.Account.Holdings[0].Value.Cents() != 73300 || sale.Account.Holdings[1].Lot.Shares != 6 || sale.Account.Holdings[1].CostBasis.Cents() != 30300 {
				t.Fatal(sale)
			}
			if target != "" {
				check(h.Close())
				h, err = planning.Open(ctx, target)
				check(err)
			}
			retry, err := h.PostBrokerageTrade(ctx, fixture.Buy)
			check(err)
			if !reflect.DeepEqual(retry, buy) {
				t.Fatal(retry)
			}
			plan, err := os.ReadFile("../../examples/plan.json")
			check(err)
			_, err = h.CreateScenarioDocument(ctx, "trade-demo", plan)
			check(err)
			selection := planning.InventoryForecastRequest{Scenario: "trade-demo", Months: 1, AccountIDs: []string{"juniper"}}
			projection, err := h.ForecastWithAccounts(ctx, selection)
			check(err)
			if projection.Sources[0].Kind != "trade-estimate" {
				t.Fatal("missing mark provenance", projection.Sources)
			}
			performance := planning.PortfolioPerformanceRequest{AccountIDs: []string{"juniper"}, From: "2026-01-02", Through: "2026-02-02"}
			before, err := h.PortfolioPerformance(ctx, performance)
			check(err)
			if _, known := before.Household.Closing.Value(); known {
				t.Fatal("execution treated as observed statement")
			}
			bad := fixture.Statement
			bad.Account.Holdings = append([]planning.InvestmentHolding{}, bad.Account.Holdings...)
			bad.Account.Holdings[1].Lot = &planning.BrokerageLot{ID: "buy-1", Shares: 5, Acquired: "2026-01-05"}
			if _, err = h.SaveInvestmentAccount(ctx, bad); err == nil {
				t.Fatal("accepted incorrect observed lot")
			}
			statement, err := h.SaveInvestmentAccount(ctx, fixture.Statement)
			check(err)
			if statement.Execution != nil || statement.Revision != "4" {
				t.Fatal(statement)
			}
			observedProjection, err := h.ForecastWithAccounts(ctx, selection)
			check(err)
			if observedProjection.Sources[0].Kind == "trade-estimate" || observedProjection.SourceVersion.ContentDigest == projection.SourceVersion.ContentDigest {
				t.Fatal("statement did not replace estimate", observedProjection.Sources)
			}
			after, err := h.PortfolioPerformance(ctx, performance)
			check(err)
			gain, known := after.Household.InvestmentGain.Value()
			if !known || gain.Cents() != 9300 || after.Household.NetExternalFlow.Cents() != 0 || len(after.Flows) != 0 {
				t.Fatal(after)
			}
			retry, err = h.PostBrokerageTrade(ctx, fixture.Sale)
			check(err)
			if !reflect.DeepEqual(retry, sale) {
				t.Fatal("late retry did not preserve receipt", retry)
			}
			history, err := h.InvestmentValuations(ctx, "juniper")
			check(err)
			if len(history) != 4 || history[1].Execution == nil || history[2].Execution == nil {
				t.Fatal(history)
			}
			final := fixture.Sale
			final.Revision = "4"
			final.Trade.ID = "sell-last"
			final.Trade.Shares = 6
			d, err := h.PostBrokerageTrade(ctx, final)
			check(err)
			if len(d.Account.Holdings) != 1 || d.Account.Holdings[0].Value.Cents() != 109100 || d.Execution.AllocatedBasis.Cents() != 30300 {
				t.Fatal(d)
			}
		})
	}
}
