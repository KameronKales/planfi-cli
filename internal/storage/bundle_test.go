package storage

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

type countingWriter struct {
	writeCalls   int
	bytesWritten int64
	buf          bytes.Buffer
	capture      bool
}

func (w *countingWriter) Write(p []byte) (int, error) {
	w.writeCalls++
	w.bytesWritten += int64(len(p))
	if w.capture {
		w.buf.Write(p)
	}
	return len(p), nil
}

type repeatByteReader struct {
	remaining int64
	b         byte
}

func (r *repeatByteReader) Read(p []byte) (int, error) {
	if r.remaining <= 0 {
		return 0, io.EOF
	}
	n := len(p)
	if int64(n) > r.remaining {
		n = int(r.remaining)
	}
	for i := 0; i < n; i++ {
		p[i] = r.b
	}
	r.remaining -= int64(n)
	return n, nil
}

func repeatByteSHA256(b byte, n int64) string {
	h := sha256.New()
	var buf [32 * 1024]byte
	for i := range buf {
		buf[i] = b
	}
	rem := n
	for rem > 0 {
		take := len(buf)
		if int64(take) > rem {
			take = int(rem)
		}
		_, _ = h.Write(buf[:take])
		rem -= int64(take)
	}
	return hex.EncodeToString(h.Sum(nil))
}

func testBundleManifestOpts(requireFamilyBaseline bool) BundleManifestOptions {
	validPacketKinds := map[string]bool{
		"spouse":     true,
		"continuity": true,
		"ownership":  true,
		"cpa":        true,
		"estate":     true,
	}
	validViewScopes := map[string]bool{
		"spouse":          true,
		"executor":        true,
		"cpa":             true,
		"estate_attorney": true,
	}
	return BundleManifestOptions{
		ValidPacketKind:       func(s string) bool { return validPacketKinds[s] },
		ValidViewScope:        func(s string) bool { return validViewScopes[s] },
		RequireFamilyBaseline: requireFamilyBaseline,
	}
}

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func makeSampleBundlePayload(t *testing.T, includeSQLite bool, embedPDF bool) (BundleManifest, []byte, []BundleArchiveEntry, map[string][]byte) {
	t.Helper()
	continuityBytes := []byte("<!doctype html><title>Continuity</title><p>Executor</p>")
	snapshotBytes := []byte(`{"format":"HouseholdSnapshot/v1","schema_version":25,"exported_at":"2026-06-15T00:00:00Z","sha256":"` + strings.Repeat("0", 64) + `","collections":[]}` + "\n")
	spouseBytes := []byte("<!doctype html><title>Spouse</title><p>Spouse</p>")
	sqliteBytes := append(append([]byte(nil), sqliteHeaderMagic[:]...), bytes.Repeat([]byte{0x42}, 1008)...)
	pdfBytes := []byte("%PDF-1.4\n%synthetic-pdf\n%%EOF\n")
	pdfSHA := sha256Hex(pdfBytes)
	pdfPath := "documents/" + pdfSHA + ".pdf"

	byPath := map[string][]byte{
		BundleContinuityPacketPath: continuityBytes,
		BundleSnapshotPath:         snapshotBytes,
		BundleSpousePacketPath:     spouseBytes,
	}
	artifacts := []BundleArtifact{
		{
			Kind:       BundleArtifactKindPacket,
			Path:       BundleContinuityPacketPath,
			ByteLength: int64(len(continuityBytes)),
			SHA256:     sha256Hex(continuityBytes),
			PacketKind: "continuity",
			ViewScope:  "executor",
		},
		{
			Kind:       BundleArtifactKindSnapshot,
			Path:       BundleSnapshotPath,
			ByteLength: int64(len(snapshotBytes)),
			SHA256:     sha256Hex(snapshotBytes),
		},
		{
			Kind:       BundleArtifactKindPacket,
			Path:       BundleSpousePacketPath,
			ByteLength: int64(len(spouseBytes)),
			SHA256:     sha256Hex(spouseBytes),
			PacketKind: "spouse",
			ViewScope:  "spouse",
		},
	}
	if includeSQLite {
		byPath[BundleSQLitePath] = sqliteBytes
		artifacts = append(artifacts, BundleArtifact{
			Kind:       BundleArtifactKindSQLite,
			Path:       BundleSQLitePath,
			ByteLength: int64(len(sqliteBytes)),
			SHA256:     sha256Hex(sqliteBytes),
		})
	}
	docs := []BundleDocument{}
	if embedPDF {
		byPath[pdfPath] = pdfBytes
		artifacts = append(artifacts, BundleArtifact{
			Kind:       BundleArtifactKindPDF,
			Path:       pdfPath,
			ByteLength: int64(len(pdfBytes)),
			SHA256:     pdfSHA,
		})
		docs = append(docs,
			BundleDocument{
				ID:     "doc-001",
				URI:    "file:///vault/will.pdf",
				SHA256: pdfSHA,
				Status: BundleDocumentStatusEmbedded,
				Path:   pdfPath,
			},
			BundleDocument{
				ID:     "doc-002",
				URI:    "file:///vault/will-copy.pdf",
				SHA256: pdfSHA,
				Status: BundleDocumentStatusEmbedded,
				Path:   pdfPath,
			},
		)
	}
	slices.SortFunc(artifacts, func(a, b BundleArtifact) int {
		return strings.Compare(a.Path, b.Path)
	})

	manifest := BundleManifest{
		Format:         BundleFormatV1,
		AsOf:           "2026-06-15",
		EngineVersion:  "0.12.0-test",
		SQLiteIncluded: includeSQLite,
		Artifacts:      artifacts,
		Documents:      docs,
	}
	manifestRaw, err := EncodeBundleManifest(manifest, testBundleManifestOpts(true))
	if err != nil {
		t.Fatalf("encode sample manifest: %v", err)
	}
	entries := make([]BundleArchiveEntry, 0, len(artifacts))
	for _, a := range artifacts {
		body := byPath[a.Path]
		entries = append(entries, BundleArchiveEntry{
			Path: a.Path,
			Size: int64(len(body)),
			Body: bytes.NewReader(body),
		})
	}
	return manifest, manifestRaw, entries, byPath
}

