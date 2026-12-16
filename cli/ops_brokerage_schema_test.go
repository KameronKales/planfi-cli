package cli_test

import (
	"encoding/json"
	"os"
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
	h.run("rebalance-with-accounts", object{"accountIds": []string{"synthetic-joint"}, "targets": []object{{"assetClass": "bonds", "targetPct": 1}}, "filingStatus": "single", "ordinaryTaxableIncome": usd})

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
	for _, bad := range []object{{}, {"asOf": "2026-12-01", "extra": true}} {
		if err := h.validateRequest("screen-tax-loss-harvesting", bad); err == nil {
			t.Fatalf("screen-tax-loss-harvesting schema accepted malformed request %+v", bad)
		}
	}
	h.run("evaluate-tax-loss-harvesting", h.examples["evaluate-tax-loss-harvesting"])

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
