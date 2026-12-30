package storage

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/household/postgres"
)

func stagingEnvelopeRow(t *testing.T, rev int64, payload json.RawMessage) []byte {
	t.Helper()
	envJSON, err := EncodeEnvelope(VersionedEnvelope[json.RawMessage]{
		SchemaVersion: 1,
		Revision:      fmt.Sprintf("%d", rev),
		Status:        EnvelopeStatusActive,
		EffectiveAt:   "2026-06-01",
		RecordedAt:    "2026-06-01T12:00:00Z",
		Payload:       payload,
	})
	if err != nil {
		t.Fatalf("EncodeEnvelope: %v", err)
	}
	row, err := json.Marshal(RevisionRecord{
		Revision: rev,
		Envelope: string(envJSON),
	})
	if err != nil {
		t.Fatalf("marshal RevisionRecord: %v", err)
	}
	return row
}

func sha256FileHex(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile(%s): %v", path, err)
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func TestProposalStagingStoreWrapper(t *testing.T) {
	ctx := t.Context()

	if got := ProposalStagingStore(nil); got != nil {
		t.Fatalf("ProposalStagingStore(nil) = %v, want nil", got)
	}

	mem := memory.New()
	defer mem.Close()

	staged := ProposalStagingStore(mem)
	if stagedAgain := ProposalStagingStore(staged); stagedAgain != staged {
		t.Fatal("ProposalStagingStore must be idempotent when wrapping an already wrapped store")
	}

	// Non-escalation: wrapping a ReadOnlyStore in ProposalStagingStore must never allow writes.
	roWrapped := ProposalStagingStore(ReadOnlyStore(mem))
	row := stagingEnvelopeRow(t, 1, json.RawMessage(`{"id":"prop-ro","status":"pending"}`))
	if err := roWrapped.Update(ctx, func(tx Writer) error {
		return tx.Put(K("changeproposal", "prop-ro"), row)
	}); !errors.Is(err, ErrWriteNotPermitted) {
		t.Fatalf("ProposalStagingStore(ReadOnlyStore).Update err = %v, want ErrWriteNotPermitted", err)
	}

	// Wrapping a ProposalStagingStore in ReadOnlyStore must block all writes.
	stagedThenRO := ReadOnlyStore(staged)
	if err := stagedThenRO.Update(ctx, func(tx Writer) error {
		return tx.Put(K("changeproposal", "prop-ro-2"), row)
	}); !errors.Is(err, ErrWriteNotPermitted) {
		t.Fatalf("ReadOnlyStore(ProposalStagingStore).Update err = %v, want ErrWriteNotPermitted", err)
	}

	// View must not expose a concrete Writer via type assertion.
	if err := staged.View(ctx, func(r Reader) error {
		if _, ok := r.(Writer); ok {
			t.Fatal("View exposed a household.Writer via type assertion")
		}
		return nil
	}); err != nil {
		t.Fatalf("View: %v", err)
	}
}

func TestProposalStagingStoreSecurityFence(t *testing.T) {
	ctx := t.Context()

	type backend struct {
		name string
		open func(t *testing.T) (full household.Store, staged household.Store)
	}
	backends := []backend{
		{
			name: "memory",
			open: func(t *testing.T) (household.Store, household.Store) {
				mem := memory.New()
				t.Cleanup(func() { _ = mem.Close() })
				return mem, ProposalStagingStore(mem)
			},
		},
	}
	if sqliteEnabled {
		backends = append(backends, backend{
			name: "sqlite_v19",
			open: func(t *testing.T) (household.Store, household.Store) {
				dbPath := filepath.Join(t.TempDir(), "staging-v19.sqlite")
				full, err := OpenStore(ctx, dbPath)
				if err != nil {
					t.Fatalf("OpenStore: %v", err)
				}
				t.Cleanup(func() { _ = full.Close() })
				staged, err := OpenProposalStagingStore(ctx, dbPath)
				if err != nil {
					t.Fatalf("OpenProposalStagingStore: %v", err)
				}
				t.Cleanup(func() { _ = staged.Close() })
				return full, staged
			},
		})
	}

	for _, b := range backends {
		t.Run(b.name, func(t *testing.T) {
			full, staged := b.open(t)

			mandateRow := stagingEnvelopeRow(t, 1, json.RawMessage(`{"cashReserveFloor":"30000.00"}`))
			decisionRow := stagingEnvelopeRow(t, 1, json.RawMessage(`{"id":"dec-1","status":"approved"}`))
			exceptionRow := stagingEnvelopeRow(t, 1, json.RawMessage(`{"fingerprint":"fp-1","status":"open"}`))
			seedPropRow := stagingEnvelopeRow(t, 1, json.RawMessage(`{"id":"prop-seed","status":"pending"}`))

			// Seed canonical records + an initial proposal via the full store.
			if err := full.Update(ctx, func(tx Writer) error {
				if err := tx.Put(K("householdmandate", "default"), mandateRow); err != nil {
					return err
				}
				if err := tx.Put(K("householdmandaterev", "default", FormatRevisionKey(1)), mandateRow); err != nil {
					return err
				}
				if err := tx.Put(K("decisionrecord", "dec-1"), decisionRow); err != nil {
					return err
				}
				if err := tx.Put(K("decisionrecordrev", "dec-1", FormatRevisionKey(1)), decisionRow); err != nil {
					return err
				}
				if err := tx.Put(K("exceptionstate", "fp-1"), exceptionRow); err != nil {
					return err
				}
				if err := tx.Put(K("exceptionstaterev", "fp-1", FormatRevisionKey(1)), exceptionRow); err != nil {
					return err
				}
				if err := tx.Put(K("changeproposal", "prop-seed"), seedPropRow); err != nil {
					return err
				}
				return tx.Put(K("changeproposalrev", "prop-seed", FormatRevisionKey(1)), seedPropRow)
			}); err != nil {
				t.Fatalf("seed full store: %v", err)
			}

			// 1. View must read any canonical and proposal collection.
			var mandateBefore []byte
			if err := staged.View(ctx, func(r Reader) error {
				for _, k := range []Key{
					K("householdmandate", "default"),
					K("decisionrecord", "dec-1"),
					K("exceptionstate", "fp-1"),
					K("changeproposal", "prop-seed"),
					K("changeproposalrev", "prop-seed", FormatRevisionKey(1)),
				} {
					raw, err := r.Get(k)
					if err != nil {
						return fmt.Errorf("Get(%v): %w", k, err)
					}
					if k.Collection == "v1/householdmandate" {
						mandateBefore = append([]byte(nil), raw...)
					}
				}
				rows, err := Scan(r, "householdmandate")
				if err != nil || len(rows) != 1 {
					return fmt.Errorf("Scan(householdmandate) = (%d, %v), want (1, nil)", len(rows), err)
				}
				return nil
			}); err != nil {
				t.Fatalf("View across collections failed: %v", err)
			}

			// 2. Put strictly to v1/changeproposal and v1/changeproposalrev succeeds.
			stagedRow := stagingEnvelopeRow(t, 1, json.RawMessage(`{"id":"prop-staged","status":"pending"}`))
			if err := staged.Update(ctx, func(tx Writer) error {
				// Update callback can also read canonical collections for dry-run validation.
				if _, err := tx.Get(K("householdmandate", "default")); err != nil {
					return fmt.Errorf("tx.Get canonical inside Update: %w", err)
				}
				if err := tx.Put(K("changeproposal", "prop-staged"), stagedRow); err != nil {
					return err
				}
				return tx.Put(K("changeproposalrev", "prop-staged", FormatRevisionKey(1)), stagedRow)
			}); err != nil {
				t.Fatalf("allowed Put to changeproposal/changeproposalrev failed: %v", err)
			}

			// Verify persisted via View.
			if err := staged.View(ctx, func(r Reader) error {
				if _, err := r.Get(K("changeproposal", "prop-staged")); err != nil {
					return fmt.Errorf("missing staged proposal: %w", err)
				}
				if _, err := r.Get(K("changeproposalrev", "prop-staged", FormatRevisionKey(1))); err != nil {
					return fmt.Errorf("missing staged proposal rev: %w", err)
				}
				return nil
			}); err != nil {
				t.Fatalf("verify staged proposal: %v", err)
			}

			// 3. Put to EVERY non-proposal collection in relations + near-miss names must fail closed.
			disallowed := make([]string, 0, len(relations)+8)
			for coll := range relations {
				if coll == "v1/changeproposal" || coll == "v1/changeproposalrev" {
					continue
				}
				disallowed = append(disallowed, coll)
			}
			sort.Strings(disallowed)
			disallowed = append(disallowed,
				"",
				"changeproposal",
				"changeproposalrev",
				"V1/changeproposal",
				"v1/changeproposal ",
				"v1/changeproposal/extra",
				"v1/changeproposal_rev",
				"v2/changeproposal",
			)
			for _, coll := range disallowed {
				err := staged.Update(ctx, func(tx Writer) error {
					return tx.Put(Key{Collection: coll, Parts: []string{"k1"}}, []byte(`{}`))
				})
				if !errors.Is(err, ErrWriteNotPermitted) {
					t.Fatalf("Put(%q) err = %v, want ErrWriteNotPermitted", coll, err)
				}
			}

			// 4. Staged Put followed by canonical Put in same transaction rolls back BOTH.
			rollbackRow := stagingEnvelopeRow(t, 1, json.RawMessage(`{"id":"prop-rb","status":"pending"}`))
			evilMandate := stagingEnvelopeRow(t, 2, json.RawMessage(`{"cashReserveFloor":"0.00"}`))
			err := staged.Update(ctx, func(tx Writer) error {
				if err := tx.Put(K("changeproposal", "prop-rb"), rollbackRow); err != nil {
					t.Fatalf("unexpected error on allowed Put before forbidden Put: %v", err)
				}
				if err := tx.Put(K("changeproposalrev", "prop-rb", FormatRevisionKey(1)), rollbackRow); err != nil {
					t.Fatalf("unexpected error on allowed rev Put before forbidden Put: %v", err)
				}
				return tx.Put(K("householdmandate", "default"), evilMandate)
			})
			if !errors.Is(err, ErrWriteNotPermitted) {
				t.Fatalf("mixed staging+canonical Update err = %v, want ErrWriteNotPermitted", err)
			}
			if err := staged.View(ctx, func(r Reader) error {
				if _, err := r.Get(K("changeproposal", "prop-rb")); !errors.Is(err, ErrNotFound) {
					return fmt.Errorf("prop-rb leaked after rollback: err=%v", err)
				}
				if _, err := r.Get(K("changeproposalrev", "prop-rb", FormatRevisionKey(1))); !errors.Is(err, ErrNotFound) {
					return fmt.Errorf("prop-rb rev leaked after rollback: err=%v", err)
				}
				gotMandate, err := r.Get(K("householdmandate", "default"))
				if err != nil {
					return err
				}
				if string(gotMandate) != string(mandateBefore) {
					return fmt.Errorf("canonical mandate mutated after rollback: got %s want %s", string(gotMandate), string(mandateBefore))
				}
				return nil
			}); err != nil {
				t.Fatalf("verify rollback after canonical Put: %v", err)
			}

			// 5. Swallowed ErrWriteNotPermitted in callback MUST STILL roll back the transaction!
			swallowRow := stagingEnvelopeRow(t, 1, json.RawMessage(`{"id":"prop-swallow","status":"pending"}`))
			err = staged.Update(ctx, func(tx Writer) error {
				if err := tx.Put(K("changeproposal", "prop-swallow"), swallowRow); err != nil {
					return err
				}
				_ = tx.Put(K("householdmandate", "default"), evilMandate) // caller intentionally ignores error
				return nil
			})
			if !errors.Is(err, ErrWriteNotPermitted) {
				t.Fatalf("swallowed canonical Put err = %v, want ErrWriteNotPermitted", err)
			}
			if err := staged.View(ctx, func(r Reader) error {
				if _, err := r.Get(K("changeproposal", "prop-swallow")); !errors.Is(err, ErrNotFound) {
					return fmt.Errorf("prop-swallow committed despite swallowed violation: err=%v", err)
				}
				return nil
			}); err != nil {
				t.Fatalf("verify swallowed-Put rollback: %v", err)
			}

			// 6. ALL Deletes fail closed with ErrWriteNotPermitted (including changeproposal, changeproposalrev, missing keys) and roll back.
			deleteTargets := []Key{
				K("changeproposal", "prop-seed"),
				K("changeproposalrev", "prop-seed", FormatRevisionKey(1)),
				K("changeproposal", "nonexistent-key"),
				K("householdmandate", "default"),
				K("decisionrecord", "dec-1"),
			}
			for _, target := range deleteTargets {
				delRow := stagingEnvelopeRow(t, 1, json.RawMessage(`{"id":"prop-del-rb","status":"pending"}`))
				err := staged.Update(ctx, func(tx Writer) error {
					if err := tx.Put(K("changeproposal", "prop-del-rb"), delRow); err != nil {
						return err
					}
					return tx.Delete(target)
				})
				if !errors.Is(err, ErrWriteNotPermitted) {
					t.Fatalf("Delete(%v) err = %v, want ErrWriteNotPermitted", target, err)
				}
				if err := staged.View(ctx, func(r Reader) error {
					if _, err := r.Get(K("changeproposal", "prop-del-rb")); !errors.Is(err, ErrNotFound) {
						return fmt.Errorf("prop-del-rb leaked after Delete(%v): err=%v", target, err)
					}
					return nil
				}); err != nil {
					t.Fatalf("verify rollback after Delete(%v): %v", target, err)
				}
			}

			// Swallowed Delete error must also fail closed and roll back.
			err = staged.Update(ctx, func(tx Writer) error {
				if err := tx.Put(K("changeproposal", "prop-del-swallow"), swallowRow); err != nil {
					return err
				}
				_ = tx.Delete(K("changeproposal", "prop-seed"))
				return nil
			})
			if !errors.Is(err, ErrWriteNotPermitted) {
				t.Fatalf("swallowed Delete err = %v, want ErrWriteNotPermitted", err)
			}
			if err := staged.View(ctx, func(r Reader) error {
				if _, err := r.Get(K("changeproposal", "prop-del-swallow")); !errors.Is(err, ErrNotFound) {
					return fmt.Errorf("prop-del-swallow committed despite swallowed Delete: err=%v", err)
				}
				if _, err := r.Get(K("changeproposal", "prop-seed")); err != nil {
					return fmt.Errorf("prop-seed disappeared after blocked Delete: %w", err)
				}
				return nil
			}); err != nil {
				t.Fatalf("verify swallowed-Delete rollback: %v", err)
			}
		})
	}
}

func TestOpenProposalStagingStoreSQLiteAndSchemes(t *testing.T) {
	ctx := t.Context()

	// Cancelled context fails before touching disk.
	cancelledCtx, cancel := context.WithCancel(ctx)
	cancel()
	missingCancelled := filepath.Join(t.TempDir(), "cancelled.sqlite")
	if _, err := OpenProposalStagingStore(cancelledCtx, missingCancelled); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled OpenProposalStagingStore err = %v, want context.Canceled", err)
	}
	if _, err := os.Stat(missingCancelled); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("cancelled OpenProposalStagingStore created file %s", missingCancelled)
	}

	// Unsupported scheme fails closed.
	if _, err := OpenProposalStagingStore(ctx, "unknownstagingscheme://household"); err == nil || !strings.Contains(err.Error(), "unsupported household store scheme") {
		t.Fatalf("unsupported scheme err = %v, want unsupported household store scheme", err)
	}

	// Invalid PostgreSQL URL fails cleanly without creating anything.
	if _, err := OpenProposalStagingStore(ctx, "postgres://"); err == nil {
		t.Fatal("invalid postgres URL expected error, got nil")
	}

	// Custom registered scheme works cleanly (including under -tags planfi_nosqlite).
	schemeMem := memory.New()
	t.Cleanup(func() { _ = schemeMem.Close() })
	const customScheme = "stagingtestmem"
	if err := Register(customScheme, func(context.Context, string) (household.Store, error) {
		return schemeMem, nil
	}); err != nil && !strings.Contains(err.Error(), "already registered") {
		t.Fatalf("Register(%s): %v", customScheme, err)
	}
	schemeStore, err := OpenProposalStagingStore(ctx, customScheme+"://household-1")
	if err != nil {
		t.Fatalf("OpenProposalStagingStore(custom scheme): %v", err)
	}
	row := stagingEnvelopeRow(t, 1, json.RawMessage(`{"id":"prop-scheme","status":"pending"}`))
	if err := schemeStore.Update(ctx, func(tx Writer) error {
		return tx.Put(K("changeproposal", "prop-scheme"), row)
	}); err != nil {
		t.Fatalf("custom scheme allowed Put failed: %v", err)
	}
	if err := schemeStore.Update(ctx, func(tx Writer) error {
		return tx.Put(K("householdmandate", "default"), row)
	}); !errors.Is(err, ErrWriteNotPermitted) {
		t.Fatalf("custom scheme canonical Put err = %v, want ErrWriteNotPermitted", err)
	}
	if err := schemeStore.Update(ctx, func(tx Writer) error {
		return tx.Delete(K("changeproposal", "prop-scheme"))
	}); !errors.Is(err, ErrWriteNotPermitted) {
		t.Fatalf("custom scheme Delete err = %v, want ErrWriteNotPermitted", err)
	}

	// SQLite-specific checks.
	if !sqliteEnabled {
		missingNoSQLite := filepath.Join(t.TempDir(), "nosqlite.sqlite")
		if _, err := OpenProposalStagingStore(ctx, missingNoSQLite); !errors.Is(err, errNoSQLite) {
			t.Fatalf("planfi_nosqlite OpenProposalStagingStore err = %v, want errNoSQLite", err)
		}
		if _, err := os.Stat(missingNoSQLite); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("planfi_nosqlite created unexpected file %s", missingNoSQLite)
		}
		return
	}

	// Missing SQLite file fails closed and MUST NOT create any file or sidecar.
	tmpDir := t.TempDir()
	missingPath := filepath.Join(tmpDir, "does-not-exist.sqlite")
	if _, err := OpenProposalStagingStore(ctx, missingPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing SQLite OpenProposalStagingStore err = %v, want os.ErrNotExist", err)
	}
	for _, suffix := range []string{"", "-wal", "-shm", "-journal"} {
		if _, err := os.Stat(missingPath + suffix); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("missing SQLite created unexpected file %s", missingPath+suffix)
		}
	}

	// Empty 0-byte file fails closed without mutating the file.
	emptyPath := filepath.Join(tmpDir, "empty.sqlite")
	if err := os.WriteFile(emptyPath, nil, 0600); err != nil {
		t.Fatalf("WriteFile empty: %v", err)
	}
	if _, err := OpenProposalStagingStore(ctx, emptyPath); err == nil {
		t.Fatal("empty SQLite file expected error, got nil")
	}
	if info, err := os.Stat(emptyPath); err != nil || info.Size() != 0 {
		t.Fatalf("empty file mutated: info=%v err=%v", info, err)
	}

	// Directory path fails closed.
	if _, err := OpenProposalStagingStore(ctx, tmpDir); err == nil {
		t.Fatal("directory path expected error, got nil")
	}

	// Non-SQLite file fails closed without modifying bytes.
	garbagePath := filepath.Join(tmpDir, "not-a-db.sqlite")
	if err := os.WriteFile(garbagePath, []byte("definitely not a sqlite database"), 0600); err != nil {
		t.Fatalf("WriteFile garbage: %v", err)
	}
	beforeGarbage := sha256FileHex(t, garbagePath)
	if _, err := OpenProposalStagingStore(ctx, garbagePath); err == nil {
		t.Fatal("garbage file expected error, got nil")
	}
	if afterGarbage := sha256FileHex(t, garbagePath); beforeGarbage != afterGarbage {
		t.Fatalf("garbage file bytes mutated: before=%s after=%s", beforeGarbage, afterGarbage)
	}

	// Valid v19 SQLite: opening + View only must NOT mutate file bytes or create sidecars.
	v19Path := filepath.Join(tmpDir, "v19-view-only.sqlite")
	dbInit, err := OpenStore(ctx, v19Path)
	if err != nil {
		t.Fatalf("OpenStore(v19): %v", err)
	}
	if err := dbInit.Close(); err != nil {
		t.Fatalf("Close(v19): %v", err)
	}
	beforeV19 := sha256FileHex(t, v19Path)
	stagedV19, err := OpenProposalStagingStore(ctx, v19Path)
	if err != nil {
		t.Fatalf("OpenProposalStagingStore(v19): %v", err)
	}
	if err := stagedV19.View(ctx, func(r Reader) error {
		_, err := Scan(r, "changeproposal")
		return err
	}); err != nil {
		t.Fatalf("View(v19): %v", err)
	}
	if err := stagedV19.Close(); err != nil {
		t.Fatalf("Close staged(v19): %v", err)
	}
	if afterV19 := sha256FileHex(t, v19Path); beforeV19 != afterV19 {
		t.Fatalf("View-only OpenProposalStagingStore mutated SQLite file bytes: before=%s after=%s", beforeV19, afterV19)
	}
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		if _, err := os.Stat(v19Path + suffix); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("View-only OpenProposalStagingStore left sidecar %s", v19Path+suffix)
		}
	}

	// Pre-v19 SQLite (v18): OpenProposalStagingStore must NOT auto-migrate; View works;
	// canonical Put/Delete fail with ErrWriteNotPermitted; proposal Put fails cleanly with version error.
	v18Path := filepath.Join(tmpDir, "v18.sqlite")
	rawV18, err := connect(v18Path, false)
	if err != nil {
		t.Fatalf("connect(v18): %v", err)
	}
	tx, err := rawV18.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("BeginTx(v18): %v", err)
	}
	for i := 0; i < 18; i++ {
		if _, err := tx.ExecContext(ctx, migrations[i]); err != nil {
			t.Fatalf("migration %d: %v", i+1, err)
		}
		if _, err := tx.ExecContext(ctx, fmt.Sprintf("PRAGMA application_id=%d; PRAGMA user_version=%d", applicationID, i+1)); err != nil {
			t.Fatalf("pragma %d: %v", i+1, err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit v18: %v", err)
	}
	if err := rawV18.Close(); err != nil {
		t.Fatalf("close v18: %v", err)
	}
	beforeV18 := sha256FileHex(t, v18Path)

	stagedV18, err := OpenProposalStagingStore(ctx, v18Path)
	if err != nil {
		t.Fatalf("OpenProposalStagingStore(v18): %v", err)
	}
	if err := stagedV18.View(ctx, func(r Reader) error {
		rows, err := Scan(r, "changeproposal")
		if err != nil {
			return err
		}
		if len(rows) != 0 {
			return fmt.Errorf("expected 0 changeproposals on v18, got %d", len(rows))
		}
		return nil
	}); err != nil {
		t.Fatalf("View(v18): %v", err)
	}
	if err := stagedV18.Update(ctx, func(tx Writer) error {
		return tx.Put(K("householdmandate", "default"), row)
	}); !errors.Is(err, ErrWriteNotPermitted) {
		t.Fatalf("v18 canonical Put err = %v, want ErrWriteNotPermitted", err)
	}
	if err := stagedV18.Update(ctx, func(tx Writer) error {
		return tx.Delete(K("changeproposal", "prop-1"))
	}); !errors.Is(err, ErrWriteNotPermitted) {
		t.Fatalf("v18 Delete err = %v, want ErrWriteNotPermitted", err)
	}
	if err := stagedV18.Update(ctx, func(tx Writer) error {
		return tx.Put(K("changeproposal", "prop-1"), row)
	}); err == nil || !strings.Contains(err.Error(), "schema version 19") {
		t.Fatalf("v18 proposal Put err = %v, want schema version 19 error", err)
	}
	if err := stagedV18.Close(); err != nil {
		t.Fatalf("Close(v18): %v", err)
	}
	if afterV18 := sha256FileHex(t, v18Path); beforeV18 != afterV18 {
		t.Fatalf("OpenProposalStagingStore mutated pre-v19 SQLite file: before=%s after=%s", beforeV18, afterV18)
	}
}

func TestProposalStagingStoreConcurrentRace(t *testing.T) {
	ctx := t.Context()
	mem := memory.New()
	defer mem.Close()
	staged := ProposalStagingStore(mem)

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		i := i
		wg.Add(1)
		go func() {
			defer wg.Done()
			id := fmt.Sprintf("prop-concurrent-%d", i)
			row := stagingEnvelopeRow(t, 1, json.RawMessage(fmt.Sprintf(`{"id":%q,"status":"pending"}`, id)))
			if err := staged.Update(ctx, func(tx Writer) error {
				if err := tx.Put(K("changeproposal", id), row); err != nil {
					return err
				}
				return tx.Put(K("changeproposalrev", id, FormatRevisionKey(1)), row)
			}); err != nil {
				t.Errorf("concurrent allowed Put %d: %v", i, err)
			}
			if err := staged.Update(ctx, func(tx Writer) error {
				return tx.Put(K("householdmandate", "default"), row)
			}); !errors.Is(err, ErrWriteNotPermitted) {
				t.Errorf("concurrent forbidden Put %d err = %v, want ErrWriteNotPermitted", i, err)
			}
			if err := staged.View(ctx, func(r Reader) error {
				_, err := Scan(r, "changeproposal")
				return err
			}); err != nil {
				t.Errorf("concurrent View %d: %v", i, err)
			}
		}()
	}
	wg.Wait()
}

