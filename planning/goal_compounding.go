package planning

import (
	"errors"
	"fmt"
	"math/big"

	"github.com/KameronKales/planfi-cli/internal/contractjson"
)

const (
	goalMonthlyRateDenominator  int64 = 120000
	goalBasisPointsDenominator  int64 = 10000
	goalMaxIncrementalSearchCap int64 = 1_000_000_000_000 // $10,000,000,000.00/mo ceiling to guard overflow
)

var bigOne = big.NewInt(1)

// GoalCompoundingSource defines one funding source's exact-cent opening balance,
// uniform monthly contribution, optional per-month contribution schedule
// (0-indexed for months 1..N; when non-empty and index t-1 is in bounds, it
// overrides MonthlyContribution for month t), and exact annual nominal return
// in integer basis points.
type GoalCompoundingSource struct {
	OpeningBalance       USD
	MonthlyContribution  USD
	MonthlyContributions []USD
	AnnualReturnBps      int
}

func (s GoalCompoundingSource) contributionAt(month int) int64 {
	if idx := month - 1; idx >= 0 && idx < len(s.MonthlyContributions) {
		return s.MonthlyContributions[idx].Cents()
	}
	return s.MonthlyContribution.Cents()
}

// GoalSourceProjection holds the exact-cent result of compounding one funding
// source over a fixed number of months.
type GoalSourceProjection struct {
	OpeningBalance     USD
	TotalContributions USD
	TotalInterest      USD
	EndingBalance      USD
}

// GoalOneTimeProjection holds the exact-cent multi-source projection for a
// one-time goal.
type GoalOneTimeProjection struct {
	Months          int
	Sources         []GoalSourceProjection
	CurrentFunded   USD
	ProjectedFunded USD
}

// GoalOccurrence represents one scheduled nominal debit of a recurring goal.
type GoalOccurrence struct {
	Index  int
	Month  int
	Amount USD
}

// GoalRecurringLedgerEntry records the exact-cent debit outcome for one
// recurring occurrence.
type GoalRecurringLedgerEntry struct {
	Index            int
	Month            int
	Due              USD
	Paid             USD
	Shortfall        USD
	RemainingBalance USD
}

// GoalRecurringProjection holds the exact-cent debit ledger across all
// occurrences of a recurring goal.
type GoalRecurringProjection struct {
	LastMonth          int
	TotalNominalTarget USD
	TotalFunded        USD
	ExpectedShortfall  USD
	EndingBalance      USD
	Occurrences        []GoalRecurringLedgerEntry
	SourceEndBalances  []USD
}

// roundRatHalfToEven rounds an exact rational value r to the nearest int64
// using IEEE/banker's round-half-to-even (ties round to the even integer).
func roundRatHalfToEven(r *big.Rat) (int64, error) {
	if r == nil {
		return 0, errors.New("rational value is nil")
	}
	num := r.Num()
	den := r.Denom()
	if num.Sign() == 0 {
		return 0, nil
	}
	neg := num.Sign() < 0
	absNum := new(big.Int).Abs(num)
	q, rem := new(big.Int).QuoRem(absNum, den, new(big.Int))
	if rem.Sign() != 0 {
		twiceRem := new(big.Int).Lsh(rem, 1)
		cmp := twiceRem.Cmp(den)
		if cmp > 0 || (cmp == 0 && q.Bit(0) == 1) {
			q.Add(q, bigOne)
		}
	}
	if neg {
		q.Neg(q)
	}
	if !q.IsInt64() {
		return 0, errors.New("rounded cent value overflows int64")
	}
	return q.Int64(), nil
}

// mulDivHalfToEven computes roundHalfToEven(value * num / den) in exact
// rational arithmetic.
func mulDivHalfToEven(value, num, den int64) (int64, error) {
	if den <= 0 {
		return 0, errors.New("denominator must be positive")
	}
	if value == 0 || num == 0 {
		return 0, nil
	}
	prod := new(big.Int).Mul(big.NewInt(value), big.NewInt(num))
	r := new(big.Rat).SetFrac(prod, big.NewInt(den))
	return roundRatHalfToEven(r)
}

// AllocateGoalSourceBalance computes roundHalfToEven(sourceBalance * effectiveAllocationBps / 10000)
// in exact rational arithmetic.
func AllocateGoalSourceBalance(sourceBalance USD, effectiveAllocationBps int) (USD, error) {
	if effectiveAllocationBps < 0 || effectiveAllocationBps > HouseholdGoalMaxAllocationBps {
		return USD{}, contractjson.Invalid(fmt.Errorf("effectiveAllocationBps must be between 0 and %d", HouseholdGoalMaxAllocationBps))
	}
	cents, err := mulDivHalfToEven(sourceBalance.Cents(), int64(effectiveAllocationBps), goalBasisPointsDenominator)
	if err != nil {
		return USD{}, err
	}
	return USDFromCents(cents), nil
}

