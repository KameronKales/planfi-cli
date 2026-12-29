package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/KameronKales/planfi-cli/internal/statetax"
	"github.com/KameronKales/planfi-cli/planning"
)

func TestCompareRothConversionsStateTaxWire(t *testing.T) {
	c := isolatedCLI(t)
	const name = "compare-roth-conversions"
	db := filepath.Join(c.dir, "state-tax.sqlite")

	// Load runnable synthetic fixture (examples/compare-roth-conversions-ma-2026.json).
	maFixture, err := os.ReadFile(filepath.Join("..", "..", "examples", "compare-roth-conversions-ma-2026.json"))
	if err != nil {
		t.Fatal(err)
	}

	// 1. CLI vs Go parity for MA 2026 inline fixture (must not touch DB).
	rawMA := c.must(string(maFixture), "--db", db, "--json", "ops", name)
	if _, err := os.Stat(db); !os.IsNotExist(err) {
		t.Fatalf("inline state-tax comparison created database: %v", err)
	}
	var env struct {
		APIVersion int                                     `json:"apiVersion"`
		OK         bool                                    `json:"ok"`
		Result     planning.RothConversionComparisonResult `json:"result"`
	}
	if err := json.Unmarshal([]byte(rawMA), &env); err != nil || !env.OK || env.Result.Status != "complete" {
		t.Fatalf("unexpected MA CLI result: %s (%v)", rawMA, err)
	}
	var goReq planning.RothConversionComparisonRequest
	if err := json.Unmarshal(maFixture, &goReq); err != nil {
		t.Fatal(err)
	}
	goRes, err := planning.CompareRothConversions(t.Context(), goReq)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(goRes, env.Result) {
		t.Fatalf("MA Go/CLI parity mismatch:\nGo:  %+v\nCLI: %+v", goRes, env.Result)
	}
	if env.Result.StateCode != "MA" || env.Result.StateRulesVersion != statetax.RulesVersion2026 {
		t.Fatalf("unexpected MA metadata: %+v", env.Result)
	}
	var foundMA100 bool
	for _, cand := range env.Result.Candidates {
		if cand.Amount.String() == "100.00" {
			foundMA100 = true
			if cand.StateIncomeTax == nil || cand.StateIncomeTax.String() != "2505.00" ||
				cand.DeltaStateIncomeTax == nil || cand.DeltaStateIncomeTax.String() != "5.00" ||
				cand.DeltaFederalIncomeTax == nil || cand.DeltaFederalIncomeTax.String() != "12.00" ||
				cand.CashAtMonth12 == nil || cand.CashAtMonth12.String() != "6529.00" {
				t.Fatalf("unexpected MA $100 candidate: %+v", cand)
			}
		}
	}
	if !foundMA100 {
		t.Fatalf("missing $100.00 candidate in MA CLI output: %+v", env.Result.Candidates)
	}

	// 2. FL explicit zeros over CLI JSON.
	var reqMap map[string]any
	if err := json.Unmarshal(maFixture, &reqMap); err != nil {
		t.Fatal(err)
	}
	reqMap["stateCode"] = "FL"
	reqMap["stateTaxElection"] = statetax.ElectionFullYearFL
	delete(reqMap, "stateBaselineTaxableIncome")
	flReqBytes, _ := json.Marshal(reqMap)
	rawFL := c.must(string(flReqBytes), "--json", "ops", name)
	var flEnv struct {
		OK     bool                                    `json:"ok"`
		Result planning.RothConversionComparisonResult `json:"result"`
	}
	if err := json.Unmarshal([]byte(rawFL), &flEnv); err != nil || !flEnv.OK || flEnv.Result.Status != "complete" ||
		flEnv.Result.StateCode != "FL" || flEnv.Result.StateRulesVersion != statetax.RulesVersion2026 {
		t.Fatalf("unexpected FL CLI result: %s (%v)", rawFL, err)
	}
	for _, cand := range flEnv.Result.Candidates {
		if cand.Amount.String() == "100.00" {
			if cand.StateIncomeTax == nil || cand.StateIncomeTax.String() != "0.00" ||
				cand.DeltaStateIncomeTax == nil || cand.DeltaStateIncomeTax.String() != "0.00" ||
				cand.CashAtMonth12.String() != "6534.00" {
				t.Fatalf("unexpected FL $100 candidate: %+v", cand)
			}
		}
	}

	// 3. Saved SQLite scenario parity and non-mutation over CLI JSON.
	var maMap map[string]any
	if err := json.Unmarshal(maFixture, &maMap); err != nil {
		t.Fatal(err)
	}
	createBytes, _ := json.Marshal(map[string]any{"scenario": "ma-baseline", "plan": maMap["plan"]})
	c.must(string(createBytes), "--db", db, "--json", "ops", "create-scenario")
	c.must(`{"date":"2026-01-01","amount":{"currency":"USD","amount":"10000.00"}}`, "--db", db, "--json", "ops", "set-opening-cash")
	c.must(`{"scenario":"ma-baseline","revision":1,"action":"link","month":"opening"}`, "--db", db, "--json", "ops", "use-budget-cash")

	beforeScen := c.must(`{"scenario":"ma-baseline"}`, "--db", db, "--json", "ops", "get-scenario")
	beforeBudget := c.must(`{"month":"2026-01"}`, "--db", db, "--json", "ops", "budget-month")

	savedBytes, _ := json.Marshal(map[string]any{
		"scenario":                   "ma-baseline",
		"sourceId":                   maMap["sourceId"],
		"destinationId":              maMap["destinationId"],
		"month":                      maMap["month"],
		"amounts":                    maMap["amounts"],
		"stateCode":                  maMap["stateCode"],
		"stateTaxElection":           maMap["stateTaxElection"],
		"stateBaselineTaxableIncome": maMap["stateBaselineTaxableIncome"],
		"requiredTaxTreatments":      maMap["requiredTaxTreatments"],
	})
	savedOut1 := c.must(string(savedBytes), "--db", db, "--json", "ops", name)
	savedOut2 := c.must(string(savedBytes), "--db", db, "--json", "ops", name)
	if savedOut1 != rawMA || savedOut2 != rawMA {
		t.Fatalf("saved CLI output differs from inline:\nsaved1=%s\nsaved2=%s\ninline=%s", savedOut1, savedOut2, rawMA)
	}
	if afterScen := c.must(`{"scenario":"ma-baseline"}`, "--db", db, "--json", "ops", "get-scenario"); afterScen != beforeScen {
		t.Fatalf("scenario mutated on CLI read")
	}
	if afterBudget := c.must(`{"month":"2026-01"}`, "--db", db, "--json", "ops", "budget-month"); afterBudget != beforeBudget {
		t.Fatalf("budget mutated on CLI read")
	}

	// 4. Malformed inputs exit 1 with invalid_input and RFC 6901 pointer.
	malformedCases := []struct {
		name    string
		mutate  func(m map[string]any)
		pointer string
	}{
		{"malformed currency", func(m map[string]any) {
			m["stateBaselineTaxableIncome"] = map[string]any{"currency": "EUR", "amount": "50000.00"}
		}, "/stateBaselineTaxableIncome/currency"},
		{"negative base", func(m map[string]any) {
			m["stateBaselineTaxableIncome"] = map[string]any{"currency": "USD", "amount": "-0.01"}
		}, "/stateBaselineTaxableIncome"},
		{"lowercase stateCode", func(m map[string]any) {
			m["stateCode"] = "ma"
		}, "/stateCode"},
		{"unknown election", func(m map[string]any) {
			m["stateTaxElection"] = "unknown_token"
		}, "/stateTaxElection"},
		{"FL with base", func(m map[string]any) {
			m["stateCode"] = "FL"
			m["stateTaxElection"] = statetax.ElectionFullYearFL
			m["stateBaselineTaxableIncome"] = map[string]any{"currency": "USD", "amount": "0.00"}
		}, "/stateBaselineTaxableIncome"},
		{"stateTaxElection without stateCode", func(m map[string]any) {
			delete(m, "stateCode")
			delete(m, "stateBaselineTaxableIncome")
		}, "/stateTaxElection"},
	}
	for _, tc := range malformedCases {
		var m map[string]any
		if err := json.Unmarshal(maFixture, &m); err != nil {
			t.Fatal(err)
		}
		tc.mutate(m)
		raw, _ := json.Marshal(m)
		out, err := c.call(string(raw), "--json", "ops", name)
		var e envelope
		if err == nil || json.Unmarshal([]byte(out), &e) != nil || e.OK || e.Error == nil ||
			e.Error.Code != "invalid_input" || e.Error.Pointer != tc.pointer {
			t.Errorf("%s: want invalid_input at %s, got %s (%v)", tc.name, tc.pointer, out, err)
		}
	}
}