func TestOpenProposalStagingStorePostgres(t *testing.T) {
	target := os.Getenv("PLANFI_TEST_POSTGRES")
	if target == "" {
		t.Skip("set PLANFI_TEST_POSTGRES to exercise PostgreSQL proposal staging")
	}
	ctx := t.Context()
	// Opening a non-existent household scope must fail closed without creating it.
	missingTarget := target + "?household=nonexistent_staging_scope"
	if strings.Contains(target, "?") {
		missingTarget = target + "&household=nonexistent_staging_scope"
	}
	if _, err := OpenProposalStagingStore(ctx, missingTarget); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("OpenProposalStagingStore(missing postgres household) err = %v, want os.ErrNotExist", err)
	}
	// Ensure existing household opens cleanly via postgres.Inspect + ProposalStagingStore.
	full, err := postgres.Open(ctx, target)
	if err != nil {
		t.Fatalf("postgres.Open: %v", err)
	}
	defer full.Close()
	staged, err := OpenProposalStagingStore(ctx, target)
	if err != nil {
		t.Fatalf("OpenProposalStagingStore(postgres): %v", err)
	}
	defer staged.Close()
	if err := staged.Update(ctx, func(tx Writer) error {
		return tx.Put(K("householdmandate", "default"), []byte(`{}`))
	}); !errors.Is(err, ErrWriteNotPermitted) {
		t.Fatalf("postgres canonical Put err = %v, want ErrWriteNotPermitted", err)
	}
	for _, k := range []Key{
		K("monthlyclose", "2026-06"),
		K("monthlycloserev", "2026-06", FormatRevisionKey(1)),
	} {
		if err := staged.Update(ctx, func(tx Writer) error {
			return tx.Put(k, []byte(`{}`))
		}); !errors.Is(err, ErrWriteNotPermitted) {
			t.Fatalf("postgres Put(%v) err = %v, want ErrWriteNotPermitted", k, err)
		}
		if err := staged.Update(ctx, func(tx Writer) error {
			return tx.Delete(k)
		}); !errors.Is(err, ErrWriteNotPermitted) {
			t.Fatalf("postgres Delete(%v) err = %v, want ErrWriteNotPermitted", k, err)
		}
	}
}

