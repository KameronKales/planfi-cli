package cli_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/cli"
	"github.com/KameronKales/planfi-cli/planning"
	"github.com/google/jsonschema-go/jsonschema"
)

func loadPensionContract(t *testing.T, cfg cli.Config) (reqSchema, resSchema *jsonschema.Resolved) {
	t.Helper()
	var spec struct {
		Name            string            `json:"name"`
		Domain          string            `json:"domain"`
		HouseholdAccess string            `json:"householdAccess"`
		RequestSchema   jsonschema.Schema `json:"requestSchema"`
		ResultSchema    jsonschema.Schema `json:"resultSchema"`
		ExampleRequest  json.RawMessage   `json:"exampleRequest"`
	}
	if err := json.Unmarshal(mustCommand(t, cfg, "", "", "ops", "schema", "-example", "compare-pension-elections"), &spec); err != nil {
		t.Fatalf("unmarshal schema: %v", err)
	}
	if spec.Name != "compare-pension-elections" || spec.Domain != "forecast" || spec.HouseholdAccess != "read" {
		t.Fatalf("unexpected operation metadata: %+v", spec)
	}
	if len(spec.ExampleRequest) == 0 {
		t.Fatal("missing exampleRequest in schema -example output")
	}
	req, err := spec.RequestSchema.Resolve(nil)
	if err != nil {
		t.Fatalf("resolve requestSchema: %v", err)
	}
	res, err := spec.ResultSchema.Resolve(nil)
	if err != nil {
		t.Fatalf("resolve resultSchema: %v", err)
	}
	return req, res
}

