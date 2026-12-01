package main

import (
	"context"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/internal/storage"
)

func TestBudgetCashCoversPostedBrokerageTransfers(t *testing.T) {
	c := isolatedCLI(t)
	c.must("", "data", "migrate", c.write("plan.json", example(t)))
	c.must(`{"as_of":"2024-10-01","cash_cents":1000000}`, "budget", "set-starting-cash", "-")
	c.must(`{"month":"2024-10","actual_cash_cents":1000000}`, "budget", "confirm-month-end", "-")
	c.must("", "invest", "use-budget-cash", "-month", "latest")
	c.must("", "review", "-as-of", "2024-10-31", "-save")
	c.must("", "invest", "use-budget-cash", "-month", "2024-11", "-link")
	c.must("", "invest", "transfer", "-id", "nov-deposit", "-on", "2024-11-20", "-from", "budget", "-to", "brokerage", "-amount", "1000")
	assertOpeningNetWorth(t, c, 35000)
	reject := func(args ...string) {
		t.Helper()
		if _, err := c.call("", args...); err == nil || !strings.Contains(err.Error(), "transfer already in brokerage on 2024-11-20") {
			t.Fatalf("%v: expected the later transfer to be identified, got %v", args, err)
		}
	}
	reject("review", "-as-of", "2024-11-30", "-budget-month", "latest", "-save")
	reject("invest", "use-budget-cash", "-month", "latest")
	reject("invest", "use-budget-cash", "-link", "-month", "latest")
	assertOpeningNetWorth(t, c, 35000)
	c.must("", "invest", "edit", "-as", "fork", "age", "41")
	reject("invest", "use-budget-cash", "-plan", "fork", "-month", "latest")
	if _, err := c.call("", "review", "-plan", "fork", "-as-of", "2024-10-31", "-cash", "10000"); err == nil {
		t.Fatal("backdated the brokerage balance inherited by a fork")
	}
	if _, err := c.call("", "invest", "accounts", "-plan", "fork", "-statement", "25000", "-as-of", "2024-10-31"); err == nil {
		t.Fatal("accepted a statement dated before the fork's inherited posting")
	}
	reject("invest", "use-budget-cash", "-unlink")
	assertOpeningNetWorth(t, c, 35000)
	// Older databases can already contain either a stale copy or a stale link.
	for _, source := range []any{nil, "latest"} {
		db, err := storage.Open(context.Background(), "")
		if err != nil {
			t.Fatal(err)
		}
		_, err = db.Exec("UPDATE scenario SET budget_cash_source=? WHERE id='default'", source)
		if closeErr := db.Close(); closeErr != nil {
			t.Fatal(closeErr)
		}
		if err != nil {
			t.Fatal(err)
		}
		reject("invest", "forecast", "@")
		reject("invest", "accounts")
		reject("invest", "use-budget-cash", "-status")
		reject("review", "-as-of", "2024-11-30")
	}
	c.must(`{"month":"2024-11","actual_cash_cents":900000}`, "budget", "confirm-month-end", "-")
	assertOpeningNetWorth(t, c, 35000)
	now := readCheckedReview(t, c.must("", "review", "-as-of", "2024-11-30", "-budget-month", "latest", "-save", "-format", "json"))
	if now.OpeningBalancesUSD["totalNetWorth"] != 35000 || now.OpeningBalancesUSD["cashValue"] != 9000 {
		t.Fatal(now.OpeningBalancesUSD)
	}
	c.must("", "review", "-replay", "2024-10-31")
}

func TestBudgetOpeningPrecedesSameDayTransfer(t *testing.T) {
	c := isolatedCLI(t)
	c.must("", "data", "migrate", c.write("plan.json", example(t)))
	c.must(`{"as_of":"2024-01-31","cash_cents":100000}`, "budget", "set-starting-cash", "-")
	c.must("", "invest", "use-budget-cash", "-link", "-month", "2024-01")
	c.must("", "invest", "transfer", "-id", "deposit", "-on", "2024-01-31", "-from", "brokerage", "-to", "budget", "-amount", "500")
	if _, err := c.call("", "invest", "use-budget-cash", "-month", "opening"); err == nil {
		t.Fatal("opening balance omits posting from the same date")
	}
	c.must(`{"month":"2024-01","actual_cash_cents":150000}`, "budget", "confirm-month-end", "-")
	c.must("", "invest", "use-budget-cash", "-month", "latest")
	assertOpeningNetWorth(t, c, 26000)
}
