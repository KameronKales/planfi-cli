package planning_test

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/internal/storage"
	"github.com/KameronKales/planfi-cli/planning"
)

func assertEmptyChanges(t *testing.T, label string, res planning.HouseholdChangesResult, wantResync bool) {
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

func assertStringSlice(t *testing.T, label string, got, want []string) {
	t.Helper()
	if got == nil {
		t.Fatalf("%s: got nil slice, want %v", label, want)
	}
	if !slices.Equal(got, want) {
		t.Fatalf("%s: got %v, want %v", label, got, want)
	}
}

func TestHouseholdStateChangesTargetedEditsAndRemovals(t *testing.T) {
	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			ctx := t.Context()
			var h *planning.Household
			var err error
			if backend == "memory" {
				h, err = planning.WithStore(memory.New())
			} else {
				requireSQLite(t)
				h, err = planning.Open(ctx, filepath.Join(t.TempDir(), "changes.sqlite"))
			}
			if err != nil {
				t.Fatal(err)
			}
			defer h.Close()

			// 1. Omitted since returns fullResyncRequired: true and current HouseholdState.
			initial, err := h.StateChanges(ctx, planning.HouseholdChangesRequest{})
			if err != nil {
				t.Fatal(err)
			}
			assertEmptyChanges(t, "initial omitted since", initial, true)
			summary, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(initial.State, summary) {
				t.Fatalf("initial State != StateSummary:\ngot:  %+v\nwant: %+v", initial.State, summary)
			}

			// 2. Repeat call with returned state yields empty change lists and fullResyncRequired: false.
			repeat, err := h.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &initial.State})
			if err != nil {
				t.Fatal(err)
			}
			assertEmptyChanges(t, "repeat initial", repeat, false)

			// 3. Budget targeted edits: opening cash + two entries.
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

			afterBudgetCreate, err := h.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &repeat.State})
			if err != nil {
				t.Fatal(err)
			}
			if afterBudgetCreate.FullResyncRequired {
				t.Fatalf("expected incremental budget create delta, got fullResyncRequired")
			}
			assertStringSlice(t, "budget create domains", afterBudgetCreate.ChangedDomains, []string{"budget"})
			assertStringSlice(t, "budget create changed keys", afterBudgetCreate.ChangedBudgetKeys, []string{"@cash", "paycheck", "rent"})
			assertStringSlice(t, "budget create removed keys", afterBudgetCreate.RemovedBudgetKeys, []string{})
			assertStringSlice(t, "budget create scenarios", afterBudgetCreate.ChangedScenarioIDs, []string{})
			assertStringSlice(t, "budget create accounts", afterBudgetCreate.ChangedAccountIDs, []string{})

			// 4. Budget targeted delete + create-then-delete ephemeral key (net no-op for ephemeral).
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

			afterBudgetDelete, err := h.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &afterBudgetCreate.State})
			if err != nil {
				t.Fatal(err)
			}
			if afterBudgetDelete.FullResyncRequired {
				t.Fatalf("expected incremental budget delete delta")
			}
			assertStringSlice(t, "budget delete domains", afterBudgetDelete.ChangedDomains, []string{"budget"})
			assertStringSlice(t, "budget delete changed keys", afterBudgetDelete.ChangedBudgetKeys, []string{})
			assertStringSlice(t, "budget delete removed keys", afterBudgetDelete.RemovedBudgetKeys, []string{"rent"})

			// 5. Scenarios targeted create + edit.
			plan := planning.Plan{
				Age: new(40.0), RetirementAge: new(65.0), LifeExpectancy: new(90.0), Years: 30,
				DesiredAnnualSpend: new(planning.USDFromCents(3600000)), SafeWithdrawalRate: new(0.04), InflationRate: new(0.02),
				Stocks: planning.Stocks{InitialValue: planning.USDFromCents(2500000)},
			}
			baseInfo, err := h.CreateScenario(ctx, "base", plan)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := h.CreateScenario(ctx, "alt", plan); err != nil {
				t.Fatal(err)
			}
			afterScenarioCreate, err := h.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &afterBudgetDelete.State})
			if err != nil {
				t.Fatal(err)
			}
			if afterScenarioCreate.FullResyncRequired {
				t.Fatalf("expected incremental scenario create delta")
			}
			assertStringSlice(t, "scenario create domains", afterScenarioCreate.ChangedDomains, []string{"scenarios"})
			assertStringSlice(t, "scenario create changed ids", afterScenarioCreate.ChangedScenarioIDs, []string{"alt", "base"})
			assertStringSlice(t, "scenario create removed ids", afterScenarioCreate.RemovedScenarioIDs, []string{})
			assertStringSlice(t, "scenario create budget keys", afterScenarioCreate.ChangedBudgetKeys, []string{})

			// Edit only "base" -> "alt" must NOT appear in changedScenarioIds.
			if _, err := h.EditScenario(ctx, "base", baseInfo.Revision, "inflationRate", 0.025); err != nil {
				t.Fatal(err)
			}
			afterScenarioEdit, err := h.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &afterScenarioCreate.State})
			if err != nil {
				t.Fatal(err)
			}
			assertStringSlice(t, "scenario edit domains", afterScenarioEdit.ChangedDomains, []string{"scenarios"})
			assertStringSlice(t, "scenario edit changed ids", afterScenarioEdit.ChangedScenarioIDs, []string{"base"})
			assertStringSlice(t, "scenario edit removed ids", afterScenarioEdit.RemovedScenarioIDs, []string{})

			// 6. Accounts targeted create + update + investment flow.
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
			afterAccountCreate, err := h.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &afterScenarioEdit.State})
			if err != nil {
				t.Fatal(err)
			}
			assertStringSlice(t, "account create domains", afterAccountCreate.ChangedDomains, []string{"accounts"})
			assertStringSlice(t, "account create changed ids", afterAccountCreate.ChangedAccountIDs, []string{"broker", "ira"})
			assertStringSlice(t, "account create removed ids", afterAccountCreate.RemovedAccountIDs, []string{})

			// Update only "broker" -> "ira" must NOT appear.
			broker.Balance = planning.KnownBalance(planning.USDFromCents(125000))
			broker.Holdings = []planning.InvestmentHolding{{Name: "Cash", AssetClass: "cash", Value: planning.USDFromCents(125000)}}
			if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
				Account:  broker,
				Revision: savedBroker.Revision,
			}); err != nil {
				t.Fatal(err)
			}
			afterAccountEdit, err := h.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &afterAccountCreate.State})
			if err != nil {
				t.Fatal(err)
			}
			assertStringSlice(t, "account edit domains", afterAccountEdit.ChangedDomains, []string{"accounts"})
			assertStringSlice(t, "account edit changed ids", afterAccountEdit.ChangedAccountIDs, []string{"broker"})

			// Save an investment flow -> accounts domain changes without bumping AccountRevisions.
			if _, err := h.SaveInvestmentFlow(ctx, planning.InvestmentFlow{
				ID: "dep-1", Date: "2026-02-01", ToAccount: "broker", Amount: planning.USDFromCents(5000),
			}); err != nil {
				t.Fatal(err)
			}
			afterFlow, err := h.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &afterAccountEdit.State})
			if err != nil {
				t.Fatal(err)
			}
			if afterFlow.FullResyncRequired {
				t.Fatalf("expected incremental investflow delta")
			}
			assertStringSlice(t, "investflow domains", afterFlow.ChangedDomains, []string{"accounts"})
			assertStringSlice(t, "investflow account ids", afterFlow.ChangedAccountIDs, []string{})

			// 7. Quotes + Currency multi-domain combined delta in a single snapshot.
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
			afterMulti, err := h.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &afterFlow.State})
			if err != nil {
				t.Fatal(err)
			}
			if afterMulti.FullResyncRequired {
				t.Fatalf("expected incremental multi-domain delta")
			}
			assertStringSlice(t, "multi domains", afterMulti.ChangedDomains, []string{"currency", "quotes"})
			assertStringSlice(t, "multi scenario ids", afterMulti.ChangedScenarioIDs, []string{})
			assertStringSlice(t, "multi account ids", afterMulti.ChangedAccountIDs, []string{})
			assertStringSlice(t, "multi budget keys", afterMulti.ChangedBudgetKeys, []string{})

			// 8. Repeat call with returned state yields empty change lists and never mutates state.
			repeatFinal, err := h.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &afterMulti.State})
			if err != nil {
				t.Fatal(err)
			}
			assertEmptyChanges(t, "repeat final", repeatFinal, false)
			if !reflect.DeepEqual(repeatFinal.State, afterMulti.State) {
				t.Fatalf("StateChanges mutated household state:\nbefore: %+v\nafter:  %+v", afterMulti.State, repeatFinal.State)
			}
		})
	}
}

