package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/KameronKales/planfi-cli/planning"
)

func TestCharitableGivingCLIInlineAndCaseF2Parity(t *testing.T) {
	c := isolatedCLI(t)
	const opName = "compare-charitable-giving"
	unusedDB := filepath.Join(c.dir, "unused.sqlite")

	// 1. Discover in forecast catalog with householdAccess: "read" and inspect schema -example.
	catalogOut := c.must("", "--db", unusedDB, "--json", "ops", "catalog", "-domain", "forecast")
	var catalogEnv struct {
		APIVersion int  `json:"apiVersion"`
		OK         bool `json:"ok"`
		Result     []struct {
			Name            string `json:"name"`
			Domain          string `json:"domain"`
			HouseholdAccess string `json:"householdAccess"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(catalogOut), &catalogEnv); err != nil {
		t.Fatal(err)
	}
	if catalogEnv.APIVersion != 1 || !catalogEnv.OK {
		t.Fatalf("unexpected catalog envelope: %s", catalogOut)
	}
	found := false
	for _, item := range catalogEnv.Result {
		if item.Name == opName {
			found = true
			if item.Domain != "forecast" || item.HouseholdAccess != "read" {
				t.Fatalf("unexpected catalog item: %+v", item)
			}
		}
	}
	if !found {
		t.Fatalf("forecast catalog missing %s", opName)
	}

	schemaOut := c.must("", "--db", unusedDB, "--json", "ops", "schema", "-example", opName)
	if !strings.Contains(schemaOut, `"exampleRequest"`) || !strings.Contains(schemaOut, `"appreciated_lots_daf_bunching"`) {
		t.Fatalf("unexpected schema output: %s", schemaOut)
	}

	// 2. Execute published sample via file, explicit stdin "-", and implicit stdin without creating DB.
	sample := c.must("", "--db", unusedDB, "ops", "sample", opName)
	reqFile := c.write("charitable-sample.json", sample)
	outFile := c.must("", "--db", unusedDB, "--json", "ops", opName, reqFile)
	outDash := c.must(sample, "--db", unusedDB, "--json", "ops", opName, "-")
	outStdin := c.must(sample, "--db", unusedDB, "--json", "ops", opName)
	if outFile != outDash || outFile != outStdin {
		t.Fatalf("non-identical CLI outputs across file/dash/stdin:\nfile=%s\ndash=%s\nstdin=%s", outFile, outDash, outStdin)
	}
	if _, err := os.Stat(unusedDB); !os.IsNotExist(err) {
		t.Fatalf("standalone inline call created household database: %v", err)
	}

	// 3. Case F2: Non-round $10,000.07 input produces byte-identical JSON across Go API and CLI JSON.
	caseF2JSON := `{
		"firstCalendarYear": 2026,
		"years": 3,
		"bunchYears": 3,
		"filingStatus": "married_joint",
		"annualGiving": {"currency": "USD", "amount": "10000.07"},
		"ordinaryIncome": {"currency": "USD", "amount": "250000.00"},
		"otherItemizedDeductions": {"currency": "USD", "amount": "25000.00"}
	}`
	var goReq planning.CharitableGivingComparisonRequest
	if err := json.Unmarshal([]byte(caseF2JSON), &goReq); err != nil {
		t.Fatalf("unmarshal Case F2 Go request: %v", err)
	}
	goRes, err := planning.CompareCharitableGiving(context.Background(), goReq)
	if err != nil {
		t.Fatalf("planning.CompareCharitableGiving(Case F2): %v", err)
	}
	goBytes, err := json.Marshal(goRes)
	if err != nil {
		t.Fatal(err)
	}

	cliOut := c.must(caseF2JSON, "--db", unusedDB, "--json", "ops", opName, "-")
	var cliEnv struct {
		APIVersion int             `json:"apiVersion"`
		OK         bool            `json:"ok"`
		Result     json.RawMessage `json:"result"`
	}
	if err := json.Unmarshal([]byte(cliOut), &cliEnv); err != nil {
		t.Fatalf("unmarshal CLI Case F2 envelope: %v", err)
	}
	if cliEnv.APIVersion != 1 || !cliEnv.OK {
		t.Fatalf("unexpected CLI Case F2 envelope: %s", cliOut)
	}
	if !bytes.Equal(goBytes, cliEnv.Result) {
		t.Fatalf("Go/CLI Case F2 JSON mismatch:\nGo : %s\nCLI: %s", string(goBytes), string(cliEnv.Result))
	}
	if goRes.TotalCharitableTarget != planning.USDFromCents(30000_21) {
		t.Fatalf("Case F2 totalCharitableTarget = %s, want 30000.21", goRes.TotalCharitableTarget)
	}
	if _, err := os.Stat(unusedDB); !os.IsNotExist(err) {
		t.Fatalf("Case F2 standalone inline call created database: %v", err)
	}
}

func TestCharitableGivingCLIHouseholdReadOnly(t *testing.T) {
	c := isolatedCLI(t)
	db := filepath.Join(c.dir, "household-charitable.sqlite")
	ctx := context.Background()

	h, err := planning.Open(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	basisHigh := planning.USDFromCents(10000_00)
	basisShort := planning.USDFromCents(15000_00)
	if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
		Account: planning.InvestmentAccount{
			ID:          "taxable-cli",
			Name:        "CLI Taxable Brokerage",
			Owners:      []string{"Alex"},
			Institution: "Example Brokerage",
			Kind:        "brokerage",
			AsOf:        "2026-06-15",
			Balance:     planning.KnownBalance(planning.USDFromCents(70000_00)),
			Holdings: []planning.InvestmentHolding{
				{
					Name:       "QQQ High Gain",
					Symbol:     "QQQ",
					AssetClass: "us_equity",
					Value:      planning.USDFromCents(50000_00),
					CostBasis:  &basisHigh,
					Lot:        &planning.BrokerageLot{ID: "lot-high", Acquired: "2020-01-10", Shares: 100},
				},
				{
					Name:       "VTI Short Term",
					Symbol:     "VTI",
					AssetClass: "us_equity",
					Value:      planning.USDFromCents(20000_00),
					CostBasis:  &basisShort,
					Lot:        &planning.BrokerageLot{ID: "lot-short", Acquired: "2025-06-15", Shares: 100},
				},
			},
		},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
		Account: planning.InvestmentAccount{
			ID:          "ira-cli",
			Name:        "CLI Traditional IRA",
			Owners:      []string{"Alex"},
			Institution: "Example Custodian",
			Kind:        "traditional-ira",
			AsOf:        "2025-12-31",
			Balance:     planning.KnownBalance(planning.USDFromCents(500000_00)),
		},
	}); err != nil {
		t.Fatal(err)
	}
	plan := testPlan()
	iraID := "ira-cli"
	ownerID := "Alex"
	birthDate := "1952-01-15"
	plan.HouseholdRMD = &planning.HouseholdRMD{
		FirstCalendarYear: 2026,
		FilingStatus:      planning.FilingStatusSingle,
		SeniorDeductions: &planning.SeniorDeductions{
			TaxpayerBirthDates: []string{birthDate},
		},
		Accounts: []planning.HouseholdIRA{
			{
				ID:                   &iraID,
				OwnerID:              &ownerID,
				BirthYear:            1952,
				PriorDecemberBalance: planning.USDFromCents(500000_00),
			},
		},
	}
	if _, err := h.CreateScenario(ctx, "charitable-scen", plan); err != nil {
		t.Fatal(err)
	}
	qqqPrice, err := planning.ParseUnitPrice("500.00")
	if err != nil {
		t.Fatal(err)
	}
	vtiPrice, err := planning.ParseUnitPrice("200.00")
	if err != nil {
		t.Fatal(err)
	}
	quoteTime, err := time.Parse(time.RFC3339, "2026-06-15T20:00:00Z")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.SaveQuotes(ctx, []planning.QuoteObservation{
		{Symbol: "QQQ", Price: qqqPrice, AsOf: quoteTime, Source: "test"},
		{Symbol: "VTI", Price: vtiPrice, AsOf: quoteTime, Source: "test"},
	}); err != nil {
		t.Fatal(err)
	}

	hhReqJSON := `{
		"firstCalendarYear": 2026,
		"years": 2,
		"annualGiving": {"currency": "USD", "amount": "10000.07"},
		"ordinaryIncome": {"currency": "USD", "amount": "160000.00"},
		"medicareEnrollees": 0,
		"asOf": "2026-06-15",
		"includeHouseholdBrokerageLots": true,
		"iraAccountIds": ["ira-cli"],
		"scenarioId": "charitable-scen"
	}`
	var goReq planning.CharitableGivingComparisonRequest
	if err := json.Unmarshal([]byte(hhReqJSON), &goReq); err != nil {
		t.Fatal(err)
	}
	goRes, err := h.CompareCharitableGiving(ctx, goReq)
	if err != nil {
		t.Fatalf("(*Household).CompareCharitableGiving: %v", err)
	}
	goBytes, err := json.Marshal(goRes)
	if err != nil {
		t.Fatal(err)
	}
	if err := h.Close(); err != nil {
		t.Fatal(err)
	}

	beforeBytes, err := os.ReadFile(db)
	if err != nil {
		t.Fatal(err)
	}

	cliOut := c.must(hhReqJSON, "--db", db, "--json", "ops", "compare-charitable-giving", "-")
	var env struct {
		APIVersion int             `json:"apiVersion"`
		OK         bool            `json:"ok"`
		Result     json.RawMessage `json:"result"`
	}
	if err := json.Unmarshal([]byte(cliOut), &env); err != nil {
		t.Fatal(err)
	}
	if env.APIVersion != 1 || !env.OK {
		t.Fatalf("unexpected household CLI envelope: %s", cliOut)
	}
	if !bytes.Equal(goBytes, env.Result) {
		t.Fatalf("Go/CLI household-hydrated JSON mismatch:\nGo : %s\nCLI: %s", string(goBytes), string(env.Result))
	}
	if goRes.HouseholdValuation == nil || goRes.HouseholdValuation.ValuationStatus != "complete" || goRes.HouseholdValuation.HydratedIRACount != 1 {
		t.Fatalf("unexpected householdValuation: %+v", goRes.HouseholdValuation)
	}

	afterBytes, err := os.ReadFile(db)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(beforeBytes, afterBytes) {
		t.Fatal("read-only household CLI call modified SQLite database bytes")
	}

	// Non-existent DB with household hydration must fail read-only without creating a file.
	missingDB := filepath.Join(c.dir, "does-not-exist.sqlite")
	if _, err := c.call(hhReqJSON, "--db", missingDB, "--json", "ops", "compare-charitable-giving", "-"); err == nil {
		t.Fatal("expected error for household-hydrated request against non-existent DB")
	}
	if _, err := os.Stat(missingDB); !os.IsNotExist(err) {
		t.Fatalf("read-only household failure created DB file: %v", err)
	}
}

func TestCharitableGivingCLIMalformedErrorPointers(t *testing.T) {
	c := isolatedCLI(t)
	db := filepath.Join(c.dir, "err-check.sqlite")

	// Create a valid DB for testing household hydration exclusivity error pointer.
	h, err := planning.Open(context.Background(), db)
	if err != nil {
		t.Fatal(err)
	}
	if err := h.Close(); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name        string
		body        string
		wantPointer string
	}{
		{
			name:        "unknown field",
			body:        `{"firstCalendarYear":2026,"years":2,"filingStatus":"single","annualGiving":{"currency":"USD","amount":"5000.00"},"ordinaryIncome":{"currency":"USD","amount":"100000.00"},"unexpectedField":true}`,
			wantPointer: "/unexpectedField",
		},
		{
			name:        "firstCalendarYear below 2026",
			body:        `{"firstCalendarYear":2025,"years":2,"filingStatus":"single","annualGiving":{"currency":"USD","amount":"5000.00"},"ordinaryIncome":{"currency":"USD","amount":"100000.00"}}`,
			wantPointer: "/firstCalendarYear",
		},
		{
			name:        "years out of bounds",
			body:        `{"firstCalendarYear":2026,"years":11,"filingStatus":"single","annualGiving":{"currency":"USD","amount":"5000.00"},"ordinaryIncome":{"currency":"USD","amount":"100000.00"}}`,
			wantPointer: "/years",
		},
		{
			name:        "bunchYears below 2",
			body:        `{"firstCalendarYear":2026,"years":3,"bunchYears":1,"filingStatus":"single","annualGiving":{"currency":"USD","amount":"5000.00"},"ordinaryIncome":{"currency":"USD","amount":"100000.00"}}`,
			wantPointer: "/bunchYears",
		},
		{
			name:        "zero annualGiving",
			body:        `{"firstCalendarYear":2026,"years":2,"filingStatus":"single","annualGiving":{"currency":"USD","amount":"0.00"},"ordinaryIncome":{"currency":"USD","amount":"100000.00"}}`,
			wantPointer: "/annualGiving",
		},
		{
			name:        "negative ordinaryIncome",
			body:        `{"firstCalendarYear":2026,"years":2,"filingStatus":"single","annualGiving":{"currency":"USD","amount":"5000.00"},"ordinaryIncome":{"currency":"USD","amount":"-1.00"}}`,
			wantPointer: "/ordinaryIncome",
		},
		{
			name:        "invalid asOf date",
			body:        `{"firstCalendarYear":2026,"years":2,"filingStatus":"single","asOf":"2026-02-30","annualGiving":{"currency":"USD","amount":"5000.00"},"ordinaryIncome":{"currency":"USD","amount":"100000.00"}}`,
			wantPointer: "/asOf",
		},
		{
			name:        "blank scenarioId",
			body:        `{"firstCalendarYear":2026,"years":2,"filingStatus":"single","scenarioId":"   ","annualGiving":{"currency":"USD","amount":"5000.00"},"ordinaryIncome":{"currency":"USD","amount":"100000.00"}}`,
			wantPointer: "/scenarioId",
		},
		{
			name:        "unknown requiredTaxTreatments entry",
			body:        `{"firstCalendarYear":2026,"years":2,"filingStatus":"single","annualGiving":{"currency":"USD","amount":"5000.00"},"ordinaryIncome":{"currency":"USD","amount":"100000.00"},"requiredTaxTreatments":["not_a_real_treatment"]}`,
			wantPointer: "/requiredTaxTreatments/0",
		},
		{
			name:        "negative appreciated lot costBasis",
			body:        `{"firstCalendarYear":2026,"years":2,"filingStatus":"single","annualGiving":{"currency":"USD","amount":"5000.00"},"ordinaryIncome":{"currency":"USD","amount":"100000.00"},"appreciatedLots":[{"id":"lot-1","costBasis":{"currency":"USD","amount":"-10.00"},"marketValue":{"currency":"USD","amount":"5000.00"}}]}`,
			wantPointer: "/appreciatedLots/0/costBasis",
		},
		{
			name:        "inline lots combined with household brokerage hydration",
			body:        `{"firstCalendarYear":2026,"years":2,"filingStatus":"single","asOf":"2026-06-15","includeHouseholdBrokerageLots":true,"annualGiving":{"currency":"USD","amount":"5000.00"},"ordinaryIncome":{"currency":"USD","amount":"100000.00"},"appreciatedLots":[{"id":"lot-1","costBasis":{"currency":"USD","amount":"100.00"},"marketValue":{"currency":"USD","amount":"5000.00"}}]}`,
			wantPointer: "/appreciatedLots",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out, err := c.call(tc.body, "--db", db, "--json", "ops", "compare-charitable-giving", "-")
			if err == nil {
				t.Fatalf("expected error, got success: %s", out)
			}
			var env struct {
				APIVersion int  `json:"apiVersion"`
				OK         bool `json:"ok"`
				Error      *struct {
					Code    string `json:"code"`
					Message string `json:"message"`
					Pointer string `json:"pointer"`
				} `json:"error"`
			}
			if err := json.Unmarshal([]byte(out), &env); err != nil {
				t.Fatalf("unmarshal error envelope: %v\nraw=%s", err, out)
			}
			if env.APIVersion != 1 || env.OK || env.Error == nil {
				t.Fatalf("unexpected error envelope: %s", out)
			}
			if env.Error.Code != "invalid_input" || env.Error.Pointer != tc.wantPointer || env.Error.Message == "" {
				t.Fatalf("got code=%q pointer=%q message=%q, want code=invalid_input pointer=%q",
					env.Error.Code, env.Error.Pointer, env.Error.Message, tc.wantPointer)
			}
		})
	}
}
