package cli_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/KameronKales/planfi-cli/cli"
	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/planning"
)

func init() {
	registerOperationContractSuite("brokerage", runBrokerageOperationContracts)
}

func runBrokerageOperationContracts(h *contractHarness) {
	t := h.t
	type object = contractObject
	usd := h.usd

	// Local prerequisites for native-currency statement, currency-security-report, and forecast-with-accounts.
	h.run("save-exchange-rates", h.examples["save-exchange-rates"])
	h.run("create-scenario", object{"scenario": "base", "plan": h.plan})

	save529Req := object{
		"account": object{
			"id":          "edu-schema-529",
			"name":        "Schema 529",
			"owners":      []string{"Finch"},
			"institution": "Birch State 529",
			"kind":        "529",
			"beneficiary": "Alex",
			"asOf":        "2025-07-01",
			"balance":     object{"status": "known", "value": object{"currency": "USD", "amount": "10000.00"}},
		},
	}
	if err := h.validateRequest("save-investment-account", save529Req); err != nil {
		t.Fatalf("schema rejected valid 529 save-investment-account request with beneficiary: %v", err)
	}
	save529Req["account"].(object)["beneficiary"] = "   "
	if err := h.validateRequest("save-investment-account", save529Req); err == nil {
		t.Fatal("schema accepted whitespace-only beneficiary on save-investment-account")
	}

	inventoryExample := h.decode(h.mustCommand("", "invest", "accounts", "example")).(object)
	former := h.run("save-investment-account", inventoryExample).(object)
	h.run("list-investment-accounts", h.examples["list-investment-accounts"])
	nativeInput, err := os.ReadFile("../examples/native-currency-statement.json")
	if err != nil {
		t.Fatal(err)
	}
	foreign := h.run("save-investment-account", h.decode(nativeInput)).(object)
	if foreign["account"].(object)["balance"].(object)["value"].(object)["amount"] != "110.00" || foreign["nativeStatement"].(object)["amount"] != "100.00" {
		t.Fatalf("foreign statement evidence: %v", foreign)
	}
	inventoryAsOf := h.run("list-investment-accounts", object{"owner": "Robin", "asOf": "2026-01-31"}).(object)
	if inventoryAsOf["knownBalanceTotal"].(object)["amount"] != "110.00" {
		t.Fatal(inventoryAsOf)
	}
	h.run("get-investment-account", object{"account": "Former employer plan"})
	brokerage := object{"id": "synthetic-joint", "name": "Joint", "kind": "brokerage", "owners": []string{"Finch", "River"}, "institution": "Cinder", "asOf": "2026-01-31", "balance": object{"status": "known", "value": usd}}
	h.run("save-investment-account", object{"account": brokerage})
	rebalRes := h.run("rebalance-with-accounts", object{"accountIds": []string{"synthetic-joint"}, "targets": []object{{"assetClass": "bonds", "targetPct": 1}}, "filingStatus": "single", "ordinaryTaxableIncome": usd}).(object)
	if _, hasMandate := rebalRes["mandateApplied"]; hasMandate {
		t.Fatalf("expected mandateApplied omitted on explicit rebalance-with-accounts: %+v", rebalRes)
	}
	// Draft 2020-12 schema accepts omitted targets (mandate-hydrated) and explicit rebalanceBandPct: 0.
	if err := h.validateRequest("rebalance-with-accounts", object{
		"accountIds": []any{"synthetic-joint"}, "filingStatus": "single", "ordinaryTaxableIncome": usd,
	}); err != nil {
		t.Fatalf("rebalance-with-accounts schema rejected omitted targets: %v", err)
	}
	if err := h.validateRequest("rebalance-with-accounts", object{
		"accountIds": []any{"synthetic-joint"}, "filingStatus": "single", "ordinaryTaxableIncome": usd, "rebalanceBandPct": 0.0,
	}); err != nil {
		t.Fatalf("rebalance-with-accounts schema rejected omitted targets with explicit 0.0 band: %v", err)
	}
	if err := h.validateRequest("rebalance-with-accounts", object{
		"accountIds": []any{"synthetic-joint"}, "targets": nil, "filingStatus": "single", "ordinaryTaxableIncome": usd,
	}); err == nil {
		t.Fatal("rebalance-with-accounts schema accepted null targets")
	}
	rebalWithMandate := object{}
	for k, v := range rebalRes {
		rebalWithMandate[k] = v
	}
	rebalWithMandate["mandateApplied"] = object{
		"revision":       "1",
		"effectiveAt":    "2026-01-01",
		"hydratedFields": []any{"rebalanceBandPct", "targets"},
	}
	if err := h.validateResult("rebalance-with-accounts", rebalWithMandate); err != nil {
		t.Fatalf("rebalance-with-accounts result schema rejected valid mandateApplied: %v", err)
	}
	rebalWithMandate["mandateApplied"] = object{
		"revision": "1", "effectiveAt": "2026-01-01", "hydratedFields": []any{"targets"}, "extra": true,
	}
	if err := h.validateResult("rebalance-with-accounts", rebalWithMandate); err == nil {
		t.Fatal("rebalance-with-accounts result schema accepted unknown field in mandateApplied")
	}

	tradeAccount := object{"id": "trade-broker", "name": "Broker", "kind": "brokerage", "owners": []string{"Finch"}, "institution": "Broker", "asOf": "2026-01-31", "balance": object{"status": "known", "value": usd}, "holdings": []object{{"name": "Cash", "assetClass": "cash", "value": usd}}}
	h.run("save-investment-account", object{"account": tradeAccount})
	h.run("post-brokerage-trade", object{"account": "trade-broker", "revision": "1", "trade": object{"id": "first-buy", "date": "2026-02-02", "side": "buy", "symbol": "DEMO", "shares": 1, "price": usd, "commission": object{"currency": "USD", "amount": "0.00"}}})
	payment := object{"id": "cash-payout", "date": "2026-02-03", "symbol": "DEMO", "amount": usd}
	dividend := object{"account": "trade-broker", "revision": "2", "dividend": payment}
	h.run("post-brokerage-dividend", dividend)
	h.run("post-brokerage-split", object{"account": "trade-broker", "revision": "3", "split": object{"id": "split", "date": "2026-02-05", "symbol": "DEMO", "newShares": 1, "oldShares": 2}})
	h.run("post-brokerage-interest", h.examples["post-brokerage-interest"])
	for _, invalidAmount := range []string{"0.00", "-1.00"} {
		q := object{"account": "trade-broker", "revision": "5", "interest": object{"id": "invalid", "date": "2026-02-06", "amount": object{"currency": "USD", "amount": invalidAmount}}}
		if err := h.validateRequest("post-brokerage-interest", q); err == nil {
			t.Fatal("schema accepted nonpositive interest", invalidAmount)
		}
	}
	reinvestment := object{"shares": 0.25, "price": usd}
	payment["reinvestment"] = reinvestment
	if err := h.validateRequest("post-brokerage-dividend", dividend); err != nil {
		t.Fatal(err)
	}
	reinvestment["shares"] = 0.2500001
	if err := h.validateRequest("post-brokerage-dividend", dividend); err == nil {
		t.Fatal("schema accepted sub-millionth shares")
	}
	delete(payment, "reinvestment")
	payment["taxCharacter"] = "return_of_capital"
	if err := h.validateRequest("post-brokerage-dividend", dividend); err == nil {
		t.Fatal("dividend schema accepted return of capital")
	}

	stmtCash := object{"currency": "USD", "amount": "10000.00"}
	stmtAccount := object{"id": "stmt-broker", "name": "Statement Broker", "kind": "brokerage", "owners": []string{"Finch"}, "institution": "Broker", "asOf": "2026-01-01", "balance": object{"status": "known", "value": stmtCash}, "holdings": []object{{"name": "Cash", "assetClass": "cash", "value": stmtCash}}}
	h.run("save-investment-account", object{"account": stmtAccount})
	// OFX 2.20 XML preview example with securityAliases and INVPOSLIST validates Draft 2020-12 request/result schemas.
	ofxPrevRes := h.run("preview-brokerage-statement", h.examples["preview-brokerage-statement"]).(object)
	if ofxPrevRes["ready"] != true {
		t.Fatalf("expected OFX preview ready=true, got %+v", ofxPrevRes)
	}
	if _, hasPreset := ofxPrevRes["csvPreset"]; hasPreset {
		t.Fatalf("expected csvPreset omitted for OFX statement, got %+v", ofxPrevRes)
	}
	if recon, ok := ofxPrevRes["positionReconciliation"].([]any); !ok || len(recon) != 2 {
		t.Fatalf("expected 2 positionReconciliation entries for OFX preview, got %+v", ofxPrevRes["positionReconciliation"])
	}
	// OFX 1.02 SGML preview also validates Draft 2020-12 schemas.
	ofx102PrevRes := h.run("preview-brokerage-statement", object{
		"account":   "stmt-broker",
		"revision":  "1",
		"statement": "OFXHEADER:100\nDATA:OFXSGML\nVERSION:102\n\n<OFX><INVSTMTMSGSRSV1><INVSTMTTRNRS><INVSTMTRS><CURDEF>USD<INVACCTFROM><BROKERID>b<ACCTID>a</INVACCTFROM><INVTRANLIST><INCOME><INVTRAN><FITID>ofx-sgml-div<DTTRADE>20260201</INVTRAN><SECID><UNIQUEID>922908769<UNIQUEIDTYPE>CUSIP</SECID><INCOMETYPE>DIV<TOTAL>42.15</INCOME></INVTRANLIST><INVPOSLIST><POSSTOCK><INVPOS><SECID><UNIQUEID>922908769<UNIQUEIDTYPE>CUSIP</SECID><POSTYPE>LONG<UNITS>5<MKTVAL>1250.00<DTPRICEASOF>20260228</INVPOS></POSSTOCK></INVPOSLIST></INVSTMTRS></INVSTMTTRNRS></INVSTMTMSGSRSV1><SECLISTMSGSRSV1><SECLIST><STOCKINFO><SECINFO><SECID><UNIQUEID>922908769<UNIQUEIDTYPE>CUSIP</SECID><TICKER>VTI</SECINFO></STOCKINFO></SECLIST></SECLISTMSGSRSV1></OFX>\n",
	}).(object)
	if ofx102PrevRes["ready"] != true {
		t.Fatalf("expected OFX 1.02 SGML preview ready=true, got %+v", ofx102PrevRes)
	}
	// Preset auto-detection previews (Fidelity, Vanguard multi-section, Schwab) validate Draft 2020-12 schemas.
	presetPrevRes := h.run("preview-brokerage-statement", object{
		"account":   "stmt-broker",
		"revision":  "1",
		"csvPreset": "auto",
		"statement": "Brokerage Account History\n\nRun Date,Action,Symbol,Description,Type,Quantity,Price ($),Commission ($),Fees ($),Accrued Interest ($),Amount ($)\n02/28/2026,INTEREST EARNED,,CORE CASH SWEEP,Cash,,,,,$0.00,$10.07\n02/01/2026,DIVIDEND RECEIVED VANGUARD TOTAL STOCK MKT ETF (VTI) (Cash),VTI,VANGUARD TOTAL STOCK MKT ETF,Cash,,,,,,$42.15\n01/10/2026,YOU BOUGHT VANGUARD TOTAL STOCK MKT ETF (VTI) (Cash),VTI,VANGUARD TOTAL STOCK MKT ETF,Cash,5.5,$240.10,$1.00,$0.07,,\"-$1,321.62\"\n\n\"Date downloaded 03/15/2026\"\n",
	}).(object)
	if presetPrevRes["csvPreset"] != "fidelity" || presetPrevRes["ready"] != false {
		t.Fatalf("expected fidelity auto preview result, got %+v", presetPrevRes)
	}
	// Vanguard multi-section and Schwab auto-detection previews validate Draft 2020-12 schemas.
	vanPrevRes := h.run("preview-brokerage-statement", object{
		"account":   "stmt-broker",
		"revision":  "1",
		"csvPreset": "auto",
		"statement": "Account Number,Investment Name,Symbol,Shares,Share Price,Total Value\n12345678,VANGUARD TOTAL STOCK MARKET ETF,VTI,10,$250.00,\"$2,500.00\"\n\nAccount Number,Trade Date,Transaction Type,Symbol,Shares,Share Price,Transaction Description,Commission Fees,Investment Name,Net Amount\n12345678,2026-01-15,Sweep in,VMFXX,100,$1.00,Sweep,$0.00,VANGUARD FEDERAL MONEY MARKET FUND,-$100.00\n",
	}).(object)
	if vanPrevRes["csvPreset"] != "vanguard" || vanPrevRes["ready"] != false {
		t.Fatalf("expected vanguard auto preview result, got %+v", vanPrevRes)
	}
	schPrevRes := h.run("preview-brokerage-statement", object{
		"account":   "stmt-broker",
		"revision":  "1",
		"csvPreset": "auto",
		"statement": "\"Transactions for account ...123\"\n\"Date\",\"Action\",\"Symbol\",\"Description\",\"Quantity\",\"Price\",\"Fees & Comm\",\"Amount\"\n\"01/10/2026\",\"Buy\",\"VTI\",\"VTI\",\"5.5\",\"$240.10\",\"$1.07\",\"($1,321.62)\"\n\"Transactions Total\",\"\",\"\",\"\",\"\",\"\",\"\",\"-$1,321.62\"\n",
	}).(object)
	if schPrevRes["csvPreset"] != "schwab" || schPrevRes["ready"] != false {
		t.Fatalf("expected schwab auto preview result, got %+v", schPrevRes)
	}
	stmtImportExample := h.decode(h.examples["import-brokerage-statement"].(json.RawMessage)).(object)
	// Default spec_id without lotSelections emits needs-lot-selection and ready=false.
	stmtPreviewNoSel := object{
		"account":    "stmt-broker",
		"revision":   "1",
		"csvMapping": stmtImportExample["csvMapping"],
		"statement":  stmtImportExample["statement"],
	}
	noSelRes := h.run("preview-brokerage-statement", stmtPreviewNoSel).(object)
	if noSelRes["ready"] != false {
		t.Fatalf("expected ready=false when spec_id lotSelections omitted, got %+v", noSelRes)
	}
	if _, hasPreset := noSelRes["csvPreset"]; hasPreset {
		t.Fatalf("expected csvPreset omitted for manual csvMapping, got %+v", noSelRes)
	}
	impRes := h.run("import-brokerage-statement", h.examples["import-brokerage-statement"]).(object)
	if impRes["ready"] != true || impRes["appliedCount"] != float64(6) || impRes["duplicateCount"] != float64(0) {
		t.Fatalf("unexpected brokerage statement import result: %+v", impRes)
	}
	// Re-importing produces 0 applied and 6 duplicates.
	reimp := object{
		"account":         "stmt-broker",
		"revision":        impRes["revision"],
		"csvMapping":      stmtImportExample["csvMapping"],
		"lotReliefPolicy": "spec_id",
		"lotSelections":   stmtImportExample["lotSelections"],
		"statement":       stmtImportExample["statement"],
	}
	reimpRes := h.run("import-brokerage-statement", reimp).(object)
	if reimpRes["ready"] != true || reimpRes["appliedCount"] != float64(0) || reimpRes["duplicateCount"] != float64(6) {
		t.Fatalf("unexpected brokerage statement re-import result: %+v", reimpRes)
	}
	if err := h.validateRequest("preview-brokerage-statement", object{
		"account": "stmt-broker", "revision": "1", "csvPreset": "robinhood", "statement": "Date,Action\n",
	}); err == nil {
		t.Fatal("preview-brokerage-statement schema accepted unsupported csvPreset")
	}
	if err := h.validateRequest("preview-brokerage-statement", object{
		"account": "stmt-broker", "revision": "1", "lotReliefPolicy": "average_cost", "statement": "Date,Action\n",
	}); err == nil {
		t.Fatal("preview-brokerage-statement schema accepted unsupported lotReliefPolicy")
	}
	if err := h.validateRequest("preview-brokerage-statement", object{
		"account": "stmt-broker", "revision": "1", "securityAliases": object{"921908109": ""}, "statement": "<OFX/>",
	}); err == nil {
		t.Fatal("preview-brokerage-statement schema accepted empty securityAliases value")
	}
	if err := h.validateRequest("preview-brokerage-statement", object{
		"account": "stmt-broker", "revision": 0, "statement": "Date,Action\n",
	}); err == nil {
		t.Fatal("preview-brokerage-statement schema accepted revision 0")
	}

	h.run("investment-valuations", object{"account": "synthetic-joint"})
	h.run("list-investment-valuations", object{"account": "synthetic-joint"})
	h.run("save-investment-flow", object{"id": "actual-in", "date": "2026-02-01", "toAccount": "synthetic-joint", "amount": usd})
	h.run("portfolio-performance", object{"accountIds": []string{"synthetic-joint"}, "from": "2026-01-31", "through": "2026-02-28"})
	h.run("currency-security-report", object{"accountIds": []string{"synthetic-joint"}, "from": "2026-01-31", "through": "2026-02-28", "completeRecords": true, "currency": "GBP"})
	h.run("security-report", object{"accountIds": []string{"synthetic-joint"}, "from": "2026-01-31", "through": "2026-02-28", "completeRecords": true})
	attribution := object{"accountIds": []any{"synthetic-joint"}, "from": "2026-01-31", "through": "2026-02-28", "securityAttribution": "complete-records"}
	h.run("portfolio-performance", attribution)
	attribution["securityAttribution"] = "estimate"
	if err := h.validateRequest("portfolio-performance", attribution); err == nil {
		t.Fatal("schema accepted an unsupported security attribution mode")
	}
	h.run("portfolio-performance", object{
		"accountIds": []string{"synthetic-joint"}, "from": "2026-01-31", "through": "2026-02-28",
		"benchmark": object{"name": "Index", "source": "Household data", "currency": "USD", "basis": "total_return", "observations": []any{object{"date": "2026-01-31", "level": 100.0}, object{"date": "2026-02-28", "level": 103.32}}},
	})

	selected := object{"scenario": "base", "accountIds": []string{"synthetic-joint"}, "expectedRevisions": object{"synthetic-joint": "1"}, "months": 2}
	h.run("forecast-with-accounts", selected)

	receiver := object{"id": "receiving", "kind": "brokerage", "name": "New custodian", "institution": "Example", "owners": []string{"Finch"}, "asOf": "2026-02-06", "balance": object{"status": "known", "value": object{"currency": "USD", "amount": "0.00"}}}
	h.run("save-investment-account", object{"account": receiver})
	h.run("transfer-brokerage-lot", object{"id": "deliver", "date": "2026-02-06", "fromAccount": "trade-broker", "toAccount": "receiving", "fromRevision": "5", "toRevision": "1", "lotId": "first-buy", "shares": 0.25, "price": usd})

	h.run("save-quotes", object{"items": []object{{"symbol": "DEMO", "price": object{"currency": "USD", "amount": "40.00"}, "asOf": "2026-02-06T21:00:00Z", "source": "synthetic"}}})
	h.run("screen-tax-loss-harvesting", object{"asOf": "2026-02-06"})
	h.run("screen-tax-loss-harvesting", object{
		"asOf": "2026-02-06",
		"externalPurchases": []object{
			{
				"accountId":   "ext-ira",
				"accountKind": "roth-ira",
				"owners":      []string{"Finch"},
				"symbol":      "DEMOEQ",
				"date":        "2026-02-01",
				"eventId":     "ext-buy-1",
			},
		},
		"equivalentSymbolGroups": [][]string{{"DEMO", "DEMOEQ"}},
	})
	for _, bad := range []object{
		{},
		{"asOf": "2026-12-01", "extra": true},
		{"asOf": "2026-12-01", "externalPurchases": []object{{"accountId": "ext-ira", "accountKind": "unknown-kind", "owners": []string{"Alex"}, "symbol": "VTI", "date": "2026-11-20"}}},
		{"asOf": "2026-12-01", "externalPurchases": []object{{"accountId": "ext-ira", "accountKind": "roth-ira", "owners": []string{"Alex"}, "symbol": "VTI", "date": "2026-11-20", "eventId": ""}}},
		{"asOf": "2026-12-01", "equivalentSymbolGroups": [][]string{{"VTI"}}},
	} {
		if err := h.validateRequest("screen-tax-loss-harvesting", bad); err == nil {
			t.Fatalf("screen-tax-loss-harvesting schema accepted malformed request %+v", bad)
		}
	}
	tackedLotReq := object{
		"account": object{
			"id": "tacked-broker", "name": "Tacked Broker", "kind": "brokerage",
			"owners": []string{"Finch"}, "institution": "Broker", "asOf": "2026-12-01",
			"balance": object{"status": "known", "value": object{"currency": "USD", "amount": "950.00"}},
			"holdings": []object{
				{"name": "Cash", "assetClass": "cash", "value": object{"currency": "USD", "amount": "100.00"}},
				{
					"name": "DEMO", "symbol": "DEMO", "assetClass": "us_equity",
					"value":     object{"currency": "USD", "amount": "850.00"},
					"costBasis": object{"currency": "USD", "amount": "1000.00"},
					"lot": object{
						"id":                      "repl-1",
						"acquired":                "2026-11-15",
						"holdingPeriodStart":      "2025-06-01",
						"washSaleBasisAdjustment": object{"currency": "USD", "amount": "200.00"},
						"shares":                  10,
					},
				},
			},
		},
	}
	h.run("save-investment-account", tackedLotReq)
	h.run("post-brokerage-trade", object{
		"account": "tacked-broker", "revision": "1",
		"trade": object{
			"id": "sell-repl", "date": "2026-12-01", "side": "sell", "symbol": "DEMO",
			"lotId": "repl-1", "shares": 10, "price": object{"currency": "USD", "amount": "85.00"},
			"commission": object{"currency": "USD", "amount": "0.00"},
		},
	})
	badAdj := object{
		"account": object{
			"id": "bad-adj", "name": "Bad Adj", "kind": "brokerage",
			"owners": []string{"Finch"}, "institution": "Broker", "asOf": "2026-12-01",
			"balance": object{"status": "known", "value": object{"currency": "USD", "amount": "850.00"}},
			"holdings": []object{{
				"name": "DEMO", "symbol": "DEMO", "assetClass": "us_equity",
				"value":     object{"currency": "USD", "amount": "850.00"},
				"costBasis": object{"currency": "USD", "amount": "1000.00"},
				"lot": object{
					"id":                      "repl-bad",
					"acquired":                "2026-11-15",
					"holdingPeriodStart":      "2025-06-01",
					"washSaleBasisAdjustment": object{"currency": "USD", "amount": "-1.00"},
					"shares":                  10,
				},
			}},
		},
	}
	if err := h.validateRequest("save-investment-account", badAdj); err == nil {
		t.Fatal("schema accepted negative washSaleBasisAdjustment")
	}
	h.run("evaluate-tax-loss-harvesting", h.examples["evaluate-tax-loss-harvesting"])
	h.run("evaluate-tax-loss-harvesting", object{
		"taxYear":                 2026,
		"filingStatus":            "married_joint",
		"ordinaryIncome":          object{"currency": "USD", "amount": "200000.00"},
		"realizedShortTermLosses": object{"currency": "USD", "amount": "2000.00"},
		"realizedLongTermGains":   object{"currency": "USD", "amount": "16000.00"},
		"lots": []object{
			{
				"id":          "lot-lt",
				"symbol":      "VXUS",
				"term":        "long",
				"costBasis":   object{"currency": "USD", "amount": "15000.00"},
				"marketValue": object{"currency": "USD", "amount": "10000.00"},
			},
		},
	})
	for _, badTLH := range []object{
		{"taxYear": 2026, "filingStatus": "married_joint", "ordinaryIncome": object{"currency": "USD", "amount": "200000.00"}, "useTaxYearPosition": true},
		{"taxYear": 2026, "filingStatus": "married_joint", "ordinaryIncome": object{"currency": "USD", "amount": "200000.00"}, "realizedShortTermLosses": object{"currency": "USD", "amount": "-1.00"}},
		{"taxYear": 2026, "filingStatus": "married_joint", "ordinaryIncome": object{"currency": "USD", "amount": "200000.00"}, "realizedLongTermLosses": object{"currency": "USD", "amount": "-1.00"}},
	} {
		if err := h.validateRequest("evaluate-tax-loss-harvesting", badTLH); err == nil {
			t.Fatalf("evaluate-tax-loss-harvesting schema accepted invalid request %+v", badTLH)
		}
	}
	cfComplete := h.run("project-capital-loss-carryforward", h.examples["project-capital-loss-carryforward"]).(object)
	cfMFS := h.run("project-capital-loss-carryforward", object{
		"startTaxYear":         2026,
		"years":                6,
		"filingStatus":         "married_separate",
		"openingShortTermLoss": object{"currency": "USD", "amount": "4000.00"},
		"openingLongTermLoss":  object{"currency": "USD", "amount": "5000.00"},
	}).(object)
	cfUnsupported := h.run("project-capital-loss-carryforward", object{
		"startTaxYear":          2026,
		"years":                 3,
		"filingStatus":          "single",
		"requiredTaxTreatments": []string{"state_tax"},
	}).(object)
	if cfComplete["status"] != "complete" || cfMFS["status"] != "complete" || cfUnsupported["status"] != "unsupported" {
		t.Fatalf("unexpected project-capital-loss-carryforward statuses: %v / %v / %v", cfComplete["status"], cfMFS["status"], cfUnsupported["status"])
	}
	cfComplete["issues"] = []any{object{"code": "state_tax", "pointer": "/requiredTaxTreatments/0", "message": "excluded"}}
	if err := h.validateResult("project-capital-loss-carryforward", cfComplete); err == nil {
		t.Fatal("schema accepted complete project-capital-loss-carryforward result with issues")
	}
	cfUnsupported["issues"] = []any{}
	if err := h.validateResult("project-capital-loss-carryforward", cfUnsupported); err == nil {
		t.Fatal("schema accepted unsupported project-capital-loss-carryforward result without issues")
	}
	for _, badCF := range []object{
		{"startTaxYear": 2026, "years": 0, "filingStatus": "single"},
		{"startTaxYear": 2026, "years": 41, "filingStatus": "single"},
		{"startTaxYear": 2026, "years": 3, "filingStatus": "trust"},
		{"startTaxYear": 2026, "years": 3, "filingStatus": "single", "openingShortTermLoss": object{"currency": "USD", "amount": "-1.00"}},
		{"startTaxYear": 2026, "years": 3, "filingStatus": "single", "extra": true},
	} {
		if err := h.validateRequest("project-capital-loss-carryforward", badCF); err == nil {
			t.Fatalf("schema accepted invalid project-capital-loss-carryforward request: %+v", badCF)
		}
	}

	h.run("archive-investment-account", object{"id": "finch-former", "revision": former["revision"]})
	archived := h.run("get-investment-account", object{"account": "finch-former"}).(object)
	if archived["account"].(object)["archived"] != true {
		t.Fatal("archived account missing its marker", archived)
	}
	inventory := h.run("list-investment-accounts", object{"includeArchived": true}).(object)
	foundArchived := false
	for _, entry := range inventory["accounts"].([]any) {
		account := entry.(object)["account"].(object)
		if account["id"] == "finch-former" && account["archived"] == true {
			foundArchived = true
			break
		}
	}
	if !foundArchived {
		t.Fatal("archived account missing from inventory", inventory)
	}

	rsuGrant := h.run("save-equity-grant", h.examples["save-equity-grant"]).(object)
	h.run("save-equity-grant", object{
		"grant": object{
			"id":             "iso-acme-2024",
			"kind":           "iso",
			"symbol":         "ACME",
			"owner":          "Alex",
			"grantDate":      "2024-03-01",
			"totalShares":    4000,
			"strikePrice":    object{"currency": "USD", "amount": "10.00"},
			"expirationDate": "2034-03-01",
		},
	})
	h.run("save-equity-grant", object{
		"grant": object{
			"id":            "espp-acme-2024h1",
			"kind":          "espp",
			"symbol":        "ACME",
			"owner":         "Alex",
			"grantDate":     "2024-05-01",
			"totalShares":   117.647059,
			"purchaseDate":  "2024-11-01",
			"offeringFmv":   object{"currency": "USD", "amount": "100.00"},
			"purchaseFmv":   object{"currency": "USD", "amount": "120.00"},
			"purchasePrice": object{"currency": "USD", "amount": "85.00"},
			"discountBps":   1500,
			"lookback":      true,
		},
	})
	h.run("get-equity-grant", object{"id": "rsu-acme-2025"})
	h.run("list-equity-grants", object{"kind": "rsu"})
	h.run("project-equity-comp", h.examples["project-equity-comp"])
	h.run("project-equity-comp", object{
		"grantId": "rsu-acme-2025",
		"taxContext": object{
			"taxYear":                       2026,
			"filingStatus":                  "single",
			"baselineOrdinaryTaxableIncome": object{"currency": "USD", "amount": "180000.00"},
			"priorSupplementalWages":        object{"currency": "USD", "amount": "0.00"},
		},
		"event": object{
			"kind":       "rsu_vest",
			"trancheIds": []string{"t1"},
			"vestFmv":    object{"currency": "USD", "amount": "210.03"},
		},
	})
	h.run("project-equity-comp", object{
		"grantId": "iso-acme-2024",
		"taxContext": object{
			"taxYear":                       2026,
			"filingStatus":                  "single",
			"baselineOrdinaryTaxableIncome": object{"currency": "USD", "amount": "250000.00"},
		},
		"event": object{
			"kind":         "iso_exercise_hold",
			"shares":       4000,
			"exerciseDate": "2026-04-01",
			"exerciseFmv":  object{"currency": "USD", "amount": "85.00"},
		},
	})
	h.run("project-equity-comp", object{
		"grantId": "iso-acme-2024",
		"taxContext": object{
			"taxYear":                       2026,
			"filingStatus":                  "single",
			"baselineOrdinaryTaxableIncome": object{"currency": "USD", "amount": "150000.00"},
			"baselineMagi":                  object{"currency": "USD", "amount": "166100.00"},
		},
		"event": object{
			"kind":         "iso_qualifying_sale",
			"shares":       1000,
			"exerciseDate": "2025-03-01",
			"saleDate":     "2026-03-02",
			"saleFmv":      object{"currency": "USD", "amount": "100.00"},
		},
	})
	h.run("project-equity-comp", object{
		"grantId": "espp-acme-2024h1",
		"taxContext": object{
			"taxYear":                       2026,
			"filingStatus":                  "single",
			"baselineOrdinaryTaxableIncome": object{"currency": "USD", "amount": "180000.00"},
			"baselineMagi":                  object{"currency": "USD", "amount": "196100.00"},
		},
		"event": object{
			"kind":     "espp_sale",
			"saleDate": "2026-05-02",
			"saleFmv":  object{"currency": "USD", "amount": "140.00"},
		},
	})
	// Fail-closed unsupported and insufficient_input responses validate against result schema.
	h.run("project-equity-comp", object{
		"grantId": "rsu-acme-2025",
		"taxContext": object{
			"taxYear":                       2026,
			"filingStatus":                  "single",
			"baselineOrdinaryTaxableIncome": object{"currency": "USD", "amount": "180000.00"},
		},
		"event": object{
			"kind":       "rsu_vest",
			"trancheIds": []string{"t1"},
			"vestFmv":    object{"currency": "USD", "amount": "210.03"},
		},
		"requiredTaxTreatments": []string{"state_tax"},
	})
	h.run("project-equity-comp", object{
		"grantId": "espp-acme-2024h1",
		"taxContext": object{
			"taxYear":                       2026,
			"filingStatus":                  "single",
			"baselineOrdinaryTaxableIncome": object{"currency": "USD", "amount": "180000.00"},
		},
		"event": object{
			"kind":     "espp_sale",
			"saleDate": "2026-05-02",
			"saleFmv":  object{"currency": "USD", "amount": "140.00"},
		},
	})
	if err := h.validateRequest("project-equity-comp", object{
		"grantId": "rsu-acme-2025",
		"grant":   rsuGrant["grant"],
		"taxContext": object{
			"taxYear":                       2026,
			"filingStatus":                  "single",
			"baselineOrdinaryTaxableIncome": object{"currency": "USD", "amount": "180000.00"},
		},
		"event": object{
			"kind":       "rsu_vest",
			"trancheIds": []string{"t1"},
			"vestFmv":    object{"currency": "USD", "amount": "210.03"},
		},
	}); err == nil {
		t.Fatal("schema accepted both grantId and grant on project-equity-comp request")
	}
	if err := h.validateRequest("project-equity-comp", object{
		"taxContext": object{
			"taxYear":                       2026,
			"filingStatus":                  "single",
			"baselineOrdinaryTaxableIncome": object{"currency": "USD", "amount": "180000.00"},
		},
		"event": object{
			"kind":       "rsu_vest",
			"trancheIds": []string{"t1"},
			"vestFmv":    object{"currency": "USD", "amount": "210.03"},
		},
	}); err == nil {
		t.Fatal("schema accepted project-equity-comp request without grantId or grant")
	}
	if err := h.validateRequest("project-equity-comp", object{
		"grantId": "rsu-acme-2025",
		"taxContext": object{
			"taxYear":                       2026,
			"filingStatus":                  "single",
			"baselineOrdinaryTaxableIncome": object{"currency": "USD", "amount": "180000.00"},
		},
		"event": object{
			"kind":       "rsu_vest",
			"trancheIds": []string{"t1"},
			"shares":     250,
			"vestFmv":    object{"currency": "USD", "amount": "210.03"},
		},
	}); err == nil {
		t.Fatal("schema accepted both trancheIds and shares on rsu_vest event")
	}
	archivedGrant := h.run("archive-equity-grant", object{"id": "rsu-acme-2025", "revision": rsuGrant["revision"]}).(object)
	if archivedGrant["grant"].(object)["archived"] != true {
		t.Fatal("archived equity grant missing archived marker", archivedGrant)
	}
	activeGrants := h.run("list-equity-grants", object{}).([]any)
	for _, entry := range activeGrants {
		if entry.(object)["grant"].(object)["id"] == "rsu-acme-2025" {
			t.Fatal("archived equity grant should be hidden by default", activeGrants)
		}
	}
	allGrants := h.run("list-equity-grants", object{"includeArchived": true}).([]any)
	foundArchivedGrant := false
	for _, entry := range allGrants {
		grant := entry.(object)["grant"].(object)
		if grant["id"] == "rsu-acme-2025" && grant["archived"] == true {
			foundArchivedGrant = true
			break
		}
	}
	if !foundArchivedGrant {
		t.Fatal("archived equity grant missing from list-equity-grants with includeArchived", allGrants)
	}
	if err := h.validateRequest("save-equity-grant", object{
		"grant": object{
			"id":          "bad-rsu",
			"kind":        "rsu",
			"symbol":      "ACME",
			"owner":       "Alex",
			"grantDate":   "2025-02-15",
			"totalShares": 100,
			"strikePrice": object{"currency": "USD", "amount": "10.00"},
			"vestingSchedule": []object{
				{"id": "t1", "vestDate": "2026-02-15", "shares": 100},
			},
		},
	}); err == nil {
		t.Fatal("schema accepted strikePrice on RSU grant")
	}
	if err := h.validateRequest("save-equity-grant", object{
		"grant": object{
			"id":          "bad-archived",
			"kind":        "rsu",
			"symbol":      "ACME",
			"owner":       "Alex",
			"grantDate":   "2025-02-15",
			"totalShares": 100,
			"archived":    true,
			"vestingSchedule": []object{
				{"id": "t1", "vestDate": "2026-02-15", "shares": 100},
			},
		},
	}); err == nil {
		t.Fatal("schema accepted archived:true on save-equity-grant request")
	}
	if err := h.validateRequest("save-equity-grant", object{
		"grant": object{
			"id":            "bad-espp",
			"kind":          "espp",
			"symbol":        "ACME",
			"owner":         "Alex",
			"grantDate":     "2024-05-01",
			"totalShares":   100,
			"purchaseDate":  "2024-11-01",
			"offeringFmv":   object{"currency": "USD", "amount": "100.00"},
			"purchaseFmv":   object{"currency": "USD", "amount": "120.00"},
			"purchasePrice": object{"currency": "USD", "amount": "85.00"},
			"discountBps":   1501,
			"lookback":      true,
		},
	}); err == nil {
		t.Fatal("schema accepted discountBps > 1500 on ESPP grant")
	}

	// HSA QME receipt shoebox CRUD contracts (save-hsa-receipt, list-hsa-receipts, archive-hsa-receipt).
	h.run("save-investment-account", object{
		"account": object{
			"id":          "main-hsa",
			"name":        "Main HSA",
			"owners":      []any{"Alex"},
			"institution": "Fidelity",
			"kind":        "hsa",
			"openedOn":    "2020-01-01",
			"asOf":        "2026-01-01",
			"balance":     object{"status": "known", "value": object{"currency": "USD", "amount": "10000.00"}},
		},
	})
	savedHSAReceipt := h.run("save-hsa-receipt", h.examples["save-hsa-receipt"]).(object)
	if savedHSAReceipt["unreimbursedAmount"].(object)["amount"] != "1000.00" {
		t.Fatalf("unexpected saved HSA receipt unreimbursedAmount: %+v", savedHSAReceipt)
	}
	listedHSAReceipts := h.run("list-hsa-receipts", h.examples["list-hsa-receipts"]).([]any)
	if len(listedHSAReceipts) != 1 {
		t.Fatalf("expected 1 active unreimbursed HSA receipt, got %+v", listedHSAReceipts)
	}
	archivedHSAReceipt := h.run("archive-hsa-receipt", object{"id": "dental-2026-01", "revision": savedHSAReceipt["revision"]}).(object)
	if archivedHSAReceipt["receipt"].(object)["archived"] != true {
		t.Fatalf("expected archived HSA receipt, got %+v", archivedHSAReceipt)
	}
	activeHSAReceipts := h.run("list-hsa-receipts", object{"hsaAccountId": "main-hsa"}).([]any)
	if len(activeHSAReceipts) != 0 {
		t.Fatalf("expected archived HSA receipt hidden by default, got %+v", activeHSAReceipts)
	}
	allHSAReceipts := h.run("list-hsa-receipts", object{"hsaAccountId": "main-hsa", "includeArchived": true}).([]any)
	if len(allHSAReceipts) != 1 || allHSAReceipts[0].(object)["receipt"].(object)["archived"] != true {
		t.Fatalf("expected archived HSA receipt with includeArchived, got %+v", allHSAReceipts)
	}
	if err := h.validateRequest("save-hsa-receipt", object{
		"receipt": object{
			"id":           "bad-arch-rx",
			"hsaAccountId": "main-hsa",
			"serviceDate":  "2026-01-15",
			"provider":     "Clinic",
			"amount":       object{"currency": "USD", "amount": "100.00"},
			"archived":     true,
		},
	}); err == nil {
		t.Fatal("schema accepted archived: true on save-hsa-receipt")
	}
	if err := h.validateRequest("save-hsa-receipt", object{
		"receipt": object{
			"id":           "bad-zero-rx",
			"hsaAccountId": "main-hsa",
			"serviceDate":  "2026-01-15",
			"provider":     "Clinic",
			"amount":       object{"currency": "USD", "amount": "0.00"},
		},
	}); err == nil {
		t.Fatal("schema accepted zero amount on save-hsa-receipt")
	}
}