func TestHouseholdStateChangesRemovedEntitiesAndResyncFallbacks(t *testing.T) {
	ctx := t.Context()
	st := memory.New()
	h, err := planning.WithStore(st)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()

	// Seed scenario, account, budget entry, and reference record.
	plan := planning.Plan{
		Age: new(40.0), RetirementAge: new(65.0), LifeExpectancy: new(90.0), Years: 30,
		DesiredAnnualSpend: new(planning.USDFromCents(3600000)), SafeWithdrawalRate: new(0.04), InflationRate: new(0.02),
		Stocks: planning.Stocks{InitialValue: planning.USDFromCents(2500000)},
	}
	if _, err := h.CreateScenario(ctx, "to-remove", plan); err != nil {
		t.Fatal(err)
	}
	if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{Account: planning.InvestmentAccount{
		ID: "acct-remove", Name: "Remove Me", Kind: "brokerage", Owners: []string{"Juniper"}, Institution: "Example",
		AsOf: "2026-01-31", Balance: planning.KnownBalance(planning.USDFromCents(50000)),
		Holdings: []planning.InvestmentHolding{{Name: "Cash", AssetClass: "cash", Value: planning.USDFromCents(50000)}},
	}}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.SetOpeningCash(ctx, "2026-01-01", planning.USDFromCents(100000), ""); err != nil {
		t.Fatal(err)
	}
	baseline, err := h.StateSummary(ctx)
	if err != nil {
		t.Fatal(err)
	}

	// Remove scenario & account at storage level and mutate reference domain.
	if err := st.Update(ctx, func(w household.Writer) error {
		if err := w.Delete(storage.K("scenario", "to-remove")); err != nil {
			return err
		}
		if err := w.Delete(storage.K("inventory", "acct-remove")); err != nil {
			return err
		}
		return w.Put(storage.K("reference", "test-ref"), []byte(`{"v":1}`))
	}); err != nil {
		t.Fatal(err)
	}

	removed, err := h.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &baseline})
	if err != nil {
		t.Fatal(err)
	}
	if removed.FullResyncRequired {
		t.Fatalf("expected incremental removal delta, got fullResyncRequired")
	}
	assertStringSlice(t, "removed domains", removed.ChangedDomains, []string{"accounts", "reference", "scenarios"})
	assertStringSlice(t, "removed scenario ids", removed.RemovedScenarioIDs, []string{"to-remove"})
	assertStringSlice(t, "removed account ids", removed.RemovedAccountIDs, []string{"acct-remove"})

	// Resync fallback 1: empty/zero-value Since.
	zeroRes, err := h.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &planning.HouseholdState{}})
	if err != nil {
		t.Fatal(err)
	}
	assertEmptyChanges(t, "zero since", zeroRes, true)

	// Resync fallback 2: negative BudgetCursor.
	negCursor := removed.State
	negCursor.BudgetCursor = -1
	negRes, err := h.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &negCursor})
	if err != nil {
		t.Fatal(err)
	}
	assertEmptyChanges(t, "negative cursor", negRes, true)

	// Resync fallback 3: future BudgetCursor (restored older backup).
	futureCursor := removed.State
	futureCursor.BudgetCursor = removed.State.BudgetCursor + 5
	futureRes, err := h.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &futureCursor})
	if err != nil {
		t.Fatal(err)
	}
	assertEmptyChanges(t, "future cursor", futureRes, true)

	// Resync fallback 4: budget digest changed without BudgetCursor advancing (incompatible store).
	staleDigest := removed.State
	staleDigest.Budget.Digest = "deadbeef"
	staleDigest.Digest = "deadbeef"
	staleRes, err := h.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &staleDigest})
	if err != nil {
		t.Fatal(err)
	}
	assertEmptyChanges(t, "budget changed without cursor advance", staleRes, true)

	// Resync fallback 5: BudgetCursor == 0 with non-zero Budget.Count and changed budget.
	legacySince := removed.State
	legacySince.BudgetCursor = 0
	legacySince.Budget.Digest = "legacy"
	legacySince.Digest = "legacy"
	legacyRes, err := h.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &legacySince})
	if err != nil {
		t.Fatal(err)
	}
	assertEmptyChanges(t, "legacy zero cursor with budget records", legacyRes, true)

	// Resync fallback 6: corrupted overall Digest with identical domain digests.
	corruptDigest := removed.State
	corruptDigest.Digest = "corrupted"
	corruptRes, err := h.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &corruptDigest})
	if err != nil {
		t.Fatal(err)
	}
	assertEmptyChanges(t, "corrupted overall digest", corruptRes, true)

	// Resync fallback 7: missing history row at since.BudgetCursor (truncated history).
	if _, err := h.SaveEntry(ctx, planning.Entry{
		ID: "after-trunc", Name: "After", Kind: planning.Expense, Frequency: planning.Once,
		StartDate: "2026-02-01", Amount: planning.USDFromCents(1000),
	}, ""); err != nil {
		t.Fatal(err)
	}
	if err := st.Update(ctx, func(w household.Writer) error {
		return w.Delete(storage.K("history", fmt.Sprintf("%020d", removed.State.BudgetCursor)))
	}); err != nil {
		t.Fatal(err)
	}
	truncRes, err := h.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &removed.State})
	if err != nil {
		t.Fatal(err)
	}
	assertEmptyChanges(t, "truncated history cursor", truncRes, true)
}

func TestHouseholdStateChangesHistoryPaginationAndCopyParity(t *testing.T) {
	requireSQLite(t)
	ctx := t.Context()

	// Exercise pagination past the 256-row scan batch size on both memory and sqlite.
	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			var h *planning.Household
			var err error
			if backend == "memory" {
				h, err = planning.WithStore(memory.New())
			} else {
				h, err = planning.Open(ctx, filepath.Join(t.TempDir(), "paged.sqlite"))
			}
			if err != nil {
				t.Fatal(err)
			}
			defer h.Close()

			rev, err := h.SetOpeningCash(ctx, "2026-01-01", planning.USDFromCents(10000), "")
			if err != nil {
				t.Fatal(err)
			}
			start, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}

			// 270 updates to @cash plus one new entry at the end (>256 history rows).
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
			if delta.FullResyncRequired {
				t.Fatalf("expected incremental paginated delta")
			}
			assertStringSlice(t, "paginated domains", delta.ChangedDomains, []string{"budget"})
			assertStringSlice(t, "paginated budget keys", delta.ChangedBudgetKeys, []string{"@cash", "tail-entry"})
			assertStringSlice(t, "paginated removed keys", delta.RemovedBudgetKeys, []string{})
			if delta.State.BudgetCursor != start.BudgetCursor+271 {
				t.Fatalf("BudgetCursor = %d, want %d", delta.State.BudgetCursor, start.BudgetCursor+271)
			}

			repeat, err := h.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &delta.State})
			if err != nil {
				t.Fatal(err)
			}
			assertEmptyChanges(t, "paginated repeat", repeat, false)
		})
	}

	// Verify storage.Copy preserves StateChanges repeat parity cleanly.
	srcPath := filepath.Join(t.TempDir(), "src.sqlite")
	srcH, err := planning.Open(ctx, srcPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := srcH.SetOpeningCash(ctx, "2026-01-01", planning.USDFromCents(99999), ""); err != nil {
		t.Fatal(err)
	}
	beforeCopy, err := srcH.StateChanges(ctx, planning.HouseholdChangesRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if err := srcH.Close(); err != nil {
		t.Fatal(err)
	}

	dstPath := filepath.Join(t.TempDir(), "dst.sqlite")
	if err := storage.Copy(ctx, srcPath, dstPath); err != nil {
		t.Fatal(err)
	}
	dstH, err := planning.Open(ctx, dstPath)
	if err != nil {
		t.Fatal(err)
	}
	defer dstH.Close()

	afterCopy, err := dstH.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &beforeCopy.State})
	if err != nil {
		t.Fatal(err)
	}
	assertEmptyChanges(t, "after storage.Copy", afterCopy, false)
	if !reflect.DeepEqual(afterCopy.State, beforeCopy.State) {
		t.Fatalf("State changed across storage.Copy:\nbefore: %+v\nafter:  %+v", beforeCopy.State, afterCopy.State)
	}
}

func TestHouseholdStateChangesC5MandateAndPreC5LegacyToken(t *testing.T) {
	ctx := t.Context()
	t1 := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 6, 2, 12, 0, 0, 0, time.UTC)
	rev1Payload := `{"cashReserveFloor":{"currency":"USD","amount":"25000.00"},"cashReserveTarget":{"currency":"USD","amount":"40000.00"},"monthlyInvestTarget":{"currency":"USD","amount":"2500.00"},"allocationTargets":[{"assetClass":"bonds","targetBps":3000,"bandBps":500},{"assetClass":"us_equity","targetBps":7000,"bandBps":500}],"maxSingleStockBps":1000,"minUmbrellaCoverageRatioBps":10000,"taxPriorityOrder":["emergency_cash","401k_match","hsa","taxable_brokerage"],"alertMaterialityUsd":{"currency":"USD","amount":"500.00"},"familyPriorities":[]}`

	st := memory.New()
	h, err := planning.WithStore(st)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()

	base, err := h.StateSummary(ctx)
	if err != nil {
		t.Fatal(err)
	}
	preC5 := makePreC5LegacyStateToken(t, base)

	// Empty mandate + authentic pre-C5 token produces zero false diff and zero full resync.
	noop, err := h.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &preC5})
	if err != nil {
		t.Fatal(err)
	}
	assertEmptyChanges(t, "pre-C5 legacy token with empty mandate", noop, false)

	// Persist singleton mandate rev 1 -> emits ["householdMandate"] for both current and pre-C5 tokens.
	envBytes, err := storage.EncodeEnvelope(storage.VersionedEnvelope[json.RawMessage]{
		SchemaVersion: planning.HouseholdMandateSchemaVersion,
		Revision:      "1",
		Status:        storage.EnvelopeStatusActive,
		EffectiveAt:   "2026-06-01",
		RecordedAt:    t1.UTC().Format(time.RFC3339Nano),
		Payload:       json.RawMessage(rev1Payload),
	})
	if err != nil {
		t.Fatal(err)
	}
	curBytes, err := json.Marshal(storage.RevisionRecord{Revision: 1, Envelope: string(envBytes)})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Update(ctx, func(w household.Writer) error {
		return storage.WriteDual(w, storage.DualWriteRequest{
			CurrentCollection:  "v1/householdmandate",
			RevisionCollection: "v1/householdmandaterev",
			EntityParts:        []string{planning.HouseholdMandateDefaultID},
			CurrentValue:       curBytes,
			SchemaVersion:      planning.HouseholdMandateSchemaVersion,
			Revision:           1,
			EffectiveAt:        "2026-06-01",
			RecordedAt:         t1,
			Payload:            json.RawMessage(rev1Payload),
		})
	}); err != nil {
		t.Fatal(err)
	}

	afterCreate, err := h.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &base})
	if err != nil {
		t.Fatal(err)
	}
	if afterCreate.FullResyncRequired {
		t.Fatalf("expected incremental mandate create delta, got fullResyncRequired")
	}
	assertStringSlice(t, "mandate create domains", afterCreate.ChangedDomains, []string{"householdMandate"})

	afterCreateFromPreC5, err := h.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &preC5})
	if err != nil {
		t.Fatal(err)
	}
	if afterCreateFromPreC5.FullResyncRequired {
		t.Fatalf("expected incremental mandate create delta from pre-C5 token, got fullResyncRequired")
	}
	assertStringSlice(t, "mandate create from pre-C5 domains", afterCreateFromPreC5.ChangedDomains, []string{"householdMandate"})

	// Tombstone rev 2 -> emits ["householdMandate"] relative to rev 1 state, and zero false diff relative to pre-C5 empty token.
	if err := st.Update(ctx, func(w household.Writer) error {
		return storage.TombstoneDual(w, storage.DualWriteRequest{
			CurrentCollection:  "v1/householdmandate",
			RevisionCollection: "v1/householdmandaterev",
			EntityParts:        []string{planning.HouseholdMandateDefaultID},
			SchemaVersion:      planning.HouseholdMandateSchemaVersion,
			Revision:           2,
			EffectiveAt:        "2026-06-02",
			RecordedAt:         t2,
		})
	}); err != nil {
		t.Fatal(err)
	}

	afterTombstone, err := h.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &afterCreate.State})
	if err != nil {
		t.Fatal(err)
	}
	if afterTombstone.FullResyncRequired {
		t.Fatalf("expected incremental mandate tombstone delta, got fullResyncRequired")
	}
	assertStringSlice(t, "mandate tombstone domains", afterTombstone.ChangedDomains, []string{"householdMandate"})
}

