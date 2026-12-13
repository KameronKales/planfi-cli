package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"testing"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/internal/budget"
	"github.com/KameronKales/planfi-cli/internal/storage"
	"github.com/KameronKales/planfi-cli/planning"
)

func TestScenarioAndBudgetCashRevisionBoundary(t *testing.T) {
	ctx := t.Context()
	c := isolatedCLI(t)
	db := filepath.Join(t.TempDir(), "scenario-rev-boundary.sqlite")
	t.Setenv("PLANFI_DB", db)

	expectErr := func(op, body, wantCode, wantPointer string) {
		t.Helper()
		out, err := c.call(body, "--json", "ops", op)
		if err == nil {
			t.Fatalf("%s(%s): expected error %s, succeeded with %s", op, body, wantCode, out)
		}
		var env envelope
		if uErr := json.Unmarshal([]byte(out), &env); uErr != nil || env.OK || env.Error == nil {
			t.Fatalf("%s(%s): malformed error envelope %s (err=%v)", op, body, out, uErr)
		}
		if env.Error.Code != wantCode {
			t.Fatalf("%s(%s): code=%q, want %q (body=%s)", op, body, env.Error.Code, wantCode, out)
		}
		if wantPointer != "" && env.Error.Pointer != wantPointer {
			t.Fatalf("%s(%s): pointer=%q, want %q (body=%s)", op, body, env.Error.Pointer, wantPointer, out)
		}
	}

	rawField := func(raw json.RawMessage, key string) string {
		t.Helper()
		var obj map[string]json.RawMessage
		if err := json.Unmarshal(raw, &obj); err != nil {
			t.Fatalf("unmarshal %s: %v", raw, err)
		}
		return string(obj[key])
	}

	// 1. Seed $1,100.07 opening cash via Budget.
	operationResult(t, c, `{"date":"2026-01-01","amount":{"currency":"USD","amount":"1100.07"}}`, "ops", "set-opening-cash")

	// 2. Create scenario and verify canonical JSON string "1" (not integer 1).
	plan := planning.Plan{
		Age:                new(65.0),
		RetirementAge:      new(65.0),
		LifeExpectancy:     new(90.0),
		Years:              10,
		DesiredAnnualSpend: new(planning.USDFromCents(1200000)),
		SafeWithdrawalRate: new(0.04),
		InflationRate:      new(0.0),
		Stocks:             planning.Stocks{InitialValue: planning.USDFromCents(5000000)},
		Cash:               &planning.Cash{InitialValue: planning.USDFromCents(50000)},
	}
	createReq, err := json.Marshal(map[string]any{"scenario": "baseline", "plan": plan})
	if err != nil {
		t.Fatal(err)
	}
	createdRaw := operationResult(t, c, string(createReq), "ops", "create-scenario")
	if got := rawField(createdRaw, "revision"); got != `"1"` {
		t.Fatalf("create-scenario revision raw JSON = %s, want %q (full=%s)", got, `"1"`, createdRaw)
	}

	// 3. use-budget-cash status: omitted, "", and legacy 0 succeed; "0", "1", and 1 fail with invalid_input at /revision.
	for _, body := range []string{
		`{"scenario":"baseline","action":"status"}`,
		`{"scenario":"baseline","action":"status","revision":""}`,
		`{"scenario":"baseline","action":"status","revision":0}`,
	} {
		raw := operationResult(t, c, body, "ops", "use-budget-cash")
		if got := rawField(raw, "revision"); got != `"1"` {
			t.Fatalf("use-budget-cash(%s) revision = %s, want \"1\"", body, got)
		}
	}
	for _, body := range []string{
		`{"scenario":"baseline","action":"status","revision":"0"}`,
		`{"scenario":"baseline","action":"status","revision":"1"}`,
		`{"scenario":"baseline","action":"status","revision":1}`,
	} {
		expectErr("use-budget-cash", body, "invalid_input", "/revision")
	}

	// 4. Link $1,100.07 opening cash at revision "1" -> canonical string "2".
	linkedRaw := operationResult(t, c, `{"scenario":"baseline","action":"link","month":"opening","revision":"1"}`, "ops", "use-budget-cash")
	if got := rawField(linkedRaw, "revision"); got != `"2"` {
		t.Fatalf("use-budget-cash(link) revision raw JSON = %s, want \"2\" (full=%s)", got, linkedRaw)
	}
	var linked planning.BudgetCashSelection
	if err := json.Unmarshal(linkedRaw, &linked); err != nil {
		t.Fatal(err)
	}
	obs, known := linked.Observation.Value()
	if !linked.Linked || !known || linked.Revision != "2" || obs.Amount.Cents() != 110007 {
		t.Fatalf("unexpected linked selection: %+v", linked)
	}

	// Verify linked $1,100.07 opening cash and string scenarioRevisions in household-state + Go API parity.
	stateBeforeUnlinkRaw := operationResult(t, c, `{}`, "ops", "household-state")
	var stateBeforeUnlinkObj map[string]json.RawMessage
	if err := json.Unmarshal(stateBeforeUnlinkRaw, &stateBeforeUnlinkObj); err != nil {
		t.Fatal(err)
	}
	if got := rawField(stateBeforeUnlinkObj["scenarioRevisions"], "baseline"); got != `"2"` {
		t.Fatalf("household-state scenarioRevisions.baseline = %s, want \"2\"", got)
	}
	var stateBeforeUnlink planning.HouseholdState
	if err := json.Unmarshal(stateBeforeUnlinkRaw, &stateBeforeUnlink); err != nil {
		t.Fatal(err)
	}

	h, err := planning.Open(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()

	rows, err := h.Forecast(ctx, "baseline", 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) == 0 || rows[0].Cash.Cents() != 110007 {
		t.Fatalf("linked forecast opening cash = %+v, want $1,100.07", rows)
	}

	// 5. Stale conflicts on use-budget-cash (string "1", legacy int 1, non-canonical "01", opaque "bogus") -> revision_conflict.
	for _, body := range []string{
		`{"scenario":"baseline","action":"unlink","revision":"1"}`,
		`{"scenario":"baseline","action":"unlink","revision":1}`,
		`{"scenario":"baseline","action":"unlink","revision":"01"}`,
		`{"scenario":"baseline","action":"unlink","revision":"bogus"}`,
		`{"scenario":"baseline","action":"link","month":"opening","revision":"1"}`,
		`{"scenario":"baseline","action":"copy","month":"opening","revision":1}`,
	} {
		expectErr("use-budget-cash", body, "revision_conflict", "")
	}

	// 6. Invalid inputs on use-budget-cash writes: "", "0", legacy 0, -1, 1.5, true, null -> invalid_input.
	for _, body := range []string{
		`{"scenario":"baseline","action":"unlink"}`,
		`{"scenario":"baseline","action":"unlink","revision":""}`,
		`{"scenario":"baseline","action":"unlink","revision":"0"}`,
		`{"scenario":"baseline","action":"unlink","revision":0}`,
		`{"scenario":"baseline","action":"link","month":"opening","revision":"0"}`,
		`{"scenario":"baseline","action":"copy","month":"opening","revision":""}`,
	} {
		expectErr("use-budget-cash", body, "invalid_input", "/revision")
	}
	for _, body := range []string{
		`{"scenario":"baseline","action":"unlink","revision":-1}`,
		`{"scenario":"baseline","action":"unlink","revision":1.5}`,
		`{"scenario":"baseline","action":"unlink","revision":true}`,
		`{"scenario":"baseline","action":"unlink","revision":null}`,
	} {
		expectErr("use-budget-cash", body, "invalid_input", "")
	}

	// 7. Unlink using legacy integer 2 -> succeeds and emits canonical string "3".
	unlinkedRaw := operationResult(t, c, `{"scenario":"baseline","action":"unlink","revision":2}`, "ops", "use-budget-cash")
	if got := rawField(unlinkedRaw, "revision"); got != `"3"` {
		t.Fatalf("use-budget-cash(unlink legacy int 2) revision raw JSON = %s, want \"3\" (full=%s)", got, unlinkedRaw)
	}
	var unlinked planning.BudgetCashSelection
	if err := json.Unmarshal(unlinkedRaw, &unlinked); err != nil {
		t.Fatal(err)
	}
	if unlinked.Linked || unlinked.Revision != "3" {
		t.Fatalf("unexpected unlinked selection: %+v", unlinked)
	}

	// Verify household-changes detects baseline transition "2" -> "3".
	changesReq, err := json.Marshal(planning.HouseholdChangesRequest{Since: &stateBeforeUnlink})
	if err != nil {
		t.Fatal(err)
	}
	changesRaw := operationResult(t, c, string(changesReq), "ops", "household-changes")
	var changes planning.HouseholdChangesResult
	if err := json.Unmarshal(changesRaw, &changes); err != nil {
		t.Fatal(err)
	}
	if changes.FullResyncRequired || !slices.Equal(changes.ChangedDomains, []string{"scenarios"}) ||
		!slices.Equal(changes.ChangedScenarioIDs, []string{"baseline"}) ||
		changes.State.ScenarioRevisions["baseline"] != "3" {
		t.Fatalf("unexpected household-changes after unlink: %+v", changes)
	}

	// 8. Scenario ops: edit with legacy int 3 -> "4", fork -> "1", archive with legacy int 1 -> "2", plus invalid/conflict checks.
	expectErr("edit-scenario", `{"scenario":"baseline","revision":"0","path":"years","value":12}`, "invalid_input", "/revision")
	expectErr("edit-scenario", `{"scenario":"baseline","revision":"","path":"years","value":12}`, "invalid_input", "/revision")
	expectErr("edit-scenario", `{"scenario":"baseline","revision":0,"path":"years","value":12}`, "invalid_input", "/revision")
	expectErr("edit-scenario", `{"scenario":"baseline","revision":"bogus","path":"years","value":12}`, "revision_conflict", "")
	editedRaw := operationResult(t, c, `{"scenario":"baseline","revision":3,"path":"years","value":12}`, "ops", "edit-scenario")
	if got := rawField(editedRaw, "revision"); got != `"4"` {
		t.Fatalf("edit-scenario revision = %s, want \"4\"", got)
	}

	forkedRaw := operationResult(t, c, `{"source":"baseline","target":"alt","revision":"4"}`, "ops", "fork-scenario")
	if got := rawField(forkedRaw, "revision"); got != `"1"` {
		t.Fatalf("fork-scenario revision = %s, want \"1\"", got)
	}
	expectErr("archive-scenario", `{"scenario":"alt","revision":"0"}`, "invalid_input", "/revision")
	archivedRaw := operationResult(t, c, `{"scenario":"alt","revision":1}`, "ops", "archive-scenario")
	if got := rawField(archivedRaw, "revision"); got != `"2"` {
		t.Fatalf("archive-scenario revision = %s, want \"2\"", got)
	}

	// 9. Read ops emit canonical string scenarioRevision / revision and validate expectedRevisions.
	spendingRaw := operationResult(t, c, `{
		"scenario":"baseline",
		"months":12,
		"cashFloor":{"currency":"USD","amount":"0.00"},
		"annualSpending":[{"currency":"USD","amount":"12000.00"}]
	}`, "ops", "compare-retirement-spending")
	if got := rawField(spendingRaw, "revision"); got != `"4"` {
		t.Fatalf("compare-retirement-spending revision = %s, want \"4\"", got)
	}

	backtestRaw := operationResult(t, c, `{"scenario":"baseline","months":12}`, "ops", "saved-backtest")
	if got := rawField(backtestRaw, "scenarioRevision"); got != `"4"` {
		t.Fatalf("saved-backtest scenarioRevision = %s, want \"4\"", got)
	}
	pathsRaw := operationResult(t, c, `{"scenario":"baseline","months":12,"seed":7,"pathCount":2}`, "ops", "saved-spending-paths")
	if got := rawField(pathsRaw, "scenarioRevision"); got != `"4"` {
		t.Fatalf("saved-spending-paths scenarioRevision = %s, want \"4\"", got)
	}

	// expectedRevisions validation on saved-backtest, saved-spending-paths, saved-forecast-receipt.
	if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
		Account: planning.InvestmentAccount{
			ID: "broker-rev", Name: "Broker", Kind: "brokerage", Institution: "Example",
			Owners: []string{"Alex"}, AsOf: "2026-01-31", Balance: planning.KnownBalance(planning.USDFromCents(1000000)),
		},
	}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		op   string
		body string
		code string
		ptr  string
	}{
		{"saved-backtest", `{"scenario":"baseline","accountIds":["broker-rev"],"expectedRevisions":{"broker-rev":"0"},"months":12}`, "invalid_input", "/expectedRevisions/broker-rev"},
		{"saved-backtest", `{"scenario":"baseline","accountIds":["broker-rev"],"expectedRevisions":{"broker-rev":""},"months":12}`, "invalid_input", "/expectedRevisions/broker-rev"},
		{"saved-backtest", `{"scenario":"baseline","accountIds":["broker-rev"],"expectedRevisions":{"broker-rev":"bogus"},"months":12}`, "revision_conflict", "/expectedRevisions/broker-rev"},
		{"saved-spending-paths", `{"scenario":"baseline","accountIds":["broker-rev"],"expectedRevisions":{"broker-rev":"0"},"months":12,"seed":7,"pathCount":2}`, "invalid_input", "/expectedRevisions/broker-rev"},
		{"saved-spending-paths", `{"scenario":"baseline","accountIds":["broker-rev"],"expectedRevisions":{"broker-rev":"bogus"},"months":12,"seed":7,"pathCount":2}`, "revision_conflict", "/expectedRevisions/broker-rev"},
		{"saved-forecast-receipt", `{"scenario":"baseline","accountIds":["broker-rev"],"expectedRevisions":{"broker-rev":"0"},"months":1}`, "invalid_input", "/expectedRevisions/broker-rev"},
		{"saved-forecast-receipt", `{"scenario":"baseline","accountIds":["broker-rev"],"expectedRevisions":{"broker-rev":"bogus"},"months":1}`, "revision_conflict", "/expectedRevisions/broker-rev"},
	} {
		expectErr(tc.op, tc.body, tc.code, tc.ptr)
	}
	// String revision "1" succeeds on all three.
	operationResult(t, c, `{"scenario":"baseline","accountIds":["broker-rev"],"expectedRevisions":{"broker-rev":"1"},"months":12}`, "ops", "saved-backtest")
	operationResult(t, c, `{"scenario":"baseline","accountIds":["broker-rev"],"expectedRevisions":{"broker-rev":"1"},"months":12,"seed":7,"pathCount":2}`, "ops", "saved-spending-paths")
	operationResult(t, c, `{"scenario":"baseline","accountIds":["broker-rev"],"expectedRevisions":{"broker-rev":"1"},"months":1}`, "ops", "saved-forecast-receipt")
}

