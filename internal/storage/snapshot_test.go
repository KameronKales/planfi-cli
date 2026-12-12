package storage

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/household/memory"
)

type borrowedStore struct{ household.Store }

func (b borrowedStore) Close() error { return nil }

func registerMemoryStore(t *testing.T) (string, household.Store) {
	t.Helper()
	store := memory.New()
	t.Cleanup(func() { store.Close() })
	var suffix [8]byte
	if _, err := rand.Read(suffix[:]); err != nil {
		t.Fatal(err)
	}
	scheme := "snapmem" + hex.EncodeToString(suffix[:])
	if err := Register(scheme, func(context.Context, string) (household.Store, error) {
		return borrowedStore{store}, nil
	}); err != nil {
		t.Fatal(err)
	}
	return scheme + "://household", store
}

type failingUpdateStore struct {
	household.Store
	failAfter int
}

func (s *failingUpdateStore) Close() error { return nil }

func (s *failingUpdateStore) Update(ctx context.Context, fn func(household.Writer) error) error {
	return s.Store.Update(ctx, func(w household.Writer) error {
		return fn(&failingWriter{Writer: w, remaining: s.failAfter})
	})
}

type failingWriter struct {
	household.Writer
	remaining int
}

func (w *failingWriter) Put(k household.Key, v []byte) error {
	if w.remaining == 0 {
		return errors.New("simulated mid-import storage error")
	}
	w.remaining--
	return w.Writer.Put(k, v)
}

func seedMinimalSnapshotSource(t *testing.T, target string) {
	t.Helper()
	ctx := t.Context()
	err := Update(ctx, target, func(w Writer) error {
		if err := Put(w, K("scenario", "base"), ScenarioHeader{Name: "Base", Revision: 1}); err != nil {
			return err
		}
		if err := Put(w, K("assumption", "base", "years"), assumption{Value: "10"}); err != nil {
			return err
		}
		if err := Put(w, K("account", "base", "cash"), account{Value: `{"initialValue":1000}`}); err != nil {
			return err
		}
		if err := Put(w, K("quote", "ACME"), Quote{Price: 12.34, Source: "synthetic"}); err != nil {
			return err
		}
		if err := Put(w, K("original", "abc123"), Original{Data: []byte{0x00, 0x01, 'o', 'k', 0xff}}); err != nil {
			return err
		}
		if err := Put(w, K("receipt", "prices", "", "abc123"), struct{}{}); err != nil {
			return err
		}
		if err := Put(w, K("dataset", "ds-1"), Dataset{Payload: []byte(`{"rows":[1,2,3]}`)}); err != nil {
			return err
		}
		if err := Put(w, K("review", "base", "2024-02-29"), SavedReview{Digest: "ds-1", Report: []byte(`{"ok":true}`)}); err != nil {
			return err
		}
		if err := Put(w, K("inventory", "acct-1"), map[string]any{"revision": 1, "account_json": `{"id":"acct-1"}`}); err != nil {
			return err
		}
		if err := Put(w, K("valuation", "acct-1", "00000000000000000001"), map[string]any{"revision": 1, "account_json": `{"id":"acct-1"}`}); err != nil {
			return err
		}
		if err := Put(w, K("transfer", "xfer-1"), map[string]any{
			"scenario_id":  "base",
			"posted_on":    "2024-02-02",
			"from_account": "budget",
			"to_account":   "brokerage",
			"amount_cents": 100,
		}); err != nil {
			return err
		}
		return Put(w, K("statement", "base", "2024-02-29"), Statement{JSON: `{"asOf":"2024-02-29"}`})
	})
	if err != nil {
		t.Fatal(err)
	}
}