func TestRebalanceWithAccountsMandateHydrationCLI(t *testing.T) {
	requireSQLite(t)
	db := filepath.Join(t.TempDir(), "rebalance-mandate.sqlite")
	cfg := cli.Config{}
	reqSchema, resSchema := resolveOpSchemas(t, cfg, "rebalance-with-accounts")

	// $100,000 IRA: 63% US equity ($63k), 37% bonds ($37k) -> +/-3% drift vs 60/40.
	mustCommand(t, cfg, db, `{
		"account": {
			"id": "ira-main",
			"name": "Main IRA",
			"kind": "traditional-ira",
			"owners": ["Alex"],
			"institution": "Example",
			"asOf": "2026-01-31",
			"balance": {"status": "known", "value": {"currency": "USD", "amount": "100000.00"}},
			"holdings": [
				{"name": "US Equity", "symbol": "VTI", "assetClass": "us_equity", "value": {"currency": "USD", "amount": "63000.00"}},
				{"name": "Total Bond", "symbol": "BND", "assetClass": "bonds", "value": {"currency": "USD", "amount": "37000.00"}}
			]
		}
	}`, "ops", "save-investment-account")

	// Mode 1: No mandate -> omitting targets returns invalid_input at /targets.
	omittedReq := `{"accountIds":["ira-main"],"filingStatus":"single","ordinaryTaxableIncome":{"currency":"USD","amount":"100000.00"}}`
	var omittedReqObj any
	if err := json.Unmarshal([]byte(omittedReq), &omittedReqObj); err != nil {
		t.Fatal(err)
	}
	if err := reqSchema.Validate(omittedReqObj); err != nil {
		t.Fatalf("rebalance-with-accounts schema rejected omitted targets: %v", err)
	}
	r, err := command(t, cfg, db, omittedReq, "ops", "rebalance-with-accounts")
	if err == nil || r.Error == nil || r.Error.Code != "invalid_input" || r.Error.Pointer != "/targets" {
		t.Fatalf("expected invalid_input at /targets without mandate, got err=%v reply=%+v", err, r)
	}

	// Mode 2: Save active mandate with heterogeneous bandBps (us_equity: 500 bps, bonds: 200 bps).
	h, err := planning.Open(t.Context(), db)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.SaveHouseholdMandate(t.Context(), planning.SaveHouseholdMandateRequest{
		EffectiveAt: "2026-01-01",
		Payload: planning.HouseholdMandate{
			CashReserveFloor:    planning.USDFromCents(2500000),
			CashReserveTarget:   planning.USDFromCents(3000000),
			MonthlyInvestTarget: planning.USDFromCents(200000),
			AllocationTargets: []planning.MandateAllocationTarget{
				{AssetClass: "us_equity", TargetBps: 6000, BandBps: 500},
				{AssetClass: "bonds", TargetBps: 4000, BandBps: 200},
			},
			MaxSingleStockBps:           1500,
			MinUmbrellaCoverageRatioBps: 10000,
			TaxPriorityOrder:            []string{planning.TaxPriorityEmergencyCash},
			AlertMaterialityUSD:         planning.USDFromCents(50000),
			FamilyPriorities:            []string{"Low-cost index core"},
		},
	}); err != nil {
		t.Fatal(err)
	}
	if err := h.Close(); err != nil {
		t.Fatal(err)
	}

	// Hydrates 60/40 targets + strictest 200 bps (2%) band -> 3% drift exceeds 2% -> $3,000 sell/buy + assumption note.
	hydratedRaw := mustCommand(t, cfg, db, omittedReq, "ops", "rebalance-with-accounts")
	var hydratedVal any
	if err := json.Unmarshal(hydratedRaw, &hydratedVal); err != nil {
		t.Fatal(err)
	}
	if err := resSchema.Validate(hydratedVal); err != nil {
		t.Fatalf("hydrated rebalance-with-accounts failed Draft 2020-12 result schema: %v", err)
	}
	var hydrated planning.InventoryRebalanceResult
	if err := json.Unmarshal(hydratedRaw, &hydrated); err != nil {
		t.Fatal(err)
	}
	if hydrated.MandateApplied == nil || hydrated.MandateApplied.Revision != "1" || hydrated.MandateApplied.EffectiveAt != "2026-01-01" || !slices.Equal(hydrated.MandateApplied.HydratedFields, []string{"rebalanceBandPct", "targets"}) {
		t.Fatalf("unexpected hydrated mandateApplied: %+v", hydrated.MandateApplied)
	}
	if hydrated.Proposal == nil || len(hydrated.Proposal.Trades) != 2 || hydrated.Proposal.Trades[0].Amount.Cents() != 300000 {
		t.Fatalf("expected $3,000 sell/buy trades from strictest 200 bps band, got %+v", hydrated.Proposal)
	}
	var foundHeteroNote bool
	for _, note := range hydrated.Proposal.Assumptions {
		if strings.Contains(note, "200 bps") && strings.Contains(note, "500 bps") {
			foundHeteroNote = true
		}
	}
	if !foundHeteroNote {
		t.Fatalf("expected heterogeneous band assumption note, got %+v", hydrated.Proposal.Assumptions)
	}

	// Mode 3a: Partial override (omitted targets + explicit 0.05 band) -> 0 trades, only targets hydrated, no hetero note.
	partialReq := `{"accountIds":["ira-main"],"filingStatus":"single","ordinaryTaxableIncome":{"currency":"USD","amount":"100000.00"},"rebalanceBandPct":0.05}`
	partialRaw := mustCommand(t, cfg, db, partialReq, "ops", "rebalance-with-accounts")
	var partialVal any
	if err := json.Unmarshal(partialRaw, &partialVal); err != nil {
		t.Fatal(err)
	}
	if err := resSchema.Validate(partialVal); err != nil {
		t.Fatalf("partial override rebalance-with-accounts failed result schema: %v", err)
	}
	var partial planning.InventoryRebalanceResult
	if err := json.Unmarshal(partialRaw, &partial); err != nil {
		t.Fatal(err)
	}
	if partial.Proposal == nil || len(partial.Proposal.Trades) != 0 {
		t.Fatalf("expected 0 trades under explicit 5%% band, got %+v", partial.Proposal)
	}
	if partial.MandateApplied == nil || !slices.Equal(partial.MandateApplied.HydratedFields, []string{"targets"}) {
		t.Fatalf("expected only targets hydrated, got %+v", partial.MandateApplied)
	}

	// Mode 3b: Full explicit override (explicit targets + explicit 0.0 band) -> $3,000 trades, mandateApplied omitted.
	explicitReq := `{"accountIds":["ira-main"],"targets":[{"assetClass":"bonds","targetPct":0.4},{"assetClass":"us_equity","targetPct":0.6}],"filingStatus":"single","ordinaryTaxableIncome":{"currency":"USD","amount":"100000.00"},"rebalanceBandPct":0}`
	var explicitReqObj any
	if err := json.Unmarshal([]byte(explicitReq), &explicitReqObj); err != nil {
		t.Fatal(err)
	}
	if err := reqSchema.Validate(explicitReqObj); err != nil {
		t.Fatalf("explicit rebalance-with-accounts failed request schema: %v", err)
	}
	explicitRaw := mustCommand(t, cfg, db, explicitReq, "ops", "rebalance-with-accounts")
	var explicitVal map[string]any
	if err := json.Unmarshal(explicitRaw, &explicitVal); err != nil {
		t.Fatal(err)
	}
	if err := resSchema.Validate(explicitVal); err != nil {
		t.Fatalf("explicit rebalance-with-accounts failed result schema: %v", err)
	}
	if _, hasMandate := explicitVal["mandateApplied"]; hasMandate {
		t.Fatalf("expected mandateApplied omitted on full explicit override, got %s", explicitRaw)
	}
}

