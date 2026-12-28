package continuity

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	_ "github.com/lib/pq"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/internal/packethtml"
	"github.com/KameronKales/planfi-cli/internal/storage"
	"github.com/KameronKales/planfi-cli/planning"
)

type borrowedMemoryStore struct{ household.Store }

func (b borrowedMemoryStore) Close() error { return nil }

func registerTestMemoryStore(t *testing.T) (string, household.Store) {
	t.Helper()
	store := memory.New()
	t.Cleanup(func() { _ = store.Close() })
	var suffix [8]byte
	if _, err := rand.Read(suffix[:]); err != nil {
		t.Fatalf("rand.Read: %v", err)
	}
	scheme := "contmem" + hex.EncodeToString(suffix[:])
	if err := storage.Register(scheme, func(context.Context, string) (household.Store, error) {
		return borrowedMemoryStore{store}, nil
	}); err != nil {
		t.Fatalf("storage.Register(%s): %v", scheme, err)
	}
	return scheme + "://household", store
}

func disposableContinuityPostgres(t *testing.T) string {
	t.Helper()
	target := os.Getenv("PLANFI_TEST_POSTGRES")
	if target == "" {
		t.Skip("set PLANFI_TEST_POSTGRES to run against a disposable PostgreSQL server")
	}
	u, err := url.Parse(target)
	if err != nil {
		t.Fatalf("invalid PLANFI_TEST_POSTGRES URL: %v", err)
	}
	admin, err := sql.Open("postgres", target)
	if err != nil {
		t.Fatalf("sql.Open(postgres): %v", err)
	}
	t.Cleanup(func() { _ = admin.Close() })
	var suffix [10]byte
	if _, err := rand.Read(suffix[:]); err != nil {
		t.Fatalf("rand.Read: %v", err)
	}
	name := "planfi_cont_" + hex.EncodeToString(suffix[:])
	if _, err := admin.ExecContext(t.Context(), "CREATE DATABASE "+name); err != nil {
		t.Fatalf("CREATE DATABASE %s: %v", name, err)
	}
	t.Cleanup(func() {
		if _, err := admin.Exec("DROP DATABASE " + name); err != nil {
			t.Errorf("DROP DATABASE %s: %v", name, err)
		}
	})
	u.Path = "/" + name
	return u.String()
}

type unpackedBundle struct {
	manifest    storage.BundleManifest
	manifestRaw []byte
	members     map[string][]byte
}

func unpackBundleForTest(t *testing.T, bundlePath string, passphrase []byte) unpackedBundle {
	t.Helper()
	f, err := os.Open(bundlePath)
	if err != nil {
		t.Fatalf("open bundle %s: %v", bundlePath, err)
	}
	defer f.Close()

	members := make(map[string][]byte)
	manifest, manifestRaw, err := storage.DecryptAndReadBundle(
		t.Context(),
		f,
		passphrase,
		bundleManifestOpts(),
		func(art storage.BundleArtifact, body io.Reader) error {
			data, rerr := io.ReadAll(body)
			if rerr != nil {
				return rerr
			}
			members[art.Path] = data
			return nil
		},
	)
	if err != nil {
		t.Fatalf("DecryptAndReadBundle: %v", err)
	}
	return unpackedBundle{
		manifest:    manifest,
		manifestRaw: manifestRaw,
		members:     members,
	}
}

func extractCashCentsFromSnapshot(t *testing.T, snapBytes []byte) int64 {
	t.Helper()
	var snap storage.Snapshot
	if err := json.Unmarshal(snapBytes, &snap); err != nil {
		t.Fatalf("unmarshal snapshot: %v", err)
	}
	for _, col := range snap.Collections {
		if col.Name != "budget" {
			continue
		}
		for _, rec := range col.Records {
			if len(rec.Parts) == 1 && rec.Parts[0] == "@cash" {
				var row struct {
					Payload string `json:"payload"`
				}
				if err := json.Unmarshal(rec.Value, &row); err != nil {
					t.Fatalf("unmarshal @cash row: %v", err)
				}
				var cash struct {
					CashCents int64 `json:"cash_cents"`
				}
				if err := json.Unmarshal([]byte(row.Payload), &cash); err != nil {
					t.Fatalf("unmarshal @cash payload: %v", err)
				}
				return cash.CashCents
			}
		}
	}
	t.Fatal("snapshot missing budget @cash record")
	return 0
}

func extractCashCentsFromSQLiteBytes(t *testing.T, sqliteBytes []byte) int64 {
	t.Helper()
	p := filepath.Join(t.TempDir(), "extracted.sqlite")
	if err := os.WriteFile(p, sqliteBytes, 0o600); err != nil {
		t.Fatalf("write extracted sqlite: %v", err)
	}
	if _, err := storage.Verify(t.Context(), p); err != nil {
		t.Fatalf("storage.Verify(extracted sqlite): %v", err)
	}
	var buf bytes.Buffer
	if _, err := storage.ExportSnapshot(t.Context(), p, &buf); err != nil {
		t.Fatalf("ExportSnapshot(extracted sqlite): %v", err)
	}
	return extractCashCentsFromSnapshot(t, buf.Bytes())
}

func fileURIForLocalPath(p string) string {
	slashed := filepath.ToSlash(p)
	if !strings.HasPrefix(slashed, "/") {
		slashed = "/" + slashed
	}
	segs := strings.Split(slashed[1:], "/")
	for i, s := range segs {
		segs[i] = url.PathEscape(s)
		// Restore Windows drive colon (e.g. "C%3A" -> "C:").
		if i == 0 && len(s) == 2 && s[1] == ':' {
			segs[i] = s
		}
	}
	return "file:///" + strings.Join(segs, "/")
}

func assertNoStageDirsLeft(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir(%s): %v", dir, err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".planfi-bundle-") {
			t.Fatalf("leftover staging directory found: %s", e.Name())
		}
	}
}

