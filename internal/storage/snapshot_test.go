package storage

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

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

func dumpC1Collections(t *testing.T, ctx context.Context, st household.Store) []revisionDumpEntry {
	t.Helper()
	cols := []string{
		"householdentity", "householdentityrev",
		"estateinstrument", "estateinstrumentrev",
		"ownershipedge", "ownershipedgerev",
	}
	var out []revisionDumpEntry
	if err := st.View(ctx, func(r household.Reader) error {
		for _, c := range cols {
			rows, err := Scan(r, c)
			if err != nil {
				return err
			}
			for _, row := range rows {
				var rec RevisionRecord
				if err := json.Unmarshal(row.Value, &rec); err != nil {
					return err
				}
				out = append(out, revisionDumpEntry{
					Collection: c,
					Parts:      cloneStrings(row.Parts),
					Revision:   rec.Revision,
					Envelope:   rec.Envelope,
				})
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestC1OwnershipCopyAndSnapshotRoundTripAndPreV14Compat(t *testing.T) {
	ctx := t.Context()
	t1 := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 3, 2, 12, 0, 0, 0, time.UTC)

	srcTarget, srcMem := registerMemoryStore(t)
	seedMinimalSnapshotSource(t, srcTarget)
	if err := srcMem.Update(ctx, func(w household.Writer) error {
		if err := writeC1Dual(t, w, "v1/householdentity", "v1/householdentityrev", "alex", 1, "2026-03-01", t1,
			`{"id":"alex","kind":"person","displayName":"Alex Rivera"}`); err != nil {
			return err
		}
		if err := writeC1Dual(t, w, "v1/householdentity", "v1/householdentityrev", "elm-trust", 1, "2026-03-01", t1,
			`{"id":"elm-trust","kind":"trust","displayName":"Elm Trust"}`); err != nil {
			return err
		}
		if err := writeC1Dual(t, w, "v1/householdentity", "v1/householdentityrev", "elm-trust", 2, "2026-03-02", t2,
			`{"id":"elm-trust","kind":"trust","displayName":"Elm Revocable Trust"}`); err != nil {
			return err
		}
		if err := writeC1Dual(t, w, "v1/householdentity", "v1/householdentityrev", "temp-person", 1, "2026-03-01", t1,
			`{"id":"temp-person","kind":"person","displayName":"Temp"}`); err != nil {
			return err
		}
		if err := TombstoneDual(w, DualWriteRequest{
			CurrentCollection:  "v1/householdentity",
			RevisionCollection: "v1/householdentityrev",
			EntityParts:        []string{"temp-person"},
			SchemaVersion:      1,
			Revision:           2,
			EffectiveAt:        "2026-03-02",
			RecordedAt:         t2,
		}); err != nil {
			return err
		}
		if err := writeC1Dual(t, w, "v1/estateinstrument", "v1/estateinstrumentrev", "elm-doc", 1, "2026-03-01", t1,
			`{"id":"elm-doc","kind":"revocable_trust","subjectRefs":["entity:elm-trust"],"appointments":[{"role":"grantor","entityRef":"entity:alex","priority":1}]}`); err != nil {
			return err
		}
		return writeC1Dual(t, w, "v1/ownershipedge", "v1/ownershipedgerev", "account:A%3AB%201", 1, "2026-03-01", t1,
			`{"assetRef":"account:A%3AB%201","currentTitling":{"kind":"individual","holderRefs":["entity:alex"]},"targetTitling":{"kind":"trust","holderRefs":["entity:elm-trust"]},"fundingStatus":"pending","owners":[{"entityRef":"entity:alex","bps":10000}],"beneficiaries":{"applicability":"designated","primary":[{"entityRef":"entity:elm-trust","bps":10000}]}}`)
	}); err != nil {
		t.Fatal(err)
	}

	srcVerify, err := VerifyStore(ctx, srcTarget)
	if err != nil {
		t.Fatalf("VerifyStore(src): %v", err)
	}
	if srcVerify.SchemaVersion != Version || len(srcVerify.Records) != 77 {
		t.Fatalf("VerifyStore(src) = (v%d, %d cols), want (v%d, 77 cols)", srcVerify.SchemaVersion, len(srcVerify.Records), Version)
	}
	srcDump := dumpC1Collections(t, ctx, srcMem)

	// 1. ExportSnapshot -> ImportSnapshot into Memory preserves identical C1 current, history, and tombstones.
	var snapBuf bytes.Buffer
	expReceipt, err := ExportSnapshot(ctx, srcTarget, &snapBuf)
	if err != nil {
		t.Fatalf("ExportSnapshot: %v", err)
	}
	if expReceipt.SchemaVersion != Version || len(expReceipt.Records) != 77 {
		t.Fatalf("ExportSnapshot receipt = (v%d, %d cols), want (v%d, 77 cols)", expReceipt.SchemaVersion, len(expReceipt.Records), Version)
	}

	memSnapDst, memSnapStore := registerMemoryStore(t)
	if _, err := ImportSnapshot(ctx, memSnapDst, bytes.NewReader(snapBuf.Bytes())); err != nil {
		t.Fatalf("ImportSnapshot(memory): %v", err)
	}
	if !reflect.DeepEqual(dumpC1Collections(t, ctx, memSnapStore), srcDump) {
		t.Fatalf("C1 snapshot round-trip into memory diverged")
	}

	// 2. storage.Copy Memory -> Memory preserves identical C1 current, history, and tombstones.
	memCopyDst, memCopyStore := registerMemoryStore(t)
	if err := Copy(ctx, srcTarget, memCopyDst); err != nil {
		t.Fatalf("Copy(memory->memory): %v", err)
	}
	if !reflect.DeepEqual(dumpC1Collections(t, ctx, memCopyStore), srcDump) {
		t.Fatalf("C1 Copy(memory->memory) diverged")
	}

	if sqliteEnabled {
		// 3. Copy Memory -> SQLite -> Snapshot -> SQLite -> Memory full parity.
		sqlCopyPath := filepath.Join(t.TempDir(), "c1-copy.sqlite")
		if err := Copy(ctx, srcTarget, sqlCopyPath); err != nil {
			t.Fatalf("Copy(memory->sqlite): %v", err)
		}
		ver, err := Verify(ctx, sqlCopyPath)
		if err != nil {
			t.Fatalf("Verify(sqlCopy): %v", err)
		}
		wantSQLRecords := make(map[string]int64, len(srcVerify.Records))
		for k, v := range srcVerify.Records {
			wantSQLRecords[k] = v
		}
		wantSQLRecords["history_start"] = 1 // SQLite migration 001.sql seeds singleton history_start row
		if !reflect.DeepEqual(ver.Records, wantSQLRecords) {
			t.Fatalf("Verify(sqlCopy): records=%+v want=%+v", ver.Records, wantSQLRecords)
		}
		sqlCopySt, err := OpenStore(ctx, sqlCopyPath)
		if err != nil {
			t.Fatal(err)
		}
		sqlCopyDump := dumpC1Collections(t, ctx, sqlCopySt)
		sqlCopySt.Close()
		if !reflect.DeepEqual(sqlCopyDump, srcDump) {
			t.Fatalf("C1 Copy(memory->sqlite) diverged")
		}
		sqlSnapDst := filepath.Join(t.TempDir(), "c1-snap.sqlite")
		if _, err := ImportSnapshot(ctx, sqlSnapDst, bytes.NewReader(snapBuf.Bytes())); err != nil {
			t.Fatalf("ImportSnapshot(sqlite): %v", err)
		}
		sqlSt, err := OpenStore(ctx, sqlSnapDst)
		if err != nil {
			t.Fatal(err)
		}
		sqlDump := dumpC1Collections(t, ctx, sqlSt)
		sqlSt.Close()
		if !reflect.DeepEqual(sqlDump, srcDump) {
			t.Fatalf("C1 snapshot round-trip into sqlite diverged")
		}
	}

	// 4. Legacy pre-v14 snapshot compatibility: schema_version=13 omitting all 6 C1 collections imports cleanly with empty C1 tables.
	var legacySnap Snapshot
	if err := json.Unmarshal(snapBuf.Bytes(), &legacySnap); err != nil {
		t.Fatal(err)
	}
	legacySnap.SchemaVersion = 13
	c1Set := map[string]bool{
		"householdentity": true, "householdentityrev": true,
		"estateinstrument": true, "estateinstrumentrev": true,
		"ownershipedge": true, "ownershipedgerev": true,
		"documentref": true, "documentrefrev": true,
		"advisorcontact": true, "advisorcontactrev": true,
	}
	filtered := make([]SnapshotCollection, 0, len(legacySnap.Collections))
	for _, sc := range legacySnap.Collections {
		if !c1Set[sc.Name] {
			filtered = append(filtered, sc)
		}
	}
	legacySnap.Collections = filtered
	legacyRaw := resignSnapshot(t, legacySnap)

	legacyMemDst, _ := registerMemoryStore(t)
	if _, err := ImportSnapshot(ctx, legacyMemDst, bytes.NewReader(legacyRaw)); err != nil {
		t.Fatalf("ImportSnapshot pre-v14 into memory failed: %v", err)
	}
	if ver, err := VerifyStore(ctx, legacyMemDst); err != nil {
		t.Fatalf("VerifyStore after pre-v14 import: %v", err)
	} else {
		for _, col := range []string{"household_entity", "household_entity_revision", "estate_instrument", "estate_instrument_revision", "ownership_edge", "ownership_edge_revision"} {
			if ver.Records[col] != 0 {
				t.Fatalf("pre-v14 snapshot import populated %s = %d, want 0", col, ver.Records[col])
			}
		}
	}
	if sqliteEnabled {
		legacySQLDst := filepath.Join(t.TempDir(), "legacy-pre-v14.sqlite")
		if _, err := ImportSnapshot(ctx, legacySQLDst, bytes.NewReader(legacyRaw)); err != nil {
			t.Fatalf("ImportSnapshot pre-v14 into sqlite failed: %v", err)
		}
		if ver, err := Verify(ctx, legacySQLDst); err != nil || ver.Records["household_entity"] != 0 || ver.Records["ownership_edge"] != 0 {
			t.Fatalf("Verify sqlite after pre-v14 import: err=%v records=%+v", err, ver.Records)
		}
	}

	// 5. Snapshot import rejects C1 divergence (missing revision collection), dangling entity refs, and corrupt bps shares.
	var baseSnap Snapshot
	if err := json.Unmarshal(snapBuf.Bytes(), &baseSnap); err != nil {
		t.Fatal(err)
	}
	t.Run("rejects snapshot with C1 current collection missing companion revision collection", func(t *testing.T) {
		bad := baseSnap
		bad.Collections = make([]SnapshotCollection, 0, len(baseSnap.Collections))
		for _, sc := range baseSnap.Collections {
			if sc.Name == "householdentityrev" {
				continue
			}
			bad.Collections = append(bad.Collections, sc)
		}
		dst, _ := registerMemoryStore(t)
		if _, err := ImportSnapshot(ctx, dst, bytes.NewReader(resignSnapshot(t, bad))); err == nil {
			t.Fatal("expected snapshot missing householdentityrev to be rejected")
		}
	})
	t.Run("rejects snapshot with corrupt C1 bps shares", func(t *testing.T) {
		bad := baseSnap
		bad.Collections = make([]SnapshotCollection, len(baseSnap.Collections))
		for i, sc := range baseSnap.Collections {
			cp := sc
			if sc.Name == "ownershipedge" || sc.Name == "ownershipedgerev" {
				cp.Records = make([]SnapshotRecord, len(sc.Records))
				for j, rec := range sc.Records {
					cp.Records[j] = SnapshotRecord{
						Parts: rec.Parts,
						Value: json.RawMessage(bytes.Replace(rec.Value, []byte(`\"bps\":10000`), []byte(`\"bps\":9999`), 1)),
					}
				}
			}
			bad.Collections[i] = cp
		}
		dst, _ := registerMemoryStore(t)
		if _, err := ImportSnapshot(ctx, dst, bytes.NewReader(resignSnapshot(t, bad))); err == nil {
			t.Fatal("expected snapshot with 9999 bps share sum to be rejected")
		}
	})
}

func dumpC2Collections(t *testing.T, ctx context.Context, st household.Store) []revisionDumpEntry {
	t.Helper()
	c2Cols := []string{
		"documentref", "documentrefrev",
		"advisorcontact", "advisorcontactrev",
	}
	var out []revisionDumpEntry
	if err := st.View(ctx, func(r household.Reader) error {
		for _, col := range c2Cols {
			rows, err := Scan(r, col)
			if err != nil {
				return err
			}
			for _, row := range rows {
				var rec RevisionRecord
				if err := json.Unmarshal(row.Value, &rec); err != nil {
					return err
				}
				out = append(out, revisionDumpEntry{
					Collection: col,
					Parts:      cloneStrings(row.Parts),
					Revision:   rec.Revision,
					Envelope:   rec.Envelope,
				})
			}
		}
		return nil
	}); err != nil {
		t.Fatalf("dumpC2Collections: %v", err)
	}
	return out
}

func TestC2DocumentRefAndAdvisorContactCopySnapshotAndLegacyImportParity(t *testing.T) {
	ctx := t.Context()
	t1 := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 5, 2, 12, 0, 0, 0, time.UTC)
	sha1 := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	sha2 := "fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210"

	srcTarget, srcMem := registerMemoryStore(t)
	if err := srcMem.Update(ctx, func(w household.Writer) error {
		// Active document with superseded revision history and historical link to archived property.
		if err := writeC1Dual(t, w, "v1/documentref", "v1/documentrefrev", "deed-a", 1, "2026-05-01", t1,
			fmt.Sprintf(`{"id":"deed-a","kind":"deed","title":"Demo home deed","uri":"file:///demo/home-deed.pdf","sha256":%q,"effectiveDate":"2026-05-01","linkedRefs":["property:home"]}`, sha1)); err != nil {
			return err
		}
		if err := writeC1Dual(t, w, "v1/documentref", "v1/documentrefrev", "deed-a", 2, "2026-05-02", t2,
			fmt.Sprintf(`{"id":"deed-a","kind":"deed","title":"Demo home deed verified","uri":"file:///demo/home-deed.pdf","sha256":%q,"effectiveDate":"2026-05-01","verifiedAt":"2026-05-02T12:00:00Z","linkedRefs":["property:home"]}`, sha2)); err != nil {
			return err
		}
		// Archived (tombstoned) document_ref.
		if err := writeC1Dual(t, w, "v1/documentref", "v1/documentrefrev", "old-policy", 1, "2026-05-01", t1,
			fmt.Sprintf(`{"id":"old-policy","kind":"policy_dec","title":"Old Policy","uri":"file:///demo/policy.pdf","sha256":%q,"effectiveDate":"2026-05-01","linkedRefs":["policy:umbrella"]}`, sha1)); err != nil {
			return err
		}
		if err := TombstoneDual(w, DualWriteRequest{
			CurrentCollection:  "v1/documentref",
			RevisionCollection: "v1/documentrefrev",
			EntityParts:        []string{"old-policy"},
			SchemaVersion:      1,
			Revision:           2,
			EffectiveAt:        "2026-05-02",
			RecordedAt:         t2,
		}); err != nil {
			return err
		}
		// Active advisor linked to both active doc:deed-a and archived doc:old-policy.
		if err := writeC1Dual(t, w, "v1/advisorcontact", "v1/advisorcontactrev", "pat", 1, "2026-05-01", t1,
			`{"id":"pat","role":"estate_attorney","name":"Pat Lee","firm":"River Law","linkedRefs":["doc:deed-a","doc:old-policy"]}`); err != nil {
			return err
		}
		// Archived (tombstoned) advisor_contact.
		if err := writeC1Dual(t, w, "v1/advisorcontact", "v1/advisorcontactrev", "old-broker", 1, "2026-05-01", t1,
			`{"id":"old-broker","role":"insurance","name":"Former Broker","linkedRefs":[]}`); err != nil {
			return err
		}
		return TombstoneDual(w, DualWriteRequest{
			CurrentCollection:  "v1/advisorcontact",
			RevisionCollection: "v1/advisorcontactrev",
			EntityParts:        []string{"old-broker"},
			SchemaVersion:      1,
			Revision:           2,
			EffectiveAt:        "2026-05-02",
			RecordedAt:         t2,
		})
	}); err != nil {
		t.Fatal(err)
	}

	srcVerify, err := VerifyStore(ctx, srcTarget)
	if err != nil {
		t.Fatalf("VerifyStore(src): %v", err)
	}
	if srcVerify.SchemaVersion != Version || len(srcVerify.Records) != 77 {
		t.Fatalf("VerifyStore(src) = (v%d, %d cols), want (v%d, 77 cols)", srcVerify.SchemaVersion, len(srcVerify.Records), Version)
	}
	srcDump := dumpC2Collections(t, ctx, srcMem)

	// 1. ExportSnapshot -> ImportSnapshot into Memory preserves identical C2 active, superseded, and tombstoned rows.
	var snapBuf bytes.Buffer
	expReceipt, err := ExportSnapshot(ctx, srcTarget, &snapBuf)
	if err != nil {
		t.Fatalf("ExportSnapshot: %v", err)
	}
	if expReceipt.SchemaVersion != Version || len(expReceipt.Records) != 77 {
		t.Fatalf("ExportSnapshot receipt = (v%d, %d cols), want (v%d, 77 cols)", expReceipt.SchemaVersion, len(expReceipt.Records), Version)
	}

	memSnapDst, memSnapStore := registerMemoryStore(t)
	if _, err := ImportSnapshot(ctx, memSnapDst, bytes.NewReader(snapBuf.Bytes())); err != nil {
		t.Fatalf("ImportSnapshot(memory): %v", err)
	}
	if !reflect.DeepEqual(dumpC2Collections(t, ctx, memSnapStore), srcDump) {
		t.Fatalf("C2 snapshot round-trip into memory diverged")
	}

	// 2. storage.Copy Memory -> Memory preserves identical C2 rows.
	memCopyDst, memCopyStore := registerMemoryStore(t)
	if err := Copy(ctx, srcTarget, memCopyDst); err != nil {
		t.Fatalf("Copy(memory->memory): %v", err)
	}
	if !reflect.DeepEqual(dumpC2Collections(t, ctx, memCopyStore), srcDump) {
		t.Fatalf("C2 Copy(memory->memory) diverged")
	}

	if sqliteEnabled {
		// 3. Copy Memory -> SQLite -> Snapshot -> SQLite -> Memory parity.
		sqlCopyPath := filepath.Join(t.TempDir(), "c2-copy.sqlite")
		if err := Copy(ctx, srcTarget, sqlCopyPath); err != nil {
			t.Fatalf("Copy(memory->sqlite): %v", err)
		}
		ver, err := Verify(ctx, sqlCopyPath)
		if err != nil {
			t.Fatalf("Verify(sqlCopy): %v", err)
		}
		if ver.Records["document_ref"] != 1 || ver.Records["document_ref_revision"] != 4 ||
			ver.Records["advisor_contact"] != 1 || ver.Records["advisor_contact_revision"] != 3 {
			t.Fatalf("Verify(sqlCopy) unexpected C2 counts: %+v", ver.Records)
		}
		sqlCopySt, err := OpenStore(ctx, sqlCopyPath)
		if err != nil {
			t.Fatal(err)
		}
		sqlCopyDump := dumpC2Collections(t, ctx, sqlCopySt)
		sqlCopySt.Close()
		if !reflect.DeepEqual(sqlCopyDump, srcDump) {
			t.Fatalf("C2 Copy(memory->sqlite) diverged")
		}

		sqlSnapDst := filepath.Join(t.TempDir(), "c2-snap.sqlite")
		if _, err := ImportSnapshot(ctx, sqlSnapDst, bytes.NewReader(snapBuf.Bytes())); err != nil {
			t.Fatalf("ImportSnapshot(sqlite): %v", err)
		}
		sqlSt, err := OpenStore(ctx, sqlSnapDst)
		if err != nil {
			t.Fatal(err)
		}
		sqlDump := dumpC2Collections(t, ctx, sqlSt)
		sqlSt.Close()
		if !reflect.DeepEqual(sqlDump, srcDump) {
			t.Fatalf("C2 snapshot round-trip into sqlite diverged")
		}
	}

	// 4. Legacy pre-C2 (schema_version=14) snapshot omitting all 4 C2 collections imports cleanly as empty.
	var legacySnap Snapshot
	if err := json.Unmarshal(snapBuf.Bytes(), &legacySnap); err != nil {
		t.Fatal(err)
	}
	legacySnap.SchemaVersion = 14
	c2Set := map[string]bool{
		"documentref": true, "documentrefrev": true,
		"advisorcontact": true, "advisorcontactrev": true,
	}
	filtered := make([]SnapshotCollection, 0, len(legacySnap.Collections))
	for _, sc := range legacySnap.Collections {
		if !c2Set[sc.Name] {
			filtered = append(filtered, sc)
		}
	}
	legacySnap.Collections = filtered
	legacyRaw := resignSnapshot(t, legacySnap)

	legacyMemDst, _ := registerMemoryStore(t)
	if _, err := ImportSnapshot(ctx, legacyMemDst, bytes.NewReader(legacyRaw)); err != nil {
		t.Fatalf("ImportSnapshot pre-v15 into memory failed: %v", err)
	}
	if ver, err := VerifyStore(ctx, legacyMemDst); err != nil {
		t.Fatalf("VerifyStore after pre-v15 import: %v", err)
	} else {
		for _, col := range []string{"document_ref", "document_ref_revision", "advisor_contact", "advisor_contact_revision"} {
			if ver.Records[col] != 0 {
				t.Fatalf("pre-v15 snapshot import populated %s = %d, want 0", col, ver.Records[col])
			}
		}
	}
	if sqliteEnabled {
		legacySQLDst := filepath.Join(t.TempDir(), "legacy-pre-v15.sqlite")
		if _, err := ImportSnapshot(ctx, legacySQLDst, bytes.NewReader(legacyRaw)); err != nil {
			t.Fatalf("ImportSnapshot pre-v15 into sqlite failed: %v", err)
		}
		if ver, err := Verify(ctx, legacySQLDst); err != nil ||
			ver.Records["document_ref"] != 0 || ver.Records["document_ref_revision"] != 0 ||
			ver.Records["advisor_contact"] != 0 || ver.Records["advisor_contact_revision"] != 0 {
			t.Fatalf("Verify sqlite after pre-v15 import: err=%v records=%+v", err, ver.Records)
		}
	}

	// 5. Snapshot import rejects C2 divergence (missing companion revision collection) and invalid URI payloads.
	var baseSnap Snapshot
	if err := json.Unmarshal(snapBuf.Bytes(), &baseSnap); err != nil {
		t.Fatal(err)
	}
	t.Run("rejects snapshot with C2 current collection missing companion revision collection", func(t *testing.T) {
		bad := baseSnap
		bad.Collections = make([]SnapshotCollection, 0, len(baseSnap.Collections))
		for _, sc := range baseSnap.Collections {
			if sc.Name == "documentrefrev" {
				continue
			}
			bad.Collections = append(bad.Collections, sc)
		}
		dst, _ := registerMemoryStore(t)
		if _, err := ImportSnapshot(ctx, dst, bytes.NewReader(resignSnapshot(t, bad))); err == nil {
			t.Fatal("expected snapshot missing documentrefrev to be rejected")
		}
	})
	t.Run("rejects snapshot with non-file URI in document_ref", func(t *testing.T) {
		bad := baseSnap
		bad.Collections = make([]SnapshotCollection, len(baseSnap.Collections))
		for i, sc := range baseSnap.Collections {
			cp := sc
			if sc.Name == "documentref" || sc.Name == "documentrefrev" {
				cp.Records = make([]SnapshotRecord, len(sc.Records))
				for j, rec := range sc.Records {
					cp.Records[j] = SnapshotRecord{
						Parts: rec.Parts,
						Value: json.RawMessage(bytes.ReplaceAll(rec.Value, []byte(`file:///demo/home-deed.pdf`), []byte(`https://example.com/deed.pdf`))),
					}
				}
			}
			bad.Collections[i] = cp
		}
		dst, _ := registerMemoryStore(t)
		if _, err := ImportSnapshot(ctx, dst, bytes.NewReader(resignSnapshot(t, bad))); err == nil {
			t.Fatal("expected snapshot with https URI in document_ref to be rejected")
		}
	})
}

func TestCopySnapshotVerifyC3OtherAssetsAndLegacyImport(t *testing.T) {
	ctx := t.Context()
	t1 := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 6, 2, 12, 0, 0, 0, time.UTC)

	srcTarget, srcMem := registerMemoryStore(t)
	if err := srcMem.Update(ctx, func(w household.Writer) error {
		// Active OtherAsset superseded rev 1 -> rev 2.
		if err := writeC1Dual(t, w, "v1/otherasset", "v1/otherassetrev", "cedar-llc", 1, "2026-06-01", t1,
			`{"id":"cedar-llc","kind":"private_business","name":"Cedar Holdings LLC","valuationUsd":{"currency":"USD","amount":"250000.07"},"valuedAsOf":"2026-06-01","costBasisUsd":{"currency":"USD","amount":"50000.00"},"documentRefIds":["doc-oa"]}`); err != nil {
			return err
		}
		if err := writeC1Dual(t, w, "v1/otherasset", "v1/otherassetrev", "cedar-llc", 2, "2026-06-02", t2,
			`{"id":"cedar-llc","kind":"private_business","name":"Cedar Holdings LLC","valuationUsd":{"currency":"USD","amount":"275000.13"},"valuedAsOf":"2026-06-02","costBasisUsd":{"currency":"USD","amount":"50000.00"},"documentRefIds":["doc-oa","doc-val"]}`); err != nil {
			return err
		}
		// Unvalued active crypto_custody asset.
		if err := writeC1Dual(t, w, "v1/otherasset", "v1/otherassetrev", "vault-cold", 1, "2026-06-01", t1,
			`{"id":"vault-cold","kind":"crypto_custody","name":"Cold Vault","custodyNote":"Hardware wallet in bank box"}`); err != nil {
			return err
		}
		// Archived (tombstoned) vehicle preserving full history.
		if err := writeC1Dual(t, w, "v1/otherasset", "v1/otherassetrev", "sold-car", 1, "2026-06-01", t1,
			`{"id":"sold-car","kind":"vehicle","name":"2021 Sedan","valuationUsd":{"currency":"USD","amount":"18500.00"},"valuedAsOf":"2026-06-01"}`); err != nil {
			return err
		}
		return TombstoneDual(w, DualWriteRequest{
			CurrentCollection:  "v1/otherasset",
			RevisionCollection: "v1/otherassetrev",
			EntityParts:        []string{"sold-car"},
			SchemaVersion:      1,
			Revision:           2,
			EffectiveAt:        "2026-06-02",
			RecordedAt:         t2,
		})
	}); err != nil {
		t.Fatal(err)
	}

	dumpC3 := func(t *testing.T, target string) []revisionDumpEntry {
		t.Helper()
		var out []revisionDumpEntry
		if err := InspectRecords(ctx, target, func(r Reader, _ int) error {
			for _, col := range []string{"otherasset", "otherassetrev"} {
				rows, err := Scan(r, col)
				if err != nil {
					return err
				}
				for _, row := range rows {
					var rec RevisionRecord
					if err := json.Unmarshal(row.Value, &rec); err != nil {
						return err
					}
					out = append(out, revisionDumpEntry{
						Collection: col,
						Parts:      cloneStrings(row.Parts),
						Revision:   rec.Revision,
						Envelope:   rec.Envelope,
					})
				}
			}
			return nil
		}); err != nil {
			t.Fatalf("dumpC3(%s): %v", target, err)
		}
		return out
	}

	// 1. Export HouseholdSnapshot/v1 from memory source.
	var snapBuf bytes.Buffer
	expReceipt, err := ExportSnapshot(ctx, srcTarget, &snapBuf)
	if err != nil {
		t.Fatalf("ExportSnapshot: %v", err)
	}
	if expReceipt.SchemaVersion != Version ||
		expReceipt.Records["other_asset"] != 2 ||
		expReceipt.Records["other_asset_revision"] != 5 {
		t.Fatalf("unexpected C3 export receipt: %+v", expReceipt)
	}
	wantDump := dumpC3(t, srcTarget)

	// 2. Round-trip through HouseholdSnapshot/v1 -> Memory and Copy -> Memory.
	memSnapDst, _ := registerMemoryStore(t)
	if _, err := ImportSnapshot(ctx, memSnapDst, bytes.NewReader(snapBuf.Bytes())); err != nil {
		t.Fatalf("ImportSnapshot -> memory: %v", err)
	}
	if ver, err := VerifyStore(ctx, memSnapDst); err != nil || ver.Records["other_asset"] != 2 || ver.Records["other_asset_revision"] != 5 {
		t.Fatalf("VerifyStore(memSnapDst): err=%v rec=%+v", err, ver.Records)
	}
	if !reflect.DeepEqual(dumpC3(t, memSnapDst), wantDump) {
		t.Fatalf("memory snapshot round-trip C3 dump mismatch")
	}

	memCopyDst, _ := registerMemoryStore(t)
	if err := Copy(ctx, srcTarget, memCopyDst); err != nil {
		t.Fatalf("Copy memory -> memory: %v", err)
	}
	if !reflect.DeepEqual(dumpC3(t, memCopyDst), wantDump) {
		t.Fatalf("memory Copy C3 dump mismatch")
	}

	// 3. Round-trip through SQLite via both Copy and HouseholdSnapshot/v1 when enabled.
	if sqliteEnabled {
		sqlCopyDst := filepath.Join(t.TempDir(), "c3-copy.sqlite")
		if err := Copy(ctx, srcTarget, sqlCopyDst); err != nil {
			t.Fatalf("Copy memory -> sqlite: %v", err)
		}
		if ver, err := Verify(ctx, sqlCopyDst); err != nil || ver.Records["other_asset"] != 2 || ver.Records["other_asset_revision"] != 5 {
			t.Fatalf("Verify(sqlCopyDst): err=%v rec=%+v", err, ver.Records)
		}
		if !reflect.DeepEqual(dumpC3(t, sqlCopyDst), wantDump) {
			t.Fatalf("sqlite Copy C3 dump mismatch")
		}

		sqlSnapDst := filepath.Join(t.TempDir(), "c3-snap.sqlite")
		if _, err := ImportSnapshot(ctx, sqlSnapDst, bytes.NewReader(snapBuf.Bytes())); err != nil {
			t.Fatalf("ImportSnapshot -> sqlite: %v", err)
		}
		if ver, err := Verify(ctx, sqlSnapDst); err != nil || ver.Records["other_asset"] != 2 || ver.Records["other_asset_revision"] != 5 {
			t.Fatalf("Verify(sqlSnapDst): err=%v rec=%+v", err, ver.Records)
		}
		if !reflect.DeepEqual(dumpC3(t, sqlSnapDst), wantDump) {
			t.Fatalf("sqlite snapshot round-trip C3 dump mismatch")
		}
	}

	// 4. Legacy pre-C3 (schema_version=15) snapshot omitting otherasset/otherassetrev imports cleanly as empty.
	var legacySnap Snapshot
	if err := json.Unmarshal(snapBuf.Bytes(), &legacySnap); err != nil {
		t.Fatal(err)
	}
	legacySnap.SchemaVersion = 15
	c3Set := map[string]bool{"otherasset": true, "otherassetrev": true}
	filtered := make([]SnapshotCollection, 0, len(legacySnap.Collections))
	for _, sc := range legacySnap.Collections {
		if !c3Set[sc.Name] {
			filtered = append(filtered, sc)
		}
	}
	legacySnap.Collections = filtered
	legacyRaw := resignSnapshot(t, legacySnap)

	legacyMemDst, _ := registerMemoryStore(t)
	if _, err := ImportSnapshot(ctx, legacyMemDst, bytes.NewReader(legacyRaw)); err != nil {
		t.Fatalf("ImportSnapshot pre-v16 into memory failed: %v", err)
	}
	if ver, err := VerifyStore(ctx, legacyMemDst); err != nil {
		t.Fatalf("VerifyStore after pre-v16 import: %v", err)
	} else if ver.Records["other_asset"] != 0 || ver.Records["other_asset_revision"] != 0 {
		t.Fatalf("pre-v16 snapshot import populated C3 records: %+v", ver.Records)
	}
	if sqliteEnabled {
		legacySQLDst := filepath.Join(t.TempDir(), "legacy-pre-v16.sqlite")
		if _, err := ImportSnapshot(ctx, legacySQLDst, bytes.NewReader(legacyRaw)); err != nil {
			t.Fatalf("ImportSnapshot pre-v16 into sqlite failed: %v", err)
		}
		if ver, err := Verify(ctx, legacySQLDst); err != nil ||
			ver.Records["other_asset"] != 0 || ver.Records["other_asset_revision"] != 0 {
			t.Fatalf("Verify sqlite after pre-v16 import: err=%v records=%+v", err, ver.Records)
		}
	}

	// 5. Snapshot import rejects C3 divergence (missing companion revision collection) and invalid payload.
	var baseSnap Snapshot
	if err := json.Unmarshal(snapBuf.Bytes(), &baseSnap); err != nil {
		t.Fatal(err)
	}
	t.Run("rejects snapshot with otherasset missing companion otherassetrev", func(t *testing.T) {
		bad := baseSnap
		bad.Collections = make([]SnapshotCollection, 0, len(baseSnap.Collections))
		for _, sc := range baseSnap.Collections {
			if sc.Name == "otherassetrev" {
				continue
			}
			bad.Collections = append(bad.Collections, sc)
		}
		dst, _ := registerMemoryStore(t)
		if _, err := ImportSnapshot(ctx, dst, bytes.NewReader(resignSnapshot(t, bad))); err == nil {
			t.Fatal("expected snapshot missing otherassetrev to be rejected")
		}
	})
	t.Run("rejects snapshot with invalid OtherAsset kind", func(t *testing.T) {
		bad := baseSnap
		bad.Collections = make([]SnapshotCollection, len(baseSnap.Collections))
		for i, sc := range baseSnap.Collections {
			cp := sc
			if sc.Name == "otherasset" || sc.Name == "otherassetrev" {
				cp.Records = make([]SnapshotRecord, len(sc.Records))
				for j, rec := range sc.Records {
					cp.Records[j] = SnapshotRecord{
						Parts: rec.Parts,
						Value: json.RawMessage(bytes.ReplaceAll(rec.Value, []byte(`private_business`), []byte(`invalid_kind`))),
					}
				}
			}
			bad.Collections[i] = cp
		}
		dst, _ := registerMemoryStore(t)
		if _, err := ImportSnapshot(ctx, dst, bytes.NewReader(resignSnapshot(t, bad))); err == nil {
			t.Fatal("expected snapshot with invalid OtherAsset kind to be rejected")
		}
	})
}

func TestSnapshotAndCopyC4InsurancePolicyRoundTripAndLegacyPreV17Import(t *testing.T) {
	ctx := t.Context()
	t1 := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 6, 2, 12, 0, 0, 0, time.UTC)

	srcTarget, srcMem := registerMemoryStore(t)
	if err := srcMem.Update(ctx, func(w household.Writer) error {
		// Active term_life policy superseded rev 1 -> rev 2.
		if err := writeC1Dual(t, w, "v1/insurancepolicy", "v1/insurancepolicyrev", "pol-term-1", 1, "2026-06-01", t1,
			`{"id":"pol-term-1","kind":"term_life","carrier":"Synthetic Mutual Life","policyNumber":"POL-TERM-100","employerSponsored":false,"insuredEntityId":"alex","ownerEntityId":"alex","coverageAmount":{"currency":"USD","amount":"1000000.00"},"deductible":{"currency":"USD","amount":"0.00"},"annualPremium":{"currency":"USD","amount":"1450.25"},"renewalDate":"2026-10-01","termEndDate":"2041-10-01","beneficiaries":{"primary":[{"entityId":"jordan","bps":10000}]},"documentRefIds":["doc-dec-1"]}`); err != nil {
			return err
		}
		if err := writeC1Dual(t, w, "v1/insurancepolicy", "v1/insurancepolicyrev", "pol-term-1", 2, "2026-06-02", t2,
			`{"id":"pol-term-1","kind":"term_life","carrier":"Synthetic Mutual Life","policyNumber":"POL-TERM-100","employerSponsored":false,"insuredEntityId":"alex","ownerEntityId":"trust-family","coverageAmount":{"currency":"USD","amount":"1250000.00"},"deductible":{"currency":"USD","amount":"0.00"},"annualPremium":{"currency":"USD","amount":"1625.50"},"renewalDate":"2026-10-01","termEndDate":"2041-10-01","beneficiaries":{"primary":[{"entityId":"casey","bps":4000},{"entityId":"jordan","bps":6000}]},"documentRefIds":["doc-dec-1","doc-dec-2"]}`); err != nil {
			return err
		}
		// Active employer-sponsored disability policy.
		if err := writeC1Dual(t, w, "v1/insurancepolicy", "v1/insurancepolicyrev", "pol-group-ltd", 1, "2026-06-01", t1,
			`{"id":"pol-group-ltd","kind":"disability","carrier":"Synthetic Group Benefits","policyNumber":"GRP-LTD-88","employerSponsored":true,"insuredEntityId":"alex","ownerEntityId":"alex","coverageAmount":{"currency":"USD","amount":"180000.00"},"deductible":{"currency":"USD","amount":"0.00"},"annualPremium":{"currency":"USD","amount":"0.00"},"renewalDate":"2027-01-01"}`); err != nil {
			return err
		}
		// Archived (tombstoned) auto policy preserving full revision history.
		if err := writeC1Dual(t, w, "v1/insurancepolicy", "v1/insurancepolicyrev", "pol-old-auto", 1, "2026-06-01", t1,
			`{"id":"pol-old-auto","kind":"auto","carrier":"Synthetic Auto Mutual","policyNumber":"AU-90","employerSponsored":false,"insuredEntityId":"alex","ownerEntityId":"alex","coverageAmount":{"currency":"USD","amount":"300000.00"},"deductible":{"currency":"USD","amount":"1000.00"},"annualPremium":{"currency":"USD","amount":"1400.00"},"renewalDate":"2026-08-01"}`); err != nil {
			return err
		}
		return TombstoneDual(w, DualWriteRequest{
			CurrentCollection:  "v1/insurancepolicy",
			RevisionCollection: "v1/insurancepolicyrev",
			EntityParts:        []string{"pol-old-auto"},
			SchemaVersion:      1,
			Revision:           2,
			EffectiveAt:        "2026-06-02",
			RecordedAt:         t2,
		})
	}); err != nil {
		t.Fatal(err)
	}

	dumpC4 := func(t *testing.T, target string) []revisionDumpEntry {
		t.Helper()
		var out []revisionDumpEntry
		if err := InspectRecords(ctx, target, func(r Reader, _ int) error {
			for _, col := range []string{"insurancepolicy", "insurancepolicyrev"} {
				rows, err := Scan(r, col)
				if err != nil {
					return err
				}
				for _, row := range rows {
					var rec RevisionRecord
					if err := json.Unmarshal(row.Value, &rec); err != nil {
						return err
					}
					out = append(out, revisionDumpEntry{
						Collection: col,
						Parts:      cloneStrings(row.Parts),
						Revision:   rec.Revision,
						Envelope:   rec.Envelope,
					})
				}
			}
			return nil
		}); err != nil {
			t.Fatalf("dumpC4(%s): %v", target, err)
		}
		return out
	}

	// 1. Export HouseholdSnapshot/v1 from memory source.
	var snapBuf bytes.Buffer
	expReceipt, err := ExportSnapshot(ctx, srcTarget, &snapBuf)
	if err != nil {
		t.Fatalf("ExportSnapshot: %v", err)
	}
	if expReceipt.SchemaVersion != Version ||
		expReceipt.Records["insurance_policy"] != 2 ||
		expReceipt.Records["insurance_policy_revision"] != 5 {
		t.Fatalf("unexpected C4 export receipt: %+v", expReceipt)
	}
	wantDump := dumpC4(t, srcTarget)

	// 2. Round-trip through HouseholdSnapshot/v1 -> Memory and Copy -> Memory.
	memSnapDst, _ := registerMemoryStore(t)
	if _, err := ImportSnapshot(ctx, memSnapDst, bytes.NewReader(snapBuf.Bytes())); err != nil {
		t.Fatalf("ImportSnapshot -> memory: %v", err)
	}
	if ver, err := VerifyStore(ctx, memSnapDst); err != nil || ver.Records["insurance_policy"] != 2 || ver.Records["insurance_policy_revision"] != 5 {
		t.Fatalf("VerifyStore(memSnapDst): err=%v rec=%+v", err, ver.Records)
	}
	if !reflect.DeepEqual(dumpC4(t, memSnapDst), wantDump) {
		t.Fatalf("memory snapshot round-trip C4 dump mismatch")
	}

	memCopyDst, _ := registerMemoryStore(t)
	if err := Copy(ctx, srcTarget, memCopyDst); err != nil {
		t.Fatalf("Copy memory -> memory: %v", err)
	}
	if !reflect.DeepEqual(dumpC4(t, memCopyDst), wantDump) {
		t.Fatalf("memory Copy C4 dump mismatch")
	}

	// 3. Round-trip through SQLite via both Copy and HouseholdSnapshot/v1 when enabled.
	if sqliteEnabled {
		sqlCopyDst := filepath.Join(t.TempDir(), "c4-copy.sqlite")
		if err := Copy(ctx, srcTarget, sqlCopyDst); err != nil {
			t.Fatalf("Copy memory -> sqlite: %v", err)
		}
		if ver, err := Verify(ctx, sqlCopyDst); err != nil || ver.Records["insurance_policy"] != 2 || ver.Records["insurance_policy_revision"] != 5 {
			t.Fatalf("Verify(sqlCopyDst): err=%v rec=%+v", err, ver.Records)
		}
		if !reflect.DeepEqual(dumpC4(t, sqlCopyDst), wantDump) {
			t.Fatalf("sqlite Copy C4 dump mismatch")
		}

		sqlSnapDst := filepath.Join(t.TempDir(), "c4-snap.sqlite")
		if _, err := ImportSnapshot(ctx, sqlSnapDst, bytes.NewReader(snapBuf.Bytes())); err != nil {
			t.Fatalf("ImportSnapshot -> sqlite: %v", err)
		}
		if ver, err := Verify(ctx, sqlSnapDst); err != nil || ver.Records["insurance_policy"] != 2 || ver.Records["insurance_policy_revision"] != 5 {
			t.Fatalf("Verify(sqlSnapDst): err=%v rec=%+v", err, ver.Records)
		}
		if !reflect.DeepEqual(dumpC4(t, sqlSnapDst), wantDump) {
			t.Fatalf("sqlite snapshot round-trip C4 dump mismatch")
		}
	}

	// 4. Legacy pre-C4 (schema_version=16) snapshot omitting insurancepolicy/insurancepolicyrev imports cleanly as empty.
	var legacySnap Snapshot
	if err := json.Unmarshal(snapBuf.Bytes(), &legacySnap); err != nil {
		t.Fatal(err)
	}
	legacySnap.SchemaVersion = 16
	c4Set := map[string]bool{"insurancepolicy": true, "insurancepolicyrev": true}
	filtered := make([]SnapshotCollection, 0, len(legacySnap.Collections))
	for _, sc := range legacySnap.Collections {
		if !c4Set[sc.Name] {
			filtered = append(filtered, sc)
		}
	}
	legacySnap.Collections = filtered
	legacyRaw := resignSnapshot(t, legacySnap)

	legacyMemDst, _ := registerMemoryStore(t)
	if _, err := ImportSnapshot(ctx, legacyMemDst, bytes.NewReader(legacyRaw)); err != nil {
		t.Fatalf("ImportSnapshot pre-v17 into memory failed: %v", err)
	}
	if ver, err := VerifyStore(ctx, legacyMemDst); err != nil {
		t.Fatalf("VerifyStore after pre-v17 import: %v", err)
	} else if ver.Records["insurance_policy"] != 0 || ver.Records["insurance_policy_revision"] != 0 {
		t.Fatalf("pre-v17 snapshot import populated C4 records: %+v", ver.Records)
	}
	if sqliteEnabled {
		legacySQLDst := filepath.Join(t.TempDir(), "legacy-pre-v17.sqlite")
		if _, err := ImportSnapshot(ctx, legacySQLDst, bytes.NewReader(legacyRaw)); err != nil {
			t.Fatalf("ImportSnapshot pre-v17 into sqlite failed: %v", err)
		}
		if ver, err := Verify(ctx, legacySQLDst); err != nil ||
			ver.Records["insurance_policy"] != 0 || ver.Records["insurance_policy_revision"] != 0 {
			t.Fatalf("Verify sqlite after pre-v17 import: err=%v records=%+v", err, ver.Records)
		}
	}

	// 5. Snapshot import rejects C4 divergence, future schemaVersion, and invalid InsurancePolicy payloads.
	var baseSnap Snapshot
	if err := json.Unmarshal(snapBuf.Bytes(), &baseSnap); err != nil {
		t.Fatal(err)
	}
	t.Run("rejects snapshot with insurancepolicy missing companion insurancepolicyrev", func(t *testing.T) {
		bad := baseSnap
		bad.Collections = make([]SnapshotCollection, 0, len(baseSnap.Collections))
		for _, sc := range baseSnap.Collections {
			if sc.Name == "insurancepolicyrev" {
				continue
			}
			bad.Collections = append(bad.Collections, sc)
		}
		dst, _ := registerMemoryStore(t)
		if _, err := ImportSnapshot(ctx, dst, bytes.NewReader(resignSnapshot(t, bad))); err == nil {
			t.Fatal("expected snapshot missing insurancepolicyrev to be rejected")
		}
	})
	t.Run("rejects snapshot with invalid InsurancePolicy kind", func(t *testing.T) {
		bad := baseSnap
		bad.Collections = make([]SnapshotCollection, len(baseSnap.Collections))
		for i, sc := range baseSnap.Collections {
			cp := sc
			if sc.Name == "insurancepolicy" || sc.Name == "insurancepolicyrev" {
				cp.Records = make([]SnapshotRecord, len(sc.Records))
				for j, rec := range sc.Records {
					cp.Records[j] = SnapshotRecord{
						Parts: rec.Parts,
						Value: json.RawMessage(bytes.ReplaceAll(rec.Value, []byte(`term_life`), []byte(`invalid_kind`))),
					}
				}
			}
			bad.Collections[i] = cp
		}
		dst, _ := registerMemoryStore(t)
		if _, err := ImportSnapshot(ctx, dst, bytes.NewReader(resignSnapshot(t, bad))); err == nil {
			t.Fatal("expected snapshot with invalid InsurancePolicy kind to be rejected")
		}
	})
	t.Run("rejects snapshot with future schemaVersion on InsurancePolicy", func(t *testing.T) {
		bad := baseSnap
		bad.Collections = make([]SnapshotCollection, len(baseSnap.Collections))
		for i, sc := range baseSnap.Collections {
			cp := sc
			if sc.Name == "insurancepolicy" || sc.Name == "insurancepolicyrev" {
				cp.Records = make([]SnapshotRecord, len(sc.Records))
				for j, rec := range sc.Records {
					cp.Records[j] = SnapshotRecord{
						Parts: rec.Parts,
						Value: json.RawMessage(bytes.ReplaceAll(rec.Value, []byte(`\"schemaVersion\":1`), []byte(`\"schemaVersion\":2`))),
					}
				}
			}
			bad.Collections[i] = cp
		}
		dst, _ := registerMemoryStore(t)
		if _, err := ImportSnapshot(ctx, dst, bytes.NewReader(resignSnapshot(t, bad))); err == nil {
			t.Fatal("expected snapshot with future schemaVersion on InsurancePolicy to be rejected")
		}
	})
}

func TestSnapshotAndCopyC5HouseholdMandateRoundTripAndLegacyPreV18Import(t *testing.T) {
	ctx := t.Context()
	t1 := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 6, 2, 12, 0, 0, 0, time.UTC)
	t3 := time.Date(2026, 6, 3, 12, 0, 0, 0, time.UTC)

	rev1Payload := `{"cashReserveFloor":{"currency":"USD","amount":"25000.00"},"cashReserveTarget":{"currency":"USD","amount":"40000.00"},"monthlyInvestTarget":{"currency":"USD","amount":"2500.00"},"allocationTargets":[{"assetClass":"bonds","targetBps":3000,"bandBps":500},{"assetClass":"us_equity","targetBps":7000,"bandBps":500}],"maxSingleStockBps":1000,"minUmbrellaCoverageRatioBps":10000,"taxPriorityOrder":["emergency_cash","401k_match","hsa","taxable_brokerage"],"alertMaterialityUsd":{"currency":"USD","amount":"500.00"},"familyPriorities":["Keep six months of runway"]}`
	rev2Payload := `{"cashReserveFloor":{"currency":"USD","amount":"30000.00"},"cashReserveTarget":{"currency":"USD","amount":"50000.00"},"monthlyInvestTarget":{"currency":"USD","amount":"3000.00"},"allocationTargets":[{"assetClass":"bonds","targetBps":2500,"bandBps":400},{"assetClass":"intl_equity","targetBps":1500,"bandBps":400},{"assetClass":"us_equity","targetBps":6000,"bandBps":500}],"maxSingleStockBps":1000,"minUmbrellaCoverageRatioBps":15000,"taxPriorityOrder":["emergency_cash","401k_match","hsa","roth_ira","taxable_brokerage"],"alertMaterialityUsd":{"currency":"USD","amount":"750.00"},"familyPriorities":[]}`

	dumpC5 := func(t *testing.T, target string) []revisionDumpEntry {
		t.Helper()
		var out []revisionDumpEntry
		if err := InspectRecords(ctx, target, func(r Reader, _ int) error {
			for _, col := range []string{"householdmandate", "householdmandaterev"} {
				rows, err := Scan(r, col)
				if err != nil {
					return err
				}
				for _, row := range rows {
					var rec RevisionRecord
					if err := json.Unmarshal(row.Value, &rec); err != nil {
						return err
					}
					out = append(out, revisionDumpEntry{
						Collection: col,
						Parts:      cloneStrings(row.Parts),
						Revision:   rec.Revision,
						Envelope:   rec.Envelope,
					})
				}
			}
			return nil
		}); err != nil {
			t.Fatalf("dumpC5(%s): %v", target, err)
		}
		return out
	}

	// 1. Active + superseded singleton round-trip across Memory, Copy, Snapshot, and SQLite.
	srcTarget, srcMem := registerMemoryStore(t)
	if err := srcMem.Update(ctx, func(w household.Writer) error {
		if err := writeC1Dual(t, w, "v1/householdmandate", "v1/householdmandaterev", "default", 1, "2026-06-01", t1, rev1Payload); err != nil {
			return err
		}
		return writeC1Dual(t, w, "v1/householdmandate", "v1/householdmandaterev", "default", 2, "2026-06-02", t2, rev2Payload)
	}); err != nil {
		t.Fatal(err)
	}
	wantDump := dumpC5(t, srcTarget)

	var snapBuf bytes.Buffer
	expReceipt, err := ExportSnapshot(ctx, srcTarget, &snapBuf)
	if err != nil {
		t.Fatalf("ExportSnapshot: %v", err)
	}
	if expReceipt.SchemaVersion != Version || len(expReceipt.Records) != 77 ||
		expReceipt.Records["household_mandate"] != 1 || expReceipt.Records["household_mandate_revision"] != 2 {
		t.Fatalf("unexpected C5 export receipt: %+v", expReceipt)
	}

	memCopyDst, _ := registerMemoryStore(t)
	if err := Copy(ctx, srcTarget, memCopyDst); err != nil {
		t.Fatalf("Copy memory->memory: %v", err)
	}
	if ver, err := VerifyStore(ctx, memCopyDst); err != nil || ver.Records["household_mandate"] != 1 || ver.Records["household_mandate_revision"] != 2 {
		t.Fatalf("VerifyStore(memCopyDst): err=%v rec=%+v", err, ver.Records)
	}
	if !reflect.DeepEqual(dumpC5(t, memCopyDst), wantDump) {
		t.Fatalf("memory Copy C5 dump mismatch")
	}

	memSnapDst, _ := registerMemoryStore(t)
	if _, err := ImportSnapshot(ctx, memSnapDst, bytes.NewReader(snapBuf.Bytes())); err != nil {
		t.Fatalf("ImportSnapshot -> memory: %v", err)
	}
	if !reflect.DeepEqual(dumpC5(t, memSnapDst), wantDump) {
		t.Fatalf("memory snapshot round-trip C5 dump mismatch")
	}

	if sqliteEnabled {
		sqlCopyDst := filepath.Join(t.TempDir(), "c5-copy.sqlite")
		if err := Copy(ctx, srcTarget, sqlCopyDst); err != nil {
			t.Fatalf("Copy memory->sqlite: %v", err)
		}
		if ver, err := Verify(ctx, sqlCopyDst); err != nil || ver.Records["household_mandate"] != 1 || ver.Records["household_mandate_revision"] != 2 {
			t.Fatalf("Verify(sqlCopyDst): err=%v rec=%+v", err, ver.Records)
		}
		if !reflect.DeepEqual(dumpC5(t, sqlCopyDst), wantDump) {
			t.Fatalf("sqlite Copy C5 dump mismatch")
		}

		sqlSnapDst := filepath.Join(t.TempDir(), "c5-snap.sqlite")
		if _, err := ImportSnapshot(ctx, sqlSnapDst, bytes.NewReader(snapBuf.Bytes())); err != nil {
			t.Fatalf("ImportSnapshot -> sqlite: %v", err)
		}
		if ver, err := Verify(ctx, sqlSnapDst); err != nil || ver.Records["household_mandate"] != 1 || ver.Records["household_mandate_revision"] != 2 {
			t.Fatalf("Verify(sqlSnapDst): err=%v rec=%+v", err, ver.Records)
		}
		if !reflect.DeepEqual(dumpC5(t, sqlSnapDst), wantDump) {
			t.Fatalf("sqlite snapshot round-trip C5 dump mismatch")
		}
	}

	// 2. Tombstoned singleton round-trip (0 current rows, 3 revision rows).
	if err := srcMem.Update(ctx, func(w household.Writer) error {
		return TombstoneDual(w, DualWriteRequest{
			CurrentCollection:  "v1/householdmandate",
			RevisionCollection: "v1/householdmandaterev",
			EntityParts:        []string{"default"},
			SchemaVersion:      1,
			Revision:           3,
			EffectiveAt:        "2026-06-03",
			RecordedAt:         t3,
		})
	}); err != nil {
		t.Fatal(err)
	}
	wantTombDump := dumpC5(t, srcTarget)
	var tombSnapBuf bytes.Buffer
	tombReceipt, err := ExportSnapshot(ctx, srcTarget, &tombSnapBuf)
	if err != nil {
		t.Fatalf("ExportSnapshot(tombstoned): %v", err)
	}
	if tombReceipt.Records["household_mandate"] != 0 || tombReceipt.Records["household_mandate_revision"] != 3 {
		t.Fatalf("unexpected tombstoned C5 export receipt: %+v", tombReceipt)
	}
	tombDst, _ := registerMemoryStore(t)
	if _, err := ImportSnapshot(ctx, tombDst, bytes.NewReader(tombSnapBuf.Bytes())); err != nil {
		t.Fatalf("ImportSnapshot(tombstoned): %v", err)
	}
	if ver, err := VerifyStore(ctx, tombDst); err != nil || ver.Records["household_mandate"] != 0 || ver.Records["household_mandate_revision"] != 3 {
		t.Fatalf("VerifyStore(tombDst): err=%v rec=%+v", err, ver.Records)
	}
	if !reflect.DeepEqual(dumpC5(t, tombDst), wantTombDump) {
		t.Fatalf("tombstoned snapshot round-trip C5 dump mismatch")
	}
	if sqliteEnabled {
		tombSQLDst := filepath.Join(t.TempDir(), "c5-tomb.sqlite")
		if _, err := ImportSnapshot(ctx, tombSQLDst, bytes.NewReader(tombSnapBuf.Bytes())); err != nil {
			t.Fatalf("ImportSnapshot(tombstoned)->sqlite: %v", err)
		}
		if ver, err := Verify(ctx, tombSQLDst); err != nil || ver.Records["household_mandate"] != 0 || ver.Records["household_mandate_revision"] != 3 {
			t.Fatalf("Verify(tombSQLDst): err=%v rec=%+v", err, ver.Records)
		}
	}

	// 3. Legacy pre-C5 (schema_version=17) snapshot omitting householdmandate/householdmandaterev imports cleanly as empty.
	var legacySnap Snapshot
	if err := json.Unmarshal(snapBuf.Bytes(), &legacySnap); err != nil {
		t.Fatal(err)
	}
	legacySnap.SchemaVersion = 17
	c5Set := map[string]bool{"householdmandate": true, "householdmandaterev": true}
	filtered := make([]SnapshotCollection, 0, len(legacySnap.Collections))
	for _, sc := range legacySnap.Collections {
		if !c5Set[sc.Name] {
			filtered = append(filtered, sc)
		}
	}
	legacySnap.Collections = filtered
	legacyRaw := resignSnapshot(t, legacySnap)

	legacyMemDst, _ := registerMemoryStore(t)
	if _, err := ImportSnapshot(ctx, legacyMemDst, bytes.NewReader(legacyRaw)); err != nil {
		t.Fatalf("ImportSnapshot pre-v18 into memory failed: %v", err)
	}
	if ver, err := VerifyStore(ctx, legacyMemDst); err != nil {
		t.Fatalf("VerifyStore after pre-v18 import: %v", err)
	} else if ver.Records["household_mandate"] != 0 || ver.Records["household_mandate_revision"] != 0 {
		t.Fatalf("pre-v18 snapshot import populated C5 records: %+v", ver.Records)
	}
	if sqliteEnabled {
		legacySQLDst := filepath.Join(t.TempDir(), "legacy-pre-v18.sqlite")
		if _, err := ImportSnapshot(ctx, legacySQLDst, bytes.NewReader(legacyRaw)); err != nil {
			t.Fatalf("ImportSnapshot pre-v18 into sqlite failed: %v", err)
		}
		if ver, err := Verify(ctx, legacySQLDst); err != nil ||
			ver.Records["household_mandate"] != 0 || ver.Records["household_mandate_revision"] != 0 {
			t.Fatalf("Verify sqlite after pre-v18 import: err=%v records=%+v", err, ver.Records)
		}
	}

	// 4. Snapshot import fails closed on missing companion householdmandaterev, non-singleton keys, future schemaVersion, and invalid payloads.
	var baseSnap Snapshot
	if err := json.Unmarshal(snapBuf.Bytes(), &baseSnap); err != nil {
		t.Fatal(err)
	}
	t.Run("rejects snapshot with householdmandate missing companion householdmandaterev", func(t *testing.T) {
		bad := baseSnap
		bad.Collections = make([]SnapshotCollection, 0, len(baseSnap.Collections))
		for _, sc := range baseSnap.Collections {
			if sc.Name == "householdmandaterev" {
				continue
			}
			bad.Collections = append(bad.Collections, sc)
		}
		dst, _ := registerMemoryStore(t)
		if _, err := ImportSnapshot(ctx, dst, bytes.NewReader(resignSnapshot(t, bad))); err == nil {
			t.Fatal("expected snapshot missing householdmandaterev to be rejected")
		}
	})
	t.Run("rejects snapshot with non-singleton HouseholdMandate id", func(t *testing.T) {
		bad := baseSnap
		bad.Collections = make([]SnapshotCollection, len(baseSnap.Collections))
		for i, sc := range baseSnap.Collections {
			cp := sc
			if sc.Name == "householdmandate" || sc.Name == "householdmandaterev" {
				cp.Records = make([]SnapshotRecord, len(sc.Records))
				for j, rec := range sc.Records {
					parts := slices.Clone(rec.Parts)
					parts[0] = "not-default"
					cp.Records[j] = SnapshotRecord{Parts: parts, Value: rec.Value}
				}
			}
			bad.Collections[i] = cp
		}
		dst, _ := registerMemoryStore(t)
		if _, err := ImportSnapshot(ctx, dst, bytes.NewReader(resignSnapshot(t, bad))); err == nil {
			t.Fatal("expected snapshot with non-singleton HouseholdMandate id to be rejected")
		}
	})
	t.Run("rejects snapshot with invalid HouseholdMandate bps sum", func(t *testing.T) {
		bad := baseSnap
		bad.Collections = make([]SnapshotCollection, len(baseSnap.Collections))
		for i, sc := range baseSnap.Collections {
			cp := sc
			if sc.Name == "householdmandate" || sc.Name == "householdmandaterev" {
				cp.Records = make([]SnapshotRecord, len(sc.Records))
				for j, rec := range sc.Records {
					cp.Records[j] = SnapshotRecord{
						Parts: rec.Parts,
						Value: json.RawMessage(bytes.ReplaceAll(rec.Value, []byte(`7000`), []byte(`6500`))),
					}
				}
			}
			bad.Collections[i] = cp
		}
		dst, _ := registerMemoryStore(t)
		if _, err := ImportSnapshot(ctx, dst, bytes.NewReader(resignSnapshot(t, bad))); err == nil {
			t.Fatal("expected snapshot with invalid HouseholdMandate targetBps sum to be rejected")
		}
	})
	t.Run("rejects snapshot with future schemaVersion on HouseholdMandate", func(t *testing.T) {
		bad := baseSnap
		bad.Collections = make([]SnapshotCollection, len(baseSnap.Collections))
		for i, sc := range baseSnap.Collections {
			cp := sc
			if sc.Name == "householdmandate" || sc.Name == "householdmandaterev" {
				cp.Records = make([]SnapshotRecord, len(sc.Records))
				for j, rec := range sc.Records {
					cp.Records[j] = SnapshotRecord{
						Parts: rec.Parts,
						Value: json.RawMessage(bytes.ReplaceAll(rec.Value, []byte(`\"schemaVersion\":1`), []byte(`\"schemaVersion\":2`))),
					}
				}
			}
			bad.Collections[i] = cp
		}
		dst, _ := registerMemoryStore(t)
		if _, err := ImportSnapshot(ctx, dst, bytes.NewReader(resignSnapshot(t, bad))); err == nil {
			t.Fatal("expected snapshot with future schemaVersion on HouseholdMandate to be rejected")
		}
	})
}

