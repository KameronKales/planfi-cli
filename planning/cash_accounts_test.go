package planning_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/KameronKales/planfi-cli/examples"
	"github.com/KameronKales/planfi-cli/planning"
)

func accountSample(t *testing.T) planning.AccountCashRequest {
	t.Helper()
	var q planning.AccountCashRequest
	if err := json.Unmarshal([]byte(examples.AccountCash), &q); err != nil {
		t.Fatal(err)
	}
	return q
}

func TestCashAccountTransfers(t *testing.T) {
	q := accountSample(t)
	project := func() planning.AccountCashForecast {
		r, err := planning.ProjectAccountCash(t.Context(), q)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	report := project()
	for day, h := range report.Household {
		want := int64(230000)
		if day >= 4 {
			want = 149993
		}
		cash, ok := h.Closing.Value()
		if !ok || cash.Cents() != want {
			t.Fatal(h)
		}
	}
	checking := report.Accounts["checking"]
	b := checking.Reserve.Breaches[0]
	if b.From != "2030-01-05" || b.Through != "2030-01-06" || b.RecoveredOn != "2030-01-07" || b.PeakGap.Cents() != 50007 {
		t.Fatal(b)
	}
	in := checking.Days[6].Postings[0]
	out := report.Accounts["savings"].Days[6].Postings[0]
	if in.ID != out.ID || in.Kind != "transfer" || out.Kind != "transfer" || in.Amount.Cents() != 60000 || out.Amount.Cents() != -60000 || report.Household[6].NetChange.Cents() != 0 {
		t.Fatal(in, out)
	}
	q.Transfers[0].Date = "2030-01-05"
	early := project()
	if early.Accounts["checking"].Reserve.DaysBelow != 0 || early.Household[4] != report.Household[4] {
		t.Fatal(early.Household[4])
	}

	q.Month = "2030-02"
	later := project()
	v, _ := later.Accounts["checking"].Days[0].Opening.Value()
	if v.Cents() != 9993 {
		t.Fatal(v)
	}
	q.Accounts[1].OpeningCash = nil
	unknown := project()
	if _, ok := unknown.Household[0].Closing.Value(); ok || unknown.Accounts["checking"].Reserve == nil {
		t.Fatal(unknown.Household[0])
	}
	q.Accounts[1].OpeningCash = &planning.DatedCash{Date: "2030-02-02", Amount: planning.USDFromCents(0)}
	partial := project()
	v, ok := partial.Household[1].Closing.Value()
	if !ok || v.Cents() != 9993 {
		t.Fatal(partial.Household[1])
	}
	if _, ok := partial.Household[0].Closing.Value(); ok {
		t.Fatal(partial.Household[0])
	}
}

func TestRejectCashAccountErrors(t *testing.T) {
	cases := map[string]func(*planning.AccountCashRequest){
		"/accounts":                       func(q *planning.AccountCashRequest) { q.Accounts = nil },
		"/accounts/1/id":                  func(q *planning.AccountCashRequest) { q.Accounts[1].ID = q.Accounts[0].ID },
		"/accounts/1/reserveFloor":        func(q *planning.AccountCashRequest) { q.Accounts[1].ReserveFloor = planning.USDFromCents(-1) },
		"/accounts/0/entries/0/startDate": func(q *planning.AccountCashRequest) { q.Accounts[0].Entries[0].StartDate = "2030-02-30" },
		"/transfers/1/id":                 func(q *planning.AccountCashRequest) { q.Transfers = append(q.Transfers, q.Transfers[0]) },
		"/transfers/0/from":               func(q *planning.AccountCashRequest) { q.Transfers[0].From = "absent" },
		"/transfers/0/to":                 func(q *planning.AccountCashRequest) { q.Transfers[0].To = q.Transfers[0].From },
		"/transfers/0/amount":             func(q *planning.AccountCashRequest) { q.Transfers[0].Amount = planning.USD{} },
		"/transfers/0/date":               func(q *planning.AccountCashRequest) { q.Transfers[0].Date = "2030-02-30" },
		"/throughMonth":                   func(q *planning.AccountCashRequest) { q.ThroughMonth = "2029-12" },
	}
	for ptr, edit := range cases {
		q := accountSample(t)
		edit(&q)
		out, err := planning.ProjectAccountCash(t.Context(), q)
		if got, _ := planning.InputPointer(err); got != ptr || !errors.Is(err, planning.ErrInvalidInput) || out.Accounts != nil {
			t.Fatal(ptr, got, err)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := planning.ProjectAccountCash(ctx, accountSample(t)); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