// GoalHorizonMonths computes the exact month horizon:
//
//	N = (Y_target - Y_asOf)*12 + (M_target - M_asOf)
//
// clamped to >= 0.
func GoalHorizonMonths(asOfDate, targetDate string) (int, error) {
	asOf, err := parseStrictISODate(asOfDate)
	if err != nil {
		return 0, contractjson.Invalid(fmt.Errorf("asOfDate: %w", err))
	}
	target, err := parseStrictISODate(targetDate)
	if err != nil {
		return 0, contractjson.Invalid(fmt.Errorf("targetDate: %w", err))
	}
	months := (target.Year()-asOf.Year())*12 + int(target.Month()-asOf.Month())
	if months < 0 {
		return 0, nil
	}
	return months, nil
}

// CompoundGoalInflationMonths compounds realTarget over months at exact nominal
// monthly rate annualInflationBps / 120,000 with round-half-to-even to the
// integer cent each month.
func CompoundGoalInflationMonths(realTarget USD, months int, annualInflationBps int) (USD, error) {
	if realTarget.Cents() < 0 {
		return USD{}, contractjson.Invalid(errors.New("realTarget must be non-negative"))
	}
	if months < 0 {
		return USD{}, contractjson.Invalid(errors.New("months must be non-negative"))
	}
	bal := realTarget.Cents()
	for t := 0; t < months; t++ {
		delta, err := mulDivHalfToEven(bal, int64(annualInflationBps), goalMonthlyRateDenominator)
		if err != nil {
			return USD{}, err
		}
		bal, err = checkedAdd64(bal, delta)
		if err != nil {
			return USD{}, err
		}
	}
	return USDFromCents(bal), nil
}

// CompoundGoalInflationTarget compounds a real_today target amount from
// inflationReferenceDate to targetDate at annualInflationBps using exact
// monthly rational compounding and half-to-even cent rounding.
func CompoundGoalInflationTarget(realTarget USD, inflationReferenceDate, targetDate string, annualInflationBps int) (USD, error) {
	months, err := GoalHorizonMonths(inflationReferenceDate, targetDate)
	if err != nil {
		return USD{}, err
	}
	return CompoundGoalInflationMonths(realTarget, months, annualInflationBps)
}

// CompoundGoalSource compounds one funding source for months using exact
// math/big.Rat monthly rate (AnnualReturnBps / 120,000), round-half-to-even
// interest per month, and end-of-month contributions.
func CompoundGoalSource(src GoalCompoundingSource, months int) (GoalSourceProjection, error) {
	return compoundGoalSourceWithDelta(src, months, 0)
}

func compoundGoalSourceWithDelta(src GoalCompoundingSource, months int, deltaCents int64) (GoalSourceProjection, error) {
	if months < 0 {
		return GoalSourceProjection{}, contractjson.Invalid(errors.New("months must be non-negative"))
	}
	bal := src.OpeningBalance.Cents()
	var totalInterest int64
	var totalContribs int64
	for t := 1; t <= months; t++ {
		interest, err := mulDivHalfToEven(bal, int64(src.AnnualReturnBps), goalMonthlyRateDenominator)
		if err != nil {
			return GoalSourceProjection{}, err
		}
		contrib, err := checkedAdd64(src.contributionAt(t), deltaCents)
		if err != nil {
			return GoalSourceProjection{}, err
		}
		bal, err = checkedAdd64(bal, interest)
		if err != nil {
			return GoalSourceProjection{}, err
		}
		bal, err = checkedAdd64(bal, contrib)
		if err != nil {
			return GoalSourceProjection{}, err
		}
		totalInterest, err = checkedAdd64(totalInterest, interest)
		if err != nil {
			return GoalSourceProjection{}, err
		}
		totalContribs, err = checkedAdd64(totalContribs, contrib)
		if err != nil {
			return GoalSourceProjection{}, err
		}
	}
	return GoalSourceProjection{
		OpeningBalance:     src.OpeningBalance,
		TotalContributions: USDFromCents(totalContribs),
		TotalInterest:      USDFromCents(totalInterest),
		EndingBalance:      USDFromCents(bal),
	}, nil
}

