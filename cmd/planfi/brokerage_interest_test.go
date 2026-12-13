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

func TestBrokerageInterestAcrossStores(t *testing.T) {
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
			var err error
			switch backend {
			case "memory":
				h, err = planning.WithStore(memory.New())
			case "sqlite", "postgres":
				target = filepath.Join(t.TempDir(), "interest.sqlite")
				if backend == "postgres" {
					target = disposablePostgres(t)
				}
				h, err = planning.Open(ctx, target)
			}
			check(err)
			defer func() { h.Close() }()
			usd := planning.USDFromCents
			cashBasis := usd(100000)
			cash := planning.InvestmentHolding{Name: "Settled USD", AssetClass: "cash", Value: cashBasis, CostBasis: &cashBasis}
			ordinary := planning.InvestmentAccount{ID: "oak", Name: "Oak", Institution: "Test", Owners: []string{"Robin"}, Kind: "brokerage",
				AsOf: "2026-01-02", Balance: planning.KnownBalance(cashBasis), Holdings: []planning.InvestmentHolding{cash}}
			save := func(a planning.InvestmentAccount, rev planning.Revision, reconcile bool) planning.InvestmentAccountDetail {
				t.Helper()
				d, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{Account: a, Revision: rev, ReconcileTrades: reconcile})
				check(err)
				return d
			}
			save(ordinary, "", false)
			// An account can hold statement-only instruments alongside its bank sweep.
			mixed := ordinary
			mixed.ID = "spruce"
			fund := planning.InvestmentHolding{Name: "Money market fund", AssetClass: "cash", Symbol: "MMF", Value: usd(50000)}
			mixed.Holdings = []planning.InvestmentHolding{cash, fund}
			mixed.Balance = planning.KnownBalance(usd(150000))
			save(mixed, "", false)
			q := planning.PostBrokerageInterestRequest{Account: "oak", Revision: "1",
				Interest: planning.BrokerageInterest{ID: "credit", Date: "2026-01-20", Amount: usd(417)}}
			results := make(chan planning.InvestmentAccountDetail, 2)
			errs := make(chan error, 2)
			for range 2 {
				go func() {
					d, err := h.PostBrokerageInterest(ctx, q)
					results <- d
					errs <- err
				}()
			}
			first, second := <-results, <-results
			check(<-errs)
			check(<-errs)
			if first.Revision != "2" || first.Interest == nil || first.Interest.CashChange != usd(417) ||
				!reflect.DeepEqual(first, second) || *first.Account.Holdings[0].CostBasis != usd(100417) {
				t.Fatal(first, second)
			}
			plan, err := os.ReadFile("../../examples/plan.json")
			check(err)
			_, err = h.CreateScenarioDocument(ctx, "sweep", plan)
			check(err)
			projection, err := h.ForecastWithAccounts(ctx, planning.InventoryForecastRequest{Scenario: "sweep", Months: 1, AccountIDs: []string{"oak"}})
			check(err)
			if projection.Sources[0].Kind != "interest-estimate" {
				t.Fatal(projection.Sources)
			}
			report := func(ids []string, from, through string) planning.PortfolioPerformanceResult {
				t.Helper()
				r, err := h.PortfolioPerformance(ctx, planning.PortfolioPerformanceRequest{AccountIDs: ids, From: from, Through: through})
				check(err)
				return r
			}
			interim := report([]string{"oak"}, ordinary.AsOf, q.Interest.Date)
			if _, known := interim.Household.Closing.Value(); known || interim.Household.RecordedInterestIncome != usd(417) {
				t.Fatal(interim)
			}
			for _, invalid := range []planning.BrokerageInterest{
				{ID: "credit", Date: q.Interest.Date, Amount: usd(418)},
				{ID: "negative", Date: q.Interest.Date, Amount: usd(-1)},
				{ID: "zero", Date: q.Interest.Date},
				{ID: "old", Date: "2026-01-19", Amount: usd(1)},
				{ID: "overflow", Date: q.Interest.Date, Amount: usd(math.MaxInt64)},
			} {
				if _, err := h.PostBrokerageInterest(ctx, planning.PostBrokerageInterestRequest{Account: "oak", Revision: "2", Interest: invalid}); err == nil {
					t.Fatalf("accepted invalid credit: %+v", invalid)
				}
			}
			bad := q
			bad.Interest.ID = "different"
			if _, err := h.PostBrokerageInterest(ctx, bad); !errors.Is(err, planning.ErrRevisionConflict) {
				t.Fatal(err)
			}
			mixedCredit := q
			mixedCredit.Account = "spruce"
			mixedCredit.Interest.Amount = usd(83)
			d, err := h.PostBrokerageInterest(ctx, mixedCredit)
			check(err)
			if !reflect.DeepEqual(d.Account.Holdings[1], fund) {
				t.Fatal(d.Account.Holdings)
			}
			stmt := mixed
			stmt.AsOf = "2026-01-31"
			stmt.Holdings = []planning.InvestmentHolding{cash, fund}
			stmt.Holdings[0].Value = usd(100083)
			stmt.Holdings[0].CostBasis = nil
			stmt.Balance = planning.KnownBalance(usd(150083))
			mismatch := stmt
			mismatch.Holdings = []planning.InvestmentHolding{cash, fund}
			mismatch.Balance = planning.KnownBalance(usd(150000))
			if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{Account: mismatch, Revision: "2", ReconcileTrades: true}); err == nil {
				t.Fatal("accepted strict statement missing the interest credit")
			}
			save(stmt, "2", true)
			trade := planning.PostBrokerageTradeRequest{Account: "oak", Revision: "2", Trade: planning.BrokerageTrade{
				ID: "credit", Date: q.Interest.Date, Side: "buy", Symbol: "EX", Shares: 1, Price: usd(100417)}}
			if _, err := h.PostBrokerageTrade(ctx, trade); err == nil {
				t.Fatal("trade reused interest ID")
			}
			trade.Trade.ID = "buy"
			buy, err := h.PostBrokerageTrade(ctx, trade)
			check(err)
			if buy.Account.Holdings[0].Value != usd(0) || *buy.Account.Holdings[0].CostBasis != usd(0) {
				t.Fatal("credit did not fund the purchase at par", buy)
			}
			bad = q
			bad.Revision = "3"
			bad.Interest.ID = "buy"
			if _, err := h.PostBrokerageInterest(ctx, bad); err == nil {
				t.Fatal("interest reused trade ID")
			}
			div := planning.PostBrokerageDividendRequest{Account: "oak", Revision: "3", Dividend: planning.BrokerageDividend{
				ID: "credit", Date: q.Interest.Date, Symbol: "EX", Amount: usd(100)}}
			if _, err := h.PostBrokerageDividend(ctx, div); err == nil {
				t.Fatal("dividend reused interest ID")
			}
			div.Dividend.ID = "div"
			payment, err := h.PostBrokerageDividend(ctx, div)
			check(err)
			if *payment.Account.Holdings[0].CostBasis != usd(100) {
				t.Fatal(payment)
			}
			q2 := q
			q2.Revision = "4"
			q2.Interest.ID = "next"
			q2.Interest.Amount = usd(1)
			d, err = h.PostBrokerageInterest(ctx, q2)
			check(err)
			closed := d.Account
			closed.AsOf = "2026-01-31"
			save(closed, "5", true)
			if target != "" {
				check(h.Close())
				h, err = planning.Open(ctx, target)
				check(err)
			}
			again, err := h.PostBrokerageInterest(ctx, q)
			check(err)
			if !reflect.DeepEqual(again, first) {
				t.Fatal("changed replay", again)
			}
			r := report([]string{"oak", "spruce"}, ordinary.AsOf, "2026-01-31")
			gain, known := r.Household.InvestmentGain.Value()
			if !known || gain != usd(601) || r.Household.RecordedInterestIncome != usd(501) || r.Household.RecordedDividendIncome != usd(100) ||
				r.Household.NetExternalFlow != usd(0) || r.Accounts[0].Performance.RecordedInterestIncome != usd(418) || r.Accounts[1].Performance.RecordedInterestIncome != usd(83) {
				t.Fatal(r)
			}
			if after := report([]string{"oak", "spruce"}, q.Interest.Date, "2026-01-31"); after.Household.RecordedInterestIncome != usd(0) {
				t.Fatal(after)
			}
		})
	}
}

