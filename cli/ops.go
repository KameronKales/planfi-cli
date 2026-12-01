package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/planning"
)

const opsUsage = `Usage: planfi [--json] [--db TARGET] ops COMMAND
  example           Print a typed sample request for forecast.
  forecast          Project a supplied plan, without a household database.
  saved-forecast    Project a saved household scenario.
  budget-month      Read a monthly Budget overview.
  review            Preview a dated household review.
  set-opening-cash  Create or revise an opening cash balance.
  save-entry        Create or revise scheduled income or an expense.
  create-scenario   Save a new investment scenario.

Supply one JSON document on stdin. Choose the household with --db TARGET or PLANFI_DB.
Run planfi guide operations for the request fields, examples and money contract.
`

type forecastRequest struct {
	Plan   planning.Plan `json:"plan"`
	Months int           `json:"months"`
}
type savedForecastRequest struct {
	Scenario string `json:"scenario"`
	Months   int    `json:"months"`
}
type reviewRequest struct {
	Scenario string `json:"scenario"`
	AsOf     string `json:"asOf"`
}
type cashRequest struct {
	Date     string       `json:"date"`
	Amount   planning.USD `json:"amount"`
	Revision string       `json:"revision,omitempty"`
}
type entryRequest struct {
	Entry    planning.Entry `json:"entry"`
	Revision string         `json:"revision,omitempty"`
}
type scenarioRequest struct {
	Scenario string        `json:"scenario"`
	Plan     planning.Plan `json:"plan"`
}

func exampleForecast() forecastRequest {
	return forecastRequest{Months: 12, Plan: planning.Plan{
		Age: 40, RetirementAge: 65, Years: 30, LifeExpectancy: 90, WithdrawalRate: .04, InflationRate: .02,
		AnnualSpending: planning.USDFromCents(3600000),
		Stocks:         planning.Account{Initial: planning.USDFromCents(2500000), MonthlyContribution: planning.USDFromCents(30000), AnnualGrowthRate: .05},
		Cash:           planning.Account{Initial: planning.USDFromCents(500000), MonthlyContribution: planning.USDFromCents(10000), AnnualGrowthRate: .01},
	}}
}

func withHousehold(ctx context.Context, path string, fn func(*planning.Household) (any, error)) (any, error) {
	if path == "" {
		path = os.Getenv("PLANFI_DB")
	}
	if path == "" {
		return nil, errors.New("supply --db or PLANFI_DB for this household operation")
	}
	h, err := planning.Open(ctx, path)
	if err != nil {
		return nil, err
	}
	defer h.Close()
	return fn(h)
}

func typedOperation(ctx context.Context, path, op string, raw []byte) (any, error) {
	switch op {
	case "forecast":
		var q forecastRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err
		}
		return planning.Forecast(ctx, q.Plan, q.Months)
	case "saved-forecast":
		var q savedForecastRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err
		}
		return withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.Forecast(ctx, q.Scenario, q.Months) })
	case "budget-month":
		var q struct {
			Month string `json:"month"`
		}
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err
		}
		return withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.MonthlyBudget(ctx, q.Month) })
	case "review":
		var q reviewRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err
		}
		return withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.Review(ctx, q.Scenario, q.AsOf) })
	case "set-opening-cash":
		var q cashRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err
		}
		return withHousehold(ctx, path, func(h *planning.Household) (any, error) {
			r, err := h.SetOpeningCash(ctx, q.Date, q.Amount, q.Revision)
			return revisionReceipt{r}, err
		})
	case "save-entry":
		var q entryRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err
		}
		return withHousehold(ctx, path, func(h *planning.Household) (any, error) {
			r, err := h.SaveEntry(ctx, q.Entry, q.Revision)
			return revisionReceipt{r}, err
		})
	case "create-scenario":
		var q scenarioRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err
		}
		return withHousehold(ctx, path, func(h *planning.Household) (any, error) {
			err := h.CreateScenario(ctx, q.Scenario, q.Plan)
			return struct {
				Scenario string `json:"scenario"`
			}{q.Scenario}, err
		})
	default:
		return nil, fmt.Errorf("unknown operation %q; run planfi ops help", op)
	}
}

type revisionReceipt struct {
	Revision string `json:"revision"`
}

func operations(ctx context.Context, path string, args []string, in io.Reader, out io.Writer) error {
	if len(args) == 0 || len(args) == 1 && (args[0] == "help" || args[0] == "--help") {
		_, err := io.WriteString(out, opsUsage)
		return err
	}
	if len(args) != 1 {
		return errors.New("expected one operation name; run planfi ops help")
	}
	if args[0] == "example" {
		return json.NewEncoder(out).Encode(exampleForecast())
	}
	const limit = 4 << 20
	b, err := io.ReadAll(io.LimitReader(in, limit+1))
	if err != nil {
		return err
	}
	if len(b) > limit {
		return errors.New("operation request exceeds 4 MiB")
	}
	v, err := typedOperation(ctx, path, args[0], b)
	if err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(v)
}
