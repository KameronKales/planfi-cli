package storage

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func fastTestCryptoParams(chunkSize uint32) cryptoParams {
	return cryptoParams{
		threads:   1,
		time:      1,
		memoryKiB: 1024,
		chunkSize: chunkSize,
	}
}

func TestEncryptedBackupStreamRoundTripAndBoundaries(t *testing.T) {
	ctx := context.Background()
	pass := []byte("correct-horse-battery-staple-99!")
	params := fastTestCryptoParams(4096)

	sizes := []int{0, 1, 17, 4095, 4096, 4097, 8192, 10000}
	for _, size := range sizes {
		plain := make([]byte, size)
		for i := range plain {
			plain[i] = byte((i*31 + 7) & 0xff)
		}

		var enc1, enc2 bytes.Buffer
		if err := encryptStream(ctx, bytes.NewReader(plain), &enc1, pass, params); err != nil {
			t.Fatalf("encrypt size=%d: %v", size, err)
		}
		if err := encryptStream(ctx, bytes.NewReader(plain), &enc2, pass, params); err != nil {
			t.Fatalf("encrypt second size=%d: %v", size, err)
		}

		raw1 := enc1.Bytes()
		raw2 := enc2.Bytes()
		if len(raw1) < encryptedHeaderSize+encryptedFrameHeaderSize+encryptedGCMTagSize {
			t.Fatalf("ciphertext too short for size=%d: %d", size, len(raw1))
		}
		// Header invariants.
		if !bytes.Equal(raw1[0:7], []byte("PLFIENC")) {
			t.Fatalf("bad magic: %q", raw1[0:7])
		}
		if raw1[7] != 0x01 || raw1[8] != 0x01 || raw1[9] != 0x01 || raw1[10] != 1 || raw1[11] != 0x00 {
			t.Fatalf("unexpected header metadata: %x", raw1[7:12])
		}
		if got := binary.BigEndian.Uint32(raw1[12:16]); got != 1 {
			t.Fatalf("time=%d, want 1", got)
		}
		if got := binary.BigEndian.Uint32(raw1[16:20]); got != 1024 {
			t.Fatalf("memoryKiB=%d, want 1024", got)
		}
		if got := binary.BigEndian.Uint32(raw1[20:24]); got != 4096 {
			t.Fatalf("chunkSize=%d, want 4096", got)
		}
		if bytes.Equal(raw1[24:40], raw2[24:40]) {
			t.Fatalf("salt reused for size=%d", size)
		}
		if bytes.Equal(raw1[40:48], raw2[40:48]) {
			t.Fatalf("nonce prefix reused for size=%d", size)
		}

		var dec bytes.Buffer
		if err := decryptStream(ctx, bytes.NewReader(raw1), &dec, pass); err != nil {
			t.Fatalf("decrypt size=%d: %v", size, err)
		}
		if !bytes.Equal(dec.Bytes(), plain) {
			t.Fatalf("round-trip mismatch for size=%d", size)
		}
	}

	// Verify default RFC 9106 Argon2id parameters (t=3, m=65536 KiB, p=4, chunk=65536).
	defaultPlain := []byte("PlanFi default params verification payload")
	var defaultEnc, defaultDec bytes.Buffer
	if err := encryptStream(ctx, bytes.NewReader(defaultPlain), &defaultEnc, pass, defaultCryptoParams()); err != nil {
		t.Fatalf("default params encrypt: %v", err)
	}
	hdr := defaultEnc.Bytes()[:encryptedHeaderSize]
	if hdr[10] != 4 || binary.BigEndian.Uint32(hdr[12:16]) != 3 || binary.BigEndian.Uint32(hdr[16:20]) != 65536 || binary.BigEndian.Uint32(hdr[20:24]) != 65536 {
		t.Fatalf("unexpected default header params: %x", hdr[10:24])
	}
	if err := decryptStream(ctx, bytes.NewReader(defaultEnc.Bytes()), &defaultDec, pass); err != nil {
		t.Fatalf("default params decrypt: %v", err)
	}
	if !bytes.Equal(defaultDec.Bytes(), defaultPlain) {
		t.Fatal("default params round-trip mismatch")
	}
}