// ProjectOneTimeGoal independently compounds every source for months and totals
// the current and projected balances in exact integer cents.
func ProjectOneTimeGoal(sources []GoalCompoundingSource, months int) (GoalOneTimeProjection, error) {
	if months < 0 {
		return GoalOneTimeProjection{}, contractjson.Invalid(errors.New("months must be non-negative"))
	}
	projections := make([]GoalSourceProjection, len(sources))
	var currentCents int64
	var projectedCents int64
	for i, src := range sources {
		proj, err := CompoundGoalSource(src, months)
		if err != nil {
			return GoalOneTimeProjection{}, err
		}
		projections[i] = proj
		currentCents, err = checkedAdd64(currentCents, proj.OpeningBalance.Cents())
		if err != nil {
			return GoalOneTimeProjection{}, err
		}
		projectedCents, err = checkedAdd64(projectedCents, proj.EndingBalance.Cents())
		if err != nil {
			return GoalOneTimeProjection{}, err
		}
	}
	return GoalOneTimeProjection{
		Months:          months,
		Sources:         projections,
		CurrentFunded:   USDFromCents(currentCents),
		ProjectedFunded: USDFromCents(projectedCents),
	}, nil
}

// GenerateGoalOccurrences constructs the exact-cent nominal occurrence schedule
// for a recurring goal starting at startMonth. Each subsequent occurrence k >= 1
// inflates from occurrence k-1 by exact period factor
// (120,000 + stepMonths * annualInflationBps) / 120,000 with round-half-to-even
// to the integer cent (which equals (10,000 + annualInflationBps) / 10,000 for
// annual, (40,000 + annualInflationBps) / 40,000 for quarterly, and
// (120,000 + annualInflationBps) / 120,000 for monthly).
func GenerateGoalOccurrences(firstOccurrenceAmount USD, startMonth int, recurrence GoalRecurrence) ([]GoalOccurrence, USD, error) {
	if firstOccurrenceAmount.Cents() < 0 {
		return nil, USD{}, contractjson.Invalid(errors.New("firstOccurrenceAmount must be non-negative"))
	}
	if startMonth < 0 {
		return nil, USD{}, contractjson.Invalid(errors.New("startMonth must be non-negative"))
	}
	if err := recurrence.Validate(); err != nil {
		return nil, USD{}, err
	}
	step := GoalRecurrenceStepMonths(recurrence.Frequency)
	periodFactorNum := goalMonthlyRateDenominator + int64(step)*int64(recurrence.AnnualInflationBps)

	occurrences := make([]GoalOccurrence, recurrence.OccurrenceCount)
	amt := firstOccurrenceAmount.Cents()
	var totalTarget int64
	for k := 0; k < recurrence.OccurrenceCount; k++ {
		if k > 0 {
			nextAmt, err := mulDivHalfToEven(amt, periodFactorNum, goalMonthlyRateDenominator)
			if err != nil {
				return nil, USD{}, err
			}
			amt = nextAmt
		}
		occurrences[k] = GoalOccurrence{
			Index:  k,
			Month:  startMonth + k*step,
			Amount: USDFromCents(amt),
		}
		var err error
		totalTarget, err = checkedAdd64(totalTarget, amt)
		if err != nil {
			return nil, USD{}, err
		}
	}
	return occurrences, USDFromCents(totalTarget), nil
}

// ProjectRecurringGoal simulates exact-cent monthly compounding across sources
// through the final occurrence month and debits min(max(0, availableBalance), due)
// at the end of each occurrence's scheduled month after interest and contribution.
func ProjectRecurringGoal(sources []GoalCompoundingSource, occurrences []GoalOccurrence) (GoalRecurringProjection, error) {
	return projectRecurringGoalWithDelta(sources, -1, 0, occurrences)
}

