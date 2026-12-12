package main

import (
	"encoding/json"
	"strings"

	"github.com/KameronKales/planfi-cli/household"
	"path/filepath"
	"reflect"
	"slices"
	"testing"

	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/planning"
)

func TestBankRegisterCache(t *testing.T) {
	for _, backend := range []string{"memory", "sqlite", "postgres"} {
		t.Run(backend, func(t *testing.T) {
			ctx := t.Context()
			var h, client *planning.Household
			var err error
			if backend == "memory" {
				store := memory.New()
				h, err = planning.WithStore(store)
				if err == nil {
					client, err = planning.WithStore(store)
				}
			} else {
				target := filepath.Join(t.TempDir(), "house.sqlite")
				if backend == "postgres" {
					target = disposablePostgres(t)
				}
				h, err = planning.Open(ctx, target)
				if err == nil {
					client, err = planning.Open(ctx, target)
				}
			}
			if err != nil {
				t.Fatal(err)
			}
			defer h.Close()
			if backend != "memory" {
				defer client.Close()
			}
			for _, id := range []string{"", " checking", "checking "} {
				if _, err = client.BankRegisterChanges(ctx, planning.BankRegisterChangesRequest{Destination: id}); err == nil {
					t.Fatal("accepted invalid destination", id)
				}
			}
			read := func(c *planning.BankRegisterCursor) planning.BankRegisterChangesResult {
				t.Helper()
				v, err := client.BankRegisterChanges(ctx, planning.BankRegisterChangesRequest{Destination: "checking", Cursor: c})
				if err != nil {
					t.Fatal(err)
				}
				return v
			}
			q := bankFixture[planning.BankStatementRequest](t, "bank-statement")
			importBank := func(q planning.BankStatementRequest) {
				t.Helper()
				if _, err := h.ImportBankStatement(ctx, q); err != nil {
					t.Fatal(err)
				}
			}
			cache := map[string]planning.BankRegisterRow{}
			initial := read(nil)
			cursor := initial.Cursor
			poll := func(want, removed []string) planning.BankRegisterChangesResult {
				t.Helper()
				page := read(&cursor)
				if retry := read(&cursor); !reflect.DeepEqual(retry, page) {
					t.Fatal("retry differed", retry, page)
				}
				var ids []string
				for _, row := range page.Upserts {
					ids = append(ids, row.Posting.FITID)
					cache[row.Posting.FITID] = row
				}
				if !slices.Equal(want, ids) || !slices.Equal(removed, page.Removed) {
					t.Fatal("changed entries", ids, page.Removed, "expected", want, removed)
				}
				for _, id := range page.Removed {
					delete(cache, id)
				}
				full := read(nil)
				if len(cache) != len(full.Upserts) {
					t.Fatal("cache differs from full", cache, full)
				}
				for _, row := range full.Upserts {
					if !reflect.DeepEqual(cache[row.Posting.FITID], row) {
						t.Fatal("wrong cached row", row, cache)
					}
				}
				cursor = page.Cursor
				return page
			}
			importBank(q)
			poll([]string{"JUN-01", "JUN-02"}, nil)
			if cache["JUN-02"].Posting.Amount.Cents() != -7550 {
				t.Fatal(cache)
			}
			importBank(q)
			poll(nil, nil)
			closing := bankFixture[planning.BankReconciliationRequest](t, "bank-reconciliation")
			if _, err := h.FinishBankReconciliation(ctx, closing); err != nil {
				t.Fatal(err)
			}
			poll([]string{"JUN-01", "JUN-02"}, nil)
			if !slices.Equal(cache["JUN-02"].StatementDates, []string{"2024-01-31"}) {
				t.Fatal(cache)
			}
			correct := func(fixture string) {
				t.Helper()
				request := bankFixture[planning.BankStatementRequest](t, fixture)
				response, err := h.PreviewBankStatement(ctx, request)
				if err != nil {
					t.Fatal(err)
				}
				c := response.Rows[0].Correction
				request.ConfirmCorrections = map[string]string{c.ID: c.ConfirmationToken}
				importBank(request)
			}
			old := cache["JUN-02"].Posting.Revision
			correct("bank-correction-replace")
			poll([]string{"JUN-02"}, nil)
			if p := cache["JUN-02"].Posting; p.Amount.Cents() != -7050 || p.CurrentFITID != "JUN-R1" || p.Revision == old || p.Revision == "" {
				t.Fatal(p)
			}
			edited, err := h.AttributeBankPosting(ctx, planning.AttributeBankPostingRequest{Destination: "checking", FITID: "JUN-02", Revision: cache["JUN-02"].Posting.Revision, Allocations: []planning.PostingAllocation{{Category: "food", Amount: planning.USDFromCents(7050)}}})
			if err != nil {
				t.Fatal(err)
			}
			poll([]string{"JUN-02"}, nil)
			if !reflect.DeepEqual(edited, cache["JUN-02"].Posting) {
				t.Fatal(cache)
			}
			correct("bank-correction-delete")
			poll(nil, []string{"JUN-02"})
			poll(nil, nil)
			if _, err := h.SetOpeningCash(ctx, "2024-01-01", planning.USDFromCents(100000), ""); err != nil {
				t.Fatal(err)
			}
			poll(nil, nil)
			for _, c := range []planning.BankRegisterCursor{
				{Destination: "savings", Sequence: cursor.Sequence, Checkpoint: cursor.Checkpoint},
				{Destination: "checking", Sequence: cursor.Sequence + 1},
				{Destination: "checking", Sequence: cursor.Sequence, Checkpoint: "stale"},
			} {
				if _, err := h.BankRegisterChanges(ctx, planning.BankRegisterChangesRequest{Destination: "checking", Cursor: &c}); err == nil {
					t.Fatal("accepted invalid cursor", c)
				}
			}
		})
	}
}

