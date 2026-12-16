package cli_test

func init() {
	registerOperationContractSuite("quotes", runQuotesOperationContracts)
}

func runQuotesOperationContracts(h *contractHarness) {
	type object = contractObject

	h.run("save-quotes", h.examples["save-quotes"])
	h.run("list-quotes", h.examples["list-quotes"])
	h.run("save-quotes", object{"items": []object{{"symbol": "DEMO", "price": object{"currency": "USD", "amount": "40.00"}, "asOf": "2026-02-06T21:00:00Z", "source": "synthetic"}}})
}
