// Package memory provides an in-process household store for tests and ephemeral plans.
package memory

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"sort"
	"sync"

	"github.com/KameronKales/planfi-cli/household"
)

type item struct {
	collection string
	record     household.Record
}
type Store struct {
	mu     sync.RWMutex
	items  map[string]item
	closed bool
}

func New() *Store { return &Store{items: make(map[string]item)} }
func (s *Store) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed = true
	s.items = nil
	return nil
}

type reader struct{ items map[string]item }
type writer struct{ reader }

func (s *Store) View(ctx context.Context, fn func(household.Reader) error) error {
	s.mu.RLock()
	closed, data := s.closed, s.items
	s.mu.RUnlock()
	if closed {
		return errors.New("household closed")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := fn(reader{data}); err != nil {
		return err
	}
	return ctx.Err()
}
func (s *Store) Update(ctx context.Context, fn func(household.Writer) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return errors.New("household closed")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	data := make(map[string]item, len(s.items))
	for k, v := range s.items {
		data[k] = v
	}
	if err := fn(writer{reader{data}}); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	s.items = data
	return nil
}
func index(k household.Key) string { raw, _ := json.Marshal(k); return string(raw) }
func (r reader) Get(k household.Key) ([]byte, error) {
	if err := household.ValidateKey(k); err != nil {
		return nil, err
	}
	v, ok := r.items[index(k)]
	if !ok {
		return nil, household.ErrNotFound
	}
	return bytes.Clone(v.record.Value), nil
}
func (r reader) Scan(collection string, o household.ScanOptions) ([]household.Record, error) {
	if err := household.ValidateScan(collection, o); err != nil {
		return nil, err
	}
	prefix, reverse, limit := o.Prefix, o.Reverse, o.Limit
	rows := []household.Record{}
	for _, item := range r.items {
		p := item.record.Parts
		if len(o.After) > 0 {
			cmp := slices.Compare(p, o.After)
			if reverse && cmp >= 0 || !reverse && cmp <= 0 {
				continue
			}
		}
		if collection == item.collection && len(p) >= len(prefix) && slices.Equal(p[:len(prefix)], prefix) {
			rows = append(rows, household.Record{Parts: slices.Clone(p), Value: bytes.Clone(item.record.Value)})
		}
	}
	sort.Slice(rows, func(i, j int) bool {
		cmp := slices.Compare(rows[i].Parts, rows[j].Parts)
		if reverse {
			return cmp > 0
		}
		return cmp < 0
	})
	if limit > 0 && len(rows) > limit {
		rows = rows[:limit]
	}
	return rows, nil
}
func (w writer) Put(k household.Key, b []byte) error {
	if err := household.ValidateKey(k); err != nil {
		return err
	}
	w.items[index(k)] = item{k.Collection, household.Record{Parts: slices.Clone(k.Parts), Value: bytes.Clone(b)}}
	return nil
}
func (w writer) Delete(k household.Key) error {
	if err := household.ValidateKey(k); err != nil {
		return err
	}
	delete(w.items, index(k))
	return nil
}
