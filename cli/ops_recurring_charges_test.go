package cli_test

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/cli"
	"github.com/KameronKales/planfi-cli/planning"
	"github.com/google/jsonschema-go/jsonschema"
)

func loadRecurringChargesContract(t *testing.T, cfg cli.Config) (reqSchema, resSchema *jsonschema.Resolved) {
	t.Helper()
	var spec struct {
		Name            string            `json:"name"`
		Domain          string            `json:"domain"`
		HouseholdAccess string            `json:"householdAccess"`
		RequestSchema   jsonschema.Schema `json:"requestSchema"`
		ResultSchema    jsonschema.Schema `json:"resultSchema"`
		ExampleRequest  json.RawMessage   `json:"exampleRequest"`
	}
	if err := json.Unmarshal(mustCommand(t, cfg, "", "", "ops", "schema", "-example", "detect-recurring-charges"), &spec); err != nil {
		t.Fatalf("unmarshal schema: %v", err)
	}
	if spec.Name != "detect-recurring-charges" || spec.Domain != "budget" || spec.HouseholdAccess != "read" {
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

func TestDetectRecurringChargesOperationCatalogSchemaAndE2E(t *testing.T) {
	requireSQLite(t)
	cfg := cli.Config{}

	// 1. Catalog discovery: domain budget, householdAccess read.
	var catalog []struct {
		Name            string `json:"name"`
		Domain          string `json:"domain"`
		HouseholdAccess string `json:"householdAccess"`
	}
	if err := json.Unmarshal(mustCommand(t, cfg, "", "", "ops", "catalog", "-domain", "budget"), &catalog); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, entry := range catalog {
		if entry.Name == "detect-recurring-charges" {
			found = true
			if entry.Domain != "budget" || entry.HouseholdAccess != "read" {
				t.Fatalf("unexpected catalog entry: %+v", entry)
			}
		}
	}
	if !found {
		t.Fatalf("detect-recurring-charges not found in budget catalog: %+v", catalog)
	}

	reqSchema, resSchema := loadRecurringChargesContract(t, cfg)

	// 2. Validate sample request against requestSchema and run against empty DB (no_bank_postings).
	sampleRaw := mustCommand(t, cfg, "", "", "ops", "sample", "detect-recurring-charges")
	if err := reqSchema.Validate(decodeAnyJSON(t, sampleRaw)); err != nil {
		t.Fatalf("sample request failed schema validation: %v", err)
	}
	db := filepath.Join(t.TempDir(), "recurring-cli.sqlite")
	emptyResRaw := mustCommand(t, cfg, db, string(sampleRaw), "ops", "detect-recurring-charges")
	emptyVal := decodeAnyJSON(t, emptyResRaw)
	if err := resSchema.Validate(emptyVal); err != nil {
		t.Fatalf("empty household response failed schema validation: %v\nraw=%s", err, string(emptyResRaw))
	}
	if emptyVal.(map[string]any)["evidenceStatus"] != "no_bank_postings" {
		t.Fatalf("expected no_bank_postings, got %v", emptyVal)
	}

	// 3. Populate SQLite household with recurring charges + price hike and exercise live CLI JSON E2E.
	ctx := t.Context()
	h, err := planning.Open(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	csv := strings.Join([]string{
		"Date,Payee,Ref,Amount",
		"2026-01-15,StreamBox #101,sb-1,-14.99",
		"2026-02-15,StreamBox #102,sb-2,-14.99",
		"2026-03-15,StreamBox #103,sb-3,-17.99",
		"2026-01-04,Trader Joe's,tj-1,-112.40",
		"2026-01-18,Trader Joe's,tj-2,-64.15",
		"2026-02-02,Trader Joe's,tj-3,-88.90",
		"2026-02-20,Trader Joe's,tj-4,-145.30",
	}, "\n") + "\n"
	if _, err := h.ImportBankStatement(ctx, planning.BankStatementRequest{
		Destination: "checking",
		BankID:      "bank-1",
		AccountID:   "chk-1",
		Statement:   csv,
		CSVMapping: &planning.BankCSVMapping{
			AccountType:     "deposit",
			Currency:        "USD",
			DateFormat:      "YYYY-MM-DD",
			DateColumn:      "Date",
			PayeeColumn:     "Payee",
			ReferenceColumn: "Ref",
			AmountColumn:    "Amount",
		},
	}); err != nil {
		t.Fatal(err)
	}
	if err := h.Close(); err != nil {
		t.Fatal(err)
	}

	liveResRaw := mustCommand(t, cfg, db, string(sampleRaw), "ops", "detect-recurring-charges")
	liveVal := decodeAnyJSON(t, liveResRaw)
	if err := resSchema.Validate(liveVal); err != nil {
		t.Fatalf("live response failed schema validation: %v\nraw=%s", err, string(liveResRaw))
	}
	var report planning.DetectRecurringChargesReport
	if err := json.Unmarshal(liveResRaw, &report); err != nil {
		t.Fatal(err)
	}
	if report.EvidenceStatus != "complete" || len(report.Candidates) != 1 ||
		report.Candidates[0].Merchant != "StreamBox" ||
		report.Candidates[0].PriceDelta.Cents() != 300 ||
		report.Candidates[0].PriceDeltaBps != 2001 {
		t.Fatalf("unexpected live CLI report: %+v", report)
	}

	// 4. Negative request schema assertions.
	type object = map[string]any
	invalidRequests := []struct {
		name string
		body object
	}{
		{"lookbackMonths below 2", object{"lookbackMonths": 1}},
		{"lookbackMonths above 36", object{"lookbackMonths": 37}},
		{"destination leading whitespace", object{"destination": " checking"}},
		{"destination trailing whitespace", object{"destination": "checking "}},
		{"unknown property", object{"unexpected": true}},
	}
	for _, tc := range invalidRequests {
		if err := reqSchema.Validate(tc.body); err == nil {
			t.Errorf("requestSchema accepted invalid request (%s): %+v", tc.name, tc.body)
		}
	}

	// 5. SDK codegen check (TypeScript + Python).
	var tsOut bytes.Buffer
	if err := cfg.Run(ctx, []string{"ops", "typescript", "detect-recurring-charges"}, strings.NewReader(""), &tsOut); err != nil {
		t.Fatalf("ops typescript detect-recurring-charges: %v", err)
	}
	for _, want := range []string{"export type Request =", "export type Result =", "priceDeltaBps", "estimatedAnnualCost", `"biweekly"`} {
		if !strings.Contains(tsOut.String(), want) {
			t.Errorf("TypeScript output missing %q", want)
		}
	}

	var pyOut bytes.Buffer
	if err := cfg.Run(ctx, []string{"ops", "python", "detect-recurring-charges"}, strings.NewReader(""), &pyOut); err != nil {
		t.Fatalf("ops python detect-recurring-charges: %v", err)
	}
	for _, want := range []string{"class USD(TypedDict):", "priceDeltaBps", "estimatedAnnualCost"} {
		if !strings.Contains(pyOut.String(), want) {
			t.Errorf("Python output missing %q", want)
		}
	}
}
