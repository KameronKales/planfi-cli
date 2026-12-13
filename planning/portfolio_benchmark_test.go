package planning_test

import (
	"math"
	"reflect"
	"testing"

	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/planning"
)

func TestPortfolioBenchmark(t *testing.T) {
	h, err := planning.WithStore(memory.New())
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	ctx := t.Context()
	const start, end = "2021-01-14", "2021-01-15"
	account := planning.InvestmentAccount{ID: "retirement", Name: "Retirement", Institution: "Example", Owners: []string{"Robin"}, Kind: "brokerage", AsOf: start, Balance: planning.KnownBalance(planning.USDFromCents(0))}
	save := func(rev planning.Revision) {
		t.Helper()
		if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{Account: account, Revision: rev}); err != nil {
			t.Fatal(err)
		}
	}
	save("")
	q := planning.PortfolioPerformanceRequest{From: start, Through: end, AccountIDs: []string{account.ID}}
	b := planning.PortfolioBenchmark{Name: "Share 1", Source: "Published closes", Currency: "USD", Basis: "price", Observations: []planning.BenchmarkObservation{{Date: end, Level: 15.05}, {Date: start, Level: 15.21}}}
	run := func() planning.PortfolioPerformanceResult {
		t.Helper()
		r, e := h.PortfolioPerformance(ctx, q)
		if e != nil {
			t.Fatal(e)
		}
		return r
	}
	wantRate := func(got *float64, want float64) {
		t.Helper()
		if got == nil || math.Abs(*got-want) > 1e-10 {
			t.Fatalf("return %v, want %.12f", got, want)
		}
	}
	q.Benchmark = &b
	r := run()
	wantRate(r.Benchmark.Return, -.01051939513477975)
	if r.Benchmark.ActiveReturnPoints != nil || r.Benchmark.HouseholdUnavailable == "" {
		t.Fatal(r)
	}
	account.AsOf = end
	save("1")
	if run().Benchmark.HouseholdUnavailable != "no invested capital in this reporting period" {
		t.Fatal("zero capital accepted")
	}
	account.Balance = planning.KnownBalance(planning.USDFromCents(15050))
	save("2")
	if _, err = h.SaveInvestmentFlow(ctx, planning.InvestmentFlow{ID: "purchase", Date: end, ToAccount: account.ID, Amount: planning.USDFromCents(15300)}); err != nil {
		t.Fatal(err)
	}
	r = run()
	wantRate(r.Household.TimeWeightedReturn, -.01633986928104575)
	wantRate(r.Benchmark.DifferenceToPriceIndexPoints, -.5820474146266)
	if r.Benchmark.ActiveReturnPoints != nil || r.Benchmark.HouseholdUnavailable != "" || r.Benchmark.Opening.Date != start || r.Benchmark.Closing.Date != end {
		t.Fatal(r.Benchmark)
	}
	b.Basis = "total_return"
	r = run()
	wantRate(r.Benchmark.ActiveReturnPoints, -.5820474146266)
	if r.Benchmark.DifferenceToPriceIndexPoints != nil {
		t.Fatal(r.Benchmark)
	}
	b.Observations = b.Observations[:1]
	r = run()
	if !reflect.DeepEqual(r.Benchmark.MissingDates, []string{start}) || r.Benchmark.Return != nil || r.Benchmark.Closing == nil || r.Household.TimeWeightedReturn == nil {
		t.Fatal(r)
	}
	b.Observations = nil
	r = run()
	if !reflect.DeepEqual(r.Benchmark.MissingDates, []string{start, end}) {
		t.Fatal(r)
	}
	q.Benchmark = nil
	legacy := run()
	if legacy.Benchmark != nil || !reflect.DeepEqual(legacy.Household, r.Household) {
		t.Fatal(legacy)
	}
	for _, v := range []planning.PortfolioBenchmark{
		{}, {Name: "x", Currency: "USD", Basis: "price"},
		{Name: "x", Source: "dataset", Currency: "EUR", Basis: "price"},
		{Name: "x", Source: "dataset", Currency: "USD", Basis: "other"},
	} {
		q.Benchmark = &v
		if _, e := h.PortfolioPerformance(ctx, q); e == nil {
			t.Fatal("accepted", v)
		}
	}
	for _, obs := range [][]planning.BenchmarkObservation{
		{{Date: start, Level: 0}}, {{Date: start, Level: math.Inf(1)}}, {{Date: "2021-02-30", Level: 1}},
		{{Date: start, Level: 1}, {Date: start, Level: 2}}, {{Date: start, Level: math.SmallestNonzeroFloat64}, {Date: end, Level: math.MaxFloat64}},
	} {
		b.Observations = obs
		q.Benchmark = &b
		if _, e := h.PortfolioPerformance(ctx, q); e == nil {
			t.Fatal("accepted", obs)
		}
	}
}