func projectRecurringGoalWithDelta(sources []GoalCompoundingSource, primaryIdx int, deltaCents int64, occurrences []GoalOccurrence) (GoalRecurringProjection, error) {
	if len(occurrences) == 0 {
		return GoalRecurringProjection{}, contractjson.Invalid(errors.New("occurrences must be nonempty"))
	}
	lastMonth := 0
	var totalTarget int64
	occByMonth := make(map[int][]GoalOccurrence, len(occurrences))
	for i, occ := range occurrences {
		if occ.Month < 0 {
			return GoalRecurringProjection{}, contractjson.Invalid(fmt.Errorf("occurrence %d month must be non-negative", i))
		}
		if occ.Amount.Cents() < 0 {
			return GoalRecurringProjection{}, contractjson.Invalid(fmt.Errorf("occurrence %d amount must be non-negative", i))
		}
		if i > 0 && occ.Month < occurrences[i-1].Month {
			return GoalRecurringProjection{}, contractjson.Invalid(errors.New("occurrences must be ordered by non-decreasing month"))
		}
		if occ.Month > lastMonth {
			lastMonth = occ.Month
		}
		var err error
		totalTarget, err = checkedAdd64(totalTarget, occ.Amount.Cents())
		if err != nil {
			return GoalRecurringProjection{}, err
		}
		occByMonth[occ.Month] = append(occByMonth[occ.Month], occ)
	}

	bals := make([]int64, len(sources))
	for i, src := range sources {
		bals[i] = src.OpeningBalance.Cents()
	}

	entries := make([]GoalRecurringLedgerEntry, 0, len(occurrences))
	var totalPaid int64
	var totalGap int64

	debitMonth := func(month int) error {
		monthOccs, ok := occByMonth[month]
		if !ok {
			return nil
		}
		for _, occ := range monthOccs {
			due := occ.Amount.Cents()
			remDue := due
			var paid int64
			for i := range bals {
				if remDue == 0 {
					break
				}
				if bals[i] <= 0 {
					continue
				}
				take := bals[i]
				if take > remDue {
					take = remDue
				}
				bals[i] -= take
				paid += take
				remDue -= take
			}
			gap := due - paid
			var err error
			totalPaid, err = checkedAdd64(totalPaid, paid)
			if err != nil {
				return err
			}
			totalGap, err = checkedAdd64(totalGap, gap)
			if err != nil {
				return err
			}
			var remBal int64
			for _, b := range bals {
				remBal, err = checkedAdd64(remBal, b)
				if err != nil {
					return err
				}
			}
			entries = append(entries, GoalRecurringLedgerEntry{
				Index:            occ.Index,
				Month:            occ.Month,
				Due:              occ.Amount,
				Paid:             USDFromCents(paid),
				Shortfall:        USDFromCents(gap),
				RemainingBalance: USDFromCents(remBal),
			})
		}
		return nil
	}

	// Handle any immediate month-0 occurrences before month 1 compounding.
	if err := debitMonth(0); err != nil {
		return GoalRecurringProjection{}, err
	}

	for t := 1; t <= lastMonth; t++ {
		for i, src := range sources {
			interest, err := mulDivHalfToEven(bals[i], int64(src.AnnualReturnBps), goalMonthlyRateDenominator)
			if err != nil {
				return GoalRecurringProjection{}, err
			}
			contrib := src.contributionAt(t)
			if i == primaryIdx && deltaCents != 0 {
				contrib, err = checkedAdd64(contrib, deltaCents)
				if err != nil {
					return GoalRecurringProjection{}, err
				}
			}
			bals[i], err = checkedAdd64(bals[i], interest)
			if err != nil {
				return GoalRecurringProjection{}, err
			}
			bals[i], err = checkedAdd64(bals[i], contrib)
			if err != nil {
				return GoalRecurringProjection{}, err
			}
		}
		if err := debitMonth(t); err != nil {
			return GoalRecurringProjection{}, err
		}
	}

	endBalances := make([]USD, len(bals))
	var endingTotal int64
	for i, b := range bals {
		endBalances[i] = USDFromCents(b)
		var err error
		endingTotal, err = checkedAdd64(endingTotal, b)
		if err != nil {
			return GoalRecurringProjection{}, err
		}
	}

	return GoalRecurringProjection{
		LastMonth:          lastMonth,
		TotalNominalTarget: USDFromCents(totalTarget),
		TotalFunded:        USDFromCents(totalPaid),
		ExpectedShortfall:  USDFromCents(totalGap),
		EndingBalance:      USDFromCents(endingTotal),
		Occurrences:        entries,
		SourceEndBalances:  endBalances,
	}, nil
}

// MinimalIncrementalMonthlyOneTime finds the exact minimum integer-cent
// incremental monthly contribution deltaC >= 0 applied uniformly to
// sources[primaryIdx] across months 1..N such that the total projected balance
// across all sources is >= nominalTarget (guaranteeing shortfall(deltaC - 1c) > 0
// whenever deltaC > 0).
func MinimalIncrementalMonthlyOneTime(sources []GoalCompoundingSource, primaryIdx int, months int, nominalTarget USD) (USD, error) {
	if months <= 0 {
		return USD{}, contractjson.Invalid(errors.New("months must be >= 1 to compute incremental monthly contribution"))
	}
	if len(sources) == 0 || primaryIdx < 0 || primaryIdx >= len(sources) {
		return USD{}, contractjson.Invalid(errors.New("primaryIdx must reference a valid funding source"))
	}
	if nominalTarget.Cents() < 0 {
		return USD{}, contractjson.Invalid(errors.New("nominalTarget must be non-negative"))
	}

	// Precompute the fixed projected contribution of all non-primary sources once.
	var otherProjected int64
	for i, src := range sources {
		if i == primaryIdx {
			continue
		}
		proj, err := CompoundGoalSource(src, months)
		if err != nil {
			return USD{}, err
		}
		otherProjected, err = checkedAdd64(otherProjected, proj.EndingBalance.Cents())
		if err != nil {
			return USD{}, err
		}
	}

	primary := sources[primaryIdx]
	shortfallAt := func(deltaCents int64) (int64, error) {
		proj, err := compoundGoalSourceWithDelta(primary, months, deltaCents)
		if err != nil {
			return 0, err
		}
		total, err := checkedAdd64(otherProjected, proj.EndingBalance.Cents())
		if err != nil {
			return 0, err
		}
		gap := nominalTarget.Cents() - total
		if gap <= 0 {
			return 0, nil
		}
		return gap, nil
	}

	delta, err := binarySearchMinDeltaCents(shortfallAt, months)
	if err != nil {
		return USD{}, err
	}
	return USDFromCents(delta), nil
}