func TestReimbursementLegacyIntegerRevisionZeroMigrationAcrossBackends(t *testing.T) {
	for _, backend := range []string{"memory", "sqlite", "postgres"} {
		t.Run(backend, func(t *testing.T) {
			ctx := t.Context()
			c := isolatedCLI(t)
			var target string
			var rawStore household.Store
			var err error

			switch backend {
			case "memory":
				mem := memory.New()
				t.Cleanup(func() { mem.Close() })
				var suffix [6]byte
				rand.Read(suffix[:])
				scheme := "reimbrev" + hex.EncodeToString(suffix[:])
				target = scheme + "://example"
				if err := planning.RegisterStore(scheme, func(context.Context, string) (household.Store, error) {
					return borrowed{mem}, nil
				}); err != nil {
					t.Fatal(err)
				}
				rawStore = borrowed{mem}
			case "sqlite":
				target = filepath.Join(t.TempDir(), "reimb-legacy.sqlite")
				rawStore, err = storage.OpenStore(ctx, target)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { rawStore.Close() })
			case "postgres":
				target = disposablePostgres(t)
				rawStore, err = storage.OpenStore(ctx, target)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { rawStore.Close() })
			}
			t.Setenv("PLANFI_DB", target)

			h, err := planning.WithStore(borrowed{rawStore})
			if err != nil {
				t.Fatal(err)
			}
			defer h.Close()

			// 1. Import checking postings: $123.45 expense (EXP-1) and $50.07 repayment credit (REP-1).
			if _, err := h.ImportBankStatement(ctx, planning.BankStatementRequest{
				BankID:      "bank-1",
				AccountID:   "acct-1",
				Destination: "checking",
				Statement:   "Date,Payee,Debit,Credit,Ref\n01/15/2026,Travel Hotel,123.45,,EXP-1\n02/10/2026,Acme Reimb,,50.07,REP-1\n",
				CSVMapping: &planning.BankCSVMapping{
					Currency:        "USD",
					DateFormat:      "MM/DD/YYYY",
					DateColumn:      "Date",
					PayeeColumn:     "Payee",
					DebitColumn:     "Debit",
					CreditColumn:    "Credit",
					ReferenceColumn: "Ref",
				},
			}); err != nil {
				t.Fatalf("%s ImportBankStatement: %v", backend, err)
			}

			// Discover the exact posting revision for EXP-1 so the legacy persisted claim is reviewed and active.
			var expenseRev string
			if err := rawStore.View(ctx, func(tx household.Reader) error {
				p, err := budget.Records(ctx, tx)
				if err != nil {
					return err
				}
				for _, posting := range p.BankPostings {
					if posting.Destination == "checking" && posting.FITID == "EXP-1" {
						expenseRev = posting.Revision
					}
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			if expenseRev == "" {
				t.Fatal("missing EXP-1 posting revision")
			}

			// 2. Write a raw legacy @reimbursement/legacy-claim JSON row containing integer "revision":1 directly on disk.
			legacyDoc, err := json.Marshal(map[string]any{
				"claim": map[string]any{
					"id":            "legacy-claim",
					"payer":         "Acme Corp",
					"expense":       map[string]any{"destination": "checking", "fitId": "EXP-1"},
					"claimedAmount": map[string]any{"currency": "USD", "amount": "100.07"},
				},
				"revision":        1,
				"postingVersions": []string{expenseRev},
			})
			if err != nil {
				t.Fatal(err)
			}
			if err := rawStore.Update(ctx, func(tx household.Writer) error {
				return budget.SaveReimbursementRecord(ctx, tx, "legacy-claim", "", legacyDoc)
			}); err != nil {
				t.Fatalf("%s write legacy integer reimbursement row: %v", backend, err)
			}

			// 3. Verify household integrity check passes with zero migration.
			verifyRes, err := h.Verify(ctx)
			if err != nil || !verifyRes.Valid {
				t.Fatalf("%s Verify after legacy row: res=%+v err=%v", backend, verifyRes, err)
			}

			// 4. Read via Go API and CLI JSON: decodes legacy integer 1 into canonical string "1".
			goReport, err := h.ReimbursementClaims(ctx, planning.ReimbursementClaimsRequest{Date: "2026-01-31", Payer: "Acme Corp"})
			if err != nil {
				t.Fatalf("%s Go ReimbursementClaims: %v", backend, err)
			}
			if len(goReport.Claims) != 1 || goReport.Claims[0].Revision != "1" ||
				goReport.Claims[0].Status != "open" ||
				goReport.Claims[0].Outlay.Cents() != 12345 ||
				goReport.Claims[0].Outstanding.Cents() != 10007 ||
				goReport.Claims[0].HouseholdCost.Cents() != 2338 {
				t.Fatalf("%s unexpected Go report from legacy row: %+v", backend, goReport)
			}

			cliReportRaw := operationResult(t, c, `{"date":"2026-01-31","payer":"Acme Corp"}`, "ops", "list-reimbursement-claims")
			var cliReportObj struct {
				Claims []map[string]json.RawMessage `json:"claims"`
			}
			if err := json.Unmarshal(cliReportRaw, &cliReportObj); err != nil {
				t.Fatal(err)
			}
			if len(cliReportObj.Claims) != 1 || string(cliReportObj.Claims[0]["revision"]) != `"1"` {
				t.Fatalf("%s CLI list-reimbursement-claims raw revision = %s, want \"1\"", backend, cliReportRaw)
			}

			// 5. Idempotent resave of the legacy integer row works with both "" and legacy integer 0, emitting canonical "1".
			for _, reqBody := range []string{
				`{"revision":"","claim":{"id":"legacy-claim","payer":"Acme Corp","expense":{"destination":"checking","fitId":"EXP-1"},"claimedAmount":{"currency":"USD","amount":"100.07"}}}`,
				`{"revision":0,"claim":{"id":"legacy-claim","payer":"Acme Corp","expense":{"destination":"checking","fitId":"EXP-1"},"claimedAmount":{"currency":"USD","amount":"100.07"}}}`,
			} {
				raw := operationResult(t, c, reqBody, "ops", "save-reimbursement-claim")
				var obj map[string]json.RawMessage
				if err := json.Unmarshal(raw, &obj); err != nil {
					t.Fatal(err)
				}
				if string(obj["revision"]) != `"1"` {
					t.Fatalf("%s idempotent resave revision = %s, want \"1\"", backend, raw)
				}
			}

			// 6. Invalid inputs ("0", -1, 1.5, true) fail with invalid_input; stale writes fail with revision_conflict.
			for _, bad := range []string{
				`{"revision":"0","claim":{"id":"legacy-claim","payer":"Acme Corp","expense":{"destination":"checking","fitId":"EXP-1"},"claimedAmount":{"currency":"USD","amount":"100.07"}}}`,
				`{"revision":-1,"claim":{"id":"legacy-claim","payer":"Acme Corp","expense":{"destination":"checking","fitId":"EXP-1"},"claimedAmount":{"currency":"USD","amount":"100.07"}}}`,
				`{"revision":1.5,"claim":{"id":"legacy-claim","payer":"Acme Corp","expense":{"destination":"checking","fitId":"EXP-1"},"claimedAmount":{"currency":"USD","amount":"100.07"}}}`,
				`{"revision":true,"claim":{"id":"legacy-claim","payer":"Acme Corp","expense":{"destination":"checking","fitId":"EXP-1"},"claimedAmount":{"currency":"USD","amount":"100.07"}}}`,
			} {
				out, err := c.call(bad, "--json", "ops", "save-reimbursement-claim")
				var env envelope
				if err == nil || json.Unmarshal([]byte(out), &env) != nil || env.OK || env.Error == nil || env.Error.Code != "invalid_input" {
					t.Fatalf("%s expected invalid_input for %s, got out=%s err=%v", backend, bad, out, err)
				}
			}

			updatedClaim := planning.ReimbursementClaim{
				ID:            "legacy-claim",
				Payer:         "Acme Corp",
				Expense:       planning.ClaimPosting{Destination: "checking", FITID: "EXP-1"},
				ClaimedAmount: planning.USDFromCents(10007),
				Repayments:    []planning.ReimbursementPayment{{Posting: planning.ClaimPosting{Destination: "checking", FITID: "REP-1"}, Amount: planning.USDFromCents(5007)}},
			}
			for _, staleRev := range []planning.Revision{"", "99", "bogus", "01"} {
				if _, err := h.SaveReimbursementClaim(ctx, planning.SaveReimbursementClaimRequest{
					Claim:    updatedClaim,
					Revision: staleRev,
				}); !errors.Is(err, planning.ErrRevisionConflict) {
					t.Fatalf("%s stale revision %q: err=%v, want ErrRevisionConflict", backend, staleRev, err)
				}
			}

			// 7. Edit legacy row via CLI using legacy integer revision 1 -> advances to canonical string "2" ($50.00 outstanding).
			editBody, err := json.Marshal(map[string]any{"revision": 1, "claim": updatedClaim})
			if err != nil {
				t.Fatal(err)
			}
			editedRaw := operationResult(t, c, string(editBody), "ops", "save-reimbursement-claim")
			var editedObj map[string]json.RawMessage
			if err := json.Unmarshal(editedRaw, &editedObj); err != nil {
				t.Fatal(err)
			}
			if string(editedObj["revision"]) != `"2"` {
				t.Fatalf("%s edited legacy claim revision = %s, want \"2\"", backend, editedRaw)
			}
			afterEdit, err := h.ReimbursementClaims(ctx, planning.ReimbursementClaimsRequest{Date: "2026-02-28", Payer: "Acme Corp"})
			if err != nil {
				t.Fatal(err)
			}
			if len(afterEdit.Claims) != 1 || afterEdit.Claims[0].Revision != "2" ||
				afterEdit.Claims[0].Status != "partial" || afterEdit.Claims[0].Repaid.Cents() != 5007 ||
				afterEdit.Claims[0].Outstanding.Cents() != 5000 {
				t.Fatalf("%s unexpected report after edit: %+v", backend, afterEdit)
			}

			// 8. Void at canonical string "2" -> advances to canonical string "3".
			voided, err := h.SaveReimbursementClaim(ctx, planning.SaveReimbursementClaimRequest{
				Claim:    planning.ReimbursementClaim{ID: "legacy-claim"},
				Revision: "2",
				Void:     true,
			})
			if err != nil || !voided.Void || voided.Revision != "3" {
				t.Fatalf("%s voided = %+v err=%v", backend, voided, err)
			}
		})
	}
}
