package planning

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"

	engine "github.com/KameronKales/planfi-cli"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
)

// RealReturns contains monthly real total returns in decimal fractions.
type RealReturns []float64

func (r *RealReturns) UnmarshalJSON(raw []byte) error {
	var values []*float64
	if err := json.Unmarshal(raw, &values); err != nil {
		return err
	}
	out := make(RealReturns, len(values))
	for i, value := range values {
		if value == nil {
			return contractjson.At(fmt.Sprint(i), errors.New("a return observation is required"))
		}
		out[i] = *value
	}
	*r = out
	return nil
}

type SpendingReturnPath struct {
	ID            string      `json:"id"`
	EquityReturns RealReturns `json:"equityReturns"`
	BondReturns   RealReturns `json:"bondReturns,omitempty"`
}

func (p *SpendingReturnPath) UnmarshalJSON(raw []byte) error {
	type wire SpendingReturnPath
	return contractjson.Object(raw, (*wire)(p))
}

type PathSeverityRequest struct {
	StartingBalance      USD                  `json:"startingBalance"`
	Withdrawals          []USD                `json:"withdrawals"`
	Paths                []SpendingReturnPath `json:"paths"`
	EquityAllocation     *float64             `json:"equityAllocation,omitempty"`     // allow-float64: portfolio equity allocation fraction in [0,1] (pre-existing wire field)
	CashFraction         float64              `json:"cashFraction,omitempty"`         // allow-float64: cash allocation fraction in [0,1] (pre-existing wire field)
	CashAnnualRealReturn float64              `json:"cashAnnualRealReturn,omitempty"` // allow-float64: annual real cash return fraction in [-1,1] (pre-existing wire field)
	AnnualFee            float64              `json:"annualFee,omitempty"`            // allow-float64: annual portfolio fee fraction in [0,1] (pre-existing wire field)
	SpendingPolicy       *SpendingPolicy      `json:"spendingPolicy,omitempty"`
}

type SpendingPathOutcome struct {
	ID                     string   `json:"id"`
	Funded                 bool     `json:"funded"`
	MonthsFunded           int      `json:"monthsFunded"`
	FirstUnfundedMonth     *int     `json:"firstUnfundedMonth,omitempty"`
	FirstShortfall         USD      `json:"firstShortfall"`
	TotalUnpaid            USD      `json:"totalUnpaid"`
	EndingBalance          USD      `json:"endingBalance"`
	MaxMarketDrawdown      float64  `json:"maxMarketDrawdown"` // allow-float64: unitless 0-1 peak-to-trough market drawdown (pre-existing wire field)
	MinMonthlySpending     *USD     `json:"minMonthlySpending,omitempty"`
	TotalSpendingDelivered *USD     `json:"totalSpendingDelivered,omitempty"`
	MaxSpendingCutPct      *float64 `json:"maxSpendingCutPct,omitempty"` // allow-float64: unitless 0-1 maximum fractional spending cut vs baseline withdrawal schedule
}

// UnpaidPercentiles reports deterministic nearest-rank percentiles of total
// unpaid spending across all evaluated paths.
type UnpaidPercentiles struct {
	P50 USD `json:"p50"`
	P90 USD `json:"p90"`
	P95 USD `json:"p95"`
}

// EndingBalancePercentiles reports deterministic nearest-rank percentiles of
// ending balances across all evaluated paths.
type EndingBalancePercentiles struct {
	P10 USD `json:"p10"`
	P50 USD `json:"p50"`
	P90 USD `json:"p90"`
}

// ShortfallMonthDistribution reports the 1-based first-unfunded-month
// distribution across failed paths using deterministic nearest-rank ordering.
type ShortfallMonthDistribution struct {
	Earliest int `json:"earliest"`
	P10      int `json:"p10"`
	Median   int `json:"median"`
	Latest   int `json:"latest"`
}

type PathSeverityResult struct {
	Months                   int                         `json:"months"`
	PathCount                int                         `json:"pathCount"`
	DistinctReturnSequences  int                         `json:"distinctReturnSequences"`
	FundedCount              int                         `json:"fundedCount"`
	FailedCount              int                         `json:"failedCount"`
	FundedShare              float64                     `json:"fundedShare"` // allow-float64: unitless 0-1 funded path share (pre-existing wire field)
	MeanUnpaidAll            USD                         `json:"meanUnpaidAll"`
	MeanUnpaidFailed         *USD                        `json:"meanUnpaidFailed,omitempty"`
	WorstUnpaid              USD                         `json:"worstUnpaid"`
	WorstPathIDs             []string                    `json:"worstPathIds"`
	UnpaidPercentiles        UnpaidPercentiles           `json:"unpaidPercentiles"`
	EndingBalancePercentiles EndingBalancePercentiles    `json:"endingBalancePercentiles"`
	FirstShortfallMonth      *ShortfallMonthDistribution `json:"firstShortfallMonth,omitempty"`
	Outcomes                 []SpendingPathOutcome       `json:"outcomes"`
}