func TestContinuityBundleDiscriminator(t *testing.T) {
	ctx := context.Background()
	pass := []byte("continuity-discriminator-pass-2026!")
	passOrig := append([]byte(nil), pass...)
	params := fastTestCryptoParams(4096)
	opts := testBundleManifestOpts(true)

	// Build an encrypted PLFIBND1 bundle.
	_, manifestRaw, entries, wantByPath := makeSampleBundlePayload(t, true, true)
	var bundleEnc bytes.Buffer
	if err := encryptBundleStreamWithParams(ctx, &bundleEnc, pass, manifestRaw, entries, params, defaultBundleLimits()); err != nil {
		t.Fatalf("encrypt bundle: %v", err)
	}
	if !bytes.Equal(pass, passOrig) {
		t.Fatal("encrypt mutated caller passphrase slice")
	}
	bundleCipher := bundleEnc.Bytes()

	// Happy-path DecryptAndReadBundle verifies all members and returns exact bytes.
	gotMembers := make(map[string][]byte)
	gotManifest, gotManifestRaw, err := DecryptAndReadBundle(ctx, bytes.NewReader(bundleCipher), pass, opts, func(art BundleArtifact, body io.Reader) error {
		b, err := io.ReadAll(body)
		if err != nil {
			return err
		}
		gotMembers[art.Path] = b
		return nil
	})
	if err != nil {
		t.Fatalf("DecryptAndReadBundle valid bundle: %v", err)
	}
	if !bytes.Equal(pass, passOrig) {
		t.Fatal("decrypt mutated caller passphrase slice")
	}
	if !bytes.Equal(gotManifestRaw, manifestRaw) || len(gotManifest.Artifacts) != len(wantByPath) {
		t.Fatalf("manifest round-trip mismatch")
	}
	for p, want := range wantByPath {
		if !bytes.Equal(gotMembers[p], want) {
			t.Fatalf("member %s content mismatch", p)
		}
	}

	// Direction 1: PLFIBND1 encrypted bundle passed to decryptSQLiteStream must fail
	// closed with ErrBundleIncompatibleVersion and write ZERO plaintext bytes.
	sqliteOut := &countingWriter{capture: true}
	err = decryptSQLiteStream(ctx, bytes.NewReader(bundleCipher), sqliteOut, pass)
	if !errors.Is(err, ErrBundleIncompatibleVersion) {
		t.Fatalf("decryptSQLiteStream(PLFIBND1) err = %v, want ErrBundleIncompatibleVersion", err)
	}
	if sqliteOut.writeCalls != 0 || sqliteOut.bytesWritten != 0 {
		t.Fatalf("decryptSQLiteStream leaked %d bytes (%d calls) to destination writer on PLFIBND1 input", sqliteOut.bytesWritten, sqliteOut.writeCalls)
	}

	// Direction 2: Encrypted SQLite payload passed to DecryptBundleStream and
	// DecryptAndReadBundle must fail closed with ErrBundleIncompatibleVersion and zero writes/callbacks.
	fakeSQLite := append(append([]byte(nil), sqliteHeaderMagic[:]...), bytes.Repeat([]byte("S"), 8192)...)
	var sqliteEnc bytes.Buffer
	if err := encryptStream(ctx, bytes.NewReader(fakeSQLite), &sqliteEnc, pass, params); err != nil {
		t.Fatalf("encrypt fake sqlite: %v", err)
	}
	sqliteCipher := sqliteEnc.Bytes()

	bundleOut := &countingWriter{capture: true}
	err = DecryptBundleStream(ctx, bytes.NewReader(sqliteCipher), bundleOut, pass)
	if !errors.Is(err, ErrBundleIncompatibleVersion) {
		t.Fatalf("DecryptBundleStream(SQLite) err = %v, want ErrBundleIncompatibleVersion", err)
	}
	if bundleOut.writeCalls != 0 || bundleOut.bytesWritten != 0 {
		t.Fatalf("DecryptBundleStream leaked %d bytes to writer on SQLite input", bundleOut.bytesWritten)
	}
	onMemberCalls := 0
	if _, _, err := DecryptAndReadBundle(ctx, bytes.NewReader(sqliteCipher), pass, opts, func(BundleArtifact, io.Reader) error {
		onMemberCalls++
		return nil
	}); !errors.Is(err, ErrBundleIncompatibleVersion) || onMemberCalls != 0 {
		t.Fatalf("DecryptAndReadBundle(SQLite) err = %v, calls = %d, want ErrBundleIncompatibleVersion and 0 calls", err, onMemberCalls)
	}

	// Unsupported PLFIBND versions & arbitrary non-bundle payloads rejected in memory.
	for _, tc := range []struct {
		name  string
		plain []byte
	}{
		{"plfibnd_v2", []byte("PLFIBND2" + strings.Repeat("x", 64))},
		{"plfibnd_v9", []byte("PLFIBND9")},
		{"plfibnd_truncated", []byte("PLFIBND")},
		{"arbitrary_text", []byte("not-a-bundle-or-sqlite-payload")},
		{"empty_plaintext", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var enc bytes.Buffer
			if err := encryptStream(ctx, bytes.NewReader(tc.plain), &enc, pass, params); err != nil {
				t.Fatal(err)
			}
			w := &countingWriter{}
			if err := DecryptBundleStream(ctx, bytes.NewReader(enc.Bytes()), w, pass); !errors.Is(err, ErrBundleIncompatibleVersion) || w.bytesWritten != 0 {
				t.Fatalf("DecryptBundleStream(%s) = (%v, %d bytes), want ErrBundleIncompatibleVersion and 0 bytes", tc.name, err, w.bytesWritten)
			}
			sw := &countingWriter{}
			if err := decryptSQLiteStream(ctx, bytes.NewReader(enc.Bytes()), sw, pass); !errors.Is(err, ErrBundleIncompatibleVersion) || sw.bytesWritten != 0 {
				t.Fatalf("decryptSQLiteStream(%s) = (%v, %d bytes), want ErrBundleIncompatibleVersion and 0 bytes", tc.name, err, sw.bytesWritten)
			}
		})
	}

	// Wrong passphrase, passphrase length bounds, tampering, truncation, trailing bytes.
	wrongPass := []byte("definitely-wrong-passphrase-sentinel")
	if _, _, err := DecryptAndReadBundle(ctx, bytes.NewReader(bundleCipher), wrongPass, opts, nil); !errors.Is(err, ErrBundleAuthenticationFailed) {
		t.Fatalf("wrong passphrase err = %v, want ErrBundleAuthenticationFailed", err)
	} else if strings.Contains(err.Error(), string(wrongPass)) || strings.Contains(err.Error(), string(pass)) {
		t.Fatalf("error leaked passphrase: %v", err)
	}
	if _, _, err := DecryptAndReadBundle(ctx, bytes.NewReader(bundleCipher), nil, opts, nil); !errors.Is(err, ErrBundleInvalidInput) {
		t.Fatalf("empty passphrase err = %v, want ErrBundleInvalidInput", err)
	}
	maxPass := bytes.Repeat([]byte("p"), MaxPassphraseBytes)
	var maxPassEnc bytes.Buffer
	_, mRaw2, entries2, _ := makeSampleBundlePayload(t, false, false)
	if err := encryptBundleStreamWithParams(ctx, &maxPassEnc, maxPass, mRaw2, entries2, params, defaultBundleLimits()); err != nil {
		t.Fatalf("MaxPassphraseBytes encrypt failed: %v", err)
	}
	if _, _, err := DecryptAndReadBundle(ctx, bytes.NewReader(maxPassEnc.Bytes()), maxPass, opts, nil); err != nil {
		t.Fatalf("MaxPassphraseBytes decrypt failed: %v", err)
	}
	overPass := bytes.Repeat([]byte("p"), MaxPassphraseBytes+1)
	if err := encryptBundleStreamWithParams(ctx, &bytes.Buffer{}, overPass, mRaw2, entries2, params, defaultBundleLimits()); !errors.Is(err, ErrBundleInvalidInput) {
		t.Fatalf("MaxPassphraseBytes+1 encrypt err = %v, want ErrBundleInvalidInput", err)
	}
	if _, _, err := DecryptAndReadBundle(ctx, bytes.NewReader(bundleCipher), overPass, opts, nil); !errors.Is(err, ErrBundleInvalidInput) {
		t.Fatalf("MaxPassphraseBytes+1 decrypt err = %v, want ErrBundleInvalidInput", err)
	}

	// Tampered final tag, truncated ciphertext, trailing ciphertext byte, non-PLFIENC input.
	tampered := append([]byte(nil), bundleCipher...)
	tampered[len(tampered)-1] ^= 0x01
	if _, _, err := DecryptAndReadBundle(ctx, bytes.NewReader(tampered), pass, opts, nil); !errors.Is(err, ErrBundleAuthenticationFailed) {
		t.Fatalf("tampered bundle err = %v, want ErrBundleAuthenticationFailed", err)
	}
	if _, _, err := DecryptAndReadBundle(ctx, bytes.NewReader(bundleCipher[:len(bundleCipher)-10]), pass, opts, nil); !errors.Is(err, ErrBundleAuthenticationFailed) {
		t.Fatalf("truncated bundle err = %v, want ErrBundleAuthenticationFailed", err)
	}
	withTrailing := append(append([]byte(nil), bundleCipher...), 0xAA)
	if _, _, err := DecryptAndReadBundle(ctx, bytes.NewReader(withTrailing), pass, opts, nil); !errors.Is(err, ErrBundleAuthenticationFailed) {
		t.Fatalf("trailing ciphertext err = %v, want ErrBundleAuthenticationFailed", err)
	}
	if _, _, err := DecryptAndReadBundle(ctx, bytes.NewReader(fakeSQLite), pass, opts, nil); !errors.Is(err, ErrBundleAuthenticationFailed) {
		t.Fatalf("plaintext SQLite err = %v, want ErrBundleAuthenticationFailed", err)
	}

	// Full SQLite RestoreEncrypted & legacy round-trip check when SQLite is enabled.
	if sqliteEnabled {
		t.Run("sqlite_restore_encrypted_discriminator", func(t *testing.T) {
			dir := t.TempDir()
			dbPath := filepath.Join(dir, "household.sqlite")
			db, err := Open(ctx, dbPath)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := db.ExecContext(ctx, "INSERT INTO quote(symbol, price_usd) VALUES('VXUS', 64.25)"); err != nil {
				db.Close()
				t.Fatal(err)
			}
			if err := db.Close(); err != nil {
				t.Fatal(err)
			}

			// Legacy encrypted SQLite backup round-trip remains intact.
			encSQLitePath := filepath.Join(dir, "legacy.plfienc")
			if _, err := backupEncryptedWithParams(ctx, dbPath, encSQLitePath, pass, params); err != nil {
				t.Fatalf("backupEncryptedWithParams: %v", err)
			}
			restoredPath := filepath.Join(dir, "restored.sqlite")
			receipt, err := RestoreEncrypted(ctx, encSQLitePath, restoredPath, pass)
			if err != nil {
				t.Fatalf("RestoreEncrypted legacy sqlite: %v", err)
			}
			if receipt.Records["quote"] != 1 {
				t.Fatalf("restored quote count = %d, want 1", receipt.Records["quote"])
			}

			// Encrypted SQLite backup passed to DecryptAndReadBundle fails closed.
			encSQLiteFile, err := os.Open(encSQLitePath)
			if err != nil {
				t.Fatal(err)
			}
			defer encSQLiteFile.Close()
			if _, _, err := DecryptAndReadBundle(ctx, encSQLiteFile, pass, opts, nil); !errors.Is(err, ErrBundleIncompatibleVersion) {
				t.Fatalf("DecryptAndReadBundle(real SQLite backup) err = %v, want ErrBundleIncompatibleVersion", err)
			}

			// PLFIBND1 bundle passed to RestoreEncrypted fails closed with typed error and zero artifacts.
			bundleDir := filepath.Join(dir, "bundle-refuse")
			if err := os.MkdirAll(bundleDir, 0700); err != nil {
				t.Fatal(err)
			}
			bundlePath := filepath.Join(bundleDir, "family.bundle")
			if err := os.WriteFile(bundlePath, bundleCipher, 0600); err != nil {
				t.Fatal(err)
			}
			destOut := filepath.Join(bundleDir, "should-not-exist.sqlite")
			if _, err := RestoreEncrypted(ctx, bundlePath, destOut, pass); !errors.Is(err, ErrBundleIncompatibleVersion) {
				t.Fatalf("RestoreEncrypted(PLFIBND1) err = %v, want ErrBundleIncompatibleVersion", err)
			}
			assertNoStagingOrDest(t, bundleDir, destOut)

			// Multi-chunk SQLite backup tampered in chunk 1+ fails before publication.
			encRaw, err := os.ReadFile(encSQLitePath)
			if err != nil {
				t.Fatal(err)
			}
			encRaw[len(encRaw)-1] ^= 0x80
			tamperedPath := filepath.Join(bundleDir, "tampered.plfienc")
			if err := os.WriteFile(tamperedPath, encRaw, 0600); err != nil {
				t.Fatal(err)
			}
			if _, err := RestoreEncrypted(ctx, tamperedPath, destOut, pass); !errors.Is(err, ErrBundleAuthenticationFailed) {
				t.Fatalf("RestoreEncrypted(tampered final chunk) err = %v, want ErrBundleAuthenticationFailed", err)
			}
			assertNoStagingOrDest(t, bundleDir, destOut)
		})
	}
}

