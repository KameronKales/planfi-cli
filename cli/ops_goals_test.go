package cli_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/cli"
	"github.com/KameronKales/planfi-cli/planning"
	"github.com/google/jsonschema-go/jsonschema"
)

func init() {
	registerOperationContractSuite("goals", runGoalsOperationContracts)
}

func runGoalsOperationContracts(h *contractHarness) {
	t := h.t
	type object = contractObject

	// Seed active entities referenced by the synthetic goal and life-event samples.
	h.run("save-household-entity", object{
		"effectiveAt": "2026-06-01",
		"payload": object{
			"id":          "alex",
			"kind":        "person",
			"displayName": "Alex Rivera",
		},
	})
	h.run("save-household-entity", object{
		"effectiveAt": "2026-06-01",
		"payload": object{
			"id":          "maya",
			"kind":        "person",
			"displayName": "Maya Rivera",
		},
	})

	// 1. HouseholdGoal CRUD lifecycle via published synthetic samples.
	savedGoal := h.run("save-household-goal", h.examples["save-household-goal"]).(object)
	if savedGoal["status"] != "active" || savedGoal["revision"] != "1" {
		t.Fatalf("unexpected save-household-goal result: %+v", savedGoal)
	}
	gotGoal := h.run("get-household-goal", h.examples["get-household-goal"]).(object)
	if gotGoal["revision"] != "1" || gotGoal["payload"].(object)["id"] != "goal-college-2034" {
		t.Fatalf("unexpected get-household-goal result: %+v", gotGoal)
	}
	listedGoals := h.run("list-household-goals", h.examples["list-household-goals"]).([]any)
	if len(listedGoals) != 1 {
		t.Fatalf("list-household-goals len = %d, want 1", len(listedGoals))
	}

	// 2. HouseholdLifeEvent CRUD + ComposeLifeEvents lifecycle via published samples.
	savedEvent := h.run("save-life-event", h.examples["save-life-event"]).(object)
	if savedEvent["status"] != "active" || savedEvent["revision"] != "1" {
		t.Fatalf("unexpected save-life-event result: %+v", savedEvent)
	}
	gotEvent := h.run("get-life-event", h.examples["get-life-event"]).(object)
	if gotEvent["revision"] != "1" || gotEvent["payload"].(object)["id"] != "ev-parental-leave-2027" {
		t.Fatalf("unexpected get-life-event result: %+v", gotEvent)
	}
	listedEvents := h.run("list-life-events", h.examples["list-life-events"]).([]any)
	if len(listedEvents) != 1 {
		t.Fatalf("list-life-events len = %d, want 1", len(listedEvents))
	}
	composed := h.run("compose-life-events", h.examples["compose-life-events"]).(object)
	if composed["completeness"] != "complete" || len(composed["appliedEventIds"].([]any)) != 1 || len(composed["investLifeEvents"].([]any)) != 1 {
		t.Fatalf("unexpected compose-life-events result: %+v", composed)
	}

	// 3. Archive both records via published samples.
	archivedEvent := h.run("archive-life-event", h.examples["archive-life-event"]).(object)
	if archivedEvent["status"] != "tombstoned" || archivedEvent["revision"] != "2" {
		t.Fatalf("unexpected archive-life-event result: %+v", archivedEvent)
	}
	archivedGoal := h.run("archive-household-goal", h.examples["archive-household-goal"]).(object)
	if archivedGoal["status"] != "tombstoned" || archivedGoal["revision"] != "2" {
		t.Fatalf("unexpected archive-household-goal result: %+v", archivedGoal)
	}
}