func nearestRankIndex(n, percentile int) int {
	if n <= 1 {
		return 0
	}
	rank := (percentile*n + 99) / 100
	if rank < 1 {
		rank = 1
	}
	if rank > n {
		rank = n
	}
	return rank - 1
}

func pathInputDollars(a USD) (float64, error) {
	if a.cents < 0 || a.cents >= 100*(1<<46) {
		return 0, errors.New("use a nonnegative amount within the forecast's exact-cent range")
	}
	return float64(a.cents) / 100, nil
}

// sequenceKey fingerprints the supplied observations, including whether bond returns
// were supplied. Positive and negative zero describe the same observed return.
func (p SpendingReturnPath) sequenceKey() [32]byte {
	h := sha256.New()
	var b [8]byte
	for _, series := range []RealReturns{p.EquityReturns, p.BondReturns} {
		binary.LittleEndian.PutUint64(b[:], uint64(len(series)))
		h.Write(b[:])
		for _, v := range series {
			bits := math.Float64bits(v)
			if v == 0 {
				bits = 0
			}
			binary.LittleEndian.PutUint64(b[:], bits)
			h.Write(b[:])
		}
	}
	var key [32]byte
	copy(key[:], h.Sum(nil))
	return key
}

func validatePathSeries(field string, values RealReturns, months int) error {
	if len(values) != months {
		return contractjson.At(field, errors.New("supply one return per withdrawal month"))
	}
	for i, r := range values {
		if math.IsNaN(r) || math.IsInf(r, 0) || r < -1 {
			return contractjson.At(field, contractjson.At(fmt.Sprint(i), errors.New("use a finite real return of at least -1")))
		}
	}
	return nil
}

