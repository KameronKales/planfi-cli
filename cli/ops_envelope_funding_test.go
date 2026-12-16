package cli_test

import (
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/KameronKales/planfi-cli/cli"
	"github.com/KameronKales/planfi-cli/planning"
	"github.com/google/jsonschema-go/jsonschema"
)

func loadEnvelopeFundingContract(t *testing.T, cfg cli.Config, opName, wantAccess string) (*jsonschema.Resolved, *jsonschema.Resolved) {
	t.Helper()
	var spec struct {
		Name            string            `json:"name"`
		Domain          string            `json:"domain"`
		HouseholdAccess string            `json:"householdAccess"`
		RequestSchema   jsonschema.Schema `json:"requestSchema"`
		ResultSchema    jsonschema.Schema `json:"resultSchema"`
		ExampleRequest  json.RawMessage   `json:"exampleRequest"`
	}
	if err := json.Unmarshal(mustCommand(t, cfg, "", "", "ops", "schema", "-example", opName), &spec); err != nil {
		t.Fatalf("unmarshal %s schema: %v", opName, err)
	}
	if spec.Name != opName || spec.Domain != "envelopes" || spec.HouseholdAccess != wantAccess {
		t.Fatalf("unexpected metadata for %s: %+v", opName, spec)
	}
	if len(spec.ExampleRequest) == 0 {
		t.Fatalf("missing exampleRequest for %s", opName)
	}
	req, err := spec.RequestSchema.Resolve(nil)
	if err != nil {
		t.Fatalf("resolve %s requestSchema: %v", opName, err)
	}
	res, err := spec.ResultSchema.Resolve(nil)
	if err != nil {
		t.Fatalf("resolve %s resultSchema: %v", opName, err)
	}
	return req, res
}

func TestEnvelopeFundingCLICatalogSchemaAndE2E(t *testing.T) {
	requireSQLite(t)
	cfg := cli.Config{}

	// 1. Catalog discovery.
	var catalog []struct {
		Name            string `json:"name"`
		Domain          string `json:"domain"`
		HouseholdAccess string `json:"householdAccess"`
	}
	if err := json.Unmarshal(mustCommand(t, cfg, "", "", "ops", "catalog", "-domain", "envelopes"), &catalog); err != nil {
		t.Fatal(err)
	}
	wantOps := map[string]string{
		"preview-envelope-funding": "read",
		"apply-envelope-funding":   "write",
	}
	seen := map[string]bool{}
	for _, entry := range catalog {
		if wantAccess, ok := wantOps[entry.Name]; ok {
			if entry.Domain != "envelopes" || entry.HouseholdAccess != wantAccess {
				t.Fatalf("unexpected catalog entry: %+v", entry)
			}
			seen[entry.Name] = true
		}
	}
	if len(seen) != len(wantOps) {
		t.Fatalf("missing envelope funding ops in catalog: seen=%v", seen)
	}

	prevReqSchema, prevResSchema := loadEnvelopeFundingContract(t, cfg, "preview-envelope-funding", "read")
	applyReqSchema, applyResSchema := loadEnvelopeFundingContract(t, cfg, "apply-envelope-funding", "write")

	// Validate ops sample payloads against request schemas.
	for _, tc := range []struct {
		op     string
		schema *jsonschema.Resolved
	}{
		{"preview-envelope-funding", prevReqSchema},
		{"apply-envelope-funding", applyReqSchema},
	} {
		sampleRaw := mustCommand(t, cfg, "", "", "ops", "sample", tc.op)
		if err := tc.schema.Validate(decodeAnyJSON(t, sampleRaw)); err != nil {
			t.Fatalf("%s sample failed schema validation: %v", tc.op, err)
		}
	}

	// 2. Populate SQLite household with non-round targets and exercise CLI JSON E2E.
	db := filepath.Join(t.TempDir(), "envelope-funding-cli.sqlite")
	mustCommand(t, cfg, db, `{"date":"2026-04-01","amount":{"currency":"USD","amount":"2000.00"}}`, "ops", "set-opening-cash")
	mustCommand(t, cfg, db, `{"month":"2026-04","category":"groceries","target":{"currency":"USD","amount":"425.50"}}`, "ops", "save-category-spending-target")
	mustCommand(t, cfg, db, `{"month":"2026-04","category":"utilities","target":{"currency":"USD","amount":"149.75"}}`, "ops", "save-category-spending-target")
	mustCommand(t, cfg, db, `{"month":"2026-04","category":"dining","target":{"currency":"USD","amount":"120.25"}}`, "ops", "save-category-spending-target")

	prevRaw := mustCommand(t, cfg, db, `{"date":"2026-04-01","priorities":["groceries","utilities"]}`, "ops", "preview-envelope-funding")
	if err := prevResSchema.Validate(decodeAnyJSON(t, prevRaw)); err != nil {
		t.Fatalf("preview response failed schema validation: %v\nraw=%s", err, string(prevRaw))
	}
	var preview planning.EnvelopeFundingResult
	if err := json.Unmarshal(prevRaw, &preview); err != nil {
		t.Fatal(err)
	}
	if preview.TotalProposed.Cents() != 69550 || preview.AvailableAfter.Cents() != 130450 {
		t.Fatalf("unexpected CLI preview totals: %+v", preview)
	}

	// Apply with preview's targetRevisions.
	applyReq, err := json.Marshal(planning.ApplyEnvelopeFundingRequest{
		Date:              "2026-04-01",
		Priorities:        []string{"groceries", "utilities"},
		ExpectedRevisions: preview.TargetRevisions,
	})
	if err != nil {
		t.Fatal(err)
	}
	applyRaw := mustCommand(t, cfg, db, string(applyReq), "ops", "apply-envelope-funding")
	if err := applyResSchema.Validate(decodeAnyJSON(t, applyRaw)); err != nil {
		t.Fatalf("apply response failed schema validation: %v\nraw=%s", err, string(applyRaw))
	}
	var applied planning.ApplyEnvelopeFundingResult
	if err := json.Unmarshal(applyRaw, &applied); err != nil {
		t.Fatal(err)
	}
	if applied.TotalApplied.Cents() != 69550 || len(applied.Moves) != 3 || applied.Envelopes.AvailableToAssign.Cents() != 130450 {
		t.Fatalf("unexpected CLI apply result: %+v", applied)
	}

	// 3. Stale revision returns revision_conflict with exact JSON pointer.
	staleReq := `{"date":"2026-04-01","expectedRevisions":{"groceries":"stale-rev"}}`
	staleEnv, staleErr := command(t, cfg, db, staleReq, "ops", "apply-envelope-funding")
	if staleErr == nil || staleEnv.Error == nil || staleEnv.Error.Code != "revision_conflict" || staleEnv.Error.Pointer != "/expectedRevisions/groceries" {
		t.Fatalf("expected revision_conflict at /expectedRevisions/groceries, got env=%+v err=%v", staleEnv, staleErr)
	}

	// 4. Fail-closed shortfallPolicy returns invalid_input at /shortfallPolicy.
	mustCommand(t, cfg, db, `{"month":"2026-04","category":"vacation","target":{"currency":"USD","amount":"5000.00"}}`, "ops", "save-category-spending-target")
	failEnv, failErr := command(t, cfg, db, `{"date":"2026-04-01","shortfallPolicy":"fail"}`, "ops", "apply-envelope-funding")
	if failErr == nil || failEnv.Error == nil || failEnv.Error.Code != "invalid_input" || failEnv.Error.Pointer != "/shortfallPolicy" {
		t.Fatalf("expected invalid_input at /shortfallPolicy, got env=%+v err=%v", failEnv, failErr)
	}
}
