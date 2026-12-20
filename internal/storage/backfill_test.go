package storage

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/household/postgres"
)

type countingStore struct {
	household.Store
	views   atomic.Int64
	updates atomic.Int64
}

func (c *countingStore) View(ctx context.Context, fn func(household.Reader) error) error {
	c.views.Add(1)
	return c.Store.View(ctx, fn)
}

func (c *countingStore) Update(ctx context.Context, fn func(household.Writer) error) error {
	c.updates.Add(1)
	return c.Store.Update(ctx, fn)
}

type revisionDumpEntry struct {
	Collection string
	Parts      []string
	Revision   int64
	Envelope   string
}

func dumpAllRevisions(t *testing.T, ctx context.Context, store household.Store) []revisionDumpEntry {
	t.Helper()
	var out []revisionDumpEntry
	revCols := []string{"quote_obs", "scenario_rev", "equitygrant_rev", "realestate_rev", "hsareceipt_rev", "currency_rev"}
	err := store.View(ctx, func(r household.Reader) error {
		for _, col := range revCols {
			if err := walk(r, col, func(row Record) error {
				var rec RevisionRecord
				if err := json.Unmarshal(row.Value, &rec); err != nil {
					return fmt.Errorf("decode %s %v: %w", col, row.Parts, err)
				}
				out = append(out, revisionDumpEntry{
					Collection: col,
					Parts:      cloneStrings(row.Parts),
					Revision:   rec.Revision,
					Envelope:   rec.Envelope,
				})
				return nil
			}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func seedLegacyPreV13Store(t *testing.T, ctx context.Context, store household.Store) {
	t.Helper()
	datedAsOf := "2026-01-31T20:00:00Z"
	badAsOf := "not-a-date"
	cashSource := "2026-01"
	archivedAt := "2025-12-31T00:00:00Z"
	err := store.Update(ctx, func(w household.Writer) error {
		if err := Put(w, K("start", "1"), map[string]any{"since_ms": 1767225600000}); err != nil {
			return err
		}
		if err := Put(w, K("quote", "SYNTH-US"), Quote{Price: 294.75, AsOf: &datedAsOf, Source: "synthetic"}); err != nil {
			return err
		}
		if err := Put(w, K("quote", "SUBCENT"), Quote{Price: 250.125, AsOf: &datedAsOf, Source: "synthetic"}); err != nil {
			return err
		}
		if err := Put(w, K("quote", "WHOLE"), Quote{Price: 80.0, AsOf: nil, Source: "legacy"}); err != nil {
			return err
		}
		if err := Put(w, K("quote", "BADDATE"), Quote{Price: 15.5, AsOf: &badAsOf, Source: "legacy"}); err != nil {
			return err
		}
		if err := Put(w, K("scenario", "base"), ScenarioHeader{Name: "Alder & Birch", Revision: 3, CashSource: &cashSource}); err != nil {
			return err
		}
		if err := Put(w, K("assumption", "base", "years"), assumption{Value: "30"}); err != nil {
			return err
		}
		if err := Put(w, K("assumption", "base", "age"), assumption{Value: "40"}); err != nil {
			return err
		}
		if err := Put(w, K("account", "base", "stocks"), account{Value: `{"annualAppreciationRate":0.05,"initialValue":25000.00}`}); err != nil {
			return err
		}
		if err := Put(w, K("account", "base", "cash"), account{Value: `{"initialValue":5000.00}`}); err != nil {
			return err
		}
		if err := Put(w, K("scenario", "empty-arch"), ScenarioHeader{Name: "Archived Empty", Revision: 5, ArchivedAt: &archivedAt}); err != nil {
			return err
		}
		if err := Put(w, K("equitygrant", "rsu-1"), map[string]any{
			"revision":   2,
			"grant_json": `{"id":"rsu-1","kind":"rsu","employer":"Alder & Co","grantDate":"2025-02-15","totalShares":125.5}`,
		}); err != nil {
			return err
		}
		if err := Put(w, K("equitygrant", "rsu-nodate"), map[string]any{
			"revision":   1,
			"grant_json": `{"id":"rsu-nodate","kind":"rsu","grantDate":"2025-02-29"}`,
		}); err != nil {
			return err
		}
		if err := Put(w, K("realestate", "home-1"), map[string]any{
			"revision":      4,
			"property_json": `{"id":"home-1","name":"Primary & Home","purchaseDate":"2019-06-01"}`,
		}); err != nil {
			return err
		}
		if err := Put(w, K("realestate", "home-nodate"), map[string]any{
			"revision":      1,
			"property_json": `{"id":"home-nodate","kind":"rental"}`,
		}); err != nil {
			return err
		}
		if err := Put(w, K("hsareceipt", "rx-1"), map[string]any{
			"revision":     2,
			"receipt_json": `{"id":"rx-1","serviceDate":"2024-05-10","provider":"Dental & Co","amount":{"currency":"USD","amount":"512.37"}}`,
		}); err != nil {
			return err
		}
		if err := Put(w, K("hsareceipt", "rx-nodate"), map[string]any{
			"revision":     1,
			"receipt_json": `{"id":"rx-nodate"}`,
		}); err != nil {
			return err
		}
		if err := Put(w, K("currency", "settings", "reporting"), map[string]any{"document": `{"currency":"USD"}`}); err != nil {
			return err
		}
		if err := Put(w, K("currency", "rate", "2026-01-31/EUR/USD/src"), map[string]any{"document": `{"date":"2026-01-31","rate":"1.0845"}`}); err != nil {
			return err
		}
		if err := Put(w, K("currency", "posting", "p-1"), map[string]any{"document": `{"date":"2026-02-14","amount":"12.34"}`}); err != nil {
			return err
		}
		if err := Put(w, K("currency", "target", "2026-03/groceries"), map[string]any{"document": `{"month":"2026-03","category":"groceries"}`}); err != nil {
			return err
		}
		if err := Put(w, K("currency", "target", "bad-month"), map[string]any{"document": `{"month":"2026-13","category":"groceries"}`}); err != nil {
			return err
		}
		return Put(w, K("currency", "account", "eur-checking"), map[string]any{"document": `{"date":"2026-01-05","currency":"EUR"}`})
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestBackfillRevisionsByteParityWithSQLite013(t *testing.T) {
	ctx := t.Context()

	mem := memory.New()
	defer mem.Close()
	seedLegacyPreV13Store(t, ctx, mem)

	if err := BackfillRevisions(ctx, mem); err != nil {
		t.Fatalf("BackfillRevisions(memory): %v", err)
	}
	memDump := dumpAllRevisions(t, ctx, mem)
	if len(memDump) != 18 {
		t.Fatalf("expected 18 seeded revisions across 6 domains, got %d", len(memDump))
	}

	// Verify every memory seeded envelope decodes cleanly and passes VerifyReader.
	err := mem.View(ctx, func(r household.Reader) error {
		records, issues, err := VerifyReader(r, Version)
		if err != nil {
			return err
		}
		if len(issues) != 0 {
			return fmt.Errorf("unexpected VerifyReader issues after memory backfill: %+v", issues)
		}
		if records["quote_observation"] != 4 || records["scenario_revision"] != 2 ||
			records["equity_grant_revision"] != 2 || records["real_estate_property_revision"] != 2 ||
			records["hsa_receipt_revision"] != 2 || records["household_currency_revision"] != 6 {
			return fmt.Errorf("unexpected memory backfill counts: %+v", records)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	// Compare byte-for-byte against SQLite v12 -> v13 migration (013.sql).
	if sqliteEnabled {
		path := filepath.Join(t.TempDir(), "parity-v12.sqlite")
		rawDB, err := sql.Open("sqlite", path)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range migrations[:12] {
			if _, err := rawDB.Exec(m); err != nil {
				rawDB.Close()
				t.Fatal(err)
			}
		}
		if _, err := rawDB.Exec(fmt.Sprintf("PRAGMA application_id=%d; PRAGMA user_version=12;", applicationID)); err != nil {
			rawDB.Close()
			t.Fatal(err)
		}
		// Seed exact same pre-v13 rows via sqliteStore adapter before closing and running 013.sql.
		v12Store := &sqliteStore{db: rawDB}
		seedLegacyPreV13Store(t, ctx, v12Store)
		if err := rawDB.Close(); err != nil {
			t.Fatal(err)
		}

		// OpenStore triggers 013.sql upgrade.
		sqlStore, err := OpenStore(ctx, path)
		if err != nil {
			t.Fatalf("OpenStore upgrade v12->v13: %v", err)
		}
		defer sqlStore.Close()

		sqlDump := dumpAllRevisions(t, ctx, sqlStore)
		if len(sqlDump) != len(memDump) {
			t.Fatalf("revision count mismatch: sqlite=%d memory=%d", len(sqlDump), len(memDump))
		}
		for i := range memDump {
			if !reflect.DeepEqual(sqlDump[i], memDump[i]) {
				t.Fatalf("byte-parity mismatch at index %d (%s %v):\nsqlite: %+v\nmemory: %+v",
					i, memDump[i].Collection, memDump[i].Parts, sqlDump[i], memDump[i])
			}
		}
	}

	// Compare byte-for-byte against PostgreSQL when PLANFI_TEST_POSTGRES is set.
	if pgURL := os.Getenv("PLANFI_TEST_POSTGRES"); pgURL != "" {
		pgStore, err := postgres.Open(ctx, pgURL)
		if err != nil {
			t.Fatalf("postgres.Open: %v", err)
		}
		defer pgStore.Close()
		seedLegacyPreV13Store(t, ctx, pgStore)
		if err := BackfillRevisions(ctx, pgStore); err != nil {
			t.Fatalf("BackfillRevisions(postgres): %v", err)
		}
		pgDump := dumpAllRevisions(t, ctx, pgStore)
		if !reflect.DeepEqual(pgDump, memDump) {
			t.Fatalf("byte-parity mismatch between postgres and memory:\npostgres=%+v\nmemory=%+v", pgDump, memDump)
		}
	}
}

func TestBackfillRevisionsIdempotentAndNoWriteLockWhenSeeded(t *testing.T) {
	ctx := t.Context()

	t.Run("empty store takes zero write locks", func(t *testing.T) {
		mem := memory.New()
		defer mem.Close()
		cs := &countingStore{Store: mem}
		if err := BackfillRevisions(ctx, cs); err != nil {
			t.Fatalf("BackfillRevisions(empty): %v", err)
		}
		if cs.views.Load() != 1 || cs.updates.Load() != 0 {
			t.Fatalf("empty store calls = (views=%d, updates=%d), want (1, 0)", cs.views.Load(), cs.updates.Load())
		}
		if err := BackfillRevisions(ctx, ReadOnlyStore(mem)); err != nil {
			t.Fatalf("BackfillRevisions(read-only empty): %v", err)
		}
	})

	t.Run("seeded store is idempotent and takes zero write locks on repeat", func(t *testing.T) {
		mem := memory.New()
		defer mem.Close()
		seedLegacyPreV13Store(t, ctx, mem)
		cs := &countingStore{Store: mem}

		if err := BackfillRevisions(ctx, cs); err != nil {
			t.Fatalf("first BackfillRevisions: %v", err)
		}
		if cs.views.Load() != 1 || cs.updates.Load() != 1 {
			t.Fatalf("first run calls = (views=%d, updates=%d), want (1, 1)", cs.views.Load(), cs.updates.Load())
		}
		firstDump := dumpAllRevisions(t, ctx, mem)

		// Second call must take zero write locks and succeed even on ReadOnlyStore.
		if err := BackfillRevisions(ctx, cs); err != nil {
			t.Fatalf("second BackfillRevisions: %v", err)
		}
		if cs.views.Load() != 2 || cs.updates.Load() != 1 {
			t.Fatalf("second run calls = (views=%d, updates=%d), want (2, 1)", cs.views.Load(), cs.updates.Load())
		}
		if err := BackfillRevisions(ctx, ReadOnlyStore(mem)); err != nil {
			t.Fatalf("BackfillRevisions(read-only seeded): %v", err)
		}

		// Calling BackfillRevisionsTx directly inside Update must also be idempotent.
		if err := mem.Update(ctx, BackfillRevisionsTx); err != nil {
			t.Fatalf("repeat BackfillRevisionsTx: %v", err)
		}
		secondDump := dumpAllRevisions(t, ctx, mem)
		if !reflect.DeepEqual(firstDump, secondDump) {
			t.Fatalf("BackfillRevisions was not idempotent:\nfirst=%+v\nsecond=%+v", firstDump, secondDump)
		}
	})

	t.Run("partially seeded store preserves existing revisions and seeds only missing", func(t *testing.T) {
		mem := memory.New()
		defer mem.Close()
		asOf := "2026-04-01T12:00:00Z"
		customRecAt := time.Date(2026, 4, 1, 12, 0, 0, 0, time.UTC)
		if err := mem.Update(ctx, func(w household.Writer) error {
			// Entity 1 already has revision 2 written via WriteDual.
			q1Val, _ := json.Marshal(Quote{Price: 100.5, AsOf: &asOf, Source: "live"})
			if err := WriteDual(w, DualWriteRequest{
				CurrentCollection:  "v1/quote",
				RevisionCollection: "v1/quote_obs",
				EntityParts:        []string{"ALREADY"},
				CurrentValue:       q1Val,
				SchemaVersion:      1,
				Revision:           2,
				EffectiveAt:        "2026-04-01",
				RecordedAt:         customRecAt,
				Payload:            q1Val,
			}); err != nil {
				return err
			}
			// Entity 2 is unseeded legacy row.
			return Put(w, K("quote", "UNSEEDED"), Quote{Price: 50.0, AsOf: nil, Source: "legacy"})
		}); err != nil {
			t.Fatal(err)
		}

		if err := BackfillRevisions(ctx, mem); err != nil {
			t.Fatalf("BackfillRevisions(partial): %v", err)
		}
		dump := dumpAllRevisions(t, ctx, mem)
		if len(dump) != 2 {
			t.Fatalf("expected 2 quote_obs rows, got %d: %+v", len(dump), dump)
		}
		if dump[0].Parts[0] != "ALREADY" || dump[0].Revision != 2 || !strings.Contains(dump[0].Envelope, `"recordedAt":"2026-04-01T12:00:00Z"`) {
			t.Fatalf("existing revision was overwritten: %+v", dump[0])
		}
		if dump[1].Parts[0] != "UNSEEDED" || dump[1].Revision != 1 || !strings.Contains(dump[1].Envelope, `"recordedAt":"1970-01-01T00:00:00Z"`) {
			t.Fatalf("unseeded entity was not backfilled cleanly: %+v", dump[1])
		}
	})

	t.Run("nil arguments rejected", func(t *testing.T) {
		if err := BackfillRevisions(ctx, nil); err == nil {
			t.Fatal("expected error for nil store")
		}
		if err := BackfillRevisionsTx(nil); err == nil {
			t.Fatal("expected error for nil writer")
		}
	})
}

func makeEnvelopeRecord(t *testing.T, rev int64, envJSON string) []byte {
	t.Helper()
	b, err := json.Marshal(RevisionRecord{Revision: rev, Envelope: envJSON})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestVerifyReaderRevisionEnvelopesAndIntegrity(t *testing.T) {
	ctx := t.Context()

	t.Run("clean active, tombstoned-absent, and future schemaVersion=2 pass with 0 issues", func(t *testing.T) {
		mem := memory.New()
		defer mem.Close()
		if err := mem.Update(ctx, func(w household.Writer) error {
			// Active quote with future schemaVersion=2 (structurally valid envelope).
			if err := Put(w, K("quote", "FUTURE"), Quote{Price: 10.5, Source: "live"}); err != nil {
				return err
			}
			v2Env := `{"schemaVersion":2,"revision":"1","status":"active","effectiveAt":"2026-05-01","recordedAt":"2026-05-01T00:00:00Z","payload":{"price_usd":10.5,"as_of":null,"source":"live"}}`
			if err := w.Put(K("quote_obs", "FUTURE", FormatRevisionKey(1)), makeEnvelopeRecord(t, 1, v2Env)); err != nil {
				return err
			}

			// Tombstoned entity absent from *_current (rev 1 active -> rev 2 tombstoned) for single-part and composite-key collections.
			q1 := `{"schemaVersion":1,"revision":"1","status":"active","effectiveAt":"2025-01-01","recordedAt":"2025-01-01T00:00:00Z","payload":{"price_usd":9,"as_of":null,"source":"legacy"}}`
			q2 := `{"schemaVersion":1,"revision":"2","status":"tombstoned","effectiveAt":"2026-01-01","recordedAt":"2026-01-01T00:00:00Z","payload":null}`
			if err := w.Put(K("quote_obs", "DEL-Q", FormatRevisionKey(1)), makeEnvelopeRecord(t, 1, q1)); err != nil {
				return err
			}
			if err := w.Put(K("quote_obs", "DEL-Q", FormatRevisionKey(2)), makeEnvelopeRecord(t, 2, q2)); err != nil {
				return err
			}

			c1 := `{"schemaVersion":1,"revision":"1","status":"active","effectiveAt":"2025-01-01","recordedAt":"2025-01-01T00:00:00Z","payload":{"date":"2025-01-01","rate":"1.1"}}`
			c2 := `{"schemaVersion":1,"revision":"2","status":"tombstoned","effectiveAt":"2026-01-01","recordedAt":"2026-01-01T00:00:00Z","payload":{}}`
			if err := w.Put(K("currency_rev", "rate", "old-rate", FormatRevisionKey(1)), makeEnvelopeRecord(t, 1, c1)); err != nil {
				return err
			}
			return w.Put(K("currency_rev", "rate", "old-rate", FormatRevisionKey(2)), makeEnvelopeRecord(t, 2, c2))
		}); err != nil {
			t.Fatal(err)
		}

		err := mem.View(ctx, func(r household.Reader) error {
			_, issues, err := VerifyReader(r, Version)
			if err != nil {
				return err
			}
			if len(issues) != 0 {
				return fmt.Errorf("expected 0 issues for valid active/tombstoned/v2 revisions, got %+v", issues)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	})

	t.Run("detects corrupt envelope_json, invalid metadata, revision mismatches, orphan active, and tombstone_current_mismatch", func(t *testing.T) {
		mem := memory.New()
		defer mem.Close()
		if err := mem.Update(ctx, func(w household.Writer) error {
			// 1. Corrupt envelope_json (not valid JSON).
			if err := Put(w, K("quote", "CORRUPT"), Quote{Price: 1, Source: "s"}); err != nil {
				return err
			}
			if err := w.Put(K("quote_obs", "CORRUPT", FormatRevisionKey(1)), makeEnvelopeRecord(t, 1, `{not-json`)); err != nil {
				return err
			}

			// 2. Invalid VersionedEnvelope metadata (bad effectiveAt date).
			if err := Put(w, K("equitygrant", "BAD-META"), map[string]any{"revision": 1, "grant_json": `{"id":"BAD-META"}`}); err != nil {
				return err
			}
			badMeta := `{"schemaVersion":1,"revision":"1","status":"active","effectiveAt":"2026-02-30","recordedAt":"2026-01-01T00:00:00Z","payload":{"id":"BAD-META"}}`
			if err := w.Put(K("equitygrant_rev", "BAD-META", FormatRevisionKey(1)), makeEnvelopeRecord(t, 1, badMeta)); err != nil {
				return err
			}

			// 3. Revision column != revision_key AND envelope.revision != revision_key.
			if err := Put(w, K("realestate", "REV-MISMATCH"), map[string]any{"revision": 1, "property_json": `{"id":"REV-MISMATCH"}`}); err != nil {
				return err
			}
			envRev2 := `{"schemaVersion":1,"revision":"2","status":"active","effectiveAt":"2026-01-01","recordedAt":"2026-01-01T00:00:00Z","payload":{"id":"REV-MISMATCH"}}`
			if err := w.Put(K("realestate_rev", "REV-MISMATCH", FormatRevisionKey(1)), makeEnvelopeRecord(t, 2, envRev2)); err != nil {
				return err
			}

			// 4. Bad revision_key format (not 20 digits).
			if err := Put(w, K("hsareceipt", "BAD-KEY"), map[string]any{"revision": 1, "receipt_json": `{"id":"BAD-KEY"}`}); err != nil {
				return err
			}
			validEnv1 := `{"schemaVersion":1,"revision":"1","status":"active","effectiveAt":"2026-01-01","recordedAt":"2026-01-01T00:00:00Z","payload":{"id":"BAD-KEY"}}`
			if err := w.Put(K("hsareceipt_rev", "BAD-KEY", "1"), makeEnvelopeRecord(t, 1, validEnv1)); err != nil {
				return err
			}

			// 5. Orphan active revision (highest rev active, missing from *_current; rev 1 tombstoned -> rev 2 active).
			tomb1 := `{"schemaVersion":1,"revision":"1","status":"tombstoned","effectiveAt":"2025-01-01","recordedAt":"2025-01-01T00:00:00Z","payload":null}`
			act2 := `{"schemaVersion":1,"revision":"2","status":"active","effectiveAt":"2026-01-01","recordedAt":"2026-01-01T00:00:00Z","payload":{"name":"Ghost","budget_cash_source":null,"archived_at":null,"input":{}}}`
			if err := w.Put(K("scenario_rev", "ghost-scen", FormatRevisionKey(1)), makeEnvelopeRecord(t, 1, tomb1)); err != nil {
				return err
			}
			if err := w.Put(K("scenario_rev", "ghost-scen", FormatRevisionKey(2)), makeEnvelopeRecord(t, 2, act2)); err != nil {
				return err
			}

			// 6. tombstone_current_mismatch (highest rev tombstoned while entity STILL exists in *_current) on composite-key currency_rev.
			if err := Put(w, K("currency", "rate", "still-here"), map[string]any{"document": `{"date":"2026-01-01","rate":"1.05"}`}); err != nil {
				return err
			}
			cAct1 := `{"schemaVersion":1,"revision":"1","status":"active","effectiveAt":"2026-01-01","recordedAt":"2026-01-01T00:00:00Z","payload":{"date":"2026-01-01","rate":"1.05"}}`
			cTomb2 := `{"schemaVersion":1,"revision":"2","status":"tombstoned","effectiveAt":"2026-02-01","recordedAt":"2026-02-01T00:00:00Z","payload":null}`
			if err := w.Put(K("currency_rev", "rate", "still-here", FormatRevisionKey(1)), makeEnvelopeRecord(t, 1, cAct1)); err != nil {
				return err
			}
			return w.Put(K("currency_rev", "rate", "still-here", FormatRevisionKey(2)), makeEnvelopeRecord(t, 2, cTomb2))
		}); err != nil {
			t.Fatal(err)
		}

		var gotIssues []IntegrityIssue
		if err := mem.View(ctx, func(r household.Reader) error {
			var err error
			_, gotIssues, err = VerifyReader(r, Version)
			return err
		}); err != nil {
			t.Fatal(err)
		}

		want := []struct {
			collection string
			code       string
			field      string
			target     string
			targetKey  string
		}{
			{"equity_grant_revision", "invalid_json", "envelope_json", "", ""},
			{"household_currency_revision", "tombstone_current_mismatch", "", "household_currency_record", "rate/still-here"},
			{"hsa_receipt_revision", "invalid_key", "", "", ""},
			{"quote_observation", "invalid_json", "envelope_json", "", ""},
			{"real_estate_property_revision", "invalid_json", "envelope_json", "", ""},
			{"real_estate_property_revision", "invalid_key", "revision", "", ""},
			{"scenario_revision", "orphan_reference", "", "scenario", "ghost-scen"},
		}
		if len(gotIssues) != len(want) {
			t.Fatalf("got %d issues, want %d:\ngot=%+v", len(gotIssues), len(want), gotIssues)
		}
		for i, w := range want {
			g := gotIssues[i]
			if g.Collection != w.collection || g.Code != w.code || g.Field != w.field || g.Target != w.target || g.TargetKey != w.targetKey {
				t.Fatalf("issue[%d] = %+v, want %+v", i, g, w)
			}
		}
	})
}

func TestCopySnapshotVerifyFourWayAndLegacyImportParity(t *testing.T) {
	ctx := t.Context()

	// Seed a Memory store with all 6 backfilled domains PLUS a tombstoned entity absent from *_current.
	srcTarget, srcMem := registerMemoryStore(t)
	seedLegacyPreV13Store(t, ctx, srcMem)
	if err := BackfillRevisions(ctx, srcMem); err != nil {
		t.Fatal(err)
	}
	// Tombstone one entity via TombstoneDual so tombstoned history exercises Copy + Snapshot + Verify 4-way parity.
	if err := srcMem.Update(ctx, func(w household.Writer) error {
		return TombstoneDual(w, DualWriteRequest{
			CurrentCollection:  "v1/quote",
			RevisionCollection: "v1/quote_obs",
			EntityParts:        []string{"BADDATE"},
			SchemaVersion:      1,
			Revision:           2,
			EffectiveAt:        "2026-06-01",
			RecordedAt:         time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC),
		})
	}); err != nil {
		t.Fatal(err)
	}

	srcVerify, err := VerifyStore(ctx, srcTarget)
	if err != nil {
		t.Fatalf("VerifyStore(src): %v", err)
	}
	if len(srcVerify.Records) != 57 {
		t.Fatalf("expected 57 collections in VerifyStore, got %d", len(srcVerify.Records))
	}
	srcDump := dumpAllRevisions(t, ctx, srcMem)

	// 1. Snapshot export -> import into Memory.
	var snapBuf bytes.Buffer
	expReceipt, err := ExportSnapshot(ctx, srcTarget, &snapBuf)
	if err != nil {
		t.Fatalf("ExportSnapshot: %v", err)
	}
	if expReceipt.SchemaVersion != Version || len(expReceipt.Records) != 57 {
		t.Fatalf("unexpected export receipt: %+v", expReceipt)
	}
	memSnapDst, memSnapStore := registerMemoryStore(t)
	if _, err := ImportSnapshot(ctx, memSnapDst, bytes.NewReader(snapBuf.Bytes())); err != nil {
		t.Fatalf("ImportSnapshot(memory): %v", err)
	}
	if dstVer, err := VerifyStore(ctx, memSnapDst); err != nil || !reflect.DeepEqual(dstVer.Records, srcVerify.Records) {
		t.Fatalf("VerifyStore(memSnapDst) mismatch: got=%+v want=%+v err=%v", dstVer.Records, srcVerify.Records, err)
	}
	if !reflect.DeepEqual(dumpAllRevisions(t, ctx, memSnapStore), srcDump) {
		t.Fatal("memory snapshot round-trip revision dump mismatch")
	}

	// 2. storage.Copy Memory -> Memory.
	memCopyDst, memCopyStore := registerMemoryStore(t)
	if err := Copy(ctx, srcTarget, memCopyDst); err != nil {
		t.Fatalf("Copy(mem->mem): %v", err)
	}
	if !reflect.DeepEqual(dumpAllRevisions(t, ctx, memCopyStore), srcDump) {
		t.Fatal("memory copy round-trip revision dump mismatch")
	}

	// 3. SQLite parity (Copy mem->sqlite, Snapshot mem->sqlite, Verify, Copy sqlite->mem).
	if sqliteEnabled {
		sqlCopyPath := filepath.Join(t.TempDir(), "copy.sqlite")
		if err := Copy(ctx, srcTarget, sqlCopyPath); err != nil {
			t.Fatalf("Copy(mem->sqlite): %v", err)
		}
		if sqlVer, err := Verify(ctx, sqlCopyPath); err != nil || !reflect.DeepEqual(sqlVer.Records, srcVerify.Records) {
			t.Fatalf("Verify(sqlCopyPath) mismatch: got=%+v want=%+v err=%v", sqlVer.Records, srcVerify.Records, err)
		}

		sqlSnapPath := filepath.Join(t.TempDir(), "snap.sqlite")
		if _, err := ImportSnapshot(ctx, sqlSnapPath, bytes.NewReader(snapBuf.Bytes())); err != nil {
			t.Fatalf("ImportSnapshot(sqlite): %v", err)
		}
		sqlSnapStore, err := OpenStore(ctx, sqlSnapPath)
		if err != nil {
			t.Fatal(err)
		}
		defer sqlSnapStore.Close()
		if !reflect.DeepEqual(dumpAllRevisions(t, ctx, sqlSnapStore), srcDump) {
			t.Fatal("sqlite snapshot round-trip revision dump mismatch")
		}
		if sqlVer, err := Verify(ctx, sqlSnapPath); err != nil || !reflect.DeepEqual(sqlVer.Records, srcVerify.Records) {
			t.Fatalf("Verify(sqlSnapPath) mismatch: got=%+v want=%+v err=%v", sqlVer.Records, srcVerify.Records, err)
		}
	}

	// 4. Legacy pre-v13 HouseholdSnapshot/v1 import compatibility (schema_version = 12, omitting since > 12 collections).
	var snap Snapshot
	if err := json.Unmarshal(snapBuf.Bytes(), &snap); err != nil {
		t.Fatal(err)
	}
	collectionSince := make(map[string]int, len(collections))
	for _, c := range collections {
		collectionSince[c.name] = c.since
	}
	legacyCols := make([]SnapshotCollection, 0, 21)
	for _, sc := range snap.Collections {
		if collectionSince[sc.Name] > 12 {
			continue
		}
		legacyCols = append(legacyCols, sc)
	}
	legacySnap := Snapshot{
		Format:        SnapshotFormat,
		SchemaVersion: 12,
		ExportedAt:    snap.ExportedAt,
		Collections:   legacyCols,
	}
	legacyBytes := resignSnapshot(t, legacySnap)

	legacyMemDst, legacyMemStore := registerMemoryStore(t)
	impRec, err := ImportSnapshot(ctx, legacyMemDst, bytes.NewReader(legacyBytes))
	if err != nil {
		t.Fatalf("legacy v12 ImportSnapshot(memory) failed: %v", err)
	}
	if impRec.SchemaVersion != 12 {
		t.Fatalf("legacy import SchemaVersion = %d, want 12", impRec.SchemaVersion)
	}
	if err := BackfillRevisions(ctx, legacyMemStore); err != nil {
		t.Fatalf("BackfillRevisions after legacy v12 import: %v", err)
	}
	if _, err := VerifyStore(ctx, legacyMemDst); err != nil {
		t.Fatalf("VerifyStore after legacy v12 import + backfill: %v", err)
	}
	if sqliteEnabled {
		legacySQLPath := filepath.Join(t.TempDir(), "legacy-v12-import.sqlite")
		if _, err := ImportSnapshot(ctx, legacySQLPath, bytes.NewReader(legacyBytes)); err != nil {
			t.Fatalf("legacy v12 ImportSnapshot(sqlite) failed: %v", err)
		}
		if _, err := Verify(ctx, legacySQLPath); err != nil {
			t.Fatalf("Verify after legacy v12 sqlite import: %v", err)
		}
	}

	// 5. Snapshot import rejects malformed revision envelopes, active orphans, and tombstone_current_mismatch.
	makeMutated := func(mutate func(*Snapshot)) []byte {
		var cp Snapshot
		if err := json.Unmarshal(snapBuf.Bytes(), &cp); err != nil {
			t.Fatal(err)
		}
		mutate(&cp)
		return resignSnapshot(t, cp)
	}
	badCases := []struct {
		name  string
		input []byte
		want  string
	}{
		{
			name: "orphan_active_revision",
			input: makeMutated(func(s *Snapshot) {
				for i := range s.Collections {
					if s.Collections[i].Name == "quote_obs" {
						s.Collections[i].Records = append(s.Collections[i].Records, SnapshotRecord{
							Parts: []string{"MISSING-Q", FormatRevisionKey(1)},
							Value: makeEnvelopeRecord(t, 1, `{"schemaVersion":1,"revision":"1","status":"active","effectiveAt":"2026-01-01","recordedAt":"2026-01-01T00:00:00Z","payload":{"price_usd":1,"as_of":null,"source":"s"}}`),
						})
					}
				}
			}),
			want: "missing referenced quote",
		},
		{
			name: "tombstone_current_mismatch",
			input: makeMutated(func(s *Snapshot) {
				for i := range s.Collections {
					if s.Collections[i].Name == "quote" {
						// Re-add tombstoned BADDATE into quote current table so it mismatches rev 2 tombstone.
						s.Collections[i].Records = append(s.Collections[i].Records, SnapshotRecord{
							Parts: []string{"BADDATE"},
							Value: json.RawMessage(`{"price_usd":15.5,"as_of":null,"source":"legacy"}`),
						})
					}
				}
			}),
			want: "highest revision is tombstoned",
		},
		{
			name: "revision_key_mismatch",
			input: makeMutated(func(s *Snapshot) {
				for i := range s.Collections {
					if s.Collections[i].Name == "quote_obs" {
						s.Collections[i].Records[0].Value = makeEnvelopeRecord(t, 99, `{"schemaVersion":1,"revision":"99","status":"active","effectiveAt":"2026-01-01","recordedAt":"2026-01-01T00:00:00Z","payload":{"price_usd":1,"as_of":null,"source":"s"}}`)
					}
				}
			}),
			want: "does not match revision_key",
		},
	}
	for _, tc := range badCases {
		t.Run("snapshot_rejects_"+tc.name, func(t *testing.T) {
			dst, _ := registerMemoryStore(t)
			_, err := ImportSnapshot(ctx, dst, bytes.NewReader(tc.input))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("case %s: got err=%v, want substring %q", tc.name, err, tc.want)
			}
			assertStoreEmpty(t, dst)
		})
	}
}

func TestBackfillRevisionsCanceledContext(t *testing.T) {
	mem := memory.New()
	defer mem.Close()
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	if err := BackfillRevisions(canceled, mem); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
}
