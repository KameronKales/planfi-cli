// Package storage owns the on-disk model shared by both PlanFi apps.
package storage

import (
	"context"
	"database/sql"
	_ "embed"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

//go:embed 001.sql
var schemaV1 string

//go:embed 002.sql
var schemaV2 string

//go:embed 003.sql
var schemaV3 string

//go:embed 004.sql
var schemaV4 string

//go:embed 005.sql
var schemaV5 string

//go:embed 006.sql
var schemaV6 string

//go:embed 007.sql
var schemaV7 string

//go:embed 008.sql
var schemaV8 string

//go:embed 009.sql
var schemaV9 string

//go:embed 010.sql
var schemaV10 string

//go:embed 011.sql
var schemaV11 string

//go:embed 012.sql
var schemaV12 string

//go:embed 013.sql
var schemaV13 string

//go:embed 014.sql
var schemaV14 string

//go:embed 015.sql
var schemaV15 string

//go:embed 016.sql
var schemaV16 string

//go:embed 017.sql
var schemaV17 string

//go:embed 018.sql
var schemaV18 string

//go:embed 019.sql
var schemaV19 string

//go:embed 020.sql
var schemaV20 string

//go:embed 021.sql
var schemaV21 string

//go:embed 022.sql
var schemaV22 string

//go:embed 023.sql
var schemaV23 string

//go:embed 024.sql
var schemaV24 string

//go:embed 025.sql
var schemaV25 string

//go:embed 026.sql
var schemaV26 string

//go:embed 027.sql
var schemaV27 string

var migrations = [...]string{schemaV1, schemaV2, schemaV3, schemaV4, schemaV5, schemaV6, schemaV7, schemaV8, schemaV9, schemaV10, schemaV11, schemaV12, schemaV13, schemaV14, schemaV15, schemaV16, schemaV17, schemaV18, schemaV19, schemaV20, schemaV21, schemaV22, schemaV23, schemaV24, schemaV25, schemaV26, schemaV27}

var errNoSQLite = errors.New("this build omits SQLite; select a registered household store or use the standard binary for SQLite files")

const applicationID = 0x504c4649 // PLFI
const Version = len(migrations)

func Path(path string) (string, error) {
	if path == "" {
		path = os.Getenv("PLANFI_DB")
	}
	if Scheme(path) != "" {
		return path, nil
	}
	if path != "" {
		return filepath.Abs(path)
	}
	base, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	old := filepath.Join(base, "budget", "budget.sqlite")
	current := filepath.Join(base, "planfi", "planfi.sqlite")
	// Existing Budget installations retain their path, revisions and audit history.
	for _, p := range []string{current, old} {
		if _, err := os.Stat(p); err == nil {
			return p, nil
		} else if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
	}
	return current, nil
}

var protectDBFile = protectPrivateFile

func Open(ctx context.Context, path string) (*sql.DB, error) {
	if !sqliteEnabled {
		return nil, errNoSQLite
	}
	if Scheme(path) != "" {
		return nil, errors.New("a SQLite file path is required")
	}
	absolute, err := Path(path)
	if err != nil {
		return nil, err
	}
	if err = os.MkdirAll(filepath.Dir(absolute), 0700); err != nil {
		return nil, err
	}
	created := false
	cleanup := func() {
		if created {
			_ = os.Remove(absolute)
			_ = os.Remove(absolute + "-wal")
			_ = os.Remove(absolute + "-shm")
		}
	}
	file, err := os.OpenFile(absolute, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	if err == nil {
		created = true
		if err = protectDBFile(file, "database"); err != nil {
			_ = file.Close()
			cleanup()
			return nil, fmt.Errorf("protect PlanFi database: %w", err)
		}
		if err = file.Close(); err != nil {
			cleanup()
			return nil, err
		}
	} else if errors.Is(err, os.ErrExist) {
		file, err = os.OpenFile(absolute, os.O_RDWR, 0)
		if err != nil {
			return nil, err
		}
		if err = file.Close(); err != nil {
			return nil, err
		}
	} else {
		return nil, err
	}
	db, err := connect(absolute, false)
	if err != nil {
		cleanup()
		return nil, err
	}
	if err = migrate(ctx, db); err != nil {
		_ = db.Close()
		cleanup()
		return nil, fmt.Errorf("open PlanFi database: %w", err)
	}
	tightenSidecars(absolute)
	return db, nil
}

// A read-only connection never creates a database or takes a reserved writer lock.
func connect(absolute string, readOnly bool) (*sql.DB, error) {
	uriPath := filepath.ToSlash(absolute)
	if filepath.VolumeName(absolute) != "" && !strings.HasPrefix(uriPath, "/") {
		uriPath = "/" + uriPath
	}
	uri := url.URL{Scheme: "file", Path: uriPath}
	params := uri.Query()
	params.Add("_pragma", "busy_timeout(10000)")
	params.Add("_pragma", "foreign_keys(ON)")
	if readOnly {
		params.Set("mode", "ro")
	} else {
		params.Set("_txlock", "immediate")
	}
	uri.RawQuery = params.Encode()
	return sql.Open("sqlite", uri.String())
}

func migrate(ctx context.Context, db *sql.DB) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var app, version int
	if err = tx.QueryRowContext(ctx, "PRAGMA application_id").Scan(&app); err != nil {
		return err
	}
	if err = tx.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	if version < 0 || version > Version || (app != applicationID && (app != 0 || version != 0)) {
		return fmt.Errorf("unsupported database identity %x or schema version %d", app, version)
	}
	if version == 0 {
		if err = recognizeLegacy(ctx, tx); err != nil {
			return err
		}
	}
	for index := version; index < Version; index++ {
		if _, err = tx.ExecContext(ctx, migrations[index]); err != nil {
			return fmt.Errorf("schema migration %d: %w", index+1, err)
		}
		if _, err = tx.ExecContext(ctx, fmt.Sprintf("PRAGMA application_id=%d; PRAGMA user_version=%d", applicationID, index+1)); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func recognizeLegacy(ctx context.Context, tx *sql.Tx) error {
	var err error
	var count int
	if err = tx.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_schema WHERE name NOT LIKE 'sqlite_%'").Scan(&count); err != nil {
		return err
	}
	if count != 0 {
		// Identify the tables, columns and history triggers shipped by the unversioned Budget CLI.
		var recognized int
		if err = tx.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_schema
        WHERE (type='table' AND name IN ('plan','history_start','plan_history'))
        OR (type='trigger' AND tbl_name='plan' AND name IN ('history_INSERT','history_UPDATE','history_DELETE'))`).Scan(&recognized); err != nil {
			return err
		}
		if count != 6 || recognized != 6 {
			return errors.New("unrecognized legacy database")
		}
		for _, table := range []struct{ name, cols string }{{"plan", "id,revision,payload"}, {"history_start", "singleton,since_ms"}, {"plan_history", "seq,at_ms,actor,id,old_payload,new_payload"}} {
			var columns string
			if err = tx.QueryRowContext(ctx, "SELECT group_concat(name, ',') FROM (SELECT name FROM pragma_table_info(?) ORDER BY cid)", table.name).Scan(&columns); err != nil {
				return err
			}
			if columns != table.cols {
				return errors.New("unrecognized legacy Budget columns")
			}
		}
	}
	return nil
}