// AssessSpendingPaths applies one month-end withdrawal schedule to equally weighted
// supplied returns. Funded includes exact exhaustion on the final payment.
func AssessSpendingPaths(ctx context.Context, q PathSeverityRequest) (PathSeverityResult, error) {
	var empty PathSeverityResult
	if err := ctx.Err(); err != nil {
		return empty, err
	}
	balance, err := pathInputDollars(q.StartingBalance)
	if err != nil {
		return empty, contractjson.At("startingBalance", err)
	}
	if len(q.Withdrawals) == 0 {
		return empty, contractjson.At("withdrawals", errors.New("supply a positive horizon of monthly withdrawals"))
	}
	if len(q.Paths) == 0 {
		return empty, contractjson.At("paths", errors.New("supply at least one named return path"))
	}
	withdrawals := make([]float64, len(q.Withdrawals))
	for i, v := range q.Withdrawals {
		withdrawals[i], err = pathInputDollars(v)
		if err != nil {
			return empty, contractjson.At("withdrawals", contractjson.At(fmt.Sprint(i), err))
		}
	}
	for _, option := range []struct {
		name    string
		value   float64
		minimum float64
	}{
		{"cashFraction", q.CashFraction, 0}, {"cashAnnualRealReturn", q.CashAnnualRealReturn, -1}, {"annualFee", q.AnnualFee, 0},
	} {
		if !(option.value >= option.minimum && option.value <= 1) {
			return empty, contractjson.At(option.name, fmt.Errorf("use a finite fraction from %g through 1", option.minimum))
		}
	}
	if a := q.EquityAllocation; a != nil && !(*a >= 0 && *a <= 1) {
		return empty, contractjson.At("equityAllocation", errors.New("use a finite fraction from 0 through 1"))
	}
	if err := validateSpendingPolicy(q.SpendingPolicy); err != nil {
		return empty, contractjson.At("spendingPolicy", err)
	}
	options := engine.BacktestOptions{CashFraction: q.CashFraction, EquityAllocation: q.EquityAllocation, AnnualFee: q.AnnualFee, CashAnnualRealReturn: q.CashAnnualRealReturn}
	out := PathSeverityResult{Months: len(withdrawals), PathCount: len(q.Paths), WorstPathIDs: []string{}, Outcomes: make([]SpendingPathOutcome, 0, len(q.Paths))}
	ids := make(map[string]bool, len(q.Paths))
	sequences := make(map[[32]byte]bool, len(q.Paths))
	var sum, compensation float64
	for i, p := range q.Paths {
		if err := ctx.Err(); err != nil {
			return empty, err
		}
		atPath := func(err error) error { return contractjson.At("paths", contractjson.At(fmt.Sprint(i), err)) }
		if p.ID == "" || strings.TrimSpace(p.ID) != p.ID || ids[p.ID] {
			return empty, atPath(contractjson.At("id", errors.New("use a distinct nonblank ID with no surrounding whitespace")))
		}
		ids[p.ID] = true
		if err := validatePathSeries("equityReturns", p.EquityReturns, out.Months); err != nil {
			return empty, atPath(err)
		}
		if p.BondReturns != nil || q.CashFraction < 1 && q.EquityAllocation != nil && *q.EquityAllocation < 1 {
			if err := validatePathSeries("bondReturns", p.BondReturns, out.Months); err != nil {
				return empty, atPath(err)
			}
		}
		sequences[p.sequenceKey()] = true
		var (
			row           SpendingPathOutcome
			unpaidDollars float64
		)
		if q.SpendingPolicy == nil {
			// A single complete window uses no historical date to compute returns.
			// The underlying date only labels historical outputs; we report month numbers.
			h := engine.History{MonthlyReturns: p.EquityReturns, BondReturns: p.BondReturns, YearlyDates: []string{"2000"}}
			replay, err := h.ReplayWithdrawalSchedule(ctx, balance, withdrawals, options)
			if err != nil {
				if ctx.Err() != nil {
					return empty, ctx.Err()
				}
				return empty, atPath(err)
			}
			s := replay.Scenarios[0]
			row = SpendingPathOutcome{ID: p.ID, Funded: s.Success, MonthsFunded: s.MonthsFunded, MaxMarketDrawdown: s.MaxMarketDrawdown}
			row.EndingBalance, err = projectedUSD(s.EndingReserve)
			if err != nil {
				return empty, atPath(err)
			}
			row.TotalUnpaid, err = projectedUSD(s.UnfundedSpending)
			if err != nil {
				return empty, atPath(err)
			}
			row.FirstShortfall, err = projectedUSD(s.FirstWithdrawalShortfall)
			if err != nil {
				return empty, atPath(err)
			}
			if !s.Success {
				row.FirstUnfundedMonth = new(s.MonthsFunded + 1)
			}
			unpaidDollars = s.UnfundedSpending
		} else {
			dyn, err := runDynamicSpendingPath(p.ID, q.StartingBalance, q.Withdrawals, p.EquityReturns, p.BondReturns, options, q.SpendingPolicy)
			if err != nil {
				return empty, atPath(err)
			}
			row = dyn.outcome
			unpaidDollars = dyn.unpaidDollars
		}
		if row.Funded {
			out.FundedCount++
		} else {
			out.FailedCount++
			if row.TotalUnpaid.cents > out.WorstUnpaid.cents {
				out.WorstUnpaid = row.TotalUnpaid
				out.WorstPathIDs = out.WorstPathIDs[:0]
			}
			if row.TotalUnpaid == out.WorstUnpaid {
				out.WorstPathIDs = append(out.WorstPathIDs, p.ID)
			}
			// Keep sub-cent losses until both means are calculated.
			y := unpaidDollars - compensation
			t := sum + y
			compensation = (t - sum) - y
			sum = t
		}
		out.Outcomes = append(out.Outcomes, row)
	}
	out.DistinctReturnSequences = len(sequences)
	out.FundedShare = float64(out.FundedCount) / float64(out.PathCount)
	out.MeanUnpaidAll, err = projectedUSD(sum / float64(out.PathCount))
	if err != nil {
		return empty, err
	}
	if out.FailedCount > 0 {
		mean, err := projectedUSD(sum / float64(out.FailedCount))
		if err != nil {
			return empty, err
		}
		out.MeanUnpaidFailed = &mean
	}

	unpaidCents := make([]int64, len(out.Outcomes))
	endingCents := make([]int64, len(out.Outcomes))
	shortfallMonths := make([]int, 0, out.FailedCount)
	for i, row := range out.Outcomes {
		unpaidCents[i] = row.TotalUnpaid.cents
		endingCents[i] = row.EndingBalance.cents
		if row.FirstUnfundedMonth != nil {
			shortfallMonths = append(shortfallMonths, *row.FirstUnfundedMonth)
		}
	}
	slices.Sort(unpaidCents)
	slices.Sort(endingCents)
	n := len(out.Outcomes)
	out.UnpaidPercentiles = UnpaidPercentiles{
		P50: USDFromCents(unpaidCents[nearestRankIndex(n, 50)]),
		P90: USDFromCents(unpaidCents[nearestRankIndex(n, 90)]),
		P95: USDFromCents(unpaidCents[nearestRankIndex(n, 95)]),
	}
	out.EndingBalancePercentiles = EndingBalancePercentiles{
		P10: USDFromCents(endingCents[nearestRankIndex(n, 10)]),
		P50: USDFromCents(endingCents[nearestRankIndex(n, 50)]),
		P90: USDFromCents(endingCents[nearestRankIndex(n, 90)]),
	}
	if len(shortfallMonths) > 0 {
		slices.Sort(shortfallMonths)
		m := len(shortfallMonths)
		out.FirstShortfallMonth = &ShortfallMonthDistribution{
			Earliest: shortfallMonths[0],
			P10:      shortfallMonths[nearestRankIndex(m, 10)],
			Median:   shortfallMonths[nearestRankIndex(m, 50)],
			Latest:   shortfallMonths[m-1],
		}
	}
	return out, nil
}