func TestEncryptedBackupStreamTamperAndBounds(t *testing.T) {
	ctx := context.Background()
	pass := []byte("super-secret-passphrase-12345")
	params := fastTestCryptoParams(4096)

	// 2 chunks: 4096 intermediate + 100 final.
	plain := bytes.Repeat([]byte("A1B2C3D4"), 525) // 4200 bytes
	var encBuf bytes.Buffer
	if err := encryptStream(ctx, bytes.NewReader(plain), &encBuf, pass, params); err != nil {
		t.Fatal(err)
	}
	valid := encBuf.Bytes()

	// Wrong passphrase.
	if err := decryptStream(ctx, bytes.NewReader(valid), &bytes.Buffer{}, []byte("wrong-passphrase")); err == nil {
		t.Fatal("accepted wrong passphrase")
	} else if strings.Contains(err.Error(), "wrong-passphrase") || strings.Contains(err.Error(), string(pass)) {
		t.Fatalf("error leaked passphrase: %v", err)
	}

	// Empty and oversized passphrases.
	if err := encryptStream(ctx, bytes.NewReader(plain), &bytes.Buffer{}, nil, params); err == nil {
		t.Fatal("accepted empty passphrase on encrypt")
	}
	if err := decryptStream(ctx, bytes.NewReader(valid), &bytes.Buffer{}, nil); err == nil {
		t.Fatal("accepted empty passphrase on decrypt")
	}
	oversized := bytes.Repeat([]byte("x"), MaxPassphraseBytes+1)
	if err := encryptStream(ctx, bytes.NewReader(plain), &bytes.Buffer{}, oversized, params); err == nil {
		t.Fatal("accepted oversized passphrase on encrypt")
	}
	if err := decryptStream(ctx, bytes.NewReader(valid), &bytes.Buffer{}, oversized); err == nil {
		t.Fatal("accepted oversized passphrase on decrypt")
	}

	// 1-bit flips across header, salt, nonce, ciphertext, and GCM tag.
	tamperOffsets := []struct {
		name   string
		offset int
		bit    byte
	}{
		{"magic", 0, 0x01},
		{"version", 7, 0x01},
		{"kdf_id", 8, 0x01},
		{"aead_id", 9, 0x01},
		{"threads_within_bounds", 10, 0x02}, // 1 -> 3 (still within [1,32], caught by AAD+KDF)
		{"reserved", 11, 0x01},
		{"time_within_bounds", 15, 0x02}, // 1 -> 3 (still within [1,64], caught by AAD+KDF)
		{"memory_within_bounds", 18, 0x04},
		{"chunk_size_within_bounds", 22, 0x20},
		{"salt", 24, 0x01},
		{"nonce_prefix", 40, 0x80},
		{"frame_flags", encryptedHeaderSize + 4, 0x01},
		{"ciphertext_chunk0", encryptedHeaderSize + encryptedFrameHeaderSize + 10, 0x01},
		{"tag_chunk0", encryptedHeaderSize + encryptedFrameHeaderSize + 4096 + 8, 0x01},
		{"tag_final", len(valid) - 1, 0x01},
	}
	for _, tc := range tamperOffsets {
		t.Run("flip_"+tc.name, func(t *testing.T) {
			corrupted := append([]byte(nil), valid...)
			corrupted[tc.offset] ^= tc.bit
			if err := decryptStream(ctx, bytes.NewReader(corrupted), &bytes.Buffer{}, pass); err == nil {
				t.Fatalf("accepted tampered stream (%s at offset %d)", tc.name, tc.offset)
			}
		})
	}

	// KDF & chunkSize out-of-bounds DoS guards (must fail before Argon2id runs).
	oobCases := []struct {
		name   string
		mutate func([]byte)
	}{
		{"threads_0", func(b []byte) { b[10] = 0 }},
		{"threads_33", func(b []byte) { b[10] = 33 }},
		{"time_0", func(b []byte) { binary.BigEndian.PutUint32(b[12:16], 0) }},
		{"time_65", func(b []byte) { binary.BigEndian.PutUint32(b[12:16], 65) }},
		{"memory_1023", func(b []byte) { binary.BigEndian.PutUint32(b[16:20], 1023) }},
		{"memory_dos_maxuint32", func(b []byte) { binary.BigEndian.PutUint32(b[16:20], 0xffffffff) }},
		{"chunk_4095", func(b []byte) { binary.BigEndian.PutUint32(b[20:24], 4095) }},
		{"chunk_too_large", func(b []byte) { binary.BigEndian.PutUint32(b[20:24], 4194305) }},
	}
	for _, tc := range oobCases {
		t.Run("oob_"+tc.name, func(t *testing.T) {
			corrupted := append([]byte(nil), valid...)
			tc.mutate(corrupted)
			if err := decryptStream(ctx, bytes.NewReader(corrupted), &bytes.Buffer{}, pass); err == nil {
				t.Fatalf("accepted out-of-bounds header (%s)", tc.name)
			}
		})
	}

	// Truncated header.
	if err := decryptStream(ctx, bytes.NewReader(valid[:20]), &bytes.Buffer{}, pass); err == nil {
		t.Fatal("accepted truncated header")
	}

	// Truncated stream (drop final chunk after chunk 0).
	chunk0End := encryptedHeaderSize + encryptedFrameHeaderSize + 4096 + encryptedGCMTagSize
	if err := decryptStream(ctx, bytes.NewReader(valid[:chunk0End]), &bytes.Buffer{}, pass); err == nil {
		t.Fatal("accepted truncated stream missing final chunk")
	}

	// Truncated mid-chunk.
	if err := decryptStream(ctx, bytes.NewReader(valid[:len(valid)-5]), &bytes.Buffer{}, pass); err == nil {
		t.Fatal("accepted truncated final chunk")
	}

	// Trailing byte after final chunk.
	withTrailing := append(append([]byte(nil), valid...), 0x00)
	if err := decryptStream(ctx, bytes.NewReader(withTrailing), &bytes.Buffer{}, pass); err == nil {
		t.Fatal("accepted trailing byte after final chunk")
	}

	// Chunk reordering / swapping (swap chunk 0 and chunk 1 frames).
	chunk0Frame := valid[encryptedHeaderSize:chunk0End]
	chunk1Frame := valid[chunk0End:]
	var swapped []byte
	swapped = append(swapped, valid[:encryptedHeaderSize]...)
	swapped = append(swapped, chunk1Frame...)
	swapped = append(swapped, chunk0Frame...)
	if err := decryptStream(ctx, bytes.NewReader(swapped), &bytes.Buffer{}, pass); err == nil {
		t.Fatal("accepted reordered chunks")
	}

	// Invalid chunk flag (0x02).
	badFlag := append([]byte(nil), valid...)
	badFlag[encryptedHeaderSize+4] = 0x02
	if err := decryptStream(ctx, bytes.NewReader(badFlag), &bytes.Buffer{}, pass); err == nil {
		t.Fatal("accepted invalid chunk flag")
	}
}