func TestProposalStagingStoreDeniesMonthlyCloseWrites(t *testing.T) {
	ctx := t.Context()

	type backend struct {
		name string
		open func(t *testing.T) (full household.Store, staged household.Store)
	}
	backends := []backend{
		{
			name: "memory",
			open: func(t *testing.T) (household.Store, household.Store) {
				mem := memory.New()
				t.Cleanup(func() { _ = mem.Close() })
				return mem, ProposalStagingStore(mem)
			},
		},
	}
	if sqliteEnabled {
		backends = append(backends, backend{
			name: "sqlite_v20",
			open: func(t *testing.T) (household.Store, household.Store) {
				dbPath := filepath.Join(t.TempDir(), "staging-v20-monthlyclose.sqlite")
				full, err := OpenStore(ctx, dbPath)
				if err != nil {
					t.Fatalf("OpenStore: %v", err)
				}
				t.Cleanup(func() { _ = full.Close() })
				staged, err := OpenProposalStagingStore(ctx, dbPath)
				if err != nil {
					t.Fatalf("OpenProposalStagingStore: %v", err)
				}
				t.Cleanup(func() { _ = staged.Close() })
				return full, staged
			},
		})
	}

	for _, b := range backends {
		t.Run(b.name, func(t *testing.T) {
			full, staged := b.open(t)

			closeRow := stagingEnvelopeRow(t, 1, json.RawMessage(`{"month":"2026-06"}`))
			updatedCloseRow := stagingEnvelopeRow(t, 2, json.RawMessage(`{"month":"2026-06"}`))
			propRow := stagingEnvelopeRow(t, 1, json.RawMessage(`{"id":"prop-mc-rb","status":"pending"}`))

			// Seed canonical v1/monthlyclose and v1/monthlycloserev via the full store.
			if err := full.Update(ctx, func(tx Writer) error {
				if err := tx.Put(K("monthlyclose", "2026-06"), closeRow); err != nil {
					return err
				}
				return tx.Put(K("monthlycloserev", "2026-06", FormatRevisionKey(1)), closeRow)
			}); err != nil {
				t.Fatalf("seed monthlyclose: %v", err)
			}

			// 1. View reads seeded v1/monthlyclose and v1/monthlycloserev cleanly.
			var beforeCur, beforeRev []byte
			if err := staged.View(ctx, func(r Reader) error {
				var err error
				beforeCur, err = r.Get(K("monthlyclose", "2026-06"))
				if err != nil {
					return fmt.Errorf("Get(monthlyclose): %w", err)
				}
				beforeRev, err = r.Get(K("monthlycloserev", "2026-06", FormatRevisionKey(1)))
				if err != nil {
					return fmt.Errorf("Get(monthlycloserev): %w", err)
				}
				return nil
			}); err != nil {
				t.Fatalf("View monthlyclose failed: %v", err)
			}

			// 2. Direct Put and Delete to v1/monthlyclose and v1/monthlycloserev fail closed with ErrWriteNotPermitted.
			for _, target := range []Key{
				K("monthlyclose", "2026-06"),
				K("monthlyclose", "2026-07"),
				K("monthlycloserev", "2026-06", FormatRevisionKey(2)),
				K("monthlycloserev", "2026-07", FormatRevisionKey(1)),
			} {
				if err := staged.Update(ctx, func(tx Writer) error {
					return tx.Put(target, updatedCloseRow)
				}); !errors.Is(err, ErrWriteNotPermitted) {
					t.Fatalf("Put(%v) err = %v, want ErrWriteNotPermitted", target, err)
				}
				if err := staged.Update(ctx, func(tx Writer) error {
					return tx.Delete(target)
				}); !errors.Is(err, ErrWriteNotPermitted) {
					t.Fatalf("Delete(%v) err = %v, want ErrWriteNotPermitted", target, err)
				}
			}

			// 3. Mixed allowed proposal Put + forbidden monthlyclose* Put/Delete (including swallowed error) rolls back atomically.
			for _, tc := range []struct {
				label string
				op    func(tx Writer) error
			}{
				{"put_monthlyclose", func(tx Writer) error { return tx.Put(K("monthlyclose", "2026-07"), closeRow) }},
				{"put_monthlycloserev", func(tx Writer) error { return tx.Put(K("monthlycloserev", "2026-07", FormatRevisionKey(1)), closeRow) }},
				{"delete_monthlyclose", func(tx Writer) error { return tx.Delete(K("monthlyclose", "2026-06")) }},
				{"delete_monthlycloserev", func(tx Writer) error { return tx.Delete(K("monthlycloserev", "2026-06", FormatRevisionKey(1))) }},
			} {
				propID := "prop-mc-" + tc.label
				err := staged.Update(ctx, func(tx Writer) error {
					if err := tx.Put(K("changeproposal", propID), propRow); err != nil {
						return err
					}
					if err := tx.Put(K("changeproposalrev", propID, FormatRevisionKey(1)), propRow); err != nil {
						return err
					}
					_ = tc.op(tx) // intentionally swallow error; wrapper must still fail closed and roll back
					return nil
				})
				if !errors.Is(err, ErrWriteNotPermitted) {
					t.Fatalf("%s swallowed err = %v, want ErrWriteNotPermitted", tc.label, err)
				}
				if err := staged.View(ctx, func(r Reader) error {
					if _, err := r.Get(K("changeproposal", propID)); !errors.Is(err, ErrNotFound) {
						return fmt.Errorf("%s leaked changeproposal %s: err=%v", tc.label, propID, err)
					}
					if _, err := r.Get(K("monthlyclose", "2026-07")); !errors.Is(err, ErrNotFound) {
						return fmt.Errorf("%s leaked monthlyclose 2026-07: err=%v", tc.label, err)
					}
					gotCur, err := r.Get(K("monthlyclose", "2026-06"))
					if err != nil || string(gotCur) != string(beforeCur) {
						return fmt.Errorf("%s mutated monthlyclose 2026-06: err=%v", tc.label, err)
					}
					gotRev, err := r.Get(K("monthlycloserev", "2026-06", FormatRevisionKey(1)))
					if err != nil || string(gotRev) != string(beforeRev) {
						return fmt.Errorf("%s mutated monthlycloserev 2026-06: err=%v", tc.label, err)
					}
					return nil
				}); err != nil {
					t.Fatalf("verify rollback after %s: %v", tc.label, err)
				}
			}
		})
	}
}

