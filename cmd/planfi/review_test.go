package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type reviewResult struct {
	AsOf, PreviousReview, HistorySHA256, CashSource string
	OpeningBalancesUSD                              map[string]float64
	Attention, Changes                              []string
	Quotes                                          []struct {
		Symbol   string
		PriceUSD float64
	}
}

func readCheckedReview(t *testing.T, raw string) reviewResult {
	t.Helper()
	var r reviewResult
	if err := json.Unmarshal([]byte(raw), &r); err != nil {
		t.Fatal(err)
	}
	return r
}

func TestMonthlyReviewFrozenAcrossQuotesPlansHistoryAndBackup(t *testing.T) {
	c := isolatedCLI(t)
	plan := strings.Replace(example(t), `"initialValue": 25000`, `"initialValue": 25000, "individualHoldings":[{"ticker":"DEMO","shares":10}]`, 1)
	c.must("", "data", "migrate", c.write("base.json", plan))
	c.must("", "invest", "quote", "-as-of", "2024-09-01", "DEMO", "10")
	r1 := c.must("", "review", "-as-of", "2024-10-31", "-cash", "5100", "-save", "-format", "json")
	a := readCheckedReview(t, r1)
	if a.OpeningBalancesUSD["totalNetWorth"] != 30200 || a.CashSource != "manual balance on 2024-10-31" || len(a.Attention) == 0 || a.HistorySHA256 == "" {
		t.Fatal(a)
	}
	c.must("", "invest", "quote", "-as-of", "2024-11-29", "DEMO", "17")
	if _, err := c.call("", "review", "-save", "-as-of", "2024-10-31", "-cash", "1"); err == nil {
		t.Fatal("overwrote a historical review")
	}
	dup := readCheckedReview(t, c.must("", "review", "-as-of", "2024-11-30", "-format", "json"))
	if dup.OpeningBalancesUSD["cashValue"] != 5100 {
		t.Fatal("rejected save changed cash", dup)
	}
	c.must(`{"as_of":"2024-10-01","cash_cents":700000}`, "budget", "set-starting-cash", "-")
	c.must(`{"month":"2024-11","actual_cash_cents":810000}`, "budget", "confirm-month-end", "-")
	c.must(`{"month":"2024-12","actual_cash_cents":999900}`, "budget", "confirm-month-end", "-")
	b := readCheckedReview(t, c.must("", "review", "-save", "-as-of", "2024-11-30", "-budget-month", "latest", "-format", "json"))
	if b.PreviousReview != a.AsOf || b.OpeningBalancesUSD["totalNetWorth"] != 33270 || !strings.Contains(b.CashSource, "2024-11-30") || !strings.Contains(strings.Join(b.Changes, " "), "+$3070.00") || !strings.Contains(strings.Join(b.Changes, " "), "month 1") {
		t.Fatal(b)
	}
	c.must("", "invest", "quote", "-as-of", "2025-01-01", "DEMO", "70")
	c.must("", "invest", "edit", "stocks.monthlyContribution", "3")
	c.must("", "data", "history", "-file", c.write("short.json", `{"monthlyReturns":[0.1],"yearlyDates":["2020-01"]}`))
	check := func() {
		t.Helper()
		for _, action := range []string{"-show", "-replay"} {
			got := c.must("", "review", action, "2024-10-31", "-format", "json")
			if got != r1 {
				t.Fatalf("%s returned different review", action)
			}
		}
	}
	check()
	backup := filepath.Join(c.dir, "restore.sqlite")
	c.must("", "data", "backup", backup)
	t.Setenv("PLANFI_DB", backup)
	check()
	if list := c.must("", "review", "-list", "-format", "json"); !strings.Contains(list, "2024-11-30") {
		t.Fatal(list)
	}
}

func TestReviewRejectsFutureEvidenceAndPreservesPreview(t *testing.T) {
	c := isolatedCLI(t)
	p := strings.Replace(example(t), `"initialValue": 25000`, `"initialValue":25000,"individualHoldings":[{"ticker":"DEMO","shares":1}]`, 1)
	c.must("", "data", "migrate", c.write("base.json", p))
	c.must("", "invest", "quote", "-as-of", "2024-12-01", "DEMO", "10")
	before := c.must("", "invest", "extract", "@")
	if _, err := c.call("", "review", "-save", "-cash", "17", "-as-of", "2024-11-30"); err == nil || !strings.Contains(err.Error(), "follows review date") {
		t.Fatal(err)
	}
	if r := c.must("", "review", "-list", "-format", "json"); strings.TrimSpace(r) != "[]" {
		t.Fatal(r)
	}
	c.must("", "review", "-as-of", "2024-12-01", "-cash", "17")
	if after := c.must("", "invest", "extract", "@"); after != before {
		t.Fatal("preview or failed save mutated scenario")
	}
	if _, err := os.Stat(os.Getenv("PLANFI_DB")); err != nil {
		t.Fatal(err)
	}
}

