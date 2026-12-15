package budget

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"testing"

	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/storage"
)

func TestBudgetLimitWithBankHistory(t *testing.T) {
	ctx := t.Context()
	db := memory.New()
	err := db.Update(ctx, func(tx storage.Writer) error {
		// Seed the rows below the boundary without rescanning the store for each one.
		for i := range 999 {
			if err := storage.Put(tx, storage.K("budget", fmt.Sprintf("bill-%d", i)), record{"1", "{}"}); err != nil {
				return err
			}
		}
		batch := NewBankBatch(tx)
		for i := range 1001 {
			if err := batch.SavePosting(ctx, BankPosting{Key: fmt.Sprint(i)}); err != nil {
				return err
			}
		}
		if err := batch.SaveCSVReference(ctx, "statement-row", "0"); err != nil {
			return err
		}
		s := store{tx}
		if _, err := s.save(ctx, "entry-1000", "", SavedEntry{}); err != nil {
			return fmt.Errorf("1000th entry: %w", err)
		}
		if _, err := s.save(ctx, "entry-1001", "", SavedEntry{}); !errors.Is(err, contractjson.ErrInvalidInput) {
			t.Fatalf("1001st entry: got %v, want invalid input", err)
		}
		return SaveBankPosting(ctx, tx, BankPosting{Key: "after-cap"})
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestBankBatchPostingHistory(t *testing.T) {
	ctx := t.Context()
	var single []audit
	for _, batched := range []bool{false, true} {
		db := memory.New()
		saveRows := func(tx storage.Writer, conflict bool) error {
			save := func(p BankPosting) error { return SaveBankPosting(ctx, tx, p) }
			if batched {
				batch := NewBankBatch(tx)
				save = func(p BankPosting) error { return batch.SavePosting(ctx, p) }
			}
			p := BankPosting{Key: "first", Cents: 123}
			if err := save(p); err != nil {
				return err
			}
			if err := save(BankPosting{Key: "second", Cents: -456}); err != nil {
				return err
			}
			before, err := storage.Get[record](tx, storage.K("budget", "@bank/first"))
			if err != nil {
				return err
			}
			p.Revision = before.Revision
			if conflict {
				p.Revision = "stale"
			}
			p.Cents++
			return save(p)
		}
		err := db.Update(ctx, func(tx storage.Writer) error { return saveRows(tx, true) })
		if !errors.Is(err, ErrRevisionConflict) {
			t.Fatalf("batched=%t: stale update: %v", batched, err)
		}
		err = db.View(ctx, func(tx storage.Reader) error {
			for _, collection := range []string{"budget", "history", "start"} {
				rows, err := storage.Scan(tx, collection)
				if err != nil || len(rows) != 0 {
					t.Fatalf("batched=%t: rollback left %d %s rows, err=%v", batched, len(rows), collection, err)
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		err = db.Update(ctx, func(tx storage.Writer) error {
			// Start with an existing audit row to exercise cursor initialization.
			if err := SaveBankPosting(ctx, tx, BankPosting{Key: "existing"}); err != nil {
				return err
			}
			return saveRows(tx, false)
		})
		if err != nil {
			t.Fatal(err)
		}
		err = db.View(ctx, func(tx storage.Reader) error {
			rows, err := storage.Scan(tx, "history")
			if err != nil || len(rows) != 4 {
				t.Fatalf("batched=%t: history length %d, err=%v", batched, len(rows), err)
			}
			var last int64
			for i, row := range rows {
				var event audit
				if err := json.Unmarshal(row.Value, &event); err != nil {
					return err
				}
				if row.Parts[0] != fmt.Sprintf("%020d", i+1) || event.At <= 0 || event.At < last {
					t.Fatalf("batched=%t: unexpected sequence or time: %s at %d after %d", batched, row.Parts[0], event.At, last)
				}
				last = event.At
				event.At = 0 // The two transactions use independent wall clocks.
				if !batched {
					single = append(single, event)
				} else if !reflect.DeepEqual(event, single[i]) {
					t.Fatalf("audit event %d: got %+v, want %+v", i, event, single[i])
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}

func TestAvailabilityWithoutCards(t *testing.T) {
	for _, cash := range []int64{-345, 0, 12345} {
		got := availability(Plan{}, "2026-06-15", cash)
		want := CashAvailability{Unassigned: cash, Commitments: []CardCommitment{}}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("availability at %d cents: got %#v, want %#v", cash, got, want)
		}
	}
}
