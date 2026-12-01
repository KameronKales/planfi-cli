package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"

	samples "github.com/KameronKales/planfi-cli/examples"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/planwire"
	"github.com/KameronKales/planfi-cli/planning"
)

const maxReceiptBytes = 64 << 20

const opsUsage = `Usage: planfi [--json] [--db TARGET] ops COMMAND
  examples          List bundled synthetic forecast requests by name.
  example [NAME]    Print a forecast request. Defaults to monthly-saving.
                    Try: planfi ops example retire-and-buy | planfi --json ops forecast
  forecast          Project a supplied plan, without a household database.
  use-budget-cash   Link, copy, unlink or inspect Budget cash for a saved scenario.
                    Example: {"scenario":"baseline","action":"link","month":"2024-01"}
  saved-forecast    Project a saved household scenario.
  saved-forecast-receipt  Forecast a scenario and capture its portable replay inputs.
                    With --json, save the result object as the receipt.
  replay-forecast    Read that receipt on stdin and return the verified rows.
  budget-records    Read editable opening cash, entries and write revisions.
  budget-month      Read a monthly Budget overview.
  review            Preview a dated household review.
  set-opening-cash  Create or revise an opening cash balance.
  save-entry        Create or revise scheduled income or an expense.
  create-scenario   Save a new investment scenario.

For operations that take input, supply one JSON document on stdin. Choose the household with --db TARGET or PLANFI_DB.
Run planfi guide operations for the request fields, examples and money contract.
`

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
	Scenario string          `json:"scenario"`
	Plan     json.RawMessage `json:"plan"`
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
		document, requestedMonths, err := planwire.Unwrap(raw)
		if err != nil {
			return nil, err
		}
		months := 12
		if requestedMonths != nil {
			months = *requestedMonths
		}
		return planning.ForecastDocument(ctx, document, months)
	case "use-budget-cash":
		var q planning.BudgetCashRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err
		}
		return withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.UseBudgetCash(ctx, q) })
	case "saved-forecast", "saved-forecast-receipt":
		var q savedForecastRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err
		}
		return withHousehold(ctx, path, func(h *planning.Household) (any, error) {
			if op == "saved-forecast-receipt" {
				return h.ForecastWithReceipt(ctx, q.Scenario, q.Months)
			}
			return h.Forecast(ctx, q.Scenario, q.Months)
		})
	case "replay-forecast":
		var receipt planning.ForecastReceipt
		if err := json.Unmarshal(raw, &receipt); err != nil {
			return nil, contractjson.Invalid(err)
		}
		return planning.ReplayForecast(ctx, receipt)
	case "budget-records":
		var q struct{}
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err
		}
		return withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.BudgetRecords(ctx) })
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
			err := h.CreateScenarioDocument(ctx, q.Scenario, q.Plan)
			return struct {
				Scenario string `json:"scenario"`
			}{q.Scenario}, err
		})
	default:
		return nil, contractjson.Invalid(fmt.Errorf("unknown operation %q; run planfi ops help", op))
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
	if len(args) == 2 && args[0] == "use-budget-cash" && (args[1] == "--help" || args[1] == "-h") {
		_, err := io.WriteString(out, `Usage: planfi --db TARGET ops use-budget-cash
Read a JSON request on stdin, for example {"scenario":"baseline","action":"link","month":"2024-01"}.
Use link to refresh Budget cash on forecast or copy to store the amount once.
Select YYYY-MM, opening, current, or latest (default: latest reconciled month).
Use unlink to resume the stored assumption or status to inspect the source. Omit month for both.
The result contains linked and observation, with a dated USD amount when known.
`)
		return err
	}
	if args[0] == "example" {
		switch len(args) {
		case 1:
			_, err := io.WriteString(out, samples.ForecastRequest())
			return err
		case 2:
			for _, example := range samples.ForecastExamples() {
				if example.Name == args[1] {
					_, err := io.WriteString(out, example.Request)
					return err
				}
			}
			return contractjson.Invalid(fmt.Errorf("unknown forecast example %q; run planfi ops examples", args[1]))
		default:
			return contractjson.Invalid(errors.New("expected at most one example name; run planfi ops examples"))
		}
	}
	if len(args) != 1 {
		return contractjson.Invalid(errors.New("expected one operation name; run planfi ops help"))
	}
	if args[0] == "examples" {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(samples.ForecastExamples())
	}
	var limit int64 = 4 << 20
	if args[0] == "replay-forecast" {
		limit = maxReceiptBytes
	}
	b, err := io.ReadAll(io.LimitReader(in, limit+1))
	if err != nil {
		return err
	}
	if int64(len(b)) > limit {
		return contractjson.Invalid(fmt.Errorf("operation request exceeds %d MiB", limit>>20))
	}
	v, err := typedOperation(ctx, path, args[0], b)
	if err != nil {
		return err
	}
	if args[0] == "saved-forecast-receipt" {
		// Every receipt emitted on this interface must fit the replay input limit.
		raw, err := json.Marshal(v)
		if err != nil {
			return err
		}
		if len(raw)+1 > maxReceiptBytes {
			return fmt.Errorf("forecast receipt exceeds %d MiB; use the Go API for this household", maxReceiptBytes>>20)
		}
		_, err = out.Write(append(raw, '\n'))
		return err
	}
	return json.NewEncoder(out).Encode(v)
}
