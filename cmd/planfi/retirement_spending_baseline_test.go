package main

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/planning"
)

type baselineFixture struct {
	Statement planning.BankStatementRequest
	Closes    []planning.BankReconciliationRequest
	Query     planning.RetirementSpendingBaselineRequest
	Plan      planning.Plan
}

func TestRetirementSpendingBaseline(t *testing.T) {
	for _, store := range []string{"memory", "sqlite", "postgres"} {
		t.Run(store, func(t *testing.T) {
			ctx := t.Context()
			var h *planning.Household
			var err error
			if store == "memory" {
				h, err = planning.WithStore(memory.New())
			} else {
				db := filepath.Join(t.TempDir(), "house.sqlite")
				if store == "postgres" {
					db = disposablePostgres(t)
				}
				h, err = planning.Open(ctx, db)
			}
			if err != nil {
				t.Fatal(err)
			}
			defer h.Close()
			f := bankFixture[baselineFixture](t, "retirement-spending-baseline")
			importStatement := func(s planning.BankStatementRequest) {
				t.Helper()
				if _, e := h.ImportBankStatement(ctx, s); e != nil {
					t.Fatal(e)
				}
			}
			reconcile := func(r planning.BankReconciliationRequest) {
				t.Helper()
				if _, e := h.FinishBankReconciliation(ctx, r); e != nil {
					t.Fatal(e)
				}
			}
			importStatement(f.Statement)
			q := f.Query
			check := func(status string, annualCents int64) planning.RetirementSpendingBaselineResult {
				t.Helper()
				r, e := h.RetirementSpendingBaseline(ctx, q)
				if e != nil || r.Status != status {
					t.Fatalf("want %s, got %+v, %v", status, r, e)
				}
				if annualCents < 0 && r.DesiredAnnualSpend != nil || annualCents >= 0 && (r.DesiredAnnualSpend == nil || r.DesiredAnnualSpend.Cents() != annualCents) {
					t.Fatalf("want annual cents %d, got %+v", annualCents, r)
				}
				return r
			}
			if r := check("incomplete", -1); r.Months[0].Coverage[0].Status != "missing-statement" {
				t.Fatal(r)
			}
			reconcile(f.Closes[0])
			reconcile(f.Closes[1])
			r := check("complete", 630000)
			if r.ObservedNet.Cents() != 105000 || r.Months[0].Net.Cents() != 60000 || r.Months[1].Net.Cents() != 45000 {
				t.Fatal(r)
			}
			f.Plan.DesiredAnnualSpend = r.DesiredAnnualSpend
			rows, e := planning.Forecast(ctx, f.Plan, 1)
			if e != nil || rows[1].RetirementSpending.Required.Cents() != 52500 {
				t.Fatal(rows, e)
			}
			q.Categories = []string{"one-time", "groceries"}
			check("complete", 1230000)
			q = f.Query
			q.FirstMonth = "2026-02"
			check("complete", 540000)
			q = f.Query
			q.LastMonth = "2026-03"
			check("incomplete", -1)
			reconcile(f.Closes[2])
			check("complete", 420000)
			q.FirstMonth = "2026-03"
			check("complete", 0)
			q = f.Query
			extra := f.Statement
			extra.Statement = "Date,Merchant,Amount,Reference\n2026-01-18,New debit,-0.07,LATE\n"
			extra.Allocations = map[string][]planning.PostingAllocation{"LATE": {{Category: "groceries", Amount: planning.USDFromCents(7)}}}
			importStatement(extra)
			if late := check("incomplete", -1); late.Months[0].Coverage[0].Status != "unreconciled-posting" {
				t.Fatal(late)
			}
			reconcile(planning.BankReconciliationRequest{Destination: "checking", Date: "2026-04-30", BankClose: new(planning.USDFromCents(94993))})
			check("complete", 630042)
			s, e := h.CategorySpending(ctx, planning.CategorySpendingRequest{Month: "2026-01"})
			if e != nil {
				t.Fatal(e)
			}
			post := s.Postings[len(s.Postings)-1]
			_, e = h.AttributeBankPosting(ctx, planning.AttributeBankPostingRequest{Destination: "checking", FITID: post.FITID, Revision: post.Revision, Allocations: []planning.PostingAllocation{{Category: "one-time", Amount: planning.USDFromCents(7)}}})
			if e != nil {
				t.Fatal(e)
			}
			check("complete", 630000)
			other := extra
			other.AccountID = "elsewhere"
			other.Destination = "other"
			importStatement(other)
			q.Destinations = []string{"checking", "other"}
			check("incomplete", -1)
			q = f.Query
			check("complete", 630000)
			for _, invalid := range []planning.RetirementSpendingBaselineRequest{
				{FirstMonth: "2026-01", LastMonth: "2025-12"}, {FirstMonth: "2026-01", LastMonth: "2026-02"},
				{FirstMonth: q.FirstMonth, LastMonth: q.LastMonth, Categories: []string{"groceries", "groceries"}, Destinations: q.Destinations},
				{FirstMonth: q.FirstMonth, LastMonth: q.LastMonth, Categories: []string{"typo"}, Destinations: q.Destinations},
				{FirstMonth: q.FirstMonth, LastMonth: q.LastMonth, Categories: q.Categories, Destinations: []string{"typo"}},
			} {
				if _, e := h.RetirementSpendingBaseline(ctx, invalid); e == nil {
					t.Fatal("accepted", invalid)
				}
			}
		})
	}
}
func TestBaselinePartialMonthNetRefundAndRounding(t *testing.T) {
	f := bankFixture[baselineFixture](t, "retirement-spending-baseline")
	ctx := t.Context()
	for _, tc := range []struct {
		name, opening, amount, close, last, status string
		annual                                     int64
	}{
		{"partial-opening", "2026-01-02", "-100.01", "899.99", "2026-01", "incomplete", -1},
		{"refund", "2026-01-01", "100.01", "1100.01", "2026-01", "net-refunds", -1},
		{"round-last-cent", "2026-01-01", "-100.01", "899.99", "2026-08", "complete", 15002},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, e := planning.WithStore(memory.New())
			if e != nil {
				t.Fatal(e)
			}
			defer h.Close()
			s := f.Statement
			s.Statement = "Date,Merchant,Amount,Reference\n2026-01-15,Grocer," + tc.amount + ",A\n"
			value, e := planning.ParseUSD(strings.TrimPrefix(tc.amount, "-"))
			if e != nil {
				t.Fatal(e)
			}
			s.Allocations = map[string][]planning.PostingAllocation{"A": {{Category: "groceries", Amount: value}}}
			if _, e = h.ImportBankStatement(ctx, s); e != nil {
				t.Fatal(e)
			}
			close, e := planning.ParseUSD(tc.close)
			if e != nil {
				t.Fatal(e)
			}
			if _, e = h.FinishBankReconciliation(ctx, planning.BankReconciliationRequest{Destination: "checking", Opening: &planning.DatedCash{Date: tc.opening, Amount: planning.USDFromCents(100000)}, Date: tc.last + "-31", BankClose: &close}); e != nil {
				t.Fatal(e)
			}
			q := f.Query
			q.LastMonth = tc.last
			got, e := h.RetirementSpendingBaseline(ctx, q)
			if e != nil || got.Status != tc.status || (tc.annual < 0) != (got.DesiredAnnualSpend == nil) {
				t.Fatal(got, e)
			}
			if tc.annual >= 0 && got.DesiredAnnualSpend.Cents() != tc.annual {
				t.Fatal(got)
			}
			if tc.status == "net-refunds" {
				if _, err := h.CreateScenario(ctx, "refund", f.Plan); err != nil {
					t.Fatal(err)
				}
				r, err := h.CompareRetirementSpending(ctx, planning.SpendingChoicesRequest{Scenario: "refund", Months: 1, AnnualSpending: []planning.USD{{}}, ObservedBaseline: &q})
				if err != nil || r.Status != "incomplete_baseline" || r.ObservedBaseline == nil || r.ObservedBaseline.Status != "net-refunds" || r.HighestFeasible != nil || len(r.Choices) != 1 || !r.Choices[0].Feasible {
					t.Fatal(r, err)
				}
			}
		})
	}
}
