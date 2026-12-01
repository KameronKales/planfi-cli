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
}
