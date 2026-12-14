package main

import (
	"encoding/json"
	"os"
	"reflect"
	"testing"

	"github.com/KameronKales/planfi-cli/planning"
)

func TestInvestableSurplusExplainsReserveAndFundingLimits(t *testing.T) {
	c := isolatedCLI(t)
	c.must(readinessBroker, "--json", "ops", "save-investment-account")
	c.must(`{"date":"2030-01-01","amount":{"currency":"USD","amount":"55000.00"}}`, "--json", "ops", "set-opening-cash")
	q := planning.InvestableSurplusRequest{
		AccountID: "broker", Date: "2030-01-01", ThroughDate: "2030-01-20",
		ReserveFloor: new(planning.USDFromCents(5000000)), ShareBps: new(10000),
	}
	quote := func() planning.InvestableSurplusResult {
		t.Helper()
		raw, err := json.Marshal(q)
		if err != nil {
			t.Fatal(err)
		}
		var wire planning.InvestableSurplusResult
		if err := json.Unmarshal(operationResult(t, c, string(raw), "ops", "investable-surplus"), &wire); err != nil {
			t.Fatal(err)
		}
		h, err := planning.OpenReadOnly(t.Context(), os.Getenv("PLANFI_DB"))
		if err != nil {
			t.Fatal(err)
		}
		defer h.Close()
		got, err := h.InvestableSurplus(t.Context(), q)
		if err != nil || !reflect.DeepEqual(got, wire) {
			t.Fatalf("Go %+v vs CLI %+v: %v", got, wire, err)
		}
		return got
	}

	withoutEarmarks := quote()
	if withoutEarmarks.OperatingCashLimit.Date != withoutEarmarks.LimitingDate ||
		withoutEarmarks.OperatingCashLimit.ClosingCash != withoutEarmarks.UnreservedCash ||
		withoutEarmarks.OperatingCashLimit.Headroom != withoutEarmarks.Surplus {
		t.Fatalf("operating and unassigned cash should agree here: %+v", withoutEarmarks)
	}
	c.must(`{"id":"roof","date":"2030-01-01","to":"roof","amount":{"currency":"USD","amount":"4000.00"}}`, "--json", "ops", "move-category-funds")
	earmarked := quote()
	if earmarked.ReserveBasis != "unassigned_cash" || earmarked.FundingAccountStatus != "unavailable" ||
		earmarked.FundingSource != nil || earmarked.LimitingConstraint != "household" ||
		earmarked.OperatingCashLimit.Date != "2030-01-01" || earmarked.OperatingCashLimit.ClosingCash.Cents() != 5500000 ||
		earmarked.OperatingCashLimit.Headroom.Cents() != 500000 || earmarked.CategoryReserve.Cents() != 400000 ||
		earmarked.UnreservedCash.Cents() != 5100000 || earmarked.Surplus.Cents() != 100000 ||
		earmarked.ProposedTransfer.Cents() != 100000 {
		t.Fatalf("household headroom and reserve: %+v", earmarked)
	}
	q.FundingSource = &planning.SurplusFundingSource{
		AccountID: "checking",
		Accounts: []planning.CashAccount{
			{ID: "checking", OpeningCash: &planning.DatedCash{Date: q.Date, Amount: planning.USDFromCents(5300000)}, ReserveFloor: planning.USDFromCents(5100000), Entries: []planning.Entry{}},
			{ID: "savings", OpeningCash: &planning.DatedCash{Date: q.Date, Amount: planning.USDFromCents(200000)}, Entries: []planning.Entry{}},
		},
		Transfers: []planning.CashTransfer{
			{ID: "shift", Date: "2030-01-05", From: "checking", To: "savings", Amount: planning.USDFromCents(120000)},
		},
	}
	funded := quote()
	if funded.FundingAccountStatus != "checked" || funded.LimitingConstraint != "source" ||
		funded.LimitingDate != "2030-01-01" || funded.OperatingCashLimit != earmarked.OperatingCashLimit ||
		funded.ProposedTransfer.Cents() != 80000 || funded.FundingSource == nil ||
		funded.FundingSource.LimitingDate != "2030-01-05" || funded.FundingSource.Available.Cents() != 80000 ||
		funded.FundingSource.HouseholdShare.Cents() != 100000 {
		t.Fatalf("source account limits: %+v", funded)
	}
}
