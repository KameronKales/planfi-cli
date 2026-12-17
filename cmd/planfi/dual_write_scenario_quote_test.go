package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/internal/storage"
	"github.com/KameronKales/planfi-cli/planning"
)

func TestStoreScenarioQuoteDualWriteThreeBackends(t *testing.T) {
	ctx := t.Context()

	type backendSummary struct {
		records map[string]int64
		state   planning.HouseholdState
	}
	var baseline *backendSummary

	for _, backend := range []string{"memory", "sqlite", "postgres"} {
		t.Run(backend, func(t *testing.T) {
			var st household.Store
			var target string
			var err error
			switch backend {
			case "memory":
				st = memory.New()
			case "sqlite":
				target = filepath.Join(t.TempDir(), "dual-write.sqlite")
				st, err = storage.OpenStore(ctx, target)
				if err != nil && strings.Contains(err.Error(), "SQLite") {
					t.Skip(err)
				}
			case "postgres":
				target = disposablePostgres(t)
				st, err = storage.OpenStore(ctx, target)
			}
			if err != nil {
				t.Fatalf("OpenStore(%s): %v", backend, err)
			}
			h, err := planning.WithStore(st)
			if err != nil {
				st.Close()
				t.Fatalf("WithStore(%s): %v", backend, err)
			}
			defer h.Close()

			// 1. Live scenario create -> edit -> link -> archive lifecycle.
			if _, err := h.SetOpeningCash(ctx, "2026-01-01", planning.USDFromCents(111111), ""); err != nil {
				t.Fatal(err)
			}
			created, err := h.CreateScenario(ctx, "base", testPlan())
			if err != nil || created.Revision != "1" {
				t.Fatalf("CreateScenario: (%+v, %v)", created, err)
			}
			edited, err := h.EditScenario(ctx, "base", created.Revision, "cash.initialValue", planning.USDFromCents(222222))
			if err != nil || edited.Revision != "2" {
				t.Fatalf("EditScenario: (%+v, %v)", edited, err)
			}
			if _, err := h.UseBudgetCash(ctx, planning.BudgetCashRequest{
				Scenario: "base", Revision: edited.Revision, Action: planning.LinkBudgetCash, Month: "opening",
			}); err != nil {
				t.Fatalf("UseBudgetCash: %v", err)
			}
			archived, err := h.ArchiveScenario(ctx, "base", "3")
			if err != nil || !archived.Archived || archived.Revision != "4" {
				t.Fatalf("ArchiveScenario: (%+v, %v)", archived, err)
			}

			// 2. Live Case T-3 quote history + stale rejection rollback.
			p1, err := planning.ParseUnitPrice("250.125")
			if err != nil {
				t.Fatal(err)
			}
			p2, err := planning.ParseUnitPrice("294.75")
			if err != nil {
				t.Fatal(err)
			}
			t1 := time.Date(2025, 12, 31, 21, 0, 0, 0, time.UTC)
			t2 := time.Date(2026, 6, 15, 20, 0, 0, 0, time.UTC)
			tStale := time.Date(2026, 3, 1, 15, 0, 0, 0, time.UTC)
			if _, err := h.SaveQuotes(ctx, []planning.QuoteObservation{{Symbol: "SYNTH-US", Price: p1, AsOf: t1, Source: "synthetic"}}); err != nil {
				t.Fatal(err)
			}
			if _, err := h.SaveQuotes(ctx, []planning.QuoteObservation{{Symbol: "SYNTH-US", Price: p1, AsOf: t1, Source: "synthetic"}}); err != nil {
				t.Fatal(err)
			}
			if _, err := h.SaveQuotes(ctx, []planning.QuoteObservation{{Symbol: "SYNTH-US", Price: p2, AsOf: t2, Source: "synthetic"}}); err != nil {
				t.Fatal(err)
			}
			if _, err := h.SaveQuotes(ctx, []planning.QuoteObservation{
				{Symbol: "ROLLBACK-ME", Price: p1, AsOf: t2, Source: "synthetic"},
				{Symbol: "SYNTH-US", Price: p1, AsOf: tStale, Source: "synthetic"},
			}); !errors.Is(err, planning.ErrInvalidInput) {
				t.Fatalf("expected stale quote rejection, got %v", err)
			}

			// 3. Lazy pre-v13 seeding for unbackfilled scenario and quote on every backend.
			preAsOf := "2025-11-01T12:00:00.000000000Z"
			if err := st.Update(ctx, func(w household.Writer) error {
				if err := storage.Put(w, storage.K("scenario", "pre-v13"), storage.ScenarioHeader{Name: "Pre V13", Revision: 2}); err != nil {
					return err
				}
				if err := storage.Put(w, storage.K("assumption", "pre-v13", "years"), map[string]string{"value": "15"}); err != nil {
					return err
				}
				return storage.Put(w, storage.K("quote", "PRE-V13"), storage.Quote{Price: 123.375, AsOf: &preAsOf, Source: "legacy"})
			}); err != nil {
				t.Fatalf("seed raw pre-v13 rows: %v", err)
			}
			if _, err := h.ArchiveScenario(ctx, "pre-v13", "2"); err != nil {
				t.Fatalf("archive pre-v13 scenario: %v", err)
			}
			if _, err := h.SaveQuotes(ctx, []planning.QuoteObservation{{Symbol: "PRE-V13", Price: p2, AsOf: t2, Source: "live"}}); err != nil {
				t.Fatalf("update pre-v13 quote: %v", err)
			}

			// 4. Verify 0 issues and exact revision counts.
			ver, err := h.Verify(ctx)
			if err != nil || !ver.Valid || len(ver.Issues) != 0 {
				t.Fatalf("Verify(%s) = (%+v, %v), want valid with 0 issues", backend, ver, err)
			}
			if ver.Records["scenario"] != 2 || ver.Records["scenario_revision"] != 6 {
				t.Fatalf("%s scenario records = %+v, want scenario=2 scenario_revision=6", backend, ver.Records)
			}
			if ver.Records["quote"] != 2 || ver.Records["quote_observation"] != 4 {
				t.Fatalf("%s quote records = %+v, want quote=2 quote_observation=4", backend, ver.Records)
			}

			// Verify pre-v13 lazy seed envelopes directly.
			if err := st.View(ctx, func(r household.Reader) error {
				qRows, err := storage.Scan(r, "quote_obs", "PRE-V13")
				if err != nil || len(qRows) != 2 {
					t.Fatalf("PRE-V13 quote_obs = (%d, %v), want 2", len(qRows), err)
				}
				var rec1 storage.RevisionRecord
				if err := json.Unmarshal(qRows[0].Value, &rec1); err != nil {
					return err
				}
				env1, err := storage.DecodeVersioned[storage.Quote]([]byte(rec1.Envelope), 1, nil)
				if err != nil {
					return err
				}
				if env1.Revision != "1" || env1.EffectiveAt != "2025-11-01" || env1.RecordedAt != storage.BackfillRecordedAt || env1.Payload.Price != 123.375 {
					t.Fatalf("PRE-V13 seeded rev 1 = %+v", env1)
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}

			// 5. Copy and HouseholdSnapshot/v1 round-trip parity on file/URL backends.
			if target != "" {
				var snap bytes.Buffer
				if _, err := storage.ExportSnapshot(ctx, target, &snap); err != nil {
					t.Fatalf("ExportSnapshot(%s): %v", backend, err)
				}
				copyPath := filepath.Join(t.TempDir(), "copied.sqlite")
				if err := storage.Copy(ctx, target, copyPath); err != nil {
					t.Fatalf("Copy(%s -> sqlite): %v", backend, err)
				}
				copyVerify, err := storage.VerifyStore(ctx, copyPath)
				if err != nil {
					t.Fatalf("VerifyStore(copy): %v", err)
				}
				if !reflect.DeepEqual(copyVerify.Records, ver.Records) {
					t.Fatalf("Copy records mismatch:\ncopy=%+v\nsrc=%+v", copyVerify.Records, ver.Records)
				}
				snapPath := filepath.Join(t.TempDir(), "snap.sqlite")
				if _, err := storage.ImportSnapshot(ctx, snapPath, bytes.NewReader(snap.Bytes())); err != nil {
					t.Fatalf("ImportSnapshot(sqlite): %v", err)
				}
				snapVerify, err := storage.VerifyStore(ctx, snapPath)
				if err != nil {
					t.Fatalf("VerifyStore(snap): %v", err)
				}
				if !reflect.DeepEqual(snapVerify.Records, ver.Records) {
					t.Fatalf("Snapshot records mismatch:\nsnap=%+v\nsrc=%+v", snapVerify.Records, ver.Records)
				}
			}

			state, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if baseline == nil {
				baseline = &backendSummary{records: ver.Records, state: state}
			} else if !reflect.DeepEqual(ver.Records, baseline.records) {
				t.Fatalf("%s records differ from memory baseline:\ngot=%+v\nwant=%+v", backend, ver.Records, baseline.records)
			}
		})
	}
}
