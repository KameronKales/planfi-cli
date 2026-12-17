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

func init() {
	registerOperationContractSuite("paycheck-pace", runPaycheckPaceOperationContracts)
}

func runPaycheckPaceOperationContracts(h *contractHarness) {
	t := h.t
	type object = contractObject

	complete := h.run("check-paycheck-pace", h.examples["check-paycheck-pace"]).(object)
	if complete["status"] != planning.PaycheckPaceStatusComplete {
		t.Fatalf("expected complete check-paycheck-pace sample, got %v", complete["status"])
	}

	unsupported := h.run("check-paycheck-pace", object{
		"taxYear":      2026,
		"filingStatus": "single",
		"earners": []object{
			{
				"id":                                   "primary",
				"age":                                  38,
				"remainingPayPeriods":                  10,
				"grossPerPaycheck":                     object{"currency": "USD", "amount": "5000.00"},
				"ytdGross":                             object{"currency": "USD", "amount": "75000.00"},
				"ytdFederalWithholding":                object{"currency": "USD", "amount": "6000.00"},
				"currentFederalWithholdingPerPaycheck": object{"currency": "USD", "amount": "400.00"},
			},
		},
		"requiredTaxTreatments": []string{"state_tax"},
	}).(object)
	if unsupported["status"] != planning.PaycheckPaceStatusUnsupported {
		t.Fatalf("expected unsupported check-paycheck-pace result, got %v", unsupported["status"])
	}
}