func TestProposalStagingStoreRejectsA1Collections(t *testing.T) {
	ctx := t.Context()

	type backend struct {
		name string
		open func(t *testing.T) (full household.Store, staged household.Store)
	}
	backends := []backend{
		{
			name: "memory",
			open: func(t *testing.T) (household.Store, household.Store) {
				mem := memory.New()
				t.Cleanup(func() { _ = mem.Close() })
				return mem, ProposalStagingStore(mem)
			},
		},
	}
	if sqliteEnabled {
		backends = append(backends, backend{
			name: "sqlite_v21",
			open: func(t *testing.T) (household.Store, household.Store) {
				dbPath := filepath.Join(t.TempDir(), "staging-v21-a1.sqlite")
				full, err := OpenStore(ctx, dbPath)
				if err != nil {
					t.Fatalf("OpenStore: %v", err)
				}
				t.Cleanup(func() { _ = full.Close() })
				staged, err := OpenProposalStagingStore(ctx, dbPath)
				if err != nil {
					t.Fatalf("OpenProposalStagingStore: %v", err)
				}
				t.Cleanup(func() { _ = staged.Close() })
				return full, staged
			},
		})
	}

	type a1Pair struct {
		label   string
		curCol  string
		revCol  string
		seedID  string
		otherID string
		payload json.RawMessage
	}
	pairs := []a1Pair{
		{
			label:   "datasource",
			curCol:  "datasource",
			revCol:  "datasourcerev",
			seedID:  "src-bank-1",
			otherID: "src-bank-2",
			payload: json.RawMessage(`{"id":"src-bank-1"}`),
		},
		{
			label:   "synccoverage",
			curCol:  "synccoverage",
			revCol:  "synccoveragerev",
			seedID:  "src-bank-1|transactions|bank:checking",
			otherID: "src-bank-2|transactions|bank:checking",
			payload: json.RawMessage(`{"id":"src-bank-1|transactions|bank:checking"}`),
		},
		{
			label:   "sourcerecord",
			curCol:  "sourcerecord",
			revCol:  "sourcerecordrev",
			seedID:  "src-bank-1|transactions|tx-001",
			otherID: "src-bank-1|transactions|tx-002",
			payload: json.RawMessage(`{"id":"src-bank-1|transactions|tx-001"}`),
		},
	}

	for _, b := range backends {
		t.Run(b.name, func(t *testing.T) {
			full, staged := b.open(t)
			propRow := stagingEnvelopeRow(t, 1, json.RawMessage(`{"id":"prop-a1-rb","status":"pending"}`))

			for _, p := range pairs {
				row1 := stagingEnvelopeRow(t, 1, p.payload)
				row2 := stagingEnvelopeRow(t, 2, p.payload)

				// Seed canonical current + revision rows via the full store.
				if err := full.Update(ctx, func(tx Writer) error {
					if err := tx.Put(K(p.curCol, p.seedID), row1); err != nil {
						return err
					}
					return tx.Put(K(p.revCol, p.seedID, FormatRevisionKey(1)), row1)
				}); err != nil {
					t.Fatalf("seed %s: %v", p.label, err)
				}

				// 1. View permits reads of both current and revision collections.
				var beforeCur, beforeRev []byte
				if err := staged.View(ctx, func(r Reader) error {
					var err error
					beforeCur, err = r.Get(K(p.curCol, p.seedID))
					if err != nil {
						return fmt.Errorf("Get(%s): %w", p.curCol, err)
					}
					beforeRev, err = r.Get(K(p.revCol, p.seedID, FormatRevisionKey(1)))
					if err != nil {
						return fmt.Errorf("Get(%s): %w", p.revCol, err)
					}
					return nil
				}); err != nil {
					t.Fatalf("View %s failed: %v", p.label, err)
				}

				// 2. Direct Put and Delete fail closed with ErrWriteNotPermitted on all 6 A1 collections.
				for _, target := range []Key{
					K(p.curCol, p.seedID),
					K(p.curCol, p.otherID),
					K(p.revCol, p.seedID, FormatRevisionKey(2)),
					K(p.revCol, p.otherID, FormatRevisionKey(1)),
				} {
					if err := staged.Update(ctx, func(tx Writer) error {
						return tx.Put(target, row2)
					}); !errors.Is(err, ErrWriteNotPermitted) {
						t.Fatalf("%s Put(%v) err = %v, want ErrWriteNotPermitted", p.label, target, err)
					}
					if err := staged.Update(ctx, func(tx Writer) error {
						return tx.Delete(target)
					}); !errors.Is(err, ErrWriteNotPermitted) {
						t.Fatalf("%s Delete(%v) err = %v, want ErrWriteNotPermitted", p.label, target, err)
					}
				}

				// 3. Mixed allowed changeproposal Put + forbidden A1 Put/Delete (including swallowed error) rolls back atomically.
				for _, tc := range []struct {
					label string
					op    func(tx Writer) error
				}{
					{"put_cur", func(tx Writer) error { return tx.Put(K(p.curCol, p.otherID), row1) }},
					{"put_rev", func(tx Writer) error { return tx.Put(K(p.revCol, p.otherID, FormatRevisionKey(1)), row1) }},
					{"delete_cur", func(tx Writer) error { return tx.Delete(K(p.curCol, p.seedID)) }},
					{"delete_rev", func(tx Writer) error { return tx.Delete(K(p.revCol, p.seedID, FormatRevisionKey(1))) }},
				} {
					propID := "prop-a1-" + p.label + "-" + tc.label
					err := staged.Update(ctx, func(tx Writer) error {
						if err := tx.Put(K("changeproposal", propID), propRow); err != nil {
							return err
						}
						if err := tx.Put(K("changeproposalrev", propID, FormatRevisionKey(1)), propRow); err != nil {
							return err
						}
						_ = tc.op(tx) // intentionally swallow error; wrapper must still fail closed and roll back
						return nil
					})
					if !errors.Is(err, ErrWriteNotPermitted) {
						t.Fatalf("%s/%s swallowed err = %v, want ErrWriteNotPermitted", p.label, tc.label, err)
					}
					if err := staged.View(ctx, func(r Reader) error {
						if _, err := r.Get(K("changeproposal", propID)); !errors.Is(err, ErrNotFound) {
							return fmt.Errorf("%s/%s leaked changeproposal %s: err=%v", p.label, tc.label, propID, err)
						}
						if _, err := r.Get(K(p.curCol, p.otherID)); !errors.Is(err, ErrNotFound) {
							return fmt.Errorf("%s/%s leaked %s %s: err=%v", p.label, tc.label, p.curCol, p.otherID, err)
						}
						gotCur, err := r.Get(K(p.curCol, p.seedID))
						if err != nil || string(gotCur) != string(beforeCur) {
							return fmt.Errorf("%s/%s mutated %s %s: err=%v", p.label, tc.label, p.curCol, p.seedID, err)
						}
						gotRev, err := r.Get(K(p.revCol, p.seedID, FormatRevisionKey(1)))
						if err != nil || string(gotRev) != string(beforeRev) {
							return fmt.Errorf("%s/%s mutated %s %s: err=%v", p.label, tc.label, p.revCol, p.seedID, err)
						}
						return nil
					}); err != nil {
						t.Fatalf("verify rollback after %s/%s: %v", p.label, tc.label, err)
					}
				}
			}
		})
	}
}

