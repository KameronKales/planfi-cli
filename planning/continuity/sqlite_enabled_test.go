//go:build !planfi_nosqlite

package continuity

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/KameronKales/planfi-cli/planning"
	_ "modernc.org/sqlite"
)

func openRawSQLiteForTest(t *testing.T, path string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatalf("sql.Open(sqlite): %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func createLegacyBudgetSQLiteV0(t *testing.T, cashCents int64, asOf string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "legacy-v0.sqlite")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatalf("sql.Open(legacy): %v", err)
	}
	payload := fmt.Sprintf(`{"cash_cents":%d,"as_of":"%s"}`, cashCents, asOf)
	ddl := fmt.Sprintf(`
		CREATE TABLE plan(id TEXT PRIMARY KEY, revision TEXT NOT NULL, payload TEXT NOT NULL);
		CREATE TABLE history_start(singleton INTEGER PRIMARY KEY CHECK(singleton=1), since_ms INTEGER NOT NULL);
		CREATE TABLE plan_history(seq INTEGER PRIMARY KEY, at_ms INTEGER NOT NULL, actor TEXT NOT NULL DEFAULT 'unattributed', id TEXT NOT NULL, old_payload TEXT, new_payload TEXT);
		INSERT INTO history_start VALUES(1,123);
		INSERT INTO plan VALUES('@cash','rev-legacy-1','%s');
		INSERT INTO plan_history VALUES(1,567,'local','@cash',NULL,'%s');
		CREATE TRIGGER history_INSERT AFTER INSERT ON plan BEGIN INSERT INTO plan_history(at_ms,id,old_payload,new_payload) VALUES(1,NEW.id,NULL,NEW.payload); END;
		CREATE TRIGGER history_UPDATE AFTER UPDATE ON plan BEGIN INSERT INTO plan_history(at_ms,id,old_payload,new_payload) VALUES(1,NEW.id,OLD.payload,NEW.payload); END;
		CREATE TRIGGER history_DELETE AFTER DELETE ON plan BEGIN INSERT INTO plan_history(at_ms,id,old_payload,new_payload) VALUES(1,OLD.id,OLD.payload,NULL); END;
	`, payload, payload)
	if _, err := db.Exec(ddl); err != nil {
		_ = db.Close()
		t.Fatalf("seed legacy v0 sqlite: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close legacy v0 sqlite: %v", err)
	}
	return path
}

func readSQLiteUserVersion(t *testing.T, path string) int {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatalf("sql.Open: %v", err)
	}
	defer db.Close()
	var ver int
	if err := db.QueryRow("PRAGMA user_version").Scan(&ver); err != nil {
		t.Fatalf("PRAGMA user_version: %v", err)
	}
	return ver
}

func createLegacySQLiteV7(t *testing.T, cashCents int64, invCents int64) string {
	t.Helper()
	return createLegacySQLiteV7WithQuotePrice(t, cashCents, invCents, 285.5)
}

func createLegacySQLiteV7WithQuotePrice(t *testing.T, cashCents int64, invCents int64, quotePrice float64) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "legacy-v7.sqlite")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatalf("sql.Open(v7): %v", err)
	}
	for i := 1; i <= 7; i++ {
		sqlPath := filepath.Join("..", "..", "internal", "storage", fmt.Sprintf("%03d.sql", i))
		ddl, err := os.ReadFile(sqlPath)
		if err != nil {
			_ = db.Close()
			t.Fatalf("read migration %s: %v", sqlPath, err)
		}
		if _, err := db.Exec(string(ddl)); err != nil {
			_ = db.Close()
			t.Fatalf("apply migration %d: %v", i, err)
		}
	}
	if _, err := db.Exec(fmt.Sprintf("PRAGMA application_id = %d; PRAGMA user_version = 7;", 0x504c4649)); err != nil {
		_ = db.Close()
		t.Fatalf("set v7 pragmas: %v", err)
	}
	cashPayload := fmt.Sprintf(`{"cash_cents":%d,"as_of":"2026-05-01"}`, cashCents)
	invRaw, err := json.Marshal(planning.InvestmentAccount{
		ID:          "acct-v7",
		Name:        "Legacy V7 Brokerage",
		Owners:      []string{"Alice"},
		Institution: "Vanguard",
		Kind:        "brokerage",
		AsOf:        "2026-06-15",
		Balance:     planning.KnownBalance(planning.USDFromCents(invCents)),
	})
	if err != nil {
		_ = db.Close()
		t.Fatalf("marshal v7 investment account: %v", err)
	}
	invJSON := string(invRaw)
	seedStmts := []struct {
		query string
		args  []any
	}{
		{"UPDATE history_start SET since_ms = ? WHERE singleton = 1", []any{int64(1700000000000)}},
		{"INSERT INTO plan(id, revision, payload) VALUES('@cash', 'rev-v7-1', ?)", []any{cashPayload}},
		{"INSERT INTO investment_account(id, revision, account_json) VALUES('acct-v7', 2, ?)", []any{invJSON}},
		{"INSERT INTO quote(symbol, price_usd, as_of, source) VALUES('VTI', ?, '2026-06-15T16:00:00Z', 'test')", []any{quotePrice}},
	}
	for _, stmt := range seedStmts {
		if _, err := db.Exec(stmt.query, stmt.args...); err != nil {
			_ = db.Close()
			t.Fatalf("seed v7 sqlite (%s): %v", stmt.query, err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close v7 sqlite: %v", err)
	}
	if ver := readSQLiteUserVersion(t, path); ver != 7 {
		t.Fatalf("seeded v7 sqlite user_version = %d, want 7", ver)
	}
	return path
}

func createCleanWALSQLite(t *testing.T, dbPath string) []byte {
	t.Helper()
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("sql.Open(wal): %v", err)
	}
	var mode string
	if err := db.QueryRow("PRAGMA journal_mode = WAL").Scan(&mode); err != nil {
		_ = db.Close()
		t.Fatalf("PRAGMA journal_mode=WAL: %v", err)
	}
	if mode != "wal" {
		_ = db.Close()
		t.Fatalf("journal_mode = %q, want wal", mode)
	}
	if _, err := db.Exec("PRAGMA wal_checkpoint(TRUNCATE)"); err != nil {
		_ = db.Close()
		t.Fatalf("PRAGMA wal_checkpoint(TRUNCATE): %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close wal sqlite: %v", err)
	}
	raw, err := os.ReadFile(dbPath)
	if err != nil {
		t.Fatalf("read wal sqlite: %v", err)
	}
	if len(raw) < 20 || raw[18] != 2 || raw[19] != 2 {
		t.Fatalf("expected WAL header format bytes (2, 2), got (%d, %d)", raw[18], raw[19])
	}
	return raw
}

func setSQLiteHistoryStart(t *testing.T, dbPath string, sinceMs int64) {
	t.Helper()
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("sql.Open(set history_start): %v", err)
	}
	if _, err := db.Exec("INSERT INTO history_start(singleton, since_ms) VALUES(1, ?) ON CONFLICT(singleton) DO UPDATE SET since_ms=excluded.since_ms", sinceMs); err != nil {
		_ = db.Close()
		t.Fatalf("update history_start: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close sqlite after history_start update: %v", err)
	}
}
