package main

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/internal/storage"
)

func TestBackupAndRestoreHousehold(t *testing.T) {
	c := isolatedCLI(t)
	live := os.Getenv("PLANFI_DB")
	copyPath := filepath.Join(c.dir, "private snapshot #1.sqlite")
	raw := `{"data":{"models":[{"id":"base","name":"Sample","input":` + example(t) + `}],"snapshots":{"base":[]}}}`
	c.must("", "data", "migrate", c.write("browser-backup.json", raw))
	c.must("", "invest", "quote", "SAMPLE", "12.34")
	c.must(`{"as_of":"2024-01-01","cash_cents":10000}`, "budget", "set-starting-cash", "-")
	c.must(`{"month":"2024-01","actual_cash_cents":15000}`, "budget", "confirm-month-end", "-")
	c.must("", "invest", "use-budget-cash", "-month", "latest", "-link")
	curPlan := c.must("", "budget", "list-plan")
	curHistory := c.must(`{"month":"2024-01","after_sequence":0}`, "budget", "forecast-history", "-")
	curForecast := c.must("", "invest", "forecast", "@")

	// Hold a write transaction open so copying only the main database file
	// would miss committed WAL data or expose uncommitted edits.
	db, err := sql.Open("sqlite", live)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = db.Exec("PRAGMA journal_mode=WAL; PRAGMA wal_autocheckpoint=0; INSERT INTO quote(symbol,price_usd) VALUES('COMMITTED',23.45)"); err != nil {
		t.Fatal(err)
	}
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err = tx.Exec("INSERT INTO quote(symbol,price_usd) VALUES('PENDING',34.56)"); err != nil {
		t.Fatal(err)
	}
	parse := func(raw string) storage.Verification {
		t.Helper()
		var v storage.Verification
		if err := json.Unmarshal([]byte(raw), &v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	rawReceipt := c.must("", "data", "backup", copyPath)
	if strings.Contains(rawReceipt, `"encrypted"`) {
		t.Fatalf("plaintext backup unexpectedly included encrypted field: %s", rawReceipt)
	}
	receipt := parse(rawReceipt)
	if err = tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	rawCheck := c.must("", "data", "verify", copyPath)
	if strings.Contains(rawCheck, `"encrypted"`) {
		t.Fatalf("plaintext verify unexpectedly included encrypted field: %s", rawCheck)
	}
	check := parse(rawCheck)
	if !reflect.DeepEqual(receipt, check) || check.Records["quote"] != 2 || check.Records["plan_history"] != 2 || check.Records["browser_backup"] != 1 || check.Records["scenario"] != 1 || check.Path != copyPath {
		t.Fatal(check)
	}
	info, err := os.Stat(copyPath)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0600 {
		t.Errorf("backup mode %o", info.Mode().Perm())
	}
	copy, err := os.ReadFile(copyPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = c.call("", "data", "backup", copyPath); err == nil {
		t.Fatal("overwrote existing backup")
	}
	if got, err := os.ReadFile(copyPath); err != nil || !bytes.Equal(copy, got) {
		t.Fatal("backup changed", err)
	}
	t.Setenv("PLANFI_DB", copyPath)
	if got := c.must("", "budget", "list-plan"); got != curPlan {
		t.Fatal("budget revisions changed")
	}
	if got := c.must(`{"month":"2024-01","after_sequence":0}`, "budget", "forecast-history", "-"); got != curHistory {
		t.Fatal("budget history changed")
	}
	if got := c.must("", "invest", "use-budget-cash", "-status"); !strings.Contains(got, "$150.00") {
		t.Fatal(got)
	}
	if got := c.must("", "invest", "forecast", "@"); got != curForecast {
		t.Fatal("linked forecast changed")
	}
	if got := c.must("", "data", "original", fmt.Sprintf("%x", sha256.Sum256([]byte(raw)))); got != raw {
		t.Fatal("original changed")
	}
}

func TestInspectRejectsMissingOrInvalidBackup(t *testing.T) {
	c := isolatedCLI(t)
	missing := filepath.Join(c.dir, "does-not-exist.sqlite")
	for _, args := range [][]string{{"data", "verify", missing}, {"data", "-db", missing, "list"}, {"data", "-db", missing, "backup", filepath.Join(c.dir, "fresh.sqlite")}} {
		if _, err := c.call("", args...); err == nil {
			t.Fatal(args, "succeeded")
		}
		if _, err := os.Stat(missing); !os.IsNotExist(err) {
			t.Fatalf("inspection created a file: %v", err)
		}
	}
	wrong := c.write("not-planfi.sqlite", "not a database")
	if _, err := c.call("", "data", "verify", wrong); err == nil {
		t.Fatal("accepted non-database")
	}
	if _, err := c.call("", "data", "-db", wrong, "backup", missing); err == nil {
		t.Fatal("backed up non-database")
	}
	if _, err := os.Stat(missing); !os.IsNotExist(err) {
		t.Fatal(err)
	}
	dbPath := os.Getenv("PLANFI_DB")
	c.must("", "data", "migrate", c.write("p.json", example(t)))
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = db.Exec("PRAGMA foreign_keys=OFF; INSERT INTO scenario_assumption VALUES('missing','age','55')"); err != nil {
		t.Fatal(err)
	}
	if _, err = c.call("", "data", "verify", dbPath); err == nil {
		t.Fatal("missed broken foreign key")
	}
	if _, err = c.call("", "data", "backup", missing); err == nil {
		t.Fatal("published invalid backup")
	}
	if _, err := os.Stat(missing); !os.IsNotExist(err) {
		t.Fatal(err)
	}
}

func TestEncryptedBackupAndRestoreHousehold(t *testing.T) {
	c := isolatedCLI(t)
	live := os.Getenv("PLANFI_DB")
	encPath := filepath.Join(c.dir, "private encrypted #1.plfienc")
	restoredPath := filepath.Join(c.dir, "restored household #1.sqlite")
	passphrase := "UniqueHouseholdPassphrase!2026#91"

	raw := `{"data":{"models":[{"id":"base","name":"Sample","input":` + example(t) + `}],"snapshots":{"base":[]}}}`
	c.must("", "data", "migrate", c.write("browser-backup.json", raw))
	c.must("", "invest", "quote", "SAMPLE", "12.34")
	c.must(`{"as_of":"2024-01-01","cash_cents":10007}`, "budget", "set-starting-cash", "-")
	c.must(`{"month":"2024-01","actual_cash_cents":15007}`, "budget", "confirm-month-end", "-")
	c.must("", "invest", "use-budget-cash", "-month", "latest", "-link")
	curPlan := c.must("", "budget", "list-plan")
	curHistory := c.must(`{"month":"2024-01","after_sequence":0}`, "budget", "forecast-history", "-")
	curForecast := c.must("", "invest", "forecast", "@")

	// Open a WAL writer with both a committed row and an uncommitted row.
	db, err := sql.Open("sqlite", live)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = db.Exec("PRAGMA journal_mode=WAL; PRAGMA wal_autocheckpoint=0; INSERT INTO quote(symbol,price_usd) VALUES('COMMITTED',23.45)"); err != nil {
		t.Fatal(err)
	}
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err = tx.Exec("INSERT INTO quote(symbol,price_usd) VALUES('PENDING',34.56)"); err != nil {
		t.Fatal(err)
	}

	parse := func(rawJSON string) storage.Verification {
		t.Helper()
		var v storage.Verification
		if err := json.Unmarshal([]byte(rawJSON), &v); err != nil {
			t.Fatal(err)
		}
		return v
	}

	// Backup with -encrypt and -passphrase-stdin (with CRLF line ending).
	encOut := c.must(passphrase+"\r\n", "data", "backup", "-encrypt", "-passphrase-stdin", encPath)
	if strings.Contains(encOut, passphrase) {
		t.Fatal("backup output echoed passphrase")
	}
	receipt := parse(encOut)
	if err = tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	if !receipt.Encrypted || receipt.Path != encPath || receipt.Records["quote"] != 2 || receipt.Records["plan_history"] != 2 || receipt.Records["browser_backup"] != 1 || receipt.Records["scenario"] != 1 {
		t.Fatalf("unexpected encrypted backup receipt: %+v", receipt)
	}

	// Permissions and zero plaintext leakage in ciphertext.
	if runtime.GOOS != "windows" {
		info, err := os.Stat(encPath)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0600 {
			t.Fatalf("encrypted backup mode %o, want 0600", info.Mode().Perm())
		}
	}
	cipherBytes, err := os.ReadFile(encPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(cipherBytes, []byte("PLFIENC")) {
		t.Fatal("encrypted backup missing PLFIENC magic")
	}
	for _, secret := range []string{"SQLite format 3", "COMMITTED", "PENDING", "SAMPLE", passphrase} {
		if bytes.Contains(cipherBytes, []byte(secret)) {
			t.Fatalf("encrypted backup leaked plaintext token %q", secret)
		}
	}

	// data verify on encrypted backup returns actionable error directing to restore.
	if out, err := c.call("", "data", "verify", encPath); err == nil {
		t.Fatalf("verify accepted encrypted backup: %s", out)
	} else if !strings.Contains(err.Error(), "planfi data restore") {
		t.Fatalf("verify error missing restore guidance: %v", err)
	}

	// Restore via -passphrase-stdin.
	restoreOut := c.must(passphrase+"\n", "data", "restore", "-passphrase-stdin", encPath, restoredPath)
	if strings.Contains(restoreOut, passphrase) {
		t.Fatal("restore output echoed passphrase")
	}
	if strings.Contains(restoreOut, `"encrypted"`) {
		t.Fatalf("restore receipt unexpectedly included encrypted field: %s", restoreOut)
	}
	restoredReceipt := parse(restoreOut)
	verifiedReceipt := parse(c.must("", "data", "verify", restoredPath))
	if !reflect.DeepEqual(restoredReceipt, verifiedReceipt) || verifiedReceipt.Records["quote"] != 2 || verifiedReceipt.Path != restoredPath {
		t.Fatalf("restore/verify mismatch: %+v vs %+v", restoredReceipt, verifiedReceipt)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(restoredPath)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0600 {
			t.Fatalf("restored DB mode %o, want 0600", info.Mode().Perm())
		}
	}

	// Byte-for-byte parity across budget, invest, linked cash ($150.07), and originals.
	t.Setenv("PLANFI_DB", restoredPath)
	if got := c.must("", "budget", "list-plan"); got != curPlan {
		t.Fatal("budget revisions changed after encrypted restore")
	}
	if got := c.must(`{"month":"2024-01","after_sequence":0}`, "budget", "forecast-history", "-"); got != curHistory {
		t.Fatal("budget history changed after encrypted restore")
	}
	if got := c.must("", "invest", "use-budget-cash", "-status"); !strings.Contains(got, "$150.07") {
		t.Fatalf("linked cash missing $150.07: %s", got)
	}
	if got := c.must("", "invest", "forecast", "@"); got != curForecast {
		t.Fatal("linked forecast changed after encrypted restore")
	}
	if got := c.must("", "data", "original", fmt.Sprintf("%x", sha256.Sum256([]byte(raw)))); got != raw {
		t.Fatal("archived browser original changed after encrypted restore")
	}

	// Test --json mode plus -passphrase-file, -passphrase-env, and PLANFI_BACKUP_PASSPHRASE fallback.
	passFile := c.write("pass.txt", passphrase+"\n")
	encJSONPath := filepath.Join(c.dir, "json-backup.plfienc")
	encJSONOut := c.must("", "--json", "data", "-db", live, "backup", "-encrypt", "-passphrase-file", passFile, encJSONPath)
	if strings.Contains(encJSONOut, passphrase) {
		t.Fatal("--json backup echoed passphrase")
	}
	var envBackup struct {
		APIVersion int                  `json:"apiVersion"`
		OK         bool                 `json:"ok"`
		Result     storage.Verification `json:"result"`
	}
	if err := json.Unmarshal([]byte(encJSONOut), &envBackup); err != nil {
		t.Fatalf("decode --json backup: %v (%s)", err, encJSONOut)
	}
	if envBackup.APIVersion != 1 || !envBackup.OK || !envBackup.Result.Encrypted || envBackup.Result.Path != encJSONPath {
		t.Fatalf("unexpected --json backup envelope: %+v", envBackup)
	}

	// Restore via -passphrase-env in --json mode.
	t.Setenv("TEST_CUSTOM_BACKUP_PASS", passphrase)
	restoredEnvPath := filepath.Join(c.dir, "restored-env.sqlite")
	restoreJSONOut := c.must("", "--json", "data", "restore", "-passphrase-env", "TEST_CUSTOM_BACKUP_PASS", encJSONPath, restoredEnvPath)
	if strings.Contains(restoreJSONOut, passphrase) {
		t.Fatal("--json restore echoed passphrase")
	}
	var envRestore struct {
		APIVersion int                  `json:"apiVersion"`
		OK         bool                 `json:"ok"`
		Result     storage.Verification `json:"result"`
	}
	if err := json.Unmarshal([]byte(restoreJSONOut), &envRestore); err != nil {
		t.Fatalf("decode --json restore: %v (%s)", err, restoreJSONOut)
	}
	if envRestore.APIVersion != 1 || !envRestore.OK || envRestore.Result.Encrypted || envRestore.Result.Path != restoredEnvPath || envRestore.Result.Records["quote"] != 2 {
		t.Fatalf("unexpected --json restore envelope: %+v", envRestore)
	}

	// Backup & restore via PLANFI_BACKUP_PASSPHRASE fallback (no passphrase flag).
	t.Setenv("PLANFI_BACKUP_PASSPHRASE", passphrase)
	encFallbackPath := filepath.Join(c.dir, "fallback.plfienc")
	c.must("", "data", "-db", live, "backup", "-encrypt", encFallbackPath)
	restoredFallbackPath := filepath.Join(c.dir, "restored-fallback.sqlite")
	c.must("", "data", "restore", encFallbackPath, restoredFallbackPath)
	fbCheck := parse(c.must("", "data", "verify", restoredFallbackPath))
	if fbCheck.Records["quote"] != 2 {
		t.Fatalf("fallback restore quote count = %d, want 2", fbCheck.Records["quote"])
	}
}

func TestEncryptedBackupErrorAndSecurityCases(t *testing.T) {
	c := isolatedCLI(t)
	live := os.Getenv("PLANFI_DB")
	t.Setenv("PLANFI_BACKUP_PASSPHRASE", "")
	c.must("", "data", "migrate", c.write("p.json", example(t)))
	c.must("", "invest", "quote", "VTI", "250.05")

	pass := "SuperSecretPassphrase#RedactionCheck!"
	wrongPass := "WrongSecretPassphrase#RedactionCheck!"
	encPath := filepath.Join(c.dir, "valid.plfienc")
	c.must(pass+"\n", "data", "backup", "-encrypt", "-passphrase-stdin", encPath)
	encBytes, err := os.ReadFile(encPath)
	if err != nil {
		t.Fatal(err)
	}

	assertCleanFailure := func(t *testing.T, workDir, dest string, stdin string, secrets []string, args ...string) {
		t.Helper()
		out, err := c.call(stdin, args...)
		if err == nil {
			t.Fatalf("expected failure for %v, got output: %s", args, out)
		}
		for _, s := range secrets {
			if s != "" && (strings.Contains(out, s) || strings.Contains(err.Error(), s)) {
				t.Fatalf("command %v leaked secret in output/error", args)
			}
		}
		if dest != "" {
			if _, statErr := os.Lstat(dest); !os.IsNotExist(statErr) {
				t.Fatalf("failed command %v left destination behind: %s", args, dest)
			}
		}
		if workDir != "" {
			entries, readErr := os.ReadDir(workDir)
			if readErr != nil {
				t.Fatal(readErr)
			}
			for _, e := range entries {
				if strings.HasPrefix(e.Name(), ".planfi-backup-") || strings.HasPrefix(e.Name(), ".planfi-restore-") {
					t.Fatalf("failed command %v left staging dir behind: %s", args, e.Name())
				}
			}
		}
	}

	// Wrong passphrase on restore (plain and --json) with redaction + zero artifacts.
	wrongDir := filepath.Join(c.dir, "wrong-pass")
	if err := os.MkdirAll(wrongDir, 0700); err != nil {
		t.Fatal(err)
	}
	assertCleanFailure(t, wrongDir, filepath.Join(wrongDir, "out.sqlite"), wrongPass+"\n", []string{pass, wrongPass},
		"data", "restore", "-passphrase-stdin", encPath, filepath.Join(wrongDir, "out.sqlite"))
	assertCleanFailure(t, wrongDir, filepath.Join(wrongDir, "out-json.sqlite"), wrongPass+"\n", []string{pass, wrongPass},
		"--json", "data", "restore", "-passphrase-stdin", encPath, filepath.Join(wrongDir, "out-json.sqlite"))

	// 1-bit flips in header (offset 12 / time, offset 24 / salt), ciphertext payload, and GCM tag.
	tamperCases := []struct {
		name   string
		mutate func([]byte) []byte
	}{
		{"header_time", func(b []byte) []byte { b[15] ^= 0x01; return b }},
		{"header_salt", func(b []byte) []byte { b[24] ^= 0x01; return b }},
		{"ciphertext_payload", func(b []byte) []byte { b[48+5+16] ^= 0x01; return b }},
		{"gcm_tag", func(b []byte) []byte { b[len(b)-1] ^= 0x01; return b }},
		{"truncated_mid_chunk", func(b []byte) []byte { return b[:len(b)-20] }},
		{"truncated_missing_final_chunk", func(b []byte) []byte {
			chunk0End := 48 + 5 + 65536 + 16
			if len(b) <= chunk0End {
				return b[:48]
			}
			return b[:chunk0End]
		}},
		{"trailing_byte", func(b []byte) []byte { return append(b, 0x00) }},
	}
	for _, tc := range tamperCases {
		t.Run(tc.name, func(t *testing.T) {
			sub := filepath.Join(c.dir, "tamper-"+tc.name)
			if err := os.MkdirAll(sub, 0700); err != nil {
				t.Fatal(err)
			}
			badFile := filepath.Join(sub, "bad.plfienc")
			mutated := tc.mutate(append([]byte(nil), encBytes...))
			if err := os.WriteFile(badFile, mutated, 0600); err != nil {
				t.Fatal(err)
			}
			dest := filepath.Join(sub, "restored.sqlite")
			assertCleanFailure(t, sub, dest, pass+"\n", []string{pass},
				"data", "restore", "-passphrase-stdin", badFile, dest)
		})
	}

	// Plaintext SQLite file passed to restore.
	plainDir := filepath.Join(c.dir, "plain-to-restore")
	if err := os.MkdirAll(plainDir, 0700); err != nil {
		t.Fatal(err)
	}
	assertCleanFailure(t, plainDir, filepath.Join(plainDir, "out.sqlite"), pass+"\n", []string{pass},
		"data", "restore", "-passphrase-stdin", live, filepath.Join(plainDir, "out.sqlite"))

	// Existing destination file rejected without modification on both backup -encrypt and restore.
	existingDest := c.write("existing.dat", "keep-me-intact")
	if _, err := c.call(pass+"\n", "data", "backup", "-encrypt", "-passphrase-stdin", existingDest); err == nil {
		t.Fatal("backup -encrypt overwrote existing destination")
	}
	if _, err := c.call(pass+"\n", "data", "restore", "-passphrase-stdin", encPath, existingDest); err == nil {
		t.Fatal("restore overwrote existing destination")
	}
	if got, err := os.ReadFile(existingDest); err != nil || string(got) != "keep-me-intact" {
		t.Fatalf("existing destination modified: %q (%v)", got, err)
	}

	// Conflicting passphrase flags.
	t.Setenv("TEST_CONFLICT_PASS", pass)
	passFile := c.write("pf.txt", pass)
	assertCleanFailure(t, "", filepath.Join(c.dir, "c1.plfienc"), pass+"\n", []string{pass},
		"data", "backup", "-encrypt", "-passphrase-stdin", "-passphrase-env", "TEST_CONFLICT_PASS", filepath.Join(c.dir, "c1.plfienc"))
	assertCleanFailure(t, "", filepath.Join(c.dir, "c2.sqlite"), pass+"\n", []string{pass},
		"data", "restore", "-passphrase-file", passFile, "-passphrase-env", "TEST_CONFLICT_PASS", encPath, filepath.Join(c.dir, "c2.sqlite"))

	// Passphrase flags rejected without -encrypt.
	assertCleanFailure(t, "", filepath.Join(c.dir, "ne1.sqlite"), pass+"\n", []string{pass},
		"data", "backup", "-passphrase-stdin", filepath.Join(c.dir, "ne1.sqlite"))
	assertCleanFailure(t, "", filepath.Join(c.dir, "ne2.sqlite"), "", []string{pass},
		"data", "backup", "-passphrase-file", passFile, filepath.Join(c.dir, "ne2.sqlite"))
	assertCleanFailure(t, "", filepath.Join(c.dir, "ne3.sqlite"), "", []string{pass},
		"data", "backup", "-passphrase-env", "TEST_CONFLICT_PASS", filepath.Join(c.dir, "ne3.sqlite"))

	// Literal -passphrase CLI flag must not exist and must not echo value.
	assertCleanFailure(t, "", filepath.Join(c.dir, "lit1.plfienc"), "", []string{pass},
		"data", "backup", "-encrypt", "-passphrase", pass, filepath.Join(c.dir, "lit1.plfienc"))
	assertCleanFailure(t, "", filepath.Join(c.dir, "lit2.sqlite"), "", []string{pass},
		"data", "restore", "-passphrase", pass, encPath, filepath.Join(c.dir, "lit2.sqlite"))

	// Missing passphrase (no flag, empty PLANFI_BACKUP_PASSPHRASE).
	assertCleanFailure(t, "", filepath.Join(c.dir, "nopass.plfienc"), "", nil,
		"data", "backup", "-encrypt", filepath.Join(c.dir, "nopass.plfienc"))
	assertCleanFailure(t, "", filepath.Join(c.dir, "nopass.sqlite"), "", nil,
		"data", "restore", encPath, filepath.Join(c.dir, "nopass.sqlite"))

	// Empty passphrases (stdin, file, env).
	emptyFile := c.write("empty.txt", "\n")
	t.Setenv("TEST_EMPTY_PASS", "")
	assertCleanFailure(t, "", filepath.Join(c.dir, "e1.plfienc"), "\n", nil,
		"data", "backup", "-encrypt", "-passphrase-stdin", filepath.Join(c.dir, "e1.plfienc"))
	assertCleanFailure(t, "", filepath.Join(c.dir, "e2.plfienc"), "", nil,
		"data", "backup", "-encrypt", "-passphrase-file", emptyFile, filepath.Join(c.dir, "e2.plfienc"))
	assertCleanFailure(t, "", filepath.Join(c.dir, "e3.plfienc"), "", nil,
		"data", "backup", "-encrypt", "-passphrase-env", "TEST_EMPTY_PASS", filepath.Join(c.dir, "e3.plfienc"))

	// Oversized (>4096 bytes) passphrases (stdin, file, env).
	oversized := strings.Repeat("Z", storage.MaxPassphraseBytes+1)
	oversizedFile := c.write("oversized.txt", oversized)
	t.Setenv("TEST_OVERSIZED_PASS", oversized)
	assertCleanFailure(t, "", filepath.Join(c.dir, "o1.plfienc"), oversized+"\n", []string{oversized},
		"data", "backup", "-encrypt", "-passphrase-stdin", filepath.Join(c.dir, "o1.plfienc"))
	assertCleanFailure(t, "", filepath.Join(c.dir, "o2.plfienc"), "", []string{oversized},
		"data", "backup", "-encrypt", "-passphrase-file", oversizedFile, filepath.Join(c.dir, "o2.plfienc"))
	assertCleanFailure(t, "", filepath.Join(c.dir, "o3.plfienc"), "", []string{oversized},
		"data", "backup", "-encrypt", "-passphrase-env", "TEST_OVERSIZED_PASS", filepath.Join(c.dir, "o3.plfienc"))

	// Directory passed as -passphrase-file rejected.
	assertCleanFailure(t, "", filepath.Join(c.dir, "dirpass.plfienc"), "", nil,
		"data", "backup", "-encrypt", "-passphrase-file", c.dir, filepath.Join(c.dir, "dirpass.plfienc"))

	// data help documents encrypted backup and restore.
	help := c.must("", "data", "help")
	if !strings.Contains(help, "-encrypt") || !strings.Contains(help, "restore") {
		t.Fatalf("data help missing encrypted backup/restore documentation:\n%s", help)
	}
}
