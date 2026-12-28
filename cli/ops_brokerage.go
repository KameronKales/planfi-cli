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

func init() {
	registerOperation(operation[planning.InventoryRebalanceRequest, planning.InventoryRebalanceResult]("brokerage", "rebalance-with-accounts", "Preview an allocation and account-specific trades using selected statement revisions.", "read"))
	registerOperation(operation[planning.ScreenTaxLossHarvestingRequest, planning.ScreenTaxLossHarvestingResult]("brokerage", "screen-tax-loss-harvesting", "Screen active taxable brokerage lots for gross unrealized losses at same-day saved quotes and 30-day lookback same-symbol or equivalent-group purchases across saved and optional external accounts.", "read"))
	registerOperation(operation[planning.EvaluateTaxLossHarvestingRequest, planning.EvaluateTaxLossHarvestingResult]("brokerage", "evaluate-tax-loss-harvesting", "Compute cent-exact 2026 federal tax-loss harvesting benefit (IRC §1222 netting, $3,000/$1,500 MFS cap, §1212 carryforward, 3.8% NIIT, and §1091 wash-sale treatment).", "read"))
	registerOperation(operation[planning.CapitalLossCarryforwardRequest, planning.CapitalLossCarryforwardResult]("brokerage", "project-capital-loss-carryforward", "Project a 1-40 year character-preserving IRC §1212(b) short-term and long-term capital-loss carryforward schedule against future capital gains and annual IRC §1211(b) ordinary-income loss caps ($3,000 single/MFJ/HOH; $1,500 MFS).", "none"))
	registerOperation(operation[investmentAccountLookup, []planning.InvestmentAccountDetail]("brokerage", "list-investment-valuations", "Read retained statement revisions and corrections for one named account.", "read"))
	registerOperation(deprecatedOperation[investmentAccountLookup, []planning.InvestmentAccountDetail]("brokerage", "investment-valuations", "list-investment-valuations", "Read retained statement revisions and corrections for one named account.", "read"))
	registerOperation(operation[planning.BrokerageStatementRequest, planning.BrokerageStatementResult]("brokerage", "import-brokerage-statement", "Atomically batch-import reviewed taxable USD brokerage trades, dividends/DRIP, sweep interest, and opening lots from OFX/QFX INVSTMTMSGSRSV1 (1.x SGML or 2.x XML), a built-in institution CSV preset (fidelity, vanguard, schwab, auto), or mapped CSV with IRC section 1012 tax-lot relief, SECLIST resolution, INVPOSLIST position reconciliation, and idempotent deduplication.", "write"))
	registerOperation(operation[planning.BrokerageStatementRequest, planning.BrokerageStatementResult]("brokerage", "preview-brokerage-statement", "Preview taxable USD brokerage activities and opening tax lots from OFX/QFX INVSTMTMSGSRSV1 (1.x SGML or 2.x XML), a built-in institution CSV preset (fidelity, vanguard, schwab, auto), or mapped CSV with IRC section 1012 tax-lot relief (spec_id default or opt-in fifo/lifo/hifo), SECLIST resolution, INVPOSLIST position reconciliation, missing-reference review, duplicates, conflicts, and explicit unsupported-row exclusions.", "read"))
	registerOperation(operation[planning.PostBrokerageInterestRequest, planning.InvestmentAccountDetail]("brokerage", "post-brokerage-interest", "Credit an actual positive USD bank-sweep interest payment to a taxable brokerage.", "write"))
	registerOperation(operation[planning.PostBrokerageSplitRequest, planning.InvestmentAccountDetail]("brokerage", "post-brokerage-split", "Apply a same-security split to all open lots in a taxable brokerage.", "write"))
	registerOperation(operation[planning.PostBrokerageDividendRequest, planning.InvestmentAccountDetail]("brokerage", "post-brokerage-dividend", "Post a USD dividend and optional linked same-day reinvestment.", "write"))
	registerOperation(operation[planning.BrokerageLotTransferRequest, planning.BrokerageLotTransferResult]("brokerage", "transfer-brokerage-lot", "Move a specific tracked equity lot in kind between the same owners’ taxable brokerages, preserving acquisition date and basis.", "write"))
	registerOperation(operation[planning.PostBrokerageTradeRequest, planning.InvestmentAccountDetail]("brokerage", "post-brokerage-trade", "Post a settled US equity purchase or specific-lot sale. A new sale receipt includes the acquisition date and holding term.", "write"))
	registerOperation(operation[planning.InvestmentFlow, planning.InvestmentFlow]("brokerage", "save-investment-flow", "Record one actual deposit, withdrawal or owned-account transfer by stable ID.", "write"))
	registerOperation(operation[planning.CurrencySecurityReportRequest, planning.CurrencySecurityReportResult]("brokerage", "currency-security-report", "Measure each security's performance using dated FX in the household reporting currency. Use --html for a private interactive file.", "read"))
	registerOperation(operation[planning.SecurityReportRequest, planning.SecurityReportResult]("brokerage", "security-report", "Filter and sort observed security performance. Use --html to write a private offline report.", "read"))
	registerOperation(operation[planning.PortfolioPerformanceRequest, planning.PortfolioPerformanceResult]("brokerage", "portfolio-performance", "Measure household returns with optional dated benchmark and per-security contribution reports.", "read"))
	registerOperation(operation[planning.InventoryForecastRequest, planning.InventoryForecastResult]("brokerage", "forecast-with-accounts", "Preview selected statements. Set brokerageAllocation.cashAnnualReturn to model settled cash separately. Copy sourceVersion to expectedSourceVersion to accept the reviewed sources.", "read"))
	registerOperation(operation[investmentAccountLookup, planning.InvestmentAccountDetail]("brokerage", "get-investment-account", "Open one household account by stable ID or exact display name.", "read"))
	registerOperation(operation[planning.InvestmentAccountFilter, planning.InvestmentInventory]("brokerage", "list-investment-accounts", "List matching account balances by institution, optionally as of a historical close.", "read"))
	registerOperation(operation[planning.SaveInvestmentAccountRequest, planning.InvestmentAccountDetail]("brokerage", "save-investment-account", "Save a dated account, optional USD holdings and a sourced native-currency valuation.", "write"))
	registerOperation(operation[archiveAccountRequest, planning.InvestmentAccountDetail]("brokerage", "archive-investment-account", "Archive an investment account at its observed revision while retaining historical valuations.", "write"))
	registerOperation(operation[planning.SaveHSAReceiptRequest, planning.HSAReceiptRecord]("brokerage", "save-hsa-receipt", "Create or update a saved HSA qualified medical expense receipt with IRC §223(d)(2) establishment-date validation and optimistic revision locking.", "write"))
	registerOperation(operation[planning.HSAReceiptFilter, []planning.HSAReceiptRecord]("brokerage", "list-hsa-receipts", "List saved household HSA qualified medical expense receipts sorted by ascending ID, hiding archived receipts by default.", "read"))
	registerOperation(operation[archiveAccountRequest, planning.HSAReceiptRecord]("brokerage", "archive-hsa-receipt", "Archive a saved household HSA qualified medical expense receipt at its observed revision.", "write"))
	registerOperation(operation[planning.SaveEquityGrantRequest, planning.EquityGrantRecord]("brokerage", "save-equity-grant", "Create or update a saved RSU, ISO, or ESPP household equity grant with optimistic revision locking.", "write"))
	registerOperation(operation[equityGrantIDRequest, planning.EquityGrantRecord]("brokerage", "get-equity-grant", "Read one saved household equity grant by stable ID, including archived grants.", "read"))
	registerOperation(operation[planning.EquityGrantFilter, []planning.EquityGrantRecord]("brokerage", "list-equity-grants", "List saved household equity grants sorted by ascending ID, hiding archived grants by default.", "read"))
	registerOperation(operation[archiveAccountRequest, planning.EquityGrantRecord]("brokerage", "archive-equity-grant", "Archive a saved household equity grant at its observed revision.", "write"))
	registerOperation(operation[planning.EquityCompProjectionRequest, planning.EquityCompProjectionResult]("brokerage", "project-equity-comp", "Project exact-cent 2026 federal tax and cash-flow impacts for RSU vests, ISO OBBBA AMT or qualifying sales, and ESPP IRC §423 dispositions from an inline or saved equity grant.", "read"))
	registerOperationDispatcher(dispatchBrokerageOp)
	registerOperationSchema("evaluate-tax-loss-harvesting", evaluateTaxLossHarvestingContractSchema)
}

