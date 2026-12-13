package planning_test

import (
	"context"
	"encoding/json"
	"errors"
	"math/big"
	"reflect"
	"testing"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/planning"
)

func inhUSD(t *testing.T, amount string) *planning.USD {
	t.Helper()
	u, err := planning.ParseUSD(amount)
	if err != nil {
		t.Fatalf("ParseUSD(%q): %v", amount, err)
	}
	return &u
}

// independentRoundRat rounds a nonnegative rational number half-away-from-zero to an int64.
func independentRoundRat(r *big.Rat) int64 {
	num := new(big.Int).Set(r.Num())
	den := new(big.Int).Set(r.Denom())
	q, rem := new(big.Int).QuoRem(num, den, new(big.Int))
	if new(big.Int).Lsh(rem, 1).Cmp(den) >= 0 {
		q.Add(q, big.NewInt(1))
	}
	return q.Int64()
}

func independentGrowth(cents int64, bps int) int64 {
	r := new(big.Rat).Mul(big.NewRat(cents, 1), big.NewRat(int64(10000+bps), 10000))
	return independentRoundRat(r)
}

func independentDivTenths(cents, divisorTenths int64) int64 {
	r := new(big.Rat).Mul(big.NewRat(cents, 1), big.NewRat(10, divisorTenths))
	return independentRoundRat(r)
}

func independentDivInt(cents, divisor int64) int64 {
	return independentRoundRat(big.NewRat(cents, divisor))
}

func findSchedule(t *testing.T, res planning.InheritedIRAResult, strategy string) planning.InheritedIRASchedule {
	t.Helper()
	for _, s := range res.Schedules {
		if s.Strategy == strategy {
			return s
		}
	}
	t.Fatalf("strategy %q not found in %+v", strategy, res.Schedules)
	return planning.InheritedIRASchedule{}
}