func TestPensionElectionOperationCatalogAndSchema(t *testing.T) {
	cfg := cli.Config{}

	// 1. Catalog discovery: domain forecast, householdAccess read.
	var catalog []struct {
		Name            string `json:"name"`
		Domain          string `json:"domain"`
		HouseholdAccess string `json:"householdAccess"`
	}
	if err := json.Unmarshal(mustCommand(t, cfg, "", "", "ops", "catalog", "-domain", "forecast"), &catalog); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, entry := range catalog {
		if entry.Name == "compare-pension-elections" {
			found = true
			if entry.Domain != "forecast" || entry.HouseholdAccess != "read" {
				t.Fatalf("unexpected catalog entry: %+v", entry)
			}
		}
	}
	if !found {
		t.Fatalf("compare-pension-elections not found in forecast catalog: %+v", catalog)
	}

	reqSchema, resSchema := loadPensionContract(t, cfg)

	// 2. Validate published sample request and live complete response (Case A:
	// IRA rollover winner -> forecastInputs.lumpSumRolloverIraBalance, plus
	// nullable breakEvenVsSingleLife and lumpSumComparison fields across 3 cells).
	sampleRaw := mustCommand(t, cfg, "", "", "ops", "sample", "compare-pension-elections")
	if err := reqSchema.Validate(decodeAnyJSON(t, sampleRaw)); err != nil {
		t.Fatalf("sample request failed schema validation: %v", err)
	}
	completeRaw := mustCommand(t, cfg, "", string(sampleRaw), "ops", "compare-pension-elections")
	completeVal := decodeAnyJSON(t, completeRaw)
	if err := resSchema.Validate(completeVal); err != nil {
		t.Fatalf("live complete response failed schema validation: %v", err)
	}
	completeObj := completeVal.(map[string]any)
	if completeObj["status"] != "complete" {
		t.Fatalf("expected status=complete, got %v", completeObj["status"])
	}
	fi := completeObj["forecastInputs"].(map[string]any)
	if fi["status"] != "available" || fi["lumpSumRolloverIraBalance"] == nil {
		t.Fatalf("expected available IRA rollover forecastInputs, got %+v", fi)
	}

	// 3. Validate live complete response with annuity winner + yearlyRows (guaranteedIncome export).
	annuityWinReq := `{
		"commencementYear": 2026,
		"primary": {"birthDate": "1961-01-15", "deathAge": 95},
		"spouse": {"birthDate": "1963-06-10", "deathAge": 95},
		"options": [
			{"id": "single_life", "label": "Single Life", "monthlyBenefit": {"currency": "USD", "amount": "2400.00"}, "survivorPctBps": 0},
			{"id": "js_50", "label": "50% J&S", "monthlyBenefit": {"currency": "USD", "amount": "2100.00"}, "survivorPctBps": 5000}
		],
		"lumpSum": {"currency": "USD", "amount": "400000.00"},
		"otherOrdinaryIncome": {"currency": "USD", "amount": "50000.00"},
		"survivorOtherOrdinaryIncome": {"currency": "USD", "amount": "35000.00"},
		"includeYearlySchedule": true
	}`
	if err := reqSchema.Validate(decodeAnyJSON(t, []byte(annuityWinReq))); err != nil {
		t.Fatalf("annuity-winner request failed schema validation: %v", err)
	}
	annuityWinRaw := mustCommand(t, cfg, "", annuityWinReq, "ops", "compare-pension-elections")
	annuityWinVal := decodeAnyJSON(t, annuityWinRaw)
	if err := resSchema.Validate(annuityWinVal); err != nil {
		t.Fatalf("live annuity-winner response failed schema validation: %v", err)
	}
	annuityFI := annuityWinVal.(map[string]any)["forecastInputs"].(map[string]any)
	if annuityFI["status"] != "available" || annuityFI["guaranteedIncome"] == nil {
		t.Fatalf("expected available guaranteedIncome forecastInputs, got %+v", annuityFI)
	}

	// 4. Validate live complete response where taxable cash-out wins (forecastInputs unavailable).
	cashOutWinReq := `{
		"commencementYear": 2026,
		"primary": {"birthDate": "1961-01-15", "deathAge": 65},
		"options": [
			{"id": "single_life", "monthlyBenefit": {"currency": "USD", "amount": "1500.00"}}
		],
		"lumpSum": {"currency": "USD", "amount": "50000.00"},
		"includeTaxableCashOut": true,
		"terminalPretaxTaxRateBps": 5000
	}`
	if err := reqSchema.Validate(decodeAnyJSON(t, []byte(cashOutWinReq))); err != nil {
		t.Fatalf("cashout-winner request failed schema validation: %v", err)
	}
	cashOutWinRaw := mustCommand(t, cfg, "", cashOutWinReq, "ops", "compare-pension-elections")
	cashOutWinVal := decodeAnyJSON(t, cashOutWinRaw)
	if err := resSchema.Validate(cashOutWinVal); err != nil {
		t.Fatalf("live cashout-winner response failed schema validation: %v", err)
	}
	cashOutFI := cashOutWinVal.(map[string]any)["forecastInputs"].(map[string]any)
	if cashOutFI["status"] != "unavailable" || cashOutFI["reason"] != "taxable_cashout_not_representable" {
		t.Fatalf("expected unavailable taxable_cashout_not_representable forecastInputs, got %+v", cashOutFI)
	}

	// 5. Validate live unsupported response (Case F1: specialCircumstances).
	unsupReq := `{
		"commencementYear": 2026,
		"primary": {"birthDate": "1961-01-15", "deathAge": 85},
		"options": [
			{"id": "single_life", "monthlyBenefit": {"currency": "USD", "amount": "2400.00"}}
		],
		"specialCircumstances": ["pop_up_provision", "period_certain_guarantee"]
	}`
	if err := reqSchema.Validate(decodeAnyJSON(t, []byte(unsupReq))); err != nil {
		t.Fatalf("unsupported request failed schema validation: %v", err)
	}
	unsupResRaw := mustCommand(t, cfg, "", unsupReq, "ops", "compare-pension-elections")
	unsupResVal := decodeAnyJSON(t, unsupResRaw)
	if err := resSchema.Validate(unsupResVal); err != nil {
		t.Fatalf("live unsupported response failed schema validation: %v", err)
	}
	unsupObj := unsupResVal.(map[string]any)
	if unsupObj["status"] != "unsupported" {
		t.Fatalf("expected status=unsupported, got %v", unsupObj["status"])
	}
	for _, omitted := range []string{"ruleSummary", "actuarialSummary", "baseline", "forecastInputs", "assumptions", "exclusions"} {
		if _, present := unsupObj[omitted]; present {
			t.Fatalf("unsupported response unexpectedly included %q", omitted)
		}
	}

	// 6. Negative request schema assertions.
	type object = map[string]any
	usd := func(a string) object { return object{"currency": "USD", "amount": a} }
	baseReq := func() object {
		return object{
			"commencementYear": 2026,
			"primary":          object{"birthDate": "1961-01-15", "deathAge": 85},
			"options": []any{
				object{"id": "single_life", "monthlyBenefit": usd("2400.00")},
			},
		}
	}
	mutate := func(fn func(object)) object {
		m := baseReq()
		fn(m)
		return m
	}
	invalidRequests := []struct {
		name string
		body object
	}{
		{"commencementYear below 2026", mutate(func(m object) { m["commencementYear"] = 2025 })},
		{"commencementYear above 2100", mutate(func(m object) { m["commencementYear"] = 2101 })},
		{"primary deathAge below 40", mutate(func(m object) { m["primary"] = object{"birthDate": "1961-01-15", "deathAge": 39} })},
		{"primary deathAge above 120", mutate(func(m object) { m["primary"] = object{"birthDate": "1961-01-15", "deathAge": 121} })},
		{"spouse deathAge below 18", mutate(func(m object) { m["spouse"] = object{"birthDate": "2008-01-15", "deathAge": 17} })},
		{"empty options", mutate(func(m object) { m["options"] = []any{} })},
		{"reserved option id lump_sum_ira_rollover", mutate(func(m object) {
			m["options"] = []any{object{"id": "lump_sum_ira_rollover", "monthlyBenefit": usd("2400.00")}}
		})},
		{"reserved option id lump_sum_taxable_cashout", mutate(func(m object) {
			m["options"] = []any{object{"id": "lump_sum_taxable_cashout", "monthlyBenefit": usd("2400.00")}}
		})},
		{"zero monthlyBenefit", mutate(func(m object) {
			m["options"] = []any{object{"id": "single_life", "monthlyBenefit": usd("0.00")}}
		})},
		{"survivorPctBps above 10000", mutate(func(m object) {
			m["spouse"] = object{"birthDate": "1963-06-10", "deathAge": 90}
			m["options"] = []any{object{"id": "js", "monthlyBenefit": usd("2100.00"), "survivorPctBps": 10001}}
		})},
		{"survivorPctBps nonzero without spouse (Case F2)", mutate(func(m object) {
			m["options"] = []any{object{"id": "js_50", "monthlyBenefit": usd("2100.00"), "survivorPctBps": 5000}}
		})},
		{"colaBps above 1000", mutate(func(m object) {
			m["options"] = []any{object{"id": "sl", "monthlyBenefit": usd("2100.00"), "colaBps": 1001}}
		})},
		{"zero lumpSum", mutate(func(m object) { m["lumpSum"] = usd("0.00") })},
		{"includeTaxableCashOut without lumpSum (Case F3)", mutate(func(m object) { m["includeTaxableCashOut"] = true })},
		{"survivorOtherOrdinaryIncome without spouse", mutate(func(m object) { m["survivorOtherOrdinaryIncome"] = usd("10000.00") })},
		{"empty longevityPairs", mutate(func(m object) { m["longevityPairs"] = []any{} })},
		{"longevityPairs spouseDeathAge without spouse", mutate(func(m object) {
			m["longevityPairs"] = []any{object{"primaryDeathAge": 85, "spouseDeathAge": 90}}
		})},
		{"longevityPairs missing spouseDeathAge with spouse", mutate(func(m object) {
			m["spouse"] = object{"birthDate": "1963-06-10", "deathAge": 90}
			m["longevityPairs"] = []any{object{"primaryDeathAge": 85}}
		})},
		{"annualReturnBps above 2000", mutate(func(m object) { m["annualReturnBps"] = 2001 })},
		{"discountRateBps above 2000", mutate(func(m object) { m["discountRateBps"] = 2001 })},
		{"inflationBps above 1000", mutate(func(m object) { m["inflationBps"] = 1001 })},
		{"terminalPretaxTaxRateBps above 5000", mutate(func(m object) { m["terminalPretaxTaxRateBps"] = 5001 })},
		{"negative otherOrdinaryIncome", mutate(func(m object) { m["otherOrdinaryIncome"] = usd("-0.01") })},
		{"unknown specialCircumstances enum", mutate(func(m object) { m["specialCircumstances"] = []any{"not_a_real_code"} })},
		{"unknown top-level property", mutate(func(m object) { m["unexpected"] = true })},
	}
	for _, tc := range invalidRequests {
		if err := reqSchema.Validate(tc.body); err == nil {
			t.Errorf("requestSchema accepted invalid request (%s): %+v", tc.name, tc.body)
		}
	}

	// 7. Negative result schema assertions.
	cloneObj := func(raw []byte) object {
		return decodeAnyJSON(t, raw).(object)
	}
	badCompleteNoBaseline := cloneObj(completeRaw)
	delete(badCompleteNoBaseline, "baseline")
	if err := resSchema.Validate(badCompleteNoBaseline); err == nil {
		t.Error("resultSchema accepted status=complete without baseline")
	}

	badCompleteWithUnsupported := cloneObj(completeRaw)
	badCompleteWithUnsupported["unsupportedElections"] = unsupObj["unsupportedElections"]
	if err := resSchema.Validate(badCompleteWithUnsupported); err == nil {
		t.Error("resultSchema accepted status=complete with non-empty unsupportedElections")
	}

	badCompleteEmptyMatrix := cloneObj(completeRaw)
	badCompleteEmptyMatrix["longevityMatrix"] = []any{}
	if err := resSchema.Validate(badCompleteEmptyMatrix); err == nil {
		t.Error("resultSchema accepted status=complete with empty longevityMatrix")
	}

	badUnsupportedWithBaseline := cloneObj(unsupResRaw)
	badUnsupportedWithBaseline["baseline"] = completeObj["baseline"]
	if err := resSchema.Validate(badUnsupportedWithBaseline); err == nil {
		t.Error("resultSchema accepted status=unsupported with baseline")
	}

	badUnsupportedEmptyList := cloneObj(unsupResRaw)
	badUnsupportedEmptyList["unsupportedElections"] = []any{}
	if err := resSchema.Validate(badUnsupportedEmptyList); err == nil {
		t.Error("resultSchema accepted status=unsupported with empty unsupportedElections")
	}

	badExportBoth := cloneObj(annuityWinRaw)
	badExportBoth["forecastInputs"].(object)["lumpSumRolloverIraBalance"] = usd("400000.00")
	if err := resSchema.Validate(badExportBoth); err == nil {
		t.Error("resultSchema accepted forecastInputs with both guaranteedIncome and lumpSumRolloverIraBalance")
	}

	badExportUnavailableWithEarners := cloneObj(cashOutWinRaw)
	badExportUnavailableWithEarners["forecastInputs"].(object)["earners"] = annuityFI["earners"]
	if err := resSchema.Validate(badExportUnavailableWithEarners); err == nil {
		t.Error("resultSchema accepted unavailable forecastInputs with earners")
	}
}

