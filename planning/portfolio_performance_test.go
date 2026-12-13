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
				requireSQLite(t)
				h, err = planning.Open(ctx, filepath.Join(t.TempDir(), "house.sqlite"))
			}
			if err != nil {
				t.Fatal(err)
			}
			defer h.Close()
			rev := map[string]planning.Revision{}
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
			if e != nil || current.Account.AsOf != end || current.Revision != "4" {
				t.Fatal(current, e)
			}
			history, e := h.InvestmentValuations(ctx, "one")
			if e != nil || len(history) != 4 || history[1].Account.AsOf != mid || history[3].Revision != "4" {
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
			if got.Household.AnnualizedMoneyWeightedReturn == nil {
				t.Fatal(got.Household)
			}
			personal := *got.Household.AnnualizedMoneyWeightedReturn
			if len(got.Flows) != 1 {
				t.Fatal(got.Flows)
			}
			// Transfer the same amount out of one and into two at opening; household gain stays unchanged.
			save("two", start, 0)
			save("two", end, 50000)
			save("one", end, 126000)
			post("transfer", deposit, "one", "two", 50000)
			got = report("one", "two")
			if got.Household.AnnualizedMoneyWeightedReturn == nil || *got.Household.AnnualizedMoneyWeightedReturn != personal {
				t.Fatal("combined personal return changed with internal transfer or missing midperiod valuation", got)
			}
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
			paid := report("one", "two").Household
			expect(paid, 40000, 26000, .21)
			if paid.AnnualizedMoneyWeightedReturn == nil || *paid.AnnualizedMoneyWeightedReturn != personal {
				t.Fatal("closing withdrawal counted twice", paid)
			}
			if _, e := h.PortfolioPerformance(ctx, planning.PortfolioPerformanceRequest{From: start, Through: end, AccountIDs: []string{"one", "one"}}); e == nil {
				t.Fatal("duplicate ID accepted")
			}
		})
	}
}

// Closing corrections and annualization survive re-opening the local household.
func TestPersonalReturnReopened(t *testing.T) {
	requireSQLite(t)
	ctx := t.Context()
	file := filepath.Join(t.TempDir(), "statements.sqlite")
	h, err := planning.Open(ctx, file)
	if err != nil {
		t.Fatal(err)
	}
	account := planning.InvestmentAccount{ID: "bank", Name: "Brokerage", Kind: "brokerage", Institution: "Synthetic", Owners: []string{"Pine"}}
	var revision planning.Revision
	save := func(date string, cents int64) {
		t.Helper()
		account.AsOf = date
		account.Balance = planning.KnownBalance(planning.USDFromCents(cents))
		d, e := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{Account: account, Revision: revision})
		if e != nil {
			t.Fatal(e)
		}
		revision = d.Revision
	}
	save("2025-12-31", 100000)
	save("2026-06-30", 150000)
	save("2026-12-31", 840000)
	_, err = h.SaveInvestmentFlow(ctx, planning.InvestmentFlow{ID: "deposit", Date: "2026-07-01", ToAccount: "bank", Amount: planning.USDFromCents(900000)})
	if err != nil {
		t.Fatal(err)
	}
	if err = h.Close(); err != nil {
		t.Fatal(err)
	}
	h, err = planning.Open(ctx, file)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	req := planning.PortfolioPerformanceRequest{AccountIDs: []string{"bank"}, From: "2025-12-31", Through: "2026-12-31"}
	assertRate := func(want float64) {
		t.Helper()
		r, e := h.PortfolioPerformance(ctx, req)
		if e != nil {
			t.Fatal(e)
		}
		if r.Household.AnnualizedMoneyWeightedReturn == nil || *r.Household.AnnualizedMoneyWeightedReturn != want || *r.Accounts[0].Performance.AnnualizedMoneyWeightedReturn != want {
			t.Fatalf("expected %v, got %+v", want, r)
		}
	}
	assertRate(-.27259227)
	save("2026-12-31", 1000000)
	assertRate(0)
	vals, err := h.InvestmentValuations(ctx, "bank")
	if err != nil || len(vals) != 4 || vals[2].Revision != "3" || vals[3].Revision != "4" {
		t.Fatal(vals, err)
	}
	req.From = "2025-12-30"
	missing, err := h.PortfolioPerformance(ctx, req)
	if err != nil || missing.Household.AnnualizedMoneyWeightedReturn != nil || missing.Household.MoneyWeightedUnavailable == "" {
		t.Fatal(missing, err)
	}
}