func TestCompareInheritedIRANonEDBPreAndPostRBD(t *testing.T) {
	ctx := context.Background()

	// Owner born 1952-06-15 turns 73 in 2025 -> RBD is 2026-04-01.
	// Death on 2026-03-31 is 1 day BEFORE RBD (no annual RMDs years 1-9, 100% year 10).
	t.Run("pre-RBD boundary 2026-03-31 with 500bps and non-round balance", func(t *testing.T) {
		res, err := planning.CompareInheritedIRA(ctx, planning.InheritedIRARequest{
			AccountType:          planning.InheritedIRAAccountTraditional,
			PriorDecemberBalance: inhUSD(t, "100000.07"),
			AnnualReturnBps:      500,
			OwnerBirthDate:       "1952-06-15",
			OwnerDeathDate:       "2026-03-31",
			BeneficiaryBirthDate: "1982-05-10",
			BeneficiaryClass:     planning.InheritedBeneficiaryNonEDB,
		})
		if err != nil {
			t.Fatalf("CompareInheritedIRA: %v", err)
		}
		if res.Status != "complete" || res.RuleSummary == nil {
			t.Fatalf("unexpected status: %+v", res)
		}
		if res.RuleSummary.OwnerReachedRBD || res.RuleSummary.AnnualRMDsRequired || res.RuleSummary.IsEDB {
			t.Fatalf("expected pre-RBD non-EDB without annual RMDs, got %+v", res.RuleSummary)
		}
		if res.RuleSummary.RequiredBeginningDate != "2026-04-01" {
			t.Fatalf("want RBD 2026-04-01, got %q", res.RuleSummary.RequiredBeginningDate)
		}
		if res.RuleSummary.FirstRMDYear != nil {
			t.Fatalf("expected nil FirstRMDYear for pre-RBD non-EDB, got %d", *res.RuleSummary.FirstRMDYear)
		}
		if res.RuleSummary.MandatoryEmptyYear == nil || *res.RuleSummary.MandatoryEmptyYear != 2036 {
			t.Fatalf("want MandatoryEmptyYear 2036, got %v", res.RuleSummary.MandatoryEmptyYear)
		}

		minSched := findSchedule(t, res, planning.InheritedScheduleMinimumOnly)
		lvlSched := findSchedule(t, res, planning.InheritedScheduleLevel10Year)
		lumpSched := findSchedule(t, res, planning.InheritedScheduleLumpSumYear10)

		// For pre-RBD non-EDB, minimum_only and lump_sum_year_10 must be identical.
		if !reflect.DeepEqual(minSched.Rows, lumpSched.Rows) || minSched.Totals != lumpSched.Totals {
			t.Fatalf("expected minimum_only == lump_sum_year_10 for pre-RBD non-EDB")
		}

		// Independently verify all 10 years of minimum_only using exact math/big.Rat.
		bal := int64(10000007)
		for i := 0; i < 10; i++ {
			row := minSched.Rows[i]
			pre := independentGrowth(bal, 500)
			wantRMD := int64(0)
			wantWD := int64(0)
			wantTerm := false
			if i == 9 {
				wantRMD = pre
				wantWD = pre
				wantTerm = true
			}
			end := pre - wantWD
			if row.CalendarYear != 2027+i || row.PostDeathYear != i+1 || row.Table != "" || row.Divisor != nil ||
				row.IsTerminalYear != wantTerm || row.PriorDecemberBalance.Cents() != bal ||
				row.PreWithdrawalBalance.Cents() != pre || row.RequiredRMD.Cents() != wantRMD ||
				row.Withdrawal.Cents() != wantWD || row.TaxableDistribution.Cents() != wantWD ||
				row.EndingBalance.Cents() != end {
				t.Fatalf("minimum_only year %d mismatch: got %+v, want prior=%d pre=%d wd=%d end=%d", i+1, row, bal, pre, wantWD, end)
			}
			bal = end
		}
		if minSched.Totals.FinalEndingBalance.Cents() != 0 {
			t.Fatalf("expected $0.00 final balance, got %s", minSched.Totals.FinalEndingBalance)
		}

		// Independently verify all 10 years of level_10_year using exact math/big.Rat.
		bal = int64(10000007)
		var totWD int64
		for i := 0; i < 10; i++ {
			row := lvlSched.Rows[i]
			pre := independentGrowth(bal, 500)
			wd := pre
			if i < 9 {
				wd = independentDivInt(pre, int64(10-i))
			}
			end := pre - wd
			totWD += wd
			if row.PriorDecemberBalance.Cents() != bal || row.PreWithdrawalBalance.Cents() != pre ||
				row.Withdrawal.Cents() != wd || row.TaxableDistribution.Cents() != wd || row.EndingBalance.Cents() != end {
				t.Fatalf("level_10_year year %d mismatch: got %+v, want wd=%d end=%d", i+1, row, wd, end)
			}
			bal = end
		}
		if lvlSched.Totals.TotalWithdrawn.Cents() != totWD || lvlSched.Totals.FinalEndingBalance.Cents() != 0 {
			t.Fatalf("level_10_year totals mismatch: got %+v, want totalWithdrawn=%d", lvlSched.Totals, totWD)
		}
	})

	// Death on 2026-04-01 is ON RBD -> annual non-recalculated Table I RMDs years 1-9 + 100% year 10.
	t.Run("on-RBD boundary 2026-04-01 with exact Table I non-recalculated arithmetic", func(t *testing.T) {
		// Beneficiary born 1972-06-15 -> attained age 55 in 2027 (Table I = 31.6 = 316 tenths).
		// At $316,000.00 and 0 bps, non-recalculated divisors 31.6, 30.6, 29.6, ..., 23.6 produce
		// exact $10,000.00 RMDs in years 1..9 and $226,000.00 terminal empty in year 10!
		res, err := planning.CompareInheritedIRA(ctx, planning.InheritedIRARequest{
			AccountType:          planning.InheritedIRAAccountTraditional,
			PriorDecemberBalance: inhUSD(t, "316000.00"),
			AnnualReturnBps:      0,
			OwnerBirthDate:       "1952-06-15",
			OwnerDeathDate:       "2026-04-01",
			BeneficiaryBirthDate: "1972-06-15",
			BeneficiaryClass:     planning.InheritedBeneficiaryNonEDB,
		})
		if err != nil {
			t.Fatalf("CompareInheritedIRA: %v", err)
		}
		if !res.RuleSummary.OwnerReachedRBD || !res.RuleSummary.AnnualRMDsRequired || res.RuleSummary.RecalculatesDivisor {
			t.Fatalf("expected on-RBD non-EDB with non-recalculated annual RMDs, got %+v", res.RuleSummary)
		}
		if res.RuleSummary.FirstRMDYear == nil || *res.RuleSummary.FirstRMDYear != 2027 {
			t.Fatalf("want FirstRMDYear 2027, got %v", res.RuleSummary.FirstRMDYear)
		}

		minSched := findSchedule(t, res, planning.InheritedScheduleMinimumOnly)
		for i := 0; i < 9; i++ {
			row := minSched.Rows[i]
			wantDivTenths := int64(316 - 10*i)
			if row.Table != "I" || row.Divisor == nil || int64(*row.Divisor*10+0.5) != wantDivTenths {
				t.Fatalf("year %d divisor mismatch: got (%q, %v), want %d tenths", i+1, row.Table, row.Divisor, wantDivTenths)
			}
			if row.RequiredRMD.Cents() != 1000000 || row.Withdrawal.Cents() != 1000000 || row.IsTerminalYear {
				t.Fatalf("year %d expected exact $10,000.00 RMD, got %+v", i+1, row)
			}
		}
		y10 := minSched.Rows[9]
		if !y10.IsTerminalYear || y10.Table != "" || y10.Divisor != nil ||
			y10.RequiredRMD.Cents() != 22600000 || y10.Withdrawal.Cents() != 22600000 || y10.EndingBalance.Cents() != 0 {
			t.Fatalf("year 10 terminal mismatch: %+v", y10)
		}
		if minSched.Totals.TotalRequiredRMD.Cents() != 31600000 || minSched.Totals.TotalTaxableDistribution.Cents() != 31600000 {
			t.Fatalf("unexpected totals: %+v", minSched.Totals)
		}

		// level_10_year takes $31,600.00/yr at 0 bps (which exceeds annual RMD each year).
		lvlSched := findSchedule(t, res, planning.InheritedScheduleLevel10Year)
		for i, row := range lvlSched.Rows {
			if row.Withdrawal.Cents() != 3160000 {
				t.Fatalf("level_10_year year %d: want $31,600.00, got %s", i+1, row.Withdrawal)
			}
		}
	})

	// Roth IRA is ALWAYS pre-RBD under IRC §408A(c)(4), even when owner dies at age 80.
	t.Run("Roth IRA ignores owner RBD and has zero taxable distributions", func(t *testing.T) {
		res, err := planning.CompareInheritedIRA(ctx, planning.InheritedIRARequest{
			AccountType:          planning.InheritedIRAAccountRoth,
			PriorDecemberBalance: inhUSD(t, "100000.00"),
			AnnualReturnBps:      0,
			OwnerBirthDate:       "1945-06-15",
			OwnerDeathDate:       "2025-07-01",
			BeneficiaryBirthDate: "1975-06-15",
			BeneficiaryClass:     planning.InheritedBeneficiaryNonEDB,
		})
		if err != nil {
			t.Fatalf("CompareInheritedIRA Roth: %v", err)
		}
		if res.RuleSummary.OwnerReachedRBD || res.RuleSummary.AnnualRMDsRequired || res.RuleSummary.RequiredBeginningDate != "" {
			t.Fatalf("Roth IRA should always be pre-RBD without annual RMDs: %+v", res.RuleSummary)
		}
		for _, sched := range res.Schedules {
			if sched.Totals.TotalTaxableDistribution.Cents() != 0 {
				t.Fatalf("Roth strategy %s had nonzero taxable distribution: %s", sched.Strategy, sched.Totals.TotalTaxableDistribution)
			}
			if sched.Totals.TotalWithdrawn.Cents() != 10000000 || sched.Totals.FinalEndingBalance.Cents() != 0 {
				t.Fatalf("Roth strategy %s unexpected totals: %+v", sched.Strategy, sched.Totals)
			}
		}
		minSched := findSchedule(t, res, planning.InheritedScheduleMinimumOnly)
		if minSched.Rows[0].RequiredRMD.Cents() != 0 || minSched.Rows[9].RequiredRMD.Cents() != 10000000 {
			t.Fatalf("Roth non-EDB should have $0 RMD in year 1 and $100,000 in year 10")
		}
	})

	// Older beneficiary than deceased owner on/after RBD uses longer decedent ghost life expectancy.
	t.Run("older non-EDB uses longer decedent ghost life expectancy", func(t *testing.T) {
		// Owner born 1950-06-15 dies 2025-07-01 (age 75 at death, Table I = 14.8 -> year 1 ghost = 13.8).
		// Beneficiary born 1943-06-15 (age 83 in 2026, Table I = 9.3 < 13.8 -> uses ghost 13.8!).
		res, err := planning.CompareInheritedIRA(ctx, planning.InheritedIRARequest{
			AccountType:          planning.InheritedIRAAccountTraditional,
			PriorDecemberBalance: inhUSD(t, "138000.00"),
			AnnualReturnBps:      0,
			OwnerBirthDate:       "1950-06-15",
			OwnerDeathDate:       "2025-07-01",
			BeneficiaryBirthDate: "1943-06-15",
			BeneficiaryClass:     planning.InheritedBeneficiaryNonEDB,
		})
		if err != nil {
			t.Fatalf("CompareInheritedIRA older non-EDB: %v", err)
		}
		minSched := findSchedule(t, res, planning.InheritedScheduleMinimumOnly)
		if minSched.Rows[0].Divisor == nil || *minSched.Rows[0].Divisor != 13.8 || minSched.Rows[0].RequiredRMD.Cents() != 1000000 {
			t.Fatalf("expected year 1 ghost divisor 13.8 ($10,000.00), got %+v", minSched.Rows[0])
		}
		if minSched.Rows[1].Divisor == nil || *minSched.Rows[1].Divisor != 12.8 || minSched.Rows[1].RequiredRMD.Cents() != 1000000 {
			t.Fatalf("expected year 2 ghost divisor 12.8 ($10,000.00), got %+v", minSched.Rows[1])
		}
	})
}

