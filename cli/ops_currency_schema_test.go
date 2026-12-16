package cli_test

func init() {
	registerOperationContractSuite("currency", runCurrencyOperationContracts)
}

func runCurrencyOperationContracts(h *contractHarness) {
	t := h.t
	type object = contractObject

	h.run("set-reporting-currency", h.examples["set-reporting-currency"])
	guardedCurrency := h.run("set-reporting-currency", object{"currency": "GBP", "expectedCurrency": "GBP"}).(object)
	if guardedCurrency["currency"] != "GBP" || guardedCurrency["expectedCurrency"] != nil {
		t.Fatalf("unexpected guarded set-reporting-currency result: %+v", guardedCurrency)
	}
	h.run("save-exchange-rates", h.examples["save-exchange-rates"])
	h.run("save-currency-budget-records", h.examples["save-currency-budget-records"])
	h.run("save-currency-budget-records", object{
		"accounts": []any{
			object{"id": "euro-split", "date": "2026-01-01", "opening": object{"currency": "EUR", "amount": "200.00"}},
		},
		"postings": []any{
			object{
				"id":      "eur-split-expense",
				"date":    "2026-01-10",
				"account": "euro-split",
				"kind":    "expense",
				"amount":  object{"currency": "EUR", "amount": "140.00"},
				"allocations": []any{
					object{"category": "groceries", "amount": object{"currency": "EUR", "amount": "90.00"}},
					object{"category": "household", "amount": object{"currency": "EUR", "amount": "50.00"}},
				},
			},
		},
	})
	for _, invalidPosting := range []object{
		{
			"id":       "both",
			"date":     "2026-01-10",
			"account":  "euro-split",
			"kind":     "expense",
			"amount":   object{"currency": "EUR", "amount": "140.00"},
			"category": "groceries",
			"allocations": []any{
				object{"category": "groceries", "amount": object{"currency": "EUR", "amount": "90.00"}},
				object{"category": "household", "amount": object{"currency": "EUR", "amount": "50.00"}},
			},
		},
		{
			"id":          "empty-allocations",
			"date":        "2026-01-10",
			"account":     "euro-split",
			"kind":        "expense",
			"amount":      object{"currency": "EUR", "amount": "140.00"},
			"allocations": []any{},
		},
		{
			"id":      "neither",
			"date":    "2026-01-10",
			"account": "euro-split",
			"kind":    "expense",
			"amount":  object{"currency": "EUR", "amount": "140.00"},
		},
		{
			"id":      "income-allocations",
			"date":    "2026-01-10",
			"account": "euro-split",
			"kind":    "income",
			"amount":  object{"currency": "EUR", "amount": "140.00"},
			"allocations": []any{
				object{"category": "groceries", "amount": object{"currency": "EUR", "amount": "140.00"}},
			},
		},
	} {
		if err := h.validateRequest("save-currency-budget-records", object{"postings": []any{invalidPosting}}); err == nil {
			t.Fatalf("accepted invalid currency posting schema: %+v", invalidPosting)
		}
	}
	fxReport := h.run("household-currency-report", h.examples["household-currency-report"]).(object)
	for _, invalid := range []object{
		{"status": "known"},
		{"status": "unknown"},
		{"status": "estimate"},
		{"status": "unknown", "reason": "missing-rate", "value": object{"currency": "GBP", "amount": "1.00"}},
	} {
		fxReport["netWorth"] = invalid
		if err := h.validateResult("household-currency-report", fxReport); err == nil {
			t.Fatalf("accepted impossible currency result: %+v", invalid)
		}
	}
}
