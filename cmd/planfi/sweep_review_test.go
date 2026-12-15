package main

import (
	"encoding/json"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/planning"
)

func runSweepReview(t *testing.T, c cliTest, req planning.MonthEndSweepReviewRequest) planning.MonthEndSweepReviewResult {
	t.Helper()
	raw, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	var cliResult planning.MonthEndSweepReviewResult
	if err := json.Unmarshal(operationResult(t, c, string(raw), "ops", "month-end-sweep-review"), &cliResult); err != nil {
		t.Fatal(err)
	}
	h, err := planning.OpenReadOnly(t.Context(), os.Getenv("PLANFI_DB"))
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	goResult, err := h.MonthEndSweepReview(t.Context(), req)
	if err != nil {
		t.Fatalf("Go MonthEndSweepReview failed: %v", err)
	}
	if !reflect.DeepEqual(cliResult, goResult) {
		t.Fatalf("Go vs CLI mismatch:\nGo:  %+v\nCLI: %+v", goResult, cliResult)
	}
	return goResult
}

func setupSweepFixture(t *testing.T, c cliTest, bookJanZero bool) {
	t.Helper()
	c.must(`{"account":{"id":"broker","name":"Example Brokerage","owners":["alex"],"institution":"Example Custodian","kind":"brokerage","asOf":"2025-01-01","balance":{"status":"known","value":{"currency":"USD","amount":"10000.00"}}}}`, "--json", "ops", "save-investment-account")
	c.must(`{"date":"2025-01-01","amount":{"currency":"USD","amount":"60000.00"}}`, "--json", "ops", "set-opening-cash")
	c.must(`{"entry":{"id":"rent-feb","name":"February Rent","kind":"expense","amount":{"currency":"USD","amount":"4000.00"},"frequency":"once","startDate":"2025-02-09"}}`, "--json", "ops", "save-entry")
	c.must(`{"id":"roof-jan","date":"2025-01-15","to":"roof","amount":{"currency":"USD","amount":"1000.00"}}`, "--json", "ops", "move-category-funds")
	c.must(`{"id":"everyday","name":"Everyday Card","closing_day":26,"payment_day":20}`, "budget", "save-card", "-")
	if bookJanZero {
		c.must(`{"card_id":"everyday","payment_month":"2025-01","amount_cents":0}`, "budget", "save-card-statement", "-")
	}
}

func sweepFundingSource() *planning.SurplusFundingSource {
	checkingOpen := planning.USDFromCents(5750000)
	checkingFloor := planning.USDFromCents(5020000)
	savingsOpen := planning.USDFromCents(200000)
	savingsFloor := planning.USDFromCents(0)
	return &planning.SurplusFundingSource{
		AccountID: "checking",
		Accounts: []planning.CashAccount{
			{
				ID:           "checking",
				OpeningCash:  &planning.DatedCash{Date: "2025-02-01", Amount: checkingOpen},
				ReserveFloor: checkingFloor,
				Entries: []planning.Entry{
					{ID: "rent-feb", Name: "February Rent", Kind: "expense", Amount: planning.USDFromCents(400000), Frequency: "once", StartDate: "2025-02-09"},
					{ID: "card-feb", Name: "Everyday Card", Kind: "expense", Amount: planning.USDFromCents(249997), Frequency: "once", StartDate: "2025-02-20"},
				},
			},
			{
				ID:           "savings",
				OpeningCash:  &planning.DatedCash{Date: "2025-02-01", Amount: savingsOpen},
				ReserveFloor: savingsFloor,
				Entries:      []planning.Entry{},
			},
		},
	}
}

