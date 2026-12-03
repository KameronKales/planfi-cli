package planning_test

import (
	"context"
	"errors"
	"math"
	"reflect"
	"testing"

	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/planning"
)

func fundingWindowHousehold(t *testing.T) (*planning.Household, planning.InvestableSurplusRequest) {
	t.Helper()
	ctx := t.Context()
	usd := planning.USDFromCents
	h, err := planning.WithStore(memory.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { h.Close() })
	const start = "2026-01-01"
	account := planning.InvestmentAccount{ID: "joint-broker", Name: "Joint brokerage", Institution: "Example custodian", Owners: []string{"ash"}, Kind: "brokerage", AsOf: start, Balance: planning.KnownBalance(usd(10007))}
	if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{Account: account}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.SetOpeningCash(ctx, start, usd(250000), ""); err != nil {
		t.Fatal(err)
	}
	rent := planning.Entry{ID: "rent", Name: "Rent", Kind: "expense", Frequency: "once", StartDate: "2026-01-05", Amount: usd(110000)}
	if _, err := h.SaveEntry(ctx, rent, ""); err != nil {
		t.Fatal(err)
	}
	q := planning.InvestableSurplusRequest{Date: start, ThroughDate: "2026-01-31", AccountID: account.ID, ReserveFloor: new(usd(100000)), ShareBps: new(5000),
		FundingSource: &planning.SurplusFundingSource{AccountID: "checking", TargetTransfer: new(usd(20000)), Accounts: []planning.CashAccount{
			{ID: "checking", ReserveFloor: usd(10000), OpeningCash: &planning.DatedCash{Date: start, Amount: usd(120000)}, Entries: []planning.Entry{rent}},
			{ID: "savings", OpeningCash: &planning.DatedCash{Date: start, Amount: usd(130000)}},
		}, Transfers: []planning.CashTransfer{{ID: "top-up", Date: "2026-01-07", From: "savings", To: "checking", Amount: usd(60000)}}},
	}
	return h, q
}