// MinimalIncrementalMonthlyRecurring finds the exact minimum integer-cent
// incremental monthly contribution deltaC >= 0 applied uniformly to
// sources[primaryIdx] across months 1..lastMonth such that the recurring goal's
// total expected shortfall reaches $0.00 (guaranteeing shortfall(deltaC - 1c) > 0
// whenever deltaC > 0).
func MinimalIncrementalMonthlyRecurring(sources []GoalCompoundingSource, primaryIdx int, occurrences []GoalOccurrence) (USD, error) {
	if len(sources) == 0 || primaryIdx < 0 || primaryIdx >= len(sources) {
		return USD{}, contractjson.Invalid(errors.New("primaryIdx must reference a valid funding source"))
	}
	if len(occurrences) == 0 {
		return USD{}, contractjson.Invalid(errors.New("occurrences must be nonempty"))
	}
	lastMonth := 0
	for _, occ := range occurrences {
		if occ.Month > lastMonth {
			lastMonth = occ.Month
		}
	}
	if lastMonth <= 0 {
		return USD{}, contractjson.Invalid(errors.New("recurring goal must have at least one occurrence after month 0"))
	}

	baseProj, err := projectRecurringGoalWithDelta(sources, primaryIdx, 0, occurrences)
	if err != nil {
		return USD{}, err
	}
	if baseProj.ExpectedShortfall.Cents() <= 0 {
		return USDFromCents(0), nil
	}
	for _, entry := range baseProj.Occurrences {
		if entry.Month == 0 && entry.Shortfall.Cents() > 0 {
			return USD{}, contractjson.Invalid(errors.New("month-0 recurring occurrence shortfall cannot be closed by future monthly contributions"))
		}
	}

	shortfallAt := func(deltaCents int64) (int64, error) {
		proj, err := projectRecurringGoalWithDelta(sources, primaryIdx, deltaCents, occurrences)
		if err != nil {
			return 0, err
		}
		return proj.ExpectedShortfall.Cents(), nil
	}

	delta, err := binarySearchMinDeltaCents(shortfallAt, lastMonth)
	if err != nil {
		return USD{}, err
	}
	return USDFromCents(delta), nil
}

// binarySearchMinDeltaCents finds the exact minimum integer cent deltaC >= 0
// such that shortfallAt(deltaC) == 0 for a monotonically non-increasing
// shortfallAt function.
func binarySearchMinDeltaCents(shortfallAt func(deltaCents int64) (int64, error), horizonMonths int) (int64, error) {
	baseShortfall, err := shortfallAt(0)
	if err != nil {
		return 0, err
	}
	if baseShortfall <= 0 {
		return 0, nil
	}

	// Establish an upper bound hi where shortfallAt(hi) == 0 via exponential doubling.
	hi := baseShortfall / int64(horizonMonths)
	if hi < 1 {
		hi = 1
	}
	for {
		gap, err := shortfallAt(hi)
		if err != nil {
			return 0, err
		}
		if gap == 0 {
			break
		}
		if hi >= goalMaxIncrementalSearchCap {
			return 0, errors.New("required incremental monthly contribution exceeds search bound")
		}
		nextHi := hi * 2
		if nextHi > goalMaxIncrementalSearchCap {
			nextHi = goalMaxIncrementalSearchCap
		}
		hi = nextHi
	}

	lo := int64(0)
	for lo+1 < hi {
		mid := lo + (hi-lo)/2
		gap, err := shortfallAt(mid)
		if err != nil {
			return 0, err
		}
		if gap == 0 {
			hi = mid
		} else {
			lo = mid
		}
	}
	return hi, nil
}