func TestProposalStagingStoreRejectsC10Collections(t *testing.T) {
	ctx := t.Context()

	type backend struct {
		name string
		open func(t *testing.T) (full household.Store, staged household.Store)
	}
	backends := []backend{
		{
			name: "memory",
			open: func(t *testing.T) (household.Store, household.Store) {
				mem := memory.New()
				t.Cleanup(func() { _ = mem.Close() })
				return mem, ProposalStagingStore(mem)
			},
		},
	}
	if sqliteEnabled {
		backends = append(backends, backend{
			name: "sqlite_v22",
			open: func(t *testing.T) (household.Store, household.Store) {
				dbPath := filepath.Join(t.TempDir(), "staging-v22-c10.sqlite")
				full, err := OpenStore(ctx, dbPath)
				if err != nil {
					t.Fatalf("OpenStore: %v", err)
				}
				t.Cleanup(func() { _ = full.Close() })
				staged, err := OpenProposalStagingStore(ctx, dbPath)
				if err != nil {
					t.Fatalf("OpenProposalStagingStore: %v", err)
				}
				t.Cleanup(func() { _ = staged.Close() })
				return full, staged
			},
		})
	}

	type c10Pair struct {
		label   string
		curCol  string
		revCol  string
		seedID  string
		otherID string
		payload json.RawMessage
	}
	pairs := []c10Pair{
		{
			label:   "householdgoal",
			curCol:  "householdgoal",
			revCol:  "householdgoalrev",
			seedID:  "goal-emergency",
			otherID: "goal-education",
			payload: json.RawMessage(`{"id":"goal-emergency"}`),
		},
		{
			label:   "householdlifeevent",
			curCol:  "householdlifeevent",
			revCol:  "householdlifeeventrev",
			seedID:  "ev-parental-leave",
			otherID: "ev-relocation",
			payload: json.RawMessage(`{"id":"ev-parental-leave"}`),
		},
		{
			label:   "baselineplan",
			curCol:  "baselineplan",
			revCol:  "baselineplanrev",
			seedID:  "default",
			otherID: "alt-plan",
			payload: json.RawMessage(`{"id":"default"}`),
		},
	}

	for _, b := range backends {
		t.Run(b.name, func(t *testing.T) {
			full, staged := b.open(t)
			propRow := stagingEnvelopeRow(t, 1, json.RawMessage(`{"id":"prop-c10-rb","status":"pending"}`))

			for _, p := range pairs {
				row1 := stagingEnvelopeRow(t, 1, p.payload)
				row2 := stagingEnvelopeRow(t, 2, p.payload)

				// Seed canonical current + revision rows via the full store.
				if err := full.Update(ctx, func(tx Writer) error {
					if err := tx.Put(K(p.curCol, p.seedID), row1); err != nil {
						return err
					}
					return tx.Put(K(p.revCol, p.seedID, FormatRevisionKey(1)), row1)
				}); err != nil {
					t.Fatalf("seed %s: %v", p.label, err)
				}

				// 1. View permits reads of both current and revision collections.
				var beforeCur, beforeRev []byte
				if err := staged.View(ctx, func(r Reader) error {
					var err error
					beforeCur, err = r.Get(K(p.curCol, p.seedID))
					if err != nil {
						return fmt.Errorf("Get(%s): %w", p.curCol, err)
					}
					beforeRev, err = r.Get(K(p.revCol, p.seedID, FormatRevisionKey(1)))
					if err != nil {
						return fmt.Errorf("Get(%s): %w", p.revCol, err)
					}
					return nil
				}); err != nil {
					t.Fatalf("View %s failed: %v", p.label, err)
				}

				// 2. Direct Put and Delete fail closed with ErrWriteNotPermitted on all 6 C10 collections.
				for _, target := range []Key{
					K(p.curCol, p.seedID),
					K(p.curCol, p.otherID),
					K(p.revCol, p.seedID, FormatRevisionKey(2)),
					K(p.revCol, p.otherID, FormatRevisionKey(1)),
				} {
					if err := staged.Update(ctx, func(tx Writer) error {
						return tx.Put(target, row2)
					}); !errors.Is(err, ErrWriteNotPermitted) {
						t.Fatalf("%s Put(%v) err = %v, want ErrWriteNotPermitted", p.label, target, err)
					}
					if err := staged.Update(ctx, func(tx Writer) error {
						return tx.Delete(target)
					}); !errors.Is(err, ErrWriteNotPermitted) {
						t.Fatalf("%s Delete(%v) err = %v, want ErrWriteNotPermitted", p.label, target, err)
					}
				}

				// 3. Mixed allowed changeproposal Put + forbidden C10 Put/Delete (including swallowed error) rolls back atomically.
				for _, tc := range []struct {
					label string
					op    func(tx Writer) error
				}{
					{"put_cur", func(tx Writer) error { return tx.Put(K(p.curCol, p.otherID), row1) }},
					{"put_rev", func(tx Writer) error { return tx.Put(K(p.revCol, p.otherID, FormatRevisionKey(1)), row1) }},
					{"delete_cur", func(tx Writer) error { return tx.Delete(K(p.curCol, p.seedID)) }},
					{"delete_rev", func(tx Writer) error { return tx.Delete(K(p.revCol, p.seedID, FormatRevisionKey(1))) }},
				} {
					propID := "prop-c10-" + p.label + "-" + tc.label
					err := staged.Update(ctx, func(tx Writer) error {
						if err := tx.Put(K("changeproposal", propID), propRow); err != nil {
							return err
						}
						if err := tx.Put(K("changeproposalrev", propID, FormatRevisionKey(1)), propRow); err != nil {
							return err
						}
						_ = tc.op(tx) // intentionally swallow error; wrapper must still fail closed and roll back
						return nil
					})
					if !errors.Is(err, ErrWriteNotPermitted) {
						t.Fatalf("%s/%s swallowed err = %v, want ErrWriteNotPermitted", p.label, tc.label, err)
					}
					if err := staged.View(ctx, func(r Reader) error {
						if _, err := r.Get(K("changeproposal", propID)); !errors.Is(err, ErrNotFound) {
							return fmt.Errorf("%s/%s leaked changeproposal %s: err=%v", p.label, tc.label, propID, err)
						}
						if _, err := r.Get(K(p.curCol, p.otherID)); !errors.Is(err, ErrNotFound) {
							return fmt.Errorf("%s/%s leaked %s %s: err=%v", p.label, tc.label, p.curCol, p.otherID, err)
						}
						gotCur, err := r.Get(K(p.curCol, p.seedID))
						if err != nil || string(gotCur) != string(beforeCur) {
							return fmt.Errorf("%s/%s mutated %s %s: err=%v", p.label, tc.label, p.curCol, p.seedID, err)
						}
						gotRev, err := r.Get(K(p.revCol, p.seedID, FormatRevisionKey(1)))
						if err != nil || string(gotRev) != string(beforeRev) {
							return fmt.Errorf("%s/%s mutated %s %s: err=%v", p.label, tc.label, p.revCol, p.seedID, err)
						}
						return nil
					}); err != nil {
						t.Fatalf("verify rollback after %s/%s: %v", p.label, tc.label, err)
					}
				}
			}
		})
	}
}

func TestStagingTaxYearPositionWriteDenial(t *testing.T) {
	ctx := t.Context()

	type backend struct {
		name string
		open func(t *testing.T) (full household.Store, staged household.Store)
	}
	backends := []backend{
		{
			name: "memory",
			open: func(t *testing.T) (household.Store, household.Store) {
				mem := memory.New()
				t.Cleanup(func() { _ = mem.Close() })
				return mem, ProposalStagingStore(mem)
			},
		},
	}
	if sqliteEnabled {
		backends = append(backends, backend{
			name: "sqlite_v23",
			open: func(t *testing.T) (household.Store, household.Store) {
				dbPath := filepath.Join(t.TempDir(), "staging-v23-typ.sqlite")
				full, err := OpenStore(ctx, dbPath)
				if err != nil {
					t.Fatalf("OpenStore: %v", err)
				}
				t.Cleanup(func() { _ = full.Close() })
				staged, err := OpenProposalStagingStore(ctx, dbPath)
				if err != nil {
					t.Fatalf("OpenProposalStagingStore: %v", err)
				}
				t.Cleanup(func() { _ = staged.Close() })
				return full, staged
			},
		})
	}

	for _, b := range backends {
		t.Run(b.name, func(t *testing.T) {
			full, staged := b.open(t)
			propRow := stagingEnvelopeRow(t, 1, json.RawMessage(`{"id":"prop-typ-rb","status":"pending"}`))
			row1 := stagingEnvelopeRow(t, 1, json.RawMessage(`{"taxYear":2026}`))
			row2 := stagingEnvelopeRow(t, 2, json.RawMessage(`{"taxYear":2026}`))

			// Seed canonical current + revision rows via the full store.
			if err := full.Update(ctx, func(tx Writer) error {
				if err := tx.Put(K("taxyearposition", "2026"), row1); err != nil {
					return err
				}
				return tx.Put(K("taxyearpositionrev", "2026", FormatRevisionKey(1)), row1)
			}); err != nil {
				t.Fatalf("seed taxyearposition: %v", err)
			}

			// 1. View permits reads of both current and revision collections.
			var beforeCur, beforeRev []byte
			if err := staged.View(ctx, func(r Reader) error {
				var err error
				beforeCur, err = r.Get(K("taxyearposition", "2026"))
				if err != nil {
					return fmt.Errorf("Get(taxyearposition): %w", err)
				}
				beforeRev, err = r.Get(K("taxyearpositionrev", "2026", FormatRevisionKey(1)))
				if err != nil {
					return fmt.Errorf("Get(taxyearpositionrev): %w", err)
				}
				return nil
			}); err != nil {
				t.Fatalf("View taxyearposition failed: %v", err)
			}

			// 2. Direct Put and Delete fail closed with ErrWriteNotPermitted on both collections.
			for _, target := range []Key{
				K("taxyearposition", "2026"),
				K("taxyearposition", "2027"),
				K("taxyearpositionrev", "2026", FormatRevisionKey(2)),
				K("taxyearpositionrev", "2027", FormatRevisionKey(1)),
			} {
				if err := staged.Update(ctx, func(tx Writer) error {
					return tx.Put(target, row2)
				}); !errors.Is(err, ErrWriteNotPermitted) {
					t.Fatalf("Put(%v) err = %v, want ErrWriteNotPermitted", target, err)
				}
				if err := staged.Update(ctx, func(tx Writer) error {
					return tx.Delete(target)
				}); !errors.Is(err, ErrWriteNotPermitted) {
					t.Fatalf("Delete(%v) err = %v, want ErrWriteNotPermitted", target, err)
				}
			}

			// 3. Mixed allowed changeproposal Put + forbidden taxyearposition Put/Delete (including swallowed error) rolls back atomically.
			for _, tc := range []struct {
				label string
				op    func(tx Writer) error
			}{
				{"put_cur", func(tx Writer) error { return tx.Put(K("taxyearposition", "2027"), row1) }},
				{"put_rev", func(tx Writer) error { return tx.Put(K("taxyearpositionrev", "2027", FormatRevisionKey(1)), row1) }},
				{"delete_cur", func(tx Writer) error { return tx.Delete(K("taxyearposition", "2026")) }},
				{"delete_rev", func(tx Writer) error { return tx.Delete(K("taxyearpositionrev", "2026", FormatRevisionKey(1))) }},
			} {
				propID := "prop-typ-" + tc.label
				err := staged.Update(ctx, func(tx Writer) error {
					if err := tx.Put(K("changeproposal", propID), propRow); err != nil {
						return err
					}
					if err := tx.Put(K("changeproposalrev", propID, FormatRevisionKey(1)), propRow); err != nil {
						return err
					}
					_ = tc.op(tx) // intentionally swallow error; wrapper must still fail closed and roll back
					return nil
				})
				if !errors.Is(err, ErrWriteNotPermitted) {
					t.Fatalf("%s swallowed err = %v, want ErrWriteNotPermitted", tc.label, err)
				}
				if err := staged.View(ctx, func(r Reader) error {
					if _, err := r.Get(K("changeproposal", propID)); !errors.Is(err, ErrNotFound) {
						return fmt.Errorf("%s leaked changeproposal %s: err=%v", tc.label, propID, err)
					}
					if _, err := r.Get(K("taxyearposition", "2027")); !errors.Is(err, ErrNotFound) {
						return fmt.Errorf("%s leaked taxyearposition 2027: err=%v", tc.label, err)
					}
					gotCur, err := r.Get(K("taxyearposition", "2026"))
					if err != nil || string(gotCur) != string(beforeCur) {
						return fmt.Errorf("%s mutated taxyearposition 2026: err=%v", tc.label, err)
					}
					gotRev, err := r.Get(K("taxyearpositionrev", "2026", FormatRevisionKey(1)))
					if err != nil || string(gotRev) != string(beforeRev) {
						return fmt.Errorf("%s mutated taxyearpositionrev 2026: err=%v", tc.label, err)
					}
					return nil
				}); err != nil {
					t.Fatalf("verify rollback after %s: %v", tc.label, err)
				}
			}
		})
	}
}