func TestBundleArchive(t *testing.T) {
	ctx := context.Background()
	opts := testBundleManifestOpts(true)

	// Deterministic USTAR output & stdlib archive/tar interoperability.
	_, manifestRaw1, entries1, wantByPath := makeSampleBundlePayload(t, true, true)
	_, manifestRaw2, entries2, _ := makeSampleBundlePayload(t, true, true)
	var arch1, arch2 bytes.Buffer
	if err := WriteBundleArchive(ctx, &arch1, manifestRaw1, entries1); err != nil {
		t.Fatalf("WriteBundleArchive 1: %v", err)
	}
	if err := WriteBundleArchive(ctx, &arch2, manifestRaw2, entries2); err != nil {
		t.Fatalf("WriteBundleArchive 2: %v", err)
	}
	rawArchive := arch1.Bytes()
	if !bytes.Equal(rawArchive, arch2.Bytes()) {
		t.Fatal("WriteBundleArchive is not byte-for-byte deterministic")
	}
	if len(rawArchive)%tarBlockSize != 0 || len(rawArchive) < 3*tarBlockSize {
		t.Fatalf("unexpected archive length: %d", len(rawArchive))
	}
	if !isAllZero(rawArchive[len(rawArchive)-2*tarBlockSize:]) {
		t.Fatal("archive does not end with two 512-byte zero blocks")
	}

	// Verify stdlib archive/tar reads our USTAR archive cleanly with manifest first.
	tr := tar.NewReader(bytes.NewReader(rawArchive))
	var tarNames []string
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatalf("stdlib tar.Next: %v", err)
		}
		if hdr.Typeflag != tar.TypeReg || hdr.Mode != 0600 || hdr.Uid != 0 || hdr.Gid != 0 || !hdr.ModTime.IsZero() && hdr.ModTime.Unix() != 0 {
			t.Fatalf("unexpected tar header for %s: %+v", hdr.Name, hdr)
		}
		tarNames = append(tarNames, hdr.Name)
	}
	if len(tarNames) < 2 || tarNames[0] != BundleManifestPath {
		t.Fatalf("unexpected tar order: %v", tarNames)
	}
	if !slices.IsSorted(tarNames[1:]) {
		t.Fatalf("non-manifest members not ascending ASCII: %v", tarNames[1:])
	}

	// Helper to build custom raw USTAR streams for negative testing.
	buildRawTar := func(members []struct {
		hdr  [tarBlockSize]byte
		body []byte
		pad  []byte
	}, zeroBlocks int, trailing []byte) []byte {
		var out bytes.Buffer
		for _, m := range members {
			out.Write(m.hdr[:])
			out.Write(m.body)
			if m.pad != nil {
				out.Write(m.pad)
			} else if p := tarPaddingLen(int64(len(m.body))); p > 0 {
				out.Write(tarZeroBlock[:p])
			}
		}
		for i := 0; i < zeroBlocks; i++ {
			out.Write(tarZeroBlock[:])
		}
		out.Write(trailing)
		return out.Bytes()
	}

	recomputeChecksum := func(hdr *[tarBlockSize]byte) {
		copy(hdr[148:156], "        ")
		var sum uint32
		for _, b := range hdr {
			sum += uint32(b)
		}
		copy(hdr[148:156], fmt.Sprintf("%06o\x00 ", sum))
	}

	// Minimal valid 1-artifact archive for targeted mutations.
	snapBody := []byte(`{"format":"HouseholdSnapshot/v1"}`)
	minManifest := BundleManifest{
		Format:         BundleFormatV1,
		AsOf:           "2026-06-15",
		EngineVersion:  "0.12.0-test",
		SQLiteIncluded: false,
		Artifacts: []BundleArtifact{{
			Kind:       BundleArtifactKindSnapshot,
			Path:       BundleSnapshotPath,
			ByteLength: int64(len(snapBody)),
			SHA256:     sha256Hex(snapBody),
		}},
		Documents: []BundleDocument{},
	}
	minManifestRaw, err := EncodeBundleManifest(minManifest, testBundleManifestOpts(false))
	if err != nil {
		t.Fatal(err)
	}
	manifestHdr, _ := encodeUSTARHeader(BundleManifestPath, int64(len(minManifestRaw)))
	snapHdr, _ := encodeUSTARHeader(BundleSnapshotPath, int64(len(snapBody)))
	relaxedOpts := testBundleManifestOpts(false)

	// Confirm baseline minimal archive succeeds.
	validMinimal := buildRawTar([]struct {
		hdr  [tarBlockSize]byte
		body []byte
		pad  []byte
	}{
		{hdr: manifestHdr, body: minManifestRaw},
		{hdr: snapHdr, body: snapBody},
	}, 2, nil)
	if _, _, err := ReadBundleArchive(ctx, bytes.NewReader(validMinimal), relaxedOpts, nil); err != nil {
		t.Fatalf("valid minimal archive failed: %v", err)
	}

	// Negative tar injection & structure cases.
	mutateHeader := func(base [tarBlockSize]byte, mutate func(*[tarBlockSize]byte)) [tarBlockSize]byte {
		h := base
		mutate(&h)
		recomputeChecksum(&h)
		return h
	}

	badArchives := []struct {
		name string
		data []byte
	}{
		{"empty", nil},
		{"only_two_zero_blocks", append(append([]byte(nil), tarZeroBlock[:]...), tarZeroBlock[:]...)},
		{"manifest_not_first", buildRawTar([]struct {
			hdr  [tarBlockSize]byte
			body []byte
			pad  []byte
		}{{hdr: snapHdr, body: snapBody}, {hdr: manifestHdr, body: minManifestRaw}}, 2, nil)},
		{"missing_declared_member", buildRawTar([]struct {
			hdr  [tarBlockSize]byte
			body []byte
			pad  []byte
		}{{hdr: manifestHdr, body: minManifestRaw}}, 2, nil)},
		{"duplicate_manifest", buildRawTar([]struct {
			hdr  [tarBlockSize]byte
			body []byte
			pad  []byte
		}{{hdr: manifestHdr, body: minManifestRaw}, {hdr: manifestHdr, body: minManifestRaw}, {hdr: snapHdr, body: snapBody}}, 2, nil)},
		{"duplicate_artifact", buildRawTar([]struct {
			hdr  [tarBlockSize]byte
			body []byte
			pad  []byte
		}{{hdr: manifestHdr, body: minManifestRaw}, {hdr: snapHdr, body: snapBody}, {hdr: snapHdr, body: snapBody}}, 2, nil)},
		{"unlisted_extra_member", func() []byte {
			extraHdr, _ := encodeUSTARHeader("z-extra.html", 4)
			return buildRawTar([]struct {
				hdr  [tarBlockSize]byte
				body []byte
				pad  []byte
			}{{hdr: manifestHdr, body: minManifestRaw}, {hdr: snapHdr, body: snapBody}, {hdr: extraHdr, body: []byte("test")}}, 2, nil)
		}()},
		{"sha256_mismatch", buildRawTar([]struct {
			hdr  [tarBlockSize]byte
			body []byte
			pad  []byte
		}{{hdr: manifestHdr, body: minManifestRaw}, {hdr: snapHdr, body: bytes.Replace(snapBody, []byte("v1"), []byte("v2"), 1)}}, 2, nil)},
		{"nonzero_manifest_padding", func() []byte {
			badPad := make([]byte, tarPaddingLen(int64(len(minManifestRaw))))
			badPad[len(badPad)-1] = 0x01
			return buildRawTar([]struct {
				hdr  [tarBlockSize]byte
				body []byte
				pad  []byte
			}{{hdr: manifestHdr, body: minManifestRaw, pad: badPad}, {hdr: snapHdr, body: snapBody}}, 2, nil)
		}()},
		{"nonzero_member_padding", func() []byte {
			badPad := make([]byte, tarPaddingLen(int64(len(snapBody))))
			badPad[0] = 0xFF
			return buildRawTar([]struct {
				hdr  [tarBlockSize]byte
				body []byte
				pad  []byte
			}{{hdr: manifestHdr, body: minManifestRaw}, {hdr: snapHdr, body: snapBody, pad: badPad}}, 2, nil)
		}()},
		{"nonzero_header_trailing_padding", buildRawTar([]struct {
			hdr  [tarBlockSize]byte
			body []byte
			pad  []byte
		}{{hdr: manifestHdr, body: minManifestRaw}, {hdr: mutateHeader(snapHdr, func(h *[tarBlockSize]byte) { h[511] = 0x01 }), body: snapBody}}, 2, nil)},
		{"pax_extension_x", buildRawTar([]struct {
			hdr  [tarBlockSize]byte
			body []byte
			pad  []byte
		}{{hdr: manifestHdr, body: minManifestRaw}, {hdr: mutateHeader(snapHdr, func(h *[tarBlockSize]byte) { h[156] = 'x' }), body: snapBody}}, 2, nil)},
		{"pax_global_g", buildRawTar([]struct {
			hdr  [tarBlockSize]byte
			body []byte
			pad  []byte
		}{{hdr: manifestHdr, body: minManifestRaw}, {hdr: mutateHeader(snapHdr, func(h *[tarBlockSize]byte) { h[156] = 'g' }), body: snapBody}}, 2, nil)},
		{"gnu_longname_L", buildRawTar([]struct {
			hdr  [tarBlockSize]byte
			body []byte
			pad  []byte
		}{{hdr: manifestHdr, body: minManifestRaw}, {hdr: mutateHeader(snapHdr, func(h *[tarBlockSize]byte) { h[156] = 'L' }), body: snapBody}}, 2, nil)},
		{"gnu_magic", buildRawTar([]struct {
			hdr  [tarBlockSize]byte
			body []byte
			pad  []byte
		}{{hdr: manifestHdr, body: minManifestRaw}, {hdr: mutateHeader(snapHdr, func(h *[tarBlockSize]byte) { copy(h[257:263], "ustar ") }), body: snapBody}}, 2, nil)},
		{"symlink_type", buildRawTar([]struct {
			hdr  [tarBlockSize]byte
			body []byte
			pad  []byte
		}{{hdr: manifestHdr, body: minManifestRaw}, {hdr: mutateHeader(snapHdr, func(h *[tarBlockSize]byte) { h[156] = '2' }), body: snapBody}}, 2, nil)},
		{"hardlink_type", buildRawTar([]struct {
			hdr  [tarBlockSize]byte
			body []byte
			pad  []byte
		}{{hdr: manifestHdr, body: minManifestRaw}, {hdr: mutateHeader(snapHdr, func(h *[tarBlockSize]byte) { h[156] = '1' }), body: snapBody}}, 2, nil)},
		{"char_device_type", buildRawTar([]struct {
			hdr  [tarBlockSize]byte
			body []byte
			pad  []byte
		}{{hdr: manifestHdr, body: minManifestRaw}, {hdr: mutateHeader(snapHdr, func(h *[tarBlockSize]byte) { h[156] = '3' }), body: snapBody}}, 2, nil)},
		{"dir_type", buildRawTar([]struct {
			hdr  [tarBlockSize]byte
			body []byte
			pad  []byte
		}{{hdr: manifestHdr, body: minManifestRaw}, {hdr: mutateHeader(snapHdr, func(h *[tarBlockSize]byte) { h[156] = '5' }), body: snapBody}}, 2, nil)},
		{"nonzero_linkname", buildRawTar([]struct {
			hdr  [tarBlockSize]byte
			body []byte
			pad  []byte
		}{{hdr: manifestHdr, body: minManifestRaw}, {hdr: mutateHeader(snapHdr, func(h *[tarBlockSize]byte) { copy(h[157:163], "target") }), body: snapBody}}, 2, nil)},
		{"nonzero_prefix", buildRawTar([]struct {
			hdr  [tarBlockSize]byte
			body []byte
			pad  []byte
		}{{hdr: manifestHdr, body: minManifestRaw}, {hdr: mutateHeader(snapHdr, func(h *[tarBlockSize]byte) { copy(h[345:348], "dir") }), body: snapBody}}, 2, nil)},
		{"nonzero_mtime", buildRawTar([]struct {
			hdr  [tarBlockSize]byte
			body []byte
			pad  []byte
		}{{hdr: manifestHdr, body: minManifestRaw}, {hdr: mutateHeader(snapHdr, func(h *[tarBlockSize]byte) { copy(h[136:148], "00000000001\x00") }), body: snapBody}}, 2, nil)},
		{"nonzero_uid", buildRawTar([]struct {
			hdr  [tarBlockSize]byte
			body []byte
			pad  []byte
		}{{hdr: manifestHdr, body: minManifestRaw}, {hdr: mutateHeader(snapHdr, func(h *[tarBlockSize]byte) { copy(h[108:116], "0000001\x00") }), body: snapBody}}, 2, nil)},
		{"non_0600_mode", buildRawTar([]struct {
			hdr  [tarBlockSize]byte
			body []byte
			pad  []byte
		}{{hdr: manifestHdr, body: minManifestRaw}, {hdr: mutateHeader(snapHdr, func(h *[tarBlockSize]byte) { copy(h[100:108], "0000644\x00") }), body: snapBody}}, 2, nil)},
		{"gnu_base256_size", buildRawTar([]struct {
			hdr  [tarBlockSize]byte
			body []byte
			pad  []byte
		}{{hdr: manifestHdr, body: minManifestRaw}, {hdr: mutateHeader(snapHdr, func(h *[tarBlockSize]byte) { h[124] = 0x80 }), body: snapBody}}, 2, nil)},
		{"hidden_bytes_after_nul_in_name", buildRawTar([]struct {
			hdr  [tarBlockSize]byte
			body []byte
			pad  []byte
		}{{hdr: manifestHdr, body: minManifestRaw}, {hdr: mutateHeader(snapHdr, func(h *[tarBlockSize]byte) { h[99] = 'X' }), body: snapBody}}, 2, nil)},
		{"bad_checksum", func() []byte {
			h := snapHdr
			h[148] ^= 0x01
			return buildRawTar([]struct {
				hdr  [tarBlockSize]byte
				body []byte
				pad  []byte
			}{{hdr: manifestHdr, body: minManifestRaw}, {hdr: h, body: snapBody}}, 2, nil)
		}()},
		{"only_one_zero_block", buildRawTar([]struct {
			hdr  [tarBlockSize]byte
			body []byte
			pad  []byte
		}{{hdr: manifestHdr, body: minManifestRaw}, {hdr: snapHdr, body: snapBody}}, 1, nil)},
		{"three_zero_blocks", buildRawTar([]struct {
			hdr  [tarBlockSize]byte
			body []byte
			pad  []byte
		}{{hdr: manifestHdr, body: minManifestRaw}, {hdr: snapHdr, body: snapBody}}, 3, nil)},
		{"trailing_byte_after_two_zero_blocks", buildRawTar([]struct {
			hdr  [tarBlockSize]byte
			body []byte
			pad  []byte
		}{{hdr: manifestHdr, body: minManifestRaw}, {hdr: snapHdr, body: snapBody}}, 2, []byte{0x01})},
		{"corrupted_second_zero_block", func() []byte {
			b := append([]byte(nil), validMinimal...)
			b[len(b)-1] = 0x01
			return b
		}()},
	}

	for _, tc := range badArchives {
		t.Run("reject_"+tc.name, func(t *testing.T) {
			if _, _, err := ReadBundleArchive(ctx, bytes.NewReader(tc.data), relaxedOpts, nil); !errors.Is(err, ErrBundleInvalid) {
				t.Fatalf("ReadBundleArchive(%s) err = %v, want ErrBundleInvalid", tc.name, err)
			}
		})
	}

	// Unsorted non-manifest artifacts rejected even when manifest lists them sorted.
	_, mRawMulti, _, _ := makeSampleBundlePayload(t, false, false)
	mHdr, _ := encodeUSTARHeader(BundleManifestPath, int64(len(mRawMulti)))
	cBody := wantByPath[BundleContinuityPacketPath]
	sBody := wantByPath[BundleSnapshotPath]
	spBody := wantByPath[BundleSpousePacketPath]
	cHdr, _ := encodeUSTARHeader(BundleContinuityPacketPath, int64(len(cBody)))
	sHdr, _ := encodeUSTARHeader(BundleSnapshotPath, int64(len(sBody)))
	spHdr, _ := encodeUSTARHeader(BundleSpousePacketPath, int64(len(spBody)))
	unsortedTar := buildRawTar([]struct {
		hdr  [tarBlockSize]byte
		body []byte
		pad  []byte
	}{
		{hdr: mHdr, body: mRawMulti},
		{hdr: spHdr, body: spBody},
		{hdr: sHdr, body: sBody},
		{hdr: cHdr, body: cBody},
	}, 2, nil)
	if _, _, err := ReadBundleArchive(ctx, bytes.NewReader(unsortedTar), opts, nil); !errors.Is(err, ErrBundleInvalid) {
		t.Fatalf("unsorted archive err = %v, want ErrBundleInvalid", err)
	}
}

