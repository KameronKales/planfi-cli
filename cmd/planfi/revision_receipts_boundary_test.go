package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/planning"
)

func TestForecastReceiptV6V7RevisionBoundary(t *testing.T) {
	ctx := t.Context()
	c := isolatedCLI(t)
	db := filepath.Join(t.TempDir(), "receipt-v6-v7-boundary.sqlite")
	t.Setenv("PLANFI_DB", db)

	rawField := func(raw json.RawMessage, key string) string {
		t.Helper()
		var obj map[string]json.RawMessage
		if err := json.Unmarshal(raw, &obj); err != nil {
			t.Fatalf("unmarshal %s: %v", raw, err)
		}
		return string(obj[key])
	}

	expectReplayErr := func(label string, body []byte, wantCode string, wantSubstr string) {
		t.Helper()
		out, err := c.call(string(body), "--json", "ops", "replay-forecast")
		if err == nil {
			t.Fatalf("%s: expected error %s, succeeded with %s", label, wantCode, out)
		}
		var env envelope
		if uErr := json.Unmarshal([]byte(out), &env); uErr != nil || env.OK || env.Error == nil {
			t.Fatalf("%s: malformed error envelope %s (err=%v)", label, out, uErr)
		}
		if env.Error.Code != wantCode {
			t.Fatalf("%s: code = %q, want %q (body=%s)", label, env.Error.Code, wantCode, out)
		}
		if wantSubstr != "" && !strings.Contains(env.Error.Message, wantSubstr) {
			t.Fatalf("%s: message = %q, want substring %q", label, env.Error.Message, wantSubstr)
		}
	}

	// 1. Sample plan v6 receipt replay: $30,000.00 -> $36,187.26 with string scenarioRevision "1".
	samplePlanBytes, err := os.ReadFile(filepath.Join("..", "..", "examples", "plan.json"))
	if err != nil {
		t.Fatal(err)
	}
	createBaseBody, err := json.Marshal(map[string]any{
		"scenario": "base",
		"plan":     json.RawMessage(samplePlanBytes),
	})
	if err != nil {
		t.Fatal(err)
	}
	createdBase := operationResult(t, c, string(createBaseBody), "ops", "create-scenario")
	if got := rawField(createdBase, "revision"); got != `"1"` {
		t.Fatalf("create-scenario revision = %s, want \"1\"", got)
	}

	v6Raw := operationResult(t, c, `{"scenario":"base","months":12}`, "ops", "saved-forecast-receipt")
	if got := rawField(v6Raw, "receiptVersion"); got != `6` {
		t.Fatalf("v6 receiptVersion raw = %s, want 6", got)
	}
	if got := rawField(v6Raw, "scenarioRevision"); got != `"1"` {
		t.Fatalf("v6 scenarioRevision raw = %s, want \"1\"", got)
	}
	var v6Receipt planning.ForecastReceipt
	if err := json.Unmarshal(v6Raw, &v6Receipt); err != nil {
		t.Fatal(err)
	}
	if v6Receipt.ReceiptVersion != 6 || v6Receipt.ScenarioRevision != "1" {
		t.Fatalf("v6 decoded version=%d rev=%q, want 6 and \"1\"", v6Receipt.ReceiptVersion, v6Receipt.ScenarioRevision)
	}
	if len(v6Receipt.Rows) != 13 || v6Receipt.Rows[0].NetWorth.String() != "30000.00" || v6Receipt.Rows[12].NetWorth.String() != "36187.26" {
		t.Fatalf("v6 sample balances: len=%d open=%s close=%s, want 13 / 30000.00 / 36187.26",
			len(v6Receipt.Rows), v6Receipt.Rows[0].NetWorth, v6Receipt.Rows[len(v6Receipt.Rows)-1].NetWorth)
	}

	// Verify Go API parity on the same stored household.
	h, err := planning.Open(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	goV6, err := h.ForecastWithReceipt(ctx, "base", 12)
	if closeErr := h.Close(); closeErr != nil {
		t.Fatal(closeErr)
	}
	if err != nil {
		t.Fatal(err)
	}
	if goV6.ReceiptVersion != 6 || goV6.ScenarioRevision != "1" || !slices.EqualFunc(goV6.Rows, v6Receipt.Rows, planning.MonthBalance.Equal) {
		t.Fatalf("Go API v6 receipt mismatch: version=%d rev=%q", goV6.ReceiptVersion, goV6.ScenarioRevision)
	}

	// Replay v6 offline (with unusable PLANFI_DB) via both CLI and Go API.
	replayedV6Raw := func() json.RawMessage {
		t.Setenv("PLANFI_DB", "unknown-store://offline")
		return operationResult(t, c, string(v6Raw), "ops", "replay-forecast")
	}()
	t.Setenv("PLANFI_DB", db)
	var replayedV6 []planning.MonthBalance
	if err := json.Unmarshal(replayedV6Raw, &replayedV6); err != nil {
		t.Fatal(err)
	}
	if len(replayedV6) != 13 || replayedV6[0].NetWorth.String() != "30000.00" || replayedV6[12].NetWorth.String() != "36187.26" ||
		!slices.EqualFunc(replayedV6, v6Receipt.Rows, planning.MonthBalance.Equal) {
		t.Fatalf("CLI v6 replay mismatch: open=%s close=%s", replayedV6[0].NetWorth, replayedV6[12].NetWorth)
	}
	goReplayV6, err := planning.ReplayForecast(ctx, v6Receipt)
	if err != nil || !slices.EqualFunc(goReplayV6, v6Receipt.Rows, planning.MonthBalance.Equal) {
		t.Fatalf("Go v6 replay failed: err=%v", err)
	}

	// 2. Linked non-round Budget cash ($1,100.07) -> v6 receipt and v7 inventory receipt replay.
	operationResult(t, c, `{"date":"2026-01-01","amount":{"currency":"USD","amount":"1100.07"}}`, "ops", "set-opening-cash")
	linkedRaw := operationResult(t, c, `{"scenario":"base","action":"link","month":"2026-01","revision":"1"}`, "ops", "use-budget-cash")
	if got := rawField(linkedRaw, "revision"); got != `"2"` {
		t.Fatalf("use-budget-cash revision = %s, want \"2\"", got)
	}

	v6LinkedRaw := operationResult(t, c, `{"scenario":"base","months":12}`, "ops", "saved-forecast-receipt")
	if got := rawField(v6LinkedRaw, "receiptVersion"); got != `6` {
		t.Fatalf("v6 linked receiptVersion = %s, want 6", got)
	}
	if got := rawField(v6LinkedRaw, "scenarioRevision"); got != `"2"` {
		t.Fatalf("v6 linked scenarioRevision = %s, want \"2\"", got)
	}
	var v6Linked planning.ForecastReceipt
	if err := json.Unmarshal(v6LinkedRaw, &v6Linked); err != nil {
		t.Fatal(err)
	}
	if v6Linked.Rows[0].Cash.String() != "1100.07" {
		t.Fatalf("v6 linked cash = %s, want 1100.07", v6Linked.Rows[0].Cash)
	}
	if rows, err := planning.ReplayForecast(ctx, v6Linked); err != nil || rows[0].Cash.String() != "1100.07" {
		t.Fatalf("Go v6 linked replay: err=%v cash=%v", err, rows)
	}

	// Save a brokerage account dated 2026-01-31 (matching linked 2026-01 Budget cash asOf) and capture v7 inventory receipt.
	operationResult(t, c, `{"account":{"id":"broker-v7","name":"Broker V7","institution":"Example","owners":["Robin"],"kind":"brokerage","asOf":"2026-01-31","balance":{"status":"known","value":{"currency":"USD","amount":"2500.00"}}},"revision":""}`, "ops", "save-investment-account")

	v7Raw := operationResult(t, c, `{"scenario":"base","accountIds":["broker-v7"],"expectedRevisions":{"broker-v7":"1"},"months":12}`, "ops", "saved-forecast-receipt")
	if got := rawField(v7Raw, "receiptVersion"); got != `7` {
		t.Fatalf("v7 receiptVersion raw = %s, want 7", got)
	}
	if got := rawField(v7Raw, "scenarioRevision"); got != `"2"` {
		t.Fatalf("v7 scenarioRevision raw = %s, want \"2\"", got)
	}
	var v7Receipt planning.ForecastReceipt
	if err := json.Unmarshal(v7Raw, &v7Receipt); err != nil {
		t.Fatal(err)
	}
	if v7Receipt.ReceiptVersion != 7 || v7Receipt.ScenarioRevision != "2" ||
		len(v7Receipt.AccountSources) != 1 || v7Receipt.AccountSources[0].Revision != "1" ||
		v7Receipt.Rows[0].Cash.String() != "1100.07" || v7Receipt.Rows[0].NetWorth.String() != "3600.07" {
		t.Fatalf("v7 receipt mismatch: version=%d rev=%q sources=%+v openCash=%s openNW=%s",
			v7Receipt.ReceiptVersion, v7Receipt.ScenarioRevision, v7Receipt.AccountSources,
			v7Receipt.Rows[0].Cash, v7Receipt.Rows[0].NetWorth)
	}

	// Verify Go API v7 capture parity.
	h, err = planning.Open(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	goV7, err := h.ForecastWithAccountsReceipt(ctx, planning.InventoryForecastRequest{
		Scenario:          "base",
		AccountIDs:        []string{"broker-v7"},
		ExpectedRevisions: map[string]planning.Revision{"broker-v7": "1"},
		Months:            12,
	})
	if closeErr := h.Close(); closeErr != nil {
		t.Fatal(closeErr)
	}
	if err != nil {
		t.Fatal(err)
	}
	if goV7.ReceiptVersion != 7 || goV7.ScenarioRevision != "2" ||
		!slices.EqualFunc(goV7.Rows, v7Receipt.Rows, planning.MonthBalance.Equal) {
		t.Fatalf("Go API v7 receipt mismatch: version=%d rev=%q", goV7.ReceiptVersion, goV7.ScenarioRevision)
	}

	// Mutate household after capture, then verify offline v7 CLI & Go replay still reproduce $1,100.07 cash / $3,600.07 net worth.
	records := operationResult(t, c, `{}`, "ops", "list-budget-records")
	var budgetRecs planning.BudgetRecords
	if err := json.Unmarshal(records, &budgetRecs); err != nil {
		t.Fatal(err)
	}
	openingRec, ok := budgetRecs.OpeningCash.Value()
	if !ok {
		t.Fatal("expected known opening cash record")
	}
	editCash, err := json.Marshal(map[string]any{
		"date":     "2026-01-01",
		"amount":   map[string]string{"currency": "USD", "amount": "1200.07"},
		"revision": openingRec.Revision,
	})
	if err != nil {
		t.Fatal(err)
	}
	operationResult(t, c, string(editCash), "ops", "set-opening-cash")

	t.Setenv("PLANFI_DB", "unknown-store://offline")
	replayedV7Raw := operationResult(t, c, string(v7Raw), "ops", "replay-forecast")
	var replayedV7 []planning.MonthBalance
	if err := json.Unmarshal(replayedV7Raw, &replayedV7); err != nil {
		t.Fatal(err)
	}
	if len(replayedV7) != 13 || replayedV7[0].Cash.String() != "1100.07" || replayedV7[0].NetWorth.String() != "3600.07" ||
		!slices.EqualFunc(replayedV7, v7Receipt.Rows, planning.MonthBalance.Equal) {
		t.Fatalf("CLI v7 replay mismatch: cash=%s nw=%s", replayedV7[0].Cash, replayedV7[0].NetWorth)
	}
	if goReplayV7, err := planning.ReplayForecast(ctx, v7Receipt); err != nil || !slices.EqualFunc(goReplayV7, v7Receipt.Rows, planning.MonthBalance.Equal) {
		t.Fatalf("Go v7 replay failed: err=%v", err)
	}

	// 3. Tampered scenarioRevision digest rejection on both v6 and v7 (Go API & CLI).
	for _, tc := range []struct {
		name    string
		raw     json.RawMessage
		receipt planning.ForecastReceipt
	}{
		{"v6", v6LinkedRaw, v6Linked},
		{"v7", v7Raw, v7Receipt},
	} {
		tamperedGo := tc.receipt
		tamperedGo.ScenarioRevision = "3"
		if _, err := planning.ReplayForecast(ctx, tamperedGo); !errors.Is(err, planning.ErrInvalidInput) || !strings.Contains(err.Error(), "digest") {
			t.Fatalf("%s Go tampered scenarioRevision err = %v, want ErrInvalidInput mentioning digest", tc.name, err)
		}
		var doc map[string]any
		if err := json.Unmarshal(tc.raw, &doc); err != nil {
			t.Fatal(err)
		}
		doc["scenarioRevision"] = "3"
		tamperedJSON, err := json.Marshal(doc)
		if err != nil {
			t.Fatal(err)
		}
		expectReplayErr(tc.name+" CLI tampered scenarioRevision", tamperedJSON, "invalid_input", "digest")
	}

	// 4. Reject empty, whitespace, "0", and legacy 0 scenarioRevision on replay (CLI & Go API).
	for _, tc := range []struct {
		label string
		value any
	}{
		{"empty string", ""},
		{"whitespace", "   "},
		{"literal zero string", "0"},
		{"legacy zero int", 0},
	} {
		var doc map[string]any
		if err := json.Unmarshal(v6Raw, &doc); err != nil {
			t.Fatal(err)
		}
		doc["scenarioRevision"] = tc.value
		badJSON, err := json.Marshal(doc)
		if err != nil {
			t.Fatal(err)
		}
		expectReplayErr("CLI "+tc.label+" scenarioRevision", badJSON, "invalid_input", "scenarioRevision")
	}

	// 5. Legacy v4 and v5 receipts fail deterministically with incompatible_version / ErrIncompatibleReceipt.
	for _, tc := range []struct {
		label     string
		baseRaw   json.RawMessage
		baseGo    planning.ForecastReceipt
		version   int
		wireRev   any
		dropField bool
	}{
		{"v4 legacy int rev", v6Raw, v6Receipt, 4, 1, false},
		{"v4 string rev", v6Raw, v6Receipt, 4, "1", false},
		{"v4 missing row field", v6Raw, v6Receipt, 4, 1, true},
		{"v5 legacy int rev", v7Raw, v7Receipt, 5, 2, false},
		{"v5 string rev", v7Raw, v7Receipt, 5, "2", false},
		{"v5 missing row field", v7Raw, v7Receipt, 5, 2, true},
	} {
		legacyGo := tc.baseGo
		legacyGo.ReceiptVersion = tc.version
		if _, err := planning.ReplayForecast(ctx, legacyGo); !errors.Is(err, planning.ErrIncompatibleReceipt) {
			t.Fatalf("%s Go err = %v, want ErrIncompatibleReceipt", tc.label, err)
		}

		var doc map[string]any
		if err := json.Unmarshal(tc.baseRaw, &doc); err != nil {
			t.Fatal(err)
		}
		doc["receiptVersion"] = tc.version
		doc["scenarioRevision"] = tc.wireRev
		if tc.dropField {
			delete(doc["rows"].([]any)[0].(map[string]any), "workingCareSpending")
		}
		legacyJSON, err := json.Marshal(doc)
		if err != nil {
			t.Fatal(err)
		}
		expectReplayErr("CLI "+tc.label, legacyJSON, "incompatible_version", "incompatible forecast receipt")
	}
}
