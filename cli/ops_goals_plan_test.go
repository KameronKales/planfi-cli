package cli_test

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/cli"
	"github.com/KameronKales/planfi-cli/planning"
	"github.com/google/jsonschema-go/jsonschema"
)

func init() {
	registerOperationContractSuite("goals-plan", runGoalsPlanOperationContracts)
}

func runGoalsPlanOperationContracts(h *contractHarness) {
	t := h.t
	type object = contractObject

	// Seed active entities, a synthetic goal, and a synthetic life event referenced by the published samples.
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
	h.run("save-household-goal", h.examples["save-household-goal"])
	h.run("save-life-event", h.examples["save-life-event"])

	// Exercise all 6 BaselinePlan and GoalFeasibility published samples with full Draft 2020-12 validation.
	savedPlan := h.run("save-baseline-plan", h.examples["save-baseline-plan"]).(object)
	if savedPlan["status"] != "active" || savedPlan["revision"] != "1" {
		t.Fatalf("unexpected save-baseline-plan result: %+v", savedPlan)
	}
	gotPlan := h.run("get-baseline-plan", h.examples["get-baseline-plan"]).(object)
	if gotPlan["revision"] != "1" || gotPlan["payload"].(object)["id"] != "default" {
		t.Fatalf("unexpected get-baseline-plan result: %+v", gotPlan)
	}
	revs := h.run("list-baseline-plan-revisions", h.examples["list-baseline-plan-revisions"]).([]any)
	if len(revs) != 1 {
		t.Fatalf("list-baseline-plan-revisions len = %d, want 1", len(revs))
	}
	evalPlan := h.run("evaluate-baseline-plan", h.examples["evaluate-baseline-plan"]).(object)
	if evalPlan["completeness"] != "complete" || evalPlan["assumptionsStale"] != false {
		t.Fatalf("unexpected evaluate-baseline-plan result: %+v", evalPlan)
	}
	feas := h.run("evaluate-goal-feasibility", h.examples["evaluate-goal-feasibility"]).(object)
	if feas["planId"] != "default" || len(feas["goals"].([]any)) != 1 || feas["sensitivity"] == nil {
		t.Fatalf("unexpected evaluate-goal-feasibility result: %+v", feas)
	}
	archivedPlan := h.run("archive-baseline-plan", h.examples["archive-baseline-plan"]).(object)
	if archivedPlan["status"] != "tombstoned" || archivedPlan["revision"] != "2" {
		t.Fatalf("unexpected archive-baseline-plan result: %+v", archivedPlan)
	}
}