func resignSnapshot(t *testing.T, snap Snapshot) []byte {
	t.Helper()
	digest, err := snapshotChecksum(snap.Format, snap.SchemaVersion, snap.Collections)
	if err != nil {
		t.Fatal(err)
	}
	snap.SHA256 = digest
	raw, err := json.Marshal(snap)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func assertStoreEmpty(t *testing.T, target string) {
	t.Helper()
	v, err := VerifyStore(t.Context(), target)
	if err != nil {
		t.Fatal(err)
	}
	for name, count := range v.Records {
		if name == "history_start" {
			continue
		}
		if count != 0 {
			t.Fatalf("expected empty store, found %d record(s) in %s", count, name)
		}
	}
}

func TestSnapshotExportImportFailureModes(t *testing.T) {
	ctx := t.Context()
	src, _ := registerMemoryStore(t)
	seedMinimalSnapshotSource(t, src)

	var validBuf bytes.Buffer
	expReceipt, err := ExportSnapshot(ctx, src, &validBuf)
	if err != nil {
		t.Fatal(err)
	}
	validBytes := validBuf.Bytes()

	var validSnap Snapshot
	if err := json.Unmarshal(validBytes, &validSnap); err != nil {
		t.Fatal(err)
	}
	if validSnap.Format != SnapshotFormat || validSnap.SHA256 != expReceipt.SHA256 {
		t.Fatalf("unexpected header: %+v vs %+v", validSnap, expReceipt)
	}

	// Build tampered/malformed snapshots with valid checksums to prove
	// structural and referential checks run independent of SHA-256.
	makeMutated := func(mutate func(*Snapshot)) []byte {
		var cp Snapshot
		if err := json.Unmarshal(validBytes, &cp); err != nil {
			t.Fatal(err)
		}
		mutate(&cp)
		return resignSnapshot(t, cp)
	}

	badChecksum := make([]byte, len(validBytes))
	copy(badChecksum, validBytes)
	badChecksum = bytes.Replace(badChecksum, []byte(validSnap.SHA256), []byte(strings.Repeat("0", 64)), 1)

	tamperedPayload := bytes.Replace(validBytes, []byte("ACME"), []byte("EVIL"), 1)

	cases := []struct {
		name  string
		input []byte
		want  string
	}{
		{"empty", []byte("   "), "empty"},
		{"truncated", validBytes[:len(validBytes)/2], "decode snapshot"},
		{"trailing_garbage", append(append([]byte{}, validBytes...), []byte(" {}")...), "trailing data"},
		{"corrupted_sha256", badChecksum, "checksum mismatch"},
		{"tampered_payload", tamperedPayload, "checksum mismatch"},
		{"unknown_field", []byte(`{"format":"HouseholdSnapshot/v1","schema_version":12,"sha256":"` + strings.Repeat("a", 64) + `","collections":[],"extra":1}`), "decode snapshot"},
		{"bad_format", makeMutated(func(s *Snapshot) { s.Format = "HouseholdSnapshot/v2" }), "unsupported snapshot format"},
		{"bad_schema_version", makeMutated(func(s *Snapshot) { s.SchemaVersion = Version + 1 }), "unsupported snapshot schema version"},
		{"unknown_collection", makeMutated(func(s *Snapshot) {
			s.Collections = append(s.Collections, SnapshotCollection{Name: "unknown_bucket", Records: []SnapshotRecord{}})
		}), "unknown snapshot collection"},
		{"duplicate_collection", makeMutated(func(s *Snapshot) {
			s.Collections = append(s.Collections, SnapshotCollection{Name: "quote", Records: []SnapshotRecord{}})
		}), "duplicate snapshot collection"},
		{"wrong_key_arity", makeMutated(func(s *Snapshot) {
			for i := range s.Collections {
				if s.Collections[i].Name == "quote" {
					s.Collections[i].Records[0].Parts = []string{"ACME", "extra"}
				}
			}
		}), "key parts"},
		{"nul_in_key", makeMutated(func(s *Snapshot) {
			for i := range s.Collections {
				if s.Collections[i].Name == "quote" {
					s.Collections[i].Records[0].Parts = []string{"AC\x00ME"}
				}
			}
		}), "invalid key component"},
		{"duplicate_key", makeMutated(func(s *Snapshot) {
			for i := range s.Collections {
				if s.Collections[i].Name == "quote" {
					s.Collections[i].Records = append(s.Collections[i].Records, s.Collections[i].Records[0])
				}
			}
		}), "duplicate key"},
		{"non_object_value", makeMutated(func(s *Snapshot) {
			for i := range s.Collections {
				if s.Collections[i].Name == "quote" {
					s.Collections[i].Records[0].Value = json.RawMessage(`123`)
				}
			}
		}), "must be a JSON object"},
		{"invalid_blob_base64", makeMutated(func(s *Snapshot) {
			for i := range s.Collections {
				if s.Collections[i].Name == "original" {
					s.Collections[i].Records[0].Value = json.RawMessage(`{"original":"not-base64!!!"}`)
				}
			}
		}), "invalid base64 blob"},
		{"invalid_embedded_json", makeMutated(func(s *Snapshot) {
			for i := range s.Collections {
				if s.Collections[i].Name == "assumption" {
					s.Collections[i].Records[0].Value = json.RawMessage(`{"value":"{not-json"}`)
				}
			}
		}), "invalid embedded JSON"},
		{"orphan_assumption", makeMutated(func(s *Snapshot) {
			for i := range s.Collections {
				if s.Collections[i].Name == "assumption" {
					s.Collections[i].Records[0].Parts = []string{"missing-scenario", "years"}
				}
			}
		}), "missing referenced scenario"},
		{"orphan_review_dataset", makeMutated(func(s *Snapshot) {
			for i := range s.Collections {
				if s.Collections[i].Name == "review" {
					s.Collections[i].Records[0].Value = json.RawMessage(`{"history_digest":"missing-ds","report":"e30="}`)
				}
			}
		}), "missing referenced dataset"},
		{"orphan_transfer", makeMutated(func(s *Snapshot) {
			for i := range s.Collections {
				if s.Collections[i].Name == "transfer" {
					s.Collections[i].Records[0].Value = json.RawMessage(`{"scenario_id":"missing","posted_on":"2024-02-02","from_account":"budget","to_account":"brokerage","amount_cents":100}`)
				}
			}
		}), "missing referenced scenario"},
		{"orphan_valuation", makeMutated(func(s *Snapshot) {
			for i := range s.Collections {
				if s.Collections[i].Name == "valuation" {
					s.Collections[i].Records[0].Parts = []string{"missing-acct", "00000000000000000001"}
				}
			}
		}), "missing referenced investment account"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dst, _ := registerMemoryStore(t)
			_, err := ImportSnapshot(ctx, dst, bytes.NewReader(tc.input))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("case %s: got err=%v, want substring %q", tc.name, err, tc.want)
			}
			assertStoreEmpty(t, dst)
		})
	}

	t.Run("size_cap_exceeded", func(t *testing.T) {
		dst, _ := registerMemoryStore(t)
		_, err := importSnapshot(ctx, dst, bytes.NewReader(validBytes), 64)
		if err == nil || !strings.Contains(err.Error(), "exceeds maximum size") {
			t.Fatalf("expected size cap error, got %v", err)
		}
		assertStoreEmpty(t, dst)
	})

	t.Run("non_empty_target_zero_mutation", func(t *testing.T) {
		dst, _ := registerMemoryStore(t)
		if err := Update(ctx, dst, func(w Writer) error {
			return Put(w, K("quote", "KEEP"), Quote{Price: 99.99, Source: "existing"})
		}); err != nil {
			t.Fatal(err)
		}
		_, err := ImportSnapshot(ctx, dst, bytes.NewReader(validBytes))
		if err == nil || !strings.Contains(err.Error(), "already contains household records") {
			t.Fatalf("expected non-empty error, got %v", err)
		}
		var kept Quote
		if err := InspectRecords(ctx, dst, func(r Reader, _ int) error {
			var getErr error
			kept, getErr = Get[Quote](r, K("quote", "KEEP"))
			if _, missingErr := r.Get(K("quote", "ACME")); !errors.Is(missingErr, ErrNotFound) {
				t.Fatalf("imported record leaked into non-empty target: %v", missingErr)
			}
			return getErr
		}); err != nil || kept.Price != 99.99 {
			t.Fatalf("existing record mutated: kept=%+v err=%v", kept, err)
		}
	})

	t.Run("mid_import_write_failure_rolls_back", func(t *testing.T) {
		backing := memory.New()
		t.Cleanup(func() { backing.Close() })
		wrapped := &failingUpdateStore{Store: backing, failAfter: 3}
		var suffix [8]byte
		rand.Read(suffix[:])
		scheme := "snapfail" + hex.EncodeToString(suffix[:])
		if err := Register(scheme, func(context.Context, string) (household.Store, error) { return wrapped, nil }); err != nil {
			t.Fatal(err)
		}
		dst := scheme + "://household"
		_, err := ImportSnapshot(ctx, dst, bytes.NewReader(validBytes))
		if err == nil || !strings.Contains(err.Error(), "simulated mid-import storage error") {
			t.Fatalf("expected simulated write error, got %v", err)
		}
		assertStoreEmpty(t, dst)
	})
}