func TestBundleManifest(t *testing.T) {
	opts := testBundleManifestOpts(true)

	// Determinism and empty arrays encoded as [].
	m1, raw1, _, _ := makeSampleBundlePayload(t, false, false)
	m1.Documents = nil // nil slice must encode deterministically as []
	rawNilDocs, err := EncodeBundleManifest(m1, opts)
	if err != nil {
		t.Fatalf("EncodeBundleManifest(nil docs): %v", err)
	}
	if !bytes.Equal(raw1, rawNilDocs) {
		t.Fatal("manifest encoding differed between nil and empty Documents slice")
	}
	if !strings.Contains(string(rawNilDocs), `"documents":[]`) {
		t.Fatalf("empty documents did not encode as []: %s", rawNilDocs)
	}
	if strings.Contains(string(rawNilDocs), `"documents":null`) {
		t.Fatalf("empty documents encoded as null: %s", rawNilDocs)
	}

	// Valid additional recognized packet identity (ownership/estate_attorney) alongside family baseline.
	extraPacketBytes := []byte("<!doctype html><title>Ownership</title>")
	mExtra := m1
	mExtra.Documents = []BundleDocument{}
	mExtra.Artifacts = append(slices.Clone(m1.Artifacts), BundleArtifact{
		Kind:       BundleArtifactKindPacket,
		Path:       "ownership.html",
		ByteLength: int64(len(extraPacketBytes)),
		SHA256:     sha256Hex(extraPacketBytes),
		PacketKind: "ownership",
		ViewScope:  "estate_attorney",
	})
	slices.SortFunc(mExtra.Artifacts, func(a, b BundleArtifact) int { return strings.Compare(a.Path, b.Path) })
	rawExtra, err := EncodeBundleManifest(mExtra, opts)
	if err != nil {
		t.Fatalf("extra recognized packet failed: %v", err)
	}
	decodedExtra, err := DecodeBundleManifest(rawExtra, opts)
	if err != nil || len(decodedExtra.Artifacts) != 4 {
		t.Fatalf("decode extra recognized packet = (%+v, %v)", decodedExtra, err)
	}

	// Reference-only document alongside deduplicated embedded documents.
	mFull, rawFull, _, _ := makeSampleBundlePayload(t, true, true)
	mFull.Documents = append(mFull.Documents, BundleDocument{
		ID:     "doc-003",
		URI:    "file:///vault/deed.pdf",
		SHA256: strings.Repeat("a", 64),
		Status: BundleDocumentStatusReferenceOnly,
	})
	rawFull2, err := EncodeBundleManifest(mFull, opts)
	if err != nil {
		t.Fatalf("EncodeBundleManifest(full): %v", err)
	}
	if _, err := DecodeBundleManifest(rawFull2, opts); err != nil {
		t.Fatalf("DecodeBundleManifest(full): %v", err)
	}
	if len(rawFull) == 0 {
		t.Fatal("empty sample manifest")
	}

	// Strict JSON decoding rejections.
	badJSON := []struct {
		name string
		raw  []byte
		want error
	}{
		{"empty", nil, ErrBundleInvalid},
		{"utf8_bom", append([]byte{0xEF, 0xBB, 0xBF}, raw1...), ErrBundleInvalid},
		{"invalid_utf8", []byte{0xff, 0xfe, 0xfd}, ErrBundleInvalid},
		{"trailing_json", append(append([]byte(nil), raw1...), []byte(`{"extra":1}`)...), ErrBundleInvalid},
		{"unknown_field", bytes.Replace(raw1, []byte(`"format":`), []byte(`"unknown":1,"format":`), 1), ErrBundleInvalid},
		{"duplicate_key", bytes.Replace(raw1, []byte(`"asOf":"2026-06-15"`), []byte(`"asOf":"2026-06-15","asOf":"2026-06-15"`), 1), ErrBundleInvalid},
		{"null_documents", bytes.Replace(raw1, []byte(`"documents":[]`), []byte(`"documents":null`), 1), ErrBundleInvalid},
		{"missing_sqlite_included", bytes.Replace(raw1, []byte(`"sqliteIncluded":false,`), nil, 1), ErrBundleInvalid},
		{"unsupported_version", bytes.Replace(raw1, []byte(BundleFormatV1), []byte("FamilyContinuityBundle/v2"), 1), ErrBundleIncompatibleVersion},
		{"unrecognized_format", bytes.Replace(raw1, []byte(BundleFormatV1), []byte("OtherBundle/v1"), 1), ErrBundleInvalid},
	}
	for _, tc := range badJSON {
		t.Run("json_"+tc.name, func(t *testing.T) {
			if _, err := DecodeBundleManifest(tc.raw, opts); !errors.Is(err, tc.want) {
				t.Fatalf("DecodeBundleManifest(%s) err = %v, want %v", tc.name, err, tc.want)
			}
		})
	}

	// Semantic validation rejections.
	cloneValid := func() BundleManifest {
		m, _, _, _ := makeSampleBundlePayload(t, true, true)
		return m
	}

	// Missing injected validators must fail closed.
	if err := ValidateBundleManifest(cloneValid(), BundleManifestOptions{}); !errors.Is(err, ErrBundleInvalid) {
		t.Fatalf("nil validators err = %v, want ErrBundleInvalid", err)
	}

	badManifests := []struct {
		name   string
		mutate func(*BundleManifest)
		opts   BundleManifestOptions
		want   error
	}{
		{"bad_asof_date", func(m *BundleManifest) { m.AsOf = "2026-02-30" }, opts, ErrBundleInvalid},
		{"empty_engine_version", func(m *BundleManifest) { m.EngineVersion = "" }, opts, ErrBundleInvalid},
		{"sqlite_included_without_artifact", func(m *BundleManifest) {
			m.Artifacts = slices.DeleteFunc(m.Artifacts, func(a BundleArtifact) bool { return a.Kind == BundleArtifactKindSQLite })
		}, opts, ErrBundleInvalid},
		{"sqlite_artifact_with_included_false", func(m *BundleManifest) { m.SQLiteIncluded = false }, opts, ErrBundleInvalid},
		{"missing_snapshot", func(m *BundleManifest) {
			m.Artifacts = slices.DeleteFunc(m.Artifacts, func(a BundleArtifact) bool { return a.Kind == BundleArtifactKindSnapshot })
		}, opts, ErrBundleInvalid},
		{"wrong_snapshot_path", func(m *BundleManifest) {
			for i := range m.Artifacts {
				if m.Artifacts[i].Kind == BundleArtifactKindSnapshot {
					m.Artifacts[i].Path = "snapshot.json"
				}
			}
			slices.SortFunc(m.Artifacts, func(a, b BundleArtifact) int { return strings.Compare(a.Path, b.Path) })
		}, opts, ErrBundleInvalid},
		{"invalid_packet_kind", func(m *BundleManifest) {
			m.Artifacts = append(m.Artifacts, BundleArtifact{
				Kind: BundleArtifactKindPacket, Path: "custom.html", ByteLength: 10, SHA256: strings.Repeat("b", 64),
				PacketKind: "bogus", ViewScope: "spouse",
			})
			slices.SortFunc(m.Artifacts, func(a, b BundleArtifact) int { return strings.Compare(a.Path, b.Path) })
		}, opts, ErrBundleInvalid},
		{"invalid_view_scope", func(m *BundleManifest) {
			m.Artifacts = append(m.Artifacts, BundleArtifact{
				Kind: BundleArtifactKindPacket, Path: "custom.html", ByteLength: 10, SHA256: strings.Repeat("b", 64),
				PacketKind: "cpa", ViewScope: "admin",
			})
			slices.SortFunc(m.Artifacts, func(a, b BundleArtifact) int { return strings.Compare(a.Path, b.Path) })
		}, opts, ErrBundleInvalid},
		{"duplicate_packet_identity", func(m *BundleManifest) {
			m.Artifacts = append(m.Artifacts, BundleArtifact{
				Kind: BundleArtifactKindPacket, Path: "spouse-dup.html", ByteLength: 10, SHA256: strings.Repeat("c", 64),
				PacketKind: "spouse", ViewScope: "spouse",
			})
			slices.SortFunc(m.Artifacts, func(a, b BundleArtifact) int { return strings.Compare(a.Path, b.Path) })
		}, opts, ErrBundleInvalid},
		{"mismatched_continuity_filename", func(m *BundleManifest) {
			for i := range m.Artifacts {
				if m.Artifacts[i].Path == BundleContinuityPacketPath {
					m.Artifacts[i].Path = "executor.html"
				}
			}
			slices.SortFunc(m.Artifacts, func(a, b BundleArtifact) int { return strings.Compare(a.Path, b.Path) })
		}, opts, ErrBundleInvalid},
		{"invalid_packet_path_grammar", func(m *BundleManifest) {
			m.Artifacts = append(m.Artifacts, BundleArtifact{
				Kind: BundleArtifactKindPacket, Path: "nested/cpa.html", ByteLength: 10, SHA256: strings.Repeat("d", 64),
				PacketKind: "cpa", ViewScope: "cpa",
			})
			slices.SortFunc(m.Artifacts, func(a, b BundleArtifact) int { return strings.Compare(a.Path, b.Path) })
		}, opts, ErrBundleInvalid},
		{"missing_family_baseline_required", func(m *BundleManifest) {
			m.Artifacts = slices.DeleteFunc(m.Artifacts, func(a BundleArtifact) bool { return a.Path == BundleSpousePacketPath })
		}, opts, ErrBundleInvalid},
		{"unsorted_artifacts", func(m *BundleManifest) {
			m.Artifacts[0], m.Artifacts[1] = m.Artifacts[1], m.Artifacts[0]
		}, opts, ErrBundleInvalid},
		{"unsorted_documents", func(m *BundleManifest) {
			m.Documents[0], m.Documents[1] = m.Documents[1], m.Documents[0]
		}, opts, ErrBundleInvalid},
		{"uppercase_sha256", func(m *BundleManifest) {
			m.Artifacts[0].SHA256 = strings.ToUpper(m.Artifacts[0].SHA256)
		}, opts, ErrBundleInvalid},
		{"reference_only_with_path", func(m *BundleManifest) {
			m.Documents = append(m.Documents, BundleDocument{
				ID: "doc-009", URI: "file:///vault/a.pdf", SHA256: strings.Repeat("e", 64),
				Status: BundleDocumentStatusReferenceOnly, Path: "documents/" + strings.Repeat("e", 64) + ".pdf",
			})
		}, opts, ErrBundleInvalid},
		{"embedded_without_matching_pdf_artifact", func(m *BundleManifest) {
			h := strings.Repeat("f", 64)
			m.Documents = append(m.Documents, BundleDocument{
				ID: "doc-009", URI: "file:///vault/missing.pdf", SHA256: h,
				Status: BundleDocumentStatusEmbedded, Path: "documents/" + h + ".pdf",
			})
		}, opts, ErrBundleInvalid},
		{"orphan_pdf_artifact", func(m *BundleManifest) {
			m.Documents = []BundleDocument{}
		}, opts, ErrBundleInvalid},
		{"non_packet_with_packet_kind", func(m *BundleManifest) {
			for i := range m.Artifacts {
				if m.Artifacts[i].Kind == BundleArtifactKindSnapshot {
					m.Artifacts[i].PacketKind = "spouse"
				}
			}
		}, opts, ErrBundleInvalid},
	}

	for _, tc := range badManifests {
		t.Run("semantic_"+tc.name, func(t *testing.T) {
			m := cloneValid()
			tc.mutate(&m)
			if err := ValidateBundleManifest(m, tc.opts); !errors.Is(err, tc.want) {
				t.Fatalf("ValidateBundleManifest(%s) err = %v, want %v", tc.name, err, tc.want)
			}
		})
	}
}

