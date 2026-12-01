package planwire

import (
	"encoding/json"
	"fmt"

	"github.com/KameronKales/planfi-cli/internal/contractjson"
)

type evidencePosition struct {
	Ticker    string  `json:"ticker"`
	Shares    float64 `json:"shares"`
	Price     float64 `json:"price"`
	QuoteAsOf string  `json:"quoteAsOf,omitempty"`
}

func (p *evidencePosition) UnmarshalJSON(b []byte) error {
	type wire evidencePosition
	return contractjson.Object(b, (*wire)(p))
}

func object[T any](v any, path string) error {
	data, err := json.Marshal(v)
	if err == nil {
		var dst T
		err = contractjson.Object(data, &dst)
	}
	if err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	return nil
}

var extraFields = map[string]func(any, string) error{
	"cash.budgetObservation": object[struct {
		Selector string `json:"selector"`
		Kind     string `json:"kind"`
		AsOf     string `json:"asOf"`
		Cents    int64  `json:"amountCents"`
	}],
	"cash.manualObservation": object[struct {
		AsOf   string  `json:"asOf"`
		Amount float64 `json:"amountUSD"`
	}],
	"stocks.statement": object[struct {
		AsOf       string             `json:"asOf"`
		Total      int64              `json:"totalCents"`
		Holdings   int64              `json:"holdingsCents"`
		Unitemized int64              `json:"unitemizedCents"`
		Positions  []evidencePosition `json:"positions"`
	}],
	"stocks.budgetTransferAsOf": func(v any, path string) error {
		if _, ok := v.(string); !ok {
			return fmt.Errorf("%s must be a date string", path)
		}
		return nil
	},
	"stocks.individualHoldings[].price": func(v any, path string) error {
		if _, ok := v.(json.Number); !ok {
			return fmt.Errorf("%s must be a unit price", path)
		}
		return nil
	},
}
