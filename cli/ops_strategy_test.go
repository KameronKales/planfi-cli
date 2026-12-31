package cli_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/cli"
	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/internal/mcp"
	"github.com/KameronKales/planfi-cli/planning"
	"github.com/google/jsonschema-go/jsonschema"
)

func init() {
	registerOperationContractSuite("strategy", runStrategyOperationContracts)
}

func runStrategyOperationContracts(h *contractHarness) {
	t := h.t
	type object = contractObject

	// Seed a synthetic household with a non-round cash balance ($10,000.07) so
	// household-cash conservation, receipt binding, and staleness checks exercise
	// real persisted state under Draft 2020-12 validation.
	h.run("set-opening-cash", object{
		"date":   "2026-06-01",
		"amount": object{"currency": "USD", "amount": "10000.07"},
	})
	h.run("save-entry", object{
		"entry": object{
			"id":        "rent",
			"name":      "Synthetic Rent",
			"kind":      "expense",
			"frequency": "monthly",
			"startDate": "2026-06-01",
			"amount":    object{"currency": "USD", "amount": "2000.00"},
		},
	})

	// 1. extract-candidate-actions
	extRes := h.run("extract-candidate-actions", h.examples["extract-candidate-actions"]).(object)
	digest, _ := extRes["householdStateDigest"].(string)
	if len(digest) != 64 {
		t.Fatalf("extract-candidate-actions householdStateDigest = %q, want 64-hex", digest)
	}
	sections, _ := extRes["sourceSections"].([]any)
	if len(sections) != 14 {
		t.Fatalf("extract-candidate-actions sourceSections len = %d, want 14", len(sections))
	}

	// 2. evaluate-composite-strategies (live feasible + infeasible + opt-in C6 draft)
	evalReq := object{
		"asOf":                          "2026-06-15",
		"cashHorizonThroughMonth":       "2026-06",
		"allocationBandBreachSeverity":  "blocking_on_worsen",
		"filingStatus":                  "married_joint",
		"baselineTaxableOrdinaryIncome": object{"currency": "USD", "amount": "180000.00"},
		"actions": []any{
			object{
				"id":               "act-cash-feasible",
				"kind":             "debt_prepayment",
				"sourceOp":         "compare-debt-payoff",
				"title":            "Synthetic debt prepayment",
				"summary":          "Deploy $2,500.07 upfront cash toward synthetic principal.",
				"affectedAccounts": []any{"checking-main"},
				"affectedEntities": []any{"alex"},
				"resourceEffects": []any{
					object{
						"resourceRef":   "household-cash",
						"amount":        object{"currency": "USD", "amount": "2500.07"},
						"timing":        "upfront",
						"direction":     "debit",
						"effectiveDate": "2026-06-20",
					},
				},
				"bucketEffects": []any{},
				"cashFlowImpact": object{
					"monthlyDelta": object{"status": "unknown"},
					"oneTimeDelta": object{"status": "known", "value": object{"currency": "USD", "amount": "-2500.07"}},
				},
				"horizon": object{
					"startDate":     "2026-06-15",
					"endDate":       "2026-12-31",
					"horizonMonths": 12,
				},
				"expectedNetWorthDelta": object{"status": "known", "value": object{"currency": "USD", "amount": "210.05"}},
				"goalIds":               []any{},
				"evidenceRefs":          []any{},
				"dependsOn":             []any{},
				"incompatibleWith":      []any{},
				"authorization":         object{"requirement": "explicit_human_approval"},
				"provenance": object{
					"householdStateDigest": digest,
					"asOf":                 "2026-06-15",
					"caveats":              []any{},
				},
			},
			object{
				"id":               "act-cash-overdraft",
				"kind":             "debt_prepayment",
				"sourceOp":         "compare-debt-payoff",
				"title":            "Over-allocated synthetic cash action",
				"summary":          "Attempt to deploy $9,000.00 upfront cash exceeding available $8,000.07.",
				"affectedAccounts": []any{"checking-main"},
				"affectedEntities": []any{"alex"},
				"resourceEffects": []any{
					object{
						"resourceRef":   "household-cash",
						"amount":        object{"currency": "USD", "amount": "9000.00"},
						"timing":        "upfront",
						"direction":     "debit",
						"effectiveDate": "2026-06-20",
					},
				},
				"bucketEffects": []any{},
				"cashFlowImpact": object{
					"monthlyDelta": object{"status": "unknown"},
					"oneTimeDelta": object{"status": "known", "value": object{"currency": "USD", "amount": "-9000.00"}},
				},
				"horizon": object{
					"startDate":     "2026-06-15",
					"endDate":       "2026-12-31",
					"horizonMonths": 12,
				},
				"expectedNetWorthDelta": object{"status": "known", "value": object{"currency": "USD", "amount": "500.00"}},
				"goalIds":               []any{},
				"evidenceRefs":          []any{},
				"dependsOn":             []any{},
				"incompatibleWith":      []any{},
				"authorization":         object{"requirement": "explicit_human_approval"},
				"provenance": object{
					"householdStateDigest": digest,
					"asOf":                 "2026-06-15",
					"caveats":              []any{},
				},
			},
		},
		"strategies": []any{
			object{
				"id":        "strat-feasible",
				"name":      "Feasible $2,500.07 debt paydown",
				"actionIds": []any{"act-cash-feasible"},
			},
			object{
				"id":        "strat-overdraft",
				"name":      "Over-allocated cash strategy",
				"actionIds": []any{"act-cash-overdraft"},
			},
		},
		"includeBaselineOpportunityActions": false,
		"includeDecisionDrafts":             true,
	}
	evalRes := h.run("evaluate-composite-strategies", evalReq).(object)
	evals := evalRes["evaluations"].([]any)
	if len(evals) != 2 {
		t.Fatalf("evaluate-composite-strategies evaluations len = %d, want 2", len(evals))
	}
	firstEval := evals[0].(object)
	secondEval := evals[1].(object)
	if firstEval["feasible"] != true || secondEval["feasible"] != false {
		t.Fatalf("unexpected feasibility: first=%v second=%v", firstEval["feasible"], secondEval["feasible"])
	}
	if _, hasRecommended := firstEval["recommended"]; hasRecommended {
		t.Fatalf("INV-0009-05/ADR-0009 violation: evaluation emitted forbidden recommended field: %+v", firstEval)
	}
	draft, ok := firstEval["decisionRecordDraft"].(object)
	if !ok || draft["status"] != "proposed" {
		t.Fatalf("expected opt-in proposed decisionRecordDraft, got %+v", firstEval["decisionRecordDraft"])
	}
	liveReceipt := evalRes["receipt"].(object)

	// 3. check-strategy-staleness (live receipt + reevaluateFeasibility=true)
	staleReq := object{
		"asOf":                  "2026-06-15",
		"receipt":               liveReceipt,
		"strategyId":            "strat-feasible",
		"reevaluateFeasibility": true,
		"actions":               evalReq["actions"],
		"strategy":              evalReq["strategies"].([]any)[0],
	}
	staleRes := h.run("check-strategy-staleness", staleReq).(object)
	if staleRes["status"] != "fresh" || staleRes["reevaluated"] != true {
		t.Fatalf("unexpected check-strategy-staleness result: status=%v reevaluated=%v reasons=%v",
			staleRes["status"], staleRes["reevaluated"], staleRes["reasons"])
	}

	// Mutate household trough cash and re-run check-strategy-staleness so a
	// populated changedBoundRevisions entry (status="changed", uniform string
	// "revision") is live-validated against the Draft 2020-12 result schema.
	h.run("save-entry", object{
		"entry": object{
			"id":        "small-expense",
			"name":      "Synthetic Utility Bill",
			"kind":      "expense",
			"frequency": "once",
			"startDate": "2026-06-16",
			"amount":    object{"currency": "USD", "amount": "100.00"},
		},
	})
	staleDriftedRes := h.run("check-strategy-staleness", staleReq).(object)
	if staleDriftedRes["status"] != "stale" {
		t.Fatalf("expected stale after cash mutation, got status=%v reasons=%v",
			staleDriftedRes["status"], staleDriftedRes["reasons"])
	}
	diffs, _ := staleDriftedRes["changedBoundRevisions"].([]any)
	if len(diffs) == 0 {
		t.Fatalf("expected non-empty changedBoundRevisions after cash mutation")
	}
	firstDiff, _ := diffs[0].(object)
	if rev, ok := firstDiff["revision"].(string); !ok || rev == "" {
		t.Fatalf("expected non-empty string revision on changedBoundRevisions[0], got %+v", firstDiff)
	}

	// 4. generate-candidate-strategies (live bounded generation + custom strategy + receipt)
	genReq := object{
		"asOf":                          "2026-06-15",
		"cashHorizonThroughMonth":       "2026-06",
		"allocationBandBreachSeverity":  "blocking_on_worsen",
		"filingStatus":                  "married_joint",
		"baselineTaxableOrdinaryIncome": object{"currency": "USD", "amount": "180000.00"},
		"maxCandidateActions":           8,
		"maxActionsPerStrategy":         4,
		"maxGeneratedStrategies":        12,
		"maxEvaluatedCombinations":      256,
		"customActions":                 evalReq["actions"],
		"customStrategies": []any{
			object{
				"id":        "strat-custom-overdraft",
				"name":      "Caller over-allocated cash strategy",
				"actionIds": []any{"act-cash-overdraft"},
			},
		},
		"includeDecisionDrafts": false,
	}
	genRes := h.run("generate-candidate-strategies", genReq).(object)
	if genRes["optimalityClaim"] != planning.StrategyGenerateOptimalityClaim {
		t.Fatalf("generate-candidate-strategies optimalityClaim = %v, want %s", genRes["optimalityClaim"], planning.StrategyGenerateOptimalityClaim)
	}
	genSummary := genRes["searchSpaceSummary"].(object)
	if genSummary["candidatePoolCount"] != float64(2) ||
		genSummary["totalPossibleSubsets"] != float64(3) ||
		genSummary["combinationsEvaluated"] != float64(1) ||
		genSummary["prunedInfeasibleCount"] != float64(2) ||
		genSummary["truncatedByBounds"] != false {
		t.Fatalf("unexpected generate-candidate-strategies searchSpaceSummary: %+v", genSummary)
	}
	genEvals := genRes["evaluations"].([]any)
	if len(genEvals) != 2 {
		t.Fatalf("generate-candidate-strategies evaluations len = %d, want 2", len(genEvals))
	}
	if _, hasRecommended := genEvals[0].(object)["recommended"]; hasRecommended {
		t.Fatalf("INV-0009-07 violation: generate-candidate-strategies emitted forbidden recommended field")
	}

	// 5. Negative-input RFC 6901 error.pointer fixtures across all 4 operations.
	for _, tc := range []struct {
		name        string
		op          string
		body        string
		wantPointer string
		wantMsgSub  string
	}{
		{
			name:        "extract invalid asOf",
			op:          "extract-candidate-actions",
			body:        `{"asOf":"2026-13-45"}`,
			wantPointer: "/asOf",
		},
		{
			name:        "evaluate rejects forbidden standingAuthorizationEligible",
			op:          "evaluate-composite-strategies",
			body:        `{"asOf":"2026-06-15","actions":[{"id":"a1","sourceOp":"compare-debt-payoff","title":"T","summary":"S","horizon":{"startDate":"2026-06-15","horizonMonths":12},"authorization":{"requirement":"explicit_human_approval","standingAuthorizationEligible":true},"provenance":{"householdStateDigest":"` + digest + `","asOf":"2026-06-15","caveats":[]}}],"strategies":[{"id":"s1","name":"S1","actionIds":["a1"]}]}`,
			wantPointer: "/actions/0/authorization/standingAuthorizationEligible",
		},
		{
			name:        "evaluate rejects non-positive resource effect amount",
			op:          "evaluate-composite-strategies",
			body:        `{"asOf":"2026-06-15","actions":[{"id":"a1","sourceOp":"compare-debt-payoff","title":"T","summary":"S","resourceEffects":[{"resourceRef":"household-cash","amount":{"currency":"USD","amount":"0.00"},"timing":"upfront","direction":"debit"}],"horizon":{"startDate":"2026-06-15","horizonMonths":12},"authorization":{"requirement":"explicit_human_approval"},"provenance":{"householdStateDigest":"` + digest + `","asOf":"2026-06-15","caveats":[]}}],"strategies":[{"id":"s1","name":"S1","actionIds":["a1"]}]}`,
			wantPointer: "/actions/0/resourceEffects/0/amount",
		},
		{
			name:        "staleness rejects tampered integrityDigest fail-closed",
			op:          "check-strategy-staleness",
			body:        mustTamperReceiptRequest(t, liveReceipt),
			wantPointer: "/receipt/integrityDigest",
			wantMsgSub:  planning.StrategyReasonReceiptIntegrityMismatch,
		},
		{
			name:        "generate rejects maxEvaluatedCombinations over 256",
			op:          "generate-candidate-strategies",
			body:        `{"asOf":"2026-06-15","maxEvaluatedCombinations":257}`,
			wantPointer: "/maxEvaluatedCombinations",
		},
		{
			name:        "generate rejects maxCandidateActions over 12",
			op:          "generate-candidate-strategies",
			body:        `{"asOf":"2026-06-15","maxCandidateActions":13}`,
			wantPointer: "/maxCandidateActions",
		},
		{
			name:        "generate rejects maxActionsPerStrategy over 6",
			op:          "generate-candidate-strategies",
			body:        `{"asOf":"2026-06-15","maxActionsPerStrategy":7}`,
			wantPointer: "/maxActionsPerStrategy",
		},
		{
			name:        "generate rejects maxGeneratedStrategies over 32",
			op:          "generate-candidate-strategies",
			body:        `{"asOf":"2026-06-15","maxGeneratedStrategies":33}`,
			wantPointer: "/maxGeneratedStrategies",
		},
	} {
		r, err := h.command(tc.body, "ops", tc.op)
		if err == nil || r.Error == nil || r.Error.Code != "invalid_input" {
			t.Fatalf("%s: expected invalid_input, got r=%+v err=%v", tc.name, r, err)
		}
		if r.Error.Pointer != tc.wantPointer {
			t.Errorf("%s: error.pointer = %q, want %q (msg=%q)", tc.name, r.Error.Pointer, tc.wantPointer, r.Error.Message)
		}
		if tc.wantMsgSub != "" && !strings.Contains(r.Error.Message, tc.wantMsgSub) {
			t.Errorf("%s: error.message = %q, want substring %q", tc.name, r.Error.Message, tc.wantMsgSub)
		}
	}
}