func TestContinuityBundleBounds(t *testing.T) {
	ctx := context.Background()
	pass := []byte("continuity-bounds-pass-2026!")
	params := fastTestCryptoParams(65536)
	opts := testBundleManifestOpts(false)

	// Verify exact ADR-0006 production constants.
	if MaxBundleSnapshotBytes != MaxSnapshotBytes {
		t.Fatalf("MaxBundleSnapshotBytes = %d, want MaxSnapshotBytes (%d)", MaxBundleSnapshotBytes, MaxSnapshotBytes)
	}
	if MaxBundlePlaintextBytes != 512<<20 ||
		MaxBundleMembers != 1024 ||
		MaxBundleManifestBytes != 1<<20 ||
		MaxBundleSnapshotBytes != 64<<20 ||
		MaxBundleSQLiteBytes != 256<<20 ||
		MaxBundlePacketBytes != 16<<20 ||
		MaxBundlePDFBytes != 16<<20 {
		t.Fatal("production bundle limit constants drifted from ADR-0006")
	}

	// 1. Declared boundary & boundary+1 checks at exact production limits.
	t.Run("declared_per_kind_limits", func(t *testing.T) {
		sha := strings.Repeat("1", 64)
		pdfPath := "documents/" + sha + ".pdf"
		cases := []struct {
			name string
			m    BundleManifest
			want error
		}{
			{
				name: "snapshot_exact_64MiB",
				m: BundleManifest{
					Format: BundleFormatV1, AsOf: "2026-06-15", EngineVersion: "0.12.0",
					Artifacts: []BundleArtifact{{Kind: BundleArtifactKindSnapshot, Path: BundleSnapshotPath, ByteLength: MaxBundleSnapshotBytes, SHA256: sha}},
					Documents: []BundleDocument{},
				},
				want: nil,
			},
			{
				name: "snapshot_over_64MiB",
				m: BundleManifest{
					Format: BundleFormatV1, AsOf: "2026-06-15", EngineVersion: "0.12.0",
					Artifacts: []BundleArtifact{{Kind: BundleArtifactKindSnapshot, Path: BundleSnapshotPath, ByteLength: MaxBundleSnapshotBytes + 1, SHA256: sha}},
					Documents: []BundleDocument{},
				},
				want: ErrBundleLimitExceeded,
			},
			{
				name: "sqlite_exact_256MiB",
				m: BundleManifest{
					Format: BundleFormatV1, AsOf: "2026-06-15", EngineVersion: "0.12.0", SQLiteIncluded: true,
					Artifacts: []BundleArtifact{
						{Kind: BundleArtifactKindSnapshot, Path: BundleSnapshotPath, ByteLength: 128, SHA256: sha},
						{Kind: BundleArtifactKindSQLite, Path: BundleSQLitePath, ByteLength: MaxBundleSQLiteBytes, SHA256: sha},
					},
					Documents: []BundleDocument{},
				},
				want: nil,
			},
			{
				name: "sqlite_over_256MiB",
				m: BundleManifest{
					Format: BundleFormatV1, AsOf: "2026-06-15", EngineVersion: "0.12.0", SQLiteIncluded: true,
					Artifacts: []BundleArtifact{
						{Kind: BundleArtifactKindSnapshot, Path: BundleSnapshotPath, ByteLength: 128, SHA256: sha},
						{Kind: BundleArtifactKindSQLite, Path: BundleSQLitePath, ByteLength: MaxBundleSQLiteBytes + 1, SHA256: sha},
					},
					Documents: []BundleDocument{},
				},
				want: ErrBundleLimitExceeded,
			},
			{
				name: "html_exact_16MiB",
				m: BundleManifest{
					Format: BundleFormatV1, AsOf: "2026-06-15", EngineVersion: "0.12.0",
					Artifacts: []BundleArtifact{
						{Kind: BundleArtifactKindPacket, Path: BundleContinuityPacketPath, ByteLength: MaxBundlePacketBytes, SHA256: sha, PacketKind: "continuity", ViewScope: "executor"},
						{Kind: BundleArtifactKindSnapshot, Path: BundleSnapshotPath, ByteLength: 128, SHA256: sha},
					},
					Documents: []BundleDocument{},
				},
				want: nil,
			},
			{
				name: "html_over_16MiB",
				m: BundleManifest{
					Format: BundleFormatV1, AsOf: "2026-06-15", EngineVersion: "0.12.0",
					Artifacts: []BundleArtifact{
						{Kind: BundleArtifactKindPacket, Path: BundleContinuityPacketPath, ByteLength: MaxBundlePacketBytes + 1, SHA256: sha, PacketKind: "continuity", ViewScope: "executor"},
						{Kind: BundleArtifactKindSnapshot, Path: BundleSnapshotPath, ByteLength: 128, SHA256: sha},
					},
					Documents: []BundleDocument{},
				},
				want: ErrBundleLimitExceeded,
			},
			{
				name: "pdf_exact_16MiB",
				m: BundleManifest{
					Format: BundleFormatV1, AsOf: "2026-06-15", EngineVersion: "0.12.0",
					Artifacts: []BundleArtifact{
						{Kind: BundleArtifactKindPDF, Path: pdfPath, ByteLength: MaxBundlePDFBytes, SHA256: sha},
						{Kind: BundleArtifactKindSnapshot, Path: BundleSnapshotPath, ByteLength: 128, SHA256: sha},
					},
					Documents: []BundleDocument{{ID: "d1", URI: "file:///a.pdf", SHA256: sha, Status: BundleDocumentStatusEmbedded, Path: pdfPath}},
				},
				want: nil,
			},
			{
				name: "pdf_over_16MiB",
				m: BundleManifest{
					Format: BundleFormatV1, AsOf: "2026-06-15", EngineVersion: "0.12.0",
					Artifacts: []BundleArtifact{
						{Kind: BundleArtifactKindPDF, Path: pdfPath, ByteLength: MaxBundlePDFBytes + 1, SHA256: sha},
						{Kind: BundleArtifactKindSnapshot, Path: BundleSnapshotPath, ByteLength: 128, SHA256: sha},
					},
					Documents: []BundleDocument{{ID: "d1", URI: "file:///a.pdf", SHA256: sha, Status: BundleDocumentStatusEmbedded, Path: pdfPath}},
				},
				want: ErrBundleLimitExceeded,
			},
		}
		for _, tc := range cases {
			err := ValidateBundleManifest(tc.m, opts)
			if tc.want == nil && err != nil {
				t.Fatalf("%s: unexpected error: %v", tc.name, err)
			}
			if tc.want != nil && !errors.Is(err, tc.want) {
				t.Fatalf("%s: err = %v, want %v", tc.name, err, tc.want)
			}
		}
	})

	// 2. Declared 512 MiB total plaintext boundary & boundary+1.
	t.Run("declared_total_plaintext_512MiB", func(t *testing.T) {
		// 256 MiB SQLite + 64 MiB snapshot + 11*16 MiB PDFs = 496 MiB payload.
		// Add a 12th PDF tuned to hit exact maxArchiveBytes (512 MiB - 512) vs +512.
		build := func(lastPDFBytes int64) BundleManifest {
			var arts []BundleArtifact
			var docs []BundleDocument
			arts = append(arts,
				BundleArtifact{Kind: BundleArtifactKindSnapshot, Path: BundleSnapshotPath, ByteLength: MaxBundleSnapshotBytes, SHA256: strings.Repeat("a", 64)},
				BundleArtifact{Kind: BundleArtifactKindSQLite, Path: BundleSQLitePath, ByteLength: MaxBundleSQLiteBytes, SHA256: strings.Repeat("b", 64)},
			)
			for i := 0; i < 12; i++ {
				h := fmt.Sprintf("%064x", i+1)
				p := "documents/" + h + ".pdf"
				sz := MaxBundlePDFBytes
				if i == 11 {
					sz = lastPDFBytes
				}
				arts = append(arts, BundleArtifact{Kind: BundleArtifactKindPDF, Path: p, ByteLength: sz, SHA256: h})
				docs = append(docs, BundleDocument{ID: fmt.Sprintf("d-%02d", i), URI: "file:///doc.pdf", SHA256: h, Status: BundleDocumentStatusEmbedded, Path: p})
			}
			slices.SortFunc(arts, func(a, b BundleArtifact) int { return strings.Compare(a.Path, b.Path) })
			return BundleManifest{
				Format: BundleFormatV1, AsOf: "2026-06-15", EngineVersion: "0.12.0", SQLiteIncluded: true,
				Artifacts: arts, Documents: docs,
			}
		}
		// Overhead for 14 artifacts + 2 zero blocks + 8-byte magic:
		// 8 + 1024 + 14*512 = 8200 bytes.
		// Fixed payloads: 256 MiB + 64 MiB + 11*16 MiB = 496 MiB = 520,093,696 bytes.
		// Remaining budget for 12th PDF padded body: 536,870,912 - 520,093,696 - 8200 = 16,769,016 -> floor to 512 = 16,768,512 bytes (16 MiB - 17*512).
		exactLastPDF := int64(16*1024*1024 - 17*512) // total = 536,870,408 <= 536,870,912
		if err := ValidateBundleManifest(build(exactLastPDF), opts); err != nil {
			t.Fatalf("at 512 MiB boundary: unexpected err: %v", err)
		}
		if err := ValidateBundleManifest(build(exactLastPDF+1), opts); !errors.Is(err, ErrBundleLimitExceeded) {
			t.Fatalf("over 512 MiB boundary: err = %v, want ErrBundleLimitExceeded", err)
		}
	})

	// 3. Manifest exact 1 MiB and 1 MiB + 1 streamed & decoded.
	t.Run("manifest_1MiB_boundary", func(t *testing.T) {
		snapBytes := []byte(`{"ok":true}`)
		base := BundleManifest{
			Format: BundleFormatV1, AsOf: "2026-06-15", EngineVersion: "0.12.0",
			Artifacts: []BundleArtifact{{Kind: BundleArtifactKindSnapshot, Path: BundleSnapshotPath, ByteLength: int64(len(snapBytes)), SHA256: sha256Hex(snapBytes)}},
			Documents: []BundleDocument{},
		}
		rawBase, err := EncodeBundleManifest(base, opts)
		if err != nil {
			t.Fatal(err)
		}
		// Pad with trailing ASCII spaces (valid JSON whitespace) to exact MaxBundleManifestBytes and +1.
		exact1MiB := append(append([]byte(nil), rawBase...), bytes.Repeat([]byte(" "), int(MaxBundleManifestBytes)-len(rawBase))...)
		if int64(len(exact1MiB)) != MaxBundleManifestBytes {
			t.Fatalf("len=%d", len(exact1MiB))
		}
		if _, err := DecodeBundleManifest(exact1MiB, opts); err != nil {
			t.Fatalf("DecodeBundleManifest(exact 1 MiB): %v", err)
		}
		over1MiB := append(append([]byte(nil), exact1MiB...), ' ')
		if _, err := DecodeBundleManifest(over1MiB, opts); !errors.Is(err, ErrBundleLimitExceeded) {
			t.Fatalf("DecodeBundleManifest(1 MiB + 1) err = %v, want ErrBundleLimitExceeded", err)
		}

		// Also verify USTAR reader accepts exact 1 MiB manifest and rejects 1 MiB + 1 header BEFORE reading/allocating!
		var exactEnc bytes.Buffer
		if err := encryptBundleStreamWithParams(ctx, &exactEnc, pass, exact1MiB, []BundleArchiveEntry{{
			Path: BundleSnapshotPath, Size: int64(len(snapBytes)), Body: bytes.NewReader(snapBytes),
		}}, params, defaultBundleLimits()); err != nil {
			t.Fatalf("encrypt exact 1 MiB manifest: %v", err)
		}
		if _, _, err := DecryptAndReadBundle(ctx, bytes.NewReader(exactEnc.Bytes()), pass, opts, nil); err != nil {
			t.Fatalf("decrypt exact 1 MiB manifest: %v", err)
		}

		overHdr, err := encodeUSTARHeader(BundleManifestPath, MaxBundleManifestBytes+1)
		if err != nil {
			t.Fatal(err)
		}
		// Supply only the 512-byte header (no 1 MiB body!) to prove limit fails BEFORE allocation/read.
		if _, _, err := ReadBundleArchive(ctx, bytes.NewReader(overHdr[:]), opts, nil); !errors.Is(err, ErrBundleLimitExceeded) {
			t.Fatalf("ReadBundleArchive(manifest header 1 MiB+1) err = %v, want ErrBundleLimitExceeded", err)
		}
	})

	// 4. Member count exact 1,024 (1 manifest + 1 snapshot + 1,022 PDFs) and 1,025 streamed end-to-end.
	t.Run("member_count_1024_boundary", func(t *testing.T) {
		buildMembers := func(pdfCount int) (BundleManifest, []BundleArchiveEntry) {
			snapBody := []byte(`{"ok":true}`)
			arts := make([]BundleArtifact, 0, 1+pdfCount)
			docs := make([]BundleDocument, 0, pdfCount)
			bodyByPath := make(map[string][]byte, 1+pdfCount)
			arts = append(arts, BundleArtifact{
				Kind: BundleArtifactKindSnapshot, Path: BundleSnapshotPath,
				ByteLength: int64(len(snapBody)), SHA256: sha256Hex(snapBody),
			})
			bodyByPath[BundleSnapshotPath] = snapBody
			for i := 0; i < pdfCount; i++ {
				b := []byte(fmt.Sprintf("%%PDF-1.4\n%%%04d\n", i))
				h := sha256Hex(b)
				p := "documents/" + h + ".pdf"
				arts = append(arts, BundleArtifact{Kind: BundleArtifactKindPDF, Path: p, ByteLength: int64(len(b)), SHA256: h})
				docs = append(docs, BundleDocument{ID: fmt.Sprintf("doc-%04d", i), URI: fmt.Sprintf("file:///d/%04d.pdf", i), SHA256: h, Status: BundleDocumentStatusEmbedded, Path: p})
				bodyByPath[p] = b
			}
			slices.SortFunc(arts, func(a, b BundleArtifact) int { return strings.Compare(a.Path, b.Path) })
			m := BundleManifest{
				Format: BundleFormatV1, AsOf: "2026-06-15", EngineVersion: "0.12.0",
				Artifacts: arts, Documents: docs,
			}
			entries := make([]BundleArchiveEntry, 0, len(arts))
			for _, a := range arts {
				b := bodyByPath[a.Path]
				entries = append(entries, BundleArchiveEntry{Path: a.Path, Size: int64(len(b)), Body: bytes.NewReader(b)})
			}
			return m, entries
		}

		// Exact 1,024 members (1 manifest + 1 snapshot + 1,022 PDFs).
		m1024, entries1024 := buildMembers(MaxBundleMembers - 2)
		raw1024, err := EncodeBundleManifest(m1024, opts)
		if err != nil {
			t.Fatalf("EncodeBundleManifest(1024): %v", err)
		}
		var enc1024 bytes.Buffer
		if err := encryptBundleStreamWithParams(ctx, &enc1024, pass, raw1024, entries1024, params, defaultBundleLimits()); err != nil {
			t.Fatalf("encrypt 1024 members: %v", err)
		}
		seen := 0
		if _, _, err := DecryptAndReadBundle(ctx, bytes.NewReader(enc1024.Bytes()), pass, opts, func(BundleArtifact, io.Reader) error {
			seen++
			return nil
		}); err != nil {
			t.Fatalf("decrypt 1024 members: %v", err)
		}
		if seen != MaxBundleMembers-1 {
			t.Fatalf("seen artifacts = %d, want %d", seen, MaxBundleMembers-1)
		}

		// 1,025 members (boundary + 1) rejected by manifest, writer, and archive reader.
		m1025, entries1025 := buildMembers(MaxBundleMembers - 1)
		if err := ValidateBundleManifest(m1025, opts); !errors.Is(err, ErrBundleLimitExceeded) {
			t.Fatalf("ValidateBundleManifest(1025) err = %v, want ErrBundleLimitExceeded", err)
		}
		if err := WriteBundleArchive(ctx, io.Discard, raw1024, entries1025); !errors.Is(err, ErrBundleLimitExceeded) {
			t.Fatalf("WriteBundleArchive(1025) err = %v, want ErrBundleLimitExceeded", err)
		}
		// Craft a stream with 1,024 valid members + 1 extra tar header (1,025th member) and verify reader returns ErrBundleLimitExceeded.
		var rawTar bytes.Buffer
		_, entries1024Again := buildMembers(MaxBundleMembers - 2)
		if err := WriteBundleArchive(ctx, &rawTar, raw1024, entries1024Again); err != nil {
			t.Fatal(err)
		}
		tarBytes := rawTar.Bytes()
		extraHdr, _ := encodeUSTARHeader("z-overflow.html", 1)
		overTar := append(append([]byte(nil), tarBytes[:len(tarBytes)-2*tarBlockSize]...), extraHdr[:]...)
		if _, _, err := ReadBundleArchive(ctx, bytes.NewReader(overTar), opts, nil); !errors.Is(err, ErrBundleLimitExceeded) {
			t.Fatalf("ReadBundleArchive(1025th member) err = %v, want ErrBundleLimitExceeded", err)
		}
	})

	// 5. Streaming 16 MiB HTML packet boundary & boundary+1 (O(64 KiB) RAM).
	t.Run("streamed_16MiB_html_boundary", func(t *testing.T) {
		snapBytes := []byte(`{"ok":true}`)
		htmlSHA := repeatByteSHA256('A', MaxBundlePacketBytes)
		m := BundleManifest{
			Format: BundleFormatV1, AsOf: "2026-06-15", EngineVersion: "0.12.0",
			Artifacts: []BundleArtifact{
				{Kind: BundleArtifactKindPacket, Path: BundleContinuityPacketPath, ByteLength: MaxBundlePacketBytes, SHA256: htmlSHA, PacketKind: "continuity", ViewScope: "executor"},
				{Kind: BundleArtifactKindSnapshot, Path: BundleSnapshotPath, ByteLength: int64(len(snapBytes)), SHA256: sha256Hex(snapBytes)},
			},
			Documents: []BundleDocument{},
		}
		rawM, err := EncodeBundleManifest(m, opts)
		if err != nil {
			t.Fatal(err)
		}
		// Stream straight through a temp file so RAM stays tiny.
		tmpFile := filepath.Join(t.TempDir(), "html16.bundle")
		f, err := os.Create(tmpFile)
		if err != nil {
			t.Fatal(err)
		}
		err = encryptBundleStreamWithParams(ctx, f, pass, rawM, []BundleArchiveEntry{
			{Path: BundleContinuityPacketPath, Size: MaxBundlePacketBytes, Body: &repeatByteReader{remaining: MaxBundlePacketBytes, b: 'A'}},
			{Path: BundleSnapshotPath, Size: int64(len(snapBytes)), Body: bytes.NewReader(snapBytes)},
		}, params, defaultBundleLimits())
		if closeErr := f.Close(); err == nil {
			err = closeErr
		}
		if err != nil {
			t.Fatalf("encrypt 16 MiB HTML: %v", err)
		}
		rf, err := os.Open(tmpFile)
		if err != nil {
			t.Fatal(err)
		}
		defer rf.Close()
		var gotHTMLBytes int64
		if _, _, err := DecryptAndReadBundle(ctx, rf, pass, opts, func(art BundleArtifact, body io.Reader) error {
			if art.Path == BundleContinuityPacketPath {
				n, err := io.Copy(io.Discard, body)
				gotHTMLBytes = n
				return err
			}
			return nil
		}); err != nil {
			t.Fatalf("decrypt 16 MiB HTML: %v", err)
		}
		if gotHTMLBytes != MaxBundlePacketBytes {
			t.Fatalf("streamed HTML bytes = %d, want %d", gotHTMLBytes, MaxBundlePacketBytes)
		}

		// Header claiming 16 MiB + 1 fails immediately before reading body.
		mHdr, _ := encodeUSTARHeader(BundleManifestPath, int64(len(rawM)))
		overHTMLHdr, _ := encodeUSTARHeader(BundleContinuityPacketPath, MaxBundlePacketBytes+1)
		var badStream bytes.Buffer
		badStream.Write(mHdr[:])
		badStream.Write(rawM)
		badStream.Write(tarZeroBlock[:tarPaddingLen(int64(len(rawM)))])
		badStream.Write(overHTMLHdr[:])
		if _, _, err := ReadBundleArchive(ctx, bytes.NewReader(badStream.Bytes()), opts, nil); !errors.Is(err, ErrBundleLimitExceeded) {
			t.Fatalf("ReadBundleArchive(HTML header 16 MiB+1) err = %v, want ErrBundleLimitExceeded", err)
		}
	})

	// 6. Streaming total authenticated plaintext enforcement (magic included) at exact boundary & boundary+1.
	t.Run("streamed_total_plaintext_enforcement", func(t *testing.T) {
		const testCap int64 = 16384 // includes 8-byte PLFIBND1 magic
		lim := defaultBundleLimits()
		lim.maxPlaintextBytes = testCap

		// Exact testCap bytes (8-byte PLFIBND1 + (testCap-8) payload) passes streaming decrypt.
		exactPayload := append(append([]byte(nil), bundleMagicV1[:]...), bytes.Repeat([]byte("Z"), int(testCap)-len(bundleMagicV1))...)
		var encExact bytes.Buffer
		if err := encryptStream(ctx, bytes.NewReader(exactPayload), &encExact, pass, fastTestCryptoParams(4096)); err != nil {
			t.Fatal(err)
		}
		outExact := &countingWriter{}
		if err := decryptBundleStreamWithLimits(ctx, bytes.NewReader(encExact.Bytes()), outExact, pass, lim); err != nil {
			t.Fatalf("decrypt exact maxPlaintext: %v", err)
		}
		if outExact.bytesWritten != testCap-int64(len(bundleMagicV1)) {
			t.Fatalf("exact decrypted bytes = %d, want %d", outExact.bytesWritten, testCap-int64(len(bundleMagicV1)))
		}

		// testCap + 1 byte fails closed with ErrBundleLimitExceeded during streaming before overflowing chunk is written.
		overPayload := append(append([]byte(nil), exactPayload...), '!')
		var encOver bytes.Buffer
		if err := encryptStream(ctx, bytes.NewReader(overPayload), &encOver, pass, fastTestCryptoParams(4096)); err != nil {
			t.Fatal(err)
		}
		outOver := &countingWriter{}
		if err := decryptBundleStreamWithLimits(ctx, bytes.NewReader(encOver.Bytes()), outOver, pass, lim); !errors.Is(err, ErrBundleLimitExceeded) {
			t.Fatalf("decrypt maxPlaintext+1 err = %v, want ErrBundleLimitExceeded", err)
		}
		if outOver.bytesWritten > testCap-int64(len(bundleMagicV1)) {
			t.Fatalf("wrote %d bytes exceeding cap %d", outOver.bytesWritten, testCap-int64(len(bundleMagicV1)))
		}

		// Also verify writer enforces maxPlaintextBytes on encrypt.
		snapBytes := []byte(`{"ok":true}`)
		m := BundleManifest{
			Format: BundleFormatV1, AsOf: "2026-06-15", EngineVersion: "0.12.0",
			Artifacts: []BundleArtifact{{Kind: BundleArtifactKindSnapshot, Path: BundleSnapshotPath, ByteLength: int64(len(snapBytes)), SHA256: sha256Hex(snapBytes)}},
			Documents: []BundleDocument{},
		}
		rawM, _ := EncodeBundleManifest(m, opts)
		// Total plaintext for rawM (<512) + snapBytes (<512) = 8 + 512 + 512 + 512 + 512 + 1024 = 3080 bytes.
		limExact := defaultBundleLimits()
		limExact.maxPlaintextBytes = 8 + 6*tarBlockSize
		var okBuf bytes.Buffer
		if err := encryptBundleStreamWithParams(ctx, &okBuf, pass, rawM, []BundleArchiveEntry{{Path: BundleSnapshotPath, Size: int64(len(snapBytes)), Body: bytes.NewReader(snapBytes)}}, fastTestCryptoParams(4096), limExact); err != nil {
			t.Fatalf("encrypt at exact archive plaintext bound: %v", err)
		}
		if _, _, err := decryptAndReadBundleWithLimits(ctx, bytes.NewReader(okBuf.Bytes()), pass, opts, nil, limExact); err != nil {
			t.Fatalf("decrypt at exact archive plaintext bound: %v", err)
		}
		limUnder := limExact
		limUnder.maxPlaintextBytes-- // 1 byte under
		if err := encryptBundleStreamWithParams(ctx, io.Discard, pass, rawM, []BundleArchiveEntry{{Path: BundleSnapshotPath, Size: int64(len(snapBytes)), Body: bytes.NewReader(snapBytes)}}, fastTestCryptoParams(4096), limUnder); !errors.Is(err, ErrBundleLimitExceeded) {
			t.Fatalf("encrypt 1 byte over plaintext bound err = %v, want ErrBundleLimitExceeded", err)
		}
		if _, _, err := decryptAndReadBundleWithLimits(ctx, bytes.NewReader(okBuf.Bytes()), pass, opts, nil, limUnder); !errors.Is(err, ErrBundleLimitExceeded) {
			t.Fatalf("decrypt 1 byte over plaintext bound err = %v, want ErrBundleLimitExceeded", err)
		}
	})

	// 7. Declared tar header > 64 MiB snapshot / 256 MiB SQLite / 16 MiB PDF rejected BEFORE body read.
	t.Run("tar_header_per_kind_over_limit_before_body_read", func(t *testing.T) {
		body16 := bytes.Repeat([]byte{'x'}, 16)
		sha := sha256Hex(body16)
		pdfPath := "documents/" + sha + ".pdf"
		cases := []struct {
			name    string
			m       BundleManifest
			badPath string
			badSize int64
		}{
			{
				name: "snapshot_header_over_64MiB",
				m: BundleManifest{
					Format: BundleFormatV1, AsOf: "2026-06-15", EngineVersion: "0.12.0",
					Artifacts: []BundleArtifact{{Kind: BundleArtifactKindSnapshot, Path: BundleSnapshotPath, ByteLength: 16, SHA256: sha}},
					Documents: []BundleDocument{},
				},
				badPath: BundleSnapshotPath,
				badSize: MaxBundleSnapshotBytes + 1,
			},
			{
				name: "sqlite_header_over_256MiB",
				m: BundleManifest{
					Format: BundleFormatV1, AsOf: "2026-06-15", EngineVersion: "0.12.0", SQLiteIncluded: true,
					Artifacts: []BundleArtifact{
						{Kind: BundleArtifactKindSnapshot, Path: BundleSnapshotPath, ByteLength: 16, SHA256: sha},
						{Kind: BundleArtifactKindSQLite, Path: BundleSQLitePath, ByteLength: 16, SHA256: sha},
					},
					Documents: []BundleDocument{},
				},
				badPath: BundleSQLitePath,
				badSize: MaxBundleSQLiteBytes + 1,
			},
			{
				name: "pdf_header_over_16MiB",
				m: BundleManifest{
					Format: BundleFormatV1, AsOf: "2026-06-15", EngineVersion: "0.12.0",
					Artifacts: []BundleArtifact{
						{Kind: BundleArtifactKindPDF, Path: pdfPath, ByteLength: 16, SHA256: sha},
						{Kind: BundleArtifactKindSnapshot, Path: BundleSnapshotPath, ByteLength: 16, SHA256: sha},
					},
					Documents: []BundleDocument{{ID: "d1", URI: "file:///a.pdf", SHA256: sha, Status: BundleDocumentStatusEmbedded, Path: pdfPath}},
				},
				badPath: pdfPath,
				badSize: MaxBundlePDFBytes + 1,
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				rawM, err := EncodeBundleManifest(tc.m, opts)
				if err != nil {
					t.Fatal(err)
				}
				var stream bytes.Buffer
				mHdr, _ := encodeUSTARHeader(BundleManifestPath, int64(len(rawM)))
				stream.Write(mHdr[:])
				stream.Write(rawM)
				stream.Write(tarZeroBlock[:tarPaddingLen(int64(len(rawM)))])

				for _, a := range tc.m.Artifacts {
					if a.Path == tc.badPath {
						badHdr, _ := encodeUSTARHeader(a.Path, tc.badSize)
						stream.Write(badHdr[:])
						break // intentionally write ZERO body bytes
					}
					body := bytes.Repeat([]byte{'x'}, int(a.ByteLength))
					aHdr, _ := encodeUSTARHeader(a.Path, a.ByteLength)
					stream.Write(aHdr[:])
					stream.Write(body)
					stream.Write(tarZeroBlock[:tarPaddingLen(a.ByteLength)])
				}

				if _, _, err := ReadBundleArchive(ctx, bytes.NewReader(stream.Bytes()), opts, nil); !errors.Is(err, ErrBundleLimitExceeded) {
					t.Fatalf("ReadBundleArchive(%s) err = %v, want ErrBundleLimitExceeded", tc.name, err)
				}
			})
		}
	})
}

func TestBundleManifestJSONSchemaWireFormat(t *testing.T) {
	// Verify exact JSON field names match FamilyContinuityBundle/v1 contract.
	m, raw, _, _ := makeSampleBundlePayload(t, true, true)
	var generic map[string]any
	if err := json.Unmarshal(raw, &generic); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"format", "asOf", "engineVersion", "sqliteIncluded", "artifacts", "documents"} {
		if _, ok := generic[key]; !ok {
			t.Fatalf("missing top-level JSON key %q in %s", key, raw)
		}
	}
	if generic["format"] != BundleFormatV1 || generic["asOf"] != m.AsOf || generic["engineVersion"] != m.EngineVersion || generic["sqliteIncluded"] != true {
		t.Fatalf("unexpected top-level values: %+v", generic)
	}
}