func TestCompareInheritedIRAAllEDBCategories(t *testing.T) {
	ctx := context.Background()

	t.Run("surviving_spouse recalculates Table I and stretches beyond year 10", func(t *testing.T) {
		// Owner born 1950-06-15 dies 2025-07-01 (on/after RBD).
		// Spouse born 1971-06-15 -> age 55 in 2026 (Table I = 31.6), age 56 in 2027 (30.6), age 57 in 2028 (29.8 recalculated vs 29.6 non-recalculated!).
		res, err := planning.CompareInheritedIRA(ctx, planning.InheritedIRARequest{
			AccountType:          planning.InheritedIRAAccountTraditional,
			PriorDecemberBalance: inhUSD(t, "316000.00"),
			AnnualReturnBps:      0,
			OwnerBirthDate:       "1950-06-15",
			OwnerDeathDate:       "2025-07-01",
			BeneficiaryBirthDate: "1971-06-15",
			BeneficiaryClass:     planning.InheritedBeneficiarySurvivingSpouse,
			Years:                12,
		})
		if err != nil {
			t.Fatalf("CompareInheritedIRA surviving_spouse: %v", err)
		}
		if !res.RuleSummary.IsEDB || !res.RuleSummary.RecalculatesDivisor || res.RuleSummary.MandatoryEmptyYear != nil {
			t.Fatalf("unexpected surviving_spouse summary: %+v", res.RuleSummary)
		}
		minSched := findSchedule(t, res, planning.InheritedScheduleMinimumOnly)
		if len(minSched.Rows) != 12 {
			t.Fatalf("want 12 rows, got %d", len(minSched.Rows))
		}
		// Year 3 (2028, age 57): recalculated Table I = 29.8, prior balance $296,000.00 -> round($296,000 / 29.8) = $9,932.89.
		y3 := minSched.Rows[2]
		wantY3 := independentDivTenths(29600000, 298)
		if y3.Divisor == nil || *y3.Divisor != 29.8 || y3.RequiredRMD.Cents() != wantY3 {
			t.Fatalf("surviving_spouse year 3 mismatch: got div=%v rmd=%s, want 29.8 / %d", y3.Divisor, y3.RequiredRMD, wantY3)
		}
		// Year 10 is NOT terminal for surviving_spouse; year 12 still has positive ending balance.
		if minSched.Rows[9].IsTerminalYear || minSched.Totals.FinalEndingBalance.Cents() <= 0 {
			t.Fatalf("expected surviving_spouse minimum_only to stretch past year 10, got %+v", minSched.Totals)
		}
		// Meanwhile level_10_year and lump_sum_year_10 empty in year 10 and have $0 in years 11-12.
		for _, strat := range []string{planning.InheritedScheduleLevel10Year, planning.InheritedScheduleLumpSumYear10} {
			s := findSchedule(t, res, strat)
			if s.Rows[9].EndingBalance.Cents() != 0 || s.Rows[10].Withdrawal.Cents() != 0 || s.Totals.FinalEndingBalance.Cents() != 0 {
				t.Fatalf("expected %s to empty in year 10, got y10=%+v y11=%+v", strat, s.Rows[9], s.Rows[10])
			}
		}
	})

	t.Run("surviving_spouse pre-RBD delays RMDs until owner applicable age year", func(t *testing.T) {
		// Owner born 1960-05-10 (applicable age 75 -> 2035) dies 2025-07-01 (pre-RBD).
		res, err := planning.CompareInheritedIRA(ctx, planning.InheritedIRARequest{
			AccountType:          planning.InheritedIRAAccountTraditional,
			PriorDecemberBalance: inhUSD(t, "100000.00"),
			AnnualReturnBps:      0,
			OwnerBirthDate:       "1960-05-10",
			OwnerDeathDate:       "2025-07-01",
			BeneficiaryBirthDate: "1962-05-10",
			BeneficiaryClass:     planning.InheritedBeneficiarySurvivingSpouse,
			Years:                11,
		})
		if err != nil {
			t.Fatalf("CompareInheritedIRA surviving_spouse pre-RBD: %v", err)
		}
		if res.RuleSummary.FirstRMDYear == nil || *res.RuleSummary.FirstRMDYear != 2035 {
			t.Fatalf("want FirstRMDYear 2035, got %v", res.RuleSummary.FirstRMDYear)
		}
		minSched := findSchedule(t, res, planning.InheritedScheduleMinimumOnly)
		// 2026..2034 (years 1..9): $0.00 RMD.
		for i := 0; i < 9; i++ {
			if minSched.Rows[i].RequiredRMD.Cents() != 0 || minSched.Rows[i].Divisor != nil {
				t.Fatalf("expected $0 delayed RMD in %d, got %+v", 2026+i, minSched.Rows[i])
			}
		}
		// 2035 (year 10): spouse attained age 73 -> Table I = 16.4 -> round($100,000 / 16.4) = $6,097.56.
		want2035 := independentDivTenths(10000000, 164)
		if minSched.Rows[9].CalendarYear != 2035 || minSched.Rows[9].Divisor == nil || *minSched.Rows[9].Divisor != 16.4 || minSched.Rows[9].RequiredRMD.Cents() != want2035 {
			t.Fatalf("2035 spouse RMD mismatch: got %+v, want div=16.4 rmd=%d", minSched.Rows[9], want2035)
		}
	})

	for _, class := range []string{
		planning.InheritedBeneficiaryDisabled,
		planning.InheritedBeneficiaryChronicallyIll,
		planning.InheritedBeneficiaryNotMoreThan10YYounger,
	} {
		t.Run("adult non-spouse EDB "+class, func(t *testing.T) {
			// Owner born 1960-06-15 dies 2025-07-01 (pre-RBD).
			// Beneficiary born 1970-06-15 (EXACTLY 10 years younger -> eligible for not_more_than_10_years_younger too!).
			// Age 56 in 2026 -> Table I = 30.6 -> non-recalculated 30.6, 29.6, 28.6...
			res, err := planning.CompareInheritedIRA(ctx, planning.InheritedIRARequest{
				AccountType:          planning.InheritedIRAAccountTraditional,
				PriorDecemberBalance: inhUSD(t, "306000.00"),
				AnnualReturnBps:      0,
				OwnerBirthDate:       "1960-06-15",
				OwnerDeathDate:       "2025-07-01",
				BeneficiaryBirthDate: "1970-06-15",
				BeneficiaryClass:     class,
				Years:                12,
			})
			if err != nil {
				t.Fatalf("CompareInheritedIRA %s: %v", class, err)
			}
			if !res.RuleSummary.IsEDB || res.RuleSummary.RecalculatesDivisor || res.RuleSummary.MandatoryEmptyYear != nil {
				t.Fatalf("%s unexpected summary: %+v", class, res.RuleSummary)
			}
			minSched := findSchedule(t, res, planning.InheritedScheduleMinimumOnly)
			// Year 1..12: non-recalculated 30.6, 29.6, ..., 19.6 -> exact $10,000.00/yr, closing at $186,000.00!
			for i := 0; i < 12; i++ {
				if minSched.Rows[i].RequiredRMD.Cents() != 1000000 || minSched.Rows[i].IsTerminalYear {
					t.Fatalf("%s year %d expected $10,000.00, got %+v", class, i+1, minSched.Rows[i])
				}
			}
			if minSched.Totals.FinalEndingBalance.Cents() != 18600000 {
				t.Fatalf("%s want $186,000.00 ending balance, got %s", class, minSched.Totals.FinalEndingBalance)
			}
		})
	}

	t.Run("elderly disabled EDB divisor exhaustion under Treas. Reg. 1.401(a)(9)-5(e)(4)", func(t *testing.T) {
		// Beneficiary age 95 in 2026 -> Table I = 4.0 (40 tenths).
		// Year 1: 4.0 ($10,000), Year 2: 3.0 ($10,000), Year 3: 2.0 ($10,000), Year 4: 1.0 <= 1.0 -> terminal 100% ($10,000), Year 5: $0!
		res, err := planning.CompareInheritedIRA(ctx, planning.InheritedIRARequest{
			AccountType:          planning.InheritedIRAAccountTraditional,
			PriorDecemberBalance: inhUSD(t, "40000.00"),
			AnnualReturnBps:      0,
			OwnerBirthDate:       "1955-06-15",
			OwnerDeathDate:       "2025-07-01",
			BeneficiaryBirthDate: "1931-06-15",
			BeneficiaryClass:     planning.InheritedBeneficiaryDisabled,
			Years:                5,
		})
		if err != nil {
			t.Fatalf("CompareInheritedIRA elderly disabled: %v", err)
		}
		minSched := findSchedule(t, res, planning.InheritedScheduleMinimumOnly)
		if !minSched.Rows[3].IsTerminalYear || minSched.Rows[3].Withdrawal.Cents() != 1000000 || minSched.Rows[3].EndingBalance.Cents() != 0 {
			t.Fatalf("expected year 4 terminal empty, got %+v", minSched.Rows[3])
		}
		if minSched.Rows[4].IsTerminalYear || minSched.Rows[4].Withdrawal.Cents() != 0 || minSched.Rows[4].RequiredRMD.Cents() != 0 {
			t.Fatalf("expected year 5 post-empty zero row, got %+v", minSched.Rows[4])
		}
	})

	t.Run("minor_child EDB stretches until age 21 then empties by age 31", func(t *testing.T) {
		// Child born 2010-06-15 (age 15 when parent dies 2025-07-01).
		// Year 1 (2026): age 16 -> Table I = 69.0.
		// Reaches majority (21) in 2031 -> mandatoryEmptyYear = 2041 (age 31, year 16 after death).
		// Default omitted Years covers all 16 years (2026..2041)!
		res, err := planning.CompareInheritedIRA(ctx, planning.InheritedIRARequest{
			AccountType:          planning.InheritedIRAAccountTraditional,
			PriorDecemberBalance: inhUSD(t, "69000.00"),
			AnnualReturnBps:      0,
			OwnerBirthDate:       "1975-06-15",
			OwnerDeathDate:       "2025-07-01",
			BeneficiaryBirthDate: "2010-06-15",
			BeneficiaryClass:     planning.InheritedBeneficiaryMinorChild,
		})
		if err != nil {
			t.Fatalf("CompareInheritedIRA minor_child: %v", err)
		}
		if res.RuleSummary.MajorityYear == nil || *res.RuleSummary.MajorityYear != 2031 {
			t.Fatalf("want MajorityYear 2031, got %v", res.RuleSummary.MajorityYear)
		}
		if res.RuleSummary.MandatoryEmptyYear == nil || *res.RuleSummary.MandatoryEmptyYear != 2041 {
			t.Fatalf("want MandatoryEmptyYear 2041, got %v", res.RuleSummary.MandatoryEmptyYear)
		}
		minSched := findSchedule(t, res, planning.InheritedScheduleMinimumOnly)
		if len(minSched.Rows) != 16 {
			t.Fatalf("want 16 rows (2026..2041), got %d", len(minSched.Rows))
		}
		// Years 1..15 (ages 16..30): divisors 69.0, 68.0, ..., 55.0 -> exact $1,000.00/yr!
		for i := 0; i < 15; i++ {
			if minSched.Rows[i].RequiredRMD.Cents() != 100000 || minSched.Rows[i].IsTerminalYear {
				t.Fatalf("minor_child year %d expected $1,000.00, got %+v", i+1, minSched.Rows[i])
			}
		}
		// Year 16 (2041, age 31): terminal empty of remaining $54,000.00!
		last := minSched.Rows[15]
		if last.CalendarYear != 2041 || last.BeneficiaryAge != 31 || !last.IsTerminalYear ||
			last.RequiredRMD.Cents() != 5400000 || last.Withdrawal.Cents() != 5400000 || last.EndingBalance.Cents() != 0 {
			t.Fatalf("minor_child terminal age-31 row mismatch: %+v", last)
		}

		// At zero return, $69,000 / 16 is $4,312.50 every year. The lump
		// sum pays only the $1,000 RMD for 15 years, leaving $54,000.
		for _, tc := range []struct {
			strategy      string
			annual, final int64
		}{
			{planning.InheritedScheduleLevel10Year, 431_250, 431_250},
			{planning.InheritedScheduleLumpSumYear10, 100_000, 5_400_000},
		} {
			rows := findSchedule(t, res, tc.strategy).Rows
			if len(rows) != 16 {
				t.Fatalf("%s: want 16 rows, got %d", tc.strategy, len(rows))
			}
			for i, row := range rows {
				want := tc.annual
				if i == 15 {
					want = tc.final
				}
				balance := 6_900_000 - int64(i)*tc.annual - want
				if row.CalendarYear != 2026+i || row.Withdrawal.Cents() != want || row.EndingBalance.Cents() != balance || row.IsTerminalYear != (i == 15) {
					t.Fatalf("%s year %d: want withdrawal %d and ending balance %d cents, got %+v", tc.strategy, 2026+i, want, balance, row)
				}
			}
		}
	})
}

