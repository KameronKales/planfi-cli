package invest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/internal/storage"
	"github.com/KameronKales/planfi-cli/quotes"
)

func decodeQuoteObsRows(t *testing.T, r storage.Reader, symbol string) []storage.VersionedEnvelope[storage.Quote] {
	t.Helper()
	rows, err := storage.Scan(r, "quote_obs", symbol)
	if err != nil {
		t.Fatalf("Scan(quote_obs, %q): %v", symbol, err)
	}
	out := make([]storage.VersionedEnvelope[storage.Quote], 0, len(rows))
	for _, row := range rows {
		if len(row.Parts) != 2 {
			t.Fatalf("unexpected quote_obs key parts %v", row.Parts)
		}
		var rec storage.RevisionRecord
		if err := json.Unmarshal(row.Value, &rec); err != nil {
			t.Fatalf("unmarshal RevisionRecord %v: %v", row.Parts, err)
		}
		keyRev, err := storage.ParseRevisionKey(row.Parts[1])
		if err != nil {
			t.Fatalf("ParseRevisionKey(%q): %v", row.Parts[1], err)
		}
		if keyRev != rec.Revision {
			t.Fatalf("revision key %d != record revision %d", keyRev, rec.Revision)
		}
		env, err := storage.DecodeVersioned[storage.Quote]([]byte(rec.Envelope), 1, nil)
		if err != nil {
			t.Fatalf("DecodeVersioned(%v): %v", row.Parts, err)
		}
		out = append(out, env)
	}
	return out
}