func TestSnapshotAndCopyC6GovernanceRoundTripAndLegacyPreV19Import(t *testing.T) {
	ctx := t.Context()
	t1 := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 6, 2, 12, 0, 0, 0, time.UTC)
	t3 := time.Date(2026, 6, 3, 12, 0, 0, 0, time.UTC)

	dumpC6 := func(t *testing.T, st household.Store) []revisionDumpEntry {
		t.Helper()
		var out []revisionDumpEntry
		if err := st.View(ctx, func(r household.Reader) error {
			for _, col := range []string{
				"changeproposal", "changeproposalrev",
				"decisionrecord", "decisionrecordrev",
				"exceptionstate", "exceptionstaterev",
			} {
				rows, err := r.Scan("v1/"+col, ScanOptions{})
				if err != nil {
					return err
				}
				for _, row := range rows {
					var rec RevisionRecord
					if err := json.Unmarshal(row.Value, &rec); err != nil {
						return err
					}
					out = append(out, revisionDumpEntry{
						Collection: col,
						Parts:      cloneStrings(row.Parts),
						Revision:   rec.Revision,
						Envelope:   rec.Envelope,
					})
				}
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		return out
	}

	propRev1 := `{"id":"prop-2026-01","status":"pending","title":"Stage trustee","proposedBy":"mcp-assistant","proposedAt":"2026-06-01T12:00:00Z","effectiveAt":"2026-06-01","operations":[{"op":"save-household-entity","targetRef":{"domain":"household-entity","keyParts":["alex"]},"payload":{"id":"alex","kind":"person","displayName":"Alex"}}]}`
	propRev2 := `{"id":"prop-2026-01","status":"committed","title":"Stage trustee","proposedBy":"mcp-assistant","proposedAt":"2026-06-01T12:00:00Z","effectiveAt":"2026-06-01","operations":[{"op":"save-household-entity","targetRef":{"domain":"household-entity","keyParts":["alex"]},"payload":{"id":"alex","kind":"person","displayName":"Alex"}}],"approvedBy":["alex"],"committedAt":"2026-06-02T12:00:00Z","committedRevisions":[{"index":0,"op":"save-household-entity","targetRef":{"domain":"household-entity","keyParts":["alex"]},"revision":"1","status":"active","effectiveAt":"2026-06-01","recordedAt":"2026-06-02T12:00:00Z"}]}`
	propOld := `{"id":"prop-old","status":"rejected","title":"Old proposal","proposedBy":"mcp-assistant","proposedAt":"2026-06-01T12:00:00Z","effectiveAt":"2026-06-01","operations":[{"op":"archive-household-mandate","targetRef":{"domain":"household-mandate","keyParts":["default"]},"expectedRevision":"1"}],"rejectedBy":"alex","rejectedAt":"2026-06-01T13:00:00Z"}`

	decRev1 := `{"id":"dec-2026-01","title":"Keep 6-month reserve","status":"approved","category":"cash_reserve","snapshotDigest":"0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef","summary":"Hold $40k reserve.","rationale":"Covers six months.","alternatives":[],"approvedBy":["alex"],"decidedAt":"2026-06-01"}`
	decRev2 := `{"id":"dec-2026-01","title":"Keep 6-month reserve","status":"verified","category":"cash_reserve","snapshotDigest":"0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef","summary":"Hold $40k reserve.","rationale":"Covers six months.","alternatives":[],"approvedBy":["alex"],"decidedAt":"2026-06-01","verifiedAt":"2026-06-02"}`
	decOld := `{"id":"dec-old","title":"Draft","status":"proposed","category":"other","snapshotDigest":"fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210","summary":"Temporary.","rationale":"Temporary.","alternatives":[],"approvedBy":[]}`

	excRev1 := `{"fingerprint":"opp:cash-reserve","status":"snoozed","snoozedUntil":"2026-07-01","note":"Waiting on bonus","updatedBy":"alex"}`
	excRev2 := `{"fingerprint":"opp:cash-reserve","status":"acknowledged","note":"Noted","updatedBy":"alex"}`
	excOld := `{"fingerprint":"opp:old","status":"resolved"}`

	srcTarget, srcMem := registerMemoryStore(t)
	if err := srcMem.Update(ctx, func(w household.Writer) error {
		if err := writeC1Dual(t, w, "v1/changeproposal", "v1/changeproposalrev", "prop-2026-01", 1, "2026-06-01", t1, propRev1); err != nil {
			return err
		}
		if err := writeC1Dual(t, w, "v1/changeproposal", "v1/changeproposalrev", "prop-2026-01", 2, "2026-06-02", t2, propRev2); err != nil {
			return err
		}
		if err := writeC1Dual(t, w, "v1/changeproposal", "v1/changeproposalrev", "prop-old", 1, "2026-06-01", t1, propOld); err != nil {
			return err
		}
		if err := TombstoneDual(w, DualWriteRequest{
			CurrentCollection:  "v1/changeproposal",
			RevisionCollection: "v1/changeproposalrev",
			EntityParts:        []string{"prop-old"},
			SchemaVersion:      1,
			Revision:           2,
			EffectiveAt:        "2026-06-03",
			RecordedAt:         t3,
		}); err != nil {
			return err
		}

		if err := writeC1Dual(t, w, "v1/decisionrecord", "v1/decisionrecordrev", "dec-2026-01", 1, "2026-06-01", t1, decRev1); err != nil {
			return err
		}
		if err := writeC1Dual(t, w, "v1/decisionrecord", "v1/decisionrecordrev", "dec-2026-01", 2, "2026-06-02", t2, decRev2); err != nil {
			return err
		}
		if err := writeC1Dual(t, w, "v1/decisionrecord", "v1/decisionrecordrev", "dec-old", 1, "2026-06-01", t1, decOld); err != nil {
			return err
		}
		if err := TombstoneDual(w, DualWriteRequest{
			CurrentCollection:  "v1/decisionrecord",
			RevisionCollection: "v1/decisionrecordrev",
			EntityParts:        []string{"dec-old"},
			SchemaVersion:      1,
			Revision:           2,
			EffectiveAt:        "2026-06-03",
			RecordedAt:         t3,
		}); err != nil {
			return err
		}

		if err := writeC1Dual(t, w, "v1/exceptionstate", "v1/exceptionstaterev", "opp:cash-reserve", 1, "2026-06-01", t1, excRev1); err != nil {
			return err
		}
		if err := writeC1Dual(t, w, "v1/exceptionstate", "v1/exceptionstaterev", "opp:cash-reserve", 2, "2026-06-02", t2, excRev2); err != nil {
			return err
		}
		if err := writeC1Dual(t, w, "v1/exceptionstate", "v1/exceptionstaterev", "opp:old", 1, "2026-06-01", t1, excOld); err != nil {
			return err
		}
		return TombstoneDual(w, DualWriteRequest{
			CurrentCollection:  "v1/exceptionstate",
			RevisionCollection: "v1/exceptionstaterev",
			EntityParts:        []string{"opp:old"},
			SchemaVersion:      1,
			Revision:           2,
			EffectiveAt:        "2026-06-03",
			RecordedAt:         t3,
		})
	}); err != nil {
		t.Fatal(err)
	}
	wantDump := dumpC6(t, srcMem)

	// 1. Copy and Snapshot round-trip active, superseded, and tombstoned C6 envelopes across Memory and SQLite.
	var snapBuf bytes.Buffer
	expReceipt, err := ExportSnapshot(ctx, srcTarget, &snapBuf)
	if err != nil {
		t.Fatalf("ExportSnapshot: %v", err)
	}
	if expReceipt.SchemaVersion != Version || len(expReceipt.Records) != 77 ||
		expReceipt.Records["change_proposal"] != 1 || expReceipt.Records["change_proposal_revision"] != 4 ||
		expReceipt.Records["decision_record"] != 1 || expReceipt.Records["decision_record_revision"] != 4 ||
		expReceipt.Records["exception_state"] != 1 || expReceipt.Records["exception_state_revision"] != 4 {
		t.Fatalf("unexpected C6 export receipt: %+v", expReceipt)
	}

	memCopyDst, memCopyStore := registerMemoryStore(t)
	if err := Copy(ctx, srcTarget, memCopyDst); err != nil {
		t.Fatalf("Copy memory->memory: %v", err)
	}
	if ver, err := VerifyStore(ctx, memCopyDst); err != nil ||
		ver.Records["change_proposal"] != 1 || ver.Records["change_proposal_revision"] != 4 ||
		ver.Records["decision_record"] != 1 || ver.Records["decision_record_revision"] != 4 ||
		ver.Records["exception_state"] != 1 || ver.Records["exception_state_revision"] != 4 {
		t.Fatalf("VerifyStore(memCopyDst): err=%v records=%+v", err, ver.Records)
	}
	if !reflect.DeepEqual(dumpC6(t, memCopyStore), wantDump) {
		t.Fatalf("memory Copy mismatch:\ngot  %+v\nwant %+v", dumpC6(t, memCopyStore), wantDump)
	}

	memSnapDst, memSnapStore := registerMemoryStore(t)
	if _, err := ImportSnapshot(ctx, memSnapDst, bytes.NewReader(snapBuf.Bytes())); err != nil {
		t.Fatalf("ImportSnapshot(memory): %v", err)
	}
	if !reflect.DeepEqual(dumpC6(t, memSnapStore), wantDump) {
		t.Fatalf("memory ImportSnapshot mismatch:\ngot  %+v\nwant %+v", dumpC6(t, memSnapStore), wantDump)
	}

	if sqliteEnabled {
		sqlCopyDst := filepath.Join(t.TempDir(), "c6-copy.sqlite")
		if err := Copy(ctx, srcTarget, sqlCopyDst); err != nil {
			t.Fatalf("Copy memory->sqlite: %v", err)
		}
		if ver, err := Verify(ctx, sqlCopyDst); err != nil ||
			ver.Records["change_proposal"] != 1 || ver.Records["change_proposal_revision"] != 4 ||
			ver.Records["decision_record"] != 1 || ver.Records["decision_record_revision"] != 4 ||
			ver.Records["exception_state"] != 1 || ver.Records["exception_state_revision"] != 4 {
			t.Fatalf("Verify(sqlCopyDst): err=%v records=%+v", err, ver.Records)
		}
		sqlStore, err := OpenStore(ctx, sqlCopyDst)
		if err != nil {
			t.Fatal(err)
		}
		gotSQLCopy := dumpC6(t, sqlStore)
		sqlStore.Close()
		if !reflect.DeepEqual(gotSQLCopy, wantDump) {
			t.Fatalf("sqlite Copy mismatch:\ngot  %+v\nwant %+v", gotSQLCopy, wantDump)
		}

		sqlSnapDst := filepath.Join(t.TempDir(), "c6-snap.sqlite")
		if _, err := ImportSnapshot(ctx, sqlSnapDst, bytes.NewReader(snapBuf.Bytes())); err != nil {
			t.Fatalf("ImportSnapshot(sqlite): %v", err)
		}
		if ver, err := Verify(ctx, sqlSnapDst); err != nil ||
			ver.Records["change_proposal"] != 1 || ver.Records["change_proposal_revision"] != 4 ||
			ver.Records["decision_record"] != 1 || ver.Records["decision_record_revision"] != 4 ||
			ver.Records["exception_state"] != 1 || ver.Records["exception_state_revision"] != 4 {
			t.Fatalf("Verify(sqlSnapDst): err=%v records=%+v", err, ver.Records)
		}
		sqlSnapStore, err := OpenStore(ctx, sqlSnapDst)
		if err != nil {
			t.Fatal(err)
		}
		gotSQLSnap := dumpC6(t, sqlSnapStore)
		sqlSnapStore.Close()
		if !reflect.DeepEqual(gotSQLSnap, wantDump) {
			t.Fatalf("sqlite ImportSnapshot mismatch:\ngot  %+v\nwant %+v", gotSQLSnap, wantDump)
		}
	}

	// 2. Pre-v19 (schema_version=18) snapshots omitting C6 collections import cleanly as empty.
	var legacySnap Snapshot
	if err := json.Unmarshal(snapBuf.Bytes(), &legacySnap); err != nil {
		t.Fatal(err)
	}
	legacySnap.SchemaVersion = 18
	c6Set := map[string]bool{
		"changeproposal": true, "changeproposalrev": true,
		"decisionrecord": true, "decisionrecordrev": true,
		"exceptionstate": true, "exceptionstaterev": true,
	}
	filtered := make([]SnapshotCollection, 0, len(legacySnap.Collections))
	for _, sc := range legacySnap.Collections {
		if !c6Set[sc.Name] {
			filtered = append(filtered, sc)
		}
	}
	legacySnap.Collections = filtered
	legacyRaw := resignSnapshot(t, legacySnap)

	legacyMemDst, _ := registerMemoryStore(t)
	if _, err := ImportSnapshot(ctx, legacyMemDst, bytes.NewReader(legacyRaw)); err != nil {
		t.Fatalf("ImportSnapshot pre-v19 into memory failed: %v", err)
	}
	if ver, err := VerifyStore(ctx, legacyMemDst); err != nil {
		t.Fatalf("VerifyStore after pre-v19 import: %v", err)
	} else {
		for _, col := range []string{
			"change_proposal", "change_proposal_revision",
			"decision_record", "decision_record_revision",
			"exception_state", "exception_state_revision",
		} {
			if ver.Records[col] != 0 {
				t.Fatalf("pre-v19 snapshot import populated %s=%d: %+v", col, ver.Records[col], ver.Records)
			}
		}
	}
	if sqliteEnabled {
		legacySQLDst := filepath.Join(t.TempDir(), "legacy-pre-v19.sqlite")
		if _, err := ImportSnapshot(ctx, legacySQLDst, bytes.NewReader(legacyRaw)); err != nil {
			t.Fatalf("ImportSnapshot pre-v19 into sqlite failed: %v", err)
		}
		if ver, err := Verify(ctx, legacySQLDst); err != nil ||
			ver.Records["change_proposal"] != 0 || ver.Records["change_proposal_revision"] != 0 ||
			ver.Records["decision_record"] != 0 || ver.Records["decision_record_revision"] != 0 ||
			ver.Records["exception_state"] != 0 || ver.Records["exception_state_revision"] != 0 {
			t.Fatalf("Verify sqlite after pre-v19 import: err=%v records=%+v", err, ver.Records)
		}
	}

	// 3. Snapshot import fails closed on missing companion *_rev, future schemaVersion > 1, ID/fingerprint mismatch, and invalid payloads.
	var baseSnap Snapshot
	if err := json.Unmarshal(snapBuf.Bytes(), &baseSnap); err != nil {
		t.Fatal(err)
	}
	for _, pair := range [][2]string{
		{"changeproposal", "changeproposalrev"},
		{"decisionrecord", "decisionrecordrev"},
		{"exceptionstate", "exceptionstaterev"},
	} {
		curName, revName := pair[0], pair[1]
		t.Run("rejects snapshot with "+curName+" missing companion "+revName, func(t *testing.T) {
			bad := baseSnap
			bad.Collections = make([]SnapshotCollection, 0, len(baseSnap.Collections))
			for _, sc := range baseSnap.Collections {
				if sc.Name == revName {
					continue
				}
				bad.Collections = append(bad.Collections, sc)
			}
			dst, _ := registerMemoryStore(t)
			if _, err := ImportSnapshot(ctx, dst, bytes.NewReader(resignSnapshot(t, bad))); err == nil {
				t.Fatalf("expected snapshot missing %s to be rejected", revName)
			}
		})
		t.Run("rejects snapshot with empty "+curName+" missing companion "+revName, func(t *testing.T) {
			bad := baseSnap
			bad.Collections = make([]SnapshotCollection, 0, len(baseSnap.Collections))
			for _, sc := range baseSnap.Collections {
				if sc.Name == revName {
					continue
				}
				if sc.Name == curName {
					sc.Records = []SnapshotRecord{}
				}
				bad.Collections = append(bad.Collections, sc)
			}
			dst, _ := registerMemoryStore(t)
			if _, err := ImportSnapshot(ctx, dst, bytes.NewReader(resignSnapshot(t, bad))); err == nil {
				t.Fatalf("expected snapshot with empty %s missing %s to be rejected", curName, revName)
			}
		})
		t.Run("rejects snapshot with future schemaVersion on "+curName, func(t *testing.T) {
			bad := baseSnap
			bad.Collections = make([]SnapshotCollection, len(baseSnap.Collections))
			for i, sc := range baseSnap.Collections {
				cp := sc
				if sc.Name == curName || sc.Name == revName {
					cp.Records = make([]SnapshotRecord, len(sc.Records))
					for j, rec := range sc.Records {
						cp.Records[j] = SnapshotRecord{
							Parts: rec.Parts,
							Value: json.RawMessage(bytes.ReplaceAll(rec.Value, []byte(`\"schemaVersion\":1`), []byte(`\"schemaVersion\":2`))),
						}
					}
				}
				bad.Collections[i] = cp
			}
			dst, _ := registerMemoryStore(t)
			if _, err := ImportSnapshot(ctx, dst, bytes.NewReader(resignSnapshot(t, bad))); !errors.Is(err, ErrUnsupportedSchemaVersion) {
				t.Fatalf("expected ErrUnsupportedSchemaVersion on future %s, got %v", curName, err)
			}
		})
	}
	t.Run("rejects snapshot with DecisionRecord key/payload id mismatch", func(t *testing.T) {
		bad := baseSnap
		bad.Collections = make([]SnapshotCollection, len(baseSnap.Collections))
		for i, sc := range baseSnap.Collections {
			cp := sc
			if sc.Name == "decisionrecord" || sc.Name == "decisionrecordrev" {
				cp.Records = make([]SnapshotRecord, len(sc.Records))
				for j, rec := range sc.Records {
					cp.Records[j] = SnapshotRecord{
						Parts: rec.Parts,
						Value: json.RawMessage(bytes.ReplaceAll(rec.Value, []byte(`\"id\":\"dec-2026-01\"`), []byte(`\"id\":\"dec-other\"`))),
					}
				}
			}
			bad.Collections[i] = cp
		}
		dst, _ := registerMemoryStore(t)
		if _, err := ImportSnapshot(ctx, dst, bytes.NewReader(resignSnapshot(t, bad))); err == nil {
			t.Fatal("expected snapshot with DecisionRecord id mismatch to be rejected")
		}
	})
	t.Run("rejects snapshot with ExceptionState snoozedUntil on acknowledged status", func(t *testing.T) {
		bad := baseSnap
		bad.Collections = make([]SnapshotCollection, len(baseSnap.Collections))
		for i, sc := range baseSnap.Collections {
			cp := sc
			if sc.Name == "exceptionstate" || sc.Name == "exceptionstaterev" {
				cp.Records = make([]SnapshotRecord, len(sc.Records))
				for j, rec := range sc.Records {
					cp.Records[j] = SnapshotRecord{
						Parts: rec.Parts,
						Value: json.RawMessage(bytes.ReplaceAll(rec.Value, []byte(`\"status\":\"snoozed\"`), []byte(`\"status\":\"acknowledged\"`))),
					}
				}
			}
			bad.Collections[i] = cp
		}
		dst, _ := registerMemoryStore(t)
		if _, err := ImportSnapshot(ctx, dst, bytes.NewReader(resignSnapshot(t, bad))); err == nil {
			t.Fatal("expected snapshot with snoozedUntil on acknowledged ExceptionState to be rejected")
		}
	})
}

func TestSnapshotAndCopyC7MonthlyCloseRoundTripAndLegacyPreV20Import(t *testing.T) {
	ctx := t.Context()
	t1 := time.Date(2026, 7, 1, 12, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 7, 2, 12, 0, 0, 0, time.UTC)
	t3 := time.Date(2026, 7, 3, 12, 0, 0, 0, time.UTC)

	dumpC7 := func(t *testing.T, st household.Store) []revisionDumpEntry {
		t.Helper()
		var out []revisionDumpEntry
		if err := st.View(ctx, func(r household.Reader) error {
			for _, col := range []string{"monthlyclose", "monthlycloserev"} {
				rows, err := r.Scan("v1/"+col, ScanOptions{})
				if err != nil {
					return err
				}
				for _, row := range rows {
					var rec RevisionRecord
					if err := json.Unmarshal(row.Value, &rec); err != nil {
						return err
					}
					out = append(out, revisionDumpEntry{
						Collection: col,
						Parts:      cloneStrings(row.Parts),
						Revision:   rec.Revision,
						Envelope:   rec.Envelope,
					})
				}
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		return out
	}

	mcRev1 := sampleC7MonthlyClosePayloadJSON("2026-06", "2026-06-01", "2026-06-30", "2026-07-01", "10000.00")
	mcRev2 := strings.TrimSuffix(sampleC7MonthlyClosePayloadJSON("2026-06", "2026-06-01", "2026-06-30", "2026-07-02", "10123.45"), "}") +
		`,"restatement":{"priorRevision":"1","priorSnapshotDigest":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","triggerMonth":"2026-06","reason":"Late dividend posted","grossAccountDelta":{"status":"known","value":{"currency":"USD","amount":"123.45"}},"netWorthDelta":{"status":"known","value":{"currency":"USD","amount":"123.45"}},"aggregateMaterialityImpact":{"status":"known","value":{"currency":"USD","amount":"123.45"}},"authorizationMode":"explicit_approval","approvedBy":["entity-alex"]}}`
	mcOld := sampleC7MonthlyClosePayloadJSON("2026-05", "2026-05-01", "2026-05-31", "2026-06-01", "9500.00")

	srcTarget, srcMem := registerMemoryStore(t)
	if err := srcMem.Update(ctx, func(w household.Writer) error {
		if err := writeC1Dual(t, w, "v1/monthlyclose", "v1/monthlycloserev", "2026-06", 1, "2026-06-30", t1, mcRev1); err != nil {
			return err
		}
		if err := writeC1Dual(t, w, "v1/monthlyclose", "v1/monthlycloserev", "2026-06", 2, "2026-06-30", t2, mcRev2); err != nil {
			return err
		}
		if err := writeC1Dual(t, w, "v1/monthlyclose", "v1/monthlycloserev", "2026-05", 1, "2026-05-31", t1, mcOld); err != nil {
			return err
		}
		return TombstoneDual(w, DualWriteRequest{
			CurrentCollection:  "v1/monthlyclose",
			RevisionCollection: "v1/monthlycloserev",
			EntityParts:        []string{"2026-05"},
			SchemaVersion:      1,
			Revision:           2,
			EffectiveAt:        "2026-07-03",
			RecordedAt:         t3,
		})
	}); err != nil {
		t.Fatal(err)
	}
	wantDump := dumpC7(t, srcMem)

	// 1. Copy and Snapshot round-trip active, superseded, and tombstoned C7 envelopes across Memory and SQLite.
	var snapBuf bytes.Buffer
	expReceipt, err := ExportSnapshot(ctx, srcTarget, &snapBuf)
	if err != nil {
		t.Fatalf("ExportSnapshot: %v", err)
	}
	if expReceipt.SchemaVersion != Version || len(expReceipt.Records) != 77 ||
		expReceipt.Records["monthly_close"] != 1 || expReceipt.Records["monthly_close_revision"] != 4 {
		t.Fatalf("unexpected C7 export receipt: %+v", expReceipt)
	}

	memCopyDst, memCopyStore := registerMemoryStore(t)
	if err := Copy(ctx, srcTarget, memCopyDst); err != nil {
		t.Fatalf("Copy memory->memory: %v", err)
	}
	if ver, err := VerifyStore(ctx, memCopyDst); err != nil ||
		ver.Records["monthly_close"] != 1 || ver.Records["monthly_close_revision"] != 4 {
		t.Fatalf("VerifyStore(memCopyDst): err=%v records=%+v", err, ver.Records)
	}
	if !reflect.DeepEqual(dumpC7(t, memCopyStore), wantDump) {
		t.Fatalf("memory Copy mismatch:\ngot  %+v\nwant %+v", dumpC7(t, memCopyStore), wantDump)
	}

	memSnapDst, memSnapStore := registerMemoryStore(t)
	if _, err := ImportSnapshot(ctx, memSnapDst, bytes.NewReader(snapBuf.Bytes())); err != nil {
		t.Fatalf("ImportSnapshot(memory): %v", err)
	}
	if !reflect.DeepEqual(dumpC7(t, memSnapStore), wantDump) {
		t.Fatalf("memory ImportSnapshot mismatch:\ngot  %+v\nwant %+v", dumpC7(t, memSnapStore), wantDump)
	}

	if sqliteEnabled {
		sqlCopyDst := filepath.Join(t.TempDir(), "c7-copy.sqlite")
		if err := Copy(ctx, srcTarget, sqlCopyDst); err != nil {
			t.Fatalf("Copy memory->sqlite: %v", err)
		}
		if ver, err := Verify(ctx, sqlCopyDst); err != nil ||
			ver.Records["monthly_close"] != 1 || ver.Records["monthly_close_revision"] != 4 {
			t.Fatalf("Verify(sqlCopyDst): err=%v records=%+v", err, ver.Records)
		}
		sqlStore, err := OpenStore(ctx, sqlCopyDst)
		if err != nil {
			t.Fatal(err)
		}
		gotSQLCopy := dumpC7(t, sqlStore)
		sqlStore.Close()
		if !reflect.DeepEqual(gotSQLCopy, wantDump) {
			t.Fatalf("sqlite Copy mismatch:\ngot  %+v\nwant %+v", gotSQLCopy, wantDump)
		}

		sqlSnapDst := filepath.Join(t.TempDir(), "c7-snap.sqlite")
		if _, err := ImportSnapshot(ctx, sqlSnapDst, bytes.NewReader(snapBuf.Bytes())); err != nil {
			t.Fatalf("ImportSnapshot(sqlite): %v", err)
		}
		if ver, err := Verify(ctx, sqlSnapDst); err != nil ||
			ver.Records["monthly_close"] != 1 || ver.Records["monthly_close_revision"] != 4 {
			t.Fatalf("Verify(sqlSnapDst): err=%v records=%+v", err, ver.Records)
		}
		sqlSnapStore, err := OpenStore(ctx, sqlSnapDst)
		if err != nil {
			t.Fatal(err)
		}
		gotSQLSnap := dumpC7(t, sqlSnapStore)
		sqlSnapStore.Close()
		if !reflect.DeepEqual(gotSQLSnap, wantDump) {
			t.Fatalf("sqlite ImportSnapshot mismatch:\ngot  %+v\nwant %+v", gotSQLSnap, wantDump)
		}
	}

	// 2. Pre-v20 (schema_version=19) snapshots omitting C7 collections import cleanly as empty.
	var legacySnap Snapshot
	if err := json.Unmarshal(snapBuf.Bytes(), &legacySnap); err != nil {
		t.Fatal(err)
	}
	legacySnap.SchemaVersion = 19
	filtered := make([]SnapshotCollection, 0, len(legacySnap.Collections))
	for _, sc := range legacySnap.Collections {
		if sc.Name != "monthlyclose" && sc.Name != "monthlycloserev" {
			filtered = append(filtered, sc)
		}
	}
	legacySnap.Collections = filtered
	legacyRaw := resignSnapshot(t, legacySnap)

	legacyMemDst, _ := registerMemoryStore(t)
	if _, err := ImportSnapshot(ctx, legacyMemDst, bytes.NewReader(legacyRaw)); err != nil {
		t.Fatalf("ImportSnapshot pre-v20 into memory failed: %v", err)
	}
	if ver, err := VerifyStore(ctx, legacyMemDst); err != nil ||
		ver.Records["monthly_close"] != 0 || ver.Records["monthly_close_revision"] != 0 {
		t.Fatalf("VerifyStore after pre-v20 import: err=%v records=%+v", err, ver.Records)
	}
	if sqliteEnabled {
		legacySQLDst := filepath.Join(t.TempDir(), "legacy-pre-v20.sqlite")
		if _, err := ImportSnapshot(ctx, legacySQLDst, bytes.NewReader(legacyRaw)); err != nil {
			t.Fatalf("ImportSnapshot pre-v20 into sqlite failed: %v", err)
		}
		if ver, err := Verify(ctx, legacySQLDst); err != nil ||
			ver.Records["monthly_close"] != 0 || ver.Records["monthly_close_revision"] != 0 {
			t.Fatalf("Verify sqlite after pre-v20 import: err=%v records=%+v", err, ver.Records)
		}
	}

	// 3. Snapshot import fails closed on missing companion monthlycloserev, future schemaVersion > 1,
	// month key mismatch, malformed digest, and unknown fields.
	var baseSnap Snapshot
	if err := json.Unmarshal(snapBuf.Bytes(), &baseSnap); err != nil {
		t.Fatal(err)
	}
	t.Run("rejects snapshot with monthlyclose missing companion monthlycloserev", func(t *testing.T) {
		bad := baseSnap
		bad.Collections = make([]SnapshotCollection, 0, len(baseSnap.Collections))
		for _, sc := range baseSnap.Collections {
			if sc.Name == "monthlycloserev" {
				continue
			}
			bad.Collections = append(bad.Collections, sc)
		}
		dst, _ := registerMemoryStore(t)
		if _, err := ImportSnapshot(ctx, dst, bytes.NewReader(resignSnapshot(t, bad))); err == nil {
			t.Fatal("expected snapshot missing monthlycloserev to be rejected")
		}
	})
	t.Run("rejects snapshot with empty monthlyclose missing companion monthlycloserev", func(t *testing.T) {
		bad := baseSnap
		bad.Collections = make([]SnapshotCollection, 0, len(baseSnap.Collections))
		for _, sc := range baseSnap.Collections {
			if sc.Name == "monthlycloserev" {
				continue
			}
			if sc.Name == "monthlyclose" {
				sc.Records = []SnapshotRecord{}
			}
			bad.Collections = append(bad.Collections, sc)
		}
		dst, _ := registerMemoryStore(t)
		if _, err := ImportSnapshot(ctx, dst, bytes.NewReader(resignSnapshot(t, bad))); err == nil {
			t.Fatal("expected snapshot with empty monthlyclose missing monthlycloserev to be rejected")
		}
	})
	t.Run("rejects snapshot with future schemaVersion on monthlyclose", func(t *testing.T) {
		bad := baseSnap
		bad.Collections = make([]SnapshotCollection, len(baseSnap.Collections))
		for i, sc := range baseSnap.Collections {
			cp := sc
			if sc.Name == "monthlyclose" || sc.Name == "monthlycloserev" {
				cp.Records = make([]SnapshotRecord, len(sc.Records))
				for j, rec := range sc.Records {
					cp.Records[j] = SnapshotRecord{
						Parts: rec.Parts,
						Value: json.RawMessage(bytes.ReplaceAll(rec.Value, []byte(`\"schemaVersion\":1`), []byte(`\"schemaVersion\":2`))),
					}
				}
			}
			bad.Collections[i] = cp
		}
		dst, _ := registerMemoryStore(t)
		if _, err := ImportSnapshot(ctx, dst, bytes.NewReader(resignSnapshot(t, bad))); !errors.Is(err, ErrUnsupportedSchemaVersion) {
			t.Fatalf("expected ErrUnsupportedSchemaVersion on future monthlyclose, got %v", err)
		}
	})
	t.Run("rejects snapshot with MonthlyClose key/payload month mismatch", func(t *testing.T) {
		bad := baseSnap
		bad.Collections = make([]SnapshotCollection, len(baseSnap.Collections))
		for i, sc := range baseSnap.Collections {
			cp := sc
			if sc.Name == "monthlyclose" || sc.Name == "monthlycloserev" {
				cp.Records = make([]SnapshotRecord, len(sc.Records))
				for j, rec := range sc.Records {
					cp.Records[j] = SnapshotRecord{
						Parts: rec.Parts,
						Value: json.RawMessage(bytes.ReplaceAll(rec.Value, []byte(`\"month\":\"2026-06\"`), []byte(`\"month\":\"2026-07\"`))),
					}
				}
			}
			bad.Collections[i] = cp
		}
		dst, _ := registerMemoryStore(t)
		if _, err := ImportSnapshot(ctx, dst, bytes.NewReader(resignSnapshot(t, bad))); err == nil {
			t.Fatal("expected snapshot with MonthlyClose month mismatch to be rejected")
		}
	})
	t.Run("rejects snapshot with MonthlyClose unknown field", func(t *testing.T) {
		bad := baseSnap
		bad.Collections = make([]SnapshotCollection, len(baseSnap.Collections))
		for i, sc := range baseSnap.Collections {
			cp := sc
			if sc.Name == "monthlyclose" || sc.Name == "monthlycloserev" {
				cp.Records = make([]SnapshotRecord, len(sc.Records))
				for j, rec := range sc.Records {
					cp.Records[j] = SnapshotRecord{
						Parts: rec.Parts,
						Value: json.RawMessage(bytes.ReplaceAll(rec.Value, []byte(`\"notes\":\"Monthly close verified.\"`), []byte(`\"notes\":\"Monthly close verified.\",\"extraField\":1`))),
					}
				}
			}
			bad.Collections[i] = cp
		}
		dst, _ := registerMemoryStore(t)
		if _, err := ImportSnapshot(ctx, dst, bytes.NewReader(resignSnapshot(t, bad))); err == nil {
			t.Fatal("expected snapshot with MonthlyClose unknown field to be rejected")
		}
	})
	t.Run("round-trips 7-gate MonthlyClose with completenessSummary and rejects malformed completenessSummary", func(t *testing.T) {
		base7 := sampleC7MonthlyClosePayloadJSON("2026-06", "2026-06-01", "2026-06-30", "2026-07-02", "10000.00")
		gate7 := `{"code":"financial_completeness","blocking":true,"status":"pass","message":"complete_reconciled"}`
		compSummary := `"completenessSummary":{"period":{"from":"2026-06-01","through":"2026-06-30"},"asOf":"2026-07-02","status":"complete_reconciled","closeReady":true,"strictReconciled":true,"openBlockingCount":0,"authorizedCount":0,"pendingSettlements":0,"missingCoverageRefs":[]}`
		payload7 := strings.Replace(base7, `],"balanceSheet":`, `,`+gate7+`],"balanceSheet":`, 1)
		payload7 = strings.Replace(payload7, `"notes":"Monthly close verified."`, compSummary+`,"notes":"Monthly close verified."`, 1)

		src7Target, src7Mem := registerMemoryStore(t)
		if err := src7Mem.Update(ctx, func(w household.Writer) error {
			return writeC1Dual(t, w, "v1/monthlyclose", "v1/monthlycloserev", "2026-06", 1, "2026-06-30", t2, payload7)
		}); err != nil {
			t.Fatal(err)
		}
		var buf7 bytes.Buffer
		if _, err := ExportSnapshot(ctx, src7Target, &buf7); err != nil {
			t.Fatalf("ExportSnapshot(7-gate): %v", err)
		}
		dst7Target, _ := registerMemoryStore(t)
		if _, err := ImportSnapshot(ctx, dst7Target, bytes.NewReader(buf7.Bytes())); err != nil {
			t.Fatalf("ImportSnapshot(7-gate): %v", err)
		}
		if rep, err := Verify(ctx, dst7Target); err != nil {
			t.Fatalf("Verify(7-gate): %v", err)
		} else if rep.Records["monthly_close"] != 1 || rep.Records["monthly_close_revision"] != 1 {
			t.Fatalf("Verify(7-gate) unexpected records: %+v", rep.Records)
		}

		// Malformed completenessSummary (closeReady mismatch for status) must fail validation.
		badPayload := strings.Replace(payload7, `"closeReady":true`, `"closeReady":false`, 1)
		if issues := validateMonthlyClosePayload("monthly_close", []string{"2026-06"}, 1, []byte(badPayload)); len(issues) == 0 {
			t.Fatal("expected validateMonthlyClosePayload to reject mismatched completenessSummary.closeReady")
		}
		// Null element in missingCoverageRefs must fail validation.
		nullRefPayload := strings.Replace(payload7, `"missingCoverageRefs":[]`, `"missingCoverageRefs":[null]`, 1)
		if issues := validateMonthlyClosePayload("monthly_close", []string{"2026-06"}, 1, []byte(nullRefPayload)); len(issues) == 0 {
			t.Fatal("expected validateMonthlyClosePayload to reject null missingCoverageRefs element")
		}

		// Revision 1 forbids restatement metadata; Revision >= 2 requires it.
		validRestatementJSON := `{"priorRevision":"1","priorSnapshotDigest":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","triggerMonth":"2026-06","reason":"Late bank fee posted","grossAccountDelta":{"status":"known","value":{"currency":"USD","amount":"40.00"}},"netWorthDelta":{"status":"known","value":{"currency":"USD","amount":"-40.00"}},"aggregateMaterialityImpact":{"status":"known","value":{"currency":"USD","amount":"40.00"}},"authorizationMode":"explicit_approval","approvedBy":["entity-alex"]}`
		payloadWithRestatement := strings.TrimSuffix(payload7, "}") + `,"restatement":` + validRestatementJSON + `}`

		if issues := validateMonthlyClosePayload("monthly_close", []string{"2026-06"}, 1, []byte(payload7)); len(issues) != 0 {
			t.Fatalf("expected rev 1 without restatement to pass, got %+v", issues)
		}
		if issues := validateMonthlyClosePayload("monthly_close", []string{"2026-06"}, 1, []byte(payloadWithRestatement)); len(issues) == 0 {
			t.Fatal("expected validateMonthlyClosePayload to reject restatement metadata on revision 1")
		}
		if issues := validateMonthlyClosePayload("monthly_close", []string{"2026-06"}, 2, []byte(payload7)); len(issues) == 0 {
			t.Fatal("expected validateMonthlyClosePayload to reject revision 2 without restatement metadata")
		}
		if issues := validateMonthlyClosePayload("monthly_close", []string{"2026-06"}, 2, []byte(payloadWithRestatement)); len(issues) != 0 {
			t.Fatalf("expected rev 2 with valid restatement to pass, got %+v", issues)
		}
		badPriorRev := strings.Replace(payloadWithRestatement, `"priorRevision":"1"`, `"priorRevision":"2"`, 1)
		if issues := validateMonthlyClosePayload("monthly_close", []string{"2026-06"}, 2, []byte(badPriorRev)); len(issues) == 0 {
			t.Fatal("expected validateMonthlyClosePayload to reject mismatched priorRevision on revision 2")
		}
	})
}

func TestSnapshotA1RoundTripAndLegacyCompatibility(t *testing.T) {
	ctx := t.Context()
	t1 := time.Date(2026, 7, 1, 12, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 7, 2, 12, 0, 0, 0, time.UTC)

	srcTarget, srcMem := registerMemoryStore(t)
	if err := srcMem.Update(ctx, func(w household.Writer) error {
		// DataSource: active rev 2 (superseding rev 1) + tombstoned rev 2.
		if err := writeC1Dual(t, w, "v1/datasource", "v1/datasourcerev", "src-active", 1, "2026-06-30", t1,
			sampleA1DataSourcePayloadJSON("src-active", "Active v1")); err != nil {
			return err
		}
		if err := writeC1Dual(t, w, "v1/datasource", "v1/datasourcerev", "src-active", 2, "2026-07-02", t2,
			sampleA1DataSourcePayloadJSON("src-active", "Active v2")); err != nil {
			return err
		}
		if err := writeC1Dual(t, w, "v1/datasource", "v1/datasourcerev", "src-old", 1, "2026-06-30", t1,
			sampleA1DataSourcePayloadJSON("src-old", "Old")); err != nil {
			return err
		}
		if err := TombstoneDual(w, DualWriteRequest{
			CurrentCollection: "v1/datasource", RevisionCollection: "v1/datasourcerev",
			EntityParts: []string{"src-old"}, SchemaVersion: 1, Revision: 2,
			EffectiveAt: "2026-07-02", RecordedAt: t2,
		}); err != nil {
			return err
		}

		// SyncCoverage: active rev 2 + tombstoned rev 2.
		scActiveKey := "src-active|transactions|bank:checking"
		if err := writeC1Dual(t, w, "v1/synccoverage", "v1/synccoveragerev", scActiveKey, 1, "2026-06-30", t1,
			sampleA1SyncCoveragePayloadJSON("src-active", "transactions", "bank:checking", "complete")); err != nil {
			return err
		}
		if err := writeC1Dual(t, w, "v1/synccoverage", "v1/synccoveragerev", scActiveKey, 2, "2026-07-02", t2,
			sampleA1SyncCoveragePayloadJSON("src-active", "transactions", "bank:checking", "no_activity")); err != nil {
			return err
		}
		scOldKey := "src-old|prices|*"
		if err := writeC1Dual(t, w, "v1/synccoverage", "v1/synccoveragerev", scOldKey, 1, "2026-06-30", t1,
			sampleA1SyncCoveragePayloadJSON("src-old", "prices", "", "complete")); err != nil {
			return err
		}
		if err := TombstoneDual(w, DualWriteRequest{
			CurrentCollection: "v1/synccoverage", RevisionCollection: "v1/synccoveragerev",
			EntityParts: []string{scOldKey}, SchemaVersion: 1, Revision: 2,
			EffectiveAt: "2026-07-02", RecordedAt: t2,
		}); err != nil {
			return err
		}

		// SourceRecord: active rev 2 + tombstoned rev 2.
		srActiveKey := "src-active|transactions|" + encodeA1PercentUnreserved("tx:2026|1")
		if err := writeC1Dual(t, w, "v1/sourcerecord", "v1/sourcerecordrev", srActiveKey, 1, "2026-06-15", t1,
			sampleA1SourceRecordPayloadJSON("src-active", "transactions", "tx:2026|1", "bank:checking", "pending")); err != nil {
			return err
		}
		if err := writeC1Dual(t, w, "v1/sourcerecord", "v1/sourcerecordrev", srActiveKey, 2, "2026-06-16", t2,
			sampleA1SourceRecordPayloadJSON("src-active", "transactions", "tx:2026|1", "bank:checking", "posted")); err != nil {
			return err
		}
		srOldKey := "src-old|balances|bal-1"
		if err := writeC1Dual(t, w, "v1/sourcerecord", "v1/sourcerecordrev", srOldKey, 1, "2026-06-15", t1,
			sampleA1SourceRecordPayloadJSON("src-old", "balances", "bal-1", "bank:checking", "posted")); err != nil {
			return err
		}
		return TombstoneDual(w, DualWriteRequest{
			CurrentCollection: "v1/sourcerecord", RevisionCollection: "v1/sourcerecordrev",
			EntityParts: []string{srOldKey}, SchemaVersion: 1, Revision: 2,
			EffectiveAt: "2026-07-02", RecordedAt: t2,
		})
	}); err != nil {
		t.Fatal(err)
	}

	dumpA1 := func(t *testing.T, s household.Store) map[string][]string {
		t.Helper()
		out := map[string][]string{}
		if err := s.View(ctx, func(r household.Reader) error {
			for _, col := range []string{
				"datasource", "datasourcerev",
				"synccoverage", "synccoveragerev",
				"sourcerecord", "sourcerecordrev",
			} {
				rows, err := r.Scan("v1/"+col, household.ScanOptions{})
				if err != nil {
					return err
				}
				items := make([]string, 0, len(rows))
				for _, row := range rows {
					var norm map[string]any
					if err := json.Unmarshal(row.Value, &norm); err != nil {
						return err
					}
					canon, err := json.Marshal(norm)
					if err != nil {
						return err
					}
					items = append(items, strings.Join(row.Parts, "/")+"="+string(canon))
				}
				out[col] = items
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		return out
	}
	wantDump := dumpA1(t, srcMem)

	// 1. Copy and Snapshot round-trip active, superseded, and tombstoned A1 envelopes across Memory and SQLite.
	var snapBuf bytes.Buffer
	expReceipt, err := ExportSnapshot(ctx, srcTarget, &snapBuf)
	if err != nil {
		t.Fatalf("ExportSnapshot: %v", err)
	}
	if expReceipt.SchemaVersion != Version || len(expReceipt.Records) != 77 ||
		expReceipt.Records["data_source"] != 1 || expReceipt.Records["data_source_revision"] != 4 ||
		expReceipt.Records["sync_coverage"] != 1 || expReceipt.Records["sync_coverage_revision"] != 4 ||
		expReceipt.Records["source_record"] != 1 || expReceipt.Records["source_record_revision"] != 4 {
		t.Fatalf("unexpected A1 export receipt: %+v", expReceipt)
	}

	memCopyDst, memCopyStore := registerMemoryStore(t)
	if err := Copy(ctx, srcTarget, memCopyDst); err != nil {
		t.Fatalf("Copy memory->memory: %v", err)
	}
	if ver, err := VerifyStore(ctx, memCopyDst); err != nil ||
		ver.Records["data_source"] != 1 || ver.Records["data_source_revision"] != 4 ||
		ver.Records["sync_coverage"] != 1 || ver.Records["sync_coverage_revision"] != 4 ||
		ver.Records["source_record"] != 1 || ver.Records["source_record_revision"] != 4 {
		t.Fatalf("VerifyStore(memCopyDst): err=%v records=%+v", err, ver.Records)
	}
	if !reflect.DeepEqual(dumpA1(t, memCopyStore), wantDump) {
		t.Fatalf("memory Copy mismatch:\ngot  %+v\nwant %+v", dumpA1(t, memCopyStore), wantDump)
	}

	memSnapDst, memSnapStore := registerMemoryStore(t)
	if _, err := ImportSnapshot(ctx, memSnapDst, bytes.NewReader(snapBuf.Bytes())); err != nil {
		t.Fatalf("ImportSnapshot(memory): %v", err)
	}
	if !reflect.DeepEqual(dumpA1(t, memSnapStore), wantDump) {
		t.Fatalf("memory ImportSnapshot mismatch:\ngot  %+v\nwant %+v", dumpA1(t, memSnapStore), wantDump)
	}

	if sqliteEnabled {
		sqlCopyDst := filepath.Join(t.TempDir(), "a1-copy.sqlite")
		if err := Copy(ctx, srcTarget, sqlCopyDst); err != nil {
			t.Fatalf("Copy memory->sqlite: %v", err)
		}
		if ver, err := Verify(ctx, sqlCopyDst); err != nil ||
			ver.Records["data_source"] != 1 || ver.Records["data_source_revision"] != 4 ||
			ver.Records["sync_coverage"] != 1 || ver.Records["sync_coverage_revision"] != 4 ||
			ver.Records["source_record"] != 1 || ver.Records["source_record_revision"] != 4 {
			t.Fatalf("Verify(sqlCopyDst): err=%v records=%+v", err, ver.Records)
		}
		sqlStore, err := OpenStore(ctx, sqlCopyDst)
		if err != nil {
			t.Fatal(err)
		}
		gotSQLCopy := dumpA1(t, sqlStore)
		sqlStore.Close()
		if !reflect.DeepEqual(gotSQLCopy, wantDump) {
			t.Fatalf("sqlite Copy mismatch:\ngot  %+v\nwant %+v", gotSQLCopy, wantDump)
		}

		sqlSnapDst := filepath.Join(t.TempDir(), "a1-snap.sqlite")
		if _, err := ImportSnapshot(ctx, sqlSnapDst, bytes.NewReader(snapBuf.Bytes())); err != nil {
			t.Fatalf("ImportSnapshot(sqlite): %v", err)
		}
		if ver, err := Verify(ctx, sqlSnapDst); err != nil ||
			ver.Records["data_source"] != 1 || ver.Records["data_source_revision"] != 4 ||
			ver.Records["sync_coverage"] != 1 || ver.Records["sync_coverage_revision"] != 4 ||
			ver.Records["source_record"] != 1 || ver.Records["source_record_revision"] != 4 {
			t.Fatalf("Verify(sqlSnapDst): err=%v records=%+v", err, ver.Records)
		}
		sqlSnapStore, err := OpenStore(ctx, sqlSnapDst)
		if err != nil {
			t.Fatal(err)
		}
		gotSQLSnap := dumpA1(t, sqlSnapStore)
		sqlSnapStore.Close()
		if !reflect.DeepEqual(gotSQLSnap, wantDump) {
			t.Fatalf("sqlite ImportSnapshot mismatch:\ngot  %+v\nwant %+v", gotSQLSnap, wantDump)
		}
	}

	// 2. Pre-v21 (schema_version=20) snapshots omitting all 6 A1 collections import cleanly as empty.
	var legacySnap Snapshot
	if err := json.Unmarshal(snapBuf.Bytes(), &legacySnap); err != nil {
		t.Fatal(err)
	}
	legacySnap.SchemaVersion = 20
	a1Names := map[string]bool{
		"datasource": true, "datasourcerev": true,
		"synccoverage": true, "synccoveragerev": true,
		"sourcerecord": true, "sourcerecordrev": true,
	}
	filtered := make([]SnapshotCollection, 0, len(legacySnap.Collections))
	for _, sc := range legacySnap.Collections {
		if !a1Names[sc.Name] {
			filtered = append(filtered, sc)
		}
	}
	legacySnap.Collections = filtered
	legacyRaw := resignSnapshot(t, legacySnap)

	legacyMemDst, _ := registerMemoryStore(t)
	if _, err := ImportSnapshot(ctx, legacyMemDst, bytes.NewReader(legacyRaw)); err != nil {
		t.Fatalf("ImportSnapshot pre-v21 into memory failed: %v", err)
	}
	if ver, err := VerifyStore(ctx, legacyMemDst); err != nil ||
		ver.Records["data_source"] != 0 || ver.Records["data_source_revision"] != 0 ||
		ver.Records["sync_coverage"] != 0 || ver.Records["sync_coverage_revision"] != 0 ||
		ver.Records["source_record"] != 0 || ver.Records["source_record_revision"] != 0 {
		t.Fatalf("VerifyStore after pre-v21 import: err=%v records=%+v", err, ver.Records)
	}
	if sqliteEnabled {
		legacySQLDst := filepath.Join(t.TempDir(), "legacy-pre-v21.sqlite")
		if _, err := ImportSnapshot(ctx, legacySQLDst, bytes.NewReader(legacyRaw)); err != nil {
			t.Fatalf("ImportSnapshot pre-v21 into sqlite failed: %v", err)
		}
		if ver, err := Verify(ctx, legacySQLDst); err != nil ||
			ver.Records["data_source"] != 0 || ver.Records["data_source_revision"] != 0 ||
			ver.Records["sync_coverage"] != 0 || ver.Records["sync_coverage_revision"] != 0 ||
			ver.Records["source_record"] != 0 || ver.Records["source_record_revision"] != 0 {
			t.Fatalf("Verify sqlite after pre-v21 import: err=%v records=%+v", err, ver.Records)
		}
	}

	// 3. Snapshot import fails closed on missing companion *rev, future schemaVersion > 1,
	// key/id mismatch, and unknown fields across all 3 A1 pairs.
	var baseSnap Snapshot
	if err := json.Unmarshal(snapBuf.Bytes(), &baseSnap); err != nil {
		t.Fatal(err)
	}
	for _, pair := range [][2]string{
		{"datasource", "datasourcerev"},
		{"synccoverage", "synccoveragerev"},
		{"sourcerecord", "sourcerecordrev"},
	} {
		t.Run("rejects_missing_companion_"+pair[1], func(t *testing.T) {
			bad := baseSnap
			bad.Collections = make([]SnapshotCollection, 0, len(baseSnap.Collections))
			for _, sc := range baseSnap.Collections {
				if sc.Name == pair[1] {
					continue
				}
				bad.Collections = append(bad.Collections, sc)
			}
			dst, _ := registerMemoryStore(t)
			if _, err := ImportSnapshot(ctx, dst, bytes.NewReader(resignSnapshot(t, bad))); err == nil {
				t.Fatalf("expected snapshot missing %s to be rejected", pair[1])
			}
		})
		t.Run("rejects_empty_current_missing_companion_"+pair[1], func(t *testing.T) {
			bad := baseSnap
			bad.Collections = make([]SnapshotCollection, 0, len(baseSnap.Collections))
			for _, sc := range baseSnap.Collections {
				if sc.Name == pair[1] {
					continue
				}
				if sc.Name == pair[0] {
					sc.Records = []SnapshotRecord{}
				}
				bad.Collections = append(bad.Collections, sc)
			}
			dst, _ := registerMemoryStore(t)
			if _, err := ImportSnapshot(ctx, dst, bytes.NewReader(resignSnapshot(t, bad))); err == nil {
				t.Fatalf("expected snapshot with empty %s missing %s to be rejected", pair[0], pair[1])
			}
		})
		t.Run("rejects_future_schema_"+pair[0], func(t *testing.T) {
			bad := baseSnap
			bad.Collections = make([]SnapshotCollection, len(baseSnap.Collections))
			for i, sc := range baseSnap.Collections {
				cp := sc
				if sc.Name == pair[0] || sc.Name == pair[1] {
					cp.Records = make([]SnapshotRecord, len(sc.Records))
					for j, rec := range sc.Records {
						cp.Records[j] = SnapshotRecord{
							Parts: rec.Parts,
							Value: json.RawMessage(bytes.ReplaceAll(rec.Value, []byte(`\"schemaVersion\":1`), []byte(`\"schemaVersion\":2`))),
						}
					}
				}
				bad.Collections[i] = cp
			}
			dst, _ := registerMemoryStore(t)
			if _, err := ImportSnapshot(ctx, dst, bytes.NewReader(resignSnapshot(t, bad))); !errors.Is(err, ErrUnsupportedSchemaVersion) {
				t.Fatalf("expected ErrUnsupportedSchemaVersion on future %s, got %v", pair[0], err)
			}
		})
	}
	t.Run("rejects_datasource_id_mismatch", func(t *testing.T) {
		bad := baseSnap
		bad.Collections = make([]SnapshotCollection, len(baseSnap.Collections))
		for i, sc := range baseSnap.Collections {
			cp := sc
			if sc.Name == "datasource" || sc.Name == "datasourcerev" {
				cp.Records = make([]SnapshotRecord, len(sc.Records))
				for j, rec := range sc.Records {
					cp.Records[j] = SnapshotRecord{
						Parts: rec.Parts,
						Value: json.RawMessage(bytes.ReplaceAll(rec.Value, []byte(`\"id\":\"src-active\"`), []byte(`\"id\":\"src-wrong\"`))),
					}
				}
			}
			bad.Collections[i] = cp
		}
		dst, _ := registerMemoryStore(t)
		if _, err := ImportSnapshot(ctx, dst, bytes.NewReader(resignSnapshot(t, bad))); err == nil {
			t.Fatal("expected snapshot with DataSource id mismatch to be rejected")
		}
	})
	t.Run("rejects_datasource_unknown_field", func(t *testing.T) {
		bad := baseSnap
		bad.Collections = make([]SnapshotCollection, len(baseSnap.Collections))
		for i, sc := range baseSnap.Collections {
			cp := sc
			if sc.Name == "datasource" || sc.Name == "datasourcerev" {
				cp.Records = make([]SnapshotRecord, len(sc.Records))
				for j, rec := range sc.Records {
					cp.Records[j] = SnapshotRecord{
						Parts: rec.Parts,
						Value: json.RawMessage(bytes.ReplaceAll(rec.Value, []byte(`\"notes\":\"Primary household feed.\"`), []byte(`\"notes\":\"Primary household feed.\",\"extraField\":1`))),
					}
				}
			}
			bad.Collections[i] = cp
		}
		dst, _ := registerMemoryStore(t)
		if _, err := ImportSnapshot(ctx, dst, bytes.NewReader(resignSnapshot(t, bad))); err == nil {
			t.Fatal("expected snapshot with DataSource unknown field to be rejected")
		}
	})
}

func TestSnapshotC10RoundTripAndLegacyCompatibility(t *testing.T) {
	ctx := t.Context()
	t1 := time.Date(2026, 7, 1, 12, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 7, 2, 12, 0, 0, 0, time.UTC)

	srcTarget, srcMem := registerMemoryStore(t)
	if err := srcMem.Update(ctx, func(w household.Writer) error {
		// HouseholdGoal: active rev 2 (superseding rev 1) + tombstoned rev 2.
		if err := writeC1Dual(t, w, "v1/householdgoal", "v1/householdgoalrev", "goal-education", 1, "2026-06-30", t1,
			sampleC10HouseholdGoalPayloadJSON("goal-education", "College v1")); err != nil {
			return err
		}
		if err := writeC1Dual(t, w, "v1/householdgoal", "v1/householdgoalrev", "goal-education", 2, "2026-07-02", t2,
			sampleC10HouseholdGoalPayloadJSON("goal-education", "College v2")); err != nil {
			return err
		}
		if err := writeC1Dual(t, w, "v1/householdgoal", "v1/householdgoalrev", "goal-old", 1, "2026-06-30", t1,
			sampleC10HouseholdGoalPayloadJSON("goal-old", "Old Goal")); err != nil {
			return err
		}
		if err := TombstoneDual(w, DualWriteRequest{
			CurrentCollection: "v1/householdgoal", RevisionCollection: "v1/householdgoalrev",
			EntityParts: []string{"goal-old"}, SchemaVersion: 1, Revision: 2,
			EffectiveAt: "2026-07-02", RecordedAt: t2,
		}); err != nil {
			return err
		}

		// HouseholdLifeEvent: active rev 2 + tombstoned rev 2.
		if err := writeC1Dual(t, w, "v1/householdlifeevent", "v1/householdlifeeventrev", "ev-parental-leave", 1, "2026-06-30", t1,
			sampleC10LifeEventPayloadJSON("ev-parental-leave", "Leave v1")); err != nil {
			return err
		}
		if err := writeC1Dual(t, w, "v1/householdlifeevent", "v1/householdlifeeventrev", "ev-parental-leave", 2, "2026-07-02", t2,
			sampleC10LifeEventPayloadJSON("ev-parental-leave", "Leave v2")); err != nil {
			return err
		}
		if err := writeC1Dual(t, w, "v1/householdlifeevent", "v1/householdlifeeventrev", "ev-old", 1, "2026-06-30", t1,
			sampleC10LifeEventPayloadJSON("ev-old", "Old Event")); err != nil {
			return err
		}
		if err := TombstoneDual(w, DualWriteRequest{
			CurrentCollection: "v1/householdlifeevent", RevisionCollection: "v1/householdlifeeventrev",
			EntityParts: []string{"ev-old"}, SchemaVersion: 1, Revision: 2,
			EffectiveAt: "2026-07-02", RecordedAt: t2,
		}); err != nil {
			return err
		}

		// BaselineFinancialPlan: active rev 2 + tombstoned rev 2.
		if err := writeC1Dual(t, w, "v1/baselineplan", "v1/baselineplanrev", "default", 1, "2026-06-30", t1,
			sampleC10BaselinePlanPayloadJSON("default", "Baseline v1")); err != nil {
			return err
		}
		if err := writeC1Dual(t, w, "v1/baselineplan", "v1/baselineplanrev", "default", 2, "2026-07-02", t2,
			sampleC10BaselinePlanPayloadJSON("default", "Baseline v2")); err != nil {
			return err
		}
		if err := writeC1Dual(t, w, "v1/baselineplan", "v1/baselineplanrev", "draft-old", 1, "2026-06-30", t1,
			sampleC10BaselinePlanPayloadJSON("draft-old", "Old Draft")); err != nil {
			return err
		}
		return TombstoneDual(w, DualWriteRequest{
			CurrentCollection: "v1/baselineplan", RevisionCollection: "v1/baselineplanrev",
			EntityParts: []string{"draft-old"}, SchemaVersion: 1, Revision: 2,
			EffectiveAt: "2026-07-02", RecordedAt: t2,
		})
	}); err != nil {
		t.Fatal(err)
	}

	dumpC10 := func(t *testing.T, s household.Store) map[string][]string {
		t.Helper()
		out := map[string][]string{}
		if err := s.View(ctx, func(r household.Reader) error {
			for _, col := range []string{
				"householdgoal", "householdgoalrev",
				"householdlifeevent", "householdlifeeventrev",
				"baselineplan", "baselineplanrev",
			} {
				rows, err := r.Scan("v1/"+col, household.ScanOptions{})
				if err != nil {
					return err
				}
				items := make([]string, 0, len(rows))
				for _, row := range rows {
					var norm map[string]any
					if err := json.Unmarshal(row.Value, &norm); err != nil {
						return err
					}
					canon, err := json.Marshal(norm)
					if err != nil {
						return err
					}
					items = append(items, strings.Join(row.Parts, "/")+"="+string(canon))
				}
				out[col] = items
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		return out
	}
	wantDump := dumpC10(t, srcMem)

	// 1. Copy and Snapshot round-trip active, superseded, and tombstoned C10 envelopes across Memory and SQLite.
	var snapBuf bytes.Buffer
	expReceipt, err := ExportSnapshot(ctx, srcTarget, &snapBuf)
	if err != nil {
		t.Fatalf("ExportSnapshot: %v", err)
	}
	if expReceipt.SchemaVersion != Version || len(expReceipt.Records) != 77 ||
		expReceipt.Records["household_goal"] != 1 || expReceipt.Records["household_goal_revision"] != 4 ||
		expReceipt.Records["household_life_event"] != 1 || expReceipt.Records["household_life_event_revision"] != 4 ||
		expReceipt.Records["baseline_plan"] != 1 || expReceipt.Records["baseline_plan_revision"] != 4 {
		t.Fatalf("unexpected C10 export receipt: %+v", expReceipt)
	}

	memCopyDst, memCopyStore := registerMemoryStore(t)
	if err := Copy(ctx, srcTarget, memCopyDst); err != nil {
		t.Fatalf("Copy memory->memory: %v", err)
	}
	if ver, err := VerifyStore(ctx, memCopyDst); err != nil ||
		ver.Records["household_goal"] != 1 || ver.Records["household_goal_revision"] != 4 ||
		ver.Records["household_life_event"] != 1 || ver.Records["household_life_event_revision"] != 4 ||
		ver.Records["baseline_plan"] != 1 || ver.Records["baseline_plan_revision"] != 4 {
		t.Fatalf("VerifyStore(memCopyDst): err=%v records=%+v", err, ver.Records)
	}
	if !reflect.DeepEqual(dumpC10(t, memCopyStore), wantDump) {
		t.Fatalf("memory Copy mismatch:\ngot  %+v\nwant %+v", dumpC10(t, memCopyStore), wantDump)
	}

	memSnapDst, memSnapStore := registerMemoryStore(t)
	if _, err := ImportSnapshot(ctx, memSnapDst, bytes.NewReader(snapBuf.Bytes())); err != nil {
		t.Fatalf("ImportSnapshot(memory): %v", err)
	}
	if !reflect.DeepEqual(dumpC10(t, memSnapStore), wantDump) {
		t.Fatalf("memory ImportSnapshot mismatch:\ngot  %+v\nwant %+v", dumpC10(t, memSnapStore), wantDump)
	}

	if sqliteEnabled {
		sqlCopyDst := filepath.Join(t.TempDir(), "c10-copy.sqlite")
		if err := Copy(ctx, srcTarget, sqlCopyDst); err != nil {
			t.Fatalf("Copy memory->sqlite: %v", err)
		}
		if ver, err := Verify(ctx, sqlCopyDst); err != nil ||
			ver.Records["household_goal"] != 1 || ver.Records["household_goal_revision"] != 4 ||
			ver.Records["household_life_event"] != 1 || ver.Records["household_life_event_revision"] != 4 ||
			ver.Records["baseline_plan"] != 1 || ver.Records["baseline_plan_revision"] != 4 {
			t.Fatalf("Verify(sqlCopyDst): err=%v records=%+v", err, ver.Records)
		}
		sqlStore, err := OpenStore(ctx, sqlCopyDst)
		if err != nil {
			t.Fatal(err)
		}
		gotSQLCopy := dumpC10(t, sqlStore)
		sqlStore.Close()
		if !reflect.DeepEqual(gotSQLCopy, wantDump) {
			t.Fatalf("sqlite Copy mismatch:\ngot  %+v\nwant %+v", gotSQLCopy, wantDump)
		}

		sqlSnapDst := filepath.Join(t.TempDir(), "c10-snap.sqlite")
		if _, err := ImportSnapshot(ctx, sqlSnapDst, bytes.NewReader(snapBuf.Bytes())); err != nil {
			t.Fatalf("ImportSnapshot(sqlite): %v", err)
		}
		if ver, err := Verify(ctx, sqlSnapDst); err != nil ||
			ver.Records["household_goal"] != 1 || ver.Records["household_goal_revision"] != 4 ||
			ver.Records["household_life_event"] != 1 || ver.Records["household_life_event_revision"] != 4 ||
			ver.Records["baseline_plan"] != 1 || ver.Records["baseline_plan_revision"] != 4 {
			t.Fatalf("Verify(sqlSnapDst): err=%v records=%+v", err, ver.Records)
		}
		sqlSnapStore, err := OpenStore(ctx, sqlSnapDst)
		if err != nil {
			t.Fatal(err)
		}
		gotSQLSnap := dumpC10(t, sqlSnapStore)
		sqlSnapStore.Close()
		if !reflect.DeepEqual(gotSQLSnap, wantDump) {
			t.Fatalf("sqlite ImportSnapshot mismatch:\ngot  %+v\nwant %+v", gotSQLSnap, wantDump)
		}
	}

	// 2. Pre-v22 (schema_version=21) snapshots omitting all 6 C10 collections import cleanly as empty.
	var legacySnap Snapshot
	if err := json.Unmarshal(snapBuf.Bytes(), &legacySnap); err != nil {
		t.Fatal(err)
	}
	legacySnap.SchemaVersion = 21
	c10Names := map[string]bool{
		"householdgoal": true, "householdgoalrev": true,
		"householdlifeevent": true, "householdlifeeventrev": true,
		"baselineplan": true, "baselineplanrev": true,
	}
	filtered := make([]SnapshotCollection, 0, len(legacySnap.Collections))
	for _, sc := range legacySnap.Collections {
		if !c10Names[sc.Name] {
			filtered = append(filtered, sc)
		}
	}
	legacySnap.Collections = filtered
	legacyRaw := resignSnapshot(t, legacySnap)

	legacyMemDst, _ := registerMemoryStore(t)
	if _, err := ImportSnapshot(ctx, legacyMemDst, bytes.NewReader(legacyRaw)); err != nil {
		t.Fatalf("ImportSnapshot pre-v22 into memory failed: %v", err)
	}
	if ver, err := VerifyStore(ctx, legacyMemDst); err != nil ||
		ver.Records["household_goal"] != 0 || ver.Records["household_goal_revision"] != 0 ||
		ver.Records["household_life_event"] != 0 || ver.Records["household_life_event_revision"] != 0 ||
		ver.Records["baseline_plan"] != 0 || ver.Records["baseline_plan_revision"] != 0 {
		t.Fatalf("VerifyStore after pre-v22 import: err=%v records=%+v", err, ver.Records)
	}
	if sqliteEnabled {
		legacySQLDst := filepath.Join(t.TempDir(), "legacy-pre-v22.sqlite")
		if _, err := ImportSnapshot(ctx, legacySQLDst, bytes.NewReader(legacyRaw)); err != nil {
			t.Fatalf("ImportSnapshot pre-v22 into sqlite failed: %v", err)
		}
		if ver, err := Verify(ctx, legacySQLDst); err != nil ||
			ver.Records["household_goal"] != 0 || ver.Records["household_goal_revision"] != 0 ||
			ver.Records["household_life_event"] != 0 || ver.Records["household_life_event_revision"] != 0 ||
			ver.Records["baseline_plan"] != 0 || ver.Records["baseline_plan_revision"] != 0 {
			t.Fatalf("Verify sqlite after pre-v22 import: err=%v records=%+v", err, ver.Records)
		}
	}

	// 3. Snapshot import fails closed on missing companion *rev, future schemaVersion > 1,
	// key/id mismatch, and unknown fields across all 3 C10 pairs.
	var baseSnap Snapshot
	if err := json.Unmarshal(snapBuf.Bytes(), &baseSnap); err != nil {
		t.Fatal(err)
	}
	for _, pair := range [][2]string{
		{"householdgoal", "householdgoalrev"},
		{"householdlifeevent", "householdlifeeventrev"},
		{"baselineplan", "baselineplanrev"},
	} {
		t.Run("rejects_missing_companion_"+pair[1], func(t *testing.T) {
			bad := baseSnap
			bad.Collections = make([]SnapshotCollection, 0, len(baseSnap.Collections))
			for _, sc := range baseSnap.Collections {
				if sc.Name == pair[1] {
					continue
				}
				bad.Collections = append(bad.Collections, sc)
			}
			dst, _ := registerMemoryStore(t)
			if _, err := ImportSnapshot(ctx, dst, bytes.NewReader(resignSnapshot(t, bad))); err == nil {
				t.Fatalf("expected snapshot missing %s to be rejected", pair[1])
			}
		})
		t.Run("rejects_empty_current_missing_companion_"+pair[1], func(t *testing.T) {
			bad := baseSnap
			bad.Collections = make([]SnapshotCollection, 0, len(baseSnap.Collections))
			for _, sc := range baseSnap.Collections {
				if sc.Name == pair[1] {
					continue
				}
				if sc.Name == pair[0] {
					sc.Records = []SnapshotRecord{}
				}
				bad.Collections = append(bad.Collections, sc)
			}
			dst, _ := registerMemoryStore(t)
			if _, err := ImportSnapshot(ctx, dst, bytes.NewReader(resignSnapshot(t, bad))); err == nil {
				t.Fatalf("expected snapshot with empty %s missing %s to be rejected", pair[0], pair[1])
			}
		})
		t.Run("rejects_future_schema_"+pair[0], func(t *testing.T) {
			bad := baseSnap
			bad.Collections = make([]SnapshotCollection, len(baseSnap.Collections))
			for i, sc := range baseSnap.Collections {
				cp := sc
				if sc.Name == pair[0] || sc.Name == pair[1] {
					cp.Records = make([]SnapshotRecord, len(sc.Records))
					for j, rec := range sc.Records {
						cp.Records[j] = SnapshotRecord{
							Parts: rec.Parts,
							Value: json.RawMessage(bytes.ReplaceAll(rec.Value, []byte(`\"schemaVersion\":1`), []byte(`\"schemaVersion\":2`))),
						}
					}
				}
				bad.Collections[i] = cp
			}
			dst, _ := registerMemoryStore(t)
			if _, err := ImportSnapshot(ctx, dst, bytes.NewReader(resignSnapshot(t, bad))); !errors.Is(err, ErrUnsupportedSchemaVersion) {
				t.Fatalf("expected ErrUnsupportedSchemaVersion on future %s, got %v", pair[0], err)
			}
		})
	}
	for _, tc := range []struct {
		name, cur, rev, oldStr, newStr string
	}{
		{"rejects_goal_id_mismatch", "householdgoal", "householdgoalrev", `\"id\":\"goal-education\"`, `\"id\":\"goal-wrong\"`},
		{"rejects_goal_unknown_field", "householdgoal", "householdgoalrev", `\"notes\":\"Four-year college tuition.\"`, `\"notes\":\"Four-year college tuition.\",\"extraField\":1`},
		{"rejects_lifeevent_id_mismatch", "householdlifeevent", "householdlifeeventrev", `\"id\":\"ev-parental-leave\"`, `\"id\":\"ev-wrong\"`},
		{"rejects_lifeevent_unknown_field", "householdlifeevent", "householdlifeeventrev", `\"notes\":\"Six-month parental leave.\"`, `\"notes\":\"Six-month parental leave.\",\"extraField\":1`},
		{"rejects_baselineplan_id_mismatch", "baselineplan", "baselineplanrev", `\"id\":\"default\"`, `\"id\":\"wrong-plan\"`},
		{"rejects_baselineplan_unknown_field", "baselineplan", "baselineplanrev", `\"notes\":\"Household baseline plan.\"`, `\"notes\":\"Household baseline plan.\",\"extraField\":1`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bad := baseSnap
			bad.Collections = make([]SnapshotCollection, len(baseSnap.Collections))
			for i, sc := range baseSnap.Collections {
				cp := sc
				if sc.Name == tc.cur || sc.Name == tc.rev {
					cp.Records = make([]SnapshotRecord, len(sc.Records))
					for j, rec := range sc.Records {
						cp.Records[j] = SnapshotRecord{
							Parts: rec.Parts,
							Value: json.RawMessage(bytes.ReplaceAll(rec.Value, []byte(tc.oldStr), []byte(tc.newStr))),
						}
					}
				}
				bad.Collections[i] = cp
			}
			dst, _ := registerMemoryStore(t)
			if _, err := ImportSnapshot(ctx, dst, bytes.NewReader(resignSnapshot(t, bad))); err == nil {
				t.Fatalf("expected snapshot %s to be rejected", tc.name)
			}
		})
	}
}

func TestCopySnapshotVerifyTaxYearPosition(t *testing.T) {
	ctx := t.Context()
	t1 := time.Date(2026, 7, 1, 12, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 7, 2, 12, 0, 0, 0, time.UTC)
	sha1 := strings.Repeat("b", 64)

	srcTarget, srcMem := registerMemoryStore(t)
	if err := srcMem.Update(ctx, func(w household.Writer) error {
		// Active TaxYearPosition rev 1 -> rev 2 (superseded rev 1 + active rev 2).
		if err := writeC1Dual(t, w, "v1/taxyearposition", "v1/taxyearpositionrev", "2026", 1, "2026-06-30", t1,
			sampleTaxYearPositionPayloadJSON(2026, "married_joint")); err != nil {
			return err
		}
		if err := writeC1Dual(t, w, "v1/taxyearposition", "v1/taxyearpositionrev", "2026", 2, "2026-12-31", t2,
			sampleTaxYearPositionPayloadJSON(2026, "single")); err != nil {
			return err
		}
		// Archived (tombstoned) TaxYearPosition rev 1 -> tombstoned rev 2.
		if err := writeC1Dual(t, w, "v1/taxyearposition", "v1/taxyearpositionrev", "2025", 1, "2025-12-31", t1,
			`{"taxYear":2025,"filingStatus":"married_joint","priorYearSafeHarbor":{"returnFiled":false,"totalTax":{"currency":"USD","amount":"0.00"},"agi":{"currency":"USD","amount":"0.00"}}}`); err != nil {
			return err
		}
		if err := TombstoneDual(w, DualWriteRequest{
			CurrentCollection:  "v1/taxyearposition",
			RevisionCollection: "v1/taxyearpositionrev",
			EntityParts:        []string{"2025"},
			SchemaVersion:      1,
			Revision:           2,
			EffectiveAt:        "2026-07-02",
			RecordedAt:         t2,
		}); err != nil {
			return err
		}
		// DocumentRef/v1.1 records (k1 with required taxYear + w2 with optional taxYear).
		if err := writeC1Dual(t, w, "v1/documentref", "v1/documentrefrev", "doc-k1-2026", 1, "2026-03-15", t1,
			fmt.Sprintf(`{"id":"doc-k1-2026","kind":"k1","title":"Cedar LP K-1","uri":"file:///demo/k1-2026.pdf","sha256":%q,"effectiveDate":"2026-03-15","taxYear":2026,"linkedRefs":[]}`, sha1)); err != nil {
			return err
		}
		return writeC1Dual(t, w, "v1/documentref", "v1/documentrefrev", "doc-w2-2026", 1, "2026-01-31", t1,
			fmt.Sprintf(`{"id":"doc-w2-2026","kind":"w2","title":"2026 W-2","uri":"file:///demo/w2-2026.pdf","sha256":%q,"effectiveDate":"2026-01-31","taxYear":2026,"linkedRefs":[]}`, sha1))
	}); err != nil {
		t.Fatal(err)
	}

	dumpTYP := func(t *testing.T, st household.Store) map[string][]string {
		t.Helper()
		out := map[string][]string{}
		if err := st.View(ctx, func(r household.Reader) error {
			for _, col := range []string{"v1/taxyearposition", "v1/taxyearpositionrev", "v1/documentref", "v1/documentrefrev"} {
				rows, err := r.Scan(col, household.ScanOptions{})
				if err != nil {
					return err
				}
				items := make([]string, 0, len(rows))
				for _, row := range rows {
					var norm any
					if err := json.Unmarshal(row.Value, &norm); err != nil {
						return err
					}
					canon, err := json.Marshal(norm)
					if err != nil {
						return err
					}
					items = append(items, strings.Join(row.Parts, "/")+"="+string(canon))
				}
				out[col] = items
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		return out
	}
	wantDump := dumpTYP(t, srcMem)

	// 1. Copy and Snapshot round-trip active, superseded, and tombstoned TaxYearPosition envelopes across Memory and SQLite.
	var snapBuf bytes.Buffer
	expReceipt, err := ExportSnapshot(ctx, srcTarget, &snapBuf)
	if err != nil {
		t.Fatalf("ExportSnapshot: %v", err)
	}
	if expReceipt.SchemaVersion != Version || len(expReceipt.Records) != 77 ||
		expReceipt.Records["tax_year_position"] != 1 || expReceipt.Records["tax_year_position_revision"] != 4 ||
		expReceipt.Records["document_ref"] != 2 || expReceipt.Records["document_ref_revision"] != 2 {
		t.Fatalf("unexpected TaxYearPosition export receipt: %+v", expReceipt)
	}

	memCopyDst, memCopyStore := registerMemoryStore(t)
	if err := Copy(ctx, srcTarget, memCopyDst); err != nil {
		t.Fatalf("Copy memory->memory: %v", err)
	}
	if ver, err := VerifyStore(ctx, memCopyDst); err != nil ||
		ver.Records["tax_year_position"] != 1 || ver.Records["tax_year_position_revision"] != 4 {
		t.Fatalf("VerifyStore(memCopyDst): err=%v records=%+v", err, ver.Records)
	}
	if !reflect.DeepEqual(dumpTYP(t, memCopyStore), wantDump) {
		t.Fatalf("memory Copy mismatch:\ngot  %+v\nwant %+v", dumpTYP(t, memCopyStore), wantDump)
	}

	memSnapDst, memSnapStore := registerMemoryStore(t)
	if _, err := ImportSnapshot(ctx, memSnapDst, bytes.NewReader(snapBuf.Bytes())); err != nil {
		t.Fatalf("ImportSnapshot(memory): %v", err)
	}
	if !reflect.DeepEqual(dumpTYP(t, memSnapStore), wantDump) {
		t.Fatalf("memory ImportSnapshot mismatch:\ngot  %+v\nwant %+v", dumpTYP(t, memSnapStore), wantDump)
	}

	if sqliteEnabled {
		sqlCopyDst := filepath.Join(t.TempDir(), "typ-copy.sqlite")
		if err := Copy(ctx, srcTarget, sqlCopyDst); err != nil {
			t.Fatalf("Copy memory->sqlite: %v", err)
		}
		if ver, err := Verify(ctx, sqlCopyDst); err != nil ||
			ver.Records["tax_year_position"] != 1 || ver.Records["tax_year_position_revision"] != 4 {
			t.Fatalf("Verify(sqlCopyDst): err=%v records=%+v", err, ver.Records)
		}
		sqlStore, err := OpenStore(ctx, sqlCopyDst)
		if err != nil {
			t.Fatal(err)
		}
		gotSQLCopy := dumpTYP(t, sqlStore)
		sqlStore.Close()
		if !reflect.DeepEqual(gotSQLCopy, wantDump) {
			t.Fatalf("sqlite Copy mismatch:\ngot  %+v\nwant %+v", gotSQLCopy, wantDump)
		}

		sqlSnapDst := filepath.Join(t.TempDir(), "typ-snap.sqlite")
		if _, err := ImportSnapshot(ctx, sqlSnapDst, bytes.NewReader(snapBuf.Bytes())); err != nil {
			t.Fatalf("ImportSnapshot(sqlite): %v", err)
		}
		if ver, err := Verify(ctx, sqlSnapDst); err != nil ||
			ver.Records["tax_year_position"] != 1 || ver.Records["tax_year_position_revision"] != 4 {
			t.Fatalf("Verify(sqlSnapDst): err=%v records=%+v", err, ver.Records)
		}
		sqlSnapStore, err := OpenStore(ctx, sqlSnapDst)
		if err != nil {
			t.Fatal(err)
		}
		gotSQLSnap := dumpTYP(t, sqlSnapStore)
		sqlSnapStore.Close()
		if !reflect.DeepEqual(gotSQLSnap, wantDump) {
			t.Fatalf("sqlite ImportSnapshot mismatch:\ngot  %+v\nwant %+v", gotSQLSnap, wantDump)
		}
	}

	// 2. Pre-v23 (schema_version=22) legacy snapshots omitting taxyearposition/taxyearpositionrev import cleanly as empty.
	var legacySnap Snapshot
	if err := json.Unmarshal(snapBuf.Bytes(), &legacySnap); err != nil {
		t.Fatal(err)
	}
	legacySnap.SchemaVersion = 22
	filtered := make([]SnapshotCollection, 0, len(legacySnap.Collections))
	for _, sc := range legacySnap.Collections {
		if sc.Name != "taxyearposition" && sc.Name != "taxyearpositionrev" {
			filtered = append(filtered, sc)
		}
	}
	legacySnap.Collections = filtered
	legacyRaw := resignSnapshot(t, legacySnap)

	legacyMemDst, _ := registerMemoryStore(t)
	if _, err := ImportSnapshot(ctx, legacyMemDst, bytes.NewReader(legacyRaw)); err != nil {
		t.Fatalf("ImportSnapshot pre-v23 into memory failed: %v", err)
	}
	if ver, err := VerifyStore(ctx, legacyMemDst); err != nil ||
		ver.Records["tax_year_position"] != 0 || ver.Records["tax_year_position_revision"] != 0 {
		t.Fatalf("VerifyStore after pre-v23 import: err=%v records=%+v", err, ver.Records)
	}
	if sqliteEnabled {
		legacySQLDst := filepath.Join(t.TempDir(), "legacy-pre-v23.sqlite")
		if _, err := ImportSnapshot(ctx, legacySQLDst, bytes.NewReader(legacyRaw)); err != nil {
			t.Fatalf("ImportSnapshot pre-v23 into sqlite failed: %v", err)
		}
		if ver, err := Verify(ctx, legacySQLDst); err != nil ||
			ver.Records["tax_year_position"] != 0 || ver.Records["tax_year_position_revision"] != 0 {
			t.Fatalf("Verify sqlite after pre-v23 import: err=%v records=%+v", err, ver.Records)
		}
	}

	// 3. Snapshot import fails closed on missing companion taxyearpositionrev, future schemaVersion > 1,
	// key/taxYear mismatch, secret material, unknown field, and DocumentRef/v1.1 taxYear violation.
	var baseSnap Snapshot
	if err := json.Unmarshal(snapBuf.Bytes(), &baseSnap); err != nil {
		t.Fatal(err)
	}
	t.Run("rejects_missing_companion_taxyearpositionrev", func(t *testing.T) {
		bad := baseSnap
		bad.Collections = make([]SnapshotCollection, 0, len(baseSnap.Collections))
		for _, sc := range baseSnap.Collections {
			if sc.Name == "taxyearpositionrev" {
				continue
			}
			bad.Collections = append(bad.Collections, sc)
		}
		dst, _ := registerMemoryStore(t)
		if _, err := ImportSnapshot(ctx, dst, bytes.NewReader(resignSnapshot(t, bad))); err == nil {
			t.Fatal("expected snapshot missing taxyearpositionrev to be rejected")
		}
	})
	t.Run("rejects_empty_current_missing_companion_taxyearpositionrev", func(t *testing.T) {
		bad := baseSnap
		bad.Collections = make([]SnapshotCollection, 0, len(baseSnap.Collections))
		for _, sc := range baseSnap.Collections {
			if sc.Name == "taxyearpositionrev" {
				continue
			}
			if sc.Name == "taxyearposition" {
				sc.Records = []SnapshotRecord{}
			}
			bad.Collections = append(bad.Collections, sc)
		}
		dst, _ := registerMemoryStore(t)
		if _, err := ImportSnapshot(ctx, dst, bytes.NewReader(resignSnapshot(t, bad))); err == nil {
			t.Fatal("expected snapshot with empty taxyearposition missing taxyearpositionrev to be rejected")
		}
	})
	t.Run("rejects_future_schema_taxyearposition", func(t *testing.T) {
		bad := baseSnap
		bad.Collections = make([]SnapshotCollection, len(baseSnap.Collections))
		for i, sc := range baseSnap.Collections {
			cp := sc
			if sc.Name == "taxyearposition" || sc.Name == "taxyearpositionrev" {
				cp.Records = make([]SnapshotRecord, len(sc.Records))
				for j, rec := range sc.Records {
					cp.Records[j] = SnapshotRecord{
						Parts: rec.Parts,
						Value: json.RawMessage(bytes.ReplaceAll(rec.Value, []byte(`\"schemaVersion\":1`), []byte(`\"schemaVersion\":2`))),
					}
				}
			}
			bad.Collections[i] = cp
		}
		dst, _ := registerMemoryStore(t)
		if _, err := ImportSnapshot(ctx, dst, bytes.NewReader(resignSnapshot(t, bad))); !errors.Is(err, ErrUnsupportedSchemaVersion) {
			t.Fatalf("expected ErrUnsupportedSchemaVersion on future taxyearposition, got %v", err)
		}
	})
	t.Run("rejects_taxyear_key_mismatch", func(t *testing.T) {
		bad := baseSnap
		bad.Collections = make([]SnapshotCollection, len(baseSnap.Collections))
		for i, sc := range baseSnap.Collections {
			cp := sc
			if sc.Name == "taxyearposition" || sc.Name == "taxyearpositionrev" {
				cp.Records = make([]SnapshotRecord, len(sc.Records))
				for j, rec := range sc.Records {
					cp.Records[j] = SnapshotRecord{
						Parts: rec.Parts,
						Value: json.RawMessage(bytes.ReplaceAll(rec.Value, []byte(`\"taxYear\":2026`), []byte(`\"taxYear\":2027`))),
					}
				}
			}
			bad.Collections[i] = cp
		}
		dst, _ := registerMemoryStore(t)
		if _, err := ImportSnapshot(ctx, dst, bytes.NewReader(resignSnapshot(t, bad))); err == nil {
			t.Fatal("expected snapshot with TaxYearPosition taxYear/key mismatch to be rejected")
		}
	})
	t.Run("rejects_secret_material_in_notes", func(t *testing.T) {
		bad := baseSnap
		bad.Collections = make([]SnapshotCollection, len(baseSnap.Collections))
		for i, sc := range baseSnap.Collections {
			cp := sc
			if sc.Name == "taxyearposition" || sc.Name == "taxyearpositionrev" {
				cp.Records = make([]SnapshotRecord, len(sc.Records))
				for j, rec := range sc.Records {
					cp.Records[j] = SnapshotRecord{
						Parts: rec.Parts,
						Value: json.RawMessage(bytes.ReplaceAll(rec.Value, []byte(`Indented note for CPA.`), []byte(`mnemonic: abandon ability`))),
					}
				}
			}
			bad.Collections[i] = cp
		}
		dst, _ := registerMemoryStore(t)
		if _, err := ImportSnapshot(ctx, dst, bytes.NewReader(resignSnapshot(t, bad))); err == nil {
			t.Fatal("expected snapshot with secret material in TaxYearPosition notes to be rejected")
		}
	})
	t.Run("rejects_document_ref_v1_1_k1_missing_taxyear", func(t *testing.T) {
		bad := baseSnap
		bad.Collections = make([]SnapshotCollection, len(baseSnap.Collections))
		for i, sc := range baseSnap.Collections {
			cp := sc
			if sc.Name == "documentref" || sc.Name == "documentrefrev" {
				cp.Records = make([]SnapshotRecord, len(sc.Records))
				for j, rec := range sc.Records {
					cp.Records[j] = SnapshotRecord{
						Parts: rec.Parts,
						Value: json.RawMessage(bytes.ReplaceAll(rec.Value, []byte(`,\"taxYear\":2026`), []byte(``))),
					}
				}
			}
			bad.Collections[i] = cp
		}
		dst, _ := registerMemoryStore(t)
		if _, err := ImportSnapshot(ctx, dst, bytes.NewReader(resignSnapshot(t, bad))); err == nil {
			t.Fatal("expected snapshot with k1 DocumentRef missing taxYear to be rejected")
		}
	})
}

func TestCopySnapshotVerifyPrivateBusinessK1(t *testing.T) {
	ctx := t.Context()
	t1 := time.Date(2026, 3, 15, 12, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 9, 15, 12, 0, 0, 0, time.UTC)

	srcTarget, srcMem := registerMemoryStore(t)
	if err := srcMem.Update(ctx, func(w household.Writer) error {
		// Active PrivateBusinessK1 rev 1 (estimated) -> rev 2 (final Worked Case 1).
		if err := writeC1Dual(t, w, "v1/privatebusinessk1", "v1/privatebusinessk1rev", "cedar-lp-2026", 1, "2026-03-15", t1,
			samplePrivateBusinessK1WorkedCase1JSON("cedar-lp-2026", "estimated")); err != nil {
			return err
		}
		if err := writeC1Dual(t, w, "v1/privatebusinessk1", "v1/privatebusinessk1rev", "cedar-lp-2026", 2, "2026-09-15", t2,
			samplePrivateBusinessK1WorkedCase1JSON("cedar-lp-2026", "final")); err != nil {
			return err
		}
		// Archived (tombstoned) S-Corp rev 1 -> tombstoned rev 2.
		if err := writeC1Dual(t, w, "v1/privatebusinessk1", "v1/privatebusinessk1rev", "maple-scorp-2025", 1, "2025-12-31", t1,
			`{"id":"maple-scorp-2025","assetId":"maple-scorp","taxYear":2025,"entityForm":"s_corp_1120s","status":"final","activityType":"non_passive","items":{"ordinaryBusinessIncome":{"currency":"USD","amount":"-10000.00"},"distributions":{"currency":"USD","amount":"0.00"}},"capitalAccount":{"method":"scorp_stock_basis","beginningCapital":{"currency":"USD","amount":"10000.00"},"contributions":{"currency":"USD","amount":"0.00"},"currentYearNetIncomeLoss":{"currency":"USD","amount":"-10000.00"},"distributions":{"currency":"USD","amount":"0.00"},"endingCapital":{"currency":"USD","amount":"0.00"}}}`); err != nil {
			return err
		}
		return TombstoneDual(w, DualWriteRequest{
			CurrentCollection:  "v1/privatebusinessk1",
			RevisionCollection: "v1/privatebusinessk1rev",
			EntityParts:        []string{"maple-scorp-2025"},
			SchemaVersion:      1,
			Revision:           2,
			EffectiveAt:        "2026-09-15",
			RecordedAt:         t2,
		})
	}); err != nil {
		t.Fatal(err)
	}

	dumpK1 := func(t *testing.T, st household.Store) map[string][]string {
		t.Helper()
		out := map[string][]string{}
		if err := st.View(ctx, func(r household.Reader) error {
			for _, col := range []string{"v1/privatebusinessk1", "v1/privatebusinessk1rev"} {
				rows, err := r.Scan(col, household.ScanOptions{})
				if err != nil {
					return err
				}
				items := make([]string, 0, len(rows))
				for _, row := range rows {
					var norm any
					if err := json.Unmarshal(row.Value, &norm); err != nil {
						return err
					}
					canon, err := json.Marshal(norm)
					if err != nil {
						return err
					}
					items = append(items, strings.Join(row.Parts, "/")+"="+string(canon))
				}
				out[col] = items
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		return out
	}
	wantDump := dumpK1(t, srcMem)

	// 1. Copy and Snapshot round-trip active, superseded, and tombstoned K-1 envelopes across Memory and SQLite.
	var snapBuf bytes.Buffer
	expReceipt, err := ExportSnapshot(ctx, srcTarget, &snapBuf)
	if err != nil {
		t.Fatalf("ExportSnapshot: %v", err)
	}
	if expReceipt.SchemaVersion != Version || len(expReceipt.Records) != 77 ||
		expReceipt.Records["private_business_k1"] != 1 || expReceipt.Records["private_business_k1_revision"] != 4 {
		t.Fatalf("unexpected PrivateBusinessK1 export receipt: %+v", expReceipt)
	}

	memCopyDst, memCopyStore := registerMemoryStore(t)
	if err := Copy(ctx, srcTarget, memCopyDst); err != nil {
		t.Fatalf("Copy memory->memory: %v", err)
	}
	if ver, err := VerifyStore(ctx, memCopyDst); err != nil ||
		ver.Records["private_business_k1"] != 1 || ver.Records["private_business_k1_revision"] != 4 {
		t.Fatalf("VerifyStore(memCopyDst): err=%v records=%+v", err, ver.Records)
	}
	if !reflect.DeepEqual(dumpK1(t, memCopyStore), wantDump) {
		t.Fatalf("memory Copy mismatch:\ngot  %+v\nwant %+v", dumpK1(t, memCopyStore), wantDump)
	}

	memSnapDst, memSnapStore := registerMemoryStore(t)
	if _, err := ImportSnapshot(ctx, memSnapDst, bytes.NewReader(snapBuf.Bytes())); err != nil {
		t.Fatalf("ImportSnapshot(memory): %v", err)
	}
	if !reflect.DeepEqual(dumpK1(t, memSnapStore), wantDump) {
		t.Fatalf("memory ImportSnapshot mismatch:\ngot  %+v\nwant %+v", dumpK1(t, memSnapStore), wantDump)
	}

	if sqliteEnabled {
		sqlCopyDst := filepath.Join(t.TempDir(), "k1-copy.sqlite")
		if err := Copy(ctx, srcTarget, sqlCopyDst); err != nil {
			t.Fatalf("Copy memory->sqlite: %v", err)
		}
		if ver, err := Verify(ctx, sqlCopyDst); err != nil ||
			ver.Records["private_business_k1"] != 1 || ver.Records["private_business_k1_revision"] != 4 {
			t.Fatalf("Verify(sqlCopyDst): err=%v records=%+v", err, ver.Records)
		}
		sqlStore, err := OpenStore(ctx, sqlCopyDst)
		if err != nil {
			t.Fatal(err)
		}
		gotSQLCopy := dumpK1(t, sqlStore)
		sqlStore.Close()
		if !reflect.DeepEqual(gotSQLCopy, wantDump) {
			t.Fatalf("sqlite Copy mismatch:\ngot  %+v\nwant %+v", gotSQLCopy, wantDump)
		}

		sqlSnapDst := filepath.Join(t.TempDir(), "k1-snap.sqlite")
		if _, err := ImportSnapshot(ctx, sqlSnapDst, bytes.NewReader(snapBuf.Bytes())); err != nil {
			t.Fatalf("ImportSnapshot(sqlite): %v", err)
		}
		if ver, err := Verify(ctx, sqlSnapDst); err != nil ||
			ver.Records["private_business_k1"] != 1 || ver.Records["private_business_k1_revision"] != 4 {
			t.Fatalf("Verify(sqlSnapDst): err=%v records=%+v", err, ver.Records)
		}
		sqlSnapStore, err := OpenStore(ctx, sqlSnapDst)
		if err != nil {
			t.Fatal(err)
		}
		gotSQLSnap := dumpK1(t, sqlSnapStore)
		sqlSnapStore.Close()
		if !reflect.DeepEqual(gotSQLSnap, wantDump) {
			t.Fatalf("sqlite ImportSnapshot mismatch:\ngot  %+v\nwant %+v", gotSQLSnap, wantDump)
		}
	}

	// 2. Pre-v24 (schema_version=23) legacy snapshots omitting privatebusinessk1/privatebusinessk1rev import cleanly as empty.
	var legacySnap Snapshot
	if err := json.Unmarshal(snapBuf.Bytes(), &legacySnap); err != nil {
		t.Fatal(err)
	}
	legacySnap.SchemaVersion = 23
	filtered := make([]SnapshotCollection, 0, len(legacySnap.Collections))
	for _, sc := range legacySnap.Collections {
		if sc.Name != "privatebusinessk1" && sc.Name != "privatebusinessk1rev" {
			filtered = append(filtered, sc)
		}
	}
	legacySnap.Collections = filtered
	legacyRaw := resignSnapshot(t, legacySnap)

	legacyMemDst, _ := registerMemoryStore(t)
	if _, err := ImportSnapshot(ctx, legacyMemDst, bytes.NewReader(legacyRaw)); err != nil {
		t.Fatalf("ImportSnapshot pre-v24 into memory failed: %v", err)
	}
	if ver, err := VerifyStore(ctx, legacyMemDst); err != nil ||
		ver.Records["private_business_k1"] != 0 || ver.Records["private_business_k1_revision"] != 0 {
		t.Fatalf("VerifyStore after pre-v24 import: err=%v records=%+v", err, ver.Records)
	}
	if sqliteEnabled {
		legacySQLDst := filepath.Join(t.TempDir(), "legacy-pre-v24.sqlite")
		if _, err := ImportSnapshot(ctx, legacySQLDst, bytes.NewReader(legacyRaw)); err != nil {
			t.Fatalf("ImportSnapshot pre-v24 into sqlite failed: %v", err)
		}
		if ver, err := Verify(ctx, legacySQLDst); err != nil ||
			ver.Records["private_business_k1"] != 0 || ver.Records["private_business_k1_revision"] != 0 {
			t.Fatalf("Verify sqlite after pre-v24 import: err=%v records=%+v", err, ver.Records)
		}
	}

	// 3. Snapshot import fails closed on missing companion privatebusinessk1rev, future schemaVersion > 1,
	// exact-cent rollforward error, S-corp negative endingCapital, qualifiedDividends > ordinaryDividends, and secret notes.
	var baseSnap Snapshot
	if err := json.Unmarshal(snapBuf.Bytes(), &baseSnap); err != nil {
		t.Fatal(err)
	}
	mutateK1Snap := func(oldText, newText string) []byte {
		bad := baseSnap
		bad.Collections = make([]SnapshotCollection, len(baseSnap.Collections))
		for i, sc := range baseSnap.Collections {
			cp := sc
			if sc.Name == "privatebusinessk1" || sc.Name == "privatebusinessk1rev" {
				cp.Records = make([]SnapshotRecord, len(sc.Records))
				for j, rec := range sc.Records {
					cp.Records[j] = SnapshotRecord{
						Parts: rec.Parts,
						Value: json.RawMessage(bytes.ReplaceAll(rec.Value, []byte(oldText), []byte(newText))),
					}
				}
			}
			bad.Collections[i] = cp
		}
		return resignSnapshot(t, bad)
	}

	t.Run("rejects_missing_companion_privatebusinessk1rev", func(t *testing.T) {
		bad := baseSnap
		bad.Collections = make([]SnapshotCollection, 0, len(baseSnap.Collections))
		for _, sc := range baseSnap.Collections {
			if sc.Name == "privatebusinessk1rev" {
				continue
			}
			bad.Collections = append(bad.Collections, sc)
		}
		dst, _ := registerMemoryStore(t)
		if _, err := ImportSnapshot(ctx, dst, bytes.NewReader(resignSnapshot(t, bad))); err == nil {
			t.Fatal("expected snapshot missing privatebusinessk1rev to be rejected")
		}
	})
	t.Run("rejects_empty_current_missing_companion_privatebusinessk1rev", func(t *testing.T) {
		bad := baseSnap
		bad.Collections = make([]SnapshotCollection, 0, len(baseSnap.Collections))
		for _, sc := range baseSnap.Collections {
			if sc.Name == "privatebusinessk1rev" {
				continue
			}
			if sc.Name == "privatebusinessk1" {
				sc.Records = []SnapshotRecord{}
			}
			bad.Collections = append(bad.Collections, sc)
		}
		dst, _ := registerMemoryStore(t)
		if _, err := ImportSnapshot(ctx, dst, bytes.NewReader(resignSnapshot(t, bad))); err == nil {
			t.Fatal("expected snapshot with empty privatebusinessk1 missing privatebusinessk1rev to be rejected")
		}
	})
	t.Run("rejects_future_schema_privatebusinessk1", func(t *testing.T) {
		dst, _ := registerMemoryStore(t)
		if _, err := ImportSnapshot(ctx, dst, bytes.NewReader(mutateK1Snap(`\"schemaVersion\":1`, `\"schemaVersion\":2`))); !errors.Is(err, ErrUnsupportedSchemaVersion) {
			t.Fatalf("expected ErrUnsupportedSchemaVersion on future privatebusinessk1, got %v", err)
		}
	})
	t.Run("rejects_1cent_rollforward_mismatch", func(t *testing.T) {
		dst, _ := registerMemoryStore(t)
		if _, err := ImportSnapshot(ctx, dst, bytes.NewReader(mutateK1Snap(`\"155750.00\"`, `\"155750.01\"`))); err == nil {
			t.Fatal("expected snapshot with 1-cent K-1 rollforward mismatch to be rejected")
		}
	})
	t.Run("rejects_scorp_negative_ending_capital", func(t *testing.T) {
		dst, _ := registerMemoryStore(t)
		bad := mutateK1Snap(
			`\"currentYearNetIncomeLoss\":{\"currency\":\"USD\",\"amount\":\"-10000.00\"},\"distributions\":{\"currency\":\"USD\",\"amount\":\"0.00\"},\"endingCapital\":{\"currency\":\"USD\",\"amount\":\"0.00\"}`,
			`\"currentYearNetIncomeLoss\":{\"currency\":\"USD\",\"amount\":\"-10000.01\"},\"distributions\":{\"currency\":\"USD\",\"amount\":\"0.00\"},\"endingCapital\":{\"currency\":\"USD\",\"amount\":\"-0.01\"}`,
		)
		if _, err := ImportSnapshot(ctx, dst, bytes.NewReader(bad)); err == nil {
			t.Fatal("expected snapshot with negative S-corp endingCapital to be rejected")
		}
	})
	t.Run("rejects_qualified_dividends_gt_ordinary", func(t *testing.T) {
		dst, _ := registerMemoryStore(t)
		if _, err := ImportSnapshot(ctx, dst, bytes.NewReader(mutateK1Snap(`\"950.00\"`, `\"1200.01\"`))); err == nil {
			t.Fatal("expected snapshot with qualifiedDividends > ordinaryDividends to be rejected")
		}
	})
	t.Run("rejects_secret_material_in_notes", func(t *testing.T) {
		dst, _ := registerMemoryStore(t)
		if _, err := ImportSnapshot(ctx, dst, bytes.NewReader(mutateK1Snap(`Partner tax-basis capital account.`, `mnemonic: abandon ability`))); err == nil {
			t.Fatal("expected snapshot with secret material in PrivateBusinessK1 notes to be rejected")
		}
	})
}

func TestSnapshotC11EvidenceAndIntakeRoundTripAndLegacyCompatibility(t *testing.T) {
	ctx := t.Context()
	t1 := time.Date(2026, 3, 15, 12, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 9, 15, 12, 0, 0, 0, time.UTC)
	shaA := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	shaB := "fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210"

	evActiveV1 := `{"id":"ev-policy-2026","targetRef":"policy:term-20y","fieldPath":"/coverageAmount","value":{"kind":"usd","usd":{"currency":"USD","amount":"1500000.00"}},"canonicalValue":"usd:150000000","documentRefId":"doc-policy-dec-2026","documentSha256":"` + shaA + `","locator":{"pageStart":1,"pageEnd":2,"section":"Declarations","lineOrBox":"Box 4","characterSpan":"10:42"},"effectiveDate":"2026-03-15","observedAt":"2026-03-15T12:00:00Z","extractionMethod":"ocr_extraction","qualityState":"unverified_extraction","verificationStatus":"unverified","authorityRank":20,"modelConfidenceBps":9600,"extractionAgent":"local-ocr-v1","intakeId":"intake-policy-2026","evidenceDigest":"` + shaB + `","notes":"Initial declarations OCR extraction."}`
	evActiveV2 := `{"id":"ev-policy-2026","targetRef":"policy:term-20y","fieldPath":"/coverageAmount","value":{"kind":"usd","usd":{"currency":"USD","amount":"1500000.00"}},"canonicalValue":"usd:150000000","documentRefId":"doc-policy-dec-2026","documentSha256":"` + shaA + `","locator":{"pageStart":1,"pageEnd":2,"section":"Declarations","lineOrBox":"Box 4","characterSpan":"10:42"},"effectiveDate":"2026-03-15","observedAt":"2026-03-15T12:00:00Z","extractionMethod":"ocr_extraction","qualityState":"authoritative_observed","verificationStatus":"verified","authorityRank":10,"modelConfidenceBps":9600,"extractionAgent":"local-ocr-v1","intakeId":"intake-policy-2026","verifiedAt":"2026-09-15T12:00:00Z","verifiedByEntityId":"entity-alex","verificationNote":"Verified against declarations.","relatedRevisions":[{"targetRef":{"domain":"insurance-policy","keyParts":["term-20y"]},"revision":"1"}],"evidenceDigest":"` + shaB + `","notes":"Verified declarations page."}`
	evOld := `{"id":"ev-old-tax-2025","targetRef":"tax:2025%2Fentity-alex","fieldPath":"/agi","value":{"kind":"currency_amount","currencyAmount":{"currency":"EUR","amount":"85000.50"}},"canonicalValue":"currency:EUR:8500050","effectiveDate":"2025-12-31","observedAt":"2026-01-15T08:00:00Z","extractionMethod":"manual_entry","qualityState":"manual_attested","verificationStatus":"verified","verifiedAt":"2026-01-15T08:05:00Z","verifiedByEntityId":"entity-alex","evidenceDigest":"` + shaA + `"}`

	intakeActiveV1 := `{"id":"intake-policy-2026","documentRefId":"doc-policy-dec-2026","documentSha256":"` + shaA + `","documentProfile":"insurance_policy","extractionMethod":"ocr_extraction","extractionAgent":"local-ocr-v1","completeness":"partial","contentDigest":"` + shaB + `","extractedEvidenceIds":["ev-policy-2026"],"unextractedFields":["/rider/waiver"],"conflictCount":0,"warnings":["Page 3 lightly faded"],"observedAt":"2026-03-15T12:00:00Z","notes":"First OCR pass."}`
	intakeActiveV2 := `{"id":"intake-policy-2026","documentRefId":"doc-policy-dec-2026","documentSha256":"` + shaA + `","documentProfile":"insurance_policy","extractionMethod":"hybrid_extraction","extractionAgent":"local-hybrid-v2","completeness":"complete","contentDigest":"` + shaA + `","extractedEvidenceIds":["ev-policy-2026"],"stagedProposalId":"prop-policy-2026","conflictCount":1,"observedAt":"2026-09-15T12:00:00Z","notes":"Complete re-extraction."}`
	intakeOld := `{"id":"intake-old-2025","documentRefId":"doc-trust-2025","documentSha256":"` + shaB + `","documentProfile":"trust","extractionMethod":"manual_entry","extractionAgent":"manual-review-v1","completeness":"complete","contentDigest":"` + shaB + `","extractedEvidenceIds":["ev-old-tax-2025"],"conflictCount":0,"observedAt":"2025-12-31T10:00:00Z"}`

	srcTarget, srcMem := registerMemoryStore(t)
	if err := srcMem.Update(ctx, func(w household.Writer) error {
		if err := writeC1Dual(t, w, "v1/evidenceref", "v1/evidencerefrev", "ev-policy-2026", 1, "2026-03-15", t1, evActiveV1); err != nil {
			return err
		}
		if err := writeC1Dual(t, w, "v1/evidenceref", "v1/evidencerefrev", "ev-policy-2026", 2, "2026-09-15", t2, evActiveV2); err != nil {
			return err
		}
		if err := writeC1Dual(t, w, "v1/evidenceref", "v1/evidencerefrev", "ev-old-tax-2025", 1, "2025-12-31", t1, evOld); err != nil {
			return err
		}
		if err := TombstoneDual(w, DualWriteRequest{
			CurrentCollection:  "v1/evidenceref",
			RevisionCollection: "v1/evidencerefrev",
			EntityParts:        []string{"ev-old-tax-2025"},
			SchemaVersion:      1,
			Revision:           2,
			EffectiveAt:        "2026-09-15",
			RecordedAt:         t2,
		}); err != nil {
			return err
		}
		if err := writeC1Dual(t, w, "v1/extractionintake", "v1/extractionintakerev", "intake-policy-2026", 1, "2026-03-15", t1, intakeActiveV1); err != nil {
			return err
		}
		if err := writeC1Dual(t, w, "v1/extractionintake", "v1/extractionintakerev", "intake-policy-2026", 2, "2026-09-15", t2, intakeActiveV2); err != nil {
			return err
		}
		if err := writeC1Dual(t, w, "v1/extractionintake", "v1/extractionintakerev", "intake-old-2025", 1, "2025-12-31", t1, intakeOld); err != nil {
			return err
		}
		return TombstoneDual(w, DualWriteRequest{
			CurrentCollection:  "v1/extractionintake",
			RevisionCollection: "v1/extractionintakerev",
			EntityParts:        []string{"intake-old-2025"},
			SchemaVersion:      1,
			Revision:           2,
			EffectiveAt:        "2026-09-15",
			RecordedAt:         t2,
		})
	}); err != nil {
		t.Fatal(err)
	}

	dumpC11 := func(t *testing.T, st household.Store) map[string][]string {
		t.Helper()
		out := map[string][]string{}
		if err := st.View(ctx, func(r household.Reader) error {
			for _, col := range []string{"v1/evidenceref", "v1/evidencerefrev", "v1/extractionintake", "v1/extractionintakerev"} {
				rows, err := r.Scan(col, household.ScanOptions{})
				if err != nil {
					return err
				}
				items := make([]string, 0, len(rows))
				for _, row := range rows {
					var norm any
					if err := json.Unmarshal(row.Value, &norm); err != nil {
						return err
					}
					canon, err := json.Marshal(norm)
					if err != nil {
						return err
					}
					items = append(items, strings.Join(row.Parts, "/")+"="+string(canon))
				}
				out[col] = items
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		return out
	}
	wantDump := dumpC11(t, srcMem)

	// 1. Copy and Snapshot round-trip active + tombstoned C11 envelopes across Memory and SQLite.
	var snapBuf bytes.Buffer
	expReceipt, err := ExportSnapshot(ctx, srcTarget, &snapBuf)
	if err != nil {
		t.Fatalf("ExportSnapshot: %v", err)
	}
	if expReceipt.SchemaVersion != Version || len(expReceipt.Records) != 77 ||
		expReceipt.Records["evidence_ref"] != 1 || expReceipt.Records["evidence_ref_revision"] != 4 ||
		expReceipt.Records["extraction_intake"] != 1 || expReceipt.Records["extraction_intake_revision"] != 4 {
		t.Fatalf("unexpected C11 export receipt: %+v", expReceipt)
	}

	memCopyDst, memCopyStore := registerMemoryStore(t)
	if err := Copy(ctx, srcTarget, memCopyDst); err != nil {
		t.Fatalf("Copy memory->memory: %v", err)
	}
	if ver, err := VerifyStore(ctx, memCopyDst); err != nil ||
		ver.Records["evidence_ref"] != 1 || ver.Records["evidence_ref_revision"] != 4 ||
		ver.Records["extraction_intake"] != 1 || ver.Records["extraction_intake_revision"] != 4 {
		t.Fatalf("VerifyStore(memCopyDst): err=%v records=%+v", err, ver.Records)
	}
	if !reflect.DeepEqual(dumpC11(t, memCopyStore), wantDump) {
		t.Fatalf("memory Copy mismatch:\ngot  %+v\nwant %+v", dumpC11(t, memCopyStore), wantDump)
	}

	memSnapDst, memSnapStore := registerMemoryStore(t)
	if _, err := ImportSnapshot(ctx, memSnapDst, bytes.NewReader(snapBuf.Bytes())); err != nil {
		t.Fatalf("ImportSnapshot(memory): %v", err)
	}
	if !reflect.DeepEqual(dumpC11(t, memSnapStore), wantDump) {
		t.Fatalf("memory Snapshot mismatch:\ngot  %+v\nwant %+v", dumpC11(t, memSnapStore), wantDump)
	}

	if sqliteEnabled {
		sqlCopyDst := filepath.Join(t.TempDir(), "copy-v25-c11.sqlite")
		if err := Copy(ctx, srcTarget, sqlCopyDst); err != nil {
			t.Fatalf("Copy memory->sqlite: %v", err)
		}
		if ver, err := Verify(ctx, sqlCopyDst); err != nil ||
			ver.Records["evidence_ref"] != 1 || ver.Records["evidence_ref_revision"] != 4 ||
			ver.Records["extraction_intake"] != 1 || ver.Records["extraction_intake_revision"] != 4 {
			t.Fatalf("Verify(sqlCopyDst): err=%v records=%+v", err, ver.Records)
		}
		st, err := OpenStore(ctx, sqlCopyDst)
		if err != nil {
			t.Fatal(err)
		}
		gotSQLCopy := dumpC11(t, st)
		st.Close()
		if !reflect.DeepEqual(gotSQLCopy, wantDump) {
			t.Fatalf("sqlite Copy mismatch:\ngot  %+v\nwant %+v", gotSQLCopy, wantDump)
		}

		sqlSnapDst := filepath.Join(t.TempDir(), "snap-v25-c11.sqlite")
		if _, err := ImportSnapshot(ctx, sqlSnapDst, bytes.NewReader(snapBuf.Bytes())); err != nil {
			t.Fatalf("ImportSnapshot(sqlite): %v", err)
		}
		st, err = OpenStore(ctx, sqlSnapDst)
		if err != nil {
			t.Fatal(err)
		}
		gotSQLSnap := dumpC11(t, st)
		st.Close()
		if !reflect.DeepEqual(gotSQLSnap, wantDump) {
			t.Fatalf("sqlite Snapshot mismatch:\ngot  %+v\nwant %+v", gotSQLSnap, wantDump)
		}
	}

	// 2. Pre-v25 (schemaVersion 24) snapshot omitting all 4 C11 collections imports cleanly as empty.
	var legacySnap Snapshot
	if err := json.Unmarshal(snapBuf.Bytes(), &legacySnap); err != nil {
		t.Fatal(err)
	}
	legacySnap.SchemaVersion = 24
	filtered := make([]SnapshotCollection, 0, len(legacySnap.Collections))
	for _, sc := range legacySnap.Collections {
		if sc.Name != "evidenceref" && sc.Name != "evidencerefrev" && sc.Name != "extractionintake" && sc.Name != "extractionintakerev" {
			filtered = append(filtered, sc)
		}
	}
	legacySnap.Collections = filtered
	legacyRaw := resignSnapshot(t, legacySnap)

	legacyMemDst, _ := registerMemoryStore(t)
	if _, err := ImportSnapshot(ctx, legacyMemDst, bytes.NewReader(legacyRaw)); err != nil {
		t.Fatalf("ImportSnapshot pre-v25 into memory failed: %v", err)
	}
	if ver, err := VerifyStore(ctx, legacyMemDst); err != nil ||
		ver.Records["evidence_ref"] != 0 || ver.Records["evidence_ref_revision"] != 0 ||
		ver.Records["extraction_intake"] != 0 || ver.Records["extraction_intake_revision"] != 0 {
		t.Fatalf("VerifyStore after pre-v25 import: err=%v records=%+v", err, ver.Records)
	}
	if sqliteEnabled {
		legacySQLDst := filepath.Join(t.TempDir(), "legacy-pre-v25.sqlite")
		if _, err := ImportSnapshot(ctx, legacySQLDst, bytes.NewReader(legacyRaw)); err != nil {
			t.Fatalf("ImportSnapshot pre-v25 into sqlite failed: %v", err)
		}
		if ver, err := Verify(ctx, legacySQLDst); err != nil ||
			ver.Records["evidence_ref"] != 0 || ver.Records["evidence_ref_revision"] != 0 ||
			ver.Records["extraction_intake"] != 0 || ver.Records["extraction_intake_revision"] != 0 {
			t.Fatalf("Verify sqlite after pre-v25 import: err=%v records=%+v", err, ver.Records)
		}
	}

	// 3. Fail-closed negative controls on C11 snapshot import.
	var baseSnap Snapshot
	if err := json.Unmarshal(snapBuf.Bytes(), &baseSnap); err != nil {
		t.Fatal(err)
	}
	mutateC11Snap := func(targetCol, oldText, newText string) []byte {
		bad := baseSnap
		bad.Collections = make([]SnapshotCollection, len(baseSnap.Collections))
		for i, sc := range baseSnap.Collections {
			cp := sc
			if targetCol == "" || sc.Name == targetCol {
				cp.Records = make([]SnapshotRecord, len(sc.Records))
				for j, rec := range sc.Records {
					cp.Records[j] = SnapshotRecord{
						Parts: rec.Parts,
						Value: json.RawMessage(bytes.ReplaceAll(rec.Value, []byte(oldText), []byte(newText))),
					}
				}
			}
			bad.Collections[i] = cp
		}
		return resignSnapshot(t, bad)
	}

	for _, pair := range []struct{ cur, rev string }{
		{"evidenceref", "evidencerefrev"},
		{"extractionintake", "extractionintakerev"},
	} {
		t.Run("rejects_missing_companion_"+pair.rev, func(t *testing.T) {
			bad := baseSnap
			bad.Collections = make([]SnapshotCollection, 0, len(baseSnap.Collections))
			for _, sc := range baseSnap.Collections {
				if sc.Name == pair.rev {
					continue
				}
				bad.Collections = append(bad.Collections, sc)
			}
			dst, _ := registerMemoryStore(t)
			if _, err := ImportSnapshot(ctx, dst, bytes.NewReader(resignSnapshot(t, bad))); err == nil {
				t.Fatalf("expected snapshot missing %s to be rejected", pair.rev)
			}
		})
		t.Run("rejects_empty_current_missing_companion_"+pair.rev, func(t *testing.T) {
			bad := baseSnap
			bad.Collections = make([]SnapshotCollection, 0, len(baseSnap.Collections))
			for _, sc := range baseSnap.Collections {
				if sc.Name == pair.rev {
					continue
				}
				if sc.Name == pair.cur {
					sc.Records = []SnapshotRecord{}
				}
				bad.Collections = append(bad.Collections, sc)
			}
			dst, _ := registerMemoryStore(t)
			if _, err := ImportSnapshot(ctx, dst, bytes.NewReader(resignSnapshot(t, bad))); err == nil {
				t.Fatalf("expected snapshot with empty %s missing %s to be rejected", pair.cur, pair.rev)
			}
		})
	}

	for _, col := range []string{"evidenceref", "evidencerefrev", "extractionintake", "extractionintakerev"} {
		t.Run("rejects_future_schemaVersion_"+col, func(t *testing.T) {
			dst, _ := registerMemoryStore(t)
			if _, err := ImportSnapshot(ctx, dst, bytes.NewReader(mutateC11Snap(col, `\"schemaVersion\":1`, `\"schemaVersion\":2`))); !errors.Is(err, ErrUnsupportedSchemaVersion) {
				t.Fatalf("%s future schemaVersion err = %v, want ErrUnsupportedSchemaVersion", col, err)
			}
		})
	}

	t.Run("rejects_1cent_canonicalValue_tamper", func(t *testing.T) {
		dst, _ := registerMemoryStore(t)
		if _, err := ImportSnapshot(ctx, dst, bytes.NewReader(mutateC11Snap("evidenceref", `\"usd:150000000\"`, `\"usd:150000001\"`))); err == nil {
			t.Fatal("expected snapshot with 1-cent canonicalValue tamper to be rejected")
		}
	})
	t.Run("rejects_unverified_extraction_marked_verified", func(t *testing.T) {
		dst, _ := registerMemoryStore(t)
		bad := mutateC11Snap("evidencerefrev", `\"qualityState\":\"unverified_extraction\",\"verificationStatus\":\"unverified\"`, `\"qualityState\":\"unverified_extraction\",\"verificationStatus\":\"verified\"`)
		if _, err := ImportSnapshot(ctx, dst, bytes.NewReader(bad)); err == nil {
			t.Fatal("expected snapshot with unverified_extraction marked verified to be rejected")
		}
	})
	t.Run("rejects_raw_binary_unknown_field", func(t *testing.T) {
		dst, _ := registerMemoryStore(t)
		bad := mutateC11Snap("extractionintake", `\"notes\":\"Complete re-extraction.\"`, `\"notes\":\"Complete re-extraction.\",\"rawPdfBase64\":\"JVBERi0xLjQ=\"`)
		if _, err := ImportSnapshot(ctx, dst, bytes.NewReader(bad)); err == nil {
			t.Fatal("expected snapshot with rawPdfBase64 unknown field to be rejected")
		}
	})
	t.Run("rejects_credential_material_without_echo", func(t *testing.T) {
		secretTok := "sk_live_51SuperSecretStripeKey98765"
		dst, _ := registerMemoryStore(t)
		bad := mutateC11Snap("evidenceref", `Verified declarations page.`, secretTok)
		_, err := ImportSnapshot(ctx, dst, bytes.NewReader(bad))
		if err == nil {
			t.Fatal("expected snapshot with credential material in notes to be rejected")
		}
		if strings.Contains(err.Error(), secretTok) {
			t.Fatalf("error echoed secret token: %v", err)
		}
	})
}

func TestExportSnapshotFromReader(t *testing.T) {
	ctx := t.Context()
	fixedNow := time.Date(2026, 6, 15, 12, 34, 56, 0, time.UTC)
	prevNow := snapshotNow
	snapshotNow = func() time.Time { return fixedNow }
	t.Cleanup(func() { snapshotNow = prevNow })

	t.Run("byte_identical_memory_single_reader_tx", func(t *testing.T) {
		src, store := registerMemoryStore(t)
		seedMinimalSnapshotSource(t, src)

		var wantBuf bytes.Buffer
		wantReceipt, err := ExportSnapshot(ctx, src, &wantBuf)
		if err != nil {
			t.Fatalf("ExportSnapshot: %v", err)
		}

		var gotBuf bytes.Buffer
		var gotReceipt SnapshotReceipt
		viewCalls := 0
		err = store.View(ctx, func(r household.Reader) error {
			viewCalls++
			var err error
			gotReceipt, err = ExportSnapshotFromReader(ctx, r, CurrentModel, &gotBuf)
			return err
		})
		if err != nil {
			t.Fatalf("ExportSnapshotFromReader: %v", err)
		}
		if viewCalls != 1 {
			t.Fatalf("viewCalls = %d, want 1", viewCalls)
		}
		if !bytes.Equal(gotBuf.Bytes(), wantBuf.Bytes()) {
			t.Fatalf("ExportSnapshotFromReader output differs from ExportSnapshot\ngot:  %s\nwant: %s", gotBuf.String(), wantBuf.String())
		}
		if !reflect.DeepEqual(gotReceipt, wantReceipt) {
			t.Fatalf("receipt mismatch:\ngot:  %+v\nwant: %+v", gotReceipt, wantReceipt)
		}

		dst, _ := registerMemoryStore(t)
		impReceipt, err := ImportSnapshot(ctx, dst, bytes.NewReader(gotBuf.Bytes()))
		if err != nil {
			t.Fatalf("ImportSnapshot(from reader): %v", err)
		}
		if impReceipt.SHA256 != wantReceipt.SHA256 {
			t.Fatalf("imported SHA256 = %q, want %q", impReceipt.SHA256, wantReceipt.SHA256)
		}
	})

	t.Run("byte_identical_sqlite_inspect_records", func(t *testing.T) {
		if !sqliteEnabled {
			t.Skip("sqlite disabled under planfi_nosqlite")
		}
		dbPath := filepath.Join(t.TempDir(), "household.sqlite")
		seedMinimalSnapshotSource(t, dbPath)

		var wantBuf bytes.Buffer
		wantReceipt, err := ExportSnapshot(ctx, dbPath, &wantBuf)
		if err != nil {
			t.Fatalf("ExportSnapshot(sqlite): %v", err)
		}

		var gotBuf bytes.Buffer
		var gotReceipt SnapshotReceipt
		err = InspectRecords(ctx, dbPath, func(r Reader, version int) error {
			var err error
			gotReceipt, err = ExportSnapshotFromReader(ctx, r, version, &gotBuf)
			return err
		})
		if err != nil {
			t.Fatalf("InspectRecords+ExportSnapshotFromReader(sqlite): %v", err)
		}
		if !bytes.Equal(gotBuf.Bytes(), wantBuf.Bytes()) {
			t.Fatalf("sqlite ExportSnapshotFromReader bytes differ from ExportSnapshot")
		}
		if !reflect.DeepEqual(gotReceipt, wantReceipt) {
			t.Fatalf("sqlite receipt mismatch:\ngot:  %+v\nwant: %+v", gotReceipt, wantReceipt)
		}
	})

	t.Run("validation_and_older_schema_version", func(t *testing.T) {
		src, store := registerMemoryStore(t)
		seedMinimalSnapshotSource(t, src)

		var buf bytes.Buffer
		if _, err := ExportSnapshotFromReader(ctx, nil, CurrentModel, &buf); err == nil {
			t.Fatal("expected error for nil reader")
		}
		err := store.View(ctx, func(r household.Reader) error {
			if _, err := ExportSnapshotFromReader(ctx, r, CurrentModel, nil); err == nil {
				t.Fatal("expected error for nil writer")
			}
			if _, err := ExportSnapshotFromReader(ctx, r, -1, &buf); err == nil {
				t.Fatal("expected error for negative schemaVersion")
			}
			if _, err := ExportSnapshotFromReader(ctx, r, Version+1, &buf); err == nil {
				t.Fatal("expected error for schemaVersion > Version")
			}
			canceledCtx, cancel := context.WithCancel(ctx)
			cancel()
			if _, err := ExportSnapshotFromReader(canceledCtx, r, CurrentModel, &buf); !errors.Is(err, context.Canceled) {
				t.Fatalf("canceled ctx err = %v, want context.Canceled", err)
			}
			var v1Buf bytes.Buffer
			v1Receipt, err := ExportSnapshotFromReader(ctx, r, 1, &v1Buf)
			if err != nil {
				t.Fatalf("ExportSnapshotFromReader(v1): %v", err)
			}
			if v1Receipt.SchemaVersion != 1 {
				t.Fatalf("v1 receipt SchemaVersion = %d, want 1", v1Receipt.SchemaVersion)
			}
			if _, hasDocRef := v1Receipt.Records["document_ref"]; hasDocRef {
				t.Fatalf("v1 snapshot unexpectedly included v15 document_ref collection")
			}
			return nil
		})
		if err != nil {
			t.Fatalf("store.View: %v", err)
		}
	})
}

func TestImportSnapshotLegacyBackfillsAndMissingStartParity(t *testing.T) {
	ctx := t.Context()

	t.Run("missing_start_remains_absent_on_sqlite", func(t *testing.T) {
		src, _ := registerMemoryStore(t)
		var buf bytes.Buffer
		if _, err := ExportSnapshot(ctx, src, &buf); err != nil {
			t.Fatalf("ExportSnapshot(empty memory): %v", err)
		}
		if sqliteEnabled {
			sqlPath := filepath.Join(t.TempDir(), "empty-from-mem.sqlite")
			if _, err := ImportSnapshot(ctx, sqlPath, bytes.NewReader(buf.Bytes())); err != nil {
				t.Fatalf("ImportSnapshot(sqlite): %v", err)
			}
			ver, err := Verify(ctx, sqlPath)
			if err != nil {
				t.Fatalf("Verify(sqlite): %v", err)
			}
			if ver.Records["history_start"] != 0 {
				t.Fatalf("history_start count = %d, want 0 for empty-start snapshot", ver.Records["history_start"])
			}
		}
	})

	t.Run("legacy_v7_snapshot_backfills_valuations_and_revisions", func(t *testing.T) {
		v7Snap := Snapshot{
			Format:        SnapshotFormat,
			SchemaVersion: 7,
			ExportedAt:    "2026-06-15T00:00:00Z",
			Collections: []SnapshotCollection{
				{
					Name: "start",
					Records: []SnapshotRecord{
						{Parts: []string{"1"}, Value: json.RawMessage(`{"since_ms":1700000000000}`)},
					},
				},
				{
					Name: "quote",
					Records: []SnapshotRecord{
						{Parts: []string{"VTI"}, Value: json.RawMessage(`{"as_of":"2026-06-15T16:00:00Z","price_usd":285.5,"source":"test"}`)},
					},
				},
				{
					Name: "inventory",
					Records: []SnapshotRecord{
						{
							Parts: []string{"acct-v7"},
							Value: json.RawMessage(`{"account_json":"{\"id\":\"acct-v7\",\"name\":\"Brokerage\",\"kind\":\"brokerage\",\"asOf\":\"2026-06-15\",\"balance\":{\"known\":true,\"amount\":{\"currency\":\"USD\",\"amount\":\"100000.00\"}}}","revision":2}`),
						},
					},
				},
			},
		}
		raw := resignSnapshot(t, v7Snap)

		memDst, _ := registerMemoryStore(t)
		if _, err := ImportSnapshot(ctx, memDst, bytes.NewReader(raw)); err != nil {
			t.Fatalf("ImportSnapshot(v7->memory): %v", err)
		}
		memVer, err := VerifyStore(ctx, memDst)
		if err != nil {
			t.Fatalf("VerifyStore(v7->memory): %v", err)
		}
		if memVer.Records["investment_valuation"] != 1 {
			t.Fatalf("memory investment_valuation = %d, want 1", memVer.Records["investment_valuation"])
		}
		if memVer.Records["quote_observation"] != 1 {
			t.Fatalf("memory quote_observation = %d, want 1", memVer.Records["quote_observation"])
		}

		if sqliteEnabled {
			sqlDst := filepath.Join(t.TempDir(), "v7-import.sqlite")
			if _, err := ImportSnapshot(ctx, sqlDst, bytes.NewReader(raw)); err != nil {
				t.Fatalf("ImportSnapshot(v7->sqlite): %v", err)
			}
			sqlVer, err := Verify(ctx, sqlDst)
			if err != nil {
				t.Fatalf("Verify(v7->sqlite): %v", err)
			}
			if sqlVer.Records["investment_valuation"] != 1 {
				t.Fatalf("sqlite investment_valuation = %d, want 1", sqlVer.Records["investment_valuation"])
			}
			if sqlVer.Records["quote_observation"] != 1 {
				t.Fatalf("sqlite quote_observation = %d, want 1", sqlVer.Records["quote_observation"])
			}

			var memOut, sqlOut bytes.Buffer
			if _, err := ExportSnapshot(ctx, memDst, &memOut); err != nil {
				t.Fatalf("ExportSnapshot(mem): %v", err)
			}
			// Round-tripping the memory-backfilled snapshot through SQLite must match
			// direct v7 SQLite import byte-for-byte.
			sqlFromMem := filepath.Join(t.TempDir(), "v7-from-mem.sqlite")
			if _, err := ImportSnapshot(ctx, sqlFromMem, bytes.NewReader(memOut.Bytes())); err != nil {
				t.Fatalf("ImportSnapshot(memOut->sqlite): %v", err)
			}
			var fromMemSQLOut bytes.Buffer
			if _, err := ExportSnapshot(ctx, sqlFromMem, &fromMemSQLOut); err != nil {
				t.Fatalf("ExportSnapshot(sqlFromMem): %v", err)
			}
			if _, err := ExportSnapshot(ctx, sqlDst, &sqlOut); err != nil {
				t.Fatalf("ExportSnapshot(sql): %v", err)
			}
			var fromMemSnap, sqlSnap Snapshot
			if err := json.Unmarshal(fromMemSQLOut.Bytes(), &fromMemSnap); err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(sqlOut.Bytes(), &sqlSnap); err != nil {
				t.Fatal(err)
			}
			if fromMemSnap.SHA256 != sqlSnap.SHA256 {
				t.Fatalf("v7 backfill snapshot SHA256 mismatch: fromMem=%s sql=%s", fromMemSnap.SHA256, sqlSnap.SHA256)
			}
		}
	})

	t.Run("non-canonical history and start keys rejected before import and verify", func(t *testing.T) {
		collidingHistorySnap := Snapshot{
			Format:        SnapshotFormat,
			SchemaVersion: Version,
			ExportedAt:    "2026-06-15T00:00:00Z",
			Collections: []SnapshotCollection{
				{
					Name: "history",
					Records: []SnapshotRecord{
						{
							Parts: []string{"1"},
							Value: json.RawMessage(`{"actor":"local","at_ms":1000,"id":"@cash","new_payload":"{\"cash_cents\":100,\"as_of\":\"2026-05-01\"}","old_payload":null}`),
						},
						{
							Parts: []string{"00000000000000000001"},
							Value: json.RawMessage(`{"actor":"local","at_ms":2000,"id":"@cash","new_payload":"{\"cash_cents\":200,\"as_of\":\"2026-05-01\"}","old_payload":null}`),
						},
					},
				},
			},
		}
		rawHist := resignSnapshot(t, collidingHistorySnap)

		memDst, _ := registerMemoryStore(t)
		if _, err := ImportSnapshot(ctx, memDst, bytes.NewReader(rawHist)); err == nil {
			t.Fatal("ImportSnapshot(memory) accepted non-canonical colliding history keys, want error")
		}
		if sqliteEnabled {
			sqlDst := filepath.Join(t.TempDir(), "colliding-history.sqlite")
			if _, err := ImportSnapshot(ctx, sqlDst, bytes.NewReader(rawHist)); err == nil {
				t.Fatal("ImportSnapshot(sqlite) accepted non-canonical colliding history keys, want error")
			}
		}

		// VerifyStore must also flag non-canonical history and start keys directly in a store.
		badMemTarget, badMem := registerMemoryStore(t)
		if err := badMem.Update(ctx, func(w household.Writer) error {
			if err := w.Put(K("history", "1"), []byte(`{"actor":"local","at_ms":1000,"id":"@cash","new_payload":"{\"cash_cents\":100}","old_payload":null}`)); err != nil {
				return err
			}
			return w.Put(K("history", "00000000000000000001"), []byte(`{"actor":"local","at_ms":2000,"id":"@cash","new_payload":"{\"cash_cents\":200}","old_payload":null}`))
		}); err != nil {
			t.Fatalf("seed bad memory history: %v", err)
		}
		if _, err := VerifyStore(ctx, badMemTarget); err == nil {
			t.Fatal("VerifyStore accepted non-canonical history key \"1\", want error")
		}

		badStartSnap := Snapshot{
			Format:        SnapshotFormat,
			SchemaVersion: Version,
			ExportedAt:    "2026-06-15T00:00:00Z",
			Collections: []SnapshotCollection{
				{
					Name: "start",
					Records: []SnapshotRecord{
						{
							Parts: []string{"01"},
							Value: json.RawMessage(`{"since_ms":1700000000000}`),
						},
					},
				},
			},
		}
		rawStart := resignSnapshot(t, badStartSnap)
		memStartDst, _ := registerMemoryStore(t)
		if _, err := ImportSnapshot(ctx, memStartDst, bytes.NewReader(rawStart)); err == nil {
			t.Fatal("ImportSnapshot accepted non-canonical start key \"01\", want error")
		}
	})
}

func TestSnapshotStandingAuthorizationRoundTripAndLegacyCompatibility(t *testing.T) {
	ctx := t.Context()
	t1 := time.Date(2026, 3, 15, 12, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 9, 15, 12, 0, 0, 0, time.UTC)
	shaA := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	shaB := "fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210"
	prohibited := `["external_money_movement","institution_beneficiary_change","legal_arrangement_change","mutate_beneficiaries","mutate_close_policy","mutate_estate_instrument","mutate_household_entity","mutate_household_mandate","mutate_ownership_edge","mutate_standing_authorization","mutate_strategic_plan","securities_trade_execution"]`

	grantActiveV1 := `{"id":"grant-bookkeeper-2026","title":"Monthly Bookkeeping Grant","limits":{"merchant_rule_application":{},"statement_ingestion":{"single":{"currency":"USD","amount":"15000.00"},"cumulative":{"currency":"USD","amount":"50000.00"}}},"authorizedActors":["agent:bookkeeper","agent:closer"],"permittedDomains":["bank","brokerage"],"permittedAccounts":["bank:checking-main"],"requiredEvidence":{"requireCompletenessCloseReady":true,"minAuthorityRank":20,"requiredSourceDomains":["balances","transactions"]},"cumulativePeriod":"monthly","effectiveFrom":"2026-01-01","expiresAt":"2026-12-31","prohibitedActions":` + prohibited + `,"approvedBy":["entity-alex"],"snapshotDigest":"` + shaA + `"}`
	grantActiveV2 := `{"id":"grant-bookkeeper-2026","title":"Monthly Bookkeeping Grant Narrowed","limits":{"statement_ingestion":{"single":{"currency":"USD","amount":"10000.00"},"cumulative":{"currency":"USD","amount":"40000.00"}}},"authorizedActors":["agent:bookkeeper"],"permittedDomains":["bank"],"permittedAccounts":["bank:checking-main"],"requiredEvidence":{"requireCompletenessCloseReady":true,"minAuthorityRank":10,"requiredSourceDomains":["balances","transactions"]},"cumulativePeriod":"monthly","effectiveFrom":"2026-02-01","expiresAt":"2026-11-30","prohibitedActions":` + prohibited + `,"approvedBy":["entity-alex"],"snapshotDigest":"` + shaB + `"}`
	grantOld := `{"id":"grant-legacy-2025","title":"Legacy 2025 Grant","limits":{"monthly_close":{}},"authorizedActors":["agent:closer"],"requiredEvidence":{},"cumulativePeriod":"quarterly","effectiveFrom":"2025-01-01","expiresAt":"2025-12-31","revokedAt":"2025-12-15T18:00:00Z","revokedBy":"entity-alex","revocationReason":"Year-end rotation","prohibitedActions":` + prohibited + `,"approvedBy":["entity-alex"]}`

	usageActive := `{"id":"usage-grant-bookkeeper-2026-2026-03-stmt-001","grantId":"grant-bookkeeper-2026","grantRevision":"2","periodKey":"2026-03","actorId":"agent:bookkeeper","operationClass":"statement_ingestion","operationName":"import-bank-statement","idempotencyKey":"stmt-2026-03-checking-main","absImpact":{"currency":"USD","amount":"4215.67"},"evidenceDigest":"` + shaA + `","targetRefs":["bank:checking-main"],"recordedAsOf":"2026-03-15"}`
	usageOld := `{"id":"usage-grant-legacy-2025-2025-Q4-close-001","grantId":"grant-legacy-2025","grantRevision":"1","periodKey":"2025-Q4","actorId":"agent:closer","operationClass":"monthly_close","operationName":"close-month","idempotencyKey":"close-2025-11","absImpact":{"currency":"USD","amount":"0.00"},"evidenceDigest":"` + shaB + `","targetRefs":["month:2025-11"],"recordedAsOf":"2025-12-05"}`

	srcTarget, srcMem := registerMemoryStore(t)
	if err := srcMem.Update(ctx, func(w household.Writer) error {
		if err := writeC1Dual(t, w, "v1/standingauthorization", "v1/standingauthorizationrev", "grant-bookkeeper-2026", 1, "2026-01-01", t1, grantActiveV1); err != nil {
			return err
		}
		if err := writeC1Dual(t, w, "v1/standingauthorization", "v1/standingauthorizationrev", "grant-bookkeeper-2026", 2, "2026-02-01", t2, grantActiveV2); err != nil {
			return err
		}
		if err := writeC1Dual(t, w, "v1/standingauthorization", "v1/standingauthorizationrev", "grant-legacy-2025", 1, "2025-01-01", t1, grantOld); err != nil {
			return err
		}
		if err := TombstoneDual(w, DualWriteRequest{
			CurrentCollection:  "v1/standingauthorization",
			RevisionCollection: "v1/standingauthorizationrev",
			EntityParts:        []string{"grant-legacy-2025"},
			SchemaVersion:      1,
			Revision:           2,
			EffectiveAt:        "2026-09-15",
			RecordedAt:         t2,
		}); err != nil {
			return err
		}
		if err := writeC1Dual(t, w, "v1/standingauthusage", "v1/standingauthusagerev", "usage-grant-bookkeeper-2026-2026-03-stmt-001", 1, "2026-03-15", t1, usageActive); err != nil {
			return err
		}
		return writeC1Dual(t, w, "v1/standingauthusage", "v1/standingauthusagerev", "usage-grant-legacy-2025-2025-Q4-close-001", 1, "2025-12-05", t1, usageOld)
	}); err != nil {
		t.Fatal(err)
	}

	dumpA3 := func(t *testing.T, st household.Store) map[string][]string {
		t.Helper()
		out := map[string][]string{}
		if err := st.View(ctx, func(r household.Reader) error {
			for _, col := range []string{"v1/standingauthorization", "v1/standingauthorizationrev", "v1/standingauthusage", "v1/standingauthusagerev"} {
				rows, err := r.Scan(col, household.ScanOptions{})
				if err != nil {
					return err
				}
				items := make([]string, 0, len(rows))
				for _, row := range rows {
					var norm any
					if err := json.Unmarshal(row.Value, &norm); err != nil {
						return err
					}
					canon, err := json.Marshal(norm)
					if err != nil {
						return err
					}
					items = append(items, strings.Join(row.Parts, "/")+"="+string(canon))
				}
				out[col] = items
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		return out
	}
	wantDump := dumpA3(t, srcMem)

	// 1. Copy and Snapshot round-trip active + tombstoned A3 envelopes across Memory and SQLite.
	var snapBuf bytes.Buffer
	expReceipt, err := ExportSnapshot(ctx, srcTarget, &snapBuf)
	if err != nil {
		t.Fatalf("ExportSnapshot: %v", err)
	}
	if expReceipt.SchemaVersion != Version || len(expReceipt.Records) != 77 ||
		expReceipt.Records["standing_authorization"] != 1 || expReceipt.Records["standing_authorization_revision"] != 4 ||
		expReceipt.Records["standing_auth_usage"] != 2 || expReceipt.Records["standing_auth_usage_revision"] != 2 {
		t.Fatalf("unexpected A3 export receipt: %+v", expReceipt)
	}

	memCopyDst, memCopyStore := registerMemoryStore(t)
	if err := Copy(ctx, srcTarget, memCopyDst); err != nil {
		t.Fatalf("Copy memory->memory: %v", err)
	}
	if ver, err := VerifyStore(ctx, memCopyDst); err != nil ||
		ver.Records["standing_authorization"] != 1 || ver.Records["standing_authorization_revision"] != 4 ||
		ver.Records["standing_auth_usage"] != 2 || ver.Records["standing_auth_usage_revision"] != 2 {
		t.Fatalf("VerifyStore(memCopyDst): err=%v records=%+v", err, ver.Records)
	}
	if !reflect.DeepEqual(dumpA3(t, memCopyStore), wantDump) {
		t.Fatalf("memory Copy mismatch:\ngot  %+v\nwant %+v", dumpA3(t, memCopyStore), wantDump)
	}

	memSnapDst, memSnapStore := registerMemoryStore(t)
	if _, err := ImportSnapshot(ctx, memSnapDst, bytes.NewReader(snapBuf.Bytes())); err != nil {
		t.Fatalf("ImportSnapshot(memory): %v", err)
	}
	if !reflect.DeepEqual(dumpA3(t, memSnapStore), wantDump) {
		t.Fatalf("memory Snapshot mismatch:\ngot  %+v\nwant %+v", dumpA3(t, memSnapStore), wantDump)
	}

	if sqliteEnabled {
		sqlCopyDst := filepath.Join(t.TempDir(), "copy-v26-a3.sqlite")
		if err := Copy(ctx, srcTarget, sqlCopyDst); err != nil {
			t.Fatalf("Copy memory->sqlite: %v", err)
		}
		if ver, err := Verify(ctx, sqlCopyDst); err != nil ||
			ver.Records["standing_authorization"] != 1 || ver.Records["standing_authorization_revision"] != 4 ||
			ver.Records["standing_auth_usage"] != 2 || ver.Records["standing_auth_usage_revision"] != 2 {
			t.Fatalf("Verify(sqlCopyDst): err=%v records=%+v", err, ver.Records)
		}
		st, err := OpenStore(ctx, sqlCopyDst)
		if err != nil {
			t.Fatal(err)
		}
		gotSQLCopy := dumpA3(t, st)
		st.Close()
		if !reflect.DeepEqual(gotSQLCopy, wantDump) {
			t.Fatalf("sqlite Copy mismatch:\ngot  %+v\nwant %+v", gotSQLCopy, wantDump)
		}

		sqlSnapDst := filepath.Join(t.TempDir(), "snap-v26-a3.sqlite")
		if _, err := ImportSnapshot(ctx, sqlSnapDst, bytes.NewReader(snapBuf.Bytes())); err != nil {
			t.Fatalf("ImportSnapshot(sqlite): %v", err)
		}
		st, err = OpenStore(ctx, sqlSnapDst)
		if err != nil {
			t.Fatal(err)
		}
		gotSQLSnap := dumpA3(t, st)
		st.Close()
		if !reflect.DeepEqual(gotSQLSnap, wantDump) {
			t.Fatalf("sqlite Snapshot mismatch:\ngot  %+v\nwant %+v", gotSQLSnap, wantDump)
		}
	}

	// 2. Pre-v26 (schemaVersion 25) snapshot omitting all 4 A3 collections imports cleanly as empty.
	var legacySnap Snapshot
	if err := json.Unmarshal(snapBuf.Bytes(), &legacySnap); err != nil {
		t.Fatal(err)
	}
	legacySnap.SchemaVersion = 25
	filtered := make([]SnapshotCollection, 0, len(legacySnap.Collections))
	for _, sc := range legacySnap.Collections {
		if sc.Name != "standingauthorization" && sc.Name != "standingauthorizationrev" && sc.Name != "standingauthusage" && sc.Name != "standingauthusagerev" {
			filtered = append(filtered, sc)
		}
	}
	legacySnap.Collections = filtered
	legacyRaw := resignSnapshot(t, legacySnap)

	legacyMemDst, _ := registerMemoryStore(t)
	if _, err := ImportSnapshot(ctx, legacyMemDst, bytes.NewReader(legacyRaw)); err != nil {
		t.Fatalf("ImportSnapshot pre-v26 into memory failed: %v", err)
	}
	if ver, err := VerifyStore(ctx, legacyMemDst); err != nil ||
		ver.Records["standing_authorization"] != 0 || ver.Records["standing_authorization_revision"] != 0 ||
		ver.Records["standing_auth_usage"] != 0 || ver.Records["standing_auth_usage_revision"] != 0 {
		t.Fatalf("VerifyStore after pre-v26 import: err=%v records=%+v", err, ver.Records)
	}
	if sqliteEnabled {
		legacySQLDst := filepath.Join(t.TempDir(), "legacy-pre-v26.sqlite")
		if _, err := ImportSnapshot(ctx, legacySQLDst, bytes.NewReader(legacyRaw)); err != nil {
			t.Fatalf("ImportSnapshot pre-v26 into sqlite failed: %v", err)
		}
		if ver, err := Verify(ctx, legacySQLDst); err != nil ||
			ver.Records["standing_authorization"] != 0 || ver.Records["standing_authorization_revision"] != 0 ||
			ver.Records["standing_auth_usage"] != 0 || ver.Records["standing_auth_usage_revision"] != 0 {
			t.Fatalf("Verify sqlite after pre-v26 import: err=%v records=%+v", err, ver.Records)
		}
	}

	// 3. Fail-closed negative controls on A3 snapshot import.
	var baseSnap Snapshot
	if err := json.Unmarshal(snapBuf.Bytes(), &baseSnap); err != nil {
		t.Fatal(err)
	}
	mutateA3Snap := func(targetCol, oldText, newText string) []byte {
		bad := baseSnap
		bad.Collections = make([]SnapshotCollection, len(baseSnap.Collections))
		for i, sc := range baseSnap.Collections {
			cp := sc
			if targetCol == "" || sc.Name == targetCol {
				cp.Records = make([]SnapshotRecord, len(sc.Records))
				for j, rec := range sc.Records {
					cp.Records[j] = SnapshotRecord{
						Parts: rec.Parts,
						Value: json.RawMessage(bytes.ReplaceAll(rec.Value, []byte(oldText), []byte(newText))),
					}
				}
			}
			bad.Collections[i] = cp
		}
		return resignSnapshot(t, bad)
	}

	for _, pair := range []struct{ cur, rev string }{
		{"standingauthorization", "standingauthorizationrev"},
		{"standingauthusage", "standingauthusagerev"},
	} {
		t.Run("rejects_missing_companion_"+pair.rev, func(t *testing.T) {
			bad := baseSnap
			bad.Collections = make([]SnapshotCollection, 0, len(baseSnap.Collections))
			for _, sc := range baseSnap.Collections {
				if sc.Name == pair.rev {
					continue
				}
				bad.Collections = append(bad.Collections, sc)
			}
			dst, _ := registerMemoryStore(t)
			if _, err := ImportSnapshot(ctx, dst, bytes.NewReader(resignSnapshot(t, bad))); err == nil {
				t.Fatalf("expected snapshot missing %s to be rejected", pair.rev)
			}
		})
		t.Run("rejects_empty_current_missing_companion_"+pair.rev, func(t *testing.T) {
			bad := baseSnap
			bad.Collections = make([]SnapshotCollection, 0, len(baseSnap.Collections))
			for _, sc := range baseSnap.Collections {
				if sc.Name == pair.rev {
					continue
				}
				if sc.Name == pair.cur {
					sc.Records = []SnapshotRecord{}
				}
				bad.Collections = append(bad.Collections, sc)
			}
			dst, _ := registerMemoryStore(t)
			if _, err := ImportSnapshot(ctx, dst, bytes.NewReader(resignSnapshot(t, bad))); err == nil {
				t.Fatalf("expected snapshot with empty %s missing %s to be rejected", pair.cur, pair.rev)
			}
		})
	}

	for _, col := range []string{"standingauthorization", "standingauthorizationrev", "standingauthusage", "standingauthusagerev"} {
		t.Run("rejects_future_schemaVersion_"+col, func(t *testing.T) {
			dst, _ := registerMemoryStore(t)
			if _, err := ImportSnapshot(ctx, dst, bytes.NewReader(mutateA3Snap(col, `\"schemaVersion\":1`, `\"schemaVersion\":2`))); !errors.Is(err, ErrUnsupportedSchemaVersion) {
				t.Fatalf("%s future schemaVersion err = %v, want ErrUnsupportedSchemaVersion", col, err)
			}
		})
	}

	t.Run("rejects_cumulative_lt_single", func(t *testing.T) {
		dst, _ := registerMemoryStore(t)
		bad := mutateA3Snap("standingauthorization", `\"40000.00\"`, `\"9999.99\"`)
		if _, err := ImportSnapshot(ctx, dst, bytes.NewReader(bad)); err == nil {
			t.Fatal("expected snapshot with cumulative < single to be rejected")
		}
	})
	t.Run("rejects_missing_permanent_probe", func(t *testing.T) {
		dst, _ := registerMemoryStore(t)
		bad := mutateA3Snap("standingauthorization", `\"external_money_movement\",`, ``)
		if _, err := ImportSnapshot(ctx, dst, bytes.NewReader(bad)); err == nil {
			t.Fatal("expected snapshot missing permanent prohibited probe to be rejected")
		}
	})
	t.Run("rejects_unknown_field_in_usage", func(t *testing.T) {
		dst, _ := registerMemoryStore(t)
		bad := mutateA3Snap("standingauthusage", `\"recordedAsOf\":\"2026-03-15\"`, `\"recordedAsOf\":\"2026-03-15\",\"extra\":1`)
		if _, err := ImportSnapshot(ctx, dst, bytes.NewReader(bad)); err == nil {
			t.Fatal("expected snapshot with unknown field in StandingAuthorizationUsage to be rejected")
		}
	})
	t.Run("rejects_secret_in_title", func(t *testing.T) {
		dst, _ := registerMemoryStore(t)
		bad := mutateA3Snap("standingauthorization", `Monthly Bookkeeping Grant Narrowed`, `Grant sk_live_TopSecret123456`)
		if _, err := ImportSnapshot(ctx, dst, bytes.NewReader(bad)); err == nil {
			t.Fatal("expected snapshot with secret material in StandingAuthorization title to be rejected")
		}
	})
}
