package planning

import (
	"math"
	"slices"
	"testing"

	"github.com/KameronKales/planfi-cli/household/memory"
)

func TestStoredSecurityReport(t *testing.T) {
	h, err := WithStore(memory.New())
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	ctx := t.Context()
	mark := func(day string, revision Revision, a, b int64) {
		_, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{Revision: revision, Account: InvestmentAccount{
			ID: "family", Name: "Family", Owners: []string{"Sam"}, Institution: "Synthetic", Kind: "brokerage",
			AsOf: day, Balance: KnownBalance(USDFromCents(a + b)), Holdings: []InvestmentHolding{{Name: "Alpha", Symbol: "A", Value: USDFromCents(a)}, {Name: "Beta", Symbol: "B", Value: USDFromCents(b)}},
		}})
		if err != nil {
			t.Fatal(err)
		}
	}
	q := SecurityReportRequest{AccountIDs: []string{"family"}, From: "2024-12-31", Through: "2025-12-31", CompleteRecords: true}
	mark(q.From, "", 5000, 5000)
	mark(q.Through, "1", 6500, 4500)
	q.View = SecurityReportView{Outcome: "loss", SymbolContains: " b ", ClosingValue: "positive"}
	r, err := h.SecurityReport(ctx, q)
	if err != nil || len(r.Rows) != 1 || r.Rows[0].Symbol != "B" || r.FilteredGain != KnownBalance(USDFromCents(-500)) || r.HouseholdGain != KnownBalance(USDFromCents(1000)) || r.RemainingGain != KnownBalance(USDFromCents(0)) || r.SecurityCount != 2 {
		t.Fatal(r, err)
	}
	mark(q.Through, "2", 5500, 5500)
	r, err = h.SecurityReport(ctx, q)
	if err != nil || len(r.Rows) != 0 || r.FilteredGain != KnownBalance(USDFromCents(0)) || r.HouseholdGain != KnownBalance(USDFromCents(1000)) {
		t.Fatal(r, err)
	}
	q.View = SecurityReportView{SortBy: "gain", Direction: "descending"}
	r, err = h.SecurityReport(ctx, q)
	if err != nil || len(r.Rows) != 2 || r.Rows[0].Symbol != "A" || r.Rows[1].Symbol != "B" {
		t.Fatal(r, err)
	}
	q.Through = "2026-01-01"
	r, err = h.SecurityReport(ctx, q)
	if err != nil || r.Unavailable == "" || r.FilteredGain != (Balance{}) || r.HouseholdGain != (Balance{}) {
		t.Fatal(r, err)
	}
	q.CompleteRecords = false
	if _, err = h.SecurityReport(ctx, q); err == nil {
		t.Fatal("accepted incomplete records")
	}
}

func TestSecurityReportOrdering(t *testing.T) {
	one := 0.01
	rows := []SecurityContribution{{Symbol: "B", Gain: USDFromCents(math.MaxInt64), Closing: USDFromCents(0)}, {Symbol: "C", Gain: USDFromCents(math.MaxInt64 - 1), AnnualizedMoneyWeightedReturn: &one, Closing: USDFromCents(1)}, {Symbol: "A", Gain: USDFromCents(-1), AnnualizedMoneyWeightedReturn: &one, Closing: USDFromCents(2)}}
	for _, test := range []struct{ by, dir, want string }{
		{"symbol", "descending", "CBA"}, {"opening", "ascending", "ABC"}, {"closing", "ascending", "BCA"}, {"gain", "descending", "BCA"},
		{"personalReturn", "ascending", "ACB"}, {"personalReturn", "descending", "ACB"},
	} {
		v := SecurityReportView{SortBy: test.by, Direction: test.dir}
		slices.SortFunc(rows, v.compare)
		if rows[0].Symbol+rows[1].Symbol+rows[2].Symbol != test.want {
			t.Fatal(test, rows)
		}
	}
	if !(SecurityReportView{ClosingValue: "zero"}).includes(rows[2]) || (SecurityReportView{ClosingValue: "positive"}).includes(rows[2]) {
		t.Fatal(rows)
	}
	for _, v := range []SecurityReportView{{SortBy: "bogus"}, {Direction: "sideways"}, {Outcome: "skip"}, {ClosingValue: "sold"}} {
		if v.normalize() == nil {
			t.Fatalf("accepted %+v", v)
		}
	}
}