func TestQuoteDualWriteCaseT3AndLazySeed(t *testing.T) {
	ctx := context.Background()
	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			var store household.Store
			var err error
			if backend == "memory" {
				store = memory.New()
			} else {
				store, err = storage.OpenStore(ctx, filepath.Join(t.TempDir(), "quotes.sqlite"))
				if err != nil {
					if strings.Contains(err.Error(), "SQLite") {
						t.Skip(err)
					}
					t.Fatalf("OpenStore: %v", err)
				}
			}
			defer store.Close()

			t1 := time.Date(2025, 12, 31, 21, 0, 0, 0, time.UTC)
			t2 := time.Date(2026, 6, 15, 20, 0, 0, 0, time.UTC)
			tStale := time.Date(2026, 3, 1, 15, 0, 0, 0, time.UTC)

			// Case T-3 Rev 1: SYNTH-US at 2025-12-31T21:00:00Z, $250.125 (sub-cent precision).
			if err := store.Update(ctx, func(tx storage.Writer) error {
				return SaveDatedQuote(tx, quotes.Quote{Symbol: "SYNTH-US", Price: 250.125, AsOf: t1, Source: "synthetic"})
			}); err != nil {
				t.Fatalf("SaveDatedQuote rev 1: %v", err)
			}

			// Idempotent no-op replay (same timestamp, price, source) must append 0 revisions.
			if err := store.Update(ctx, func(tx storage.Writer) error {
				if err := SaveDatedQuote(tx, quotes.Quote{Symbol: "SYNTH-US", Price: 250.125, AsOf: t1, Source: "synthetic"}); err != nil {
					return err
				}
				asOf := t1.UTC().Format("2006-01-02T15:04:05.000000000Z")
				changed, err := putQuote(tx, "SYNTH-US", storage.Quote{Price: 250.125, AsOf: &asOf, Source: "synthetic"}, false)
				if err != nil || changed {
					t.Fatalf("idempotent putQuote = (%v, %v), want (false, nil)", changed, err)
				}
				return nil
			}); err != nil {
				t.Fatalf("idempotent replay: %v", err)
			}

			// Case T-3 Rev 2: SYNTH-US at 2026-06-15T20:00:00Z, $294.75.
			if err := store.Update(ctx, func(tx storage.Writer) error {
				return SaveDatedQuote(tx, quotes.Quote{Symbol: "SYNTH-US", Price: 294.75, AsOf: t2, Source: "synthetic"})
			}); err != nil {
				t.Fatalf("SaveDatedQuote rev 2: %v", err)
			}

			// Case T-3 Stale quote rejection: batch writes SIBLING then fails on stale SYNTH-US (2026-03-01),
			// rolling back the entire batch with 0 appended revisions.
			if err := store.Update(ctx, func(tx storage.Writer) error {
				if err := SaveDatedQuote(tx, quotes.Quote{Symbol: "SIBLING", Price: 42.125, AsOf: t2, Source: "synthetic"}); err != nil {
					return err
				}
				return SaveDatedQuote(tx, quotes.Quote{Symbol: "SYNTH-US", Price: 260.00, AsOf: tStale, Source: "synthetic"})
			}); !errors.Is(err, errOlderQuote) {
				t.Fatalf("stale SaveDatedQuote err = %v, want errOlderQuote", err)
			}

			// putQuote ignores stale observation silently and appends 0 revisions.
			if err := store.Update(ctx, func(tx storage.Writer) error {
				staleStr := tStale.UTC().Format("2006-01-02T15:04:05.000000000Z")
				changed, err := putQuote(tx, "SYNTH-US", storage.Quote{Price: 260.00, AsOf: &staleStr, Source: "synthetic"}, false)
				if err != nil || changed {
					t.Fatalf("stale putQuote = (%v, %v), want (false, nil)", changed, err)
				}
				return nil
			}); err != nil {
				t.Fatalf("stale putQuote tx: %v", err)
			}

			// Brokerage statement quote on same timestamp as a non-statement quote is a no-op (0 revisions),
			// while a newer brokerage statement quote appends a revision.
			if err := store.Update(ctx, func(tx storage.Writer) error {
				sameStr := t2.UTC().Format("2006-01-02T15:04:05.000000000Z")
				changed, err := putQuote(tx, "SYNTH-US", storage.Quote{Price: 295.00, AsOf: &sameStr, Source: "brokerage-statement"}, true)
				if err != nil || changed {
					t.Fatalf("same-day statement putQuote = (%v, %v), want (false, nil)", changed, err)
				}
				stmtAsOf := "2026-07-01T00:00:00.000000000Z"
				changed, err = putQuote(tx, "STMT-ETF", storage.Quote{Price: 101.375, AsOf: &stmtAsOf, Source: "brokerage-statement"}, true)
				if err != nil || !changed {
					t.Fatalf("new statement putQuote = (%v, %v), want (true, nil)", changed, err)
				}
				return nil
			}); err != nil {
				t.Fatalf("brokerage statement quote tx: %v", err)
			}

			// Lazy pre-v13 seed: insert raw pre-v13 dated and undated rows into v1/quote with 0 v1/quote_obs rows,
			// then write newer quotes and verify prior rows are seeded at rev 1 before rev 2 is appended.
			preAsOf := "2025-10-01T15:00:00.000000000Z"
			if err := store.Update(ctx, func(tx storage.Writer) error {
				if err := storage.Put(tx, storage.K("quote", "PRE-DATED"), storage.Quote{Price: 100.25, AsOf: &preAsOf, Source: "legacy-feed"}); err != nil {
					return err
				}
				return storage.Put(tx, storage.K("quote", "PRE-UNDATED"), storage.Quote{Price: 50.5, AsOf: nil, Source: "legacy"})
			}); err != nil {
				t.Fatalf("seed raw pre-v13 quotes: %v", err)
			}

			if err := store.Update(ctx, func(tx storage.Writer) error {
				if err := SaveDatedQuote(tx, quotes.Quote{Symbol: "PRE-DATED", Price: 112.625, AsOf: t1, Source: "live"}); err != nil {
					return err
				}
				return SaveDatedQuote(tx, quotes.Quote{Symbol: "PRE-UNDATED", Price: 55.25, AsOf: t1, Source: "live"})
			}); err != nil {
				t.Fatalf("update pre-v13 quotes: %v", err)
			}

			if err := store.View(ctx, func(r storage.Reader) error {
				// Case T-3 assertions for SYNTH-US: exactly 2 revisions, preserving $250.125 and $294.75.
				synthEnvs := decodeQuoteObsRows(t, r, "SYNTH-US")
				if len(synthEnvs) != 2 {
					t.Fatalf("SYNTH-US quote_obs count = %d, want 2", len(synthEnvs))
				}
				if synthEnvs[0].Revision != "1" || synthEnvs[0].EffectiveAt != "2025-12-31" || synthEnvs[0].Payload.Price != 250.125 {
					t.Fatalf("SYNTH-US rev 1 = %+v", synthEnvs[0])
				}
				if synthEnvs[1].Revision != "2" || synthEnvs[1].EffectiveAt != "2026-06-15" || synthEnvs[1].Payload.Price != 294.75 {
					t.Fatalf("SYNTH-US rev 2 = %+v", synthEnvs[1])
				}

				// Rolled-back batch sibling has 0 current and 0 revision rows.
				if _, err := storage.Get[storage.Quote](r, storage.K("quote", "SIBLING")); !errors.Is(err, storage.ErrNotFound) {
					t.Fatalf("rolled-back SIBLING quote err = %v, want ErrNotFound", err)
				}
				if sibEnvs := decodeQuoteObsRows(t, r, "SIBLING"); len(sibEnvs) != 0 {
					t.Fatalf("rolled-back SIBLING quote_obs count = %d, want 0", len(sibEnvs))
				}

				// Statement quote recorded cleanly.
				stmtEnvs := decodeQuoteObsRows(t, r, "STMT-ETF")
				if len(stmtEnvs) != 1 || stmtEnvs[0].EffectiveAt != "2026-07-01" || stmtEnvs[0].Payload.Price != 101.375 || stmtEnvs[0].Payload.Source != "brokerage-statement" {
					t.Fatalf("STMT-ETF quote_obs = %+v", stmtEnvs)
				}

				// Lazy seed for PRE-DATED: rev 1 seeded with backfill sentinel + 2025-10-01, rev 2 live + 2025-12-31.
				preDated := decodeQuoteObsRows(t, r, "PRE-DATED")
				if len(preDated) != 2 {
					t.Fatalf("PRE-DATED quote_obs count = %d, want 2", len(preDated))
				}
				if preDated[0].Revision != "1" || preDated[0].EffectiveAt != "2025-10-01" || preDated[0].RecordedAt != storage.BackfillRecordedAt || preDated[0].Payload.Price != 100.25 {
					t.Fatalf("PRE-DATED seeded rev 1 = %+v", preDated[0])
				}
				if preDated[1].Revision != "2" || preDated[1].EffectiveAt != "2025-12-31" || preDated[1].Payload.Price != 112.625 {
					t.Fatalf("PRE-DATED live rev 2 = %+v", preDated[1])
				}

				// Lazy seed for PRE-UNDATED: rev 1 seeded with 1970-01-01 + backfill sentinel, rev 2 live + 2025-12-31.
				preUndated := decodeQuoteObsRows(t, r, "PRE-UNDATED")
				if len(preUndated) != 2 {
					t.Fatalf("PRE-UNDATED quote_obs count = %d, want 2", len(preUndated))
				}
				if preUndated[0].Revision != "1" || preUndated[0].EffectiveAt != storage.BackfillFallbackEffectiveAt || preUndated[0].RecordedAt != storage.BackfillRecordedAt || preUndated[0].Payload.AsOf != nil || preUndated[0].Payload.Price != 50.5 {
					t.Fatalf("PRE-UNDATED seeded rev 1 = %+v", preUndated[0])
				}
				if preUndated[1].Revision != "2" || preUndated[1].EffectiveAt != "2025-12-31" || preUndated[1].Payload.Price != 55.25 {
					t.Fatalf("PRE-UNDATED live rev 2 = %+v", preUndated[1])
				}

				records, issues, err := storage.VerifyReader(r, storage.Version)
				if err != nil {
					return err
				}
				if len(issues) != 0 {
					t.Fatalf("VerifyReader issues = %+v, want 0", issues)
				}
				if records["quote"] != 4 || records["quote_observation"] != 7 {
					t.Fatalf("VerifyReader records = %+v", records)
				}
				return nil
			}); err != nil {
				t.Fatalf("view check: %v", err)
			}
		})
	}
}