func TestMonthEndSweepReviewLifecycle(t *testing.T) {
	c := isolatedCLI(t)
	setupSweepFixture(t, c, true)

	floor := planning.USDFromCents(5000000)
	share := 5000

	// Case 1: Month-end, unconfirmed, missing destination & funding & 2025-02 card.
	case1 := runSweepReview(t, c, planning.MonthEndSweepReviewRequest{
		Month:        "2025-01",
		ThroughDate:  "2025-02-28",
		ReserveFloor: &floor,
		ShareBps:     &share,
	})
	closing1, ok := case1.Close.ClosingCash.Value()
	if !ok || closing1.Cents() != 6000000 || case1.Close.ClosingSource != "projected" || case1.Close.ClosingDate != "2025-01-31" {
		t.Fatalf("case 1 close: %+v", case1.Close)
	}
	if case1.QuoteDate != "2025-01-31" || case1.QuoteDateReason != "month_end" || case1.Readiness != "provisional" {
		t.Fatalf("case 1 header: quoteDate=%s reason=%s readiness=%s", case1.QuoteDate, case1.QuoteDateReason, case1.Readiness)
	}
	if case1.Destination.Status != "missing" || case1.Quote != nil || case1.ReserveBasis != "unassigned_cash" {
		t.Fatalf("case 1 destination/quote: dest=%+v quote=%+v basis=%s", case1.Destination, case1.Quote, case1.ReserveBasis)
	}
	if !slices.Equal(case1.MissingInputs, []string{"destination_account", "funding_source"}) {
		t.Fatalf("case 1 missingInputs: %v", case1.MissingInputs)
	}
	if len(case1.OutstandingStatements) != 1 || case1.OutstandingStatements[0].CardID != "everyday" || case1.OutstandingStatements[0].PaymentDate != "2025-02-20" || case1.OutstandingStatements[0].Status != "missing" {
		t.Fatalf("case 1 outstandingStatements: %+v", case1.OutstandingStatements)
	}
	if case1.Breakdown == nil || case1.Breakdown.LimitingDate != "2025-02-09" ||
		case1.Breakdown.OperatingCashLimit.Date != "2025-02-09" ||
		case1.Breakdown.OperatingCashLimit.ClosingCash.Cents() != 5600000 ||
		case1.Breakdown.OperatingCashLimit.Headroom.Cents() != 600000 ||
		case1.Breakdown.HouseholdCash.Cents() != 5600000 ||
		case1.Breakdown.CategoryReserve.Cents() != 100000 ||
		case1.Breakdown.UnreservedCash.Cents() != 5500000 ||
		case1.Breakdown.Surplus.Cents() != 500000 ||
		case1.Breakdown.ProposedTransfer.Cents() != 250000 {
		t.Fatalf("case 1 breakdown: %+v", case1.Breakdown)
	}

	// Case 2: Book 2025-02 card ($2,499.97), reconcile 2025-01 ($59,500.00), pass accountId "broker".
	c.must(`{"card_id":"everyday","payment_month":"2025-02","amount_cents":249997}`, "budget", "save-card-statement", "-")
	c.must(`{"month":"2025-01","actual":{"currency":"USD","amount":"59500.00"}}`, "--json", "ops", "reconcile-month")

	case2Req := planning.MonthEndSweepReviewRequest{
		Month:        "2025-01",
		ThroughDate:  "2025-02-28",
		AccountID:    "broker",
		ReserveFloor: &floor,
		ShareBps:     &share,
	}
	case2 := runSweepReview(t, c, case2Req)
	closing2, ok := case2.Close.ClosingCash.Value()
	if !ok || closing2.Cents() != 5950000 || case2.Close.ClosingSource != "reconciled" || case2.Close.Reconciliation == nil ||
		case2.Close.Reconciliation.OriginalProjection.Cents() != 6000000 || case2.Close.Reconciliation.Variance.Cents() != -50000 {
		t.Fatalf("case 2 close: %+v", case2.Close)
	}
	if case2.QuoteDate != "2025-02-01" || case2.QuoteDateReason != "next_open_month" || case2.Readiness != "ready" {
		t.Fatalf("case 2 header: quoteDate=%s reason=%s readiness=%s", case2.QuoteDate, case2.QuoteDateReason, case2.Readiness)
	}
	if len(case2.OutstandingStatements) != 0 || !slices.Equal(case2.MissingInputs, []string{"funding_source"}) {
		t.Fatalf("case 2 statements/missing: out=%+v missing=%v", case2.OutstandingStatements, case2.MissingInputs)
	}
	if case2.CashObservation == nil || case2.CashObservation.Kind != "reconciled" || case2.CashObservation.Selector != "2025-01" || case2.CashObservation.AsOf != "2025-01-31" || case2.CashObservation.Amount.Cents() != 5950000 {
		t.Fatalf("case 2 cashObservation: %+v", case2.CashObservation)
	}
	if case2.Breakdown == nil || case2.Breakdown.LimitingDate != "2025-02-20" ||
		case2.Breakdown.HouseholdCash.Cents() != 5300003 ||
		case2.Breakdown.OperatingCashLimit.Headroom.Cents() != 300003 ||
		case2.Breakdown.CategoryReserve.Cents() != 100000 ||
		case2.Breakdown.UnreservedCash.Cents() != 5200003 ||
		case2.Breakdown.Surplus.Cents() != 200003 ||
		case2.Breakdown.ProposedTransfer.Cents() != 100001 {
		t.Fatalf("case 2 breakdown: %+v", case2.Breakdown)
	}
	// Verify quote matches InvestableSurplus bit-for-bit.
	h, err := planning.OpenReadOnly(t.Context(), os.Getenv("PLANFI_DB"))
	if err != nil {
		t.Fatal(err)
	}
	directQuote, err := h.InvestableSurplus(t.Context(), planning.InvestableSurplusRequest{
		Date:         "2025-02-01",
		ThroughDate:  "2025-02-28",
		AccountID:    "broker",
		ReserveFloor: &floor,
		ShareBps:     &share,
	})
	h.Close()
	if err != nil {
		t.Fatal(err)
	}
	if case2.Quote == nil || !reflect.DeepEqual(*case2.Quote, directQuote) {
		t.Fatalf("case 2 quote mismatch:\nreview: %+v\ndirect: %+v", case2.Quote, directQuote)
	}

	// Case 3: Funding source cap ($800.03 < $1,000.01).
	case3Req := case2Req
	case3Req.FundingSource = sweepFundingSource()
	case3 := runSweepReview(t, c, case3Req)
	if case3.Readiness != "ready" || len(case3.MissingInputs) != 0 || case3.FundingAccountStatus != "checked" {
		t.Fatalf("case 3 readiness/missing: readiness=%s missing=%v funding=%s", case3.Readiness, case3.MissingInputs, case3.FundingAccountStatus)
	}
	if case3.Breakdown == nil || case3.Breakdown.LimitingConstraint != "source" || case3.Breakdown.ProposedTransfer.Cents() != 80003 ||
		case3.Breakdown.FundingSource == nil || case3.Breakdown.FundingSource.LimitingDate != "2025-02-20" || case3.Breakdown.FundingSource.ClosingCash.Cents() != 5100003 || case3.Breakdown.FundingSource.Available.Cents() != 80003 {
		t.Fatalf("case 3 breakdown: %+v", case3.Breakdown)
	}

	// Confirm 2025-02 as well -> quoteDate advances to 2025-03-01.
	c.must(`{"month":"2025-02","actual":{"currency":"USD","amount":"53000.03"}}`, "--json", "ops", "reconcile-month")
	bothClosed := runSweepReview(t, c, planning.MonthEndSweepReviewRequest{
		Month:        "2025-01",
		ThroughDate:  "2025-03-31",
		AccountID:    "broker",
		ReserveFloor: &floor,
		ShareBps:     &share,
	})
	if bothClosed.QuoteDate != "2025-03-01" || bothClosed.QuoteDateReason != "next_open_month" || bothClosed.Close.Month != "2025-01" {
		t.Fatalf("both closed: quoteDate=%s reason=%s close=%+v", bothClosed.QuoteDate, bothClosed.QuoteDateReason, bothClosed.Close)
	}
}