func TestStagingPrivateBusinessK1WriteDenial(t *testing.T) {
	ctx := t.Context()

	type backend struct {
		name string
		open func(t *testing.T) (full household.Store, staged household.Store)
	}
	backends := []backend{
		{
			name: "memory",
			open: func(t *testing.T) (household.Store, household.Store) {
				mem := memory.New()
				t.Cleanup(func() { _ = mem.Close() })
				return mem, ProposalStagingStore(mem)
			},
		},
	}
	if sqliteEnabled {
		backends = append(backends, backend{
			name: "sqlite_v24",
			open: func(t *testing.T) (household.Store, household.Store) {
				dbPath := filepath.Join(t.TempDir(), "staging-v24-k1.sqlite")
				full, err := OpenStore(ctx, dbPath)
				if err != nil {
					t.Fatalf("OpenStore: %v", err)
				}
				t.Cleanup(func() { _ = full.Close() })
				staged, err := OpenProposalStagingStore(ctx, dbPath)
				if err != nil {
					t.Fatalf("OpenProposalStagingStore: %v", err)
				}
				t.Cleanup(func() { _ = staged.Close() })
				return full, staged
			},
		})
	}

	for _, b := range backends {
		t.Run(b.name, func(t *testing.T) {
			full, staged := b.open(t)
			propRow := stagingEnvelopeRow(t, 1, json.RawMessage(`{"id":"prop-k1-rb","status":"pending"}`))
			row1 := stagingEnvelopeRow(t, 1, json.RawMessage(`{"id":"cedar-lp-2026","assetId":"cedar-lp","taxYear":2026,"entityForm":"partnership_1065","status":"estimated","activityType":"non_passive","items":{}}`))
			row2 := stagingEnvelopeRow(t, 2, json.RawMessage(`{"id":"cedar-lp-2026","assetId":"cedar-lp","taxYear":2026,"entityForm":"partnership_1065","status":"final","activityType":"non_passive","items":{}}`))

			// Seed canonical current + revision rows via the full store.
			if err := full.Update(ctx, func(tx Writer) error {
				if err := tx.Put(K("privatebusinessk1", "cedar-lp-2026"), row1); err != nil {
					return err
				}
				return tx.Put(K("privatebusinessk1rev", "cedar-lp-2026", FormatRevisionKey(1)), row1)
			}); err != nil {
				t.Fatalf("seed privatebusinessk1: %v", err)
			}

			// 1. View permits reads of both current and revision collections.
			var beforeCur, beforeRev []byte
			if err := staged.View(ctx, func(r Reader) error {
				var err error
				beforeCur, err = r.Get(K("privatebusinessk1", "cedar-lp-2026"))
				if err != nil {
					return fmt.Errorf("Get(privatebusinessk1): %w", err)
				}
				beforeRev, err = r.Get(K("privatebusinessk1rev", "cedar-lp-2026", FormatRevisionKey(1)))
				if err != nil {
					return fmt.Errorf("Get(privatebusinessk1rev): %w", err)
				}
				return nil
			}); err != nil {
				t.Fatalf("View privatebusinessk1 failed: %v", err)
			}

			// 2. Direct Put and Delete fail closed with ErrWriteNotPermitted on both collections.
			for _, target := range []Key{
				K("privatebusinessk1", "cedar-lp-2026"),
				K("privatebusinessk1", "maple-scorp-2026"),
				K("privatebusinessk1rev", "cedar-lp-2026", FormatRevisionKey(2)),
				K("privatebusinessk1rev", "maple-scorp-2026", FormatRevisionKey(1)),
			} {
				if err := staged.Update(ctx, func(tx Writer) error {
					return tx.Put(target, row2)
				}); !errors.Is(err, ErrWriteNotPermitted) {
					t.Fatalf("Put(%v) err = %v, want ErrWriteNotPermitted", target, err)
				}
				if err := staged.Update(ctx, func(tx Writer) error {
					return tx.Delete(target)
				}); !errors.Is(err, ErrWriteNotPermitted) {
					t.Fatalf("Delete(%v) err = %v, want ErrWriteNotPermitted", target, err)
				}
			}

			// 3. Mixed allowed changeproposal Put + forbidden privatebusinessk1 Put/Delete (including swallowed error) rolls back atomically.
			for _, tc := range []struct {
				label string
				op    func(tx Writer) error
			}{
				{"put_cur", func(tx Writer) error { return tx.Put(K("privatebusinessk1", "maple-scorp-2026"), row1) }},
				{"put_rev", func(tx Writer) error {
					return tx.Put(K("privatebusinessk1rev", "maple-scorp-2026", FormatRevisionKey(1)), row1)
				}},
				{"delete_cur", func(tx Writer) error { return tx.Delete(K("privatebusinessk1", "cedar-lp-2026")) }},
				{"delete_rev", func(tx Writer) error {
					return tx.Delete(K("privatebusinessk1rev", "cedar-lp-2026", FormatRevisionKey(1)))
				}},
			} {
				propID := "prop-k1-" + tc.label
				err := staged.Update(ctx, func(tx Writer) error {
					if err := tx.Put(K("changeproposal", propID), propRow); err != nil {
						return err
					}
					if err := tx.Put(K("changeproposalrev", propID, FormatRevisionKey(1)), propRow); err != nil {
						return err
					}
					_ = tc.op(tx) // intentionally swallow error; wrapper must still fail closed and roll back
					return nil
				})
				if !errors.Is(err, ErrWriteNotPermitted) {
					t.Fatalf("%s swallowed err = %v, want ErrWriteNotPermitted", tc.label, err)
				}
				if err := staged.View(ctx, func(r Reader) error {
					if _, err := r.Get(K("changeproposal", propID)); !errors.Is(err, ErrNotFound) {
						return fmt.Errorf("%s leaked changeproposal %s: err=%v", tc.label, propID, err)
					}
					if _, err := r.Get(K("privatebusinessk1", "maple-scorp-2026")); !errors.Is(err, ErrNotFound) {
						return fmt.Errorf("%s leaked privatebusinessk1 maple-scorp-2026: err=%v", tc.label, err)
					}
					gotCur, err := r.Get(K("privatebusinessk1", "cedar-lp-2026"))
					if err != nil || string(gotCur) != string(beforeCur) {
						return fmt.Errorf("%s mutated privatebusinessk1 cedar-lp-2026: err=%v", tc.label, err)
					}
					gotRev, err := r.Get(K("privatebusinessk1rev", "cedar-lp-2026", FormatRevisionKey(1)))
					if err != nil || string(gotRev) != string(beforeRev) {
						return fmt.Errorf("%s mutated privatebusinessk1rev cedar-lp-2026: err=%v", tc.label, err)
					}
					return nil
				}); err != nil {
					t.Fatalf("verify rollback after %s: %v", tc.label, err)
				}
			}
		})
	}
}

