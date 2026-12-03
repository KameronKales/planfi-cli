package planning

import (
	"errors"
	"math"

	"github.com/KameronKales/planfi-cli/internal/contractjson"
)

// BenchmarkObservation is a positive index level at the close of a calendar date.
// Levels can contain fractional index points independent of USD-cent precision.
type BenchmarkObservation struct {
	Date  string  `json:"date"`
	Level float64 `json:"level"`
}

func (o *BenchmarkObservation) UnmarshalJSON(data []byte) error {
	type wire BenchmarkObservation
	return contractjson.Object(data, (*wire)(o))
}

// PortfolioBenchmark identifies the externally supplied USD index or security series.
// Basis is "total_return" for levels including reinvested income or "price" for price-only levels.
type PortfolioBenchmark struct {
	Name         string                 `json:"name"`
	Source       string                 `json:"source"`
	Currency     string                 `json:"currency"`
	Basis        string                 `json:"basis"`
	Observations []BenchmarkObservation `json:"observations"`
}

func (b *PortfolioBenchmark) UnmarshalJSON(data []byte) error {
	type wire PortfolioBenchmark
	return contractjson.Object(data, (*wire)(b))
}

// BenchmarkComparison compares cumulative household time-weighted return with the
// benchmark between the exact two requested closes. Return is a decimal fraction.
// Both difference fields are percentage points. Only total-return levels produce active return.
type BenchmarkComparison struct {
	Name                         string                `json:"name"`
	Source                       string                `json:"source"`
	Currency                     string                `json:"currency"`
	Basis                        string                `json:"basis"`
	Opening                      *BenchmarkObservation `json:"opening,omitempty"`
	Closing                      *BenchmarkObservation `json:"closing,omitempty"`
	MissingDates                 []string              `json:"missingDates,omitempty"`
	Return                       *float64              `json:"return,omitempty"`
	HouseholdUnavailable         string                `json:"householdUnavailable,omitempty"`
	ActiveReturnPoints           *float64              `json:"activeReturnPoints,omitempty"`
	DifferenceToPriceIndexPoints *float64              `json:"differenceToPriceIndexPoints,omitempty"`
}

func compareBenchmarkLevels(q PortfolioPerformanceRequest) (*BenchmarkComparison, error) {
	b := q.Benchmark
	if b == nil {
		return nil, nil
	}
	if !inventoryLabel(b.Name) {
		return nil, contractjson.At("name", errors.New("identify the chosen benchmark"))
	}
	if !inventoryLabel(b.Source) {
		return nil, contractjson.At("source", errors.New("identify the source of the dated levels"))
	}
	if b.Currency != "USD" {
		return nil, contractjson.At("currency", errors.New("supply levels for a USD-denominated series"))
	}
	if b.Basis != "total_return" && b.Basis != "price" {
		return nil, contractjson.At("basis", errors.New("use total_return or price"))
	}
	r := BenchmarkComparison{Name: b.Name, Source: b.Source, Currency: b.Currency, Basis: b.Basis}
	seen := make(map[string]bool, len(b.Observations))
	for i, o := range b.Observations {
		if _, err := performanceDate(o.Date); err != nil {
			return nil, atItem("observations", i, contractjson.At("date", err))
		}
		if seen[o.Date] {
			return nil, atItem("observations", i, contractjson.At("date", errors.New("duplicate benchmark close")))
		}
		seen[o.Date] = true
		if o.Level <= 0 || math.IsNaN(o.Level) || math.IsInf(o.Level, 0) {
			return nil, atItem("observations", i, contractjson.At("level", errors.New("supply a positive finite benchmark level")))
		}
		switch o.Date {
		case q.From:
			r.Opening = &o
		case q.Through:
			r.Closing = &o
		}
	}
	if r.Opening == nil {
		r.MissingDates = append(r.MissingDates, q.From)
	}
	if r.Closing == nil {
		r.MissingDates = append(r.MissingDates, q.Through)
	}
	if len(r.MissingDates) == 0 {
		change := (r.Closing.Level - r.Opening.Level) / r.Opening.Level
		if math.IsInf(change, 0) {
			return nil, contractjson.At("observations", errors.New("index return exceeds supported range"))
		}
		r.Return = &change
	}
	return &r, nil
}

func (r *BenchmarkComparison) compareHousehold(p InvestmentPerformance) error {
	if p.TimeWeightedReturn == nil {
		r.HouseholdUnavailable = p.Unavailable
		return nil
	}
	if r.Return == nil {
		return nil
	}
	points := (*p.TimeWeightedReturn - *r.Return) * 100
	if math.IsInf(points, 0) {
		return contractjson.At("benchmark", errors.New("percentage-point difference exceeds supported range"))
	}
	if r.Basis == "total_return" {
		r.ActiveReturnPoints = &points
	} else {
		r.DifferenceToPriceIndexPoints = &points
	}
	return nil
}