func TestMigratePricesDualWrite(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "migrate-quotes.sqlite")

	// Skip gracefully under -tags planfi_nosqlite.
	if probe, err := storage.OpenStore(ctx, filepath.Join(dir, "probe.sqlite")); err != nil {
		if strings.Contains(err.Error(), "SQLite") {
			t.Skip(err)
		}
		t.Fatalf("probe OpenStore: %v", err)
	} else {
		probe.Close()
	}

	prices1 := filepath.Join(dir, "prices1.json")
	if err := os.WriteFile(prices1, []byte(`{"LEG-SUB": 250.125, "LEG-WHOLE": 80}`), 0600); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := DataContext(ctx, []string{"-db", dbPath, "migrate", "-prices", prices1}, &out, nil); err != nil {
		t.Fatalf("migrate prices1: %v", err)
	}

	// Second distinct file with identical price for LEG-SUB must be a no-op (0 revisions appended).
	prices2 := filepath.Join(dir, "prices2.json")
	if err := os.WriteFile(prices2, []byte(`{"LEG-SUB": 250.125}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := DataContext(ctx, []string{"-db", dbPath, "migrate", "-prices", prices2}, &out, nil); err != nil {
		t.Fatalf("migrate prices2: %v", err)
	}

	// Conflicting price in a batch with a new symbol must fail and roll back both.
	pricesConflict := filepath.Join(dir, "prices-conflict.json")
	if err := os.WriteFile(pricesConflict, []byte(`{"AAA-NEW": 12.5, "LEG-SUB": 999.0}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := DataContext(ctx, []string{"-db", dbPath, "migrate", "-prices", pricesConflict}, &out, nil); err == nil {
		t.Fatalf("expected conflicting migrate prices to fail")
	}

	store, err := storage.OpenStore(ctx, dbPath)
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	defer store.Close()

	if err := store.View(ctx, func(r storage.Reader) error {
		subEnvs := decodeQuoteObsRows(t, r, "LEG-SUB")
		if len(subEnvs) != 1 {
			t.Fatalf("LEG-SUB quote_obs count = %d, want 1", len(subEnvs))
		}
		if subEnvs[0].Revision != "1" || subEnvs[0].EffectiveAt != storage.BackfillFallbackEffectiveAt || subEnvs[0].Payload.AsOf != nil || subEnvs[0].Payload.Price != 250.125 || subEnvs[0].Payload.Source != "legacy" {
			t.Fatalf("LEG-SUB rev 1 = %+v", subEnvs[0])
		}
		wholeEnvs := decodeQuoteObsRows(t, r, "LEG-WHOLE")
		if len(wholeEnvs) != 1 || wholeEnvs[0].EffectiveAt != storage.BackfillFallbackEffectiveAt || wholeEnvs[0].Payload.Price != 80 {
			t.Fatalf("LEG-WHOLE rev 1 = %+v", wholeEnvs)
		}
		if rolledBack := decodeQuoteObsRows(t, r, "AAA-NEW"); len(rolledBack) != 0 {
			t.Fatalf("rolled-back AAA-NEW quote_obs count = %d, want 0", len(rolledBack))
		}
		records, issues, err := storage.VerifyReader(r, storage.Version)
		if err != nil {
			return err
		}
		if len(issues) != 0 {
			t.Fatalf("VerifyReader issues = %+v, want 0", issues)
		}
		if records["quote"] != 2 || records["quote_observation"] != 2 {
			t.Fatalf("VerifyReader records = %+v", records)
		}
		return nil
	}); err != nil {
		t.Fatalf("view check: %v", err)
	}
}