func TestCompareInheritedIRAUnsupportedAndMidWindow(t *testing.T) {
	ctx := context.Background()

	t.Run("trust, estate, pre-2020 death, and specialCircumstances return status unsupported", func(t *testing.T) {
		for _, tc := range []struct {
			name     string
			req      planning.InheritedIRARequest
			wantCode string
			wantPtr  string
		}{
			{
				name: "trust without beneficiaryBirthDate",
				req: planning.InheritedIRARequest{
					AccountType:          planning.InheritedIRAAccountTraditional,
					PriorDecemberBalance: inhUSD(t, "100000.00"),
					OwnerBirthDate:       "1955-06-15",
					OwnerDeathDate:       "2025-07-01",
					BeneficiaryClass:     planning.InheritedBeneficiaryTrust,
				},
				wantCode: "trust_beneficiary",
				wantPtr:  "/beneficiaryClass",
			},
			{
				name: "estate without beneficiaryBirthDate",
				req: planning.InheritedIRARequest{
					AccountType:          planning.InheritedIRAAccountTraditional,
					PriorDecemberBalance: inhUSD(t, "100000.00"),
					OwnerBirthDate:       "1955-06-15",
					OwnerDeathDate:       "2025-07-01",
					BeneficiaryClass:     planning.InheritedBeneficiaryEstate,
				},
				wantCode: "estate_beneficiary",
				wantPtr:  "/beneficiaryClass",
			},
			{
				name: "pre-2020 death 2019-12-31",
				req: planning.InheritedIRARequest{
					AccountType:          planning.InheritedIRAAccountTraditional,
					PriorDecemberBalance: inhUSD(t, "100000.00"),
					OwnerBirthDate:       "1945-06-15",
					OwnerDeathDate:       "2019-12-31",
					BeneficiaryBirthDate: "1975-06-15",
					BeneficiaryClass:     planning.InheritedBeneficiaryNonEDB,
				},
				wantCode: "pre_2020_death",
				wantPtr:  "/ownerDeathDate",
			},
			{
				name: "special circumstance successor_beneficiary",
				req: planning.InheritedIRARequest{
					AccountType:          planning.InheritedIRAAccountTraditional,
					PriorDecemberBalance: inhUSD(t, "100000.00"),
					OwnerBirthDate:       "1955-06-15",
					OwnerDeathDate:       "2025-07-01",
					BeneficiaryBirthDate: "1985-06-15",
					BeneficiaryClass:     planning.InheritedBeneficiaryNonEDB,
					SpecialCircumstances: []string{"successor_beneficiary"},
				},
				wantCode: "successor_beneficiary",
				wantPtr:  "/specialCircumstances/0",
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				res, err := planning.CompareInheritedIRA(ctx, tc.req)
				if err != nil {
					t.Fatalf("CompareInheritedIRA(%s): %v", tc.name, err)
				}
				if res.Status != "unsupported" || res.RuleSummary != nil || len(res.Schedules) != 0 {
					t.Fatalf("%s expected unsupported empty result, got %+v", tc.name, res)
				}
				if len(res.UnsupportedElections) != 1 || res.UnsupportedElections[0].Code != tc.wantCode || res.UnsupportedElections[0].Pointer != tc.wantPtr {
					t.Fatalf("%s unexpected unsupportedElections: %+v", tc.name, res.UnsupportedElections)
				}
			})
		}

		// Adjacent post-SECURE boundary 2020-01-01 must be supported (complete).
		res2020, err := planning.CompareInheritedIRA(ctx, planning.InheritedIRARequest{
			AccountType:          planning.InheritedIRAAccountTraditional,
			PriorDecemberBalance: inhUSD(t, "100000.00"),
			OwnerBirthDate:       "1955-06-15",
			OwnerDeathDate:       "2020-01-01",
			BeneficiaryBirthDate: "1985-06-15",
			BeneficiaryClass:     planning.InheritedBeneficiaryNonEDB,
		})
		if err != nil || res2020.Status != "complete" {
			t.Fatalf("expected 2020-01-01 death to be supported, got status=%q err=%v", res2020.Status, err)
		}
	})

	t.Run("mid-window firstCalendarYear preserves year-1 divisor anchor", func(t *testing.T) {
		// Owner born 1948-06-15 (on/after RBD) dies 2023-06-15.
		// Beneficiary born 1969-06-15 -> age 55 in 2024 (year 1, Table I = 31.6).
		// Starting projection in 2026 (postDeathYear 3): divisor = 31.6 - 2.0 = 29.6; 8 years left (2026..2033).
		res, err := planning.CompareInheritedIRA(ctx, planning.InheritedIRARequest{
			AccountType:          planning.InheritedIRAAccountTraditional,
			PriorDecemberBalance: inhUSD(t, "296000.00"),
			AnnualReturnBps:      0,
			OwnerBirthDate:       "1948-06-15",
			OwnerDeathDate:       "2023-06-15",
			BeneficiaryBirthDate: "1969-06-15",
			BeneficiaryClass:     planning.InheritedBeneficiaryNonEDB,
			FirstCalendarYear:    2026,
		})
		if err != nil {
			t.Fatalf("mid-window CompareInheritedIRA: %v", err)
		}
		minSched := findSchedule(t, res, planning.InheritedScheduleMinimumOnly)
		if len(minSched.Rows) != 8 || minSched.Rows[0].CalendarYear != 2026 || minSched.Rows[0].PostDeathYear != 3 {
			t.Fatalf("unexpected mid-window span: len=%d first=%+v", len(minSched.Rows), minSched.Rows[0])
		}
		if minSched.Rows[0].Divisor == nil || *minSched.Rows[0].Divisor != 29.6 || minSched.Rows[0].RequiredRMD.Cents() != 1000000 {
			t.Fatalf("expected divisor 29.6 ($10,000.00), got %+v", minSched.Rows[0])
		}
		lvlSched := findSchedule(t, res, planning.InheritedScheduleLevel10Year)
		// $296,000 / 8 = $37,000.00 per year for 8 years!
		if lvlSched.Rows[0].Withdrawal.Cents() != 3700000 || lvlSched.Rows[7].EndingBalance.Cents() != 0 {
			t.Fatalf("expected level_10_year $37,000.00/yr over remaining 8 years, got y0=%+v y7=%+v", lvlSched.Rows[0], lvlSched.Rows[7])
		}
	})
}

