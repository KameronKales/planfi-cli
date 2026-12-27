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

	// 4. Schema and dispatcher parity assertions (empty defaults, 1900-2199 date range, invalid inputs).
	type object = map[string]any
	validRequests := []struct {
		name string
		body object
	}{
		{"empty object", object{}},
		{"explicit empty destination", object{"destination": ""}},
		{"explicit empty asOf", object{"asOf": ""}},
		{"explicit empty asOf and destination", object{"asOf": "", "destination": ""}},
		{"min supported asOf", object{"asOf": "1900-01-01"}},
		{"max supported asOf", object{"asOf": "2199-12-31"}},
		{"populated filters", object{"asOf": "2026-03-31", "lookbackMonths": 15, "destination": "checking", "includeScheduled": false}},
	}
	for _, tc := range validRequests {
		raw, err := json.Marshal(tc.body)
		if err != nil {
			t.Fatal(err)
		}
		if err := reqSchema.Validate(decodeAnyJSON(t, raw)); err != nil {
			t.Errorf("requestSchema rejected valid request (%s): %v (body=%s)", tc.name, err, string(raw))
		}
		resRaw := mustCommand(t, cfg, db, string(raw), "ops", "detect-recurring-charges")
		if err := resSchema.Validate(decodeAnyJSON(t, resRaw)); err != nil {
			t.Errorf("resultSchema rejected live response for (%s): %v (raw=%s)", tc.name, err, string(resRaw))
		}
	}

	invalidRequests := []struct {
		name string
		body object
	}{
		{"asOf year 1800", object{"asOf": "1800-01-01"}},
		{"asOf year 1899", object{"asOf": "1899-12-31"}},
		{"asOf year 2200", object{"asOf": "2200-01-01"}},
		{"asOf invalid text", object{"asOf": "bad"}},
		{"asOf invalid month", object{"asOf": "2026-13-01"}},
		{"lookbackMonths below 2", object{"lookbackMonths": 1}},
		{"lookbackMonths above 36", object{"lookbackMonths": 37}},
		{"destination whitespace only", object{"destination": " "}},
		{"destination leading whitespace", object{"destination": " checking"}},
		{"destination trailing whitespace", object{"destination": "checking "}},
		{"unknown property", object{"unexpected": true}},
	}
	for _, tc := range invalidRequests {
		raw, err := json.Marshal(tc.body)
		if err != nil {
			t.Fatal(err)
		}
		if err := reqSchema.Validate(decodeAnyJSON(t, raw)); err == nil {
			t.Errorf("requestSchema accepted invalid request (%s): %s", tc.name, string(raw))
		}
		res, err := command(t, cfg, db, string(raw), "ops", "detect-recurring-charges")
		if err == nil || res.Error == nil || res.Error.Code != "invalid_input" {
			t.Errorf("dispatcher accepted or returned non-invalid_input for (%s): res=%+v err=%v", tc.name, res, err)
		}
	}

	// 5. SDK codegen check (TypeScript + Python).
	var tsOut bytes.Buffer
	if err := cfg.Run(ctx, []string{"ops", "typescript", "detect-recurring-charges"}, strings.NewReader(""), &tsOut); err != nil {
		t.Fatalf("ops typescript detect-recurring-charges: %v", err)
	}
	for _, want := range []string{"export type Request =", "export type Result =", "priceDeltaBps", "estimatedAnnualCost", `"biweekly"`, "activityStatus"} {
		if !strings.Contains(tsOut.String(), want) {
			t.Errorf("TypeScript output missing %q", want)
		}
	}

	var pyOut bytes.Buffer
	if err := cfg.Run(ctx, []string{"ops", "python", "detect-recurring-charges"}, strings.NewReader(""), &pyOut); err != nil {
		t.Fatalf("ops python detect-recurring-charges: %v", err)
	}
	for _, want := range []string{"class USD(TypedDict):", "priceDeltaBps", "estimatedAnnualCost", "activityStatus"} {
		if !strings.Contains(pyOut.String(), want) {
			t.Errorf("Python output missing %q", want)
		}
	}
}