func TestEvaluateTaxLossHarvestingTaxYearHydrationCLIAndSchema(t *testing.T) {
	cfg := cli.Config{}
	reqSchema, resSchema := resolveOpSchemas(t, cfg, "evaluate-tax-loss-harvesting")

	memStore := memory.New()
	h, err := planning.WithStore(memStore)
	if err != nil {
		t.Fatal(err)
	}
	usd := func(raw string) planning.USD {
		v, err := planning.ParseUSD(raw)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	usdPtr := func(raw string) *planning.USD {
		v := usd(raw)
		return &v
	}

	// Seed Worked Case 3 household (adjacent net ST loss control: brokerage +$8,000 ST,
	// inherited +$12,000 LT, K-1 -$10,000 ST / +$5,000 LT, carryforwards ST $3,500 / LT $1,000).
	lotVXUS := &planning.BrokerageLot{ID: "lot-vxus-loss", Acquired: "2024-05-01", Shares: 100}
	lotVXUS.SetQuantity(planning.WholeShares(100))
	acct, err := h.SaveInvestmentAccount(t.Context(), planning.SaveInvestmentAccountRequest{
		Account: planning.InvestmentAccount{
			ID: "acct-brok", Name: "Joint Brokerage", Owners: []string{"Alice"}, Institution: "Vanguard", Kind: "brokerage", AsOf: "2026-01-15",
			Balance: planning.KnownBalance(usd("30000.00")),
			Holdings: []planning.InvestmentHolding{
				{Name: "Cash", AssetClass: "cash", Value: usd("15000.00")},
				{Name: "VXUS", Symbol: "VXUS", AssetClass: "us_equity", Value: usd("15000.00"), CostBasis: usdPtr("15000.00"), Lot: lotVXUS},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	buyST := planning.BrokerageTrade{ID: "lot-st-vti", Date: "2026-02-01", Side: "buy", Symbol: "VTI", Price: usd("100.00")}
	buyST.SetQuantity(planning.WholeShares(100))
	acct, err = h.PostBrokerageTrade(t.Context(), planning.PostBrokerageTradeRequest{Account: acct.Account.ID, Revision: acct.Revision, Trade: buyST})
	if err != nil {
		t.Fatal(err)
	}
	sellST := planning.BrokerageTrade{ID: "sell-st-vti", Date: "2026-08-01", Side: "sell", Symbol: "VTI", LotID: "lot-st-vti", Price: usd("180.00")}
	sellST.SetQuantity(planning.WholeShares(100))
	acct, err = h.PostBrokerageTrade(t.Context(), planning.PostBrokerageTradeRequest{Account: acct.Account.ID, Revision: acct.Revision, Trade: sellST})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.SaveInvestmentAccount(t.Context(), planning.SaveInvestmentAccountRequest{
		Revision: acct.Revision,
		Account: planning.InvestmentAccount{
			ID: "acct-brok", Name: "Joint Brokerage", Owners: []string{"Alice"}, Institution: "Vanguard", Kind: "brokerage", AsOf: "2026-11-15",
			Balance: planning.KnownBalance(usd("33000.00")),
			Holdings: []planning.InvestmentHolding{
				{Name: "Cash", AssetClass: "cash", Value: usd("23000.00")},
				{Name: "VXUS", Symbol: "VXUS", AssetClass: "us_equity", Value: usd("10000.00"), CostBasis: usdPtr("15000.00"), Lot: lotVXUS},
			},
		},
	}); err != nil {
		t.Fatal(err)
	}

	lotInh := &planning.BrokerageLot{ID: "lot-inh-voo", Acquired: "2026-09-01", AcquisitionType: planning.BrokerageInherited, Shares: 100}
	lotInh.SetQuantity(planning.WholeShares(100))
	inhAcct, err := h.SaveInvestmentAccount(t.Context(), planning.SaveInvestmentAccountRequest{
		Account: planning.InvestmentAccount{
			ID: "acct-inh", Name: "Inherited Brokerage", Owners: []string{"Alice"}, Institution: "Fidelity", Kind: "brokerage", AsOf: "2026-09-01",
			Balance: planning.KnownBalance(usd("20000.00")),
			Holdings: []planning.InvestmentHolding{
				{Name: "Cash", AssetClass: "cash", Value: usd("0.00")},
				{Name: "VOO", Symbol: "VOO", AssetClass: "us_equity", Value: usd("20000.00"), CostBasis: usdPtr("20000.00"), Lot: lotInh},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	sellInh := planning.BrokerageTrade{ID: "sell-inh-voo", Date: "2026-10-15", Side: "sell", Symbol: "VOO", LotID: "lot-inh-voo", Price: usd("320.00")}
	sellInh.SetQuantity(planning.WholeShares(100))
	inhAcct, err = h.PostBrokerageTrade(t.Context(), planning.PostBrokerageTradeRequest{Account: inhAcct.Account.ID, Revision: inhAcct.Revision, Trade: sellInh})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.SaveInvestmentAccount(t.Context(), planning.SaveInvestmentAccountRequest{
		Revision: inhAcct.Revision,
		Account: planning.InvestmentAccount{
			ID: "acct-inh", Name: "Inherited Brokerage", Owners: []string{"Alice"}, Institution: "Fidelity", Kind: "brokerage", AsOf: "2026-11-15",
			Balance:  planning.KnownBalance(usd("32000.00")),
			Holdings: []planning.InvestmentHolding{{Name: "Cash", AssetClass: "cash", Value: usd("32000.00")}},
		},
	}); err != nil {
		t.Fatal(err)
	}

	vxusPrice, err := planning.ParseUnitPrice("100.00")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.SaveQuotes(t.Context(), []planning.QuoteObservation{
		{Symbol: "VXUS", Price: vxusPrice, AsOf: time.Date(2026, 11, 15, 21, 0, 0, 0, time.UTC), Source: "synthetic"},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.SaveOtherAsset(t.Context(), planning.SaveOtherAssetRequest{
		EffectiveAt: "2026-01-01",
		Payload:     planning.OtherAsset{ID: "oak-fund-lp", Kind: planning.OtherAssetPrivateBusiness, Name: "Oak Fund LP"},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.SavePrivateBusinessK1(t.Context(), planning.SavePrivateBusinessK1Request{
		EffectiveAt: "2026-11-10",
		Payload: planning.PrivateBusinessK1{
			ID: "k1-oak-2026", AssetID: "oak-fund-lp", TaxYear: 2026,
			EntityForm: planning.PrivateBusinessK1EntityFormPartnership1065, Status: planning.PrivateBusinessK1StatusFinal, ActivityType: planning.PrivateBusinessK1ActivityNonPassive,
			Items: planning.PrivateBusinessK1Items{
				NetShortTermCapitalGain: usd("-10000.00"),
				NetLongTermCapitalGain:  usd("5000.00"),
			},
		},
	}); err != nil {
		t.Fatal(err)
	}
	savedPos, err := h.SaveTaxYearPosition(t.Context(), planning.SaveTaxYearPositionRequest{
		EffectiveAt: "2026-11-15",
		Payload: planning.TaxYearPosition{
			TaxYear: 2026, FilingStatus: planning.TaxYearFilingStatusMarriedJoint,
			PriorYearSafeHarbor:            &planning.PriorYearSafeHarborAnchor{ReturnFiled: true, AGI: usd("200000.00"), TotalTax: usd("32000.00")},
			EstimatedCurrentYearFederalTax: usdPtr("36000.00"),
			Carryforwards: &planning.TaxYearCarryforwards{
				ShortTermCapitalLoss: usdPtr("3500.00"),
				LongTermCapitalLoss:  usdPtr("1000.00"),
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	const testScheme = "tlhtyp990"
	t.Cleanup(func() { _ = memStore.Close() })
	_ = planning.RegisterStore(testScheme, func(context.Context, string) (household.Store, error) {
		return noopCloseStore{Store: memStore}, nil
	})
	dsn := testScheme + "://household"

	reqJSON := `{"taxYear":2026,"filingStatus":"married_joint","ordinaryIncome":{"currency":"USD","amount":"260000.00"},"asOf":"2026-11-15","useTaxYearPosition":true}`
	var reqAny any
	if err := json.Unmarshal([]byte(reqJSON), &reqAny); err != nil {
		t.Fatal(err)
	}
	if err := reqSchema.Validate(reqAny); err != nil {
		t.Fatalf("evaluate-tax-loss-harvesting request schema rejected useTaxYearPosition=true: %v", err)
	}

	raw := mustCommand(t, cfg, dsn, reqJSON, "ops", "evaluate-tax-loss-harvesting")
	var resAny any
	if err := json.Unmarshal(raw, &resAny); err != nil {
		t.Fatal(err)
	}
	if err := resSchema.Validate(resAny); err != nil {
		t.Fatalf("evaluate-tax-loss-harvesting result schema rejected hydrated response: %v", err)
	}

	var res planning.EvaluateTaxLossHarvestingResult
	if err := json.Unmarshal(raw, &res); err != nil {
		t.Fatal(err)
	}
	if res.Status != "complete" || res.Baseline == nil ||
		res.Baseline.TaxableShortTermGain != usd("0.00") ||
		res.Baseline.TaxableLongTermGain != usd("10500.00") {
		t.Fatalf("unexpected CLI Worked Case 3 adjacent result: %+v", res)
	}
	if res.TaxYearPositionApplied == nil ||
		res.TaxYearPositionApplied.Revision != savedPos.Revision ||
		!slices.Equal(res.TaxYearPositionApplied.HydratedFields, []string{
			"priorLongTermLossCarryforward",
			"priorShortTermLossCarryforward",
			"realizedLongTermGains",
			"realizedShortTermLosses",
		}) {
		t.Fatalf("unexpected CLI TLH taxYearPositionApplied: %+v", res.TaxYearPositionApplied)
	}

	// Explicit override via CLI beats hydrated realizedLongTermGains.
	overrideJSON := `{"taxYear":2026,"filingStatus":"married_joint","ordinaryIncome":{"currency":"USD","amount":"260000.00"},"realizedLongTermGains":{"currency":"USD","amount":"25000.00"},"asOf":"2026-11-15","useTaxYearPosition":true}`
	overrideRaw := mustCommand(t, cfg, dsn, overrideJSON, "ops", "evaluate-tax-loss-harvesting")
	var overrideRes planning.EvaluateTaxLossHarvestingResult
	if err := json.Unmarshal(overrideRaw, &overrideRes); err != nil {
		t.Fatal(err)
	}
	if overrideRes.Baseline == nil || overrideRes.Baseline.TaxableLongTermGain != usd("18500.00") {
		t.Fatalf("CLI override Baseline.TaxableLongTermGain = %+v, want $18,500.00 ($25,000 - $1,000 LT CF - $5,500 net ST loss)", overrideRes.Baseline)
	}
	if overrideRes.TaxYearPositionApplied == nil || slices.Contains(overrideRes.TaxYearPositionApplied.HydratedFields, "realizedLongTermGains") {
		t.Fatalf("expected realizedLongTermGains excluded from hydratedFields on override, got %+v", overrideRes.TaxYearPositionApplied)
	}

	// useTaxYearPosition=true without --db or PLANFI_DB fails cleanly.
	t.Setenv("PLANFI_DB", "")
	if reply, err := command(t, cfg, "", reqJSON, "ops", "evaluate-tax-loss-harvesting"); err == nil || reply.Error == nil {
		t.Fatalf("expected error for evaluate-tax-loss-harvesting useTaxYearPosition=true without DB, got err=%v reply=%+v", err, reply)
	}

	// TypeScript and Python SDK codegen include the new additive TLH fields.
	var tsOut strings.Builder
	if err := cfg.Run(t.Context(), []string{"ops", "typescript", "evaluate-tax-loss-harvesting"}, strings.NewReader(""), &tsOut); err != nil {
		t.Fatalf("ops typescript evaluate-tax-loss-harvesting: %v", err)
	}
	for _, want := range []string{"realizedShortTermLosses", "realizedLongTermLosses", "useTaxYearPosition", "taxYearPositionApplied", "hydratedFields"} {
		if !strings.Contains(tsOut.String(), want) {
			t.Errorf("evaluate-tax-loss-harvesting TypeScript SDK missing %q", want)
		}
	}
	var pyOut strings.Builder
	if err := cfg.Run(t.Context(), []string{"ops", "python", "evaluate-tax-loss-harvesting"}, strings.NewReader(""), &pyOut); err != nil {
		t.Fatalf("ops python evaluate-tax-loss-harvesting: %v", err)
	}
	for _, want := range []string{"realizedShortTermLosses", "realizedLongTermLosses", "useTaxYearPosition", "taxYearPositionApplied", "hydratedFields"} {
		if !strings.Contains(pyOut.String(), want) {
			t.Errorf("evaluate-tax-loss-harvesting Python SDK missing %q", want)
		}
	}
}
