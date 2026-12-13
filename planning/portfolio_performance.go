package planning

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/big"
	"slices"
	"time"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/storage"
)

func valuationKey(id string, revision int64) household.Key {
	return storage.K("valuation", id, fmt.Sprintf("%020d", revision))
}
func writeValuation(tx household.Writer, id string, rec inventoryRecord) error {
	return storage.Put(tx, valuationKey(id, rec.Revision), rec)
}

// InvestmentValuations returns all retained statement revisions, including corrections.
func (h *Household) InvestmentValuations(ctx context.Context, id string) ([]InvestmentAccountDetail, error) {
	return transaction(ctx, h.db.View, func(tx household.Reader) ([]InvestmentAccountDetail, error) { return readValuations(tx, id) })
}

func readValuations(tx household.Reader, id string) ([]InvestmentAccountDetail, error) {
	current, err := readInvestmentAccount(tx, id)
	if err != nil {
		return nil, err
	}
	rows, err := storage.Scan(tx, "valuation", id)
	if err != nil {
		return nil, err
	}
	out := make([]InvestmentAccountDetail, 0, len(rows)+1)
	var last int64
	for _, row := range rows {
		var rec inventoryRecord
		if err := json.Unmarshal(row.Value, &rec); err != nil {
			return nil, err
		}
		d, err := rec.detail(id)
		if err != nil {
			return nil, err
		}
		if rec.Revision <= last {
			return nil, errors.New("invalid valuation revision order")
		}
		last = rec.Revision
		out = append(out, d)
	}
	if last < parseCanonicalCounterRevision(current.Revision) {
		out = append(out, current)
	}
	return out, nil
}

// InvestmentFlow is a USD-valued movement. Kind is "in-kind" for a paired securities transfer. Set both endpoints for a transfer,
// just ToAccount for a deposit, or just FromAccount for an external withdrawal.
type InvestmentFlow struct {
	Kind        string `json:"kind,omitempty"`
	ID          string `json:"id"`
	Date        string `json:"date"`
	FromAccount string `json:"fromAccount,omitempty"`
	ToAccount   string `json:"toAccount,omitempty"`
	Amount      USD    `json:"amount"`
}

type investmentFlowRecord struct {
	Document string `json:"flow_json"`
}

func performanceDate(s string) (time.Time, error) {
	d, e := time.Parse(time.DateOnly, s)
	if e != nil || d.Year() < 1 {
		return time.Time{}, errors.New("use a calendar date YYYY-MM-DD")
	}
	return d, nil
}

// SaveInvestmentFlow records a cash movement once. An identical retry is idempotent.
func (h *Household) SaveInvestmentFlow(ctx context.Context, f InvestmentFlow) (InvestmentFlow, error) {
	if f.Kind != "" {
		return f, contractjson.At("kind", errors.New("use transfer-brokerage-lot to move shares in kind"))
	}
	if !inventoryLabel(f.ID) {
		return f, contractjson.At("id", errors.New("supply a stable flow ID"))
	}
	if _, err := performanceDate(f.Date); err != nil {
		return f, contractjson.At("date", err)
	}
	if f.FromAccount == f.ToAccount {
		return f, contractjson.At("toAccount", errors.New("supply at least one endpoint and use different accounts for a transfer"))
	}
	if f.Amount.cents <= 0 {
		return f, contractjson.At("amount", errors.New("supply a positive USD amount"))
	}
	return transaction(ctx, h.db.Update, func(tx household.Writer) (InvestmentFlow, error) {
		for _, p := range []struct{ name, id string }{{"fromAccount", f.FromAccount}, {"toAccount", f.ToAccount}} {
			if p.id != "" {
				if _, err := readInvestmentAccount(tx, p.id); err != nil {
					return f, contractjson.At(p.name, err)
				}
			}
		}
		key := storage.K("investflow", f.ID)
		rec, err := storage.Get[investmentFlowRecord](tx, key)
		if err == nil {
			var prior InvestmentFlow
			if err := json.Unmarshal([]byte(rec.Document), &prior); err != nil {
				return f, err
			}
			if prior != f {
				return f, contractjson.At("id", errors.New("this flow ID already has different terms"))
			}
			return f, nil
		}
		if !errors.Is(err, household.ErrNotFound) {
			return f, err
		}
		return f, writeInvestmentFlow(tx, f)
	})
}