func TestHouseholdStateChangesC6GovernanceAndPreC6LegacyToken(t *testing.T) {
	ctx := t.Context()

	st := memory.New()
	h, err := planning.WithStore(st)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()

	// Seed a C5 mandate so pre-C6 token carries a non-empty householdMandate digest.
	if _, err := h.SaveHouseholdMandate(ctx, planning.SaveHouseholdMandateRequest{
		EffectiveAt: "2026-06-01",
		Payload: planning.HouseholdMandate{
			CashReserveFloor:    planning.USDFromCents(25_000_00),
			CashReserveTarget:   planning.USDFromCents(40_000_00),
			MonthlyInvestTarget: planning.USDFromCents(2_500_00),
			AllocationTargets: []planning.MandateAllocationTarget{
				{AssetClass: "bonds", TargetBps: 3000, BandBps: 500},
				{AssetClass: "us_equity", TargetBps: 7000, BandBps: 500},
			},
			MaxSingleStockBps:           1000,
			MinUmbrellaCoverageRatioBps: 10000,
			TaxPriorityOrder:            []string{planning.TaxPriorityEmergencyCash},
			AlertMaterialityUSD:         planning.USDFromCents(500_00),
			FamilyPriorities:            []string{},
		},
	}); err != nil {
		t.Fatal(err)
	}

	base, err := h.StateSummary(ctx)
	if err != nil {
		t.Fatal(err)
	}
	preC6 := makePreC6LegacyStateToken(t, base)

	// Empty C6 collections + authentic pre-C6 token -> zero false diffs and zero full resync.
	noop, err := h.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &preC6})
	if err != nil {
		t.Fatal(err)
	}
	assertEmptyChanges(t, "pre-C6 legacy token with empty C6 collections", noop, false)

	// Mutate DecisionRecord via public API -> emits ["decisionRecords"].
	decEnv, err := h.SaveDecisionRecord(ctx, planning.SaveDecisionRecordRequest{
		EffectiveAt: "2026-06-01",
		Payload: planning.DecisionRecord{
			ID:             "dec-2026-01",
			Title:          "Hold cash reserve",
			Status:         planning.DecisionStatusProposed,
			Category:       planning.DecisionCategoryCashReserve,
			SnapshotDigest: base.Digest,
			Summary:        "Keep 6 months of runway",
			Rationale:      "Matches household mandate",
			ApprovedBy:     []string{},
			Alternatives:   []planning.DecisionAlternative{},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	afterDec, err := h.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &base})
	if err != nil {
		t.Fatal(err)
	}
	if afterDec.FullResyncRequired {
		t.Fatalf("expected incremental decisionRecords delta, got fullResyncRequired")
	}
	assertStringSlice(t, "decision create domains", afterDec.ChangedDomains, []string{"decisionRecords"})

	afterDecFromPreC6, err := h.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &preC6})
	if err != nil {
		t.Fatal(err)
	}
	if afterDecFromPreC6.FullResyncRequired {
		t.Fatalf("expected incremental decisionRecords delta from pre-C6 token, got fullResyncRequired")
	}
	assertStringSlice(t, "decision create from pre-C6 domains", afterDecFromPreC6.ChangedDomains, []string{"decisionRecords"})

	// Mutate ExceptionState via public API -> emits ["exceptionStates"] relative to afterDec, and both relative to preC6.
	excEnv, err := h.SaveExceptionState(ctx, planning.SaveExceptionStateRequest{
		EffectiveAt: "2026-06-01",
		Payload: planning.ExceptionState{
			Fingerprint: "opp:cash-reserve/2026",
			Status:      planning.ExceptionStatusAcknowledged,
			Note:        "Reviewed at monthly check-in",
			UpdatedBy:   "alex",
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	afterExc, err := h.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &afterDec.State})
	if err != nil {
		t.Fatal(err)
	}
	if afterExc.FullResyncRequired {
		t.Fatalf("expected incremental exceptionStates delta, got fullResyncRequired")
	}
	assertStringSlice(t, "exception create domains", afterExc.ChangedDomains, []string{"exceptionStates"})

	// Archive both -> emits both domains relative to afterExc, and zero false diff relative to preC6!
	if _, err := h.ArchiveDecisionRecord(ctx, planning.ArchiveDecisionRecordRequest{
		ID:               "dec-2026-01",
		EffectiveAt:      "2026-06-02",
		ExpectedRevision: decEnv.Revision,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.ArchiveExceptionState(ctx, planning.ArchiveExceptionStateRequest{
		Fingerprint:      "opp:cash-reserve/2026",
		EffectiveAt:      "2026-06-02",
		ExpectedRevision: excEnv.Revision,
	}); err != nil {
		t.Fatal(err)
	}
	afterArchive, err := h.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &afterExc.State})
	if err != nil {
		t.Fatal(err)
	}
	if afterArchive.FullResyncRequired {
		t.Fatalf("expected incremental archive delta, got fullResyncRequired")
	}
	assertStringSlice(t, "archive C6 domains", afterArchive.ChangedDomains, []string{"decisionRecords", "exceptionStates"})

	afterArchiveFromPreC6, err := h.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &preC6})
	if err != nil {
		t.Fatal(err)
	}
	assertEmptyChanges(t, "pre-C6 token after C6 records archived back to empty", afterArchiveFromPreC6, false)
}

func TestHouseholdChangesC7MonthlyClosesAndPreC7Token(t *testing.T) {
	ctx := t.Context()
	h, err := planning.WithStore(memory.New())
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()

	// Seed opening cash and reconciled months 2026-05 / 2026-06 plus a C6 DecisionRecord
	// so pre-C7 token carries non-empty Budget and C6 digests and both months are ready to close.
	if _, err := h.SetOpeningCash(ctx, "2026-05-01", planning.USDFromCents(100000), ""); err != nil {
		t.Fatalf("SetOpeningCash: %v", err)
	}
	if _, err := h.ReconcileMonth(ctx, "2026-05", planning.USDFromCents(100000), ""); err != nil {
		t.Fatalf("ReconcileMonth(2026-05): %v", err)
	}
	if _, err := h.ReconcileMonth(ctx, "2026-06", planning.USDFromCents(100000), ""); err != nil {
		t.Fatalf("ReconcileMonth(2026-06): %v", err)
	}
	baseBeforeDec, err := h.StateSummary(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.SaveDecisionRecord(ctx, planning.SaveDecisionRecordRequest{
		EffectiveAt: "2026-06-01",
		Payload: planning.DecisionRecord{
			ID:             "dec-2026-c7",
			Title:          "Adopt monthly close cadence",
			Status:         planning.DecisionStatusProposed,
			Category:       planning.DecisionCategoryCashReserve,
			SnapshotDigest: baseBeforeDec.Digest,
			Summary:        "Close books monthly after statement reconciliation",
			Rationale:      "Preserve immutable net worth snapshots",
			ApprovedBy:     []string{},
			Alternatives:   []planning.DecisionAlternative{},
		},
	}); err != nil {
		t.Fatal(err)
	}

	base, err := h.StateSummary(ctx)
	if err != nil {
		t.Fatal(err)
	}
	preC7 := makePreC7LegacyStateToken(t, base)

	// Empty v1/monthlyclose + authentic pre-C7 (C6) token -> zero false diffs and zero full resync.
	noop, err := h.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &preC7})
	if err != nil {
		t.Fatal(err)
	}
	assertEmptyChanges(t, "pre-C7 legacy token with empty monthlyCloses", noop, false)

	// Commit a real MonthlyClose via public API -> emits ["monthlyCloses"] relative to both base and pre-C7 token.
	if _, err := h.CloseMonth(ctx, planning.CloseMonthRequest{
		Month: "2026-05",
		AsOf:  "2026-06-01",
	}); err != nil {
		t.Fatalf("CloseMonth(2026-05): %v", err)
	}
	afterMay, err := h.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &base})
	if err != nil {
		t.Fatal(err)
	}
	if afterMay.FullResyncRequired {
		t.Fatalf("expected incremental monthlyCloses delta, got fullResyncRequired")
	}
	assertStringSlice(t, "monthly close domains", afterMay.ChangedDomains, []string{"monthlyCloses"})
	if afterMay.State.MonthlyCloses.Count != 1 {
		t.Fatalf("monthlyCloses count = %d, want 1", afterMay.State.MonthlyCloses.Count)
	}

	afterMayFromPreC7, err := h.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &preC7})
	if err != nil {
		t.Fatal(err)
	}
	if afterMayFromPreC7.FullResyncRequired {
		t.Fatalf("expected incremental monthlyCloses delta from pre-C7 token, got fullResyncRequired")
	}
	assertStringSlice(t, "monthly close from pre-C7 domains", afterMayFromPreC7.ChangedDomains, []string{"monthlyCloses"})

	// Closing a second month emits ["monthlyCloses"] relative to afterMay.State with Count=2.
	if _, err := h.CloseMonth(ctx, planning.CloseMonthRequest{
		Month: "2026-06",
		AsOf:  "2026-07-01",
	}); err != nil {
		t.Fatalf("CloseMonth(2026-06): %v", err)
	}
	afterJun, err := h.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &afterMay.State})
	if err != nil {
		t.Fatal(err)
	}
	if afterJun.FullResyncRequired {
		t.Fatalf("expected incremental second monthlyCloses delta, got fullResyncRequired")
	}
	assertStringSlice(t, "second monthly close domains", afterJun.ChangedDomains, []string{"monthlyCloses"})
	if afterJun.State.MonthlyCloses.Count != 2 {
		t.Fatalf("monthlyCloses count = %d, want 2", afterJun.State.MonthlyCloses.Count)
	}
}