func TestEarlierCashReviewCannotOverrideLaterObservation(t *testing.T) {
	c := isolatedCLI(t)
	c.must("", "data", "migrate", c.write("plan.json", example(t)))
	c.must("", "review", "-save", "-cash", "9000", "-as-of", "2024-11-30")
	if _, err := c.call("", "review", "-save", "-cash", "7000", "-as-of", "2024-10-31"); err == nil {
		t.Fatal("historical edit changed a newer balance")
	}
	c.cash(9000)
	c.must("", "review", "-cash", "7000", "-as-of", "2024-10-31")
	c.cash(9000)
}

func TestReviewExplainsStatementTransferAndMarketMove(t *testing.T) {
	c := isolatedCLI(t)
	c.must("", "data", "migrate", c.write("plan.json", example(t)))
	holdings := c.write("positions.json", `[{"ticker":"FUND","shares":10,"price":20}]`)
	c.must("", "invest", "accounts", "-statement", "1000", "-as-of", "2024-10-31", "-holdings", holdings)
	old := c.must("", "review", "-as-of", "2024-10-31", "-cash", "5000", "-save", "-format", "json")
	first := readCheckedReview(t, old)
	if first.OpeningBalancesUSD["totalNetWorth"] != 6000 || first.OpeningBalancesUSD["stockValue"] != 1000 {
		t.Fatal(first.OpeningBalancesUSD)
	}
	args := []string{"invest", "transfer", "-id", "nov-broker", "-on", "2024-11-05", "-amount", "500", "-from", "cash", "-to", "brokerage"}
	c.must("", args...)
	c.must("", args...)
	c.must("", "invest", "quote", "-as-of", "2024-11-29", "FUND", "25")
	newer := readCheckedReview(t, c.must("", "review", "-as-of", "2024-11-30", "-save", "-format", "json"))
	explained := strings.Join(newer.Changes, " ")
	if newer.OpeningBalancesUSD["cashValue"] != 4500 || newer.OpeningBalancesUSD["stockValue"] != 1550 || newer.OpeningBalancesUSD["totalNetWorth"] != 6050 || !strings.Contains(explained, "nov-broker") || !strings.Contains(explained, "+$50.00 of the investment change") {
		t.Fatal(newer)
	}
	if replay := c.must("", "review", "-replay", "2024-10-31", "-format", "json"); replay != old {
		t.Fatal("earlier valuation changed")
	}
}

func TestReviewReadsFromExistingDatabaseOnly(t *testing.T) {
	c := isolatedCLI(t)
	db := filepath.Join(c.dir, "absent.sqlite")
	for _, mode := range [][]string{{"-list"}, {"-show", "2024-12-31"}, {"-replay", "2024-12-31"}} {
		args := append([]string{"review", "-db", db}, mode...)
		if _, err := c.call("", args...); err == nil {
			t.Fatal(args)
		}
		if _, err := os.Stat(db); !os.IsNotExist(err) {
			t.Fatal("saved review inspection created database", err)
		}
	}
}

func TestReviewUsesOnlyBudgetCashAvailableByReviewDate(t *testing.T) {
	c := isolatedCLI(t)
	c.must("", "data", "migrate", c.write("plan.json", example(t)))
	c.must(`{"as_of":"2024-10-01","cash_cents":10000}`, "budget", "set-starting-cash", "-")
	c.must(`{"id":"windfall","kind":"income","name":"Windfall","amount_cents":1000000,"frequency":"once","start_date":"2024-12-21"}`, "budget", "save-entry", "-")
	c.must("", "invest", "use-budget-cash", "-link", "-month", "2024-12")
	if _, err := c.call("", "review", "-as-of", "2024-10-31"); err == nil {
		t.Fatal("review included future month")
	}
	r := readCheckedReview(t, c.must("", "review", "-as-of", "2024-12-15", "-format", "json"))
	if r.OpeningBalancesUSD["cashValue"] != 100 || !strings.Contains(r.CashSource, "2024-12-15") {
		t.Fatal(r.CashSource, r.OpeningBalancesUSD)
	}
	c.must("", "invest", "use-budget-cash", "-month", "2024-12")
	if _, err := c.call("", "review", "-as-of", "2024-12-15"); err == nil {
		t.Fatal("review included later copied cash")
	}
}
func TestReviewExplainsWorseningRetirementShortfall(t *testing.T) {
	c := isolatedCLI(t)
	c.must("65\n65\n75\n0\n15000\n0\n12000\n0\n0\n", "invest", "start")
	c.must("", "review", "-save", "-as-of", "2024-10-31", "-cash", "15000")
	r := readCheckedReview(t, c.must("", "review", "-as-of", "2024-11-30", "-cash", "10000", "-format", "json"))
	s := strings.Join(r.Changes, " ")
	if !strings.Contains(s, "month 16 to $1000.00 in month 11") || !strings.Contains(s, "10 of 120 months (previously 15 of 120)") {
		t.Fatal(s)
	}
}
