package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/planning"
)

func TestCompare529FundingWire(t *testing.T) {
	c := isolatedCLI(t)
	const name = "compare-529-funding"
	db := filepath.Join(c.dir, "unopened.sqlite")
	examplePath := filepath.Join("..", "..", "examples", "compare-529-funding.json")

	rawExample, err := os.ReadFile(examplePath)
	if err != nil {
		t.Fatal(err)
	}

	// Verify file input, stdin input, and repeat calls produce identical JSON
	// and never open or create the --db file.
	fromFile := c.must("", "--db", db, "--json", "ops", name, examplePath)
	fromStdin := c.must(string(rawExample), "--db", db, "--json", "ops", name)
	fromStdinDash := c.must(string(rawExample), "--db", db, "--json", "ops", name, "-")
	if fromFile != fromStdin || fromFile != fromStdinDash {
		t.Fatalf("file vs stdin mismatch:\nfile:  %s\nstdin: %s", fromFile, fromStdin)
	}
	if _, err := os.Stat(db); !os.IsNotExist(err) {
		t.Fatalf("read-only operation created database: %v", err)
	}

	var env struct {
		APIVersion int                                   `json:"apiVersion"`
		OK         bool                                  `json:"ok"`
		Result     planning.Education529ComparisonResult `json:"result"`
	}
	if err := json.Unmarshal([]byte(fromFile), &env); err != nil {
		t.Fatal(err)
	}
	if env.APIVersion != 1 || !env.OK || env.Result.Status != "complete" {
		t.Fatalf("unexpected CLI envelope: %s", fromFile)
	}

	// Go API parity against the exact same fixture.
	var goReq planning.Education529ComparisonRequest
	if err := json.Unmarshal(rawExample, &goReq); err != nil {
		t.Fatal(err)
	}
	goRes, err := planning.Compare529Funding(t.Context(), goReq)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(goRes, env.Result) {
		t.Fatalf("Go/CLI parity mismatch:\nGo:  %+v\nCLI: %+v", goRes, env.Result)
	}

	// Catalog and schema discovery commands work without creating --db.
	catalogRaw := c.must("", "--db", db, "--json", "ops", "catalog", "-search", name)
	if !strings.Contains(catalogRaw, `"name":"compare-529-funding"`) || !strings.Contains(catalogRaw, `"householdAccess":"read"`) {
		t.Fatalf("unexpected catalog output: %s", catalogRaw)
	}
	fullSchema := c.must("", "--db", db, "--json", "ops", "schema", name)
	compactSchema := c.must("", "--db", db, "--json", "ops", "schema", "-compact", name)
	if !strings.Contains(fullSchema, `"requestSchema"`) || !strings.Contains(compactSchema, `urn:planfi:schema:compare-529-funding:result`) {
		t.Fatalf("unexpected schema output:\nfull: %s\ncompact: %s", fullSchema, compactSchema)
	}

	// Incomplete and unsupported requests exit 0 with ok:true and preserve independently determined outputs.
	var stateRecaptureReq map[string]any
	if err := json.Unmarshal(rawExample, &stateRecaptureReq); err != nil {
		t.Fatal(err)
	}
	stateRecaptureReq["requiredTreatments"] = []string{"state_tax_recapture"}
	stateBytes, _ := json.Marshal(stateRecaptureReq)
	stateRaw := c.must(string(stateBytes), "--db", db, "--json", "ops", name)
	var stateEnv struct {
		OK     bool                                  `json:"ok"`
		Result planning.Education529ComparisonResult `json:"result"`
	}
	if err := json.Unmarshal([]byte(stateRaw), &stateEnv); err != nil || !stateEnv.OK {
		t.Fatalf("state recapture failed: %s (%v)", stateRaw, err)
	}
	if stateEnv.Result.Status != "unsupported" || stateEnv.Result.Rollover.Status != "unsupported" || stateEnv.Result.Liquidation.Status != "unsupported" {
		t.Fatalf("unexpected state recapture statuses: %+v", stateEnv.Result)
	}
	if v, ok := stateEnv.Result.Rollover.Transferable.Value(); !ok || v.Cents() != 600000 {
		t.Fatalf("expected retained $6,000.00 federal transfer capacity, got %+v", stateEnv.Result.Rollover.Transferable)
	}
	if _, ok := stateEnv.Result.Liquidation.NetCash.Value(); ok {
		t.Fatalf("expected unknown liquidation netCash under state recapture, got %+v", stateEnv.Result.Liquidation.NetCash)
	}

	// Invalid requests exit 1 with invalid_input and RFC 6901 pointer.
	for _, tc := range []struct {
		name        string
		body        string
		wantPointer string
	}{
		{
			name:        "malformed-currency-precision",
			body:        strings.Replace(string(rawExample), `"10000.00"`, `"10000.001"`, 1),
			wantPointer: "/openingBalance/amount",
		},
		{
			name:        "contradictory-transfer-history",
			body:        strings.Replace(string(rawExample), `"priorRolloversThisYear": {`+"\n"+`      "currency": "USD",`+"\n"+`      "amount": "0.00"`, `"priorRolloversThisYear": {`+"\n"+`      "currency": "USD",`+"\n"+`      "amount": "100.00"`, 1),
			wantPointer: "/rollover/priorRolloversThisYear",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, err := c.call(tc.body, "--db", db, "--json", "ops", name)
			if err == nil {
				t.Fatalf("expected non-zero exit, got nil (stdout=%s)", out)
			}
			var e envelope
			if json.Unmarshal([]byte(out), &e) != nil || e.OK || e.Error == nil || e.Error.Code != "invalid_input" || e.Error.Pointer != tc.wantPointer {
				t.Fatalf("want invalid_input at %s, got %s (%v)", tc.wantPointer, out, err)
			}
		})
	}

	if _, err := os.Stat(db); !os.IsNotExist(err) {
		t.Fatalf("database file created during CLI tests: %v", err)
	}

	// Saved household 529 account parity, incomplete-basis diagnostics, and error codes via SQLite --db.
	savedDB := filepath.Join(c.dir, "household-529.sqlite")
	c.must("", "--db", savedDB, "invest", "accounts", "add", "edu-529",
		"--name", "College 529",
		"--owner", "Finch",
		"--custodian", "Birch State 529",
		"--kind", "529",
		"--opened-on", "2011-07-01",
		"--balance", "10000.00",
		"--as-of", "2025-07-01",
		"--contribution-basis", "8000.00",
	)

	var savedReqMap map[string]any
	if err := json.Unmarshal(rawExample, &savedReqMap); err != nil {
		t.Fatal(err)
	}
	delete(savedReqMap, "asOf")
	delete(savedReqMap, "openingBalance")
	delete(savedReqMap, "openingBasis")
	rolloverMap := savedReqMap["rollover"].(map[string]any)
	delete(rolloverMap, "accountOpenedOn")
	savedReqMap["accountId"] = "edu-529"
	savedReqBytes, err := json.Marshal(savedReqMap)
	if err != nil {
		t.Fatal(err)
	}

	savedOut := c.must(string(savedReqBytes), "--db", savedDB, "--json", "ops", name)
	var savedEnv struct {
		APIVersion int                                   `json:"apiVersion"`
		OK         bool                                  `json:"ok"`
		Result     planning.Education529ComparisonResult `json:"result"`
	}
	if err := json.Unmarshal([]byte(savedOut), &savedEnv); err != nil || !savedEnv.OK {
		t.Fatalf("saved compare-529-funding failed: %s (%v)", savedOut, err)
	}
	wantAccount := &planning.Education529AccountSource{
		AccountID:       "edu-529",
		Revision:        "1",
		AsOf:            "2025-07-01",
		StatementAsOf:   "2025-07-01",
		BalanceSource:   "account",
		BasisSource:     "statement",
		OpenedOnSource:  "account",
		BasisAnchorDate: "2025-07-01",
	}
	if !reflect.DeepEqual(savedEnv.Result.Account, wantAccount) {
		t.Fatalf("saved CLI account provenance mismatch:\ngot:  %+v\nwant: %+v", savedEnv.Result.Account, wantAccount)
	}
	savedWithoutAcct := savedEnv.Result
	savedWithoutAcct.Account = nil
	if !reflect.DeepEqual(savedWithoutAcct, env.Result) {
		t.Fatalf("saved CLI vs inline parity mismatch:\nsaved:  %+v\ninline: %+v", savedWithoutAcct, env.Result)
	}

	// Saved 529 account without basis anchor returns ok:true, status:insufficient_input, basisSource:unknown, and complete rollover.
	c.must("", "--db", savedDB, "invest", "accounts", "add", "edu-nobasis",
		"--name", "Unverified Basis 529",
		"--owner", "Finch",
		"--custodian", "Birch State 529",
		"--kind", "529",
		"--opened-on", "2011-07-01",
		"--balance", "10000.00",
		"--as-of", "2025-07-01",
	)
	savedReqMap["accountId"] = "edu-nobasis"
	noBasisBytes, _ := json.Marshal(savedReqMap)
	noBasisOut := c.must(string(noBasisBytes), "--db", savedDB, "--json", "ops", name)
	var noBasisEnv struct {
		OK     bool                                  `json:"ok"`
		Result planning.Education529ComparisonResult `json:"result"`
	}
	if err := json.Unmarshal([]byte(noBasisOut), &noBasisEnv); err != nil || !noBasisEnv.OK {
		t.Fatalf("incomplete-basis CLI call failed: %s (%v)", noBasisOut, err)
	}
	if noBasisEnv.Result.Status != "insufficient_input" ||
		noBasisEnv.Result.Liquidation.Status != "insufficient_input" ||
		noBasisEnv.Result.Rollover.Status != "complete" ||
		noBasisEnv.Result.Account == nil || noBasisEnv.Result.Account.BasisSource != "unknown" {
		t.Fatalf("unexpected incomplete-basis result: %+v", noBasisEnv.Result)
	}
	if len(noBasisEnv.Result.Issues) != 1 || noBasisEnv.Result.Issues[0].Pointer != "/openingBasis" || noBasisEnv.Result.Issues[0].Code != "missing_evidence" {
		t.Fatalf("unexpected incomplete-basis issues: %+v", noBasisEnv.Result.Issues)
	}

	// Missing accountId -> not_found at /accountId; non-529 kind -> invalid_input at /accountId.
	c.must("", "--db", savedDB, "invest", "accounts", "add", "brok-cli",
		"--name", "Taxable Brokerage",
		"--owner", "Finch",
		"--custodian", "Birch",
		"--kind", "brokerage",
		"--balance", "10000.00",
		"--as-of", "2025-07-01",
	)
	for _, tc := range []struct {
		name        string
		body        string
		wantCode    string
		wantPointer string
	}{
		{
			name:        "missing-account-id",
			body:        `{"accountId":"missing-529","years":[]}`,
			wantCode:    "not_found",
			wantPointer: "/accountId",
		},
		{
			name:        "non-529-account",
			body:        `{"accountId":"brok-cli","years":[]}`,
			wantCode:    "invalid_input",
			wantPointer: "/accountId",
		},
		{
			name:        "blank-account-id",
			body:        `{"accountId":"","years":[]}`,
			wantCode:    "invalid_input",
			wantPointer: "/accountId",
		},
		{
			name:        "out-of-range-schedule-years",
			body:        `{"asOf":"2026-07-01","openingBalance":{"currency":"USD","amount":"1000.00"},"years":[],"rollover":{"scheduleYears":11}}`,
			wantCode:    "invalid_input",
			wantPointer: "/rollover/scheduleYears",
		},
		{
			name:        "negative-penalty-waiver",
			body:        `{"asOf":"2026-07-01","openingBalance":{"currency":"USD","amount":"1000.00"},"years":[],"liquidationPenaltyWaiverAmount":{"currency":"USD","amount":"-1.00"}}`,
			wantCode:    "invalid_input",
			wantPointer: "/liquidationPenaltyWaiverAmount",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, err := c.call(tc.body, "--db", savedDB, "--json", "ops", name)
			if err == nil {
				t.Fatalf("expected non-zero exit, got nil (stdout=%s)", out)
			}
			var e envelope
			if json.Unmarshal([]byte(out), &e) != nil || e.OK || e.Error == nil || e.Error.Code != tc.wantCode || e.Error.Pointer != tc.wantPointer {
				t.Fatalf("want %s at %s, got %s (%v)", tc.wantCode, tc.wantPointer, out, err)
			}
		})
	}

	// Saved 529 beneficiary tagging and shared-beneficiary sibling rollover-cap warning via CLI.
	c.must("", "--db", savedDB, "invest", "accounts", "add", "edu-alex-a",
		"--name", "Alex Birch 529",
		"--owner", "Finch",
		"--custodian", "Birch State 529",
		"--kind", "529",
		"--beneficiary", "Alex",
		"--opened-on", "2011-07-01",
		"--balance", "10000.00",
		"--as-of", "2025-07-01",
		"--contribution-basis", "8000.00",
	)
	c.must("", "--db", savedDB, "invest", "accounts", "add", "edu-alex-b",
		"--name", "Alex Cedar 529",
		"--owner", "River",
		"--custodian", "Cedar State 529",
		"--kind", "529",
		"--beneficiary", "alex",
		"--opened-on", "2014-01-01",
		"--balance", "5000.00",
		"--as-of", "2025-07-01",
		"--contribution-basis", "4000.00",
	)
	savedReqMap["accountId"] = "edu-alex-a"
	sharedBytes, _ := json.Marshal(savedReqMap)
	sharedOut := c.must(string(sharedBytes), "--db", savedDB, "--json", "ops", name)
	var sharedEnv struct {
		OK     bool                                  `json:"ok"`
		Result planning.Education529ComparisonResult `json:"result"`
	}
	if err := json.Unmarshal([]byte(sharedOut), &sharedEnv); err != nil || !sharedEnv.OK {
		t.Fatalf("shared-beneficiary CLI call failed: %s (%v)", sharedOut, err)
	}
	if sharedEnv.Result.Status != "complete" || sharedEnv.Result.Account == nil ||
		sharedEnv.Result.Account.Beneficiary != "Alex" ||
		!reflect.DeepEqual(sharedEnv.Result.Account.SiblingBeneficiaryAccountIDs, []string{"edu-alex-b"}) ||
		!strings.Contains(sharedEnv.Result.Account.SharedBeneficiaryWarning, "$35,000.00") {
		t.Fatalf("unexpected shared-beneficiary CLI provenance: %+v", sharedEnv.Result.Account)
	}

	// Multi-year $50k hybrid rollover ($35k) + liquidation ($15k) with $5k scholarship waiver CLI/Go parity.
	hybridBody := `{
  "asOf": "2026-07-01",
  "openingBalance": {"currency": "USD", "amount": "50000.00"},
  "openingBasis": {"currency": "USD", "amount": "30000.00"},
  "years": [],
  "ordinaryFederalRateBps": 2200,
  "liquidationPenaltyWaiverAmount": {"currency": "USD", "amount": "5000.00"},
  "hybridLiquidation": true,
  "rollover": {
    "accountOpenedOn": "2011-07-01",
    "sameBeneficiarySinceOpening": true,
    "beneficiaryAgeAtYearEnd": 25,
    "seasonedBalance": {"currency": "USD", "amount": "50000.00"},
    "beneficiaryCompensation": {"currency": "USD", "amount": "10000.00"},
    "traditionalContributionsThisYear": {"currency": "USD", "amount": "0.00"},
    "rothContributionsThisYear": {"currency": "USD", "amount": "0.00"},
    "priorRolloversThisYear": {"currency": "USD", "amount": "0.00"},
    "priorLifetimeRollovers": {"currency": "USD", "amount": "0.00"},
    "scheduleYears": 5
  }
}`
	hybridRaw := c.must(hybridBody, "--db", db, "--json", "ops", name)
	var hybridEnv struct {
		OK     bool                                  `json:"ok"`
		Result planning.Education529ComparisonResult `json:"result"`
	}
	if err := json.Unmarshal([]byte(hybridRaw), &hybridEnv); err != nil || !hybridEnv.OK {
		t.Fatalf("hybrid CLI call failed: %s (%v)", hybridRaw, err)
	}
	var hybridGoReq planning.Education529ComparisonRequest
	if err := json.Unmarshal([]byte(hybridBody), &hybridGoReq); err != nil {
		t.Fatal(err)
	}
	hybridGoRes, err := planning.Compare529Funding(t.Context(), hybridGoReq)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(hybridGoRes, hybridEnv.Result) {
		t.Fatalf("hybrid Go/CLI parity mismatch:\nGo:  %+v\nCLI: %+v", hybridGoRes, hybridEnv.Result)
	}
	if len(hybridEnv.Result.Rollover.Schedule) != 5 || hybridEnv.Result.HybridLiquidation == nil {
		t.Fatalf("unexpected hybrid CLI result: %+v", hybridEnv.Result)
	}
	if v, ok := hybridEnv.Result.HybridLiquidation.TotalAfterTaxValue.Value(); !ok || v.Cents() != 4828000 {
		t.Fatalf("hybrid totalAfterTaxValue = %+v, want $48,280.00", hybridEnv.Result.HybridLiquidation.TotalAfterTaxValue)
	}
}