func TestFundingSourceTransferWindows(t *testing.T) {
	h, q := fundingWindowHousehold(t)
	ctx := t.Context()
	usd := planning.USDFromCents
	before, _ := h.InvestmentAccount(ctx, q.AccountID)
	quote := func() planning.InvestableSurplusResult {
		t.Helper()
		r, err := h.InvestableSurplus(ctx, q)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	fn := q.FundingSource
	late := quote()
	if late.ProposedTransfer != usd(0) || late.LimitingDate != "2026-01-05" || late.Surplus != usd(40000) {
		t.Fatal(late)
	}
	f := late.FundingSource
	if f.LimitingDate != "2026-01-05" || f.ClosingCash != usd(10000) || f.Available != usd(0) || f.HouseholdShare != usd(20000) || f.LimitingConstraint != "source" {
		t.Fatal(f)
	}
	if f.Target.Status != "feasible" || f.Target.EarliestDate != "2026-01-07" || *f.Target.Capacity != usd(20000) || f.Target.HouseholdLimitingDate != "2026-01-07" || f.Target.SourceLimitingDate != "2026-01-07" || f.Target.LimitingConstraint != "household" {
		t.Fatal(f.Target)
	}
	q.ThroughDate = "2026-01-06"
	if r := quote(); r.FundingSource.Target.Status != "not_feasible" || r.FundingSource.Target.EarliestDate != "" || r.FundingSource.Target.Capacity != nil {
		t.Fatal(r.FundingSource)
	}
	q.ThroughDate = "2026-01-07"
	if r := quote(); r.FundingSource.Target.EarliestDate != q.ThroughDate {
		t.Fatal(r.FundingSource.Target)
	}
	fn.Transfers[0].Date = "2026-01-04"
	r := quote()
	if r.ProposedTransfer != usd(20000) || r.FundingSource.Available != usd(60000) || r.FundingSource.LimitingConstraint != "household" || r.FundingSource.Target.EarliestDate != q.Date {
		t.Fatal(r)
	}
	// One $100.07 source buffer is already less than half of $400 household
	// headroom; applying the share to the source again would lose $50.04.
	fn.Transfers[0].Amount = usd(10007)
	fn.TargetTransfer = new(usd(10007))
	r = quote()
	if r.ProposedTransfer != usd(10007) || r.FundingSource.Target.EarliestDate != q.Date || *r.FundingSource.Target.Capacity != usd(10007) {
		t.Fatal(r)
	}
	fn.TargetTransfer = new(usd(10008))
	if r := quote(); r.FundingSource.Target.Status != "not_feasible" {
		t.Fatal(r.FundingSource.Target)
	}
	fn.Transfers[0].Amount = usd(20000)
	fn.TargetTransfer = nil
	if r := quote(); r.FundingSource.LimitingConstraint != "both" || r.FundingSource.Target != nil {
		t.Fatal(r)
	}
	// Restricting the quote to one date excludes the later rent and top-up.
	q.Date, q.ThroughDate = "2026-01-02", "2026-01-02"
	if r := quote(); r.ProposedTransfer != usd(75000) || r.FundingSource.LimitingDate != q.Date {
		t.Fatal(r)
	}
	after, _ := h.InvestmentAccount(ctx, q.AccountID)
	if !reflect.DeepEqual(before, after) {
		t.Fatalf("quote modified brokerage: before=%v after=%v", before, after)
	}
}

func TestFundingSourceReconcilesEveryClose(t *testing.T) {
	h, q := fundingWindowHousehold(t)
	usd := planning.USDFromCents
	expect := func(path string) {
		t.Helper()
		_, err := h.InvestableSurplus(t.Context(), q)
		if got, ok := planning.InputPointer(err); !ok || got != path {
			t.Fatalf("got %v at %q, want %s", err, got, path)
		}
	}
	s := q.FundingSource
	s.Accounts[0].Entries[0].StartDate = "2026-01-06" // January 1 and 31 totals still match.
	expect("/fundingSource/accounts")
	s.Accounts[0].Entries[0].StartDate = "2026-01-05"
	s.Accounts[1].OpeningCash = nil
	expect("/fundingSource/accounts/1/openingCash")
	s.Accounts[1].OpeningCash = &planning.DatedCash{Date: q.Date, Amount: usd(0)}
	s.Accounts[0].OpeningCash.Amount = usd(250000)
	s.Transfers = nil
	if _, err := h.InvestableSurplus(t.Context(), q); err != nil {
		t.Fatalf("known zero failed: %v", err)
	}
	s.AccountID = "undocumented"
	expect("/fundingSource/accountId")
	s.AccountID = "checking"
	s.Accounts[1].ID = q.AccountID
	expect("/fundingSource/accounts/1/id")
	s.Accounts[1].ID = "checking"
	expect("/fundingSource/accounts/1/id")
	s.Accounts[1].ID = "savings"
	s.TargetTransfer = new(usd(0))
	expect("/fundingSource/targetTransfer")
	s.TargetTransfer = new(usd(1))
	s.Transfers = []planning.CashTransfer{{ID: "bad", From: "savings", To: "outside", Date: q.Date, Amount: usd(1)}}
	expect("/fundingSource/transfers/0/to")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := h.InvestableSurplus(ctx, q); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestFundingSourceIgnoresUnquotedFuturePostings(t *testing.T) {
	h, q := fundingWindowHousehold(t)
	// An arithmetic overflow on January 30 cannot invalidate a January 1–6 quote.
	q.ThroughDate = "2026-01-06"
	saving := &q.FundingSource.Accounts[1]
	saving.ReserveFloor = planning.USDFromCents(math.MaxInt64)
	// A 1-cent overdraft would put the saved projection more than MaxInt64
	// cents below this explicit account floor.
	saving.Entries = []planning.Entry{{ID: "later", Name: "Outside the horizon", Kind: "expense", Frequency: "once", StartDate: "2026-01-30", Amount: planning.USDFromCents(130001)}}
	r, err := h.InvestableSurplus(t.Context(), q)
	if err != nil || r.ProposedTransfer.Cents() != 0 {
		t.Fatal(r, err)
	}
	q.ThroughDate = "2026-01-30"
	if _, err := h.InvestableSurplus(t.Context(), q); err == nil {
		t.Fatal("in-range operating cash overflow must fail")
	}
}
