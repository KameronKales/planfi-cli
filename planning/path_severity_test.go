package planning

import (
	"context"
	"errors"
	"math"
	"reflect"
	"testing"
)

func TestExplicitPathSeverity(t *testing.T) {
	m := USDFromCents
	path := func(id string, r ...float64) SpendingReturnPath { return SpendingReturnPath{ID: id, EquityReturns: r} }
	q := PathSeverityRequest{StartingBalance: m(20000), Withdrawals: []USD{m(9000), m(9000)}, Paths: []SpendingReturnPath{path("LH", -.2, .25), path("HL", .25, -.2)}}
	run := func(q PathSeverityRequest) PathSeverityResult {
		t.Helper()
		r, err := AssessSpendingPaths(t.Context(), q)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	r := run(q)
	if r.PathCount != 2 || r.FundedCount != 1 || r.FailedCount != 1 || r.FundedShare != .5 || r.MeanUnpaidAll != m(125) || r.MeanUnpaidFailed == nil || *r.MeanUnpaidFailed != m(250) || r.WorstUnpaid != m(250) || !reflect.DeepEqual(r.WorstPathIDs, []string{"LH"}) {
		t.Fatal(r)
	}
	q.Paths = append(q.Paths, path("LL", -.2, -.2), path("HH", .25, .25))
	r = run(q)
	if r.PathCount != 4 || r.DistinctReturnSequences != 4 || r.MeanUnpaidAll != m(913) || *r.MeanUnpaidFailed != m(1825) || r.WorstUnpaid != m(3400) || r.FundedShare != .5 || r.Outcomes[2].FirstUnfundedMonth == nil || *r.Outcomes[2].FirstUnfundedMonth != 2 || r.Outcomes[3].EndingBalance != m(11000) {
		t.Fatal(r)
	}
	q.Paths = []SpendingReturnPath{path("A", -.2, -.2), path("B", -.2, -.2)}
	r = run(q)
	if r.DistinctReturnSequences != 1 || r.FailedCount != 2 || r.MeanUnpaidAll != *r.MeanUnpaidFailed || !reflect.DeepEqual(r.WorstPathIDs, []string{"A", "B"}) {
		t.Fatal(r)
	}
	q.Paths = []SpendingReturnPath{path("flat", 0, 0)}
	q.StartingBalance = m(18000)
	r = run(q)
	if r.FundedCount != 1 || r.MeanUnpaidFailed != nil || len(r.WorstPathIDs) != 0 || r.Outcomes[0].EndingBalance != m(0) || r.Outcomes[0].FirstUnfundedMonth != nil {
		t.Fatal(r)
	}
	q.StartingBalance = m(17999)
	r = run(q)
	if r.FundedCount != 0 || r.Outcomes[0].FirstShortfall != m(1) {
		t.Fatal(r)
	}
	q.Paths = []SpendingReturnPath{path("loss", -.004, 0), path("worse", -.006, 0)}
	q.StartingBalance = m(100)
	q.Withdrawals = []USD{m(100), m(0)}
	r = run(q)
	if r.FailedCount != 2 || r.MeanUnpaidAll != m(1) || *r.MeanUnpaidFailed != m(1) {
		t.Fatal(r)
	}
}

func TestExplicitPathAllocationAndInput(t *testing.T) {
	m := USDFromCents
	q := PathSeverityRequest{StartingBalance: m(10000), Withdrawals: []USD{m(0)}, Paths: []SpendingReturnPath{{ID: "mixed", EquityReturns: RealReturns{.1}, BondReturns: RealReturns{-.1}}}, EquityAllocation: new(.5), CashFraction: .2, AnnualFee: 1}
	r, err := AssessSpendingPaths(t.Context(), q)
	if err != nil || r.Outcomes[0].EndingBalance != m(2000) {
		t.Fatal(r, err)
	}
	q.CashFraction = 1
	q.CashAnnualRealReturn = -1
	q.Paths[0].BondReturns = nil
	r, err = AssessSpendingPaths(t.Context(), q)
	if err != nil || r.Outcomes[0].EndingBalance != m(0) {
		t.Fatal(r, err)
	}
	base := func() PathSeverityRequest {
		return PathSeverityRequest{StartingBalance: m(1), Withdrawals: []USD{m(1)}, Paths: []SpendingReturnPath{{ID: "p", EquityReturns: RealReturns{0}}}}
	}
	for _, edit := range []func(*PathSeverityRequest){
		func(q *PathSeverityRequest) { q.Paths = nil }, func(q *PathSeverityRequest) { q.Withdrawals = nil }, func(q *PathSeverityRequest) { q.Paths[0].ID = " " }, func(q *PathSeverityRequest) { q.Paths = append(q.Paths, q.Paths[0]) },
		func(q *PathSeverityRequest) { q.Paths[0].EquityReturns = nil }, func(q *PathSeverityRequest) { q.Paths[0].EquityReturns[0] = math.Inf(1) }, func(q *PathSeverityRequest) { q.Paths[0].EquityReturns[0] = -1.1 },
		func(q *PathSeverityRequest) { q.Paths[0].BondReturns = RealReturns{math.NaN()} }, func(q *PathSeverityRequest) { q.EquityAllocation = new(.4) }, func(q *PathSeverityRequest) { q.Withdrawals[0] = m(-1) },
		func(q *PathSeverityRequest) { q.StartingBalance = m(-1) }, func(q *PathSeverityRequest) { q.CashFraction = 1.01 }, func(q *PathSeverityRequest) { q.AnnualFee = -1 },
	} {
		q := base()
		edit(&q)
		r, err := AssessSpendingPaths(t.Context(), q)
		if err == nil || r.PathCount != 0 {
			t.Fatal(q, r, err)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := AssessSpendingPaths(ctx, base()); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
