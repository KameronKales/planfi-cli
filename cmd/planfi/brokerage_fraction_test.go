package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/planning"
)

func TestFractionalBrokerageAcrossStores(t *testing.T) {
	var fixture struct {
		Opening  planning.SaveInvestmentAccountRequest
		Buy      planning.PostBrokerageTradeRequest
		Reinvest dividendCase
	}
	raw, err := os.ReadFile("../../examples/brokerage-dividends.json")
	if err != nil {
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
			check(json.Unmarshal(raw, &fixture))
			qty := func(s string) planning.ShareQuantity {
				t.Helper()
				v, err := planning.ParseShareQuantity(s)
				check(err)
				return v
			}
			var h *planning.Household
			var target string
			if backend == "memory" {
				h, err = planning.WithStore(memory.New())
			} else {
				if backend == "sqlite" {
					target = filepath.Join(t.TempDir(), "fractional.sqlite")
				} else {
					target = disposablePostgres(t)
				}
				h, err = planning.Open(ctx, target)
			}
			check(err)
			defer func() { check(h.Close()) }()
			_, err := h.SaveInvestmentAccount(ctx, fixture.Opening)
			check(err)
			whole, err := h.PostBrokerageTrade(ctx, fixture.Buy)
			check(err)
			payment := fixture.Reinvest.Payment
			payment.Dividend.Amount = planning.USDFromCents(1250)
			payment.Dividend.Reinvestment.SetQuantity(qty("0.25"))
			d, err := h.PostBrokerageDividend(ctx, payment)
			check(err)
			lot := d.Account.Holdings[2]
			if d.Revision != "3" || d.Dividend.CashChange.Cents() != 0 || lot.Lot.Quantity().String() != "0.25" || lot.CostBasis.Cents() != 1250 || lot.Lot.Acquired != payment.Dividend.Date {
				t.Fatal(d)
			}
			conflict := payment
			r := *payment.Dividend.Reinvestment
			r.SetQuantity(qty("0.250001"))
			conflict.Dividend.Reinvestment = &r
			if _, err = h.PostBrokerageDividend(ctx, conflict); err == nil {
				t.Fatal("changed fractional activity reused the ID")
			}
			statement := fixture.Reinvest.Statement
			statement.Account.Balance = planning.KnownBalance(planning.USDFromCents(101250))
			position := &statement.Account.Holdings[2]
			position.Value = planning.USDFromCents(1250)
			position.CostBasis = &position.Value
			position.Lot.SetQuantity(qty("0.25"))
			_, err = h.SaveInvestmentAccount(ctx, statement)
			check(err)
			if target != "" {
				check(h.Close())
				h, err = planning.Open(ctx, target)
				check(err)
			}
			replay, err := h.PostBrokerageDividend(ctx, payment)
			check(err)
			if !reflect.DeepEqual(replay, d) {
				t.Fatal("fractional dividend replay changed")
			}
			prior, err := h.PostBrokerageTrade(ctx, fixture.Buy)
			check(err)
			if !reflect.DeepEqual(prior, whole) {
				t.Fatal("whole-share receipt changed")
			}
			p, err := h.PortfolioPerformance(ctx, planning.PortfolioPerformanceRequest{AccountIDs: []string{"juniper"}, From: "2026-01-02", Through: "2026-01-31"})
			check(err)
			gain, _ := p.Household.InvestmentGain.Value()
			if p.Household.RecordedDividendIncome.Cents() != 1250 || p.Household.NetExternalFlow.Cents() != 0 || gain.Cents() != 1250 {
				t.Fatal(p)
			}
			sale := planning.PostBrokerageTradeRequest{Account: "juniper", Revision: "4", Trade: planning.BrokerageTrade{ID: "sell-fraction", Date: "2026-02-01", Side: "sell", Symbol: "DEMO", LotID: lot.Lot.ID, Price: planning.USDFromCents(4000)}}
			sale.Trade.SetQuantity(qty("0.250001"))
			if _, err = h.PostBrokerageTrade(ctx, sale); err == nil {
				t.Fatal("oversold by one millionth")
			}
			got, err := h.InvestmentAccount(ctx, "juniper")
			check(err)
			if got.Revision != "4" || got.Account.Holdings[2].Lot.Quantity().String() != "0.25" {
				t.Fatal(got)
			}
			sale.Trade.SetQuantity(qty("0.0625"))
			partial, err := h.PostBrokerageTrade(ctx, sale)
			check(err)
			if partial.Execution.AllocatedBasis.Cents() != 313 || partial.Execution.RealizedGain.Cents() != -63 || partial.Account.Holdings[2].Lot.Quantity().String() != "0.1875" {
				t.Fatal(partial)
			}
			sale.Trade.ID = "finish"
			sale.Revision = partial.Revision
			sale.Trade.SetQuantity(qty("0.1875"))
			last, err := h.PostBrokerageTrade(ctx, sale)
			check(err)
			if last.Execution.AllocatedBasis.Cents() != 937 || last.Execution.RealizedGain.Cents() != -187 || len(last.Account.Holdings) != 2 {
				t.Fatal(last)
			}
			// Position imported from an existing broker statement, with no trade history.
			open := fixture.Opening
			open.Account.ID = "existing"
			open.Account.Balance = planning.KnownBalance(planning.USDFromCents(100500))
			openLot := lot
			openLot.Lot = &planning.BrokerageLot{ID: "old", Acquired: "2025-10-03"}
			openLot.Lot.SetQuantity(qty("0.125"))
			openLot.Value = planning.USDFromCents(500)
			openLot.CostBasis = &openLot.Value
			open.Account.Holdings = append(open.Account.Holdings, openLot)
			_, err = h.SaveInvestmentAccount(ctx, open)
			check(err)
			sale.Account = "existing"
			sale.Revision = "1"
			sale.Trade.ID = "sale"
			sale.Trade.LotID = "old"
			sale.Trade.SetQuantity(qty("0.125"))
			closed, err := h.PostBrokerageTrade(ctx, sale)
			check(err)
			if closed.Execution.AllocatedBasis.Cents() != 500 || len(closed.Account.Holdings) != 1 {
				t.Fatal(closed)
			}
			buy := fixture.Buy
			buy.Account = "existing"
			buy.Revision = "2"
			buy.Trade.ID = "buy-fraction"
			buy.Trade.Date = "2026-02-02"
			buy.Trade.Price = planning.USDFromCents(1335)
			buy.Trade.Commission = planning.USDFromCents(1)
			buy.Trade.SetQuantity(qty("0.375"))
			purchased, err := h.PostBrokerageTrade(ctx, buy)
			check(err)
			newLot := purchased.Account.Holdings[1]
			if purchased.Execution.CashChange.Cents() != -502 || newLot.CostBasis.Cents() != 502 || newLot.Value.Cents() != 501 || newLot.Lot.Quantity().String() != "0.375" {
				t.Fatal(purchased)
			}

		})
	}
}