func loadPaycheckPaceContract(t *testing.T, cfg cli.Config) (reqSchema, resSchema *jsonschema.Resolved) {
	t.Helper()
	var spec struct {
		Name            string            `json:"name"`
		Domain          string            `json:"domain"`
		HouseholdAccess string            `json:"householdAccess"`
		RequestSchema   jsonschema.Schema `json:"requestSchema"`
		ResultSchema    jsonschema.Schema `json:"resultSchema"`
		ExampleRequest  json.RawMessage   `json:"exampleRequest"`
	}
	if err := json.Unmarshal(mustCommand(t, cfg, "", "", "ops", "schema", "-example", "check-paycheck-pace"), &spec); err != nil {
		t.Fatalf("unmarshal schema: %v", err)
	}
	if spec.Name != "check-paycheck-pace" || spec.Domain != "forecast" || spec.HouseholdAccess != "read" {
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

func TestPaycheckPaceOperationCatalogAndSchema(t *testing.T) {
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
		if entry.Name == "check-paycheck-pace" {
			found = true
			if entry.Domain != "forecast" || entry.HouseholdAccess != "read" {
				t.Fatalf("unexpected catalog entry: %+v", entry)
			}
		}
	}
	if !found {
		t.Fatalf("check-paycheck-pace not found in forecast catalog: %+v", catalog)
	}

	reqSchema, resSchema := loadPaycheckPaceContract(t, cfg)

	// 2. Validate published sample request and live complete response (Case A).
	sampleRaw := mustCommand(t, cfg, "", "", "ops", "sample", "check-paycheck-pace")
	if err := reqSchema.Validate(decodeAnyJSON(t, sampleRaw)); err != nil {
		t.Fatalf("sample request failed schema validation: %v", err)
	}
	caseARaw := mustCommand(t, cfg, "", string(sampleRaw), "ops", "check-paycheck-pace")
	caseAVal := decodeAnyJSON(t, caseARaw)
	if err := resSchema.Validate(caseAVal); err != nil {
		t.Fatalf("live Case A response failed schema validation: %v", err)
	}
	caseAObj := caseAVal.(map[string]any)
	if caseAObj["status"] != planning.PaycheckPaceStatusComplete {
		t.Fatalf("Case A status = %v, want complete", caseAObj["status"])
	}
	if caseAObj["householdHsa"] == nil {
		t.Fatalf("Case A expected householdHsa summary, got nil")
	}

	// 3. Validate live complete response for Case B (MFJ 2 earners, non-round cents,
	//    shared family HSA excess, Additional Medicare drift).
	caseBReq := `{
		"taxYear": 2026,
		"filingStatus": "married_joint",
		"earners": [
			{
				"id": "spouse-a",
				"age": 56,
				"remainingPayPeriods": 8,
				"grossPerPaycheck": {"currency": "USD", "amount": "7500.07"},
				"ytdGross": {"currency": "USD", "amount": "120000.00"},
				"ytdFederalWithholding": {"currency": "USD", "amount": "18000.00"},
				"currentFederalWithholdingPerPaycheck": {"currency": "USD", "amount": "1200.00"},
				"hsa": {
					"coverage": "family",
					"eligibleMonths": 12,
					"ytdEmployee": {"currency": "USD", "amount": "3000.00"},
					"ytdEmployer": {"currency": "USD", "amount": "1000.00"},
					"currentEmployeePerPaycheck": {"currency": "USD", "amount": "200.00"}
				}
			},
			{
				"id": "spouse-b",
				"age": 52,
				"remainingPayPeriods": 8,
				"grossPerPaycheck": {"currency": "USD", "amount": "7500.00"},
				"ytdGross": {"currency": "USD", "amount": "120000.00"},
				"ytdFederalWithholding": {"currency": "USD", "amount": "18000.00"},
				"currentFederalWithholdingPerPaycheck": {"currency": "USD", "amount": "1200.00"},
				"hsa": {
					"coverage": "family",
					"eligibleMonths": 12,
					"ytdEmployee": {"currency": "USD", "amount": "2500.00"},
					"ytdEmployer": {"currency": "USD", "amount": "500.00"},
					"currentEmployeePerPaycheck": {"currency": "USD", "amount": "250.00"}
				}
			}
		],
		"priorYear": {
			"returnFiled": true,
			"totalTax": {"currency": "USD", "amount": "58000.00"},
			"agi": {"currency": "USD", "amount": "320000.00"}
		}
	}`
	if err := reqSchema.Validate(decodeAnyJSON(t, []byte(caseBReq))); err != nil {
		t.Fatalf("Case B request failed schema validation: %v", err)
	}
	caseBRaw := mustCommand(t, cfg, "", caseBReq, "ops", "check-paycheck-pace")
	caseBVal := decodeAnyJSON(t, caseBRaw)
	if err := resSchema.Validate(caseBVal); err != nil {
		t.Fatalf("live Case B response failed schema validation: %v", err)
	}

	// 4. Validate live complete response for Case F (Single-earner MFJ seniors age 65,
	//    remainingPayPeriods=0, NIIT, negative netAdditionalMedicareDrift, omitted householdHsa
	//    and omitted W-4 per-paycheck pointers).
	caseFReq := `{
		"taxYear": 2026,
		"filingStatus": "married_joint",
		"spouseAge": 65,
		"otherOrdinaryIncome": {"currency": "USD", "amount": "10000.00"},
		"longTermCapitalGains": {"currency": "USD", "amount": "40000.00"},
		"otherNetInvestmentIncome": {"currency": "USD", "amount": "10000.00"},
		"earners": [
			{
				"id": "primary",
				"age": 65,
				"remainingPayPeriods": 0,
				"grossPerPaycheck": {"currency": "USD", "amount": "10000.00"},
				"ytdGross": {"currency": "USD", "amount": "240000.00"},
				"ytdFederalWithholding": {"currency": "USD", "amount": "38000.00"},
				"currentFederalWithholdingPerPaycheck": {"currency": "USD", "amount": "0.00"}
			}
		]
	}`
	if err := reqSchema.Validate(decodeAnyJSON(t, []byte(caseFReq))); err != nil {
		t.Fatalf("Case F request failed schema validation: %v", err)
	}
	caseFRaw := mustCommand(t, cfg, "", caseFReq, "ops", "check-paycheck-pace")
	caseFVal := decodeAnyJSON(t, caseFRaw)
	if err := resSchema.Validate(caseFVal); err != nil {
		t.Fatalf("live Case F response failed schema validation: %v", err)
	}
	caseFObj := caseFVal.(map[string]any)
	if _, hasHSA := caseFObj["householdHsa"]; hasHSA {
		t.Fatalf("Case F unexpectedly included householdHsa: %v", caseFObj["householdHsa"])
	}

	// 5. Validate live fail-closed unsupported response (requiredTaxTreatments).
	unsupReq := `{
		"taxYear": 2026,
		"filingStatus": "single",
		"earners": [
			{
				"id": "primary",
				"age": 38,
				"remainingPayPeriods": 10,
				"grossPerPaycheck": {"currency": "USD", "amount": "5000.00"},
				"ytdGross": {"currency": "USD", "amount": "75000.00"},
				"ytdFederalWithholding": {"currency": "USD", "amount": "6000.00"},
				"currentFederalWithholdingPerPaycheck": {"currency": "USD", "amount": "400.00"}
			}
		],
		"requiredTaxTreatments": ["state_tax", "amt"]
	}`
	if err := reqSchema.Validate(decodeAnyJSON(t, []byte(unsupReq))); err != nil {
		t.Fatalf("unsupported request failed schema validation: %v", err)
	}
	unsupResRaw := mustCommand(t, cfg, "", unsupReq, "ops", "check-paycheck-pace")
	unsupResVal := decodeAnyJSON(t, unsupResRaw)
	if err := resSchema.Validate(unsupResVal); err != nil {
		t.Fatalf("live unsupported response failed schema validation: %v", err)
	}
	unsupObj := unsupResVal.(map[string]any)
	if unsupObj["status"] != planning.PaycheckPaceStatusUnsupported {
		t.Fatalf("expected status=unsupported, got %v", unsupObj["status"])
	}
	for _, omitted := range []string{"federalTax", "safeHarbor", "earners", "householdHsa", "exclusions", "assumptions"} {
		if _, present := unsupObj[omitted]; present {
			t.Fatalf("unsupported response unexpectedly included %q", omitted)
		}
	}

	// 6. Negative request schema assertions.
	type object = map[string]any
	usd := func(a string) object { return object{"currency": "USD", "amount": a} }
	baseEarner := func(id string) object {
		return object{
			"id":                                   id,
			"age":                                  38,
			"remainingPayPeriods":                  10,
			"grossPerPaycheck":                     usd("5000.00"),
			"ytdGross":                             usd("75000.00"),
			"ytdFederalWithholding":                usd("6000.00"),
			"currentFederalWithholdingPerPaycheck": usd("400.00"),
		}
	}
	baseReq := func() object {
		return object{
			"taxYear":      2026,
			"filingStatus": "single",
			"earners":      []any{baseEarner("primary")},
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
		{"taxYear 2025", mutate(func(m object) { m["taxYear"] = 2025 })},
		{"taxYear 2027", mutate(func(m object) { m["taxYear"] = 2027 })},
		{"unknown filingStatus", mutate(func(m object) { m["filingStatus"] = "qualifying_surviving_spouse" })},
		{"empty earners", mutate(func(m object) { m["earners"] = []any{} })},
		{"two earners on single", mutate(func(m object) { m["earners"] = []any{baseEarner("a"), baseEarner("b")} })},
		{"spouseAge on single", mutate(func(m object) { m["spouseAge"] = 40 })},
		{"spouseAge on 2-earner MFJ", mutate(func(m object) {
			m["filingStatus"] = "married_joint"
			m["spouseAge"] = 40
			m["earners"] = []any{baseEarner("a"), baseEarner("b")}
		})},
		{"primarySpouseHsaFamilyShare on single", mutate(func(m object) {
			m["primarySpouseHsaFamilyShare"] = usd("4000.00")
		})},
		{"primarySpouseHsaFamilyShare on 1-earner MFJ", mutate(func(m object) {
			m["filingStatus"] = "married_joint"
			m["primarySpouseHsaFamilyShare"] = usd("4000.00")
		})},
		{"remainingPayPeriods above 53", mutate(func(m object) {
			e := baseEarner("primary")
			e["remainingPayPeriods"] = 54
			m["earners"] = []any{e}
		})},
		{"negative grossPerPaycheck", mutate(func(m object) {
			e := baseEarner("primary")
			e["grossPerPaycheck"] = usd("-1.00")
			m["earners"] = []any{e}
		})},
		{"401k matchRateBps zero", mutate(func(m object) {
			e := baseEarner("primary")
			e["k401"] = object{
				"employerMatch": object{
					"tiers": []any{object{"matchRateBps": 0, "upToGrossPctBps": 400}},
				},
			}
			m["earners"] = []any{e}
		})},
		{"HSA lastMonthRule with 0 eligibleMonths", mutate(func(m object) {
			e := baseEarner("primary")
			e["hsa"] = object{
				"coverage":       "self_only",
				"eligibleMonths": 0,
				"lastMonthRule":  true,
			}
			m["earners"] = []any{e}
		})},
		{"unknown requiredTaxTreatments code", mutate(func(m object) {
			m["requiredTaxTreatments"] = []any{"crypto_staking"}
		})},
		{"duplicate requiredTaxTreatments", mutate(func(m object) {
			m["requiredTaxTreatments"] = []any{"state_tax", "state_tax"}
		})},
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
	badCompleteNoTax := cloneObj(caseARaw)
	delete(badCompleteNoTax, "federalTax")
	if err := resSchema.Validate(badCompleteNoTax); err == nil {
		t.Error("resultSchema accepted status=complete without federalTax")
	}

	badCompleteWithUnsupported := cloneObj(caseARaw)
	badCompleteWithUnsupported["unsupportedElections"] = unsupObj["unsupportedElections"]
	if err := resSchema.Validate(badCompleteWithUnsupported); err == nil {
		t.Error("resultSchema accepted status=complete with non-empty unsupportedElections")
	}

	badUnsupportedWithTax := cloneObj(unsupResRaw)
	badUnsupportedWithTax["federalTax"] = caseAObj["federalTax"]
	if err := resSchema.Validate(badUnsupportedWithTax); err == nil {
		t.Error("resultSchema accepted status=unsupported with federalTax")
	}

	badUnsupportedWithHSA := cloneObj(unsupResRaw)
	badUnsupportedWithHSA["householdHsa"] = caseAObj["householdHsa"]
	if err := resSchema.Validate(badUnsupportedWithHSA); err == nil {
		t.Error("resultSchema accepted status=unsupported with householdHsa")
	}

	badUnsupportedEmptyList := cloneObj(unsupResRaw)
	badUnsupportedEmptyList["unsupportedElections"] = []any{}
	if err := resSchema.Validate(badUnsupportedEmptyList); err == nil {
		t.Error("resultSchema accepted status=unsupported with empty unsupportedElections")
	}

	badUnsupportedWithWarnings := cloneObj(unsupResRaw)
	badUnsupportedWithWarnings["warnings"] = caseAObj["warnings"]
	if err := resSchema.Validate(badUnsupportedWithWarnings); err == nil {
		t.Error("resultSchema accepted status=unsupported with non-empty warnings")
	}
}

func TestPaycheckPaceGoCLICentParityAndPointerErrors(t *testing.T) {
	cfg := cli.Config{}
	unusedDB := filepath.Join(t.TempDir(), "unused.sqlite")

	// Case B non-round cents ($7,500.07/paycheck, MFJ 2 earners, shared family HSA,
	// Additional Medicare drift $915.76).
	caseBJSON := `{
		"taxYear": 2026,
		"filingStatus": "married_joint",
		"earners": [
			{
				"id": "spouse-a",
				"age": 56,
				"remainingPayPeriods": 8,
				"grossPerPaycheck": {"currency": "USD", "amount": "7500.07"},
				"ytdGross": {"currency": "USD", "amount": "120000.00"},
				"ytdFederalWithholding": {"currency": "USD", "amount": "18000.00"},
				"currentFederalWithholdingPerPaycheck": {"currency": "USD", "amount": "1200.00"},
				"hsa": {
					"coverage": "family",
					"eligibleMonths": 12,
					"ytdEmployee": {"currency": "USD", "amount": "3000.00"},
					"ytdEmployer": {"currency": "USD", "amount": "1000.00"},
					"currentEmployeePerPaycheck": {"currency": "USD", "amount": "200.00"}
				}
			},
			{
				"id": "spouse-b",
				"age": 52,
				"remainingPayPeriods": 8,
				"grossPerPaycheck": {"currency": "USD", "amount": "7500.00"},
				"ytdGross": {"currency": "USD", "amount": "120000.00"},
				"ytdFederalWithholding": {"currency": "USD", "amount": "18000.00"},
				"currentFederalWithholdingPerPaycheck": {"currency": "USD", "amount": "1200.00"},
				"hsa": {
					"coverage": "family",
					"eligibleMonths": 12,
					"ytdEmployee": {"currency": "USD", "amount": "2500.00"},
					"ytdEmployer": {"currency": "USD", "amount": "500.00"},
					"currentEmployeePerPaycheck": {"currency": "USD", "amount": "250.00"}
				}
			}
		],
		"priorYear": {
			"returnFiled": true,
			"totalTax": {"currency": "USD", "amount": "58000.00"},
			"agi": {"currency": "USD", "amount": "320000.00"}
		}
	}`

	var goReq planning.PaycheckPaceRequest
	if err := json.Unmarshal([]byte(caseBJSON), &goReq); err != nil {
		t.Fatalf("unmarshal Go request: %v", err)
	}
	goRes, err := planning.CheckPaycheckPace(t.Context(), goReq)
	if err != nil {
		t.Fatalf("planning.CheckPaycheckPace: %v", err)
	}
	goBytes, err := json.Marshal(goRes)
	if err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	if err := cfg.Run(t.Context(), []string{"--db", unusedDB, "--json", "ops", "check-paycheck-pace", "-"}, strings.NewReader(caseBJSON), &out); err != nil {
		t.Fatalf("CLI check-paycheck-pace failed: %v\noutput=%s", err, out.String())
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
		t.Fatalf("Go/CLI byte mismatch on Case B non-round cents:\nGo : %s\nCLI: %s", string(goBytes), string(env.Result))
	}
	if _, err := os.Stat(unusedDB); !os.IsNotExist(err) {
		t.Fatalf("standalone read-only check-paycheck-pace created database file: %v", err)
	}

	// Spot-check Case B exact-cent outputs.
	if goRes.FederalTax == nil || goRes.SafeHarbor == nil || goRes.HouseholdHSA == nil || len(goRes.Earners) != 2 {
		t.Fatalf("unexpected Case B structure: %+v", goRes)
	}
	if goRes.FederalTax.ProjectedGrossW2Wages != planning.USDFromCents(360000_56) ||
		goRes.FederalTax.ProjectedTotalFederalTax != planning.USDFromCents(62803_89) ||
		goRes.FederalTax.NetAdditionalMedicareDrift != planning.USDFromCents(915_76) ||
		goRes.FederalTax.ProjectedBalanceDue != planning.USDFromCents(7603_89) {
		t.Fatalf("unexpected Case B federalTax: %+v", goRes.FederalTax)
	}
	if goRes.Earners[0].W4Step4cExtraPerPaycheckForSafeHarbor == nil ||
		*goRes.Earners[0].W4Step4cExtraPerPaycheckForSafeHarbor != planning.USDFromCents(165_44) ||
		goRes.Earners[0].W4Step4cExtraPerPaycheckForZeroBalance == nil ||
		*goRes.Earners[0].W4Step4cExtraPerPaycheckForZeroBalance != planning.USDFromCents(950_49) {
		t.Fatalf("unexpected Case B spouse-a W-4: %+v", goRes.Earners[0])
	}
	if goRes.HouseholdHSA.CombinedExcessContributions != planning.USDFromCents(850_00) {
		t.Fatalf("unexpected Case B householdHsa: %+v", goRes.HouseholdHSA)
	}

	// Validate live Case B output against ops schema.
	_, resSchema := loadPaycheckPaceContract(t, cfg)
	if err := resSchema.Validate(decodeAnyJSON(t, env.Result)); err != nil {
		t.Fatalf("Case B live response failed schema validation: %v", err)
	}

	// Structured RFC 6901 JSON pointer errors via CLI.
	pointerCases := []struct {
		name        string
		input       string
		wantPointer string
	}{
		{
			name: "unsupported taxYear 2025",
			input: `{
				"taxYear": 2025,
				"filingStatus": "single",
				"earners": [{
					"id": "primary", "age": 38, "remainingPayPeriods": 10,
					"grossPerPaycheck": {"currency": "USD", "amount": "5000.00"},
					"ytdGross": {"currency": "USD", "amount": "75000.00"},
					"ytdFederalWithholding": {"currency": "USD", "amount": "6000.00"},
					"currentFederalWithholdingPerPaycheck": {"currency": "USD", "amount": "400.00"}
				}]
			}`,
			wantPointer: "/taxYear",
		},
		{
			name: "invalid filingStatus",
			input: `{
				"filingStatus": "invalid",
				"earners": [{
					"id": "primary", "age": 38, "remainingPayPeriods": 10,
					"grossPerPaycheck": {"currency": "USD", "amount": "5000.00"},
					"ytdGross": {"currency": "USD", "amount": "75000.00"},
					"ytdFederalWithholding": {"currency": "USD", "amount": "6000.00"},
					"currentFederalWithholdingPerPaycheck": {"currency": "USD", "amount": "400.00"}
				}]
			}`,
			wantPointer: "/filingStatus",
		},
		{
			name: "spouseAge on single filingStatus",
			input: `{
				"filingStatus": "single",
				"spouseAge": 40,
				"earners": [{
					"id": "primary", "age": 38, "remainingPayPeriods": 10,
					"grossPerPaycheck": {"currency": "USD", "amount": "5000.00"},
					"ytdGross": {"currency": "USD", "amount": "75000.00"},
					"ytdFederalWithholding": {"currency": "USD", "amount": "6000.00"},
					"currentFederalWithholdingPerPaycheck": {"currency": "USD", "amount": "400.00"}
				}]
			}`,
			wantPointer: "/spouseAge",
		},
		{
			name: "remainingPayPeriods out of bounds",
			input: `{
				"filingStatus": "single",
				"earners": [{
					"id": "primary", "age": 38, "remainingPayPeriods": 54,
					"grossPerPaycheck": {"currency": "USD", "amount": "5000.00"},
					"ytdGross": {"currency": "USD", "amount": "75000.00"},
					"ytdFederalWithholding": {"currency": "USD", "amount": "6000.00"},
					"currentFederalWithholdingPerPaycheck": {"currency": "USD", "amount": "400.00"}
				}]
			}`,
			wantPointer: "/earners/0/remainingPayPeriods",
		},
		{
			name: "invalid 401k matchRateBps",
			input: `{
				"filingStatus": "single",
				"earners": [{
					"id": "primary", "age": 38, "remainingPayPeriods": 10,
					"grossPerPaycheck": {"currency": "USD", "amount": "5000.00"},
					"ytdGross": {"currency": "USD", "amount": "75000.00"},
					"ytdFederalWithholding": {"currency": "USD", "amount": "6000.00"},
					"currentFederalWithholdingPerPaycheck": {"currency": "USD", "amount": "400.00"},
					"k401": {
						"employerMatch": {
							"tiers": [{"matchRateBps": 0, "upToGrossPctBps": 400}]
						}
					}
				}]
			}`,
			wantPointer: "/earners/0/k401/employerMatch/tiers/0/matchRateBps",
		},
		{
			name: "HSA lastMonthRule with zero eligibleMonths",
			input: `{
				"filingStatus": "single",
				"earners": [{
					"id": "primary", "age": 38, "remainingPayPeriods": 10,
					"grossPerPaycheck": {"currency": "USD", "amount": "5000.00"},
					"ytdGross": {"currency": "USD", "amount": "75000.00"},
					"ytdFederalWithholding": {"currency": "USD", "amount": "6000.00"},
					"currentFederalWithholdingPerPaycheck": {"currency": "USD", "amount": "400.00"},
					"hsa": {
						"coverage": "self_only",
						"eligibleMonths": 0,
						"lastMonthRule": true
					}
				}]
			}`,
			wantPointer: "/earners/0/hsa/eligibleMonths",
		},
		{
			name: "primarySpouseHsaFamilyShare invalid for single",
			input: `{
				"filingStatus": "single",
				"primarySpouseHsaFamilyShare": {"currency": "USD", "amount": "4000.00"},
				"earners": [{
					"id": "primary", "age": 38, "remainingPayPeriods": 10,
					"grossPerPaycheck": {"currency": "USD", "amount": "5000.00"},
					"ytdGross": {"currency": "USD", "amount": "75000.00"},
					"ytdFederalWithholding": {"currency": "USD", "amount": "6000.00"},
					"currentFederalWithholdingPerPaycheck": {"currency": "USD", "amount": "400.00"}
				}]
			}`,
			wantPointer: "/primarySpouseHsaFamilyShare",
		},
		{
			name: "unknown requiredTaxTreatments entry",
			input: `{
				"filingStatus": "single",
				"earners": [{
					"id": "primary", "age": 38, "remainingPayPeriods": 10,
					"grossPerPaycheck": {"currency": "USD", "amount": "5000.00"},
					"ytdGross": {"currency": "USD", "amount": "75000.00"},
					"ytdFederalWithholding": {"currency": "USD", "amount": "6000.00"},
					"currentFederalWithholdingPerPaycheck": {"currency": "USD", "amount": "400.00"}
				}],
				"requiredTaxTreatments": ["not_a_real_treatment"]
			}`,
			wantPointer: "/requiredTaxTreatments/0",
		},
		{
			name: "unknown top-level field",
			input: `{
				"filingStatus": "single",
				"earners": [{
					"id": "primary", "age": 38, "remainingPayPeriods": 10,
					"grossPerPaycheck": {"currency": "USD", "amount": "5000.00"},
					"ytdGross": {"currency": "USD", "amount": "75000.00"},
					"ytdFederalWithholding": {"currency": "USD", "amount": "6000.00"},
					"currentFederalWithholdingPerPaycheck": {"currency": "USD", "amount": "400.00"}
				}],
				"unexpectedField": true
			}`,
			wantPointer: "/unexpectedField",
		},
		{
			name: "null optional object rejected strictly",
			input: `{
				"filingStatus": "single",
				"earners": [{
					"id": "primary", "age": 38, "remainingPayPeriods": 10,
					"grossPerPaycheck": {"currency": "USD", "amount": "5000.00"},
					"ytdGross": {"currency": "USD", "amount": "75000.00"},
					"ytdFederalWithholding": {"currency": "USD", "amount": "6000.00"},
					"currentFederalWithholdingPerPaycheck": {"currency": "USD", "amount": "400.00"},
					"k401": null
				}]
			}`,
			wantPointer: "/earners/0/k401",
		},
	}

	for _, tc := range pointerCases {
		t.Run(tc.name, func(t *testing.T) {
			var errOut bytes.Buffer
			runErr := cfg.Run(t.Context(), []string{"--json", "ops", "check-paycheck-pace", "-"}, strings.NewReader(tc.input), &errOut)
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

func TestPaycheckPaceOperationSDKCodegen(t *testing.T) {
	cfg := cli.Config{}

	var tsOut bytes.Buffer
	if err := cfg.Run(t.Context(), []string{"ops", "typescript", "check-paycheck-pace"}, strings.NewReader(""), &tsOut); err != nil {
		t.Fatalf("ops typescript check-paycheck-pace: %v", err)
	}
	tsCode := tsOut.String()
	for _, want := range []string{
		"export type Request =",
		"export type Result =",
		"export type Response =",
		"filingStatus",
		"federalTax",
		"safeHarbor",
		"householdHsa",
		"unsupportedElections",
		`"below_1000_threshold"`,
		`"current_year_90"`,
		`"prior_year_100"`,
		`"prior_year_110"`,
		`"early_401k_cap_out_match_forfeiture"`,
		`"hsa_mid_year_coverage_change"`,
		`"status": "complete"`,
		`"status": "unsupported"`,
	} {
		if !strings.Contains(tsCode, want) {
			t.Errorf("TypeScript output missing %q", want)
		}
	}

	var pyOut bytes.Buffer
	if err := cfg.Run(t.Context(), []string{"ops", "python", "check-paycheck-pace"}, strings.NewReader(""), &pyOut); err != nil {
		t.Fatalf("ops python check-paycheck-pace: %v", err)
	}
	pyCode := pyOut.String()
	for _, want := range []string{
		"class USD(TypedDict):",
		"Request",
		"Result",
		"Response",
		"filingStatus",
		"federalTax",
		"safeHarbor",
		"householdHsa",
		"unsupportedElections",
		`Literal["complete"]`,
		`Literal["unsupported"]`,
		`"below_1000_threshold"`,
		`"early_401k_cap_out_match_forfeiture"`,
	} {
		if !strings.Contains(pyCode, want) {
			t.Errorf("Python output missing %q", want)
		}
	}
}
