//go:build !planfi_nosqlite

package continuity

import (
	"database/sql"
	"fmt"
	"path/filepath"
	"testing"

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
