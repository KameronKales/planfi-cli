package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/household/postgres"
)

// ErrWriteNotPermitted is returned when a caller attempts a write transaction
// against a read-only household store.
var ErrWriteNotPermitted = errors.New("write operations are not permitted on a read-only household store")

type readOnlyStore struct {
	inner household.Store
}

// ReadOnlyStore wraps a household.Store so View delegates normally while Update
// always fails with ErrWriteNotPermitted.
func ReadOnlyStore(s household.Store) household.Store {
	if s == nil {
		return nil
	}
	if _, ok := s.(*readOnlyStore); ok {
		return s
	}
	return &readOnlyStore{inner: s}
}

func (s *readOnlyStore) View(ctx context.Context, fn func(household.Reader) error) error {
	return s.inner.View(ctx, fn)
}

func (s *readOnlyStore) Update(context.Context, func(household.Writer) error) error {
	return ErrWriteNotPermitted
}

func (s *readOnlyStore) Close() error {
	return s.inner.Close()
}

type sqliteReadOnlyStore struct {
	db      *sql.DB
	version int
}

func (s *sqliteReadOnlyStore) Close() error { return s.db.Close() }

func (s *sqliteReadOnlyStore) View(ctx context.Context, fn func(Reader) error) error {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	return fn(struct{ Reader }{sqliteRecords{tx: tx, ctx: ctx, version: s.version}})
}

func (s *sqliteReadOnlyStore) Update(context.Context, func(Writer) error) error {
	return ErrWriteNotPermitted
}

// OpenReadOnlyStore opens an existing household store without creating or
// modifying files. SQLite targets are opened with mode=ro and wrapped in a
// readOnlyStore whose Update always returns ErrWriteNotPermitted.
func OpenReadOnlyStore(ctx context.Context, target string) (household.Store, error) {
	target = Target(target)
	if s := Scheme(target); s != "" {
		var (
			store household.Store
			err   error
		)
		if s == "postgres" || s == "postgresql" {
			store, err = postgres.Inspect(ctx, target)
		} else {
			openers.RLock()
			open := openers.m[s]
			openers.RUnlock()
			if open == nil {
				return nil, fmt.Errorf("unsupported household store scheme %q", s)
			}
			store, err = open(ctx, target)
		}
		if err != nil {
			return nil, err
		}
		return ReadOnlyStore(store), nil
	}
	if !sqliteEnabled {
		return nil, errNoSQLite
	}
	absolute, err := Path(target)
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(absolute)
	if err != nil {
		return nil, fmt.Errorf("open PlanFi database read-only: %w", err)
	}
	if !info.Mode().IsRegular() || info.Size() == 0 {
		return nil, fmt.Errorf("%s is not a PlanFi database file", absolute)
	}
	db, err := connect(absolute, true)
	if err != nil {
		return nil, err
	}
	version, err := verifyReadOnlySQLite(ctx, db)
	if err != nil {
		db.Close()
		return nil, err
	}
	return ReadOnlyStore(&sqliteReadOnlyStore{db: db, version: version}), nil
}

func verifyReadOnlySQLite(ctx context.Context, db *sql.DB) (int, error) {
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	var id, version int
	if err = tx.QueryRowContext(ctx, "PRAGMA application_id").Scan(&id); err != nil {
		return 0, err
	}
	if err = tx.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return 0, err
	}
	switch {
	case id == applicationID && version >= 1 && version <= Version:
		return version, nil
	case id == 0 && version == 0:
		var tables int
		if err = tx.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_schema WHERE type='table' AND name='plan'").Scan(&tables); err != nil {
			return 0, err
		}
		if tables == 0 {
			return 0, errors.New("missing PlanFi database identity")
		}
		if err = recognizeLegacy(ctx, tx); err != nil {
			return 0, err
		}
		return 0, nil
	default:
		return 0, fmt.Errorf("unsupported database identity %x or schema version %d", id, version)
	}
}