func TestPlan529SuperfundingWire(t *testing.T) {
	c := isolatedCLI(t)
	const name = "plan-529-superfunding"
	db := filepath.Join(c.dir, "unopened.sqlite")
	examplePath := filepath.Join("..", "..", "examples", "plan-529-superfunding.json")

	rawExample, err := os.ReadFile(examplePath)
	if err != nil {
		t.Fatal(err)
	}

	fromFile := c.must("", "--db", db, "--json", "ops", name, examplePath)
	fromStdin := c.must(string(rawExample), "--db", db, "--json", "ops", name)
	fromStdinDash := c.must(string(rawExample), "--db", db, "--json", "ops", name, "-")
	if fromFile != fromStdin || fromFile != fromStdinDash {
		t.Fatalf("file vs stdin mismatch:\nfile:  %s\nstdin: %s", fromFile, fromStdin)
	}
	if _, err := os.Stat(db); !os.IsNotExist(err) {
		t.Fatalf("stateless operation created database: %v", err)
	}

	var env struct {
		APIVersion int                                     `json:"apiVersion"`
		OK         bool                                    `json:"ok"`
		Result     planning.Education529SuperfundingResult `json:"result"`
	}
	if err := json.Unmarshal([]byte(fromFile), &env); err != nil {
		t.Fatal(err)
	}
	if env.APIVersion != 1 || !env.OK || env.Result.Status != "complete" || !env.Result.ElectionApplied || !env.Result.Form709Required {
		t.Fatalf("unexpected CLI envelope: %s", fromFile)
	}

	var goReq planning.Education529SuperfundingRequest
	if err := json.Unmarshal(rawExample, &goReq); err != nil {
		t.Fatal(err)
	}
	goRes, err := planning.Plan529Superfunding(t.Context(), goReq)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(goRes, env.Result) {
		t.Fatalf("Go/CLI parity mismatch:\nGo:  %+v\nCLI: %+v", goRes, env.Result)
	}

	// Verify Year 3 death estate inclusion is $38,000.00 on $95,000.00 single 2026 election.
	if len(env.Result.EstateInclusionSchedule) != 5 || env.Result.EstateInclusionSchedule[2].EstateInclusionPerDonorPerBeneficiary.Cents() != 3800000 {
		t.Fatalf("unexpected estate inclusion schedule: %+v", env.Result.EstateInclusionSchedule)
	}

	// Catalog and schema discovery work offline without creating --db.
	catalogRaw := c.must("", "--db", db, "--json", "ops", "catalog", "-search", name)
	if !strings.Contains(catalogRaw, `"name":"plan-529-superfunding"`) || !strings.Contains(catalogRaw, `"householdAccess":"none"`) {
		t.Fatalf("unexpected catalog output: %s", catalogRaw)
	}
	fullSchema := c.must("", "--db", db, "--json", "ops", "schema", name)
	compactSchema := c.must("", "--db", db, "--json", "ops", "schema", "-compact", name)
	if !strings.Contains(fullSchema, `"requestSchema"`) || !strings.Contains(compactSchema, `urn:planfi:schema:plan-529-superfunding:result`) {
		t.Fatalf("unexpected schema output:\nfull: %s\ncompact: %s", fullSchema, compactSchema)
	}

	// Unsupported year returns ok:true with status:unsupported and unsupported_year issue.
	unsupOut := c.must(`{"taxYear":2027,"contributionPerBeneficiary":{"currency":"USD","amount":"95000.00"}}`, "--db", db, "--json", "ops", name)
	var unsupEnv struct {
		OK     bool                                    `json:"ok"`
		Result planning.Education529SuperfundingResult `json:"result"`
	}
	if err := json.Unmarshal([]byte(unsupOut), &unsupEnv); err != nil || !unsupEnv.OK || unsupEnv.Result.Status != "unsupported" {
		t.Fatalf("unexpected unsupported year result: %s (%v)", unsupOut, err)
	}

	// Invalid requests exit non-zero with invalid_input and RFC 6901 pointer.
	for _, tc := range []struct {
		name        string
		body        string
		wantPointer string
	}{
		{"negative-contribution", `{"taxYear":2026,"contributionPerBeneficiary":{"currency":"USD","amount":"-1.00"}}`, "/contributionPerBeneficiary"},
		{"zero-beneficiaries", `{"taxYear":2026,"beneficiaryCount":0,"contributionPerBeneficiary":{"currency":"USD","amount":"95000.00"}}`, "/beneficiaryCount"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, err := c.call(tc.body, "--db", db, "--json", "ops", name)
			if err == nil {
				t.Fatalf("expected non-zero exit, got nil (stdout=%s)", out)
			}
			var e envelope
			if json.Unmarshal([]byte(out), &e) != nil || e.OK || e.Error == nil || e.Error.Code != "invalid_input" || e.Error.Pointer != tc.wantPointer {
				t.Fatalf("want invalid_input at %s, got %s (%v)", tc.wantPointer, out, err)
			}
		})
	}
	if _, err := os.Stat(db); !os.IsNotExist(err) {
		t.Fatalf("database file created during stateless superfunding CLI tests: %v", err)
	}
}
