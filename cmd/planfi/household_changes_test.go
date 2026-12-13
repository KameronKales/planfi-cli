package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/planning"
)

func TestHouseholdChangesCLI(t *testing.T) {
	db := filepath.Join(t.TempDir(), "changes.sqlite")

	callChanges := func(req any) planning.HouseholdChangesResult {
		t.Helper()
		raw, err := json.Marshal(req)
		if err != nil {
			t.Fatal(err)
		}
		env, err := runCLIJSON(t, db, string(raw), "ops", "household-changes")
		if err != nil || env["ok"] != true {
			t.Fatalf("ops household-changes failed: err=%v env=%+v", err, env)
		}
		resBytes, err := json.Marshal(env["result"])
		if err != nil {
			t.Fatal(err)
		}
		var out planning.HouseholdChangesResult
		if err := json.Unmarshal(resBytes, &out); err != nil {
			t.Fatal(err)
		}
		return out
	}

	// 1. Omitted since returns fullResyncRequired: true and current HouseholdState.
	initial := callChanges(map[string]any{})
	if !initial.FullResyncRequired {
		t.Fatalf("expected fullResyncRequired=true on initial call, got %+v", initial)
	}
	if initial.State.Digest == "" || len(initial.ChangedDomains) != 0 || len(initial.ChangedBudgetKeys) != 0 {
		t.Fatalf("unexpected initial changes payload: %+v", initial)
	}

	// 2. Repeat call with returned state returns empty change lists and fullResyncRequired: false.
	repeatEmpty := callChanges(planning.HouseholdChangesRequest{Since: &initial.State})
	if repeatEmpty.FullResyncRequired || len(repeatEmpty.ChangedDomains) != 0 {
		t.Fatalf("expected clean no-op repeat, got %+v", repeatEmpty)
	}

	// 3. Targeted edits across budget, scenarios, accounts, and quotes via CLI ops.
	cashEnv, err := runCLIJSON(t, db, `{"date":"2026-01-01","amount":{"currency":"USD","amount":"4321.09"}}`, "ops", "set-opening-cash")
	if err != nil || cashEnv["ok"] != true {
		t.Fatalf("set-opening-cash failed: %v %+v", err, cashEnv)
	}
	entryEnv, err := runCLIJSON(t, db, `{"entry":{"id":"internet","name":"Internet","kind":"expense","frequency":"monthly","startDate":"2026-01-01","amount":{"currency":"USD","amount":"89.99"}}}`, "ops", "save-entry")
	if err != nil || entryEnv["ok"] != true {
		t.Fatalf("save-entry failed: %v %+v", err, entryEnv)
	}
	entryRev := entryEnv["result"].(map[string]any)["revision"].(string)

	planRaw, err := json.Marshal(testPlan())
	if err != nil {
		t.Fatal(err)
	}
	createScenReq, err := json.Marshal(map[string]any{"scenario": "main", "plan": json.RawMessage(planRaw)})
	if err != nil {
		t.Fatal(err)
	}
	if scenEnv, err := runCLIJSON(t, db, string(createScenReq), "ops", "create-scenario"); err != nil || scenEnv["ok"] != true {
		t.Fatalf("create-scenario failed: %v %+v", err, scenEnv)
	}
	if acctEnv, err := runCLIJSON(t, db, `{"account":{"id":"broker-1","name":"Brokerage","kind":"brokerage","owners":["Juniper"],"institution":"Example","asOf":"2026-01-31","balance":{"status":"known","value":{"currency":"USD","amount":"15000.00"}}}}`, "ops", "save-investment-account"); err != nil || acctEnv["ok"] != true {
		t.Fatalf("save-investment-account failed: %v %+v", err, acctEnv)
	}
	if quoteEnv, err := runCLIJSON(t, db, `{"items":[{"symbol":"VTI","price":{"currency":"USD","amount":"250.25"},"asOf":"2026-01-31T16:00:00Z","source":"synthetic"}]}`, "ops", "save-quotes"); err != nil || quoteEnv["ok"] != true {
		t.Fatalf("save-quotes failed: %v %+v", err, quoteEnv)
	}

	delta1 := callChanges(planning.HouseholdChangesRequest{Since: &repeatEmpty.State})
	if delta1.FullResyncRequired {
		t.Fatalf("expected fullResyncRequired=false after targeted edits")
	}
	if !slices.Equal(delta1.ChangedDomains, []string{"accounts", "budget", "quotes", "scenarios"}) {
		t.Fatalf("changedDomains = %v, want [accounts budget quotes scenarios]", delta1.ChangedDomains)
	}
	if !slices.Equal(delta1.ChangedScenarioIDs, []string{"main"}) || len(delta1.RemovedScenarioIDs) != 0 {
		t.Fatalf("unexpected scenario delta: changed=%v removed=%v", delta1.ChangedScenarioIDs, delta1.RemovedScenarioIDs)
	}
	if !slices.Equal(delta1.ChangedAccountIDs, []string{"broker-1"}) || len(delta1.RemovedAccountIDs) != 0 {
		t.Fatalf("unexpected account delta: changed=%v removed=%v", delta1.ChangedAccountIDs, delta1.RemovedAccountIDs)
	}
	if !slices.Equal(delta1.ChangedBudgetKeys, []string{"@cash", "internet"}) || len(delta1.RemovedBudgetKeys) != 0 {
		t.Fatalf("unexpected budget delta: changed=%v removed=%v", delta1.ChangedBudgetKeys, delta1.RemovedBudgetKeys)
	}

	// 4. Delete budget entry -> reported exclusively in removedBudgetKeys.
	delReq, _ := json.Marshal(map[string]any{"id": "internet", "revision": entryRev})
	if delEnv, err := runCLIJSON(t, db, string(delReq), "ops", "delete-entry"); err != nil || delEnv["ok"] != true {
		t.Fatalf("delete-entry failed: %v %+v", err, delEnv)
	}
	delta2 := callChanges(planning.HouseholdChangesRequest{Since: &delta1.State})
	if delta2.FullResyncRequired {
		t.Fatalf("expected fullResyncRequired=false after delete-entry")
	}
	if !slices.Equal(delta2.ChangedDomains, []string{"budget"}) ||
		len(delta2.ChangedBudgetKeys) != 0 ||
		!slices.Equal(delta2.RemovedBudgetKeys, []string{"internet"}) ||
		len(delta2.ChangedScenarioIDs) != 0 ||
		len(delta2.ChangedAccountIDs) != 0 {
		t.Fatalf("unexpected delta after delete-entry: %+v", delta2)
	}

	// 5. Repeat call with returned state yields empty change lists and matches Go StateChanges.
	repeatAfter := callChanges(planning.HouseholdChangesRequest{Since: &delta2.State})
	if repeatAfter.FullResyncRequired ||
		len(repeatAfter.ChangedDomains) != 0 ||
		len(repeatAfter.ChangedScenarioIDs) != 0 ||
		len(repeatAfter.RemovedScenarioIDs) != 0 ||
		len(repeatAfter.ChangedAccountIDs) != 0 ||
		len(repeatAfter.RemovedAccountIDs) != 0 ||
		len(repeatAfter.ChangedBudgetKeys) != 0 ||
		len(repeatAfter.RemovedBudgetKeys) != 0 {
		t.Fatalf("expected empty repeat delta, got %+v", repeatAfter)
	}
	h, err := planning.Open(t.Context(), db)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	goRepeat, err := h.StateChanges(t.Context(), planning.HouseholdChangesRequest{Since: &delta2.State})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(repeatAfter, goRepeat) {
		t.Fatalf("CLI vs Go StateChanges mismatch:\nCLI: %+v\nGo:  %+v", repeatAfter, goRepeat)
	}

	// 6. Invalid request payload returns structured invalid_input error and does not mutate state.
	badEnv, err := runCLIJSON(t, db, `{"unexpected":true}`, "ops", "household-changes")
	if err == nil || badEnv["ok"] != false {
		t.Fatalf("expected error for unknown field, got err=%v env=%+v", err, badEnv)
	}
	errObj := badEnv["error"].(map[string]any)
	if errObj["code"] != "invalid_input" {
		t.Fatalf("expected invalid_input code, got %+v", errObj)
	}
	afterErr := callChanges(planning.HouseholdChangesRequest{Since: &repeatAfter.State})
	if !reflect.DeepEqual(afterErr.State, repeatAfter.State) {
		t.Fatalf("household state mutated after invalid request")
	}
}

