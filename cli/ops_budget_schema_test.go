package cli_test

import "os"

func init() {
	registerOperationContractSuite("budget", runBudgetOperationContracts)
}

func runBudgetOperationContracts(h *contractHarness) {
	t := h.t
	type object = contractObject
	usd := h.usd
	empty := object{}

	h.run("budget-records", empty)
	h.run("list-budget-records", empty)
	emptyMonth := h.run("budget-month", object{"month": "2024-02"}).(object)
	for _, v := range []any{nil, object{"status": "unknown", "value": nil}, object{"status": "unknown", "value": object{"currency": "USD", "amount": "0.00"}}, object{"status": "known"}} {
		emptyMonth["opening"] = v
		if err := h.validateResult("budget-month", emptyMonth); err == nil {
			t.Fatalf("schema accepted invalid opening: %+v", v)
		}
	}

	accountInput := h.decode(h.mustCommand("", "budget", "example", "account-cash"))
	accountResult := h.run("project-account-cash", accountInput).(object)
	reserve := accountResult["accounts"].(object)["checking"].(object)["reserve"].(object)
	if reserve["daysBelow"] != 2.0 || reserve["lowestCash"].(object)["amount"] != "-500.07" {
		t.Fatal(reserve)
	}
	for _, frequency := range []string{"weekly", "quarterly", "annual"} {
		h.run("project-cash-calendar", object{"month": "2024-02", "reserveFloor": usd, "entries": []any{object{"id": "bill", "name": "Bill", "amount": usd, "kind": "expense", "frequency": frequency, "startDate": "2024-02-29", "nextWeekday": true}}})
	}
	h.run("project-cash-calendar", object{"month": "2024-02", "reserveFloor": usd, "entries": []any{}})

	// Observed spending baseline & retirement spending comparison setup.
	bankFile, err := os.ReadFile("../examples/bank-statement.json")
	if err != nil {
		t.Fatal(err)
	}
	h.run("import-bank-statement", h.decode(bankFile))
	spending := h.run("category-spending", object{"month": "2024-01"}).(object)
	posted := spending["postings"].([]any)[1].(object)
	h.run("attribute-bank-posting", object{"destination": posted["destination"], "fitId": posted["fitId"], "revision": posted["revision"], "allocations": []object{{"category": "groceries", "amount": object{"currency": "USD", "amount": "75.50"}}}})
	observedSpending := object{"firstMonth": "2024-01", "lastMonth": "2024-01", "destinations": []string{"checking"}, "categories": []string{"groceries"}}
	h.run("retirement-spending-baseline", observedSpending)
	choicesFixture, err := os.ReadFile("../examples/retirement-spending-baseline.json")
	if err != nil {
		t.Fatal(err)
	}
	h.run("create-scenario", object{"scenario": "choices", "plan": h.decode(choicesFixture).(object)["plan"]})
	h.run("compare-retirement-spending", object{"scenario": "choices", "months": 1, "cashFloor": usd, "annualSpending": []object{usd}, "observedBaseline": observedSpending})

	h.run("budget-calendar", object{"month": "2024-02", "reserveFloor": usd})
	h.run("set-opening-cash", object{"date": "2024-02-01", "amount": usd})
	pay := h.run("save-entry", h.examples["save-entry"])
	h.run("budget-records", empty)
	h.run("budget-month", object{"month": "2024-02"})

	bvBill := h.run("save-entry", object{"entry": object{"id": "bv-net", "name": "Fiber Net", "kind": "expense", "frequency": "monthly", "startDate": "2024-02-05", "amount": object{"currency": "USD", "amount": "50.00"}}}).(object)
	bvMiss := h.run("save-entry", object{"entry": object{"id": "bv-gym", "name": "Local Gym", "kind": "expense", "frequency": "once", "startDate": "2024-02-10", "amount": object{"currency": "USD", "amount": "25.00"}}}).(object)
	bvPost := h.run("save-manual-posting", object{"id": "bv-net-pay", "destination": "checking", "date": "2024-02-05", "payee": "Fiber Net Autopay", "amount": object{"currency": "USD", "amount": "-55.00"}}).(object)
	bvPost2 := h.run("save-manual-posting", object{"id": "bv-net-pay-mar", "destination": "checking", "date": "2024-03-05", "payee": "Fiber Net Autopay", "amount": object{"currency": "USD", "amount": "-60.00"}}).(object)
	bvSub1 := h.run("save-manual-posting", object{"id": "bv-sub-feb", "destination": "checking", "date": "2024-02-12", "payee": "StreamFlix #1001", "amount": object{"currency": "USD", "amount": "-14.99"}}).(object)
	bvSub2 := h.run("save-manual-posting", object{"id": "bv-sub-mar", "destination": "checking", "date": "2024-03-12", "payee": "StreamFlix #2002", "amount": object{"currency": "USD", "amount": "-14.99"}}).(object)
	bvReport := h.run("bill-variance", object{"month": "2024-02", "asOf": "2024-02-15", "dateWindowDays": 5}).(object)
	if len(bvReport["items"].([]any)) < 2 {
		t.Fatalf("expected non-empty bill-variance items, got %v", bvReport)
	}
	bvMulti := h.run("bill-variance", object{"month": "2024-02", "throughMonth": "2024-03", "dateWindowDays": 5}).(object)
	if len(bvMulti["unmatchedRecurring"].([]any)) != 1 || len(bvMulti["priceDrift"].([]any)) != 1 {
		t.Fatalf("expected non-empty unmatchedRecurring and priceDrift, got %v", bvMulti)
	}
	h.run("detect-recurring-charges", h.examples["detect-recurring-charges"])
	h.run("detect-recurring-charges", object{"asOf": "", "destination": ""})
	sfBill := h.run("save-entry", object{"entry": object{"id": "sf-auto-ins", "name": "Auto Insurance", "kind": "expense", "category": "insurance", "frequency": "annual", "startDate": "2024-07-01", "amount": object{"currency": "USD", "amount": "1200.00"}}}).(object)
	sfRes := h.run("sinking-fund-targets", object{"date": "2024-02-01", "horizonMonths": 12}).(object)
	if sfRes["completeness"] != "complete" || len(sfRes["items"].([]any)) != 1 {
		t.Fatalf("unexpected sinking-fund-targets contract: %+v", sfRes)
	}
	h.run("sinking-fund-targets", h.examples["sinking-fund-targets"])
	h.run("delete-entry", object{"id": "sf-auto-ins", "revision": sfBill["revision"]})
	h.run("void-manual-posting", object{"id": "bv-net-pay", "destination": "checking", "revision": bvPost["revision"]})
	h.run("void-manual-posting", object{"id": "bv-net-pay-mar", "destination": "checking", "revision": bvPost2["revision"]})
	h.run("void-manual-posting", object{"id": "bv-sub-feb", "destination": "checking", "revision": bvSub1["revision"]})
	h.run("void-manual-posting", object{"id": "bv-sub-mar", "destination": "checking", "revision": bvSub2["revision"]})
	h.run("delete-entry", object{"id": "bv-net", "revision": bvBill["revision"]})
	h.run("delete-entry", object{"id": "bv-gym", "revision": bvMiss["revision"]})

	brokerage := object{"id": "synthetic-joint", "name": "Joint", "kind": "brokerage", "owners": []string{"Finch", "River"}, "institution": "Cinder", "asOf": "2026-01-31", "balance": object{"status": "known", "value": usd}}
	h.run("save-investment-account", object{"account": brokerage})
	h.run("investable-surplus", object{"date": "2024-02-01", "throughDate": "2024-02-15", "accountId": "synthetic-joint", "reserveFloor": usd, "shareBps": 5000})
	// Source balances are end-of-day amounts. Use the saved calendar's actual
	// first close to keep this contract fixture independent of other operations.
	firstDay := h.run("budget-calendar", object{"month": "2024-02", "reserveFloor": usd}).(object)["days"].([]any)[0].(object)
	firstClose := firstDay["closing"].(object)["value"]
	query := object{
		"date": "2024-02-01", "throughDate": "2024-02-01", "accountId": "synthetic-joint",
		"reserveFloor": usd, "shareBps": 5000, "fundingSource": object{
			"accountId": "operating", "targetTransfer": usd, "accounts": []object{{
				"id": "operating", "openingCash": object{"date": "2024-02-01", "amount": firstClose},
				"reserveFloor": usd, "entries": []object{},
			}},
		},
	}
	sourceQuote := h.run("investable-surplus", query).(object)["fundingSource"].(object)
	if sourceQuote["accountId"] != "operating" || sourceQuote["target"].(object)["amount"].(object)["amount"] != "100.01" {
		t.Fatalf("missing funding source contract: %+v", sourceQuote)
	}
	sweepReview := h.run("month-end-sweep-review", object{
		"month": "2024-02", "throughDate": "2024-03-15", "accountId": "synthetic-joint",
		"reserveFloor": usd, "shareBps": 5000,
	}).(object)
	if sweepReview["quoteDate"] != "2024-02-29" || sweepReview["quoteDateReason"] != "month_end" || sweepReview["readiness"] != "ready" {
		t.Fatalf("unexpected month-end-sweep-review contract: %+v", sweepReview)
	}
	h.run("month-end-sweep-review", object{
		"month": "2024-02", "throughDate": "2024-03-15",
		"reserveFloor": usd, "shareBps": 5000,
	})

	h.run("delete-entry", object{"id": "pay", "revision": pay.(object)["revision"]})
	h.run("reconcile-month", object{"month": "2024-02", "actual": usd})
	reconciledSweep := h.run("month-end-sweep-review", object{
		"month": "2024-02", "throughDate": "2024-03-15", "accountId": "synthetic-joint",
		"reserveFloor": usd, "shareBps": 5000,
	}).(object)
	if reconciledSweep["quoteDate"] != "2024-03-01" || reconciledSweep["quoteDateReason"] != "next_open_month" || reconciledSweep["readiness"] != "ready" {
		t.Fatalf("unexpected reconciled month-end-sweep-review contract: %+v", reconciledSweep)
	}

	tempBill := h.run("save-entry", object{"entry": object{"id": "temp-bill", "name": "Temp Bill", "kind": "expense", "frequency": "monthly", "startDate": "2026-01-15", "amount": usd}}).(object)
	h.run("set-bill-override", object{"id": "temp-bill", "month": "2026-01", "amount": object{"currency": "USD", "amount": "120.00"}, "revision": tempBill["revision"]})

	savedCard := h.run("save-card", h.examples["save-card"]).(object)
	h.run("save-card", object{"id": "everyday", "name": "Everyday Rewards", "closingDay": 26, "paymentDay": 20, "autopayAccountId": "joint-checking", "revision": savedCard["revision"]})
	h.run("list-cards", h.examples["list-cards"])
	savedStmt := h.run("save-card-statement", h.examples["save-card-statement"]).(object)
	h.run("save-card-statement", object{
		"cardId":       "everyday",
		"paymentMonth": "2031-01",
		"amount":       object{"currency": "USD", "amount": "0.00"},
		"revision":     savedStmt["revision"],
	})
	h.run("save-card-statement", object{
		"cardId":              "everyday",
		"paymentMonth":        "2031-02",
		"amount":              object{"currency": "USD", "amount": "125.50"},
		"purchaseDate":        "2031-01-10",
		"purchaseAmount":      object{"currency": "USD", "amount": "50.25"},
		"extraordinaryAmount": object{"currency": "USD", "amount": "50.25"},
	})
	h.run("upcoming-card-statements", h.examples["upcoming-card-statements"])

	for _, tc := range []struct {
		name string
		body any
	}{
		{"set-opening-cash", object{"date": "2024-02-01", "amount": object{"currency": "USD", "amount": 0}}},
		{"set-opening-cash", object{"date": "2024-02-01", "amount": object{"currency": "USD"}}},
		{"set-opening-cash", object{"date": "2024-02-01", "amount": usd, "revision": nil}},
		{"save-card", object{"id": "BAD", "name": "Bad", "closingDay": 26, "paymentDay": 20}},
		{"save-card", object{"id": "everyday", "name": "   ", "closingDay": 26, "paymentDay": 20}},
		{"save-card", object{"id": "everyday", "name": "Everyday", "closingDay": 0, "paymentDay": 20}},
		{"save-card", object{"id": "everyday", "name": "Everyday", "closingDay": 26, "paymentDay": 32}},
		{"save-card", object{"id": "everyday", "name": "Everyday", "closingDay": 26, "paymentDay": 20, "extra": true}},
		{"save-card-statement", object{"cardId": "everyday", "paymentMonth": "2031-13", "amount": object{"currency": "USD", "amount": "10.07"}}},
		{"save-card-statement", object{"cardId": "everyday", "paymentMonth": "2031-01", "amount": object{"currency": "USD", "amount": "-1.00"}}},
		{"save-card-statement", object{"cardId": "everyday", "paymentMonth": "2031-01", "amount": object{"currency": "USD", "amount": "10.07"}, "extra": true}},
	} {
		if err := h.validateRequest(tc.name, tc.body); err == nil {
			t.Fatalf("%s schema accepted malformed request %+v", tc.name, tc.body)
		}
	}
}