func TestPensionElectionGoCLICentParityAndPointerErrors(t *testing.T) {
	cfg := cli.Config{}
	unusedDB := filepath.Join(t.TempDir(), "unused.sqlite")

	// Case D non-round cents ($1,875.07/mo, $1,550.07/mo COLA 2.5%, $250,000.03 lump sum).
	caseDJSON := `{
		"commencementYear": 2026,
		"primary": {"birthDate": "1953-04-01", "deathAge": 85},
		"spouse": {"birthDate": "1968-04-01", "deathAge": 85},
		"options": [
			{
				"id": "level_js50",
				"label": "Level 50% J&S",
				"monthlyBenefit": {"currency": "USD", "amount": "1875.07"},
				"survivorPctBps": 5000,
				"colaBps": 0
			},
			{
				"id": "cola_js50",
				"label": "2.5% COLA 50% J&S",
				"monthlyBenefit": {"currency": "USD", "amount": "1550.07"},
				"survivorPctBps": 5000,
				"colaBps": 250
			}
		],
		"lumpSum": {"currency": "USD", "amount": "250000.03"},
		"annualReturnBps": 500,
		"discountRateBps": 400,
		"inflationBps": 0,
		"terminalPretaxTaxRateBps": 2200,
		"otherOrdinaryIncome": {"currency": "USD", "amount": "40000.00"},
		"survivorOtherOrdinaryIncome": {"currency": "USD", "amount": "25000.00"},
		"includeYearlySchedule": true
	}`

	var goReq planning.PensionElectionRequest
	if err := json.Unmarshal([]byte(caseDJSON), &goReq); err != nil {
		t.Fatalf("unmarshal Go request: %v", err)
	}
	goRes, err := planning.ComparePensionElections(t.Context(), goReq)
	if err != nil {
		t.Fatalf("planning.ComparePensionElections: %v", err)
	}
	goBytes, err := json.Marshal(goRes)
	if err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	if err := cfg.Run(t.Context(), []string{"--db", unusedDB, "--json", "ops", "compare-pension-elections", "-"}, strings.NewReader(caseDJSON), &out); err != nil {
		t.Fatalf("CLI compare-pension-elections failed: %v\noutput=%s", err, out.String())
	}
	var env struct {
		APIVersion int             `json:"apiVersion"`
		OK         bool            `json:"ok"`
		Result     json.RawMessage `json:"result"`
	}
	if err := json.Unmarshal(out.Bytes(), &env); err != nil {
		t.Fatalf("unmarshal CLI envelope: %v", err)
	}
	if env.APIVersion != 1 || !env.OK {
		t.Fatalf("unexpected CLI envelope: %s", out.String())
	}
	if !bytes.Equal(goBytes, env.Result) {
		t.Fatalf("Go/CLI byte mismatch on non-round cents:\nGo : %s\nCLI: %s", string(goBytes), string(env.Result))
	}
	if _, err := os.Stat(unusedDB); !os.IsNotExist(err) {
		t.Fatalf("read-only compare-pension-elections created database file: %v", err)
	}

	// Spot-check Case D exact cent outputs.
	if goRes.Baseline == nil || len(goRes.ActuarialSummary) != 2 {
		t.Fatalf("unexpected Case D summary structure: %+v", goRes)
	}
	if goRes.ActuarialSummary[0].PreTaxActuarialEPV != planning.USDFromCents(312326_27) ||
		goRes.ActuarialSummary[1].PreTaxActuarialEPV != planning.USDFromCents(339288_41) {
		t.Fatalf("unexpected Case D EPVs: %+v", goRes.ActuarialSummary)
	}
	if goRes.Baseline.Options[0].AfterTaxPresentValue != planning.USDFromCents(268643_14) ||
		goRes.Baseline.Options[1].AfterTaxPresentValue != planning.USDFromCents(280878_33) {
		t.Fatalf("unexpected Case D PVs: level=%s cola=%s",
			goRes.Baseline.Options[0].AfterTaxPresentValue,
			goRes.Baseline.Options[1].AfterTaxPresentValue)
	}

	// Validate live Case D output against ops schema.
	_, resSchema := loadPensionContract(t, cfg)
	if err := resSchema.Validate(decodeAnyJSON(t, env.Result)); err != nil {
		t.Fatalf("Case D live response failed schema validation: %v", err)
	}

	// Structured RFC 6901 JSON pointer errors (Case F2, Case F3, unknown key, reserved ID).
	pointerCases := []struct {
		name        string
		input       string
		wantPointer string
	}{
		{
			name: "Case F2 survivorPctBps without spouse",
			input: `{
				"commencementYear": 2026,
				"primary": {"birthDate": "1961-01-15", "deathAge": 85},
				"options": [
					{"id": "js_50", "monthlyBenefit": {"currency": "USD", "amount": "2100.00"}, "survivorPctBps": 5000}
				]
			}`,
			wantPointer: "/options/0/survivorPctBps",
		},
		{
			name: "Case F3 includeTaxableCashOut without lumpSum",
			input: `{
				"commencementYear": 2026,
				"primary": {"birthDate": "1961-01-15", "deathAge": 85},
				"options": [
					{"id": "single_life", "monthlyBenefit": {"currency": "USD", "amount": "2400.00"}}
				],
				"includeTaxableCashOut": true
			}`,
			wantPointer: "/includeTaxableCashOut",
		},
		{
			name: "unknown top-level key",
			input: `{
				"commencementYear": 2026,
				"primary": {"birthDate": "1961-01-15", "deathAge": 85},
				"options": [
					{"id": "single_life", "monthlyBenefit": {"currency": "USD", "amount": "2400.00"}}
				],
				"unexpectedField": true
			}`,
			wantPointer: "/unexpectedField",
		},
		{
			name: "reserved option ID",
			input: `{
				"commencementYear": 2026,
				"primary": {"birthDate": "1961-01-15", "deathAge": 85},
				"options": [
					{"id": "lump_sum_ira_rollover", "monthlyBenefit": {"currency": "USD", "amount": "2400.00"}}
				]
			}`,
			wantPointer: "/options/0/id",
		},
	}

	for _, tc := range pointerCases {
		t.Run(tc.name, func(t *testing.T) {
			var errOut bytes.Buffer
			runErr := cfg.Run(t.Context(), []string{"--json", "ops", "compare-pension-elections", "-"}, strings.NewReader(tc.input), &errOut)
			if runErr == nil {
				t.Fatalf("expected error for %s, got success: %s", tc.name, errOut.String())
			}
			var errEnv struct {
				APIVersion int  `json:"apiVersion"`
				OK         bool `json:"ok"`
				Error      struct {
					Code    string `json:"code"`
					Message string `json:"message"`
					Pointer string `json:"pointer"`
				} `json:"error"`
			}
			if err := json.Unmarshal(errOut.Bytes(), &errEnv); err != nil {
				t.Fatalf("unmarshal error envelope: %v\nraw=%s", err, errOut.String())
			}
			if errEnv.APIVersion != 1 || errEnv.OK {
				t.Fatalf("expected apiVersion=1 ok=false, got %s", errOut.String())
			}
			if errEnv.Error.Code != "invalid_input" {
				t.Fatalf("error.code = %q, want invalid_input (raw=%s)", errEnv.Error.Code, errOut.String())
			}
			if errEnv.Error.Pointer != tc.wantPointer {
				t.Fatalf("error.pointer = %q, want %q (raw=%s)", errEnv.Error.Pointer, tc.wantPointer, errOut.String())
			}
		})
	}
}

