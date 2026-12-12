// Package postgres persists a PlanFi household in PostgreSQL. Each logical
// record has a separate indexed row. The optional household URL parameter scopes records within a database.
package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/lib/pq"
)

const schema = `
CREATE SCHEMA planfi;
CREATE TABLE planfi.store_version (id integer PRIMARY KEY CHECK(id=1),version integer NOT NULL);
INSERT INTO planfi.store_version VALUES (1,1);
CREATE TABLE planfi.household (id text COLLATE "C" PRIMARY KEY);
CREATE TABLE planfi.record (
 household text COLLATE "C" NOT NULL REFERENCES planfi.household(id),
 collection text COLLATE "C" NOT NULL,
 parts text[] COLLATE "C" NOT NULL,
 value bytea NOT NULL,
 PRIMARY KEY(household,collection,parts)
);`

type backend struct {
	db    *sql.DB
	scope string
}

func Open(ctx context.Context, target string) (household.Store, error) {
	return connect(ctx, target, true)
}

// Inspect opens an existing store without creating a schema.
func Inspect(ctx context.Context, target string) (household.Store, error) {
	return connect(ctx, target, false)
}
func connect(ctx context.Context, target string, initialize bool) (household.Store, error) {
	uri, err := url.Parse(target)
	if err != nil || (uri.Scheme != "postgres" && uri.Scheme != "postgresql") || uri.Path == "" || uri.Path == "/" {
		return nil, errors.New("supply a PostgreSQL URL with a household database name")
	}
	opts, err := url.ParseQuery(uri.RawQuery)
	if err != nil {
		return nil, errors.New("invalid PostgreSQL connection options")
	}
	scope := "default"
	if opts.Has("household") {
		scope = opts.Get("household")
		if len(opts["household"]) != 1 || strings.TrimSpace(scope) == "" || len(scope) > 128 || strings.ContainsRune(scope, 0) {
			return nil, errors.New("supply one household name of 1–128 bytes")
		}
		opts.Del("household")
		uri.RawQuery = opts.Encode()
	}
	db, err := sql.Open("postgres", uri.String())
	if err != nil {
		return nil, errors.New("invalid PostgreSQL connection options")
	}
	success := false
	defer func() {
		if !success {
			db.Close()
		}
	}()
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: !initialize})
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New("cannot connect to the PostgreSQL household; check the database, authentication and TLS settings")
	}
	defer tx.Rollback()
	var exists bool
	existsQuery := "SELECT EXISTS(SELECT 1 FROM pg_catalog.pg_namespace WHERE nspname='planfi')"
	if err = tx.QueryRowContext(ctx, existsQuery).Scan(&exists); err != nil {
		return nil, err
	}
	if !exists && initialize {
		if _, err = tx.ExecContext(ctx, "SELECT pg_advisory_xact_lock(1347176009)"); err != nil {
			return nil, err
		}
		if err = tx.QueryRowContext(ctx, existsQuery).Scan(&exists); err != nil {
			return nil, err
		}
		if !exists {
			if _, err = tx.ExecContext(ctx, schema); err != nil {
				return nil, fmt.Errorf("initialize PostgreSQL household: %w", err)
			}
		}
	}
	if !exists && !initialize {
		return nil, fmt.Errorf("no PlanFi household schema: %w", os.ErrNotExist)
	}
	var version int
	if err = tx.QueryRowContext(ctx, "SELECT version FROM planfi.store_version WHERE id=1").Scan(&version); err != nil {
		return nil, fmt.Errorf("inspect PlanFi store identity: %w", err)
	}
	if version != 1 {
		return nil, fmt.Errorf("unsupported PostgreSQL store version %d", version)
	}
	if initialize {
		_, err = tx.ExecContext(ctx, "INSERT INTO planfi.household(id) VALUES($1) ON CONFLICT DO NOTHING", scope)
	} else {
		err = tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM planfi.household WHERE id=$1)", scope).Scan(&exists)
		if err == nil && !exists {
			return nil, fmt.Errorf("no such PlanFi household: %w", os.ErrNotExist)
		}
	}
	if err != nil {
		return nil, err
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	success = true
	return &backend{db, scope}, nil
}
func (b *backend) Close() error { return b.db.Close() }
func (b *backend) View(ctx context.Context, fn func(household.Reader) error) error {
	tx, err := b.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = fn(struct{ household.Reader }{records{ctx, tx, b.scope}}); err != nil {
		return err
	}
	return tx.Commit()
}
func (b *backend) Update(ctx context.Context, fn func(household.Writer) error) error {
	tx, err := b.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// Every writer takes the household lock before its first read. MVCC readers proceed independently.
	var locked string
	if err = tx.QueryRowContext(ctx, "SELECT id FROM planfi.household WHERE id=$1 FOR UPDATE", b.scope).Scan(&locked); err != nil {
		return err
	}
	if err = fn(records{ctx, tx, b.scope}); err != nil {
		return err
	}
	return tx.Commit()
}

type records struct {
	ctx   context.Context
	tx    *sql.Tx
	scope string
}

func (t records) Get(k household.Key) ([]byte, error) {
	if err := household.ValidateKey(k); err != nil {
		return nil, err
	}
	var b []byte
	err := t.tx.QueryRowContext(t.ctx, "SELECT value FROM planfi.record WHERE household=$1 AND collection=$2 AND parts=$3", t.scope, k.Collection, pq.Array(k.Parts)).Scan(&b)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, household.ErrNotFound
	}
	return b, err
}
func (t records) Scan(collection string, o household.ScanOptions) ([]household.Record, error) {
	if err := household.ValidateScan(collection, o); err != nil {
		return nil, err
	}
	prefix, reverse, limit := o.Prefix, o.Reverse, o.Limit
	q := "SELECT parts,value FROM planfi.record WHERE household=$1 AND collection=$2"
	args := []any{t.scope, collection}
	if len(prefix) > 0 {
		q += " AND parts[1:$3]=$4"
		args = append(args, len(prefix), pq.Array(prefix))
	}
	if len(o.After) > 0 {
		op := ">"
		if reverse {
			op = "<"
		}
		args = append(args, pq.Array(o.After))
		q += " AND parts" + op + "$" + strconv.Itoa(len(args))
	}
	q += " ORDER BY parts"
	if reverse {
		q += " DESC"
	}
	if limit > 0 {
		q += " LIMIT " + strconv.Itoa(limit)
	}
	rows, err := t.tx.QueryContext(t.ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []household.Record{}
	for rows.Next() {
		var r household.Record
		if err := rows.Scan(pq.Array(&r.Parts), &r.Value); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
func (t records) Put(k household.Key, b []byte) error {
	if err := household.ValidateKey(k); err != nil {
		return err
	}
	_, err := t.tx.ExecContext(t.ctx, "INSERT INTO planfi.record(household,collection,parts,value) VALUES($1,$2,$3,$4) ON CONFLICT(household,collection,parts) DO UPDATE SET value=excluded.value", t.scope, k.Collection, pq.Array(k.Parts), b)
	return err
}
func (t records) Delete(k household.Key) error {
	if err := household.ValidateKey(k); err != nil {
		return err
	}
	_, err := t.tx.ExecContext(t.ctx, "DELETE FROM planfi.record WHERE household=$1 AND collection=$2 AND parts=$3", t.scope, k.Collection, pq.Array(k.Parts))
	return err
}
