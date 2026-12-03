// A forecast receipt carries the inputs needed to verify a saved-scenario forecast offline.
package planning

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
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
	AccountSources   []InventoryForecastSource `json:"accountSources,omitempty"`
	BudgetCashSource *ForecastBudgetSource     `json:"budgetCashSource,omitempty"`
	IntegrityDigest  string                    `json:"integrityDigest"`
	ReceiptVersion   int                       `json:"receiptVersion"`
	EngineVersion    string                    `json:"engineVersion"`
	TaxRulesVersion  string                    `json:"taxRulesVersion"`
	CalculatedAt     time.Time                 `json:"calculatedAt"`
	Scenario         string                    `json:"scenario"`
	ScenarioRevision int64                     `json:"scenarioRevision"`
	Months           int                       `json:"months"`
	EffectivePlan    json.RawMessage           `json:"effectivePlan"`
	HistorySource    string                    `json:"historySource"`
	History          json.RawMessage           `json:"history"`
	Quotes           map[string]ForecastQuote  `json:"quotes"`
	RentalMarkets    []engine.RentalMarket     `json:"rentalMarkets,omitempty"`
	Rows             []MonthBalance            `json:"rows"`
}

const forecastReceiptVersion = 4
const inventoryReceiptVersion = 5

// Normalize raw plan and history JSON before hashing. Struct field order in the
// typed receipt is fixed, maps are sorted by encoding/json, and array order stays
// significant. Decimal canonicalization preserves large integers exactly.
func canonicalReceiptJSON(b []byte) (json.RawMessage, error) {
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	v, err := contractjson.ReadValue(d)
	if err != nil {
		return nil, err
	}
	var normalize func(any) (any, error)
	normalize = func(v any) (any, error) {
		switch x := v.(type) {
		case json.Number:
			return canonicalReceiptNumber(x)
		case []any:
			for i, item := range x {
				x[i], err = normalize(item)
				if err != nil {
					return nil, err
				}
			}
		case map[string]any:
			for key, item := range x {
				x[key], err = normalize(item)
				if err != nil {
					return nil, err
				}
			}
		}
		return v, nil
	}
	v, err = normalize(v)
	if err != nil {
		return nil, err
	}
	return json.Marshal(v)
}

func canonicalReceiptNumber(n json.Number) (json.Number, error) {
	raw := n.String()
	sign := ""
	if strings.HasPrefix(raw, "-") {
		sign = "-"
		raw = raw[1:]
	}
	mantissa, power, hasPower := strings.Cut(strings.ToLower(raw), "e")
	var exponent int64
	if hasPower {
		var err error
		// A signed 32-bit decimal exponent covers every supported engine value.
		exponent, err = strconv.ParseInt(power, 10, 32)
		if err != nil {
			return "", contractjson.Invalid(err)
		}
	}
	integer, fraction, _ := strings.Cut(mantissa, ".")
	digits := strings.TrimLeft(integer+fraction, "0")
	if digits == "" {
		return "0", nil
	}
	coefficient := strings.TrimRight(digits, "0")
	exponent += int64(len(digits) - len(coefficient) - len(fraction))
	return json.Number(sign + coefficient + "e" + strconv.FormatInt(exponent, 10)), nil
}

func (r ForecastReceipt) digest() (string, error) {
	var err error
	r.EffectivePlan, err = canonicalReceiptJSON(r.EffectivePlan)
	if err != nil {
		return "", err
	}
	r.History, err = canonicalReceiptJSON(r.History)
	if err != nil {
		return "", err
	}
	r.IntegrityDigest = ""
	hash := sha256.New()
	if err := json.NewEncoder(hash).Encode(r); err != nil {
		return "", err
	}
	return "sha256:" + hex.EncodeToString(hash.Sum(nil)), nil
}

func (v *MonthBalance) UnmarshalJSON(b []byte) error {
	type fields MonthBalance
	return contractjson.Object(b, (*fields)(v))
}

func (v *PurchaseLoan) UnmarshalJSON(b []byte) error {
	type fields PurchaseLoan
	return contractjson.Object(b, (*fields)(v))
}

func (v *SpendingFunding) UnmarshalJSON(b []byte) error {
	type fields SpendingFunding
	return contractjson.Object(b, (*fields)(v))
}

