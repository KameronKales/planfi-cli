package planning

import (
	"context"
	"errors"
	"reflect"
	"testing"
)

func TestSeededSpendingPaths(t *testing.T) {
	m := USDFromCents
	q := SeededSpendingRequest{StartingBalance: m(20000), Withdrawals: []USD{m(9000), m(9000)}, Seed: 47, PathCount: 4, History: &MonthlyReturnHistory{Source: "Synthetic paired months", FirstMonth: "2000-01", EquityReturns: RealReturns{-.2, .25}, BondReturns: RealReturns{.2, -.25}}}
	run := func(q SeededSpendingRequest) SeededSpendingResult {
		t.Helper()
		r, err := SimulateSpendingPaths(t.Context(), q)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	base := run(q)
	if !reflect.DeepEqual(base, run(q)) || base.Assessment.WorstUnpaid != m(3400) || base.Assessment.MeanUnpaidAll != m(913) || base.Assessment.FundedCount != 2 || base.Assessment.DistinctReturnSequences != 4 {
		t.Fatal(base)
	}
	// Compare each drawn pair to an independently worked month-end ledger.
	for i, want := range []struct {
		dates          []string
		ending, unpaid int64
	}{
		{[]string{"2000-01", "2000-01"}, 0, 3400}, {[]string{"2000-01", "2000-02"}, 0, 250}, {[]string{"2000-02", "2000-01"}, 3800, 0}, {[]string{"2000-02", "2000-02"}, 11000, 0},
	} {
		row := base.Assessment.Outcomes[i]
		if base.Draws[i].ID != row.ID || !reflect.DeepEqual(base.Draws[i].BlockStartMonths, want.dates) || row.EndingBalance != m(want.ending) || row.TotalUnpaid != m(want.unpaid) {
			t.Fatalf("%v %v", base.Draws[i], row)
		}
	}
	q.Seed = 0
	changed := run(q)
	if changed.Assessment.FundedCount != 3 || changed.Assessment.WorstUnpaid != m(250) || reflect.DeepEqual(changed.Draws, base.Draws) {
		t.Fatal(changed)
	}
	q.Seed = 47
	q.EquityAllocation = new(.5)
	for _, row := range run(q).Assessment.Outcomes {
		if row.EndingBalance != m(2000) || !row.Funded {
			t.Fatal(row)
		}
	}
	q.EquityAllocation = nil
	q.BlockMonths = new(2)
	block := run(q)
	if block.Assessment.DistinctReturnSequences != 1 || block.Assessment.WorstUnpaid != m(250) || block.Assessment.FundedCount != 0 {
		t.Fatal(block)
	}
	q.Withdrawals = append(q.Withdrawals, m(100))
	for _, d := range run(q).Draws {
		if !reflect.DeepEqual(d.BlockStartMonths, []string{"2000-01", "2000-01"}) {
			t.Fatal(d)
		}
	}
	q.History = nil
	if r := run(q); r.History.Months < 1000 || r.History.FirstMonth != "1871-01" || len(r.History.ReturnsSHA256) != 64 {
		t.Fatal(r.History)
	}
}

func TestSeededSpendingLimits(t *testing.T) {
	q := SeededSpendingRequest{StartingBalance: USDFromCents(100), Withdrawals: []USD{USDFromCents(1)}, Seed: 0, PathCount: 1}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := SimulateSpendingPaths(ctx, q); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	for _, edit := range []func(*SeededSpendingRequest){
		func(q *SeededSpendingRequest) { q.PathCount = 0 }, func(q *SeededSpendingRequest) { q.PathCount = 10001 },
		func(q *SeededSpendingRequest) { q.Withdrawals = make([]USD, 101); q.PathCount = 10000 },
		func(q *SeededSpendingRequest) { q.BlockMonths = new(0) }, func(q *SeededSpendingRequest) { q.BlockMonths = new(2) },
		func(q *SeededSpendingRequest) { q.History.FirstMonth = "2026-13" }, func(q *SeededSpendingRequest) { q.History.Source = "" },
		func(q *SeededSpendingRequest) { q.History.EquityReturns = nil }, func(q *SeededSpendingRequest) { q.EquityAllocation = new(.5) },
		func(q *SeededSpendingRequest) { q.History.EquityReturns[0] = -1.01 }, func(q *SeededSpendingRequest) { q.Withdrawals = nil },
		func(q *SeededSpendingRequest) {
			q.History.FirstMonth = "9999-12"
			q.History.EquityReturns = RealReturns{0, 0}
		},
	} {
		test := q
		test.History = &MonthlyReturnHistory{Source: "Test", FirstMonth: "2000-01", EquityReturns: RealReturns{0}}
		edit(&test)
		r, err := SimulateSpendingPaths(t.Context(), test)
		if err == nil || len(r.Draws) > 0 {
			t.Fatal(test, r, err)
		}
	}
}