func assertEmptyHouseholdChanges(t *testing.T, label string, res planning.HouseholdChangesResult, wantResync bool) {
	t.Helper()
	if res.FullResyncRequired != wantResync {
		t.Fatalf("%s: FullResyncRequired = %v, want %v", label, res.FullResyncRequired, wantResync)
	}
	checks := map[string][]string{
		"ChangedDomains":     res.ChangedDomains,
		"ChangedScenarioIDs": res.ChangedScenarioIDs,
		"RemovedScenarioIDs": res.RemovedScenarioIDs,
		"ChangedAccountIDs":  res.ChangedAccountIDs,
		"RemovedAccountIDs":  res.RemovedAccountIDs,
		"ChangedBudgetKeys":  res.ChangedBudgetKeys,
		"RemovedBudgetKeys":  res.RemovedBudgetKeys,
	}
	for field, got := range checks {
		if got == nil {
			t.Fatalf("%s: %s must be non-nil empty slice", label, field)
		}
		if len(got) != 0 {
			t.Fatalf("%s: %s = %v, want empty", label, field, got)
		}
	}
}

func openHouseholdChangesBackend(t *testing.T, backend string) (cliTest, *planning.Household) {
	t.Helper()
	c := isolatedCLI(t)
	ctx := t.Context()
	var target string
	var h *planning.Household
	var err error
	switch backend {
	case "memory":
		store := memory.New()
		t.Cleanup(func() { store.Close() })
		var suffix [6]byte
		rand.Read(suffix[:])
		scheme := "hctest" + hex.EncodeToString(suffix[:])
		target = scheme + "://example"
		if err := planning.RegisterStore(scheme, func(context.Context, string) (household.Store, error) {
			return borrowed{store}, nil
		}); err != nil {
			t.Fatal(err)
		}
		h, err = planning.WithStore(borrowed{store})
	case "sqlite":
		target = filepath.Join(t.TempDir(), "changes.sqlite")
		h, err = planning.Open(ctx, target)
	case "postgres":
		target = disposablePostgres(t)
		h, err = planning.Open(ctx, target)
	default:
		t.Fatalf("unknown backend %q", backend)
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { h.Close() })
	t.Setenv("PLANFI_DB", target)
	return c, h
}

