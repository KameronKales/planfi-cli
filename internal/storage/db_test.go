package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestUpgradeLegacyThenVersionOne(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("AppData", dir)
	t.Setenv("PLANFI_DB", "")
	base, err := os.UserConfigDir()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(base, "budget", "budget.sqlite")
	if err = os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	legacy := `CREATE TABLE plan(id TEXT PRIMARY KEY, revision TEXT NOT NULL, payload TEXT NOT NULL);
	CREATE TABLE history_start(singleton INTEGER PRIMARY KEY CHECK(singleton=1), since_ms INTEGER NOT NULL);
	CREATE TABLE plan_history(seq INTEGER PRIMARY KEY, at_ms INTEGER NOT NULL, actor TEXT NOT NULL DEFAULT 'unattributed', id TEXT NOT NULL, old_payload TEXT, new_payload TEXT);
	INSERT INTO history_start VALUES(1,123);
	INSERT INTO plan VALUES('@cash','revision-a','{"cash_cents":100,"as_of":"2024-01-01"}');
	INSERT INTO plan_history VALUES(17,567,'local','@cash',NULL,'{"cash_cents":100,"as_of":"2024-01-01"}');`
	for _, op := range []struct{ name, id, old, new string }{{"INSERT", "NEW.id", "NULL", "NEW.payload"}, {"UPDATE", "NEW.id", "OLD.payload", "NEW.payload"}, {"DELETE", "OLD.id", "OLD.payload", "NULL"}} {
		legacy += fmt.Sprintf("CREATE TRIGGER history_%s AFTER %s ON plan BEGIN INSERT INTO plan_history(at_ms,id,old_payload,new_payload) VALUES(1,%s,%s,%s); END;", op.name, op.name, op.id, op.old, op.new)
	}
	if _, err = db.Exec(legacy); err != nil {
		t.Fatal(err)
	}
	db.Close()
	if resolved, err := Path(""); err != nil || resolved != path {
		t.Fatal(resolved, err, runtime.GOOS)
	}
	db, err = Open(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	var revision, who string
	var seq, since, rows int
	if err = db.QueryRow("SELECT revision,seq,actor,since_ms,(SELECT count(*) FROM plan_history) FROM plan,plan_history,history_start").Scan(&revision, &seq, &who, &since, &rows); err != nil || revision != "revision-a" || seq != 17 || who != "local" || since != 123 || rows != 1 {
		t.Fatal(revision, seq, who, since, rows, err)
	}
	// Simulate a database created by the first migration, then reopen it.
	if _, err = db.Exec("DROP TABLE brokerage_statement; DROP TABLE account_transfer; DROP TABLE household_review; DROP TABLE review_dataset; DROP TABLE reference_data; ALTER TABLE quote DROP COLUMN as_of; ALTER TABLE quote DROP COLUMN source; ALTER TABLE scenario DROP COLUMN budget_cash_source; PRAGMA user_version=1"); err != nil {
		t.Fatal(err)
	}
	db.Close()
	db, err = Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var version int
	if err = db.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version != Version {
		t.Fatal(version, err)
	}
	if _, err = db.Exec("SELECT budget_cash_source FROM scenario"); err != nil {
		t.Fatal(err)
	}
}

func TestRefuseForeignAndFutureDatabase(t *testing.T) {
	for _, stmt := range []string{"CREATE TABLE unrelated(id)", fmt.Sprintf("PRAGMA application_id=%d; PRAGMA user_version=99", applicationID), "PRAGMA application_id=12345"} {
		path := filepath.Join(t.TempDir(), "other.sqlite")
		db, err := sql.Open("sqlite", path)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = db.Exec(stmt); err != nil {
			t.Fatal(err)
		}
		if opened, err := Open(context.Background(), path); err == nil {
			opened.Close()
			t.Fatal("accepted", stmt)
		}
		var name string
		if err = db.QueryRow("SELECT name FROM sqlite_schema WHERE name='scenario'").Scan(&name); !errors.Is(err, sql.ErrNoRows) {
			t.Fatal("modified foreign db", err)
		}
		db.Close()
	}
}