func TestMonthEndSweepReviewMissingInputsAndStatements(t *testing.T) {
	floor := planning.USDFromCents(5000000)
	share := 5000

	t.Run("unconfirmed_current_month_card_and_sorting", func(t *testing.T) {
		c := isolatedCLI(t)
		setupSweepFixture(t, c, false) // 2025-01 card NOT entered
		// Add a second card with an estimated allowance and earlier close date to test sorting.
		c.must(`{"id":"alpha","name":"Alpha Card","closing_day":15,"payment_day":18}`, "budget", "save-card", "-")
		c.must(`{"card_id":"alpha","payment_month":"2025-01","amount_cents":5000}`, "budget", "set-card-allowance", "-")

		// Before confirmation, throughDate 2025-02-15 (before Feb 20): both 2025-01 cards are outstanding, sorted by statementCloseDate.
		before := runSweepReview(t, c, planning.MonthEndSweepReviewRequest{
			Month:        "2025-01",
			ThroughDate:  "2025-02-15",
			AccountID:    "broker",
			ReserveFloor: &floor,
			ShareBps:     &share,
		})
		if before.Readiness != "provisional" || before.QuoteDate != "2025-01-31" || len(before.CardInputs) != 0 {
			t.Fatalf("case 5 before: readiness=%s quoteDate=%s cardInputs=%+v", before.Readiness, before.QuoteDate, before.CardInputs)
		}
		if len(before.OutstandingStatements) != 2 ||
			before.OutstandingStatements[0].CardID != "alpha" || before.OutstandingStatements[0].Status != "estimated" ||
			before.OutstandingStatements[1].CardID != "everyday" || before.OutstandingStatements[1].Status != "missing" {
			t.Fatalf("case 5 outstanding before: %+v", before.OutstandingStatements)
		}

		// After confirming 2025-01, settled current-month cycles drop from outstandingStatements.
		c.must(`{"month":"2025-01","actual":{"currency":"USD","amount":"59500.00"}}`, "--json", "ops", "reconcile-month")
		after := runSweepReview(t, c, planning.MonthEndSweepReviewRequest{
			Month:        "2025-01",
			ThroughDate:  "2025-02-15",
			AccountID:    "broker",
			ReserveFloor: &floor,
			ShareBps:     &share,
		})
		if after.Readiness != "ready" || after.QuoteDate != "2025-02-01" || len(after.OutstandingStatements) != 0 {
			t.Fatalf("case 5 after: readiness=%s quoteDate=%s outstanding=%+v", after.Readiness, after.QuoteDate, after.OutstandingStatements)
		}
	})

	t.Run("entered_zero_excluded", func(t *testing.T) {
		c := isolatedCLI(t)
		setupSweepFixture(t, c, true) // 2025-01 statement booked at $0.00 (entered_zero)
		got := runSweepReview(t, c, planning.MonthEndSweepReviewRequest{
			Month:        "2025-01",
			ThroughDate:  "2025-02-15",
			AccountID:    "broker",
			ReserveFloor: &floor,
			ShareBps:     &share,
		})
		if got.Readiness != "ready" || len(got.OutstandingStatements) != 0 {
			t.Fatalf("entered_zero should not be outstanding: readiness=%s out=%+v", got.Readiness, got.OutstandingStatements)
		}
	})

	t.Run("empty_household_no_opening_cash", func(t *testing.T) {
		c := isolatedCLI(t)
		got := runSweepReview(t, c, planning.MonthEndSweepReviewRequest{
			Month:        "2025-01",
			ThroughDate:  "2025-02-28",
			ReserveFloor: &floor,
			ShareBps:     &share,
		})
		if got.Readiness != "incomplete" || got.Close.ClosingSource != "unknown" || got.Breakdown != nil || got.Quote != nil || got.CashObservation != nil || got.CashCoverage != nil {
			t.Fatalf("empty household: %+v", got)
		}
		if !slices.Equal(got.MissingInputs, []string{"destination_account", "funding_source", "opening_cash"}) {
			t.Fatalf("empty household missingInputs: %v", got.MissingInputs)
		}
		if got.OutstandingStatements == nil || got.CardInputs == nil {
			t.Fatal("slices must be non-nil")
		}
	})

	t.Run("ten_year_partial_and_zero_cash_coverage", func(t *testing.T) {
		c := isolatedCLI(t)
		c.must(readinessBroker, "--json", "ops", "save-investment-account")
		c.must(`{"date":"2020-01-01","amount":{"currency":"USD","amount":"60000.00"}}`, "--json", "ops", "set-opening-cash")

		// Partial coverage: 2029-12-31..2030-01-01 covered, 2030-01-02 uncovered.
		partial := runSweepReview(t, c, planning.MonthEndSweepReviewRequest{
			Month:        "2029-12",
			ThroughDate:  "2030-01-03",
			AccountID:    "broker",
			ReserveFloor: &floor,
			ShareBps:     &share,
		})
		if partial.Readiness != "provisional" || partial.Breakdown == nil || partial.Quote == nil ||
			partial.CashCoverage == nil || partial.CashCoverage.Status != "incomplete" || partial.CashCoverage.FirstUncoveredDate != "2030-01-02" {
			t.Fatalf("partial 10-year coverage: %+v", partial)
		}

		// Zero coverage: 2030-01-31 is within month 120 (2030-01) but after 2030-01-01 (last covered day).
		zeroCov := runSweepReview(t, c, planning.MonthEndSweepReviewRequest{
			Month:        "2030-01",
			ThroughDate:  "2030-01-31",
			AccountID:    "broker",
			ReserveFloor: &floor,
			ShareBps:     &share,
		})
		if zeroCov.Readiness != "incomplete" || zeroCov.Breakdown != nil || zeroCov.Quote != nil || zeroCov.CashCoverage != nil {
			t.Fatalf("zero 10-year coverage: %+v", zeroCov)
		}
		if !slices.Equal(zeroCov.MissingInputs, []string{"cash_coverage", "funding_source"}) {
			t.Fatalf("zero 10-year missingInputs: %v", zeroCov.MissingInputs)
		}
	})
}