func TestInterestRequiresIdentifiableSettledUSD(t *testing.T) {
	h, err := planning.WithStore(memory.New())
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	ctx := t.Context()
	usd := planning.USDFromCents
	ambiguous := usd(95000)
	for _, c := range []struct {
		id       string
		holdings []planning.InvestmentHolding
	}{
		{"fund", []planning.InvestmentHolding{{Name: "Fund", AssetClass: "cash", Symbol: "MMF", Value: usd(100000)}}},
		{"ambiguous", []planning.InvestmentHolding{{Name: "Cash", AssetClass: "cash", Value: usd(100000), CostBasis: &ambiguous}}},
		{"duplicate", []planning.InvestmentHolding{{Name: "USD A", AssetClass: "cash", Value: usd(40000)}, {Name: "USD B", AssetClass: "cash", Value: usd(60000)}}},
	} {
		a := planning.InvestmentAccount{ID: c.id, Name: c.id, Kind: "brokerage", Owners: []string{"Robin"}, Institution: "Example",
			AsOf: "2026-01-02", Holdings: c.holdings, Balance: planning.KnownBalance(usd(100000))}
		if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{Account: a}); err != nil {
			t.Fatal(err)
		}
		if _, err := h.PostBrokerageInterest(ctx, planning.PostBrokerageInterestRequest{Account: c.id, Revision: "1", Interest: planning.BrokerageInterest{ID: "credit", Date: "2026-01-03", Amount: usd(1)}}); err == nil {
			t.Fatal(c.id)
		}
		unchanged, err := h.InvestmentAccount(ctx, c.id)
		if err != nil || unchanged.Revision != "1" {
			t.Fatal(c.id, unchanged, err)
		}
	}
	for _, body := range []string{`{"id":"p","date":"2026-01-01","amount":{"currency":"EUR","amount":"1.00"}}`, `{"id":"p","date":"2026-01-01","symbol":"FUND","amount":{"currency":"USD","amount":"1.00"}}`} {
		var p planning.BrokerageInterest
		if json.Unmarshal([]byte(body), &p) == nil {
			t.Fatal(body)
		}
	}
}