func assertNoSentinelsInError(t *testing.T, err error, sentinels ...string) {
	t.Helper()
	if err == nil {
		t.Fatal("expected non-nil error")
	}
	var ce *Error
	if !errors.As(err, &ce) {
		t.Fatalf("error %T (%v) is not typed *continuity.Error", err, err)
	}
	if !ce.Code.IsValid() {
		t.Fatalf("invalid error code %q", ce.Code)
	}
	rawJSON, merr := json.Marshal(ce)
	if merr != nil {
		t.Fatalf("marshal error: %v", merr)
	}
	text := err.Error() + " " + string(rawJSON)
	for _, s := range sentinels {
		if s != "" && strings.Contains(text, s) {
			t.Fatalf("error leaked sentinel %q in %q", s, text)
		}
	}
}

func TestContinuityBundleCapture(t *testing.T) {
	const asOf = "2026-06-15"
	const preCashCents int64 = 1_250_000  // $12,500.00
	const postCashCents int64 = 1_250_001 // $12,500.01
	preDocSHA := strings.Repeat("1", 64)
	postDocSHA := strings.Repeat("2", 64)

	seedHousehold := func(t *testing.T, target string) (planning.Revision, planning.Revision) {
		t.Helper()
		ctx := t.Context()
		h, err := planning.Open(ctx, target)
		if err != nil {
			t.Fatalf("planning.Open(%s): %v", target, err)
		}
		defer h.Close()

		cashRev, err := h.SetOpeningCash(ctx, "2026-05-01", planning.USDFromCents(preCashCents), "")
		if err != nil {
			t.Fatalf("SetOpeningCash: %v", err)
		}
		docEnv, err := h.SaveDocumentRef(ctx, planning.SaveDocumentRefRequest{
			EffectiveAt: "2026-05-01",
			Payload: planning.DocumentRef{
				ID:            "doc-will",
				Kind:          planning.DocumentKindWill,
				Title:         "Synthetic Household Will",
				URI:           "file:///synthetic-vault/will-v1.pdf",
				SHA256:        preDocSHA,
				EffectiveDate: "2026-05-01",
			},
		})
		if err != nil {
			t.Fatalf("SaveDocumentRef: %v", err)
		}
		return cashRev, docEnv.Revision
	}

	commitOneCentAndDoc := func(ctx context.Context, target string, cashRev, docRev planning.Revision) error {
		h, err := planning.Open(ctx, target)
		if err != nil {
			return err
		}
		defer h.Close()
		if _, err := h.SetOpeningCash(ctx, "2026-05-01", planning.USDFromCents(postCashCents), cashRev); err != nil {
			return err
		}
		_, err = h.SaveDocumentRef(ctx, planning.SaveDocumentRefRequest{
			ExpectedRevision: docRev,
			EffectiveAt:      "2026-06-01",
			Payload: planning.DocumentRef{
				ID:            "doc-will",
				Kind:          planning.DocumentKindWill,
				Title:         "Synthetic Household Will v2",
				URI:           "file:///synthetic-vault/will-v2.pdf",
				SHA256:        postDocSHA,
				EffectiveDate: "2026-06-01",
			},
		})
		return err
	}

	verifyConsistentSide := func(t *testing.T, unpacked unpackedBundle, wantCashCents int64, wantCashDisplay, wantDocSHA string) {
		t.Helper()
		snapCash := extractCashCentsFromSnapshot(t, unpacked.members[storage.BundleSnapshotPath])
		if snapCash != wantCashCents {
			t.Fatalf("snapshot cash = %d, want %d", snapCash, wantCashCents)
		}
		if unpacked.manifest.SQLiteIncluded {
			sqlCash := extractCashCentsFromSQLiteBytes(t, unpacked.members[storage.BundleSQLitePath])
			if sqlCash != wantCashCents {
				t.Fatalf("sqlite cash = %d, want %d", sqlCash, wantCashCents)
			}
		}
		spouseHTML := string(unpacked.members[storage.BundleSpousePacketPath])
		if !strings.Contains(spouseHTML, wantCashDisplay) {
			t.Fatalf("spouse.html missing expected cash %s", wantCashDisplay)
		}
		if len(unpacked.manifest.Documents) != 1 || unpacked.manifest.Documents[0].SHA256 != wantDocSHA {
			t.Fatalf("manifest documents = %+v, want single doc with sha %s", unpacked.manifest.Documents, wantDocSHA)
		}
		// Re-rendering both packets from the captured snapshot with recorded asOf + engineVersion must be byte-identical.
		verifyMemTarget, _ := registerTestMemoryStore(t)
		if _, err := storage.ImportSnapshot(t.Context(), verifyMemTarget, bytes.NewReader(unpacked.members[storage.BundleSnapshotPath])); err != nil {
			t.Fatalf("ImportSnapshot(re-render): %v", err)
		}
		var reCont, reSpouse bytes.Buffer
		err := storage.InspectRecords(t.Context(), verifyMemTarget, func(r storage.Reader, _ int) error {
			cRes, err := planning.ExportPacketFromReader(t.Context(), r, planning.ExportPacketRequest{
				Kind:   planning.PacketKindContinuity,
				AsOf:   unpacked.manifest.AsOf,
				Format: planning.PacketFormatHTML,
			})
			if err != nil {
				return err
			}
			if err := packethtml.RenderContinuity(&reCont, *cRes.Continuity, unpacked.manifest.EngineVersion); err != nil {
				return err
			}
			sRes, err := planning.ExportPacketFromReader(t.Context(), r, planning.ExportPacketRequest{
				Kind:   planning.PacketKindSpouse,
				AsOf:   unpacked.manifest.AsOf,
				Format: planning.PacketFormatHTML,
			})
			if err != nil {
				return err
			}
			return packethtml.RenderSpouse(&reSpouse, *sRes.Spouse, unpacked.manifest.EngineVersion)
		})
		if err != nil {
			t.Fatalf("re-render from snapshot: %v", err)
		}
		if !bytes.Equal(reCont.Bytes(), unpacked.members[storage.BundleContinuityPacketPath]) {
			t.Fatal("archived continuity.html does not match byte-identical re-render")
		}
		if !bytes.Equal(reSpouse.Bytes(), unpacked.members[storage.BundleSpousePacketPath]) {
			t.Fatal("archived spouse.html does not match byte-identical re-render")
		}
	}

	t.Run("memory store concurrent $0.01 commit barrier", func(t *testing.T) {
		src, _ := registerTestMemoryStore(t)
		cashRev, docRev := seedHousehold(t, src)

		outDir := t.TempDir()
		dest := filepath.Join(outDir, "memory.bundle")
		pass := []byte("synthetic-memory-passphrase-1")
		origPass := append([]byte(nil), pass...)

		writerDone := make(chan error, 1)
		testHookAfterSnapshotInRead = func() {
			// Start concurrent writer while the single InspectRecords View transaction is open.
			go func() {
				writerDone <- commitOneCentAndDoc(t.Context(), src, cashRev, docRev)
			}()
		}
		testHookAfterSingleReadExit = func() {
			// Ensure the $0.01 commit finishes BEFORE buildSQLiteFromSnapshot and HTML rendering,
			// proving Export never reopens the live store after its single InspectRecords callback.
			if err := <-writerDone; err != nil {
				t.Errorf("concurrent memory writer failed: %v", err)
			}
		}
		t.Cleanup(func() {
			testHookAfterSnapshotInRead = nil
			testHookAfterSingleReadExit = nil
		})

		receipt, err := Export(t.Context(), ExportRequest{
			Source:      src,
			Destination: dest,
			AsOf:        asOf,
		}, pass)
		if err != nil {
			t.Fatalf("Export(memory): %v", err)
		}
		if !bytes.Equal(pass, origPass) {
			t.Fatal("Export mutated caller passphrase slice")
		}
		assertNoStageDirsLeft(t, outDir)

		wantSQLiteCheck := SQLiteCheckVerified
		if !sqliteEnabled {
			wantSQLiteCheck = SQLiteCheckOmitted
		}
		if receipt.Format != FormatV1 || receipt.AsOf != asOf || !receipt.Encrypted ||
			receipt.PortableRestore != PortableRestoreVerified || receipt.SQLiteCheck != wantSQLiteCheck {
			t.Fatalf("unexpected receipt: %+v", receipt)
		}

		unpacked := unpackBundleForTest(t, dest, pass)
		if unpacked.manifest.SQLiteIncluded != sqliteEnabled {
			t.Fatalf("manifest.SQLiteIncluded = %v, want %v", unpacked.manifest.SQLiteIncluded, sqliteEnabled)
		}
		verifyConsistentSide(t, unpacked, preCashCents, "$12,500.00", preDocSHA)

		// Live store must now hold the post-commit $12,500.01 balance.
		var liveSnap bytes.Buffer
		if _, err := storage.ExportSnapshot(t.Context(), src, &liveSnap); err != nil {
			t.Fatalf("ExportSnapshot(live memory): %v", err)
		}
		if got := extractCashCentsFromSnapshot(t, liveSnap.Bytes()); got != postCashCents {
			t.Fatalf("live memory cash = %d, want %d", got, postCashCents)
		}
	})

	t.Run("sqlite WAL concurrent $0.01 commit barrier", func(t *testing.T) {
		if !sqliteEnabled {
			// Verify -tags planfi_nosqlite fails closed cleanly on SQLite file sources.
			dest := filepath.Join(t.TempDir(), "nosql.bundle")
			_, err := Export(t.Context(), ExportRequest{
				Source:      filepath.Join(t.TempDir(), "SENTINEL_DB_FILE.sqlite"),
				Destination: dest,
				AsOf:        asOf,
			}, []byte("synthetic-pass"))
			assertNoSentinelsInError(t, err, "SENTINEL_DB_FILE", "synthetic-pass")
			if CodeOf(err) != ErrorCodeInvalidInput {
				t.Fatalf("CodeOf(sqlite on nosqlite) = %q, want %q", CodeOf(err), ErrorCodeInvalidInput)
			}
			return
		}

		dbDir := t.TempDir()
		dbPath := filepath.Join(dbDir, "wal-household.sqlite")
		cashRev, docRev := seedHousehold(t, dbPath)

		// Put the database into WAL mode with autocheckpoint disabled and commit an
		// additional WAL-only record so committed data resides in -wal.
		rawDB := openRawSQLiteForTest(t, dbPath)
		if _, err := rawDB.Exec("PRAGMA journal_mode=WAL; PRAGMA wal_autocheckpoint=0; INSERT INTO quote(symbol,price_usd) VALUES('WALONLY',42.50)"); err != nil {
			t.Fatalf("configure WAL mode: %v", err)
		}
		if _, err := os.Stat(dbPath + "-wal"); err != nil {
			t.Fatalf("expected -wal sidecar file to exist: %v", err)
		}

		outDir := t.TempDir()
		dest := filepath.Join(outDir, "sqlite-wal.bundle")
		pass := []byte("synthetic-sqlite-passphrase-1")

		testHookAfterSQLiteVacuum = func() {
			// Commit a +$0.01 change and DocumentRef update into the live WAL DB
			// right after VACUUM INTO and BEFORE Export reads the frozen copy.
			if err := commitOneCentAndDoc(t.Context(), dbPath, cashRev, docRev); err != nil {
				t.Errorf("concurrent WAL commit failed: %v", err)
			}
		}
		t.Cleanup(func() { testHookAfterSQLiteVacuum = nil })

		receipt, err := Export(t.Context(), ExportRequest{
			Source:      dbPath,
			Destination: dest,
			AsOf:        asOf,
		}, pass)
		if err != nil {
			t.Fatalf("Export(sqlite WAL): %v", err)
		}
		assertNoStageDirsLeft(t, outDir)
		if receipt.SQLiteCheck != SQLiteCheckVerified {
			t.Fatalf("receipt.SQLiteCheck = %q, want verified", receipt.SQLiteCheck)
		}

		unpacked := unpackBundleForTest(t, dest, pass)
		verifyConsistentSide(t, unpacked, preCashCents, "$12,500.00", preDocSHA)
		// Verify committed WAL-only quote survived into the bundle snapshot.
		if !bytes.Contains(unpacked.members[storage.BundleSnapshotPath], []byte("WALONLY")) {
			t.Fatal("bundle snapshot missed committed WAL-only data")
		}

		// Live WAL database must hold the post-commit $12,500.01 state.
		var liveSnap bytes.Buffer
		if _, err := storage.ExportSnapshot(t.Context(), dbPath, &liveSnap); err != nil {
			t.Fatalf("ExportSnapshot(live sqlite): %v", err)
		}
		if got := extractCashCentsFromSnapshot(t, liveSnap.Bytes()); got != postCashCents {
			t.Fatalf("live sqlite cash = %d, want %d", got, postCashCents)
		}
	})

	t.Run("postgres concurrent $0.01 commit barrier", func(t *testing.T) {
		pgURL := disposableContinuityPostgres(t)
		cashRev, docRev := seedHousehold(t, pgURL)

		outDir := t.TempDir()
		dest := filepath.Join(outDir, "postgres.bundle")
		pass := []byte("synthetic-pg-passphrase-1")

		testHookAfterSnapshotInRead = func() {
			// Commit $0.01 on a separate PostgreSQL connection WHILE the single
			// REPEATABLE READ InspectRecords transaction is still open.
			if err := commitOneCentAndDoc(t.Context(), pgURL, cashRev, docRev); err != nil {
				t.Errorf("concurrent postgres commit failed: %v", err)
			}
		}
		t.Cleanup(func() { testHookAfterSnapshotInRead = nil })

		receipt, err := Export(t.Context(), ExportRequest{
			Source:      pgURL,
			Destination: dest,
			AsOf:        asOf,
		}, pass)
		if err != nil {
			t.Fatalf("Export(postgres): %v", err)
		}
		assertNoStageDirsLeft(t, outDir)
		wantCheck := SQLiteCheckVerified
		if !sqliteEnabled {
			wantCheck = SQLiteCheckOmitted
		}
		if receipt.SQLiteCheck != wantCheck {
			t.Fatalf("receipt.SQLiteCheck = %q, want %q", receipt.SQLiteCheck, wantCheck)
		}

		unpacked := unpackBundleForTest(t, dest, pass)
		verifyConsistentSide(t, unpacked, preCashCents, "$12,500.00", preDocSHA)
	})

	t.Run("empty initialized household", func(t *testing.T) {
		memSrc, _ := registerTestMemoryStore(t)
		outDir := t.TempDir()
		dest := filepath.Join(outDir, "empty-mem.bundle")
		pass := []byte("synthetic-empty-pass")

		receipt, err := Export(t.Context(), ExportRequest{
			Source:      memSrc,
			Destination: dest,
			AsOf:        asOf,
		}, pass)
		if err != nil {
			t.Fatalf("Export(empty memory): %v", err)
		}
		assertNoStageDirsLeft(t, outDir)
		unpacked := unpackBundleForTest(t, dest, pass)
		if len(unpacked.manifest.Documents) != 0 {
			t.Fatalf("expected 0 documents, got %d", len(unpacked.manifest.Documents))
		}
		if !bytes.Contains(unpacked.manifestRaw, []byte(`"documents":[]`)) {
			t.Fatalf("expected empty documents array encoded as [], got %s", string(unpacked.manifestRaw))
		}
		if receipt.AsOf != asOf || !receipt.Encrypted {
			t.Fatalf("unexpected receipt: %+v", receipt)
		}

		if sqliteEnabled {
			sqlPath := filepath.Join(t.TempDir(), "empty.sqlite")
			h, err := planning.Open(t.Context(), sqlPath)
			if err != nil {
				t.Fatalf("planning.Open(empty sqlite): %v", err)
			}
			_ = h.Close()

			sqlDest := filepath.Join(outDir, "empty-sqlite.bundle")
			if _, err := Export(t.Context(), ExportRequest{
				Source:      sqlPath,
				Destination: sqlDest,
				AsOf:        asOf,
			}, pass); err != nil {
				t.Fatalf("Export(empty sqlite): %v", err)
			}
			unpackBundleForTest(t, sqlDest, pass)
		}
	})

	t.Run("legacy readable SQLite store remains completely unmodified", func(t *testing.T) {
		if !sqliteEnabled {
			t.Skip("requires SQLite build")
		}
		legacyPath := createLegacyBudgetSQLiteV0(t, preCashCents, "2024-01-01")
		beforeBytes, err := os.ReadFile(legacyPath)
		if err != nil {
			t.Fatalf("read legacy db before export: %v", err)
		}
		beforeVer := readSQLiteUserVersion(t, legacyPath)
		if beforeVer != 0 {
			t.Fatalf("expected legacy user_version=0, got %d", beforeVer)
		}

		outDir := t.TempDir()
		dest := filepath.Join(outDir, "legacy.bundle")
		pass := []byte("synthetic-legacy-pass")

		receipt, err := Export(t.Context(), ExportRequest{
			Source:      legacyPath,
			Destination: dest,
			AsOf:        asOf,
		}, pass)
		if err != nil {
			t.Fatalf("Export(legacy v0): %v", err)
		}
		if receipt.SQLiteCheck != SQLiteCheckVerified {
			t.Fatalf("receipt.SQLiteCheck = %q, want verified", receipt.SQLiteCheck)
		}

		unpacked := unpackBundleForTest(t, dest, pass)
		if got := extractCashCentsFromSnapshot(t, unpacked.members[storage.BundleSnapshotPath]); got != preCashCents {
			t.Fatalf("legacy bundle snapshot cash = %d, want %d", got, preCashCents)
		}
		if got := extractCashCentsFromSQLiteBytes(t, unpacked.members[storage.BundleSQLitePath]); got != preCashCents {
			t.Fatalf("legacy bundle sqlite cash = %d, want %d", got, preCashCents)
		}

		// Failed export (existing destination) must also leave legacy DB untouched.
		if _, err := Export(t.Context(), ExportRequest{
			Source:      legacyPath,
			Destination: dest,
			AsOf:        asOf,
		}, pass); CodeOf(err) != ErrorCodeAlreadyExists {
			t.Fatalf("expected already_exists on duplicate dest, got %v", err)
		}

		afterBytes, err := os.ReadFile(legacyPath)
		if err != nil {
			t.Fatalf("read legacy db after export: %v", err)
		}
		if !bytes.Equal(beforeBytes, afterBytes) {
			t.Fatal("legacy SQLite source file bytes were modified during export")
		}
		if afterVer := readSQLiteUserVersion(t, legacyPath); afterVer != 0 {
			t.Fatalf("legacy SQLite source user_version changed to %d", afterVer)
		}
	})

	t.Run("typed sanitized errors cover inputs, cancellation, and sentinel isolation", func(t *testing.T) {
		if len(AllErrorCodes()) != 9 {
			t.Fatalf("AllErrorCodes length = %d, want 9", len(AllErrorCodes()))
		}
		for _, code := range AllErrorCodes() {
			if !code.IsValid() {
				t.Fatalf("code %q reported invalid", code)
			}
		}

		secretSentinel := "PASSPHRASE_CANARY_999"
		dsnSentinel := "postgres://alice:SUPER_SECRET_PG_PASS@db.internal:5432/household_canary"
		pathSentinel := filepath.Join(t.TempDir(), "PRIVATE_PATH_CANARY.bundle")
		docSentinel := "DOC_ID_CANARY_42"

		// Empty source
		_, err := Export(t.Context(), ExportRequest{Destination: pathSentinel}, []byte(secretSentinel))
		assertNoSentinelsInError(t, err, secretSentinel, pathSentinel)
		if CodeOf(err) != ErrorCodeInvalidInput {
			t.Fatalf("empty source code = %q, want invalid_input", CodeOf(err))
		}

		// Oversized passphrase (4097 bytes)
		longPass := bytes.Repeat([]byte("a"), storage.MaxPassphraseBytes+1)
		_, err = Export(t.Context(), ExportRequest{Source: dsnSentinel, Destination: pathSentinel}, longPass)
		assertNoSentinelsInError(t, err, dsnSentinel, "SUPER_SECRET_PG_PASS", pathSentinel)
		if CodeOf(err) != ErrorCodeInvalidInput {
			t.Fatalf("oversized pass code = %q, want invalid_input", CodeOf(err))
		}

		// Bad asOf
		memSrc, _ := registerTestMemoryStore(t)
		_, err = Export(t.Context(), ExportRequest{
			Source:      memSrc,
			Destination: pathSentinel,
			AsOf:        "2026-02-30",
		}, []byte(secretSentinel))
		assertNoSentinelsInError(t, err, secretSentinel, pathSentinel)
		if CodeOf(err) != ErrorCodeInvalidInput {
			t.Fatalf("bad asOf code = %q, want invalid_input", CodeOf(err))
		}

		// Canceled context
		cctx, cancel := context.WithCancel(t.Context())
		cancel()
		_, err = Export(cctx, ExportRequest{
			Source:           memSrc,
			Destination:      pathSentinel,
			AsOf:             asOf,
			EmbedDocumentIDs: []string{docSentinel},
		}, []byte(secretSentinel))
		assertNoSentinelsInError(t, err, secretSentinel, pathSentinel, docSentinel)
		if CodeOf(err) != ErrorCodeCanceled || !errors.Is(err, context.Canceled) {
			t.Fatalf("canceled err = %v (code %q), want canceled", err, CodeOf(err))
		}

		// Unreachable DSN must not leak credentials
		_, err = Export(t.Context(), ExportRequest{
			Source:      "unknownscheme://user:SUPER_SECRET_PG_PASS@host/household_canary",
			Destination: pathSentinel,
			AsOf:        asOf,
		}, []byte(secretSentinel))
		assertNoSentinelsInError(t, err, "SUPER_SECRET_PG_PASS", "household_canary", pathSentinel, secretSentinel)
	})
}

