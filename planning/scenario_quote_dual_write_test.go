package planning_test

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/internal/storage"
	"github.com/KameronKales/planfi-cli/planning"
)

func dualWriteSamplePlan() planning.Plan {
	return planning.Plan{
		Age:                new(40.0),
		RetirementAge:      new(65.0),
		LifeExpectancy:     new(90.0),
		Years:              30,
		DesiredAnnualSpend: new(planning.USDFromCents(3600000)),
		SafeWithdrawalRate: new(0.04),
		InflationRate:      new(0.02),
		Stocks:             planning.Stocks{InitialValue: planning.USDFromCents(2500000)},
		Cash:               &planning.Cash{InitialValue: planning.USDFromCents(500000)},
	}
}

func readScenarioEnvelopes(t *testing.T, store household.Store, id string) []storage.VersionedEnvelope[storage.ScenarioRevisionPayload] {
	t.Helper()
	var out []storage.VersionedEnvelope[storage.ScenarioRevisionPayload]
	if err := store.View(context.Background(), func(r household.Reader) error {
		rows, err := storage.Scan(r, "scenario_rev", id)
		if err != nil {
			return err
		}
		for _, row := range rows {
			var rec storage.RevisionRecord
			if err := json.Unmarshal(row.Value, &rec); err != nil {
				return err
			}
			env, err := storage.DecodeVersioned[storage.ScenarioRevisionPayload]([]byte(rec.Envelope), 1, nil)
			if err != nil {
				return err
			}
			out = append(out, env)
		}
		return nil
	}); err != nil {
		t.Fatalf("read scenario_rev(%q): %v", id, err)
	}
	return out
}

func readQuoteEnvelopes(t *testing.T, store household.Store, symbol string) []storage.VersionedEnvelope[storage.Quote] {
	t.Helper()
	var out []storage.VersionedEnvelope[storage.Quote]
	if err := store.View(context.Background(), func(r household.Reader) error {
		rows, err := storage.Scan(r, "quote_obs", symbol)
		if err != nil {
			return err
		}
		for _, row := range rows {
			var rec storage.RevisionRecord
			if err := json.Unmarshal(row.Value, &rec); err != nil {
				return err
			}
			env, err := storage.DecodeVersioned[storage.Quote]([]byte(rec.Envelope), 1, nil)
			if err != nil {
				return err
			}
			out = append(out, env)
		}
		return nil
	}); err != nil {
		t.Fatalf("read quote_obs(%q): %v", symbol, err)
	}
	return out
}