func writeInvestmentFlow(tx household.Writer, f InvestmentFlow) error {
	b, err := json.Marshal(f)
	if err != nil {
		return err
	}
	return storage.Put(tx, storage.K("investflow", f.ID), investmentFlowRecord{string(b)})
}

// PortfolioPerformanceRequest selects account IDs and the opening and ending closing dates.
type PortfolioPerformanceRequest struct {
	// SecurityAttribution may be "complete-records" when the caller has provided all security marks and activity.
	SecurityAttribution string              `json:"securityAttribution,omitempty"`
	Benchmark           *PortfolioBenchmark `json:"benchmark,omitempty"`
	AccountIDs          []string            `json:"accountIds"`
	From                string              `json:"from"`
	Through             string              `json:"through"`
}

// InvestmentPerformance expresses cash movements and gain in USD and the cumulative time-weighted and annualized ACT/365 money-weighted returns as decimals.
type InvestmentPerformance struct {
	Opening                       Balance  `json:"opening"`
	Closing                       Balance  `json:"closing"`
	RecordedInterestIncome        USD      `json:"recordedInterestIncome"`
	RecordedDividendIncome        USD      `json:"recordedDividendIncome"`
	NetExternalFlow               USD      `json:"netExternalFlow"`
	InvestmentGain                Balance  `json:"investmentGain"`
	TimeWeightedReturn            *float64 `json:"timeWeightedReturn,omitempty"`
	AnnualizedMoneyWeightedReturn *float64 `json:"annualizedMoneyWeightedReturn,omitempty"`
	MoneyWeightedUnavailable      string   `json:"moneyWeightedUnavailable,omitempty"`
	Unavailable                   string   `json:"unavailable,omitempty"`
}

// AccountPerformance identifies one constituent of a household report.
type AccountPerformance struct {
	AccountID   string                `json:"accountId"`
	Performance InvestmentPerformance `json:"performance"`
}

// PortfolioPerformanceResult retains the dated underlying flows, including internal transfers.
type PortfolioPerformanceResult struct {
	SecurityAttribution *SecurityAttributionReport `json:"securityAttribution,omitempty"`
	Benchmark           *BenchmarkComparison       `json:"benchmark,omitempty"`
	From                string                     `json:"from"`
	Through             string                     `json:"through"`
	Timing              string                     `json:"timing"`
	Household           InvestmentPerformance      `json:"household"`
	Accounts            []AccountPerformance       `json:"accounts"`
	Flows               []InvestmentFlow           `json:"flows"`
}

type valuationsByAccount map[string]map[string]Balance

func (v valuationsByAccount) closing(ids []string, date string) (Balance, error) {
	var sum USD
	for _, id := range ids {
		observed, ok := v[id][date].Value()
		if !ok {
			return Balance{}, nil
		}
		var err error
		sum, err = addMoney(sum, observed)
		if err != nil {
			return Balance{}, err
		}
	}
	return KnownBalance(sum), nil
}

func validatePerformanceSelection(q PortfolioPerformanceRequest) error {
	if len(q.AccountIDs) == 0 {
		return contractjson.At("accountIds", errors.New("select one or more account IDs"))
	}
	if _, err := performanceDate(q.From); err != nil {
		return contractjson.At("from", err)
	}
	if _, err := performanceDate(q.Through); err != nil || q.Through <= q.From {
		return contractjson.At("through", errors.New("supply a closing date after from"))
	}
	seen := map[string]bool{}
	for i, id := range q.AccountIDs {
		if seen[id] {
			return atItem("accountIds", i, errors.New("duplicate account ID"))
		}
		seen[id] = true
	}
	return nil
}

