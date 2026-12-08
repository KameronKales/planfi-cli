package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/planning"
)

func TestCompareHSAStrategyWire(t *testing.T) {
	c := isolatedCLI(t)
	const name = "compare-hsa-strategy"
	unopenedDB := filepath.Join(c.dir, "unopened.sqlite")

	// 1. Sample runs offline without creating/opening a database, and matches Go byte-for-byte.
	sample := c.must("", "ops", "sample", name)
	firstRaw := c.must(sample, "--db", unopenedDB, "--json", "ops", name)
	secondRaw := c.must(sample, "--db", unopenedDB, "--json", "ops", name)
	if firstRaw != secondRaw {
		t.Fatalf("non-repeatable CLI output:\nfirst:  %s\nsecond: %s", firstRaw, secondRaw)
	}
	if _, err := os.Stat(unopenedDB); !os.IsNotExist(err) {
		t.Fatalf("inline compare-hsa-strategy created database: %v", err)
	}

	var env struct {
		APIVersion int             `json:"apiVersion"`
		OK         bool            `json:"ok"`
		Result     json.RawMessage `json:"result"`
	}
	if err := json.Unmarshal([]byte(firstRaw), &env); err != nil {
		t.Fatal(err)
	}
	if env.APIVersion != 1 || !env.OK {
		t.Fatalf("unexpected CLI envelope: %s", firstRaw)
	}

	var goReq planning.HSAStrategyComparisonRequest
	if err := json.Unmarshal([]byte(sample), &goReq); err != nil {
		t.Fatal(err)
	}
	goRes, err := planning.CompareHSAStrategy(t.Context(), goReq)
	if err != nil {
		t.Fatal(err)
	}
	goBytes, err := json.Marshal(goRes)
	if err != nil {
		t.Fatal(err)
	}
	if string(goBytes) != string(env.Result) {
		t.Fatalf("Go/CLI byte-for-byte JSON mismatch:\nGo:  %s\nCLI: %s", goBytes, env.Result)
	}

	// 2. Catalog, schema, compact schema, TypeScript and Python codegen.
	catalogRaw := c.must("", "--json", "ops", "catalog", "-domain", "forecast")
	if !strings.Contains(catalogRaw, `"name":"compare-hsa-strategy"`) || !strings.Contains(catalogRaw, `"householdAccess":"read"`) {
		t.Fatalf("catalog missing compare-hsa-strategy with householdAccess=read: %s", catalogRaw)
	}
	fullSchema := c.must("", "--json", "ops", "schema", name)
	compactSchema := c.must("", "--json", "ops", "schema", "-compact", name)
	if !strings.Contains(fullSchema, `"requestSchema"`) || !strings.Contains(compactSchema, `urn:planfi:schema:compare-hsa-strategy:result`) {
		t.Fatalf("unexpected schema outputs")
	}
	tsOut := c.must("", "ops", "typescript", name)
	if !strings.Contains(tsOut, "export type Request =") || !strings.Contains(tsOut, "export type Result =") {
		t.Fatalf("unexpected typescript output:\n%s", tsOut)
	}
	pyOut := c.must("", "ops", "python", name)
	if !strings.Contains(pyOut, "Request") || !strings.Contains(pyOut, "Result") {
		t.Fatalf("unexpected python output:\n%s", pyOut)
	}

	// 3. Invalid input returns exit 1 with structured error.code and RFC 6901 error.pointer.
	var badReq map[string]any
	if err := json.Unmarshal([]byte(sample), &badReq); err != nil {
		t.Fatal(err)
	}
	badReq["alternativeAnnualYieldRate"] = 0.08
	badRaw, _ := json.Marshal(badReq)
	badOut, err := c.call(string(badRaw), "--json", "ops", name)
	if err == nil {
		t.Fatalf("expected non-zero exit for yield > return, got ok: %s", badOut)
	}
	if !strings.Contains(badOut, `"code":"invalid_input"`) || !strings.Contains(badOut, `"pointer":"/alternativeAnnualYieldRate"`) {
		t.Fatalf("unexpected invalid_input error: %s", badOut)
	}

	// 4. Saved household database: inventory HSA account parity with inline sample.
	db := filepath.Join(c.dir, "household.sqlite")
	saveAcct := `{
		"account": {
			"id": "main-hsa",
			"name": "Main HSA",
			"owners": ["Alex"],
			"institution": "Fidelity",
			"kind": "hsa",
			"asOf": "2025-12-31",
			"balance": {"status": "known", "value": {"currency": "USD", "amount": "10000.00"}}
		}
	}`
	c.must(saveAcct, "--db", db, "--json", "ops", "save-investment-account")

	var savedAcctReq map[string]any
	if err := json.Unmarshal([]byte(sample), &savedAcctReq); err != nil {
		t.Fatal(err)
	}
	delete(savedAcctReq, "openingHsaBalance")
	savedAcctReq["hsaAccountId"] = "main-hsa"
	savedAcctIn, _ := json.Marshal(savedAcctReq)
	savedAcctOut := c.must(string(savedAcctIn), "--db", db, "--json", "ops", name)
	if savedAcctOut != firstRaw {
		t.Fatalf("saved HSA account CLI output differs from inline:\nsaved:  %s\ninline: %s", savedAcctOut, firstRaw)
	}

	// 5. Saved household scenario with householdBenefits HSA account matches AC2.
	createScenario := `{
		"scenario": "hsa-base",
		"plan": {
			"years": 1,
			"cash": {
				"initialValue": {"currency": "USD", "amount": "5000.00"},
				"monthlyContribution": {"currency": "USD", "amount": "0.00"},
				"annualAppreciationRate": 0
			},
			"stocks": {
				"initialValue": {"currency": "USD", "amount": "25000.00"},
				"monthlyContribution": {"currency": "USD", "amount": "0.00"},
				"annualAppreciationRate": 0.07
			},
			"householdBenefits": {
				"firstCalendarYear": 2026,
				"ordinaryMarginalRate": 0.24,
				"accounts": [
					{
						"id": "alex-hsa",
						"ownerId": "Alex",
						"kind": "hsa",
						"birthDate": "1972-06-15",
						"openingBalance": {"currency": "USD", "amount": "15000.00"},
						"annualReturn": 0.07,
						"hsaCoverage": "self",
						"eligibleMonths": 12,
						"events": [
							{
								"year": 2026,
								"month": 1,
								"employer": {"currency": "USD", "amount": "1000.00"},
								"employee": {"currency": "USD", "amount": "4400.00"}
							}
						]
					}
				]
			}
		}
	}`
	c.must(createScenario, "--db", db, "--json", "ops", "create-scenario")

	scenReq := `{
		"scenario": "hsa-base",
		"horizonYears": 12,
		"existingUnreimbursedReceipts": {"currency": "USD", "amount": "1500.00"},
		"contributionChannel": "payroll_section_125",
		"payrollFicaRate": 0.0765,
		"annualQualifiedMedicalExpenses": {"currency": "USD", "amount": "2000.00"},
		"alternativeAnnualReturn": 0.07,
		"alternativeAnnualYieldRate": 0.02,
		"alternativeYieldTaxKind": "qualified_dividend",
		"longTermCapitalGainsRate": 0.15,
		"terminalWithdrawalKind": "qualified_medical"
	}`
	scenOut := c.must(scenReq, "--db", db, "--json", "ops", name)
	if !strings.Contains(scenOut, `"netAdvantage":{"currency":"USD","amount":"2286.59"}`) ||
		!strings.Contains(scenOut, `"payrollFicaTaxSaved":{"currency":"USD","amount":"3626.10"}`) {
		t.Fatalf("saved scenario AC2 mismatch: %s", scenOut)
	}
}
