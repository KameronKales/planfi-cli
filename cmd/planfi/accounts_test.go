package main

import (
	"encoding/json"
	"strings"
	"testing"
)

const statementSetup = "40\n65\n90\nstatement\n1000\n5000\n300\n36000\n5\n2\n2023-12-31\nnew\nDEMO\n10\n40\n\n"

func assertAccountAmounts(t *testing.T, c cliTest, owner string, cash, unitemized float64, holdings, total int64) {
	t.Helper()
	var r struct {
		Cash struct {
			Source    string
			Effective float64 `json:"effective_usd"`
		}
		Brokerage struct {
			Unitemized float64 `json:"unitemized_usd"`
			Holdings   int64   `json:"holdings_cents"`
			Total      int64   `json:"estimated_total_cents"`
		}
	}
	out := c.must("", "invest", "accounts")
	if err := json.Unmarshal([]byte(out), &r); err != nil {
		t.Fatal(err)
	}
	if r.Cash.Source != owner || r.Cash.Effective != cash || r.Brokerage.Unitemized != unitemized || r.Brokerage.Holdings != holdings || r.Brokerage.Total != total {
		t.Fatal(out)
	}
}
func assertOpeningNetWorth(t *testing.T, c cliTest, want float64) {
	t.Helper()
	var r struct {
		Data struct {
			Summary []struct {
				Amounts struct{ TotalNetWorth float64 } `json:"_num"`
			}
		}
	}
	out := c.must("", "invest", "forecast", "@")
	if err := json.Unmarshal([]byte(out), &r); err != nil {
		t.Fatal(err)
	}
	if len(r.Data.Summary) == 0 || r.Data.Summary[0].Amounts.TotalNetWorth != want {
		t.Fatalf("opening net worth: %+v; want %v", r.Data.Summary[0], want)
	}
}
func TestGuidedStatementAndIndependentTransfer(t *testing.T) {
	c := isolatedCLI(t)
	c.must(statementSetup, "invest", "start")
	assertAccountAmounts(t, c, "invest", 5000, 600, 40000, 100000)
	assertOpeningNetWorth(t, c, 6000)
	post := []string{"invest", "transfer", "-on", "2024-01-02", "-id", "check-1", "-from", "cash", "-to", "brokerage", "-amount", "500.00"}
	const n = 5
	type outcome struct {
		raw string
		err error
	}
	result := make(chan outcome, n)
	for i := 0; i < n; i++ {
		go func() { body, err := c.call("", post...); result <- outcome{body, err} }()
	}
	already := 0
	for i := 0; i < n; i++ {
		r := <-result
		if r.err != nil {
			t.Fatal(r.err)
		}
		if strings.Contains(r.raw, `"already_posted":true`) {
			already++
		}
	}
	if already != n-1 {
		t.Fatal("expected exactly one original posting", already)
	}
	assertAccountAmounts(t, c, "invest", 4500, 1100, 40000, 150000)
	assertOpeningNetWorth(t, c, 6000)
	for _, changed := range [][4]string{{"check-1", "2024-01-02", "cash", "100"}, {"too-large", "2024-01-03", "brokerage", "1200"}, {"old", "2023-12-31", "cash", "1"}} {
		to := "brokerage"
		if changed[2] == "brokerage" {
			to = "cash"
		}
		if _, err := c.call("", "invest", "transfer", "-id", changed[0], "-on", changed[1], "-from", changed[2], "-to", to, "-amount", changed[3]); err == nil {
			t.Fatal("accepted", changed)
		}
	}
	if out := c.must("", "invest", "transfer", "-list"); strings.Count(out, `"id":`) != 1 {
		t.Fatal(out)
	}
	assertAccountAmounts(t, c, "invest", 4500, 1100, 40000, 150000)
}
func TestStatementPricingAndFailedSetupAreAtomic(t *testing.T) {
	c := isolatedCLI(t)
	// This setup exceeds the all-in balance. The partially entered scenario must disappear.
	bad := strings.Replace(strings.Replace(statementSetup, "statement\n", "", 1), "\n40\n\n", "\n200\n\n", 1)
	if _, err := c.call(bad, "invest", "start", "-accounts"); err == nil {
		t.Fatal("accepted invalid setup")
	}
	if _, err := c.call("", "invest", "accounts"); err == nil {
		t.Fatal("failed setup left a scenario")
	}
	c.must(strings.Replace(statementSetup, "statement\n", "", 1), "invest", "start", "-accounts")
	c.must("", "invest", "quote", "-as-of", "2024-01-31", "DEMO", "50")
	if _, err := c.call("", "invest", "accounts", "-statement", "1200", "-as-of", "2024-01-15"); err == nil {
		t.Fatal("used newer quote to reconcile earlier statement")
	}
	p := `[{"ticker":"DEMO","shares":10,"price":42}]`
	out := c.must(p, "invest", "accounts", "-statement", "1200", "-as-of", "2024-01-15", "-holdings", "-")
	if !strings.Contains(out, `"holdingsCents":42000`) || !strings.Contains(out, `"unitemizedCents":78000`) {
		t.Fatal(out)
	}
	assertAccountAmounts(t, c, "invest", 5000, 780, 50000, 128000)
	if _, err := c.call(p, "invest", "accounts", "-statement", "200", "-as-of", "2024-01-31", "-holdings", "-"); err == nil {
		t.Fatal("accepted negative residual")
	}
	assertAccountAmounts(t, c, "invest", 5000, 780, 50000, 128000)
}
func TestLinkedBudgetTransferAndReversal(t *testing.T) {
	c := isolatedCLI(t)
	c.must(statementSetup, "invest", "start")
	c.must(`{"as_of":"2024-01-01","cash_cents":100000}`, "budget", "set-starting-cash", "-")
	c.must("", "invest", "use-budget-cash", "-link", "-month", "2024-01")
	assertOpeningNetWorth(t, c, 2000)
	transfer := func(id, on, from, to, amount string) error {
		_, err := c.call("", "invest", "transfer", "-id", id, "-on", on, "-from", from, "-to", to, "-amount", amount)
		return err
	}
	if err := transfer("same-owner", "2024-01-03", "cash", "brokerage", "500"); err == nil {
		t.Fatal("debited independent assumption under Budget ownership")
	}
	for i := 0; i < 2; i++ {
		if err := transfer("monthly", "2024-01-03", "budget", "brokerage", "500"); err != nil {
			t.Fatal(err)
		}
	}
	assertAccountAmounts(t, c, "budget", 500, 1100, 40000, 150000)
	assertOpeningNetWorth(t, c, 2000)
	month := func(want int64, closing int64) {
		t.Helper()
		var r struct {
			Flow    int64 `json:"net_transfer_cents"`
			Income  int64 `json:"income_cents"`
			Expense int64 `json:"expense_cents"`
			Closing int64 `json:"closing_cents"`
		}
		out := c.must(`{"month":"2024-01"}`, "budget", "monthly-overview", "-")
		if err := json.Unmarshal([]byte(out), &r); err != nil || r.Flow != want || r.Closing != closing || r.Income != 0 || r.Expense != 0 {
			t.Fatal(out, err)
		}
	}
	month(-50000, 50000)
	if err := transfer("too-large", "2024-01-04", "budget", "brokerage", "501"); err == nil {
		t.Fatal("overdrew Budget without rolling back")
	}
	month(-50000, 50000)
	assertAccountAmounts(t, c, "budget", 500, 1100, 40000, 150000)
	if err := transfer("return", "2024-01-05", "brokerage", "budget", "500"); err != nil {
		t.Fatal(err)
	}
	month(0, 100000)
	assertOpeningNetWorth(t, c, 2000)
	c.must(`{"month":"2024-01","actual_cash_cents":100000}`, "budget", "confirm-month-end", "-")
	if err := transfer("closed", "2024-01-06", "budget", "brokerage", "1"); err == nil {
		t.Fatal("changed closed month")
	}
	if out := c.must("", "invest", "transfer", "-list"); strings.Count(out, `"id":`) != 2 {
		t.Fatal(out)
	}
	c.must("", "invest", "use-budget-cash", "-unlink")
	assertAccountAmounts(t, c, "invest", 5000, 600, 40000, 100000)
}
func TestTransferRespectsManualObservation(t *testing.T) {
	c := isolatedCLI(t)
	c.must(statementSetup, "invest", "start")
	c.must("", "review", "-as-of", "2024-01-31", "-cash", "5000", "-save", "-format", "json")
	args := []string{"invest", "transfer", "-id", "distribute", "-from", "cash", "-to", "brokerage", "-amount", "25", "-on"}
	if _, err := c.call("", append(args, "2024-01-30")...); err == nil {
		t.Fatal("accepted earlier transfer")
	}
	c.must("", append(args, "2024-02-01")...)
	if got := c.must("", "invest", "extract", "@"); strings.Contains(got, "manualObservation") {
		t.Fatal("stale cash provenance")
	}
}
