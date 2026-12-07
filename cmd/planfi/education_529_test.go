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
	if !strings.Contains(catalogRaw, `"name":"compare-529-funding"`) || !strings.Contains(catalogRaw, `"householdAccess":"none"`) {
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
}