func selectedInvestmentFlows(tx household.Reader, q PortfolioPerformanceRequest) ([]InvestmentFlow, error) {
	flows := []InvestmentFlow{}
	selected := map[string]bool{}
	for _, id := range q.AccountIDs {
		selected[id] = true
	}
	rows, err := storage.Scan(tx, "investflow")
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		var rec investmentFlowRecord
		var f InvestmentFlow
		if err = json.Unmarshal(row.Value, &rec); err != nil {
			return nil, err
		}
		if err = json.Unmarshal([]byte(rec.Document), &f); err != nil {
			return nil, err
		}
		if f.Date > q.From && f.Date <= q.Through && (selected[f.FromAccount] || selected[f.ToAccount]) {
			flows = append(flows, f)
		}
	}
	slices.SortStableFunc(flows, func(a, b InvestmentFlow) int { return cmp.Compare(a.Date, b.Date) })
	return flows, nil
}

// PortfolioPerformance measures actual growth between two statement closes.
// A missing value at a cash-flow boundary prevents an exact linked return.
func (h *Household) PortfolioPerformance(ctx context.Context, q PortfolioPerformanceRequest) (PortfolioPerformanceResult, error) {
	if err := validatePerformanceSelection(q); err != nil {
		return PortfolioPerformanceResult{}, err
	}
	if q.SecurityAttribution != "" && q.SecurityAttribution != "complete-records" {
		return PortfolioPerformanceResult{}, contractjson.At("securityAttribution", errors.New("use complete-records only when both statements identify every security and all activity is recorded"))
	}
	benchmark, err := compareBenchmarkLevels(q)
	if err != nil {
		return PortfolioPerformanceResult{}, contractjson.At("benchmark", err)
	}
	return transaction(ctx, h.db.View, func(tx household.Reader) (PortfolioPerformanceResult, error) {
		r := PortfolioPerformanceResult{From: q.From, Through: q.Through, Timing: "Statement closes; deposits and transfers at opening, external withdrawals at close. Includes recorded flows in (from, through]. Personal return is annualized on actual days divided by 365, with deposits paid in and withdrawals received.", Flows: []InvestmentFlow{}, Accounts: []AccountPerformance{}}
		vals := valuationsByAccount{}
		var histories [][]InvestmentAccountDetail
		dividends := map[string]USD{}
		interest := map[string]USD{}
		for i, id := range q.AccountIDs {
			hist, err := readValuations(tx, id)
			if err != nil {
				return r, atItem("accountIds", i, err)
			}
			if q.SecurityAttribution != "" {
				histories = append(histories, hist)
			}
			vals[id] = map[string]Balance{}
			for _, d := range hist {
				if !d.isBrokerageActivity() && d.Account.AsOf != "" {
					vals[id][d.Account.AsOf] = d.Account.Balance
				}
				if d.Account.AsOf <= q.From || d.Account.AsOf > q.Through {
					continue
				}
				switch {
				case d.Dividend != nil:
					dividends[id], err = addMoney(dividends[id], d.Dividend.Dividend.Amount)
				case d.Interest != nil:
					interest[id], err = addMoney(interest[id], d.Interest.Interest.Amount)
				}
				if err != nil {
					return r, err
				}
			}
		}
		r.Flows, err = selectedInvestmentFlows(tx, q)
		if err != nil {
			return r, err
		}
		r.Household, err = calculatePerformance(q, vals, r.Flows)
		if err != nil {
			return r, err
		}
		for _, id := range q.AccountIDs {
			accountQ := q
			accountQ.AccountIDs = []string{id}
			item, err := calculatePerformance(accountQ, vals, r.Flows)
			if err != nil {
				return r, err
			}
			item.RecordedInterestIncome = interest[id]
			r.Household.RecordedInterestIncome, err = addMoney(r.Household.RecordedInterestIncome, item.RecordedInterestIncome)
			if err != nil {
				return r, err
			}
			item.RecordedDividendIncome = dividends[id]
			r.Household.RecordedDividendIncome, err = addMoney(r.Household.RecordedDividendIncome, item.RecordedDividendIncome)
			if err != nil {
				return r, err
			}
			r.Accounts = append(r.Accounts, AccountPerformance{id, item})
		}
		if q.SecurityAttribution != "" {
			r.SecurityAttribution, err = securityAttribution(q, histories, r, nil)
			if err != nil {
				return r, err
			}
		}
		if benchmark != nil {
			if err := benchmark.compareHousehold(r.Household); err != nil {
				return r, err
			}
			r.Benchmark = benchmark
		}
		return r, nil
	})
}
func calculatePerformance(q PortfolioPerformanceRequest, v valuationsByAccount, flows []InvestmentFlow) (InvestmentPerformance, error) {
	var r InvestmentPerformance
	var err error
	r.Opening, err = v.closing(q.AccountIDs, q.From)
	if err != nil {
		return r, err
	}
	r.Closing, err = v.closing(q.AccountIDs, q.Through)
	if err != nil {
		return r, err
	}
	external := map[string]USD{}
	openings := map[string]USD{}
	withdrawals := map[string]USD{}
	for _, f := range flows {
		from, to := slices.Contains(q.AccountIDs, f.FromAccount), slices.Contains(q.AccountIDs, f.ToAccount)
		if from == to {
			continue
		}
		amount := f.Amount
		if from {
			amount = USDFromCents(-amount.cents)
		}
		r.NetExternalFlow, err = addMoney(r.NetExternalFlow, amount)
		if err != nil {
			return r, err
		}
		external[f.Date], err = addMoney(external[f.Date], amount)
		if err != nil {
			return r, err
		}
		if f.ToAccount == "" {
			withdrawals[f.Date], err = addMoney(withdrawals[f.Date], f.Amount)
		} else {
			d, _ := performanceDate(f.Date)
			preceding := d.AddDate(0, 0, -1).Format(time.DateOnly)
			openings[preceding], err = addMoney(openings[preceding], amount)
		}
		if err != nil {
			return r, err
		}
	}
	first, ok1 := r.Opening.Value()
	last, ok2 := r.Closing.Value()
	if !ok1 || !ok2 {
		r.Unavailable = "supply known closing valuations for every selected account on both requested dates"
		r.MoneyWeightedUnavailable = r.Unavailable
		return r, nil
	}
	r.AnnualizedMoneyWeightedReturn, r.MoneyWeightedUnavailable = personalReturn(q.From, q.Through, first, last, external)
	delta := USDFromCents(last.cents - first.cents)
	if r.NetExternalFlow.cents == math.MinInt64 {
		return r, errors.New("net cash flow exceeds supported USD range")
	}
	gain, err := addMoney(delta, USDFromCents(-r.NetExternalFlow.cents))
	if err != nil {
		return r, err
	}
	r.InvestmentGain = KnownBalance(gain)
	dates := []string{q.From, q.Through}
	for d, x := range openings {
		if x.cents != 0 {
			dates = append(dates, d)
		}
	}
	for d, x := range withdrawals {
		if x.cents != 0 {
			dates = append(dates, d)
		}
	}
	slices.Sort(dates)
	dates = slices.Compact(dates)
	factor := big.NewRat(1, 1)
	invested := false
	for i := 1; i < len(dates); i++ {
		start, end := dates[i-1], dates[i]
		left, err := v.closing(q.AccountIDs, start)
		if err != nil {
			return r, err
		}
		right, err := v.closing(q.AccountIDs, end)
		if err != nil {
			return r, err
		}
		a, ok := left.Value()
		if !ok {
			r.Unavailable = "missing closing valuation on " + start
			return r, nil
		}
		b, ok := right.Value()
		if !ok {
			r.Unavailable = "missing closing valuation on " + end
			return r, nil
		}
		capital, err := addMoney(a, openings[start])
		if err != nil {
			return r, err
		}
		ending, err := addMoney(b, withdrawals[end])
		if err != nil {
			return r, err
		}
		if capital.cents == 0 && ending.cents == 0 {
			continue
		}
		if capital.cents <= 0 {
			r.Unavailable = "nonpositive invested capital after opening flows on the period following " + start
			return r, nil
		}
		invested = true
		factor.Mul(factor, big.NewRat(ending.cents, capital.cents))
	}
	if !invested {
		r.Unavailable = "no invested capital in this reporting period"
		return r, nil
	}
	rate, _ := factor.Sub(factor, big.NewRat(1, 1)).Float64()
	if math.IsInf(rate, 0) || math.IsNaN(rate) {
		return r, errors.New("return exceeds supported range")
	}
	r.TimeWeightedReturn = &rate
	return r, nil
}
