package cli_test

import "os"

func init() {
	registerOperationContractSuite("bank", runBankOperationContracts)
}

func runBankOperationContracts(h *contractHarness) {
	t := h.t
	type object = contractObject

	h.run("bank-register-changes", h.examples["bank-register-changes"])
	bankFile, err := os.ReadFile("../examples/bank-statement.json")
	if err != nil {
		t.Fatal(err)
	}
	h.run("save-merchant-rule", h.examples["save-merchant-rule"])
	h.run("merchant-rules", object{})
	h.run("list-merchant-rules", object{})

	csvFile, err := os.ReadFile("../examples/bank-csv-first.json")
	if err != nil {
		t.Fatal(err)
	}
	csv := h.decode(csvFile).(object)
	csv["destination"] = "csv-checking"
	cardFile, err := os.ReadFile("../examples/card-register-csv.json")
	if err != nil {
		t.Fatal(err)
	}
	h.run("preview-bank-statement", h.decode(cardFile).(object)["card"])
	h.run("preview-bank-statement", csv)
	h.run("import-bank-statement", csv)

	noID := object{
		"bankId": "demo-no-id", "accountId": "savings", "destination": "reviewed-savings",
		"csvMapping": object{"dateColumn": "Date", "payeeColumn": "Payee", "amountColumn": "Amount", "dateFormat": "YYYY-MM-DD", "currency": "USD", "referencePolicy": "review_missing"},
		"statement":  "Date,Payee,Amount\n2026-04-01,Parking,-2.35\n",
	}
	preview := h.run("preview-bank-statement", noID).(object)
	review := preview["rows"].([]any)[0].(object)["referenceReview"].(object)
	noID["csvReferences"] = object{review["rowToken"].(string): object{"fitId": "PARKING", "action": "new", "candidateVersion": review["candidateVersion"]}}
	h.run("import-bank-statement", noID)

	presetFile, err := os.ReadFile("../examples/bank-csv-presets.json")
	if err != nil {
		t.Fatal(err)
	}
	presetExamples := h.decode(presetFile).(object)
	amexPreset := presetExamples["amex"].(object)
	amexPreset["transfers"].(object)["320260200000000003"].(object)["counterparty"] = "preset-checking"
	amexPrev := h.run("preview-bank-statement", amexPreset).(object)
	if amexPrev["csvPreset"] != "amex-card" || amexPrev["ready"] != true {
		t.Fatalf("unexpected amex preset preview: %+v", amexPrev)
	}
	h.run("import-bank-statement", amexPreset)

	chasePreset := presetExamples["chaseChecking"].(object)
	chasePreset["destination"] = "preset-checking"
	chasePrev := h.run("preview-bank-statement", chasePreset).(object)
	if chasePrev["csvPreset"] != "chase-checking" || chasePrev["ready"] != false {
		t.Fatalf("unexpected chase preset preview: %+v", chasePrev)
	}
	chaseRev := chasePrev["rows"].([]any)[0].(object)["referenceReview"].(object)
	chasePreset["csvReferences"] = object{chaseRev["rowToken"].(string): object{"fitId": "chk-pay-jan", "action": "new", "candidateVersion": chaseRev["candidateVersion"]}}
	chasePreset["transfers"] = object{"chk-pay-jan": object{"id": "pay-jan", "counterparty": "amex", "cardPayment": true}}
	chaseImp := h.run("import-bank-statement", chasePreset).(object)
	if chaseImp["csvPreset"] != "chase-checking" || chaseImp["ready"] != true {
		t.Fatalf("unexpected chase preset import: %+v", chaseImp)
	}
	if err := h.validateRequest("preview-bank-statement", object{
		"bankId": "b", "accountId": "a", "destination": "d", "csvPreset": "unknown-bank", "statement": "",
	}); err == nil {
		t.Fatal("schema accepted invalid csvPreset enum value")
	}
	if err := h.validateRequest("preview-bank-statement", object{
		"bankId": "b", "accountId": "a", "destination": "d", "statement": "",
		"csvMapping": object{"currency": "USD", "dateFormat": "YYYY-MM-DD", "dateColumn": "Date", "payeeColumn": "Payee", "amountColumn": "Amount", "amountFormat": "euro"},
	}); err == nil {
		t.Fatal("schema accepted invalid csvMapping.amountFormat enum value")
	}

	bank := h.decode(bankFile)
	h.run("preview-bank-statement", bank)
	h.run("import-bank-statement", bank)
	spending := h.run("category-spending", object{"month": "2024-01"}).(object)
	bankRows := spending["postings"].([]any)
	posted := bankRows[1].(object)
	h.run("attribute-bank-posting", object{"destination": posted["destination"], "fitId": posted["fitId"], "revision": posted["revision"], "allocations": []object{{"category": "groceries", "amount": object{"currency": "USD", "amount": "75.50"}}}})

	h.run("bank-transfers", object{})
	h.run("list-bank-transfers", object{})
	reconcile := object{"destination": "checking", "date": "2024-01-31", "opening": object{"date": "2024-01-01", "amount": object{"currency": "USD", "amount": "1000.00"}}}
	balance := h.run("preview-bank-reconciliation", reconcile).(object)["calculated"].(object)["value"]
	h.run("export-bank-journal", object{"destination": "checking", "opening": reconcile["opening"], "through": "2024-01-31", "bankClose": balance})
	h.run("finish-bank-reconciliation", reconcile)
	h.run("bank-reconciliations", h.examples["bank-reconciliations"])
	h.run("list-bank-reconciliations", h.examples["list-bank-reconciliations"])
	h.run("bank-correction-history", h.examples["bank-correction-history"])

	tempRule := h.run("save-merchant-rule", object{"id": "temp-rule", "payeeContains": "Temp", "category": "misc"}).(object)
	h.run("delete-merchant-rule", object{"id": "temp-rule", "revision": tempRule["revision"]})

	manual := h.run("save-manual-posting", object{"id": "manual-1", "destination": "checking", "date": "2026-01-08", "payee": "Corner Market", "amount": object{"currency": "USD", "amount": "-42.15"}, "category": "groceries"}).(object)
	h.run("void-manual-posting", object{"id": "manual-1", "destination": "checking", "revision": manual["revision"]})

	retroRule := h.run("save-merchant-rule", object{"id": "retro-corner", "payeeContains": "Corner Market", "category": "groceries"}).(object)
	_ = retroRule
	retroManual := h.run("save-manual-posting", object{"id": "manual-retro-1", "destination": "checking", "date": "2026-01-09", "payee": "Corner Market #2", "amount": object{"currency": "USD", "amount": "-18.45"}}).(object)
	_ = retroManual
	retroPreview := h.run("preview-merchant-rules", object{"destination": "checking", "fromDate": "2026-01-01", "throughDate": "2026-01-31", "scope": "uncategorized"}).(object)
	h.run("apply-merchant-rules", object{
		"destination":      "checking",
		"fromDate":         "2026-01-01",
		"throughDate":      "2026-01-31",
		"scope":            "uncategorized",
		"ruleSetRevision":  retroPreview["ruleSetRevision"],
		"snapshotRevision": retroPreview["snapshotRevision"],
	})

	h.run("save-manual-posting", object{"id": "pair-chk-1", "destination": "checking", "date": "2026-02-10", "payee": "Transfer to Savings", "amount": object{"currency": "USD", "amount": "-245.67"}})
	h.run("save-manual-posting", object{"id": "pair-sav-1", "destination": "savings", "date": "2026-02-11", "payee": "Transfer from Checking", "amount": object{"currency": "USD", "amount": "245.67"}})
	pairPreview := h.run("preview-bank-transfer-matches", object{"maxDayDelta": 5, "destinations": []any{"checking"}, "startDate": "2026-02-01", "endDate": "2026-02-28"}).(object)
	pairCand := pairPreview["candidates"].([]any)[0].(object)
	pairDebit := pairCand["debit"].(object)
	pairCredit := pairCand["credit"].(object)
	h.run("pair-bank-transfers", object{
		"pairs": []object{{
			"transferId":  pairCand["suggestedTransferId"],
			"cardPayment": false,
			"debit":       object{"destination": pairDebit["destination"], "fitId": pairDebit["fitId"], "revision": pairDebit["revision"]},
			"credit":      object{"destination": pairCredit["destination"], "fitId": pairCredit["fitId"], "revision": pairCredit["revision"]},
		}},
	})

	for _, tc := range []struct {
		name string
		body any
	}{
		{"preview-merchant-rules", object{"scope": "invalid"}},
		{"preview-merchant-rules", object{"fromDate": "2026-13-01"}},
		{"preview-merchant-rules", object{"ruleIds": []any{""}}},
		{"preview-merchant-rules", object{"extra": true}},
		{"apply-merchant-rules", object{"scope": "invalid"}},
		{"apply-merchant-rules", object{"throughDate": "not-a-date"}},
		{"apply-merchant-rules", object{"extra": true}},
		{"preview-bank-transfer-matches", object{"maxDayDelta": -1}},
		{"preview-bank-transfer-matches", object{"maxDayDelta": 31}},
		{"preview-bank-transfer-matches", object{"startDate": "2026-13-01"}},
		{"preview-bank-transfer-matches", object{"destinations": []any{""}}},
		{"preview-bank-transfer-matches", object{"extra": true}},
		{"pair-bank-transfers", object{"pairs": []any{}}},
		{"pair-bank-transfers", object{"extra": true}},
	} {
		if err := h.validateRequest(tc.name, tc.body); err == nil {
			t.Fatalf("%s schema accepted malformed request %+v", tc.name, tc.body)
		}
	}
}