func TestRegisterCursorWithStatementBalances(t *testing.T) {
	ctx := t.Context()
	h, err := planning.Open(ctx, filepath.Join(t.TempDir(), "checked.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	q := planning.BankRegisterChangesRequest{Destination: "checking"}
	first, err := h.BankRegisterChanges(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	q.Cursor = &first.Cursor
	bad := bankFixture[planning.BankStatementRequest](t, "bank-csv-mismatch")
	if _, err = h.ImportBankStatement(ctx, bad); err == nil {
		t.Fatal("accepted a statement with two offsetting balance errors")
	}
	page, err := h.BankRegisterChanges(ctx, q)
	if err != nil || page.Cursor != first.Cursor || len(page.Upserts)+len(page.Removed) != 0 {
		t.Fatal("failed import advanced the cursor", page, err)
	}
	good := bankFixture[planning.BankStatementRequest](t, "bank-csv-checked")
	if _, err = h.ImportBankStatement(ctx, good); err != nil {
		t.Fatal(err)
	}
	page, err = h.BankRegisterChanges(ctx, q)
	if err != nil || len(page.Upserts) != 3 || len(page.Removed) != 0 {
		t.Fatal(page, err)
	}
	var cents int64
	for _, row := range page.Upserts {
		cents += row.Posting.Amount.Cents()
	}
	if cents != -705 {
		t.Fatalf("net change was %d cents; expected -705", cents)
	}
	q.Cursor = &page.Cursor
	if _, err = h.ImportBankStatement(ctx, good); err != nil {
		t.Fatal(err)
	}
	retry, err := h.BankRegisterChanges(ctx, q)
	if err != nil || retry.Cursor != page.Cursor || len(retry.Upserts)+len(retry.Removed) != 0 {
		t.Fatal("duplicate import changed the cache", retry, err)
	}
}

// Identical final audit rows do not make the earlier states equivalent.
// The legacy history format can legitimately have equal millisecond timestamps.
func TestRegisterCursorRejectsDivergentPrefix(t *testing.T) {
	ctx := t.Context()
	makeHousehold := func(debit string) *planning.Household {
		store := memory.New()
		h, err := planning.WithStore(store)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { h.Close() })
		q := bankFixture[planning.BankStatementRequest](t, "bank-csv-first")
		q.Statement = strings.Replace(q.Statement, "-75.50", debit, 1)
		if _, err = h.ImportBankStatement(ctx, q); err != nil {
			t.Fatal(err)
		}
		if _, err = h.SetOpeningCash(ctx, "2026-01-01", planning.USDFromCents(100000), ""); err != nil {
			t.Fatal(err)
		}
		// Both branches close with exactly the same event bytes and sequence.
		err = store.Update(ctx, func(w household.Writer) error {
			rows, err := w.Scan("v1/history", household.ScanOptions{Reverse: true, Limit: 1})
			if err != nil {
				return err
			}
			var event map[string]any
			if err = json.Unmarshal(rows[0].Value, &event); err != nil {
				return err
			}
			if event["id"] != "@cash" {
				t.Fatalf("unexpected final event %v", event)
			}
			event["at_ms"] = float64(123456789)
			raw, err := json.Marshal(event)
			if err != nil {
				return err
			}
			return w.Put(household.Key{Collection: "v1/history", Parts: rows[0].Parts}, raw)
		})
		if err != nil {
			t.Fatal(err)
		}
		return h
	}
	left, right := makeHousehold("-75.50"), makeHousehold("-75.51")
	q := planning.BankRegisterChangesRequest{Destination: "checking"}
	first, err := left.BankRegisterChanges(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	other, err := right.BankRegisterChanges(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	if first.Cursor.Sequence != other.Cursor.Sequence || first.Upserts[0].Posting.Amount.Cents() != -7550 || other.Upserts[0].Posting.Amount.Cents() != -7551 {
		t.Fatal(first, other)
	}
	q.Cursor = &first.Cursor
	if _, err = right.BankRegisterChanges(ctx, q); err == nil {
		t.Fatal("accepted a divergent prefix with an identical final event")
	}
}

func TestRegisterInheritedCategoryChanges(t *testing.T) {
	ctx := t.Context()
	h, err := planning.WithStore(memory.New())
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	e := planning.Entry{ID: "bill", Name: "Fixture debit", Kind: planning.Expense, Category: "utilities", Amount: planning.USDFromCents(7550), Frequency: planning.Once, StartDate: "2024-01-16"}
	rev, err := h.SaveEntry(ctx, e, "")
	if err != nil {
		t.Fatal(err)
	}
	q := bankFixture[planning.BankStatementRequest](t, "bank-statement")
	if _, err = h.ImportBankStatement(ctx, q); err != nil {
		t.Fatal(err)
	}
	request := planning.BankRegisterChangesRequest{Destination: "checking"}
	full, err := h.BankRegisterChanges(ctx, request)
	if err != nil {
		t.Fatal(err)
	}
	if got := full.Upserts[1].Posting.Allocations; len(got) != 1 || got[0].Category != "utilities" {
		t.Fatal(full)
	}
	request.Cursor = &full.Cursor
	for _, category := range []string{"pending", "housing"} {
		e.Category = category
		rev, err = h.SaveEntry(ctx, e, rev)
		if err != nil {
			t.Fatal(err)
		}
	}
	delta, err := h.BankRegisterChanges(ctx, request)
	if err != nil {
		t.Fatal(err)
	}
	if len(delta.Upserts) != 1 || len(delta.Removed) != 0 {
		t.Fatal(delta)
	}
	got := delta.Upserts[0].Posting
	if got.FITID != "JUN-02" || got.Revision != full.Upserts[1].Posting.Revision || len(got.Allocations) != 1 || got.Allocations[0].Category != "housing" || got.Allocations[0].Amount.Cents() != 7550 {
		t.Fatal(got)
	}
}

func TestRegisterCursorAcrossHistoryPages(t *testing.T) {
	ctx := t.Context()
	h, err := planning.WithStore(memory.New())
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	request := planning.BankRegisterChangesRequest{Destination: "checking"}
	first, err := h.BankRegisterChanges(ctx, request)
	if err != nil {
		t.Fatal(err)
	}
	var revision planning.Revision
	for c := int64(1); c <= 256; c++ {
		revision, err = h.SetOpeningCash(ctx, "2026-01-01", planning.USDFromCents(c), revision)
		if err != nil {
			t.Fatal(err)
		}
	}
	middle, err := h.BankRegisterChanges(ctx, request)
	if err != nil || middle.Cursor.Sequence != 256 {
		t.Fatal(middle, err)
	}
	q := bankFixture[planning.BankStatementRequest](t, "bank-csv-first")
	if _, err = h.ImportBankStatement(ctx, q); err != nil {
		t.Fatal(err)
	}
	for _, cursor := range []planning.BankRegisterCursor{first.Cursor, middle.Cursor} {
		request.Cursor = &cursor
		page, err := h.BankRegisterChanges(ctx, request)
		if err != nil || len(page.Upserts) != 2 || page.Upserts[0].Posting.Amount.Cents() != -7550 || page.Upserts[1].Posting.Amount.Cents() != 20000 {
			t.Fatal(page, err)
		}
	}
}
