package cli_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/cli"
	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/household/memory"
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
		{"negative alertMaterialityUsd", mutate(func(m object) {
			m["alertMaterialityUsd"] = usd("-0.01")
		})},
		{"empty taxPriorityOrder", mutate(func(m object) {
			m["taxPriorityOrder"] = []any{}
		})},
		{"unknown taxPriorityOrder token", mutate(func(m object) {
			m["taxPriorityOrder"] = []any{"401k_match", "crypto"}
		})},
		{"duplicate taxPriorityOrder token", mutate(func(m object) {
			m["taxPriorityOrder"] = []any{"hsa", "hsa"}
		})},
		{"unknown top-level property", mutate(func(m object) { m["unexpected"] = true })},
	}
	for _, tc := range invalidRequests {
		if err := reqSchema.Validate(tc.body); err == nil {
			t.Errorf("requestSchema accepted invalid request (%s): %+v", tc.name, tc.body)
		}
	}

	// Positive request schema assertions with optional mandate override fields.
	for _, validBody := range []object{
		mutate(func(m object) { m["alertMaterialityUsd"] = usd("0.00") }),
		mutate(func(m object) {
			m["alertMaterialityUsd"] = usd("500.00")
			m["taxPriorityOrder"] = []any{"401k_match", "hsa", "401k_max"}
		}),
	} {
		if err := reqSchema.Validate(validBody); err != nil {
			t.Errorf("requestSchema rejected valid mandate override request: %v", err)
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

	badUnsupportedWithGuidance := cloneObj(unsupResRaw)
	badUnsupportedWithGuidance["mandateGuidance"] = object{
		"alertMaterialityUsd":       usd("500.00"),
		"withholdingDriftMaterial":  true,
		"prioritizedPayrollBuckets": []any{"401k_match"},
	}
	if err := resSchema.Validate(badUnsupportedWithGuidance); err == nil {
		t.Error("resultSchema accepted status=unsupported with mandateGuidance")
	}

	badUnsupportedWithMandateApplied := cloneObj(unsupResRaw)
	badUnsupportedWithMandateApplied["mandateApplied"] = object{
		"revision":       "1",
		"effectiveAt":    "2026-06-01",
		"hydratedFields": []any{"alertMaterialityUsd"},
	}
	if err := resSchema.Validate(badUnsupportedWithMandateApplied); err == nil {
		t.Error("resultSchema accepted status=unsupported with mandateApplied")
	}

	badCompleteMandateGuidance := cloneObj(caseARaw)
	badCompleteMandateGuidance["mandateGuidance"] = object{
		"withholdingDriftMaterial":  true,
		"prioritizedPayrollBuckets": []any{"roth_ira"},
	}
	if err := resSchema.Validate(badCompleteMandateGuidance); err == nil {
		t.Error("resultSchema accepted non-payroll bucket in mandateGuidance.prioritizedPayrollBuckets")
	}

	badCompleteMandateApplied := cloneObj(caseARaw)
	badCompleteMandateApplied["mandateApplied"] = object{
		"revision":       "0",
		"effectiveAt":    "2026-06-01",
		"hydratedFields": []any{"alertMaterialityUsd"},
	}
	if err := resSchema.Validate(badCompleteMandateApplied); err == nil {
		t.Error("resultSchema accepted revision 0 in mandateApplied")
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
		{
			name: "negative alertMaterialityUsd",
			input: `{
				"filingStatus": "single",
				"earners": [{
					"id": "primary", "age": 38, "remainingPayPeriods": 10,
					"grossPerPaycheck": {"currency": "USD", "amount": "5000.00"},
					"ytdGross": {"currency": "USD", "amount": "75000.00"},
					"ytdFederalWithholding": {"currency": "USD", "amount": "6000.00"},
					"currentFederalWithholdingPerPaycheck": {"currency": "USD", "amount": "400.00"}
				}],
				"alertMaterialityUsd": {"currency": "USD", "amount": "-0.01"}
			}`,
			wantPointer: "/alertMaterialityUsd",
		},
		{
			name: "empty taxPriorityOrder rejected",
			input: `{
				"filingStatus": "single",
				"earners": [{
					"id": "primary", "age": 38, "remainingPayPeriods": 10,
					"grossPerPaycheck": {"currency": "USD", "amount": "5000.00"},
					"ytdGross": {"currency": "USD", "amount": "75000.00"},
					"ytdFederalWithholding": {"currency": "USD", "amount": "6000.00"},
					"currentFederalWithholdingPerPaycheck": {"currency": "USD", "amount": "400.00"}
				}],
				"taxPriorityOrder": []
			}`,
			wantPointer: "/taxPriorityOrder",
		},
		{
			name: "unknown taxPriorityOrder token",
			input: `{
				"filingStatus": "single",
				"earners": [{
					"id": "primary", "age": 38, "remainingPayPeriods": 10,
					"grossPerPaycheck": {"currency": "USD", "amount": "5000.00"},
					"ytdGross": {"currency": "USD", "amount": "75000.00"},
					"ytdFederalWithholding": {"currency": "USD", "amount": "6000.00"},
					"currentFederalWithholdingPerPaycheck": {"currency": "USD", "amount": "400.00"}
				}],
				"taxPriorityOrder": ["401k_match", "unknown_bucket"]
			}`,
			wantPointer: "/taxPriorityOrder/1",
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
		"alertMaterialityUsd",
		"taxPriorityOrder",
		"mandateGuidance",
		"withholdingDriftMaterial",
		"prioritizedPayrollBuckets",
		"mandateApplied",
		"hydratedFields",
		"useTaxYearPosition",
		"asOf",
		"taxYearPositionApplied",
		`"tax_year_net_capital_loss_present"`,
		`"tax_year_k1_complex_items_excluded"`,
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
		"alertMaterialityUsd",
		"taxPriorityOrder",
		"mandateGuidance",
		"withholdingDriftMaterial",
		"prioritizedPayrollBuckets",
		"mandateApplied",
		"hydratedFields",
		"useTaxYearPosition",
		"asOf",
		"taxYearPositionApplied",
		`"tax_year_net_capital_loss_present"`,
		`"tax_year_k1_complex_items_excluded"`,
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

func TestPaycheckPaceCLIMandateHydrationZeroDBAndOverrides(t *testing.T) {
	cfg := cli.Config{}
	reqSchema, resSchema := loadPaycheckPaceContract(t, cfg)
	sampleRaw := mustCommand(t, cfg, "", "", "ops", "sample", "check-paycheck-pace")

	var sampleReq planning.PaycheckPaceRequest
	if err := json.Unmarshal(sampleRaw, &sampleReq); err != nil {
		t.Fatalf("unmarshal sample request: %v", err)
	}
	statelessGoRes, err := planning.CheckPaycheckPace(t.Context(), sampleReq)
	if err != nil {
		t.Fatalf("stateless Go CheckPaycheckPace: %v", err)
	}
	statelessGoBytes, err := json.Marshal(statelessGoRes)
	if err != nil {
		t.Fatal(err)
	}

	// 1. Zero-DB stateless fallback via non-existent --db path and non-existent PLANFI_DB env.
	nonExistentDB := filepath.Join(t.TempDir(), "never-created.sqlite")
	statelessCLIRaw := mustCommand(t, cfg, nonExistentDB, string(sampleRaw), "ops", "check-paycheck-pace")
	if !bytes.Equal(statelessGoBytes, statelessCLIRaw) {
		t.Fatalf("stateless --db fallback mismatch:\nGo : %s\nCLI: %s", statelessGoBytes, statelessCLIRaw)
	}
	if _, err := os.Stat(nonExistentDB); !os.IsNotExist(err) {
		t.Fatalf("non-existent --db check-paycheck-pace created file: %v", err)
	}

	envNonExistentDB := filepath.Join(t.TempDir(), "env-never-created.sqlite")
	t.Setenv("PLANFI_DB", envNonExistentDB)
	envFallbackRaw := mustCommand(t, cfg, "", string(sampleRaw), "ops", "check-paycheck-pace")
	if !bytes.Equal(statelessGoBytes, envFallbackRaw) {
		t.Fatalf("stateless PLANFI_DB fallback mismatch:\nGo : %s\nCLI: %s", statelessGoBytes, envFallbackRaw)
	}
	if _, err := os.Stat(envNonExistentDB); !os.IsNotExist(err) {
		t.Fatalf("non-existent PLANFI_DB check-paycheck-pace created file: %v", err)
	}

	// 2. Non-file DSN (registered custom scheme) opens read-only and hydrates active mandate.
	memStore := memory.New()
	hMem, err := planning.WithStore(memStore)
	if err != nil {
		t.Fatalf("WithStore: %v", err)
	}
	if _, err := hMem.SaveHouseholdMandate(t.Context(), planning.SaveHouseholdMandateRequest{
		EffectiveAt: "2026-06-01",
		Payload: planning.HouseholdMandate{
			CashReserveFloor:    planning.USDFromCents(20000_00),
			CashReserveTarget:   planning.USDFromCents(30000_00),
			MonthlyInvestTarget: planning.USDFromCents(2000_00),
			AllocationTargets: []planning.MandateAllocationTarget{
				{AssetClass: "us_equity", TargetBps: 7000, BandBps: 500},
				{AssetClass: "bonds", TargetBps: 3000, BandBps: 500},
			},
			MaxSingleStockBps:           1000,
			MinUmbrellaCoverageRatioBps: 10000,
			TaxPriorityOrder:            []string{planning.TaxPriorityHSA, planning.TaxPriority401kMatch, planning.TaxPriority401kMax},
			AlertMaterialityUSD:         planning.USDFromCents(500_00),
			FamilyPriorities:            []string{"Prioritize HSA"},
		},
	}); err != nil {
		t.Fatalf("SaveHouseholdMandate(mem): %v", err)
	}
	const testScheme = "paycheckmem880"
	_ = planning.RegisterStore(testScheme, func(context.Context, string) (household.Store, error) {
		return memStore, nil
	})
	dsnRaw := mustCommand(t, cfg, testScheme+"://household", string(sampleRaw), "ops", "check-paycheck-pace")
	if err := resSchema.Validate(decodeAnyJSON(t, dsnRaw)); err != nil {
		t.Fatalf("non-file DSN result failed schema validation: %v", err)
	}
	var dsnRes planning.PaycheckPaceResult
	if err := json.Unmarshal(dsnRaw, &dsnRes); err != nil {
		t.Fatalf("unmarshal DSN result: %v", err)
	}
	if dsnRes.MandateApplied == nil || dsnRes.MandateGuidance == nil ||
		!slices.Equal(dsnRes.MandateGuidance.PrioritizedPayrollBuckets, []string{planning.TaxPriorityHSA, planning.TaxPriority401kMatch, planning.TaxPriority401kMax}) {
		t.Fatalf("unexpected non-file DSN hydrated result: guidance=%+v applied=%+v", dsnRes.MandateGuidance, dsnRes.MandateApplied)
	}

	// 3. Existing SQLite DB: Mode 1 (no mandate), Mode 2 (active mandate), Mode 3 (explicit overrides).
	requireSQLite(t)
	dbPath := filepath.Join(t.TempDir(), "paycheck-mandate.sqlite")
	h, err := planning.Open(t.Context(), dbPath)
	if err != nil {
		t.Fatalf("Open(sqlite): %v", err)
	}
	if err := h.Close(); err != nil {
		t.Fatalf("Close(empty): %v", err)
	}

	// Mode 1: Existing SQLite DB with no mandate -> 0-byte diff vs stateless, DB file bytes untouched.
	beforeEmpty, err := os.ReadFile(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	beforeEmptySum := sha256.Sum256(beforeEmpty)
	emptyDBRaw := mustCommand(t, cfg, dbPath, string(sampleRaw), "ops", "check-paycheck-pace")
	if !bytes.Equal(statelessGoBytes, emptyDBRaw) {
		t.Fatalf("Mode 1 SQLite no-mandate mismatch:\nGo : %s\nCLI: %s", statelessGoBytes, emptyDBRaw)
	}
	afterEmpty, err := os.ReadFile(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if sha256.Sum256(afterEmpty) != beforeEmptySum {
		t.Fatal("Mode 1 read-only CLI call mutated SQLite DB bytes")
	}

	// Mode 2: Save active mandate ($500.00 materiality, HSA -> 401k_match -> 401k_max).
	h, err = planning.Open(t.Context(), dbPath)
	if err != nil {
		t.Fatalf("Open(sqlite write): %v", err)
	}
	savedMandate, err := h.SaveHouseholdMandate(t.Context(), planning.SaveHouseholdMandateRequest{
		EffectiveAt: "2026-06-01",
		Payload: planning.HouseholdMandate{
			CashReserveFloor:    planning.USDFromCents(20000_00),
			CashReserveTarget:   planning.USDFromCents(30000_00),
			MonthlyInvestTarget: planning.USDFromCents(2000_00),
			AllocationTargets: []planning.MandateAllocationTarget{
				{AssetClass: "us_equity", TargetBps: 7000, BandBps: 500},
				{AssetClass: "bonds", TargetBps: 3000, BandBps: 500},
			},
			MaxSingleStockBps:           1000,
			MinUmbrellaCoverageRatioBps: 10000,
			TaxPriorityOrder: []string{
				planning.TaxPriorityEmergencyCash,
				planning.TaxPriorityHSA,
				planning.TaxPriority401kMatch,
				planning.TaxPriority401kMax,
			},
			AlertMaterialityUSD: planning.USDFromCents(500_00),
			FamilyPriorities:    []string{"Max HSA before 401k match"},
		},
	})
	if err != nil {
		h.Close()
		t.Fatalf("SaveHouseholdMandate(sqlite): %v", err)
	}
	hydratedGoRes, err := h.CheckPaycheckPace(t.Context(), sampleReq)
	if err != nil {
		h.Close()
		t.Fatalf("Go h.CheckPaycheckPace: %v", err)
	}
	hydratedGoBytes, err := json.Marshal(hydratedGoRes)
	if err != nil {
		h.Close()
		t.Fatal(err)
	}
	if err := h.Close(); err != nil {
		t.Fatalf("Close(after mandate): %v", err)
	}

	beforeHydrated, err := os.ReadFile(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	beforeHydratedSum := sha256.Sum256(beforeHydrated)

	hydratedCLIRaw := mustCommand(t, cfg, dbPath, string(sampleRaw), "ops", "check-paycheck-pace")
	if err := resSchema.Validate(decodeAnyJSON(t, hydratedCLIRaw)); err != nil {
		t.Fatalf("Mode 2 CLI hydrated response failed schema validation: %v", err)
	}
	if !bytes.Equal(hydratedGoBytes, hydratedCLIRaw) {
		t.Fatalf("Mode 2 Go/CLI byte mismatch:\nGo : %s\nCLI: %s", hydratedGoBytes, hydratedCLIRaw)
	}
	var hydratedCLI planning.PaycheckPaceResult
	if err := json.Unmarshal(hydratedCLIRaw, &hydratedCLI); err != nil {
		t.Fatal(err)
	}
	if hydratedCLI.MandateApplied == nil ||
		hydratedCLI.MandateApplied.Revision != savedMandate.Revision ||
		hydratedCLI.MandateApplied.EffectiveAt != "2026-06-01" ||
		!slices.Equal(hydratedCLI.MandateApplied.HydratedFields, []string{"alertMaterialityUsd", "taxPriorityOrder"}) {
		t.Fatalf("Mode 2 unexpected mandateApplied: %+v", hydratedCLI.MandateApplied)
	}
	if hydratedCLI.MandateGuidance == nil ||
		hydratedCLI.MandateGuidance.AlertMaterialityUSD == nil ||
		*hydratedCLI.MandateGuidance.AlertMaterialityUSD != planning.USDFromCents(500_00) ||
		!hydratedCLI.MandateGuidance.WithholdingDriftMaterial ||
		!slices.Equal(hydratedCLI.MandateGuidance.PrioritizedPayrollBuckets, []string{planning.TaxPriorityHSA, planning.TaxPriority401kMatch, planning.TaxPriority401kMax}) {
		t.Fatalf("Mode 2 unexpected mandateGuidance: %+v", hydratedCLI.MandateGuidance)
	}

	// Mode 3a: Full explicit override including $0.00 alertMaterialityUsd -> 100% precedence, mandateApplied omitted.
	var overrideObj map[string]any
	if err := json.Unmarshal(sampleRaw, &overrideObj); err != nil {
		t.Fatal(err)
	}
	overrideObj["alertMaterialityUsd"] = map[string]any{"currency": "USD", "amount": "0.00"}
	overrideObj["taxPriorityOrder"] = []string{planning.TaxPriority401kMax, planning.TaxPriority401kMatch}
	overrideReqBytes, err := json.Marshal(overrideObj)
	if err != nil {
		t.Fatal(err)
	}
	if err := reqSchema.Validate(decodeAnyJSON(t, overrideReqBytes)); err != nil {
		t.Fatalf("Mode 3a request failed schema validation: %v", err)
	}
	overrideCLIRaw := mustCommand(t, cfg, dbPath, string(overrideReqBytes), "ops", "check-paycheck-pace")
	overrideAny := decodeAnyJSON(t, overrideCLIRaw).(map[string]any)
	if err := resSchema.Validate(overrideAny); err != nil {
		t.Fatalf("Mode 3a result failed schema validation: %v", err)
	}
	if _, hasApplied := overrideAny["mandateApplied"]; hasApplied {
		t.Fatalf("Mode 3a expected mandateApplied omitted on full override, got %s", overrideCLIRaw)
	}
	var overrideRes planning.PaycheckPaceResult
	if err := json.Unmarshal(overrideCLIRaw, &overrideRes); err != nil {
		t.Fatal(err)
	}
	if overrideRes.MandateGuidance == nil ||
		overrideRes.MandateGuidance.AlertMaterialityUSD == nil ||
		*overrideRes.MandateGuidance.AlertMaterialityUSD != planning.USDFromCents(0) ||
		!overrideRes.MandateGuidance.WithholdingDriftMaterial ||
		!slices.Equal(overrideRes.MandateGuidance.PrioritizedPayrollBuckets, []string{planning.TaxPriority401kMax, planning.TaxPriority401kMatch}) {
		t.Fatalf("Mode 3a unexpected mandateGuidance: %+v", overrideRes.MandateGuidance)
	}

	// Mode 3b: Partial override (explicit $5,000.00 materiality, omitted taxPriorityOrder) -> drift not material, only taxPriorityOrder hydrated.
	delete(overrideObj, "taxPriorityOrder")
	overrideObj["alertMaterialityUsd"] = map[string]any{"currency": "USD", "amount": "5000.00"}
	partialReqBytes, err := json.Marshal(overrideObj)
	if err != nil {
		t.Fatal(err)
	}
	partialCLIRaw := mustCommand(t, cfg, dbPath, string(partialReqBytes), "ops", "check-paycheck-pace")
	if err := resSchema.Validate(decodeAnyJSON(t, partialCLIRaw)); err != nil {
		t.Fatalf("Mode 3b result failed schema validation: %v", err)
	}
	var partialRes planning.PaycheckPaceResult
	if err := json.Unmarshal(partialCLIRaw, &partialRes); err != nil {
		t.Fatal(err)
	}
	if partialRes.MandateApplied == nil || !slices.Equal(partialRes.MandateApplied.HydratedFields, []string{"taxPriorityOrder"}) {
		t.Fatalf("Mode 3b unexpected mandateApplied: %+v", partialRes.MandateApplied)
	}
	if partialRes.MandateGuidance == nil ||
		partialRes.MandateGuidance.AlertMaterialityUSD == nil ||
		*partialRes.MandateGuidance.AlertMaterialityUSD != planning.USDFromCents(5000_00) ||
		partialRes.MandateGuidance.WithholdingDriftMaterial ||
		!slices.Equal(partialRes.MandateGuidance.PrioritizedPayrollBuckets, []string{planning.TaxPriorityHSA, planning.TaxPriority401kMatch, planning.TaxPriority401kMax}) {
		t.Fatalf("Mode 3b unexpected mandateGuidance: %+v", partialRes.MandateGuidance)
	}

	// Confirm read-only CLI calls never mutated SQLite DB bytes or created sidecars.
	afterHydrated, err := os.ReadFile(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if sha256.Sum256(afterHydrated) != beforeHydratedSum {
		t.Fatal("read-only CLI check-paycheck-pace mutated SQLite DB bytes")
	}
	for _, suffix := range []string{"-wal", "-shm"} {
		if _, statErr := os.Stat(dbPath + suffix); !os.IsNotExist(statErr) {
			t.Fatalf("unexpected sidecar %s created during CLI check-paycheck-pace", dbPath+suffix)
		}
	}
}

func TestPaycheckPaceTaxYearPositionHydrationCLIAndSchema(t *testing.T) {
	cfg := cli.Config{}
	reqSchema, resSchema := loadPaycheckPaceContract(t, cfg)

	baseObj := map[string]any{
		"taxYear":      2026,
		"filingStatus": "married_joint",
		"earners": []any{
			map[string]any{
				"id":                                   "primary",
				"age":                                  42,
				"remainingPayPeriods":                  10,
				"grossPerPaycheck":                     map[string]any{"currency": "USD", "amount": "15000.00"},
				"ytdGross":                             map[string]any{"currency": "USD", "amount": "150000.00"},
				"ytdFederalWithholding":                map[string]any{"currency": "USD", "amount": "24000.00"},
				"currentFederalWithholdingPerPaycheck": map[string]any{"currency": "USD", "amount": "2400.00"},
			},
		},
	}

	// 1. Draft 2020-12 request schema validation for useTaxYearPosition <-> asOf coupling.
	validHydrateObj := map[string]any{}
	for k, v := range baseObj {
		validHydrateObj[k] = v
	}
	validHydrateObj["useTaxYearPosition"] = true
	validHydrateObj["asOf"] = "2026-07-01"
	if err := reqSchema.Validate(validHydrateObj); err != nil {
		t.Fatalf("schema rejected valid useTaxYearPosition+asOf request: %v", err)
	}

	missingAsOfObj := map[string]any{}
	for k, v := range baseObj {
		missingAsOfObj[k] = v
	}
	missingAsOfObj["useTaxYearPosition"] = true
	if err := reqSchema.Validate(missingAsOfObj); err == nil {
		t.Fatal("schema accepted useTaxYearPosition=true without asOf")
	}

	strayAsOfObj := map[string]any{}
	for k, v := range baseObj {
		strayAsOfObj[k] = v
	}
	strayAsOfObj["asOf"] = "2026-07-01"
	if err := reqSchema.Validate(strayAsOfObj); err == nil {
		t.Fatal("schema accepted asOf without useTaxYearPosition=true")
	}

	falseWithAsOfObj := map[string]any{}
	for k, v := range baseObj {
		falseWithAsOfObj[k] = v
	}
	falseWithAsOfObj["useTaxYearPosition"] = false
	falseWithAsOfObj["asOf"] = "2026-07-01"
	if err := reqSchema.Validate(falseWithAsOfObj); err == nil {
		t.Fatal("schema accepted asOf when useTaxYearPosition=false")
	}

	// 2. End-to-end Worked Case 4 via CLI over a registered in-memory household store
	// (works identically under both default and planfi_nosqlite builds).
	memStore := memory.New()
	h, err := planning.WithStore(memStore)
	if err != nil {
		t.Fatalf("WithStore: %v", err)
	}
	usd := func(raw string) planning.USD {
		v, err := planning.ParseUSD(raw)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	usdPtr := func(raw string) *planning.USD {
		v := usd(raw)
		return &v
	}

	savedPos, err := h.SaveTaxYearPosition(t.Context(), planning.SaveTaxYearPositionRequest{
		EffectiveAt: "2026-07-01",
		Payload: planning.TaxYearPosition{
			TaxYear:      2026,
			FilingStatus: planning.TaxYearFilingStatusMarriedJoint,
			PriorYearSafeHarbor: &planning.PriorYearSafeHarborAnchor{
				ReturnFiled: true,
				AGI:         usd("300000.00"),
				TotalTax:    usd("55000.00"),
			},
			Carryforwards: &planning.TaxYearCarryforwards{
				ShortTermCapitalLoss: usdPtr("0.00"),
				LongTermCapitalLoss:  usdPtr("0.00"),
			},
			EstimatedCurrentYearFederalTax: usdPtr("65000.00"),
			EstimatedTaxPayments: []planning.EstimatedTaxPaymentRecord{
				{ID: "fed-q1", Jurisdiction: planning.TaxJurisdictionFederal, Quarter: 1, PaymentDate: "2026-04-15", Amount: usd("4000.00")},
				{ID: "fed-q2", Jurisdiction: planning.TaxJurisdictionFederal, Quarter: 2, PaymentDate: "2026-06-15", Amount: usd("4000.00")},
				{ID: "fed-q3", Jurisdiction: planning.TaxJurisdictionFederal, Quarter: 3, PaymentDate: "2026-09-15", Amount: usd("4000.00")},
			},
		},
	})
	if err != nil {
		t.Fatalf("SaveTaxYearPosition: %v", err)
	}
	lotLT := &planning.BrokerageLot{ID: "lot-voo-2024", Acquired: "2024-01-10", Shares: 100}
	lotLT.SetQuantity(planning.WholeShares(100))
	acct, err := h.SaveInvestmentAccount(t.Context(), planning.SaveInvestmentAccountRequest{
		Account: planning.InvestmentAccount{
			ID: "wc4-brok", Name: "Joint Brokerage", Owners: []string{"Alex"}, Institution: "Vanguard", Kind: "brokerage", AsOf: "2026-01-15",
			Balance: planning.KnownBalance(usd("25000.00")),
			Holdings: []planning.InvestmentHolding{
				{Name: "Cash", AssetClass: "cash", Value: usd("5000.00")},
				{Name: "VOO", Symbol: "VOO", AssetClass: "us_equity", Value: usd("20000.00"), CostBasis: usdPtr("20000.00"), Lot: lotLT},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	sellLT := planning.BrokerageTrade{ID: "sell-voo-lt", Date: "2026-06-10", Side: "sell", Symbol: "VOO", LotID: "lot-voo-2024", Price: usd("300.00")}
	sellLT.SetQuantity(planning.WholeShares(100))
	acct, err = h.PostBrokerageTrade(t.Context(), planning.PostBrokerageTradeRequest{Account: acct.Account.ID, Revision: acct.Revision, Trade: sellLT})
	if err != nil {
		t.Fatal(err)
	}
	acct, err = h.PostBrokerageDividend(t.Context(), planning.PostBrokerageDividendRequest{
		Account: acct.Account.ID, Revision: acct.Revision,
		Dividend: planning.BrokerageDividend{ID: "div-qual", Date: "2026-06-20", Symbol: "VOO", Amount: usd("2000.00"), TaxCharacter: "qualified"},
	})
	if err != nil {
		t.Fatal(err)
	}
	acct, err = h.PostBrokerageDividend(t.Context(), planning.PostBrokerageDividendRequest{
		Account: acct.Account.ID, Revision: acct.Revision,
		Dividend: planning.BrokerageDividend{ID: "div-ord", Date: "2026-06-20", Symbol: "BND", Amount: usd("500.00"), TaxCharacter: "ordinary"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.PostBrokerageInterest(t.Context(), planning.PostBrokerageInterestRequest{
		Account: acct.Account.ID, Revision: acct.Revision,
		Interest: planning.BrokerageInterest{ID: "int-sweep", Date: "2026-06-25", Amount: usd("1500.00")},
	}); err != nil {
		t.Fatal(err)
	}

	const testScheme = "paychecktyp990"
	t.Cleanup(func() { _ = memStore.Close() })
	_ = planning.RegisterStore(testScheme, func(context.Context, string) (household.Store, error) {
		return noopCloseStore{Store: memStore}, nil
	})
	dsn := testScheme + "://household"

	reqBytes, err := json.Marshal(validHydrateObj)
	if err != nil {
		t.Fatal(err)
	}
	cliRaw := mustCommand(t, cfg, dsn, string(reqBytes), "ops", "check-paycheck-pace")
	if err := resSchema.Validate(decodeAnyJSON(t, cliRaw)); err != nil {
		t.Fatalf("CLI hydrated check-paycheck-pace failed Draft 2020-12 result schema: %v", err)
	}
	var cliRes planning.PaycheckPaceResult
	if err := json.Unmarshal(cliRaw, &cliRes); err != nil {
		t.Fatal(err)
	}
	if cliRes.FederalTax == nil ||
		cliRes.FederalTax.EstimatedTaxPaymentsMade != usd("8000.00") ||
		cliRes.FederalTax.NIITTax != usd("532.00") ||
		cliRes.SafeHarbor == nil || cliRes.SafeHarbor.PriorYearTarget == nil ||
		*cliRes.SafeHarbor.PriorYearTarget != usd("60500.00") {
		t.Fatalf("unexpected CLI Worked Case 4 result: tax=%+v sh=%+v", cliRes.FederalTax, cliRes.SafeHarbor)
	}
	if cliRes.TaxYearPositionApplied == nil ||
		cliRes.TaxYearPositionApplied.Revision != savedPos.Revision ||
		!slices.Equal(cliRes.TaxYearPositionApplied.HydratedFields, []string{
			"estimatedTaxPaymentsMade",
			"longTermCapitalGains",
			"otherNetInvestmentIncome",
			"otherOrdinaryIncome",
			"priorYear",
		}) {
		t.Fatalf("unexpected CLI taxYearPositionApplied: %+v", cliRes.TaxYearPositionApplied)
	}

	// 3. Explicit override via CLI ($9,500.00) beats hydrated $8,000.00.
	overrideObj := map[string]any{}
	for k, v := range validHydrateObj {
		overrideObj[k] = v
	}
	overrideObj["estimatedTaxPaymentsMade"] = map[string]any{"currency": "USD", "amount": "9500.00"}
	overrideBytes, err := json.Marshal(overrideObj)
	if err != nil {
		t.Fatal(err)
	}
	overrideRaw := mustCommand(t, cfg, dsn, string(overrideBytes), "ops", "check-paycheck-pace")
	if err := resSchema.Validate(decodeAnyJSON(t, overrideRaw)); err != nil {
		t.Fatalf("CLI override check-paycheck-pace failed result schema: %v", err)
	}
	var overrideRes planning.PaycheckPaceResult
	if err := json.Unmarshal(overrideRaw, &overrideRes); err != nil {
		t.Fatal(err)
	}
	if overrideRes.FederalTax.EstimatedTaxPaymentsMade != usd("9500.00") {
		t.Fatalf("CLI override estimatedTaxPaymentsMade = %s, want $9,500.00", overrideRes.FederalTax.EstimatedTaxPaymentsMade)
	}

	// 4. useTaxYearPosition=true without --db or PLANFI_DB fails cleanly.
	t.Setenv("PLANFI_DB", "")
	reply, err := command(t, cfg, "", string(reqBytes), "ops", "check-paycheck-pace")
	if err == nil || reply.Error == nil {
		t.Fatalf("expected error for check-paycheck-pace useTaxYearPosition=true without DB, got err=%v reply=%+v", err, reply)
	}
}

type noopCloseStore struct {
	household.Store
}

func (noopCloseStore) Close() error { return nil }
