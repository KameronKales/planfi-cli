package planning_test

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/planning"
)

func mustUSD(t *testing.T, s string) planning.USD {
	t.Helper()
	v, err := planning.ParseUSD(s)
	if err != nil {
		t.Fatal(s, err)
	}
	return v
}

func assertPaidOffStrategy(t *testing.T, name string, got planning.DebtPayoffStrategyResult, months int, debtFreeMonth, totalInterest string, savedInterest *string, savedMonths *int, wantMilestones []planning.DebtPayoffMilestone) {
	t.Helper()
	if got.Status != planning.DebtPayoffPaidOff {
		t.Fatalf("%s: status = %q, want paid_off", name, got.Status)
	}
	if got.MonthsSimulated != months {
		t.Fatalf("%s: monthsSimulated = %d, want %d", name, got.MonthsSimulated, months)
	}
	if got.MonthsToDebtFree == nil || *got.MonthsToDebtFree != months {
		t.Fatalf("%s: monthsToDebtFree = %v, want %d", name, got.MonthsToDebtFree, months)
	}
	if got.DebtFreeMonth == nil || *got.DebtFreeMonth != debtFreeMonth {
		t.Fatalf("%s: debtFreeMonth = %v, want %q", name, got.DebtFreeMonth, debtFreeMonth)
	}
	if got.TotalInterestPaid == nil || got.TotalInterestPaid.String() != totalInterest {
		t.Fatalf("%s: totalInterestPaid = %v, want %q", name, got.TotalInterestPaid, totalInterest)
	}
	if savedInterest == nil {
		if got.InterestSavedVsBaseline != nil {
			t.Fatalf("%s: interestSavedVsBaseline = %v, want nil", name, got.InterestSavedVsBaseline)
		}
	} else if got.InterestSavedVsBaseline == nil || got.InterestSavedVsBaseline.String() != *savedInterest {
		t.Fatalf("%s: interestSavedVsBaseline = %v, want %q", name, got.InterestSavedVsBaseline, *savedInterest)
	}
	if savedMonths == nil {
		if got.MonthsSavedVsBaseline != nil {
			t.Fatalf("%s: monthsSavedVsBaseline = %v, want nil", name, got.MonthsSavedVsBaseline)
		}
	} else if got.MonthsSavedVsBaseline == nil || *got.MonthsSavedVsBaseline != *savedMonths {
		t.Fatalf("%s: monthsSavedVsBaseline = %v, want %d", name, got.MonthsSavedVsBaseline, *savedMonths)
	}
	if got.RemainingLoanIDs == nil || len(got.RemainingLoanIDs) != 0 {
		t.Fatalf("%s: remainingLoanIds = %#v, want non-nil empty slice", name, got.RemainingLoanIDs)
	}
	if !reflect.DeepEqual(got.Milestones, wantMilestones) {
		t.Fatalf("%s: milestones =\n  %#v\nwant\n  %#v", name, got.Milestones, wantMilestones)
	}
}

func assertIncompleteStrategy(t *testing.T, name string, got planning.DebtPayoffStrategyResult, wantStatus planning.DebtPayoffStatus, monthsSimulated int, wantRemaining []string, wantMilestones []planning.DebtPayoffMilestone) {
	t.Helper()
	if got.Status != wantStatus {
		t.Fatalf("%s: status = %q, want %q", name, got.Status, wantStatus)
	}
	if got.MonthsSimulated != monthsSimulated {
		t.Fatalf("%s: monthsSimulated = %d, want %d", name, got.MonthsSimulated, monthsSimulated)
	}
	if got.MonthsToDebtFree != nil || got.DebtFreeMonth != nil || got.TotalInterestPaid != nil || got.InterestSavedVsBaseline != nil || got.MonthsSavedVsBaseline != nil {
		t.Fatalf("%s: incomplete strategy must emit nil lifetime/savings fields: %+v", name, got)
	}
	if !reflect.DeepEqual(got.RemainingLoanIDs, wantRemaining) {
		t.Fatalf("%s: remainingLoanIds = %#v, want %#v", name, got.RemainingLoanIDs, wantRemaining)
	}
	if got.Milestones == nil {
		t.Fatalf("%s: milestones must be non-nil slice", name)
	}
	if !reflect.DeepEqual(got.Milestones, wantMilestones) {
		t.Fatalf("%s: milestones = %#v, want %#v", name, got.Milestones, wantMilestones)
	}
}

func TestCompareDebtPayoffAC1ReferenceAndParity(t *testing.T) {
	ctx := t.Context()
	h, err := planning.WithStore(memory.New())
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()

	if _, err := h.SaveLenderLoan(ctx, planning.LenderLoan{
		ID:        "card-high",
		Date:      "2026-01-01",
		Principal: mustUSD(t, "5000.00"),
	}); err != nil {
		t.Fatal(err)
	}

	mixedReq := planning.CompareDebtPayoffRequest{
		AsOf:                "2026-01-31",
		ExtraMonthlyPayment: mustUSD(t, "200.00"),
		SavedLoans: []planning.SavedDebtPayoffSelection{
			{LoanID: "card-high", APR: new(0.24), MinPayment: new(mustUSD(t, "150.00"))},
		},
		InlineLoans: []planning.InlineDebtPayoffLoan{
			{ID: "auto-small", Balance: mustUSD(t, "2000.00"), APR: 0.06, MinPayment: mustUSD(t, "100.00")},
		},
	}
	mixedReport, err := h.CompareDebtPayoff(ctx, mixedReq)
	if err != nil {
		t.Fatal(err)
	}

	inlineReq := planning.CompareDebtPayoffRequest{
		AsOf:                "2026-01-31",
		ExtraMonthlyPayment: mustUSD(t, "200.00"),
		InlineLoans: []planning.InlineDebtPayoffLoan{
			{ID: "card-high", Balance: mustUSD(t, "5000.00"), APR: 0.24, MinPayment: mustUSD(t, "150.00")},
			{ID: "auto-small", Balance: mustUSD(t, "2000.00"), APR: 0.06, MinPayment: mustUSD(t, "100.00")},
		},
	}
	inlineReport, err := planning.CompareDebtPayoff(ctx, inlineReq)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(mixedReport, inlineReport) {
		t.Fatalf("saved+inline report differs from standalone inline report:\n  saved:  %+v\n  inline: %+v", mixedReport, inlineReport)
	}
	if mixedReport.AsOf != "2026-01-31" {
		t.Fatalf("asOf = %q, want 2026-01-31", mixedReport.AsOf)
	}

	zeroStr, avSave, sbSave := "0.00", "2378.42", "2127.31"
	zeroMo, avMo, sbMo := 0, 38, 37
	assertPaidOffStrategy(t, "baseline", mixedReport.Baseline, 56, "2030-09", "3434.68", &zeroStr, &zeroMo, []planning.DebtPayoffMilestone{
		{LoanID: "auto-small", Month: 22, PayoffMonth: "2027-11", InterestPaid: mustUSD(t, "112.51"), MonthlyMinimumFreed: mustUSD(t, "100.00")},
		{LoanID: "card-high", Month: 56, PayoffMonth: "2030-09", InterestPaid: mustUSD(t, "3322.17"), MonthlyMinimumFreed: mustUSD(t, "150.00")},
	})
	assertPaidOffStrategy(t, "avalanche", mixedReport.Avalanche, 18, "2027-07", "1056.26", &avSave, &avMo, []planning.DebtPayoffMilestone{
		{LoanID: "card-high", Month: 17, PayoffMonth: "2027-06", InterestPaid: mustUSD(t, "946.99"), MonthlyMinimumFreed: mustUSD(t, "150.00")},
		{LoanID: "auto-small", Month: 18, PayoffMonth: "2027-07", InterestPaid: mustUSD(t, "109.27"), MonthlyMinimumFreed: mustUSD(t, "100.00")},
	})
	assertPaidOffStrategy(t, "snowball", mixedReport.Snowball, 19, "2027-08", "1307.37", &sbSave, &sbMo, []planning.DebtPayoffMilestone{
		{LoanID: "auto-small", Month: 7, PayoffMonth: "2026-08", InterestPaid: mustUSD(t, "39.30"), MonthlyMinimumFreed: mustUSD(t, "100.00")},
		{LoanID: "card-high", Month: 19, PayoffMonth: "2027-08", InterestPaid: mustUSD(t, "1268.07"), MonthlyMinimumFreed: mustUSD(t, "150.00")},
	})

	// Standalone CompareDebtPayoff rejects savedLoans explicitly.
	if _, err := planning.CompareDebtPayoff(ctx, mixedReq); !errors.Is(err, planning.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for standalone savedLoans, got %v", err)
	} else if ptr, ok := planning.InputPointer(err); !ok || ptr != "/savedLoans" {
		t.Fatalf("expected pointer /savedLoans, got %q (%v)", ptr, ok)
	}
}