func TestPensionElectionOperationSDKCodegen(t *testing.T) {
	cfg := cli.Config{}

	var tsOut bytes.Buffer
	if err := cfg.Run(t.Context(), []string{"ops", "typescript", "compare-pension-elections"}, strings.NewReader(""), &tsOut); err != nil {
		t.Fatalf("ops typescript compare-pension-elections: %v", err)
	}
	tsCode := tsOut.String()
	for _, want := range []string{
		"export type Request =",
		"export type Result =",
		"export type Response =",
		"commencementYear",
		"longevityMatrix",
		"actuarialSummary",
		"forecastInputs",
		"lumpSumComparison",
		"breakEvenVsSingleLife",
		"unsupportedElections",
		`"pop_up_provision"`,
		`"segment_rate_417e_recalculation"`,
		`"status": "complete"`,
		`"status": "unsupported"`,
		`"status": "available"`,
		`"status": "unavailable"`,
		"(number | null)",
	} {
		if !strings.Contains(tsCode, want) {
			t.Errorf("TypeScript output missing %q", want)
		}
	}

	var pyOut bytes.Buffer
	if err := cfg.Run(t.Context(), []string{"ops", "python", "compare-pension-elections"}, strings.NewReader(""), &pyOut); err != nil {
		t.Fatalf("ops python compare-pension-elections: %v", err)
	}
	pyCode := pyOut.String()
	for _, want := range []string{
		"class USD(TypedDict):",
		"Request",
		"Result",
		"Response",
		"commencementYear",
		"longevityMatrix",
		"actuarialSummary",
		"forecastInputs",
		"unsupportedElections",
		`Literal["complete"]`,
		`Literal["unsupported"]`,
		`Literal["available"]`,
		`Literal["unavailable"]`,
		"int | None",
	} {
		if !strings.Contains(pyCode, want) {
			t.Errorf("Python output missing %q", want)
		}
	}
}
