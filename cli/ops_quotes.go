package cli

import (
	"context"

	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/planning"
)

type saveQuotesRequest struct {
	Items []planning.QuoteObservation `json:"items"`
}

type listQuotesRequest struct {
	Symbols []string `json:"symbols,omitempty"`
}

func init() {
	registerOperation(operation[saveQuotesRequest, []planning.QuoteObservation]("quotes", "save-quotes", "Save dated USD unit prices in one transaction.", "write"))
	registerOperation(operation[listQuotesRequest, []planning.QuoteObservation]("quotes", "list-quotes", "Read saved dated security quotes, optionally filtered by symbol.", "read"))
	registerOperationDispatcher(dispatchQuoteOp)
}

func dispatchQuoteOp(ctx context.Context, path, op string, raw []byte) (any, error, bool) {
	switch op {
	case "save-quotes":
		var q saveQuotesRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.SaveQuotes(ctx, q.Items) })
		return res, err, true
	case "list-quotes":
		var q listQuotesRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.Quotes(ctx, q.Symbols) })
		return res, err, true
	default:
		return nil, nil, false
	}
}
