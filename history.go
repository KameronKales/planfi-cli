package engine

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
)

const archivedShiller = "Shiller U.S. Stock Markets Data (1871-Present)"

type historyObservation struct {
	Date                      string
	P, D, CPI, Rate_GS10      any
	Price, Dividend, Fraction any
}

type historyFile struct {
	History
	Equity      []*float64 `json:"monthlyReturns"`
	Bonds       []*float64 `json:"bondMonthlyReturns"`
	CPI         []*float64 `json:"cpiValues"`
	Data        []historyObservation
	PriceBasis  string
	Description string
	DateRange   *struct {
		Start, End string
		Count      int
	}
}

// DecodeHistory accepts real monthly return series, the archived PlanFi
// formats, and dated Shiller observations. priceBasis:"nominal" makes
// inflation adjustment explicit for new observation files.
func DecodeHistory(raw []byte) (History, error) {
	var file historyFile
	if err := json.Unmarshal(raw, &file); err != nil {
		return History{}, err
	}
	if file.PriceBasis != "" && file.PriceBasis != "nominal" && file.PriceBasis != "real" {
		return History{}, errors.New("priceBasis must be nominal or real")
	}
	if err := ValidatePrices(file.Prices); err != nil {
		return History{}, err
	}
	switch {
	case file.Data != nil && file.Equity != nil:
		return History{}, errors.New("use dated observations or monthlyReturns in a history file")
	case file.Data != nil:
		return file.decodeObservations()
	case len(file.Equity) > 0:
		return file.decodeMonthly()
	default:
		return History{}, errors.New("expected a nonempty monthly return series")
	}
}

// ValidatePrices accepts the uppercase keys used by both legacy snapshots
// and new providers. Legacy portfolios also allow vendor tickers such as
// ^GSPC and EURUSD=X, which the network-provider symbol parser excludes.
func ValidatePrices(prices map[string]float64) error {
	for symbol, price := range prices {
		if symbol == "" || len(symbol) > 10 || symbol != strings.ToUpper(symbol) || strings.ContainsAny(symbol, " \t\r\n") || price <= 0 || !finite(price) {
			return fmt.Errorf("invalid quote %q: supply an uppercase symbol and a positive finite price", symbol)
		}
	}
	return nil
}

func finite(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) }

func decodeReturns(values []*float64, name string) ([]float64, error) {
	if values == nil {
		return nil, nil
	}
	r := make([]float64, len(values))
	for i, v := range values {
		if v == nil || !finite(*v) || *v < -1 {
			return nil, fmt.Errorf("%s[%d] must be a finite return of at least -1", name, i)
		}
		r[i] = *v
	}
	return r, nil
}

func monthDate(label string) (time.Time, error) {
	for _, layout := range []string{time.DateOnly, "2006-01", "2006"} {
		if t, err := time.Parse(layout, label); err == nil && t.Year() > 0 {
			return time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, time.UTC), nil
		}
	}
	return time.Time{}, fmt.Errorf("invalid history date %q", label)
}

func (f historyFile) decodeMonthly() (History, error) {
	h := f.History
	var err error
	h.MonthlyReturns, err = decodeReturns(f.Equity, "monthlyReturns")
	if err != nil {
		return History{}, err
	}
	h.BondReturns, err = decodeReturns(f.Bonds, "bondMonthlyReturns")
	if err != nil {
		return History{}, err
	}
	n := len(h.MonthlyReturns)
	if f.Bonds != nil && len(h.BondReturns) != n {
		return History{}, errors.New("bondMonthlyReturns must cover exactly the same months as monthlyReturns")
	}
	years := (n + 11) / 12
	if len(h.YearlyDates) != years && !(n%12 == 0 && len(h.YearlyDates) == years+1) {
		return History{}, errors.New("yearlyDates must identify the first month in each twelve-month return block")
	}
	first, err := monthDate(h.YearlyDates[0])
	if err != nil {
		return History{}, err
	}
	for i, label := range h.YearlyDates {
		date, err := monthDate(label)
		if err != nil {
			return History{}, err
		}
		if !date.Equal(first.AddDate(i, 0, 0)) {
			return History{}, fmt.Errorf("yearlyDates[%d] is out of sequence", i)
		}
	}
	archived := f.Description == archivedShiller+" - Optimized"
	nominal := f.PriceBasis == "nominal" || (archived && f.PriceBasis == "")
	if f.CPI != nil && !archived && f.PriceBasis == "" {
		return History{}, errors.New("declare priceBasis as real or nominal when supplying a custom return series with CPI")
	}
	if archived && f.DateRange == nil {
		return History{}, errors.New("archived optimized history needs a dateRange")
	}
	if d := f.DateRange; d != nil {
		start, e1 := monthDate(d.Start)
		end, e2 := monthDate(d.End)
		if e1 != nil || e2 != nil || d.Count != n+1 || !start.Equal(first) || !end.Equal(first.AddDate(0, n, 0)) {
			return History{}, errors.New("dateRange does not match the monthly series")
		}
	}
	if nominal || f.CPI != nil {
		if len(f.CPI) != n+1 {
			return History{}, errors.New("cpiValues must contain one positive CPI for each observation, including the opening month")
		}
		for i, v := range f.CPI {
			if v == nil || *v <= 0 || !finite(*v) {
				return History{}, fmt.Errorf("invalid cpiValues[%d]", i)
			}
		}
	}
	if nominal {
		for i := range h.MonthlyReturns {
			infl := *f.CPI[i+1] / *f.CPI[i]
			h.MonthlyReturns[i] = (1+h.MonthlyReturns[i])/infl - 1
			if h.BondReturns != nil {
				h.BondReturns[i] = (1+h.BondReturns[i])/infl - 1
			}
			if !finite(infl) || infl <= 0 || !finite(h.MonthlyReturns[i]) || (h.BondReturns != nil && !finite(h.BondReturns[i])) {
				return History{}, fmt.Errorf("invalid inflation-adjusted returns at month %d", i)
			}
		}
	}
	return h, nil
}

