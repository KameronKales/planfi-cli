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

func TestExplicitPathPercentilesAndShortfallDistribution(t *testing.T) {
	m := USDFromCents
	path := func(id string, r ...float64) SpendingReturnPath { return SpendingReturnPath{ID: id, EquityReturns: r} }
	run := func(q PathSeverityRequest) PathSeverityResult {
		t.Helper()
		r, err := AssessSpendingPaths(t.Context(), q)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}

	// 1. 0% failure: firstShortfallMonth is nil, unpaidPercentiles are all $0.00.
	r0 := run(PathSeverityRequest{
		StartingBalance: m(10000),
		Withdrawals:     []USD{m(1000), m(1000)},
		Paths:           []SpendingReturnPath{path("a", 0, 0), path("b", .1, 0), path("c", .2, 0)},
	})
	if r0.FailedCount != 0 || r0.FirstShortfallMonth != nil {
		t.Fatalf("expected nil FirstShortfallMonth on 0%% failure, got %+v", r0.FirstShortfallMonth)
	}
	if r0.UnpaidPercentiles != (UnpaidPercentiles{P50: m(0), P90: m(0), P95: m(0)}) {
		t.Fatalf("unexpected 0%% failure unpaidPercentiles: %+v", r0.UnpaidPercentiles)
	}
	// Ending balances: a=$80.00, b=$90.00, c=$100.00 -> nearest-rank n=3: p10=idx0($80), p50=idx1($90), p90=idx2($100).
	if r0.EndingBalancePercentiles != (EndingBalancePercentiles{P10: m(8000), P50: m(9000), P90: m(10000)}) {
		t.Fatalf("unexpected 0%% failure endingBalancePercentiles: %+v", r0.EndingBalancePercentiles)
	}

	// 2. 50% failure (4 paths: 2 funded, 2 failed) with distinct unpaid & ending balances.
	// Using LH (-0.2,+0.25 -> unpaid $2.50, end $0, fail month 2),
	// HL (+0.25,-0.2 -> unpaid $0, end $38.00),
	// LL (-0.2,-0.2 -> unpaid $34.00, end $0, fail month 2),
	// HH (+0.25,+0.25 -> unpaid $0, end $110.00).
	r50 := run(PathSeverityRequest{
		StartingBalance: m(20000),
		Withdrawals:     []USD{m(9000), m(9000)},
		Paths:           []SpendingReturnPath{path("LH", -.2, .25), path("HL", .25, -.2), path("LL", -.2, -.2), path("HH", .25, .25)},
	})
	// Sorted unpaid: [0, 0, 250, 3400] -> n=4: p50=idx1(0), p90=idx3(3400), p95=idx3(3400).
	if r50.UnpaidPercentiles != (UnpaidPercentiles{P50: m(0), P90: m(3400), P95: m(3400)}) {
		t.Fatalf("unexpected 50%% failure unpaidPercentiles: %+v", r50.UnpaidPercentiles)
	}
	// Sorted ending: [0, 0, 3800, 11000] -> n=4: p10=idx0(0), p50=idx1(0), p90=idx3(11000).
	if r50.EndingBalancePercentiles != (EndingBalancePercentiles{P10: m(0), P50: m(0), P90: m(11000)}) {
		t.Fatalf("unexpected 50%% failure endingBalancePercentiles: %+v", r50.EndingBalancePercentiles)
	}
	if r50.FirstShortfallMonth == nil || *r50.FirstShortfallMonth != (ShortfallMonthDistribution{Earliest: 2, P10: 2, Median: 2, Latest: 2}) {
		t.Fatalf("unexpected 50%% failure firstShortfallMonth: %+v", r50.FirstShortfallMonth)
	}

	// 3. 100% failure across months 1, 2, 3, 4, 4 (tied shortfalls) in scrambled input order.
	r100 := run(PathSeverityRequest{
		StartingBalance: m(1000),
		Withdrawals:     []USD{m(1000), m(1000), m(1000), m(1000)},
		Paths: []SpendingReturnPath{
			path("m4a", 2.0, 0, 0, -0.5), // month 1: 3000-1000=2000; m2: 1000; m3: 0; m4: fail
			path("m1", -0.5, 0, 0, 0),    // m1: 500-1000 -> fail month 1
			path("m3", 1.0, 0, -0.5, 0),  // m1: 2000-1000=1000; m2: 0; m3: fail
			path("m4b", 2.0, 0, 0, -0.5), // tied fail month 4
			path("m2", 0.0, -0.5, 0, 0),  // m1: 1000-1000=0; m2: fail
		},
	})
	if r100.FailedCount != 5 || r100.FirstShortfallMonth == nil {
		t.Fatalf("expected 5 failed paths, got %+v", r100)
	}
	// Sorted shortfall months: [1, 2, 3, 4, 4] -> n=5: earliest=1, p10=idx0(1), median=idx2(3), latest=4.
	if *r100.FirstShortfallMonth != (ShortfallMonthDistribution{Earliest: 1, P10: 1, Median: 3, Latest: 4}) {
		t.Fatalf("unexpected 100%% failure firstShortfallMonth: %+v", r100.FirstShortfallMonth)
	}

	// 4. Single-path edge case (failed): all percentiles equal the single path.
	r1 := run(PathSeverityRequest{
		StartingBalance: m(500),
		Withdrawals:     []USD{m(1000)},
		Paths:           []SpendingReturnPath{path("solo", 0)},
	})
	if r1.UnpaidPercentiles != (UnpaidPercentiles{P50: m(500), P90: m(500), P95: m(500)}) ||
		r1.EndingBalancePercentiles != (EndingBalancePercentiles{P10: m(0), P50: m(0), P90: m(0)}) ||
		r1.FirstShortfallMonth == nil ||
		*r1.FirstShortfallMonth != (ShortfallMonthDistribution{Earliest: 1, P10: 1, Median: 1, Latest: 1}) {
		t.Fatalf("unexpected single-path result: %+v", r1)
	}
}