func (v *ForecastQuote) UnmarshalJSON(b []byte) error {
	type fields ForecastQuote
	return contractjson.Object(b, (*fields)(v))
}
func (r *ForecastReceipt) UnmarshalJSON(b []byte) error {
	// Read the version first because other engines may require different row fields.
	var header struct {
		ReceiptVersion  int    `json:"receiptVersion"`
		EngineVersion   string `json:"engineVersion"`
		TaxRulesVersion string `json:"taxRulesVersion"`
	}
	if err := json.Unmarshal(b, &header); err != nil {
		return contractjson.Invalid(err)
	}
	if header.ReceiptVersion > 0 && header.EngineVersion != "" && header.TaxRulesVersion != "" {
		if err := receiptCompatibility(header.ReceiptVersion, header.EngineVersion, header.TaxRulesVersion); err != nil {
			return err
		}
	}
	type fields ForecastReceipt
	var decoded fields
	if err := contractjson.Object(b, &decoded); err != nil {
		return err
	}
	// Rental observations share the vendor import type. Apply the stricter
	// receipt object contract here without changing the provider interface.
	var raw struct {
		Markets []json.RawMessage `json:"rentalMarkets"`
		Quotes  json.RawMessage   `json:"quotes"`
	}
	if err := json.Unmarshal(b, &raw); err != nil {
		return err
	}
	if _, err := contractjson.ReadValue(json.NewDecoder(bytes.NewReader(raw.Quotes))); err != nil {
		return err
	}
	for i, record := range raw.Markets {
		if err := contractjson.Object(record, &decoded.RentalMarkets[i]); err != nil {
			return fmt.Errorf("rentalMarkets[%d]: %w", i, err)
		}
	}
	*r = ForecastReceipt(decoded)
	return nil
}

// ForecastWithReceipt reads the effective plan and market observations in one
// household snapshot. It returns the results and replay inputs without saving them.
func (h *Household) ForecastWithReceipt(ctx context.Context, scenario string, months int) (ForecastReceipt, error) {
	var evidence invest.MarketEvidence
	inputs, err := h.forecastInputs(ctx, scenario, months, &evidence)
	if err != nil {
		return ForecastReceipt{}, err
	}
	return makeForecastReceipt(ctx, inputs, months, evidence, nil, nil)
}

// ForecastWithAccountsReceipt freezes the same snapshot and account selection as ForecastWithAccounts.
func (h *Household) ForecastWithAccountsReceipt(ctx context.Context, q InventoryForecastRequest) (ForecastReceipt, error) {
	var evidence invest.MarketEvidence
	inputs, result, err := h.inventoryInputs(ctx, q, &evidence)
	if err != nil {
		return ForecastReceipt{}, err
	}
	return makeForecastReceipt(ctx, inputs, q.Months, evidence, result.Sources, result.BudgetCashSource)
}

func makeForecastReceipt(ctx context.Context, inputs invest.ForecastInputs, months int, evidence invest.MarketEvidence, sources []InventoryForecastSource, cash *ForecastBudgetSource) (ForecastReceipt, error) {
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
	r := ForecastReceipt{ReceiptVersion: forecastReceiptVersion, EngineVersion: engine.Version(), TaxRulesVersion: specialist.TaxRulesInfo().RulesVersion,
		CalculatedAt: history.AsOf, Scenario: inputs.Scenario.ID, ScenarioRevision: inputs.Scenario.Revision,
		Months: months, EffectivePlan: public, HistorySource: evidence.HistorySource, History: raw,
		RentalMarkets: history.RentalMarkets, Quotes: make(map[string]ForecastQuote, len(evidence.Quotes)), Rows: rows}
	if len(sources) > 0 {
		r.ReceiptVersion = inventoryReceiptVersion
		r.AccountSources = sources
		r.BudgetCashSource = cash
	}
	for symbol, q := range evidence.Quotes {
		r.Quotes[symbol] = ForecastQuote{q.Price, q.AsOf, q.Source}
	}
	r.IntegrityDigest, err = r.digest()
	if err != nil {
		return ForecastReceipt{}, err
	}
	if err := ctx.Err(); err != nil {
		return ForecastReceipt{}, err
	}
	return r, nil
}

// ErrIncompatibleReceipt means the receipt requires a different engine, rules or format version.
var ErrIncompatibleReceipt = errors.New("incompatible forecast receipt")

