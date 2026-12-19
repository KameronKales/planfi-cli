package storage

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/household/postgres"
)

const (
	proposalStagingCurrentCollection  = "v1/changeproposal"
	proposalStagingRevisionCollection = "v1/changeproposalrev"
)

func isProposalStagingCollection(collection string) bool {
	return collection == proposalStagingCurrentCollection || collection == proposalStagingRevisionCollection
}

type proposalStagingStore struct {
	inner household.Store
}

// ProposalStagingStore wraps a household.Store so View reads any collection
// normally while Update permits Put strictly on v1/changeproposal and
// v1/changeproposalrev. Every Put to any other collection and every Delete
// fails closed with ErrWriteNotPermitted and rolls back the transaction.
func ProposalStagingStore(s household.Store) household.Store {
	if s == nil {
		return nil
	}
	if _, ok := s.(*proposalStagingStore); ok {
		return s
	}
	return &proposalStagingStore{inner: s}
}

func (s *proposalStagingStore) View(ctx context.Context, fn func(household.Reader) error) error {
	return s.inner.View(ctx, func(r household.Reader) error {
		return fn(struct{ household.Reader }{r})
	})
}

func (s *proposalStagingStore) Update(ctx context.Context, fn func(household.Writer) error) error {
	return s.inner.Update(ctx, func(tx household.Writer) error {
		w := &proposalStagingWriter{inner: tx}
		err := fn(w)
		if w.violated.Load() {
			if err != nil {
				return err
			}
			return ErrWriteNotPermitted
		}
		return err
	})
}

func (s *proposalStagingStore) Close() error {
	return s.inner.Close()
}

type proposalStagingWriter struct {
	inner    household.Writer
	violated atomic.Bool
}

func (w *proposalStagingWriter) Get(k household.Key) ([]byte, error) {
	return w.inner.Get(k)
}

func (w *proposalStagingWriter) Scan(collection string, options household.ScanOptions) ([]household.Record, error) {
	return w.inner.Scan(collection, options)
}

func (w *proposalStagingWriter) Put(k household.Key, value []byte) error {
	if !isProposalStagingCollection(k.Collection) {
		w.violated.Store(true)
		return ErrWriteNotPermitted
	}
	return w.inner.Put(k, value)
}

func (w *proposalStagingWriter) Delete(household.Key) error {
	w.violated.Store(true)
	return ErrWriteNotPermitted
}

type sqliteStagingStore struct {
	db      *sql.DB
	version int
}

func (s *sqliteStagingStore) Close() error { return s.db.Close() }

func (s *sqliteStagingStore) View(ctx context.Context, fn func(Reader) error) error {
	return s.run(ctx, true, func(t sqliteRecords) error { return fn(struct{ Reader }{t}) })
}

func (s *sqliteStagingStore) Update(ctx context.Context, fn func(Writer) error) error {
	return s.run(ctx, false, func(t sqliteRecords) error {
		return fn(sqliteStagingWriter{sqliteRecords: t})
	})
}

func (s *sqliteStagingStore) run(ctx context.Context, readOnly bool, fn func(sqliteRecords) error) error {
	var opts *sql.TxOptions
	if readOnly {
		opts = &sql.TxOptions{ReadOnly: true}
	}
	tx, err := s.db.BeginTx(ctx, opts)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = fn(sqliteRecords{tx, ctx, s.version}); err != nil {
		return err
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	return tx.Commit()
}

type sqliteStagingWriter struct {
	sqliteRecords
}

func (w sqliteStagingWriter) Put(k Key, value []byte) error {
	if since, ok := relationSince[k.Collection]; ok && w.version < since {
		return fmt.Errorf("proposal staging requires schema version %d (database is version %d)", since, w.version)
	}
	return w.sqliteRecords.Put(k, value)
}

// connectExistingRW opens an existing SQLite database read-write with mode=rw
// so SQLite itself refuses to auto-create missing files.
func connectExistingRW(absolute string) (*sql.DB, error) {
	uriPath := filepath.ToSlash(absolute)
	if filepath.VolumeName(absolute) != "" && !strings.HasPrefix(uriPath, "/") {
		uriPath = "/" + uriPath
	}
	uri := url.URL{Scheme: "file", Path: uriPath}
	params := uri.Query()
	params.Add("_pragma", "busy_timeout(10000)")
	params.Add("_pragma", "foreign_keys(ON)")
	params.Set("mode", "rw")
	params.Set("_txlock", "immediate")
	uri.RawQuery = params.Encode()
	return sql.Open("sqlite", uri.String())
}

// OpenProposalStagingStore opens an existing household store without creating
// files or migrating schemas, wrapped in ProposalStagingStore so View reads any
// collection while Update permits Put strictly to v1/changeproposal and
// v1/changeproposalrev.
func OpenProposalStagingStore(ctx context.Context, target string) (household.Store, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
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
		return ProposalStagingStore(store), nil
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
		return nil, fmt.Errorf("open PlanFi database for proposal staging: %w", err)
	}
	if !info.Mode().IsRegular() || info.Size() == 0 {
		return nil, fmt.Errorf("%s is not a PlanFi database file", absolute)
	}
	db, err := connectExistingRW(absolute)
	if err != nil {
		return nil, err
	}
	version, err := verifyReadOnlySQLite(ctx, db)
	if err != nil {
		db.Close()
		return nil, err
	}
	return ProposalStagingStore(&sqliteStagingStore{db: db, version: version}), nil
}