func TestGoalsOperationsCatalogAndSchemas(t *testing.T) {
	requireSQLite(t)
	cfg := cli.Config{}

	// 1. Verify canonical/full catalog counts and domain coverage include goals.
	var canonicalCatalog []struct {
		Name            string `json:"name"`
		Domain          string `json:"domain"`
		HouseholdAccess string `json:"householdAccess"`
	}
	if err := json.Unmarshal(mustCommand(t, cfg, "", "", "ops", "catalog", "-exclude-deprecated"), &canonicalCatalog); err != nil {
		t.Fatal(err)
	}
	if len(canonicalCatalog) < 222 {
		t.Fatalf("canonical catalog (-exclude-deprecated) len = %d, want >= 222", len(canonicalCatalog))
	}
	var fullCatalog []struct {
		Name            string `json:"name"`
		Domain          string `json:"domain"`
		HouseholdAccess string `json:"householdAccess"`
	}
	if err := json.Unmarshal(mustCommand(t, cfg, "", "", "ops", "catalog"), &fullCatalog); err != nil {
		t.Fatal(err)
	}
	if len(fullCatalog) != len(canonicalCatalog)+7 {
		t.Fatalf("full catalog len = %d, want %d (%d canonical + 7 deprecated aliases)", len(fullCatalog), len(canonicalCatalog)+7, len(canonicalCatalog))
	}
	domains := map[string]int{}
	for _, op := range canonicalCatalog {
		domains[op.Domain]++
	}
	if len(domains) < 18 {
		t.Fatalf("canonical catalog domain count = %d (%v), want >= 18", len(domains), domains)
	}

	// 2. Verify all 15 goals operations in exact alphabetical order with read/write householdAccess.
	wantOps := []struct {
		name   string
		access string
	}{
		{"archive-baseline-plan", "write"},
		{"archive-household-goal", "write"},
		{"archive-life-event", "write"},
		{"compose-life-events", "read"},
		{"evaluate-baseline-plan", "read"},
		{"evaluate-goal-feasibility", "read"},
		{"get-baseline-plan", "read"},
		{"get-household-goal", "read"},
		{"get-life-event", "read"},
		{"list-baseline-plan-revisions", "read"},
		{"list-household-goals", "read"},
		{"list-life-events", "read"},
		{"save-baseline-plan", "write"},
		{"save-household-goal", "write"},
		{"save-life-event", "write"},
	}

	var goalsCatalog []struct {
		Name            string `json:"name"`
		Domain          string `json:"domain"`
		HouseholdAccess string `json:"householdAccess"`
	}
	if err := json.Unmarshal(mustCommand(t, cfg, "", "", "ops", "catalog", "-domain", "goals"), &goalsCatalog); err != nil {
		t.Fatal(err)
	}
	if len(goalsCatalog) != len(wantOps) {
		t.Fatalf("goals catalog len = %d, want %d: %+v", len(goalsCatalog), len(wantOps), goalsCatalog)
	}
	for i, want := range wantOps {
		got := goalsCatalog[i]
		if got.Name != want.name || got.Domain != "goals" || got.HouseholdAccess != want.access {
			t.Errorf("goals catalog[%d] = %+v, want {Name:%s Domain:goals HouseholdAccess:%s}", i, got, want.name, want.access)
		}
	}

	// 3. Load Draft 2020-12 schemas (both full and compact) and validate all 9 synthetic samples.
	loadSchema := func(name string) (*jsonschema.Resolved, *jsonschema.Resolved) {
		t.Helper()
		var contract struct {
			RequestSchema json.RawMessage `json:"requestSchema"`
			ResultSchema  json.RawMessage `json:"resultSchema"`
		}
		if err := json.Unmarshal(mustCommand(t, cfg, "", "", "ops", "schema", name), &contract); err != nil {
			t.Fatalf("ops schema %s: %v", name, err)
		}
		// Ensure compact schema also emits cleanly.
		mustCommand(t, cfg, "", "", "ops", "schema", "-compact", name)

		var reqS, resS jsonschema.Schema
		if err := json.Unmarshal(contract.RequestSchema, &reqS); err != nil {
			t.Fatalf("%s requestSchema unmarshal: %v", name, err)
		}
		if err := json.Unmarshal(contract.ResultSchema, &resS); err != nil {
			t.Fatalf("%s resultSchema unmarshal: %v", name, err)
		}
		reqResolved, err := reqS.Resolve(nil)
		if err != nil {
			t.Fatalf("%s requestSchema resolve: %v", name, err)
		}
		resResolved, err := resS.Resolve(nil)
		if err != nil {
			t.Fatalf("%s resultSchema resolve: %v", name, err)
		}
		return reqResolved, resResolved
	}

	reqSchemas := make(map[string]*jsonschema.Resolved, len(wantOps))
	resSchemas := make(map[string]*jsonschema.Resolved, len(wantOps))
	for _, op := range wantOps {
		reqSchemas[op.name], resSchemas[op.name] = loadSchema(op.name)
		rawSample := mustCommand(t, cfg, "", "", "ops", "sample", op.name)
		for _, forbidden := range []string{"/Users/", "/home/", `C:\Users\`, "@gmail.com", "https://", "http://"} {
			if strings.Contains(string(rawSample), forbidden) {
				t.Errorf("sample %q contains forbidden pattern %q: %s", op.name, forbidden, string(rawSample))
			}
		}
		var sampleObj any
		if err := json.Unmarshal(rawSample, &sampleObj); err != nil {
			t.Fatalf("%s sample decode: %v", op.name, err)
		}
		if err := reqSchemas[op.name].Validate(sampleObj); err != nil {
			t.Fatalf("%s sample failed Draft 2020-12 requestSchema: %v", op.name, err)
		}
	}

	// 4. Positive schema checks covering alternate valid variants.
	type object = map[string]any
	validCases := []struct {
		name   string
		schema *jsonschema.Resolved
		doc    any
	}{
		{
			"save-household-goal minimal one_time nominal with budget_cash and omitted allocationBps",
			reqSchemas["save-household-goal"],
			object{
				"effectiveAt": "2026-06-01",
				"payload": object{
					"id":           "goal-emergency",
					"name":         "Emergency Reserve",
					"category":     "emergency_reserve",
					"status":       "active",
					"priority":     "essential",
					"cadence":      "one_time",
					"targetAmount": object{"status": "known", "value": object{"currency": "USD", "amount": "45000.00"}},
					"flexibility":  object{"amountFlexibility": "fixed", "timingFlexibility": "fixed"},
					"fundingSources": []any{
						object{"sourceKind": "budget_cash", "sourceRef": "household-cash"},
					},
				},
			},
		},
		{
			"save-household-goal superseded with supersededByGoalId and unknown targetAmount",
			reqSchemas["save-household-goal"],
			object{
				"effectiveAt":      "2026-06-05",
				"expectedRevision": "1",
				"payload": object{
					"id":                 "goal-home-v1",
					"name":               "Initial Down Payment",
					"category":           "home_purchase",
					"status":             "superseded",
					"supersededByGoalId": "goal-home-v2",
					"priority":           "important",
					"cadence":            "one_time",
					"targetAmount":       object{"status": "unknown"},
					"targetDateRange":    object{"earliest": "2028-01-01", "latest": "2029-12-31"},
					"flexibility":        object{"amountFlexibility": "flexible", "timingFlexibility": "flexible_years", "maxDelayMonths": 24},
					"manualProgressOverride": object{
						"amount": object{"status": "known", "value": object{"currency": "USD", "amount": "0.00"}},
						"asOf":   "2026-06-05",
					},
				},
			},
		},
		{
			"save-life-event member_death with tax impact and investMapping",
			reqSchemas["save-life-event"],
			object{
				"effectiveAt": "2026-06-01",
				"payload": object{
					"id":        "ev-survivor-stress",
					"name":      "Survivor Contingency Stress Test",
					"kind":      "member_death",
					"status":    "hypothetical",
					"eventDate": "2029-01-01",
					"impacts": object{
						"oneTimeCashFlow":      object{"status": "known", "value": object{"currency": "USD", "amount": "500000.00"}},
						"oneTimeTaxImpact":     object{"status": "known", "value": object{"currency": "USD", "amount": "0.00"}},
						"taxTreatment":         "tax_exempt",
						"taxFilingStatusAfter": "qualifying_surviving_spouse",
					},
					"investMapping": object{
						"earnerIndex":               0,
						"survivorSpendingFactorBps": 7500,
						"lifeInsuranceLumpSum":      object{"currency": "USD", "amount": "500000.00"},
						"ssSurvivorAnnualBenefit":   object{"currency": "USD", "amount": "28000.00"},
					},
				},
			},
		},
		{
			"list-household-goals empty object filter",
			reqSchemas["list-household-goals"],
			object{},
		},
		{
			"list-life-events empty object filter",
			reqSchemas["list-life-events"],
			object{},
		},
		{
			"compose-life-events minimal request with scenarioId",
			reqSchemas["compose-life-events"],
			object{
				"asOf":       "2026-06-15",
				"scenarioId": "baseline",
			},
		},
	}
	for _, tc := range validCases {
		if err := tc.schema.Validate(tc.doc); err != nil {
			t.Errorf("valid schema case %q failed: %v", tc.name, err)
		}
	}

	// 5. Negative schema checks across all 9 goals operations.
	baseGoal := func() object {
		return object{
			"id":           "goal-1",
			"name":         "Test Goal",
			"category":     "retirement",
			"status":       "active",
			"priority":     "essential",
			"cadence":      "one_time",
			"targetAmount": object{"status": "known", "value": object{"currency": "USD", "amount": "100000.00"}},
			"flexibility":  object{"amountFlexibility": "fixed", "timingFlexibility": "fixed"},
		}
	}
	baseEvent := func() object {
		return object{
			"id":        "ev-1",
			"name":      "Test Event",
			"kind":      "relocation",
			"status":    "planned",
			"eventDate": "2027-01-01",
			"impacts":   object{"taxTreatment": "not_applicable"},
		}
	}
	mutGoal := func(fn func(object)) object {
		g := baseGoal()
		fn(g)
		return object{"effectiveAt": "2026-06-01", "payload": g}
	}
	mutEvent := func(fn func(object)) object {
		e := baseEvent()
		fn(e)
		return object{"effectiveAt": "2026-06-01", "payload": e}
	}

	invalidCases := []struct {
		name   string
		schema *jsonschema.Resolved
		doc    any
	}{
		{"save-goal unknown top field", reqSchemas["save-household-goal"], object{"effectiveAt": "2026-06-01", "payload": baseGoal(), "extra": true}},
		{"save-goal unknown payload field", reqSchemas["save-household-goal"], mutGoal(func(g object) { g["bogus"] = 1 })},
		{"save-goal bad category", reqSchemas["save-household-goal"], mutGoal(func(g object) { g["category"] = "yacht" })},
		{"save-goal bad status", reqSchemas["save-household-goal"], mutGoal(func(g object) { g["status"] = "archived" })},
		{"save-goal bad priority", reqSchemas["save-household-goal"], mutGoal(func(g object) { g["priority"] = "critical" })},
		{"save-goal supersededByGoalId on active", reqSchemas["save-household-goal"], mutGoal(func(g object) { g["supersededByGoalId"] = "goal-2" })},
		{"save-goal recurring missing recurrence", reqSchemas["save-household-goal"], mutGoal(func(g object) { g["cadence"] = "recurring" })},
		{"save-goal one_time with recurrence", reqSchemas["save-household-goal"], mutGoal(func(g object) { g["recurrence"] = object{"frequency": "annual", "occurrenceCount": 4} })},
		{"save-goal real_today missing inflationReferenceDate", reqSchemas["save-household-goal"], mutGoal(func(g object) { g["targetAmountBasis"] = "real_today" })},
		{"save-goal nominal with inflationReferenceDate", reqSchemas["save-household-goal"], mutGoal(func(g object) { g["inflationReferenceDate"] = "2026-06-01" })},
		{"save-goal fixed timing with nonzero maxDelayMonths", reqSchemas["save-household-goal"], mutGoal(func(g object) {
			g["flexibility"] = object{"amountFlexibility": "fixed", "timingFlexibility": "fixed", "maxDelayMonths": 3}
		})},
		{"save-goal dedicated_cash_override missing overrideBalance", reqSchemas["save-household-goal"], mutGoal(func(g object) {
			g["fundingSources"] = []any{object{"sourceKind": "dedicated_cash_override", "sourceRef": "cash-box"}}
		})},
		{"save-goal investment_account with overrideBalance", reqSchemas["save-household-goal"], mutGoal(func(g object) {
			g["fundingSources"] = []any{object{
				"sourceKind":      "investment_account",
				"sourceRef":       "taxable",
				"overrideBalance": object{"currency": "USD", "amount": "100.00"},
			}}
		})},
		{"save-goal budget_cash wrong sourceRef", reqSchemas["save-household-goal"], mutGoal(func(g object) {
			g["fundingSources"] = []any{object{"sourceKind": "budget_cash", "sourceRef": "checking"}}
		})},
		{"save-goal negative targetAmount", reqSchemas["save-household-goal"], mutGoal(func(g object) {
			g["targetAmount"] = object{"status": "known", "value": object{"currency": "USD", "amount": "-1.00"}}
		})},
		{"save-goal zero expectedRevision", reqSchemas["save-household-goal"], object{"effectiveAt": "2026-06-01", "expectedRevision": "0", "payload": baseGoal()}},
		{"get-goal unknown field", reqSchemas["get-household-goal"], object{"id": "goal-1", "extra": 1}},
		{"get-goal bad id", reqSchemas["get-household-goal"], object{"id": "-bad-id"}},
		{"get-goal bad asOf", reqSchemas["get-household-goal"], object{"id": "goal-1", "asOf": "2026-13-01"}},
		{"list-goals bad category", reqSchemas["list-household-goals"], object{"category": "invalid"}},
		{"list-goals unknown field", reqSchemas["list-household-goals"], object{"extra": 1}},
		{"archive-goal missing expectedRevision", reqSchemas["archive-household-goal"], object{"id": "goal-1", "effectiveAt": "2026-06-30"}},
		{"archive-goal unknown field", reqSchemas["archive-household-goal"], object{"id": "goal-1", "effectiveAt": "2026-06-30", "expectedRevision": "1", "extra": 1}},
		{"save-event unknown top field", reqSchemas["save-life-event"], object{"effectiveAt": "2026-06-01", "payload": baseEvent(), "extra": 1}},
		{"save-event bad kind", reqSchemas["save-life-event"], mutEvent(func(e object) { e["kind"] = "lottery_win" })},
		{"save-event bad status", reqSchemas["save-life-event"], mutEvent(func(e object) { e["status"] = "active" })},
		{"save-event bad taxTreatment", reqSchemas["save-life-event"], mutEvent(func(e object) { e["impacts"] = object{"taxTreatment": "inferred"} })},
		{"save-event bad taxFilingStatusAfter", reqSchemas["save-life-event"], mutEvent(func(e object) {
			e["impacts"] = object{"taxTreatment": "not_applicable", "taxFilingStatusAfter": "married"}
		})},
		{"save-event bad earnerIndex", reqSchemas["save-life-event"], mutEvent(func(e object) { e["investMapping"] = object{"earnerIndex": 2} })},
		{"save-event negative newAnnualSalary", reqSchemas["save-life-event"], mutEvent(func(e object) {
			e["investMapping"] = object{"earnerIndex": 0, "newAnnualSalary": object{"currency": "USD", "amount": "-10.00"}}
		})},
		{"get-event unknown field", reqSchemas["get-life-event"], object{"id": "ev-1", "extra": 1}},
		{"get-event bad id", reqSchemas["get-life-event"], object{"id": "bad id"}},
		{"list-events bad kind", reqSchemas["list-life-events"], object{"kind": "unknown"}},
		{"list-events bad goalId", reqSchemas["list-life-events"], object{"goalId": "-bad"}},
		{"archive-event missing expectedRevision", reqSchemas["archive-life-event"], object{"id": "ev-1", "effectiveAt": "2026-06-30"}},
		{"compose-events missing asOf", reqSchemas["compose-life-events"], object{"horizonMonths": 12}},
		{"compose-events zero horizonMonths", reqSchemas["compose-life-events"], object{"asOf": "2026-06-15", "horizonMonths": 0}},
		{"compose-events horizonMonths over max", reqSchemas["compose-life-events"], object{"asOf": "2026-06-15", "horizonMonths": 721}},
		{"compose-events invalid includeStatuses", reqSchemas["compose-life-events"], object{"asOf": "2026-06-15", "includeStatuses": []any{"active"}}},
		{"compose-events unknown field", reqSchemas["compose-life-events"], object{"asOf": "2026-06-15", "extra": 1}},
	}
	for _, tc := range invalidCases {
		if err := tc.schema.Validate(tc.doc); err == nil {
			t.Errorf("schema unexpectedly accepted invalid case %q: %+v", tc.name, tc.doc)
		}
	}
}

func TestGoalsLiveWorkflowParityAndErrors(t *testing.T) {
	requireSQLite(t)
	cfg := cli.Config{}
	ctx := context.Background()
	db := filepath.Join(t.TempDir(), "goals-e2e.sqlite")

	// Resolve Draft 2020-12 request & result schemas for live validation.
	opNames := []string{
		"save-household-goal",
		"get-household-goal",
		"list-household-goals",
		"archive-household-goal",
		"save-life-event",
		"get-life-event",
		"list-life-events",
		"archive-life-event",
		"compose-life-events",
	}
	reqSchemas := make(map[string]*jsonschema.Resolved, len(opNames))
	resSchemas := make(map[string]*jsonschema.Resolved, len(opNames))
	for _, name := range opNames {
		var spec struct {
			RequestSchema jsonschema.Schema `json:"requestSchema"`
			ResultSchema  jsonschema.Schema `json:"resultSchema"`
		}
		if err := json.Unmarshal(mustCommand(t, cfg, "", "", "ops", "schema", name), &spec); err != nil {
			t.Fatalf("schema %s: %v", name, err)
		}
		var err error
		if reqSchemas[name], err = spec.RequestSchema.Resolve(nil); err != nil {
			t.Fatalf("resolve req %s: %v", name, err)
		}
		if resSchemas[name], err = spec.ResultSchema.Resolve(nil); err != nil {
			t.Fatalf("resolve res %s: %v", name, err)
		}
	}

	validateLive := func(op, reqJSON string) json.RawMessage {
		t.Helper()
		var reqAny any
		if err := json.Unmarshal([]byte(reqJSON), &reqAny); err != nil {
			t.Fatalf("%s req unmarshal: %v", op, err)
		}
		if err := reqSchemas[op].Validate(reqAny); err != nil {
			t.Fatalf("%s request failed Draft 2020-12 schema: %v", op, err)
		}
		raw := mustCommand(t, cfg, db, reqJSON, "ops", op)
		var resAny any
		if err := json.Unmarshal(raw, &resAny); err != nil {
			t.Fatalf("%s res unmarshal: %v", op, err)
		}
		if err := resSchemas[op].Validate(resAny); err != nil {
			t.Fatalf("%s live response failed Draft 2020-12 resultSchema: %v\nresponse=%s", op, err, string(raw))
		}
		return raw
	}

	// 1. Read-only ops must never auto-create a missing SQLite file.
	missingDB := filepath.Join(t.TempDir(), "never-created.sqlite")
	for _, tc := range []struct {
		op   string
		body string
	}{
		{"get-household-goal", `{"id":"goal-a"}`},
		{"list-household-goals", `{}`},
		{"get-life-event", `{"id":"ev-a"}`},
		{"list-life-events", `{}`},
		{"compose-life-events", `{"asOf":"2026-06-15"}`},
	} {
		if _, err := command(t, cfg, missingDB, tc.body, "ops", tc.op); err == nil {
			t.Fatalf("%s on missing DB unexpectedly succeeded", tc.op)
		}
		if _, statErr := os.Stat(missingDB); !os.IsNotExist(statErr) {
			t.Fatalf("%s auto-created missing SQLite file %s", tc.op, missingDB)
		}
	}

	// 2. Seed entity and a saved scenario for compose-life-events scenario overlay testing.
	mustCommand(t, cfg, db, `{
		"effectiveAt": "2026-06-01",
		"payload": {"id": "alex", "kind": "person", "displayName": "Alex Rivera"}
	}`, "ops", "save-household-entity")
	examplePlan := mustCommand(t, cfg, "", "", "ops", "example")
	var exampleObj map[string]json.RawMessage
	if err := json.Unmarshal(examplePlan, &exampleObj); err != nil {
		t.Fatal(err)
	}
	createScenarioReq, err := json.Marshal(map[string]any{
		"scenario": "baseline",
		"plan":     json.RawMessage(exampleObj["plan"]),
	})
	if err != nil {
		t.Fatal(err)
	}
	mustCommand(t, cfg, db, string(createScenarioReq), "ops", "create-scenario")

	// 3. HouseholdGoal create -> replace -> DAG cycle rejection -> archive -> bi-temporal AsOf -> re-adopt.
	goalAReq1 := `{
		"effectiveAt": "2026-06-01",
		"actorEntityId": "alex",
		"payload": {
			"id": "goal-a",
			"name": "Synthetic Emergency Reserve",
			"category": "emergency_reserve",
			"status": "active",
			"priority": "essential",
			"priorityRank": 1,
			"cadence": "one_time",
			"targetAmount": {"status": "known", "value": {"currency": "USD", "amount": "45010.07"}},
			"targetDate": "2027-06-01",
			"flexibility": {"amountFlexibility": "fixed", "timingFlexibility": "fixed"},
			"ownerEntityIds": ["alex"],
			"fundingSources": [
				{
					"sourceKind": "budget_cash",
					"sourceRef": "household-cash",
					"allocationBps": 10000,
					"plannedMonthlyContribution": {"currency": "USD", "amount": "750.00"}
				}
			]
		}
	}`
	savedARaw := validateLive("save-household-goal", goalAReq1)
	var savedA planning.VersionedEnvelope[planning.HouseholdGoal]
	if err := json.Unmarshal(savedARaw, &savedA); err != nil {
		t.Fatal(err)
	}
	if savedA.Revision != "1" || savedA.Payload.TargetAmountBasis != planning.GoalTargetBasisNominal {
		t.Fatalf("unexpected goal-a rev 1: %+v", savedA)
	}

	// Duplicate create without expectedRevision -> already_exists.
	dupGoalEnv, dupGoalErr := command(t, cfg, db, goalAReq1, "ops", "save-household-goal")
	if !errors.Is(dupGoalErr, planning.ErrAlreadyExists) || dupGoalEnv.Error == nil || dupGoalEnv.Error.Code != "already_exists" {
		t.Fatalf("duplicate save-household-goal = env:%+v err:%v, want already_exists", dupGoalEnv, dupGoalErr)
	}

	// Create goal-b depending on goal-a.
	goalBReq := `{
		"effectiveAt": "2026-06-02",
		"actorEntityId": "alex",
		"payload": {
			"id": "goal-b",
			"name": "Synthetic Home Down Payment",
			"category": "home_purchase",
			"status": "active",
			"priority": "important",
			"priorityRank": 2,
			"cadence": "one_time",
			"targetAmount": {"status": "known", "value": {"currency": "USD", "amount": "120000.00"}},
			"targetDate": "2029-06-01",
			"flexibility": {"amountFlexibility": "flexible", "timingFlexibility": "flexible_months", "maxDelayMonths": 12},
			"ownerEntityIds": ["alex"],
			"dependsOnGoalIds": ["goal-a"]
		}
	}`
	validateLive("save-household-goal", goalBReq)

	// Cross-goal dependency cycle (goal-a -> goal-b -> goal-a) must fail at /payload/dependsOnGoalIds with zero mutation.
	cycleReq := `{
		"effectiveAt": "2026-06-05",
		"expectedRevision": "1",
		"payload": {
			"id": "goal-a",
			"name": "Synthetic Emergency Reserve",
			"category": "emergency_reserve",
			"status": "active",
			"priority": "essential",
			"priorityRank": 1,
			"cadence": "one_time",
			"targetAmount": {"status": "known", "value": {"currency": "USD", "amount": "50000.00"}},
			"targetDate": "2027-06-01",
			"flexibility": {"amountFlexibility": "fixed", "timingFlexibility": "fixed"},
			"ownerEntityIds": ["alex"],
			"dependsOnGoalIds": ["goal-b"]
		}
	}`
	cycleEnv, cycleErr := command(t, cfg, db, cycleReq, "ops", "save-household-goal")
	if cycleErr == nil || cycleEnv.Error == nil || cycleEnv.Error.Code != "invalid_input" || cycleEnv.Error.Pointer != "/payload/dependsOnGoalIds" {
		t.Fatalf("cycle save-household-goal = env:%+v err:%v, want invalid_input at /payload/dependsOnGoalIds", cycleEnv, cycleErr)
	}
	// Verify zero partial mutation after cycle rejection: goal-a stays at rev 1 with original amount.
	afterCycleRaw := validateLive("get-household-goal", `{"id":"goal-a"}`)
	var afterCycle planning.VersionedEnvelope[planning.HouseholdGoal]
	if err := json.Unmarshal(afterCycleRaw, &afterCycle); err != nil {
		t.Fatal(err)
	}
	if afterCycle.Revision != "1" || len(afterCycle.Payload.DependsOnGoalIDs) != 0 {
		t.Fatalf("goal-a mutated after cycle rejection: %+v", afterCycle)
	}

	// Stale expectedRevision on goal-a -> revision_conflict.
	staleGoalReq := `{
		"effectiveAt": "2026-06-10",
		"expectedRevision": "99",
		"payload": {
			"id": "goal-a",
			"name": "Synthetic Emergency Reserve Updated",
			"category": "emergency_reserve",
			"status": "active",
			"priority": "essential",
			"cadence": "one_time",
			"targetAmount": {"status": "known", "value": {"currency": "USD", "amount": "46000.00"}},
			"flexibility": {"amountFlexibility": "fixed", "timingFlexibility": "fixed"}
		}
	}`
	staleGoalEnv, staleGoalErr := command(t, cfg, db, staleGoalReq, "ops", "save-household-goal")
	if !errors.Is(staleGoalErr, planning.ErrRevisionConflict) || staleGoalEnv.Error == nil || staleGoalEnv.Error.Code != "revision_conflict" {
		t.Fatalf("stale save-household-goal = env:%+v err:%v, want revision_conflict", staleGoalEnv, staleGoalErr)
	}

	// Valid update of goal-a at revision 1 -> revision 2 (effective 2026-06-10).
	goalAReq2 := `{
		"effectiveAt": "2026-06-10",
		"expectedRevision": "1",
		"actorEntityId": "alex",
		"payload": {
			"id": "goal-a",
			"name": "Synthetic Emergency Reserve",
			"category": "emergency_reserve",
			"status": "active",
			"priority": "essential",
			"priorityRank": 1,
			"cadence": "one_time",
			"targetAmount": {"status": "known", "value": {"currency": "USD", "amount": "50010.07"}},
			"targetDate": "2027-06-01",
			"flexibility": {"amountFlexibility": "fixed", "timingFlexibility": "fixed"},
			"ownerEntityIds": ["alex"]
		}
	}`
	updatedARaw := validateLive("save-household-goal", goalAReq2)
	var updatedA planning.VersionedEnvelope[planning.HouseholdGoal]
	if err := json.Unmarshal(updatedARaw, &updatedA); err != nil {
		t.Fatal(err)
	}
	if updatedA.Revision != "2" {
		t.Fatalf("goal-a updated revision = %q, want 2", updatedA.Revision)
	}

	// Archive goal-b with stale revision -> revision_conflict, then valid archive at rev 1 -> tombstoned rev 2.
	staleArchGoalEnv, staleArchGoalErr := command(t, cfg, db, `{"id":"goal-b","effectiveAt":"2026-06-20","expectedRevision":"2"}`, "ops", "archive-household-goal")
	if !errors.Is(staleArchGoalErr, planning.ErrRevisionConflict) || staleArchGoalEnv.Error == nil || staleArchGoalEnv.Error.Code != "revision_conflict" {
		t.Fatalf("stale archive-household-goal = env:%+v err:%v, want revision_conflict", staleArchGoalEnv, staleArchGoalErr)
	}
	archivedBRaw := validateLive("archive-household-goal", `{"id":"goal-b","effectiveAt":"2026-06-20","expectedRevision":"1","actorEntityId":"alex"}`)
	var archivedB planning.VersionedEnvelope[planning.HouseholdGoal]
	if err := json.Unmarshal(archivedBRaw, &archivedB); err != nil {
		t.Fatal(err)
	}
	if archivedB.Revision != "2" || archivedB.Status != planning.EnvelopeStatusTombstoned {
		t.Fatalf("unexpected archived goal-b: %+v", archivedB)
	}

	// Bi-temporal get and includeArchived list validation.
	validateLive("get-household-goal", `{"id":"goal-a","asOf":"2026-06-05"}`)
	validateLive("list-household-goals", `{"includeArchived":true}`)

	// 4. HouseholdLifeEvent create -> compose (standalone + scenario overlay) -> stale revision -> archive.
	ev1Req := `{
		"effectiveAt": "2026-06-01",
		"actorEntityId": "alex",
		"payload": {
			"id": "ev-salary-2027",
			"name": "Synthetic Promotion",
			"kind": "employment_change",
			"status": "planned",
			"eventDate": "2027-01-01",
			"affectedEntityIds": ["alex"],
			"affectedGoalIds": ["goal-a"],
			"impacts": {
				"monthlyIncomeDelta": {"status": "known", "value": {"currency": "USD", "amount": "1234.56"}},
				"taxTreatment": "not_applicable"
			},
			"investMapping": {
				"earnerIndex": 0,
				"newAnnualSalary": {"currency": "USD", "amount": "165000.00"}
			}
		}
	}`
	validateLive("save-life-event", ev1Req)

	// Second life event with ordinary_income and unknown tax impact -> partial completeness + household_layer_only diagnostic.
	ev2Req := `{
		"effectiveAt": "2026-06-01",
		"actorEntityId": "alex",
		"payload": {
			"id": "ev-sale-2027",
			"name": "Synthetic Property Sale",
			"kind": "property_sale",
			"status": "planned",
			"eventDate": "2027-03-01",
			"affectedEntityIds": ["alex"],
			"impacts": {
				"oneTimeCashFlow": {"status": "known", "value": {"currency": "USD", "amount": "85000.00"}},
				"oneTimeTaxImpact": {"status": "unknown"},
				"taxTreatment": "capital_gain"
			}
		}
	}`
	validateLive("save-life-event", ev2Req)

	// Duplicate create life event -> already_exists.
	dupEvEnv, dupEvErr := command(t, cfg, db, ev1Req, "ops", "save-life-event")
	if !errors.Is(dupEvErr, planning.ErrAlreadyExists) || dupEvEnv.Error == nil || dupEvEnv.Error.Code != "already_exists" {
		t.Fatalf("duplicate save-life-event = env:%+v err:%v, want already_exists", dupEvEnv, dupEvErr)
	}

	// Stale revision on save-life-event and archive-life-event -> revision_conflict.
	staleEvEnv, staleEvErr := command(t, cfg, db, `{
		"effectiveAt": "2026-06-10",
		"expectedRevision": "7",
		"payload": {
			"id": "ev-salary-2027",
			"name": "Synthetic Promotion",
			"kind": "employment_change",
			"status": "planned",
			"eventDate": "2027-01-01",
			"impacts": {"taxTreatment": "not_applicable"}
		}
	}`, "ops", "save-life-event")
	if !errors.Is(staleEvErr, planning.ErrRevisionConflict) || staleEvEnv.Error == nil || staleEvEnv.Error.Code != "revision_conflict" {
		t.Fatalf("stale save-life-event = env:%+v err:%v, want revision_conflict", staleEvEnv, staleEvErr)
	}

	composeStandaloneJSON := `{"asOf":"2026-06-15","horizonMonths":24}`
	composeStandaloneRaw := validateLive("compose-life-events", composeStandaloneJSON)
	var composeStandalone planning.ComposeLifeEventsResult
	if err := json.Unmarshal(composeStandaloneRaw, &composeStandalone); err != nil {
		t.Fatal(err)
	}
	if composeStandalone.Completeness != "partial" || len(composeStandalone.MissingInputs) == 0 || len(composeStandalone.UnmappedEventDiagnostics) != 1 {
		t.Fatalf("unexpected standalone compose result: %+v", composeStandalone)
	}

	composeOverlayJSON := `{"asOf":"2026-06-15","scenarioId":"baseline","eventIds":["ev-salary-2027"],"horizonMonths":24}`
	composeOverlayRaw := validateLive("compose-life-events", composeOverlayJSON)
	var composeOverlay planning.ComposeLifeEventsResult
	if err := json.Unmarshal(composeOverlayRaw, &composeOverlay); err != nil {
		t.Fatal(err)
	}
	if composeOverlay.Completeness != "complete" || composeOverlay.ComposedPlan == nil || composeOverlay.ScenarioID != "baseline" {
		t.Fatalf("unexpected scenario overlay compose result: %+v", composeOverlay)
	}

	// 5. Byte-for-byte Go vs CLI JSON parity across all 5 read operations.
	hRead, err := planning.OpenReadOnly(ctx, db)
	if err != nil {
		t.Fatalf("OpenReadOnly: %v", err)
	}
	defer hRead.Close()

	goGetGoal, err := hRead.GetHouseholdGoal(ctx, planning.GetHouseholdGoalRequest{ID: "goal-a", AsOf: "2026-06-05"})
	if err != nil {
		t.Fatalf("Go GetHouseholdGoal: %v", err)
	}
	assertGoalsJSONParity(t, "get-household-goal(asOf)", mustCommand(t, cfg, db, `{"id":"goal-a","asOf":"2026-06-05"}`, "ops", "get-household-goal"), goGetGoal)

	goListGoals, err := hRead.ListHouseholdGoals(ctx, planning.ListHouseholdGoalsRequest{IncludeArchived: true})
	if err != nil {
		t.Fatalf("Go ListHouseholdGoals: %v", err)
	}
	assertGoalsJSONParity(t, "list-household-goals(includeArchived)", mustCommand(t, cfg, db, `{"includeArchived":true}`, "ops", "list-household-goals"), goListGoals)

	goGetEvent, err := hRead.GetLifeEvent(ctx, planning.GetLifeEventRequest{ID: "ev-salary-2027", AsOf: "2026-06-15"})
	if err != nil {
		t.Fatalf("Go GetLifeEvent: %v", err)
	}
	assertGoalsJSONParity(t, "get-life-event(asOf)", mustCommand(t, cfg, db, `{"id":"ev-salary-2027","asOf":"2026-06-15"}`, "ops", "get-life-event"), goGetEvent)

	goListEvents, err := hRead.ListLifeEvents(ctx, planning.ListLifeEventsRequest{GoalID: "goal-a", AsOf: "2026-06-15"})
	if err != nil {
		t.Fatalf("Go ListLifeEvents: %v", err)
	}
	assertGoalsJSONParity(t, "list-life-events(goalId)", mustCommand(t, cfg, db, `{"goalId":"goal-a","asOf":"2026-06-15"}`, "ops", "list-life-events"), goListEvents)

	var composeStandaloneReq planning.ComposeLifeEventsRequest
	if err := json.Unmarshal([]byte(composeStandaloneJSON), &composeStandaloneReq); err != nil {
		t.Fatal(err)
	}
	goComposeStandalone, err := hRead.ComposeLifeEvents(ctx, composeStandaloneReq)
	if err != nil {
		t.Fatalf("Go ComposeLifeEvents(standalone): %v", err)
	}
	assertGoalsJSONParity(t, "compose-life-events(standalone)", composeStandaloneRaw, goComposeStandalone)

	var composeOverlayReq planning.ComposeLifeEventsRequest
	if err := json.Unmarshal([]byte(composeOverlayJSON), &composeOverlayReq); err != nil {
		t.Fatal(err)
	}
	goComposeOverlay, err := hRead.ComposeLifeEvents(ctx, composeOverlayReq)
	if err != nil {
		t.Fatalf("Go ComposeLifeEvents(overlay): %v", err)
	}
	assertGoalsJSONParity(t, "compose-life-events(overlay)", composeOverlayRaw, goComposeOverlay)

	// Archive life event and verify live list with includeArchived=true validates under Draft 2020-12.
	validateLive("archive-life-event", `{"id":"ev-sale-2027","effectiveAt":"2026-06-25","expectedRevision":"1","actorEntityId":"alex"}`)
	validateLive("list-life-events", `{"includeArchived":true}`)

	// 6. Live invalid-input RFC 6901 pointer errors (unknown fields, self-dep, bad enums, dates, secrets).
	invalidLiveCases := []struct {
		op      string
		body    string
		code    string
		pointer string
	}{
		{
			"save-household-goal",
			`{"effectiveAt":"2026-06-01","unknownKey":1,"payload":{"id":"g-unk","name":"Bad","category":"retirement","status":"active","priority":"essential","cadence":"one_time","targetAmount":{"status":"unknown"},"flexibility":{"amountFlexibility":"fixed","timingFlexibility":"fixed"}}}`,
			"invalid_input",
			"/unknownKey",
		},
		{
			"save-household-goal",
			`{"effectiveAt":"2026-06-01","payload":{"id":"g-self","name":"Self Dep","category":"retirement","status":"active","priority":"essential","cadence":"one_time","targetAmount":{"status":"unknown"},"flexibility":{"amountFlexibility":"fixed","timingFlexibility":"fixed"},"dependsOnGoalIds":["g-self"]}}`,
			"invalid_input",
			"/payload/dependsOnGoalIds/0",
		},
		{
			"save-household-goal",
			`{"effectiveAt":"2026-06-01","payload":{"id":"g-cat","name":"Bad Category","category":"bogus","status":"active","priority":"essential","cadence":"one_time","targetAmount":{"status":"unknown"},"flexibility":{"amountFlexibility":"fixed","timingFlexibility":"fixed"}}}`,
			"invalid_input",
			"/payload/category",
		},
		{
			"save-household-goal",
			`{"effectiveAt":"2026-06-01","payload":{"id":"g-secret","name":"Secret Note","category":"retirement","status":"active","priority":"essential","cadence":"one_time","targetAmount":{"status":"unknown"},"flexibility":{"amountFlexibility":"fixed","timingFlexibility":"fixed"},"notes":"-----BEGIN PRIVATE KEY-----"}}`,
			"invalid_input",
			"/payload/notes",
		},
		{
			"get-household-goal",
			`{"id":"-bad"}`,
			"invalid_input",
			"/id",
		},
		{
			"get-household-goal",
			`{"id":"goal-does-not-exist"}`,
			"not_found",
			"",
		},
		{
			"list-household-goals",
			`{"priority":"bogus"}`,
			"invalid_input",
			"/priority",
		},
		{
			"archive-household-goal",
			`{"id":"goal-a","effectiveAt":"2026-06-30","expectedRevision":"0"}`,
			"invalid_input",
			"/expectedRevision",
		},
		{
			"save-life-event",
			`{"effectiveAt":"2026-06-01","payload":{"id":"ev-bad-kind","name":"Bad Kind","kind":"bogus","status":"planned","eventDate":"2027-01-01","impacts":{"taxTreatment":"not_applicable"}}}`,
			"invalid_input",
			"/payload/kind",
		},
		{
			"save-life-event",
			`{"effectiveAt":"2026-06-01","payload":{"id":"ev-bad-end","name":"Bad End","kind":"parental_leave","status":"planned","eventDate":"2027-06-01","endDate":"2027-01-01","impacts":{"taxTreatment":"not_applicable"}}}`,
			"invalid_input",
			"/payload/endDate",
		},
		{
			"save-life-event",
			`{"effectiveAt":"2026-06-01","payload":{"id":"ev-secret","name":"Secret","kind":"relocation","status":"planned","eventDate":"2027-01-01","impacts":{"taxTreatment":"not_applicable"},"notes":"abandon ability able about above absent absorb abstract absurd abuse access accident"}}`,
			"invalid_input",
			"/payload/notes",
		},
		{
			"get-life-event",
			`{"id":"ev-missing"}`,
			"not_found",
			"",
		},
		{
			"list-life-events",
			`{"kind":"bogus"}`,
			"invalid_input",
			"/kind",
		},
		{
			"archive-life-event",
			`{"id":"ev-salary-2027","effectiveAt":"2026-06-30","expectedRevision":"0"}`,
			"invalid_input",
			"/expectedRevision",
		},
		{
			"compose-life-events",
			`{"asOf":"2026-06-15","horizonMonths":999}`,
			"invalid_input",
			"/horizonMonths",
		},
		{
			"compose-life-events",
			`{"asOf":"2026-06-15","extra":true}`,
			"invalid_input",
			"/extra",
		},
	}
	for _, tc := range invalidLiveCases {
		env, err := command(t, cfg, db, tc.body, "ops", tc.op)
		if err == nil || env.Error == nil || env.Error.Code != tc.code {
			t.Errorf("%s(%s): got env=%+v err=%v, want code=%s", tc.op, tc.body, env, err, tc.code)
			continue
		}
		if tc.pointer != "" && env.Error.Pointer != tc.pointer {
			t.Errorf("%s(%s): got pointer=%q, want %q (msg=%s)", tc.op, tc.body, env.Error.Pointer, tc.pointer, env.Error.Message)
		}
	}
}

func assertGoalsJSONParity(t *testing.T, label string, cliRaw json.RawMessage, goVal any) {
	t.Helper()
	goBytes, err := json.Marshal(goVal)
	if err != nil {
		t.Fatalf("%s marshal Go value: %v", label, err)
	}
	var cliCompact, goCompact bytes.Buffer
	if err := json.Compact(&cliCompact, cliRaw); err != nil {
		t.Fatalf("%s compact CLI JSON: %v", label, err)
	}
	if err := json.Compact(&goCompact, goBytes); err != nil {
		t.Fatalf("%s compact Go JSON: %v", label, err)
	}
	if !bytes.Equal(cliCompact.Bytes(), goCompact.Bytes()) {
		t.Fatalf("%s Go/CLI JSON mismatch:\nCLI: %s\nGo:  %s", label, cliCompact.String(), goCompact.String())
	}
}