type householdChangesParitySnapshot struct {
	FullResyncRequired bool
	ChangedDomains     []string
	ChangedScenarioIDs []string
	RemovedScenarioIDs []string
	ChangedAccountIDs  []string
	RemovedAccountIDs  []string
	ChangedBudgetKeys  []string
	RemovedBudgetKeys  []string
	BudgetCursor       int64
	BudgetCount        int
	BankCount          int
	EnvelopesCount     int
	LoansCount         int
	ScenariosCount     int
	AccountsCount      int
	QuotesCount        int
	CurrencyCount      int
	ReferenceCount     int
	ReviewsCount       int
	ScenarioRevisions  map[string]planning.Revision
	AccountRevisions   map[string]planning.Revision
	ReportingCurrency  string
	LatestQuoteAsOf    *time.Time
}

func snapshotHouseholdChangesParity(res planning.HouseholdChangesResult) householdChangesParitySnapshot {
	return householdChangesParitySnapshot{
		FullResyncRequired: res.FullResyncRequired,
		ChangedDomains:     res.ChangedDomains,
		ChangedScenarioIDs: res.ChangedScenarioIDs,
		RemovedScenarioIDs: res.RemovedScenarioIDs,
		ChangedAccountIDs:  res.ChangedAccountIDs,
		RemovedAccountIDs:  res.RemovedAccountIDs,
		ChangedBudgetKeys:  res.ChangedBudgetKeys,
		RemovedBudgetKeys:  res.RemovedBudgetKeys,
		BudgetCursor:       res.State.BudgetCursor,
		BudgetCount:        res.State.Budget.Count,
		BankCount:          res.State.Bank.Count,
		EnvelopesCount:     res.State.Envelopes.Count,
		LoansCount:         res.State.Loans.Count,
		ScenariosCount:     res.State.Scenarios.Count,
		AccountsCount:      res.State.Accounts.Count,
		QuotesCount:        res.State.Quotes.Count,
		CurrencyCount:      res.State.Currency.Count,
		ReferenceCount:     res.State.Reference.Count,
		ReviewsCount:       res.State.Reviews.Count,
		ScenarioRevisions:  res.State.ScenarioRevisions,
		AccountRevisions:   res.State.AccountRevisions,
		ReportingCurrency:  res.State.ReportingCurrency,
		LatestQuoteAsOf:    res.State.LatestQuoteAsOf,
	}
}

