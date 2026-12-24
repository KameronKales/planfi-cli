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

func TestProjectCapitalLossCarryforwardWire(t *testing.T) {
	c := isolatedCLI(t)
	const name = "project-capital-loss-carryforward"
	db := filepath.Join(c.dir, "unopened.sqlite")
	examplePath := filepath.Join("..", "..", "examples", "project-capital-loss-carryforward.json")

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
		APIVersion int                                    `json:"apiVersion"`
		OK         bool                                   `json:"ok"`
		Result     planning.CapitalLossCarryforwardResult `json:"result"`
	}
	if err := json.Unmarshal([]byte(fromFile), &env); err != nil {
		t.Fatal(err)
	}
	if env.APIVersion != 1 || !env.OK || env.Result.Status != "complete" || env.Result.Totals == nil {
		t.Fatalf("unexpected CLI envelope: %s", fromFile)
	}

	var goReq planning.CapitalLossCarryforwardRequest
	if err := json.Unmarshal(rawExample, &goReq); err != nil {
		t.Fatal(err)
	}
	goRes, err := planning.ProjectCapitalLossCarryforward(t.Context(), goReq)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(goRes, env.Result) {
		t.Fatalf("Go/CLI parity mismatch:\nGo:  %+v\nCLI: %+v", goRes, env.Result)
	}

	// Verify catalog and schema discovery work offline without creating --db.
	catalogRaw := c.must("", "--db", db, "--json", "ops", "catalog", "-search", name)
	if !strings.Contains(catalogRaw, `"name":"project-capital-loss-carryforward"`) || !strings.Contains(catalogRaw, `"householdAccess":"none"`) {
		t.Fatalf("unexpected catalog output: %s", catalogRaw)
	}
	fullSchema := c.must("", "--db", db, "--json", "ops", "schema", name)
	compactSchema := c.must("", "--db", db, "--json", "ops", "schema", "-compact", name)
	if !strings.Contains(fullSchema, `"requestSchema"`) || !strings.Contains(compactSchema, `urn:planfi:schema:project-capital-loss-carryforward:result`) {
		t.Fatalf("unexpected schema output:\nfull: %s\ncompact: %s", fullSchema, compactSchema)
	}
	if _, err := os.Stat(db); !os.IsNotExist(err) {
		t.Fatalf("catalog/schema discovery created database: %v", err)
	}

	// Unsupported tax year fails closed with ok:true and status:unsupported.
	unsupOut := c.must(`{"startTaxYear":2025,"years":3,"filingStatus":"single","openingShortTermLoss":{"currency":"USD","amount":"4000.00"}}`, "--db", db, "--json", "ops", name)
	var unsupEnv struct {
		OK     bool                                   `json:"ok"`
		Result planning.CapitalLossCarryforwardResult `json:"result"`
	}
	if err := json.Unmarshal([]byte(unsupOut), &unsupEnv); err != nil {
		t.Fatal(err)
	}
	if !unsupEnv.OK || unsupEnv.Result.Status != "unsupported" || len(unsupEnv.Result.Issues) != 1 || unsupEnv.Result.Issues[0].Code != "unsupported_tax_year" {
		t.Fatalf("unexpected unsupported response: %s", unsupOut)
	}

	// Invalid horizon (> 40 years) returns structured error with JSON pointer.
	errOut, err := c.call(`{"startTaxYear":2026,"years":41,"filingStatus":"single"}`, "--db", db, "--json", "ops", name)
	if err == nil {
		t.Fatalf("expected invalid input error for years=41, got %s", errOut)
	}
	var errEnv envelope
	if json.Unmarshal([]byte(errOut), &errEnv) != nil || errEnv.OK || errEnv.Error == nil || errEnv.Error.Code != "invalid_input" || errEnv.Error.Pointer != "/years" {
		t.Fatalf("unexpected invalid input error output: %s", errOut)
	}
	if _, err := os.Stat(db); !os.IsNotExist(err) {
		t.Fatalf("database file created during stateless carryforward CLI tests: %v", err)
	}
}