func mustTamperReceiptRequest(t *testing.T, liveReceipt contractObject) string {
	t.Helper()
	tampered := make(contractObject, len(liveReceipt))
	for k, v := range liveReceipt {
		tampered[k] = v
	}
	tampered["integrityDigest"] = "sha256:" + strings.Repeat("0", 64)
	if tampered["integrityDigest"] == liveReceipt["integrityDigest"] {
		tampered["integrityDigest"] = "sha256:" + strings.Repeat("1", 64)
	}
	raw, err := json.Marshal(contractObject{
		"asOf":                  "2026-06-15",
		"reevaluateFeasibility": false,
		"receipt":               tampered,
	})
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestStrategyOpsCatalogSchemasAndSDKSmoke(t *testing.T) {
	cfg := cli.Config{}

	// 1. Verify all 4 strategy ops appear in domain scenarios with householdAccess: read.
	var scenariosCatalog []struct {
		Name            string `json:"name"`
		Domain          string `json:"domain"`
		HouseholdAccess string `json:"householdAccess"`
	}
	if err := json.Unmarshal(mustCommand(t, cfg, "", "", "ops", "catalog", "-domain", "scenarios"), &scenariosCatalog); err != nil {
		t.Fatalf("ops catalog -domain scenarios: %v", err)
	}
	found := make(map[string]string, len(scenariosCatalog))
	for _, op := range scenariosCatalog {
		if op.Domain != "scenarios" {
			t.Fatalf("unexpected domain %q in scenarios catalog", op.Domain)
		}
		found[op.Name] = op.HouseholdAccess
	}
	strategyOps := []string{
		"check-strategy-staleness",
		"evaluate-composite-strategies",
		"extract-candidate-actions",
		"generate-candidate-strategies",
	}
	for _, opName := range strategyOps {
		access, ok := found[opName]
		if !ok {
			t.Fatalf("scenarios catalog missing %q", opName)
		}
		if access != "read" {
			t.Errorf("scenarios catalog %q householdAccess = %q, want read", opName, access)
		}
	}

	// 2. Verify Draft 2020-12 compact schemas stay well under MAX_COMPACT_TOTAL_BYTES (25,000)
	//    and full schemas strictly omit standingAuthorizationEligible and recommended.
	for _, opName := range strategyOps {
		var compactSpec struct {
			RequestSchema json.RawMessage `json:"requestSchema"`
			ResultSchema  json.RawMessage `json:"resultSchema"`
		}
		if err := json.Unmarshal(mustCommand(t, cfg, "", "", "ops", "schema", "-compact", opName), &compactSpec); err != nil {
			t.Fatalf("compact schema %s: %v", opName, err)
		}
		var reqComp, resComp bytes.Buffer
		if err := json.Compact(&reqComp, compactSpec.RequestSchema); err != nil {
			t.Fatal(err)
		}
		if err := json.Compact(&resComp, compactSpec.ResultSchema); err != nil {
			t.Fatal(err)
		}
		compactTotal := reqComp.Len() + resComp.Len()
		if compactTotal > 25000 {
			t.Errorf("%s compact schema total = %d bytes (req=%d, res=%d), exceeds 25000 ceiling",
				opName, compactTotal, reqComp.Len(), resComp.Len())
		}

		fullRaw := mustCommand(t, cfg, "", "", "ops", "schema", opName)
		if strings.Contains(string(fullRaw), "standingAuthorizationEligible") {
			t.Errorf("%s schema unexpectedly mentions standingAuthorizationEligible", opName)
		}
		if strings.Contains(string(fullRaw), `"recommended"`) {
			t.Errorf("%s schema unexpectedly mentions recommended", opName)
		}

		var fullSpec struct {
			RequestSchema jsonschema.Schema `json:"requestSchema"`
			ResultSchema  jsonschema.Schema `json:"resultSchema"`
		}
		if err := json.Unmarshal(fullRaw, &fullSpec); err != nil {
			t.Fatalf("full schema %s: %v", opName, err)
		}
		reqResolved, err := fullSpec.RequestSchema.Resolve(nil)
		if err != nil {
			t.Fatalf("resolve requestSchema %s: %v", opName, err)
		}
		if _, err := fullSpec.ResultSchema.Resolve(nil); err != nil {
			t.Fatalf("resolve resultSchema %s: %v", opName, err)
		}

		// Published sample must validate against requestSchema.
		sampleRaw := mustCommand(t, cfg, "", "", "ops", "sample", opName)
		var sampleObj any
		if err := json.Unmarshal(sampleRaw, &sampleObj); err != nil {
			t.Fatalf("unmarshal sample %s: %v", opName, err)
		}
		if err := reqResolved.Validate(sampleObj); err != nil {
			t.Errorf("requestSchema(%s) rejected published sample: %v", opName, err)
		}
	}

	// 3. SDK codegen smoke check across TypeScript, Python, and Go for scenarios domain.
	for _, tc := range []struct {
		name   string
		args   []string
		tokens []string
	}{
		{
			name: "typescript",
			args: []string{"ops", "typescript", "-domain", "scenarios"},
			tokens: []string{
				"ExtractCandidateActionsRequest",
				"ExtractCandidateActionsResult",
				"EvaluateCompositeStrategiesRequest",
				"EvaluateCompositeStrategiesResult",
				"CheckStrategyStalenessRequest",
				"CheckStrategyStalenessResult",
				"GenerateCandidateStrategiesRequest",
				"GenerateCandidateStrategiesResult",
			},
		},
		{
			name: "python",
			args: []string{"ops", "python", "-domain", "scenarios"},
			tokens: []string{
				"ExtractCandidateActionsRequest",
				"ExtractCandidateActionsResult",
				"EvaluateCompositeStrategiesRequest",
				"EvaluateCompositeStrategiesResult",
				"CheckStrategyStalenessRequest",
				"CheckStrategyStalenessResult",
				"GenerateCandidateStrategiesRequest",
				"GenerateCandidateStrategiesResult",
			},
		},
		{
			name: "go",
			args: []string{"ops", "go", "-domain", "scenarios"},
			tokens: []string{
				"func (c *Client) ExtractCandidateActions(",
				"func (c *Client) EvaluateCompositeStrategies(",
				"func (c *Client) CheckStrategyStaleness(",
				"func (c *Client) GenerateCandidateStrategies(",
			},
		},
	} {
		var out bytes.Buffer
		if err := cfg.Run(t.Context(), tc.args, strings.NewReader(""), &out); err != nil {
			t.Fatalf("ops %s failed: %v", tc.name, err)
		}
		src := out.String()
		for _, tok := range tc.tokens {
			if !strings.Contains(src, tok) {
				t.Errorf("ops %s output missing %q", tc.name, tok)
			}
		}
	}
}

func runStrategyMCPSession(t *testing.T, args []string, frames ...string) []mcp.Response {
	t.Helper()
	var out bytes.Buffer
	in := strings.NewReader(strings.Join(frames, "\n") + "\n")
	if err := cli.Run(context.Background(), args, in, &out); err != nil {
		t.Fatalf("cli.Run(%v) failed: %v\nstdout=%s", args, err, out.String())
	}
	var resps []mcp.Response
	for _, line := range strings.Split(strings.TrimRight(out.String(), "\n"), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var r mcp.Response
		if err := json.Unmarshal([]byte(line), &r); err != nil {
			t.Fatalf("non-JSON-RPC line %q: %v", line, err)
		}
		resps = append(resps, r)
	}
	return resps
}

func decodeStrategyMCPToolResult(t *testing.T, resp mcp.Response) (mcp.CallToolResult, map[string]any) {
	t.Helper()
	if resp.Error != nil {
		t.Fatalf("unexpected JSON-RPC error: %+v", resp.Error)
	}
	raw, err := json.Marshal(resp.Result)
	if err != nil {
		t.Fatal(err)
	}
	var callRes mcp.CallToolResult
	if err := json.Unmarshal(raw, &callRes); err != nil {
		t.Fatal(err)
	}
	if callRes.IsError {
		t.Fatalf("expected MCP tool success, got isError=true content=%+v", callRes.Content)
	}
	structRaw, err := json.Marshal(callRes.StructuredContent)
	if err != nil {
		t.Fatal(err)
	}
	var structured map[string]any
	if err := json.Unmarshal(structRaw, &structured); err != nil {
		t.Fatalf("decode structuredContent: %v (%s)", err, string(structRaw))
	}
	return callRes, structured
}

func TestMCPReadOnlyStrategyOps(t *testing.T) {
	requireSQLite(t)
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "mcp-strategy-ro.sqlite")
	h, err := planning.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	if _, err := h.SetOpeningCash(ctx, "2026-06-01", planning.USDFromCents(1250007), ""); err != nil {
		t.Fatalf("set opening cash: %v", err)
	}
	if _, err := h.SaveEntry(ctx, planning.Entry{
		ID:        "rent",
		Name:      "Synthetic Rent",
		Kind:      planning.Expense,
		Frequency: planning.Monthly,
		StartDate: "2026-06-01",
		Amount:    planning.USDFromCents(250000),
	}, ""); err != nil {
		t.Fatalf("save entry: %v", err)
	}
	stateBefore, err := h.StateSummary(ctx)
	if err != nil {
		t.Fatalf("state summary before: %v", err)
	}
	if err := h.Close(); err != nil {
		t.Fatalf("close db: %v", err)
	}
	bytesBefore, err := os.ReadFile(dbPath)
	if err != nil {
		t.Fatalf("read db bytes before: %v", err)
	}

	evalInputJSON, err := json.Marshal(map[string]any{
		"asOf":                          "2026-06-15",
		"cashHorizonThroughMonth":       "2026-06",
		"filingStatus":                  "married_joint",
		"baselineTaxableOrdinaryIncome": map[string]any{"currency": "USD", "amount": "180000.00"},
		"actions": []any{
			map[string]any{
				"id":               "act-mcp-paydown",
				"kind":             "debt_prepayment",
				"sourceOp":         "compare-debt-payoff",
				"title":            "Synthetic MCP paydown",
				"summary":          "Deploy $3,000.07 upfront cash.",
				"affectedAccounts": []any{"checking"},
				"affectedEntities": []any{"alex"},
				"resourceEffects": []any{
					map[string]any{
						"resourceRef":   "household-cash",
						"amount":        map[string]any{"currency": "USD", "amount": "3000.07"},
						"timing":        "upfront",
						"direction":     "debit",
						"effectiveDate": "2026-06-20",
					},
				},
				"bucketEffects": []any{},
				"cashFlowImpact": map[string]any{
					"monthlyDelta": map[string]any{"status": "unknown"},
					"oneTimeDelta": map[string]any{"status": "known", "value": map[string]any{"currency": "USD", "amount": "-3000.07"}},
				},
				"horizon": map[string]any{
					"startDate":     "2026-06-15",
					"endDate":       "2026-12-31",
					"horizonMonths": 12,
				},
				"expectedNetWorthDelta": map[string]any{"status": "known", "value": map[string]any{"currency": "USD", "amount": "240.00"}},
				"goalIds":               []any{},
				"evidenceRefs":          []any{},
				"dependsOn":             []any{},
				"incompatibleWith":      []any{},
				"authorization":         map[string]any{"requirement": "explicit_human_approval"},
				"provenance": map[string]any{
					"householdStateDigest": stateBefore.Digest,
					"asOf":                 "2026-06-15",
					"caveats":              []any{},
				},
			},
		},
		"strategies": []any{
			map[string]any{
				"id":        "strat-mcp",
				"name":      "MCP read-only strategy",
				"actionIds": []any{"act-mcp-paydown"},
			},
		},
		"includeBaselineOpportunityActions": false,
		"includeDecisionDrafts":             true,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Phase 1: default read-only planfi mcp (no --allow-writes) checks tools/list (exact 7 tools),
	// catalog discovery, extract-candidate-actions, and evaluate-composite-strategies.
	evalCallFrame, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      5,
		"method":  "tools/call",
		"params": map[string]any{
			"name": "planfi_run_op",
			"arguments": map[string]any{
				"operation": "evaluate-composite-strategies",
				"request":   json.RawMessage(evalInputJSON),
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	resps := runStrategyMCPSession(t, []string{"--db", dbPath, "mcp"},
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"planfi_ops_catalog","arguments":{"domain":"scenarios"}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"planfi_run_op","arguments":{"operation":"extract-candidate-actions","request":{"asOf":"2026-06-15"}}}}`,
		string(evalCallFrame),
	)
	if len(resps) != 5 {
		t.Fatalf("got %d MCP responses, want 5", len(resps))
	}

	// Verify exact 7 curated MCP tool names (zero new curated MCP tools added).
	listRaw, _ := json.Marshal(resps[1].Result)
	var listRes mcp.ListToolsResult
	if err := json.Unmarshal(listRaw, &listRes); err != nil {
		t.Fatalf("decode tools/list: %v", err)
	}
	wantTools := []string{
		"planfi_household_review",
		"planfi_opportunity_brief",
		"planfi_ops_catalog",
		"planfi_ops_schema",
		"planfi_ops_sample",
		"planfi_run_op",
		"planfi_guide",
	}
	gotTools := make([]string, len(listRes.Tools))
	for i, tool := range listRes.Tools {
		gotTools[i] = tool.Name
	}
	if !slices.Equal(gotTools, wantTools) {
		t.Fatalf("curated MCP tools = %v, want exact %v", gotTools, wantTools)
	}

	// Verify catalog includes all 4 strategy ops in default read-only mode.
	_, catStruct := decodeStrategyMCPToolResult(t, resps[2])
	catOps, _ := catStruct["operations"].([]any)
	catByName := make(map[string]string, len(catOps))
	for _, rawOp := range catOps {
		m := rawOp.(map[string]any)
		catByName[m["name"].(string)] = m["householdAccess"].(string)
	}
	for _, opName := range []string{"extract-candidate-actions", "evaluate-composite-strategies", "check-strategy-staleness", "generate-candidate-strategies"} {
		if catByName[opName] != "read" {
			t.Fatalf("MCP read-only catalog missing %q with householdAccess=read (got %q)", opName, catByName[opName])
		}
	}

	// Verify extract-candidate-actions succeeded under mode=ro.
	_, extStruct := decodeStrategyMCPToolResult(t, resps[3])
	extResult := extStruct["result"].(map[string]any)
	if extResult["householdStateDigest"] != stateBefore.Digest {
		t.Fatalf("MCP extract digest = %v, want %s", extResult["householdStateDigest"], stateBefore.Digest)
	}

	// Verify evaluate-composite-strategies succeeded under mode=ro and emitted live receipt.
	_, evalStruct := decodeStrategyMCPToolResult(t, resps[4])
	evalResult := evalStruct["result"].(map[string]any)
	liveReceipt := evalResult["receipt"].(map[string]any)

	// Phase 2: run check-strategy-staleness under default read-only planfi mcp with live receipt.
	var evalInputObj map[string]any
	if err := json.Unmarshal(evalInputJSON, &evalInputObj); err != nil {
		t.Fatal(err)
	}
	staleFrame, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      2,
		"method":  "tools/call",
		"params": map[string]any{
			"name": "planfi_run_op",
			"arguments": map[string]any{
				"operation": "check-strategy-staleness",
				"request": map[string]any{
					"asOf":                  "2026-06-15",
					"receipt":               liveReceipt,
					"strategyId":            "strat-mcp",
					"reevaluateFeasibility": true,
					"actions":               evalInputObj["actions"],
					"strategy":              evalInputObj["strategies"].([]any)[0],
				},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	genFrame, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      3,
		"method":  "tools/call",
		"params": map[string]any{
			"name": "planfi_run_op",
			"arguments": map[string]any{
				"operation": "generate-candidate-strategies",
				"request": map[string]any{
					"asOf":                          "2026-06-15",
					"cashHorizonThroughMonth":       "2026-06",
					"filingStatus":                  "married_joint",
					"baselineTaxableOrdinaryIncome": map[string]any{"currency": "USD", "amount": "180000.00"},
					"customActions":                 evalInputObj["actions"],
					"customStrategies":              evalInputObj["strategies"],
				},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	resps2 := runStrategyMCPSession(t, []string{"--db", dbPath, "mcp"},
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		string(staleFrame),
		string(genFrame),
	)
	if len(resps2) != 3 {
		t.Fatalf("got %d MCP responses in phase 2, want 3", len(resps2))
	}
	_, staleStruct := decodeStrategyMCPToolResult(t, resps2[1])
	staleResult := staleStruct["result"].(map[string]any)
	if staleResult["status"] != "fresh" || staleResult["reevaluated"] != true {
		t.Fatalf("MCP check-strategy-staleness = %+v, want status=fresh reevaluated=true", staleResult)
	}
	_, genStruct := decodeStrategyMCPToolResult(t, resps2[2])
	genResult := genStruct["result"].(map[string]any)
	if genResult["optimalityClaim"] != planning.StrategyGenerateOptimalityClaim {
		t.Fatalf("MCP generate-candidate-strategies optimalityClaim = %v, want %s", genResult["optimalityClaim"], planning.StrategyGenerateOptimalityClaim)
	}

	// Verify zero storage mutations: SQLite file bytes and HouseholdState.Digest are untouched.
	bytesAfter, err := os.ReadFile(dbPath)
	if err != nil {
		t.Fatalf("read db bytes after: %v", err)
	}
	if !bytes.Equal(bytesBefore, bytesAfter) {
		t.Fatalf("MCP read-only strategy session modified SQLite file (%d -> %d bytes)", len(bytesBefore), len(bytesAfter))
	}
	hAfter, err := planning.OpenReadOnly(ctx, dbPath)
	if err != nil {
		t.Fatalf("open read-only after: %v", err)
	}
	defer hAfter.Close()
	stateAfter, err := hAfter.StateSummary(ctx)
	if err != nil {
		t.Fatalf("state summary after: %v", err)
	}
	if stateAfter.Digest != stateBefore.Digest {
		t.Fatalf("HouseholdState.Digest drifted: before=%s after=%s", stateBefore.Digest, stateAfter.Digest)
	}
}

type cliStrategyWriterSpy struct {
	inner     household.Store
	allowSeed bool
	writes    int
}

func (s *cliStrategyWriterSpy) View(ctx context.Context, fn func(household.Reader) error) error {
	return s.inner.View(ctx, fn)
}

func (s *cliStrategyWriterSpy) Update(ctx context.Context, fn func(household.Writer) error) error {
	if !s.allowSeed {
		s.writes++
		return errors.New("unexpected write during read-only strategy operation")
	}
	return s.inner.Update(ctx, fn)
}

func (s *cliStrategyWriterSpy) Close() error { return s.inner.Close() }

func TestStrategyWriterSpyZeroWrites(t *testing.T) {
	ctx := context.Background()

	// 1. Writer-spy store verification across all 3 planning.Household entry points.
	spy := &cliStrategyWriterSpy{inner: memory.New(), allowSeed: true}
	h, err := planning.WithStore(spy)
	if err != nil {
		t.Fatalf("planning.WithStore: %v", err)
	}
	defer h.Close()

	if _, err := h.SetOpeningCash(ctx, "2026-06-01", planning.USDFromCents(1500007), ""); err != nil {
		t.Fatalf("SetOpeningCash: %v", err)
	}
	if _, err := h.SaveEntry(ctx, planning.Entry{
		ID:        "rent",
		Name:      "Synthetic Rent",
		Kind:      planning.Expense,
		Frequency: planning.Monthly,
		StartDate: "2026-06-01",
		Amount:    planning.USDFromCents(200000),
	}, ""); err != nil {
		t.Fatalf("SaveEntry: %v", err)
	}
	stateBefore, err := h.StateSummary(ctx)
	if err != nil {
		t.Fatalf("StateSummary before: %v", err)
	}

	// Lock the writer-spy: any subsequent Update() call increments spy.writes and fails.
	spy.allowSeed = false

	extRes, err := h.ExtractCandidateActions(ctx, planning.ExtractCandidateActionsRequest{
		AsOf:                    "2026-06-15",
		CashHorizonThroughMonth: "2026-06",
	})
	if err != nil {
		t.Fatalf("ExtractCandidateActions failed under writer-spy: %v", err)
	}
	if extRes.HouseholdStateDigest != stateBefore.Digest {
		t.Fatalf("extract digest = %s, want %s", extRes.HouseholdStateDigest, stateBefore.Digest)
	}

	action := planning.CandidateFinancialAction{
		ID:               "act-spy",
		Kind:             "debt_prepayment",
		SourceOp:         "compare-debt-payoff",
		Title:            "Writer-spy synthetic action",
		Summary:          "Deploy $1,000.07 upfront cash.",
		AffectedAccounts: []string{"checking"},
		AffectedEntities: []string{"alex"},
		ResourceEffects: []planning.ActionResourceEffect{
			{
				ResourceRef:   planning.StrategyResourceHouseholdCash,
				Amount:        planning.USDFromCents(100007),
				Timing:        planning.StrategyTimingUpfront,
				Direction:     planning.StrategyDirectionDebit,
				EffectiveDate: "2026-06-20",
			},
		},
		BucketEffects:         []planning.ActionBucketEffect{},
		Horizon:               planning.ActionHorizon{StartDate: "2026-06-15", EndDate: "2026-12-31", HorizonMonths: 12},
		ExpectedNetWorthDelta: planning.KnownBalance(planning.USDFromCents(8500)),
		GoalIDs:               []string{},
		EvidenceRefs:          []string{},
		DependsOn:             []string{},
		IncompatibleWith:      []string{},
		Authorization:         planning.ActionAuthorizationSpec{Requirement: planning.StrategyAuthExplicitHumanApproval},
		Provenance: planning.ActionEngineProvenance{
			HouseholdStateDigest: stateBefore.Digest,
			AsOf:                 "2026-06-15",
			Caveats:              []string{},
		},
	}
	strategy := planning.CompositeStrategy{
		ID:        "strat-spy",
		Name:      "Writer-spy strategy",
		ActionIDs: []string{"act-spy"},
	}
	evalRes, err := h.EvaluateCompositeStrategies(ctx, planning.EvaluateCompositeStrategiesRequest{
		AsOf:                  "2026-06-15",
		Actions:               []planning.CandidateFinancialAction{action},
		Strategies:            []planning.CompositeStrategy{strategy},
		IncludeDecisionDrafts: true,
	})
	if err != nil {
		t.Fatalf("EvaluateCompositeStrategies failed under writer-spy: %v", err)
	}
	if len(evalRes.Evaluations) != 1 || !evalRes.Evaluations[0].Feasible || evalRes.Evaluations[0].DecisionRecordDraft == nil {
		t.Fatalf("unexpected writer-spy evaluation: %+v", evalRes.Evaluations)
	}

	reevalTrue := true
	staleRes, err := h.CheckStrategyStaleness(ctx, planning.CheckStrategyStalenessRequest{
		AsOf:                  "2026-06-15",
		Receipt:               evalRes.Receipt,
		StrategyID:            strategy.ID,
		ReevaluateFeasibility: &reevalTrue,
		Actions:               []planning.CandidateFinancialAction{action},
		Strategy:              &strategy,
	})
	if err != nil {
		t.Fatalf("CheckStrategyStaleness failed under writer-spy: %v", err)
	}
	if staleRes.Status != planning.StrategyStalenessFresh || !staleRes.Reevaluated {
		t.Fatalf("unexpected staleness under writer-spy: status=%s reevaluated=%v", staleRes.Status, staleRes.Reevaluated)
	}

	genRes, err := h.GenerateCandidateStrategies(ctx, planning.GenerateCandidateStrategiesRequest{
		AsOf:                  "2026-06-15",
		CustomActions:         []planning.CandidateFinancialAction{action},
		CustomStrategies:      []planning.CompositeStrategy{strategy},
		IncludeDecisionDrafts: true,
	})
	if err != nil {
		t.Fatalf("GenerateCandidateStrategies failed under writer-spy: %v", err)
	}
	if genRes.OptimalityClaim != planning.StrategyGenerateOptimalityClaim || len(genRes.Evaluations) != 2 {
		t.Fatalf("unexpected GenerateCandidateStrategies under writer-spy: claim=%s evals=%d", genRes.OptimalityClaim, len(genRes.Evaluations))
	}

	if spy.writes != 0 {
		t.Fatalf("INV-0009-06 violation: writer-spy recorded %d writes, want 0", spy.writes)
	}
	stateAfter, err := h.StateSummary(ctx)
	if err != nil {
		t.Fatalf("StateSummary after: %v", err)
	}
	if stateAfter.Digest != stateBefore.Digest {
		t.Fatalf("HouseholdState.Digest changed: before=%s after=%s", stateBefore.Digest, stateAfter.Digest)
	}

	// 2. CLI SQLite mode=ro zero-write verification across all 3 ops.
	requireSQLite(t)
	db := filepath.Join(t.TempDir(), "cli-strategy-ro.sqlite")
	cfg := cli.Config{}
	mustCommand(t, cfg, db, `{"date":"2026-06-01","amount":{"currency":"USD","amount":"15000.07"}}`, "ops", "set-opening-cash")
	rawBefore, err := os.ReadFile(db)
	if err != nil {
		t.Fatal(err)
	}
	stateRawBefore := mustCommand(t, cfg, db, `{}`, "ops", "household-state")
	var cliState struct {
		Digest string `json:"digest"`
	}
	if err := json.Unmarshal(stateRawBefore, &cliState); err != nil {
		t.Fatal(err)
	}

	mustCommand(t, cfg, db, `{"asOf":"2026-06-15"}`, "ops", "extract-candidate-actions")
	action.Provenance.HouseholdStateDigest = cliState.Digest
	evalBody, err := json.Marshal(planning.EvaluateCompositeStrategiesRequest{
		AsOf:                  "2026-06-15",
		Actions:               []planning.CandidateFinancialAction{action},
		Strategies:            []planning.CompositeStrategy{strategy},
		IncludeDecisionDrafts: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	evalOut := mustCommand(t, cfg, db, string(evalBody), "ops", "evaluate-composite-strategies")
	var cliEvalRes planning.EvaluateCompositeStrategiesResult
	if err := json.Unmarshal(evalOut, &cliEvalRes); err != nil {
		t.Fatal(err)
	}
	staleBody, err := json.Marshal(planning.CheckStrategyStalenessRequest{
		AsOf:                  "2026-06-15",
		Receipt:               cliEvalRes.Receipt,
		StrategyID:            strategy.ID,
		ReevaluateFeasibility: &reevalTrue,
		Actions:               []planning.CandidateFinancialAction{action},
		Strategy:              &strategy,
	})
	if err != nil {
		t.Fatal(err)
	}
	mustCommand(t, cfg, db, string(staleBody), "ops", "check-strategy-staleness")
	genBody, err := json.Marshal(planning.GenerateCandidateStrategiesRequest{
		AsOf:                  "2026-06-15",
		CustomActions:         []planning.CandidateFinancialAction{action},
		CustomStrategies:      []planning.CompositeStrategy{strategy},
		IncludeDecisionDrafts: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	mustCommand(t, cfg, db, string(genBody), "ops", "generate-candidate-strategies")

	rawAfter, err := os.ReadFile(db)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(rawBefore, rawAfter) {
		t.Fatalf("CLI read-only strategy ops modified SQLite bytes (%d -> %d)", len(rawBefore), len(rawAfter))
	}
	stateRawAfter := mustCommand(t, cfg, db, `{}`, "ops", "household-state")
	if string(stateRawAfter) != string(stateRawBefore) {
		t.Fatalf("CLI household-state changed after strategy ops")
	}
}