func TestStagingC11EvidenceAndIntakeWriteDenial(t *testing.T) {
	ctx := t.Context()

	type backend struct {
		name string
		open func(t *testing.T) (full household.Store, staged household.Store)
	}
	backends := []backend{
		{
			name: "memory",
			open: func(t *testing.T) (household.Store, household.Store) {
				mem := memory.New()
				t.Cleanup(func() { _ = mem.Close() })
				return mem, ProposalStagingStore(mem)
			},
		},
	}
	if sqliteEnabled {
		backends = append(backends, backend{
			name: "sqlite_v25",
			open: func(t *testing.T) (household.Store, household.Store) {
				dbPath := filepath.Join(t.TempDir(), "staging-v25-c11.sqlite")
				full, err := OpenStore(ctx, dbPath)
				if err != nil {
					t.Fatalf("OpenStore: %v", err)
				}
				t.Cleanup(func() { _ = full.Close() })
				staged, err := OpenProposalStagingStore(ctx, dbPath)
				if err != nil {
					t.Fatalf("OpenProposalStagingStore: %v", err)
				}
				t.Cleanup(func() { _ = staged.Close() })
				return full, staged
			},
		})
	}

	shaA := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	shaB := "fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210"
	evPayload := json.RawMessage(`{"id":"ev-stage-1","targetRef":"policy:term-20y","fieldPath":"/coverageAmount","value":{"kind":"usd","usd":{"currency":"USD","amount":"1000000.00"}},"canonicalValue":"usd:100000000","documentRefId":"doc-pol-1","documentSha256":"` + shaA + `","locator":{"pageStart":1},"effectiveDate":"2026-06-01","observedAt":"2026-06-01T12:00:00Z","extractionMethod":"ocr_extraction","qualityState":"unverified_extraction","verificationStatus":"unverified","evidenceDigest":"` + shaB + `"}`)
	intakePayload := json.RawMessage(`{"id":"intake-stage-1","documentRefId":"doc-pol-1","documentSha256":"` + shaA + `","documentProfile":"insurance_policy","extractionMethod":"ocr_extraction","extractionAgent":"local-ocr-v1","completeness":"complete","contentDigest":"` + shaB + `","extractedEvidenceIds":["ev-stage-1"],"conflictCount":0,"observedAt":"2026-06-01T12:00:00Z"}`)

	for _, b := range backends {
		t.Run(b.name, func(t *testing.T) {
			full, staged := b.open(t)
			propRow := stagingEnvelopeRow(t, 1, json.RawMessage(`{"id":"prop-c11-rb","status":"pending"}`))
			evRow1 := stagingEnvelopeRow(t, 1, evPayload)
			evRow2 := stagingEnvelopeRow(t, 2, evPayload)
			inRow1 := stagingEnvelopeRow(t, 1, intakePayload)
			inRow2 := stagingEnvelopeRow(t, 2, intakePayload)

			// Seed all 4 C11 collections via full store.
			if err := full.Update(ctx, func(tx Writer) error {
				if err := tx.Put(K("evidenceref", "ev-stage-1"), evRow1); err != nil {
					return err
				}
				if err := tx.Put(K("evidencerefrev", "ev-stage-1", FormatRevisionKey(1)), evRow1); err != nil {
					return err
				}
				if err := tx.Put(K("extractionintake", "intake-stage-1"), inRow1); err != nil {
					return err
				}
				return tx.Put(K("extractionintakerev", "intake-stage-1", FormatRevisionKey(1)), inRow1)
			}); err != nil {
				t.Fatalf("seed C11 rows: %v", err)
			}

			// 1. View permits reads of all 4 C11 collections.
			var beforeEvCur, beforeEvRev, beforeInCur, beforeInRev []byte
			if err := staged.View(ctx, func(r Reader) error {
				var err error
				if beforeEvCur, err = r.Get(K("evidenceref", "ev-stage-1")); err != nil {
					return err
				}
				if beforeEvRev, err = r.Get(K("evidencerefrev", "ev-stage-1", FormatRevisionKey(1))); err != nil {
					return err
				}
				if beforeInCur, err = r.Get(K("extractionintake", "intake-stage-1")); err != nil {
					return err
				}
				if beforeInRev, err = r.Get(K("extractionintakerev", "intake-stage-1", FormatRevisionKey(1))); err != nil {
					return err
				}
				return nil
			}); err != nil {
				t.Fatalf("View C11 collections failed: %v", err)
			}

			// 2. Direct Put and Delete fail closed with ErrWriteNotPermitted on all 4 C11 collections.
			for _, tc := range []struct {
				key Key
				val []byte
			}{
				{K("evidenceref", "ev-stage-1"), evRow2},
				{K("evidenceref", "ev-stage-new"), evRow1},
				{K("evidencerefrev", "ev-stage-1", FormatRevisionKey(2)), evRow2},
				{K("extractionintake", "intake-stage-1"), inRow2},
				{K("extractionintake", "intake-stage-new"), inRow1},
				{K("extractionintakerev", "intake-stage-1", FormatRevisionKey(2)), inRow2},
			} {
				if err := staged.Update(ctx, func(tx Writer) error {
					return tx.Put(tc.key, tc.val)
				}); !errors.Is(err, ErrWriteNotPermitted) {
					t.Fatalf("Put(%v) err = %v, want ErrWriteNotPermitted", tc.key, err)
				}
				if err := staged.Update(ctx, func(tx Writer) error {
					return tx.Delete(tc.key)
				}); !errors.Is(err, ErrWriteNotPermitted) {
					t.Fatalf("Delete(%v) err = %v, want ErrWriteNotPermitted", tc.key, err)
				}
			}

			// 3. Mixed allowed changeproposal Put + forbidden C11 Put/Delete (with swallowed error) rolls back atomically.
			for _, tc := range []struct {
				label string
				op    func(tx Writer) error
			}{
				{"put_ev_cur", func(tx Writer) error { return tx.Put(K("evidenceref", "ev-stage-new"), evRow1) }},
				{"put_ev_rev", func(tx Writer) error {
					return tx.Put(K("evidencerefrev", "ev-stage-new", FormatRevisionKey(1)), evRow1)
				}},
				{"del_ev_cur", func(tx Writer) error { return tx.Delete(K("evidenceref", "ev-stage-1")) }},
				{"del_ev_rev", func(tx Writer) error {
					return tx.Delete(K("evidencerefrev", "ev-stage-1", FormatRevisionKey(1)))
				}},
				{"put_in_cur", func(tx Writer) error { return tx.Put(K("extractionintake", "intake-stage-new"), inRow1) }},
				{"put_in_rev", func(tx Writer) error {
					return tx.Put(K("extractionintakerev", "intake-stage-new", FormatRevisionKey(1)), inRow1)
				}},
				{"del_in_cur", func(tx Writer) error { return tx.Delete(K("extractionintake", "intake-stage-1")) }},
				{"del_in_rev", func(tx Writer) error {
					return tx.Delete(K("extractionintakerev", "intake-stage-1", FormatRevisionKey(1)))
				}},
			} {
				propID := "prop-c11-" + tc.label
				err := staged.Update(ctx, func(tx Writer) error {
					if err := tx.Put(K("changeproposal", propID), propRow); err != nil {
						return err
					}
					if err := tx.Put(K("changeproposalrev", propID, FormatRevisionKey(1)), propRow); err != nil {
						return err
					}
					_ = tc.op(tx) // intentionally swallow error; wrapper must still fail closed and roll back
					return nil
				})
				if !errors.Is(err, ErrWriteNotPermitted) {
					t.Fatalf("%s swallowed err = %v, want ErrWriteNotPermitted", tc.label, err)
				}
				if err := staged.View(ctx, func(r Reader) error {
					if _, err := r.Get(K("changeproposal", propID)); !errors.Is(err, ErrNotFound) {
						return fmt.Errorf("%s leaked changeproposal %s: err=%v", tc.label, propID, err)
					}
					if _, err := r.Get(K("evidenceref", "ev-stage-new")); !errors.Is(err, ErrNotFound) {
						return fmt.Errorf("%s leaked evidenceref: err=%v", tc.label, err)
					}
					if _, err := r.Get(K("extractionintake", "intake-stage-new")); !errors.Is(err, ErrNotFound) {
						return fmt.Errorf("%s leaked extractionintake: err=%v", tc.label, err)
					}
					if got, err := r.Get(K("evidenceref", "ev-stage-1")); err != nil || string(got) != string(beforeEvCur) {
						return fmt.Errorf("%s mutated evidenceref: err=%v", tc.label, err)
					}
					if got, err := r.Get(K("evidencerefrev", "ev-stage-1", FormatRevisionKey(1))); err != nil || string(got) != string(beforeEvRev) {
						return fmt.Errorf("%s mutated evidencerefrev: err=%v", tc.label, err)
					}
					if got, err := r.Get(K("extractionintake", "intake-stage-1")); err != nil || string(got) != string(beforeInCur) {
						return fmt.Errorf("%s mutated extractionintake: err=%v", tc.label, err)
					}
					if got, err := r.Get(K("extractionintakerev", "intake-stage-1", FormatRevisionKey(1))); err != nil || string(got) != string(beforeInRev) {
						return fmt.Errorf("%s mutated extractionintakerev: err=%v", tc.label, err)
					}
					return nil
				}); err != nil {
					t.Fatalf("verify rollback after %s: %v", tc.label, err)
				}
			}
		})
	}
}