func TestHouseholdChangesThreeBackends(t *testing.T) {
	var baseline []householdChangesParitySnapshot

	for _, backend := range []string{"memory", "sqlite", "postgres"} {
		t.Run(backend, func(t *testing.T) {
			ctx := t.Context()
			c, h := openHouseholdChangesBackend(t, backend)

			var transcript []householdChangesParitySnapshot
			callBoth := func(label string, req planning.HouseholdChangesRequest) planning.HouseholdChangesResult {
				t.Helper()
				goRes, err := h.StateChanges(ctx, req)
				if err != nil {
					t.Fatalf("%s: Go StateChanges: %v", label, err)
				}
				body, err := json.Marshal(req)
				if err != nil {
					t.Fatal(err)
				}
				var cliRes planning.HouseholdChangesResult
				if err := json.Unmarshal(operationResult(t, c, string(body), "ops", "household-changes"), &cliRes); err != nil {
					t.Fatalf("%s: decode CLI household-changes: %v", label, err)
				}
				if !reflect.DeepEqual(goRes, cliRes) {
					t.Fatalf("%s: Go vs CLI household-changes mismatch:\ngo:  %+v\ncli: %+v", label, goRes, cliRes)
				}
				transcript = append(transcript, snapshotHouseholdChangesParity(goRes))
				return goRes
			}

			// 1. Omitted since returns fullResyncRequired: true and matches StateSummary.
			initial := callBoth("initial omitted since", planning.HouseholdChangesRequest{})
			assertEmptyHouseholdChanges(t, "initial omitted since", initial, true)
			summary, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(initial.State, summary) {
				t.Fatalf("initial State != StateSummary:\ngot:  %+v\nwant: %+v", initial.State, summary)
			}

			// 2. Repeat call with returned state yields empty change lists and fullResyncRequired: false.
			repeatInitial := callBoth("repeat initial", planning.HouseholdChangesRequest{Since: &initial.State})
			assertEmptyHouseholdChanges(t, "repeat initial", repeatInitial, false)

			// 3. Targeted budget edits: opening cash + two entries.
			if _, err := h.SetOpeningCash(ctx, "2026-01-01", planning.USDFromCents(250000), ""); err != nil {
				t.Fatal(err)
			}
			rentRev, err := h.SaveEntry(ctx, planning.Entry{
				ID: "rent", Name: "Rent", Kind: planning.Expense, Frequency: planning.Monthly,
				StartDate: "2026-01-01", Amount: planning.USDFromCents(180000),
			}, "")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := h.SaveEntry(ctx, planning.Entry{
				ID: "paycheck", Name: "Paycheck", Kind: planning.Income, Frequency: planning.Monthly,
				StartDate: "2026-01-05", Amount: planning.USDFromCents(500000),
			}, ""); err != nil {
				t.Fatal(err)
			}
			afterBudgetCreate := callBoth("budget create", planning.HouseholdChangesRequest{Since: &repeatInitial.State})
			if afterBudgetCreate.FullResyncRequired ||
				!slices.Equal(afterBudgetCreate.ChangedDomains, []string{"budget"}) ||
				!slices.Equal(afterBudgetCreate.ChangedBudgetKeys, []string{"@cash", "paycheck", "rent"}) ||
				len(afterBudgetCreate.RemovedBudgetKeys) != 0 ||
				len(afterBudgetCreate.ChangedScenarioIDs) != 0 ||
				len(afterBudgetCreate.ChangedAccountIDs) != 0 {
				t.Fatalf("unexpected budget create delta: %+v", afterBudgetCreate)
			}
			assertEmptyHouseholdChanges(t, "repeat after budget create", callBoth("repeat budget create", planning.HouseholdChangesRequest{Since: &afterBudgetCreate.State}), false)

			// 4. Budget delete + ephemeral create-then-delete.
			if err := h.DeleteEntry(ctx, "rent", rentRev); err != nil {
				t.Fatal(err)
			}
			tempRev, err := h.SaveEntry(ctx, planning.Entry{
				ID: "ephemeral", Name: "Temp", Kind: planning.Expense, Frequency: planning.Once,
				StartDate: "2026-01-10", Amount: planning.USDFromCents(1234),
			}, "")
			if err != nil {
				t.Fatal(err)
			}
			if err := h.DeleteEntry(ctx, "ephemeral", tempRev); err != nil {
				t.Fatal(err)
			}
			afterBudgetDelete := callBoth("budget delete", planning.HouseholdChangesRequest{Since: &afterBudgetCreate.State})
			if afterBudgetDelete.FullResyncRequired ||
				!slices.Equal(afterBudgetDelete.ChangedDomains, []string{"budget"}) ||
				len(afterBudgetDelete.ChangedBudgetKeys) != 0 ||
				!slices.Equal(afterBudgetDelete.RemovedBudgetKeys, []string{"rent"}) {
				t.Fatalf("unexpected budget delete delta: %+v", afterBudgetDelete)
			}
			assertEmptyHouseholdChanges(t, "repeat after budget delete", callBoth("repeat budget delete", planning.HouseholdChangesRequest{Since: &afterBudgetDelete.State}), false)

			// 5. Scenarios create + targeted edit.
			plan := testPlan()
			baseInfo, err := h.CreateScenario(ctx, "base", plan)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := h.CreateScenario(ctx, "alt", plan); err != nil {
				t.Fatal(err)
			}
			afterScenCreate := callBoth("scenario create", planning.HouseholdChangesRequest{Since: &afterBudgetDelete.State})
			if afterScenCreate.FullResyncRequired ||
				!slices.Equal(afterScenCreate.ChangedDomains, []string{"scenarios"}) ||
				!slices.Equal(afterScenCreate.ChangedScenarioIDs, []string{"alt", "base"}) ||
				len(afterScenCreate.RemovedScenarioIDs) != 0 {
				t.Fatalf("unexpected scenario create delta: %+v", afterScenCreate)
			}
			if _, err := h.EditScenario(ctx, "base", baseInfo.Revision, "inflationRate", 0.025); err != nil {
				t.Fatal(err)
			}
			afterScenEdit := callBoth("scenario edit", planning.HouseholdChangesRequest{Since: &afterScenCreate.State})
			if afterScenEdit.FullResyncRequired ||
				!slices.Equal(afterScenEdit.ChangedDomains, []string{"scenarios"}) ||
				!slices.Equal(afterScenEdit.ChangedScenarioIDs, []string{"base"}) {
				t.Fatalf("unexpected scenario edit delta: %+v", afterScenEdit)
			}
			assertEmptyHouseholdChanges(t, "repeat after scenario edit", callBoth("repeat scenario edit", planning.HouseholdChangesRequest{Since: &afterScenEdit.State}), false)

			// 6. Accounts create + edit + investment flow.
			broker := planning.InvestmentAccount{
				ID: "broker", Name: "Brokerage", Kind: "brokerage", Owners: []string{"Juniper"}, Institution: "Example",
				AsOf: "2026-01-31", Balance: planning.KnownBalance(planning.USDFromCents(100000)),
				Holdings: []planning.InvestmentHolding{{Name: "Cash", AssetClass: "cash", Value: planning.USDFromCents(100000)}},
			}
			ira := planning.InvestmentAccount{
				ID: "ira", Name: "IRA", Kind: "traditional-ira", Owners: []string{"Juniper"}, Institution: "Example",
				AsOf: "2026-01-31", Balance: planning.KnownBalance(planning.USDFromCents(200000)),
				Holdings: []planning.InvestmentHolding{{Name: "Cash", AssetClass: "cash", Value: planning.USDFromCents(200000)}},
			}
			savedBroker, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{Account: broker})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{Account: ira}); err != nil {
				t.Fatal(err)
			}
			afterAcctCreate := callBoth("account create", planning.HouseholdChangesRequest{Since: &afterScenEdit.State})
			if afterAcctCreate.FullResyncRequired ||
				!slices.Equal(afterAcctCreate.ChangedDomains, []string{"accounts"}) ||
				!slices.Equal(afterAcctCreate.ChangedAccountIDs, []string{"broker", "ira"}) {
				t.Fatalf("unexpected account create delta: %+v", afterAcctCreate)
			}
			broker.Balance = planning.KnownBalance(planning.USDFromCents(125000))
			broker.Holdings = []planning.InvestmentHolding{{Name: "Cash", AssetClass: "cash", Value: planning.USDFromCents(125000)}}
			if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{Account: broker, Revision: savedBroker.Revision}); err != nil {
				t.Fatal(err)
			}
			afterAcctEdit := callBoth("account edit", planning.HouseholdChangesRequest{Since: &afterAcctCreate.State})
			if afterAcctEdit.FullResyncRequired ||
				!slices.Equal(afterAcctEdit.ChangedDomains, []string{"accounts"}) ||
				!slices.Equal(afterAcctEdit.ChangedAccountIDs, []string{"broker"}) {
				t.Fatalf("unexpected account edit delta: %+v", afterAcctEdit)
			}
			if _, err := h.SaveInvestmentFlow(ctx, planning.InvestmentFlow{
				ID: "dep-1", Date: "2026-02-01", ToAccount: "broker", Amount: planning.USDFromCents(5000),
			}); err != nil {
				t.Fatal(err)
			}
			afterFlow := callBoth("invest flow", planning.HouseholdChangesRequest{Since: &afterAcctEdit.State})
			if afterFlow.FullResyncRequired ||
				!slices.Equal(afterFlow.ChangedDomains, []string{"accounts"}) ||
				len(afterFlow.ChangedAccountIDs) != 0 {
				t.Fatalf("unexpected invest flow delta: %+v", afterFlow)
			}

			// 7. Quotes + Currency multi-domain delta and final empty repeat.
			price, err := planning.ParseUnitPrice("99.50")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := h.SaveQuotes(ctx, []planning.QuoteObservation{{
				Symbol: "VTI", Price: price, AsOf: time.Date(2026, 2, 1, 16, 0, 0, 0, time.UTC), Source: "synthetic",
			}}); err != nil {
				t.Fatal(err)
			}
			if _, err := h.SetReportingCurrency(ctx, planning.ReportingCurrency{Currency: "EUR"}); err != nil {
				t.Fatal(err)
			}
			afterMulti := callBoth("multi-domain", planning.HouseholdChangesRequest{Since: &afterFlow.State})
			if afterMulti.FullResyncRequired ||
				!slices.Equal(afterMulti.ChangedDomains, []string{"currency", "quotes"}) ||
				len(afterMulti.ChangedScenarioIDs) != 0 ||
				len(afterMulti.ChangedAccountIDs) != 0 ||
				len(afterMulti.ChangedBudgetKeys) != 0 {
				t.Fatalf("unexpected multi-domain delta: %+v", afterMulti)
			}
			repeatFinal := callBoth("repeat final", planning.HouseholdChangesRequest{Since: &afterMulti.State})
			assertEmptyHouseholdChanges(t, "repeat final", repeatFinal, false)
			if !reflect.DeepEqual(repeatFinal.State, afterMulti.State) {
				t.Fatalf("StateChanges mutated household state:\nbefore: %+v\nafter:  %+v", afterMulti.State, repeatFinal.State)
			}

			// 8. Resync fallbacks on all backends.
			assertEmptyHouseholdChanges(t, "zero since", callBoth("zero since", planning.HouseholdChangesRequest{Since: &planning.HouseholdState{}}), true)

			negCursor := repeatFinal.State
			negCursor.BudgetCursor = -1
			assertEmptyHouseholdChanges(t, "negative cursor", callBoth("negative cursor", planning.HouseholdChangesRequest{Since: &negCursor}), true)

			futureCursor := repeatFinal.State
			futureCursor.BudgetCursor = repeatFinal.State.BudgetCursor + 5
			assertEmptyHouseholdChanges(t, "future cursor", callBoth("future cursor", planning.HouseholdChangesRequest{Since: &futureCursor}), true)

			corruptDigest := repeatFinal.State
			corruptDigest.Digest = "corrupted"
			assertEmptyHouseholdChanges(t, "corrupted digest", callBoth("corrupted digest", planning.HouseholdChangesRequest{Since: &corruptDigest}), true)

			if baseline == nil {
				baseline = transcript
			} else if !reflect.DeepEqual(transcript, baseline) {
				for i := range transcript {
					if i >= len(baseline) || !reflect.DeepEqual(transcript[i], baseline[i]) {
						t.Fatalf("backend %s household-changes transcript[%d] diverged from memory baseline:\ngot:  %+v\nwant: %+v", backend, i, transcript[i], baseline[i])
					}
				}
				t.Fatalf("backend %s household-changes transcript length %d != %d", backend, len(transcript), len(baseline))
			}
		})
	}
}

