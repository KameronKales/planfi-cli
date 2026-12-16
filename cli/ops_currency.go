package cli

import (
	"context"

	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/planning"
)

func init() {
	registerOperation(operation[planning.ReportingCurrency, planning.ReportingCurrency]("currency", "set-reporting-currency", "Set the currency in which the household sees its budget and net worth.", "write"))
	registerOperation(operation[planning.SaveExchangeRatesRequest, planning.SaveExchangeRatesResult]("currency", "save-exchange-rates", "Store dated exchange-rate observations in either direction.", "write"))
	registerOperation(operation[planning.SaveCurrencyBudgetRecordsRequest, planning.SaveCurrencyBudgetRecordsResult]("currency", "save-currency-budget-records", "Record native account openings, spending, transfers and monthly targets.", "write"))
	registerOperation(operation[planning.HouseholdCurrencyReportRequest, planning.HouseholdCurrencyReport]("currency", "household-currency-report", "Show household net worth at closing rates and spending at posting-date rates.", "read"))
	registerOperationDispatcher(dispatchCurrencyOp)
	registerOperationSchema("save-currency-budget-records", saveCurrencyBudgetRecordsContractSchema)
}

func saveCurrencyBudgetRecordsContractSchema(root schema, request bool) {
	if !request {
		return
	}
	postings := root["properties"].(schema)["postings"].(schema)["items"].(schema)
	postingProps := postings["properties"].(schema)
	postingProps["kind"] = schema{"type": "string", "enum": []string{"expense", "refund", "income", "transfer"}}
	postingProps["category"] = schema{"type": "string", "minLength": 1, "description": "Single lowercase spending category for an expense or refund. Mutually exclusive with allocations."}
	allocItems := postingProps["allocations"].(schema)["items"].(schema)
	allocItems["properties"].(schema)["category"] = schema{"type": "string", "minLength": 1}
	postingProps["allocations"] = schema{
		"type":        "array",
		"minItems":    1,
		"items":       allocItems,
		"description": "Positive category splits in the posting currency summing to amount in exact minor units. Mutually exclusive with category; valid only for expense or refund.",
	}
	postings["oneOf"] = []schema{
		{
			"properties": schema{
				"kind":        schema{"enum": []string{"expense", "refund"}},
				"allocations": false,
				"to":          false,
				"received":    false,
				"bankLeg":     false,
			},
			"required": []string{"category"},
		},
		{
			"properties": schema{
				"kind":     schema{"enum": []string{"expense", "refund"}},
				"category": false,
				"to":       false,
				"received": false,
				"bankLeg":  false,
			},
			"required": []string{"allocations"},
		},
		{
			"properties": schema{
				"kind":        schema{"const": "income"},
				"category":    false,
				"allocations": false,
				"to":          false,
				"received":    false,
				"bankLeg":     false,
			},
		},
		{
			"properties": schema{
				"kind":        schema{"const": "transfer"},
				"category":    false,
				"allocations": false,
			},
			"required": []string{"to", "received"},
		},
	}
}

func dispatchCurrencyOp(ctx context.Context, path, op string, raw []byte) (any, error, bool) {
	switch op {
	case "set-reporting-currency":
		var q planning.ReportingCurrency
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.SetReportingCurrency(ctx, q) })
		return res, err, true
	case "save-exchange-rates":
		var q planning.SaveExchangeRatesRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.SaveExchangeRates(ctx, q) })
		return res, err, true
	case "save-currency-budget-records":
		var q planning.SaveCurrencyBudgetRecordsRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.SaveCurrencyBudgetRecords(ctx, q) })
		return res, err, true
	case "household-currency-report":
		var q planning.HouseholdCurrencyReportRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.HouseholdCurrencyReport(ctx, q) })
		return res, err, true
	default:
		return nil, nil, false
	}
}
