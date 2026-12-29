package cli_test

import (
	"encoding/json"
	"os"
)

func init() {
	registerOperationContractSuite("forecast", runForecastOperationContracts)
}

func runForecastOperationContracts(h *contractHarness) {
	t := h.t
	type object = contractObject
	example := h.example
	plan := h.plan
	usd := h.usd

	h.run("forecast", plan)
	h.run("forecast", example)
	exceptionFile, err := os.ReadFile("../examples/roth-exception-home-seasoned.json")
	if err != nil {
		t.Fatal(err)
	}
	h.run("forecast", h.decode(exceptionFile))
	h.run("replay-forecast", h.examples["replay-forecast"])

	v := h.run("validate-forecast", example).(object)
	if notes, ok := v["notes"].([]any); !ok || len(notes) != 0 {
		t.Fatal(v)
	}
	casePlan := h.decode(h.mustCommand("", "ops", "example", "retire-and-buy")).(object)
	h.run("validate-forecast", casePlan)
	careRequest := h.decode(h.mustCommand("", "ops", "example")).(object)
	careRequest["plan"].(object)["longTermCare"] = object{"currentAge": 40, "probabilityNeedCare": 0.4}
	care := h.run("validate-forecast", careRequest).(object)
	notes := care["notes"].([]any)
	if len(notes) != 1 {
		t.Fatal(care)
	}
	note := notes[0].(object)
	if note["field"] != "longTermCare.probabilityNeedCare" || note["calculator"] != "long-term-care" || note["code"] != "specified_care_episode" {
		t.Fatal(note)
	}

	h.run("forecast-summary", example)
	h.run("compare-plans", object{"baseline": plan, "alternative": plan})
	historyFixture, err := os.ReadFile("../examples/household-historical.json")
	if err != nil {
		t.Fatal(err)
	}
	h.run("compare-plans", h.decode(historyFixture))

	h.run("simulate-spending-paths", object{"startingBalance": object{"currency": "USD", "amount": "180.00"}, "withdrawals": []any{object{"currency": "USD", "amount": "90.00"}}, "pathCount": 1, "seed": 0})
	h.run("simulate-spending-paths", object{"startingBalance": object{"currency": "USD", "amount": "120000.00"}, "withdrawals": []any{object{"currency": "USD", "amount": "500.00"}}, "pathCount": 1, "seed": 0, "spendingPolicy": object{"kind": "vpw", "vpwReturn": 0.05}})

	inhComplete := h.run("compare-inherited-ira", h.examples["compare-inherited-ira"]).(object)
	h.run("compare-inherited-ira", object{
		"accountType":          "roth",
		"priorDecemberBalance": object{"currency": "USD", "amount": "100000.00"},
		"ownerBirthDate":       "1955-06-15",
		"ownerDeathDate":       "2025-07-01",
		"beneficiaryBirthDate": "1985-06-15",
		"beneficiaryClass":     "non_edb",
	})
	h.run("compare-inherited-ira", object{
		"accountType":          "traditional",
		"priorDecemberBalance": object{"currency": "USD", "amount": "69000.00"},
		"ownerBirthDate":       "1975-06-15",
		"ownerDeathDate":       "2025-07-01",
		"beneficiaryBirthDate": "2010-06-15",
		"beneficiaryClass":     "minor_child",
	})
	inhUnsupported := h.run("compare-inherited-ira", object{
		"accountType":          "traditional",
		"priorDecemberBalance": object{"currency": "USD", "amount": "100000.00"},
		"ownerBirthDate":       "1945-06-15",
		"ownerDeathDate":       "2019-12-31",
		"beneficiaryClass":     "trust",
	}).(object)
	inhUnsupported["ruleSummary"] = inhComplete["ruleSummary"]
	if err := h.validateResult("compare-inherited-ira", inhUnsupported); err == nil {
		t.Fatal("schema accepted unsupported inherited IRA result with ruleSummary")
	}
	delete(inhUnsupported, "ruleSummary")
	inhUnsupported["schedules"] = inhComplete["schedules"]
	if err := h.validateResult("compare-inherited-ira", inhUnsupported); err == nil {
		t.Fatal("schema accepted unsupported inherited IRA result with schedules")
	}
	inhUnsupported["schedules"] = []any{}
	inhUnsupported["unsupportedElections"] = []any{}
	if err := h.validateResult("compare-inherited-ira", inhUnsupported); err == nil {
		t.Fatal("schema accepted unsupported inherited IRA result with empty unsupportedElections")
	}
	delete(inhComplete, "ruleSummary")
	if err := h.validateResult("compare-inherited-ira", inhComplete); err == nil {
		t.Fatal("schema accepted complete inherited IRA result without ruleSummary")
	}
	for _, badInhReq := range []object{
		{"ownerBirthDate": "1952-06-15", "ownerDeathDate": "2026-04-01", "beneficiaryClass": "non_edb"},
		{"accountId": "traditional", "priorDecemberBalance": object{"currency": "USD", "amount": "100.00"}, "ownerBirthDate": "1952-06-15", "ownerDeathDate": "2026-04-01", "beneficiaryClass": "non_edb"},
		{"accountType": "traditional", "priorDecemberBalance": object{"currency": "USD", "amount": "-1.00"}, "ownerBirthDate": "1952-06-15", "ownerDeathDate": "2026-04-01", "beneficiaryClass": "non_edb"},
	} {
		if err := h.validateRequest("compare-inherited-ira", badInhReq); err == nil {
			t.Fatalf("schema accepted invalid inherited IRA request: %+v", badInhReq)
		}
	}

	h.run("compare-rmd-schedule", h.examples["compare-rmd-schedule"])
	h.run("compare-rmd-schedule", object{
		"owners": []any{
			object{"id": "spouse-a", "birthDate": "1953-01-02"},
			object{"id": "spouse-b", "birthDate": "1960-01-01"},
		},
		"firstCalendarYear": 2026,
		"years":             1,
		"accounts": []any{
			object{
				"id":                   "ira-a",
				"ownerId":              "spouse-a",
				"type":                 "traditional_ira",
				"priorDecemberBalance": object{"currency": "USD", "amount": "265000.00"},
			},
			object{
				"id":                   "ira-b",
				"ownerId":              "spouse-b",
				"type":                 "traditional_ira",
				"priorDecemberBalance": object{"currency": "USD", "amount": "246000.00"},
			},
		},
		"qcdElections": []any{
			object{
				"accountId":     "ira-a",
				"date":          "2026-03-01",
				"amount":        object{"currency": "USD", "amount": "4000.00"},
				"qualification": "direct_eligible_charity_no_offset",
			},
		},
	})
	h.run("compare-rmd-schedule", object{
		"ownerBirthDate":    "1953-01-02",
		"firstCalendarYear": 2026,
		"years":             2,
		"deferFirstRmd":     true,
		"accounts": []any{
			object{
				"id":                   "ira",
				"type":                 "traditional_ira",
				"priorDecemberBalance": object{"currency": "USD", "amount": "265000.00"},
			},
		},
		"actualDistributions": []any{
			object{
				"accountId":    "ira",
				"calendarYear": 2027,
				"amount":       object{"currency": "USD", "amount": "15000.00"},
			},
		},
	})
	rmdComplete := h.run("compare-rmd-schedule", object{
		"ownerBirthDate":    "1951-06-15",
		"firstCalendarYear": 2026,
		"years":             1,
		"accounts": []any{
			object{
				"id":                   "ira",
				"type":                 "traditional_ira",
				"priorDecemberBalance": object{"currency": "USD", "amount": "283000.00"},
				"soleSpouseBirthDate":  "1966-06-15",
			},
		},
	}).(object)
	rmdUnsupported := h.run("compare-rmd-schedule", object{
		"ownerBirthDate":    "1953-01-02",
		"firstCalendarYear": 2026,
		"years":             2,
		"accounts": []any{
			object{
				"id":                   "ira",
				"type":                 "traditional_ira",
				"priorDecemberBalance": object{"currency": "USD", "amount": "265000.00"},
			},
		},
		"qcdElections": []any{
			object{
				"accountId":     "ira",
				"date":          "2027-01-15",
				"amount":        object{"currency": "USD", "amount": "4000.00"},
				"qualification": "direct_eligible_charity_no_offset",
			},
		},
		"specialCircumstances": []any{"first_year_april_deferral"},
	}).(object)
	rmdUnsupported["totals"] = rmdComplete["totals"]
	if err := h.validateResult("compare-rmd-schedule", rmdUnsupported); err == nil {
		t.Fatal("schema accepted unsupported RMD schedule result with totals")
	}
	delete(rmdUnsupported, "totals")
	rmdUnsupported["rows"] = rmdComplete["rows"]
	if err := h.validateResult("compare-rmd-schedule", rmdUnsupported); err == nil {
		t.Fatal("schema accepted unsupported RMD schedule result with non-empty rows")
	}
	rmdUnsupported["rows"] = []any{}
	rmdUnsupported["unsupportedElections"] = []any{}
	if err := h.validateResult("compare-rmd-schedule", rmdUnsupported); err == nil {
		t.Fatal("schema accepted unsupported RMD schedule result with empty unsupportedElections")
	}
	rmdCompleteWithUnsup := object{
		"status":               rmdComplete["status"],
		"rows":                 rmdComplete["rows"],
		"totals":               rmdComplete["totals"],
		"unsupportedElections": []any{object{"code": "qcd_year_unsupported", "pointer": "/qcdElections/0/date", "message": "unsupported"}},
	}
	if err := h.validateResult("compare-rmd-schedule", rmdCompleteWithUnsup); err == nil {
		t.Fatal("schema accepted complete RMD schedule result with unsupportedElections")
	}
	delete(rmdComplete, "totals")
	if err := h.validateResult("compare-rmd-schedule", rmdComplete); err == nil {
		t.Fatal("schema accepted complete RMD schedule result without totals")
	}
	for _, validRMDReq := range []object{
		{"scenarioId": "retire", "firstCalendarYear": 2026, "years": 2},
		{"scenarioId": "retire", "ownerId": "Juniper", "includeSavedQcds": false, "firstCalendarYear": 2026, "years": 1},
		{"ownerBirthDate": "1953-01-02", "firstCalendarYear": 2026, "years": 2, "accountIds": []any{"ira-main"}},
		{"owners": []any{object{"id": "Juniper", "birthDate": "1953-01-02"}, object{"id": "Rowan", "birthDate": "1960-01-01"}}, "firstCalendarYear": 2026, "years": 2, "accountIds": []any{"ira-juniper", "ira-rowan"}},
		{"owners": []any{object{"id": "Juniper", "birthDate": "1953-01-02"}, object{"id": "Rowan", "birthDate": "1960-01-01"}}, "firstCalendarYear": 2026, "years": 1, "accounts": []any{object{"id": "ira-j", "ownerId": "Juniper", "type": "traditional_ira", "priorDecemberBalance": object{"currency": "USD", "amount": "1000.00"}}}},
		{"scenarioId": "retire", "accountIds": []any{"ira-main"}, "firstCalendarYear": 2026, "years": 1, "accounts": []any{object{"id": "extra-ira", "type": "traditional_ira", "priorDecemberBalance": object{"currency": "USD", "amount": "1000.00"}}}},
	} {
		if err := h.validateRequest("compare-rmd-schedule", validRMDReq); err != nil {
			t.Fatalf("schema rejected valid RMD schedule request %+v: %v", validRMDReq, err)
		}
	}
	for _, badRMDReq := range []object{
		{"firstCalendarYear": 2026, "years": 1},
		{"ownerBirthDate": "1953-01-02", "firstCalendarYear": 2026, "years": 1},
		{"accountIds": []any{"ira-main"}, "firstCalendarYear": 2026, "years": 1},
		{"ownerBirthDate": "1953-01-02", "firstCalendarYear": 2026, "years": 1, "accountIds": []any{"ira-main"}, "includeSavedQcds": true},
		{"ownerBirthDate": "1953-01-02", "firstCalendarYear": 2026, "years": 1, "accountIds": []any{}},
		{"ownerBirthDate": "1953-01-02", "firstCalendarYear": 2026, "years": 1, "accounts": []any{}},
		{"scenarioId": "", "firstCalendarYear": 2026, "years": 1},
		{"ownerBirthDate": "1953-01-02", "firstCalendarYear": 2026, "years": 1, "accountIds": []any{"ira-main", "ira-main"}},
		{"owners": []any{}, "firstCalendarYear": 2026, "years": 1, "accounts": []any{object{"id": "ira", "type": "traditional_ira", "priorDecemberBalance": object{"currency": "USD", "amount": "1000.00"}}}},
		{"ownerBirthDate": "1953-01-02", "owners": []any{object{"id": "Juniper", "birthDate": "1953-01-02"}}, "firstCalendarYear": 2026, "years": 1, "accounts": []any{object{"id": "ira", "ownerId": "Juniper", "type": "traditional_ira", "priorDecemberBalance": object{"currency": "USD", "amount": "1000.00"}}}},
		{"scenarioId": "retire", "ownerId": "Juniper", "owners": []any{object{"id": "Juniper", "birthDate": "1953-01-02"}}, "firstCalendarYear": 2026, "years": 1},
	} {
		if err := h.validateRequest("compare-rmd-schedule", badRMDReq); err == nil {
			t.Fatalf("schema accepted invalid RMD schedule request: %+v", badRMDReq)
		}
	}

	eduComplete := h.run("compare-529-funding", h.examples["compare-529-funding"]).(object)
	var eduReqMissing, eduReqUnsupported, eduReqNoRate object
	if err := json.Unmarshal(h.examples["compare-529-funding"].(json.RawMessage), &eduReqMissing); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(h.examples["compare-529-funding"].(json.RawMessage), &eduReqUnsupported); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(h.examples["compare-529-funding"].(json.RawMessage), &eduReqNoRate); err != nil {
		t.Fatal(err)
	}
	delete(eduReqMissing, "ordinaryFederalRateBps")
	eduInsufficient := h.run("compare-529-funding", eduReqMissing).(object)
	eduReqUnsupported["requiredTreatments"] = []any{"state_tax_recapture"}
	eduUnsupported := h.run("compare-529-funding", eduReqUnsupported).(object)
	if eduComplete["status"] != "complete" || eduInsufficient["status"] != "insufficient_input" || eduUnsupported["status"] != "unsupported" {
		t.Fatalf("unexpected compare-529-funding statuses: %v / %v / %v", eduComplete["status"], eduInsufficient["status"], eduUnsupported["status"])
	}
	eduComplete["issues"] = eduInsufficient["issues"]
	if err := h.validateResult("compare-529-funding", eduComplete); err == nil {
		t.Fatal("schema accepted complete compare-529-funding result with issues")
	}
	eduUnsupported["issues"] = []any{}
	if err := h.validateResult("compare-529-funding", eduUnsupported); err == nil {
		t.Fatal("schema accepted unsupported compare-529-funding result without issues")
	}
	delete(eduReqNoRate, "annualReturnBps")
	if err := h.validateRequest("compare-529-funding", eduReqNoRate); err == nil {
		t.Fatal("schema accepted nonempty compare-529-funding years without annualReturnBps")
	}
	for _, validEduReq := range []object{
		{"accountId": "edu-529", "years": []any{}},
		{"accountId": "edu-529", "asOf": "2026-07-01", "openingBalance": object{"currency": "USD", "amount": "0.00"}, "openingBasis": object{"currency": "USD", "amount": "0.00"}, "years": []any{}},
		{"asOf": "2026-07-01", "openingBalance": object{"currency": "USD", "amount": "100.00"}, "years": []any{}},
	} {
		if err := h.validateRequest("compare-529-funding", validEduReq); err != nil {
			t.Fatalf("schema rejected valid compare-529-funding request %+v: %v", validEduReq, err)
		}
	}
	for _, badEduReq := range []object{
		{"years": []any{}},
		{"asOf": "2026-07-01", "years": []any{}},
		{"openingBalance": object{"currency": "USD", "amount": "100.00"}, "years": []any{}},
		{"accountId": "", "years": []any{}},
		{"accountId": "   ", "years": []any{}},
	} {
		if err := h.validateRequest("compare-529-funding", badEduReq); err == nil {
			t.Fatalf("schema accepted invalid compare-529-funding request: %+v", badEduReq)
		}
	}
	eduWithAccount := h.run("compare-529-funding", h.examples["compare-529-funding"]).(object)
	eduWithAccount["account"] = object{
		"accountId":                    "edu-529",
		"revision":                     "1",
		"asOf":                         "2025-07-01",
		"statementAsOf":                "2025-07-01",
		"balanceSource":                "account",
		"basisSource":                  "statement",
		"openedOnSource":               "account",
		"basisAnchorDate":              "2025-07-01",
		"beneficiary":                  "Alex",
		"siblingBeneficiaryAccountIds": []any{"edu-529-b"},
		"sharedBeneficiaryWarning":     "Beneficiary \"Alex\" is shared with sibling 529 account(s) [edu-529-b].",
	}
	if err := h.validateResult("compare-529-funding", eduWithAccount); err != nil {
		t.Fatalf("schema rejected valid compare-529-funding result with account provenance: %v", err)
	}
	for _, badAcct := range []object{
		{"accountId": "edu-529", "revision": "", "asOf": "2025-07-01", "balanceSource": "account", "basisSource": "statement", "openedOnSource": "account"},
		{"accountId": "edu-529", "revision": 1, "asOf": "2025-07-01", "balanceSource": "account", "basisSource": "statement", "openedOnSource": "account"},
		{"accountId": "edu-529", "revision": "1", "asOf": "2025-07-01", "balanceSource": "invalid", "basisSource": "statement", "openedOnSource": "account"},
		{"accountId": "edu-529", "revision": "1", "asOf": "2025-07-01", "balanceSource": "account", "basisSource": "inferred", "openedOnSource": "account"},
		{"accountId": "edu-529", "revision": "1", "asOf": "2025-07-01", "balanceSource": "account", "basisSource": "statement", "openedOnSource": "guessed"},
		{"accountId": "edu-529", "revision": "1", "asOf": "2025-07-01", "balanceSource": "account", "basisSource": "statement", "openedOnSource": "account", "beneficiary": "   "},
		{"accountId": "edu-529", "revision": "1", "asOf": "2025-07-01", "balanceSource": "account", "basisSource": "statement", "openedOnSource": "account", "siblingBeneficiaryAccountIds": []any{}},
		{"accountId": "edu-529", "revision": "1", "asOf": "2025-07-01", "balanceSource": "account", "basisSource": "statement", "openedOnSource": "account", "sharedBeneficiaryWarning": ""},
	} {
		eduWithAccount["account"] = badAcct
		if err := h.validateResult("compare-529-funding", eduWithAccount); err == nil {
			t.Fatalf("schema accepted invalid compare-529-funding account provenance: %+v", badAcct)
		}
	}
	var eduReqMultiHybrid object
	if err := json.Unmarshal(h.examples["compare-529-funding"].(json.RawMessage), &eduReqMultiHybrid); err != nil {
		t.Fatal(err)
	}
	eduReqMultiHybrid["asOf"] = "2026-07-01"
	eduReqMultiHybrid["openingBalance"] = object{"currency": "USD", "amount": "50000.00"}
	eduReqMultiHybrid["openingBasis"] = object{"currency": "USD", "amount": "30000.00"}
	eduReqMultiHybrid["years"] = []any{}
	eduReqMultiHybrid["hybridLiquidation"] = true
	eduReqMultiHybrid["liquidationPenaltyWaiverAmount"] = object{"currency": "USD", "amount": "5000.00"}
	eduReqMultiHybrid["rollover"].(object)["seasonedBalance"] = object{"currency": "USD", "amount": "50000.00"}
	eduReqMultiHybrid["rollover"].(object)["scheduleYears"] = 5
	eduMultiHybridRes := h.run("compare-529-funding", eduReqMultiHybrid).(object)
	if eduMultiHybridRes["status"] != "complete" || eduMultiHybridRes["hybridLiquidation"] == nil {
		t.Fatalf("unexpected multi-year hybrid result: %+v", eduMultiHybridRes)
	}
	if err := h.validateResult("compare-529-funding", eduMultiHybridRes); err != nil {
		t.Fatalf("schema rejected valid multi-year hybrid compare-529-funding result: %v", err)
	}
	for _, badMultiReq := range []object{
		{"asOf": "2026-07-01", "openingBalance": object{"currency": "USD", "amount": "100.00"}, "years": []any{}, "rollover": object{"scheduleYears": 0}},
		{"asOf": "2026-07-01", "openingBalance": object{"currency": "USD", "amount": "100.00"}, "years": []any{}, "rollover": object{"scheduleYears": 11}},
		{"asOf": "2026-07-01", "openingBalance": object{"currency": "USD", "amount": "100.00"}, "years": []any{}, "liquidationPenaltyWaiverAmount": object{"currency": "USD", "amount": "-1.00"}},
	} {
		if err := h.validateRequest("compare-529-funding", badMultiReq); err == nil {
			t.Fatalf("schema accepted invalid multi-year/waiver compare-529-funding request: %+v", badMultiReq)
		}
	}
	eduMultiHybridRes["rollover"].(object)["schedule"].([]any)[0].(object)["limitBasis"] = "invalid_basis"
	if err := h.validateResult("compare-529-funding", eduMultiHybridRes); err == nil {
		t.Fatal("schema accepted invalid rollover schedule limitBasis")
	}
	eduWithCaps := h.run("compare-529-funding", object{
		"asOf":                               "2024-07-01",
		"openingBalance":                     object{"currency": "USD", "amount": "50000.00"},
		"openingBasis":                       object{"currency": "USD", "amount": "40000.00"},
		"annualReturnBps":                    0,
		"tuitionInflationBps":                0,
		"priorLifetimeStudentLoanRepayments": object{"currency": "USD", "amount": "2000.00"},
		"years": []any{
			object{
				"contribution":                 object{"currency": "USD", "amount": "0.00"},
				"qualifiedExpenseAtAsOfPrices": object{"currency": "USD", "amount": "0.00"},
				"k12ExpenseAtAsOfPrices":       object{"currency": "USD", "amount": "12000.00"},
				"studentLoanRepayment":         object{"currency": "USD", "amount": "5000.00"},
			},
			object{
				"contribution":                 object{"currency": "USD", "amount": "0.00"},
				"qualifiedExpenseAtAsOfPrices": object{"currency": "USD", "amount": "0.00"},
				"k12ExpenseAtAsOfPrices":       object{"currency": "USD", "amount": "22000.00"},
				"studentLoanRepayment":         object{"currency": "USD", "amount": "4500.00"},
			},
		},
		"ordinaryFederalRateBps": 2200,
		"rollover":               object{"seasonedBalance": object{"currency": "USD", "amount": "0.00"}},
	}).(object)
	if eduWithCaps["status"] != "complete" || eduWithCaps["capSummary"] == nil {
		t.Fatalf("expected complete compare-529-funding result with capSummary, got %+v", eduWithCaps)
	}

	sfComplete := h.run("plan-529-superfunding", h.examples["plan-529-superfunding"]).(object)
	sfMarried := h.run("plan-529-superfunding", object{
		"taxYear":                    2026,
		"giftSplitting":              true,
		"contributionPerBeneficiary": object{"currency": "USD", "amount": "190000.00"},
		"beneficiaryCount":           2,
	}).(object)
	sfUnsupported := h.run("plan-529-superfunding", object{
		"taxYear":                    2027,
		"contributionPerBeneficiary": object{"currency": "USD", "amount": "95000.00"},
	}).(object)
	if sfComplete["status"] != "complete" || sfMarried["status"] != "complete" || sfUnsupported["status"] != "unsupported" {
		t.Fatalf("unexpected plan-529-superfunding statuses: %v / %v / %v", sfComplete["status"], sfMarried["status"], sfUnsupported["status"])
	}
	sfComplete["issues"] = sfUnsupported["issues"]
	if err := h.validateResult("plan-529-superfunding", sfComplete); err == nil {
		t.Fatal("schema accepted complete plan-529-superfunding result with issues")
	}
	sfUnsupported["issues"] = []any{}
	if err := h.validateResult("plan-529-superfunding", sfUnsupported); err == nil {
		t.Fatal("schema accepted unsupported plan-529-superfunding result without issues")
	}
	for _, badSFReq := range []object{
		{"contributionPerBeneficiary": object{"currency": "USD", "amount": "95000.00"}},
		{"taxYear": 2026, "beneficiaryCount": 0, "contributionPerBeneficiary": object{"currency": "USD", "amount": "95000.00"}},
		{"taxYear": 2026, "contributionPerBeneficiary": object{"currency": "USD", "amount": "-1.00"}},
	} {
		if err := h.validateRequest("plan-529-superfunding", badSFReq); err == nil {
			t.Fatalf("schema accepted invalid plan-529-superfunding request: %+v", badSFReq)
		}
	}

	hsaComplete := h.run("compare-hsa-strategy", h.examples["compare-hsa-strategy"]).(object)
	hbComplete := h.run("compare-healthcare-bridge", h.examples["compare-healthcare-bridge"]).(object)
	var hbReqNoCobra, hbReqInsuff, hbReqUnsupported object
	if err := json.Unmarshal(h.examples["compare-healthcare-bridge"].(json.RawMessage), &hbReqNoCobra); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(h.examples["compare-healthcare-bridge"].(json.RawMessage), &hbReqInsuff); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(h.examples["compare-healthcare-bridge"].(json.RawMessage), &hbReqUnsupported); err != nil {
		t.Fatal(err)
	}
	delete(hbReqNoCobra, "cobra")
	hbNoCobra := h.run("compare-healthcare-bridge", hbReqNoCobra).(object)
	delete(hbReqInsuff, "futureRulesPolicy")
	hbInsufficient := h.run("compare-healthcare-bridge", hbReqInsuff).(object)
	hbReqUnsupported["filingStatus"] = "married_separate"
	hbUnsupported := h.run("compare-healthcare-bridge", hbReqUnsupported).(object)
	if hbComplete["status"] != "complete" || hbNoCobra["status"] != "complete" ||
		hbInsufficient["status"] != "insufficient_input" || hbUnsupported["status"] != "unsupported" {
		t.Fatalf("unexpected compare-healthcare-bridge statuses: %v / %v / %v / %v",
			hbComplete["status"], hbNoCobra["status"], hbInsufficient["status"], hbUnsupported["status"])
	}
	if err := h.validateRequest("compare-healthcare-bridge", object{"scenario": "marketplace"}); err != nil {
		t.Fatalf("schema rejected valid saved scenario compare-healthcare-bridge request: %v", err)
	}
	if err := h.validateRequest("compare-healthcare-bridge", object{"state": "CA"}); err == nil {
		t.Fatal("schema accepted incomplete inline compare-healthcare-bridge request")
	}
	hbComplete["issues"] = hbInsufficient["issues"]
	if err := h.validateResult("compare-healthcare-bridge", hbComplete); err == nil {
		t.Fatal("schema accepted complete compare-healthcare-bridge result with issues")
	}
	hbUnsupported["magiSensitivity"] = hbNoCobra["magiSensitivity"]
	if err := h.validateResult("compare-healthcare-bridge", hbUnsupported); err == nil {
		t.Fatal("schema accepted unsupported compare-healthcare-bridge result with magiSensitivity")
	}
	hbInsufficient["issues"] = []any{}
	if err := h.validateResult("compare-healthcare-bridge", hbInsufficient); err == nil {
		t.Fatal("schema accepted insufficient_input compare-healthcare-bridge result without issues")
	}
	hbSplitAgeReq := object{
		"coverageStartMonth": "2026-01",
		"medicareStartMonth": "2027-01",
		"state":              "CA",
		"householdSize":      2,
		"filingStatus":       "married_joint",
		"ordinaryIncome":     object{"currency": "USD", "amount": "63450.00"},
		"marketplace": object{
			"monthlyEnrollmentPremium": object{"currency": "USD", "amount": "2200.00"},
			"monthlyBenchmarkPremium":  object{"currency": "USD", "amount": "2200.00"},
			"eligibility":              "eligible_federal_coverage",
		},
		"spouseTransition": object{
			"firstMedicareStartMonth": "2026-07",
			"postTransitionMarketplace": object{
				"monthlyEnrollmentPremium": object{"currency": "USD", "amount": "1100.00"},
				"monthlyBenchmarkPremium":  object{"currency": "USD", "amount": "1100.00"},
				"eligibility":              "eligible_federal_coverage",
			},
		},
		"requiredTreatments": []any{"couple_split_age_medicare"},
	}
	hbSplitAge := h.run("compare-healthcare-bridge", hbSplitAgeReq).(object)
	if hbSplitAge["status"] != "complete" {
		t.Fatalf("expected complete split-age compare-healthcare-bridge result, got %+v", hbSplitAge)
	}

	var hsaReqNullBE, hsaReqMissing, hsaReqUnsupported object
	if err := json.Unmarshal(h.examples["compare-hsa-strategy"].(json.RawMessage), &hsaReqNullBE); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(h.examples["compare-hsa-strategy"].(json.RawMessage), &hsaReqMissing); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(h.examples["compare-hsa-strategy"].(json.RawMessage), &hsaReqUnsupported); err != nil {
		t.Fatal(err)
	}
	hsaReqNullBE["hsaAnnualReturn"] = 0.005
	hsaNullBE := h.run("compare-hsa-strategy", hsaReqNullBE).(object)
	hsaReqMissing["terminalWithdrawalKind"] = "shoebox_then_nonqualified"
	hsaInsufficient := h.run("compare-hsa-strategy", hsaReqMissing).(object)
	hsaReqUnsupported["state"] = "CA"
	hsaUnsupported := h.run("compare-hsa-strategy", hsaReqUnsupported).(object)
	if hsaComplete["status"] != "complete" || hsaNullBE["status"] != "complete" || hsaNullBE["breakEvenYear"] != nil ||
		hsaInsufficient["status"] != "insufficient_input" || hsaUnsupported["status"] != "unsupported" {
		t.Fatalf("unexpected compare-hsa-strategy statuses: %v / %v (be=%v) / %v / %v",
			hsaComplete["status"], hsaNullBE["status"], hsaNullBE["breakEvenYear"], hsaInsufficient["status"], hsaUnsupported["status"])
	}
	// Validate saved hsaAccountId and saved scenario request shapes against schema.
	var hsaSavedAcctReq object
	if err := json.Unmarshal(h.examples["compare-hsa-strategy"].(json.RawMessage), &hsaSavedAcctReq); err != nil {
		t.Fatal(err)
	}
	delete(hsaSavedAcctReq, "openingHsaBalance")
	hsaSavedAcctReq["hsaAccountId"] = "main-hsa"
	if err := h.validateRequest("compare-hsa-strategy", hsaSavedAcctReq); err != nil {
		t.Fatalf("schema rejected valid saved hsaAccountId compare-hsa-strategy request: %v", err)
	}
	// Saved hsaAccountId request omitting existingUnreimbursedReceipts must also validate (auto-sums shoebox).
	var hsaSavedAcctOmitReceipts object
	if err := json.Unmarshal(h.examples["compare-hsa-strategy"].(json.RawMessage), &hsaSavedAcctOmitReceipts); err != nil {
		t.Fatal(err)
	}
	delete(hsaSavedAcctOmitReceipts, "openingHsaBalance")
	delete(hsaSavedAcctOmitReceipts, "existingUnreimbursedReceipts")
	hsaSavedAcctOmitReceipts["hsaAccountId"] = "main-hsa"
	if err := h.validateRequest("compare-hsa-strategy", hsaSavedAcctOmitReceipts); err != nil {
		t.Fatalf("schema rejected saved hsaAccountId compare-hsa-strategy request omitting existingUnreimbursedReceipts: %v", err)
	}
	hsaSavedAcctReq["openingHsaBalance"] = object{"currency": "USD", "amount": "10000.00"}
	if err := h.validateRequest("compare-hsa-strategy", hsaSavedAcctReq); err == nil {
		t.Fatal("schema accepted compare-hsa-strategy request with both hsaAccountId and openingHsaBalance without scenario")
	}
	hsaScenReq := object{
		"scenario":                     "hsa-base",
		"horizonYears":                 12,
		"existingUnreimbursedReceipts": object{"currency": "USD", "amount": "1500.00"},
		"alternativeAnnualReturn":      0.07,
		"alternativeAnnualYieldRate":   0.02,
		"alternativeYieldTaxKind":      "qualified_dividend",
		"longTermCapitalGainsRate":     0.15,
		"terminalWithdrawalKind":       "qualified_medical",
	}
	if err := h.validateRequest("compare-hsa-strategy", hsaScenReq); err != nil {
		t.Fatalf("schema rejected valid saved scenario compare-hsa-strategy request: %v", err)
	}
	if err := h.validateRequest("compare-hsa-strategy", object{"horizonYears": 10}); err == nil {
		t.Fatal("schema accepted incomplete inline compare-hsa-strategy request")
	}
	// Validate opt-in lastMonthRule and medicarePartAEffectiveMonth live results and schema bounds.
	var hsaLastMonthReq, hsaLookbackReq object
	if err := json.Unmarshal(h.examples["compare-hsa-strategy"].(json.RawMessage), &hsaLastMonthReq); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(h.examples["compare-hsa-strategy"].(json.RawMessage), &hsaLookbackReq); err != nil {
		t.Fatal(err)
	}
	hsaLastMonthReq["horizonYears"] = 2
	hsaLastMonthReq["coverage"] = "self_only"
	hsaLastMonthReq["firstYearEligibleMonths"] = 1
	hsaLastMonthReq["annualEmployeeContribution"] = object{"currency": "USD", "amount": "4400.00"}
	hsaLastMonthReq["contributionChannel"] = "direct_form_8889"
	hsaLastMonthReq["lastMonthRule"] = object{"eligibleDec1": true, "satisfiesTestingPeriod": false}
	hsaLastMonthReq["requiredTaxTreatments"] = []string{"last_month_rule"}
	hsaLastMonthRes := h.run("compare-hsa-strategy", hsaLastMonthReq).(object)
	if hsaLastMonthRes["status"] != "complete" {
		t.Fatalf("expected complete lastMonthRule compare-hsa-strategy result, got %+v", hsaLastMonthRes)
	}
	hsaLookbackReq["ownerAge"] = 66
	hsaLookbackReq["horizonYears"] = 2
	hsaLookbackReq["coverage"] = "self_only"
	hsaLookbackReq["medicareEnrollmentAge"] = 66
	hsaLookbackReq["medicarePartAEffectiveMonth"] = 10
	hsaLookbackReq["annualEmployeeContribution"] = object{"currency": "USD", "amount": "5400.00"}
	hsaLookbackReq["contributionChannel"] = "direct_form_8889"
	hsaLookbackReq["requiredTaxTreatments"] = []string{"medicare_retroactive_lookback"}
	hsaLookbackRes := h.run("compare-hsa-strategy", hsaLookbackReq).(object)
	if hsaLookbackRes["status"] != "complete" {
		t.Fatalf("expected complete medicarePartAEffectiveMonth compare-hsa-strategy result, got %+v", hsaLookbackRes)
	}
	hsaLastMonthReq["lastMonthRule"] = object{"eligibleDec1": true}
	if err := h.validateRequest("compare-hsa-strategy", hsaLastMonthReq); err == nil {
		t.Fatal("schema accepted lastMonthRule missing satisfiesTestingPeriod")
	}
	hsaLookbackReq["medicarePartAEffectiveMonth"] = 13
	if err := h.validateRequest("compare-hsa-strategy", hsaLookbackReq); err == nil {
		t.Fatal("schema accepted out-of-range medicarePartAEffectiveMonth 13")
	}
	// Negative result contract assertions.
	hsaComplete["issues"] = hsaInsufficient["issues"]
	if err := h.validateResult("compare-hsa-strategy", hsaComplete); err == nil {
		t.Fatal("schema accepted complete compare-hsa-strategy result with issues")
	}
	hsaUnsupported["netAdvantage"] = object{"currency": "USD", "amount": "0.00"}
	if err := h.validateResult("compare-hsa-strategy", hsaUnsupported); err == nil {
		t.Fatal("schema accepted unsupported compare-hsa-strategy result with comparative netAdvantage")
	}
	hsaInsufficient["issues"] = []any{}
	if err := h.validateResult("compare-hsa-strategy", hsaInsufficient); err == nil {
		t.Fatal("schema accepted insufficient_input compare-hsa-strategy result without issues")
	}

	rothComplete := h.run("compare-roth-conversions", h.examples["compare-roth-conversions"]).(object)
	var rothReqMissing, rothReqUnsupported object
	if err := json.Unmarshal(h.examples["compare-roth-conversions"].(json.RawMessage), &rothReqMissing); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(h.examples["compare-roth-conversions"].(json.RawMessage), &rothReqUnsupported); err != nil {
		t.Fatal(err)
	}
	delete(rothReqMissing["plan"].(object)["householdRmd"].(object)["accounts"].([]any)[0].(object), "openingNondeductibleBasis")
	rothInsufficient := h.run("compare-roth-conversions", rothReqMissing).(object)
	rothReqUnsupported["requiredTaxTreatments"] = []any{"state_tax"}
	rothUnsupported := h.run("compare-roth-conversions", rothReqUnsupported).(object)
	if rothComplete["status"] != "complete" || rothInsufficient["status"] != "insufficient_input" || rothUnsupported["status"] != "unsupported" {
		t.Fatalf("unexpected compare-roth-conversions statuses: %v / %v / %v", rothComplete["status"], rothInsufficient["status"], rothUnsupported["status"])
	}
	rothUnsupported["candidates"] = []any{rothComplete["candidates"].([]any)[0]}
	if err := h.validateResult("compare-roth-conversions", rothUnsupported); err == nil {
		t.Fatal("schema accepted unsupported compare-roth-conversions result with candidates")
	}
	rothComplete["issues"] = rothInsufficient["issues"]
	if err := h.validateResult("compare-roth-conversions", rothComplete); err == nil {
		t.Fatal("schema accepted complete compare-roth-conversions result with issues")
	}
	// Validate scenario-only request, saved accountIds/expectedRevisions, and exclusivity rules.
	rothScenReq := object{"scenario": "baseline", "sourceId": "traditional", "destinationId": "roth", "month": 1}
	if err := h.validateRequest("compare-roth-conversions", rothScenReq); err != nil {
		t.Fatalf("schema rejected valid scenario-only compare-roth-conversions request: %v", err)
	}
	rothScenAcctReq := object{
		"scenario":            "baseline",
		"accountIds":          []any{"traditional", "roth"},
		"expectedRevisions":   object{"traditional": "1", "roth": "2"},
		"sourceId":            "traditional",
		"destinationId":       "roth",
		"month":               1,
		"preferentialIncome":  object{"currency": "USD", "amount": "20000.00"},
		"netInvestmentIncome": object{"currency": "USD", "amount": "20000.00"},
	}
	if err := h.validateRequest("compare-roth-conversions", rothScenAcctReq); err != nil {
		t.Fatalf("schema rejected valid scenario+accountIds+expectedRevisions+LTCG/NIIT compare-roth-conversions request: %v", err)
	}
	var rothOptInReq object
	if err := json.Unmarshal(h.examples["compare-roth-conversions"].(json.RawMessage), &rothOptInReq); err != nil {
		t.Fatal(err)
	}
	rothOptInReq["preferentialIncome"] = object{"currency": "USD", "amount": "20000.00"}
	rothOptInReq["netInvestmentIncome"] = object{"currency": "USD", "amount": "20000.00"}
	rothOptInRes := h.run("compare-roth-conversions", rothOptInReq).(object)
	if rothOptInRes["status"] != "complete" {
		t.Fatalf("unexpected opt-in compare-roth-conversions status: %v", rothOptInRes["status"])
	}
	if err := h.validateResult("compare-roth-conversions", rothOptInRes); err != nil {
		t.Fatalf("schema rejected opt-in LTCG/NIIT compare-roth-conversions result: %v", err)
	}
	badUnexec := object{
		"amount":       object{"currency": "USD", "amount": "10000.00"},
		"reasons":      []any{"caller"},
		"status":       "cash_limited",
		"deltaNiitTax": object{"currency": "USD", "amount": "190.00"},
	}
	rothBadUnexec := object{
		"status":       rothOptInRes["status"],
		"incomeYear":   rothOptInRes["incomeYear"],
		"months":       rothOptInRes["months"],
		"rulesVersion": rothOptInRes["rulesVersion"],
		"issues":       []any{},
		"exclusions":   rothOptInRes["exclusions"],
		"thresholds":   rothOptInRes["thresholds"],
		"candidates":   []any{badUnexec},
	}
	if err := h.validateResult("compare-roth-conversions", rothBadUnexec); err == nil {
		t.Fatal("schema accepted cash_limited compare-roth-conversions candidate with deltaNiitTax")
	}
	var rothBothReq, rothPlanAccts, rothPlanRevs, rothNegPref, rothNegNIIT object
	for _, dst := range []*object{&rothBothReq, &rothPlanAccts, &rothPlanRevs, &rothNegPref, &rothNegNIIT} {
		if err := json.Unmarshal(h.examples["compare-roth-conversions"].(json.RawMessage), dst); err != nil {
			t.Fatal(err)
		}
	}
	rothBothReq["scenario"] = "baseline"
	rothPlanAccts["accountIds"] = []any{"traditional"}
	rothPlanRevs["expectedRevisions"] = object{"traditional": "1"}
	rothNegPref["preferentialIncome"] = object{"currency": "USD", "amount": "-0.01"}
	rothNegNIIT["netInvestmentIncome"] = object{"currency": "USD", "amount": "-0.01"}
	for _, bad := range []struct {
		name string
		req  object
	}{
		{"both scenario and plan", rothBothReq},
		{"neither scenario nor plan", object{"sourceId": "traditional", "destinationId": "roth", "month": 1}},
		{"plan with accountIds", rothPlanAccts},
		{"plan with expectedRevisions", rothPlanRevs},
		{"scenario with expectedRevisions without accountIds", object{"scenario": "baseline", "expectedRevisions": object{"traditional": "1"}, "sourceId": "traditional", "destinationId": "roth", "month": 1}},
		{"scenario with empty accountIds", object{"scenario": "baseline", "accountIds": []any{}, "sourceId": "traditional", "destinationId": "roth", "month": 1}},
		{"scenario with duplicate accountIds", object{"scenario": "baseline", "accountIds": []any{"traditional", "traditional"}, "sourceId": "traditional", "destinationId": "roth", "month": 1}},
		{"negative preferentialIncome", rothNegPref},
		{"negative netInvestmentIncome", rothNegNIIT},
	} {
		if err := h.validateRequest("compare-roth-conversions", bad.req); err == nil {
			t.Fatalf("schema accepted invalid compare-roth-conversions request (%s)", bad.name)
		}
	}

	// Validate opt-in 2026 FL/MA state-tax request and result schema contracts.
	var rothMAReq, rothFLReq object
	if err := json.Unmarshal(h.examples["compare-roth-conversions"].(json.RawMessage), &rothMAReq); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(h.examples["compare-roth-conversions"].(json.RawMessage), &rothFLReq); err != nil {
		t.Fatal(err)
	}
	rothMAReq["stateCode"] = "MA"
	rothMAReq["stateTaxElection"] = "full_year_ma_ordinary_fully_taxable"
	rothMAReq["stateBaselineTaxableIncome"] = object{"currency": "USD", "amount": "50000.00"}
	if err := h.validateRequest("compare-roth-conversions", rothMAReq); err != nil {
		t.Fatalf("schema rejected valid MA compare-roth-conversions request: %v", err)
	}
	rothMARes := h.run("compare-roth-conversions", rothMAReq).(object)
	if rothMARes["status"] != "complete" || rothMARes["stateCode"] != "MA" || rothMARes["stateRulesVersion"] != "us-state-income-2026.1" {
		t.Fatalf("unexpected MA compare-roth-conversions result: %+v", rothMARes)
	}
	if err := h.validateResult("compare-roth-conversions", rothMARes); err != nil {
		t.Fatalf("schema rejected valid MA compare-roth-conversions result: %v", err)
	}

	rothFLReq["stateCode"] = "FL"
	rothFLReq["stateTaxElection"] = "full_year_fl"
	if err := h.validateRequest("compare-roth-conversions", rothFLReq); err != nil {
		t.Fatalf("schema rejected valid FL compare-roth-conversions request: %v", err)
	}
	rothFLRes := h.run("compare-roth-conversions", rothFLReq).(object)
	if rothFLRes["status"] != "complete" || rothFLRes["stateCode"] != "FL" {
		t.Fatalf("unexpected FL compare-roth-conversions result: %+v", rothFLRes)
	}
	if err := h.validateResult("compare-roth-conversions", rothFLRes); err != nil {
		t.Fatalf("schema rejected valid FL compare-roth-conversions result: %v", err)
	}

	badStateUnexec := object{
		"amount":              object{"currency": "USD", "amount": "100.05"},
		"reasons":             []any{"caller"},
		"status":              "cash_limited",
		"deltaStateIncomeTax": object{"currency": "USD", "amount": "5.00"},
	}
	if err := h.validateResult("compare-roth-conversions", object{
		"status":            "complete",
		"incomeYear":        2026,
		"months":            12,
		"rulesVersion":      rothMARes["rulesVersion"],
		"stateCode":         "MA",
		"stateRulesVersion": "us-state-income-2026.1",
		"issues":            []any{},
		"exclusions":        rothMARes["exclusions"],
		"thresholds":        rothMARes["thresholds"],
		"candidates":        []any{badStateUnexec},
	}); err == nil {
		t.Fatal("schema accepted cash_limited compare-roth-conversions candidate with deltaStateIncomeTax")
	}
	if err := h.validateResult("compare-roth-conversions", object{
		"status":            "unsupported",
		"incomeYear":        2026,
		"months":            12,
		"rulesVersion":      rothMARes["rulesVersion"],
		"stateCode":         "CA",
		"stateRulesVersion": "us-state-income-2026.1",
		"issues":            []any{object{"code": "state_tax", "pointer": "/stateCode", "message": "unsupported"}},
		"exclusions":        []any{"state_tax"},
		"thresholds":        []any{},
		"candidates":        []any{},
	}); err == nil {
		t.Fatal("schema accepted unsupported compare-roth-conversions result with stateCode")
	}

	for _, badState := range []struct {
		name   string
		mutate func(m object)
	}{
		{"lowercase stateCode", func(m object) { m["stateCode"] = "ma" }},
		{"FL with baseline income", func(m object) {
			m["stateCode"] = "FL"
			m["stateTaxElection"] = "full_year_fl"
			m["stateBaselineTaxableIncome"] = object{"currency": "USD", "amount": "0.00"}
		}},
		{"stateTaxElection without stateCode", func(m object) {
			m["stateTaxElection"] = "full_year_fl"
		}},
		{"stateBaselineTaxableIncome without stateCode", func(m object) {
			m["stateBaselineTaxableIncome"] = object{"currency": "USD", "amount": "50000.00"}
		}},
		{"mismatched state election", func(m object) {
			m["stateCode"] = "MA"
			m["stateTaxElection"] = "full_year_fl"
		}},
	} {
		var bad object
		if err := json.Unmarshal(h.examples["compare-roth-conversions"].(json.RawMessage), &bad); err != nil {
			t.Fatal(err)
		}
		badState.mutate(bad)
		if err := h.validateRequest("compare-roth-conversions", bad); err == nil {
			t.Fatalf("schema accepted invalid state compare-roth-conversions request (%s)", badState.name)
		}
	}

	rsComplete := h.run("compare-retirement-strategy", h.examples["compare-retirement-strategy"]).(object)
	// A horizon starting in the last supported opening year can extend past it.
	rsLate := h.run("compare-retirement-strategy", object{
		"firstCalendarYear": 2199, "years": 2,
		"household": object{
			"filingStatus": "single", "taxpayerBirthDates": []string{"2139-01-02"},
			"baseAnnualSpending": object{"currency": "USD", "amount": "0.00"},
			"pretaxAccounts": []object{{
				"id": "ira", "birthYear": 2139, "soleSpouseBirthYear": 2200,
				"priorDecemberBalance": object{"currency": "USD", "amount": "10000.00"},
			}},
		},
		"strategies": []object{{
			"id": "baseline", "withdrawalOrder": "taxable_first",
			"rothConversion": object{"startYear": 2200, "endYear": 2200, "maxAnnualConversion": usd},
		}},
	}).(object)
	if rsLate["status"] != "complete" {
		t.Fatalf("expected complete retirement strategy across 2199–2200: %v", rsLate)
	}
	var rsReqMissingMagi, rsReqUnsupportedTreat, rsReqUnsupportedFiling, rsReqUnsupportedWithhold object
	for _, dst := range []*object{&rsReqMissingMagi, &rsReqUnsupportedTreat, &rsReqUnsupportedFiling, &rsReqUnsupportedWithhold} {
		if err := json.Unmarshal(h.examples["compare-retirement-strategy"].(json.RawMessage), dst); err != nil {
			t.Fatal(err)
		}
	}
	delete(rsReqMissingMagi, "priorMagi")
	rsInsufficient := h.run("compare-retirement-strategy", rsReqMissingMagi).(object)
	rsReqUnsupportedTreat["requiredTaxTreatments"] = []any{"state_tax"}
	rsUnsupportedTreat := h.run("compare-retirement-strategy", rsReqUnsupportedTreat).(object)
	rsReqUnsupportedFiling["household"].(object)["filingStatus"] = "married_separate"
	rsUnsupportedFiling := h.run("compare-retirement-strategy", rsReqUnsupportedFiling).(object)
	rsReqUnsupportedWithhold["household"].(object)["pretaxAccounts"].([]any)[0].(object)["birthYear"] = 1968
	rsReqUnsupportedWithhold["strategies"].([]any)[1].(object)["rothConversion"].(object)["conversionTaxSource"] = "withhold"
	rsUnsupportedWithhold := h.run("compare-retirement-strategy", rsReqUnsupportedWithhold).(object)
	if rsComplete["status"] != "complete" || rsInsufficient["status"] != "insufficient_input" ||
		rsUnsupportedTreat["status"] != "unsupported" || rsUnsupportedFiling["status"] != "unsupported" ||
		rsUnsupportedWithhold["status"] != "unsupported" {
		t.Fatalf("unexpected compare-retirement-strategy statuses: %v / %v / %v / %v / %v",
			rsComplete["status"], rsInsufficient["status"], rsUnsupportedTreat["status"],
			rsUnsupportedFiling["status"], rsUnsupportedWithhold["status"])
	}
	// Validate scenario-only request and oneOf exclusivity (reject both or neither, unknown fields, negative amounts).
	rsScenReq := object{
		"scenario": "retire-base",
		"strategies": []any{
			object{"id": "baseline", "withdrawalOrder": "taxable_first"},
		},
	}
	if err := h.validateRequest("compare-retirement-strategy", rsScenReq); err != nil {
		t.Fatalf("schema rejected valid scenario-only compare-retirement-strategy request: %v", err)
	}
	var rsBothReq object
	if err := json.Unmarshal(h.examples["compare-retirement-strategy"].(json.RawMessage), &rsBothReq); err != nil {
		t.Fatal(err)
	}
	rsBothReq["scenario"] = "retire-base"
	if err := h.validateRequest("compare-retirement-strategy", rsBothReq); err == nil {
		t.Fatal("schema accepted compare-retirement-strategy request with both scenario and household")
	}
	if err := h.validateRequest("compare-retirement-strategy", object{
		"firstCalendarYear": 2026,
		"years":             10,
		"strategies":        []any{object{"id": "baseline", "withdrawalOrder": "taxable_first"}},
	}); err == nil {
		t.Fatal("schema accepted compare-retirement-strategy request with neither scenario nor household")
	}
	rsScenUnknown := object{
		"scenario":     "retire-base",
		"unknownField": true,
		"strategies":   []any{object{"id": "baseline", "withdrawalOrder": "taxable_first"}},
	}
	if err := h.validateRequest("compare-retirement-strategy", rsScenUnknown); err == nil {
		t.Fatal("schema accepted compare-retirement-strategy request with unknown field")
	}
	// Negative result contract assertions.
	rsCompleteBad := object{}
	for k, v := range rsComplete {
		rsCompleteBad[k] = v
	}
	rsCompleteBad["issues"] = rsInsufficient["issues"]
	if err := h.validateResult("compare-retirement-strategy", rsCompleteBad); err == nil {
		t.Fatal("schema accepted complete compare-retirement-strategy result with issues")
	}
	rsUnsupportedBad := object{}
	for k, v := range rsUnsupportedTreat {
		rsUnsupportedBad[k] = v
	}
	rsUnsupportedBad["strategies"] = []any{rsComplete["strategies"].([]any)[0]}
	if err := h.validateResult("compare-retirement-strategy", rsUnsupportedBad); err == nil {
		t.Fatal("schema accepted unsupported compare-retirement-strategy result with strategies")
	}
	rsInsufficientBad := object{}
	for k, v := range rsInsufficient {
		rsInsufficientBad[k] = v
	}
	rsInsufficientBad["issues"] = []any{}
	if err := h.validateResult("compare-retirement-strategy", rsInsufficientBad); err == nil {
		t.Fatal("schema accepted insufficient_input compare-retirement-strategy result without issues")
	}

	claimingComplete := h.run("compare-social-security-claiming", h.examples["compare-social-security-claiming"]).(object)
	completeRow := claimingComplete["pairs"].([]any)[0].(object)
	if completeRow["breakEvenVsEarliestMonth"] != "2045-02" {
		t.Fatalf("expected breakEvenVsEarliestMonth 2045-02 on sample, got %v", completeRow["breakEvenVsEarliestMonth"])
	}
	claimingNullBreakEven := h.run("compare-social-security-claiming", object{
		"spouses": []any{
			object{"birthDate": "1964-01-02", "monthlyPia": object{"currency": "USD", "amount": "3000.00"}, "deathMonth": "2044-01"},
			object{"birthDate": "1964-01-02", "monthlyPia": object{"currency": "USD", "amount": "1000.00"}, "deathMonth": "2045-02"},
		},
		"claimPairs": []any{object{"aAgeMonths": 840, "bAgeMonths": 744}},
	}).(object)
	nullRow := claimingNullBreakEven["pairs"].([]any)[0].(object)
	if v, present := nullRow["breakEvenVsEarliestMonth"]; !present || v != nil {
		t.Fatalf("expected explicit null breakEvenVsEarliestMonth on short-longevity row, got present=%v val=%v", present, v)
	}
	if err := h.validateRequest("compare-social-security-claiming", object{"scenario": "baseline"}); err != nil {
		t.Fatalf("schema rejected valid scenario-only compare-social-security-claiming request: %v", err)
	}
	var ssBothReq object
	if err := json.Unmarshal(h.examples["compare-social-security-claiming"].(json.RawMessage), &ssBothReq); err != nil {
		t.Fatal(err)
	}
	ssBothReq["scenario"] = "baseline"
	if err := h.validateRequest("compare-social-security-claiming", ssBothReq); err == nil {
		t.Fatal("schema accepted compare-social-security-claiming request with both scenario and spouses")
	}
	if err := h.validateRequest("compare-social-security-claiming", object{}); err == nil {
		t.Fatal("schema accepted compare-social-security-claiming request with neither scenario nor spouses")
	}
	claimingUnsupported := h.run("compare-social-security-claiming", object{
		"spouses": []any{
			object{"birthDate": "1964-01-02", "monthlyPia": object{"currency": "USD", "amount": "3000.00"}, "deathMonth": "2044-01"},
			object{"birthDate": "1964-01-02", "monthlyPia": object{"currency": "USD", "amount": "1000.00"}, "deathMonth": "2055-01"},
		},
		"claimPairs":           []any{object{"aAgeMonths": 840, "bAgeMonths": 744}},
		"specialCircumstances": []any{"earnings_test"},
	}).(object)
	claimingUnavailable := h.run("compare-social-security-claiming", object{
		"spouses": []any{
			object{"birthDate": "1964-01-02", "monthlyPia": object{"currency": "USD", "amount": "3000.00"}, "deathMonth": "2044-01"},
			object{"birthDate": "1954-02-02", "monthlyPia": object{"currency": "USD", "amount": "1000.00"}, "deathMonth": "2055-01"},
		},
		"claimPairs": []any{object{"aAgeMonths": 840, "bAgeMonths": 744}},
	}).(object)
	h.run("compare-social-security-claiming", object{
		"spouses": []any{
			object{"birthDate": "1964-01-02", "monthlyPia": object{"currency": "USD", "amount": "3000.00"}, "deathMonth": "2032-01"},
			object{"birthDate": "1964-01-02", "monthlyPia": object{"currency": "USD", "amount": "1000.00"}, "deathMonth": "2054-01"},
		},
	})
	h.run("compare-social-security-claiming", object{
		"spouses": []any{
			object{"birthDate": "1964-01-02", "monthlyPia": object{"currency": "USD", "amount": "3000.00"}, "deathMonth": "2024-01"},
			object{"birthDate": "1964-01-02", "monthlyPia": object{"currency": "USD", "amount": "1000.00"}, "deathMonth": "2054-01"},
		},
		"claimPairs": []any{object{"aAgeMonths": 804, "bAgeMonths": 804}},
	})
	h.run("compare-social-security-claiming", object{
		"spouses": []any{
			object{"birthDate": "1960-01-02", "monthlyPia": object{"currency": "USD", "amount": "3000.00"}, "deathMonth": "2023-12"},
			object{"birthDate": "1964-01-02", "monthlyPia": object{"currency": "USD", "amount": "1000.00"}, "deathMonth": "2054-01"},
		},
		"claimPairs": []any{object{"aAgeMonths": 744, "bAgeMonths": 744}},
	})
	delete(completeRow, "breakEvenVsEarliestMonth")
	if err := h.validateResult("compare-social-security-claiming", claimingComplete); err == nil {
		t.Fatal("schema accepted complete claiming row without breakEvenVsEarliestMonth")
	}
	claimingUnsupported["pairs"].([]any)[0].(object)["breakEvenVsEarliestMonth"] = nil
	if err := h.validateResult("compare-social-security-claiming", claimingUnsupported); err == nil {
		t.Fatal("schema accepted unsupported claiming row with breakEvenVsEarliestMonth")
	}
	delete(claimingUnsupported["pairs"].([]any)[0].(object), "breakEvenVsEarliestMonth")
	claimingUnsupported["bestPair"] = object{"aAgeMonths": 840, "bAgeMonths": 744}
	if err := h.validateResult("compare-social-security-claiming", claimingUnsupported); err == nil {
		t.Fatal("schema accepted unsupported claiming result with bestPair")
	}
	claimingUnavailable["forecastInputs"].(object)["earners"] = []any{}
	if err := h.validateResult("compare-social-security-claiming", claimingUnavailable); err == nil {
		t.Fatal("schema accepted unavailable forecastInputs with earners")
	}
	h.run("compare-social-security-claiming", object{
		"spouses": []any{
			object{"birthDate": "1964-01-02", "monthlyPia": object{"currency": "USD", "amount": "3000.00"}, "deathMonth": "2044-01"},
			object{"birthDate": "1964-01-02", "monthlyPia": object{"currency": "USD", "amount": "0.00"}, "deathMonth": "2055-01"},
		},
		"claimPairs": []any{
			object{"aAgeMonths": 744, "bAgeMonths": 744},
			object{"aAgeMonths": 804, "bAgeMonths": 804},
			object{"aAgeMonths": 840, "bAgeMonths": 744},
			object{"aAgeMonths": 840, "bAgeMonths": 804},
		},
	})
	h.run("compare-social-security-claiming", object{
		"spouses": []any{
			object{"birthDate": "1964-01-02", "monthlyPia": object{"currency": "USD", "amount": "3000.00"}, "deathMonth": "2044-01"},
		},
	})
	h.run("compare-social-security-claiming", object{
		"spouses": []any{
			object{"birthDate": "1964-01-02", "monthlyPia": object{"currency": "USD", "amount": "3000.00"}, "deathMonth": "2044-01"},
		},
		"claimPairs": []any{object{"aAgeMonths": 744}, object{"aAgeMonths": 804}, object{"aAgeMonths": 840}},
	})
	if err := h.validateRequest("compare-social-security-claiming", object{"spouses": []any{}}); err == nil {
		t.Fatal("schema accepted compare-social-security-claiming request with empty spouses")
	}
	if err := h.validateRequest("compare-social-security-claiming", object{
		"spouses": []any{
			object{"birthDate": "1964-01-02", "monthlyPia": object{"currency": "USD", "amount": "3000.00"}, "deathMonth": "2044-01"},
			object{"birthDate": "1964-01-02", "monthlyPia": object{"currency": "USD", "amount": "1000.00"}, "deathMonth": "2055-01"},
			object{"birthDate": "1964-01-02", "monthlyPia": object{"currency": "USD", "amount": "500.00"}, "deathMonth": "2055-01"},
		},
	}); err == nil {
		t.Fatal("schema accepted compare-social-security-claiming request with three spouses")
	}

	h.run("assess-spending-paths", object{"startingBalance": object{"currency": "USD", "amount": "9.99"}, "withdrawals": []any{object{"currency": "USD", "amount": "10.00"}}, "paths": []any{object{"id": "flat", "equityReturns": []any{0}}}})
	h.run("assess-spending-paths", object{
		"startingBalance": object{"currency": "USD", "amount": "100000.00"},
		"withdrawals":     []any{object{"currency": "USD", "amount": "500.00"}},
		"paths":           []any{object{"id": "flat", "equityReturns": []any{0}}},
		"spendingPolicy": object{
			"kind":            "guardrails",
			"upperGuardrail":  0.2,
			"lowerGuardrail":  0.2,
			"cutPct":          0.1,
			"raisePct":        0.1,
			"inflationFreeze": true,
			"annualInflation": 0.03,
			"floorMonthly":    object{"currency": "USD", "amount": "400.00"},
			"ceilingMonthly":  object{"currency": "USD", "amount": "600.00"},
		},
	})
	h.run("assess-spending-paths", object{
		"startingBalance": object{"currency": "USD", "amount": "100000.00"},
		"withdrawals":     []any{object{"currency": "USD", "amount": "500.00"}},
		"paths":           []any{object{"id": "flat", "equityReturns": []any{0}}},
		"spendingPolicy": object{
			"kind":       "smile",
			"startAge":   74,
			"smileBands": []any{object{"minAge": 65, "multiplier": 1.0}, object{"minAge": 75, "multiplier": 0.9}},
		},
	})

	goal := h.decode(h.mustCommand("", "invest", "example", "investment-target")).(object)
	h.run("investment-target", goal)
	goal["scheduledDeposits"] = []any{object{"month": 2, "amount": usd}}
	h.run("investment-target", goal)
	for _, bad := range []any{object{"month": 0, "amount": usd}, object{"month": 2, "amount": object{"currency": "USD", "amount": "-1.00"}}, object{"month": 2}} {
		goal["scheduledDeposits"] = []any{bad}
		if err := h.validateRequest("investment-target", goal); err == nil {
			t.Fatalf("schema accepted deposit %v", bad)
		}
	}
	delete(goal, "scheduledDeposits")
	goal["annualInflation"] = .02
	h.run("investment-target", goal)
	goal["annualInflation"] = -1.
	if err := h.validateRequest("investment-target", goal); err == nil {
		t.Fatal("schema accepted a price level of zero")
	}

	// Saved-account fixtures for compare-rmd-schedule and compare-inherited-ira.
	qcdFixture, err := os.ReadFile("../examples/qualified-charitable-distribution.json")
	if err != nil {
		t.Fatal(err)
	}
	h.run("create-scenario", object{"scenario": "rmd-qcd-saved", "plan": h.decode(qcdFixture).(object)["plan"]})
	h.run("save-investment-account", object{
		"account": object{
			"id":          "traditional",
			"name":        "Traditional IRA",
			"owners":      []string{"Juniper"},
			"institution": "Example Custodian",
			"kind":        "traditional-ira",
			"asOf":        "2025-12-31",
			"balance":     object{"status": "known", "value": object{"currency": "USD", "amount": "265000.00"}},
		},
	})
	h.run("compare-rmd-schedule", object{"scenarioId": "rmd-qcd-saved", "firstCalendarYear": 2026, "years": 1})
	h.run("compare-rmd-schedule", object{"accountIds": []string{"traditional"}, "ownerBirthDate": "1953-01-02", "firstCalendarYear": 2026, "years": 1})
	h.run("compare-rmd-schedule", object{"scenarioId": "rmd-qcd-saved", "accountIds": []string{"traditional"}, "firstCalendarYear": 2026, "years": 1, "includeSavedQcds": true})

	charitableComplete := h.run("compare-charitable-giving", h.examples["compare-charitable-giving"]).(object)
	if charitableComplete["status"] != "complete" {
		t.Fatalf("expected complete compare-charitable-giving sample, got %v", charitableComplete["status"])
	}
	charitableUnsupported := h.run("compare-charitable-giving", object{
		"firstCalendarYear":     2026,
		"years":                 2,
		"filingStatus":          "single",
		"annualGiving":          object{"currency": "USD", "amount": "10000.00"},
		"ordinaryIncome":        object{"currency": "USD", "amount": "150000.00"},
		"requiredTaxTreatments": []string{"state_tax"},
	}).(object)
	if charitableUnsupported["status"] != "unsupported" {
		t.Fatalf("expected unsupported compare-charitable-giving result, got %v", charitableUnsupported["status"])
	}

	pensionComplete := h.run("compare-pension-elections", h.examples["compare-pension-elections"]).(object)
	if pensionComplete["status"] != "complete" {
		t.Fatalf("expected complete compare-pension-elections sample, got %v", pensionComplete["status"])
	}
	pensionUnsupported := h.run("compare-pension-elections", object{
		"commencementYear": 2026,
		"primary":          object{"birthDate": "1961-01-15", "deathAge": 85},
		"options": []object{
			{"id": "single_life", "monthlyBenefit": object{"currency": "USD", "amount": "2400.00"}},
		},
		"specialCircumstances": []string{"pop_up_provision"},
	}).(object)
	if pensionUnsupported["status"] != "unsupported" {
		t.Fatalf("expected unsupported compare-pension-elections result, got %v", pensionUnsupported["status"])
	}

	h.run("compare-inherited-ira", object{"accountId": "traditional", "ownerBirthDate": "1950-06-15", "ownerDeathDate": "2025-07-01", "beneficiaryBirthDate": "1971-06-15", "beneficiaryClass": "surviving_spouse"})

	btDefault := h.run("backtest", h.examples["backtest"]).(object)
	if _, hasWindows := btDefault["windows"]; hasWindows {
		t.Fatalf("expected windows omitted when includeWindows is false, got %v", btDefault)
	}
	if _, hasSWR := btDefault["maximumSafeAnnualSpending"]; hasSWR {
		t.Fatalf("expected maximumSafeAnnualSpending omitted when includeMaxSafeSpending is false, got %v", btDefault)
	}
	btFull := h.run("backtest", object{
		"retirementBalance":        object{"currency": "USD", "amount": "1200.00"},
		"annualSpending":           object{"currency": "USD", "amount": "1200.00"},
		"currentAge":               65,
		"lifeExpectancy":           66,
		"includeMaxSafeSpending":   true,
		"safeSpendingFundingShare": 1.0,
		"includeWindows":           true,
		"history": object{
			"source":        "Synthetic flat year",
			"firstMonth":    "2000-01",
			"equityReturns": []float64{0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0},
		},
	}).(object)
	if btFull["maximumSafeAnnualSpending"].(object)["amount"] != "1200.00" || len(btFull["windows"].([]any)) != 1 {
		t.Fatalf("unexpected full backtest contract result: %v", btFull)
	}
	btSchedule := h.run("backtest", object{
		"retirementBalance": object{"currency": "USD", "amount": "200.00"},
		"withdrawals": []object{
			{"currency": "USD", "amount": "100.00"},
			{"currency": "USD", "amount": "100.00"},
		},
		"includeWindows": true,
		"history": object{
			"source":        "Synthetic crash",
			"firstMonth":    "2000-01",
			"equityReturns": []float64{0, 0, -0.5},
		},
	}).(object)
	if btSchedule["requestedMonths"].(float64) != 2 || btSchedule["successfulScenarios"].(float64) != 1 || len(btSchedule["windows"].([]any)) != 2 {
		t.Fatalf("unexpected schedule backtest contract result: %v", btSchedule)
	}
	h.run("calculate", h.examples["calculate"])

	for _, body := range []any{
		object{"plan": plan, "months": 0},
		object{"plan": plan},
		object{"plan": plan, "months": 1, "unexpected": true},
	} {
		if err := h.validateRequest("forecast", body); err == nil {
			t.Fatalf("forecast schema accepted malformed request %+v", body)
		}
	}
	for _, tc := range []struct {
		body any
		path string
	}{
		{object{"plan": plan, "months": 0}, "months"},
		{object{"plan": object{"stocks": object{"initialValue": 1200}}, "months": 1}, "stocks.initialValue"},
	} {
		raw, _ := json.Marshal(tc.body)
		r, err := h.command(string(raw), "ops", "validate-forecast")
		if err == nil || r.Error == nil || r.Error.Code != "invalid_input" || r.Error.Path != tc.path {
			t.Fatalf("unexpected diagnostic %+v: %v", r.Error, err)
		}
	}
}
