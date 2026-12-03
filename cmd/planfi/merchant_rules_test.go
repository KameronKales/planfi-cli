package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/planning"
)

func readMerchantExample[T any](t *testing.T, stem string) T {
	t.Helper()
	var out T
	b, err := os.ReadFile("../../examples/" + stem + ".json")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestMerchantRuleLifecycle(t *testing.T) {
	for _, backend := range []string{"memory", "sqlite", "postgres"} {
		t.Run(backend, func(t *testing.T) {
			ctx := t.Context()
			var h *planning.Household
			var err error
			path := filepath.Join(t.TempDir(), "book.sqlite")
			switch backend {
			case "memory":
				h, err = planning.WithStore(memory.New())
			case "sqlite":
				h, err = planning.Open(ctx, path)
			case "postgres":
				h, err = planning.Open(ctx, disposablePostgres(t))
			}
			if err != nil {
				t.Fatal(err)
			}
			defer func() { h.Close() }()
			_, err = h.SetOpeningCash(ctx, "2024-01-01", planning.USDFromCents(50000), "")
			if err != nil {
				t.Fatal(err)
			}
			first := readMerchantExample[planning.BankStatementRequest](t, "merchant-first")
			next := readMerchantExample[planning.BankStatementRequest](t, "merchant-next")
			rule := readMerchantExample[planning.MerchantRule](t, "merchant-rule")
			rule.PayeeContains = "ROWAN    market"
			r, err := h.SaveMerchantRule(ctx, rule)
			if err != nil || r.Revision == "" {
				t.Fatal(r, err)
			}
			if _, err = h.SaveMerchantRule(ctx, rule); !errors.Is(err, planning.ErrRevisionConflict) {
				t.Fatal("duplicate create", err)
			}
			a, err := h.ImportBankStatement(ctx, first)
			if err != nil || a.Rows[0].MerchantRule != nil {
				t.Fatal(a, err)
			}
			preview, err := h.PreviewBankStatement(ctx, next)
			if err != nil || !preview.Ready || preview.Rows[0].MerchantRule == nil || preview.Rows[0].MerchantRule.Revision != r.Revision || preview.Rows[0].Allocations[0].Amount.Cents() != 4800 {
				t.Fatal(preview, err)
			}
			next.RuleSetRevision = preview.RuleSetRevision
			r.Disabled = true
			disabled, err := h.SaveMerchantRule(ctx, r)
			if err != nil {
				t.Fatal(err)
			}
			if _, err = h.SaveMerchantRule(ctx, r); !errors.Is(err, planning.ErrRevisionConflict) {
				t.Fatal("stale edit", err)
			}
			if _, err = h.ImportBankStatement(ctx, next); !errors.Is(err, planning.ErrRevisionConflict) {
				t.Fatal("stale preview", err)
			}
			next.RuleSetRevision = ""
			p, err := h.PreviewBankStatement(ctx, next)
			if err != nil || len(p.Rows[0].Allocations) != 0 {
				t.Fatal(p, err)
			}
			disabled.Disabled = false
			r, err = h.SaveMerchantRule(ctx, disabled)
			if err != nil {
				t.Fatal(err)
			}
			if backend == "sqlite" {
				if err = h.Close(); err != nil {
					t.Fatal(err)
				}
				h, err = planning.Open(ctx, path)
				if err != nil {
					t.Fatal(err)
				}
			}
			list, err := h.MerchantRules(ctx)
			if err != nil || len(list) != 1 || list[0] != r {
				t.Fatal(list, err)
			}
			for i := 0; i < 2; i++ {
				report, err := h.ImportBankStatement(ctx, next)
				if err != nil {
					t.Fatal(err)
				}
				row := report.Rows[0]
				if row.Payee != "Rowan Market POS 0002" || row.Amount.Cents() != -4800 || row.MerchantRule == nil || row.MerchantRule.Revision != r.Revision || i == 1 && row.Status != "duplicate" {
					t.Fatal(row)
				}
			}
			s, err := h.CategorySpending(ctx, planning.CategorySpendingRequest{Month: "2024-01"})
			if err != nil || len(s.Postings) != 2 || s.Postings[1].MerchantRule == nil || s.Postings[1].MerchantRule.Revision != r.Revision || len(s.Categories) != 1 || s.Categories[0].Net.Cents() != 8000 {
				t.Fatal(s, err)
			}
			month, err := h.MonthlyBudget(ctx, "2024-01")
			if err != nil {
				t.Fatal(err)
			}
			if close, ok := month.Closing.Value(); !ok || close.Cents() != 42000 {
				t.Fatal(month)
			}
			_, err = h.AttributeBankPosting(ctx, planning.AttributeBankPostingRequest{FITID: "MARKET02", Destination: "checking", Revision: s.Postings[1].Revision, Allocations: []planning.PostingAllocation{{Category: "other", Amount: planning.USDFromCents(4800)}}})
			if err != nil {
				t.Fatal(err)
			}
			replay, err := h.ImportBankStatement(ctx, next)
			if err != nil || replay.Rows[0].Allocations[0].Category != "other" || replay.Rows[0].MerchantRule != nil {
				t.Fatal(replay, err)
			}
			next.Statement = strings.Replace(next.Statement, "-48.00", "-47.00", 1)
			if _, err = h.ImportBankStatement(ctx, next); err == nil {
				t.Fatal("conflicting replay was accepted")
			}
		})
	}
}

func TestMerchantRuleExceptions(t *testing.T) {
	ctx := t.Context()
	h, err := planning.WithStore(memory.New())
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	rule := readMerchantExample[planning.MerchantRule](t, "merchant-rule")
	if _, err = h.SaveMerchantRule(ctx, rule); err != nil {
		t.Fatal(err)
	}
	next := readMerchantExample[planning.BankStatementRequest](t, "merchant-next")
	preview := func(q planning.BankStatementRequest) planning.BankStatementRow {
		t.Helper()
		p, err := h.PreviewBankStatement(ctx, q)
		if err != nil {
			t.Fatal(err)
		}
		return p.Rows[0]
	}
	for _, q := range []planning.BankStatementRequest{
		{Destination: "other", BankID: next.BankID, AccountID: next.AccountID, Statement: next.Statement},
		{Destination: next.Destination, BankID: next.BankID, AccountID: next.AccountID, Statement: strings.Replace(next.Statement, "Rowan Market", "Another store", 1)},
		{Destination: next.Destination, BankID: next.BankID, AccountID: next.AccountID, Statement: strings.NewReplacer("DEBIT", "CREDIT", "-48.00", "48.00").Replace(next.Statement)},
	} {
		row := preview(q)
		if row.MerchantRule != nil || len(row.Allocations) != 0 || row.Status != "new" {
			t.Fatal(row)
		}
	}
	xfer := next
	xfer.Statement = strings.Replace(next.Statement, "DEBIT", "XFER", 1)
	if row := preview(xfer); row.Status != "conflict" || row.MerchantRule != nil {
		t.Fatal(row)
	}
	xfer.Transfers = map[string]planning.BankTransferSelection{"MARKET02": {ID: "owned-transfer", Counterparty: "savings"}}
	if row := preview(xfer); row.Status != "transfer-pending" || row.MerchantRule != nil {
		t.Fatal(row)
	}
	refund := next
	refund.Statement = strings.NewReplacer("DEBIT", "CREDIT", "-48.00", "48.00").Replace(next.Statement)
	refund.Allocations = map[string][]planning.PostingAllocation{"MARKET02": {{Category: "refund", Amount: planning.USDFromCents(4800)}}}
	if row := preview(refund); row.MerchantRule != nil || row.Allocations[0].Category != "refund" {
		t.Fatal(row)
	}

	other := rule
	other.ID = "another-rule"
	other.Destination = ""
	other.Category = "meals"
	if _, err = h.SaveMerchantRule(ctx, other); err != nil {
		t.Fatal(err)
	}
	if row := preview(next); row.Status != "conflict" || !slices.Equal(row.ConflictingRules, []string{"another-rule", "rowan-market"}) {
		t.Fatal(row)
	}
	if _, err = h.ImportBankStatement(ctx, next); err == nil {
		t.Fatal("overlapping rules imported")
	}
	s, err := h.CategorySpending(ctx, planning.CategorySpendingRequest{Month: "2024-01"})
	if err != nil || len(s.Postings) != 0 {
		t.Fatal(s, err)
	}
	next.Allocations = map[string][]planning.PostingAllocation{"MARKET02": {{Category: "household", Amount: planning.USDFromCents(4550)}, {Category: "snacks", Amount: planning.USDFromCents(250)}}}
	report, err := h.ImportBankStatement(ctx, next)
	if err != nil || report.Rows[0].MerchantRule != nil || len(report.Rows[0].Allocations) != 2 {
		t.Fatal(report, err)
	}
	next.Allocations = nil
	row := preview(next)
	if row.Status != "duplicate" || len(row.Allocations) != 2 || row.Allocations[0].Amount.Cents() != 4550 {
		t.Fatal(row)
	}
	bad := rule
	bad.ID = "unsafe/id"
	if _, err = h.SaveMerchantRule(ctx, bad); err == nil {
		t.Fatal("invalid rule ID accepted")
	}
	bad = rule
	bad.PayeeContains = "   "
	if _, err = h.SaveMerchantRule(ctx, bad); err == nil {
		t.Fatal("blank merchant accepted")
	}
}

func TestMerchantRuleKeepsMatchedScheduleCategory(t *testing.T) {
	ctx := t.Context()
	h, err := planning.WithStore(memory.New())
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	q := readMerchantExample[planning.BankStatementRequest](t, "merchant-next")
	r := readMerchantExample[planning.MerchantRule](t, "merchant-rule")
	if _, err = h.SaveMerchantRule(ctx, r); err != nil {
		t.Fatal(err)
	}
	_, err = h.SaveEntry(ctx, planning.Entry{ID: "weekly", Name: "Rowan Market POS 0002", Kind: planning.Expense, Frequency: planning.Once, StartDate: "2024-01-16", Category: "scheduled", Amount: planning.USDFromCents(4800)}, "")
	if err != nil {
		t.Fatal(err)
	}
	a, err := h.ImportBankStatement(ctx, q)
	if err != nil || a.Rows[0].Status != "matched" || a.Rows[0].MerchantRule != nil {
		t.Fatal(a, err)
	}
	s, err := h.CategorySpending(ctx, planning.CategorySpendingRequest{Month: "2024-01"})
	if err != nil || len(s.Categories) != 1 || s.Categories[0].Category != "scheduled" || s.Net.Cents() != 4800 {
		t.Fatal(s, err)
	}
}