func TestEncryptedBackupAndRestoreStorage(t *testing.T) {
	if !sqliteEnabled {
		t.Skip("SQLite disabled")
	}
	ctx := context.Background()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "household.sqlite")
	db, err := Open(ctx, dbPath)
	if err != nil {
		t.Fatal(err)
	}
	const sentinelSymbol = "PLANFI-BACKUP-CRYPTO-SENTINEL-2026"
	if _, err := db.ExecContext(ctx, "INSERT INTO quote(symbol, price_usd) VALUES(?, 281.45)", sentinelSymbol); err != nil {
		db.Close()
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	// Plaintext backup must omit "encrypted" from JSON wire output.
	plainPath := filepath.Join(dir, "plain.sqlite")
	plainReceipt, err := Backup(ctx, dbPath, plainPath)
	if err != nil {
		t.Fatalf("plaintext backup: %v", err)
	}
	plainJSON, err := json.Marshal(plainReceipt)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(plainJSON), `"encrypted"`) {
		t.Fatalf("plaintext receipt unexpectedly included encrypted field: %s", plainJSON)
	}

	// Encrypted backup + restore round-trip.
	pass := []byte("household-backup-pass-2026!")
	encPath := filepath.Join(dir, "household.plfienc")
	encReceipt, err := BackupEncrypted(ctx, dbPath, encPath, pass)
	if err != nil {
		t.Fatalf("encrypted backup: %v", err)
	}
	if !encReceipt.Encrypted || encReceipt.Path != encPath || encReceipt.SchemaVersion != Version || encReceipt.Records["quote"] != 1 {
		t.Fatalf("unexpected encrypted receipt: %+v", encReceipt)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(encPath)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0600 {
			t.Fatalf("encrypted backup mode = %o, want 0600", info.Mode().Perm())
		}
	}
	encBytes, err := os.ReadFile(encPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(encBytes, []byte("PLFIENC")) {
		t.Fatal("missing PLFIENC header")
	}
	if bytes.Contains(encBytes, []byte("SQLite format 3")) || bytes.Contains(encBytes, []byte(sentinelSymbol)) {
		t.Fatal("encrypted backup leaked plaintext SQLite header or symbol")
	}

	// Inspect / Verify must detect PLFIENC and point to planfi data restore.
	if _, err := Verify(ctx, encPath); err == nil || !strings.Contains(err.Error(), "planfi data restore") {
		t.Fatalf("Verify on encrypted backup = %v, want actionable restore guidance", err)
	}

	// Non-overwrite check on BackupEncrypted.
	if _, err := BackupEncrypted(ctx, dbPath, encPath, pass); err == nil {
		t.Fatal("BackupEncrypted overwrote existing destination")
	}

	// RestoreEncrypted round-trip.
	restoredPath := filepath.Join(dir, "restored.sqlite")
	restoredReceipt, err := RestoreEncrypted(ctx, encPath, restoredPath, pass)
	if err != nil {
		t.Fatalf("restore encrypted: %v", err)
	}
	if restoredReceipt.Encrypted || restoredReceipt.Path != restoredPath || restoredReceipt.Records["quote"] != 1 {
		t.Fatalf("unexpected restore receipt: %+v", restoredReceipt)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(restoredPath)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0600 {
			t.Fatalf("restored DB mode = %o, want 0600", info.Mode().Perm())
		}
	}

	// Non-overwrite check on RestoreEncrypted.
	if _, err := RestoreEncrypted(ctx, encPath, restoredPath, pass); err == nil {
		t.Fatal("RestoreEncrypted overwrote existing destination")
	}

	// URL rejections.
	if _, err := BackupEncrypted(ctx, dbPath, "postgres://user@localhost/db", pass); err == nil {
		t.Fatal("BackupEncrypted accepted URL destination")
	}
	if _, err := RestoreEncrypted(ctx, "postgres://user@localhost/db", filepath.Join(dir, "u1.sqlite"), pass); err == nil {
		t.Fatal("RestoreEncrypted accepted URL source")
	}
	if _, err := RestoreEncrypted(ctx, encPath, "postgres://user@localhost/db", pass); err == nil {
		t.Fatal("RestoreEncrypted accepted URL destination")
	}

	// Valid PLFIENC envelope wrapping non-SQLite plaintext must fail Verify and leave zero artifacts.
	badInnerDir := filepath.Join(dir, "bad-inner")
	if err := os.MkdirAll(badInnerDir, 0700); err != nil {
		t.Fatal(err)
	}
	badEnc := filepath.Join(badInnerDir, "not-sqlite.plfienc")
	var badBuf bytes.Buffer
	if err := encryptStream(ctx, strings.NewReader("definitely not a sqlite database"), &badBuf, pass, fastTestCryptoParams(4096)); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(badEnc, badBuf.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	badOut := filepath.Join(badInnerDir, "out.sqlite")
	if _, err := RestoreEncrypted(ctx, badEnc, badOut, pass); err == nil {
		t.Fatal("RestoreEncrypted accepted non-SQLite payload")
	}
	assertNoStagingOrDest(t, badInnerDir, badOut)

	// Plaintext SQLite passed to RestoreEncrypted fails cleanly with zero artifacts.
	plainOutDir := filepath.Join(dir, "plain-fail")
	if err := os.MkdirAll(plainOutDir, 0700); err != nil {
		t.Fatal(err)
	}
	plainOut := filepath.Join(plainOutDir, "out.sqlite")
	if _, err := RestoreEncrypted(ctx, plainPath, plainOut, pass); err == nil {
		t.Fatal("RestoreEncrypted accepted plaintext SQLite file")
	}
	assertNoStagingOrDest(t, plainOutDir, plainOut)
}

func assertNoStagingOrDest(t *testing.T, dir, dest string) {
	t.Helper()
	if _, err := os.Lstat(dest); !os.IsNotExist(err) {
		t.Fatalf("unexpected destination artifact left behind: %s (%v)", dest, err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".planfi-backup-") || strings.HasPrefix(e.Name(), ".planfi-restore-") {
			t.Fatalf("unexpected staging directory left behind: %s", e.Name())
		}
	}
}
