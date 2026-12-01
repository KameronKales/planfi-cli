// Package household defines the v1 persistence contract. A Store belongs to one
// household. The engine owns record formats; adapters preserve keys and bytes.
package household

import (
	"context"
	"errors"
)

// Version identifies this Go storage contract. New financial features reuse the same record operations.
const Version = 1

// ErrNotFound identifies a missing key.
var ErrNotFound = errors.New("household record not found")

// Key identifies a value inside a versioned collection. Keys have one or more parts. Components are UTF-8 strings without NUL. Empty components are valid.
type Key struct {
	Collection string
	Parts      []string
}

// Record is an owned copy. Callers may keep and modify it after a transaction.
type Record struct {
	Parts []string
	Value []byte
}

// ScanOptions selects an ordered page. After is the exclusive full key from the
// preceding page, in the chosen sort direction. The zero value scans a collection.
type ScanOptions struct {
	Prefix  []string
	After   []string
	Reverse bool
	Limit   int
}

// Reader provides point reads and prefix scans. Scan matches whole key components,
// orders keys lexicographically by UTF-8 bytes and returns an empty slice on no matches.
// A positive limit caps the results; zero means unlimited. Reverse changes sort order.
// Get returns an owned copy or an error matching ErrNotFound.
type Reader interface {
	Get(Key) ([]byte, error)
	Scan(collection string, options ScanOptions) ([]Record, error)
}

// Writer replaces or inserts a value with Put. It retains its own copy of the supplied bytes.
type Writer interface {
	Reader
	Put(Key, []byte) error
	Delete(Key) error // deleting a missing key succeeds
}

// Store executes each callback once. View sees one committed snapshot. Update
// serializes conflicting read-modify-write operations and commits all or none.
// A callback error or panic rolls back. Transactions expire when the callback returns.
// Propagate cancellation; never commit after observing cancellation.
type Store interface {
	View(context.Context, func(Reader) error) error
	Update(context.Context, func(Writer) error) error
	Close() error
}
