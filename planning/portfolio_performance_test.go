package planning_test

import (
	"path/filepath"
	"testing"

	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/planning"
)

func TestActualPortfolioPerformance(t *testing.T) {
	for _, backend := range []string{"sqlite", "memory"} {
		t.Run(backend, func(t *testing.T) {
			ctx := t.Context()
			var h *planning.Household
			var err error
			if backend == "memory" {
				h, err = planning.WithStore(memory.New())
			} else {
				h, err = planning.Open(ctx, filepath.Join(t.TempDir(), "house.sqlite"))
			}
			if err != nil {
				t.Fatal(err)
			}
			defer h.Close()
			rev := map[string]int64{}
			save := func(id, date string, cents int64) {
				t.Helper()
				a := planning.InvestmentAccount{ID: id, Name: id, Kind: "brokerage", Institution: "Synthetic", Owners: []string{"Birch"}, AsOf: date, Balance: planning.KnownBalance(planning.USDFromCents(cents))}
				d, e := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{Account: a, Revision: rev[id]})
				if e != nil {
					t.Fatal(e)
				}
				rev[id] = d.Revision
			}
			const start, mid, deposit, end = "2025-12-31", "2026-01-31", "2026-02-01", "2026-02-28"
			save("one", start, 100000)
			save("one", mid, 109999)
			save("one", end, 176000)
			save("one", mid, 110000)
			current, e := h.InvestmentAccount(ctx, "one")
			if e != nil || current.Account.AsOf != end || current.Revision != 4 {
				t.Fatal(current, e)
			}
			history, e := h.InvestmentValuations(ctx, "one")
			if e != nil || len(history) != 4 || history[1].Account.AsOf != mid || history[3].Revision != 4 {
				t.Fatalf("history: %+v %v", history, e)
			}
			post := func(id, date, from, to string, cents int64) planning.InvestmentFlow {
				t.Helper()
				f := planning.InvestmentFlow{ID: id, Date: date, FromAccount: from, ToAccount: to, Amount: planning.USDFromCents(cents)}
				if _, e := h.SaveInvestmentFlow(ctx, f); e != nil {
					t.Fatal(e)
				}
				return f
			}
			f := post("deposit", deposit, "", "one", 50000)
			if _, e := h.SaveInvestmentFlow(ctx, f); e != nil {
				t.Fatal(e)
			}
			f.Amount = planning.USDFromCents(99)
			if _, e := h.SaveInvestmentFlow(ctx, f); e == nil {
				t.Fatal("conflicting flow accepted")
			}
			report := func(ids ...string) planning.PortfolioPerformanceResult {
				t.Helper()
				r, e := h.PortfolioPerformance(ctx, planning.PortfolioPerformanceRequest{From: start, Through: end, AccountIDs: ids})
				if e != nil {
					t.Fatal(e)
				}
				return r
			}
			got := report("one")
			expect := func(r planning.InvestmentPerformance, flow, gain int64, rate float64) {
				t.Helper()
				g, k := r.InvestmentGain.Value()
				if !k || g.Cents() != gain || r.NetExternalFlow.Cents() != flow || r.TimeWeightedReturn == nil || *r.TimeWeightedReturn != rate {
					t.Fatalf("unexpected return %+v", r)
				}
			}
			expect(got.Household, 50000, 26000, .21)
			if len(got.Flows) != 1 {
				t.Fatal(got.Flows)
			}
			// Transfer the same amount out of one and into two at opening; household gain stays unchanged.
			save("two", start, 0)
			save("two", end, 50000)
			save("one", end, 126000)
			post("transfer", deposit, "one", "two", 50000)
			got = report("one", "two")
			if got.Household.TimeWeightedReturn != nil || got.Household.Unavailable == "" {
				t.Fatal("missing boundary accepted")
			}
			save("two", mid, 0)
			got = report("one", "two")
			expect(got.Household, 50000, 26000, .21)
			if got.Accounts[0].Performance.NetExternalFlow.Cents() != 0 || got.Accounts[1].Performance.NetExternalFlow.Cents() != 50000 {
				t.Fatal(got.Accounts)
			}
			// External withdrawal at final close reduces closing assets, preserving the measured return.
			post("payout", end, "one", "", 10000)
			save("one", end, 116000)
			expect(report("one", "two").Household, 40000, 26000, .21)
			if _, e := h.PortfolioPerformance(ctx, planning.PortfolioPerformanceRequest{From: start, Through: end, AccountIDs: []string{"one", "one"}}); e == nil {
				t.Fatal("duplicate ID accepted")
			}
		})
	}
}