func TestStagingStandingAuthorizationWriteDenial(t *testing.T) {
	ctx := t.Context()

	type backend struct {
		name string
		open func(t *testing.T) (full household.Store, staged household.Store)
	}
	backends := []backend{
		{
			name: "memory",
			open: func(t *testing.T) (household.Store, household.Store) {
				mem := memory.New()
				t.Cleanup(func() { _ = mem.Close() })
				return mem, ProposalStagingStore(mem)
			},
		},
	}
	if sqliteEnabled {
		backends = append(backends, backend{
			name: "sqlite_v26",
			open: func(t *testing.T) (household.Store, household.Store) {
				dbPath := filepath.Join(t.TempDir(), "staging-v26-a3.sqlite")
				full, err := OpenStore(ctx, dbPath)
				if err != nil {
					t.Fatalf("OpenStore: %v", err)
				}
				t.Cleanup(func() { _ = full.Close() })
				staged, err := OpenProposalStagingStore(ctx, dbPath)
				if err != nil {
					t.Fatalf("OpenProposalStagingStore: %v", err)
				}
				t.Cleanup(func() { _ = staged.Close() })
				return full, staged
			},
		})
	}

	grantPayload := json.RawMessage(mustMarshalStandingAuth(t, testValidStandingAuthMap("grant-stage-1")))
	usagePayload := json.RawMessage(mustMarshalStandingAuth(t, testValidStandingAuthUsageMap("usage-stage-1")))

	for _, b := range backends {
		t.Run(b.name, func(t *testing.T) {
			full, staged := b.open(t)
			propRow := stagingEnvelopeRow(t, 1, json.RawMessage(`{"id":"prop-a3-rb","status":"pending"}`))
			grantRow1 := stagingEnvelopeRow(t, 1, grantPayload)
			grantRow2 := stagingEnvelopeRow(t, 2, grantPayload)
			usageRow1 := stagingEnvelopeRow(t, 1, usagePayload)
			usageRow2 := stagingEnvelopeRow(t, 2, usagePayload)

			// Seed all 4 A3 collections via full store.
			if err := full.Update(ctx, func(tx Writer) error {
				if err := tx.Put(K("standingauthorization", "grant-stage-1"), grantRow1); err != nil {
					return err
				}
				if err := tx.Put(K("standingauthorizationrev", "grant-stage-1", FormatRevisionKey(1)), grantRow1); err != nil {
					return err
				}
				if err := tx.Put(K("standingauthusage", "usage-stage-1"), usageRow1); err != nil {
					return err
				}
				return tx.Put(K("standingauthusagerev", "usage-stage-1", FormatRevisionKey(1)), usageRow1)
			}); err != nil {
				t.Fatalf("seed A3 rows: %v", err)
			}

			// 1. View permits reads of all 4 A3 collections.
			var beforeGrantCur, beforeGrantRev, beforeUsageCur, beforeUsageRev []byte
			if err := staged.View(ctx, func(r Reader) error {
				var err error
				if beforeGrantCur, err = r.Get(K("standingauthorization", "grant-stage-1")); err != nil {
					return err
				}
				if beforeGrantRev, err = r.Get(K("standingauthorizationrev", "grant-stage-1", FormatRevisionKey(1))); err != nil {
					return err
				}
				if beforeUsageCur, err = r.Get(K("standingauthusage", "usage-stage-1")); err != nil {
					return err
				}
				if beforeUsageRev, err = r.Get(K("standingauthusagerev", "usage-stage-1", FormatRevisionKey(1))); err != nil {
					return err
				}
				return nil
			}); err != nil {
				t.Fatalf("View A3 collections failed: %v", err)
			}

			// 2. Direct Put and Delete fail closed with ErrWriteNotPermitted on all 4 A3 collections.
			for _, tc := range []struct {
				key Key
				val []byte
			}{
				{K("standingauthorization", "grant-stage-1"), grantRow2},
				{K("standingauthorization", "grant-stage-new"), grantRow1},
				{K("standingauthorizationrev", "grant-stage-1", FormatRevisionKey(2)), grantRow2},
				{K("standingauthusage", "usage-stage-1"), usageRow2},
				{K("standingauthusage", "usage-stage-new"), usageRow1},
				{K("standingauthusagerev", "usage-stage-1", FormatRevisionKey(2)), usageRow2},
			} {
				if err := staged.Update(ctx, func(tx Writer) error {
					return tx.Put(tc.key, tc.val)
				}); !errors.Is(err, ErrWriteNotPermitted) {
					t.Fatalf("Put(%v) err = %v, want ErrWriteNotPermitted", tc.key, err)
				}
				if err := staged.Update(ctx, func(tx Writer) error {
					return tx.Delete(tc.key)
				}); !errors.Is(err, ErrWriteNotPermitted) {
					t.Fatalf("Delete(%v) err = %v, want ErrWriteNotPermitted", tc.key, err)
				}
			}

			// 3. Mixed allowed changeproposal Put + forbidden A3 Put/Delete (with swallowed error) rolls back atomically.
			for _, tc := range []struct {
				label string
				op    func(tx Writer) error
			}{
				{"put_grant_cur", func(tx Writer) error { return tx.Put(K("standingauthorization", "grant-stage-new"), grantRow1) }},
				{"put_grant_rev", func(tx Writer) error {
					return tx.Put(K("standingauthorizationrev", "grant-stage-new", FormatRevisionKey(1)), grantRow1)
				}},
				{"del_grant_cur", func(tx Writer) error { return tx.Delete(K("standingauthorization", "grant-stage-1")) }},
				{"del_grant_rev", func(tx Writer) error {
					return tx.Delete(K("standingauthorizationrev", "grant-stage-1", FormatRevisionKey(1)))
				}},
				{"put_usage_cur", func(tx Writer) error { return tx.Put(K("standingauthusage", "usage-stage-new"), usageRow1) }},
				{"put_usage_rev", func(tx Writer) error {
					return tx.Put(K("standingauthusagerev", "usage-stage-new", FormatRevisionKey(1)), usageRow1)
				}},
				{"del_usage_cur", func(tx Writer) error { return tx.Delete(K("standingauthusage", "usage-stage-1")) }},
				{"del_usage_rev", func(tx Writer) error {
					return tx.Delete(K("standingauthusagerev", "usage-stage-1", FormatRevisionKey(1)))
				}},
			} {
				propID := "prop-a3-" + tc.label
				err := staged.Update(ctx, func(tx Writer) error {
					if err := tx.Put(K("changeproposal", propID), propRow); err != nil {
						return err
					}
					if err := tx.Put(K("changeproposalrev", propID, FormatRevisionKey(1)), propRow); err != nil {
						return err
					}
					_ = tc.op(tx) // intentionally swallow error; wrapper must still fail closed and roll back
					return nil
				})
				if !errors.Is(err, ErrWriteNotPermitted) {
					t.Fatalf("%s swallowed err = %v, want ErrWriteNotPermitted", tc.label, err)
				}
				if err := staged.View(ctx, func(r Reader) error {
					if _, err := r.Get(K("changeproposal", propID)); !errors.Is(err, ErrNotFound) {
						return fmt.Errorf("%s leaked changeproposal %s: err=%v", tc.label, propID, err)
					}
					if _, err := r.Get(K("standingauthorization", "grant-stage-new")); !errors.Is(err, ErrNotFound) {
						return fmt.Errorf("%s leaked standingauthorization: err=%v", tc.label, err)
					}
					if _, err := r.Get(K("standingauthusage", "usage-stage-new")); !errors.Is(err, ErrNotFound) {
						return fmt.Errorf("%s leaked standingauthusage: err=%v", tc.label, err)
					}
					if got, err := r.Get(K("standingauthorization", "grant-stage-1")); err != nil || string(got) != string(beforeGrantCur) {
						return fmt.Errorf("%s mutated standingauthorization: err=%v", tc.label, err)
					}
					if got, err := r.Get(K("standingauthorizationrev", "grant-stage-1", FormatRevisionKey(1))); err != nil || string(got) != string(beforeGrantRev) {
						return fmt.Errorf("%s mutated standingauthorizationrev: err=%v", tc.label, err)
					}
					if got, err := r.Get(K("standingauthusage", "usage-stage-1")); err != nil || string(got) != string(beforeUsageCur) {
						return fmt.Errorf("%s mutated standingauthusage: err=%v", tc.label, err)
					}
					if got, err := r.Get(K("standingauthusagerev", "usage-stage-1", FormatRevisionKey(1))); err != nil || string(got) != string(beforeUsageRev) {
						return fmt.Errorf("%s mutated standingauthusagerev: err=%v", tc.label, err)
					}
					return nil
				}); err != nil {
					t.Fatalf("verify rollback after %s: %v", tc.label, err)
				}
			}
		})
	}
}

func TestProposalStagingStoreRejectsClosePolicyCollections(t *testing.T) {
	ctx := t.Context()

	type backend struct {
		name string
		open func(t *testing.T) (full household.Store, staged household.Store)
	}
	backends := []backend{
		{
			name: "memory",
			open: func(t *testing.T) (household.Store, household.Store) {
				mem := memory.New()
				t.Cleanup(func() { _ = mem.Close() })
				return mem, ProposalStagingStore(mem)
			},
		},
	}
	if sqliteEnabled {
		backends = append(backends, backend{
			name: "sqlite_v27",
			open: func(t *testing.T) (household.Store, household.Store) {
				dbPath := filepath.Join(t.TempDir(), "staging-v27-closepolicy.sqlite")
				full, err := OpenStore(ctx, dbPath)
				if err != nil {
					t.Fatalf("OpenStore: %v", err)
				}
				t.Cleanup(func() { _ = full.Close() })
				staged, err := OpenProposalStagingStore(ctx, dbPath)
				if err != nil {
					t.Fatalf("OpenProposalStagingStore: %v", err)
				}
				t.Cleanup(func() { _ = staged.Close() })
				return full, staged
			},
		})
	}

	policyPayload1 := json.RawMessage(`{"reportingTimezone":"America/New_York","earliestEligibleDay":2,"targetCloseDay":5,"escalationDay":10,"requireFinancialCompleteness":true,"allowAuthorizedExceptions":true,"quoteMaxAgeDays":7}`)
	policyPayload2 := json.RawMessage(`{"reportingTimezone":"UTC","earliestEligibleDay":3,"targetCloseDay":6,"escalationDay":12,"requireFinancialCompleteness":true,"allowAuthorizedExceptions":false,"quoteMaxAgeDays":5}`)

	for _, b := range backends {
		t.Run(b.name, func(t *testing.T) {
			full, staged := b.open(t)
			propRow := stagingEnvelopeRow(t, 1, json.RawMessage(`{"id":"prop-cp-rb","status":"pending"}`))
			cpRow1 := stagingEnvelopeRow(t, 1, policyPayload1)
			cpRow2 := stagingEnvelopeRow(t, 2, policyPayload2)

			if err := full.Update(ctx, func(tx Writer) error {
				if err := tx.Put(K("closepolicy", "default"), cpRow1); err != nil {
					return err
				}
				return tx.Put(K("closepolicyrev", "default", FormatRevisionKey(1)), cpRow1)
			}); err != nil {
				t.Fatalf("seed close_policy rows: %v", err)
			}

			// 1. View permits reads of both v1/closepolicy and v1/closepolicyrev.
			var beforeCur, beforeRev []byte
			if err := staged.View(ctx, func(r Reader) error {
				var err error
				if beforeCur, err = r.Get(K("closepolicy", "default")); err != nil {
					return err
				}
				if beforeRev, err = r.Get(K("closepolicyrev", "default", FormatRevisionKey(1))); err != nil {
					return err
				}
				return nil
			}); err != nil {
				t.Fatalf("View close_policy collections failed: %v", err)
			}

			// 2. Direct Put and Delete fail closed with ErrWriteNotPermitted.
			for _, tc := range []struct {
				key Key
				val []byte
			}{
				{K("closepolicy", "default"), cpRow2},
				{K("closepolicyrev", "default", FormatRevisionKey(2)), cpRow2},
			} {
				if err := staged.Update(ctx, func(tx Writer) error {
					return tx.Put(tc.key, tc.val)
				}); !errors.Is(err, ErrWriteNotPermitted) {
					t.Fatalf("Put(%v) err = %v, want ErrWriteNotPermitted", tc.key, err)
				}
				if err := staged.Update(ctx, func(tx Writer) error {
					return tx.Delete(tc.key)
				}); !errors.Is(err, ErrWriteNotPermitted) {
					t.Fatalf("Delete(%v) err = %v, want ErrWriteNotPermitted", tc.key, err)
				}
			}

			// 3. Mixed allowed changeproposal Put + forbidden closepolicy Put/Delete rolls back atomically.
			for _, tc := range []struct {
				label string
				op    func(tx Writer) error
			}{
				{"put_closepolicy_cur", func(tx Writer) error { return tx.Put(K("closepolicy", "default"), cpRow2) }},
				{"put_closepolicy_rev", func(tx Writer) error {
					return tx.Put(K("closepolicyrev", "default", FormatRevisionKey(2)), cpRow2)
				}},
				{"del_closepolicy_cur", func(tx Writer) error { return tx.Delete(K("closepolicy", "default")) }},
				{"del_closepolicy_rev", func(tx Writer) error {
					return tx.Delete(K("closepolicyrev", "default", FormatRevisionKey(1)))
				}},
			} {
				propID := "prop-cp-" + tc.label
				err := staged.Update(ctx, func(tx Writer) error {
					if err := tx.Put(K("changeproposal", propID), propRow); err != nil {
						return err
					}
					if err := tx.Put(K("changeproposalrev", propID, FormatRevisionKey(1)), propRow); err != nil {
						return err
					}
					_ = tc.op(tx) // intentionally swallow error
					return nil
				})
				if !errors.Is(err, ErrWriteNotPermitted) {
					t.Fatalf("%s swallowed err = %v, want ErrWriteNotPermitted", tc.label, err)
				}
				if err := staged.View(ctx, func(r Reader) error {
					if _, err := r.Get(K("changeproposal", propID)); !errors.Is(err, ErrNotFound) {
						return fmt.Errorf("%s leaked changeproposal %s: err=%v", tc.label, propID, err)
					}
					if got, err := r.Get(K("closepolicy", "default")); err != nil || string(got) != string(beforeCur) {
						return fmt.Errorf("%s mutated closepolicy: err=%v", tc.label, err)
					}
					if got, err := r.Get(K("closepolicyrev", "default", FormatRevisionKey(1))); err != nil || string(got) != string(beforeRev) {
						return fmt.Errorf("%s mutated closepolicyrev: err=%v", tc.label, err)
					}
					return nil
				}); err != nil {
					t.Fatalf("verify rollback after %s: %v", tc.label, err)
				}
			}
		})
	}
}