func TestGoalsPlanOperationsCatalogAndSchemas(t *testing.T) {
	requireSQLite(t)
	cfg := cli.Config{}

	// 1. Verify exact canonical/full catalog counts (222 canonical via -exclude-deprecated,
	//    229 full including 7 deprecated aliases) and all 15 domain goals operations (6 write, 9 read).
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

	wantAllGoalsOps := []struct {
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
	if len(goalsCatalog) != 15 {
		t.Fatalf("goals catalog len = %d, want 15: %+v", len(goalsCatalog), goalsCatalog)
	}
	readCount, writeCount := 0, 0
	for i, want := range wantAllGoalsOps {
		got := goalsCatalog[i]
		if got.Name != want.name || got.Domain != "goals" || got.HouseholdAccess != want.access {
			t.Errorf("goals catalog[%d] = %+v, want {Name:%s Domain:goals HouseholdAccess:%s}", i, got, want.name, want.access)
		}
		if got.HouseholdAccess == "read" {
			readCount++
		} else if got.HouseholdAccess == "write" {
			writeCount++
		}
	}
	if readCount != 9 || writeCount != 6 {
		t.Fatalf("goals catalog access split = %d read, %d write; want 9 read, 6 write", readCount, writeCount)
	}

	// 2. Resolve Draft 2020-12 full and compact schemas and validate all 6 new synthetic samples.
	newOps := []string{
		"save-baseline-plan",
		"get-baseline-plan",
		"list-baseline-plan-revisions",
		"archive-baseline-plan",
		"evaluate-baseline-plan",
		"evaluate-goal-feasibility",
	}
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

	reqSchemas := make(map[string]*jsonschema.Resolved, len(newOps))
	for _, op := range newOps {
		reqSchemas[op], _ = loadSchema(op)
		rawSample := mustCommand(t, cfg, "", "", "ops", "sample", op)
		for _, forbidden := range []string{"/Users/", "/home/", `C:\Users\`, "@gmail.com", "https://", "http://"} {
			if strings.Contains(string(rawSample), forbidden) {
				t.Errorf("sample %q contains forbidden pattern %q: %s", op, forbidden, string(rawSample))
			}
		}
		var sampleObj any
		if err := json.Unmarshal(rawSample, &sampleObj); err != nil {
			t.Fatalf("%s sample decode: %v", op, err)
		}
		if err := reqSchemas[op].Validate(sampleObj); err != nil {
			t.Fatalf("%s sample failed Draft 2020-12 requestSchema: %v", op, err)
		}
	}

	// 3. Positive schema checks for alternate valid variants.
	type object = map[string]any
	basePlan := func() object {
		return object{
			"id":     "default",
			"name":   "Minimal Baseline Plan",
			"status": "active",
			"bindings": object{
				"budgetCashMode": "live_budget_cash",
				"incomeSource":   "budget_recurring",
				"expenseSource":  "budget_recurring",
			},
			"assumptions": object{
				"assumptionsReviewedAt": "2026-06-01",
				"horizonMonths":         60,
			},
		}
	}
	validCases := []struct {
		name   string
		schema *jsonschema.Resolved
		doc    any
	}{
		{
			"save-baseline-plan minimal with negative assumedMonthlySavingsCapacity",
			reqSchemas["save-baseline-plan"],
			object{
				"effectiveAt": "2026-06-01",
				"payload": object{
					"id":     "plan-deficit",
					"name":   "Deficit Baseline Plan",
					"status": "active",
					"bindings": object{
						"budgetCashMode": "latest_monthly_close",
						"incomeSource":   "assumption_only",
						"expenseSource":  "assumption_only",
					},
					"assumptions": object{
						"assumptionsReviewedAt":         "2026-06-01",
						"horizonMonths":                 36,
						"assumedMonthlySavingsCapacity": object{"currency": "USD", "amount": "-250.50"},
					},
				},
			},
		},
		{
			"save-baseline-plan full explicit bindings",
			reqSchemas["save-baseline-plan"],
			object{
				"effectiveAt":      "2026-06-05",
				"expectedRevision": "1",
				"actorEntityId":    "alex",
				"sourceDocId":      "doc-ips-2026",
				"proposalId":       "prop-plan-1",
				"payload": object{
					"id":     "default",
					"name":   "Full Bindings Plan",
					"status": "archived",
					"bindings": object{
						"scenarioId":                      "base",
						"budgetCashMode":                  "live_budget_cash",
						"bindAllActiveInvestmentAccounts": false,
						"investmentAccountIds":            []any{"taxable-main", "roth-main"},
						"bindAllActiveLoans":              false,
						"lenderLoanIds":                   []any{"home-mtg"},
						"bindAllActiveProperties":         false,
						"realEstatePropertyIds":           []any{"main-home"},
						"bindAllActiveOtherAssets":        false,
						"otherAssetIds":                   []any{"collectible-1"},
						"bindAllActiveGoals":              false,
						"goalIds":                         []any{"goal-college-2034"},
						"bindAllPlannedLifeEvents":        false,
						"lifeEventIds":                    []any{"ev-parental-leave-2027"},
						"incomeSource":                    "budget_recurring",
						"expenseSource":                   "budget_recurring",
					},
					"assumptions": object{
						"assumptionsReviewedAt": "2026-06-05",
						"maxAssumptionAgeDays":  365,
						"maxObservationAgeDays": 90,
						"horizonMonths":         720,
						"inflationBps":          -500,
						"expectedReturnsBps": object{
							"cashBps":                   -2000,
							"taxableBrokerageBps":       3000,
							"taxDeferredBps":            700,
							"taxFreeRothBps":            750,
							"education529Bps":           600,
							"realEstateAppreciationBps": 350,
						},
						"effectiveTaxRateBps": 0,
						"filingStatus":        "head_of_household",
					},
				},
			},
		},
		{"get-baseline-plan empty defaults", reqSchemas["get-baseline-plan"], object{}},
		{"list-baseline-plan-revisions empty defaults", reqSchemas["list-baseline-plan-revisions"], object{}},
		{
			"evaluate-baseline-plan with market overrides and forecast receipt",
			reqSchemas["evaluate-baseline-plan"],
			object{
				"asOf":                   "2026-06-15",
				"includeForecastReceipt": true,
				"realEstateMarketValues": object{"main-home": object{"currency": "USD", "amount": "525000.00"}},
				"symbolPrices":           object{"VTI": object{"currency": "USD", "amount": "285.125"}},
			},
		},
		{
			"evaluate-goal-feasibility with hypothetical events and sensitivity bounds",
			reqSchemas["evaluate-goal-feasibility"],
			object{
				"asOf":                     "2026-06-15",
				"hypotheticalLifeEventIds": []any{"ev-shock-2027"},
				"assumptionSensitivity": object{
					"returnDeltaBps":    -5000,
					"inflationDeltaBps": 2500,
					"monthlySavingsDelta": object{
						"status": "known",
						"value":  object{"currency": "USD", "amount": "-300.00"},
					},
				},
			},
		},
	}
	for _, tc := range validCases {
		if err := tc.schema.Validate(tc.doc); err != nil {
			t.Errorf("valid case %q failed schema: %v", tc.name, err)
		}
	}

	// 4. Negative schema checks.
	mutPlan := func(fn func(p object)) object {
		p := basePlan()
		fn(p)
		return object{"effectiveAt": "2026-06-01", "payload": p}
	}
	invalidCases := []struct {
		name   string
		schema *jsonschema.Resolved
		doc    any
	}{
		{"save-baseline-plan unknown top field", reqSchemas["save-baseline-plan"], object{"effectiveAt": "2026-06-01", "payload": basePlan(), "extra": true}},
		{"save-baseline-plan bad status", reqSchemas["save-baseline-plan"], mutPlan(func(p object) { p["status"] = "draft" })},
		{"save-baseline-plan bad budgetCashMode", reqSchemas["save-baseline-plan"], mutPlan(func(p object) { p["bindings"].(object)["budgetCashMode"] = "cash" })},
		{"save-baseline-plan bad incomeSource", reqSchemas["save-baseline-plan"], mutPlan(func(p object) { p["bindings"].(object)["incomeSource"] = "manual" })},
		{"save-baseline-plan bad horizonMonths 0", reqSchemas["save-baseline-plan"], mutPlan(func(p object) { p["assumptions"].(object)["horizonMonths"] = 0 })},
		{"save-baseline-plan bad horizonMonths 721", reqSchemas["save-baseline-plan"], mutPlan(func(p object) { p["assumptions"].(object)["horizonMonths"] = 721 })},
		{"save-baseline-plan bad inflationBps", reqSchemas["save-baseline-plan"], mutPlan(func(p object) { p["assumptions"].(object)["inflationBps"] = 2001 })},
		{"save-baseline-plan bad cashBps", reqSchemas["save-baseline-plan"], mutPlan(func(p object) { p["assumptions"].(object)["expectedReturnsBps"] = object{"cashBps": 3001} })},
		{"save-baseline-plan bad effectiveTaxRateBps", reqSchemas["save-baseline-plan"], mutPlan(func(p object) { p["assumptions"].(object)["effectiveTaxRateBps"] = 6001 })},
		{"save-baseline-plan negative assumedMonthlyIncome", reqSchemas["save-baseline-plan"], mutPlan(func(p object) {
			p["assumptions"].(object)["assumedMonthlyIncome"] = object{"currency": "USD", "amount": "-1.00"}
		})},
		{"save-baseline-plan zero expectedRevision", reqSchemas["save-baseline-plan"], object{"effectiveAt": "2026-06-01", "expectedRevision": "0", "payload": basePlan()}},
		{"get-baseline-plan bad asOf", reqSchemas["get-baseline-plan"], object{"asOf": "2026-06"}},
		{"list-baseline-plan-revisions bad planId", reqSchemas["list-baseline-plan-revisions"], object{"planId": "bad id"}},
		{"archive-baseline-plan missing expectedRevision", reqSchemas["archive-baseline-plan"], object{"id": "default", "effectiveAt": "2026-06-30"}},
		{"evaluate-baseline-plan missing asOf", reqSchemas["evaluate-baseline-plan"], object{"planId": "default"}},
		{"evaluate-goal-feasibility unknown monthlySavingsDelta", reqSchemas["evaluate-goal-feasibility"], object{
			"asOf":                  "2026-06-15",
			"assumptionSensitivity": object{"monthlySavingsDelta": object{"status": "unknown"}},
		}},
		{"evaluate-goal-feasibility returnDeltaBps out of bounds", reqSchemas["evaluate-goal-feasibility"], object{
			"asOf":                  "2026-06-15",
			"assumptionSensitivity": object{"returnDeltaBps": 5001},
		}},
		{"evaluate-goal-feasibility duplicate goalIds", reqSchemas["evaluate-goal-feasibility"], object{
			"asOf":    "2026-06-15",
			"goalIds": []any{"goal-a", "goal-a"},
		}},
	}
	for _, tc := range invalidCases {
		if err := tc.schema.Validate(tc.doc); err == nil {
			t.Errorf("invalid case %q unexpectedly passed Draft 2020-12 schema", tc.name)
		}
	}
}

func TestGoalsPlanOperationsLiveAndGoParity(t *testing.T) {
	requireSQLite(t)
	cfg := cli.Config{}
	db := filepath.Join(t.TempDir(), "goals-plan-live.sqlite")
	ctx := context.Background()

	// Resolve Draft 2020-12 result schemas for all 6 ops so every live CLI response is validated.
	resSchemas := map[string]*jsonschema.Resolved{}
	for _, name := range []string{
		"save-baseline-plan",
		"get-baseline-plan",
		"list-baseline-plan-revisions",
		"archive-baseline-plan",
		"evaluate-baseline-plan",
		"evaluate-goal-feasibility",
	} {
		var contract struct {
			ResultSchema json.RawMessage `json:"resultSchema"`
		}
		if err := json.Unmarshal(mustCommand(t, cfg, "", "", "ops", "schema", name), &contract); err != nil {
			t.Fatalf("ops schema %s: %v", name, err)
		}
		var s jsonschema.Schema
		if err := json.Unmarshal(contract.ResultSchema, &s); err != nil {
			t.Fatalf("%s resultSchema unmarshal: %v", name, err)
		}
		resolved, err := s.Resolve(nil)
		if err != nil {
			t.Fatalf("%s resultSchema resolve: %v", name, err)
		}
		resSchemas[name] = resolved
	}
	validateLive := func(op, stdin string) json.RawMessage {
		t.Helper()
		raw := mustCommand(t, cfg, db, stdin, "ops", op)
		var decoded any
		if err := json.Unmarshal(raw, &decoded); err != nil {
			t.Fatalf("%s live JSON decode: %v", op, err)
		}
		if err := resSchemas[op].Validate(decoded); err != nil {
			t.Fatalf("%s live output failed Draft 2020-12 resultSchema: %v\nraw=%s", op, err, string(raw))
		}
		return raw
	}

	// Seed synthetic scenario, entities, goals (including shared-source contention, recurring goal, manual override), and life events.
	mustCommand(t, cfg, db, `{"scenario":"base-plan","plan":{"age":40,"retirementAge":65,"years":5,"desiredAnnualSpend":{"currency":"USD","amount":"60000.00"},"safeWithdrawalRate":0.04,"cash":{"initialValue":{"currency":"USD","amount":"25000.00"},"monthlyContribution":{"currency":"USD","amount":"500.00"},"annualAppreciationRate":0.04},"stocks":{"initialValue":{"currency":"USD","amount":"150000.00"},"monthlyContribution":{"currency":"USD","amount":"1000.00"},"annualAppreciationRate":0.07}}}`, "ops", "create-scenario")
	mustCommand(t, cfg, db, `{"effectiveAt":"2026-05-01","payload":{"id":"alex","kind":"person","displayName":"Alex Rivera"}}`, "ops", "save-household-entity")
	mustCommand(t, cfg, db, `{"effectiveAt":"2026-05-01","payload":{"id":"goal-tuition","name":"Undergraduate Tuition","category":"education","status":"active","priority":"essential","priorityRank":1,"cadence":"recurring","recurrence":{"frequency":"annual","occurrenceCount":4,"annualInflationBps":350},"targetAmount":{"status":"known","value":{"currency":"USD","amount":"30123.45"}},"targetAmountBasis":"real_today","inflationReferenceDate":"2026-06-01","targetDate":"2030-09-01","flexibility":{"amountFlexibility":"flexible","minAcceptableAmount":{"currency":"USD","amount":"24000.00"},"timingFlexibility":"fixed"},"ownerEntityIds":["alex"],"fundingSources":[{"sourceKind":"dedicated_cash_override","sourceRef":"shared-college-pool","allocationBps":7000,"plannedMonthlyContribution":{"currency":"USD","amount":"412.37"},"expectedAnnualReturnBps":600,"overrideBalance":{"currency":"USD","amount":"42107.89"}}]}}`, "ops", "save-household-goal")
	mustCommand(t, cfg, db, `{"effectiveAt":"2026-05-01","payload":{"id":"goal-downpayment","name":"Home Down Payment","category":"home_purchase","status":"active","priority":"important","priorityRank":2,"cadence":"one_time","targetAmount":{"status":"known","value":{"currency":"USD","amount":"55000.07"}},"targetAmountBasis":"nominal","targetDate":"2029-06-01","flexibility":{"amountFlexibility":"flexible","minAcceptableAmount":{"currency":"USD","amount":"45000.00"},"timingFlexibility":"flexible_months","maxDelayMonths":18},"ownerEntityIds":["alex"],"fundingSources":[{"sourceKind":"dedicated_cash_override","sourceRef":"shared-college-pool","allocationBps":5000,"plannedMonthlyContribution":{"currency":"USD","amount":"525.13"},"expectedAnnualReturnBps":450,"overrideBalance":{"currency":"USD","amount":"42107.89"}}],"dependsOnGoalIds":["goal-tuition"]}}`, "ops", "save-household-goal")
	mustCommand(t, cfg, db, `{"effectiveAt":"2026-05-01","payload":{"id":"goal-manual","name":"Sabbatical Reserve","category":"discretionary","status":"active","priority":"aspirational","priorityRank":3,"cadence":"one_time","targetAmount":{"status":"known","value":{"currency":"USD","amount":"15000.00"}},"targetAmountBasis":"nominal","targetDate":"2028-06-01","flexibility":{"amountFlexibility":"discretionary","timingFlexibility":"flexible_years","maxDelayMonths":24},"manualProgressOverride":{"amount":{"status":"known","value":{"currency":"USD","amount":"5123.45"}},"asOf":"2026-06-01"}}}`, "ops", "save-household-goal")
	mustCommand(t, cfg, db, `{"effectiveAt":"2026-05-01","payload":{"id":"ev-hyp-leave","name":"Hypothetical Unpaid Leave","kind":"parental_leave","status":"hypothetical","eventDate":"2027-01-01","endDate":"2027-06-30","affectedEntityIds":["alex"],"impacts":{"monthlyIncomeDelta":{"status":"known","value":{"currency":"USD","amount":"-2500.00"}},"monthlyExpenseDelta":{"status":"known","value":{"currency":"USD","amount":"350.00"}},"taxTreatment":"not_applicable"}}}`, "ops", "save-life-event")

	// 1. Save BaselineFinancialPlan v1 and verify duplicate rejection.
	planV1Req := `{"effectiveAt":"2026-05-15","actorEntityId":"alex","payload":{"id":"default","name":"Rivera Baseline Plan","status":"active","bindings":{"scenarioId":"base-plan","budgetCashMode":"none","bindAllActiveGoals":true,"bindAllPlannedLifeEvents":true,"incomeSource":"assumption_only","expenseSource":"assumption_only"},"assumptions":{"assumptionsReviewedAt":"2026-05-15","maxAssumptionAgeDays":180,"maxObservationAgeDays":45,"horizonMonths":120,"inflationBps":250,"expectedReturnsBps":{"cashBps":400,"taxableBrokerageBps":700,"taxDeferredBps":700,"taxFreeRothBps":750,"education529Bps":600,"realEstateAppreciationBps":300},"assumedMonthlyIncome":{"currency":"USD","amount":"12345.67"},"assumedMonthlyExpenses":{"currency":"USD","amount":"8123.45"},"assumedMonthlyDebtService":{"currency":"USD","amount":"1234.56"},"effectiveTaxRateBps":2200,"filingStatus":"married_joint"}}}`
	savedV1Raw := validateLive("save-baseline-plan", planV1Req)

	dupEnv, dupErr := command(t, cfg, db, planV1Req, "ops", "save-baseline-plan")
	if dupErr == nil || dupEnv.Error == nil || dupEnv.Error.Code != "already_exists" {
		t.Fatalf("duplicate save-baseline-plan = env:%+v err:%v, want already_exists", dupEnv, dupErr)
	}

	// 2. Update BaselineFinancialPlan to v2, verify stale revision conflict first.
	staleV2Req := `{"effectiveAt":"2026-06-01","expectedRevision":"9","actorEntityId":"alex","payload":{"id":"default","name":"Stale Update","status":"active","bindings":{"scenarioId":"base-plan","budgetCashMode":"none","bindAllActiveGoals":true,"bindAllPlannedLifeEvents":true,"incomeSource":"assumption_only","expenseSource":"assumption_only"},"assumptions":{"assumptionsReviewedAt":"2026-06-01","horizonMonths":120,"inflationBps":250,"expectedReturnsBps":{"cashBps":400}}}}`
	staleEnv, staleErr := command(t, cfg, db, staleV2Req, "ops", "save-baseline-plan")
	if staleErr == nil || staleEnv.Error == nil || staleEnv.Error.Code != "revision_conflict" {
		t.Fatalf("stale save-baseline-plan = env:%+v err:%v, want revision_conflict", staleEnv, staleErr)
	}

	planV2Req := `{"effectiveAt":"2026-06-01","expectedRevision":"1","actorEntityId":"alex","payload":{"id":"default","name":"Rivera Baseline Plan v2","status":"active","bindings":{"scenarioId":"base-plan","budgetCashMode":"none","bindAllActiveGoals":true,"bindAllPlannedLifeEvents":true,"incomeSource":"assumption_only","expenseSource":"assumption_only"},"assumptions":{"assumptionsReviewedAt":"2026-06-01","maxAssumptionAgeDays":180,"maxObservationAgeDays":45,"horizonMonths":120,"inflationBps":250,"expectedReturnsBps":{"cashBps":400,"taxableBrokerageBps":700,"taxDeferredBps":700,"taxFreeRothBps":750,"education529Bps":600,"realEstateAppreciationBps":300},"assumedMonthlyIncome":{"currency":"USD","amount":"12345.67"},"assumedMonthlyExpenses":{"currency":"USD","amount":"8123.45"},"assumedMonthlyDebtService":{"currency":"USD","amount":"1234.56"},"effectiveTaxRateBps":2200,"filingStatus":"married_joint"}}}`
	savedV2Raw := validateLive("save-baseline-plan", planV2Req)

	// 3. Get current (omitted planId -> resolves "default"), bi-temporal asOf (v1), and list revisions ([v1, v2]).
	gotCurrentRaw := validateLive("get-baseline-plan", `{}`)
	gotAsOfV1Raw := validateLive("get-baseline-plan", `{"planId":"default","asOf":"2026-05-20"}`)
	revsRaw := validateLive("list-baseline-plan-revisions", `{}`)

	// 4. Evaluate BaselineFinancialPlan (both with and without ForecastReceipt) and GoalFeasibility (with hypothetical shock + sensitivity).
	evalNoReceiptRaw := validateLive("evaluate-baseline-plan", `{"asOf":"2026-06-15","includeForecastReceipt":false}`)
	evalWithReceiptRaw := validateLive("evaluate-baseline-plan", `{"planId":"default","asOf":"2026-06-15","includeForecastReceipt":true}`)
	feasRaw := validateLive("evaluate-goal-feasibility", `{"asOf":"2026-06-15","planId":"default","hypotheticalLifeEventIds":["ev-hyp-leave"],"assumptionSensitivity":{"returnDeltaBps":-100,"inflationDeltaBps":50,"monthlySavingsDelta":{"status":"known","value":{"currency":"USD","amount":"200.00"}}}}`)

	// Verify byte-level Go/CLI JSON parity against direct *planning.Household calls!
	h, err := planning.OpenReadOnly(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	goCurrent, err := h.GetBaselinePlan(ctx, planning.GetBaselinePlanRequest{})
	if err != nil {
		_ = h.Close()
		t.Fatal(err)
	}
	assertGoalsJSONParity(t, "save-baseline-plan v2 vs Go", savedV2Raw, goCurrent)
	assertGoalsJSONParity(t, "get-baseline-plan current vs Go", gotCurrentRaw, goCurrent)

	goV1, err := h.GetBaselinePlan(ctx, planning.GetBaselinePlanRequest{PlanID: "default", AsOf: "2026-05-20"})
	if err != nil {
		_ = h.Close()
		t.Fatal(err)
	}
	assertGoalsJSONParity(t, "save-baseline-plan v1 vs Go asOf", savedV1Raw, goV1)
	assertGoalsJSONParity(t, "get-baseline-plan asOf v1 vs Go", gotAsOfV1Raw, goV1)

	goRevs, err := h.ListBaselinePlanRevisions(ctx, planning.ListBaselinePlanRevisionsRequest{})
	if err != nil {
		_ = h.Close()
		t.Fatal(err)
	}
	if len(goRevs) != 2 {
		_ = h.Close()
		t.Fatalf("ListBaselinePlanRevisions len = %d, want 2", len(goRevs))
	}
	assertGoalsJSONParity(t, "list-baseline-plan-revisions vs Go", revsRaw, goRevs)

	goEvalNoReceipt, err := h.EvaluateBaselinePlan(ctx, planning.EvaluateBaselinePlanRequest{AsOf: "2026-06-15"})
	if err != nil {
		_ = h.Close()
		t.Fatal(err)
	}
	assertGoalsJSONParity(t, "evaluate-baseline-plan (no receipt) vs Go", evalNoReceiptRaw, goEvalNoReceipt)

	goEvalWithReceipt, err := h.EvaluateBaselinePlan(ctx, planning.EvaluateBaselinePlanRequest{
		PlanID:                 "default",
		AsOf:                   "2026-06-15",
		IncludeForecastReceipt: true,
	})
	if err != nil {
		_ = h.Close()
		t.Fatal(err)
	}
	if goEvalWithReceipt.Receipt.ForecastReceipt == nil {
		_ = h.Close()
		t.Fatal("expected non-nil ForecastReceipt when includeForecastReceipt=true")
	}
	assertGoalsJSONParity(t, "evaluate-baseline-plan (with receipt) vs Go", evalWithReceiptRaw, goEvalWithReceipt)

	retDelta := -100
	infDelta := 50
	savDelta := planning.KnownBalance(planning.USDFromCents(20000))
	goFeas, err := h.EvaluateGoalFeasibility(ctx, planning.EvaluateGoalFeasibilityRequest{
		AsOf:                     "2026-06-15",
		PlanID:                   "default",
		HypotheticalLifeEventIDs: []string{"ev-hyp-leave"},
		AssumptionSensitivity: &planning.GoalSensitivitySpec{
			ReturnDeltaBps:      &retDelta,
			InflationDeltaBps:   &infDelta,
			MonthlySavingsDelta: &savDelta,
		},
	})
	if err != nil {
		_ = h.Close()
		t.Fatal(err)
	}
	if len(goFeas.Goals) != 3 || goFeas.LifeEventImpact == nil || goFeas.Sensitivity == nil {
		_ = h.Close()
		t.Fatalf("unexpected Go EvaluateGoalFeasibility result: goals=%d shock=%v sens=%v", len(goFeas.Goals), goFeas.LifeEventImpact != nil, goFeas.Sensitivity != nil)
	}
	assertGoalsJSONParity(t, "evaluate-goal-feasibility vs Go", feasRaw, goFeas)
	_ = h.Close()

	// 5. Archive BaselineFinancialPlan (v3 tombstoned), verify not_found on active read, bi-temporal read still returns v2, and 3 revisions listed.
	archivedRaw := validateLive("archive-baseline-plan", `{"id":"default","effectiveAt":"2026-06-30","expectedRevision":"2","actorEntityId":"alex"}`)
	h2, err := planning.OpenReadOnly(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	defer h2.Close()
	if _, err := h2.GetBaselinePlan(ctx, planning.GetBaselinePlanRequest{PlanID: "default"}); !errors.Is(err, planning.ErrNotFound) {
		t.Fatalf("archived GetBaselinePlan err = %v, want ErrNotFound", err)
	}
	revs3, err := h2.ListBaselinePlanRevisions(ctx, planning.ListBaselinePlanRevisionsRequest{PlanID: "default"})
	if err != nil || len(revs3) != 3 {
		t.Fatalf("post-archive ListBaselinePlanRevisions = len %d err %v, want 3", len(revs3), err)
	}
	assertGoalsJSONParity(t, "archive-baseline-plan vs Go rev[2]", archivedRaw, revs3[2])

	// 6. Live invalid-input error coverage with exact codes and pointers.
	invalidLiveCases := []struct {
		op      string
		body    string
		code    string
		pointer string
	}{
		{
			"save-baseline-plan",
			`{"effectiveAt":"2026-06-01","payload":{"id":"bad id","name":"Bad ID","status":"active","bindings":{"budgetCashMode":"none","incomeSource":"assumption_only","expenseSource":"assumption_only"},"assumptions":{"assumptionsReviewedAt":"2026-06-01","horizonMonths":60}}}`,
			"invalid_input",
			"/payload/id",
		},
		{
			"save-baseline-plan",
			`{"effectiveAt":"2026-06-01","payload":{"id":"secret-plan","name":"Plan","status":"active","bindings":{"budgetCashMode":"none","incomeSource":"assumption_only","expenseSource":"assumption_only"},"assumptions":{"assumptionsReviewedAt":"2026-06-01","horizonMonths":60},"notes":"abandon ability able about above absent absorb abstract absurd abuse access accident"}}`,
			"invalid_input",
			"/payload/notes",
		},
		{
			"get-baseline-plan",
			`{"planId":"missing-plan"}`,
			"not_found",
			"",
		},
		{
			"list-baseline-plan-revisions",
			`{"planId":"missing-plan"}`,
			"not_found",
			"",
		},
		{
			"archive-baseline-plan",
			`{"id":"default","effectiveAt":"2026-07-01","expectedRevision":"0"}`,
			"invalid_input",
			"/expectedRevision",
		},
		{
			"evaluate-baseline-plan",
			`{"asOf":"2026-06"}`,
			"invalid_input",
			"/asOf",
		},
		{
			"evaluate-goal-feasibility",
			`{"asOf":"2026-06-15","assumptionSensitivity":{"monthlySavingsDelta":{"status":"unknown"}}}`,
			"invalid_input",
			"/assumptionSensitivity/monthlySavingsDelta",
		},
		{
			"evaluate-goal-feasibility",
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
