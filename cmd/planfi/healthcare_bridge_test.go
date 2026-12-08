package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/planning"
)

func TestCompareHealthcareBridgeWire(t *testing.T) {
	c := isolatedCLI(t)
	const name = "compare-healthcare-bridge"
	unopenedDB := filepath.Join(c.dir, "unopened.sqlite")

	// 1. Canonical fixture & ops sample run offline without opening/creating DB,
	// producing byte-identical repeatable JSON matching Go planning.CompareHealthcareBridge.
	sample := c.must("", "ops", "sample", name)
	firstRaw := c.must(sample, "--db", unopenedDB, "--json", "ops", name)
	secondRaw := c.must(sample, "--db", unopenedDB, "--json", "ops", name)
	if firstRaw != secondRaw {
		t.Fatalf("non-repeatable CLI output:\nfirst:  %s\nsecond: %s", firstRaw, secondRaw)
	}
	if _, err := os.Stat(unopenedDB); !os.IsNotExist(err) {
		t.Fatalf("inline compare-healthcare-bridge created database: %v", err)
	}

	// File argument path on canonical examples/compare-healthcare-bridge.json.
	examplePath := filepath.Join("..", "..", "examples", "compare-healthcare-bridge.json")
	fileRaw := c.must("", "--db", unopenedDB, "--json", "ops", name, examplePath)
	if fileRaw != firstRaw {
		t.Fatalf("file input vs sample mismatch:\nfile:   %s\nsample: %s", fileRaw, firstRaw)
	}
	if _, err := os.Stat(unopenedDB); !os.IsNotExist(err) {
		t.Fatalf("file-arg inline compare-healthcare-bridge created database: %v", err)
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

	var goReq planning.HealthcareBridgeRequest
	if err := json.Unmarshal([]byte(sample), &goReq); err != nil {
		t.Fatal(err)
	}
	goRes, err := planning.CompareHealthcareBridge(t.Context(), goReq)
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
	catalogRaw := c.must("", "--json", "ops", "catalog", "-search", name)
	if !strings.Contains(catalogRaw, `"name":"compare-healthcare-bridge"`) || !strings.Contains(catalogRaw, `"householdAccess":"read"`) {
		t.Fatalf("catalog missing compare-healthcare-bridge with householdAccess=read: %s", catalogRaw)
	}
	fullSchema := c.must("", "--json", "ops", "schema", name)
	compactSchema := c.must("", "--json", "ops", "schema", "-compact", name)
	if !strings.Contains(fullSchema, `"requestSchema"`) || !strings.Contains(compactSchema, `urn:planfi:schema:compare-healthcare-bridge:result`) {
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

	// 3. Invalid input returns exit 1 with structured error.code and RFC 6901 pointer.
	var badReq map[string]any
	if err := json.Unmarshal([]byte(sample), &badReq); err != nil {
		t.Fatal(err)
	}
	badReq["state"] = "PR"
	badRaw, _ := json.Marshal(badReq)
	badOut, err := c.call(string(badRaw), "--json", "ops", name)
	if err == nil {
		t.Fatalf("expected non-zero exit for invalid state PR, got ok: %s", badOut)
	}
	if !strings.Contains(badOut, `"code":"invalid_input"`) || !strings.Contains(badOut, `"pointer":"/state"`) {
		t.Fatalf("unexpected invalid_input error: %s", badOut)
	}

	// 4. Saved household scenario via --db matches ops forecast on examples/marketplace-household.json
	// both with its scheduled $1.00 Roth conversion intact ($0.00 credit, $80,012.28 ending cash)
	// and without conversions ($8,420.64 credit, $88,433.04 ending cash).
	db := filepath.Join(c.dir, "household.sqlite")
	mpRaw, err := os.ReadFile(filepath.Join("..", "..", "examples", "marketplace-household.json"))
	if err != nil {
		t.Fatal(err)
	}
	var mpDoc struct {
		Plan map[string]any `json:"plan"`
	}
	if err := json.Unmarshal(mpRaw, &mpDoc); err != nil {
		t.Fatal(err)
	}
	createReq, _ := json.Marshal(map[string]any{
		"scenario": "marketplace",
		"plan":     mpDoc.Plan,
	})
	c.must(string(createReq), "--db", db, "--json", "ops", "create-scenario")

	savedOut := c.must(`{"scenario":"marketplace"}`, "--db", db, "--json", "ops", name)
	var savedEnv struct {
		OK     bool                            `json:"ok"`
		Result planning.HealthcareBridgeResult `json:"result"`
	}
	if err := json.Unmarshal([]byte(savedOut), &savedEnv); err != nil {
		t.Fatal(err)
	}
	if !savedEnv.OK || savedEnv.Result.Status != "complete" {
		t.Fatalf("saved scenario failed: %s", savedOut)
	}
	if savedEnv.Result.Strategies[0].TotalAcaFederalCredit.String() != "0.00" ||
		savedEnv.Result.Strategies[0].TotalAcaNetPremium.String() != "14655.60" ||
		savedEnv.Result.Strategies[0].CashSummary.EndingCash.String() != "80012.28" {
		t.Fatalf("saved scenario with conversion mismatch: credit=%s net=%s endingCash=%s",
			savedEnv.Result.Strategies[0].TotalAcaFederalCredit,
			savedEnv.Result.Strategies[0].TotalAcaNetPremium,
			savedEnv.Result.Strategies[0].CashSummary.EndingCash)
	}

	// Same scenario without conversion matches Case F1 ($8,420.64 credit, $88,433.04 ending cash).
	rmdMap := mpDoc.Plan["householdRmd"].(map[string]any)
	delete(rmdMap, "conversions")
	createNoConvReq, _ := json.Marshal(map[string]any{
		"scenario": "marketplace-no-conv",
		"plan":     mpDoc.Plan,
	})
	c.must(string(createNoConvReq), "--db", db, "--json", "ops", "create-scenario")

	noConvOut := c.must(`{"scenario":"marketplace-no-conv","magiDeltas":[{"currency":"USD","amount":"1.00"}]}`, "--db", db, "--json", "ops", name)
	var noConvEnv struct {
		OK     bool                            `json:"ok"`
		Result planning.HealthcareBridgeResult `json:"result"`
	}
	if err := json.Unmarshal([]byte(noConvOut), &noConvEnv); err != nil {
		t.Fatal(err)
	}
	if !noConvEnv.OK || noConvEnv.Result.Status != "complete" {
		t.Fatalf("saved scenario without conversion failed: %s", noConvOut)
	}
	if noConvEnv.Result.Strategies[0].TotalAcaFederalCredit.String() != "8420.64" ||
		noConvEnv.Result.Strategies[0].CashSummary.EndingCash.String() != "88433.04" {
		t.Fatalf("saved scenario without conversion mismatch: credit=%s endingCash=%s",
			noConvEnv.Result.Strategies[0].TotalAcaFederalCredit, noConvEnv.Result.Strategies[0].CashSummary.EndingCash)
	}
}