func TestCompareDebtPayoffAC2PrecisionPriorityAndCalendar(t *testing.T) {
	ctx := t.Context()

	// 1. Half-cent rounding boundary at 12% APR: $0.49 -> $0.00, $0.50 -> $0.01;
	// simultaneous payoff in February preserves lexical ID ordering for both month-end and mid-month closes.
	for _, asOf := range []string{"2026-01-31", "2026-01-15"} {
		report, err := planning.CompareDebtPayoff(ctx, planning.CompareDebtPayoffRequest{
			AsOf:                asOf,
			ExtraMonthlyPayment: mustUSD(t, "0.00"),
			InlineLoans: []planning.InlineDebtPayoffLoan{
				{ID: "z-half", Balance: mustUSD(t, "0.50"), APR: 0.12, MinPayment: mustUSD(t, "1.00")},
				{ID: "a-under", Balance: mustUSD(t, "0.49"), APR: 0.12, MinPayment: mustUSD(t, "1.00")},
			},
		})
		if err != nil {
			t.Fatal(asOf, err)
		}
		zeroStr := "0.00"
		zeroMo := 0
		wantMilestones := []planning.DebtPayoffMilestone{
			{LoanID: "a-under", Month: 1, PayoffMonth: "2026-02", InterestPaid: mustUSD(t, "0.00"), MonthlyMinimumFreed: mustUSD(t, "1.00")},
			{LoanID: "z-half", Month: 1, PayoffMonth: "2026-02", InterestPaid: mustUSD(t, "0.01"), MonthlyMinimumFreed: mustUSD(t, "1.00")},
		}
		assertPaidOffStrategy(t, "baseline-"+asOf, report.Baseline, 1, "2026-02", "0.01", &zeroStr, &zeroMo, wantMilestones)
		assertPaidOffStrategy(t, "avalanche-"+asOf, report.Avalanche, 1, "2026-02", "0.01", &zeroStr, &zeroMo, wantMilestones)
		assertPaidOffStrategy(t, "snowball-"+asOf, report.Snowball, 1, "2026-02", "0.01", &zeroStr, &zeroMo, wantMilestones)
	}

	// 2. Identical $10 loans at 0%, $1 minima, $9 extra: "a" retires month 1, "b" month 2;
	// reversing input order yields identical report, and zero interest is explicitly present.
	ab, err := planning.CompareDebtPayoff(ctx, planning.CompareDebtPayoffRequest{
		AsOf:                "2026-01-31",
		ExtraMonthlyPayment: mustUSD(t, "9.00"),
		InlineLoans: []planning.InlineDebtPayoffLoan{
			{ID: "a", Balance: mustUSD(t, "10.00"), APR: 0, MinPayment: mustUSD(t, "1.00")},
			{ID: "b", Balance: mustUSD(t, "10.00"), APR: 0, MinPayment: mustUSD(t, "1.00")},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	ba, err := planning.CompareDebtPayoff(ctx, planning.CompareDebtPayoffRequest{
		AsOf:                "2026-01-31",
		ExtraMonthlyPayment: mustUSD(t, "9.00"),
		InlineLoans: []planning.InlineDebtPayoffLoan{
			{ID: "b", Balance: mustUSD(t, "10.00"), APR: 0, MinPayment: mustUSD(t, "1.00")},
			{ID: "a", Balance: mustUSD(t, "10.00"), APR: 0, MinPayment: mustUSD(t, "1.00")},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(ab, ba) {
		t.Fatalf("input order changed result:\n  ab: %+v\n  ba: %+v", ab, ba)
	}
	zeroStr := "0.00"
	save8 := 8
	wantAccel := []planning.DebtPayoffMilestone{
		{LoanID: "a", Month: 1, PayoffMonth: "2026-02", InterestPaid: mustUSD(t, "0.00"), MonthlyMinimumFreed: mustUSD(t, "1.00")},
		{LoanID: "b", Month: 2, PayoffMonth: "2026-03", InterestPaid: mustUSD(t, "0.00"), MonthlyMinimumFreed: mustUSD(t, "1.00")},
	}
	assertPaidOffStrategy(t, "avalanche-tie", ab.Avalanche, 2, "2026-03", "0.00", &zeroStr, &save8, wantAccel)
	assertPaidOffStrategy(t, "snowball-tie", ab.Snowball, 2, "2026-03", "0.00", &zeroStr, &save8, wantAccel)
	// Verify JSON encodes explicit numeric zero and "0.00".
	rawJSON, err := json.Marshal(ab)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(rawJSON), `"totalInterestPaid":{"currency":"USD","amount":"0.00"}`) ||
		!strings.Contains(string(rawJSON), `"monthsSavedVsBaseline":0`) {
		t.Fatalf("expected explicit zero money and integer in JSON: %s", rawJSON)
	}

	// 3. Equal APR tie-breaker (Avalanche) uses post-minimum balance:
	// "a-big-open" opens at $100 @ 12% with $80 min (post-min $21.00);
	// "b-small-open" opens at $50 @ 12% with $10 min (post-min $40.50).
	// With $21.00 extra, Avalanche prefers smaller post-min balance ("a-big-open") even though it had a larger opening balance.
	equalAPR, err := planning.CompareDebtPayoff(ctx, planning.CompareDebtPayoffRequest{
		AsOf:                "2026-01-31",
		ExtraMonthlyPayment: mustUSD(t, "21.00"),
		InlineLoans: []planning.InlineDebtPayoffLoan{
			{ID: "b-small-open", Balance: mustUSD(t, "50.00"), APR: 0.12, MinPayment: mustUSD(t, "10.00")},
			{ID: "a-big-open", Balance: mustUSD(t, "100.00"), APR: 0.12, MinPayment: mustUSD(t, "80.00")},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if equalAPR.Avalanche.Milestones[0].LoanID != "a-big-open" || equalAPR.Avalanche.Milestones[0].Month != 1 {
		t.Fatalf("avalanche equal-APR tie-breaker failed: %+v", equalAPR.Avalanche.Milestones)
	}

	// 4. Equal post-minimum balance tie-breaker (Snowball) prefers higher APR even when lexically later:
	// "a-low" ($100 @ 0%, $10 min -> post-min $90.00) vs "z-high" ($100 @ 12%, $11 min -> post-min $90.00), $90 extra.
	equalPostMin, err := planning.CompareDebtPayoff(ctx, planning.CompareDebtPayoffRequest{
		AsOf:                "2026-01-31",
		ExtraMonthlyPayment: mustUSD(t, "90.00"),
		InlineLoans: []planning.InlineDebtPayoffLoan{
			{ID: "a-low", Balance: mustUSD(t, "100.00"), APR: 0, MinPayment: mustUSD(t, "10.00")},
			{ID: "z-high", Balance: mustUSD(t, "100.00"), APR: 0.12, MinPayment: mustUSD(t, "11.00")},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if equalPostMin.Snowball.Milestones[0].LoanID != "z-high" || equalPostMin.Snowball.Milestones[0].Month != 1 {
		t.Fatalf("snowball equal-balance tie-breaker must prefer higher APR: %+v", equalPostMin.Snowball.Milestones)
	}
	if equalPostMin.Snowball.Milestones[1].LoanID != "a-low" || equalPostMin.Snowball.Milestones[1].Month != 2 {
		t.Fatalf("unexpected second milestone: %+v", equalPostMin.Snowball.Milestones)
	}
}

func TestCompareDebtPayoffAC3BoundariesAndNulls(t *testing.T) {
	ctx := t.Context()

	// 1. $100 @ 12%, $1 min, $0 extra -> all strategies insufficient_payment at month 0.
	r1, err := planning.CompareDebtPayoff(ctx, planning.CompareDebtPayoffRequest{
		AsOf:                "2026-01-31",
		ExtraMonthlyPayment: mustUSD(t, "0.00"),
		InlineLoans: []planning.InlineDebtPayoffLoan{
			{ID: "solo", Balance: mustUSD(t, "100.00"), APR: 0.12, MinPayment: mustUSD(t, "1.00")},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	assertIncompleteStrategy(t, "r1-baseline", r1.Baseline, planning.DebtPayoffInsufficientPayment, 0, []string{"solo"}, []planning.DebtPayoffMilestone{})
	assertIncompleteStrategy(t, "r1-avalanche", r1.Avalanche, planning.DebtPayoffInsufficientPayment, 0, []string{"solo"}, []planning.DebtPayoffMilestone{})
	assertIncompleteStrategy(t, "r1-snowball", r1.Snowball, planning.DebtPayoffInsufficientPayment, 0, []string{"solo"}, []planning.DebtPayoffMilestone{})

	// 2. Adding $1 extra: baseline infeasible at month 0, pooled strategies retire in month 70 ($39.36), null savings.
	r2, err := planning.CompareDebtPayoff(ctx, planning.CompareDebtPayoffRequest{
		AsOf:                "2026-01-31",
		ExtraMonthlyPayment: mustUSD(t, "1.00"),
		InlineLoans: []planning.InlineDebtPayoffLoan{
			{ID: "solo", Balance: mustUSD(t, "100.00"), APR: 0.12, MinPayment: mustUSD(t, "1.00")},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	assertIncompleteStrategy(t, "r2-baseline", r2.Baseline, planning.DebtPayoffInsufficientPayment, 0, []string{"solo"}, []planning.DebtPayoffMilestone{})
	wantR2 := []planning.DebtPayoffMilestone{
		{LoanID: "solo", Month: 70, PayoffMonth: "2031-11", InterestPaid: mustUSD(t, "39.36"), MonthlyMinimumFreed: mustUSD(t, "1.00")},
	}
	assertPaidOffStrategy(t, "r2-avalanche", r2.Avalanche, 70, "2031-11", "39.36", nil, nil, wantR2)
	assertPaidOffStrategy(t, "r2-snowball", r2.Snowball, 70, "2031-11", "39.36", nil, nil, wantR2)

	// 3. Two $100 @ 12% loans with $0.80 minima and $0.10 extra -> stop immediately at month 0.
	r3, err := planning.CompareDebtPayoff(ctx, planning.CompareDebtPayoffRequest{
		AsOf:                "2026-01-31",
		ExtraMonthlyPayment: mustUSD(t, "0.10"),
		InlineLoans: []planning.InlineDebtPayoffLoan{
			{ID: "loan-b", Balance: mustUSD(t, "100.00"), APR: 0.12, MinPayment: mustUSD(t, "0.80")},
			{ID: "loan-a", Balance: mustUSD(t, "100.00"), APR: 0.12, MinPayment: mustUSD(t, "0.80")},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	assertIncompleteStrategy(t, "r3-baseline", r3.Baseline, planning.DebtPayoffInsufficientPayment, 0, []string{"loan-a", "loan-b"}, []planning.DebtPayoffMilestone{})
	assertIncompleteStrategy(t, "r3-avalanche", r3.Avalanche, planning.DebtPayoffInsufficientPayment, 0, []string{"loan-a", "loan-b"}, []planning.DebtPayoffMilestone{})
	assertIncompleteStrategy(t, "r3-snowball", r3.Snowball, planning.DebtPayoffInsufficientPayment, 0, []string{"loan-a", "loan-b"}, []planning.DebtPayoffMilestone{})

	// 4. Aggregate-deficit counterexample: $1 @ 60% ($1.03 min) + $100 @ 12% ($0.01 min), $0 extra.
	// First interest bill is $1.05 > $1.04 budget, yet both pooled strategies retire first loan in month 2 and portfolio in month 359 ($272.10).
	r4, err := planning.CompareDebtPayoff(ctx, planning.CompareDebtPayoffRequest{
		AsOf:                "2026-01-31",
		ExtraMonthlyPayment: mustUSD(t, "0.00"),
		InlineLoans: []planning.InlineDebtPayoffLoan{
			{ID: "small", Balance: mustUSD(t, "1.00"), APR: 0.60, MinPayment: mustUSD(t, "1.03")},
			{ID: "large", Balance: mustUSD(t, "100.00"), APR: 0.12, MinPayment: mustUSD(t, "0.01")},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	assertIncompleteStrategy(t, "r4-baseline", r4.Baseline, planning.DebtPayoffInsufficientPayment, 0, []string{"large", "small"}, []planning.DebtPayoffMilestone{})
	wantR4 := []planning.DebtPayoffMilestone{
		{LoanID: "small", Month: 2, PayoffMonth: "2026-03", InterestPaid: mustUSD(t, "0.05"), MonthlyMinimumFreed: mustUSD(t, "1.03")},
		{LoanID: "large", Month: 359, PayoffMonth: "2055-12", InterestPaid: mustUSD(t, "272.05"), MonthlyMinimumFreed: mustUSD(t, "0.01")},
	}
	assertPaidOffStrategy(t, "r4-avalanche", r4.Avalanche, 359, "2055-12", "272.10", nil, nil, wantR4)
	assertPaidOffStrategy(t, "r4-snowball", r4.Snowball, 359, "2055-12", "272.10", nil, nil, wantR4)

	// 5. Horizon boundary: 0% APR, $1.00 min: $1,200.00 retires in month 1,200; $1,200.01 exceeds horizon.
	r5OK, err := planning.CompareDebtPayoff(ctx, planning.CompareDebtPayoffRequest{
		AsOf:                "2026-01-31",
		ExtraMonthlyPayment: mustUSD(t, "0.00"),
		InlineLoans: []planning.InlineDebtPayoffLoan{
			{ID: "exact", Balance: mustUSD(t, "1200.00"), APR: 0, MinPayment: mustUSD(t, "1.00")},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	zeroStr := "0.00"
	zeroMo := 0
	wantExact := []planning.DebtPayoffMilestone{
		{LoanID: "exact", Month: 1200, PayoffMonth: "2126-01", InterestPaid: mustUSD(t, "0.00"), MonthlyMinimumFreed: mustUSD(t, "1.00")},
	}
	assertPaidOffStrategy(t, "r5-exact-baseline", r5OK.Baseline, 1200, "2126-01", "0.00", &zeroStr, &zeroMo, wantExact)
	assertPaidOffStrategy(t, "r5-exact-avalanche", r5OK.Avalanche, 1200, "2126-01", "0.00", &zeroStr, &zeroMo, wantExact)

	r5Over, err := planning.CompareDebtPayoff(ctx, planning.CompareDebtPayoffRequest{
		AsOf:                "2026-01-31",
		ExtraMonthlyPayment: mustUSD(t, "0.00"),
		InlineLoans: []planning.InlineDebtPayoffLoan{
			{ID: "over", Balance: mustUSD(t, "1200.01"), APR: 0, MinPayment: mustUSD(t, "1.00")},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	assertIncompleteStrategy(t, "r5-over-baseline", r5Over.Baseline, planning.DebtPayoffHorizonExceeded, 1200, []string{"over"}, []planning.DebtPayoffMilestone{})
	assertIncompleteStrategy(t, "r5-over-avalanche", r5Over.Avalanche, planning.DebtPayoffHorizonExceeded, 1200, []string{"over"}, []planning.DebtPayoffMilestone{})
	assertIncompleteStrategy(t, "r5-over-snowball", r5Over.Snowball, planning.DebtPayoffHorizonExceeded, 1200, []string{"over"}, []planning.DebtPayoffMilestone{})
}

func TestCompareDebtPayoffAC4DatedReadsValidationAndRetries(t *testing.T) {
	ctx := t.Context()

	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			var h *planning.Household
			var err error
			if backend == "memory" {
				h, err = planning.WithStore(memory.New())
			} else {
				requireSQLite(t)
				h, err = planning.Open(ctx, filepath.Join(t.TempDir(), "household.sqlite"))
			}
			if err != nil {
				t.Fatal(err)
			}
			defer h.Close()

			escrow := mustUSD(t, "13.07")
			opened, err := h.SaveLenderLoan(ctx, planning.LenderLoan{
				ID:            "term",
				Date:          "2026-01-01",
				Principal:     mustUSD(t, "110.07"),
				OpeningEscrow: &escrow,
			})
			if err != nil {
				t.Fatal(err)
			}

			// Import a $13.00 debit on 2026-01-31 and a later $13.00 debit on 2026-02-05 (household cash stays unknown).
			ofx := `<OFX><BANKMSGSRSV1><STMTTRNRS><STMTRS><CURDEF>USD</CURDEF><BANKACCTFROM><BANKID>011000015</BANKID><ACCTID>1001</ACCTID><ACCTTYPE>CHECKING</ACCTTYPE></BANKACCTFROM><BANKTRANLIST><STMTTRN><TRNTYPE>PAYMENT</TRNTYPE><DTPOSTED>20260131</DTPOSTED><TRNAMT>-13.00</TRNAMT><FITID>JAN31</FITID><NAME>Lender</NAME></STMTTRN><STMTTRN><TRNTYPE>PAYMENT</TRNTYPE><DTPOSTED>20260205</DTPOSTED><TRNAMT>-13.00</TRNAMT><FITID>FEB05</FITID><NAME>Lender</NAME></STMTTRN></BANKTRANLIST></STMTRS></STMTTRNRS></BANKMSGSRSV1></OFX>`
			if _, err := h.ImportBankStatement(ctx, planning.BankStatementRequest{
				BankID:      "011000015",
				AccountID:   "1001",
				Destination: "checking",
				Statement:   ofx,
			}); err != nil {
				t.Fatal(err)
			}
			janSpending, err := h.CategorySpending(ctx, planning.CategorySpendingRequest{Month: "2026-01"})
			if err != nil || len(janSpending.Postings) != 1 {
				t.Fatal(janSpending, err)
			}
			febSpending, err := h.CategorySpending(ctx, planning.CategorySpendingRequest{Month: "2026-02"})
			if err != nil || len(febSpending.Postings) != 1 {
				t.Fatal(febSpending, err)
			}
			escPay := mustUSD(t, "2.00")
			if _, err := h.RecordLoanPayment(ctx, planning.RecordLoanPaymentRequest{
				LoanID:      "term",
				Destination: "checking",
				FITID:       "JAN31",
				Revision:    janSpending.Postings[0].Revision,
				Principal:   mustUSD(t, "10.00"),
				Interest:    mustUSD(t, "1.00"),
				Escrow:      &escPay,
			}); err != nil {
				t.Fatal(err)
			}
			if _, err := h.RecordLoanPayment(ctx, planning.RecordLoanPaymentRequest{
				LoanID:      "term",
				Destination: "checking",
				FITID:       "FEB05",
				Revision:    febSpending.Postings[0].Revision,
				Principal:   mustUSD(t, "10.00"),
				Interest:    mustUSD(t, "1.00"),
				Escrow:      &escPay,
			}); err != nil {
				t.Fatal(err)
			}

			// Confirm household cash is unknown on the register.
			reg, err := h.LoanRegister(ctx, planning.LoanRegisterRequest{LoanID: "term", Date: "2026-01-31"})
			if err != nil {
				t.Fatal(err)
			}
			if _, known := reg.HouseholdCash.Value(); known {
				t.Fatal("expected unknown household cash")
			}
			if reg.RemainingDebt.String() != "100.07" {
				t.Fatalf("remainingDebt = %s, want 100.07", reg.RemainingDebt)
			}

			// Day before close: balance is $110.07 -> 2 months at $100.07 min, 0% APR.
			dayBefore, err := h.CompareDebtPayoff(ctx, planning.CompareDebtPayoffRequest{
				AsOf:                "2026-01-30",
				ExtraMonthlyPayment: mustUSD(t, "0.00"),
				SavedLoans:          []planning.SavedDebtPayoffSelection{{LoanID: "term", APR: new(0.0), MinPayment: new(mustUSD(t, "100.07"))}},
			})
			if err != nil {
				t.Fatal(err)
			}
			if *dayBefore.Baseline.MonthsToDebtFree != 2 || *dayBefore.Avalanche.MonthsToDebtFree != 2 {
				t.Fatalf("expected 2 months before close, got %+v", dayBefore)
			}

			// Close date: balance is $100.07 (Feb 5 posting excluded) -> 1 month; matches inline $100.07 run.
			stateBefore, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}
			closeReq := planning.CompareDebtPayoffRequest{
				AsOf:                "2026-01-31",
				ExtraMonthlyPayment: mustUSD(t, "0.00"),
				SavedLoans:          []planning.SavedDebtPayoffSelection{{LoanID: "term", APR: new(0.0), MinPayment: new(mustUSD(t, "100.07"))}},
			}
			closeReport, err := h.CompareDebtPayoff(ctx, closeReq)
			if err != nil {
				t.Fatal(err)
			}
			inlineReport, err := planning.CompareDebtPayoff(ctx, planning.CompareDebtPayoffRequest{
				AsOf:                "2026-01-31",
				ExtraMonthlyPayment: mustUSD(t, "0.00"),
				InlineLoans:         []planning.InlineDebtPayoffLoan{{ID: "term", Balance: mustUSD(t, "100.07"), APR: 0, MinPayment: mustUSD(t, "100.07")}},
			})
			if err != nil {
				t.Fatal(err)
			}
			if *closeReport.Baseline.MonthsToDebtFree != 1 || !reflect.DeepEqual(closeReport, inlineReport) {
				t.Fatalf("close report mismatch:\n  saved:  %+v\n  inline: %+v", closeReport, inlineReport)
			}

			// Retry read: identical report and unchanged household revisions.
			retryReport, err := h.CompareDebtPayoff(ctx, closeReq)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(closeReport, retryReport) {
				t.Fatalf("retry diverged:\n  first: %+v\n  retry: %+v", closeReport, retryReport)
			}
			stateAfter, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(stateBefore, stateAfter) {
				t.Fatalf("read modified household state:\n  before: %+v\n  after:  %+v", stateBefore, stateAfter)
			}

			// Pre-opening date rejected.
			if _, err := h.CompareDebtPayoff(ctx, planning.CompareDebtPayoffRequest{
				AsOf:                "2025-12-31",
				ExtraMonthlyPayment: mustUSD(t, "0.00"),
				SavedLoans:          []planning.SavedDebtPayoffSelection{{LoanID: "term", APR: new(0.0), MinPayment: new(mustUSD(t, "100.07"))}},
			}); !errors.Is(err, planning.ErrInvalidInput) {
				t.Fatalf("expected ErrInvalidInput for pre-opening date, got %v", err)
			}

			// Missing saved loan returns household.ErrNotFound (not ErrInvalidInput) with pointer.
			if _, err := h.CompareDebtPayoff(ctx, planning.CompareDebtPayoffRequest{
				AsOf:                "2026-01-31",
				ExtraMonthlyPayment: mustUSD(t, "0.00"),
				SavedLoans:          []planning.SavedDebtPayoffSelection{{LoanID: "missing", APR: new(0.0), MinPayment: new(mustUSD(t, "10.00"))}},
			}); !errors.Is(err, household.ErrNotFound) || errors.Is(err, planning.ErrInvalidInput) {
				t.Fatalf("expected ErrNotFound without ErrInvalidInput, got %v", err)
			} else if ptr, ok := planning.InputPointer(err); !ok || ptr != "/savedLoans/0/loanId" {
				t.Fatalf("expected pointer /savedLoans/0/loanId, got %q (%v)", ptr, ok)
			}

			// Archived saved loan rejected.
			arch, err := h.SaveLenderLoan(ctx, planning.LenderLoan{ID: "old", Date: "2026-01-01", Principal: mustUSD(t, "50.00")})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := h.ArchiveLenderLoan(ctx, "old", arch.Revision); err != nil {
				t.Fatal(err)
			}
			if _, err := h.CompareDebtPayoff(ctx, planning.CompareDebtPayoffRequest{
				AsOf:                "2026-01-31",
				ExtraMonthlyPayment: mustUSD(t, "0.00"),
				SavedLoans:          []planning.SavedDebtPayoffSelection{{LoanID: "old", APR: new(0.05), MinPayment: new(mustUSD(t, "10.00"))}},
			}); !errors.Is(err, planning.ErrInvalidInput) {
				t.Fatalf("expected ErrInvalidInput for archived loan, got %v", err)
			} else if ptr, ok := planning.InputPointer(err); !ok || ptr != "/savedLoans/0/loanId" {
				t.Fatalf("expected pointer /savedLoans/0/loanId, got %q (%v)", ptr, ok)
			}

			// Settled saved loan rejected.
			if _, err := h.SaveLenderLoan(ctx, planning.LenderLoan{ID: "done", Date: "2026-01-01", Principal: mustUSD(t, "20.00")}); err != nil {
				t.Fatal(err)
			}
			settleOFX := `<OFX><BANKMSGSRSV1><STMTTRNRS><STMTRS><CURDEF>USD</CURDEF><BANKACCTFROM><BANKID>011000015</BANKID><ACCTID>1001</ACCTID><ACCTTYPE>CHECKING</ACCTTYPE></BANKACCTFROM><BANKTRANLIST><STMTTRN><TRNTYPE>PAYMENT</TRNTYPE><DTPOSTED>20260120</DTPOSTED><TRNAMT>-20.00</TRNAMT><FITID>SETTLE20</FITID><NAME>Lender</NAME></STMTTRN></BANKTRANLIST></STMTRS></STMTTRNRS></BANKMSGSRSV1></OFX>`
			if _, err := h.ImportBankStatement(ctx, planning.BankStatementRequest{
				BankID:      "011000015",
				AccountID:   "1001",
				Destination: "checking",
				Statement:   settleOFX,
			}); err != nil {
				t.Fatal(err)
			}
			janAll, err := h.CategorySpending(ctx, planning.CategorySpendingRequest{Month: "2026-01"})
			if err != nil {
				t.Fatal(err)
			}
			var settleRev planning.Revision
			for _, p := range janAll.Postings {
				if p.FITID == "SETTLE20" {
					settleRev = p.Revision
				}
			}
			if _, err := h.RecordLoanPayment(ctx, planning.RecordLoanPaymentRequest{
				LoanID: "done", Destination: "checking", FITID: "SETTLE20", Revision: settleRev,
				Principal: mustUSD(t, "20.00"), Interest: mustUSD(t, "0.00"),
			}); err != nil {
				t.Fatal(err)
			}
			if _, err := h.CompareDebtPayoff(ctx, planning.CompareDebtPayoffRequest{
				AsOf:                "2026-01-31",
				ExtraMonthlyPayment: mustUSD(t, "0.00"),
				SavedLoans:          []planning.SavedDebtPayoffSelection{{LoanID: "done", APR: new(0.05), MinPayment: new(mustUSD(t, "10.00"))}},
			}); !errors.Is(err, planning.ErrInvalidInput) {
				t.Fatalf("expected ErrInvalidInput for settled loan, got %v", err)
			}
			_ = opened
		})
	}
}

func TestCompareDebtPayoffValidationCancellationAndOverflow(t *testing.T) {
	ctx := t.Context()

	// Canceled context returns context.Canceled.
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := planning.CompareDebtPayoff(canceled, planning.CompareDebtPayoffRequest{
		AsOf:                "2026-01-31",
		ExtraMonthlyPayment: mustUSD(t, "0.00"),
		InlineLoans:         []planning.InlineDebtPayoffLoan{{ID: "a", Balance: mustUSD(t, "100.00"), APR: 0.05, MinPayment: mustUSD(t, "10.00")}},
	}); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}

	// Checked overflow boundary: MaxInt64 balance accruing 12% interest overflows int64 due.
	if _, err := planning.CompareDebtPayoff(ctx, planning.CompareDebtPayoffRequest{
		AsOf:                "2026-01-31",
		ExtraMonthlyPayment: mustUSD(t, "0.00"),
		InlineLoans: []planning.InlineDebtPayoffLoan{
			{ID: "huge", Balance: planning.USDFromCents(math.MaxInt64), APR: 0.12, MinPayment: planning.USDFromCents(100)},
		},
	}); !errors.Is(err, planning.ErrInvalidInput) {
		t.Fatalf("expected overflow error, got %v", err)
	}

	// Checked overflow boundary on payment pool.
	if _, err := planning.CompareDebtPayoff(ctx, planning.CompareDebtPayoffRequest{
		AsOf:                "2026-01-31",
		ExtraMonthlyPayment: planning.USDFromCents(1),
		InlineLoans: []planning.InlineDebtPayoffLoan{
			{ID: "huge", Balance: planning.USDFromCents(100), APR: 0, MinPayment: planning.USDFromCents(math.MaxInt64)},
		},
	}); !errors.Is(err, planning.ErrInvalidInput) {
		t.Fatalf("expected pool overflow error, got %v", err)
	}

	// Go-level validation cases.
	badCases := []struct {
		name    string
		req     planning.CompareDebtPayoffRequest
		pointer string
	}{
		{
			name:    "invalid date",
			req:     planning.CompareDebtPayoffRequest{AsOf: "2026-02-30", InlineLoans: []planning.InlineDebtPayoffLoan{{ID: "a", Balance: mustUSD(t, "10.00"), APR: 0, MinPayment: mustUSD(t, "1.00")}}},
			pointer: "/asOf",
		},
		{
			name:    "negative extra",
			req:     planning.CompareDebtPayoffRequest{AsOf: "2026-01-31", ExtraMonthlyPayment: mustUSD(t, "-0.01"), InlineLoans: []planning.InlineDebtPayoffLoan{{ID: "a", Balance: mustUSD(t, "10.00"), APR: 0, MinPayment: mustUSD(t, "1.00")}}},
			pointer: "/extraMonthlyPayment",
		},
		{
			name:    "empty selection",
			req:     planning.CompareDebtPayoffRequest{AsOf: "2026-01-31"},
			pointer: "",
		},
		{
			name:    "zero inline balance",
			req:     planning.CompareDebtPayoffRequest{AsOf: "2026-01-31", InlineLoans: []planning.InlineDebtPayoffLoan{{ID: "a", Balance: mustUSD(t, "0.00"), APR: 0, MinPayment: mustUSD(t, "1.00")}}},
			pointer: "/inlineLoans/0/balance",
		},
		{
			name:    "negative minPayment",
			req:     planning.CompareDebtPayoffRequest{AsOf: "2026-01-31", InlineLoans: []planning.InlineDebtPayoffLoan{{ID: "a", Balance: mustUSD(t, "10.00"), APR: 0, MinPayment: mustUSD(t, "-1.00")}}},
			pointer: "/inlineLoans/0/minPayment",
		},
		{
			name:    "rate precision finer than millionth",
			req:     planning.CompareDebtPayoffRequest{AsOf: "2026-01-31", InlineLoans: []planning.InlineDebtPayoffLoan{{ID: "a", Balance: mustUSD(t, "10.00"), APR: 0.0612501, MinPayment: mustUSD(t, "1.00")}}},
			pointer: "/inlineLoans/0/apr",
		},
		{
			name:    "rate NaN",
			req:     planning.CompareDebtPayoffRequest{AsOf: "2026-01-31", InlineLoans: []planning.InlineDebtPayoffLoan{{ID: "a", Balance: mustUSD(t, "10.00"), APR: math.NaN(), MinPayment: mustUSD(t, "1.00")}}},
			pointer: "/inlineLoans/0/apr",
		},
		{
			name:    "rate above 1",
			req:     planning.CompareDebtPayoffRequest{AsOf: "2026-01-31", InlineLoans: []planning.InlineDebtPayoffLoan{{ID: "a", Balance: mustUSD(t, "10.00"), APR: 1.000001, MinPayment: mustUSD(t, "1.00")}}},
			pointer: "/inlineLoans/0/apr",
		},
		{
			name: "duplicate inline ID",
			req: planning.CompareDebtPayoffRequest{AsOf: "2026-01-31", InlineLoans: []planning.InlineDebtPayoffLoan{
				{ID: "dup", Balance: mustUSD(t, "10.00"), APR: 0, MinPayment: mustUSD(t, "1.00")},
				{ID: "dup", Balance: mustUSD(t, "20.00"), APR: 0, MinPayment: mustUSD(t, "2.00")},
			}},
			pointer: "/inlineLoans/1/id",
		},
	}
	for _, tc := range badCases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := planning.CompareDebtPayoff(ctx, tc.req)
			if !errors.Is(err, planning.ErrInvalidInput) {
				t.Fatalf("expected ErrInvalidInput, got %v", err)
			}
			gotPtr, _ := planning.InputPointer(err)
			if tc.pointer != "" && gotPtr != tc.pointer {
				t.Fatalf("pointer = %q, want %q (err=%v)", gotPtr, tc.pointer, err)
			}
		})
	}

	// Duplicate ID across savedLoans and inlineLoans rejected by Household.CompareDebtPayoff.
	h, err := planning.WithStore(memory.New())
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	if _, err := h.CompareDebtPayoff(ctx, planning.CompareDebtPayoffRequest{
		AsOf:        "2026-01-31",
		SavedLoans:  []planning.SavedDebtPayoffSelection{{LoanID: "same", APR: new(0.05), MinPayment: new(mustUSD(t, "10.00"))}},
		InlineLoans: []planning.InlineDebtPayoffLoan{{ID: "same", Balance: mustUSD(t, "10.00"), APR: 0.05, MinPayment: mustUSD(t, "10.00")}},
	}); !errors.Is(err, planning.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for cross-list duplicate, got %v", err)
	} else if ptr, _ := planning.InputPointer(err); ptr != "/inlineLoans/0/id" {
		t.Fatalf("pointer = %q, want /inlineLoans/0/id", ptr)
	}

	// Wire JSON rejections (missing APR, non-USD, subcent, ultra-fine precision).
	wireBad := []struct {
		name, body, pointer string
	}{
		{"missing apr", `{"asOf":"2026-01-31","extraMonthlyPayment":{"currency":"USD","amount":"0.00"},"inlineLoans":[{"id":"a","balance":{"currency":"USD","amount":"10.00"},"minPayment":{"currency":"USD","amount":"1.00"}}]}`, "/inlineLoans/0/apr"},
		{"non-USD", `{"asOf":"2026-01-31","extraMonthlyPayment":{"currency":"EUR","amount":"0.00"},"inlineLoans":[{"id":"a","balance":{"currency":"USD","amount":"10.00"},"apr":0,"minPayment":{"currency":"USD","amount":"1.00"}}]}`, "/extraMonthlyPayment/currency"},
		{"subcent", `{"asOf":"2026-01-31","extraMonthlyPayment":{"currency":"USD","amount":"0.005"},"inlineLoans":[{"id":"a","balance":{"currency":"USD","amount":"10.00"},"apr":0,"minPayment":{"currency":"USD","amount":"1.00"}}]}`, "/extraMonthlyPayment/amount"},
		{"sub-millionth raw JSON", `{"asOf":"2026-01-31","extraMonthlyPayment":{"currency":"USD","amount":"0.00"},"inlineLoans":[{"id":"a","balance":{"currency":"USD","amount":"10.00"},"apr":0.14000000000000000001,"minPayment":{"currency":"USD","amount":"1.00"}}]}`, "/inlineLoans/0/apr"},
	}
	for _, tc := range wireBad {
		t.Run("wire-"+tc.name, func(t *testing.T) {
			var q planning.CompareDebtPayoffRequest
			err := json.Unmarshal([]byte(tc.body), &q)
			if !errors.Is(err, planning.ErrInvalidInput) {
				t.Fatalf("expected ErrInvalidInput, got %v", err)
			}
			if ptr, _ := planning.InputPointer(err); ptr != tc.pointer {
				t.Fatalf("pointer = %q, want %q (err=%v)", ptr, tc.pointer, err)
			}
		})
	}
}

func TestCompareDebtPayoffCustomOrderLumpSumsAndPromo(t *testing.T) {
	ctx := t.Context()

	t.Run("customOrder full and partial prefix parity plus omission compatibility", func(t *testing.T) {
		baseReq := planning.CompareDebtPayoffRequest{
			AsOf:                "2026-01-31",
			ExtraMonthlyPayment: mustUSD(t, "200.00"),
			InlineLoans: []planning.InlineDebtPayoffLoan{
				{ID: "card-high", Balance: mustUSD(t, "5000.00"), APR: 0.24, MinPayment: mustUSD(t, "150.00")},
				{ID: "auto-mid", Balance: mustUSD(t, "3000.00"), APR: 0.10, MinPayment: mustUSD(t, "100.00")},
				{ID: "medical-small", Balance: mustUSD(t, "1000.00"), APR: 0.06, MinPayment: mustUSD(t, "50.00")},
			},
		}
		noCustom, err := planning.CompareDebtPayoff(ctx, baseReq)
		if err != nil {
			t.Fatal(err)
		}
		if noCustom.Custom != nil {
			t.Fatalf("Custom should be nil when customOrder omitted, got %+v", noCustom.Custom)
		}
		rawNoCustom, err := json.Marshal(noCustom)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(rawNoCustom), `"custom"`) {
			t.Fatalf("JSON must omit custom key when customOrder absent: %s", rawNoCustom)
		}

		fullReq := baseReq
		fullReq.CustomOrder = []string{"auto-mid", "card-high", "medical-small"}
		fullRep, err := planning.CompareDebtPayoff(ctx, fullReq)
		if err != nil {
			t.Fatal(err)
		}
		if fullRep.Custom == nil {
			t.Fatal("expected non-nil Custom result")
		}
		savedInt := "2096.14"
		savedMo := 34
		assertPaidOffStrategy(t, "custom", *fullRep.Custom, 22, "2027-11", "1748.92", &savedInt, &savedMo, []planning.DebtPayoffMilestone{
			{LoanID: "auto-mid", Month: 11, PayoffMonth: "2026-12", InterestPaid: mustUSD(t, "145.75"), MonthlyMinimumFreed: mustUSD(t, "100.00")},
			{LoanID: "card-high", Month: 22, PayoffMonth: "2027-11", InterestPaid: mustUSD(t, "1546.93"), MonthlyMinimumFreed: mustUSD(t, "150.00")},
			{LoanID: "medical-small", Month: 22, PayoffMonth: "2027-11", InterestPaid: mustUSD(t, "56.24"), MonthlyMinimumFreed: mustUSD(t, "50.00")},
		})

		// Partial prefix ["auto-mid"] falls back to avalanche order for unlisted loans (card-high 24% > medical-small 6%).
		prefixReq := baseReq
		prefixReq.CustomOrder = []string{"auto-mid"}
		prefixRep, err := planning.CompareDebtPayoff(ctx, prefixReq)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(prefixRep.Custom, fullRep.Custom) {
			t.Fatalf("partial prefix customOrder mismatch:\n  got:  %+v\n  want: %+v", prefixRep.Custom, fullRep.Custom)
		}
	})

	t.Run("lumpSumPayments windfall same-month aggregation and negative-amortization rescue", func(t *testing.T) {
		// Split $2,500.00 into two same-month entries ($1,500.00 + $1,000.00) and verify exact sum parity.
		single, err := planning.CompareDebtPayoff(ctx, planning.CompareDebtPayoffRequest{
			AsOf:                "2026-01-31",
			ExtraMonthlyPayment: mustUSD(t, "200.00"),
			LumpSumPayments: []planning.DebtPayoffLumpSum{
				{Month: "2026-04", Amount: mustUSD(t, "2500.00")},
			},
			InlineLoans: []planning.InlineDebtPayoffLoan{
				{ID: "card-high", Balance: mustUSD(t, "5000.00"), APR: 0.24, MinPayment: mustUSD(t, "150.00")},
				{ID: "auto-small", Balance: mustUSD(t, "2000.00"), APR: 0.06, MinPayment: mustUSD(t, "100.00")},
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		split, err := planning.CompareDebtPayoff(ctx, planning.CompareDebtPayoffRequest{
			AsOf:                "2026-01-31",
			ExtraMonthlyPayment: mustUSD(t, "200.00"),
			LumpSumPayments: []planning.DebtPayoffLumpSum{
				{Month: "2026-04", Amount: mustUSD(t, "1500.00")},
				{Month: "2026-04", Amount: mustUSD(t, "1000.00")},
			},
			InlineLoans: []planning.InlineDebtPayoffLoan{
				{ID: "card-high", Balance: mustUSD(t, "5000.00"), APR: 0.24, MinPayment: mustUSD(t, "150.00")},
				{ID: "auto-small", Balance: mustUSD(t, "2000.00"), APR: 0.06, MinPayment: mustUSD(t, "100.00")},
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(single, split) {
			t.Fatalf("same-month lumpSumPayments aggregation mismatch:\n  single: %+v\n  split:  %+v", single, split)
		}
		avSaved, avMo := "2958.02", 44
		assertPaidOffStrategy(t, "windfall-avalanche", single.Avalanche, 12, "2027-01", "476.66", &avSaved, &avMo, []planning.DebtPayoffMilestone{
			{LoanID: "card-high", Month: 9, PayoffMonth: "2026-10", InterestPaid: mustUSD(t, "395.94"), MonthlyMinimumFreed: mustUSD(t, "150.00")},
			{LoanID: "auto-small", Month: 12, PayoffMonth: "2027-01", InterestPaid: mustUSD(t, "80.72"), MonthlyMinimumFreed: mustUSD(t, "100.00")},
		})
		sbSaved, sbMo := "2774.17", 44
		assertPaidOffStrategy(t, "windfall-snowball", single.Snowball, 12, "2027-01", "660.51", &sbSaved, &sbMo, []planning.DebtPayoffMilestone{
			{LoanID: "auto-small", Month: 3, PayoffMonth: "2026-04", InterestPaid: mustUSD(t, "25.64"), MonthlyMinimumFreed: mustUSD(t, "100.00")},
			{LoanID: "card-high", Month: 12, PayoffMonth: "2027-01", InterestPaid: mustUSD(t, "634.87"), MonthlyMinimumFreed: mustUSD(t, "150.00")},
		})

		// A future lump sum rescues a loan that initially has interest == minPayment ($1.00 == $1.00),
		// while baseline remains insufficient_payment.
		rescued, err := planning.CompareDebtPayoff(ctx, planning.CompareDebtPayoffRequest{
			AsOf:                "2026-01-31",
			ExtraMonthlyPayment: mustUSD(t, "0.00"),
			LumpSumPayments:     []planning.DebtPayoffLumpSum{{Month: "2026-04", Amount: mustUSD(t, "50.00")}},
			InlineLoans: []planning.InlineDebtPayoffLoan{
				{ID: "solo", Balance: mustUSD(t, "100.00"), APR: 0.12, MinPayment: mustUSD(t, "1.00")},
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		assertIncompleteStrategy(t, "rescued-baseline", rescued.Baseline, planning.DebtPayoffInsufficientPayment, 0, []string{"solo"}, []planning.DebtPayoffMilestone{})
		if rescued.Avalanche.Status != planning.DebtPayoffPaidOff || rescued.Avalanche.InterestSavedVsBaseline != nil {
			t.Fatalf("expected avalanche paid_off with nil savings after lump-sum rescue, got %+v", rescued.Avalanche)
		}

		// A too-small lump sum in month 1 ($0.49 on $100 @ 12% leaves $99.51 -> $1.00 interest >= $1.00 min)
		// still detects insufficient_payment once past maxLumpSumMonth (monthsSimulated == 1).
		stillBlocked, err := planning.CompareDebtPayoff(ctx, planning.CompareDebtPayoffRequest{
			AsOf:                "2026-01-31",
			ExtraMonthlyPayment: mustUSD(t, "0.00"),
			LumpSumPayments:     []planning.DebtPayoffLumpSum{{Month: "2026-02", Amount: mustUSD(t, "0.49")}},
			InlineLoans: []planning.InlineDebtPayoffLoan{
				{ID: "solo", Balance: mustUSD(t, "100.00"), APR: 0.12, MinPayment: mustUSD(t, "1.00")},
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		assertIncompleteStrategy(t, "still-blocked-avalanche", stillBlocked.Avalanche, planning.DebtPayoffInsufficientPayment, 1, []string{"solo"}, []planning.DebtPayoffMilestone{})
	})

	t.Run("deferred interest paid-before vs 1-cent-left cliff, non-deferred switch, and saved-loan parity", func(t *testing.T) {
		h, err := planning.WithStore(memory.New())
		if err != nil {
			t.Fatal(err)
		}
		defer h.Close()
		if _, err := h.SaveLenderLoan(ctx, planning.LenderLoan{
			ID:        "promo-card",
			Date:      "2026-01-01",
			Principal: mustUSD(t, "1000.00"),
		}); err != nil {
			t.Fatal(err)
		}
		promo := &planning.DebtPayoffPromo{
			PostPromoAPR:     0.24,
			PromoEndMonth:    "2026-04",
			DeferredInterest: true,
		}

		// Paid before cliff ($333.34/mo * 3 >= $1,000.00): $0.00 interest.
		paidBeforeInline, err := planning.CompareDebtPayoff(ctx, planning.CompareDebtPayoffRequest{
			AsOf:                "2026-01-31",
			ExtraMonthlyPayment: mustUSD(t, "233.34"),
			InlineLoans: []planning.InlineDebtPayoffLoan{
				{ID: "promo-card", Balance: mustUSD(t, "1000.00"), APR: 0, MinPayment: mustUSD(t, "100.00"), Promo: promo},
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		paidBeforeSaved, err := h.CompareDebtPayoff(ctx, planning.CompareDebtPayoffRequest{
			AsOf:                "2026-01-31",
			ExtraMonthlyPayment: mustUSD(t, "233.34"),
			SavedLoans: []planning.SavedDebtPayoffSelection{
				{LoanID: "promo-card", APR: new(0.0), MinPayment: new(mustUSD(t, "100.00")), Promo: promo},
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(paidBeforeInline, paidBeforeSaved) {
			t.Fatalf("saved vs inline promo parity mismatch:\n  inline: %+v\n  saved:  %+v", paidBeforeInline, paidBeforeSaved)
		}
		s0, m0 := "125.63", 9
		assertPaidOffStrategy(t, "paid-before-cliff", paidBeforeInline.Avalanche, 3, "2026-04", "0.00", &s0, &m0, []planning.DebtPayoffMilestone{
			{LoanID: "promo-card", Month: 3, PayoffMonth: "2026-04", InterestPaid: mustUSD(t, "0.00"), MonthlyMinimumFreed: mustUSD(t, "100.00")},
		})

		// One cent left at promoEndMonth ($333.33/mo * 3 = $999.99): capitalizes $40.00 deferred interest -> $40.80 total.
		oneCentLeft, err := planning.CompareDebtPayoff(ctx, planning.CompareDebtPayoffRequest{
			AsOf:                "2026-01-31",
			ExtraMonthlyPayment: mustUSD(t, "233.33"),
			InlineLoans: []planning.InlineDebtPayoffLoan{
				{ID: "promo-card", Balance: mustUSD(t, "1000.00"), APR: 0, MinPayment: mustUSD(t, "100.00"), Promo: promo},
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		s1, m1 := "84.83", 8
		assertPaidOffStrategy(t, "one-cent-cliff", oneCentLeft.Avalanche, 4, "2026-05", "40.80", &s1, &m1, []planning.DebtPayoffMilestone{
			{LoanID: "promo-card", Month: 4, PayoffMonth: "2026-05", InterestPaid: mustUSD(t, "40.80"), MonthlyMinimumFreed: mustUSD(t, "100.00")},
		})

		// Post-promo APR cliff causing baseline to become insufficient_payment after promoEndMonth (monthsSimulated == 3).
		cliffInfeasible, err := planning.CompareDebtPayoff(ctx, planning.CompareDebtPayoffRequest{
			AsOf:                "2026-01-31",
			ExtraMonthlyPayment: mustUSD(t, "350.00"),
			InlineLoans: []planning.InlineDebtPayoffLoan{
				{ID: "promo-card", Balance: mustUSD(t, "1000.00"), APR: 0, MinPayment: mustUSD(t, "15.00"), Promo: promo},
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		assertIncompleteStrategy(t, "cliff-infeasible-baseline", cliffInfeasible.Baseline, planning.DebtPayoffInsufficientPayment, 3, []string{"promo-card"}, []planning.DebtPayoffMilestone{})
		if cliffInfeasible.Avalanche.Status != planning.DebtPayoffPaidOff || cliffInfeasible.Avalanche.TotalInterestPaid.String() != "0.00" {
			t.Fatalf("expected avalanche paid off at $0.00 before cliff, got %+v", cliffInfeasible.Avalanche)
		}

		// Rate step-down promo (24% -> 6% after 2026-02) rescues baseline when $1.50 min < $2.00 initial interest.
		stepDown, err := planning.CompareDebtPayoff(ctx, planning.CompareDebtPayoffRequest{
			AsOf:                "2026-01-31",
			ExtraMonthlyPayment: mustUSD(t, "0.00"),
			InlineLoans: []planning.InlineDebtPayoffLoan{
				{
					ID: "stepdown", Balance: mustUSD(t, "100.00"), APR: 0.24, MinPayment: mustUSD(t, "1.50"),
					Promo: &planning.DebtPayoffPromo{PostPromoAPR: 0.06, PromoEndMonth: "2026-02"},
				},
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		if stepDown.Baseline.Status != planning.DebtPayoffPaidOff {
			t.Fatalf("expected rate step-down to rescue baseline, got %+v", stepDown.Baseline)
		}
	})

	t.Run("validation pointers for customOrder, lumpSumPayments and promo", func(t *testing.T) {
		baseLoan := []planning.InlineDebtPayoffLoan{
			{ID: "loan-a", Balance: mustUSD(t, "100.00"), APR: 0, MinPayment: mustUSD(t, "10.00")},
		}
		badCases := []struct {
			name, pointer string
			req           planning.CompareDebtPayoffRequest
		}{
			{
				name: "empty customOrder", pointer: "/customOrder",
				req: planning.CompareDebtPayoffRequest{AsOf: "2026-01-31", CustomOrder: []string{}, InlineLoans: baseLoan},
			},
			{
				name: "unknown customOrder ID", pointer: "/customOrder/0",
				req: planning.CompareDebtPayoffRequest{AsOf: "2026-01-31", CustomOrder: []string{"missing"}, InlineLoans: baseLoan},
			},
			{
				name: "duplicate customOrder ID", pointer: "/customOrder/1",
				req: planning.CompareDebtPayoffRequest{AsOf: "2026-01-31", CustomOrder: []string{"loan-a", "loan-a"}, InlineLoans: baseLoan},
			},
			{
				name: "invalid customOrder ID format", pointer: "/customOrder/0",
				req: planning.CompareDebtPayoffRequest{AsOf: "2026-01-31", CustomOrder: []string{"BAD_ID"}, InlineLoans: baseLoan},
			},
			{
				name: "lumpSum invalid month format", pointer: "/lumpSumPayments/0/month",
				req: planning.CompareDebtPayoffRequest{AsOf: "2026-01-31", LumpSumPayments: []planning.DebtPayoffLumpSum{{Month: "2026-13", Amount: mustUSD(t, "10.00")}}, InlineLoans: baseLoan},
			},
			{
				name: "lumpSum month on asOf", pointer: "/lumpSumPayments/0/month",
				req: planning.CompareDebtPayoffRequest{AsOf: "2026-01-31", LumpSumPayments: []planning.DebtPayoffLumpSum{{Month: "2026-01", Amount: mustUSD(t, "10.00")}}, InlineLoans: baseLoan},
			},
			{
				name: "lumpSum month beyond horizon", pointer: "/lumpSumPayments/0/month",
				req: planning.CompareDebtPayoffRequest{AsOf: "2026-01-31", LumpSumPayments: []planning.DebtPayoffLumpSum{{Month: "2126-02", Amount: mustUSD(t, "10.00")}}, InlineLoans: baseLoan},
			},
			{
				name: "lumpSum zero amount", pointer: "/lumpSumPayments/0/amount",
				req: planning.CompareDebtPayoffRequest{AsOf: "2026-01-31", LumpSumPayments: []planning.DebtPayoffLumpSum{{Month: "2026-02", Amount: mustUSD(t, "0.00")}}, InlineLoans: baseLoan},
			},
			{
				name: "promo bad postPromoApr precision", pointer: "/inlineLoans/0/promo/postPromoApr",
				req: planning.CompareDebtPayoffRequest{AsOf: "2026-01-31", InlineLoans: []planning.InlineDebtPayoffLoan{
					{ID: "loan-a", Balance: mustUSD(t, "100.00"), APR: 0, MinPayment: mustUSD(t, "10.00"), Promo: &planning.DebtPayoffPromo{PostPromoAPR: 0.1234567, PromoEndMonth: "2026-04"}},
				}},
			},
			{
				name: "promoEndMonth on asOf", pointer: "/inlineLoans/0/promo/promoEndMonth",
				req: planning.CompareDebtPayoffRequest{AsOf: "2026-01-31", InlineLoans: []planning.InlineDebtPayoffLoan{
					{ID: "loan-a", Balance: mustUSD(t, "100.00"), APR: 0, MinPayment: mustUSD(t, "10.00"), Promo: &planning.DebtPayoffPromo{PostPromoAPR: 0.24, PromoEndMonth: "2026-01"}},
				}},
			},
			{
				name: "promoEndMonth invalid format", pointer: "/inlineLoans/0/promo/promoEndMonth",
				req: planning.CompareDebtPayoffRequest{AsOf: "2026-01-31", InlineLoans: []planning.InlineDebtPayoffLoan{
					{ID: "loan-a", Balance: mustUSD(t, "100.00"), APR: 0, MinPayment: mustUSD(t, "10.00"), Promo: &planning.DebtPayoffPromo{PostPromoAPR: 0.24, PromoEndMonth: "2026/04"}},
				}},
			},
			{
				name: "promoEndMonth beyond horizon", pointer: "/inlineLoans/0/promo/promoEndMonth",
				req: planning.CompareDebtPayoffRequest{AsOf: "2026-01-31", InlineLoans: []planning.InlineDebtPayoffLoan{
					{ID: "loan-a", Balance: mustUSD(t, "100.00"), APR: 0, MinPayment: mustUSD(t, "10.00"), Promo: &planning.DebtPayoffPromo{PostPromoAPR: 0.24, PromoEndMonth: "2126-02"}},
				}},
			},
		}
		for _, tc := range badCases {
			t.Run(tc.name, func(t *testing.T) {
				_, err := planning.CompareDebtPayoff(ctx, tc.req)
				if !errors.Is(err, planning.ErrInvalidInput) {
					t.Fatalf("expected ErrInvalidInput, got %v", err)
				}
				if ptr, _ := planning.InputPointer(err); ptr != tc.pointer {
					t.Fatalf("pointer = %q, want %q (err=%v)", ptr, tc.pointer, err)
				}
			})
		}

		// Wire JSON rejections for missing required fields inside promo and lumpSumPayments.
		wireBad := []struct{ name, body, pointer string }{
			{
				"missing postPromoApr",
				`{"asOf":"2026-01-31","extraMonthlyPayment":{"currency":"USD","amount":"0.00"},"inlineLoans":[{"id":"a","balance":{"currency":"USD","amount":"100.00"},"apr":0,"minPayment":{"currency":"USD","amount":"10.00"},"promo":{"promoEndMonth":"2026-04"}}]}`,
				"/inlineLoans/0/promo/postPromoApr",
			},
			{
				"missing lumpSum month",
				`{"asOf":"2026-01-31","extraMonthlyPayment":{"currency":"USD","amount":"0.00"},"lumpSumPayments":[{"amount":{"currency":"USD","amount":"10.00"}}],"inlineLoans":[{"id":"a","balance":{"currency":"USD","amount":"100.00"},"apr":0,"minPayment":{"currency":"USD","amount":"10.00"}}]}`,
				"/lumpSumPayments/0/month",
			},
			{
				"sub-millionth postPromoApr",
				`{"asOf":"2026-01-31","extraMonthlyPayment":{"currency":"USD","amount":"0.00"},"inlineLoans":[{"id":"a","balance":{"currency":"USD","amount":"100.00"},"apr":0,"minPayment":{"currency":"USD","amount":"10.00"},"promo":{"postPromoApr":0.24000000000000000001,"promoEndMonth":"2026-04"}}]}`,
				"/inlineLoans/0/promo/postPromoApr",
			},
		}
		for _, tc := range wireBad {
			t.Run("wire-"+tc.name, func(t *testing.T) {
				var q planning.CompareDebtPayoffRequest
				err := json.Unmarshal([]byte(tc.body), &q)
				if !errors.Is(err, planning.ErrInvalidInput) {
					t.Fatalf("expected ErrInvalidInput, got %v", err)
				}
				if ptr, _ := planning.InputPointer(err); ptr != tc.pointer {
					t.Fatalf("pointer = %q, want %q (err=%v)", ptr, tc.pointer, err)
				}
			})
		}
	})
}

func TestCompareDebtPayoffSavedDefaultsAndOverrides(t *testing.T) {
	ctx := t.Context()

	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			var h *planning.Household
			var err error
			if backend == "memory" {
				h, err = planning.WithStore(memory.New())
			} else {
				requireSQLite(t)
				h, err = planning.Open(ctx, filepath.Join(t.TempDir(), "defaults.sqlite"))
			}
			if err != nil {
				t.Fatal(err)
			}
			defer h.Close()

			// Save card-high with defaultApr & defaultMinPayment and auto-small with 0% / $0.00 observable zero defaults.
			cardSaved, err := h.SaveLenderLoan(ctx, planning.LenderLoan{
				ID:                "card-high",
				Date:              "2026-01-01",
				Principal:         mustUSD(t, "5000.00"),
				DefaultAPR:        new(0.24),
				DefaultMinPayment: new(mustUSD(t, "150.00")),
			})
			if err != nil {
				t.Fatal(err)
			}
			if cardSaved.DefaultAPR == nil || *cardSaved.DefaultAPR != 0.24 || cardSaved.DefaultMinPayment == nil || cardSaved.DefaultMinPayment.String() != "150.00" {
				t.Fatalf("saved loan defaults not echoed: %+v", cardSaved)
			}
			// Idempotent replay with identical contractual terms returns same revision.
			cardReplay, err := h.SaveLenderLoan(ctx, planning.LenderLoan{
				ID:                "card-high",
				Date:              "2026-01-01",
				Principal:         mustUSD(t, "5000.00"),
				DefaultAPR:        new(0.24),
				DefaultMinPayment: new(mustUSD(t, "150.00")),
			})
			if err != nil || cardReplay.Revision != cardSaved.Revision {
				t.Fatalf("expected idempotent replay with rev %q, got %+v (%v)", cardSaved.Revision, cardReplay, err)
			}
			// Modifying a contractual term without current revision fails with ErrRevisionConflict.
			if _, err := h.SaveLenderLoan(ctx, planning.LenderLoan{
				ID:                "card-high",
				Date:              "2026-01-01",
				Principal:         mustUSD(t, "5000.00"),
				DefaultAPR:        new(0.22),
				DefaultMinPayment: new(mustUSD(t, "150.00")),
			}); !errors.Is(err, planning.ErrRevisionConflict) {
				t.Fatalf("expected ErrRevisionConflict changing defaultApr without revision, got %v", err)
			}

			// Save zero-default promo loan ($0.00 minPayment, 0% APR) to confirm zero is observable.
			promoSaved, err := h.SaveLenderLoan(ctx, planning.LenderLoan{
				ID:                "promo-zero",
				Date:              "2026-01-01",
				Principal:         mustUSD(t, "100.00"),
				DefaultAPR:        new(0.0),
				DefaultMinPayment: new(mustUSD(t, "0.00")),
			})
			if err != nil || promoSaved.DefaultAPR == nil || *promoSaved.DefaultAPR != 0 || promoSaved.DefaultMinPayment == nil || promoSaved.DefaultMinPayment.Cents() != 0 {
				t.Fatalf("zero defaults not preserved: %+v (%v)", promoSaved, err)
			}

			// 1. Default fallback: omit apr and minPayment on card-high; must match AC1 inline exact numbers.
			inherited, err := h.CompareDebtPayoff(ctx, planning.CompareDebtPayoffRequest{
				AsOf:                "2026-01-31",
				ExtraMonthlyPayment: mustUSD(t, "200.00"),
				SavedLoans:          []planning.SavedDebtPayoffSelection{{LoanID: "card-high"}},
				InlineLoans: []planning.InlineDebtPayoffLoan{
					{ID: "auto-small", Balance: mustUSD(t, "2000.00"), APR: 0.06, MinPayment: mustUSD(t, "100.00")},
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			wantInline, err := planning.CompareDebtPayoff(ctx, planning.CompareDebtPayoffRequest{
				AsOf:                "2026-01-31",
				ExtraMonthlyPayment: mustUSD(t, "200.00"),
				InlineLoans: []planning.InlineDebtPayoffLoan{
					{ID: "card-high", Balance: mustUSD(t, "5000.00"), APR: 0.24, MinPayment: mustUSD(t, "150.00")},
					{ID: "auto-small", Balance: mustUSD(t, "2000.00"), APR: 0.06, MinPayment: mustUSD(t, "100.00")},
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(inherited, wantInline) {
				t.Fatalf("inherited defaults mismatch:\n  got:  %+v\n  want: %+v", inherited, wantInline)
			}

			// 2. Zero saved defaults inherited cleanly without returning missing-term errors.
			promoRes, err := h.CompareDebtPayoff(ctx, planning.CompareDebtPayoffRequest{
				AsOf:                "2026-01-31",
				ExtraMonthlyPayment: mustUSD(t, "50.00"),
				SavedLoans:          []planning.SavedDebtPayoffSelection{{LoanID: "promo-zero"}},
			})
			if err != nil {
				t.Fatal(err)
			}
			if promoRes.Baseline.Status != planning.DebtPayoffInsufficientPayment ||
				promoRes.Avalanche.Status != planning.DebtPayoffPaidOff ||
				*promoRes.Avalanche.MonthsToDebtFree != 2 ||
				promoRes.Avalanche.TotalInterestPaid.Cents() != 0 {
				t.Fatalf("unexpected zero-default promo result: %+v", promoRes)
			}

			// 3. Explicit request override precedence (including overriding 24%/$150 with 0%/$0.00 and partial overrides).
			zeroOverride, err := h.CompareDebtPayoff(ctx, planning.CompareDebtPayoffRequest{
				AsOf:                "2026-01-31",
				ExtraMonthlyPayment: mustUSD(t, "1000.00"),
				SavedLoans: []planning.SavedDebtPayoffSelection{
					{LoanID: "card-high", APR: new(0.0), MinPayment: new(mustUSD(t, "0.00"))},
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			if zeroOverride.Baseline.Status != planning.DebtPayoffInsufficientPayment ||
				zeroOverride.Avalanche.Status != planning.DebtPayoffPaidOff ||
				*zeroOverride.Avalanche.MonthsToDebtFree != 5 ||
				zeroOverride.Avalanche.TotalInterestPaid.Cents() != 0 {
				t.Fatalf("zero override failed to override saved defaults: %+v", zeroOverride)
			}

			// Partial override: override apr to 0.12 while inheriting defaultMinPayment ($150.00).
			partialOverride, err := h.CompareDebtPayoff(ctx, planning.CompareDebtPayoffRequest{
				AsOf:                "2026-01-31",
				ExtraMonthlyPayment: mustUSD(t, "0.00"),
				SavedLoans:          []planning.SavedDebtPayoffSelection{{LoanID: "card-high", APR: new(0.12)}},
			})
			if err != nil {
				t.Fatal(err)
			}
			wantPartial, err := planning.CompareDebtPayoff(ctx, planning.CompareDebtPayoffRequest{
				AsOf:                "2026-01-31",
				ExtraMonthlyPayment: mustUSD(t, "0.00"),
				InlineLoans:         []planning.InlineDebtPayoffLoan{{ID: "card-high", Balance: mustUSD(t, "5000.00"), APR: 0.12, MinPayment: mustUSD(t, "150.00")}},
			})
			if err != nil || !reflect.DeepEqual(partialOverride, wantPartial) {
				t.Fatalf("partial override mismatch: err=%v got=%+v want=%+v", err, partialOverride, wantPartial)
			}

			// 4. Missing-term rejection: saved loan without defaultApr or defaultMinPayment returns invalid_input at exact pointers.
			if _, err := h.SaveLenderLoan(ctx, planning.LenderLoan{
				ID:        "bare-loan",
				Date:      "2026-01-01",
				Principal: mustUSD(t, "1000.00"),
			}); err != nil {
				t.Fatal(err)
			}
			if _, err := h.CompareDebtPayoff(ctx, planning.CompareDebtPayoffRequest{
				AsOf:                "2026-01-31",
				ExtraMonthlyPayment: mustUSD(t, "0.00"),
				SavedLoans:          []planning.SavedDebtPayoffSelection{{LoanID: "bare-loan", MinPayment: new(mustUSD(t, "50.00"))}},
			}); !errors.Is(err, planning.ErrInvalidInput) {
				t.Fatalf("expected ErrInvalidInput for missing APR, got %v", err)
			} else if ptr, _ := planning.InputPointer(err); ptr != "/savedLoans/0/apr" {
				t.Fatalf("missing APR pointer = %q, want /savedLoans/0/apr", ptr)
			}

			if _, err := h.CompareDebtPayoff(ctx, planning.CompareDebtPayoffRequest{
				AsOf:                "2026-01-31",
				ExtraMonthlyPayment: mustUSD(t, "0.00"),
				SavedLoans:          []planning.SavedDebtPayoffSelection{{LoanID: "bare-loan", APR: new(0.08)}},
			}); !errors.Is(err, planning.ErrInvalidInput) {
				t.Fatalf("expected ErrInvalidInput for missing minPayment, got %v", err)
			} else if ptr, _ := planning.InputPointer(err); ptr != "/savedLoans/0/minPayment" {
				t.Fatalf("missing minPayment pointer = %q, want /savedLoans/0/minPayment", ptr)
			}

			// 5. Validation errors when saving invalid contractual terms on LenderLoan.
			badLoans := []struct {
				name    string
				loan    planning.LenderLoan
				pointer string
			}{
				{"off-grid defaultApr", planning.LenderLoan{ID: "bad-apr", Date: "2026-01-01", Principal: mustUSD(t, "100.00"), DefaultAPR: new(0.0612501)}, "/defaultApr"},
				{"negative defaultMinPayment", planning.LenderLoan{ID: "bad-min", Date: "2026-01-01", Principal: mustUSD(t, "100.00"), DefaultMinPayment: new(mustUSD(t, "-1.00"))}, "/defaultMinPayment"},
				{"zero originalTermMonths", planning.LenderLoan{ID: "bad-term", Date: "2026-01-01", Principal: mustUSD(t, "100.00"), OriginalTermMonths: new(0)}, "/originalTermMonths"},
				{"term > 600", planning.LenderLoan{ID: "bad-term2", Date: "2026-01-01", Principal: mustUSD(t, "100.00"), OriginalTermMonths: new(601)}, "/originalTermMonths"},
				{"zero monthlyPI", planning.LenderLoan{ID: "bad-pi", Date: "2026-01-01", Principal: mustUSD(t, "100.00"), MonthlyPI: new(mustUSD(t, "0.00"))}, "/monthlyPI"},
				{"pmi months > originalTermMonths", planning.LenderLoan{ID: "bad-pmi", Date: "2026-01-01", Principal: mustUSD(t, "100.00"), OriginalTermMonths: new(24), PMI: &planning.MortgagePMIQuote{Monthly: mustUSD(t, "50.00"), Months: 36}}, "/pmi/months"},
				{"pmi zero amount positive months", planning.LenderLoan{ID: "bad-pmi2", Date: "2026-01-01", Principal: mustUSD(t, "100.00"), PMI: &planning.MortgagePMIQuote{Monthly: mustUSD(t, "0.00"), Months: 12}}, "/pmi"},
			}
			for _, tc := range badLoans {
				t.Run("save-"+tc.name, func(t *testing.T) {
					_, err := h.SaveLenderLoan(ctx, tc.loan)
					if !errors.Is(err, planning.ErrInvalidInput) {
						t.Fatalf("expected ErrInvalidInput, got %v", err)
					}
					if ptr, _ := planning.InputPointer(err); ptr != tc.pointer {
						t.Fatalf("pointer = %q, want %q (err=%v)", ptr, tc.pointer, err)
					}
				})
			}
		})
	}
}
