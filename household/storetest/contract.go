// Package storetest checks third-party adapters against the v1 Store contract.
package storetest

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"sync"
	"testing"

	"github.com/KameronKales/planfi-cli/household"
)

// Run exercises an empty, isolated store. It leaves synthetic records behind.
// The caller owns Close and cleanup. Do not pass an existing household.
func Run(t *testing.T, s household.Store) {
	t.Helper()
	ctx := t.Context()
	key := func(id string) household.Key { return household.Key{Collection: "contract", Parts: []string{"a", id}} }
	rollback := errors.New("rollback")
	err := s.Update(ctx, func(w household.Writer) error {
		if err := w.Put(key("10"), []byte{0, 255}); err != nil {
			return err
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatal(err)
	}
	func() {
		defer func() {
			if recover() != rollback {
				t.Error("callback panic was not propagated")
			}
		}()
		_ = s.Update(ctx, func(w household.Writer) error {
			if err := w.Put(key("10"), []byte("partial")); err != nil {
				t.Fatal(err)
			}
			panic(rollback)
		})
	}()
	if err := s.View(ctx, func(r household.Reader) error {
		_, err := r.Get(key("10"))
		if !errors.Is(err, household.ErrNotFound) {
			return fmt.Errorf("rollback: %v", err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.Update(ctx, func(w household.Writer) error {
		for _, id := range []string{"20", "10", "30"} {
			if err := w.Put(key(id), []byte{0, 255}); err != nil {
				return err
			}
		}
		return w.Put(household.Key{Collection: "contract", Parts: []string{"ab", "25"}}, []byte("x"))
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.View(ctx, func(r household.Reader) error {
		rows, err := r.Scan("contract", household.ScanOptions{Prefix: []string{"a"}, Reverse: true, Limit: 2})
		if err != nil {
			return err
		}
		if len(rows) != 2 || rows[0].Parts[1] != "30" || rows[1].Parts[1] != "20" {
			return errors.New("prefix, limit or ordering mismatch")
		}
		page, err := r.Scan("contract", household.ScanOptions{Prefix: []string{"a"}, After: rows[1].Parts, Reverse: true, Limit: 2})
		if err != nil || len(page) != 1 || page[0].Parts[1] != "10" {
			return errors.New("exclusive cursor mismatch")
		}
		rows[0].Value[0] = 1
		v, err := r.Get(key("30"))
		if err != nil || len(v) != 2 || v[0] != 0 || v[1] != 255 {
			return errors.New("bytes aliased or lost")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	canceled, cancel := context.WithCancel(ctx)
	err = s.Update(canceled, func(w household.Writer) error {
		if err := w.Delete(key("20")); err != nil {
			return err
		}
		cancel()
		return nil
	})
	cancel()
	if err == nil {
		t.Fatal("committed canceled update")
	}
	if err := s.View(ctx, func(r household.Reader) error { _, err := r.Get(key("20")); return err }); err != nil {
		t.Fatal(err)
	}
	if err := s.Update(ctx, func(w household.Writer) error { return w.Put(key("count"), []byte("0")) }); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if err := s.Update(ctx, func(w household.Writer) error {
				v, err := w.Get(key("count"))
				if err != nil {
					return err
				}
				n, err := strconv.Atoi(string(v))
				if err != nil {
					return err
				}
				return w.Put(key("count"), []byte(strconv.Itoa(n+1)))
			}); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if err := s.View(ctx, func(r household.Reader) error {
		v, err := r.Get(key("count"))
		if err != nil {
			return err
		}
		if string(v) != "8" {
			return errors.New("lost concurrent increment")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	// Empty-string key components and binary NUL-byte values remain valid.
	emptyPartKey := household.Key{Collection: "contract", Parts: []string{"", "bin"}}
	if err := s.Update(ctx, func(w household.Writer) error {
		return w.Put(emptyPartKey, []byte{0, 255})
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.View(ctx, func(r household.Reader) error {
		v, err := r.Get(emptyPartKey)
		if err != nil || len(v) != 2 || v[0] != 0 || v[1] != 255 {
			return fmt.Errorf("empty-part binary round-trip: %v %v", v, err)
		}
		rows, err := r.Scan("contract", household.ScanOptions{Prefix: []string{""}})
		if err != nil || len(rows) != 1 || len(rows[0].Parts) != 2 || rows[0].Parts[0] != "" || rows[0].Parts[1] != "bin" {
			return fmt.Errorf("empty-part prefix scan: %+v %v", rows, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	// Uniform NUL-byte key and scan rejections across Get, Put, Delete, Scan.
	invalidKeys := []household.Key{
		{Collection: "contract\x00bad", Parts: []string{"a", "10"}},
		{Collection: "contract", Parts: []string{"a\x00b", "10"}},
		{Collection: "contract", Parts: []string{"a", "10\x00"}},
		{Collection: "contract"},
	}
	invalidScans := []struct {
		collection string
		opts       household.ScanOptions
	}{
		{"contract\x00bad", household.ScanOptions{}},
		{"contract", household.ScanOptions{Prefix: []string{"a\x00b"}}},
		{"contract", household.ScanOptions{After: []string{"a", "10\x00"}}},
		{"contract", household.ScanOptions{Limit: -1}},
	}
	if err := s.View(ctx, func(r household.Reader) error {
		for _, k := range invalidKeys {
			if _, err := r.Get(k); err == nil || errors.Is(err, household.ErrNotFound) {
				return fmt.Errorf("View.Get(%+v) expected validation error, got %v", k, err)
			}
		}
		for _, tc := range invalidScans {
			if _, err := r.Scan(tc.collection, tc.opts); err == nil {
				return fmt.Errorf("View.Scan(%q, %+v) expected validation error", tc.collection, tc.opts)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.Update(ctx, func(w household.Writer) error {
		for _, k := range invalidKeys {
			if err := w.Put(k, []byte("bad")); err == nil {
				return fmt.Errorf("Update.Put(%+v) expected validation error", k)
			}
			if err := w.Delete(k); err == nil {
				return fmt.Errorf("Update.Delete(%+v) expected validation error", k)
			}
			if _, err := w.Get(k); err == nil || errors.Is(err, household.ErrNotFound) {
				return fmt.Errorf("Update.Get(%+v) expected validation error, got %v", k, err)
			}
		}
		for _, tc := range invalidScans {
			if _, err := w.Scan(tc.collection, tc.opts); err == nil {
				return fmt.Errorf("Update.Scan(%q, %+v) expected validation error", tc.collection, tc.opts)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.View(ctx, func(r household.Reader) error {
		v, err := r.Get(key("10"))
		if err != nil || len(v) != 2 || v[0] != 0 || v[1] != 255 {
			return fmt.Errorf("invalid key calls mutated stored data: %v %v", v, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}
