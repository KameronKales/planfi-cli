package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/household/postgres"
)

// CurrentModel is the logical collection layout available to new stores. Older
// SQLite files expose the subsets they supported when opened for inspection.
const CurrentModel = Version

type ScanOptions = household.ScanOptions
type Reader = household.Reader
type Writer = household.Writer
type Key = household.Key
type Record = household.Record

var ErrNotFound = household.ErrNotFound

func K(collection string, parts ...string) Key {
	return Key{Collection: "v1/" + collection, Parts: parts}
}
func Get[T any](r Reader, k Key) (T, error) {
	var v T
	b, err := r.Get(k)
	if err != nil {
		return v, err
	}
	err = json.Unmarshal(b, &v)
	return v, err
}
func Put(w Writer, k Key, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return w.Put(k, b)
}
func Scan(r Reader, name string, prefix ...string) ([]Record, error) {
	return r.Scan("v1/"+name, ScanOptions{Prefix: prefix})
}
func Exists(r Reader, k Key) (bool, error) {
	_, err := r.Get(k)
	if errors.Is(err, ErrNotFound) {
		return false, nil
	}
	return err == nil, err
}

type Opener func(context.Context, string) (household.Store, error)

var openers = struct {
	sync.RWMutex
	m map[string]Opener
}{m: map[string]Opener{"postgres": postgres.Open, "postgresql": postgres.Open}}

func Register(scheme string, open Opener) error {
	if !validScheme(scheme) || open == nil {
		return errors.New("invalid store scheme or opener")
	}
	openers.Lock()
	defer openers.Unlock()
	if openers.m[scheme] != nil {
		return errors.New("store scheme already registered")
	}
	openers.m[scheme] = open
	return nil
}
func Target(target string) string {
	if target == "" {
		return os.Getenv("PLANFI_DB")
	}
	return target
}
func validScheme(s string) bool {
	return s != "" && s[0] >= 'a' && s[0] <= 'z' && strings.Trim(s, "abcdefghijklmnopqrstuvwxyz0123456789+-.") == ""
}
func Scheme(target string) string {
	s, _, ok := strings.Cut(Target(target), "://")
	s = strings.ToLower(s)
	if ok && validScheme(s) {
		return s
	}
	return ""
}
func Display(target string) string {
	if s := Scheme(target); s != "" {
		return s + "://[household]"
	}
	p, _ := Path(target)
	return p
}
func OpenStore(ctx context.Context, target string) (household.Store, error) {
	target = Target(target)
	if s := Scheme(target); s != "" {
		openers.RLock()
		open := openers.m[s]
		openers.RUnlock()
		if open == nil {
			return nil, fmt.Errorf("unsupported household store scheme %q", s)
		}
		return open(ctx, target)
	}
	db, err := Open(ctx, target)
	if err != nil {
		return nil, err
	}
	return &sqliteStore{db: db}, nil
}
func Update(ctx context.Context, target string, fn func(Writer) error) error {
	db, err := OpenStore(ctx, target)
	if err != nil {
		return err
	}
	defer db.Close()
	return db.Update(ctx, fn)
}

func Available(target string) error {
	if Scheme(target) != "" {
		return nil
	}
	_, err := os.Stat(target)
	return err
}
func InspectRecords(ctx context.Context, target string, fn func(Reader, int) error) error {
	target = Target(target)
	if s := Scheme(target); s != "" {
		var db household.Store
		var err error
		if s == "postgres" || s == "postgresql" {
			db, err = postgres.Inspect(ctx, target)
		} else {
			db, err = OpenStore(ctx, target)
		}
		if err != nil {
			return err
		}
		defer db.Close()
		return db.View(ctx, func(tx Reader) error { return fn(tx, CurrentModel) })
	}
	return Inspect(ctx, target, func(tx *sql.Tx, v int) error { return fn(sqliteRecords{tx: tx, ctx: ctx, version: v}, v) })
}
