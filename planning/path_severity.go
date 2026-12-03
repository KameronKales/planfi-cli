package planning

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math"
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
	EquityAllocation     *float64             `json:"equityAllocation,omitempty"`
	CashFraction         float64              `json:"cashFraction,omitempty"`
	CashAnnualRealReturn float64              `json:"cashAnnualRealReturn,omitempty"`
	AnnualFee            float64              `json:"annualFee,omitempty"`
}

type SpendingPathOutcome struct {
	ID                 string  `json:"id"`
	Funded             bool    `json:"funded"`
	MonthsFunded       int     `json:"monthsFunded"`
	FirstUnfundedMonth *int    `json:"firstUnfundedMonth,omitempty"`
	FirstShortfall     USD     `json:"firstShortfall"`
	TotalUnpaid        USD     `json:"totalUnpaid"`
	EndingBalance      USD     `json:"endingBalance"`
	MaxMarketDrawdown  float64 `json:"maxMarketDrawdown"`
}

type PathSeverityResult struct {
	Months                  int                   `json:"months"`
	PathCount               int                   `json:"pathCount"`
	DistinctReturnSequences int                   `json:"distinctReturnSequences"`
	FundedCount             int                   `json:"fundedCount"`
	FailedCount             int                   `json:"failedCount"`
	FundedShare             float64               `json:"fundedShare"`
	MeanUnpaidAll           USD                   `json:"meanUnpaidAll"`
	MeanUnpaidFailed        *USD                  `json:"meanUnpaidFailed,omitempty"`
	WorstUnpaid             USD                   `json:"worstUnpaid"`
	WorstPathIDs            []string              `json:"worstPathIds"`
	Outcomes                []SpendingPathOutcome `json:"outcomes"`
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
		row := SpendingPathOutcome{ID: p.ID, Funded: s.Success, MonthsFunded: s.MonthsFunded, MaxMarketDrawdown: s.MaxMarketDrawdown}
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
		if s.Success {
			out.FundedCount++
		} else {
			out.FailedCount++
			row.FirstUnfundedMonth = new(s.MonthsFunded + 1)
			if row.TotalUnpaid.cents > out.WorstUnpaid.cents {
				out.WorstUnpaid = row.TotalUnpaid
				out.WorstPathIDs = out.WorstPathIDs[:0]
			}
			if row.TotalUnpaid == out.WorstUnpaid {
				out.WorstPathIDs = append(out.WorstPathIDs, p.ID)
			}
			// Keep sub-cent losses until both means are calculated.
			y := s.UnfundedSpending - compensation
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
	return out, nil
}