func TestHouseholdChangesA1DomainsAndPreA1TokenCompatibility(t *testing.T) {
	ctx := t.Context()
	rawStore := memory.New()
	h, err := planning.WithStore(rawStore)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()

	// Seed a realistic C7 household with an existing MonthlyClose so MonthlyCloses is non-empty.
	if _, err := h.SetOpeningCash(ctx, "2026-05-01", planning.USDFromCents(100000), ""); err != nil {
		t.Fatalf("SetOpeningCash: %v", err)
	}
	if _, err := h.SaveManualPosting(ctx, planning.ManualPostingRequest{
		ID:          "may-opening-chk",
		Destination: "checking-1",
		Date:        "2026-05-15",
		Amount:      planning.USDFromCents(-10000),
		Payee:       "Market",
		Category:    "groceries",
	}); err != nil {
		t.Fatalf("SaveManualPosting: %v", err)
	}
	openingCash := planning.USDFromCents(100000)
	bankClose := planning.USDFromCents(90000)
	if _, err := h.FinishBankReconciliation(ctx, planning.BankReconciliationRequest{
		Destination: "checking-1",
		Date:        "2026-05-31",
		Opening:     &planning.DatedCash{Date: "2026-05-01", Amount: openingCash},
		BankClose:   &bankClose,
	}); err != nil {
		t.Fatalf("FinishBankReconciliation: %v", err)
	}
	if _, err := h.ReconcileMonth(ctx, "2026-05", planning.USDFromCents(90000), ""); err != nil {
		t.Fatalf("ReconcileMonth(2026-05): %v", err)
	}
	if _, err := h.CloseMonth(ctx, planning.CloseMonthRequest{
		Month: "2026-05",
		AsOf:  "2026-06-01",
	}); err != nil {
		t.Fatalf("CloseMonth(2026-05): %v", err)
	}

	base, err := h.StateSummary(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if base.MonthlyCloses.Count != 1 {
		t.Fatalf("expected MonthlyCloses.Count = 1, got %d", base.MonthlyCloses.Count)
	}
	preA1 := makePreA1LegacyStateToken(t, base)

	// 1. Authentic pre-A1 C7 token with non-empty MonthlyCloses and empty A1 domains -> zero false diffs.
	noop, err := h.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &preA1})
	if err != nil {
		t.Fatal(err)
	}
	assertEmptyChanges(t, "pre-A1 C7 token with empty A1 domains", noop, false)

	// 2. Tampered pre-A1 C7 token fails safe to fullResyncRequired=true.
	tampered := preA1
	tampered.Digest = "ffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff"
	tamperedRes, err := h.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &tampered})
	if err != nil {
		t.Fatal(err)
	}
	assertEmptyChanges(t, "tampered pre-A1 token", tamperedRes, true)

	// 3. SaveDataSource via public API emits ["dataSources"] relative to both base and pre-A1 token.
	if _, err := h.SaveDataSource(ctx, planning.SaveDataSourceRequest{
		EffectiveAt: "2026-06-01",
		Payload: planning.DataSource{
			ID:               "agg-checking",
			Name:             "Checking Aggregator",
			Kind:             planning.DataSourceKindAggregator,
			ProviderLabel:    "simplefin",
			SupportedDomains: []planning.DataSourceDomain{planning.DataSourceDomainTransactions, planning.DataSourceDomainBalances},
			ValuationPolicy:  planning.ValuationPolicyObserved,
			Bindings: []planning.AccountSourceBinding{{
				TargetRef:         "bank:checking-1",
				ExternalAccountID: "ext-chk-1",
				BankAccountKind:   planning.BankAccountKindDeposit,
				BankID:            "BANK-1",
				SupportedDomains:  []planning.DataSourceDomain{planning.DataSourceDomainTransactions, planning.DataSourceDomainBalances},
				DomainAuthority: map[planning.DataSourceDomain]int{
					planning.DataSourceDomainTransactions: 20,
					planning.DataSourceDomainBalances:     20,
				},
			}},
		},
	}); err != nil {
		t.Fatalf("SaveDataSource: %v", err)
	}
	afterDS, err := h.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &base})
	if err != nil {
		t.Fatal(err)
	}
	if afterDS.FullResyncRequired {
		t.Fatalf("expected incremental dataSources delta, got fullResyncRequired")
	}
	assertStringSlice(t, "SaveDataSource domains", afterDS.ChangedDomains, []string{"dataSources"})
	if afterDS.State.DataSources.Count != 1 {
		t.Fatalf("dataSources count = %d, want 1", afterDS.State.DataSources.Count)
	}
	afterDSFromPreA1, err := h.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &preA1})
	if err != nil {
		t.Fatal(err)
	}
	if afterDSFromPreA1.FullResyncRequired {
		t.Fatalf("expected incremental dataSources delta from pre-A1 token, got fullResyncRequired")
	}
	assertStringSlice(t, "SaveDataSource from pre-A1 domains", afterDSFromPreA1.ChangedDomains, []string{"dataSources"})

	// 4. Persisting a SyncCoverage record emits ONLY ["syncCoverages"].
	scTime := time.Date(2026, 6, 5, 10, 0, 0, 0, time.UTC)
	scPayload := json.RawMessage(`{"id":"agg-checking|transactions|bank:checking-1","sourceId":"agg-checking","domain":"transactions","targetRef":"bank:checking-1","status":"no_activity","coveredFrom":"2026-06-01","coveredThrough":"2026-06-05","lastSyncedAt":"2026-06-05T10:00:00Z"}`)
	scEnv, err := storage.EncodeEnvelope(storage.VersionedEnvelope[json.RawMessage]{
		SchemaVersion: planning.SyncCoverageSchemaVersion,
		Revision:      "1",
		Status:        storage.EnvelopeStatusActive,
		EffectiveAt:   "2026-06-05",
		RecordedAt:    scTime.Format(time.RFC3339Nano),
		Payload:       scPayload,
	})
	if err != nil {
		t.Fatal(err)
	}
	scCur, err := json.Marshal(storage.RevisionRecord{Revision: 1, Envelope: string(scEnv)})
	if err != nil {
		t.Fatal(err)
	}
	if err := rawStore.Update(ctx, func(w household.Writer) error {
		return storage.WriteDual(w, storage.DualWriteRequest{
			CurrentCollection:  "v1/synccoverage",
			RevisionCollection: "v1/synccoveragerev",
			EntityParts:        []string{"agg-checking|transactions|bank:checking-1"},
			CurrentValue:       scCur,
			SchemaVersion:      planning.SyncCoverageSchemaVersion,
			Revision:           1,
			EffectiveAt:        "2026-06-05",
			RecordedAt:         scTime,
			Payload:            scPayload,
		})
	}); err != nil {
		t.Fatalf("WriteDual(synccoverage): %v", err)
	}
	afterSC, err := h.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &afterDS.State})
	if err != nil {
		t.Fatal(err)
	}
	if afterSC.FullResyncRequired {
		t.Fatalf("expected incremental syncCoverages delta, got fullResyncRequired")
	}
	assertStringSlice(t, "SyncCoverage domains", afterSC.ChangedDomains, []string{"syncCoverages"})
	if afterSC.State.SyncCoverages.Count != 1 {
		t.Fatalf("syncCoverages count = %d, want 1", afterSC.State.SyncCoverages.Count)
	}

	// 5. IngestNormalizedBatch with a pending bank transaction emits ONLY ["sourceRecords"]
	// (strictly segregated from canonical bank register until posted).
	if _, err := h.IngestNormalizedBatch(ctx, planning.IngestNormalizedBatchRequest{
		SourceID:    "agg-checking",
		ImportedAt:  "2026-06-10T12:05:00Z",
		EffectiveAt: "2026-06-10",
		BankTransactions: []planning.NormalizedBankTransaction{{
			ExternalRecordID: "ext-pend-01",
			TargetRef:        "bank:checking-1",
			Status:           planning.SourceRecordStatePending,
			EffectiveDate:    "2026-06-10",
			AuthorizedDate:   "2026-06-10",
			Amount:           planning.USDFromCents(-4500),
			Payee:            "Corner Bakery",
			BankKind:         "POS",
			ObservedAt:       "2026-06-10T12:00:00Z",
		}},
	}); err != nil {
		t.Fatalf("IngestNormalizedBatch(pending): %v", err)
	}
	afterSR, err := h.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &afterSC.State})
	if err != nil {
		t.Fatal(err)
	}
	if afterSR.FullResyncRequired {
		t.Fatalf("expected incremental sourceRecords delta, got fullResyncRequired")
	}
	assertStringSlice(t, "pending ingest domains", afterSR.ChangedDomains, []string{"sourceRecords"})
	if afterSR.State.SourceRecords.Count != 1 {
		t.Fatalf("sourceRecords count = %d, want 1", afterSR.State.SourceRecords.Count)
	}

	// 6. From pre-A1 token, all 3 A1 domains appear cleanly in canonical sorted order.
	allFromPreA1, err := h.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &preA1})
	if err != nil {
		t.Fatal(err)
	}
	if allFromPreA1.FullResyncRequired {
		t.Fatalf("expected incremental delta from pre-A1 token across all 3 A1 domains, got fullResyncRequired")
	}
	assertStringSlice(t, "all A1 domains from pre-A1", allFromPreA1.ChangedDomains, []string{"dataSources", "sourceRecords", "syncCoverages"})
}

func makeSubsetCapabilityStateToken(t *testing.T, state planning.HouseholdState, omit ...string) planning.HouseholdState {
	t.Helper()
	omitted := map[string]bool{}
	for _, name := range omit {
		omitted[name] = true
	}
	ordered := []struct {
		name   string
		digest string
	}{
		{"budget", state.Budget.Digest},
		{"bank", state.Bank.Digest},
		{"envelopes", state.Envelopes.Digest},
		{"loans", state.Loans.Digest},
		{"scenarios", state.Scenarios.Digest},
		{"accounts", state.Accounts.Digest},
		{"quotes", state.Quotes.Digest},
		{"currency", state.Currency.Digest},
		{"reference", state.Reference.Digest},
		{"reviews", state.Reviews.Digest},
		{"householdEntities", state.HouseholdEntities.Digest},
		{"estateInstruments", state.EstateInstruments.Digest},
		{"ownershipEdges", state.OwnershipEdges.Digest},
		{"documents", state.Documents.Digest},
		{"advisors", state.Advisors.Digest},
		{"otherAssets", state.OtherAssets.Digest},
		{"insurancePolicies", state.InsurancePolicies.Digest},
		{"householdMandate", state.HouseholdMandate.Digest},
		{"changeProposals", state.ChangeProposals.Digest},
		{"decisionRecords", state.DecisionRecords.Digest},
		{"exceptionStates", state.ExceptionStates.Digest},
		{"monthlyCloses", state.MonthlyCloses.Digest},
		{"dataSources", state.DataSources.Digest},
		{"syncCoverages", state.SyncCoverages.Digest},
		{"sourceRecords", state.SourceRecords.Digest},
		{"householdGoals", state.HouseholdGoals.Digest},
		{"householdLifeEvents", state.HouseholdLifeEvents.Digest},
		{"baselinePlans", state.BaselinePlans.Digest},
		{"taxYearPositions", state.TaxYearPositions.Digest},
		{"privateBusinessK1s", state.PrivateBusinessK1s.Digest},
		{"evidenceRefs", state.EvidenceRefs.Digest},
		{"extractionIntakes", state.ExtractionIntakes.Digest},
		{"closePolicy", state.ClosePolicy.Digest},
		{"standingAuthorizations", state.StandingAuthorizations.Digest},
		{"standingAuthUsages", state.StandingAuthUsages.Digest},
	}
	overall := sha256.New()
	for _, d := range ordered {
		if omitted[d.name] {
			continue
		}
		fmt.Fprintf(overall, "%s=%s\n", d.name, d.digest)
	}
	raw, err := json.Marshal(state)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	for name := range omitted {
		delete(m, name)
	}
	m["digest"] = hex.EncodeToString(overall.Sum(nil))
	tokenRaw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	var token planning.HouseholdState
	if err := json.Unmarshal(tokenRaw, &token); err != nil {
		t.Fatal(err)
	}
	return token
}

