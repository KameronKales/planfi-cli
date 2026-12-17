package cli_test

import (
	"encoding/json"
	"os"
)

func init() {
	registerOperationContractSuite("loans", runLoansOperationContracts)
}

func runLoansOperationContracts(h *contractHarness) {
	t := h.t
	type object = contractObject
	usd := h.usd

	h.run("compare-mortgage-refinance", h.examples["compare-mortgage-refinance"])
	var refiNPVReq object
	if err := json.Unmarshal(h.examples["compare-mortgage-refinance"].(json.RawMessage), &refiNPVReq); err != nil {
		t.Fatal(err)
	}
	refiNPVReq["annualOpportunityRate"] = 0.05
	h.run("compare-mortgage-refinance", refiNPVReq)
	refiNPVReq["annualOpportunityRate"] = 0
	h.run("compare-mortgage-refinance", refiNPVReq)
	var refiCashOutReq object
	if err := json.Unmarshal(h.examples["compare-mortgage-refinance"].(json.RawMessage), &refiCashOutReq); err != nil {
		t.Fatal(err)
	}
	refiCashOutReq["cashOutAmount"] = object{"currency": "USD", "amount": "50000.00"}
	refiCashOutReq["appraisedValue"] = object{"currency": "USD", "amount": "400000.00"}
	refiCashOutReq["pmiDropRule"] = "hpa_78_scheduled"
	refiCashOutReq["newPMI"] = object{"monthly": object{"currency": "USD", "amount": "180.00"}}
	h.run("compare-mortgage-refinance", refiCashOutReq)
	refiCashOutReq["annualOpportunityRate"] = 0.05
	h.run("compare-mortgage-refinance", refiCashOutReq)
	var refi80ExemptReq object
	if err := json.Unmarshal(h.examples["compare-mortgage-refinance"].(json.RawMessage), &refi80ExemptReq); err != nil {
		t.Fatal(err)
	}
	refi80ExemptReq["currentBalance"] = object{"currency": "USD", "amount": "320000.00"}
	refi80ExemptReq["appraisedValue"] = object{"currency": "USD", "amount": "400000.00"}
	refi80ExemptReq["pmiDropRule"] = "hpa_78_scheduled"
	delete(refi80ExemptReq, "newPMI")
	h.run("compare-mortgage-refinance", refi80ExemptReq)
	var refiTaxReq object
	if err := json.Unmarshal(h.examples["compare-mortgage-refinance"].(json.RawMessage), &refiTaxReq); err != nil {
		t.Fatal(err)
	}
	refiTaxReq["federalTax"] = object{
		"marginalRateBps":      2400,
		"itemizing":            true,
		"acquisitionDebtLimit": object{"currency": "USD", "amount": "750000.00"},
		"unamortizedOldPoints": object{"currency": "USD", "amount": "2400.00"},
	}
	h.run("compare-mortgage-refinance", refiTaxReq)
	refiTaxReq["annualOpportunityRate"] = 0.05
	h.run("compare-mortgage-refinance", refiTaxReq)
	delete(refiTaxReq, "annualOpportunityRate")
	refiTaxReq["federalTax"] = object{
		"marginalRateBps": 2400,
		"itemizing":       false,
	}
	h.run("compare-mortgage-refinance", refiTaxReq)
	refiNullCrossings := h.run("compare-mortgage-refinance", object{
		"asOf":                   "2026-01-31",
		"currentBalance":         object{"currency": "USD", "amount": "10.07"},
		"currentAnnualRate":      0,
		"currentRemainingMonths": 2,
		"newAnnualRate":          0,
		"newTermMonths":          2,
		"closingCostMode":        "upfront_cash",
		"closingCosts":           object{"currency": "USD", "amount": "0.01"},
		"currentPMI":             object{"monthly": object{"currency": "USD", "amount": "0.00"}, "months": 0},
		"newPMI":                 object{"monthly": object{"currency": "USD", "amount": "0.00"}, "months": 0},
		"horizonMonths":          2,
	}).(object)
	refiMissing := h.run("compare-mortgage-refinance", object{
		"asOf":                   "2026-01-31",
		"currentBalance":         object{"currency": "USD", "amount": "300000.00"},
		"currentAnnualRate":      0.07,
		"currentRemainingMonths": 264,
		"newAnnualRate":          0.0575,
		"newTermMonths":          360,
		"closingCostMode":        "upfront_cash",
		"closingCosts":           object{"currency": "USD", "amount": "5000.00"},
		"currentPMI":             object{"monthly": object{"currency": "USD", "amount": "0.00"}, "months": 0},
		"horizonMonths":          60,
	}).(object)
	refiUnsupported := h.run("compare-mortgage-refinance", object{
		"asOf":                   "2026-01-31",
		"currentBalance":         object{"currency": "USD", "amount": "300000.00"},
		"currentAnnualRate":      0.07,
		"currentRemainingMonths": 264,
		"newAnnualRate":          0.0575,
		"newTermMonths":          360,
		"closingCostMode":        "upfront_cash",
		"closingCosts":           object{"currency": "USD", "amount": "5000.00"},
		"currentPMI":             object{"monthly": object{"currency": "USD", "amount": "0.00"}, "months": 0},
		"newPMI":                 object{"monthly": object{"currency": "USD", "amount": "0.00"}, "months": 0},
		"horizonMonths":          60,
		"specialCircumstances":   []any{"cash_out"},
	}).(object)
	h.run("compare-mortgage-refinance", object{
		"asOf":                   "2026-01-31",
		"currentBalance":         object{"currency": "USD", "amount": "0.00"},
		"currentAnnualRate":      0.07,
		"currentRemainingMonths": 264,
		"newAnnualRate":          0.0575,
		"newTermMonths":          360,
		"closingCostMode":        "upfront_cash",
		"closingCosts":           object{"currency": "USD", "amount": "5000.00"},
		"horizonMonths":          60,
	})
	// Verify schema rejects source exclusivity violations, missing inline rate/term, invalid PMI quotes, missing nullable fields, and status-branch leaks.
	for _, badRefiReq := range []object{
		{"asOf": "2026-01-31", "currentAnnualRate": 0.07, "currentRemainingMonths": 264, "newAnnualRate": 0.0575, "newTermMonths": 360, "closingCostMode": "upfront_cash", "closingCosts": object{"currency": "USD", "amount": "5000.00"}, "horizonMonths": 60},
		{"asOf": "2026-01-31", "loanId": "birch", "currentBalance": object{"currency": "USD", "amount": "300000.00"}, "currentAnnualRate": 0.07, "currentRemainingMonths": 264, "newAnnualRate": 0.0575, "newTermMonths": 360, "closingCostMode": "upfront_cash", "closingCosts": object{"currency": "USD", "amount": "5000.00"}, "horizonMonths": 60},
		{"asOf": "2026-01-31", "currentBalance": object{"currency": "USD", "amount": "300000.00"}, "currentRemainingMonths": 264, "newAnnualRate": 0.0575, "newTermMonths": 360, "closingCostMode": "upfront_cash", "closingCosts": object{"currency": "USD", "amount": "5000.00"}, "horizonMonths": 60},
		{"asOf": "2026-01-31", "currentBalance": object{"currency": "USD", "amount": "300000.00"}, "currentAnnualRate": 0.07, "newAnnualRate": 0.0575, "newTermMonths": 360, "closingCostMode": "upfront_cash", "closingCosts": object{"currency": "USD", "amount": "5000.00"}, "horizonMonths": 60},
		{"asOf": "2026-01-31", "currentBalance": object{"currency": "USD", "amount": "300000.00"}, "currentAnnualRate": 0.07, "currentRemainingMonths": 264, "newAnnualRate": 0.0575, "newTermMonths": 360, "closingCostMode": "upfront_cash", "closingCosts": object{"currency": "USD", "amount": "5000.00"}, "newPMI": object{"monthly": object{"currency": "USD", "amount": "0.00"}, "months": 12}, "horizonMonths": 60},
		{"asOf": "2026-01-31", "currentBalance": object{"currency": "USD", "amount": "300000.00"}, "currentAnnualRate": 0.07, "currentRemainingMonths": 264, "newAnnualRate": 0.0575, "newTermMonths": 360, "closingCostMode": "upfront_cash", "closingCosts": object{"currency": "USD", "amount": "5000.00"}, "horizonMonths": 60, "annualOpportunityRate": -0.01},
		{"asOf": "2026-01-31", "currentBalance": object{"currency": "USD", "amount": "300000.00"}, "currentAnnualRate": 0.07, "currentRemainingMonths": 264, "newAnnualRate": 0.0575, "newTermMonths": 360, "closingCostMode": "upfront_cash", "closingCosts": object{"currency": "USD", "amount": "5000.00"}, "horizonMonths": 60, "annualOpportunityRate": 1.01},
		{"asOf": "2026-01-31", "currentBalance": object{"currency": "USD", "amount": "300000.00"}, "currentAnnualRate": 0.07, "currentRemainingMonths": 264, "newAnnualRate": 0.0575, "newTermMonths": 360, "closingCostMode": "upfront_cash", "closingCosts": object{"currency": "USD", "amount": "5000.00"}, "pmiDropRule": "hpa_78_scheduled", "horizonMonths": 60},
		{"asOf": "2026-01-31", "currentBalance": object{"currency": "USD", "amount": "300000.00"}, "currentAnnualRate": 0.07, "currentRemainingMonths": 264, "newAnnualRate": 0.0575, "newTermMonths": 360, "closingCostMode": "upfront_cash", "closingCosts": object{"currency": "USD", "amount": "5000.00"}, "appraisedValue": object{"currency": "USD", "amount": "0.00"}, "horizonMonths": 60},
		{"asOf": "2026-01-31", "currentBalance": object{"currency": "USD", "amount": "300000.00"}, "currentAnnualRate": 0.07, "currentRemainingMonths": 264, "newAnnualRate": 0.0575, "newTermMonths": 360, "closingCostMode": "upfront_cash", "closingCosts": object{"currency": "USD", "amount": "5000.00"}, "cashOutAmount": object{"currency": "USD", "amount": "-1.00"}, "horizonMonths": 60},
		{"asOf": "2026-01-31", "currentBalance": object{"currency": "USD", "amount": "300000.00"}, "currentAnnualRate": 0.07, "currentRemainingMonths": 264, "newAnnualRate": 0.0575, "newTermMonths": 360, "closingCostMode": "upfront_cash", "closingCosts": object{"currency": "USD", "amount": "5000.00"}, "newPMI": object{"monthly": object{"currency": "USD", "amount": "180.00"}}, "horizonMonths": 60},
		{"asOf": "2026-01-31", "currentBalance": object{"currency": "USD", "amount": "300000.00"}, "currentAnnualRate": 0.07, "currentRemainingMonths": 264, "newAnnualRate": 0.0575, "newTermMonths": 360, "closingCostMode": "upfront_cash", "closingCosts": object{"currency": "USD", "amount": "5000.00"}, "appraisedValue": object{"currency": "USD", "amount": "400000.00"}, "pmiDropRule": "hpa_78_scheduled", "newPMI": object{"monthly": object{"currency": "USD", "amount": "0.00"}, "months": 12}, "horizonMonths": 60},
		{"asOf": "2026-01-31", "currentBalance": object{"currency": "USD", "amount": "300000.00"}, "currentAnnualRate": 0.07, "currentRemainingMonths": 264, "newAnnualRate": 0.0575, "newTermMonths": 360, "closingCostMode": "upfront_cash", "closingCosts": object{"currency": "USD", "amount": "5000.00"}, "horizonMonths": 60, "federalTax": object{"marginalRateBps": -1, "itemizing": true}},
		{"asOf": "2026-01-31", "currentBalance": object{"currency": "USD", "amount": "300000.00"}, "currentAnnualRate": 0.07, "currentRemainingMonths": 264, "newAnnualRate": 0.0575, "newTermMonths": 360, "closingCostMode": "upfront_cash", "closingCosts": object{"currency": "USD", "amount": "5000.00"}, "horizonMonths": 60, "federalTax": object{"marginalRateBps": 10001, "itemizing": true}},
		{"asOf": "2026-01-31", "currentBalance": object{"currency": "USD", "amount": "300000.00"}, "currentAnnualRate": 0.07, "currentRemainingMonths": 264, "newAnnualRate": 0.0575, "newTermMonths": 360, "closingCostMode": "upfront_cash", "closingCosts": object{"currency": "USD", "amount": "5000.00"}, "horizonMonths": 60, "federalTax": object{"marginalRateBps": 2400, "itemizing": true, "acquisitionDebtLimit": object{"currency": "USD", "amount": "-1.00"}}},
		{"asOf": "2026-01-31", "currentBalance": object{"currency": "USD", "amount": "300000.00"}, "currentAnnualRate": 0.07, "currentRemainingMonths": 264, "newAnnualRate": 0.0575, "newTermMonths": 360, "closingCostMode": "upfront_cash", "closingCosts": object{"currency": "USD", "amount": "5000.00"}, "horizonMonths": 60, "federalTax": object{"marginalRateBps": 2400, "itemizing": true, "unamortizedOldPoints": object{"currency": "USD", "amount": "-1.00"}}},
		{"asOf": "2026-01-31", "currentBalance": object{"currency": "USD", "amount": "300000.00"}, "currentAnnualRate": 0.07, "currentRemainingMonths": 264, "newAnnualRate": 0.0575, "newTermMonths": 360, "closingCostMode": "upfront_cash", "closingCosts": object{"currency": "USD", "amount": "5000.00"}, "horizonMonths": 60, "federalTax": object{"itemizing": true}},
	} {
		if err := h.validateRequest("compare-mortgage-refinance", badRefiReq); err == nil {
			t.Fatalf("schema accepted invalid mortgage refinance request: %+v", badRefiReq)
		}
	}
	delete(refiNullCrossings, "netWorthReversalMonth")
	if err := h.validateResult("compare-mortgage-refinance", refiNullCrossings); err == nil {
		t.Fatal("schema accepted complete mortgage refinance result missing netWorthReversalMonth")
	}
	refiMissing["keep"] = object{}
	if err := h.validateResult("compare-mortgage-refinance", refiMissing); err == nil {
		t.Fatal("schema accepted insufficient_input mortgage refinance result with keep")
	}
	delete(refiMissing, "keep")
	for _, leak := range []struct {
		key string
		val any
	}{
		{"netCashProceeds", object{"currency": "USD", "amount": "44000.00"}},
		{"newLtvBps", 8750},
		{"derivedNewPmiMonths", 84},
	} {
		refiMissing[leak.key] = leak.val
		if err := h.validateResult("compare-mortgage-refinance", refiMissing); err == nil {
			t.Fatalf("schema accepted insufficient_input mortgage refinance result with %s", leak.key)
		}
		delete(refiMissing, leak.key)
	}
	refiUnsupported["missing"] = []any{"/newPMI"}
	if err := h.validateResult("compare-mortgage-refinance", refiUnsupported); err == nil {
		t.Fatal("schema accepted unsupported mortgage refinance result with missing")
	}
	delete(refiUnsupported, "missing")
	refiUnsupported["npvBreakEvenMonth"] = 21
	if err := h.validateResult("compare-mortgage-refinance", refiUnsupported); err == nil {
		t.Fatal("schema accepted unsupported mortgage refinance result with npvBreakEvenMonth")
	}
	delete(refiUnsupported, "npvBreakEvenMonth")
	refiUnsupported["afterTaxBreakEvenMonth"] = 27
	if err := h.validateResult("compare-mortgage-refinance", refiUnsupported); err == nil {
		t.Fatal("schema accepted unsupported mortgage refinance result with afterTaxBreakEvenMonth")
	}

	bankFile, err := os.ReadFile("../examples/bank-statement.json")
	if err != nil {
		t.Fatal(err)
	}
	h.run("import-bank-statement", h.decode(bankFile))
	spending := h.run("category-spending", object{"month": "2024-01"}).(object)
	posted := spending["postings"].([]any)[1].(object)

	h.run("save-reimbursement-claim", object{"revision": "", "claim": object{"id": "meals", "payer": "Example Employer", "expense": object{"fitId": posted["fitId"], "destination": posted["destination"]}, "claimedAmount": object{"currency": "USD", "amount": "50.00"}}})
	h.run("reimbursement-claims", h.examples["reimbursement-claims"])
	h.run("list-reimbursement-claims", h.examples["list-reimbursement-claims"])
	h.run("save-lender-loan", h.examples["save-lender-loan"])
	h.run("save-lender-loan", object{
		"id":                 "mortgage-defaults",
		"date":               "2024-01-01",
		"principal":          object{"currency": "USD", "amount": "300000.00"},
		"defaultApr":         0.07,
		"defaultMinPayment":  object{"currency": "USD", "amount": "2230.27"},
		"originalTermMonths": 264,
		"monthlyPI":          object{"currency": "USD", "amount": "2235.00"},
		"pmi":                object{"monthly": object{"currency": "USD", "amount": "180.00"}, "months": 36},
	})
	for _, badLoan := range []object{
		{"id": "bad-loan", "date": "2024-01-01", "principal": object{"currency": "USD", "amount": "100.00"}, "defaultApr": 1.5},
		{"id": "bad-loan", "date": "2024-01-01", "principal": object{"currency": "USD", "amount": "100.00"}, "defaultMinPayment": object{"currency": "USD", "amount": "-1.00"}},
		{"id": "bad-loan", "date": "2024-01-01", "principal": object{"currency": "USD", "amount": "100.00"}, "originalTermMonths": 0},
		{"id": "bad-loan", "date": "2024-01-01", "principal": object{"currency": "USD", "amount": "100.00"}, "monthlyPI": object{"currency": "USD", "amount": "0.00"}},
		{"id": "bad-loan", "date": "2024-01-01", "principal": object{"currency": "USD", "amount": "100.00"}, "pmi": object{"monthly": object{"currency": "USD", "amount": "0.00"}, "months": 12}},
	} {
		if err := h.validateRequest("save-lender-loan", badLoan); err == nil {
			t.Fatalf("schema accepted invalid save-lender-loan contractual terms: %+v", badLoan)
		}
	}
	updated := h.run("category-spending", object{"month": "2024-01"}).(object)["postings"].([]any)[1].(object)
	h.run("record-loan-payment", object{"fitId": updated["fitId"], "destination": updated["destination"], "revision": updated["revision"], "loanId": "term-loan", "principal": object{"currency": "USD", "amount": "70.00"}, "interest": object{"currency": "USD", "amount": "5.50"}})
	h.run("record-escrow-disbursement", h.examples["record-escrow-disbursement"])
	h.run("loan-register", h.examples["loan-register"])
	h.run("get-loan-register", h.examples["get-loan-register"])

	h.run("compare-debt-payoff", object{
		"asOf":                "2024-01-31",
		"extraMonthlyPayment": object{"currency": "USD", "amount": "50.00"},
		"savedLoans":          []object{{"loanId": "term-loan", "apr": 0.12, "minPayment": object{"currency": "USD", "amount": "100.00"}}, {"loanId": "mortgage-defaults"}},
		"inlineLoans":         []object{{"id": "auto-small", "balance": object{"currency": "USD", "amount": "200.00"}, "apr": 0, "minPayment": object{"currency": "USD", "amount": "50.00"}}},
	})
	debtCustom := h.run("compare-debt-payoff", object{
		"asOf":                "2026-01-31",
		"extraMonthlyPayment": object{"currency": "USD", "amount": "400.00"},
		"customOrder":         []string{"store-promo", "card-small-high"},
		"lumpSumPayments":     []object{{"month": "2026-04", "amount": object{"currency": "USD", "amount": "100.00"}}},
		"inlineLoans": []object{
			{"id": "card-small-high", "balance": object{"currency": "USD", "amount": "1000.00"}, "apr": 0.24, "minPayment": object{"currency": "USD", "amount": "50.00"}},
			{"id": "store-promo", "balance": object{"currency": "USD", "amount": "1500.00"}, "apr": 0, "minPayment": object{"currency": "USD", "amount": "100.00"}, "promo": object{"postPromoApr": 0.2999, "promoEndMonth": "2026-04", "deferredInterest": true}},
		},
	}).(object)
	if _, ok := debtCustom["custom"]; !ok {
		t.Fatal("compare-debt-payoff with customOrder omitted custom result")
	}
	dviComplete := h.run("compare-debt-vs-invest", object{
		"asOf":                    "2024-01-31",
		"extraMonthlyPayment":     object{"currency": "USD", "amount": "50.00"},
		"expectedAnnualReturnBps": 700,
		"capitalGainsTaxRateBps":  1500,
		"savedLoans":              []object{{"loanId": "term-loan", "apr": 0.12, "minPayment": object{"currency": "USD", "amount": "100.00"}, "marginalTaxDeductionRateBps": 2400}},
		"inlineLoans":             []object{{"id": "auto-small", "balance": object{"currency": "USD", "amount": "200.00"}, "apr": 0, "minPayment": object{"currency": "USD", "amount": "50.00"}}},
	}).(object)
	dviIncomplete := h.run("compare-debt-vs-invest", object{
		"asOf":                    "2026-01-31",
		"extraMonthlyPayment":     object{"currency": "USD", "amount": "1.00"},
		"expectedAnnualReturnBps": 700,
		"capitalGainsTaxRateBps":  1500,
		"inlineLoans":             []object{{"id": "solo", "balance": object{"currency": "USD", "amount": "100.00"}, "apr": 0.12, "minPayment": object{"currency": "USD", "amount": "1.00"}}},
	}).(object)
	h.run("compare-debt-vs-invest", object{
		"asOf":                    "2026-01-31",
		"extraMonthlyPayment":     object{"currency": "USD", "amount": "0.00"},
		"expectedAnnualReturnBps": 700,
		"capitalGainsTaxRateBps":  1500,
		"inlineLoans":             []object{{"id": "over", "balance": object{"currency": "USD", "amount": "1200.01"}, "apr": 0, "minPayment": object{"currency": "USD", "amount": "1.00"}}},
	})
	dviIncomplete["netWorthDelta"] = object{"currency": "USD", "amount": "0.00"}
	if err := h.validateResult("compare-debt-vs-invest", dviIncomplete); err == nil {
		t.Fatal("schema accepted insufficient_payment compare-debt-vs-invest with non-null netWorthDelta")
	}
	dviComplete["winner"] = nil
	if err := h.validateResult("compare-debt-vs-invest", dviComplete); err == nil {
		t.Fatal("schema accepted complete compare-debt-vs-invest with null winner")
	}
	if err := h.validateRequest("compare-debt-vs-invest", object{
		"asOf":                    "2026-01-31",
		"extraMonthlyPayment":     object{"currency": "USD", "amount": "0.00"},
		"expectedAnnualReturnBps": 700,
		"capitalGainsTaxRateBps":  1500,
	}); err == nil {
		t.Fatal("schema accepted compare-debt-vs-invest request without savedLoans or inlineLoans")
	}
	h.run("compare-mortgage-refinance", object{
		"asOf":            "2024-01-31",
		"loanId":          "mortgage-defaults",
		"newAnnualRate":   0.0575,
		"newTermMonths":   360,
		"closingCostMode": "upfront_cash",
		"closingCosts":    object{"currency": "USD", "amount": "5000.00"},
		"discountPoints":  object{"currency": "USD", "amount": "1000.00"},
		"newPMI":          object{"monthly": object{"currency": "USD", "amount": "0.00"}, "months": 0},
		"horizonMonths":   60,
	})

	debtIncomplete := h.run("compare-debt-payoff", object{
		"asOf":                "2026-01-31",
		"extraMonthlyPayment": object{"currency": "USD", "amount": "1.00"},
		"inlineLoans":         []object{{"id": "solo", "balance": object{"currency": "USD", "amount": "100.00"}, "apr": 0.12, "minPayment": object{"currency": "USD", "amount": "1.00"}}},
	}).(object)
	h.run("compare-debt-payoff", object{
		"asOf":                "2026-01-31",
		"extraMonthlyPayment": object{"currency": "USD", "amount": "0.00"},
		"inlineLoans":         []object{{"id": "over", "balance": object{"currency": "USD", "amount": "1200.01"}, "apr": 0, "minPayment": object{"currency": "USD", "amount": "1.00"}}},
	})
	// Schema rejects impossible combinations on both incomplete and paid_off payloads.
	badIncomplete := h.decode(mustCommand(t, h.cfg, "", `{"asOf":"2026-01-31","extraMonthlyPayment":{"currency":"USD","amount":"1.00"},"inlineLoans":[{"id":"solo","balance":{"currency":"USD","amount":"100.00"},"apr":0.12,"minPayment":{"currency":"USD","amount":"1.00"}}]}`, "ops", "compare-debt-payoff")).(object)
	badIncomplete["baseline"].(object)["totalInterestPaid"] = object{"currency": "USD", "amount": "0.00"}
	if err := h.validateResult("compare-debt-payoff", badIncomplete); err == nil {
		t.Fatal("schema accepted insufficient_payment with non-null totalInterestPaid")
	}
	debtIncomplete["avalanche"].(object)["totalInterestPaid"] = nil
	if err := h.validateResult("compare-debt-payoff", debtIncomplete); err == nil {
		t.Fatal("schema accepted paid_off with null totalInterestPaid")
	}
	if err := h.validateRequest("compare-debt-payoff", object{"asOf": "2026-01-31", "extraMonthlyPayment": object{"currency": "USD", "amount": "0.00"}}); err == nil {
		t.Fatal("schema accepted compare-debt-payoff request without savedLoans or inlineLoans")
	}
	if _, ok := debtIncomplete["custom"]; ok {
		t.Fatal("compare-debt-payoff without customOrder must omit custom field")
	}
	if err := h.validateRequest("compare-debt-payoff", object{
		"asOf":                "2026-01-31",
		"extraMonthlyPayment": object{"currency": "USD", "amount": "0.00"},
		"customOrder":         []string{},
		"inlineLoans":         []object{{"id": "a", "balance": object{"currency": "USD", "amount": "100.00"}, "apr": 0, "minPayment": object{"currency": "USD", "amount": "10.00"}}},
	}); err == nil {
		t.Fatal("schema accepted empty customOrder")
	}
	if err := h.validateRequest("compare-debt-payoff", object{
		"asOf":                "2026-01-31",
		"extraMonthlyPayment": object{"currency": "USD", "amount": "0.00"},
		"lumpSumPayments":     []object{{"month": "2026-04", "amount": object{"currency": "USD", "amount": "0.00"}}},
		"inlineLoans":         []object{{"id": "a", "balance": object{"currency": "USD", "amount": "100.00"}, "apr": 0, "minPayment": object{"currency": "USD", "amount": "10.00"}}},
	}); err == nil {
		t.Fatal("schema accepted zero lumpSumPayments amount")
	}
	if err := h.validateRequest("compare-debt-payoff", object{
		"asOf":                "2026-01-31",
		"extraMonthlyPayment": object{"currency": "USD", "amount": "0.00"},
		"inlineLoans":         []object{{"id": "a", "balance": object{"currency": "USD", "amount": "100.00"}, "apr": 0, "minPayment": object{"currency": "USD", "amount": "10.00"}, "promo": object{"promoEndMonth": "2026-04"}}},
	}); err == nil {
		t.Fatal("schema accepted promo without postPromoApr")
	}
	debtCustom["custom"].(object)["totalInterestPaid"] = nil
	if err := h.validateResult("compare-debt-payoff", debtCustom); err == nil {
		t.Fatal("schema accepted paid_off custom strategy with null totalInterestPaid")
	}

	tempLoan := h.run("save-lender-loan", object{"id": "temp-loan", "date": "2026-01-01", "principal": usd}).(object)
	h.run("archive-lender-loan", object{"id": "temp-loan", "revision": tempLoan["revision"]})
	activeLoans := h.run("list-lender-loans", object{}).([]any)
	for _, entry := range activeLoans {
		if entry.(object)["id"] == "temp-loan" {
			t.Fatal("archived loan should be hidden by default", activeLoans)
		}
	}
	allLoans := h.run("list-lender-loans", object{"includeArchived": true}).([]any)
	foundTempLoan := false
	for _, entry := range allLoans {
		loan := entry.(object)
		if loan["id"] == "temp-loan" && loan["archived"] == true {
			foundTempLoan = true
			break
		}
	}
	if !foundTempLoan {
		t.Fatal("archived loan missing from list-lender-loans with includeArchived", allLoans)
	}

	rentalLoan := h.run("save-lender-loan", object{"id": "maple-mortgage", "date": "2021-03-01", "principal": object{"currency": "USD", "amount": "400000.00"}}).(object)
	primaryProp := h.run("save-real-estate-property", h.examples["save-real-estate-property"]).(object)
	h.run("save-real-estate-property", object{
		"property": object{
			"id":                     "rental-maple-duplex",
			"name":                   "Maple Duplex",
			"kind":                   "rental",
			"owner":                  "Sam",
			"purchaseDate":           "2021-03-01",
			"purchasePrice":          object{"currency": "USD", "amount": "500000.00"},
			"closingCosts":           object{"currency": "USD", "amount": "15000.00"},
			"landValue":              object{"currency": "USD", "amount": "100000.00"},
			"costBasisAdjustmentUsd": object{"currency": "USD", "amount": "-2000.00"},
			"inServiceDate":          "2021-03-01",
			"lenderLoanId":           rentalLoan["id"],
		},
	})
	h.run("save-lender-loan", object{
		"id":               "maple-mortgage",
		"date":             "2021-03-01",
		"principal":        object{"currency": "USD", "amount": "400000.00"},
		"propertyId":       "rental-maple-duplex",
		"autopayAccountId": "checking-main",
		"revision":         rentalLoan["revision"],
	})
	h.run("save-real-estate-property", object{
		"property": object{
			"id":                        "converted-birch-bungalow",
			"name":                      "Birch Bungalow",
			"kind":                      "converted_residence",
			"owner":                     "Alex",
			"purchaseDate":              "2020-01-15",
			"purchasePrice":             object{"currency": "USD", "amount": "400000.00"},
			"landValue":                 object{"currency": "USD", "amount": "80000.00"},
			"costBasisAdjustmentUsd":    object{"currency": "USD", "amount": "0.00"},
			"inServiceDate":             "2024-01-15",
			"primaryResidenceStartDate": "2020-01-15",
			"primaryResidenceEndDate":   "2024-01-15",
		},
	})
	h.run("get-real-estate-property", object{"id": "home-oak-ave"})
	h.run("list-real-estate-properties", object{"kind": "primary_residence"})
	h.run("project-real-estate", h.examples["project-real-estate"])
	h.run("project-real-estate", object{
		"propertyId":        "home-oak-ave",
		"loanPayoffBalance": object{"currency": "USD", "amount": "220000.00"},
		"taxContext": object{
			"taxYear":                       2026,
			"filingStatus":                  "single",
			"baselineOrdinaryTaxableIncome": object{"currency": "USD", "amount": "150000.00"},
			"baselineMagi":                  object{"currency": "USD", "amount": "166100.00"},
		},
		"sale": object{
			"saleDate":          "2026-07-15",
			"grossSaleProceeds": object{"currency": "USD", "amount": "850000.00"},
			"sellingCosts":      object{"currency": "USD", "amount": "50000.00"},
		},
	})
	h.run("project-real-estate", object{
		"propertyId": "rental-maple-duplex",
		"taxContext": object{
			"taxYear":                       2026,
			"filingStatus":                  "single",
			"baselineOrdinaryTaxableIncome": object{"currency": "USD", "amount": "180000.00"},
			"baselineMagi":                  object{"currency": "USD", "amount": "196100.00"},
		},
		"sale": object{
			"saleDate":          "2026-06-15",
			"grossSaleProceeds": object{"currency": "USD", "amount": "620000.00"},
			"sellingCosts":      object{"currency": "USD", "amount": "37200.00"},
		},
	})
	h.run("project-real-estate", object{
		"propertyId": "converted-birch-bungalow",
		"taxContext": object{
			"taxYear":                       2026,
			"filingStatus":                  "single",
			"baselineOrdinaryTaxableIncome": object{"currency": "USD", "amount": "180000.00"},
			"baselineMagi":                  object{"currency": "USD", "amount": "196100.00"},
		},
		"sale": object{
			"saleDate":          "2026-07-15",
			"grossSaleProceeds": object{"currency": "USD", "amount": "600000.00"},
			"sellingCosts":      object{"currency": "USD", "amount": "30000.00"},
		},
	})
	reUnsupported := h.run("project-real-estate", object{
		"propertyId": "home-oak-ave",
		"taxContext": object{
			"taxYear":                       2026,
			"filingStatus":                  "married_separate",
			"baselineOrdinaryTaxableIncome": object{"currency": "USD", "amount": "150000.00"},
		},
		"sale": object{
			"saleDate":          "2026-07-15",
			"grossSaleProceeds": object{"currency": "USD", "amount": "850000.00"},
		},
		"requiredTaxTreatments": []string{"state_tax"},
	}).(object)
	if reUnsupported["status"] != "unsupported" {
		t.Fatalf("expected unsupported project-real-estate status, got %v", reUnsupported)
	}
	reInsufficient := h.run("project-real-estate", object{
		"propertyId": "home-oak-ave",
		"taxContext": object{
			"taxYear":                       2026,
			"filingStatus":                  "single",
			"baselineOrdinaryTaxableIncome": object{"currency": "USD", "amount": "150000.00"},
		},
		"sale": object{
			"saleDate":          "2026-07-15",
			"grossSaleProceeds": object{"currency": "USD", "amount": "850000.00"},
			"sellingCosts":      object{"currency": "USD", "amount": "50000.00"},
		},
	}).(object)
	if reInsufficient["status"] != "insufficient_input" {
		t.Fatalf("expected insufficient_input project-real-estate status, got %v", reInsufficient)
	}
	archivedProp := h.run("archive-real-estate-property", object{"id": "home-oak-ave", "revision": primaryProp["revision"]}).(object)
	if archivedProp["property"].(object)["archived"] != true {
		t.Fatal("archived real estate property missing archived marker", archivedProp)
	}
	activeProps := h.run("list-real-estate-properties", object{}).([]any)
	for _, entry := range activeProps {
		if entry.(object)["property"].(object)["id"] == "home-oak-ave" {
			t.Fatal("archived real estate property should be hidden by default", activeProps)
		}
	}
	allProps := h.run("list-real-estate-properties", object{"includeArchived": true}).([]any)
	foundArchivedProp := false
	for _, entry := range allProps {
		prop := entry.(object)["property"].(object)
		if prop["id"] == "home-oak-ave" && prop["archived"] == true {
			foundArchivedProp = true
			break
		}
	}
	if !foundArchivedProp {
		t.Fatal("archived real estate property missing from list-real-estate-properties with includeArchived", allProps)
	}
	if err := h.validateRequest("save-real-estate-property", object{
		"property": object{
			"id":                        "bad-primary",
			"name":                      "Bad Primary",
			"kind":                      "primary_residence",
			"owner":                     "Alex",
			"purchaseDate":              "2020-01-01",
			"purchasePrice":             object{"currency": "USD", "amount": "400000.00"},
			"inServiceDate":             "2021-01-01",
			"primaryResidenceStartDate": "2020-01-01",
			"primaryResidenceEndDate":   "2026-01-01",
		},
	}); err == nil {
		t.Fatal("schema accepted inServiceDate on primary_residence property")
	}
	if err := h.validateRequest("save-real-estate-property", object{
		"property": object{
			"id":                        "bad-archived",
			"name":                      "Bad Archived",
			"kind":                      "primary_residence",
			"owner":                     "Alex",
			"purchaseDate":              "2020-01-01",
			"purchasePrice":             object{"currency": "USD", "amount": "400000.00"},
			"primaryResidenceStartDate": "2020-01-01",
			"primaryResidenceEndDate":   "2026-01-01",
			"archived":                  true,
		},
	}); err == nil {
		t.Fatal("schema accepted archived: true on save-real-estate-property")
	}
	if err := h.validateRequest("save-real-estate-property", object{
		"property": object{
			"id":                        "bad-rental",
			"name":                      "Bad Rental",
			"kind":                      "rental",
			"owner":                     "Sam",
			"purchaseDate":              "2021-03-01",
			"purchasePrice":             object{"currency": "USD", "amount": "500000.00"},
			"inServiceDate":             "2021-03-01",
			"primaryResidenceStartDate": "2021-03-01",
		},
	}); err == nil {
		t.Fatal("schema accepted primaryResidenceStartDate on rental property")
	}
	if err := h.validateRequest("save-real-estate-property", object{
		"property": object{
			"id":                        "bad-basis-adj",
			"name":                      "Bad Basis Adj",
			"kind":                      "primary_residence",
			"owner":                     "Alex",
			"purchaseDate":              "2020-01-01",
			"purchasePrice":             object{"currency": "USD", "amount": "400000.00"},
			"costBasisAdjustmentUsd":    object{"currency": "EUR", "amount": "-2000.00"},
			"primaryResidenceStartDate": "2020-01-01",
			"primaryResidenceEndDate":   "2026-01-01",
		},
	}); err == nil {
		t.Fatal("schema accepted non-USD costBasisAdjustmentUsd on save-real-estate-property")
	}
	for _, badProjectRE := range []object{
		{
			"propertyId": "home-oak-ave",
			"property":   primaryProp["property"],
			"taxContext": object{"taxYear": 2026, "filingStatus": "single", "baselineOrdinaryTaxableIncome": object{"currency": "USD", "amount": "150000.00"}},
			"sale":       object{"saleDate": "2026-07-15", "grossSaleProceeds": object{"currency": "USD", "amount": "850000.00"}},
		},
		{
			"taxContext": object{"taxYear": 2026, "filingStatus": "single", "baselineOrdinaryTaxableIncome": object{"currency": "USD", "amount": "150000.00"}},
			"sale":       object{"saleDate": "2026-07-15", "grossSaleProceeds": object{"currency": "USD", "amount": "850000.00"}},
		},
		{
			"propertyId":        "home-oak-ave",
			"loanPayoffBalance": object{"currency": "USD", "amount": "-1.00"},
			"taxContext":        object{"taxYear": 2026, "filingStatus": "single", "baselineOrdinaryTaxableIncome": object{"currency": "USD", "amount": "150000.00"}},
			"sale":              object{"saleDate": "2026-07-15", "grossSaleProceeds": object{"currency": "USD", "amount": "850000.00"}},
		},
	} {
		if err := h.validateRequest("project-real-estate", badProjectRE); err == nil {
			t.Fatalf("schema accepted invalid project-real-estate request %v", badProjectRE)
		}
	}
	badREUnsupported := object{}
	for k, v := range reUnsupported {
		badREUnsupported[k] = v
	}
	badREUnsupported["projection"] = object{"saleDate": "2026-07-15"}
	if err := h.validateResult("project-real-estate", badREUnsupported); err == nil {
		t.Fatal("schema accepted projection payload on unsupported project-real-estate result")
	}
}
