package main

import (
	"encoding/json"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/planning"
)

type surplusFixture struct {
	Query              planning.InvestableSurplusRequest
	Opening            planning.DatedCash
	Account            planning.SaveInvestmentAccountRequest
	Bill               struct{ Entry planning.Entry }
	Roof, Rent, School planning.CategoryMove
}

func TestInvestableSurplusAcrossStores(t *testing.T) {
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
			f := bankFixture[surplusFixture](t, "investable-surplus")
			before, err := h.SaveInvestmentAccount(ctx, f.Account)
			if err != nil {
				t.Fatal(err)
			}
			q := f.Query
			if _, err = h.InvestableSurplus(ctx, q); err == nil {
				t.Fatal("unknown cash")
			}
			if _, err = h.SetOpeningCash(ctx, f.Opening.Date, f.Opening.Amount, ""); err != nil {
				t.Fatal(err)
			}
			if _, err = h.SaveEntry(ctx, f.Bill.Entry, ""); err != nil {
				t.Fatal(err)
			}
			check := func(date string, free, proposal int64) {
				t.Helper()
				got, e := h.InvestableSurplus(ctx, q)
				if e != nil || got.LimitingDate != date || got.UnreservedCash.Cents() != free || got.ProposedTransfer.Cents() != proposal {
					t.Fatalf("%s %+v %v", date, got, e)
				}
			}
			check("2026-01-05", 140000, 20000)
			// Fund a separate roof reserve. Funding rent itself only advances the binding date.
			for _, stage := range []struct {
				move planning.CategoryMove
				date string
			}{{f.Roof, "2026-01-05"}, {f.Rent, "2026-01-01"}} {
				if _, err = h.MoveCategoryFunds(ctx, stage.move); err != nil {
					t.Fatal(err)
				}
				check(stage.date, 120000, 10000)
			}
			q.ShareBps = new(3333)
			check("2026-01-01", 120000, 6666)
			for _, invalid := range []planning.InvestableSurplusRequest{
				{}, {Date: q.Date, ThroughDate: "2025-01-01"}, {Date: q.Date, ThroughDate: q.ThroughDate, ReserveFloor: new(planning.USDFromCents(-1))},
				{Date: q.Date, ThroughDate: q.ThroughDate, ReserveFloor: q.ReserveFloor, ShareBps: new(10001), AccountID: q.AccountID},
				{Date: q.Date, ThroughDate: q.ThroughDate, ReserveFloor: q.ReserveFloor, AccountID: q.AccountID},
				{Date: q.Date, ThroughDate: q.ThroughDate, ReserveFloor: q.ReserveFloor, ShareBps: q.ShareBps, AccountID: "missing"},
			} {
				if _, e := h.InvestableSurplus(ctx, invalid); e == nil {
					t.Fatalf("accepted %+v", invalid)
				}
			}
			restricted := f.Account
			restricted.Account.ID = "employer"
			restricted.Account.Kind = "401k"
			restricted.Account.Owners = []string{"alex"}
			if _, err = h.SaveInvestmentAccount(ctx, restricted); err != nil {
				t.Fatal(err)
			}
			q.AccountID = "employer"
			if _, err = h.InvestableSurplus(ctx, q); err == nil {
				t.Fatal("accepted workplace")
			}
			after, err := h.InvestmentAccount(ctx, before.Account.ID)
			if err != nil || !reflect.DeepEqual(before, after) {
				t.Fatal(after, err)
			}
		})
	}
}

func TestInvestableSurplusCardSettlement(t *testing.T) {
	ctx := t.Context()
	h, err := planning.WithStore(memory.New())
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	f := bankFixture[surplusFixture](t, "investable-surplus")
	bank := bankFixture[cardRegisterFixture](t, "card-finance-charges")
	if _, err = h.SaveInvestmentAccount(ctx, f.Account); err != nil {
		t.Fatal(err)
	}
	if _, err = h.SetOpeningCash(ctx, "2024-01-01", planning.USDFromCents(100000), ""); err != nil {
		t.Fatal(err)
	}
	for _, s := range []planning.BankStatementRequest{bank.Card, bank.Checking} {
		if _, err = h.ImportBankStatement(ctx, s); err != nil {
			t.Fatal(err)
		}
	}
	for _, r := range []planning.BankReconciliationRequest{bank.Reconciliation.Card, bank.Reconciliation.Checking} {
		if _, err = h.FinishBankReconciliation(ctx, r); err != nil {
			t.Fatal(err)
		}
	}
	if _, err = h.MoveCategoryFunds(ctx, planning.CategoryMove{ID: "rent", To: "rent", Date: "2024-01-31", Amount: planning.USDFromCents(75000)}); err != nil {
		t.Fatal(err)
	}
	q := planning.InvestableSurplusRequest{AccountID: f.Query.AccountID, Date: "2024-01-31", ThroughDate: "2024-01-31", ReserveFloor: new(planning.USDFromCents(10000)), ShareBps: new(3333)}
	got, err := h.InvestableSurplus(ctx, q)
	if err != nil || got.HouseholdCash.Cents() != 92000 || got.CardPaymentReserve.Cents() != 3809 || got.CategoryReserve.Cents() != 75000 || got.Surplus.Cents() != 3191 || got.ProposedTransfer.Cents() != 1063 {
		t.Fatalf("%+v %v", got, err)
	}
	f.Bill.Entry.StartDate = "2024-02-01"
	f.Bill.Entry.Amount = planning.USDFromCents(2008)
	f.Bill.Entry.Category = "utility"
	if _, err = h.SaveEntry(ctx, f.Bill.Entry, ""); err != nil {
		t.Fatal(err)
	}
	q.ThroughDate = "2024-02-04"
	got, err = h.InvestableSurplus(ctx, q)
	if err != nil || got.LimitingDate != "2024-02-01" || got.ProposedTransfer.Cents() != 394 {
		t.Fatalf("%+v %v", got, err)
	}
}

func TestInvestableSurplusClosedPeriod(t *testing.T) {
	client := isolatedCLI(t)
	f := bankFixture[surplusFixture](t, "investable-surplus")
	encode := func(v any) string {
		t.Helper()
		b, e := json.Marshal(v)
		if e != nil {
			t.Fatal(e)
		}
		return string(b)
	}
	client.must(encode(f.Opening), "--json", "ops", "set-opening-cash")
	client.must(encode(f.Account), "--json", "ops", "save-investment-account")
	client.must(`{"month":"2026-01","actual_cash_cents":250000}`, "budget", "confirm-month-end", "-")
	reply, err := client.call(encode(f.Query), "--json", "ops", "investable-surplus")
	if err == nil || !strings.Contains(reply, "closed Budget months") {
		t.Fatal(reply, err)
	}
	f.Query.Date = "2026-02-01"
	f.Query.ThroughDate = "2026-02-01"
	reply = client.must(encode(f.Query), "--json", "ops", "investable-surplus")
	var got struct {
		Result planning.InvestableSurplusResult
	}
	if err = json.Unmarshal([]byte(reply), &got); err != nil || got.Result.ProposedTransfer.Cents() != 75000 {
		t.Fatal(reply, err)
	}
	if cash := got.Result.CashObservation; cash.Kind != "reconciled" || cash.AsOf != "2026-01-31" || cash.Amount.Cents() != 250000 {
		t.Fatalf("confirmed closing evidence: %+v", cash)
	}
}
