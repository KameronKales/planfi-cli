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

func loadSinkingFundTargetsContract(t *testing.T, cfg cli.Config) (reqSchema, resSchema *jsonschema.Resolved) {
	t.Helper()
	var spec struct {
		Name            string            `json:"name"`
		Domain          string            `json:"domain"`
		HouseholdAccess string            `json:"householdAccess"`
		RequestSchema   jsonschema.Schema `json:"requestSchema"`
		ResultSchema    jsonschema.Schema `json:"resultSchema"`
		ExampleRequest  json.RawMessage   `json:"exampleRequest"`
	}
	if err := json.Unmarshal(mustCommand(t, cfg, "", "", "ops", "schema", "-example", "sinking-fund-targets"), &spec); err != nil {
		t.Fatalf("unmarshal schema: %v", err)
	}
	if spec.Name != "sinking-fund-targets" || spec.Domain != "budget" || spec.HouseholdAccess != "read" {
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

func TestSinkingFundTargetsOperationCatalogSchemaAndE2E(t *testing.T) {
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
	var found bool
	for _, entry := range catalog {
		if entry.Name == "sinking-fund-targets" {
			found = true
			if entry.Domain != "budget" || entry.HouseholdAccess != "read" {
				t.Fatalf("unexpected catalog entry: %+v", entry)
			}
		}
	}
	if !found {
		t.Fatalf("sinking-fund-targets not found in budget catalog: %+v", catalog)
	}

	reqSchema, resSchema := loadSinkingFundTargetsContract(t, cfg)

	// 2. Sample request validates against requestSchema and runs on an empty DB (partial).
	sampleRaw := mustCommand(t, cfg, "", "", "ops", "sample", "sinking-fund-targets")
	if err := reqSchema.Validate(decodeAnyJSON(t, sampleRaw)); err != nil {
		t.Fatalf("sample request failed schema validation: %v", err)
	}
	db := filepath.Join(t.TempDir(), "sinking-funds-cli.sqlite")
	partialRaw := mustCommand(t, cfg, db, string(sampleRaw), "ops", "sinking-fund-targets")
	partialVal := decodeAnyJSON(t, partialRaw)
	if err := resSchema.Validate(partialVal); err != nil {
		t.Fatalf("partial response failed schema validation: %v\nraw=%s", err, string(partialRaw))
	}
	if partialVal.(map[string]any)["completeness"] != "partial" {
		t.Fatalf("expected partial completeness on empty DB, got %v", partialVal)
	}

	// 3. Populate SQLite household and verify CLI JSON matches Household.SinkingFundTargets bit-for-bit.
	ctx := t.Context()
	h, err := planning.Open(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.SetOpeningCash(ctx, "2026-04-01", planning.USDFromCents(100000), ""); err != nil {
		t.Fatal(err)
	}
	if _, err := h.SaveEntry(ctx, planning.Entry{
		ID:        "auto-insurance",
		Name:      "Auto Insurance",
		Kind:      "expense",
		Category:  "insurance",
		Amount:    planning.USDFromCents(120000),
		Frequency: "annual",
		StartDate: "2026-07-01",
	}, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := h.MoveCategoryFunds(ctx, planning.CategoryMove{
		ID:     "seed-ins",
		Date:   "2026-04-01",
		To:     "insurance",
		Amount: planning.USDFromCents(20000),
	}); err != nil {
		t.Fatal(err)
	}
	goRes, err := h.SinkingFundTargets(ctx, planning.SinkingFundTargetsRequest{Date: "2026-04-01"})
	if err != nil {
		t.Fatal(err)
	}
	if err := h.Close(); err != nil {
		t.Fatal(err)
	}

	liveRaw := mustCommand(t, cfg, db, string(sampleRaw), "ops", "sinking-fund-targets")
	if err := resSchema.Validate(decodeAnyJSON(t, liveRaw)); err != nil {
		t.Fatalf("live response failed schema validation: %v\nraw=%s", err, string(liveRaw))
	}
	goJSON, err := json.Marshal(goRes)
	if err != nil {
		t.Fatal(err)
	}
	var cliObj, goObj any
	if err := json.Unmarshal(liveRaw, &cliObj); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(goJSON, &goObj); err != nil {
		t.Fatal(err)
	}
	cliCanon, _ := json.Marshal(cliObj)
	goCanon, _ := json.Marshal(goObj)
	if !bytes.Equal(cliCanon, goCanon) {
		t.Fatalf("CLI JSON != Go API JSON:\ncli=%s\ngo =%s", string(cliCanon), string(goCanon))
	}

	// 4. Schema and dispatcher parity for invalid requests.
	type object = map[string]any
	invalidRequests := []struct {
		name string
		body object
	}{
		{"missing date", object{}},
		{"invalid date text", object{"date": "bad"}},
		{"date year 1899", object{"date": "1899-12-31"}},
		{"date year 2200", object{"date": "2200-01-01"}},
		{"horizonMonths below 1", object{"date": "2026-04-01", "horizonMonths": 0}},
		{"horizonMonths above 36", object{"date": "2026-04-01", "horizonMonths": 37}},
		{"unknown property", object{"date": "2026-04-01", "unexpected": true}},
	}
	for _, tc := range invalidRequests {
		raw, err := json.Marshal(tc.body)
		if err != nil {
			t.Fatal(err)
		}
		if err := reqSchema.Validate(decodeAnyJSON(t, raw)); err == nil {
			t.Errorf("requestSchema accepted invalid request (%s): %s", tc.name, string(raw))
		}
		res, err := command(t, cfg, db, string(raw), "ops", "sinking-fund-targets")
		if err == nil || res.Error == nil || res.Error.Code != "invalid_input" {
			t.Errorf("dispatcher accepted or returned non-invalid_input for (%s): res=%+v err=%v", tc.name, res, err)
		}
	}

	// 5. SDK codegen check (TypeScript + Python).
	var tsOut bytes.Buffer
	if err := cfg.Run(ctx, []string{"ops", "typescript", "sinking-fund-targets"}, strings.NewReader(""), &tsOut); err != nil {
		t.Fatalf("ops typescript sinking-fund-targets: %v", err)
	}
	if !strings.Contains(tsOut.String(), "sinking-fund-targets") || !strings.Contains(tsOut.String(), "export type Result") {
		t.Fatalf("unexpected typescript codegen output: %s", tsOut.String())
	}
	var pyOut bytes.Buffer
	if err := cfg.Run(ctx, []string{"ops", "python", "sinking-fund-targets"}, strings.NewReader(""), &pyOut); err != nil {
		t.Fatalf("ops python sinking-fund-targets: %v", err)
	}
	if !strings.Contains(pyOut.String(), "sinking-fund-targets") || !strings.Contains(pyOut.String(), "class Result") {
		t.Fatalf("unexpected python codegen output: %s", pyOut.String())
	}
}