func TestContinuityBundleManifest(t *testing.T) {
	const asOf = "2026-06-15"
	pass := []byte("synthetic-manifest-passphrase")

	t.Run("default reference_only performs zero opens, filters active PDFs, and preserves C8 redaction", func(t *testing.T) {
		src, _ := registerTestMemoryStore(t)
		h, err := planning.Open(t.Context(), src)
		if err != nil {
			t.Fatalf("Open: %v", err)
		}
		defer h.Close()

		privateURISentinel := "CANARY_PRIVATE_VAULT_PATH_XYZ"
		shaA := strings.Repeat("a", 64)
		shaB := strings.Repeat("b", 64)
		shaTxt := strings.Repeat("c", 64)
		shaFuture := strings.Repeat("d", 64)
		shaArchived := strings.Repeat("e", 64)

		saveDoc := func(id, uri, sha, eff string) planning.Revision {
			env, err := h.SaveDocumentRef(t.Context(), planning.SaveDocumentRefRequest{
				EffectiveAt: eff,
				Payload: planning.DocumentRef{
					ID:            id,
					Kind:          planning.DocumentKindWill,
					Title:         "Doc " + id,
					URI:           uri,
					SHA256:        sha,
					EffectiveDate: eff,
				},
			})
			if err != nil {
				t.Fatalf("SaveDocumentRef(%s): %v", id, err)
			}
			return env.Revision
		}

		// Deliberately point to nonexistent filesystem paths.
		saveDoc("doc-z", "file:///nonexistent-vault/"+privateURISentinel+"/will.pdf", shaA, "2026-01-10")
		saveDoc("doc-a", "file:///nonexistent-vault/"+privateURISentinel+"/DEED.PDF", shaB, "2026-02-10")
		saveDoc("doc-notes", "file:///nonexistent-vault/"+privateURISentinel+"/notes.txt", shaTxt, "2026-02-10")
		saveDoc("doc-future", "file:///nonexistent-vault/"+privateURISentinel+"/future.pdf", shaFuture, "2026-07-01")
		archRev := saveDoc("doc-archived", "file:///nonexistent-vault/"+privateURISentinel+"/old.pdf", shaArchived, "2026-01-01")
		if _, err := h.ArchiveDocumentRef(t.Context(), planning.ArchiveDocumentRefRequest{
			ID:               "doc-archived",
			ExpectedRevision: archRev,
			EffectiveAt:      "2026-03-01",
		}); err != nil {
			t.Fatalf("ArchiveDocumentRef: %v", err)
		}

		outDir := t.TempDir()
		dest1 := filepath.Join(outDir, "ref1.bundle")
		dest2 := filepath.Join(outDir, "ref2.bundle")

		if _, err := Export(t.Context(), ExportRequest{
			Source:      src,
			Destination: dest1,
			AsOf:        asOf,
		}, pass); err != nil {
			t.Fatalf("Export #1: %v", err)
		}
		if _, err := Export(t.Context(), ExportRequest{
			Source:      src,
			Destination: dest2,
			AsOf:        asOf,
		}, pass); err != nil {
			t.Fatalf("Export #2: %v", err)
		}

		u1 := unpackBundleForTest(t, dest1, pass)
		u2 := unpackBundleForTest(t, dest2, pass)

		// Manifest encodes deterministically for identical manifest struct inputs.
		enc1, err := storage.EncodeBundleManifest(u1.manifest, bundleManifestOpts())
		if err != nil {
			t.Fatalf("EncodeBundleManifest #1: %v", err)
		}
		enc2, err := storage.EncodeBundleManifest(u1.manifest, bundleManifestOpts())
		if err != nil {
			t.Fatalf("EncodeBundleManifest #2: %v", err)
		}
		if !bytes.Equal(enc1, enc2) || !bytes.Equal(enc1, u1.manifestRaw) {
			t.Fatal("manifest JSON encoding is not byte-identical")
		}

		// Documents must contain ONLY active local PDFs as of asOf, sorted ascending by ID.
		if len(u1.manifest.Documents) != 2 {
			t.Fatalf("manifest.Documents = %+v, want 2 active PDFs", u1.manifest.Documents)
		}
		if u1.manifest.Documents[0].ID != "doc-a" || u1.manifest.Documents[1].ID != "doc-z" {
			t.Fatalf("unexpected document order: %+v", u1.manifest.Documents)
		}
		for _, d := range u1.manifest.Documents {
			if d.Status != storage.BundleDocumentStatusReferenceOnly || d.Path != "" {
				t.Fatalf("expected reference_only without path, got %+v", d)
			}
		}
		for _, a := range u1.manifest.Artifacts {
			if a.Kind == storage.BundleArtifactKindPDF {
				t.Fatalf("unexpected embedded PDF artifact in reference_only mode: %+v", a)
			}
		}

		// Archived HTML matches repeat export AND standalone C8 renderers byte-identically,
		// and preserves executor/spouse ViewScope redaction (private URI omitted).
		if !bytes.Equal(u1.members[storage.BundleContinuityPacketPath], u2.members[storage.BundleContinuityPacketPath]) {
			t.Fatal("continuity.html differs across identical exports")
		}
		if !bytes.Equal(u1.members[storage.BundleSpousePacketPath], u2.members[storage.BundleSpousePacketPath]) {
			t.Fatal("spouse.html differs across identical exports")
		}
		if strings.Contains(string(u1.members[storage.BundleContinuityPacketPath]), privateURISentinel) {
			t.Fatal("continuity.html leaked private document URI sentinel")
		}
		if strings.Contains(string(u1.members[storage.BundleSpousePacketPath]), privateURISentinel) {
			t.Fatal("spouse.html leaked private document URI sentinel")
		}

		contStandalone, err := h.ExportPacket(t.Context(), planning.ExportPacketRequest{
			Kind:   planning.PacketKindContinuity,
			AsOf:   asOf,
			Format: planning.PacketFormatHTML,
		})
		if err != nil {
			t.Fatalf("standalone continuity packet: %v", err)
		}
		var contBuf bytes.Buffer
		if err := packethtml.RenderContinuity(&contBuf, *contStandalone.Continuity, u1.manifest.EngineVersion); err != nil {
			t.Fatalf("standalone RenderContinuity: %v", err)
		}
		if !bytes.Equal(contBuf.Bytes(), u1.members[storage.BundleContinuityPacketPath]) {
			t.Fatal("archived continuity.html does not match standalone C8 renderer")
		}

		spouseStandalone, err := h.ExportPacket(t.Context(), planning.ExportPacketRequest{
			Kind:   planning.PacketKindSpouse,
			AsOf:   asOf,
			Format: planning.PacketFormatHTML,
		})
		if err != nil {
			t.Fatalf("standalone spouse packet: %v", err)
		}
		var spouseBuf bytes.Buffer
		if err := packethtml.RenderSpouse(&spouseBuf, *spouseStandalone.Spouse, u1.manifest.EngineVersion); err != nil {
			t.Fatalf("standalone RenderSpouse: %v", err)
		}
		if !bytes.Equal(spouseBuf.Bytes(), u1.members[storage.BundleSpousePacketPath]) {
			t.Fatal("archived spouse.html does not match standalone C8 renderer")
		}
	})

	t.Run("opt-in PDF embedding deduplicates equal bytes and enforces root, symlink, digest, and size bounds", func(t *testing.T) {
		docRoot := t.TempDir()
		outsideDir := t.TempDir()

		pdfDupBytes := []byte("%PDF-1.4\n%synthetic-shared-will\n%%EOF\n")
		pdfDupSum := sha256.Sum256(pdfDupBytes)
		pdfDupHex := hex.EncodeToString(pdfDupSum[:])

		pdfUniqueBytes := []byte("%PDF-1.4\n%synthetic-trust-deed\n%%EOF\n")
		pdfUniqueSum := sha256.Sum256(pdfUniqueBytes)
		pdfUniqueHex := hex.EncodeToString(pdfUniqueSum[:])

		subDir := filepath.Join(docRoot, "nested")
		if err := os.MkdirAll(subDir, 0o700); err != nil {
			t.Fatalf("MkdirAll: %v", err)
		}

		fileDup1 := filepath.Join(docRoot, "Will Copy 1.pdf")
		fileDup2 := filepath.Join(subDir, "WILL_COPY_2.PDF")
		fileUnique := filepath.Join(subDir, "trust-deed.pdf")
		fileTampered := filepath.Join(docRoot, "tampered.pdf")
		fileEmpty := filepath.Join(docRoot, "empty.pdf")
		fileNonPDF := filepath.Join(docRoot, "notes.txt")
		fileOutside := filepath.Join(outsideDir, "outside.pdf")
		fileOversized := filepath.Join(docRoot, "oversized.pdf")

		for _, item := range []struct {
			path string
			data []byte
		}{
			{fileDup1, pdfDupBytes},
			{fileDup2, pdfDupBytes},
			{fileUnique, pdfUniqueBytes},
			{fileTampered, []byte("%PDF-1.4\n%tampered-bytes\n%%EOF\n")},
			{fileEmpty, []byte{}},
			{fileNonPDF, []byte("plain text note")},
			{fileOutside, pdfUniqueBytes},
		} {
			if err := os.WriteFile(item.path, item.data, 0o600); err != nil {
				t.Fatalf("WriteFile(%s): %v", item.path, err)
			}
		}

		// Write oversized PDF (MaxBundlePDFBytes + 1).
		oversizedData := make([]byte, storage.MaxBundlePDFBytes+1)
		copy(oversizedData, "%PDF-1.4\n")
		oversizedSum := sha256.Sum256(oversizedData)
		oversizedHex := hex.EncodeToString(oversizedSum[:])
		if err := os.WriteFile(fileOversized, oversizedData, 0o600); err != nil {
			t.Fatalf("WriteFile(oversized): %v", err)
		}
		clear(oversizedData)

		// Create file symlink and directory symlink inside docRoot (where OS allows symlinks).
		fileSymlink := filepath.Join(docRoot, "link-file.pdf")
		dirSymlink := filepath.Join(docRoot, "link-dir")
		symlinkSupported := true
		if err := os.Symlink(fileUnique, fileSymlink); err != nil {
			if runtime.GOOS == "windows" {
				symlinkSupported = false
			} else {
				t.Fatalf("os.Symlink(file): %v", err)
			}
		}
		if symlinkSupported {
			if err := os.Symlink(subDir, dirSymlink); err != nil {
				t.Fatalf("os.Symlink(dir): %v", err)
			}
		}

		src, _ := registerTestMemoryStore(t)
		h, err := planning.Open(t.Context(), src)
		if err != nil {
			t.Fatalf("Open: %v", err)
		}
		defer h.Close()

		save := func(id, uri, sha string) {
			if _, err := h.SaveDocumentRef(t.Context(), planning.SaveDocumentRefRequest{
				EffectiveAt: "2026-01-15",
				Payload: planning.DocumentRef{
					ID:            id,
					Kind:          planning.DocumentKindWill,
					Title:         "Title " + id,
					URI:           uri,
					SHA256:        sha,
					EffectiveDate: "2026-01-15",
				},
			}); err != nil {
				t.Fatalf("SaveDocumentRef(%s): %v", id, err)
			}
		}

		emptySum := sha256.Sum256(nil)
		txtSum := sha256.Sum256([]byte("plain text note"))

		save("doc-dup-1", fileURIForLocalPath(fileDup1), pdfDupHex)
		save("doc-dup-2", fileURIForLocalPath(fileDup2), pdfDupHex)
		save("doc-unique", fileURIForLocalPath(fileUnique), pdfUniqueHex)
		save("doc-unselected-missing", fileURIForLocalPath(filepath.Join(docRoot, "does-not-exist-ref-only.pdf")), pdfUniqueHex)
		save("doc-missing", fileURIForLocalPath(filepath.Join(docRoot, "missing-embed.pdf")), pdfUniqueHex)
		save("doc-tampered", fileURIForLocalPath(fileTampered), pdfUniqueHex)
		save("doc-empty", fileURIForLocalPath(fileEmpty), hex.EncodeToString(emptySum[:]))
		save("doc-non-pdf", fileURIForLocalPath(fileNonPDF), hex.EncodeToString(txtSum[:]))
		save("doc-outside", fileURIForLocalPath(fileOutside), pdfUniqueHex)
		save("doc-oversized", fileURIForLocalPath(fileOversized), oversizedHex)
		if symlinkSupported {
			save("doc-symlink-file", fileURIForLocalPath(fileSymlink), pdfUniqueHex)
			save("doc-symlink-dir", fileURIForLocalPath(filepath.Join(dirSymlink, "trust-deed.pdf")), pdfUniqueHex)
		}

		// 1. Happy path: embed doc-dup-1, doc-dup-2 (equal bytes -> 1 deduplicated member),
		// and doc-unique, while doc-unselected-missing stays reference_only with zero opens.
		outDir := t.TempDir()
		goodDest := filepath.Join(outDir, "embedded.bundle")
		if _, err := Export(t.Context(), ExportRequest{
			Source:           src,
			Destination:      goodDest,
			AsOf:             asOf,
			DocumentRoot:     docRoot,
			EmbedDocumentIDs: []string{"doc-dup-2", "doc-dup-1", "doc-unique"},
		}, pass); err != nil {
			t.Fatalf("Export(opt-in embed): %v", err)
		}
		assertNoStageDirsLeft(t, outDir)

		unpacked := unpackBundleForTest(t, goodDest, pass)
		dupArchivePath := "documents/" + pdfDupHex + ".pdf"
		uniqueArchivePath := "documents/" + pdfUniqueHex + ".pdf"

		pdfArtifacts := 0
		for _, a := range unpacked.manifest.Artifacts {
			if a.Kind == storage.BundleArtifactKindPDF {
				pdfArtifacts++
			}
		}
		if pdfArtifacts != 2 {
			t.Fatalf("expected 2 deduplicated PDF artifacts, got %d (%+v)", pdfArtifacts, unpacked.manifest.Artifacts)
		}
		if !bytes.Equal(unpacked.members[dupArchivePath], pdfDupBytes) {
			t.Fatal("deduplicated PDF bytes mismatch")
		}
		if !bytes.Equal(unpacked.members[uniqueArchivePath], pdfUniqueBytes) {
			t.Fatal("unique PDF bytes mismatch")
		}

		docByID := make(map[string]storage.BundleDocument, len(unpacked.manifest.Documents))
		for _, d := range unpacked.manifest.Documents {
			docByID[d.ID] = d
		}
		for _, id := range []string{"doc-dup-1", "doc-dup-2"} {
			d := docByID[id]
			if d.Status != storage.BundleDocumentStatusEmbedded || d.Path != dupArchivePath {
				t.Fatalf("%s = %+v, want embedded at %s", id, d, dupArchivePath)
			}
		}
		if d := docByID["doc-unique"]; d.Status != storage.BundleDocumentStatusEmbedded || d.Path != uniqueArchivePath {
			t.Fatalf("doc-unique = %+v, want embedded at %s", d, uniqueArchivePath)
		}
		if d := docByID["doc-unselected-missing"]; d.Status != storage.BundleDocumentStatusReferenceOnly || d.Path != "" {
			t.Fatalf("doc-unselected-missing = %+v, want reference_only", d)
		}

		// 2. Negative fail-closed tests.
		negCases := []struct {
			name     string
			root     string
			ids      []string
			wantCode ErrorCode
		}{
			{"missing_document_root", "", []string{"doc-unique"}, ErrorCodeInvalidInput},
			{"unknown_doc_id", docRoot, []string{"doc-nonexistent-id"}, ErrorCodeInvalidInput},
			{"non_pdf_doc", docRoot, []string{"doc-non-pdf"}, ErrorCodeInvalidInput},
			{"missing_file", docRoot, []string{"doc-missing"}, ErrorCodeInvalidInput},
			{"tampered_sha256", docRoot, []string{"doc-tampered"}, ErrorCodeInvalidInput},
			{"empty_pdf", docRoot, []string{"doc-empty"}, ErrorCodeInvalidInput},
			{"outside_root_escape", docRoot, []string{"doc-outside"}, ErrorCodeInvalidInput},
			{"oversized_pdf_limit", docRoot, []string{"doc-oversized"}, ErrorCodeLimitExceeded},
		}
		if symlinkSupported {
			symlinkRoot := filepath.Join(t.TempDir(), "root-symlink")
			if err := os.Symlink(docRoot, symlinkRoot); err != nil {
				t.Fatalf("os.Symlink(root): %v", err)
			}
			negCases = append(negCases,
				struct {
					name     string
					root     string
					ids      []string
					wantCode ErrorCode
				}{"file_symlink", docRoot, []string{"doc-symlink-file"}, ErrorCodeInvalidInput},
				struct {
					name     string
					root     string
					ids      []string
					wantCode ErrorCode
				}{"dir_symlink", docRoot, []string{"doc-symlink-dir"}, ErrorCodeInvalidInput},
				struct {
					name     string
					root     string
					ids      []string
					wantCode ErrorCode
				}{"symlink_root", symlinkRoot, []string{"doc-unique"}, ErrorCodeInvalidInput},
			)
		}

		for _, tc := range negCases {
			t.Run(tc.name, func(t *testing.T) {
				caseDir := t.TempDir()
				dest := filepath.Join(caseDir, "NEG_DEST_CANARY.bundle")
				_, err := Export(t.Context(), ExportRequest{
					Source:           src,
					Destination:      dest,
					AsOf:             asOf,
					DocumentRoot:     tc.root,
					EmbedDocumentIDs: tc.ids,
				}, pass)
				assertNoSentinelsInError(t, err, "NEG_DEST_CANARY", docRoot, outsideDir, string(pass), tc.ids[0])
				if CodeOf(err) != tc.wantCode {
					t.Fatalf("CodeOf(%s) = %q, want %q (err=%v)", tc.name, CodeOf(err), tc.wantCode, err)
				}
				if _, statErr := os.Lstat(dest); !errors.Is(statErr, os.ErrNotExist) {
					t.Fatalf("failed export created destination %s", dest)
				}
				assertNoStageDirsLeft(t, caseDir)
			})
		}
	})
}