func TestScenarioDualWriteLifecycleAndLazySeed(t *testing.T) {
	ctx := context.Background()
	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			var st household.Store
			var err error
			if backend == "memory" {
				st = memory.New()
			} else {
				st, err = storage.OpenStore(ctx, filepath.Join(t.TempDir(), "scenario-lifecycle.sqlite"))
				if err != nil {
					if strings.Contains(err.Error(), "SQLite") {
						t.Skip(err)
					}
					t.Fatalf("OpenStore: %v", err)
				}
			}
			h, err := planning.WithStore(st)
			if err != nil {
				st.Close()
				t.Fatalf("WithStore: %v", err)
			}
			defer h.Close()

			if _, err := h.SetOpeningCash(ctx, "2026-01-01", planning.USDFromCents(125000), ""); err != nil {
				t.Fatal(err)
			}
			beforeCreate, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}

			// 1. Create scenario -> rev 1.
			created, err := h.CreateScenario(ctx, "primary", dualWriteSamplePlan())
			if err != nil || created.Revision != "1" {
				t.Fatalf("CreateScenario = (%+v, %v)", created, err)
			}

			// 2. Edit scenario -> rev 2.
			edited, err := h.EditScenario(ctx, "primary", created.Revision, "cash.initialValue", planning.USDFromCents(777777))
			if err != nil || edited.Revision != "2" {
				t.Fatalf("EditScenario = (%+v, %v)", edited, err)
			}

			// Stale revision edit -> ErrRevisionConflict, 0 appended revisions.
			if _, err := h.EditScenario(ctx, "primary", "1", "years", 20); !errors.Is(err, planning.ErrRevisionConflict) {
				t.Fatalf("stale EditScenario err = %v, want ErrRevisionConflict", err)
			}

			// 3. Link budget cash -> rev 3.
			if _, err := h.UseBudgetCash(ctx, planning.BudgetCashRequest{
				Scenario: "primary",
				Revision: edited.Revision,
				Action:   planning.LinkBudgetCash,
				Month:    "opening",
			}); err != nil {
				t.Fatalf("UseBudgetCash link: %v", err)
			}

			// 4. Archive scenario -> rev 4 (keeps row in v1/scenario with archived_at set, status "active").
			archived, err := h.ArchiveScenario(ctx, "primary", "3")
			if err != nil || !archived.Archived || archived.Revision != "4" {
				t.Fatalf("ArchiveScenario = (%+v, %v)", archived, err)
			}

			// Re-archiving or editing an archived scenario fails closed and appends 0 revisions.
			if _, err := h.ArchiveScenario(ctx, "primary", "4"); !errors.Is(err, planning.ErrScenarioNotFound) {
				t.Fatalf("re-archive err = %v, want ErrScenarioNotFound", err)
			}
			if _, err := h.EditScenario(ctx, "primary", "4", "years", 10); !errors.Is(err, planning.ErrScenarioNotFound) {
				t.Fatalf("edit archived err = %v, want ErrScenarioNotFound", err)
			}

			// Public readers preserve archived semantics.
			activeList, err := h.ListScenarios(ctx, false)
			if err != nil || len(activeList) != 0 {
				t.Fatalf("ListScenarios(false) = (%+v, %v), want empty", activeList, err)
			}
			allList, err := h.ListScenarios(ctx, true)
			if err != nil || len(allList) != 1 || allList[0] != archived {
				t.Fatalf("ListScenarios(true) = (%+v, %v), want [%+v]", allList, err, archived)
			}
			gotRec, err := h.GetScenario(ctx, "primary")
			if err != nil || !gotRec.Archived || gotRec.Revision != "4" || gotRec.Plan.Cash.InitialValue.Cents() != 777777 {
				t.Fatalf("GetScenario(primary) = (%+v, %v)", gotRec, err)
			}

			// Inspect v1/scenario_rev lineage.
			envs := readScenarioEnvelopes(t, st, "primary")
			if len(envs) != 4 {
				t.Fatalf("scenario_rev count = %d, want 4", len(envs))
			}
			today := time.Now().UTC().Format("2006-01-02")
			for i, env := range envs {
				if env.SchemaVersion != 1 || env.Status != storage.EnvelopeStatusActive {
					t.Fatalf("rev %d metadata = %+v", i+1, env)
				}
				if env.EffectiveAt != today {
					t.Fatalf("rev %d effectiveAt = %q, want %q", i+1, env.EffectiveAt, today)
				}
			}
			if envs[2].Payload.CashSource == nil || *envs[2].Payload.CashSource != "opening" {
				t.Fatalf("rev 3 cash source = %v, want opening", envs[2].Payload.CashSource)
			}
			if envs[3].Payload.ArchivedAt == nil || len(*envs[3].Payload.ArchivedAt) < 10 {
				t.Fatalf("rev 4 archived_at = %v, want RFC3339 timestamp", envs[3].Payload.ArchivedAt)
			}
			if envs[3].EffectiveAt != (*envs[3].Payload.ArchivedAt)[:10] {
				t.Fatalf("rev 4 effectiveAt = %q, want substr(archived_at,1,10) = %q", envs[3].EffectiveAt, (*envs[3].Payload.ArchivedAt)[:10])
			}

			// 5. Lazy pre-v13 seeding on ArchiveScenario: seed a raw scenario at rev 2 with 0 scenario_rev rows.
			if err := st.Update(ctx, func(w household.Writer) error {
				if err := storage.Put(w, storage.K("scenario", "legacy-arch"), storage.ScenarioHeader{Name: "Legacy Arch", Revision: 2}); err != nil {
					return err
				}
				if err := storage.Put(w, storage.K("assumption", "legacy-arch", "years"), map[string]string{"value": "18"}); err != nil {
					return err
				}
				return storage.Put(w, storage.K("account", "legacy-arch", "cash"), map[string]string{"assumptions": `{"initialValue":2500}`})
			}); err != nil {
				t.Fatalf("seed raw pre-v13 scenario: %v", err)
			}

			archLegacy, err := h.ArchiveScenario(ctx, "legacy-arch", "2")
			if err != nil || !archLegacy.Archived || archLegacy.Revision != "3" {
				t.Fatalf("ArchiveScenario(legacy-arch) = (%+v, %v)", archLegacy, err)
			}
			legacyEnvs := readScenarioEnvelopes(t, st, "legacy-arch")
			if len(legacyEnvs) != 2 {
				t.Fatalf("legacy-arch scenario_rev count = %d, want 2 (lazy seed rev 2 + archive rev 3)", len(legacyEnvs))
			}
			if legacyEnvs[0].Revision != "2" || legacyEnvs[0].RecordedAt != storage.BackfillRecordedAt || legacyEnvs[0].EffectiveAt != storage.BackfillFallbackEffectiveAt || legacyEnvs[0].Payload.ArchivedAt != nil {
				t.Fatalf("legacy-arch seeded rev 2 = %+v", legacyEnvs[0])
			}
			if legacyEnvs[1].Revision != "3" || legacyEnvs[1].Status != storage.EnvelopeStatusActive || legacyEnvs[1].Payload.ArchivedAt == nil || legacyEnvs[1].EffectiveAt != (*legacyEnvs[1].Payload.ArchivedAt)[:10] {
				t.Fatalf("legacy-arch archive rev 3 = %+v", legacyEnvs[1])
			}

			// 6. Household.Verify reports 0 issues and HouseholdChanges reports only "scenarios".
			ver, err := h.Verify(ctx)
			if err != nil || !ver.Valid || len(ver.Issues) != 0 {
				t.Fatalf("Verify = (%+v, %v), want valid with 0 issues", ver, err)
			}
			if ver.Records["scenario"] != 2 || ver.Records["scenario_revision"] != 6 {
				t.Fatalf("Verify records = %+v", ver.Records)
			}
			changes, err := h.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &beforeCreate})
			if err != nil {
				t.Fatal(err)
			}
			if changes.FullResyncRequired || len(changes.ChangedDomains) != 1 || changes.ChangedDomains[0] != "scenarios" {
				t.Fatalf("StateChanges = %+v, want only scenarios domain changed", changes)
			}
		})
	}
}

