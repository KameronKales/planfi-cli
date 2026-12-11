package planning

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"strings"
	"time"

	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/invest"
)

// MonthlyReturnHistory identifies consecutive, inflation-adjusted monthly total
// returns. Stock and bond values in the same position belong to the same month.
type MonthlyReturnHistory struct {
	Source        string      `json:"source"`
	FirstMonth    string      `json:"firstMonth"`
	EquityReturns RealReturns `json:"equityReturns"`
	BondReturns   RealReturns `json:"bondReturns,omitempty"`
}

func (h *MonthlyReturnHistory) UnmarshalJSON(b []byte) error {
	type wire MonthlyReturnHistory
	return contractjson.Object(b, (*wire)(h))
}

// SeededSpendingRequest samples historical rows in equally weighted paths.
// Omitting History uses the bundled real stock/bond series.
type SeededSpendingRequest struct {
	StartingBalance      USD                   `json:"startingBalance"`
	Withdrawals          []USD                 `json:"withdrawals"`
	Seed                 uint32                `json:"seed"`
	PathCount            int                   `json:"pathCount"`
	BlockMonths          *int                  `json:"blockMonths,omitempty"`
	History              *MonthlyReturnHistory `json:"history,omitempty"`
	EquityAllocation     *float64              `json:"equityAllocation,omitempty"`     // allow-float64: portfolio equity allocation fraction in [0,1] (pre-existing wire field)
	CashFraction         float64               `json:"cashFraction,omitempty"`         // allow-float64: cash allocation fraction in [0,1] (pre-existing wire field)
	CashAnnualRealReturn float64               `json:"cashAnnualRealReturn,omitempty"` // allow-float64: annual real cash return fraction in [-1,1] (pre-existing wire field)
	AnnualFee            float64               `json:"annualFee,omitempty"`            // allow-float64: annual portfolio fee fraction in [0,1] (pre-existing wire field)
	SpendingPolicy       *SpendingPolicy       `json:"spendingPolicy,omitempty"`
}

type SampledPath struct {
	ID               string   `json:"id"`
	BlockStartMonths []string `json:"blockStartMonths"`
}

type SampledHistory struct {
	Source        string `json:"source"`
	FirstMonth    string `json:"firstMonth"`
	LastMonth     string `json:"lastMonth"`
	Months        int    `json:"months"`
	ReturnsSHA256 string `json:"returnsSha256"`
}

type SeededSpendingResult struct {
	Algorithm   string             `json:"algorithm"`
	Seed        uint32             `json:"seed"`
	BlockMonths int                `json:"blockMonths"`
	History     SampledHistory     `json:"history"`
	Draws       []SampledPath      `json:"draws"`
	Assessment  PathSeverityResult `json:"assessment"`
}

func samplingHistory(h *MonthlyReturnHistory, needsBonds bool) (MonthlyReturnHistory, []string, error) {
	if h == nil {
		market, err := invest.BundledHistory()
		if err != nil {
			return MonthlyReturnHistory{}, nil, err
		}
		first, err := time.Parse(time.DateOnly, market.YearlyDates[0])
		if err != nil {
			return MonthlyReturnHistory{}, nil, err
		}
		h = &MonthlyReturnHistory{Source: "PlanFi bundled monthly real returns", FirstMonth: first.Format("2006-01"), EquityReturns: market.MonthlyReturns, BondReturns: market.BondReturns}
	}
	if h.Source == "" || strings.TrimSpace(h.Source) != h.Source {
		return *h, nil, contractjson.At("source", errors.New("supply a source name without surrounding whitespace"))
	}
	first, err := time.Parse("2006-01", h.FirstMonth)
	if err != nil || first.Year() < 1 {
		return *h, nil, contractjson.At("firstMonth", errors.New("use a calendar month in YYYY-MM format"))
	}
	n := len(h.EquityReturns)
	if n == 0 || n > 12000 {
		return *h, nil, contractjson.At("equityReturns", errors.New("supply 1 through 12000 consecutive monthly returns"))
	}
	if err := validatePathSeries("equityReturns", h.EquityReturns, n); err != nil {
		return *h, nil, err
	}
	if h.BondReturns != nil || needsBonds {
		if len(h.BondReturns) != n {
			return *h, nil, contractjson.At("bondReturns", errors.New("supply a bond return paired with every equity observation"))
		}
		if err := validatePathSeries("bondReturns", h.BondReturns, n); err != nil {
			return *h, nil, err
		}
	}
	if first.AddDate(0, n-1, 0).Year() > 9999 {
		return *h, nil, contractjson.At("firstMonth", errors.New("history extends past year 9999"))
	}
	months := make([]string, n)
	for i := range months {
		months[i] = first.AddDate(0, i, 0).Format("2006-01")
	}
	return *h, months, nil
}