func TestHouseholdChangesHistoryPaginationThreeBackends(t *testing.T) {
	var baselineDelta, baselineRepeat *householdChangesParitySnapshot

	for _, backend := range []string{"memory", "sqlite", "postgres"} {
		t.Run(backend, func(t *testing.T) {
			ctx := t.Context()
			_, h := openHouseholdChangesBackend(t, backend)

			rev, err := h.SetOpeningCash(ctx, "2026-01-01", planning.USDFromCents(10000), "")
			if err != nil {
				t.Fatal(err)
			}
			start, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}

			// 270 updates to @cash plus one new entry (>256 history rows per scan batch).
			for i := 1; i <= 270; i++ {
				rev, err = h.SetOpeningCash(ctx, "2026-01-01", planning.USDFromCents(int64(10000+i)), rev)
				if err != nil {
					t.Fatal(err)
				}
			}
			if _, err := h.SaveEntry(ctx, planning.Entry{
				ID: "tail-entry", Name: "Tail", Kind: planning.Income, Frequency: planning.Once,
				StartDate: "2026-03-01", Amount: planning.USDFromCents(5555),
			}, ""); err != nil {
				t.Fatal(err)
			}

			delta, err := h.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &start})
			if err != nil {
				t.Fatal(err)
			}
			if delta.FullResyncRequired ||
				!slices.Equal(delta.ChangedDomains, []string{"budget"}) ||
				!slices.Equal(delta.ChangedBudgetKeys, []string{"@cash", "tail-entry"}) ||
				len(delta.RemovedBudgetKeys) != 0 {
				t.Fatalf("unexpected paginated delta: %+v", delta)
			}
			if delta.State.BudgetCursor != start.BudgetCursor+271 {
				t.Fatalf("BudgetCursor = %d, want %d", delta.State.BudgetCursor, start.BudgetCursor+271)
			}

			repeat, err := h.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &delta.State})
			if err != nil {
				t.Fatal(err)
			}
			assertEmptyHouseholdChanges(t, "paginated repeat", repeat, false)

			deltaSnap := snapshotHouseholdChangesParity(delta)
			repeatSnap := snapshotHouseholdChangesParity(repeat)
			if baselineDelta == nil {
				baselineDelta, baselineRepeat = &deltaSnap, &repeatSnap
			} else {
				if !reflect.DeepEqual(deltaSnap, *baselineDelta) {
					t.Fatalf("backend %s paginated delta diverged from memory baseline:\ngot:  %+v\nwant: %+v", backend, deltaSnap, *baselineDelta)
				}
				if !reflect.DeepEqual(repeatSnap, *baselineRepeat) {
					t.Fatalf("backend %s paginated repeat diverged from memory baseline:\ngot:  %+v\nwant: %+v", backend, repeatSnap, *baselineRepeat)
				}
			}
		})
	}
}
