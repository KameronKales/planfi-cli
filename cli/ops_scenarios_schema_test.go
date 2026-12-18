package cli_test

func init() {
	registerOperationContractSuite("scenarios", runScenariosOperationContracts)
}

func runScenariosOperationContracts(h *contractHarness) {
	t := h.t
	type object = contractObject
	usd := h.usd
	empty := object{}

	h.run("set-opening-cash", object{"date": "2024-02-01", "amount": usd})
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
	brokerage := object{"id": "synthetic-joint", "name": "Joint", "kind": "brokerage", "owners": []string{"Finch", "River"}, "institution": "Cinder", "asOf": "2026-01-31", "balance": object{"status": "known", "value": usd}}
	h.run("save-investment-account", object{"account": brokerage})

	id := object{"scenario": "base"}
	initial := h.run("create-scenario", object{"scenario": "base", "plan": h.plan}).(object)
	selected := object{"scenario": "base", "accountIds": []string{"synthetic-joint"}, "expectedRevisions": object{"synthetic-joint": "1"}, "months": 2}
	h.run("replay-forecast", h.run("saved-forecast-receipt", selected))
	h.run("get-scenario", id)
	h.run("extract-scenario", id)
	h.run("list-scenarios", empty)
	link := h.run("use-budget-cash", object{"scenario": "base", "action": "link", "month": "2024-02", "revision": initial["revision"]}).(object)
	if err := h.validateRequest("use-budget-cash", object{"scenario": "base", "action": "unlink"}); err == nil {
		t.Fatal("use-budget-cash schema accepted malformed unlink request without revision")
	}

	stateRes := h.run("household-state", object{}).(object)
	for _, key := range []string{"digest", "budget", "budgetCursor", "bank", "envelopes", "loans", "scenarios", "scenarioRevisions", "accounts", "accountRevisions", "quotes", "currency", "reportingCurrency", "reference", "reviews", "householdEntities", "estateInstruments", "ownershipEdges", "documents", "advisors", "otherAssets", "insurancePolicies", "householdMandate"} {
		if _, ok := stateRes[key]; !ok {
			t.Fatalf("household-state missing expected key %q in %+v", key, stateRes)
		}
	}
	if _, ok := stateRes["latestQuoteAsOf"]; ok {
		t.Fatalf("household-state unexpectedly set latestQuoteAsOf before any quotes were saved: %+v", stateRes["latestQuoteAsOf"])
	}
	initialChanges := h.run("household-changes", object{}).(object)
	if initialChanges["fullResyncRequired"] != true {
		t.Fatalf("expected fullResyncRequired=true when since is omitted, got %+v", initialChanges)
	}
	noChanges := h.run("household-changes", object{"since": stateRes}).(object)
	if noChanges["fullResyncRequired"] != false {
		t.Fatalf("expected fullResyncRequired=false on repeat state, got %+v", noChanges)
	}
	if err := h.validateRequest("household-changes", object{"unknownField": true}); err == nil {
		t.Fatal("household-changes schema accepted unknownField")
	}

	verifyRes := h.run("verify-household", object{}).(object)
	if verifyRes["valid"] != true {
		t.Fatalf("expected verify-household valid=true, got %+v", verifyRes)
	}
	if issues, ok := verifyRes["issues"].([]any); !ok || len(issues) != 0 {
		t.Fatalf("expected empty issues array from verify-household, got %+v", verifyRes["issues"])
	}
	if records, ok := verifyRes["records"].(object); !ok || records["scenario"] == nil {
		t.Fatalf("expected records map from verify-household, got %+v", verifyRes["records"])
	}
	if err := h.validateRequest("verify-household", object{"unknownField": true}); err == nil {
		t.Fatal("verify-household schema accepted unknownField")
	}
	invalidVerify := object{
		"valid":         false,
		"schemaVersion": 12,
		"records":       object{"scenario": 1},
		"issues":        []any{object{"code": "bogus_code", "collection": "scenario", "key": []any{"x"}, "message": "bad"}},
	}
	if err := h.validateResult("verify-household", invalidVerify); err == nil {
		t.Fatal("verify-household result schema accepted unknown issue code")
	}

	briefRes := h.run("household-opportunity-brief", h.examples["household-opportunity-brief"]).(object)
	if sections, ok := briefRes["sections"].([]any); !ok || len(sections) != 12 {
		t.Fatalf("expected 12 opportunity brief sections, got %+v", briefRes)
	}
	h.run("household-opportunity-brief", object{
		"asOf": "2026-06-15",
		"socialSecurity": object{
			"spouses": []any{
				object{"birthDate": "1964-06-15", "monthlyPia": object{"currency": "USD", "amount": "3000.00"}, "deathMonth": "2054-06"},
				object{"birthDate": "1964-06-15", "monthlyPia": object{"currency": "USD", "amount": "1500.00"}, "deathMonth": "2054-06"},
			},
			"claimPairs":             []any{object{"aAgeMonths": 744, "bAgeMonths": 744}, object{"aAgeMonths": 840, "bAgeMonths": 804}},
			"annualRealDiscountRate": 0.02,
		},
		"education529": object{
			"openingBalance":         object{"currency": "USD", "amount": "10000.00"},
			"openingBasis":           object{"currency": "USD", "amount": "4000.00"},
			"years":                  []any{},
			"ordinaryFederalRateBps": 2200,
			"rollover": object{
				"accountOpenedOn":                  "2008-01-15",
				"sameBeneficiarySinceOpening":      true,
				"beneficiaryAgeAtYearEnd":          24,
				"seasonedBalance":                  object{"currency": "USD", "amount": "10000.00"},
				"beneficiaryCompensation":          object{"currency": "USD", "amount": "20000.00"},
				"traditionalContributionsThisYear": object{"currency": "USD", "amount": "0.00"},
				"rothContributionsThisYear":        object{"currency": "USD", "amount": "0.00"},
				"priorRolloversThisYear":           object{"currency": "USD", "amount": "0.00"},
				"priorLifetimeRollovers":           object{"currency": "USD", "amount": "0.00"},
			},
		},
		"hsaStrategy": object{
			"startYear":                      2026,
			"ownerAge":                       45,
			"horizonYears":                   10,
			"state":                          "TX",
			"coverage":                       "self_only",
			"openingHsaBalance":              object{"currency": "USD", "amount": "10000.00"},
			"existingUnreimbursedReceipts":   object{"currency": "USD", "amount": "0.00"},
			"annualEmployerContribution":     object{"currency": "USD", "amount": "0.00"},
			"annualEmployeeContribution":     object{"currency": "USD", "amount": "0.00"},
			"annualQualifiedMedicalExpenses": object{"currency": "USD", "amount": "2000.00"},
			"annualMedicalExpenseGrowthRate": 0.0,
			"hsaAnnualReturn":                0.07,
			"alternativeAnnualReturn":        0.07,
			"alternativeAnnualYieldRate":     0.02,
			"alternativeYieldTaxKind":        "qualified_dividend",
			"currentOrdinaryMarginalRate":    0.24,
			"longTermCapitalGainsRate":       0.15,
			"terminalWithdrawalKind":         "qualified_medical",
		},
		"healthcareBridge": object{
			"coverageStartMonth": "2026-01",
			"medicareStartMonth": "2027-01",
			"state":              "CA",
			"householdSize":      1,
			"filingStatus":       "single",
			"ordinaryIncome":     object{"currency": "USD", "amount": "45000.00"},
			"marketplace": object{
				"monthlyEnrollmentPremium": object{"currency": "USD", "amount": "1221.30"},
				"monthlyBenchmarkPremium":  object{"currency": "USD", "amount": "1221.30"},
				"eligibility":              "eligible_federal_coverage",
			},
			"cobra": object{
				"monthlyPremium": object{"currency": "USD", "amount": "800.00"},
				"months":         12,
			},
			"cashFlow": object{
				"openingCash":         object{"currency": "USD", "amount": "5000.00"},
				"annualOtherSpending": object{"currency": "USD", "amount": "0.00"},
			},
		},
		"householdRisk": object{
			"netWorthOverrideUsd":      object{"currency": "USD", "amount": "1500000.00"},
			"annualHouseholdIncomeUsd": object{"currency": "USD", "amount": "180000.00"},
			"liquidCashOverrideUsd":    object{"currency": "USD", "amount": "20000.00"},
			"baselineMonthlySpendUsd":  object{"currency": "USD", "amount": "5000.00"},
		},
	})
	if err := h.validateRequest("household-opportunity-brief", object{"asOf": "2026-06-15", "extra": true}); err == nil {
		t.Fatal("schema accepted unknown field in household-opportunity-brief request")
	}
	if err := h.validateRequest("household-opportunity-brief", object{"asOf": "2026-06-15", "householdRisk": object{"asOf": "2026-06-15"}}); err == nil {
		t.Fatal("schema accepted asOf inside household-opportunity-brief householdRisk")
	}
	if err := h.validateRequest("household-opportunity-brief", object{"asOf": "2026-06-15", "householdRisk": object{"targetRunwayMonths": 0}}); err == nil {
		t.Fatal("schema accepted out-of-range targetRunwayMonths in household-opportunity-brief householdRisk")
	}
	if err := h.validateRequest("household-opportunity-brief", object{"asOf": "2026-06-15", "scenario": "   "}); err == nil {
		t.Fatal("schema accepted whitespace-only scenario in household-opportunity-brief request")
	}
	if err := h.validateRequest("household-opportunity-brief", object{
		"asOf": "2026-06-15",
		"mortgageRefinance": object{
			"loanId":                 "home-mtg",
			"currentBalance":         object{"currency": "USD", "amount": "300000.00"},
			"currentAnnualRate":      0.07,
			"currentRemainingMonths": 336,
			"newAnnualRate":          0.055,
			"newTermMonths":          360,
			"closingCostMode":        "upfront_cash",
			"closingCosts":           object{"currency": "USD", "amount": "4000.00"},
			"horizonMonths":          60,
		},
	}); err == nil {
		t.Fatal("schema accepted both loanId and currentBalance in household-opportunity-brief mortgageRefinance")
	}
	h.run("household-opportunity-brief", object{
		"asOf":     "2026-06-15",
		"scenario": "base",
		"debtPayoff": object{
			"extraMonthlyPayment": object{"currency": "USD", "amount": "100.00"},
		},
		"mortgageRefinance": object{
			"newAnnualRate":   0.055,
			"newTermMonths":   360,
			"closingCostMode": "upfront_cash",
			"closingCosts":    object{"currency": "USD", "amount": "4000.00"},
			"newPMI":          object{"monthly": object{"currency": "USD", "amount": "0.00"}, "months": 0},
			"horizonMonths":   60,
		},
		"education529": object{
			"years": []any{},
		},
	})

	h.run("review", object{"scenario": "base", "asOf": "2024-02-29"})
	months := object{"scenario": "base", "months": 2}
	h.run("saved-forecast", months)
	h.run("saved-forecast-summary", months)
	h.run("saved-backtest", object{"scenario": "base", "months": 12})
	if err := h.validateRequest("saved-backtest", object{"scenario": "base", "months": 12, "extra": true}); err == nil {
		t.Fatal("schema accepted unknown field in saved-backtest request")
	}
	h.run("saved-spending-paths", object{"scenario": "base", "months": 12, "seed": 42, "pathCount": 4})
	h.run("saved-spending-paths", object{"scenario": "base", "months": 12, "seed": 42, "pathCount": 4, "spendingPolicy": object{"kind": "percent_of_portfolio", "withdrawalRate": 0.04}})
	receipt := h.run("saved-forecast-receipt", months)
	h.run("replay-forecast", receipt)

	fork := h.run("fork-scenario", object{"source": "base", "target": "alt", "revision": link["revision"]}).(object)
	edit := h.run("edit-scenario", object{"scenario": "alt", "revision": fork["revision"], "path": "stocks.annualAppreciationRate", "value": 0.02}).(object)
	h.run("compare-scenarios", object{"baseline": "base", "alternative": "alt", "months": 2})
	h.run("archive-scenario", object{"scenario": "alt", "revision": edit["revision"]})

	h.run("save-quotes", object{"items": []object{{"symbol": "DEMO", "price": object{"currency": "USD", "amount": "40.00"}, "asOf": "2026-02-06T21:00:00Z", "source": "synthetic"}}})
	stateWithQuotes := h.run("household-state", object{}).(object)
	if got, ok := stateWithQuotes["latestQuoteAsOf"].(string); !ok || got == "" {
		t.Fatalf("household-state missing latestQuoteAsOf after save-quotes: %+v", stateWithQuotes)
	}
}
