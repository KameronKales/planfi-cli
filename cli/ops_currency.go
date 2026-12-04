package cli

import (
	"context"

	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/planning"
)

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