func TestMonthEndSweepReviewActualTransferAndReplay(t *testing.T) {
	c := isolatedCLI(t)
	setupSweepFixture(t, c, true)
	c.must(`{"card_id":"everyday","payment_month":"2025-02","amount_cents":249997}`, "budget", "save-card-statement", "-")
	c.must(`{"month":"2025-01","actual":{"currency":"USD","amount":"59500.00"}}`, "--json", "ops", "reconcile-month")

	// Create an Invest scenario ("default") with $10,000.00 brokerage and link it to 2025-02 Budget cash.
	c.must(`{"scenario":"default","plan":{"age":40,"retirementAge":65,"lifeExpectancy":90,"years":1,"inflationRate":0,"safeWithdrawalRate":0.04,"desiredAnnualSpend":{"currency":"USD","amount":"0.00"},"cash":{"initialValue":{"currency":"USD","amount":"0.00"},"monthlyContribution":{"currency":"USD","amount":"0.00"},"annualAppreciationRate":0},"stocks":{"initialValue":{"currency":"USD","amount":"10000.00"},"monthlyContribution":{"currency":"USD","amount":"0.00"},"annualAppreciationRate":0}}}`, "--json", "ops", "create-scenario")
	c.must("", "invest", "use-budget-cash", "-link", "-month", "2025-02")

	// Snapshot before running review.
	recordsBefore := string(operationResult(t, c, `{}`, "ops", "list-budget-records"))
	accountBefore := string(operationResult(t, c, `{"account":"broker"}`, "ops", "get-investment-account"))
	investBefore := c.must("", "--json", "invest", "accounts")

	floor := planning.USDFromCents(5000000)
	share := 5000
	req := planning.MonthEndSweepReviewRequest{
		Month:         "2025-01",
		ThroughDate:   "2025-02-28",
		AccountID:     "broker",
		ReserveFloor:  &floor,
		ShareBps:      &share,
		FundingSource: sweepFundingSource(),
	}
	beforeReview := runSweepReview(t, c, req)
	if beforeReview.Breakdown.ProposedTransfer.Cents() != 80003 {
		t.Fatalf("pre-transfer proposedTransfer = %d, want 80003", beforeReview.Breakdown.ProposedTransfer.Cents())
	}

	// Verify read-only review left everything byte-for-byte unchanged.
	if got := string(operationResult(t, c, `{}`, "ops", "list-budget-records")); got != recordsBefore {
		t.Fatalf("review mutated budget records:\nbefore: %s\nafter:  %s", recordsBefore, got)
	}
	if got := string(operationResult(t, c, `{"account":"broker"}`, "ops", "get-investment-account")); got != accountBefore {
		t.Fatalf("review mutated investment account")
	}
	if got := c.must("", "--json", "invest", "accounts"); got != investBefore {
		t.Fatalf("review mutated invest accounts")
	}

	// Execute actual transfer via planfi invest transfer.
	firstTransfer := c.must("", "--json", "invest", "transfer", "-id", "sweep-2025-02-01", "-on", "2025-02-01", "-from", "budget", "-to", "brokerage", "-amount", "800.03")
	var transferEnv struct {
		OK     bool `json:"ok"`
		Result struct {
			AlreadyPosted bool `json:"already_posted"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(firstTransfer), &transferEnv); err != nil || !transferEnv.OK || transferEnv.Result.AlreadyPosted {
		t.Fatalf("first transfer: %s (err=%v)", firstTransfer, err)
	}

	// Verify Budget debit, Invest brokerage credit, and net worth invariant ($63,000.03).
	var febMonth planning.BudgetMonth
	if err := json.Unmarshal(operationResult(t, c, `{"month":"2025-02"}`, "ops", "budget-month"), &febMonth); err != nil {
		t.Fatal(err)
	}
	febClosing, ok := febMonth.Closing.Value()
	if !ok || febMonth.Transfers.Cents() != -80003 || febClosing.Cents() != 5220000 {
		t.Fatalf("2025-02 budget-month after transfer: %+v", febMonth)
	}
	var investAccountsEnv struct {
		Result struct {
			Cash struct {
				Source    string  `json:"source"`
				Effective float64 `json:"effective_usd"`
			} `json:"cash"`
			Brokerage struct {
				TotalCents int64 `json:"estimated_total_cents"`
			} `json:"brokerage"`
		} `json:"result"`
	}
	accountsRaw := c.must("", "--json", "invest", "accounts")
	if err := json.Unmarshal([]byte(accountsRaw), &investAccountsEnv); err != nil {
		t.Fatal(err)
	}
	if investAccountsEnv.Result.Cash.Source != "budget" || investAccountsEnv.Result.Cash.Effective != 52200 || investAccountsEnv.Result.Brokerage.TotalCents != 1080003 {
		t.Fatalf("invest accounts after transfer: %+v (raw=%s)", investAccountsEnv.Result, accountsRaw)
	}
	// Net worth invariant: $52,200.00 Budget cash + $10,800.03 brokerage = $63,000.03.
	if febClosing.Cents()+investAccountsEnv.Result.Brokerage.TotalCents != 6300003 {
		t.Fatalf("net worth invariant broken: %d + %d != 6300003", febClosing.Cents(), investAccountsEnv.Result.Brokerage.TotalCents)
	}

	// Retry identical transfer -> idempotent replay (already_posted: true, zero duplicate legs).
	replayTransfer := c.must("", "--json", "invest", "transfer", "-id", "sweep-2025-02-01", "-on", "2025-02-01", "-from", "budget", "-to", "brokerage", "-amount", "800.03")
	if err := json.Unmarshal([]byte(replayTransfer), &transferEnv); err != nil || !transferEnv.OK || !transferEnv.Result.AlreadyPosted {
		t.Fatalf("replay transfer: %s (err=%v)", replayTransfer, err)
	}
	var transferListEnv struct {
		Result []map[string]any `json:"result"`
	}
	listRaw := c.must("", "--json", "invest", "transfer", "-list")
	if err := json.Unmarshal([]byte(listRaw), &transferListEnv); err != nil || len(transferListEnv.Result) != 1 {
		t.Fatalf("expected 1 transfer after replay, got: %s (err=%v)", listRaw, err)
	}

	// Mismatched retry fails with zero mutation.
	if _, err := c.call("", "--json", "invest", "transfer", "-id", "sweep-2025-02-01", "-on", "2025-02-01", "-from", "budget", "-to", "brokerage", "-amount", "500.00"); err == nil {
		t.Fatal("mismatched transfer retry succeeded unexpectedly")
	}
	if got := c.must("", "--json", "invest", "accounts"); got != accountsRaw {
		t.Fatalf("mismatched retry mutated accounts")
	}

	// Post-transfer review reflects reduced Budget cash ($1,200.00 surplus, $600.00 proposed at 50%) without mutating state.
	recordsPostTransfer := string(operationResult(t, c, `{}`, "ops", "list-budget-records"))
	postReview := runSweepReview(t, c, planning.MonthEndSweepReviewRequest{
		Month:        "2025-01",
		ThroughDate:  "2025-02-28",
		AccountID:    "broker",
		ReserveFloor: &floor,
		ShareBps:     &share,
	})
	if postReview.Breakdown == nil || postReview.Breakdown.Surplus.Cents() != 120000 || postReview.Breakdown.ProposedTransfer.Cents() != 60000 {
		t.Fatalf("post-transfer review breakdown: %+v", postReview.Breakdown)
	}
	if got := string(operationResult(t, c, `{}`, "ops", "list-budget-records")); got != recordsPostTransfer {
		t.Fatal("post-transfer review mutated budget records")
	}
}

func TestMonthEndSweepReviewValidation(t *testing.T) {
	c := isolatedCLI(t)
	setupSweepFixture(t, c, true)
	c.must(`{"account":{"id":"ira","name":"Traditional IRA","owners":["alex"],"institution":"Example Custodian","kind":"traditional-ira","asOf":"2025-01-01","balance":{"status":"known","value":{"currency":"USD","amount":"10000.00"}}}}`, "--json", "ops", "save-investment-account")
	c.must(`{"month":"2025-01","actual":{"currency":"USD","amount":"59500.00"}}`, "--json", "ops", "reconcile-month")

	floor := planning.USDFromCents(5000000)
	share := 5000

	// Valid explicit quoteDate after confirmed 2025-01.
	explicit := runSweepReview(t, c, planning.MonthEndSweepReviewRequest{
		Month:        "2025-01",
		ThroughDate:  "2025-02-28",
		QuoteDate:    "2025-02-05",
		AccountID:    "broker",
		ReserveFloor: &floor,
		ShareBps:     &share,
	})
	if explicit.QuoteDate != "2025-02-05" || explicit.QuoteDateReason != "explicit" {
		t.Fatalf("explicit quoteDate: date=%s reason=%s", explicit.QuoteDate, explicit.QuoteDateReason)
	}

	expectErr := func(name, body, wantCode, wantPointer, wantMsgSubstr string) {
		t.Helper()
		out, err := c.call(body, "--json", "ops", "month-end-sweep-review")
		if err == nil {
			t.Fatalf("%s: expected error, got %s", name, out)
		}
		var env struct {
			OK    bool `json:"ok"`
			Error struct {
				Code    string `json:"code"`
				Message string `json:"message"`
				Pointer string `json:"pointer"`
			} `json:"error"`
		}
		if uerr := json.Unmarshal([]byte(out), &env); uerr != nil {
			t.Fatalf("%s: unmarshal error envelope %q: %v", name, out, uerr)
		}
		if env.OK || env.Error.Code != wantCode || env.Error.Pointer != wantPointer {
			t.Fatalf("%s: got code=%q pointer=%q msg=%q, want code=%q pointer=%q", name, env.Error.Code, env.Error.Pointer, env.Error.Message, wantCode, wantPointer)
		}
		if wantMsgSubstr != "" && !strings.Contains(env.Error.Message, wantMsgSubstr) {
			t.Fatalf("%s: message %q missing %q", name, env.Error.Message, wantMsgSubstr)
		}
	}

	expectErr("closed_month_quoteDate", `{"month":"2025-01","throughDate":"2025-02-28","quoteDate":"2025-01-31","reserveFloor":{"currency":"USD","amount":"50000.00"},"shareBps":5000}`, "invalid_input", "/quoteDate", "2025-02-01")
	expectErr("pre_month_end_quoteDate", `{"month":"2025-02","throughDate":"2025-03-31","quoteDate":"2025-02-15","reserveFloor":{"currency":"USD","amount":"50000.00"},"shareBps":5000}`, "invalid_input", "/quoteDate", "2025-02-28")
	expectErr("through_before_quote", `{"month":"2025-01","throughDate":"2025-01-31","reserveFloor":{"currency":"USD","amount":"50000.00"},"shareBps":5000}`, "invalid_input", "/throughDate", "2025-02-01")
	expectErr("invalid_month", `{"month":"2025-13","throughDate":"2025-02-28","reserveFloor":{"currency":"USD","amount":"50000.00"},"shareBps":5000}`, "invalid_input", "/month", "")
	expectErr("negative_reserve_floor", `{"month":"2025-01","throughDate":"2025-02-28","reserveFloor":{"currency":"USD","amount":"-1.00"},"shareBps":5000}`, "invalid_input", "/reserveFloor", "")
	expectErr("share_bps_over_10000", `{"month":"2025-01","throughDate":"2025-02-28","reserveFloor":{"currency":"USD","amount":"50000.00"},"shareBps":10001}`, "invalid_input", "/shareBps", "")
	expectErr("unknown_account", `{"month":"2025-01","throughDate":"2025-02-28","accountId":"does-not-exist","reserveFloor":{"currency":"USD","amount":"50000.00"},"shareBps":5000}`, "not_found", "", "")
	expectErr("non_brokerage_account", `{"month":"2025-01","throughDate":"2025-02-28","accountId":"ira","reserveFloor":{"currency":"USD","amount":"50000.00"},"shareBps":5000}`, "invalid_input", "/accountId", "")
	expectErr("unknown_json_field", `{"month":"2025-01","throughDate":"2025-02-28","reserveFloor":{"currency":"USD","amount":"50000.00"},"shareBps":5000,"extraField":true}`, "invalid_input", "/extraField", "")
}

func TestMonthEndSweepReviewMemoryStoreParity(t *testing.T) {
	ctx := t.Context()
	mem, err := planning.WithStore(memory.New())
	if err != nil {
		t.Fatal(err)
	}
	defer mem.Close()

	if _, err := mem.SetOpeningCash(ctx, "2025-01-01", planning.USDFromCents(6000000), ""); err != nil {
		t.Fatal(err)
	}
	if _, err := mem.SaveEntry(ctx, planning.Entry{
		ID: "rent-feb", Name: "February Rent", Kind: "expense",
		Amount: planning.USDFromCents(400000), Frequency: "once", StartDate: "2025-02-09",
	}, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := mem.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
		Account: planning.InvestmentAccount{
			ID: "broker", Name: "Example Brokerage", Owners: []string{"alex"},
			Institution: "Example Custodian", Kind: "brokerage", AsOf: "2025-01-01",
			Balance: planning.KnownBalance(planning.USDFromCents(1000000)),
		},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := mem.ReconcileMonth(ctx, "2025-01", planning.USDFromCents(5950000), ""); err != nil {
		t.Fatal(err)
	}

	floor := planning.USDFromCents(5000000)
	share := 5000
	req := planning.MonthEndSweepReviewRequest{
		Month:        "2025-01",
		ThroughDate:  "2025-02-28",
		AccountID:    "broker",
		ReserveFloor: &floor,
		ShareBps:     &share,
	}
	memResult, err := mem.MonthEndSweepReview(ctx, req)
	if err != nil {
		t.Fatal(err)
	}

	c := isolatedCLI(t)
	c.must(`{"date":"2025-01-01","amount":{"currency":"USD","amount":"60000.00"}}`, "--json", "ops", "set-opening-cash")
	c.must(`{"entry":{"id":"rent-feb","name":"February Rent","kind":"expense","amount":{"currency":"USD","amount":"4000.00"},"frequency":"once","startDate":"2025-02-09"}}`, "--json", "ops", "save-entry")
	c.must(`{"account":{"id":"broker","name":"Example Brokerage","owners":["alex"],"institution":"Example Custodian","kind":"brokerage","asOf":"2025-01-01","balance":{"status":"known","value":{"currency":"USD","amount":"10000.00"}}}}`, "--json", "ops", "save-investment-account")
	c.must(`{"month":"2025-01","actual":{"currency":"USD","amount":"59500.00"}}`, "--json", "ops", "reconcile-month")

	cliResult := runSweepReview(t, c, req)
	if memResult.Close.Reconciliation == nil || memResult.Close.Reconciliation.Revision == "" ||
		cliResult.Close.Reconciliation == nil || cliResult.Close.Reconciliation.Revision == "" {
		t.Fatalf("expected non-empty reconciliation revisions: mem=%+v cli=%+v", memResult.Close.Reconciliation, cliResult.Close.Reconciliation)
	}
	memResult.Close.Reconciliation.Revision = ""
	cliResult.Close.Reconciliation.Revision = ""
	if !reflect.DeepEqual(memResult, cliResult) {
		mj, _ := json.Marshal(memResult)
		cj, _ := json.Marshal(cliResult)
		t.Fatalf("memory vs SQLite/CLI mismatch:\nmem: %s\ncli: %s", mj, cj)
	}
}