func TestHouseholdCompareInheritedIRAParityAndErrors(t *testing.T) {
	ctx := context.Background()
	h, err := planning.WithStore(memory.New())
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()

	// Save a traditional-ira with both 2025-12-31 ($316,010.07) and 2026-06-30 ($330,000.00) statements.
	if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
		Account: planning.InvestmentAccount{
			ID: "inh-trad", Name: "Inherited Traditional IRA", Institution: "Example Custodian",
			Kind: "traditional-ira", Owners: []string{"Morgan"}, AsOf: "2025-12-31",
			Balance: planning.KnownBalance(*inhUSD(t, "316010.07")),
		},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
		Revision: "1",
		Account: planning.InvestmentAccount{
			ID: "inh-trad", Name: "Inherited Traditional IRA", Institution: "Example Custodian",
			Kind: "traditional-ira", Owners: []string{"Morgan"}, AsOf: "2026-06-30",
			Balance: planning.KnownBalance(*inhUSD(t, "330000.00")),
		},
	}); err != nil {
		t.Fatal(err)
	}
	// Save a roth-ira and an ineligible 401k.
	if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
		Account: planning.InvestmentAccount{
			ID: "inh-roth", Name: "Inherited Roth IRA", Institution: "Example Custodian",
			Kind: "roth-ira", Owners: []string{"Morgan"}, AsOf: "2025-12-31",
			Balance: planning.KnownBalance(*inhUSD(t, "100010.07")),
		},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
		Account: planning.InvestmentAccount{
			ID: "work-401k", Name: "401k", Institution: "Example Custodian",
			Kind: "401k", Owners: []string{"Morgan"}, AsOf: "2025-12-31",
			Balance: planning.KnownBalance(*inhUSD(t, "50000.00")),
		},
	}); err != nil {
		t.Fatal(err)
	}
	// Save an account without 2025-12-31 valuation.
	if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
		Account: planning.InvestmentAccount{
			ID: "no-dec31", Name: "Wrong Date IRA", Institution: "Example Custodian",
			Kind: "traditional-ira", Owners: []string{"Morgan"}, AsOf: "2025-09-30",
			Balance: planning.KnownBalance(*inhUSD(t, "50000.00")),
		},
	}); err != nil {
		t.Fatal(err)
	}

	// Saved traditional-ira must equal standalone CompareInheritedIRA with $316,010.07.
	savedTrad, err := h.CompareInheritedIRA(ctx, planning.InheritedIRARequest{
		AccountID:            "inh-trad",
		AnnualReturnBps:      400,
		OwnerBirthDate:       "1950-06-15",
		OwnerDeathDate:       "2025-07-01",
		BeneficiaryBirthDate: "1971-06-15",
		BeneficiaryClass:     planning.InheritedBeneficiaryNonEDB,
	})
	if err != nil {
		t.Fatalf("saved trad: %v", err)
	}
	inlineTrad, err := planning.CompareInheritedIRA(ctx, planning.InheritedIRARequest{
		AccountType:          planning.InheritedIRAAccountTraditional,
		PriorDecemberBalance: inhUSD(t, "316010.07"),
		AnnualReturnBps:      400,
		OwnerBirthDate:       "1950-06-15",
		OwnerDeathDate:       "2025-07-01",
		BeneficiaryBirthDate: "1971-06-15",
		BeneficiaryClass:     planning.InheritedBeneficiaryNonEDB,
	})
	if err != nil {
		t.Fatalf("inline trad: %v", err)
	}
	if !reflect.DeepEqual(savedTrad, inlineTrad) {
		t.Fatalf("saved traditional-ira diverged from inline:\nsaved=%+v\ninline=%+v", savedTrad, inlineTrad)
	}

	// Saved roth-ira must equal standalone Roth CompareInheritedIRA.
	savedRoth, err := h.CompareInheritedIRA(ctx, planning.InheritedIRARequest{
		AccountID:            "inh-roth",
		OwnerBirthDate:       "1950-06-15",
		OwnerDeathDate:       "2025-07-01",
		BeneficiaryBirthDate: "1971-06-15",
		BeneficiaryClass:     planning.InheritedBeneficiaryNonEDB,
	})
	if err != nil {
		t.Fatalf("saved roth: %v", err)
	}
	inlineRoth, err := planning.CompareInheritedIRA(ctx, planning.InheritedIRARequest{
		AccountType:          planning.InheritedIRAAccountRoth,
		PriorDecemberBalance: inhUSD(t, "100010.07"),
		OwnerBirthDate:       "1950-06-15",
		OwnerDeathDate:       "2025-07-01",
		BeneficiaryBirthDate: "1971-06-15",
		BeneficiaryClass:     planning.InheritedBeneficiaryNonEDB,
	})
	if err != nil {
		t.Fatalf("inline roth: %v", err)
	}
	if !reflect.DeepEqual(savedRoth, inlineRoth) {
		t.Fatalf("saved roth-ira diverged from inline")
	}

	// Missing account -> ErrNotFound with /accountId pointer.
	_, err = h.CompareInheritedIRA(ctx, planning.InheritedIRARequest{
		AccountID:            "missing",
		OwnerBirthDate:       "1950-06-15",
		OwnerDeathDate:       "2025-07-01",
		BeneficiaryBirthDate: "1971-06-15",
		BeneficiaryClass:     planning.InheritedBeneficiaryNonEDB,
	})
	if !errors.Is(err, household.ErrNotFound) {
		t.Fatalf("want ErrNotFound, got %v", err)
	}
	if ptr, _ := planning.InputPointer(err); ptr != "/accountId" {
		t.Fatalf("want /accountId pointer, got %q", ptr)
	}

	// Validation rejections with pointers.
	for _, tc := range []struct {
		name    string
		req     planning.InheritedIRARequest
		wantPtr string
	}{
		{
			name: "ineligible 401k",
			req: planning.InheritedIRARequest{
				AccountID: "work-401k", OwnerBirthDate: "1950-06-15", OwnerDeathDate: "2025-07-01",
				BeneficiaryBirthDate: "1971-06-15", BeneficiaryClass: planning.InheritedBeneficiaryNonEDB,
			},
			wantPtr: "/accountId",
		},
		{
			name: "missing prior Dec 31 statement",
			req: planning.InheritedIRARequest{
				AccountID: "no-dec31", OwnerBirthDate: "1950-06-15", OwnerDeathDate: "2025-07-01",
				BeneficiaryBirthDate: "1971-06-15", BeneficiaryClass: planning.InheritedBeneficiaryNonEDB,
			},
			wantPtr: "/accountId",
		},
		{
			name: "accountType mismatch",
			req: planning.InheritedIRARequest{
				AccountID: "inh-trad", AccountType: planning.InheritedIRAAccountRoth,
				OwnerBirthDate: "1950-06-15", OwnerDeathDate: "2025-07-01",
				BeneficiaryBirthDate: "1971-06-15", BeneficiaryClass: planning.InheritedBeneficiaryNonEDB,
			},
			wantPtr: "/accountType",
		},
		{
			name: "accountId and priorDecemberBalance conflict",
			req: planning.InheritedIRARequest{
				AccountID: "inh-trad", PriorDecemberBalance: inhUSD(t, "100.00"),
				OwnerBirthDate: "1950-06-15", OwnerDeathDate: "2025-07-01",
				BeneficiaryBirthDate: "1971-06-15", BeneficiaryClass: planning.InheritedBeneficiaryNonEDB,
			},
			wantPtr: "/priorDecemberBalance",
		},
		{
			name: "not_more_than_10_years_younger violated by 1 day",
			req: planning.InheritedIRARequest{
				AccountType: planning.InheritedIRAAccountTraditional, PriorDecemberBalance: inhUSD(t, "100000.00"),
				OwnerBirthDate: "1960-06-15", OwnerDeathDate: "2025-07-01",
				BeneficiaryBirthDate: "1970-06-16", BeneficiaryClass: planning.InheritedBeneficiaryNotMoreThan10YYounger,
			},
			wantPtr: "/beneficiaryBirthDate",
		},
		{
			name: "minor_child already 21 on ownerDeathDate",
			req: planning.InheritedIRARequest{
				AccountType: planning.InheritedIRAAccountTraditional, PriorDecemberBalance: inhUSD(t, "100000.00"),
				OwnerBirthDate: "1975-06-15", OwnerDeathDate: "2026-06-15",
				BeneficiaryBirthDate: "2005-06-15", BeneficiaryClass: planning.InheritedBeneficiaryMinorChild,
			},
			wantPtr: "/beneficiaryBirthDate",
		},
		{
			name: "ownerDeathDate before ownerBirthDate",
			req: planning.InheritedIRARequest{
				AccountType: planning.InheritedIRAAccountTraditional, PriorDecemberBalance: inhUSD(t, "100000.00"),
				OwnerBirthDate: "1960-06-15", OwnerDeathDate: "1959-06-15",
				BeneficiaryBirthDate: "1985-06-15", BeneficiaryClass: planning.InheritedBeneficiaryNonEDB,
			},
			wantPtr: "/ownerDeathDate",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := h.CompareInheritedIRA(ctx, tc.req)
			if err == nil {
				t.Fatalf("%s: expected error", tc.name)
			}
			if ptr, _ := planning.InputPointer(err); ptr != tc.wantPtr {
				t.Fatalf("%s: want pointer %q, got %q (err=%v)", tc.name, tc.wantPtr, ptr, err)
			}
		})
	}

	// Standalone rejects accountId.
	if _, err := planning.CompareInheritedIRA(ctx, planning.InheritedIRARequest{
		AccountID: "inh-trad", OwnerBirthDate: "1950-06-15", OwnerDeathDate: "2025-07-01",
		BeneficiaryBirthDate: "1971-06-15", BeneficiaryClass: planning.InheritedBeneficiaryNonEDB,
	}); err == nil {
		t.Fatal("expected standalone CompareInheritedIRA to reject accountId")
	}

	// Strict JSON unmarshal rejects unknown keys and blank accountId.
	var decoded planning.InheritedIRARequest
	if err := json.Unmarshal([]byte(`{"unknown":1}`), &decoded); err == nil {
		t.Fatal("expected unknown field error")
	}
	if err := json.Unmarshal([]byte(`{"accountId":"","ownerBirthDate":"1950-06-15","ownerDeathDate":"2025-07-01","beneficiaryClass":"non_edb"}`), &decoded); err == nil {
		t.Fatal("expected blank accountId error")
	}
}
