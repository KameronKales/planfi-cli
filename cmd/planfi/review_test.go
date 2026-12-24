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
	plan := sampleWithHolding(t, "DEMO", 10)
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
	c.must("", "invest", "edit", "stocks.monthlyContribution", `{"currency":"USD","amount":"3.00"}`)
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
	p := sampleWithHolding(t, "DEMO", 1)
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

func TestReviewOpportunityBriefTextAndBackwardCompatibility(t *testing.T) {
	// 1. Partial / missing-data household (no opening cash, no bank postings).
	cPartial := isolatedCLI(t)
	cPartial.must("", "data", "migrate", cPartial.write("plan.json", example(t)))
	partialText := cPartial.must("", "review", "-as-of", "2024-11-15")
	if !strings.Contains(partialText, "Household opportunities (as of 2024-11-15)") ||
		!strings.Contains(partialText, "No immediate opportunities found across ready checks.") ||
		!strings.Contains(partialText, "Needs input: cash_calendar (missing_opening_cash)") ||
		!strings.Contains(partialText, "social_security (not_configured); education_529 (not_configured); hsa_strategy (not_configured); healthcare_bridge (not_configured); household_risk (not_configured); goal_feasibility (not_configured).") ||
		strings.Contains(partialText, "Not connected:") {
		t.Fatalf("partial review text missing expected brief/completeness:\n%s", partialText)
	}
	noBriefText := cPartial.must("", "review", "-as-of", "2024-11-15", "-no-brief")
	if strings.Contains(noBriefText, "Household opportunities (as of") {
		t.Fatalf("-no-brief did not omit opportunities section:\n%s", noBriefText)
	}

	// 2. Complete household with cash overdraft + past-due bill + TLH loss + save/show/replay/JSON compatibility.
	c := isolatedCLI(t)
	c.must("", "data", "migrate", c.write("plan.json", example(t)))
	c.must(`{"as_of":"2024-11-01","cash_cents":10000}`, "budget", "set-starting-cash", "-")
	c.must(`{"id":"internet","kind":"expense","name":"Internet","amount_cents":6500,"frequency":"once","start_date":"2024-11-05"}`, "budget", "save-entry", "-")
	c.must(`{"id":"gym","kind":"expense","name":"Gym","amount_cents":4999,"frequency":"once","start_date":"2024-11-10"}`, "budget", "save-entry", "-")
	c.must(`{"id":"tax","kind":"expense","name":"Tax Draft","amount_cents":15000,"frequency":"once","start_date":"2024-11-20"}`, "budget", "save-entry", "-")
	importReq := `{"destination":"checking","bankId":"b1","accountId":"a1","statement":"Date,Payee,Ref,Amount\n2024-11-05,Internet Autopay,fit-1,-80.07\n","csvMapping":{"accountType":"deposit","currency":"USD","dateFormat":"YYYY-MM-DD","dateColumn":"Date","payeeColumn":"Payee","referenceColumn":"Ref","amountColumn":"Amount"}}`
	c.must(importReq, "--json", "ops", "import-bank-statement")

	liveText := c.must("", "review", "-as-of", "2024-11-15")
	if !strings.Contains(liveText, "Household opportunities (as of 2024-11-15)") ||
		!strings.Contains(liveText, "[liquidity_risk]") ||
		!strings.Contains(liveText, "[cash_flow_variance]") ||
		!strings.Contains(liveText, "+$15.07") {
		t.Fatalf("complete live review missing expected opportunity brief:\n%s", liveText)
	}
	// Verify liquidity_risk ranks before cash_flow_variance in text output.
	if strings.Index(liveText, "[liquidity_risk]") > strings.Index(liveText, "[cash_flow_variance]") {
		t.Fatalf("expected liquidity_risk before cash_flow_variance:\n%s", liveText)
	}
	// Verify brief sits between Decisions to consider and PlanFi footer.
	idxDec := strings.Index(liveText, "Decisions to consider")
	idxOpp := strings.Index(liveText, "Household opportunities (as of 2024-11-15)")
	idxFoot := strings.Index(liveText, "PlanFi ")
	if !(idxDec >= 0 && idxOpp > idxDec && idxFoot > idxOpp) {
		t.Fatalf("unexpected section order (dec=%d opp=%d foot=%d):\n%s", idxDec, idxOpp, idxFoot, liveText)
	}

	// JSON and --json review must remain unchanged (no opportunity brief key injected).
	savedJSON := c.must("", "review", "-as-of", "2024-11-15", "-save", "-format", "json")
	if strings.Contains(savedJSON, "opportunities") || strings.Contains(savedJSON, "Household opportunities") {
		t.Fatalf("-format json unexpectedly changed:\n%s", savedJSON)
	}
	envJSON := c.must("", "--json", "review", "-as-of", "2024-11-15")
	if strings.Contains(envJSON, "Household opportunities") {
		t.Fatalf("--json review unexpectedly included text brief:\n%s", envJSON)
	}
	// -show and -replay in text and JSON modes remain unchanged and pass replay verification.
	showText := c.must("", "review", "-show", "2024-11-15")
	if strings.Contains(showText, "Household opportunities (as of") {
		t.Fatalf("-show text unexpectedly appended live brief:\n%s", showText)
	}
	replayText := c.must("", "review", "-replay", "2024-11-15")
	if strings.Contains(replayText, "Household opportunities (as of") || !strings.Contains(replayText, "Verified against the saved results") {
		t.Fatalf("-replay text unexpected:\n%s", replayText)
	}
	if replayJSON := c.must("", "review", "-replay", "2024-11-15", "-format", "json"); replayJSON != savedJSON {
		t.Fatalf("-replay -format json differed from saved review")
	}

	// 3. Zero-opportunity household renders explicit zero message while preserving completeness lines.
	cZero := isolatedCLI(t)
	cZero.must("", "data", "migrate", cZero.write("plan.json", example(t)))
	cZero.must(`{"as_of":"2024-11-01","cash_cents":500000}`, "budget", "set-starting-cash", "-")
	cZero.must(`{"id":"internet","kind":"expense","name":"Internet","amount_cents":6500,"frequency":"once","start_date":"2024-11-05"}`, "budget", "save-entry", "-")
	cZero.must(`{"destination":"checking","bankId":"b1","accountId":"a1","statement":"Date,Payee,Ref,Amount\n2024-11-05,Internet Autopay,fit-1,-65.00\n","csvMapping":{"accountType":"deposit","currency":"USD","dateFormat":"YYYY-MM-DD","dateColumn":"Date","payeeColumn":"Payee","referenceColumn":"Ref","amountColumn":"Amount"}}`, "--json", "ops", "import-bank-statement")
	zeroText := cZero.must("", "review", "-as-of", "2024-11-15")
	if !strings.Contains(zeroText, "Household opportunities (as of 2024-11-15)") ||
		!strings.Contains(zeroText, "No immediate opportunities found across ready checks.") ||
		!strings.Contains(zeroText, "Needs input: roth_conversion (not_configured)") {
		t.Fatalf("zero-opportunity review text unexpected:\n%s", zeroText)
	}
}
