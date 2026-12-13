package cli

import (
	"context"
	"encoding/json"

	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/planning"
)

type archiveAccountRequest struct {
	ID       string            `json:"id"`
	Revision planning.Revision `json:"revision"`
}

type equityGrantIDRequest struct {
	ID string `json:"id"`
}

func dispatchBrokerageOp(ctx context.Context, path, op string, raw []byte) (any, error, bool) {
	switch op {
	case "archive-investment-account":
		var q archiveAccountRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.ArchiveInvestmentAccount(ctx, q.ID, q.Revision) })
		return res, err, true
	case "save-hsa-receipt":
		var q planning.SaveHSAReceiptRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.SaveHSAReceipt(ctx, q) })
		return res, err, true
	case "list-hsa-receipts":
		var q planning.HSAReceiptFilter
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.ListHSAReceipts(ctx, q) })
		return res, err, true
	case "archive-hsa-receipt":
		var q archiveAccountRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.ArchiveHSAReceipt(ctx, q.ID, q.Revision) })
		return res, err, true
	case "save-equity-grant":
		var q planning.SaveEquityGrantRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.SaveEquityGrant(ctx, q) })
		return res, err, true
	case "get-equity-grant":
		var q equityGrantIDRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.GetEquityGrant(ctx, q.ID) })
		return res, err, true
	case "list-equity-grants":
		var q planning.EquityGrantFilter
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.ListEquityGrants(ctx, q) })
		return res, err, true
	case "archive-equity-grant":
		var q archiveAccountRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.ArchiveEquityGrant(ctx, q.ID, q.Revision) })
		return res, err, true
	case "project-equity-comp":
		var q planning.EquityCompProjectionRequest
		if err := json.Unmarshal(raw, &q); err != nil {
			return nil, contractjson.Invalid(err), true
		}
		if q.GrantID != "" && q.Grant == nil {
			res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.ProjectEquityComp(ctx, q) })
			return res, err, true
		}
		res, err := planning.ProjectEquityComp(ctx, q)
		return res, err, true
	case "list-investment-accounts":
		var q planning.InvestmentAccountFilter
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.InvestmentAccounts(ctx, q) })
		return res, err, true
	case "get-investment-account":
		var q investmentAccountLookup
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.InvestmentAccount(ctx, q.Account) })
		return res, err, true
	case "save-investment-account":
		var q planning.SaveInvestmentAccountRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.SaveInvestmentAccount(ctx, q) })
		return res, err, true
	case "list-investment-valuations", "investment-valuations":
		var q investmentAccountLookup
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.InvestmentValuations(ctx, q.Account) })
		return res, err, true
	case "transfer-brokerage-lot":
		var q planning.BrokerageLotTransferRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.TransferBrokerageLot(ctx, q) })
		return res, err, true
	case "post-brokerage-trade":
		var q planning.PostBrokerageTradeRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.PostBrokerageTrade(ctx, q) })
		return res, err, true
	case "post-brokerage-interest":
		var q planning.PostBrokerageInterestRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.PostBrokerageInterest(ctx, q) })
		return res, err, true
	case "post-brokerage-dividend":
		var q planning.PostBrokerageDividendRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.PostBrokerageDividend(ctx, q) })
		return res, err, true
	case "post-brokerage-split":
		var q planning.PostBrokerageSplitRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.PostBrokerageSplit(ctx, q) })
		return res, err, true
	case "preview-brokerage-statement":
		var q planning.BrokerageStatementRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.PreviewBrokerageStatement(ctx, q) })
		return res, err, true
	case "import-brokerage-statement":
		var q planning.BrokerageStatementRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.ImportBrokerageStatement(ctx, q) })
		return res, err, true
	case "save-investment-flow":
		var q planning.InvestmentFlow
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.SaveInvestmentFlow(ctx, q) })
		return res, err, true
	case "currency-security-report":
		var q planning.CurrencySecurityReportRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.CurrencySecurityReport(ctx, q) })
		return res, err, true
	case "security-report":
		var q planning.SecurityReportRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.SecurityReport(ctx, q) })
		return res, err, true
	case "portfolio-performance":
		var q planning.PortfolioPerformanceRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.PortfolioPerformance(ctx, q) })
		return res, err, true
	case "rebalance-with-accounts":
		var q planning.InventoryRebalanceRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.RebalanceWithAccounts(ctx, q) })
		return res, err, true
	case "screen-tax-loss-harvesting":
		var q planning.ScreenTaxLossHarvestingRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.ScreenTaxLossHarvesting(ctx, q) })
		return res, err, true
	case "evaluate-tax-loss-harvesting":
		var q planning.EvaluateTaxLossHarvestingRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		if q.AsOf == "" {
			res, err := planning.EvaluateTaxLossHarvesting(ctx, q)
			return res, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.EvaluateTaxLossHarvesting(ctx, q) })
		return res, err, true
	case "forecast-with-accounts":
		var q planning.InventoryForecastRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) { return h.ForecastWithAccounts(ctx, q) })
		return res, err, true
	default:
		return nil, nil, false
	}
}