func observationNumber(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, finite(n)
	case string:
		x, err := strconv.ParseFloat(strings.TrimSpace(n), 64)
		return x, err == nil && finite(x)
	}
	return 0, false
}

func absentObservation(v any) bool {
	if v == nil {
		return true
	}
	t, ok := v.(string)
	if !ok {
		return false
	}
	switch strings.ToUpper(strings.TrimSpace(t)) {
	case "", "NA", "N/A", ".":
		return true
	default:
		return false
	}
}

func (f historyFile) decodeObservations() (History, error) {
	h := f.History
	if len(f.Data) < 2 {
		return History{}, errors.New("at least two monthly observations are required")
	}
	if f.Bonds != nil || f.CPI != nil || len(h.YearlyDates) != 0 {
		return History{}, errors.New("dated observations supply their own yields, CPI and calendar")
	}
	base, err := monthDate(f.Data[0].Date)
	if err != nil {
		return History{}, err
	}
	archived := f.Description == archivedShiller || (f.Data[0].Price != nil && f.Data[0].Dividend != nil)
	nominal := f.PriceBasis == "nominal" || (f.PriceBasis == "" && archived)
	bondsAvailable := true
	missingTailDividend := false
	for i, r := range f.Data {
		date, err := monthDate(r.Date)
		if err != nil {
			return History{}, err
		}
		expected := base.AddDate(0, i, 0)
		if !date.Equal(expected) {
			// In the archived browser file, YYYY.10 was parsed as YYYY.1.
			// The independent fractional-year column identifies October.
			frac, ok := observationNumber(r.Fraction)
			october := archived && expected.Month() == time.October && date.Year() == expected.Year() && date.Month() == time.January && ok && math.Abs(frac-(float64(date.Year())+.79)) < .01
			if !october {
				return History{}, fmt.Errorf("history row %d: expected %s, got %s", i+1, expected.Format("2006-01"), r.Date)
			}
		}
		if i == 0 {
			continue
		}
		prev := f.Data[i-1]
		prior, priorOK := observationNumber(prev.P)
		price, priceOK := observationNumber(r.P)
		if !priorOK || !priceOK || prior <= 0 || price <= 0 {
			return History{}, fmt.Errorf("history row %d: prices must be positive", i+1)
		}
		dividend, divOK := observationNumber(prev.D)
		if archived && prev.D == nil {
			missingTailDividend = true
			dividend = 0
			divOK = true
		} else if missingTailDividend {
			return History{}, errors.New("missing dividend inside the historical series")
		}
		if !divOK || dividend < 0 {
			return History{}, fmt.Errorf("history row %d: provide a nonnegative annual dividend (zero if none)", i)
		}
		priorCPI, ok1 := observationNumber(prev.CPI)
		cpi, ok2 := observationNumber(r.CPI)
		if (!absentObservation(prev.CPI) && (!ok1 || priorCPI <= 0)) || (!absentObservation(r.CPI) && (!ok2 || cpi <= 0)) {
			return History{}, fmt.Errorf("history row %d: invalid CPI observation", i+1)
		}
		hasCPI := ok1 && ok2 && priorCPI > 0 && cpi > 0
		realReturn := (price-prior)/prior + (dividend/12)/prior
		if nominal {
			if !hasCPI {
				return History{}, fmt.Errorf("history row %d: positive CPI required for nominal prices", i+1)
			}
			realReturn = (price+dividend/12)/prior/(cpi/priorCPI) - 1
		}
		if !finite(realReturn) || realReturn < -1 {
			return History{}, fmt.Errorf("invalid equity return at row %d", i+1)
		}
		h.MonthlyReturns = append(h.MonthlyReturns, realReturn)
		if (i-1)%12 == 0 {
			h.YearlyDates = append(h.YearlyDates, base.AddDate(0, i-1, 0).Format(time.DateOnly))
		}
		yield, ok := observationNumber(prev.Rate_GS10)
		if !ok && !absentObservation(prev.Rate_GS10) {
			return History{}, fmt.Errorf("history row %d: invalid Treasury yield", i)
		}
		if !ok || !hasCPI {
			bondsAvailable = false
		}
		if bondsAvailable {
			bond := (1+yield/1200)/(cpi/priorCPI) - 1
			if !finite(bond) || bond < -1 {
				return History{}, fmt.Errorf("invalid Treasury return at row %d", i+1)
			}
			h.BondReturns = append(h.BondReturns, bond)
		}
	}
	if !bondsAvailable {
		h.BondReturns = nil
	}
	return h, nil
}
