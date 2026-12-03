package main

import (
	"encoding/json"
	"fmt"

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
			var h *planning.Household
			var err error
			switch backend {
			case "memory":
				h, err = planning.WithStore(memory.New())
			case "sqlite":
				h, err = planning.Open(ctx, filepath.Join(t.TempDir(), "house.sqlite"))
			case "postgres":
				h, err = planning.Open(ctx, disposablePostgres(t))
			}
			if err != nil {
				t.Fatal(err)
			}
			defer h.Close()
			read := func(c *planning.BankRegisterCursor) planning.BankRegisterChangesResult {
				t.Helper()
				v, err := h.BankRegisterChanges(ctx, planning.BankRegisterChangesRequest{Destination: "checking", Cursor: c})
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
	forged := func(first string) *planning.Household {
		store := memory.New()
		if err := store.Update(ctx, func(w household.Writer) error {
			for i, id := range []string{first, "unrelated-final-edit"} {
				raw, err := json.Marshal(map[string]any{"at_ms": 1, "actor": "local", "id": id, "old_payload": nil, "new_payload": nil})
				if err != nil {
					return err
				}
				key := household.Key{Collection: "v1/history", Parts: []string{fmt.Sprintf("%020d", i+1)}}
				if err = w.Put(key, raw); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		h, err := planning.WithStore(store)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { h.Close() })
		return h
	}
	left, right := forged("paid-a"), forged("paid-b")
	q := planning.BankRegisterChangesRequest{Destination: "checking"}
	first, err := left.BankRegisterChanges(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	q.Cursor = &first.Cursor
	if _, err = right.BankRegisterChanges(ctx, q); err == nil {
		t.Fatal("accepted a divergent prefix with an identical final event")
	}
}