func evaluateTaxLossHarvestingContractSchema(root schema, request bool) {
	fields := root["properties"].(schema)
	filingStatuses := []string{"single", "married_joint", "head_of_household", "married_separate"}
	nonNegUSDAmount := schema{"type": "string", "pattern": `^((0|[1-9][0-9]*)(\.[0-9]{1,2})?|-0(\.0{1,2})?)$`}
	setNonNegUSD := func(props schema, keys ...string) {
		for _, k := range keys {
			props[k].(schema)["properties"].(schema)["amount"] = nonNegUSDAmount
		}
	}

	fields["taxYear"] = schema{"type": "integer", "minimum": 1900, "maximum": 2200}
	fields["filingStatus"] = schema{"type": "string", "enum": filingStatuses}

	if request {
		setNonNegUSD(fields,
			"ordinaryIncome",
			"realizedShortTermGains",
			"realizedShortTermLosses",
			"realizedLongTermGains",
			"realizedLongTermLosses",
			"priorShortTermLossCarryforward",
			"priorLongTermLossCarryforward",
			"otherNetInvestmentIncome",
		)
		fields["asOf"] = schema{
			"type":        "string",
			"format":      "date",
			"pattern":     `^[0-9]{4}-[0-9]{2}-[0-9]{2}$`,
			"description": "Proposed sale date and inclusive household observation cutoff (YYYY-MM-DD). Required for household lot screening and when useTaxYearPosition is true.",
		}
		fields["useTaxYearPosition"] = schema{
			"type":        "boolean",
			"default":     false,
			"description": "Opt in to read-only single-snapshot hydration of omitted/zero YTD realized ST/LT gains or losses and prior-year carryforwards from the persisted TaxYearPosition projection. Requires asOf and a household store.",
		}
		fields["requiredTaxTreatments"] = schema{
			"type":        "array",
			"uniqueItems": true,
			"items":       schema{"type": "string", "enum": []string{"state_tax", "itemized_deductions"}},
		}
		root["if"] = schema{
			"properties": schema{"useTaxYearPosition": schema{"const": true}},
			"required":   []string{"useTaxYearPosition"},
		}
		root["then"] = schema{
			"required": []string{"asOf"},
		}
		return
	}

	fields["status"] = schema{"type": "string", "enum": []string{"complete", "incomplete", "unsupported"}}
	refineTaxYearPositionHydrationInfoSchema(fields["taxYearPositionApplied"].(schema), []string{
		"priorLongTermLossCarryforward",
		"priorShortTermLossCarryforward",
		"realizedLongTermGains",
		"realizedLongTermLosses",
		"realizedShortTermGains",
		"realizedShortTermLosses",
	})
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
		if q.AsOf == "" && !q.UseTaxYearPosition {
			res, err := planning.EvaluateTaxLossHarvesting(ctx, q)
			return res, err, true
		}
		res, err := withHousehold(withReadOnlyHousehold(ctx), path, func(h *planning.Household) (any, error) { return h.EvaluateTaxLossHarvesting(ctx, q) })
		return res, err, true
	case "project-capital-loss-carryforward":
		var q planning.CapitalLossCarryforwardRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := planning.ProjectCapitalLossCarryforward(ctx, q)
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