func receiptCompatibility(version int, engineVersion, taxRules string) error {
	if (version != forecastReceiptVersion && version != inventoryReceiptVersion) || engineVersion != engine.Version() || taxRules != specialist.TaxRulesInfo().RulesVersion {
		return fmt.Errorf("%w: requires format %d, PlanFi %s and tax rules %s", ErrIncompatibleReceipt, version, engineVersion, taxRules)
	}
	return nil
}

// ReplayForecast recalculates and checks every monthly balance. It never opens
// household storage and never fetches remote data. The digest covers the captured provenance and
// outputs. Authenticating their origin requires a separately trusted value.
func ReplayForecast(ctx context.Context, r ForecastReceipt) ([]MonthBalance, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := receiptCompatibility(r.ReceiptVersion, r.EngineVersion, r.TaxRulesVersion); err != nil {
		return nil, err
	}
	if r.ReceiptVersion == inventoryReceiptVersion && len(r.AccountSources) == 0 ||
		r.ReceiptVersion == forecastReceiptVersion && (len(r.AccountSources) > 0 || r.BudgetCashSource != nil) {
		return nil, contractjson.Invalid(errors.New("account source evidence requires receipt format 5"))
	}
	if err := validateMonths(r.Months); err != nil {
		return nil, err
	}
	if r.CalculatedAt.IsZero() || len(r.Rows) != r.Months+1 {
		return nil, contractjson.Invalid(errors.New("receipt requires its calculation time and one row per projected month plus the opening row"))
	}
	if strings.TrimSpace(r.Scenario) == "" || r.ScenarioRevision <= 0 || strings.TrimSpace(r.HistorySource) == "" || r.Quotes == nil {
		return nil, contractjson.Invalid(errors.New("receipt requires scenario, positive scenarioRevision, historySource and quotes"))
	}
	for i, row := range r.Rows {
		if row.PurchaseLoans == nil {
			return nil, contractjson.Invalid(fmt.Errorf("rows[%d].purchaseLoans must be an array", i))
		}
	}
	// Receipts store normalized historical returns. Vendor import formats and
	// inline prices are meaningful only when loading data into a household.
	var saved struct {
		Equity json.RawMessage `json:"monthlyReturns"`
		Bonds  json.RawMessage `json:"bondMonthlyReturns,omitempty"`
		Dates  json.RawMessage `json:"yearlyDates"`
	}
	if err := contractjson.Object(r.History, &saved); err != nil {
		return nil, err
	}
	history, err := engine.DecodeHistory(r.History)
	if err != nil {
		return nil, contractjson.Invalid(err)
	}
	history.AsOf = r.CalculatedAt
	history.RentalMarkets = r.RentalMarkets
	history.Prices = make(map[string]float64, len(r.Quotes))
	for key, q := range r.Quotes {
		if strings.TrimSpace(q.Source) == "" {
			return nil, contractjson.Invalid(fmt.Errorf("quote %q requires a source", key))
		}
		if q.AsOf != nil {
			if _, err := time.Parse(time.RFC3339Nano, *q.AsOf); err != nil {
				return nil, contractjson.Invalid(fmt.Errorf("invalid observation timestamp for %q: %w", key, err))
			}
		}
		history.Prices[key] = q.PriceUSD
	}
	if err := engine.ValidatePrices(history.Prices); err != nil {
		return nil, contractjson.Invalid(err)
	}
	digest, err := r.digest()
	if err != nil {
		return nil, contractjson.Invalid(err)
	}
	if digest != r.IntegrityDigest {
		return nil, contractjson.Invalid(errors.New("forecast receipt integrity digest does not match its contents"))
	}
	document, err := planwire.ToEngine(r.EffectivePlan)
	if err != nil {
		return nil, err
	}
	rows, err := project(ctx, document, r.Months, history)
	if err != nil {
		return nil, err
	}
	// Older receipts predate the optional determination details. Their digest
	// and monetary rows still verify. Only the legacy, unelected table can lack evidence.
	for i := range rows {
		current, saved := rows[i].RMD, r.Rows[i].RMD
		if current == nil || saved == nil || len(current.Accounts) != len(saved.Accounts) {
			continue
		}
		for j, account := range current.Accounts {
			if saved.Accounts[j].Determination == nil && account.Determination != nil && account.Determination.BeneficiaryAssumption == "unspecified" {
				current.Accounts[j].Determination = nil
			}
		}
	}
	if !slices.EqualFunc(rows, r.Rows, MonthBalance.Equal) {
		return nil, contractjson.Invalid(errors.New("recalculated balances differ from the forecast receipt"))
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return rows, nil
}
