// A forecast receipt carries the inputs needed to verify a saved-scenario forecast offline.
package planning

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	engine "github.com/KameronKales/planfi-cli"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/invest"
	"github.com/KameronKales/planfi-cli/internal/planwire"
	"github.com/KameronKales/planfi-cli/internal/specialist"
)

// ForecastQuote is the local market observation supplied to the engine.
// Historical imports may lack an observation timestamp.
type ForecastQuote struct {
	PriceUSD float64 `json:"priceUsd"`
	AsOf     *string `json:"asOf,omitempty"`
	Source   string  `json:"source"`
}

// ForecastReceipt contains private household assumptions, the market inputs
// visible to this forecast and the resulting monthly balances.
type ForecastReceipt struct {
	ReceiptVersion   int                      `json:"receiptVersion"`
	EngineVersion    string                   `json:"engineVersion"`
	TaxRulesVersion  string                   `json:"taxRulesVersion"`
	CalculatedAt     time.Time                `json:"calculatedAt"`
	Scenario         string                   `json:"scenario"`
	ScenarioRevision int64                    `json:"scenarioRevision"`
	Months           int                      `json:"months"`
	EffectivePlan    json.RawMessage          `json:"effectivePlan"`
	HistorySource    string                   `json:"historySource"`
	History          json.RawMessage          `json:"history"`
	Quotes           map[string]ForecastQuote `json:"quotes"`
	RentalMarkets    []engine.RentalMarket    `json:"rentalMarkets,omitempty"`
	Rows             []MonthBalance           `json:"rows"`
}

func (r *ForecastReceipt) UnmarshalJSON(b []byte) error {
	type fields ForecastReceipt
	return contractjson.Object(b, (*fields)(r))
}

// ForecastWithReceipt reads the effective plan and market observations in one
// household snapshot. It returns the results and replay inputs without saving them.
func (h *Household) ForecastWithReceipt(ctx context.Context, scenario string, months int) (ForecastReceipt, error) {
	var evidence invest.MarketEvidence
	inputs, err := h.forecastInputs(ctx, scenario, months, &evidence)
	if err != nil {
		return ForecastReceipt{}, err
	}
	rows, err := project(ctx, inputs.Scenario.Input, months, inputs.History)
	if err != nil {
		return ForecastReceipt{}, err
	}
	history := inputs.History
	history.Prices = nil // The dated observations below retain the source of each price.
	raw, err := json.Marshal(history)
	if err != nil {
		return ForecastReceipt{}, err
	}
	public, err := planwire.FromEngine(inputs.Scenario.Input)
	if err != nil {
		return ForecastReceipt{}, err
	}
	r := ForecastReceipt{ReceiptVersion: 2, EngineVersion: engine.Version(), TaxRulesVersion: specialist.TaxRulesInfo().RulesVersion,
		CalculatedAt: history.AsOf, Scenario: inputs.Scenario.ID, ScenarioRevision: inputs.Scenario.Revision,
		Months: months, EffectivePlan: public, HistorySource: evidence.HistorySource, History: raw,
		RentalMarkets: history.RentalMarkets, Quotes: make(map[string]ForecastQuote, len(evidence.Quotes)), Rows: rows}
	for symbol, q := range evidence.Quotes {
		r.Quotes[symbol] = ForecastQuote{q.Price, q.AsOf, q.Source}
	}
	return r, nil
}

// ErrIncompatibleReceipt means the receipt requires a different engine, rules or format version.
var ErrIncompatibleReceipt = errors.New("incompatible forecast receipt")

// ReplayForecast recalculates and checks every monthly balance. It never opens
// household storage and never fetches remote data. Verification is numerical,
// not a signature of the receipt's origin.
func ReplayForecast(ctx context.Context, r ForecastReceipt) ([]MonthBalance, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if r.ReceiptVersion != 2 || r.EngineVersion != engine.Version() || r.TaxRulesVersion != specialist.TaxRulesInfo().RulesVersion {
		return nil, fmt.Errorf("%w: requires format %d, PlanFi %s and tax rules %s", ErrIncompatibleReceipt, r.ReceiptVersion, r.EngineVersion, r.TaxRulesVersion)
	}
	if err := validateMonths(r.Months); err != nil {
		return nil, err
	}
	if r.CalculatedAt.IsZero() || len(r.Rows) != r.Months+1 {
		return nil, contractjson.Invalid(errors.New("receipt requires its calculation time and one row per projected month plus the opening row"))
	}
	history, err := engine.DecodeHistory(r.History)
	if err != nil {
		return nil, contractjson.Invalid(err)
	}
	history.AsOf = r.CalculatedAt
	history.RentalMarkets = r.RentalMarkets
	history.Prices = make(map[string]float64, len(r.Quotes))
	for key, q := range r.Quotes {
		history.Prices[key] = q.PriceUSD
	}
	if err := engine.ValidatePrices(history.Prices); err != nil {
		return nil, contractjson.Invalid(err)
	}
	document, err := planwire.ToEngine(r.EffectivePlan)
	if err != nil {
		return nil, err
	}
	rows, err := project(ctx, document, r.Months, history)
	if err != nil {
		return nil, err
	}
	if !slices.EqualFunc(rows, r.Rows, MonthBalance.Equal) {
		return nil, contractjson.Invalid(errors.New("recalculated balances differ from the forecast receipt"))
	}
	return rows, nil
}