func TestQuoteDualWriteCaseT3BatchRollbackAndParity(t *testing.T) {
	ctx := context.Background()
	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			var st household.Store
			var err error
			if backend == "memory" {
				st = memory.New()
			} else {
				st, err = storage.OpenStore(ctx, filepath.Join(t.TempDir(), "quotes-t3.sqlite"))
				if err != nil {
					if strings.Contains(err.Error(), "SQLite") {
						t.Skip(err)
					}
					t.Fatalf("OpenStore: %v", err)
				}
			}
			h, err := planning.WithStore(st)
			if err != nil {
				st.Close()
				t.Fatalf("WithStore: %v", err)
			}
			defer h.Close()

			baseline, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}

			p1, err := planning.ParseUnitPrice("250.125")
			if err != nil {
				t.Fatal(err)
			}
			p2, err := planning.ParseUnitPrice("294.75")
			if err != nil {
				t.Fatal(err)
			}
			pOther, err := planning.ParseUnitPrice("99.875")
			if err != nil {
				t.Fatal(err)
			}

			t1 := time.Date(2025, 12, 31, 21, 0, 0, 0, time.UTC)
			t2 := time.Date(2026, 6, 15, 20, 0, 0, 0, time.UTC)
			tStale := time.Date(2026, 3, 1, 15, 0, 0, 0, time.UTC)

			// Case T-3 Rev 1: $250.125 at 2025-12-31T21:00:00Z.
			if _, err := h.SaveQuotes(ctx, []planning.QuoteObservation{{
				Symbol: "SYNTH-US", Price: p1, AsOf: t1, Source: "synthetic",
			}}); err != nil {
				t.Fatalf("SaveQuotes rev 1: %v", err)
			}

			afterRev1, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}

			// Idempotent replay of exact same quote must append 0 revisions and not alter HouseholdState.
			if _, err := h.SaveQuotes(ctx, []planning.QuoteObservation{{
				Symbol: "SYNTH-US", Price: p1, AsOf: t1, Source: "synthetic",
			}}); err != nil {
				t.Fatalf("SaveQuotes idempotent replay: %v", err)
			}
			afterNoop, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if afterNoop.Digest != afterRev1.Digest {
				t.Fatalf("idempotent SaveQuotes changed HouseholdState digest")
			}

			// Case T-3 Rev 2: $294.75 at 2026-06-15T20:00:00Z.
			if _, err := h.SaveQuotes(ctx, []planning.QuoteObservation{{
				Symbol: "SYNTH-US", Price: p2, AsOf: t2, Source: "synthetic",
			}}); err != nil {
				t.Fatalf("SaveQuotes rev 2: %v", err)
			}

			afterRev2, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}

			// Case T-3 Stale batch rejection: valid OTHER-ETF + stale SYNTH-US (2026-03-01) must fail and roll back both.
			if _, err := h.SaveQuotes(ctx, []planning.QuoteObservation{
				{Symbol: "OTHER-ETF", Price: pOther, AsOf: t2, Source: "synthetic"},
				{Symbol: "SYNTH-US", Price: p1, AsOf: tStale, Source: "synthetic"},
			}); !errors.Is(err, planning.ErrInvalidInput) {
				t.Fatalf("stale SaveQuotes batch err = %v, want ErrInvalidInput", err)
			} else if ptr, ok := planning.InputPointer(err); !ok || ptr != "/items/1/asOf" {
				t.Fatalf("stale SaveQuotes pointer = (%q, %v), want /items/1/asOf", ptr, ok)
			}

			afterStale, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if afterStale.Digest != afterRev2.Digest {
				t.Fatalf("rejected stale batch altered HouseholdState digest")
			}

			// Verify exactly 2 revisions for SYNTH-US and 0 for rolled-back OTHER-ETF.
			synthEnvs := readQuoteEnvelopes(t, st, "SYNTH-US")
			if len(synthEnvs) != 2 {
				t.Fatalf("SYNTH-US quote_obs count = %d, want 2", len(synthEnvs))
			}
			if synthEnvs[0].Revision != "1" || synthEnvs[0].EffectiveAt != "2025-12-31" || synthEnvs[0].Payload.Price != 250.125 {
				t.Fatalf("SYNTH-US rev 1 = %+v", synthEnvs[0])
			}
			if synthEnvs[1].Revision != "2" || synthEnvs[1].EffectiveAt != "2026-06-15" || synthEnvs[1].Payload.Price != 294.75 {
				t.Fatalf("SYNTH-US rev 2 = %+v", synthEnvs[1])
			}
			if otherEnvs := readQuoteEnvelopes(t, st, "OTHER-ETF"); len(otherEnvs) != 0 {
				t.Fatalf("rolled-back OTHER-ETF quote_obs count = %d, want 0", len(otherEnvs))
			}

			// Verify 0 integrity issues and HouseholdChanges isolation ("quotes" only).
			ver, err := h.Verify(ctx)
			if err != nil || !ver.Valid || len(ver.Issues) != 0 {
				t.Fatalf("Verify = (%+v, %v), want valid with 0 issues", ver, err)
			}
			if ver.Records["quote"] != 1 || ver.Records["quote_observation"] != 2 {
				t.Fatalf("Verify records = %+v", ver.Records)
			}
			changes, err := h.StateChanges(ctx, planning.HouseholdChangesRequest{Since: &baseline})
			if err != nil {
				t.Fatal(err)
			}
			if changes.FullResyncRequired || len(changes.ChangedDomains) != 1 || changes.ChangedDomains[0] != "quotes" {
				t.Fatalf("StateChanges = %+v, want only quotes domain changed", changes)
			}
		})
	}
}