// SimulateSpendingPaths samples complete consecutive blocks uniformly with
// replacement. Only the final block in each simulated path may be truncated.
func SimulateSpendingPaths(ctx context.Context, q SeededSpendingRequest) (SeededSpendingResult, error) {
	var empty SeededSpendingResult
	if err := ctx.Err(); err != nil {
		return empty, err
	}
	months := len(q.Withdrawals)
	if months < 1 || months > 1200 {
		return empty, contractjson.At("withdrawals", errors.New("supply 1 through 1200 monthly withdrawals"))
	}
	if q.PathCount < 1 || q.PathCount > 10000 || q.PathCount > 1000000/months {
		return empty, contractjson.At("pathCount", errors.New("use 1 through 10000 paths and at most 1000000 simulated months in total"))
	}
	if err := validateSpendingPolicy(q.SpendingPolicy); err != nil {
		return empty, contractjson.At("spendingPolicy", err)
	}
	h, dates, err := samplingHistory(q.History, q.EquityAllocation != nil && *q.EquityAllocation < 1 && q.CashFraction < 1)
	if err != nil {
		return empty, contractjson.At("history", err)
	}
	block := 1
	if q.BlockMonths != nil {
		block = *q.BlockMonths
	}
	if block < 1 || block > len(dates) {
		return empty, contractjson.At("blockMonths", errors.New("use a block length from one through the number of source months"))
	}
	fingerprint := (SpendingReturnPath{EquityReturns: h.EquityReturns, BondReturns: h.BondReturns}).sequenceKey()
	out := SeededSpendingResult{Algorithm: "go-pcg-dxsm-block-v1", Seed: q.Seed, BlockMonths: block,
		History: SampledHistory{Source: h.Source, FirstMonth: dates[0], LastMonth: dates[len(dates)-1], Months: len(dates), ReturnsSHA256: fmt.Sprintf("%x", fingerprint)},
		Draws:   make([]SampledPath, q.PathCount)}
	paths := make([]SpendingReturnPath, q.PathCount)
	rng := rand.New(rand.NewPCG(uint64(q.Seed), 0))
	for i := range paths {
		if err := ctx.Err(); err != nil {
			return empty, err
		}
		p := SpendingReturnPath{ID: fmt.Sprintf("path-%d", i+1), EquityReturns: make(RealReturns, 0, months)}
		if h.BondReturns != nil {
			p.BondReturns = make(RealReturns, 0, months)
		}
		draw := SampledPath{ID: p.ID, BlockStartMonths: make([]string, 0, (months+block-1)/block)}
		for len(p.EquityReturns) < months {
			start := rng.IntN(len(dates) - block + 1)
			end := start + min(block, months-len(p.EquityReturns))
			draw.BlockStartMonths = append(draw.BlockStartMonths, dates[start])
			p.EquityReturns = append(p.EquityReturns, h.EquityReturns[start:end]...)
			if h.BondReturns != nil {
				p.BondReturns = append(p.BondReturns, h.BondReturns[start:end]...)
			}
		}
		paths[i], out.Draws[i] = p, draw
	}
	out.Assessment, err = AssessSpendingPaths(ctx, PathSeverityRequest{StartingBalance: q.StartingBalance, Withdrawals: q.Withdrawals, Paths: paths, EquityAllocation: q.EquityAllocation, CashFraction: q.CashFraction, CashAnnualRealReturn: q.CashAnnualRealReturn, AnnualFee: q.AnnualFee, SpendingPolicy: q.SpendingPolicy})
	if err != nil {
		return empty, err
	}
	return out, nil
}