func flipFirstHexChar(t *testing.T, digest string) string {
	t.Helper()
	if len(digest) == 0 {
		t.Fatal("cannot flip empty digest")
	}
	b := []byte(digest)
	if b[0] == 'a' {
		b[0] = 'b'
	} else {
		b[0] = 'a'
	}
	return string(b)
}

func TestHouseholdChangesDescriptorCompatibilityAndTamperBoundaries(t *testing.T) {
	ctx := t.Context()

	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			var h *planning.Household
			var err error
			if backend == "memory" {
				h, err = planning.WithStore(memory.New())
			} else {
				requireSQLite(t)
				h, err = planning.Open(ctx, filepath.Join(t.TempDir(), "descriptor-compat.sqlite"))
			}
			if err != nil {
				t.Fatal(err)
			}
			defer h.Close()

			// 1. Empty household: zeroed base Budget without cursor advance fails closed,
			// and 1-char digest flip fails closed.
			emptyState, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}
			zeroedBaseEmpty := emptyState
			zeroedBaseEmpty.Budget = planning.DomainState{}
			res, err := h.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &zeroedBaseEmpty})
			if err != nil {
				t.Fatal(err)
			}
			assertEmptyChanges(t, "empty household zeroed base budget without cursor advance", res, true)

			flippedEmpty := emptyState
			flippedEmpty.Digest = flipFirstHexChar(t, emptyState.Digest)
			res, err = h.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &flippedEmpty})
			if err != nil {
				t.Fatal(err)
			}
			assertEmptyChanges(t, "empty household 1-char digest flip", res, true)

			// 2. Seed base domains (budget, bank, reconciled month) while all 8 optional domains remain empty.
			if _, err := h.SetOpeningCash(ctx, "2026-05-01", planning.USDFromCents(100000), ""); err != nil {
				t.Fatalf("SetOpeningCash: %v", err)
			}
			if _, err := h.SaveManualPosting(ctx, planning.ManualPostingRequest{
				ID:          "chk-1",
				Destination: "checking-1",
				Date:        "2026-05-15",
				Amount:      planning.USDFromCents(-10000),
				Payee:       "Corner Market",
				Category:    "groceries",
			}); err != nil {
				t.Fatalf("SaveManualPosting: %v", err)
			}
			openingCash := planning.USDFromCents(100000)
			bankClose := planning.USDFromCents(90000)
			if _, err := h.FinishBankReconciliation(ctx, planning.BankReconciliationRequest{
				Destination: "checking-1",
				Date:        "2026-05-31",
				Opening:     &planning.DatedCash{Date: "2026-05-01", Amount: openingCash},
				BankClose:   &bankClose,
			}); err != nil {
				t.Fatalf("FinishBankReconciliation: %v", err)
			}
			if _, err := h.ReconcileMonth(ctx, "2026-05", planning.USDFromCents(90000), ""); err != nil {
				t.Fatalf("ReconcileMonth: %v", err)
			}

			baseState, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}

			// Authentic pre-C5, pre-C6, pre-C7, pre-A1, pre-C10, pre-C11 tokens all return FullResyncRequired: false, ChangedDomains: [].
			legacyTokens := []struct {
				name  string
				token planning.HouseholdState
			}{
				{"pre-C5", makePreC5LegacyStateToken(t, baseState)},
				{"pre-C6", makePreC6LegacyStateToken(t, baseState)},
				{"pre-C7", makePreC7LegacyStateToken(t, baseState)},
				{"pre-A1", makePreA1LegacyStateToken(t, baseState)},
				{"pre-C10", makePreC10LegacyStateToken(t, baseState)},
				{"pre-C11", makePreC11LegacyStateToken(t, baseState)},
				{"pre-C11-evidence", makePreC11EvidenceLegacyStateToken(t, baseState)},
			}
			for _, tc := range legacyTokens {
				got, err := h.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &tc.token})
				if err != nil {
					t.Fatalf("%s: %v", tc.name, err)
				}
				assertEmptyChanges(t, "authentic "+tc.name+" token on base household", got, false)

				flipped := tc.token
				flipped.Digest = flipFirstHexChar(t, tc.token.Digest)
				bad, err := h.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &flipped})
				if err != nil {
					t.Fatalf("%s flipped: %v", tc.name, err)
				}
				assertEmptyChanges(t, "1-char flipped "+tc.name+" token", bad, true)
			}

			// 3. Populate DataSources while MonthlyCloses (and HouseholdMandate/C6) remain empty.
			if _, err := h.SaveDataSource(ctx, planning.SaveDataSourceRequest{
				EffectiveAt: "2026-06-01",
				Payload: planning.DataSource{
					ID:               "agg-checking",
					Name:             "Checking Aggregator",
					Kind:             planning.DataSourceKindAggregator,
					ProviderLabel:    "simplefin",
					SupportedDomains: []planning.DataSourceDomain{planning.DataSourceDomainTransactions},
					ValuationPolicy:  planning.ValuationPolicyObserved,
					Bindings: []planning.AccountSourceBinding{{
						TargetRef:         "bank:checking-1",
						ExternalAccountID: "ext-chk-1",
						BankAccountKind:   planning.BankAccountKindDeposit,
						BankID:            "BANK-1",
						SupportedDomains:  []planning.DataSourceDomain{planning.DataSourceDomainTransactions},
						DomainAuthority:   map[planning.DataSourceDomain]int{planning.DataSourceDomainTransactions: 20},
					}},
				},
			}); err != nil {
				t.Fatalf("SaveDataSource: %v", err)
			}
			withDataSource, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if withDataSource.DataSources.Count != 1 || withDataSource.MonthlyCloses.Count != 0 {
				t.Fatalf("unexpected state counts: dataSources=%d monthlyCloses=%d",
					withDataSource.DataSources.Count, withDataSource.MonthlyCloses.Count)
			}

			// Synthetic out-of-order capability token: MonthlyCloses (and HouseholdMandate) zeroed
			// while DataSources is populated -> FullResyncRequired: false, ChangedDomains: [].
			outOfOrderToken := makeSubsetCapabilityStateToken(t, withDataSource, "monthlyCloses", "householdMandate")
			gotOutOfOrder, err := h.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &outOfOrderToken})
			if err != nil {
				t.Fatal(err)
			}
			assertEmptyChanges(t, "out-of-order token (monthlyCloses+householdMandate zeroed, dataSources populated)", gotOutOfOrder, false)

			// 1-char digest flip on the out-of-order token fails closed -> FullResyncRequired: true.
			flippedOutOfOrder := outOfOrderToken
			flippedOutOfOrder.Digest = flipFirstHexChar(t, outOfOrderToken.Digest)
			gotFlippedOOO, err := h.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &flippedOutOfOrder})
			if err != nil {
				t.Fatal(err)
			}
			assertEmptyChanges(t, "1-char flipped out-of-order token", gotFlippedOOO, true)

			// Mutate Currency -> out-of-order token emits ONLY ["currency"] without full resync.
			if _, err := h.SetReportingCurrency(ctx, planning.ReportingCurrency{Currency: "EUR"}); err != nil {
				t.Fatalf("SetReportingCurrency: %v", err)
			}
			afterCurrencyOOO, err := h.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &outOfOrderToken})
			if err != nil {
				t.Fatal(err)
			}
			if afterCurrencyOOO.FullResyncRequired {
				t.Fatalf("expected incremental currency delta from out-of-order token")
			}
			assertStringSlice(t, "out-of-order currency mutation", afterCurrencyOOO.ChangedDomains, []string{"currency"})

			// 4. Populate HouseholdMandate and verify tampered pre-C5 digest with populated HouseholdMandate fails closed.
			if _, err := h.SaveHouseholdMandate(ctx, planning.SaveHouseholdMandateRequest{
				EffectiveAt: "2026-06-01",
				Payload: planning.HouseholdMandate{
					CashReserveFloor:    planning.USDFromCents(25_000_00),
					CashReserveTarget:   planning.USDFromCents(40_000_00),
					MonthlyInvestTarget: planning.USDFromCents(2_500_00),
					AllocationTargets: []planning.MandateAllocationTarget{
						{AssetClass: "bonds", TargetBps: 3000, BandBps: 500},
						{AssetClass: "us_equity", TargetBps: 7000, BandBps: 500},
					},
					MaxSingleStockBps:           1000,
					MinUmbrellaCoverageRatioBps: 10000,
					TaxPriorityOrder:            []string{planning.TaxPriorityEmergencyCash},
					AlertMaterialityUSD:         planning.USDFromCents(500_00),
					FamilyPriorities:            []string{},
				},
			}); err != nil {
				t.Fatalf("SaveHouseholdMandate: %v", err)
			}
			withMandate, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if withMandate.HouseholdMandate.Count != 1 {
				t.Fatalf("expected HouseholdMandate.Count == 1, got %d", withMandate.HouseholdMandate.Count)
			}

			// Tampered token: pre-C5 digest paired with populated HouseholdMandate -> FullResyncRequired: true.
			preC5ForPopulated := makePreC5LegacyStateToken(t, withMandate)
			tamperedPreC5WithMandate := withMandate
			tamperedPreC5WithMandate.Digest = preC5ForPopulated.Digest
			res, err = h.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &tamperedPreC5WithMandate})
			if err != nil {
				t.Fatal(err)
			}
			assertEmptyChanges(t, "pre-C5 digest with populated HouseholdMandate", res, true)

			// Out-of-order token created before mandate & currency now emits exact incremental domains.
			afterMandateOOO, err := h.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &outOfOrderToken})
			if err != nil {
				t.Fatal(err)
			}
			if afterMandateOOO.FullResyncRequired {
				t.Fatalf("expected incremental delta from out-of-order token after mandate write")
			}
			assertStringSlice(t, "out-of-order after currency+mandate", afterMandateOOO.ChangedDomains, []string{"currency", "householdMandate"})

			// 5. Close 2026-05 so now.MonthlyCloses.Count == 1.
			if _, err := h.CloseMonth(ctx, planning.CloseMonthRequest{Month: "2026-05", AsOf: "2026-06-01"}); err != nil {
				t.Fatalf("CloseMonth: %v", err)
			}
			withClose, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if withClose.MonthlyCloses.Count != 1 {
				t.Fatalf("expected MonthlyCloses.Count == 1, got %d", withClose.MonthlyCloses.Count)
			}

			// Zeroed optional MonthlyCloses while now.MonthlyCloses.Count == 1 reports
			// ChangedDomains: ["monthlyCloses"] without silently skipping non-empty optional domains.
			zeroedMonthlyCloseToken := makeSubsetCapabilityStateToken(t, withClose, "monthlyCloses")
			res, err = h.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &zeroedMonthlyCloseToken})
			if err != nil {
				t.Fatal(err)
			}
			if res.FullResyncRequired {
				t.Fatalf("zeroed optional MonthlyCloses with count=1: expected incremental delta, got fullResyncRequired")
			}
			assertStringSlice(t, "zeroed optional MonthlyCloses with count=1", res.ChangedDomains, []string{"monthlyCloses"})

			// Zeroed base Budget without cursor advance fails closed -> FullResyncRequired: true.
			zeroedBasePopulated := withClose
			zeroedBasePopulated.Budget = planning.DomainState{}
			res, err = h.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &zeroedBasePopulated})
			if err != nil {
				t.Fatal(err)
			}
			assertEmptyChanges(t, "populated household zeroed base budget without cursor advance", res, true)

			// Tampered non-empty token digest mismatch (1-char flip and arbitrary hex mismatch) -> FullResyncRequired: true.
			flippedPopulated := withClose
			flippedPopulated.Digest = flipFirstHexChar(t, withClose.Digest)
			res, err = h.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &flippedPopulated})
			if err != nil {
				t.Fatal(err)
			}
			assertEmptyChanges(t, "populated household 1-char digest flip", res, true)

			mismatchedPopulated := withClose
			mismatchedPopulated.Digest = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
			res, err = h.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &mismatchedPopulated})
			if err != nil {
				t.Fatal(err)
			}
			assertEmptyChanges(t, "populated household tampered non-empty digest mismatch", res, true)

			// 6. C10 out-of-order capability token: populate HouseholdGoal while omitting
			// monthlyCloses and dataSources on a fresh store -> reconciles cleanly, while
			// forged token omitting a non-optional base domain (budget) fails closed.
			var hC10 *planning.Household
			if backend == "memory" {
				hC10, err = planning.WithStore(memory.New())
			} else {
				hC10, err = planning.Open(ctx, filepath.Join(t.TempDir(), "c10-ooo.sqlite"))
			}
			if err != nil {
				t.Fatal(err)
			}
			defer hC10.Close()

			if _, err := hC10.SaveHouseholdGoal(ctx, planning.SaveHouseholdGoalRequest{
				EffectiveAt: "2026-07-01",
				Payload: planning.HouseholdGoal{
					ID:                "goal-retire",
					Name:              "Retirement Target",
					Category:          planning.GoalCategoryRetirement,
					Status:            planning.GoalStatusActive,
					Priority:          planning.GoalPriorityEssential,
					Cadence:           planning.GoalCadenceOneTime,
					TargetAmount:      planning.KnownBalance(planning.USDFromCents(1_500_000_00)),
					TargetAmountBasis: planning.GoalTargetBasisNominal,
					TargetDate:        "2045-01-01",
					Flexibility: planning.GoalFlexibility{
						AmountFlexibility: planning.GoalAmountFlexibilityFixed,
						TimingFlexibility: planning.GoalTimingFlexibilityFixed,
					},
					OwnerEntityIDs:       []string{},
					BeneficiaryEntityIDs: []string{},
					FundingSources:       []planning.GoalFundingSource{},
					DependsOnGoalIDs:     []string{},
				},
			}); err != nil {
				t.Fatalf("SaveHouseholdGoal: %v", err)
			}
			withGoal, err := hC10.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if withGoal.HouseholdGoals.Count != 1 {
				t.Fatalf("expected HouseholdGoals.Count == 1, got %d", withGoal.HouseholdGoals.Count)
			}

			c10OutOfOrder := makeSubsetCapabilityStateToken(t, withGoal, "monthlyCloses", "dataSources")
			gotC10OOO, err := hC10.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &c10OutOfOrder})
			if err != nil {
				t.Fatal(err)
			}
			assertEmptyChanges(t, "C10 out-of-order token (householdGoals populated, monthlyCloses+dataSources omitted)", gotC10OOO, false)

			flippedC10OOO := c10OutOfOrder
			flippedC10OOO.Digest = flipFirstHexChar(t, c10OutOfOrder.Digest)
			gotFlippedC10OOO, err := hC10.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &flippedC10OOO})
			if err != nil {
				t.Fatal(err)
			}
			assertEmptyChanges(t, "1-char flipped C10 out-of-order token", gotFlippedC10OOO, true)

			forgedMissingBase := makeSubsetCapabilityStateToken(t, withGoal, "budget")
			gotForgedMissingBase, err := hC10.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &forgedMissingBase})
			if err != nil {
				t.Fatal(err)
			}
			assertEmptyChanges(t, "forged token omitting non-optional base domain budget", gotForgedMissingBase, true)

			// 7. C11 out-of-order capability token and incremental delta tracking for TaxYearPositions and PrivateBusinessK1s.
			var hC11 *planning.Household
			if backend == "memory" {
				hC11, err = planning.WithStore(memory.New())
			} else {
				hC11, err = planning.Open(ctx, filepath.Join(t.TempDir(), "c11-ooo.sqlite"))
			}
			if err != nil {
				t.Fatal(err)
			}
			defer hC11.Close()

			bizVal := planning.USDFromCents(250_000_00)
			if _, err := hC11.SaveOtherAsset(ctx, planning.SaveOtherAssetRequest{
				EffectiveAt: "2026-01-15",
				Payload: planning.OtherAsset{
					ID:           "biz-ooo",
					Kind:         planning.OtherAssetPrivateBusiness,
					Name:         "OutOfOrder LLC",
					ValuationUSD: &bizVal,
					ValuedAsOf:   "2026-01-15",
				},
			}); err != nil {
				t.Fatalf("SaveOtherAsset(C11): %v", err)
			}
			beforeTax, err := hC11.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}
			preC11Token := makePreC11LegacyStateToken(t, beforeTax)

			if _, err := hC11.SaveTaxYearPosition(ctx, planning.SaveTaxYearPositionRequest{
				EffectiveAt: "2026-04-15",
				Payload: planning.TaxYearPosition{
					TaxYear:      2026,
					FilingStatus: planning.TaxYearFilingStatusMarriedJoint,
				},
			}); err != nil {
				t.Fatalf("SaveTaxYearPosition(C11): %v", err)
			}
			afterTYP, err := hC11.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &beforeTax})
			if err != nil {
				t.Fatal(err)
			}
			if afterTYP.FullResyncRequired {
				t.Fatalf("expected incremental taxYearPositions delta, got fullResyncRequired")
			}
			assertStringSlice(t, "SaveTaxYearPosition domains", afterTYP.ChangedDomains, []string{"taxYearPositions"})

			if _, err := hC11.SavePrivateBusinessK1(ctx, planning.SavePrivateBusinessK1Request{
				EffectiveAt: "2026-04-15",
				Payload: planning.PrivateBusinessK1{
					ID:           "k1-ooo-2026",
					AssetID:      "biz-ooo",
					TaxYear:      2026,
					EntityForm:   planning.PrivateBusinessK1EntityFormPartnership1065,
					Status:       planning.PrivateBusinessK1StatusFinal,
					ActivityType: planning.PrivateBusinessK1ActivityNonPassive,
				},
			}); err != nil {
				t.Fatalf("SavePrivateBusinessK1(C11): %v", err)
			}
			afterK1, err := hC11.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &afterTYP.State})
			if err != nil {
				t.Fatal(err)
			}
			if afterK1.FullResyncRequired {
				t.Fatalf("expected incremental privateBusinessK1s delta, got fullResyncRequired")
			}
			assertStringSlice(t, "SavePrivateBusinessK1 domains", afterK1.ChangedDomains, []string{"privateBusinessK1s"})

			// Pre-C11 token reports both C11 domains in sorted order without full resync.
			fromPreC11, err := hC11.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &preC11Token})
			if err != nil {
				t.Fatal(err)
			}
			if fromPreC11.FullResyncRequired {
				t.Fatalf("pre-C11 token after C11 writes: got fullResyncRequired")
			}
			assertStringSlice(t, "pre-C11 token after C11 writes", fromPreC11.ChangedDomains, []string{"privateBusinessK1s", "taxYearPositions"})

			// Synthetic out-of-order token with C11 populated while C10 + monthlyCloses omitted reconciles cleanly.
			c11OutOfOrder := makeSubsetCapabilityStateToken(t, afterK1.State, "monthlyCloses", "householdGoals", "baselinePlans")
			gotC11OOO, err := hC11.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &c11OutOfOrder})
			if err != nil {
				t.Fatal(err)
			}
			assertEmptyChanges(t, "C11 out-of-order token (C11 populated, C10+monthlyCloses omitted)", gotC11OOO, false)

			flippedC11OOO := c11OutOfOrder
			flippedC11OOO.Digest = flipFirstHexChar(t, c11OutOfOrder.Digest)
			gotFlippedC11OOO, err := hC11.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &flippedC11OOO})
			if err != nil {
				t.Fatal(err)
			}
			assertEmptyChanges(t, "1-char flipped C11 out-of-order token", gotFlippedC11OOO, true)

			// 8. C11 evidenceRefs and extractionIntakes pre-C11 compatibility, out-of-order subset tokens,
			// combined budget + C11 writes, and fail-closed tamper/negative-count/missing-base rejection.
			var stC11Ev household.Store
			if backend == "memory" {
				stC11Ev = memory.New()
			} else {
				stC11Ev, err = storage.OpenStore(ctx, filepath.Join(t.TempDir(), "c11-evidence-ooo.sqlite"))
				if err != nil {
					t.Fatal(err)
				}
			}
			hC11Ev, err := planning.WithStore(stC11Ev)
			if err != nil {
				stC11Ev.Close()
				t.Fatal(err)
			}
			defer hC11Ev.Close()

			beforeEv, err := hC11Ev.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}
			preC11EvToken := makePreC11EvidenceLegacyStateToken(t, beforeEv)
			preC10EvToken := makePreC10LegacyStateToken(t, beforeEv)

			writeEvRow := func(curCol, revCol, key string, rev int64, rawPayload string) {
				t.Helper()
				ts := time.Date(2026, 7, 1, 12, 0, 0, 0, time.UTC)
				envBytes, err := storage.EncodeEnvelope(storage.VersionedEnvelope[json.RawMessage]{
					SchemaVersion: 1,
					Revision:      strconv.FormatInt(rev, 10),
					Status:        storage.EnvelopeStatusActive,
					EffectiveAt:   "2026-07-01",
					RecordedAt:    ts.Format(time.RFC3339Nano),
					Payload:       json.RawMessage(rawPayload),
				})
				if err != nil {
					t.Fatal(err)
				}
				curBytes, err := json.Marshal(storage.RevisionRecord{Revision: rev, Envelope: string(envBytes)})
				if err != nil {
					t.Fatal(err)
				}
				if err := stC11Ev.Update(ctx, func(w household.Writer) error {
					return storage.WriteDual(w, storage.DualWriteRequest{
						CurrentCollection:  curCol,
						RevisionCollection: revCol,
						EntityParts:        []string{key},
						CurrentValue:       curBytes,
						SchemaVersion:      1,
						Revision:           rev,
						EffectiveAt:        "2026-07-01",
						RecordedAt:         ts,
						Payload:            json.RawMessage(rawPayload),
					})
				}); err != nil {
					t.Fatalf("WriteDual(%s): %v", curCol, err)
				}
			}

			// Write evidenceRef -> exact ["evidenceRefs"] delta from both current and pre-C11 tokens.
			writeEvRow(planning.EvidenceRefCollection, planning.EvidenceRefRevisionCollection, "ev-ooo-1", 1,
				`{"id":"ev-ooo-1","targetRef":"policy:term-20y","fieldPath":"/coverageAmount","value":{"kind":"usd","usd":{"currency":"USD","amount":"1000000.00"}},"documentRefId":"doc-1","documentSha256":"0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef","effectiveDate":"2026-07-01","observedAt":"2026-07-01T12:00:00Z","extractionMethod":"ocr_extraction","qualityState":"unverified_extraction","verificationStatus":"unverified"}`)
			afterEv1, err := hC11Ev.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &beforeEv})
			if err != nil {
				t.Fatal(err)
			}
			if afterEv1.FullResyncRequired {
				t.Fatalf("expected incremental evidenceRefs delta, got fullResyncRequired")
			}
			assertStringSlice(t, "write evidenceRef domains", afterEv1.ChangedDomains, []string{"evidenceRefs"})

			fromPreC11Ev1, err := hC11Ev.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &preC11EvToken})
			if err != nil {
				t.Fatal(err)
			}
			if fromPreC11Ev1.FullResyncRequired {
				t.Fatalf("pre-C11-evidence token after evidenceRef write: got fullResyncRequired")
			}
			assertStringSlice(t, "pre-C11-evidence after evidenceRef write", fromPreC11Ev1.ChangedDomains, []string{"evidenceRefs"})

			// Write extractionIntake -> exact ["extractionIntakes"] incremental, and ["evidenceRefs", "extractionIntakes"] from pre-C11/pre-C10 tokens.
			writeEvRow(planning.ExtractionIntakeCollection, planning.ExtractionIntakeRevisionCollection, "intake-ooo-1", 1,
				`{"id":"intake-ooo-1","documentRefId":"doc-1","documentSha256":"0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef","documentProfile":"insurance_policy","extractionMethod":"ocr_extraction","extractionAgent":"local-ocr-v1","completeness":"complete","contentDigest":"fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210","extractedEvidenceIds":["ev-ooo-1"],"unextractedFields":[],"conflictCount":0,"warnings":[],"observedAt":"2026-07-01T12:00:00Z"}`)
			afterIn1, err := hC11Ev.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &afterEv1.State})
			if err != nil {
				t.Fatal(err)
			}
			if afterIn1.FullResyncRequired {
				t.Fatalf("expected incremental extractionIntakes delta, got fullResyncRequired")
			}
			assertStringSlice(t, "write extractionIntake domains", afterIn1.ChangedDomains, []string{"extractionIntakes"})

			for _, tc := range []struct {
				name  string
				token planning.HouseholdState
			}{
				{"pre-C11-evidence", preC11EvToken},
				{"pre-C10-b0387de", preC10EvToken},
			} {
				bothRes, err := hC11Ev.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &tc.token})
				if err != nil {
					t.Fatal(err)
				}
				if bothRes.FullResyncRequired {
					t.Fatalf("%s token after both C11 writes: got fullResyncRequired", tc.name)
				}
				assertStringSlice(t, tc.name+" after both C11 writes", bothRes.ChangedDomains, []string{"evidenceRefs", "extractionIntakes"})
			}

			// Out-of-order subset token with C11 evidence populated while monthlyCloses + taxYearPositions omitted reconciles cleanly.
			evOutOfOrder := makeSubsetCapabilityStateToken(t, afterIn1.State, "monthlyCloses", "taxYearPositions")
			gotEvOOO, err := hC11Ev.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &evOutOfOrder})
			if err != nil {
				t.Fatal(err)
			}
			assertEmptyChanges(t, "C11 evidence out-of-order token (evidence populated, monthlyCloses+taxYearPositions omitted)", gotEvOOO, false)

			// Combined budget + C11 evidence write emits exact sorted ["budget", "evidenceRefs", "extractionIntakes"] from pre-C11 token.
			if _, err := hC11Ev.SetOpeningCash(ctx, "2026-07-01", planning.USDFromCents(1007), ""); err != nil {
				t.Fatalf("SetOpeningCash(C11 evidence): %v", err)
			}
			combinedEv, err := hC11Ev.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &preC11EvToken})
			if err != nil {
				t.Fatal(err)
			}
			if combinedEv.FullResyncRequired {
				t.Fatalf("combined budget + C11 evidence write from pre-C11 token: got fullResyncRequired")
			}
			assertStringSlice(t, "combined budget + C11 evidence domains", combinedEv.ChangedDomains, []string{"budget", "evidenceRefs", "extractionIntakes"})
			assertStringSlice(t, "combined budget + C11 evidence budget keys", combinedEv.ChangedBudgetKeys, []string{"@cash"})

			// Fail-closed checks: 1-char flipped digest, negative count, and missing non-optional base domain.
			flippedEvOOO := evOutOfOrder
			flippedEvOOO.Digest = flipFirstHexChar(t, evOutOfOrder.Digest)
			gotFlippedEvOOO, err := hC11Ev.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &flippedEvOOO})
			if err != nil {
				t.Fatal(err)
			}
			assertEmptyChanges(t, "1-char flipped C11 evidence out-of-order token", gotFlippedEvOOO, true)

			negEvCount := afterIn1.State
			negEvCount.EvidenceRefs.Count = -1
			gotNegEv, err := hC11Ev.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &negEvCount})
			if err != nil {
				t.Fatal(err)
			}
			assertEmptyChanges(t, "negative evidenceRefs count token", gotNegEv, true)

			missingBaseEv := makeSubsetCapabilityStateToken(t, afterIn1.State, "budget")
			gotMissingBaseEv, err := hC11Ev.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &missingBaseEv})
			if err != nil {
				t.Fatal(err)
			}
			assertEmptyChanges(t, "missing non-optional base budget domain with C11 evidence", gotMissingBaseEv, true)
		})
	}
}

