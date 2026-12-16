package cli_test

import "os"

func init() {
	registerOperationContractSuite("envelopes", runEnvelopesOperationContracts)
}

func runEnvelopesOperationContracts(h *contractHarness) {
	t := h.t
	type object = contractObject
	usd := h.usd

	bankFile, err := os.ReadFile("../examples/bank-statement.json")
	if err != nil {
		t.Fatal(err)
	}
	h.run("import-bank-statement", h.decode(bankFile))
	h.run("category-spending", object{"month": "2024-01"})

	h.run("set-opening-cash", object{"date": "2024-02-01", "amount": usd})
	h.run("move-category-funds", object{"id": "reserve-car", "date": "2024-02-01", "to": "repairs", "amount": object{"currency": "USD", "amount": "1.00"}})
	h.run("quote-envelope-priorities", object{"date": "2024-02-01", "targets": []object{{"category": "repairs", "target": usd, "dueDate": "2024-05-01"}}})
	h.run("quote-envelope-target", h.examples["quote-envelope-target"])
	h.run("save-category-spending-target", h.examples["save-category-spending-target"])
	h.run("category-spending-plan", object{"month": "2024-02", "category": "repairs"})
	h.run("category-envelopes", object{"date": "2024-02-01"})

	fundingPreview := h.run("preview-envelope-funding", object{"date": "2024-02-01", "priorities": []string{"repairs"}}).(object)
	h.run("apply-envelope-funding", object{"date": "2024-02-01", "priorities": []string{"repairs"}, "expectedRevisions": fundingPreview["targetRevisions"]})

	tempTarget := h.run("save-category-spending-target", object{"month": "2026-08", "category": "misc", "target": usd}).(object)
	h.run("delete-category-spending-target", object{"month": "2026-08", "category": "misc", "revision": tempTarget["revision"]})
}
