package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// Inspect opens one consistent read-only snapshot. It can also inspect the
// original Budget format before a user chooses to upgrade it.
func Inspect(ctx context.Context, path string, inspect func(*sql.Tx, int) error) error {
	if !sqliteEnabled {
		return errNoSQLite
	}
	absolute, err := Path(path)
	if err != nil {
		return err
	}
	info, err := os.Stat(absolute)
	if err != nil {
		return fmt.Errorf("inspect database: %w", err)
	}
	if !info.Mode().IsRegular() || info.Size() == 0 {
		return fmt.Errorf("%s is not a PlanFi database file", absolute)
	}
	db, err := connect(absolute, true)
	if err != nil {
		return err
	}
	defer db.Close()
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var id, version int
	if err = tx.QueryRowContext(ctx, "PRAGMA application_id").Scan(&id); err != nil {
		return err
	}
	if err = tx.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	switch {
	case id == applicationID && version >= 1 && version <= Version:
	case id == 0 && version == 0:
		var tables int
		if err = tx.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_schema WHERE type='table' AND name='plan'").Scan(&tables); err != nil {
			return err
		}
		if tables == 0 {
			return errors.New("missing PlanFi database identity")
		}
		if err = recognizeLegacy(ctx, tx); err != nil {
			return err
		}
	default:
		return fmt.Errorf("unsupported database identity %x or schema version %d", id, version)
	}
	if err = inspect(tx, version); err != nil {
		return err
	}
	return tx.Commit()
}

type Verification struct {
	Path          string           `json:"path"`
	SchemaVersion int              `json:"schema_version"`
	Records       map[string]int64 `json:"records"`
}

func Verify(ctx context.Context, path string) (Verification, error) {
	if Scheme(path) != "" {
		return VerifyStore(ctx, path)
	}
	absolute, err := Path(path)
	if err != nil {
		return Verification{}, err
	}
	report := Verification{Path: absolute, Records: map[string]int64{}}
	err = Inspect(ctx, absolute, func(tx *sql.Tx, version int) error {
		report.SchemaVersion = version
		var integrity string
		if err := tx.QueryRowContext(ctx, "PRAGMA integrity_check").Scan(&integrity); err != nil {
			return err
		}
		if integrity != "ok" {
			return fmt.Errorf("SQLite integrity check failed: %s", integrity)
		}
		var violations int
		if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM pragma_foreign_key_check").Scan(&violations); err != nil {
			return err
		}
		if violations != 0 {
			return fmt.Errorf("database has %d foreign key violations", violations)
		}
		tables := []string{"plan", "plan_history", "history_start"}
		if version >= 1 {
			tables = append(tables, "scenario", "scenario_account", "scenario_assumption", "quote", "import_receipt", "browser_backup")
		}
		if version >= 12 {
			tables = append(tables, "hsa_receipt")
		}
		if version >= 11 {
			tables = append(tables, "real_estate_property")
		}
		if version >= 10 {
			tables = append(tables, "equity_grant")
		}
		if version >= 9 {
			tables = append(tables, "household_currency_record")
		}
		if version >= 8 {
			tables = append(tables, "investment_valuation", "investment_flow")
		}
		if version >= 7 {
			tables = append(tables, "investment_account")
		}
		if version >= 5 {
			tables = append(tables, "brokerage_statement", "account_transfer")
		}
		if version >= 4 {
			tables = append(tables, "household_review", "review_dataset")
		}
		if version >= 3 {
			tables = append(tables, "reference_data")
		}
		for _, table := range tables {
			var count int64
			if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM "+table).Scan(&count); err != nil {
				return err
			}
			report.Records[table] = count
		}
		return nil
	})
	return report, err
}

// Backup snapshots committed data, including data in a WAL. Verify the completed
// snapshot before publishing it under the requested, previously unused name.
func Backup(ctx context.Context, source, destination string) (Verification, error) {
	if !sqliteEnabled {
		return Verification{}, errNoSQLite
	}
	if Scheme(destination) != "" {
		return Verification{}, errors.New("backup requires a new local file; use data copy to move between stores")
	}
	src, err := Path(source)
	if err != nil {
		return Verification{}, err
	}
	dest, err := filepath.Abs(destination)
	if err != nil {
		return Verification{}, err
	}
	if _, err = os.Lstat(dest); err == nil {
		return Verification{}, fmt.Errorf("backup destination exists: %s", dest)
	} else if !errors.Is(err, os.ErrNotExist) {
		return Verification{}, err
	}
	// Check the source identity before copying anything; verification of the
	// completed backup below also detects changes during setup.
	if Scheme(src) == "" {
		if err = Inspect(ctx, src, func(*sql.Tx, int) error { return nil }); err != nil {
			return Verification{}, err
		}
	}
	stage, err := os.MkdirTemp(filepath.Dir(dest), ".planfi-backup-*")
	if err != nil {
		return Verification{}, err
	}
	defer os.RemoveAll(stage)
	tmp := filepath.Join(stage, "snapshot.sqlite")
	file, err := os.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	if err != nil {
		return Verification{}, err
	}
	defer file.Close()
	if err = protectBackup(file); err != nil {
		return Verification{}, fmt.Errorf("protect backup: %w", err)
	}
	if Scheme(src) != "" {
		if err := Copy(ctx, src, tmp); err != nil {
			return Verification{}, err
		}
	} else {
		db, err := connect(src, true)
		if err != nil {
			return Verification{}, err
		}
		defer db.Close()
		if _, err = db.ExecContext(ctx, "VACUUM INTO ?", tmp); err != nil {
			return Verification{}, fmt.Errorf("snapshot database: %w", err)
		}
	}
	if err = file.Sync(); err != nil {
		return Verification{}, err
	}
	if err = file.Close(); err != nil {
		return Verification{}, err
	}
	report, err := Verify(ctx, tmp)
	if err != nil {
		return Verification{}, fmt.Errorf("verify backup: %w", err)
	}
	if err = os.Link(tmp, dest); err != nil {
		return Verification{}, fmt.Errorf("publish backup: %w", err)
	}
	report.Path = dest
	return report, nil
}