func TestHouseholdChangesPairedValidAndCorruptedTokensAfterWrites(t *testing.T) {
	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			ctx := t.Context()
			var h *planning.Household
			var err error
			if backend == "memory" {
				h, err = planning.WithStore(memory.New())
			} else {
				requireSQLite(t)
				h, err = planning.Open(ctx, filepath.Join(t.TempDir(), "paired-writes.sqlite"))
			}
			if err != nil {
				t.Fatal(err)
			}
			defer h.Close()

			// Seed initial base household with reconciled month so MonthlyCloses can be exercised later.
			if _, err := h.SetOpeningCash(ctx, "2026-05-01", planning.USDFromCents(100000), ""); err != nil {
				t.Fatalf("SetOpeningCash: %v", err)
			}
			if _, err := h.SaveManualPosting(ctx, planning.ManualPostingRequest{
				ID:          "chk-pair-1",
				Destination: "checking-1",
				Date:        "2026-05-15",
				Amount:      planning.USDFromCents(-10000),
				Payee:       "Corner Market",
				Category:    "groceries",
			}); err != nil {
				t.Fatalf("SaveManualPosting: %v", err)
			}
			openingCash := planning.USDFromCents(100000)
			bankClose := planning.USDFromCents(90000)
			if _, err := h.FinishBankReconciliation(ctx, planning.BankReconciliationRequest{
				Destination: "checking-1",
				Date:        "2026-05-31",
				Opening:     &planning.DatedCash{Date: "2026-05-01", Amount: openingCash},
				BankClose:   &bankClose,
			}); err != nil {
				t.Fatalf("FinishBankReconciliation: %v", err)
			}
			if _, err := h.ReconcileMonth(ctx, "2026-05", planning.USDFromCents(90000), ""); err != nil {
				t.Fatalf("ReconcileMonth: %v", err)
			}

			beforeCurrency, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}

			// Capture authentic legacy tokens prior to a real reporting-currency write.
			legacyBeforeCurrency := []struct {
				name  string
				token planning.HouseholdState
			}{
				{"pre-C5", makePreC5LegacyStateToken(t, beforeCurrency)},
				{"pre-C6", makePreC6LegacyStateToken(t, beforeCurrency)},
				{"pre-C7", makePreC7LegacyStateToken(t, beforeCurrency)},
				{"pre-A1", makePreA1LegacyStateToken(t, beforeCurrency)},
			}

			// 1. Real base-domain write: change reporting currency USD -> EUR.
			if _, err := h.SetReportingCurrency(ctx, planning.ReportingCurrency{Currency: "EUR"}); err != nil {
				t.Fatalf("SetReportingCurrency(EUR): %v", err)
			}

			// Paired current-schema check: valid stale snapshot gets incremental ["currency"],
			// while 1-char checksum error, domain-digest tamper, omitted base domain, or negative count
			// fails closed to fullResyncRequired=true with empty deltas.
			validRes, err := h.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &beforeCurrency})
			if err != nil {
				t.Fatal(err)
			}
			if validRes.FullResyncRequired {
				t.Fatalf("valid stale snapshot after currency write: got fullResyncRequired=true")
			}
			assertStringSlice(t, "valid stale snapshot after currency write", validRes.ChangedDomains, []string{"currency"})

			flippedDigest := beforeCurrency
			flippedDigest.Digest = flipFirstHexChar(t, beforeCurrency.Digest)
			corruptRes, err := h.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &flippedDigest})
			if err != nil {
				t.Fatal(err)
			}
			assertEmptyChanges(t, "1-char flipped snapshot after currency write", corruptRes, true)

			flippedDomain := beforeCurrency
			flippedDomain.Currency.Digest = flipFirstHexChar(t, beforeCurrency.Currency.Digest)
			corruptDomainRes, err := h.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &flippedDomain})
			if err != nil {
				t.Fatal(err)
			}
			assertEmptyChanges(t, "1-char flipped domain digest after currency write", corruptDomainRes, true)

			forgedMissingBase := makeSubsetCapabilityStateToken(t, beforeCurrency, "currency")
			forgedBaseRes, err := h.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &forgedMissingBase})
			if err != nil {
				t.Fatal(err)
			}
			assertEmptyChanges(t, "forged snapshot omitting base currency domain after currency write", forgedBaseRes, true)

			negCount := beforeCurrency
			negCount.Currency.Count = -1
			negCountRes, err := h.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &negCount})
			if err != nil {
				t.Fatal(err)
			}
			assertEmptyChanges(t, "negative domain count after currency write", negCountRes, true)

			// Paired legacy-token checks across the same real currency write.
			for _, tc := range legacyBeforeCurrency {
				validLegacy, err := h.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &tc.token})
				if err != nil {
					t.Fatalf("valid %s after currency write: %v", tc.name, err)
				}
				if validLegacy.FullResyncRequired {
					t.Fatalf("valid %s after currency write: got fullResyncRequired=true", tc.name)
				}
				assertStringSlice(t, "valid "+tc.name+" after currency write", validLegacy.ChangedDomains, []string{"currency"})

				badLegacy := tc.token
				badLegacy.Digest = flipFirstHexChar(t, tc.token.Digest)
				badRes, err := h.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &badLegacy})
				if err != nil {
					t.Fatalf("corrupted %s after currency write: %v", tc.name, err)
				}
				assertEmptyChanges(t, "1-char flipped "+tc.name+" after currency write", badRes, true)
			}

			// 2. Real budget write (advancing BudgetCursor): valid token gets incremental ["budget"] + ["@cash"],
			// while 1-char checksum flip and forged omitted base Budget fail closed with empty budget keys.
			beforeBudget, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := h.SaveEntry(ctx, planning.Entry{
				ID: "pair-bill", Name: "Utilities", Kind: planning.Expense, Frequency: planning.Monthly,
				StartDate: "2026-06-01", Amount: planning.USDFromCents(12500),
			}, ""); err != nil {
				t.Fatalf("SaveEntry: %v", err)
			}

			validBudget, err := h.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &beforeBudget})
			if err != nil {
				t.Fatal(err)
			}
			if validBudget.FullResyncRequired {
				t.Fatalf("valid stale snapshot after budget write: got fullResyncRequired=true")
			}
			assertStringSlice(t, "valid stale snapshot budget domains", validBudget.ChangedDomains, []string{"budget"})
			assertStringSlice(t, "valid stale snapshot budget keys", validBudget.ChangedBudgetKeys, []string{"pair-bill"})

			corruptBudget := beforeBudget
			corruptBudget.Digest = flipFirstHexChar(t, beforeBudget.Digest)
			corruptBudgetRes, err := h.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &corruptBudget})
			if err != nil {
				t.Fatal(err)
			}
			assertEmptyChanges(t, "1-char flipped snapshot after budget write", corruptBudgetRes, true)

			forgedMissingBudget := makeSubsetCapabilityStateToken(t, beforeBudget, "budget")
			forgedBudgetRes, err := h.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &forgedMissingBudget})
			if err != nil {
				t.Fatal(err)
			}
			assertEmptyChanges(t, "forged snapshot omitting base budget after budget cursor advance", forgedBudgetRes, true)

			// 3. Real optional-domain write (DataSources) + synthetic out-of-order token paired checks.
			if _, err := h.SaveDataSource(ctx, planning.SaveDataSourceRequest{
				EffectiveAt: "2026-06-01",
				Payload: planning.DataSource{
					ID:               "agg-pair",
					Name:             "Checking Aggregator",
					Kind:             planning.DataSourceKindAggregator,
					ProviderLabel:    "simplefin",
					SupportedDomains: []planning.DataSourceDomain{planning.DataSourceDomainTransactions},
					ValuationPolicy:  planning.ValuationPolicyObserved,
					Bindings: []planning.AccountSourceBinding{{
						TargetRef:         "bank:checking-1",
						ExternalAccountID: "ext-pair-1",
						BankAccountKind:   planning.BankAccountKindDeposit,
						BankID:            "BANK-1",
						SupportedDomains:  []planning.DataSourceDomain{planning.DataSourceDomainTransactions},
						DomainAuthority:   map[planning.DataSourceDomain]int{planning.DataSourceDomainTransactions: 20},
					}},
				},
			}); err != nil {
				t.Fatalf("SaveDataSource: %v", err)
			}

			// Authentic legacy tokens from before currency + budget + dataSources emit all 3 changed domains;
			// corrupted copies fail closed with empty deltas.
			for _, tc := range legacyBeforeCurrency {
				validLegacy, err := h.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &tc.token})
				if err != nil {
					t.Fatalf("valid %s after multi-domain writes: %v", tc.name, err)
				}
				if validLegacy.FullResyncRequired {
					t.Fatalf("valid %s after multi-domain writes: got fullResyncRequired=true", tc.name)
				}
				assertStringSlice(t, "valid "+tc.name+" after multi-domain writes", validLegacy.ChangedDomains, []string{"budget", "currency", "dataSources"})
				assertStringSlice(t, "valid "+tc.name+" budget keys", validLegacy.ChangedBudgetKeys, []string{"pair-bill"})

				badLegacy := tc.token
				badLegacy.Digest = flipFirstHexChar(t, tc.token.Digest)
				badRes, err := h.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &badLegacy})
				if err != nil {
					t.Fatalf("corrupted %s after multi-domain writes: %v", tc.name, err)
				}
				assertEmptyChanges(t, "1-char flipped "+tc.name+" after multi-domain writes", badRes, true)
			}

			withDataSource, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}
			outOfOrder := makeSubsetCapabilityStateToken(t, withDataSource, "monthlyCloses", "householdMandate")
			corruptedOOO := outOfOrder
			corruptedOOO.Digest = flipFirstHexChar(t, outOfOrder.Digest)

			// Real writes after out-of-order token capture: currency + mandate + monthly close.
			if _, err := h.SetReportingCurrency(ctx, planning.ReportingCurrency{Currency: "GBP"}); err != nil {
				t.Fatalf("SetReportingCurrency(GBP): %v", err)
			}
			if _, err := h.SaveHouseholdMandate(ctx, planning.SaveHouseholdMandateRequest{
				EffectiveAt: "2026-06-01",
				Payload: planning.HouseholdMandate{
					CashReserveFloor:    planning.USDFromCents(25_000_00),
					CashReserveTarget:   planning.USDFromCents(40_000_00),
					MonthlyInvestTarget: planning.USDFromCents(2_500_00),
					AllocationTargets: []planning.MandateAllocationTarget{
						{AssetClass: "bonds", TargetBps: 3000, BandBps: 500},
						{AssetClass: "us_equity", TargetBps: 7000, BandBps: 500},
					},
					MaxSingleStockBps:           1000,
					MinUmbrellaCoverageRatioBps: 10000,
					TaxPriorityOrder:            []string{planning.TaxPriorityEmergencyCash},
					AlertMaterialityUSD:         planning.USDFromCents(500_00),
					FamilyPriorities:            []string{},
				},
			}); err != nil {
				t.Fatalf("SaveHouseholdMandate: %v", err)
			}
			if _, err := h.CloseMonth(ctx, planning.CloseMonthRequest{Month: "2026-05", AsOf: "2026-06-01"}); err != nil {
				t.Fatalf("CloseMonth: %v", err)
			}

			validOOO, err := h.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &outOfOrder})
			if err != nil {
				t.Fatal(err)
			}
			if validOOO.FullResyncRequired {
				t.Fatalf("valid stale out-of-order token after writes: got fullResyncRequired=true")
			}
			assertStringSlice(t, "valid stale out-of-order token after writes", validOOO.ChangedDomains, []string{"currency", "householdMandate", "monthlyCloses"})

			badOOORes, err := h.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &corruptedOOO})
			if err != nil {
				t.Fatal(err)
			}
			assertEmptyChanges(t, "1-char flipped out-of-order token after writes", badOOORes, true)

			// Paired check on zeroed optional MonthlyCloses while now.MonthlyCloses.Count == 1:
			// valid omitted-monthlyCloses token reports ["monthlyCloses"]; 1-char flip and
			// malformed non-zero-count/empty-digest optional domain fail closed.
			afterClose, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}
			validZeroedClose := makeSubsetCapabilityStateToken(t, afterClose, "monthlyCloses")
			validZeroedCloseRes, err := h.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &validZeroedClose})
			if err != nil {
				t.Fatal(err)
			}
			if validZeroedCloseRes.FullResyncRequired {
				t.Fatalf("valid zeroed monthlyCloses token: got fullResyncRequired=true")
			}
			assertStringSlice(t, "valid zeroed monthlyCloses token", validZeroedCloseRes.ChangedDomains, []string{"monthlyCloses"})

			badZeroedClose := validZeroedClose
			badZeroedClose.Digest = flipFirstHexChar(t, validZeroedClose.Digest)
			badZeroedCloseRes, err := h.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &badZeroedClose})
			if err != nil {
				t.Fatal(err)
			}
			assertEmptyChanges(t, "1-char flipped zeroed monthlyCloses token", badZeroedCloseRes, true)

			malformedOptional := validZeroedClose
			malformedOptional.MonthlyCloses = planning.DomainState{Count: 1, Digest: ""}
			malformedOptionalRes, err := h.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &malformedOptional})
			if err != nil {
				t.Fatal(err)
			}
			assertEmptyChanges(t, "malformed optional domain (count=1, digest empty)", malformedOptionalRes, true)

			// Tampered pre-C5 digest paired with populated HouseholdMandate still fails closed
			// even after a subsequent real currency write.
			tamperedPreC5 := afterClose
			tamperedPreC5.Digest = makePreC5LegacyStateToken(t, afterClose).Digest
			if _, err := h.SetReportingCurrency(ctx, planning.ReportingCurrency{Currency: "CAD"}); err != nil {
				t.Fatalf("SetReportingCurrency(CAD): %v", err)
			}
			tamperedPreC5Res, err := h.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &tamperedPreC5})
			if err != nil {
				t.Fatal(err)
			}
			assertEmptyChanges(t, "tampered pre-C5 digest with populated mandate after currency write", tamperedPreC5Res, true)
		})
	}
}
