package planning

import (
	"errors"
	"math"
	"math/big"
	"testing"
)

func TestGoalCompounding(t *testing.T) {
	t.Parallel()

	t.Run("roundRatHalfToEven banker rounding ties and signs", func(t *testing.T) {
		cases := []struct {
			num, den int64
			want     int64
		}{
			{0, 1, 0},
			{1, 2, 0},   // +0.5 -> 0 (even)
			{3, 2, 2},   // +1.5 -> 2 (even)
			{5, 2, 2},   // +2.5 -> 2 (even)
			{7, 2, 4},   // +3.5 -> 4 (even)
			{-1, 2, 0},  // -0.5 -> 0 (even)
			{-3, 2, -2}, // -1.5 -> -2 (even)
			{-5, 2, -2}, // -2.5 -> -2 (even)
			{-7, 2, -4}, // -3.5 -> -4 (even)
			{501, 200, 3},
			{499, 200, 2},
			{-501, 200, -3},
		}
		for _, tc := range cases {
			got, err := roundRatHalfToEven(big.NewRat(tc.num, tc.den))
			if err != nil {
				t.Fatalf("roundRatHalfToEven(%d/%d) unexpected error: %v", tc.num, tc.den, err)
			}
			if got != tc.want {
				t.Fatalf("roundRatHalfToEven(%d/%d) = %d, want %d", tc.num, tc.den, got, tc.want)
			}
		}
	})

	t.Run("AllocateGoalSourceBalance and GoalHorizonMonths", func(t *testing.T) {
		alloc40, err := AllocateGoalSourceBalance(USDFromCents(10_000_000), 4000)
		if err != nil || alloc40.Cents() != 4_000_000 {
			t.Fatalf("40%% of $100,000.00 = (%v, %v), want $40,000.00", alloc40, err)
		}
		alloc60, err := AllocateGoalSourceBalance(USDFromCents(10_000_000), 6000)
		if err != nil || alloc60.Cents() != 6_000_000 {
			t.Fatalf("60%% of $100,000.00 = (%v, %v), want $60,000.00", alloc60, err)
		}
		// Half-cent tie: 1 cent * 5000 / 10000 = 0.5 -> 0; 3 cents * 5000 / 10000 = 1.5 -> 2.
		tie0, err := AllocateGoalSourceBalance(USDFromCents(1), 5000)
		if err != nil || tie0.Cents() != 0 {
			t.Fatalf("tie0 = (%v, %v), want 0", tie0, err)
		}
		tie2, err := AllocateGoalSourceBalance(USDFromCents(3), 5000)
		if err != nil || tie2.Cents() != 2 {
			t.Fatalf("tie2 = (%v, %v), want 2", tie2, err)
		}

		m120, err := GoalHorizonMonths("2026-06-30", "2036-06-30")
		if err != nil || m120 != 120 {
			t.Fatalf("GoalHorizonMonths 10y = (%d, %v), want 120", m120, err)
		}
		mPast, err := GoalHorizonMonths("2026-06-30", "2025-01-01")
		if err != nil || mPast != 0 {
			t.Fatalf("GoalHorizonMonths past = (%d, %v), want 0", mPast, err)
		}
	})

	t.Run("Worked Case 3C real_today inflation $100,000.00 over 60m at 250 bps = $113,300.10", func(t *testing.T) {
		got, err := CompoundGoalInflationTarget(USDFromCents(10_000_000), "2026-06-30", "2031-06-30", 250)
		if err != nil {
			t.Fatalf("CompoundGoalInflationTarget failed: %v", err)
		}
		if got.Cents() != 11_330_010 {
			t.Fatalf("Case 3C nominal target = %s (%d cents), want 113300.10 (11330010 cents)", got, got.Cents())
		}
	})

	t.Run("Worked Case 1 per-source projections and minimal incremental deltaC", func(t *testing.T) {
		// 1. goal-retirement: $200,000.00 + $1,500.00/mo @ 600 bps, 120m -> $609,698.39
		retSources := []GoalCompoundingSource{
			{OpeningBalance: USDFromCents(20_000_000), MonthlyContribution: USDFromCents(150_000), AnnualReturnBps: 600},
		}
		retProj, err := ProjectOneTimeGoal(retSources, 120)
		if err != nil {
			t.Fatalf("ProjectOneTimeGoal retirement failed: %v", err)
		}
		if retProj.ProjectedFunded.Cents() != 60_969_839 {
			t.Fatalf("Case 1 retirement projected = %s, want 609698.39", retProj.ProjectedFunded)
		}
		retDelta, err := MinimalIncrementalMonthlyOneTime(retSources, 0, 120, USDFromCents(60_000_000))
		if err != nil || retDelta.Cents() != 0 {
			t.Fatalf("Case 1 retirement deltaC = (%s, %v), want 0.00", retDelta, err)
		}

		// 2. goal-education: 529 $30,000 + $200/mo @ 600 bps ($54,419.54) + brok 40% $40,000 @ 600 bps ($53,954.02)
		// Total = $108,373.56, target = $115,000.00, shortfall = $6,626.44, minimal deltaC = $94.98 ($94.97 -> $114,999.59)
		eduSources := []GoalCompoundingSource{
			{OpeningBalance: USDFromCents(4_000_000), MonthlyContribution: USDFromCents(0), AnnualReturnBps: 600},
			{OpeningBalance: USDFromCents(3_000_000), MonthlyContribution: USDFromCents(20_000), AnnualReturnBps: 600},
		}
		eduProj, err := ProjectOneTimeGoal(eduSources, 60)
		if err != nil {
			t.Fatalf("ProjectOneTimeGoal education failed: %v", err)
		}
		if eduProj.Sources[0].EndingBalance.Cents() != 5_395_402 {
			t.Fatalf("Case 1 edu brok = %s, want 53954.02", eduProj.Sources[0].EndingBalance)
		}
		if eduProj.Sources[1].EndingBalance.Cents() != 5_441_954 {
			t.Fatalf("Case 1 edu 529 = %s, want 54419.54", eduProj.Sources[1].EndingBalance)
		}
		if eduProj.ProjectedFunded.Cents() != 10_837_356 {
			t.Fatalf("Case 1 edu total = %s, want 108373.56", eduProj.ProjectedFunded)
		}
		eduTarget := USDFromCents(11_500_000)
		if gap := eduTarget.Cents() - eduProj.ProjectedFunded.Cents(); gap != 662_644 {
			t.Fatalf("Case 1 edu shortfall = %d cents, want 662644 ($6,626.44)", gap)
		}
		eduDelta, err := MinimalIncrementalMonthlyOneTime(eduSources, 1, 60, eduTarget)
		if err != nil {
			t.Fatalf("MinimalIncrementalMonthlyOneTime education failed: %v", err)
		}
		if eduDelta.Cents() != 9_498 {
			t.Fatalf("Case 1 edu deltaC = %s, want 94.98", eduDelta)
		}
		// Verify exact 1-cent boundary: $94.97 yields $114,999.59 < $115,000.00; $94.98 yields $115,000.34 >= $115,000.00.
		eduMinus1, err := compoundGoalSourceWithDelta(eduSources[1], 60, eduDelta.Cents()-1)
		if err != nil {
			t.Fatalf("edu deltaC-1c failed: %v", err)
		}
		if got := eduProj.Sources[0].EndingBalance.Cents() + eduMinus1.EndingBalance.Cents(); got != 11_499_959 {
			t.Fatalf("Case 1 edu at +$94.97 = %d cents, want 11499959 ($114,999.59)", got)
		}
		eduExact, err := compoundGoalSourceWithDelta(eduSources[1], 60, eduDelta.Cents())
		if err != nil {
			t.Fatalf("edu deltaC failed: %v", err)
		}
		if got := eduProj.Sources[0].EndingBalance.Cents() + eduExact.EndingBalance.Cents(); got != 11_500_034 {
			t.Fatalf("Case 1 edu at +$94.98 = %d cents, want 11500034 ($115,000.34)", got)
		}

		// 3. goal-home-down-payment: brok 60% ($60,000.00) + $1,800.00/mo @ 600 bps, 24m
		// Projected = $113,407.08, shortfall = $6,592.92, minimal deltaC = $259.24 ($259.23 -> $119,999.82; $259.24 -> $120,000.08)
		homeSources := []GoalCompoundingSource{
			{OpeningBalance: USDFromCents(6_000_000), MonthlyContribution: USDFromCents(180_000), AnnualReturnBps: 600},
		}
		homeProj, err := ProjectOneTimeGoal(homeSources, 24)
		if err != nil {
			t.Fatalf("ProjectOneTimeGoal home failed: %v", err)
		}
		if homeProj.ProjectedFunded.Cents() != 11_340_708 {
			t.Fatalf("Case 1 home projected = %s, want 113407.08", homeProj.ProjectedFunded)
		}
		homeTarget := USDFromCents(12_000_000)
		if gap := homeTarget.Cents() - homeProj.ProjectedFunded.Cents(); gap != 659_292 {
			t.Fatalf("Case 1 home shortfall = %d cents, want 659292 ($6,592.92)", gap)
		}
		homeDelta, err := MinimalIncrementalMonthlyOneTime(homeSources, 0, 24, homeTarget)
		if err != nil {
			t.Fatalf("MinimalIncrementalMonthlyOneTime home failed: %v", err)
		}
		if homeDelta.Cents() != 25_924 {
			t.Fatalf("Case 1 home deltaC = %s, want 259.24", homeDelta)
		}
		homeMinus1, err := compoundGoalSourceWithDelta(homeSources[0], 24, homeDelta.Cents()-1)
		if err != nil {
			t.Fatalf("home deltaC-1c failed: %v", err)
		}
		if homeMinus1.EndingBalance.Cents() != 11_999_982 {
			t.Fatalf("Case 1 home at +$259.23 = %s, want 119999.82", homeMinus1.EndingBalance)
		}
		homeExact, err := compoundGoalSourceWithDelta(homeSources[0], 24, homeDelta.Cents())
		if err != nil {
			t.Fatalf("home deltaC failed: %v", err)
		}
		if homeExact.EndingBalance.Cents() != 12_000_008 {
			t.Fatalf("Case 1 home at +$259.24 = %s, want 120000.08", homeExact.EndingBalance)
		}
	})

	t.Run("Worked Case 2 per-month shock contribution schedule", func(t *testing.T) {
		retContribs := make([]USD, 120)
		for i := range retContribs {
			if i < 6 {
				retContribs[i] = USDFromCents(50_000)
			} else {
				retContribs[i] = USDFromCents(150_000)
			}
		}
		retSources := []GoalCompoundingSource{
			{OpeningBalance: USDFromCents(20_000_000), MonthlyContributions: retContribs, AnnualReturnBps: 600},
		}
		retProj, err := ProjectOneTimeGoal(retSources, 120)
		if err != nil {
			t.Fatalf("Case 2 retirement failed: %v", err)
		}
		if retProj.ProjectedFunded.Cents() != 59_897_048 {
			t.Fatalf("Case 2 retirement projected = %s, want 598970.48", retProj.ProjectedFunded)
		}
		retDelta, err := MinimalIncrementalMonthlyOneTime(retSources, 0, 120, USDFromCents(60_000_000))
		if err != nil || retDelta.Cents() != 629 {
			t.Fatalf("Case 2 retirement deltaC = (%s, %v), want 6.29", retDelta, err)
		}
	})

	t.Run("Worked Case 4 recurring 4-year college tuition debit ledger and minimal deltaC", func(t *testing.T) {
		recurrence := GoalRecurrence{
			Frequency:          GoalRecurrenceAnnual,
			OccurrenceCount:    4,
			AnnualInflationBps: 400,
		}
		occs, totalNominal, err := GenerateGoalOccurrences(USDFromCents(2_500_000), 48, recurrence)
		if err != nil {
			t.Fatalf("GenerateGoalOccurrences failed: %v", err)
		}
		if totalNominal.Cents() != 10_616_160 {
			t.Fatalf("Case 4 total nominal target = %s, want 106161.60", totalNominal)
		}
		wantOccs := []struct {
			month int
			cents int64
		}{
			{48, 2_500_000},
			{60, 2_600_000},
			{72, 2_704_000},
			{84, 2_812_160},
		}
		if len(occs) != len(wantOccs) {
			t.Fatalf("got %d occurrences, want %d", len(occs), len(wantOccs))
		}
		for i, want := range wantOccs {
			if occs[i].Month != want.month || occs[i].Amount.Cents() != want.cents {
				t.Fatalf("occ[%d] = (month=%d, amount=%s), want (month=%d, cents=%d)", i, occs[i].Month, occs[i].Amount, want.month, want.cents)
			}
		}

		sources := []GoalCompoundingSource{
			{OpeningBalance: USDFromCents(5_000_000), MonthlyContribution: USDFromCents(30_000), AnnualReturnBps: 600},
		}
		ledger, err := ProjectRecurringGoal(sources, occs)
		if err != nil {
			t.Fatalf("ProjectRecurringGoal failed: %v", err)
		}
		if ledger.TotalNominalTarget.Cents() != 10_616_160 {
			t.Fatalf("TotalNominalTarget = %s, want 106161.60", ledger.TotalNominalTarget)
		}
		if ledger.TotalFunded.Cents() != 9_734_971 {
			t.Fatalf("TotalFunded = %s, want 97349.71", ledger.TotalFunded)
		}
		if ledger.ExpectedShortfall.Cents() != 881_189 {
			t.Fatalf("ExpectedShortfall = %s, want 8811.89", ledger.ExpectedShortfall)
		}
		if ledger.EndingBalance.Cents() != 0 {
			t.Fatalf("EndingBalance = %s, want 0.00", ledger.EndingBalance)
		}

		wantEntries := []struct {
			month    int
			paid     int64
			gap      int64
			remAfter int64
		}{
			{48, 2_500_000, 0, 5_475_379},
			{60, 2_600_000, 0, 3_583_156},
			{72, 2_704_000, 0, 1_470_223},
			{84, 1_930_971, 881_189, 0},
		}
		for i, w := range wantEntries {
			e := ledger.Occurrences[i]
			if e.Month != w.month || e.Paid.Cents() != w.paid || e.Shortfall.Cents() != w.gap || e.RemainingBalance.Cents() != w.remAfter {
				t.Fatalf("entry[%d] = %+v, want %+v", i, e, w)
			}
		}

		deltaC, err := MinimalIncrementalMonthlyRecurring(sources, 0, occs)
		if err != nil {
			t.Fatalf("MinimalIncrementalMonthlyRecurring failed: %v", err)
		}
		if deltaC.Cents() != 8_467 {
			t.Fatalf("Case 4 deltaC = %s, want 84.67", deltaC)
		}

		// Verify exact 1-cent boundary: $84.66 leaves $0.96 shortfall; $84.67 leaves $0.00 shortfall & $0.10 ending balance.
		minus1, err := projectRecurringGoalWithDelta(sources, 0, deltaC.Cents()-1, occs)
		if err != nil {
			t.Fatalf("Case 4 deltaC-1c failed: %v", err)
		}
		if minus1.ExpectedShortfall.Cents() != 96 || minus1.EndingBalance.Cents() != 0 {
			t.Fatalf("Case 4 at +$84.66: shortfall=%s rem=%s, want shortfall=0.96 rem=0.00", minus1.ExpectedShortfall, minus1.EndingBalance)
		}
		exact, err := projectRecurringGoalWithDelta(sources, 0, deltaC.Cents(), occs)
		if err != nil {
			t.Fatalf("Case 4 deltaC failed: %v", err)
		}
		if exact.ExpectedShortfall.Cents() != 0 || exact.EndingBalance.Cents() != 10 {
			t.Fatalf("Case 4 at +$84.67: shortfall=%s rem=%s, want shortfall=0.00 rem=0.10", exact.ExpectedShortfall, exact.EndingBalance)
		}
	})

	t.Run("monthly and quarterly recurring schedules and negative return binary search", func(t *testing.T) {
		qOccs, qTotal, err := GenerateGoalOccurrences(USDFromCents(100_000), 3, GoalRecurrence{
			Frequency:          GoalRecurrenceQuarterly,
			OccurrenceCount:    4,
			AnnualInflationBps: 400, // +1.00% per quarter exact
		})
		if err != nil {
			t.Fatalf("quarterly occurrences failed: %v", err)
		}
		// $1,000.00, $1,010.00, $1,020.10, $1,030.30 -> $4,060.40
		if qOccs[0].Month != 3 || qOccs[1].Month != 6 || qOccs[2].Month != 9 || qOccs[3].Month != 12 {
			t.Fatalf("unexpected quarterly months: %+v", qOccs)
		}
		if qOccs[0].Amount.Cents() != 100_000 || qOccs[1].Amount.Cents() != 101_000 || qOccs[2].Amount.Cents() != 102_010 || qOccs[3].Amount.Cents() != 103_030 {
			t.Fatalf("unexpected quarterly amounts: %+v", qOccs)
		}
		if qTotal.Cents() != 406_040 {
			t.Fatalf("quarterly total = %s, want 4060.40", qTotal)
		}

		mOccs, _, err := GenerateGoalOccurrences(USDFromCents(10_000), 1, GoalRecurrence{
			Frequency:          GoalRecurrenceMonthly,
			OccurrenceCount:    3,
			AnnualInflationBps: 1200, // +1.00% per month exact
		})
		if err != nil {
			t.Fatalf("monthly occurrences failed: %v", err)
		}
		if mOccs[0].Amount.Cents() != 10_000 || mOccs[1].Amount.Cents() != 10_100 || mOccs[2].Amount.Cents() != 10_201 {
			t.Fatalf("unexpected monthly amounts: %+v", mOccs)
		}

		// Negative return (-600 bps) binary search must still converge and satisfy shortfall(deltaC-1c) > 0.
		negSources := []GoalCompoundingSource{
			{OpeningBalance: USDFromCents(100_000), MonthlyContribution: USDFromCents(0), AnnualReturnBps: -600},
		}
		negTarget := USDFromCents(200_000)
		negDelta, err := MinimalIncrementalMonthlyOneTime(negSources, 0, 12, negTarget)
		if err != nil {
			t.Fatalf("negative return deltaC failed: %v", err)
		}
		if negDelta.Cents() <= 0 {
			t.Fatalf("expected positive deltaC under negative return, got %s", negDelta)
		}
		pMinus1, err := compoundGoalSourceWithDelta(negSources[0], 12, negDelta.Cents()-1)
		if err != nil {
			t.Fatalf("neg deltaC-1c failed: %v", err)
		}
		pExact, err := compoundGoalSourceWithDelta(negSources[0], 12, negDelta.Cents())
		if err != nil {
			t.Fatalf("neg deltaC failed: %v", err)
		}
		if pMinus1.EndingBalance.Cents() >= negTarget.Cents() || pExact.EndingBalance.Cents() < negTarget.Cents() {
			t.Fatalf("binary search minimality violated: minus1=%s exact=%s target=%s", pMinus1.EndingBalance, pExact.EndingBalance, negTarget)
		}
	})

	t.Run("overflowing trial contribution does not hide representable minimum", func(t *testing.T) {
		// One source: $0 opening, $0 planned, 3,000 bps annual return, 1,200 months, $1,000,000 target.
		// At 0c/mo -> $0; at 1c/mo -> 271,476,568,530,724c; initial naive trial 83,333c overflows int64.
		sources := []GoalCompoundingSource{
			{OpeningBalance: USDFromCents(0), MonthlyContribution: USDFromCents(0), AnnualReturnBps: 3000},
		}
		proj0, err := CompoundGoalSource(sources[0], 1200)
		if err != nil || proj0.EndingBalance.Cents() != 0 {
			t.Fatalf("0c projection = (%v, %v), want 0", proj0.EndingBalance, err)
		}
		proj1, err := compoundGoalSourceWithDelta(sources[0], 1200, 1)
		if err != nil || proj1.EndingBalance.Cents() != 271_476_568_530_724 {
			t.Fatalf("1c projection = (%d, %v), want 271476568530724", proj1.EndingBalance.Cents(), err)
		}
		if _, err := compoundGoalSourceWithDelta(sources[0], 1200, 83_333); err == nil {
			t.Fatal("expected trial 83,333c/mo to overflow int64 in CompoundGoalSource")
		}

		delta, err := MinimalIncrementalMonthlyOneTime(sources, 0, 1200, USDFromCents(100_000_000))
		if err != nil {
			t.Fatalf("MinimalIncrementalMonthlyOneTime failed: %v", err)
		}
		if delta.Cents() != 1 {
			t.Fatalf("MinimalIncrementalMonthlyOneTime = %s (%d cents), want $0.01 (1 cent)", delta, delta.Cents())
		}

		// Recurring schedule with high return where initial trial overflows int64 while minimum is representable.
		highRetOccs := []GoalOccurrence{
			{Index: 0, Month: 1200, Amount: USDFromCents(100_000_000)},
		}
		recDelta, err := MinimalIncrementalMonthlyRecurring(sources, 0, highRetOccs)
		if err != nil {
			t.Fatalf("MinimalIncrementalMonthlyRecurring high-return failed: %v", err)
		}
		if recDelta.Cents() != 1 {
			t.Fatalf("MinimalIncrementalMonthlyRecurring high-return = %d cents, want 1 cent", recDelta.Cents())
		}
	})

	t.Run("full representable int64 search range for recurring schedule and adjacent-cent verification", func(t *testing.T) {
		// One zero-balance, zero-return source; first payment $100,000 at month 12;
		// 100 annual payments; 2,000 bps annual inflation.
		// Final payment at month 1200 binds at 3,450,748,944,887 cents/month; 1 cent less leaves 387 cents unpaid.
		occs, totalDue, err := GenerateGoalOccurrences(USDFromCents(10_000_000), 12, GoalRecurrence{
			Frequency:          GoalRecurrenceAnnual,
			OccurrenceCount:    100,
			AnnualInflationBps: 2000,
		})
		if err != nil {
			t.Fatalf("GenerateGoalOccurrences failed: %v", err)
		}
		if totalDue.Cents() <= 0 {
			t.Fatalf("unexpected totalDue: %s", totalDue)
		}
		sources := []GoalCompoundingSource{
			{OpeningBalance: USDFromCents(0), MonthlyContribution: USDFromCents(0), AnnualReturnBps: 0},
		}
		const wantDelta int64 = 3_450_748_944_887
		delta, err := MinimalIncrementalMonthlyRecurring(sources, 0, occs)
		if err != nil {
			t.Fatalf("MinimalIncrementalMonthlyRecurring failed: %v", err)
		}
		if delta.Cents() != wantDelta {
			t.Fatalf("MinimalIncrementalMonthlyRecurring = %d cents, want %d cents", delta.Cents(), wantDelta)
		}

		minus1, err := projectRecurringGoalWithDelta(sources, 0, wantDelta-1, occs)
		if err != nil {
			t.Fatalf("projectRecurringGoalWithDelta(delta-1) failed: %v", err)
		}
		if minus1.ExpectedShortfall.Cents() != 387 {
			t.Fatalf("shortfall at delta-1 = %d cents, want 387 cents", minus1.ExpectedShortfall.Cents())
		}
		exact, err := projectRecurringGoalWithDelta(sources, 0, wantDelta, occs)
		if err != nil {
			t.Fatalf("projectRecurringGoalWithDelta(delta) failed: %v", err)
		}
		if exact.ExpectedShortfall.Cents() != 0 {
			t.Fatalf("shortfall at delta = %d cents, want 0 cents", exact.ExpectedShortfall.Cents())
		}
	})

	t.Run("genuine result overflow vs exact MaxInt64 representable boundary", func(t *testing.T) {
		// One-time: MaxInt64 fits cleanly when opening balance is 0; -1c opening requires MaxInt64+1 (overflow).
		zeroSrc := []GoalCompoundingSource{{OpeningBalance: USDFromCents(0), AnnualReturnBps: 0}}
		gotMax, err := MinimalIncrementalMonthlyOneTime(zeroSrc, 0, 1, USDFromCents(math.MaxInt64))
		if err != nil || gotMax.Cents() != math.MaxInt64 {
			t.Fatalf("one-time MaxInt64 boundary = (%d, %v), want (%d, nil)", gotMax.Cents(), err, int64(math.MaxInt64))
		}
		negSrc := []GoalCompoundingSource{{OpeningBalance: USDFromCents(-1), AnnualReturnBps: 0}}
		if _, err := MinimalIncrementalMonthlyOneTime(negSrc, 0, 1, USDFromCents(math.MaxInt64)); err == nil {
			t.Fatal("expected genuine result overflow error when required one-time deltaC exceeds MaxInt64")
		}

		// Recurring: MaxInt64 fits cleanly when opening balance is 0; -1c opening requires MaxInt64+1 (overflow).
		maxOcc := []GoalOccurrence{{Index: 0, Month: 1, Amount: USDFromCents(math.MaxInt64)}}
		gotRecMax, err := MinimalIncrementalMonthlyRecurring(zeroSrc, 0, maxOcc)
		if err != nil || gotRecMax.Cents() != math.MaxInt64 {
			t.Fatalf("recurring MaxInt64 boundary = (%d, %v), want (%d, nil)", gotRecMax.Cents(), err, int64(math.MaxInt64))
		}
		if _, err := MinimalIncrementalMonthlyRecurring(negSrc, 0, maxOcc); err == nil {
			t.Fatal("expected genuine result overflow error when required recurring deltaC exceeds MaxInt64")
		}
	})

	t.Run("error boundaries", func(t *testing.T) {
		src := []GoalCompoundingSource{{OpeningBalance: USDFromCents(10_000), AnnualReturnBps: 500}}
		if _, err := MinimalIncrementalMonthlyOneTime(src, 0, 0, USDFromCents(20_000)); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("expected ErrInvalidInput for months=0, got %v", err)
		}
		if _, err := MinimalIncrementalMonthlyOneTime(src, 1, 12, USDFromCents(20_000)); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("expected ErrInvalidInput for bad primaryIdx, got %v", err)
		}
		// Recurring month-0 shortfall cannot be closed by future monthly contributions.
		m0Occs := []GoalOccurrence{
			{Index: 0, Month: 0, Amount: USDFromCents(50_000)},
			{Index: 1, Month: 12, Amount: USDFromCents(50_000)},
		}
		if _, err := MinimalIncrementalMonthlyRecurring(src, 0, m0Occs); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("expected ErrInvalidInput for month-0 recurring shortfall, got %v", err)
		}
	})
}