func TestSnapshotExportFilePrivatePermissionsAndNoOverwrite(t *testing.T) {
	ctx := t.Context()
	src, _ := registerMemoryStore(t)
	seedMinimalSnapshotSource(t, src)

	dir := t.TempDir()
	path := filepath.Join(dir, "household-snapshot.json")
	expReceipt, err := ExportSnapshotFile(ctx, src, path)
	if err != nil {
		t.Fatal(err)
	}
	if expReceipt.Path != path || expReceipt.Format != SnapshotFormat {
		t.Fatalf("unexpected receipt: %+v", expReceipt)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0600 {
		t.Fatalf("snapshot file mode = %o, want 0600", info.Mode().Perm())
	}

	origBytes, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ExportSnapshotFile(ctx, src, path); err == nil {
		t.Fatal("overwrote existing snapshot file")
	}
	afterBytes, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(origBytes, afterBytes) {
		t.Fatal("existing snapshot file changed on rejected overwrite")
	}

	dst, _ := registerMemoryStore(t)
	impReceipt, err := ImportSnapshotFile(ctx, dst, path)
	if err != nil {
		t.Fatal(err)
	}
	if impReceipt.SHA256 != expReceipt.SHA256 || !reflect.DeepEqual(impReceipt.Records, expReceipt.Records) {
		t.Fatalf("receipt mismatch: import=%+v export=%+v", impReceipt, expReceipt)
	}
	srcVerify, err := VerifyStore(ctx, src)
	if err != nil {
		t.Fatal(err)
	}
	dstVerify, err := VerifyStore(ctx, dst)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(srcVerify.Records, dstVerify.Records) {
		t.Fatalf("VerifyStore mismatch: src=%+v dst=%+v", srcVerify.Records, dstVerify.Records)
	}
	if _, err := ImportSnapshotFile(ctx, dst, dir); err == nil {
		t.Fatal("imported a directory")
	}
}

func TestSnapshotCollectionsOutOfOrderImportedInFKOrder(t *testing.T) {
	ctx := t.Context()
	src, _ := registerMemoryStore(t)
	seedMinimalSnapshotSource(t, src)

	var buf bytes.Buffer
	if _, err := ExportSnapshot(ctx, src, &buf); err != nil {
		t.Fatal(err)
	}
	var snap Snapshot
	if err := json.Unmarshal(buf.Bytes(), &snap); err != nil {
		t.Fatal(err)
	}
	// Reverse collection order so child collections appear before parents in JSON.
	for i, j := 0, len(snap.Collections)-1; i < j; i, j = i+1, j-1 {
		snap.Collections[i], snap.Collections[j] = snap.Collections[j], snap.Collections[i]
	}
	reordered := resignSnapshot(t, snap)

	memDst, _ := registerMemoryStore(t)
	if _, err := ImportSnapshot(ctx, memDst, bytes.NewReader(reordered)); err != nil {
		t.Fatalf("memory FK-order import failed: %v", err)
	}

	if sqliteEnabled {
		sqliteDst := filepath.Join(t.TempDir(), "fk-order.sqlite")
		if _, err := ImportSnapshot(ctx, sqliteDst, bytes.NewReader(reordered)); err != nil {
			t.Fatalf("sqlite FK-order import failed: %v", err)
		}
		if _, err := Verify(ctx, sqliteDst); err != nil {
			t.Fatalf("sqlite Verify failed after FK-order import: %v", err)
		}

		// Failed import to a brand-new SQLite path must not leave an empty DB file behind.
		badPath := filepath.Join(t.TempDir(), "should-not-exist.sqlite")
		corrupted := bytes.Replace(reordered, []byte("ACME"), []byte("EVIL"), 1)
		if _, err := ImportSnapshot(ctx, badPath, bytes.NewReader(corrupted)); err == nil {
			t.Fatal("expected corrupted import to fail")
		}
		if _, err := os.Stat(badPath); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("failed import created SQLite file: %v", err)
		}
	}
}
