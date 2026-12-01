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
	receipt := parse(c.must("", "data", "backup", copyPath))
	if err = tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	check := parse(c.must("", "data", "verify", copyPath))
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