func TestDetectRecurringChargesMultiPolicyCLI(t *testing.T) {
	requireSQLite(t)
	cfg := cli.Config{}
	_, resSchema := loadRecurringChargesContract(t, cfg)

	ctx := t.Context()
	db := filepath.Join(t.TempDir(), "recurring-multipolicy-cli.sqlite")
	h, err := planning.Open(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	csv := strings.Join([]string{
		"Date,Payee,Ref,Amount",
		"2026-09-06,STATE FARM INSURANCEBLOOMINGTON,sf-a1,-110.49",
		"2026-09-06,STATE FARM INSURANCEBLOOMINGTON,sf-b1,-206.04",
		"2026-10-06,STATE FARM INSURANCEBLOOMINGTON,sf-a2,-110.49",
		"2026-10-06,STATE FARM INSURANCEBLOOMINGTON,sf-b2,-206.04",
		"2026-11-06,STATE FARM INSURANCEBLOOMINGTON,sf-a3,-110.49",
		"2026-11-06,STATE FARM INSURANCEBLOOMINGTON,sf-b3,-248.24",
		"2026-12-08,STATE FARM INSURANCEBLOOMINGTON,sf-a4,-110.49",
		"2026-12-08,STATE FARM INSURANCEBLOOMINGTON,sf-b4,-248.24",
	}, "\n") + "\n"
	if _, err := h.ImportBankStatement(ctx, planning.BankStatementRequest{
		Destination: "card-1005",
		BankID:      "amex",
		AccountID:   "1005",
		Statement:   csv,
		CSVMapping: &planning.BankCSVMapping{
			AccountType:     "credit-card",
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

	raw := mustCommand(t, cfg, db, `{"asOf":"2026-12-23"}`, "ops", "detect-recurring-charges")
	if err := resSchema.Validate(decodeAnyJSON(t, raw)); err != nil {
		t.Fatalf("CLI response failed resultSchema validation: %v\nraw=%s", err, string(raw))
	}

	var report planning.DetectRecurringChargesReport
	if err := json.Unmarshal(raw, &report); err != nil {
		t.Fatalf("unmarshal report: %v", err)
	}
	if len(report.Candidates) != 2 {
		t.Fatalf("expected 2 multi-policy candidates, got %d: %+v", len(report.Candidates), report.Candidates)
	}
	if report.TotalAnnualizedCost.Cents() != 430476 || report.TotalAnnualizedCreep.Cents() != 50640 {
		t.Fatalf("unexpected totals: cost=%s creep=%s", report.TotalAnnualizedCost.String(), report.TotalAnnualizedCreep.String())
	}
}

func TestDetectRecurringChargesActivityStatusAndPunctuationCLI(t *testing.T) {
	requireSQLite(t)
	cfg := cli.Config{}
	_, resSchema := loadRecurringChargesContract(t, cfg)

	ctx := t.Context()
	db := filepath.Join(t.TempDir(), "recurring-activity-cli.sqlite")
	h, err := planning.Open(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	csv := strings.Join([]string{
		"Date,Payee,Ref,Amount",
		"2026-01-29,GOOGLE YOUTUBE TV,yt-1,-89.00",
		"2026-02-28,GOOGLE YOUTUBE TV,yt-2,-89.00",
		"2026-10-05,GOOGLE YOUTUBETV SP,ytsp-1,-70.35",
		"2026-11-05,GOOGLE YOUTUBETV SP,ytsp-2,-70.35",
		"2026-12-05,GOOGLE YOUTUBETV SP,ytsp-3,-70.35",
		"2026-11-10,CLASSPASS MONTHLY MISSOULA MT,cp-1,-35.00",
		"2026-12-10,CLASSPASS* MONTHLY MISSOULA MT,cp-2,-35.00",
	}, "\n") + "\n"
	if _, err := h.ImportBankStatement(ctx, planning.BankStatementRequest{
		Destination: "card-1005",
		BankID:      "amex",
		AccountID:   "1005",
		Statement:   csv,
		CSVMapping: &planning.BankCSVMapping{
			AccountType:     "credit-card",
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

	raw := mustCommand(t, cfg, db, `{"asOf":"2026-12-23"}`, "ops", "detect-recurring-charges")
	if err := resSchema.Validate(decodeAnyJSON(t, raw)); err != nil {
		t.Fatalf("CLI response failed resultSchema validation: %v\nraw=%s", err, string(raw))
	}

	var report planning.DetectRecurringChargesReport
	if err := json.Unmarshal(raw, &report); err != nil {
		t.Fatalf("unmarshal report: %v", err)
	}
	if len(report.Candidates) != 3 {
		t.Fatalf("expected 3 candidates (2 active + 1 stale_or_canceled), got %d: %+v", len(report.Candidates), report.Candidates)
	}
	if report.Candidates[0].ActivityStatus != "active" ||
		report.Candidates[1].ActivityStatus != "active" ||
		report.Candidates[2].ActivityStatus != "stale_or_canceled" {
		t.Fatalf("expected [active, active, stale_or_canceled] ordering, got %+v", report.Candidates)
	}
	if report.Candidates[0].EstimatedAnnualCost.Cents() != 84420 ||
		report.Candidates[1].EstimatedAnnualCost.Cents() != 42000 ||
		report.Candidates[2].EstimatedAnnualCost.Cents() != 106800 {
		t.Fatalf("unexpected candidate annualized costs: %+v", report.Candidates)
	}
	if report.TotalAnnualizedCost.Cents() != 126420 {
		t.Fatalf("expected active-only totalAnnualizedCost=$1264.20 (126420 cents), got %s", report.TotalAnnualizedCost.String())
	}
	if report.TotalAnnualizedCreep.Cents() != 0 {
		t.Fatalf("expected totalAnnualizedCreep=$0.00, got %s", report.TotalAnnualizedCreep.String())
	}
}

func TestDetectRecurringChargesMultiSeriesSamePayeeCLI(t *testing.T) {
	requireSQLite(t)
	cfg := cli.Config{}
	_, resSchema := loadRecurringChargesContract(t, cfg)

	ctx := t.Context()
	db := filepath.Join(t.TempDir(), "recurring-multiseries-cli.sqlite")
	h, err := planning.Open(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	csv := strings.Join([]string{
		"Date,Payee,Ref,Amount",
		// #1065 ACME INSURANCE BLOOMINGTON same-day multi-policy + rate hike.
		"2026-10-06,ACME INSURANCE BLOOMINGTON,acme-a1,-110.49",
		"2026-10-06,ACME INSURANCE BLOOMINGTON,acme-b1,-248.26",
		"2026-11-06,ACME INSURANCE BLOOMINGTON,acme-a2,-110.49",
		"2026-11-06,ACME INSURANCE BLOOMINGTON,acme-b2,-248.24",
		"2026-12-08,ACME INSURANCE BLOOMINGTON,acme-a3,-110.49",
		"2026-12-08,ACME INSURANCE BLOOMINGTON,acme-b3,-248.24",
		"2027-01-06,ACME INSURANCE BLOOMINGTON,acme-a4,-110.49",
		"2027-01-06,ACME INSURANCE BLOOMINGTON,acme-b4,-279.00",
		// Different-day APPLE.COM/BILL multi-subscriptions + price hike + one-off noise.
		"2026-11-03,APPLE.COM/BILL,ap-a1,-9.99",
		"2026-11-18,APPLE.COM/BILL,ap-b1,-14.99",
		"2026-12-03,APPLE.COM/BILL,ap-a2,-9.99",
		"2026-12-10,APPLE.COM/BILL,ap-oneoff,-4.99",
		"2026-12-18,APPLE.COM/BILL,ap-b2,-14.99",
		"2027-01-03,APPLE.COM/BILL,ap-a3,-9.99",
		"2027-01-18,APPLE.COM/BILL,ap-b3,-17.99",
		// Irregular Corner Coffee (negative control: 15 irregular visits over 3 months).
		"2026-11-03,Corner Coffee,cc-01,-5.50",
		"2026-11-09,Corner Coffee,cc-02,-6.15",
		"2026-11-14,Corner Coffee,cc-03,-4.75",
		"2026-11-21,Corner Coffee,cc-04,-7.25",
		"2026-11-28,Corner Coffee,cc-05,-5.80",
		"2026-12-02,Corner Coffee,cc-06,-5.50",
		"2026-12-08,Corner Coffee,cc-07,-6.40",
		"2026-12-13,Corner Coffee,cc-08,-4.90",
		"2026-12-19,Corner Coffee,cc-09,-6.95",
		"2026-12-26,Corner Coffee,cc-10,-5.25",
		"2027-01-04,Corner Coffee,cc-11,-5.50",
		"2027-01-11,Corner Coffee,cc-12,-6.10",
		"2027-01-16,Corner Coffee,cc-13,-7.10",
		"2027-01-22,Corner Coffee,cc-14,-4.85",
		"2027-01-29,Corner Coffee,cc-15,-6.00",
		// Weekly Monday Daily Drip (negative control).
		"2026-11-02,Daily Drip,dd-1,-5.50",
		"2026-11-09,Daily Drip,dd-2,-5.50",
		"2026-11-16,Daily Drip,dd-3,-5.50",
		"2026-11-23,Daily Drip,dd-4,-5.50",
		"2026-11-30,Daily Drip,dd-5,-5.50",
		"2026-12-07,Daily Drip,dd-6,-5.50",
		"2026-12-14,Daily Drip,dd-7,-5.50",
		"2026-12-21,Daily Drip,dd-8,-5.50",
		"2026-12-28,Daily Drip,dd-9,-5.50",
		"2027-01-04,Daily Drip,dd-10,-5.50",
		"2027-01-11,Daily Drip,dd-11,-5.50",
		"2027-01-18,Daily Drip,dd-12,-5.50",
	}, "\n") + "\n"
	if _, err := h.ImportBankStatement(ctx, planning.BankStatementRequest{
		Destination: "card-1001",
		BankID:      "bank-1",
		AccountID:   "1001",
		Statement:   csv,
		CSVMapping: &planning.BankCSVMapping{
			AccountType:     "credit-card",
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

	raw := mustCommand(t, cfg, db, `{"destination":"card-1001","asOf":"2027-01-31","lookbackMonths":12}`, "ops", "detect-recurring-charges")
	if err := resSchema.Validate(decodeAnyJSON(t, raw)); err != nil {
		t.Fatalf("CLI response failed resultSchema validation: %v\nraw=%s", err, string(raw))
	}

	var report planning.DetectRecurringChargesReport
	if err := json.Unmarshal(raw, &report); err != nil {
		t.Fatalf("unmarshal report: %v", err)
	}
	if report.EvidenceStatus != "complete" || len(report.Candidates) != 4 {
		t.Fatalf("expected 4 candidates (2 ACME + 2 APPLE, 0 Coffee/Drip), got status=%s count=%d: %+v", report.EvidenceStatus, len(report.Candidates), report.Candidates)
	}
	// Expected totals: ACME ($3,348.00 + $1,325.88 = $4,673.88; creep +$368.88)
	// + APPLE ($215.88 + $119.88 = $335.76; creep +$36.00) = $5,009.64 cost, +$404.88 creep.
	if report.TotalAnnualizedCost.Cents() != 500964 || report.TotalAnnualizedCreep.Cents() != 40488 {
		t.Fatalf("unexpected totals: cost=%s creep=%s", report.TotalAnnualizedCost.String(), report.TotalAnnualizedCreep.String())
	}
	// Verify ACME Policy B rate hike and APPLE Sub B rate hike.
	if report.Candidates[0].PriceStatus != "increased" || report.Candidates[0].PriceDelta.Cents() != 3074 || report.Candidates[0].PriceDeltaBps != 1238 {
		t.Fatalf("unexpected ACME Policy B: %+v", report.Candidates[0])
	}
	if report.Candidates[2].PriceStatus != "increased" || report.Candidates[2].PriceDelta.Cents() != 300 || report.Candidates[2].PriceDeltaBps != 2001 {
		t.Fatalf("unexpected APPLE Sub B: %+v", report.Candidates[2])
	}
}
