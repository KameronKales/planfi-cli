package cli_test

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/KameronKales/planfi-cli/cli"
	"github.com/KameronKales/planfi-cli/planning"
	"github.com/google/jsonschema-go/jsonschema"
)

func loadCharitableContract(t *testing.T, cfg cli.Config) (reqSchema, resSchema *jsonschema.Resolved) {
	t.Helper()
	var spec struct {
		Name            string            `json:"name"`
		Domain          string            `json:"domain"`
		HouseholdAccess string            `json:"householdAccess"`
		RequestSchema   jsonschema.Schema `json:"requestSchema"`
		ResultSchema    jsonschema.Schema `json:"resultSchema"`
		ExampleRequest  json.RawMessage   `json:"exampleRequest"`
	}
	if err := json.Unmarshal(mustCommand(t, cfg, "", "", "ops", "schema", "-example", "compare-charitable-giving"), &spec); err != nil {
		t.Fatalf("unmarshal schema: %v", err)
	}
	if spec.Name != "compare-charitable-giving" || spec.Domain != "forecast" || spec.HouseholdAccess != "read" {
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

func decodeAnyJSON(t *testing.T, raw []byte) any {
	t.Helper()
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatalf("json.Unmarshal: %v\nraw=%s", err, string(raw))
	}
	return v
}

func TestCharitableGivingOperationCatalogAndSchema(t *testing.T) {
	requireSQLite(t)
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
		if entry.Name == "compare-charitable-giving" {
			found = true
			if entry.Domain != "forecast" || entry.HouseholdAccess != "read" {
				t.Fatalf("unexpected catalog entry: %+v", entry)
			}
		}
	}
	if !found {
		t.Fatalf("compare-charitable-giving not found in forecast catalog: %+v", catalog)
	}

	reqSchema, resSchema := loadCharitableContract(t, cfg)

	// 2. Validate sample request and live complete response (all 5 strategies eligible).
	sampleRaw := mustCommand(t, cfg, "", "", "ops", "sample", "compare-charitable-giving")
	if err := reqSchema.Validate(decodeAnyJSON(t, sampleRaw)); err != nil {
		t.Fatalf("sample request failed schema validation: %v", err)
	}
	completeRaw := mustCommand(t, cfg, "", string(sampleRaw), "ops", "compare-charitable-giving")
	completeVal := decodeAnyJSON(t, completeRaw)
	if err := resSchema.Validate(completeVal); err != nil {
		t.Fatalf("live complete response failed schema validation: %v", err)
	}

	// 3. Validate live complete response with ineligible strategies (1-year horizon, no lots, no IRA).
	minReq := `{"firstCalendarYear":2026,"years":1,"filingStatus":"single","annualGiving":{"currency":"USD","amount":"10000.07"},"ordinaryIncome":{"currency":"USD","amount":"150000.00"}}`
	if err := reqSchema.Validate(decodeAnyJSON(t, []byte(minReq))); err != nil {
		t.Fatalf("minimal 1-year request failed schema validation: %v", err)
	}
	minResRaw := mustCommand(t, cfg, "", minReq, "ops", "compare-charitable-giving")
	if err := resSchema.Validate(decodeAnyJSON(t, minResRaw)); err != nil {
		t.Fatalf("live 1-year response with ineligible strategies failed schema validation: %v", err)
	}

	// 4. Validate live unsupported responses (declared treatment + MFS SS/IRMAA boundary).
	unsupReq1 := `{"firstCalendarYear":2026,"years":2,"filingStatus":"single","annualGiving":{"currency":"USD","amount":"10000.00"},"ordinaryIncome":{"currency":"USD","amount":"150000.00"},"requiredTaxTreatments":["state_tax","split_interest_qcd"]}`
	if err := reqSchema.Validate(decodeAnyJSON(t, []byte(unsupReq1))); err != nil {
		t.Fatalf("unsupported treatment request failed schema validation: %v", err)
	}
	unsupRes1Raw := mustCommand(t, cfg, "", unsupReq1, "ops", "compare-charitable-giving")
	unsupRes1Val := decodeAnyJSON(t, unsupRes1Raw)
	if err := resSchema.Validate(unsupRes1Val); err != nil {
		t.Fatalf("live unsupported treatment response failed schema validation: %v", err)
	}

	unsupReq2 := `{"firstCalendarYear":2026,"years":1,"filingStatus":"married_separate","annualGiving":{"currency":"USD","amount":"5000.00"},"ordinaryIncome":{"currency":"USD","amount":"120000.00"},"socialSecurityBenefits":{"currency":"USD","amount":"24000.00"},"medicareEnrollees":1}`
	if err := reqSchema.Validate(decodeAnyJSON(t, []byte(unsupReq2))); err != nil {
		t.Fatalf("MFS unsupported request failed schema validation: %v", err)
	}
	unsupRes2Raw := mustCommand(t, cfg, "", unsupReq2, "ops", "compare-charitable-giving")
	if err := resSchema.Validate(decodeAnyJSON(t, unsupRes2Raw)); err != nil {
		t.Fatalf("live MFS unsupported response failed schema validation: %v", err)
	}

	// 5. Validate live household-hydrated responses (complete valuation and incomplete valuation).
	db := filepath.Join(t.TempDir(), "charitable-schema.sqlite")
	ctx := t.Context()
	h, err := planning.Open(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	basis := planning.USDFromCents(10000_00)
	if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
		Account: planning.InvestmentAccount{
			ID:          "taxable-schema",
			Name:        "Taxable Brokerage",
			Owners:      []string{"Alex"},
			Institution: "Example Brokerage",
			Kind:        "brokerage",
			AsOf:        "2026-06-15",
			Balance:     planning.KnownBalance(planning.USDFromCents(40000_00)),
			Holdings: []planning.InvestmentHolding{
				{
					Name:       "VTI Long",
					Symbol:     "VTI",
					AssetClass: "us_equity",
					Value:      planning.USDFromCents(40000_00),
					CostBasis:  &basis,
					Lot:        &planning.BrokerageLot{ID: "lot-vti-1", Acquired: "2020-01-10", Shares: 100},
				},
			},
		},
	}); err != nil {
		t.Fatal(err)
	}
	price, err := planning.ParseUnitPrice("400.00")
	if err != nil {
		t.Fatal(err)
	}
	ts, err := time.Parse(time.RFC3339, "2026-06-15T20:00:00Z")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.SaveQuotes(ctx, []planning.QuoteObservation{{Symbol: "VTI", Price: price, AsOf: ts, Source: "test"}}); err != nil {
		t.Fatal(err)
	}
	if err := h.Close(); err != nil {
		t.Fatal(err)
	}

	hhCompleteReq := `{"firstCalendarYear":2026,"years":2,"filingStatus":"single","asOf":"2026-06-15","includeHouseholdBrokerageLots":true,"annualGiving":{"currency":"USD","amount":"10000.07"},"ordinaryIncome":{"currency":"USD","amount":"180000.00"}}`
	if err := reqSchema.Validate(decodeAnyJSON(t, []byte(hhCompleteReq))); err != nil {
		t.Fatalf("household complete request failed schema validation: %v", err)
	}
	hhCompleteRaw := mustCommand(t, cfg, db, hhCompleteReq, "ops", "compare-charitable-giving")
	if err := resSchema.Validate(decodeAnyJSON(t, hhCompleteRaw)); err != nil {
		t.Fatalf("live household complete response failed schema validation: %v", err)
	}

	hhIncompleteReq := `{"firstCalendarYear":2026,"years":2,"filingStatus":"single","asOf":"2026-06-16","includeHouseholdBrokerageLots":true,"annualGiving":{"currency":"USD","amount":"10000.07"},"ordinaryIncome":{"currency":"USD","amount":"180000.00"}}`
	hhIncompleteRaw := mustCommand(t, cfg, db, hhIncompleteReq, "ops", "compare-charitable-giving")
	if err := resSchema.Validate(decodeAnyJSON(t, hhIncompleteRaw)); err != nil {
		t.Fatalf("live household incomplete response failed schema validation: %v", err)
	}

	// 6. Negative request schema assertions.
	type object = map[string]any
	usd := func(a string) object { return object{"currency": "USD", "amount": a} }
	baseReq := func() object {
		return object{
			"firstCalendarYear": 2026,
			"years":             2,
			"filingStatus":      "single",
			"annualGiving":      usd("10000.00"),
			"ordinaryIncome":    usd("150000.00"),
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
		{"firstCalendarYear below 2026", mutate(func(m object) { m["firstCalendarYear"] = 2025 })},
		{"years zero", mutate(func(m object) { m["years"] = 0 })},
		{"years above 10", mutate(func(m object) { m["years"] = 11 })},
		{"bunchYears below 2", mutate(func(m object) { m["bunchYears"] = 1 })},
		{"bunchYears above 10", mutate(func(m object) { m["bunchYears"] = 11 })},
		{"inflationBps negative", mutate(func(m object) { m["inflationBps"] = -1 })},
		{"inflationBps above 2000", mutate(func(m object) { m["inflationBps"] = 2001 })},
		{"givingInflationBps above 2000", mutate(func(m object) { m["givingInflationBps"] = 2001 })},
		{"incomeInflationBps above 2000", mutate(func(m object) { m["incomeInflationBps"] = 2001 })},
		{"healthcareInflationBps above 2000", mutate(func(m object) { m["healthcareInflationBps"] = 2001 })},
		{"invalid filingStatus", mutate(func(m object) { m["filingStatus"] = "widowed" })},
		{"missing filingStatus and scenarioId", mutate(func(m object) { delete(m, "filingStatus") })},
		{"zero annualGiving", mutate(func(m object) { m["annualGiving"] = usd("0.00") })},
		{"negative ordinaryIncome", mutate(func(m object) { m["ordinaryIncome"] = usd("-0.01") })},
		{"unknown top-level property", mutate(func(m object) { m["unexpected"] = true })},
		{"household brokerage lots without asOf", mutate(func(m object) { m["includeHouseholdBrokerageLots"] = true })},
		{"brokerageAccountIds without asOf", mutate(func(m object) { m["brokerageAccountIds"] = []any{"taxable-1"} })},
		{"inline lots combined with includeHouseholdBrokerageLots", mutate(func(m object) {
			m["asOf"] = "2026-06-15"
			m["includeHouseholdBrokerageLots"] = true
			m["appreciatedLots"] = []any{object{"id": "l1", "costBasis": usd("100.00"), "marketValue": usd("500.00")}}
		})},
		{"inline lots combined with brokerageAccountIds", mutate(func(m object) {
			m["asOf"] = "2026-06-15"
			m["brokerageAccountIds"] = []any{"taxable-1"}
			m["appreciatedLots"] = []any{object{"id": "l1", "costBasis": usd("100.00"), "marketValue": usd("500.00")}}
		})},
		{"invalid requiredTaxTreatments enum", mutate(func(m object) { m["requiredTaxTreatments"] = []any{"unknown_tax"} })},
		{"invalid irmaaIndexing enum", mutate(func(m object) { m["irmaaIndexing"] = "cpi" })},
		{"medicareEnrollees above 2", mutate(func(m object) { m["medicareEnrollees"] = 3 })},
		{"unknown property inside appreciatedLots", mutate(func(m object) {
			m["appreciatedLots"] = []any{object{"id": "l1", "costBasis": usd("100.00"), "marketValue": usd("500.00"), "extra": 1}}
		})},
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
	badCompleteWithUnsupported["unsupportedElections"] = unsupRes1Val.(object)["unsupportedElections"]
	if err := resSchema.Validate(badCompleteWithUnsupported); err == nil {
		t.Error("resultSchema accepted status=complete with non-empty unsupportedElections")
	}

	badUnsupportedWithBaseline := cloneObj(unsupRes1Raw)
	badUnsupportedWithBaseline["baseline"] = completeVal.(object)["baseline"]
	if err := resSchema.Validate(badUnsupportedWithBaseline); err == nil {
		t.Error("resultSchema accepted status=unsupported with baseline")
	}

	badUnsupportedEmptyList := cloneObj(unsupRes1Raw)
	badUnsupportedEmptyList["unsupportedElections"] = []any{}
	if err := resSchema.Validate(badUnsupportedEmptyList); err == nil {
		t.Error("resultSchema accepted status=unsupported with empty unsupportedElections")
	}

	badIneligibleWithRank := cloneObj(minResRaw)
	for _, rawStrat := range badIneligibleWithRank["strategies"].([]any) {
		st := rawStrat.(object)
		if st["eligible"] == false {
			st["rank"] = 5
			break
		}
	}
	if err := resSchema.Validate(badIneligibleWithRank); err == nil {
		t.Error("resultSchema accepted ineligible strategy with rank")
	}
}

func TestCharitableGivingOperationSDKCodegen(t *testing.T) {
	cfg := cli.Config{}

	var tsOut bytes.Buffer
	if err := cfg.Run(t.Context(), []string{"ops", "typescript", "compare-charitable-giving"}, strings.NewReader(""), &tsOut); err != nil {
		t.Fatalf("ops typescript compare-charitable-giving: %v", err)
	}
	tsCode := tsOut.String()
	for _, want := range []string{
		"export type Request =",
		"export type Result =",
		"export type Response =",
		"firstCalendarYear",
		"appreciatedLots",
		"householdValuation",
		"unsupportedElections",
		`"annual_cash"`,
		`"appreciated_lots_daf_bunching"`,
	} {
		if !strings.Contains(tsCode, want) {
			t.Errorf("TypeScript output missing %q", want)
		}
	}

	var pyOut bytes.Buffer
	if err := cfg.Run(t.Context(), []string{"ops", "python", "compare-charitable-giving"}, strings.NewReader(""), &pyOut); err != nil {
		t.Fatalf("ops python compare-charitable-giving: %v", err)
	}
	pyCode := pyOut.String()
	for _, want := range []string{
		"class USD(TypedDict):",
		"Request",
		"Result",
		"Response",
		"firstCalendarYear",
		"householdValuation",
		"unsupportedElections",
	} {
		if !strings.Contains(pyCode, want) {
			t.Errorf("Python output missing %q", want)
		}
	}
}
