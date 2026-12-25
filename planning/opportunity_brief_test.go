package planning_test

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/planning"
)

func openBriefStores(t *testing.T, fn func(t *testing.T, h *planning.Household)) {
	t.Helper()
	t.Run("memory", func(t *testing.T) {
		h, err := planning.WithStore(memory.New())
		if err != nil {
			t.Fatal(err)
		}
		defer h.Close()
		fn(t, h)
	})
	t.Run("sqlite", func(t *testing.T) {
		requireSQLite(t)
		h, err := planning.Open(t.Context(), filepath.Join(t.TempDir(), "brief.sqlite"))
		if err != nil {
			t.Fatal(err)
		}
		defer h.Close()
		fn(t, h)
	})
}

func findBriefSection(t *testing.T, res planning.OpportunityBriefResult, name string) planning.OpportunitySectionSummary {
	t.Helper()
	for _, s := range res.Sections {
		if s.Section == name {
			return s
		}
	}
	t.Fatalf("section %q not found in %+v", name, res.Sections)
	return planning.OpportunitySectionSummary{}
}

func assertBriefCanonicalSectionsAndNoNulls(t *testing.T, res planning.OpportunityBriefResult) {
	t.Helper()
	wantOrder := []string{
		"cash_calendar",
		"bill_variance",
		"tax_loss_harvesting",
		"roth_conversion",
		"debt_payoff",
		"mortgage_refinance",
		"rmd_qcd",
		"social_security",
		"education_529",
		"hsa_strategy",
		"healthcare_bridge",
		"household_risk",
		"goal_feasibility",
		"tax_year_position",
	}
	if len(res.Sections) != len(wantOrder) {
		t.Fatalf("expected %d sections, got %d", len(wantOrder), len(res.Sections))
	}
	for i, want := range wantOrder {
		if res.Sections[i].Section != want {
			t.Fatalf("section[%d] = %q, want %q", i, res.Sections[i].Section, want)
		}
	}
	raw, err := json.Marshal(res)
	if err != nil {
		t.Fatal(err)
	}
	s := string(raw)
	for _, bad := range []string{`"sections":null`, `"opportunities":null`, `"diagnostics":null`, `"caveats":null`} {
		if strings.Contains(s, bad) {
			t.Fatalf("JSON marshaled nil slice (%s): %s", bad, s)
		}
	}
}

func importBriefCSV(t *testing.T, ctx context.Context, h *planning.Household, csv string) {
	t.Helper()
	if _, err := h.ImportBankStatement(ctx, planning.BankStatementRequest{
		Destination: "checking",
		BankID:      "bank-1",
		AccountID:   "acct-1",
		Statement:   csv,
		CSVMapping: &planning.BankCSVMapping{
			AccountType:     "deposit",
			Currency:        "USD",
			DateFormat:      "YYYY-MM-DD",
			DateColumn:      "Date",
			PayeeColumn:     "Payee",
			ReferenceColumn: "Ref",
			AmountColumn:    "Amount",
		},
	}); err != nil {
		t.Fatal(err)
	}
}

func TestOpportunityBriefCaseF1OverdraftAndBoundary(t *testing.T) {
	openBriefStores(t, func(t *testing.T, h *planning.Household) {
		ctx := t.Context()
		if _, err := h.SetOpeningCash(ctx, "2026-06-01", usd(t, "1000.00"), ""); err != nil {
			t.Fatal(err)
		}
		var taxRev planning.Revision
		for _, e := range []planning.Entry{
			{ID: "rent", Name: "Rent", Kind: planning.Expense, Frequency: planning.Once, StartDate: "2026-06-05", Amount: usd(t, "800.00")},
			{ID: "paycheck", Name: "Paycheck", Kind: planning.Income, Frequency: planning.Once, StartDate: "2026-06-10", Amount: usd(t, "1000.00")},
			{ID: "tax", Name: "Quarterly Tax", Kind: planning.Expense, Frequency: planning.Once, StartDate: "2026-06-20", Amount: usd(t, "1200.01")},
			{ID: "refund", Name: "Refund", Kind: planning.Income, Frequency: planning.Once, StartDate: "2026-06-25", Amount: usd(t, "500.00")},
		} {
			rev, err := h.SaveEntry(ctx, e, "")
			if err != nil {
				t.Fatal(err)
			}
			if e.ID == "tax" {
				taxRev = rev
			}
		}

		floor := usd(t, "500.00")
		res, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{
			AsOf: "2026-06-15",
			CashCalendar: &planning.CashCalendarBriefOptions{
				ThroughMonth: "2026-06",
				ReserveFloor: &floor,
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		assertBriefCanonicalSectionsAndNoNulls(t, res)
		sec := findBriefSection(t, res, "cash_calendar")
		if sec.Status != "ready" || sec.OpportunityCount != 2 {
			t.Fatalf("unexpected cash_calendar section: %+v", sec)
		}
		if sec.HeadlineMetric == nil || sec.HeadlineMetric.Kind != "lowest_projected_cash" {
			t.Fatalf("unexpected headlineMetric: %+v", sec.HeadlineMetric)
		}
		low, ok := sec.HeadlineMetric.Value.Value()
		if !ok || low != usd(t, "-0.01") {
			t.Fatalf("lowest_projected_cash = (%v, %v), want -$0.01", low, ok)
		}
		if len(res.Opportunities) != 2 {
			t.Fatalf("expected 2 cash breaches, got %d: %+v", len(res.Opportunities), res.Opportunities)
		}
		// Breach B (overdraft -$0.01 on 2026-06-20) must rank #1 ahead of earlier non-overdraft Breach A (2026-06-05).
		b1, b2 := res.Opportunities[0], res.Opportunities[1]
		if b1.ID != "cash_calendar:breach:2026-06-20" || b1.PriorityRank != 1 || b1.PriorityTier != "liquidity_risk" {
			t.Fatalf("expected Breach B #1, got %+v", b1)
		}
		gap1, _ := b1.Metric.Value.Value()
		if gap1 != usd(t, "500.01") || !slices.Equal(b1.Caveats, []string{"cash_overdraft", "unrecovered_in_horizon"}) {
			t.Fatalf("unexpected Breach B metric/caveats: %+v", b1)
		}
		if b2.ID != "cash_calendar:breach:2026-06-05" {
			t.Fatalf("expected Breach A #2, got %+v", b2)
		}
		gap2, _ := b2.Metric.Value.Value()
		if gap2 != usd(t, "300.00") || len(b2.Caveats) != 0 {
			t.Fatalf("unexpected Breach A metric/caveats: %+v", b2)
		}

		// Adjacent $0.01 boundary: change tax to $1,200.00 -> close on 2026-06-20 is $0.00 (no longer overdraft).
		if _, err := h.SaveEntry(ctx, planning.Entry{
			ID: "tax", Name: "Quarterly Tax", Kind: planning.Expense, Frequency: planning.Once, StartDate: "2026-06-20", Amount: usd(t, "1200.00"),
		}, taxRev); err != nil {
			t.Fatal(err)
		}
		res2, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{
			AsOf: "2026-06-15",
			CashCalendar: &planning.CashCalendarBriefOptions{
				ThroughMonth: "2026-06",
				ReserveFloor: &floor,
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		if len(res2.Opportunities) != 2 || res2.Opportunities[0].ID != "cash_calendar:breach:2026-06-05" || res2.Opportunities[1].ID != "cash_calendar:breach:2026-06-20" {
			t.Fatalf("adjacent boundary ordering mismatch: %+v", res2.Opportunities)
		}
		if slices.Contains(res2.Opportunities[1].Caveats, "cash_overdraft") {
			t.Fatalf("$0.00 close must not be flagged cash_overdraft: %+v", res2.Opportunities[1].Caveats)
		}

		// Default reserveFloor ($0.00): $0.00 >= $0.00 -> 0 breaches, ready, Known($0.00).
		res3, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{AsOf: "2026-06-15"})
		if err != nil {
			t.Fatal(err)
		}
		sec3 := findBriefSection(t, res3, "cash_calendar")
		low3, ok3 := sec3.HeadlineMetric.Value.Value()
		if sec3.Status != "ready" || sec3.OpportunityCount != 0 || !ok3 || low3 != usd(t, "0.00") || len(res3.Opportunities) != 0 {
			t.Fatalf("default floor boundary mismatch: sec=%+v opps=%+v", sec3, res3.Opportunities)
		}
	})
}

func TestOpportunityBriefCaseF2PartialAndMissingOpeningCash(t *testing.T) {
	ctx := t.Context()
	h, err := planning.WithStore(memory.New())
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()

	// Missing opening cash -> insufficient_input, headlineMetric nil, 0 items.
	res1, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{AsOf: "2026-06-15"})
	if err != nil {
		t.Fatal(err)
	}
	assertBriefCanonicalSectionsAndNoNulls(t, res1)
	sec1 := findBriefSection(t, res1, "cash_calendar")
	if sec1.Status != "insufficient_input" || sec1.HeadlineMetric != nil || sec1.OpportunityCount != 0 || len(sec1.Diagnostics) != 1 || sec1.Diagnostics[0].Code != "missing_opening_cash" {
		t.Fatalf("missing opening cash mismatch: %+v", sec1)
	}

	// Partial calendar coverage: opening cash on 2026-06-10 ($100.00), expense $150.00 on 2026-06-12 -> close -$50.00.
	if _, err := h.SetOpeningCash(ctx, "2026-06-10", usd(t, "100.00"), ""); err != nil {
		t.Fatal(err)
	}
	if _, err := h.SaveEntry(ctx, planning.Entry{
		ID: "bill", Name: "Emergency Repair", Kind: planning.Expense, Frequency: planning.Once, StartDate: "2026-06-12", Amount: usd(t, "150.00"),
	}, ""); err != nil {
		t.Fatal(err)
	}
	res2, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{AsOf: "2026-06-15"})
	if err != nil {
		t.Fatal(err)
	}
	sec2 := findBriefSection(t, res2, "cash_calendar")
	if sec2.Status != "incomplete" || sec2.OpportunityCount != 1 || len(sec2.Diagnostics) != 1 || sec2.Diagnostics[0].Code != "partial_calendar_coverage" {
		t.Fatalf("partial coverage section mismatch: %+v", sec2)
	}
	if sec2.HeadlineMetric == nil || sec2.HeadlineMetric.Kind != "lowest_projected_cash" {
		t.Fatalf("expected headline metric on incomplete coverage: %+v", sec2.HeadlineMetric)
	}
	if _, known := sec2.HeadlineMetric.Value.Value(); known {
		t.Fatalf("partial coverage headline metric must be unknown, got %+v", sec2.HeadlineMetric.Value)
	}
	if len(res2.Opportunities) != 1 || res2.Opportunities[0].ID != "cash_calendar:breach:2026-06-12" {
		t.Fatalf("expected covered breach to be surfaced, got %+v", res2.Opportunities)
	}
	gap, _ := res2.Opportunities[0].Metric.Value.Value()
	if gap != usd(t, "50.00") {
		t.Fatalf("peakGap = %s, want $50.00", gap)
	}
}

func TestOpportunityBriefCaseF3BillVarianceGuardAndOrdering(t *testing.T) {
	ctx := t.Context()
	h, err := planning.WithStore(memory.New())
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()

	// No scheduled bills -> not_applicable.
	res0, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{AsOf: "2026-06-15"})
	if err != nil {
		t.Fatal(err)
	}
	sec0 := findBriefSection(t, res0, "bill_variance")
	if sec0.Status != "not_applicable" || len(sec0.Diagnostics) != 1 || sec0.Diagnostics[0].Code != "no_scheduled_bills" {
		t.Fatalf("expected not_applicable, got %+v", sec0)
	}

	// Scheduled rent $1,250.37 due 2026-06-05, 0 bank postings in 2026-06 -> insufficient_input, 0 items.
	if _, err := h.SaveEntry(ctx, planning.Entry{
		ID: "rent-due", Name: "Rent", Kind: planning.Expense, Frequency: planning.Once, StartDate: "2026-06-05", Amount: usd(t, "1250.37"),
	}, ""); err != nil {
		t.Fatal(err)
	}
	res1, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{AsOf: "2026-06-15"})
	if err != nil {
		t.Fatal(err)
	}
	sec1 := findBriefSection(t, res1, "bill_variance")
	if sec1.Status != "insufficient_input" || sec1.OpportunityCount != 0 || sec1.HeadlineMetric != nil || len(sec1.Diagnostics) != 1 || sec1.Diagnostics[0].Code != "no_bank_postings_for_month" || len(res1.Opportunities) != 0 {
		t.Fatalf("false-positive guard failed: sec=%+v opps=%+v", sec1, res1.Opportunities)
	}

	// Fresh household with imported bank statement per Case F3.
	h2, err := planning.WithStore(memory.New())
	if err != nil {
		t.Fatal(err)
	}
	defer h2.Close()
	for _, e := range []planning.Entry{
		{ID: "internet", Name: "Internet", Kind: planning.Expense, Frequency: planning.Monthly, StartDate: "2026-06-05", Amount: usd(t, "65.00")},
		{ID: "utility", Name: "Utility", Kind: planning.Expense, Frequency: planning.Monthly, StartDate: "2026-06-08", Amount: usd(t, "120.00")},
		{ID: "gym", Name: "Gym", Kind: planning.Expense, Frequency: planning.Monthly, StartDate: "2026-06-10", Amount: usd(t, "49.99")},
		{ID: "rent", Name: "Rent", Kind: planning.Expense, Frequency: planning.Monthly, StartDate: "2026-06-25", Amount: usd(t, "1500.00")},
	} {
		if _, err := h2.SaveEntry(ctx, e, ""); err != nil {
			t.Fatal(err)
		}
	}
	importBriefCSV(t, ctx, h2, "Date,Payee,Ref,Amount\n2026-06-05,Internet Autopay,fit-1,-80.07\n2026-06-08,Utility Co,fit-2,-109.93\n")

	res2, err := h2.OpportunityBrief(ctx, planning.OpportunityBriefRequest{AsOf: "2026-06-15"})
	if err != nil {
		t.Fatal(err)
	}
	sec2 := findBriefSection(t, res2, "bill_variance")
	if sec2.Status != "ready" || sec2.OpportunityCount != 3 || sec2.HeadlineMetric != nil {
		t.Fatalf("unexpected bill_variance section: %+v", sec2)
	}
	if len(res2.Opportunities) != 3 {
		t.Fatalf("expected 3 bill items, got %+v", res2.Opportunities)
	}
	wantIDs := []string{
		"bill_variance:missing:gym:2026-06-10",
		"bill_variance:changed:internet:2026-06-05",
		"bill_variance:changed:utility:2026-06-08",
	}
	wantAmounts := []planning.USD{usd(t, "49.99"), usd(t, "15.07"), usd(t, "-10.07")}
	for i := range wantIDs {
		got := res2.Opportunities[i]
		val, ok := got.Metric.Value.Value()
		if got.ID != wantIDs[i] || !ok || val != wantAmounts[i] {
			t.Fatalf("item[%d] = (%s, %s), want (%s, %s)", i, got.ID, val, wantIDs[i], wantAmounts[i])
		}
	}
}

func TestOpportunityBriefCaseF4TLHWashSalePriorityAndIncompleteValuation(t *testing.T) {
	ctx := t.Context()
	h, err := planning.WithStore(memory.New())
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()

	// Taxable account with lot-clean (VTI basis $2,500, val $2,000 -> -$500) and lot-wash (QQQ basis $4,000, val $3,000 -> -$1,000).
	vtiBasis := usd(t, "2500.00")
	qqqBasis := usd(t, "4000.00")
	taxable, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
		Account: planning.InvestmentAccount{
			ID:          "taxable-main",
			Name:        "Taxable Main",
			Owners:      []string{"Alex"},
			Institution: "Example Brokerage",
			Kind:        "brokerage",
			AsOf:        "2026-06-15",
			Balance:     planning.KnownBalance(usd(t, "5000.00")),
			Holdings: []planning.InvestmentHolding{
				{
					Name:       "VTI",
					Symbol:     "VTI",
					AssetClass: "us_equity",
					Value:      usd(t, "2000.00"),
					CostBasis:  &vtiBasis,
					Lot: &planning.BrokerageLot{
						ID:       "lot-clean",
						Acquired: "2024-01-10",
						Shares:   10,
					},
				},
				{
					Name:       "QQQ",
					Symbol:     "QQQ",
					AssetClass: "us_equity",
					Value:      usd(t, "3000.00"),
					CostBasis:  &qqqBasis,
					Lot: &planning.BrokerageLot{
						ID:       "lot-wash",
						Acquired: "2024-02-10",
						Shares:   10,
					},
				},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	// Same-owner traditional-ira bought QQQ on 2026-06-01 -> ira_permanent_disallowance.
	if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
		Account: planning.InvestmentAccount{
			ID:          "trad-ira",
			Name:        "Traditional IRA",
			Owners:      []string{"Alex"},
			Institution: "Example IRA",
			Kind:        "traditional-ira",
			AsOf:        "2026-06-15",
			Balance:     planning.KnownBalance(usd(t, "3000.00")),
			Holdings: []planning.InvestmentHolding{
				{
					Name:                "QQQ",
					Symbol:              "QQQ",
					AssetClass:          "us_equity",
					Value:               usd(t, "3000.00"),
					RecentPurchaseDates: []string{"2026-06-01"},
				},
			},
		},
	}); err != nil {
		t.Fatal(err)
	}
	asOfQuote := time.Date(2026, 6, 15, 20, 0, 0, 0, time.UTC)
	if _, err := h.SaveQuotes(ctx, []planning.QuoteObservation{
		{Symbol: "VTI", Price: mustUnitPrice(t, "200.00"), AsOf: asOfQuote, Source: "test"},
		{Symbol: "QQQ", Price: mustUnitPrice(t, "300.00"), AsOf: asOfQuote, Source: "test"},
	}); err != nil {
		t.Fatal(err)
	}

	res, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{AsOf: "2026-06-15"})
	if err != nil {
		t.Fatal(err)
	}
	sec := findBriefSection(t, res, "tax_loss_harvesting")
	if sec.Status != "ready" || sec.OpportunityCount != 2 {
		t.Fatalf("unexpected TLH section: %+v", sec)
	}
	gross, ok := sec.HeadlineMetric.Value.Value()
	if !ok || gross != usd(t, "1500.00") {
		t.Fatalf("TLH headline gross loss = (%s, %v), want $1500.00", gross, ok)
	}
	if len(res.Opportunities) != 2 {
		t.Fatalf("expected 2 TLH items, got %+v", res.Opportunities)
	}
	// lot-clean ($500) must rank ahead of lot-wash ($1,000) despite smaller gross loss.
	c1, c2 := res.Opportunities[0], res.Opportunities[1]
	if c1.ID != "tax_loss_harvesting:lot:taxable-main:lot-clean" || c2.ID != "tax_loss_harvesting:lot:taxable-main:lot-wash" {
		t.Fatalf("wash-sale priority mismatch: #1=%s #2=%s", c1.ID, c2.ID)
	}
	if !slices.Equal(c1.Caveats, []string{"gross_loss_not_after_tax_savings", "saved_same_symbol_lookback_only"}) {
		t.Fatalf("clean lot caveats mismatch: %+v", c1.Caveats)
	}
	if !slices.Equal(c2.Caveats, []string{"gross_loss_not_after_tax_savings", "saved_same_symbol_lookback_only", "wash_sale_lookback_conflict", "ira_permanent_disallowance_risk"}) {
		t.Fatalf("wash lot caveats mismatch: %+v", c2.Caveats)
	}

	// Add 3rd lot (VXUS / SCHB us_equity) with stale quote dated 2026-06-14 -> flips status to incomplete and headline to unknown.
	schbBasis := usd(t, "1000.00")
	if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
		Revision: taxable.Revision,
		Account: planning.InvestmentAccount{
			ID:          "taxable-main",
			Name:        "Taxable Main",
			Owners:      []string{"Alex"},
			Institution: "Example Brokerage",
			Kind:        "brokerage",
			AsOf:        "2026-06-15",
			Balance:     planning.KnownBalance(usd(t, "5900.00")),
			Holdings: append(taxable.Account.Holdings, planning.InvestmentHolding{
				Name:       "SCHB",
				Symbol:     "SCHB",
				AssetClass: "us_equity",
				Value:      usd(t, "900.00"),
				CostBasis:  &schbBasis,
				Lot: &planning.BrokerageLot{
					ID:       "lot-stale",
					Acquired: "2024-03-01",
					Shares:   10,
				},
			}),
		},
	}); err != nil {
		t.Fatal(err)
	}
	staleQuote := time.Date(2026, 6, 14, 20, 0, 0, 0, time.UTC)
	if _, err := h.SaveQuotes(ctx, []planning.QuoteObservation{
		{Symbol: "SCHB", Price: mustUnitPrice(t, "90.00"), AsOf: staleQuote, Source: "test"},
	}); err != nil {
		t.Fatal(err)
	}
	resStale, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{AsOf: "2026-06-15"})
	if err != nil {
		t.Fatal(err)
	}
	secStale := findBriefSection(t, resStale, "tax_loss_harvesting")
	if secStale.Status != "incomplete" || secStale.OpportunityCount != 2 {
		t.Fatalf("expected incomplete TLH with 2 preserved candidates, got %+v", secStale)
	}
	if _, known := secStale.HeadlineMetric.Value.Value(); known {
		t.Fatalf("incomplete TLH headlineMetric must be unknown, got %+v", secStale.HeadlineMetric.Value)
	}
	if !slices.ContainsFunc(secStale.Diagnostics, func(d planning.OpportunityDiagnostic) bool { return d.Code == "stale_quote" }) {
		t.Fatalf("expected stale_quote diagnostic, got %+v", secStale.Diagnostics)
	}
	if len(resStale.Opportunities) != 2 {
		t.Fatalf("expected both evaluable candidates preserved, got %+v", resStale.Opportunities)
	}
}

func TestOpportunityBriefCaseF5AndF6CompleteMultiDomainAndParity(t *testing.T) {
	openBriefStores(t, func(t *testing.T, h *planning.Household) {
		ctx := t.Context()

		// 1. Cash overdraft ($50.00 peakGap on 2026-06-20).
		if _, err := h.SetOpeningCash(ctx, "2026-06-01", usd(t, "100.00"), ""); err != nil {
			t.Fatal(err)
		}
		if _, err := h.SaveEntry(ctx, planning.Entry{
			ID: "coffee-sub", Name: "Coffee Club", Kind: planning.Expense, Frequency: planning.Once, StartDate: "2026-06-05", Amount: usd(t, "10.00"),
		}, ""); err != nil {
			t.Fatal(err)
		}
		if _, err := h.SaveEntry(ctx, planning.Entry{
			ID: "big-bill", Name: "Tax Draft", Kind: planning.Expense, Frequency: planning.Once, StartDate: "2026-06-20", Amount: usd(t, "140.00"),
		}, ""); err != nil {
			t.Fatal(err)
		}
		// 2. Bill variance: gym $49.99 past due on 2026-06-10 + matched Coffee Club posting on 2026-06-05 so bank postings exist.
		if _, err := h.SaveEntry(ctx, planning.Entry{
			ID: "gym", Name: "Gym", Kind: planning.Expense, Frequency: planning.Once, StartDate: "2026-06-10", Amount: usd(t, "49.99"),
		}, ""); err != nil {
			t.Fatal(err)
		}
		importBriefCSV(t, ctx, h, "Date,Payee,Ref,Amount\n2026-06-05,Coffee Club,fit-coffee,-10.00\n")

		// 3. Clean TLH lot with $5,000.00 gross loss.
		basis := usd(t, "15000.00")
		if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
			Account: planning.InvestmentAccount{
				ID:          "taxable-main",
				Name:        "Taxable Main",
				Owners:      []string{"Alex"},
				Institution: "Example Brokerage",
				Kind:        "brokerage",
				AsOf:        "2026-06-15",
				Balance:     planning.KnownBalance(usd(t, "10000.00")),
				Holdings: []planning.InvestmentHolding{{
					Name:       "VTI",
					Symbol:     "VTI",
					AssetClass: "us_equity",
					Value:      usd(t, "10000.00"),
					CostBasis:  &basis,
					Lot: &planning.BrokerageLot{
						ID:       "lot-5k",
						Acquired: "2024-01-15",
						Shares:   100,
					},
				}},
			},
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := h.SaveQuotes(ctx, []planning.QuoteObservation{{
			Symbol: "VTI", Price: mustUnitPrice(t, "100.00"), AsOf: time.Date(2026, 6, 15, 20, 0, 0, 0, time.UTC), Source: "test",
		}}); err != nil {
			t.Fatal(err)
		}

		// 4. Saved ACA Marketplace scenario for Roth conversion (Case F6: exact $2,600.00 cliff ceiling).
		plan := loadExamplePlan(t, "marketplace-household.json")
		plan.HouseholdRMD.Conversions = nil
		sixtyK := usd(t, "60000.00")
		plan.DesiredAnnualSpend = &sixtyK
		plan.HouseholdRMD.OtherOrdinaryIncome = sixtyK
		if _, err := h.CreateScenario(ctx, "aca-roth", plan); err != nil {
			t.Fatal(err)
		}

		// 5. Saved mortgage lender loan for refinance comparison.
		if _, err := h.SaveLenderLoan(ctx, planning.LenderLoan{
			ID: "home-mortgage", Date: "2026-01-01", Principal: usd(t, "300000.00"),
		}); err != nil {
			t.Fatal(err)
		}

		zeroPMI := &planning.MortgagePMIQuote{Monthly: usd(t, "0.00"), Months: 0}
		// Term-extension refinance offer: positive cash-flow savings, negative/non-positive net-worth savings at 36m horizon.
		negRefi := &planning.MortgageRefinanceBriefInput{
			LoanID:                 "home-mortgage",
			CurrentAnnualRate:      new(0.060000),
			CurrentRemainingMonths: new(240),
			NewAnnualRate:          0.059500,
			NewTermMonths:          360,
			ClosingCostMode:        "upfront_cash",
			ClosingCosts:           usd(t, "8000.00"),
			CurrentPMI:             zeroPMI,
			NewPMI:                 zeroPMI,
			HorizonMonths:          36,
		}
		debtIn := &planning.DebtPayoffBriefInput{
			ExtraMonthlyPayment: usd(t, "400.00"),
			InlineLoans: []planning.InlineDebtPayoffLoan{
				{ID: "card-high", Balance: usd(t, "15000.00"), APR: 0.24, MinPayment: usd(t, "350.00")},
				{ID: "auto-low", Balance: usd(t, "10000.00"), APR: 0.05, MinPayment: usd(t, "250.00")},
			},
		}
		rothIn := &planning.RothConversionBriefInput{
			Scenario:      "aca-roth",
			SourceID:      "traditional",
			DestinationID: "roth",
			Month:         1,
		}

		stateBefore, err := h.StateSummary(ctx)
		if err != nil {
			t.Fatal(err)
		}
		res, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{
			AsOf:              "2026-06-15",
			RothConversion:    rothIn,
			DebtPayoff:        debtIn,
			MortgageRefinance: negRefi,
		})
		if err != nil {
			t.Fatal(err)
		}
		assertBriefCanonicalSectionsAndNoNulls(t, res)
		if res.SnapshotDigest != stateBefore.Digest {
			t.Fatalf("SnapshotDigest = %s, want StateSummary.Digest %s", res.SnapshotDigest, stateBefore.Digest)
		}

		// Parity checks against individual calculators.
		rothDirect, err := h.CompareRothConversions(ctx, planning.RothConversionComparisonRequest{
			Scenario: "aca-roth", SourceID: "traditional", DestinationID: "roth", Month: 1,
		})
		if err != nil {
			t.Fatal(err)
		}
		debtDirect, err := h.CompareDebtPayoff(ctx, planning.CompareDebtPayoffRequest{
			AsOf: "2026-06-15", ExtraMonthlyPayment: debtIn.ExtraMonthlyPayment, InlineLoans: debtIn.InlineLoans,
		})
		if err != nil {
			t.Fatal(err)
		}
		refiDirectNeg, err := h.CompareMortgageRefinance(ctx, planning.MortgageRefinanceRequest{
			AsOf: "2026-06-15", LoanID: negRefi.LoanID, CurrentAnnualRate: negRefi.CurrentAnnualRate,
			CurrentRemainingMonths: negRefi.CurrentRemainingMonths, NewAnnualRate: negRefi.NewAnnualRate,
			NewTermMonths: negRefi.NewTermMonths, ClosingCostMode: negRefi.ClosingCostMode,
			ClosingCosts: negRefi.ClosingCosts, CurrentPMI: zeroPMI, NewPMI: zeroPMI, HorizonMonths: negRefi.HorizonMonths,
		})
		if err != nil {
			t.Fatal(err)
		}
		if refiDirectNeg.AtHorizon.CashFlowSavings.Cents() <= 0 || refiDirectNeg.AtHorizon.NetWorthSavings.Cents() > 0 {
			t.Fatalf("test fixture must have positive cashFlowSavings and <=0 netWorthSavings, got %+v", refiDirectNeg.AtHorizon)
		}

		// Negative net-worth refi must emit 0 items while section is ready with signed headlineMetric.
		secRefiNeg := findBriefSection(t, res, "mortgage_refinance")
		nwNeg, okNeg := secRefiNeg.HeadlineMetric.Value.Value()
		if secRefiNeg.Status != "ready" || secRefiNeg.OpportunityCount != 0 || !okNeg || nwNeg != refiDirectNeg.AtHorizon.NetWorthSavings {
			t.Fatalf("negative net-worth refi gate failed: %+v", secRefiNeg)
		}

		// Case F5 cross-domain ordering:
		// 1: cash_reserve_breach (rank 1)
		// 2: bill_missing_past_due (rank 3)
		// 3: roth_conversion_headroom (rank 4, bucket 0 -> $2,600.00 exact ACA cliff)
		// 4: healthcare_bridge_fpl_cliff (rank 4, bucket 1 -> auto-hydrated from aca-roth marketplaceCoverage)
		// 5: tlh_harvest_candidate (rank 4, bucket 1 -> $5,000.00 clean loss)
		// 6: debt_avalanche_savings (rank 5 -> exact parity with debtDirect)
		hbDirect, err := h.CompareHealthcareBridge(ctx, planning.HealthcareBridgeRequest{Scenario: "aca-roth"})
		if err != nil || hbDirect.Status != "complete" || hbDirect.MagiSensitivity == nil || hbDirect.MagiSensitivity.Cliff400Fpl == nil {
			t.Fatalf("direct CompareHealthcareBridge failed: %+v (%v)", hbDirect, err)
		}
		wantOrder := []string{
			"cash_calendar:breach:2026-06-20",
			"bill_variance:missing:gym:2026-06-10",
			"roth_conversion:headroom:2026:traditional:roth",
			"healthcare_bridge:fpl_cliff_400",
			"tax_loss_harvesting:lot:taxable-main:lot-5k",
			"debt_payoff:avalanche",
		}
		if len(res.Opportunities) != len(wantOrder) {
			t.Fatalf("got %d opportunities, want %d: %+v", len(res.Opportunities), len(wantOrder), res.Opportunities)
		}
		for i, wantID := range wantOrder {
			if res.Opportunities[i].ID != wantID {
				t.Fatalf("opportunities[%d].ID = %q, want %q", i, res.Opportunities[i].ID, wantID)
			}
		}
		// Exact Roth cliff parity ($2,600.00).
		rothVal, _ := res.Opportunities[2].Metric.Value.Value()
		allCaps := findCandidate(t, rothDirect, "2600.00")
		if rothVal != allCaps.Amount {
			t.Fatalf("roth headroom = %s, want %s", rothVal, allCaps.Amount)
		}
		// Exact auto-hydrated Healthcare Bridge 400% FPL cliff loss parity.
		hbCliffVal, _ := res.Opportunities[3].Metric.Value.Value()
		if hbCliffVal != hbDirect.MagiSensitivity.Cliff400Fpl.CliffSubsidyLoss {
			t.Fatalf("healthcare bridge cliff loss = %s, want %s", hbCliffVal, hbDirect.MagiSensitivity.Cliff400Fpl.CliffSubsidyLoss)
		}
		// Exact Debt parity.
		debtVal, _ := res.Opportunities[5].Metric.Value.Value()
		if debtVal != *debtDirect.Avalanche.InterestSavedVsBaseline {
			t.Fatalf("debt savings = %s, want %s", debtVal, *debtDirect.Avalanche.InterestSavedVsBaseline)
		}

		// Lower newAnnualRate so AtHorizon.NetWorthSavings > $0.00 -> emits 1 mortgage_refinance_savings item (rank 5).
		posRefi := *negRefi
		posRefi.NewAnnualRate = 0.045000
		posRefi.ClosingCosts = usd(t, "3000.00")
		posRefi.HorizonMonths = 60
		resPos, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{
			AsOf:              "2026-06-15",
			MortgageRefinance: &posRefi,
		})
		if err != nil {
			t.Fatal(err)
		}
		secRefiPos := findBriefSection(t, resPos, "mortgage_refinance")
		nwPos, okPos := secRefiPos.HeadlineMetric.Value.Value()
		if secRefiPos.Status != "ready" || secRefiPos.OpportunityCount != 1 || !okPos || nwPos.Cents() <= 0 {
			t.Fatalf("positive net-worth refi failed: %+v", secRefiPos)
		}
		foundRefi := false
		for _, op := range resPos.Opportunities {
			if op.ID == "mortgage_refinance:home-mortgage" {
				foundRefi = true
				v, _ := op.Metric.Value.Value()
				if op.PriorityRank != 5 || op.PriorityTier != "debt_optimization" || v != nwPos || !slices.Contains(op.Caveats, "nominal_pre_tax_excludes_opportunity_cost") {
					t.Fatalf("unexpected refi item: %+v", op)
				}
			}
		}
		if !foundRefi {
			t.Fatalf("mortgage_refinance:home-mortgage not emitted in %+v", resPos.Opportunities)
		}
	})
}

func TestOpportunityBriefDebtRescueAndRothAlreadyAbove(t *testing.T) {
	ctx := t.Context()
	h, err := planning.WithStore(memory.New())
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()

	// ACA scenario already above 400% FPL -> falls back to ordinary_bracket with caveat.
	plan := loadExamplePlan(t, "marketplace-household.json")
	plan.HouseholdRMD.Conversions = nil
	seventyK := usd(t, "70000.00")
	plan.DesiredAnnualSpend = &seventyK
	plan.HouseholdRMD.OtherOrdinaryIncome = seventyK
	if _, err := h.CreateScenario(ctx, "aca-above", plan); err != nil {
		t.Fatal(err)
	}

	// Debt payoff where baseline minPayment <= monthly interest ($10,000 @ 24% = $200/mo interest, min $150)
	// while extra $200/mo lets avalanche pay off -> incomplete rescue with Unknown metric!
	res, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{
		AsOf: "2026-06-15",
		RothConversion: &planning.RothConversionBriefInput{
			Scenario:      "aca-above",
			SourceID:      "traditional",
			DestinationID: "roth",
			Month:         1,
		},
		DebtPayoff: &planning.DebtPayoffBriefInput{
			ExtraMonthlyPayment: usd(t, "200.00"),
			InlineLoans: []planning.InlineDebtPayoffLoan{
				{ID: "card", Balance: usd(t, "10000.00"), APR: 0.24, MinPayment: usd(t, "150.00")},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	secRoth := findBriefSection(t, res, "roth_conversion")
	if secRoth.Status != "ready" || secRoth.OpportunityCount != 1 {
		t.Fatalf("expected roth already_above fallback item, got %+v", secRoth)
	}
	var rothItem, debtItem *planning.OpportunityItem
	for i := range res.Opportunities {
		switch res.Opportunities[i].Section {
		case "roth_conversion":
			rothItem = &res.Opportunities[i]
		case "debt_payoff":
			debtItem = &res.Opportunities[i]
		}
	}
	if rothItem == nil || !slices.Contains(rothItem.Caveats, "marketplace_400_fpl_already_above") {
		t.Fatalf("expected marketplace_400_fpl_already_above caveat, got %+v", rothItem)
	}
	secDebt := findBriefSection(t, res, "debt_payoff")
	if secDebt.Status != "incomplete" || secDebt.OpportunityCount != 1 || secDebt.HeadlineMetric == nil {
		t.Fatalf("expected debt_payoff incomplete rescue, got %+v", secDebt)
	}
	if _, known := secDebt.HeadlineMetric.Value.Value(); known {
		t.Fatalf("debt rescue headline metric must be unknown")
	}
	if debtItem == nil || debtItem.ID != "debt_payoff:avalanche" {
		t.Fatalf("expected debt rescue item, got %+v", debtItem)
	}
	if _, known := debtItem.Metric.Value.Value(); known {
		t.Fatalf("debt rescue item metric must be unknown")
	}
}

func TestOpportunityBriefZeroOpportunityAndDeterminism(t *testing.T) {
	ctx := t.Context()
	h, err := planning.WithStore(memory.New())
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()

	// Cash well above floor, due bill matched exactly, taxable lot at a gain.
	if _, err := h.SetOpeningCash(ctx, "2026-06-01", usd(t, "10000.00"), ""); err != nil {
		t.Fatal(err)
	}
	if _, err := h.SaveEntry(ctx, planning.Entry{
		ID: "internet", Name: "Internet", Kind: planning.Expense, Frequency: planning.Monthly, StartDate: "2026-06-05", Amount: usd(t, "65.00"),
	}, ""); err != nil {
		t.Fatal(err)
	}
	importBriefCSV(t, ctx, h, "Date,Payee,Ref,Amount\n2026-06-05,Internet Autopay,fit-1,-65.00\n")
	basis := usd(t, "1000.00")
	if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
		Account: planning.InvestmentAccount{
			ID: "taxable-main", Name: "Taxable Main", Owners: []string{"Alex"}, Institution: "Example",
			Kind: "brokerage", AsOf: "2026-06-15", Balance: planning.KnownBalance(usd(t, "1500.00")),
			Holdings: []planning.InvestmentHolding{{
				Name: "VTI", Symbol: "VTI", AssetClass: "us_equity", Value: usd(t, "1500.00"), CostBasis: &basis,
				Lot: &planning.BrokerageLot{ID: "lot-gain", Acquired: "2024-01-01", Shares: 10},
			}},
		},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.SaveQuotes(ctx, []planning.QuoteObservation{{
		Symbol: "VTI", Price: mustUnitPrice(t, "150.00"), AsOf: time.Date(2026, 6, 15, 20, 0, 0, 0, time.UTC), Source: "test",
	}}); err != nil {
		t.Fatal(err)
	}

	before, err := h.StateSummary(ctx)
	if err != nil {
		t.Fatal(err)
	}
	res1, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{AsOf: "2026-06-15"})
	if err != nil {
		t.Fatal(err)
	}
	res2, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{AsOf: "2026-06-15"})
	if err != nil {
		t.Fatal(err)
	}
	after, err := h.StateSummary(ctx)
	if err != nil {
		t.Fatal(err)
	}
	assertBriefCanonicalSectionsAndNoNulls(t, res1)
	if !reflect.DeepEqual(before, after) {
		t.Fatalf("OpportunityBrief mutated household state: before=%+v after=%+v", before, after)
	}
	raw1, _ := json.Marshal(res1)
	raw2, _ := json.Marshal(res2)
	if string(raw1) != string(raw2) || res1.SnapshotDigest != before.Digest {
		t.Fatalf("OpportunityBrief is non-deterministic: %s vs %s", raw1, raw2)
	}
	if len(res1.Opportunities) != 0 {
		t.Fatalf("expected 0 opportunities, got %+v", res1.Opportunities)
	}
	for _, name := range []string{"cash_calendar", "bill_variance", "tax_loss_harvesting"} {
		s := findBriefSection(t, res1, name)
		if s.Status != "ready" || s.OpportunityCount != 0 {
			t.Fatalf("Tier 1 section %s = %+v, want ready with 0", name, s)
		}
	}
	tlhSec := findBriefSection(t, res1, "tax_loss_harvesting")
	tlhVal, ok := tlhSec.HeadlineMetric.Value.Value()
	if !ok || tlhVal != usd(t, "0.00") {
		t.Fatalf("zero-loss TLH headline = (%s, %v), want Known($0.00)", tlhVal, ok)
	}
	for _, name := range []string{"roth_conversion", "debt_payoff", "mortgage_refinance", "rmd_qcd"} {
		s := findBriefSection(t, res1, name)
		if s.Status != "insufficient_input" {
			t.Fatalf("Tier 2 section %s = %+v, want insufficient_input", name, s)
		}
	}
	for _, name := range []string{"social_security", "education_529"} {
		s := findBriefSection(t, res1, name)
		if s.Status != "insufficient_input" || len(s.Diagnostics) != 1 || s.Diagnostics[0].Code != "not_configured" {
			t.Fatalf("Tier 3 section %s = %+v, want insufficient_input (not_configured)", name, s)
		}
	}
}

func TestOpportunityBriefValidationAndErrorPointers(t *testing.T) {
	ctx := t.Context()
	h, err := planning.WithStore(memory.New())
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()

	before, err := h.StateSummary(ctx)
	if err != nil {
		t.Fatal(err)
	}

	// Unknown JSON field rejected strictly.
	var badReq planning.OpportunityBriefRequest
	if err := json.Unmarshal([]byte(`{"asOf":"2026-06-15","extra":true}`), &badReq); !errors.Is(err, planning.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for unknown field, got %v", err)
	}

	negFloor := usd(t, "-1.00")
	tests := []struct {
		name        string
		req         planning.OpportunityBriefRequest
		wantErr     error
		wantPointer string
	}{
		{
			name:        "bad leap day asOf",
			req:         planning.OpportunityBriefRequest{AsOf: "2026-02-29"},
			wantErr:     planning.ErrInvalidInput,
			wantPointer: "/asOf",
		},
		{
			name: "negative reserveFloor",
			req: planning.OpportunityBriefRequest{
				AsOf:         "2026-06-15",
				CashCalendar: &planning.CashCalendarBriefOptions{ReserveFloor: &negFloor},
			},
			wantErr:     planning.ErrInvalidInput,
			wantPointer: "/cashCalendar/reserveFloor",
		},
		{
			name: "invalid throughMonth",
			req: planning.OpportunityBriefRequest{
				AsOf:         "2026-06-15",
				CashCalendar: &planning.CashCalendarBriefOptions{ThroughMonth: "2026-05"},
			},
			wantErr:     planning.ErrInvalidInput,
			wantPointer: "/cashCalendar/throughMonth",
		},
		{
			name: "missing roth scenario",
			req: planning.OpportunityBriefRequest{
				AsOf: "2026-06-15",
				RothConversion: &planning.RothConversionBriefInput{
					Scenario: "does-not-exist", SourceID: "traditional", DestinationID: "roth", Month: 1,
				},
			},
			wantErr:     planning.ErrScenarioNotFound,
			wantPointer: "/rothConversion/scenario",
		},
		{
			name: "missing debt payoff saved loan",
			req: planning.OpportunityBriefRequest{
				AsOf: "2026-06-15",
				DebtPayoff: &planning.DebtPayoffBriefInput{
					ExtraMonthlyPayment: usd(t, "100.00"),
					SavedLoans: []planning.SavedDebtPayoffSelection{
						{LoanID: "missing-loan", APR: new(0.08), MinPayment: new(usd(t, "200.00"))},
					},
				},
			},
			wantErr:     household.ErrNotFound,
			wantPointer: "/debtPayoff/savedLoans/0/loanId",
		},
		{
			name: "missing mortgage refinance saved loan",
			req: planning.OpportunityBriefRequest{
				AsOf: "2026-06-15",
				MortgageRefinance: &planning.MortgageRefinanceBriefInput{
					LoanID:                 "missing-mortgage",
					CurrentAnnualRate:      new(0.06),
					CurrentRemainingMonths: new(240),
					NewAnnualRate:          0.05,
					NewTermMonths:          240,
					ClosingCostMode:        "upfront_cash",
					ClosingCosts:           usd(t, "3000.00"),
					HorizonMonths:          60,
				},
			},
			wantErr:     household.ErrNotFound,
			wantPointer: "/mortgageRefinance/loanId",
		},
		{
			name: "missing rmd scenarioId",
			req: planning.OpportunityBriefRequest{
				AsOf: "2026-06-15",
				RMD:  &planning.RMDBriefInput{ScenarioID: "missing-rmd-scenario"},
			},
			wantErr:     household.ErrNotFound,
			wantPointer: "/rmd/scenarioId",
		},
		{
			name: "missing rmd accountIds",
			req: planning.OpportunityBriefRequest{
				AsOf: "2026-06-15",
				RMD: &planning.RMDBriefInput{
					AccountIDs:     []string{"missing-ira"},
					OwnerBirthDate: "1953-01-02",
				},
			},
			wantErr:     household.ErrNotFound,
			wantPointer: "/rmd/accountIds/0",
		},
		{
			name: "rmd asOf before 2026 maps pointer to /asOf",
			req: planning.OpportunityBriefRequest{
				AsOf: "2025-06-15",
				RMD: &planning.RMDBriefInput{
					AccountIDs:     []string{"any-ira"},
					OwnerBirthDate: "1953-01-02",
				},
			},
			wantErr:     planning.ErrInvalidInput,
			wantPointer: "/asOf",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := h.OpportunityBrief(ctx, tc.req)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("err = %v, want %v", err, tc.wantErr)
			}
			ptr, ok := planning.InputPointer(err)
			if !ok || ptr != tc.wantPointer {
				t.Fatalf("pointer = (%q, %v), want %q (err=%v)", ptr, ok, tc.wantPointer, err)
			}
		})
	}

	after, err := h.StateSummary(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(before, after) {
		t.Fatalf("invalid requests mutated household state")
	}
}

func TestOpportunityBriefRMDQCDParityAndRanking(t *testing.T) {
	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			ctx := t.Context()
			var h *planning.Household
			var err error
			if backend == "memory" {
				h, err = planning.WithStore(memory.New())
			} else {
				requireSQLite(t)
				h, err = planning.Open(ctx, filepath.Join(t.TempDir(), "brief-rmd.sqlite"))
			}
			if err != nil {
				t.Fatal(err)
			}
			defer h.Close()

			// Seed rank 1 (cash overdraft), rank 3 (past-due bill), and saved Traditional IRA for rank 2 RMD.
			if _, err := h.SetOpeningCash(ctx, "2026-06-01", usd(t, "100.00"), ""); err != nil {
				t.Fatal(err)
			}
			if _, err := h.SaveEntry(ctx, planning.Entry{
				ID: "past-due-bill", Name: "Utilities", Kind: planning.Expense, Frequency: planning.Once,
				StartDate: "2026-06-05", Amount: usd(t, "50.00"),
			}, ""); err != nil {
				t.Fatal(err)
			}
			if _, err := h.SaveEntry(ctx, planning.Entry{
				ID: "big-rent", Name: "Rent", Kind: planning.Expense, Frequency: planning.Once,
				StartDate: "2026-06-20", Amount: usd(t, "500.00"),
			}, ""); err != nil {
				t.Fatal(err)
			}
			// Seed a checking posting in 2026-06 so bill_variance has bank evidence and emits past-due-bill at rank 3.
			if _, err := h.SaveManualPosting(ctx, planning.ManualPostingRequest{
				ID: "june-coffee", Destination: "checking", Date: "2026-06-02", Payee: "Coffee Shop", Amount: usd(t, "-5.00"),
			}); err != nil {
				t.Fatal(err)
			}

			iraBal := usd(t, "265010.07")
			if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
				Account: planning.InvestmentAccount{
					ID: "juniper-ira", Name: "Juniper Traditional IRA", Owners: []string{"Juniper"},
					Institution: "Example Custodian", Kind: "traditional-ira",
					AsOf: "2025-12-31", Balance: planning.KnownBalance(iraBal),
				},
			}); err != nil {
				t.Fatal(err)
			}

			// 1. Compare direct CompareRMDSchedule with OpportunityBrief (with QCD offset).
			qcdAmt := usd(t, "4010.07")
			direct, err := h.CompareRMDSchedule(ctx, planning.RMDScheduleRequest{
				AccountIDs:        []string{"juniper-ira"},
				OwnerBirthDate:    "1953-01-02",
				FirstCalendarYear: 2026,
				Years:             1,
				QCDElections: []planning.RMDScheduleQCDElection{{
					AccountID:     "juniper-ira",
					Date:          "2026-03-01",
					Amount:        &qcdAmt,
					Qualification: planning.QCDQualificationDirectNoOffset,
				}},
			})
			if err != nil || direct.Status != "complete" || len(direct.Rows) != 1 {
				t.Fatalf("direct CompareRMDSchedule failed: %+v (%v)", direct, err)
			}

			brief, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{
				AsOf: "2026-06-15",
				RMD: &planning.RMDBriefInput{
					AccountIDs:     []string{"juniper-ira"},
					OwnerBirthDate: "1953-01-02",
					QCDElections: []planning.RMDScheduleQCDElection{{
						AccountID:     "juniper-ira",
						Date:          "2026-03-01",
						Amount:        &qcdAmt,
						Qualification: planning.QCDQualificationDirectNoOffset,
					}},
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			sec := findBriefSection(t, brief, "rmd_qcd")
			if sec.Status != "ready" || sec.OpportunityCount != 1 || sec.HeadlineMetric == nil {
				t.Fatalf("rmd_qcd section = %+v", sec)
			}
			if sec.HeadlineMetric.Kind != "required_minimum_distribution" {
				t.Fatalf("headline kind = %q, want required_minimum_distribution", sec.HeadlineMetric.Kind)
			}
			headlineVal, ok := sec.HeadlineMetric.Value.Value()
			if !ok || headlineVal != direct.Totals.WithQCD.GrossRMD {
				t.Fatalf("rmd_qcd headline = (%s, %v), want exact cent parity %s", headlineVal, ok, direct.Totals.WithQCD.GrossRMD)
			}

			// Verify strict priority ordering: rank 1 (liquidity_risk) < rank 2 (statutory_deadline) < rank 3 (cash_flow_variance).
			if len(brief.Opportunities) < 3 {
				t.Fatalf("expected >= 3 opportunities (ranks 1, 2, 3), got %+v", brief.Opportunities)
			}
			if brief.Opportunities[0].PriorityRank != 1 ||
				brief.Opportunities[1].PriorityRank != 2 ||
				brief.Opportunities[1].PriorityTier != "statutory_deadline" ||
				brief.Opportunities[1].Section != "rmd_qcd" ||
				brief.Opportunities[1].Kind != "rmd_distribution_due" ||
				brief.Opportunities[1].Date != "2026-12-31" ||
				brief.Opportunities[2].PriorityRank != 3 {
				t.Fatalf("unexpected priority ordering: %+v", brief.Opportunities)
			}
			itemVal, ok := brief.Opportunities[1].Metric.Value.Value()
			if !ok || itemVal != direct.Rows[0].WithQCD.GrossRMD {
				t.Fatalf("rmd item metric = (%s, %v), want %s", itemVal, ok, direct.Rows[0].WithQCD.GrossRMD)
			}
			if !slices.Contains(brief.Opportunities[1].Caveats, "qcd_offset_applied") {
				t.Fatalf("expected qcd_offset_applied caveat, got %v", brief.Opportunities[1].Caveats)
			}

			// 2. Unsupported RMD special circumstance degrades rmd_qcd to status: unsupported without failing sibling sections.
			unsup, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{
				AsOf: "2026-06-15",
				RMD: &planning.RMDBriefInput{
					AccountIDs:           []string{"juniper-ira"},
					OwnerBirthDate:       "1953-01-02",
					SpecialCircumstances: []string{"first_year_april_deferral"},
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			unsupSec := findBriefSection(t, unsup, "rmd_qcd")
			if unsupSec.Status != "unsupported" || len(unsupSec.Diagnostics) != 1 || unsupSec.Diagnostics[0].Code != "first_year_april_deferral" {
				t.Fatalf("expected unsupported rmd_qcd section, got %+v", unsupSec)
			}

			// 3. Pre-RMD age (65 in 2026) -> ready, $0.00 headline, 0 items.
			preRMD, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{
				AsOf: "2026-06-15",
				RMD: &planning.RMDBriefInput{
					AccountIDs:     []string{"juniper-ira"},
					OwnerBirthDate: "1961-01-02",
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			preSec := findBriefSection(t, preRMD, "rmd_qcd")
			if preVal, ok := preSec.HeadlineMetric.Value.Value(); preSec.Status != "ready" || preSec.OpportunityCount != 0 || !ok || preVal.Cents() != 0 {
				t.Fatalf("expected pre-RMD ready with $0.00 headline and 0 items, got %+v", preSec)
			}

			// 4. Full QCD satisfaction emits both qcd_offset_applied and fully_satisfied_by_qcd caveats.
			fullQCD := direct.Rows[0].WithQCD.GrossRMD
			fullRes, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{
				AsOf: "2026-06-15",
				RMD: &planning.RMDBriefInput{
					AccountIDs:     []string{"juniper-ira"},
					OwnerBirthDate: "1953-01-02",
					QCDElections: []planning.RMDScheduleQCDElection{{
						AccountID:     "juniper-ira",
						Date:          "2026-03-01",
						Amount:        &fullQCD,
						Qualification: planning.QCDQualificationDirectNoOffset,
					}},
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			var foundFull bool
			for _, item := range fullRes.Opportunities {
				if item.Section == "rmd_qcd" {
					if !slices.Contains(item.Caveats, "qcd_offset_applied") || !slices.Contains(item.Caveats, "fully_satisfied_by_qcd") {
						t.Fatalf("expected both qcd caveats, got %v", item.Caveats)
					}
					foundFull = true
				}
			}
			if !foundFull {
				t.Fatalf("missing rmd_qcd item on full QCD run")
			}
		})
	}
}

func TestOpportunityBriefSocialSecurityAndEducation529(t *testing.T) {
	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			ctx := t.Context()
			var h *planning.Household
			var err error
			if backend == "memory" {
				h, err = planning.WithStore(memory.New())
			} else {
				requireSQLite(t)
				h, err = planning.Open(ctx, filepath.Join(t.TempDir(), "brief-ss-529.sqlite"))
			}
			if err != nil {
				t.Fatal(err)
			}
			defer h.Close()

			// Save a 529 account opened in 2008 (>= 15-year seasoning by 2026) with known basis.
			bal529 := usd(t, "10000.00")
			basis529 := usd(t, "4000.00")
			if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
				Account: planning.InvestmentAccount{
					ID: "college-529", Name: "College 529", Owners: []string{"Juniper"},
					Institution: "Example State 529", Kind: "529",
					AsOf: "2026-06-15", OpenedOn: "2008-01-15",
					Balance:           planning.KnownBalance(bal529),
					ContributionBasis: &basis529,
				},
			}); err != nil {
				t.Fatal(err)
			}

			piaA := usd(t, "3000.00")
			piaB := usd(t, "1500.00")
			ssReq := planning.SocialSecurityClaimingRequest{
				Spouses: []planning.SocialSecurityClaimingSpouse{
					{BirthDate: "1964-06-15", MonthlyPIA: &piaA, DeathMonth: "2054-06"},
					{BirthDate: "1964-06-15", MonthlyPIA: &piaB, DeathMonth: "2054-06"},
				},
				ClaimPairs: []planning.SocialSecurityClaimPair{
					{AAgeMonths: 744, BAgeMonths: 744}, // 62/62
					{AAgeMonths: 840, BAgeMonths: 804}, // 70/67
				},
				AnnualRealDiscountRate: 0.02,
			}
			ssDirect, err := h.CompareSocialSecurityClaiming(ctx, ssReq)
			if err != nil || ssDirect.Status != "complete" || ssDirect.BestPair == nil {
				t.Fatalf("direct CompareSocialSecurityClaiming failed: %+v (%v)", ssDirect, err)
			}

			sameBen := true
			benAge := 24
			seasoned := usd(t, "10000.00")
			comp := usd(t, "20000.00")
			zero := usd(t, "0.00")
			ordRate := 2200
			eduReq := planning.Education529ComparisonRequest{
				AccountID:              "college-529",
				Years:                  []planning.Education529YearInput{},
				OrdinaryFederalRateBps: &ordRate,
				Rollover: &planning.Education529RolloverInput{
					SameBeneficiarySinceOpening:      &sameBen,
					BeneficiaryAgeAtYearEnd:          &benAge,
					SeasonedBalance:                  &seasoned,
					BeneficiaryCompensation:          &comp,
					TraditionalContributionsThisYear: &zero,
					RothContributionsThisYear:        &zero,
					PriorRolloversThisYear:           &zero,
					PriorLifetimeRollovers:           &zero,
				},
			}
			eduDirect, err := h.Compare529Funding(ctx, eduReq)
			if err != nil || eduDirect.Status != "complete" {
				t.Fatalf("direct Compare529Funding failed: %+v (%v)", eduDirect, err)
			}

			brief, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{
				AsOf:           "2026-06-15",
				SocialSecurity: &ssReq,
				Education529:   &eduReq,
			})
			if err != nil {
				t.Fatalf("OpportunityBrief failed: %v", err)
			}
			assertBriefCanonicalSectionsAndNoNulls(t, brief)

			// Verify exact cent parity for social_security PV uplift.
			ssSec := findBriefSection(t, brief, "social_security")
			if ssSec.Status != "ready" || ssSec.OpportunityCount != 1 || ssSec.HeadlineMetric == nil || ssSec.HeadlineMetric.Kind != "claiming_pv_uplift" {
				t.Fatalf("unexpected social_security section: %+v", ssSec)
			}
			wantUplift := ssDirect.Pairs[1].PresentValue.Cents() - ssDirect.Pairs[0].PresentValue.Cents()
			if gotUplift, ok := ssSec.HeadlineMetric.Value.Value(); !ok || gotUplift.Cents() != wantUplift {
				t.Fatalf("social_security uplift = (%s, %v), want %d cents", gotUplift, ok, wantUplift)
			}

			// Verify exact cent parity for education_529 rollover net advantage.
			eduSec := findBriefSection(t, brief, "education_529")
			if eduSec.Status != "ready" || eduSec.OpportunityCount != 1 || eduSec.HeadlineMetric == nil || eduSec.HeadlineMetric.Kind != "rollover_net_advantage" {
				t.Fatalf("unexpected education_529 section: %+v", eduSec)
			}
			netCash, _ := eduDirect.Liquidation.NetCash.Value()
			wantAdv := eduDirect.LeftoverBalance.Cents() - netCash.Cents()
			if gotAdv, ok := eduSec.HeadlineMetric.Value.Value(); !ok || gotAdv.Cents() != wantAdv {
				t.Fatalf("education_529 net advantage = (%s, %v), want %d cents", gotAdv, ok, wantAdv)
			}

			// Verify insufficient_input preservation when rollover seasoning evidence is omitted.
			incompEdu := eduReq
			incompEdu.Rollover = nil
			incompBrief, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{
				AsOf:         "2026-06-15",
				Education529: &incompEdu,
			})
			if err != nil {
				t.Fatal(err)
			}
			if s := findBriefSection(t, incompBrief, "education_529"); s.Status != "insufficient_input" || len(s.Diagnostics) == 0 {
				t.Fatalf("expected insufficient_input education_529 section, got %+v", s)
			}

			// Verify unsupported preservation for Social Security specialCircumstances.
			unsupSS := ssReq
			unsupSS.SpecialCircumstances = []string{"historical_wep_gpo"}
			unsupBrief, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{
				AsOf:           "2026-06-15",
				SocialSecurity: &unsupSS,
			})
			if err != nil {
				t.Fatal(err)
			}
			if s := findBriefSection(t, unsupBrief, "social_security"); s.Status != "unsupported" || len(s.Diagnostics) != 1 || s.Diagnostics[0].Code != "historical_wep_gpo" {
				t.Fatalf("expected deduplicated unsupported social_security section, got %+v", s)
			}

			// Verify exact RFC 6901 error pointers for missing scenario and missing 529 account.
			if _, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{
				AsOf:           "2026-06-15",
				SocialSecurity: &planning.SocialSecurityClaimingRequest{Scenario: "missing-ss"},
			}); !errors.Is(err, household.ErrNotFound) {
				t.Fatalf("expected ErrNotFound for missing SS scenario, got %v", err)
			} else if ptr, ok := planning.InputPointer(err); !ok || ptr != "/socialSecurity/scenario" {
				t.Fatalf("expected /socialSecurity/scenario pointer, got %q (ok=%v)", ptr, ok)
			}

			if _, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{
				AsOf: "2026-06-15",
				Education529: &planning.Education529ComparisonRequest{
					AccountID: "missing-529",
					Years:     []planning.Education529YearInput{},
				},
			}); !errors.Is(err, household.ErrNotFound) {
				t.Fatalf("expected ErrNotFound for missing 529 account, got %v", err)
			} else if ptr, ok := planning.InputPointer(err); !ok || ptr != "/education529/accountId" {
				t.Fatalf("expected /education529/accountId pointer, got %q (ok=%v)", ptr, ok)
			}
		})
	}
}

func TestOpportunityBriefHSAAndHealthcareBridge(t *testing.T) {
	ctx := t.Context()
	for _, storeKind := range []string{"memory", "sqlite"} {
		t.Run(storeKind, func(t *testing.T) {
			var h *planning.Household
			var err error
			if storeKind == "memory" {
				h, err = planning.WithStore(memory.New())
			} else {
				requireSQLite(t)
				h, err = planning.Open(ctx, filepath.Join(t.TempDir(), "brief-hsa-hb.sqlite"))
			}
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = h.Close() })

			// 1. Empty-DB backward compatibility: hsa_strategy & healthcare_bridge report insufficient_input (not_configured).
			emptyBrief, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{AsOf: "2026-06-15"})
			if err != nil {
				t.Fatal(err)
			}
			assertBriefCanonicalSectionsAndNoNulls(t, emptyBrief)
			for _, secName := range []string{"hsa_strategy", "healthcare_bridge"} {
				s := findBriefSection(t, emptyBrief, secName)
				if s.Status != "insufficient_input" || len(s.Diagnostics) != 1 || s.Diagnostics[0].Code != "not_configured" {
					t.Fatalf("expected not_configured for empty DB %s, got %+v", secName, s)
				}
			}

			// Seed a saved HSA investment account ($10,000.00).
			if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
				Account: planning.InvestmentAccount{
					ID:          "hsa-main",
					Name:        "Main HSA",
					Owners:      []string{"Juniper"},
					Institution: "Example HSA",
					Kind:        "hsa",
					AsOf:        "2026-06-15",
					Balance:     planning.KnownBalance(usd(t, "10000.00")),
				},
			}); err != nil {
				t.Fatal(err)
			}

			// 1b. Standalone HSA inventory without scenario assumptions reports missing_hsa_strategy_assumptions.
			omittedBrief, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{AsOf: "2026-06-15"})
			if err != nil {
				t.Fatal(err)
			}
			assertBriefCanonicalSectionsAndNoNulls(t, omittedBrief)
			hsaOmitted := findBriefSection(t, omittedBrief, "hsa_strategy")
			if hsaOmitted.Status != "insufficient_input" || len(hsaOmitted.Diagnostics) != 1 || hsaOmitted.Diagnostics[0].Code != "missing_hsa_strategy_assumptions" || !strings.Contains(hsaOmitted.Diagnostics[0].Message, "$10,000.00") {
				t.Fatalf("expected missing_hsa_strategy_assumptions for standalone HSA inventory, got %+v", hsaOmitted)
			}
			hbOmitted := findBriefSection(t, omittedBrief, "healthcare_bridge")
			if hbOmitted.Status != "insufficient_input" || len(hbOmitted.Diagnostics) != 1 || hbOmitted.Diagnostics[0].Code != "not_configured" {
				t.Fatalf("expected not_configured for omitted healthcare_bridge, got %+v", hbOmitted)
			}

			// 2. Complete DB-linked HSA strategy + Healthcare Bridge (with COBRA + pre-reconciliation cash shortfall).
			fPtr := func(v float64) *float64 { return &v }
			iPtr := func(v int) *int { return &v }
			uPtr := func(s string) *planning.USD { u := usd(t, s); return &u }

			hsaReq := planning.HSAStrategyComparisonRequest{
				HSAAccountID:                   "hsa-main",
				StartYear:                      iPtr(2026),
				OwnerAge:                       iPtr(45),
				HorizonYears:                   10,
				State:                          "TX",
				Coverage:                       "self_only",
				ExistingUnreimbursedReceipts:   uPtr("0.00"),
				AnnualEmployerContribution:     uPtr("0.00"),
				AnnualEmployeeContribution:     uPtr("0.00"),
				AnnualQualifiedMedicalExpenses: uPtr("2000.00"),
				AnnualMedicalExpenseGrowthRate: fPtr(0.0),
				HSAAnnualReturn:                fPtr(0.07),
				AlternativeAnnualReturn:        0.07,
				AlternativeAnnualYieldRate:     0.02,
				AlternativeYieldTaxKind:        "qualified_dividend",
				CurrentOrdinaryMarginalRate:    fPtr(0.24),
				LongTermCapitalGainsRate:       0.15,
				TerminalWithdrawalKind:         "qualified_medical",
			}
			hsaDirect, err := h.CompareHSAStrategy(ctx, hsaReq)
			if err != nil || hsaDirect.Status != "complete" || hsaDirect.NetAdvantage == nil {
				t.Fatalf("direct CompareHSAStrategy failed: %+v (%v)", hsaDirect, err)
			}

			hbReq := planning.HealthcareBridgeRequest{
				CoverageStartMonth: "2026-01",
				MedicareStartMonth: "2027-01",
				State:              "CA",
				HouseholdSize:      iPtr(1),
				FilingStatus:       "single",
				OrdinaryIncome:     uPtr("45000.00"),
				Marketplace: &planning.HealthcareBridgeMarketplace{
					MonthlyEnrollmentPremium: usd(t, "1221.30"),
					MonthlyBenchmarkPremium:  usd(t, "1221.30"),
					Eligibility:              "eligible_federal_coverage",
				},
				Cobra: &planning.HealthcareBridgeCobra{
					MonthlyPremium: usd(t, "800.00"),
					Months:         12,
				},
				CashFlow: &planning.HealthcareBridgeCashFlow{
					OpeningCash:         usd(t, "5000.00"),
					AnnualOtherSpending: usd(t, "42000.00"),
				},
			}
			hbDirect, err := h.CompareHealthcareBridge(ctx, hbReq)
			if err != nil || hbDirect.Status != "complete" || hbDirect.Comparison == nil {
				t.Fatalf("direct CompareHealthcareBridge failed: %+v (%v)", hbDirect, err)
			}

			brief, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{
				AsOf:             "2026-06-15",
				HSAStrategy:      &hsaReq,
				HealthcareBridge: &hbReq,
			})
			if err != nil {
				t.Fatalf("OpportunityBrief failed: %v", err)
			}
			assertBriefCanonicalSectionsAndNoNulls(t, brief)

			// Cent-exact parity for hsa_strategy.
			hsaSec := findBriefSection(t, brief, "hsa_strategy")
			if hsaSec.Status != "ready" || hsaSec.OpportunityCount != 1 || hsaSec.HeadlineMetric == nil || hsaSec.HeadlineMetric.Kind != "hsa_net_advantage" {
				t.Fatalf("unexpected hsa_strategy section: %+v", hsaSec)
			}
			if gotAdv, ok := hsaSec.HeadlineMetric.Value.Value(); !ok || gotAdv.Cents() != hsaDirect.NetAdvantage.Cents() {
				t.Fatalf("hsa_strategy netAdvantage = (%s, %v), want %s", gotAdv, ok, hsaDirect.NetAdvantage)
			}

			// Cent-exact parity for healthcare_bridge savings AND pre-reconciliation cash shortfall.
			hbSec := findBriefSection(t, brief, "healthcare_bridge")
			if hbSec.Status != "ready" || hbSec.OpportunityCount != 2 || hbSec.HeadlineMetric == nil || hbSec.HeadlineMetric.Kind != "healthcare_bridge_net_savings" {
				t.Fatalf("unexpected healthcare_bridge section: %+v", hbSec)
			}
			if gotSav, ok := hbSec.HeadlineMetric.Value.Value(); !ok || gotSav.Cents() != hbDirect.Comparison.NetPremiumSavings.Cents() {
				t.Fatalf("healthcare_bridge netSavings = (%s, %v), want %s", gotSav, ok, hbDirect.Comparison.NetPremiumSavings)
			}
			var foundShortfall, foundSavings bool
			for _, it := range brief.Opportunities {
				if it.Section == "healthcare_bridge" && it.Kind == "healthcare_bridge_cash_shortfall" {
					foundShortfall = true
					if it.PriorityRank != 1 || it.PriorityTier != "liquidity_risk" {
						t.Fatalf("unexpected shortfall priority: %+v", it)
					}
					if v, ok := it.Metric.Value.Value(); !ok || v.Cents() != hbDirect.Strategies[0].CashSummary.MaxShortfall.Cents() {
						t.Fatalf("shortfall = (%s, %v), want %s", v, ok, hbDirect.Strategies[0].CashSummary.MaxShortfall)
					}
				}
				if it.Section == "healthcare_bridge" && it.Kind == "healthcare_bridge_savings" {
					foundSavings = true
					if len(it.Caveats) == 0 || !strings.Contains(it.Caveats[0], "400% FPL cliff") {
						t.Fatalf("expected 400%% FPL cliff caveat on healthcare_bridge_savings, got %+v", it.Caveats)
					}
				}
			}
			if !foundShortfall || !foundSavings {
				t.Fatalf("expected both shortfall and savings items, got %+v", brief.Opportunities)
			}

			// 3. Unsupported & insufficient_input propagate cleanly into section diagnostics without failing the brief.
			unsupHSA := hsaReq
			unsupHSA.State = "CA"
			insuffHB := hbReq
			insuffHB.MedicareStartMonth = "2028-01" // 2027+ without futureRulesPolicy -> insufficient_input
			statusBrief, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{
				AsOf:             "2026-06-15",
				HSAStrategy:      &unsupHSA,
				HealthcareBridge: &insuffHB,
			})
			if err != nil {
				t.Fatalf("OpportunityBrief status propagation failed: %v", err)
			}
			assertBriefCanonicalSectionsAndNoNulls(t, statusBrief)
			if s := findBriefSection(t, statusBrief, "hsa_strategy"); s.Status != "unsupported" || len(s.Diagnostics) == 0 {
				t.Fatalf("expected unsupported hsa_strategy for CA, got %+v", s)
			}
			if s := findBriefSection(t, statusBrief, "healthcare_bridge"); s.Status != "insufficient_input" || len(s.Diagnostics) == 0 || s.Diagnostics[0].Code != "missing_future_rules_policy" {
				t.Fatalf("expected insufficient_input healthcare_bridge, got %+v", s)
			}

			// 4. ACA-only healthcare_bridge (Comparison == nil) emits healthcare_bridge_net_premium headline and healthcare_bridge_fpl_cliff item.
			acaOnlyHB := hbReq
			acaOnlyHB.Cobra = nil
			acaOnlyHB.CashFlow = nil
			acaBrief, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{
				AsOf:             "2026-06-15",
				HealthcareBridge: &acaOnlyHB,
			})
			if err != nil {
				t.Fatalf("ACA-only OpportunityBrief failed: %v", err)
			}
			assertBriefCanonicalSectionsAndNoNulls(t, acaBrief)
			acaSec := findBriefSection(t, acaBrief, "healthcare_bridge")
			if acaSec.Status != "ready" || acaSec.HeadlineMetric == nil || acaSec.HeadlineMetric.Kind != "healthcare_bridge_net_premium" || acaSec.OpportunityCount != 1 {
				t.Fatalf("unexpected ACA-only healthcare_bridge section: %+v", acaSec)
			}
			var foundCliff bool
			for _, it := range acaBrief.Opportunities {
				if it.Section == "healthcare_bridge" && it.Kind == "healthcare_bridge_fpl_cliff" && it.Metric.Kind == "healthcare_bridge_cliff_loss" {
					foundCliff = true
				}
			}
			if !foundCliff {
				t.Fatalf("expected healthcare_bridge_fpl_cliff item for ACA-only bridge, got %+v", acaBrief.Opportunities)
			}

			// 5. Missing HSA account and missing scenarios return ErrNotFound with exact leaf RFC 6901 pointers.
			missingHSA := hsaReq
			missingHSA.HSAAccountID = "missing-hsa"
			if _, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{
				AsOf:        "2026-06-15",
				HSAStrategy: &missingHSA,
			}); !errors.Is(err, household.ErrNotFound) {
				t.Fatalf("expected ErrNotFound for missing HSA account, got %v", err)
			} else if ptr, ok := planning.InputPointer(err); !ok || ptr != "/hsaStrategy/hsaAccountId" {
				t.Fatalf("expected /hsaStrategy/hsaAccountId pointer, got %q (ok=%v)", ptr, ok)
			}

			missingHSAScen := hsaReq
			missingHSAScen.HSAAccountID = ""
			missingHSAScen.Scenario = "missing-hsa-scen"
			if _, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{
				AsOf:        "2026-06-15",
				HSAStrategy: &missingHSAScen,
			}); !errors.Is(err, household.ErrNotFound) {
				t.Fatalf("expected ErrNotFound for missing HSA scenario, got %v", err)
			} else if ptr, ok := planning.InputPointer(err); !ok || ptr != "/hsaStrategy/scenario" {
				t.Fatalf("expected /hsaStrategy/scenario pointer, got %q (ok=%v)", ptr, ok)
			}

			missingHBScen := hbReq
			missingHBScen.Scenario = "missing-hb-scen"
			if _, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{
				AsOf:             "2026-06-15",
				HealthcareBridge: &missingHBScen,
			}); !errors.Is(err, household.ErrNotFound) {
				t.Fatalf("expected ErrNotFound for missing healthcareBridge scenario, got %v", err)
			} else if ptr, ok := planning.InputPointer(err); !ok || ptr != "/healthcareBridge/scenario" {
				t.Fatalf("expected /healthcareBridge/scenario pointer, got %q (ok=%v)", ptr, ok)
			}
		})
	}
}

func makeBriefHSARetirementPlan(t *testing.T, taxableIncome string, filing planning.FilingStatus) planning.Plan {
	t.Helper()
	plan := loadExamplePlan(t, "plan.json")
	plan.Years = 10
	plan.Stocks.AnnualAppreciationRate = 0.07
	cov := planning.EarnersTaxAdvantagedAccountsHSACoverageTypeKindFamily
	bal := usd(t, "10000.00")
	contrib := usd(t, "4000.00")
	expRet := 0.07
	medSpend := usd(t, "2500.00")
	margRate := 0.24
	inc := usd(t, taxableIncome)
	mode := planning.HSARetirementDrawdownModeKindMedicalFirst
	plan.HSARetirement = &planning.HSARetirement{
		CurrentAge:                  45,
		RetirementAge:               65,
		CoverageType:                &cov,
		FilingStatus:                &filing,
		CurrentHSABalance:           &bal,
		AnnualContribution:          &contrib,
		ExpectedReturn:              &expRet,
		AnnualQualifiedMedicalSpend: &medSpend,
		MarginalRateOverride:        &margRate,
		CurrentTaxableIncome:        &inc,
		DrawdownMode:                &mode,
	}
	return plan
}

func TestOpportunityBriefScenarioResolution(t *testing.T) {
	openBriefStores(t, func(t *testing.T, h *planning.Household) {
		ctx := t.Context()

		// Invalid explicit scenario rejected at /scenario (JSON and Go).
		var badJSON planning.OpportunityBriefRequest
		if err := json.Unmarshal([]byte(`{"asOf":"2026-06-15","scenario":"   "}`), &badJSON); !errors.Is(err, planning.ErrInvalidInput) {
			t.Fatalf("expected ErrInvalidInput for blank JSON scenario, got %v", err)
		} else if ptr, ok := planning.InputPointer(err); !ok || ptr != "/scenario" {
			t.Fatalf("blank JSON scenario pointer = (%q, %v), want /scenario", ptr, ok)
		}
		if _, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{AsOf: "2026-06-15", Scenario: "   "}); !errors.Is(err, planning.ErrInvalidInput) {
			t.Fatalf("expected ErrInvalidInput for blank Go scenario, got %v", err)
		} else if ptr, ok := planning.InputPointer(err); !ok || ptr != "/scenario" {
			t.Fatalf("blank Go scenario pointer = (%q, %v), want /scenario", ptr, ok)
		}

		// Missing explicit scenario fails with ErrNotFound at /scenario.
		if _, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{AsOf: "2026-06-15", Scenario: "does-not-exist"}); !errors.Is(err, household.ErrNotFound) {
			t.Fatalf("expected ErrNotFound for missing scenario, got %v", err)
		} else if ptr, ok := planning.InputPointer(err); !ok || ptr != "/scenario" {
			t.Fatalf("missing scenario pointer = (%q, %v), want /scenario", ptr, ok)
		}

		// Empty DB (scenarioState=none): bare brief succeeds with not_configured.
		resNone, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{AsOf: "2026-06-15"})
		if err != nil {
			t.Fatal(err)
		}
		assertBriefCanonicalSectionsAndNoNulls(t, resNone)
		if sec := findBriefSection(t, resNone, "hsa_strategy"); sec.Status != "insufficient_input" || len(sec.Diagnostics) != 1 || sec.Diagnostics[0].Code != "not_configured" {
			t.Fatalf("empty DB hsa_strategy = %+v, want not_configured", sec)
		}

		// Save an active loan so non-scenario sections can be verified alongside ambiguous scenario state.
		if _, err := h.SaveLenderLoan(ctx, planning.LenderLoan{
			ID: "card-high", Date: "2026-06-01", Principal: usd(t, "1000.00"),
			DefaultAPR: new(0.24), DefaultMinPayment: new(usd(t, "100.00")),
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := h.SaveLenderLoan(ctx, planning.LenderLoan{
			ID: "loan-small", Date: "2026-06-01", Principal: usd(t, "200.00"),
			DefaultAPR: new(0.06), DefaultMinPayment: new(usd(t, "100.00")),
		}); err != nil {
			t.Fatal(err)
		}

		// Sole active non-default scenario is auto-selected when req.Scenario == "".
		planA := makeBriefHSARetirementPlan(t, "180000.00", planning.FilingStatusMarriedJoint)
		revA, err := h.CreateScenario(ctx, "retire-a", planA)
		if err != nil {
			t.Fatal(err)
		}
		resSole, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{AsOf: "2026-06-15"})
		if err != nil {
			t.Fatal(err)
		}
		if sec := findBriefSection(t, resSole, "hsa_strategy"); sec.Status != "ready" {
			t.Fatalf("sole active scenario hsa_strategy = %+v, want ready", sec)
		}

		// Second non-default active scenario -> ambiguous_scenario without failing non-scenario sections.
		planB := makeBriefHSARetirementPlan(t, "80000.00", planning.FilingStatusMarriedJoint)
		if _, err := h.CreateScenario(ctx, "retire-b", planB); err != nil {
			t.Fatal(err)
		}
		resAmb, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{AsOf: "2026-06-15"})
		if err != nil {
			t.Fatal(err)
		}
		hsaAmb := findBriefSection(t, resAmb, "hsa_strategy")
		if hsaAmb.Status != "insufficient_input" || len(hsaAmb.Diagnostics) != 1 || hsaAmb.Diagnostics[0].Code != "ambiguous_scenario" {
			t.Fatalf("ambiguous scenario hsa_strategy = %+v, want ambiguous_scenario", hsaAmb)
		}
		if debtAmb := findBriefSection(t, resAmb, "debt_payoff"); debtAmb.Status != "ready" {
			t.Fatalf("non-scenario debt_payoff must still succeed under ambiguous_scenario, got %+v", debtAmb)
		}

		// Explicit scenario disambiguates cleanly.
		resExplicit, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{AsOf: "2026-06-15", Scenario: "retire-a"})
		if err != nil {
			t.Fatal(err)
		}
		if sec := findBriefSection(t, resExplicit, "hsa_strategy"); sec.Status != "ready" {
			t.Fatalf("explicit scenario hsa_strategy = %+v, want ready", sec)
		}

		// Adding active "default" scenario takes priority when req.Scenario == "".
		if _, err := h.CreateScenario(ctx, "default", planB); err != nil {
			t.Fatal(err)
		}
		resDefault, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{AsOf: "2026-06-15"})
		if err != nil {
			t.Fatal(err)
		}
		hsaDefault := findBriefSection(t, resDefault, "hsa_strategy")
		if hsaDefault.Status != "ready" || hsaDefault.HeadlineMetric == nil {
			t.Fatalf("default scenario hsa_strategy = %+v, want ready", hsaDefault)
		}
		// Verify default (planB, 0% LTCG) differs from retire-a (planA, 15% LTCG).
		valA, _ := findBriefSection(t, resExplicit, "hsa_strategy").HeadlineMetric.Value.Value()
		valDef, _ := hsaDefault.HeadlineMetric.Value.Value()
		if valA == valDef {
			t.Fatalf("expected default scenario (0%% LTCG) headline %s to differ from retire-a (15%% LTCG) %s", valDef, valA)
		}

		// Archived explicit scenario fails with ErrNotFound at /scenario.
		if _, err := h.ArchiveScenario(ctx, "retire-a", revA.Revision); err != nil {
			t.Fatal(err)
		}
		if _, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{AsOf: "2026-06-15", Scenario: "retire-a"}); !errors.Is(err, household.ErrNotFound) {
			t.Fatalf("expected ErrNotFound for archived scenario, got %v", err)
		} else if ptr, ok := planning.InputPointer(err); !ok || ptr != "/scenario" {
			t.Fatalf("archived scenario pointer = (%q, %v), want /scenario", ptr, ok)
		}
	})
}

func TestOpportunityBriefAutoHydrationDebtPayoffCaseF1(t *testing.T) {
	openBriefStores(t, func(t *testing.T, h *planning.Household) {
		ctx := t.Context()

		// 0 loans -> not_configured.
		resEmpty, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{AsOf: "2026-06-15"})
		if err != nil {
			t.Fatal(err)
		}
		if sec := findBriefSection(t, resEmpty, "debt_payoff"); sec.Status != "insufficient_input" || len(sec.Diagnostics) != 1 || sec.Diagnostics[0].Code != "not_configured" {
			t.Fatalf("empty DB debt_payoff = %+v, want not_configured", sec)
		}

		// Case F-1 setup: card-high ($1,000 @ 24% / $100 min) + loan-small ($200 @ 6% / $100 min).
		cardHigh, err := h.SaveLenderLoan(ctx, planning.LenderLoan{
			ID: "card-high", Date: "2026-06-01", Principal: usd(t, "1000.00"),
			DefaultAPR: new(0.24), DefaultMinPayment: new(usd(t, "100.00")),
		})
		if err != nil {
			t.Fatal(err)
		}
		loanSmall, err := h.SaveLenderLoan(ctx, planning.LenderLoan{
			ID: "loan-small", Date: "2026-06-01", Principal: usd(t, "200.00"),
			DefaultAPR: new(0.06), DefaultMinPayment: new(usd(t, "100.00")),
		})
		if err != nil {
			t.Fatal(err)
		}

		// Bare brief auto-hydrates at ExtraMonthlyPayment = $0.00 with exact-cent parity to compare-debt-payoff.
		resAuto, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{AsOf: "2026-06-15"})
		if err != nil {
			t.Fatal(err)
		}
		directZero, err := h.CompareDebtPayoff(ctx, planning.CompareDebtPayoffRequest{
			AsOf:                "2026-06-15",
			ExtraMonthlyPayment: usd(t, "0.00"),
			SavedLoans:          []planning.SavedDebtPayoffSelection{{LoanID: "card-high"}, {LoanID: "loan-small"}},
		})
		if err != nil {
			t.Fatal(err)
		}
		secAuto := findBriefSection(t, resAuto, "debt_payoff")
		if secAuto.Status != "ready" || secAuto.OpportunityCount != 1 || secAuto.HeadlineMetric == nil {
			t.Fatalf("Case F-1 debt_payoff = %+v, want ready with 1 item", secAuto)
		}
		autoSaved, ok := secAuto.HeadlineMetric.Value.Value()
		if !ok || autoSaved.Cents() <= 0 || autoSaved != *directZero.Avalanche.InterestSavedVsBaseline {
			t.Fatalf("Case F-1 interest saved = (%s, %v), want positive exact parity %s", autoSaved, ok, *directZero.Avalanche.InterestSavedVsBaseline)
		}

		// Additive extraMonthlyPayment-only input (omitting savedLoans/inlineLoans) auto-selects active loans.
		resExtraOnly, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{
			AsOf:       "2026-06-15",
			DebtPayoff: &planning.DebtPayoffBriefInput{ExtraMonthlyPayment: usd(t, "50.00")},
		})
		if err != nil {
			t.Fatal(err)
		}
		directExtra, err := h.CompareDebtPayoff(ctx, planning.CompareDebtPayoffRequest{
			AsOf:                "2026-06-15",
			ExtraMonthlyPayment: usd(t, "50.00"),
			SavedLoans:          []planning.SavedDebtPayoffSelection{{LoanID: "card-high"}, {LoanID: "loan-small"}},
		})
		if err != nil {
			t.Fatal(err)
		}
		extraSaved, ok := findBriefSection(t, resExtraOnly, "debt_payoff").HeadlineMetric.Value.Value()
		if !ok || extraSaved != *directExtra.Avalanche.InterestSavedVsBaseline {
			t.Fatalf("extra-only debt_payoff = %s, want exact parity %s", extraSaved, *directExtra.Avalanche.InterestSavedVsBaseline)
		}

		// Explicit inline override takes full precedence over saved DB loans.
		resInline, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{
			AsOf: "2026-06-15",
			DebtPayoff: &planning.DebtPayoffBriefInput{
				ExtraMonthlyPayment: usd(t, "0.00"),
				InlineLoans: []planning.InlineDebtPayoffLoan{
					{ID: "solo", Balance: usd(t, "500.00"), APR: 0.12, MinPayment: usd(t, "100.00")},
				},
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		inlineSec := findBriefSection(t, resInline, "debt_payoff")
		inlineVal, ok := inlineSec.HeadlineMetric.Value.Value()
		if inlineSec.Status != "ready" || inlineSec.OpportunityCount != 0 || !ok || inlineVal != usd(t, "0.00") {
			t.Fatalf("inline override debt_payoff = %+v, want ready $0.00", inlineSec)
		}

		// Adjacent Boundary 1: adding car-no-apr ($5,000, defaultApr: nil) downgrades to incomplete/partial_loan_terms with unknown Balance{}.
		carNoAPR, err := h.SaveLenderLoan(ctx, planning.LenderLoan{
			ID: "car-no-apr", Date: "2026-06-01", Principal: usd(t, "5000.00"),
		})
		if err != nil {
			t.Fatal(err)
		}
		resPartial, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{AsOf: "2026-06-15"})
		if err != nil {
			t.Fatal(err)
		}
		secPartial := findBriefSection(t, resPartial, "debt_payoff")
		if secPartial.Status != "incomplete" || secPartial.HeadlineMetric == nil {
			t.Fatalf("partial loan terms debt_payoff = %+v, want incomplete", secPartial)
		}
		if _, known := secPartial.HeadlineMetric.Value.Value(); known {
			t.Fatalf("partial loan terms headlineMetric.value must be unknown Balance{}, got %+v", secPartial.HeadlineMetric.Value)
		}
		foundPartialDiag := false
		for _, d := range secPartial.Diagnostics {
			if d.Code == "partial_loan_terms" && strings.Contains(d.Message, "car-no-apr") {
				foundPartialDiag = true
			}
		}
		if !foundPartialDiag {
			t.Fatalf("expected partial_loan_terms diagnostic naming car-no-apr, got %+v", secPartial.Diagnostics)
		}

		// 0 evaluable positive loans -> missing_loan_terms naming car-no-apr.
		if _, err := h.ArchiveLenderLoan(ctx, "card-high", cardHigh.Revision); err != nil {
			t.Fatal(err)
		}
		if _, err := h.ArchiveLenderLoan(ctx, "loan-small", loanSmall.Revision); err != nil {
			t.Fatal(err)
		}
		resMissingTerms, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{AsOf: "2026-06-15"})
		if err != nil {
			t.Fatal(err)
		}
		secMissingTerms := findBriefSection(t, resMissingTerms, "debt_payoff")
		if secMissingTerms.Status != "insufficient_input" || len(secMissingTerms.Diagnostics) != 1 || secMissingTerms.Diagnostics[0].Code != "missing_loan_terms" || !strings.Contains(secMissingTerms.Diagnostics[0].Message, "car-no-apr") {
			t.Fatalf("missing loan terms debt_payoff = %+v, want missing_loan_terms naming car-no-apr", secMissingTerms)
		}

		// Adjacent Boundary 2: pay off remaining active loan to $0.00 -> not_applicable / no_outstanding_debt.
		_ = carNoAPR
		payoffPost, err := h.SaveManualPosting(ctx, planning.ManualPostingRequest{
			ID:          "payoff-1",
			Destination: "checking",
			Date:        "2026-06-10",
			Payee:       "Auto Payoff",
			Amount:      usd(t, "-5000.00"),
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := h.RecordLoanPayment(ctx, planning.RecordLoanPaymentRequest{
			LoanID:      "car-no-apr",
			Principal:   usd(t, "5000.00"),
			Interest:    usd(t, "0.00"),
			Destination: "checking",
			FITID:       payoffPost.FITID,
			Revision:    payoffPost.Revision,
		}); err != nil {
			t.Fatal(err)
		}
		resPaidOff, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{AsOf: "2026-06-15"})
		if err != nil {
			t.Fatal(err)
		}
		secPaidOff := findBriefSection(t, resPaidOff, "debt_payoff")
		if secPaidOff.Status != "not_applicable" || len(secPaidOff.Diagnostics) != 1 || secPaidOff.Diagnostics[0].Code != "no_outstanding_debt" {
			t.Fatalf("paid-off debt_payoff = %+v, want not_applicable/no_outstanding_debt", secPaidOff)
		}
	})
}

func TestOpportunityBriefAutoHydrationMortgageRefinanceCaseF2(t *testing.T) {
	openBriefStores(t, func(t *testing.T, h *planning.Household) {
		ctx := t.Context()

		// 0 loans -> not_configured.
		resEmpty, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{AsOf: "2026-06-15"})
		if err != nil {
			t.Fatal(err)
		}
		if sec := findBriefSection(t, resEmpty, "mortgage_refinance"); sec.Status != "insufficient_input" || len(sec.Diagnostics) != 1 || sec.Diagnostics[0].Code != "not_configured" {
			t.Fatalf("empty DB mortgage_refinance = %+v, want not_configured", sec)
		}

		// Case F-2 setup: home-mtg dated 2024-06-01 -> 2026-06-15 (24 elapsed months -> 336 remaining / 36 PMI months).
		homeMtg, err := h.SaveLenderLoan(ctx, planning.LenderLoan{
			ID:                 "home-mtg",
			Date:               "2024-06-01",
			Principal:          usd(t, "300000.00"),
			DefaultAPR:         new(0.07),
			OriginalTermMonths: new(360),
			PMI:                &planning.MortgagePMIQuote{Monthly: usd(t, "150.00"), Months: 60},
		})
		if err != nil {
			t.Fatal(err)
		}

		// Case F-2a (bare request, mortgageRefinance: nil): never fabricate a refinance offer.
		resNil, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{AsOf: "2026-06-15"})
		if err != nil {
			t.Fatal(err)
		}
		secNil := findBriefSection(t, resNil, "mortgage_refinance")
		if secNil.Status != "insufficient_input" || secNil.OpportunityCount != 0 || len(secNil.Diagnostics) != 1 ||
			secNil.Diagnostics[0].Code != "missing_refinance_offer" ||
			!strings.Contains(secNil.Diagnostics[0].Message, "home-mtg") ||
			!strings.Contains(secNil.Diagnostics[0].Message, "336 months remaining") ||
			!strings.Contains(secNil.Diagnostics[0].Message, "36 PMI months remaining") {
			t.Fatalf("Case F-2a mortgage_refinance = %+v, want missing_refinance_offer naming home-mtg with 336/36 remaining", secNil)
		}

		// Case F-2b (offer-only omitting loanId/currentBalance): auto-selects home-mtg to exact-cent parity.
		zeroPMI := &planning.MortgagePMIQuote{Monthly: usd(t, "0.00"), Months: 0}
		resOfferOnly, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{
			AsOf: "2026-06-15",
			MortgageRefinance: &planning.MortgageRefinanceBriefInput{
				NewAnnualRate:   0.055,
				NewTermMonths:   360,
				ClosingCostMode: "upfront_cash",
				ClosingCosts:    usd(t, "4000.00"),
				NewPMI:          zeroPMI,
				HorizonMonths:   60,
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		directRefi, err := h.CompareMortgageRefinance(ctx, planning.MortgageRefinanceRequest{
			AsOf:            "2026-06-15",
			LoanID:          "home-mtg",
			NewAnnualRate:   0.055,
			NewTermMonths:   360,
			ClosingCostMode: "upfront_cash",
			ClosingCosts:    usd(t, "4000.00"),
			NewPMI:          zeroPMI,
			HorizonMonths:   60,
		})
		if err != nil {
			t.Fatal(err)
		}
		// Also verify elapsed-month subtraction actually changed the answer vs unadjusted 360/60 months.
		unadjustedRefi, err := planning.CompareMortgageRefinance(ctx, planning.MortgageRefinanceRequest{
			AsOf:                   "2026-06-15",
			CurrentBalance:         new(usd(t, "300000.00")),
			CurrentAnnualRate:      new(0.07),
			CurrentRemainingMonths: new(360),
			CurrentPMI:             &planning.MortgagePMIQuote{Monthly: usd(t, "150.00"), Months: 60},
			NewAnnualRate:          0.055,
			NewTermMonths:          360,
			ClosingCostMode:        "upfront_cash",
			ClosingCosts:           usd(t, "4000.00"),
			NewPMI:                 zeroPMI,
			HorizonMonths:          60,
		})
		if err != nil {
			t.Fatal(err)
		}
		secOffer := findBriefSection(t, resOfferOnly, "mortgage_refinance")
		nwOffer, ok := secOffer.HeadlineMetric.Value.Value()
		if secOffer.Status != "ready" || !ok || nwOffer != directRefi.AtHorizon.NetWorthSavings {
			t.Fatalf("Case F-2b offer-only mortgage_refinance = (%+v, %s), want exact parity %s", secOffer, nwOffer, directRefi.AtHorizon.NetWorthSavings)
		}
		if nwOffer == unadjustedRefi.AtHorizon.NetWorthSavings {
			t.Fatalf("elapsed-month adjustment must differ from raw 360/60 result (%s)", nwOffer)
		}
		foundMtgItem := false
		for _, it := range resOfferOnly.Opportunities {
			if it.ID == "mortgage_refinance:home-mtg" {
				foundMtgItem = true
			}
		}
		if !foundMtgItem {
			t.Fatalf("expected mortgage_refinance:home-mtg item in %+v", resOfferOnly.Opportunities)
		}

		// Multiple active mortgages on offer-only request -> ambiguous_saved_mortgage.
		vacMtg, err := h.SaveLenderLoan(ctx, planning.LenderLoan{
			ID:                 "vacation-mtg",
			Date:               "2025-01-01",
			Principal:          usd(t, "150000.00"),
			DefaultAPR:         new(0.068),
			OriginalTermMonths: new(180),
		})
		if err != nil {
			t.Fatal(err)
		}
		resAmbMtg, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{
			AsOf: "2026-06-15",
			MortgageRefinance: &planning.MortgageRefinanceBriefInput{
				NewAnnualRate:   0.055,
				NewTermMonths:   360,
				ClosingCostMode: "upfront_cash",
				ClosingCosts:    usd(t, "4000.00"),
				NewPMI:          zeroPMI,
				HorizonMonths:   60,
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		secAmbMtg := findBriefSection(t, resAmbMtg, "mortgage_refinance")
		if secAmbMtg.Status != "insufficient_input" || len(secAmbMtg.Diagnostics) != 1 || secAmbMtg.Diagnostics[0].Code != "ambiguous_saved_mortgage" {
			t.Fatalf("multiple mortgages offer-only = %+v, want ambiguous_saved_mortgage", secAmbMtg)
		}

		// Paid-off active loan boundary -> not_applicable / no_outstanding_balance.
		_ = homeMtg
		if _, err := h.ArchiveLenderLoan(ctx, "vacation-mtg", vacMtg.Revision); err != nil {
			t.Fatal(err)
		}
		mtgPayoffPost, err := h.SaveManualPosting(ctx, planning.ManualPostingRequest{
			ID:          "mtg-payoff",
			Destination: "checking",
			Date:        "2026-06-10",
			Payee:       "Mortgage Payoff",
			Amount:      usd(t, "-300000.00"),
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := h.RecordLoanPayment(ctx, planning.RecordLoanPaymentRequest{
			LoanID:      "home-mtg",
			Principal:   usd(t, "300000.00"),
			Interest:    usd(t, "0.00"),
			Destination: "checking",
			FITID:       mtgPayoffPost.FITID,
			Revision:    mtgPayoffPost.Revision,
		}); err != nil {
			t.Fatal(err)
		}
		resPaidOff, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{AsOf: "2026-06-15"})
		if err != nil {
			t.Fatal(err)
		}
		if sec := findBriefSection(t, resPaidOff, "mortgage_refinance"); sec.Status != "not_applicable" || len(sec.Diagnostics) != 1 || sec.Diagnostics[0].Code != "no_outstanding_balance" {
			t.Fatalf("paid-off mortgage_refinance = %+v, want not_applicable/no_outstanding_balance", sec)
		}
	})
}

func TestOpportunityBriefAutoHydrationEducation529CaseF4(t *testing.T) {
	openBriefStores(t, func(t *testing.T, h *planning.Household) {
		ctx := t.Context()

		// 0 active 529 accounts -> not_configured.
		resEmpty, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{AsOf: "2026-06-15"})
		if err != nil {
			t.Fatal(err)
		}
		if sec := findBriefSection(t, resEmpty, "education_529"); sec.Status != "insufficient_input" || len(sec.Diagnostics) != 1 || sec.Diagnostics[0].Code != "not_configured" {
			t.Fatalf("empty DB education_529 = %+v, want not_configured", sec)
		}

		// Zero-balance active 529 -> not_applicable (zero_529_balance).
		zeroSaved, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
			Account: planning.InvestmentAccount{
				ID: "empty-529", Name: "Empty 529", Owners: []string{"Alex"}, Institution: "Example",
				Kind: "529", OpenedOn: "2010-01-15", AsOf: "2026-06-15",
				Balance: planning.KnownBalance(usd(t, "0.00")),
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		resZero, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{AsOf: "2026-06-15"})
		if err != nil {
			t.Fatal(err)
		}
		if sec := findBriefSection(t, resZero, "education_529"); sec.Status != "not_applicable" || len(sec.Diagnostics) != 1 || sec.Diagnostics[0].Code != "zero_529_balance" {
			t.Fatalf("zero 529 = %+v, want not_applicable/zero_529_balance", sec)
		}

		// Case F-4 under-15y: kid-529 openedOn 2018-09-01 at asOf 2026-06-15 -> not_applicable (account_under_15_years, matures 2033-09-01).
		kidSaved, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
			Account: planning.InvestmentAccount{
				ID: "kid-529", Name: "Kid 529", Owners: []string{"Alex"}, Institution: "Example",
				Kind: "529", OpenedOn: "2018-09-01", AsOf: "2026-06-15",
				Balance:           planning.KnownBalance(usd(t, "25000.00")),
				ContributionBasis: new(usd(t, "18000.00")),
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		resUnder15, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{AsOf: "2026-06-15"})
		if err != nil {
			t.Fatal(err)
		}
		secUnder15 := findBriefSection(t, resUnder15, "education_529")
		if secUnder15.Status != "not_applicable" || len(secUnder15.Diagnostics) != 1 ||
			secUnder15.Diagnostics[0].Code != "account_under_15_years" ||
			!strings.Contains(secUnder15.Diagnostics[0].Message, "kid-529") ||
			!strings.Contains(secUnder15.Diagnostics[0].Message, "2033-09-01") {
			t.Fatalf("under-15y 529 = %+v, want account_under_15_years citing 2033-09-01", secUnder15)
		}

		// Case F-4 mature: mature-529 openedOn 2010-01-15 -> insufficient_input (missing_529_rollover_evidence).
		if _, err := h.ArchiveInvestmentAccount(ctx, "empty-529", zeroSaved.Revision); err != nil {
			t.Fatal(err)
		}
		if _, err := h.ArchiveInvestmentAccount(ctx, "kid-529", kidSaved.Revision); err != nil {
			t.Fatal(err)
		}
		if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
			Account: planning.InvestmentAccount{
				ID: "mature-529", Name: "Mature 529", Owners: []string{"Alex"}, Institution: "Example",
				Kind: "529", OpenedOn: "2010-01-15", AsOf: "2026-06-15",
				Balance:           planning.KnownBalance(usd(t, "15000.00")),
				ContributionBasis: new(usd(t, "8000.00")),
			},
		}); err != nil {
			t.Fatal(err)
		}
		resMature, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{AsOf: "2026-06-15"})
		if err != nil {
			t.Fatal(err)
		}
		secMature := findBriefSection(t, resMature, "education_529")
		if secMature.Status != "insufficient_input" || secMature.OpportunityCount != 0 ||
			len(secMature.Diagnostics) == 0 || secMature.Diagnostics[0].Code != "missing_529_rollover_evidence" ||
			!strings.Contains(secMature.Diagnostics[0].Message, "mature-529") {
			t.Fatalf("mature 529 = %+v, want missing_529_rollover_evidence naming mature-529", secMature)
		}

		// Inline rollover omitting accountId/openingBalance auto-resolves sole active 529 to exact-cent parity.
		sameBen := true
		benAge := 24
		ordBps := 2200
		rolloverIn := &planning.Education529RolloverInput{
			SameBeneficiarySinceOpening:      &sameBen,
			BeneficiaryAgeAtYearEnd:          &benAge,
			SeasonedBalance:                  new(usd(t, "15000.00")),
			BeneficiaryCompensation:          new(usd(t, "25000.00")),
			TraditionalContributionsThisYear: new(usd(t, "0.00")),
			RothContributionsThisYear:        new(usd(t, "0.00")),
			PriorRolloversThisYear:           new(usd(t, "0.00")),
			PriorLifetimeRollovers:           new(usd(t, "0.00")),
		}
		resAutoAcct, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{
			AsOf: "2026-06-15",
			Education529: &planning.Education529ComparisonRequest{
				Years:                  []planning.Education529YearInput{},
				OrdinaryFederalRateBps: &ordBps,
				Rollover:               rolloverIn,
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		direct529, err := h.Compare529Funding(ctx, planning.Education529ComparisonRequest{
			AccountID:              "mature-529",
			AsOf:                   "2026-06-15",
			Years:                  []planning.Education529YearInput{},
			OrdinaryFederalRateBps: &ordBps,
			Rollover:               rolloverIn,
		})
		if err != nil {
			t.Fatal(err)
		}
		secAuto529 := findBriefSection(t, resAutoAcct, "education_529")
		netCash, _ := direct529.Liquidation.NetCash.Value()
		wantAdv := planning.USDFromCents(direct529.LeftoverBalance.Cents() - netCash.Cents())
		gotAdv, ok := secAuto529.HeadlineMetric.Value.Value()
		if secAuto529.Status != "ready" || secAuto529.OpportunityCount != 1 || !ok || gotAdv != wantAdv {
			t.Fatalf("auto-selected 529 = (%+v, %s), want ready parity %s", secAuto529, gotAdv, wantAdv)
		}
	})
}

func TestOpportunityBriefAutoHydrationHSAStrategyCaseF4(t *testing.T) {
	openBriefStores(t, func(t *testing.T, h *planning.Household) {
		ctx := t.Context()

		// Save active HSA inventory account + $1,250.50 unreimbursed receipt.
		if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
			Account: planning.InvestmentAccount{
				ID: "hsa-shoebox", Name: "Family HSA", Owners: []string{"Alex"}, Institution: "Example HSA",
				Kind: "hsa", OpenedOn: "2020-01-01", AsOf: "2026-06-15",
				Balance: planning.KnownBalance(usd(t, "10000.00")),
			},
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := h.SaveHSAReceipt(ctx, planning.SaveHSAReceiptRequest{
			Receipt: planning.HSAReceipt{
				ID:           "rx-dental",
				HSAAccountID: "hsa-shoebox",
				ServiceDate:  "2025-05-10",
				Provider:     "Example Dental",
				Amount:       usd(t, "1250.50"),
			},
		}); err != nil {
			t.Fatal(err)
		}

		// Standalone HSA inventory + receipt without scenario -> missing_hsa_strategy_assumptions naming balance & receipt total.
		resStandalone, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{AsOf: "2026-06-15"})
		if err != nil {
			t.Fatal(err)
		}
		secStandalone := findBriefSection(t, resStandalone, "hsa_strategy")
		if secStandalone.Status != "insufficient_input" || len(secStandalone.Diagnostics) != 1 ||
			secStandalone.Diagnostics[0].Code != "missing_hsa_strategy_assumptions" ||
			!strings.Contains(secStandalone.Diagnostics[0].Message, "$10,000.00") ||
			!strings.Contains(secStandalone.Diagnostics[0].Message, "$1,250.50") {
			t.Fatalf("standalone HSA inventory = %+v, want missing_hsa_strategy_assumptions naming $10,000.00 and $1,250.50", secStandalone)
		}

		// Case F-4 full scenario: MFJ $180,000.00 -> 15% 2026 LTCG rate + $1,250.50 receipt exact-cent parity.
		plan15 := makeBriefHSARetirementPlan(t, "180000.00", planning.FilingStatusMarriedJoint)
		if _, err := h.CreateScenario(ctx, "default", plan15); err != nil {
			t.Fatal(err)
		}
		res15, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{AsOf: "2026-06-15"})
		if err != nil {
			t.Fatal(err)
		}
		startYear := 2026
		receipts := usd(t, "1250.50")
		direct15, err := h.CompareHSAStrategy(ctx, planning.HSAStrategyComparisonRequest{
			Scenario:                     "default",
			StartYear:                    &startYear,
			HorizonYears:                 10,
			ExistingUnreimbursedReceipts: &receipts,
			ContributionChannel:          "direct_form_8889",
			AlternativeAnnualReturn:      0.07,
			AlternativeAnnualYieldRate:   0.0,
			AlternativeYieldTaxKind:      "qualified_dividend",
			LongTermCapitalGainsRate:     0.15,
			TerminalWithdrawalKind:       "qualified_medical",
		})
		if err != nil {
			t.Fatal(err)
		}
		sec15 := findBriefSection(t, res15, "hsa_strategy")
		if sec15.Status != "ready" || sec15.OpportunityCount != 1 || sec15.HeadlineMetric == nil {
			t.Fatalf("Case F-4 HSA 15%% LTCG = %+v, want ready with 1 item", sec15)
		}
		adv15, ok := sec15.HeadlineMetric.Value.Value()
		if !ok || direct15.NetAdvantage == nil || adv15 != *direct15.NetAdvantage {
			t.Fatalf("Case F-4 HSA 15%% LTCG = (%+v, %s), want exact parity %v", sec15, adv15, direct15.NetAdvantage)
		}
		foundHSACaveat := false
		for _, it := range res15.Opportunities {
			if it.ID == "hsa_strategy:invest_and_defer" && slices.Contains(it.Caveats, "zero_assumed_alternative_dividend_yield") {
				foundHSACaveat = true
			}
		}
		if !foundHSACaveat {
			t.Fatalf("expected zero_assumed_alternative_dividend_yield caveat on HSA item, got %+v", res15.Opportunities)
		}

		// Verify 20% LTCG bracket parity ($700,000.00 MFJ) via explicit scenario selector.
		plan20 := makeBriefHSARetirementPlan(t, "700000.00", planning.FilingStatusMarriedJoint)
		if _, err := h.CreateScenario(ctx, "high-income", plan20); err != nil {
			t.Fatal(err)
		}
		res20, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{AsOf: "2026-06-15", Scenario: "high-income"})
		if err != nil {
			t.Fatal(err)
		}
		direct20, err := h.CompareHSAStrategy(ctx, planning.HSAStrategyComparisonRequest{
			Scenario:                     "high-income",
			StartYear:                    &startYear,
			HorizonYears:                 10,
			ExistingUnreimbursedReceipts: &receipts,
			ContributionChannel:          "direct_form_8889",
			AlternativeAnnualReturn:      0.07,
			AlternativeAnnualYieldRate:   0.0,
			AlternativeYieldTaxKind:      "qualified_dividend",
			LongTermCapitalGainsRate:     0.20,
			TerminalWithdrawalKind:       "qualified_medical",
		})
		if err != nil {
			t.Fatal(err)
		}
		sec20 := findBriefSection(t, res20, "hsa_strategy")
		if sec20.Status != "ready" || sec20.HeadlineMetric == nil {
			t.Fatalf("HSA 20%% LTCG = %+v, want ready", sec20)
		}
		adv20, ok := sec20.HeadlineMetric.Value.Value()
		if !ok || direct20.NetAdvantage == nil || adv20 != *direct20.NetAdvantage {
			t.Fatalf("HSA 20%% LTCG = %s, want exact parity %v", adv20, direct20.NetAdvantage)
		}

		// Missing LTCG inputs boundary -> missing_hsa_ltcg_rate.
		planNoLTCG := makeBriefHSARetirementPlan(t, "180000.00", planning.FilingStatusMarriedJoint)
		planNoLTCG.HSARetirement.FilingStatus = nil
		planNoLTCG.HSARetirement.CurrentTaxableIncome = nil
		if _, err := h.CreateScenario(ctx, "no-ltcg", planNoLTCG); err != nil {
			t.Fatal(err)
		}
		resNoLTCG, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{AsOf: "2026-06-15", Scenario: "no-ltcg"})
		if err != nil {
			t.Fatal(err)
		}
		secNoLTCG := findBriefSection(t, resNoLTCG, "hsa_strategy")
		if secNoLTCG.Status != "insufficient_input" || len(secNoLTCG.Diagnostics) != 1 ||
			secNoLTCG.Diagnostics[0].Code != "missing_hsa_ltcg_rate" ||
			!strings.Contains(secNoLTCG.Diagnostics[0].Message, "$1,250.50") {
			t.Fatalf("missing LTCG HSA = %+v, want missing_hsa_ltcg_rate naming $1,250.50", secNoLTCG)
		}

		// Missing strategy assumption (annualQualifiedMedicalSpend) -> missing_hsa_strategy_assumptions.
		planNoSpend := makeBriefHSARetirementPlan(t, "180000.00", planning.FilingStatusMarriedJoint)
		planNoSpend.HSARetirement.AnnualQualifiedMedicalSpend = nil
		if _, err := h.CreateScenario(ctx, "no-spend", planNoSpend); err != nil {
			t.Fatal(err)
		}
		resNoSpend, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{AsOf: "2026-06-15", Scenario: "no-spend"})
		if err != nil {
			t.Fatal(err)
		}
		secNoSpend := findBriefSection(t, resNoSpend, "hsa_strategy")
		if secNoSpend.Status != "insufficient_input" || len(secNoSpend.Diagnostics) != 1 ||
			secNoSpend.Diagnostics[0].Code != "missing_hsa_strategy_assumptions" ||
			!strings.Contains(secNoSpend.Diagnostics[0].Message, "annualQualifiedMedicalSpend") {
			t.Fatalf("missing spend HSA = %+v, want missing_hsa_strategy_assumptions", secNoSpend)
		}
	})
}

func makeBriefRothPlan(t *testing.T, otherIncome string) planning.Plan {
	t.Helper()
	plan := loadExamplePlan(t, "plan.json")
	plan.Age = new(60.0)
	plan.RetirementAge = new(60.0)
	plan.Years = 3
	plan.LifeExpectancy = new(90.0)
	spend := usd(t, otherIncome)
	plan.DesiredAnnualSpend = &spend
	plan.Stocks.InitialValue = usd(t, "0.00")
	plan.Stocks.MonthlyContribution = usd(t, "0.00")
	plan.Stocks.AnnualAppreciationRate = 0
	plan.Cash = &planning.Cash{
		InitialValue:           usd(t, "100000.00"),
		MonthlyContribution:    usd(t, "0.00"),
		AnnualAppreciationRate: 0,
	}
	owner := "Alex"
	tradID := "trad-1"
	zeroBasis := usd(t, "0.00")
	plan.HouseholdRMD = &planning.HouseholdRMD{
		FirstCalendarYear:   2026,
		FilingStatus:        planning.FilingStatusSingle,
		OtherOrdinaryIncome: usd(t, otherIncome),
		Accounts: []planning.HouseholdIRA{{
			ID:                        &tradID,
			OwnerID:                   &owner,
			BirthYear:                 1966,
			PriorDecemberBalance:      usd(t, "100000.00"),
			AnnualReturn:              0,
			OpeningNondeductibleBasis: &zeroBasis,
		}},
		RothAccounts: []planning.HouseholdRothIRA{{
			ID:             "roth-1",
			OwnerID:        owner,
			OpeningBalance: usd(t, "20000.00"),
			AnnualReturn:   0,
		}},
		SeniorDeductions: &planning.SeniorDeductions{
			TaxpayerBirthDates: []string{"1966-01-15"},
		},
		IncomeTaxFunding: &planning.IncomeTaxFunding{
			IncomeBasis:              planning.IncomeBasisGross,
			AnnualFederalWithholding: usd(t, "0.00"),
		},
	}
	return plan
}

func TestOpportunityBriefAutoHydrationRothConversionCaseF3(t *testing.T) {
	openBriefStores(t, func(t *testing.T, h *planning.Household) {
		ctx := t.Context()

		// Empty DB -> not_configured.
		resEmpty, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{AsOf: "2026-06-15"})
		if err != nil {
			t.Fatal(err)
		}
		if sec := findBriefSection(t, resEmpty, "roth_conversion"); sec.Status != "insufficient_input" || len(sec.Diagnostics) != 1 || sec.Diagnostics[0].Code != "not_configured" {
			t.Fatalf("empty DB roth_conversion = %+v, want not_configured", sec)
		}

		// Case F-3: Single 2026 scenario, otherOrdinaryIncome $45,000, trad-1 ($100k) + roth-1 ($20k), asOf 2026-06-15.
		basePlan := makeBriefRothPlan(t, "45000.00")
		if _, err := h.CreateScenario(ctx, "default", basePlan); err != nil {
			t.Fatal(err)
		}

		resF3, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{AsOf: "2026-06-15"})
		if err != nil {
			t.Fatal(err)
		}
		assertBriefCanonicalSectionsAndNoNulls(t, resF3)
		directRoth, err := h.CompareRothConversions(ctx, planning.RothConversionComparisonRequest{
			Scenario:      "default",
			SourceID:      "trad-1",
			DestinationID: "roth-1",
			Month:         6,
		})
		if err != nil || directRoth.Status != "complete" {
			t.Fatalf("direct CompareRothConversions failed: %+v (%v)", directRoth, err)
		}
		var wantAllCaps planning.USD
		for _, c := range directRoth.Candidates {
			if c.Status == "evaluated" && slices.Contains(c.Reasons, "all_caps") {
				wantAllCaps = c.Amount
				break
			}
		}
		if wantAllCaps.Cents() <= 0 {
			t.Fatalf("expected positive all_caps headroom in directRoth: %+v", directRoth.Candidates)
		}
		secRoth := findBriefSection(t, resF3, "roth_conversion")
		gotRoth, ok := secRoth.HeadlineMetric.Value.Value()
		if secRoth.Status != "ready" || secRoth.OpportunityCount != 1 || !ok || gotRoth != wantAllCaps {
			t.Fatalf("Case F-3 roth_conversion = (%+v, %s), want exact parity %s", secRoth, gotRoth, wantAllCaps)
		}
		var rothItem *planning.OpportunityItem
		for i := range resF3.Opportunities {
			if resF3.Opportunities[i].Section == "roth_conversion" {
				rothItem = &resF3.Opportunities[i]
				break
			}
		}
		if rothItem == nil || rothItem.ID != "roth_conversion:headroom:2026:trad-1:roth-1" {
			t.Fatalf("unexpected roth item: %+v", rothItem)
		}
		if slices.Contains(rothItem.Caveats, "auto_selected_largest_traditional_ira") || slices.Contains(rothItem.Caveats, "additional_traditional_ira_accounts_exist") {
			t.Fatalf("single-pair roth_conversion must not include multi-account caveats: %v", rothItem.Caveats)
		}

		// Tax year mismatch (asOf 2027-06-15 vs scenario firstCalendarYear 2026) -> insufficient_input (scenario_tax_year_mismatch).
		resYearMismatch, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{AsOf: "2027-06-15"})
		if err != nil {
			t.Fatal(err)
		}
		secMismatch := findBriefSection(t, resYearMismatch, "roth_conversion")
		if secMismatch.Status != "insufficient_input" || len(secMismatch.Diagnostics) != 1 || secMismatch.Diagnostics[0].Code != "scenario_tax_year_mismatch" {
			t.Fatalf("year mismatch roth_conversion = %+v, want scenario_tax_year_mismatch", secMismatch)
		}

		// Multi-pair deterministic selection: largest PriorDecemberBalance, tie-break sourceId then destinationId,
		// with both auto_selected_largest_traditional_ira and additional_traditional_ira_accounts_exist caveats.
		multiPlan := makeBriefRothPlan(t, "45000.00")
		owner := "Alex"
		tradSmallID := "trad-a-small"
		tradLargeBID := "trad-b-large"
		tradLargeAID := "trad-a-large"
		zeroBasis := usd(t, "0.00")
		multiPlan.HouseholdRMD.Accounts = []planning.HouseholdIRA{
			{ID: &tradSmallID, OwnerID: &owner, BirthYear: 1966, PriorDecemberBalance: usd(t, "40000.00"), AnnualReturn: 0, OpeningNondeductibleBasis: &zeroBasis},
			{ID: &tradLargeBID, OwnerID: &owner, BirthYear: 1966, PriorDecemberBalance: usd(t, "120000.00"), AnnualReturn: 0},
			{ID: &tradLargeAID, OwnerID: &owner, BirthYear: 1966, PriorDecemberBalance: usd(t, "120000.00"), AnnualReturn: 0},
		}
		multiPlan.HouseholdRMD.RothAccounts = []planning.HouseholdRothIRA{
			{ID: "roth-z", OwnerID: owner, OpeningBalance: usd(t, "10000.00"), AnnualReturn: 0},
			{ID: "roth-a", OwnerID: owner, OpeningBalance: usd(t, "5000.00"), AnnualReturn: 0},
		}
		if _, err := h.CreateScenario(ctx, "multi-roth", multiPlan); err != nil {
			t.Fatal(err)
		}
		resMulti, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{AsOf: "2026-06-15", Scenario: "multi-roth"})
		if err != nil {
			t.Fatal(err)
		}
		directMulti, err := h.CompareRothConversions(ctx, planning.RothConversionComparisonRequest{
			Scenario:      "multi-roth",
			SourceID:      "trad-a-large",
			DestinationID: "roth-a",
			Month:         6,
		})
		if err != nil || directMulti.Status != "complete" {
			t.Fatalf("direct multi CompareRothConversions failed: %+v (%v)", directMulti, err)
		}
		var wantMulti planning.USD
		for _, c := range directMulti.Candidates {
			if c.Status == "evaluated" && slices.Contains(c.Reasons, "all_caps") {
				wantMulti = c.Amount
				break
			}
		}
		secMulti := findBriefSection(t, resMulti, "roth_conversion")
		gotMulti, ok := secMulti.HeadlineMetric.Value.Value()
		if secMulti.Status != "ready" || !ok || gotMulti != wantMulti {
			t.Fatalf("multi-pair roth_conversion = (%+v, %s), want %s", secMulti, gotMulti, wantMulti)
		}
		var multiItem *planning.OpportunityItem
		for i := range resMulti.Opportunities {
			if resMulti.Opportunities[i].Section == "roth_conversion" {
				multiItem = &resMulti.Opportunities[i]
				break
			}
		}
		if multiItem == nil || multiItem.ID != "roth_conversion:headroom:2026:trad-a-large:roth-a" {
			t.Fatalf("expected deterministic tie-break trad-a-large -> roth-a, got %+v", multiItem)
		}
		if !slices.Contains(multiItem.Caveats, "auto_selected_largest_traditional_ira") || !slices.Contains(multiItem.Caveats, "additional_traditional_ira_accounts_exist") {
			t.Fatalf("expected multi-pair caveats, got %v", multiItem.Caveats)
		}

		// Inline override precedence over DB auto-hydration (pick trad-a-small -> roth-z at month 1, no auto-select caveats).
		resOverride, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{
			AsOf:     "2026-06-15",
			Scenario: "multi-roth",
			RothConversion: &planning.RothConversionBriefInput{
				Scenario:      "multi-roth",
				SourceID:      "trad-a-small",
				DestinationID: "roth-z",
				Month:         1,
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		var overrideItem *planning.OpportunityItem
		for i := range resOverride.Opportunities {
			if resOverride.Opportunities[i].Section == "roth_conversion" {
				overrideItem = &resOverride.Opportunities[i]
				break
			}
		}
		if overrideItem == nil || overrideItem.ID != "roth_conversion:headroom:2026:trad-a-small:roth-z" || slices.Contains(overrideItem.Caveats, "auto_selected_largest_traditional_ira") {
			t.Fatalf("inline override failed: %+v", overrideItem)
		}

		// No same-owner Trad+Roth pair -> insufficient_input (missing_roth_conversion_pair).
		noPairPlan := makeBriefRothPlan(t, "45000.00")
		noPairPlan.HouseholdRMD.RothAccounts[0].OwnerID = "Blake"
		if _, err := h.CreateScenario(ctx, "no-pair", noPairPlan); err != nil {
			t.Fatal(err)
		}
		resNoPair, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{AsOf: "2026-06-15", Scenario: "no-pair"})
		if err != nil {
			t.Fatal(err)
		}
		if sec := findBriefSection(t, resNoPair, "roth_conversion"); sec.Status != "insufficient_input" || len(sec.Diagnostics) != 1 || sec.Diagnostics[0].Code != "missing_roth_conversion_pair" {
			t.Fatalf("no-pair roth_conversion = %+v, want missing_roth_conversion_pair", sec)
		}

		// Engine insufficient_input propagation (missing seniorDeductions).
		noSeniorPlan := makeBriefRothPlan(t, "45000.00")
		noSeniorPlan.HouseholdRMD.SeniorDeductions = nil
		if _, err := h.CreateScenario(ctx, "no-senior", noSeniorPlan); err != nil {
			t.Fatal(err)
		}
		resNoSenior, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{AsOf: "2026-06-15", Scenario: "no-senior"})
		if err != nil {
			t.Fatal(err)
		}
		if sec := findBriefSection(t, resNoSenior, "roth_conversion"); sec.Status != "insufficient_input" || len(sec.Diagnostics) == 0 || sec.Diagnostics[0].Code != "missing_senior_deductions" {
			t.Fatalf("missing seniorDeductions roth_conversion = %+v, want missing_senior_deductions", sec)
		}

		// Existing scheduled conversion in decision year degrades to incomplete_scenario_roth_conversion without failing the brief.
		schedConvPlan := makeBriefRothPlan(t, "45000.00")
		schedConvPlan.HouseholdRMD.Conversions = []planning.HouseholdRothConversion{{
			SourceID:         "trad-1",
			DestinationID:    "roth-1",
			Year:             2026,
			Month:            1,
			Amount:           usd(t, "1000.00"),
			TaxPaymentSource: planning.HouseholdRMDConversionsTaxPaymentSourceKindCash,
		}}
		if _, err := h.CreateScenario(ctx, "already-scheduled", schedConvPlan); err != nil {
			t.Fatal(err)
		}
		resSched, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{AsOf: "2026-06-15", Scenario: "already-scheduled"})
		if err != nil {
			t.Fatal(err)
		}
		if sec := findBriefSection(t, resSched, "roth_conversion"); sec.Status != "insufficient_input" || len(sec.Diagnostics) != 1 || sec.Diagnostics[0].Code != "incomplete_scenario_roth_conversion" {
			t.Fatalf("already-scheduled conversion roth_conversion = %+v, want incomplete_scenario_roth_conversion", sec)
		}

		// Ambiguous scenarios (archive default so multiple non-default active scenarios exist).
		defInfo, err := h.GetScenario(ctx, "default")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := h.ArchiveScenario(ctx, "default", defInfo.Revision); err != nil {
			t.Fatal(err)
		}
		resAmb, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{AsOf: "2026-06-15"})
		if err != nil {
			t.Fatal(err)
		}
		if sec := findBriefSection(t, resAmb, "roth_conversion"); sec.Status != "insufficient_input" || len(sec.Diagnostics) != 1 || sec.Diagnostics[0].Code != "ambiguous_scenario" {
			t.Fatalf("ambiguous roth_conversion = %+v, want ambiguous_scenario", sec)
		}
	})
}

func makeBriefRMDScenarioPlan(t *testing.T, birthDate string, birthYear int, balance string, qcdAmount string) planning.Plan {
	t.Helper()
	plan := loadExamplePlan(t, "plan.json")
	plan.Age = new(float64(2026 - birthYear))
	plan.RetirementAge = new(float64(2026 - birthYear))
	plan.Years = 3
	owner := "Alex"
	iraID := "trad-rmd"
	plan.HouseholdRMD = &planning.HouseholdRMD{
		FirstCalendarYear: 2026,
		FilingStatus:      planning.FilingStatusSingle,
		Accounts: []planning.HouseholdIRA{{
			ID:                   &iraID,
			OwnerID:              &owner,
			BirthYear:            planning.Integer(birthYear),
			PriorDecemberBalance: usd(t, balance),
			AnnualReturn:         0.04,
		}},
		SeniorDeductions: &planning.SeniorDeductions{
			TaxpayerBirthDates: []string{birthDate},
		},
	}
	if qcdAmount != "" {
		plan.HouseholdRMD.QualifiedCharitableDistributions = []planning.QualifiedCharitableDistribution{{
			ID:             "qcd-1",
			SourceID:       iraID,
			OwnerID:        owner,
			OwnerBirthDate: birthDate,
			Date:           "2026-03-15",
			Recipient:      "Example Food Bank",
			Amount:         usd(t, qcdAmount),
			Qualification:  planning.QCDQualificationDirectNoOffset,
		}}
	}
	return plan
}

func TestOpportunityBriefAutoHydrationRMDQCDCaseF3(t *testing.T) {
	openBriefStores(t, func(t *testing.T, h *planning.Household) {
		ctx := t.Context()

		// Empty DB -> not_configured (2026) and unsupported_tax_year (pre-2026 without failing brief).
		resEmpty, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{AsOf: "2026-06-15"})
		if err != nil {
			t.Fatal(err)
		}
		if sec := findBriefSection(t, resEmpty, "rmd_qcd"); sec.Status != "insufficient_input" || len(sec.Diagnostics) != 1 || sec.Diagnostics[0].Code != "not_configured" {
			t.Fatalf("empty DB rmd_qcd = %+v, want not_configured", sec)
		}

		resPre2026, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{AsOf: "2025-06-15"})
		if err != nil {
			t.Fatal(err)
		}
		if sec := findBriefSection(t, resPre2026, "rmd_qcd"); sec.Status != "unsupported" || len(sec.Diagnostics) != 1 || sec.Diagnostics[0].Code != "unsupported_tax_year" {
			t.Fatalf("pre-2026 rmd_qcd = %+v, want unsupported/unsupported_tax_year", sec)
		}

		// Case F-3: born 1952-03-15 (age 74 in 2026, divisor 25.5), $255,000.00 Trad IRA, saved 2026 QCD $3,500.00.
		// GrossRMD = $10,000.00, AppliedQCD = $3,500.00, TaxableRMD = $6,500.00, due 2026-12-31, statutory_deadline.
		rmdPlan := makeBriefRMDScenarioPlan(t, "1952-03-15", 1952, "255000.00", "3500.00")
		if _, err := h.CreateScenario(ctx, "default", rmdPlan); err != nil {
			t.Fatal(err)
		}
		resF3, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{AsOf: "2026-06-15"})
		if err != nil {
			t.Fatal(err)
		}
		assertBriefCanonicalSectionsAndNoNulls(t, resF3)

		includeSaved := true
		directRMD, err := h.CompareRMDSchedule(ctx, planning.RMDScheduleRequest{
			ScenarioID:        "default",
			FirstCalendarYear: 2026,
			Years:             1,
			IncludeSavedQCDs:  &includeSaved,
		})
		if err != nil || directRMD.Status != "complete" || len(directRMD.Rows) != 1 {
			t.Fatalf("direct CompareRMDSchedule failed: %+v (%v)", directRMD, err)
		}
		if directRMD.Totals.WithQCD.GrossRMD != usd(t, "10000.00") ||
			directRMD.Totals.WithQCD.AppliedQCD != usd(t, "3500.00") ||
			directRMD.Totals.WithQCD.TaxableRMD != usd(t, "6500.00") {
			t.Fatalf("Case F-3 direct RMD totals mismatch: %+v", directRMD.Totals.WithQCD)
		}

		secRMD := findBriefSection(t, resF3, "rmd_qcd")
		gotGross, ok := secRMD.HeadlineMetric.Value.Value()
		if secRMD.Status != "ready" || secRMD.OpportunityCount != 1 || !ok || gotGross != usd(t, "10000.00") {
			t.Fatalf("Case F-3 rmd_qcd section = (%+v, %s), want ready $10,000.00", secRMD, gotGross)
		}
		var rmdItem *planning.OpportunityItem
		for i := range resF3.Opportunities {
			if resF3.Opportunities[i].Section == "rmd_qcd" {
				rmdItem = &resF3.Opportunities[i]
				break
			}
		}
		if rmdItem == nil ||
			rmdItem.Date != "2026-12-31" ||
			rmdItem.PriorityTier != "statutory_deadline" ||
			rmdItem.PriorityRank != 2 ||
			!slices.Contains(rmdItem.Caveats, "qcd_offset_applied") ||
			!strings.Contains(rmdItem.Summary, "$3,500.00") ||
			!strings.Contains(rmdItem.Summary, "$6,500.00") {
			t.Fatalf("Case F-3 rmd_qcd item mismatch: %+v", rmdItem)
		}

		// Pre-2026 with scenario populated still degrades cleanly to unsupported (unsupported_tax_year).
		resPre2026WithScen, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{AsOf: "2025-06-15"})
		if err != nil {
			t.Fatal(err)
		}
		if sec := findBriefSection(t, resPre2026WithScen, "rmd_qcd"); sec.Status != "unsupported" || len(sec.Diagnostics) != 1 || sec.Diagnostics[0].Code != "unsupported_tax_year" {
			t.Fatalf("pre-2026 with scenario rmd_qcd = %+v, want unsupported_tax_year", sec)
		}

		// Neighbor: born 1954-03-15 (age 72 < 73 in 2026) -> ready, headlineMetric $0.00, 0 items.
		youngPlan := makeBriefRMDScenarioPlan(t, "1954-03-15", 1954, "255000.00", "")
		if _, err := h.CreateScenario(ctx, "age-72", youngPlan); err != nil {
			t.Fatal(err)
		}
		resAge72, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{AsOf: "2026-06-15", Scenario: "age-72"})
		if err != nil {
			t.Fatal(err)
		}
		secAge72 := findBriefSection(t, resAge72, "rmd_qcd")
		valAge72, ok := secAge72.HeadlineMetric.Value.Value()
		if secAge72.Status != "ready" || secAge72.OpportunityCount != 0 || !ok || valAge72 != usd(t, "0.00") {
			t.Fatalf("age-72 rmd_qcd = %+v, want ready $0.00 with 0 items", secAge72)
		}

		// Scenario RMD account without exact YYYY-MM-DD birth date -> missing_owner_birth_date.
		noDOBPlan := makeBriefRMDScenarioPlan(t, "1952-03-15", 1952, "255000.00", "")
		noDOBPlan.HouseholdRMD.SeniorDeductions = nil
		if _, err := h.CreateScenario(ctx, "no-dob", noDOBPlan); err != nil {
			t.Fatal(err)
		}
		resNoDOB, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{AsOf: "2026-06-15", Scenario: "no-dob"})
		if err != nil {
			t.Fatal(err)
		}
		if sec := findBriefSection(t, resNoDOB, "rmd_qcd"); sec.Status != "insufficient_input" || len(sec.Diagnostics) != 1 || sec.Diagnostics[0].Code != "missing_owner_birth_date" {
			t.Fatalf("scenario missing DOB rmd_qcd = %+v, want missing_owner_birth_date", sec)
		}

		// Active retirement inventory without scenario RMD accounts:
		// 1) Scenario with birth date only (no scenario RMD accounts; e.g. marketplaceCoverage + SeniorDeductions) + inventory with exact 2025-12-31 valuation -> ready parity!
		dobOnlyPlan := loadExamplePlan(t, "marketplace-household.json")
		dobOnlyPlan.HouseholdRMD.Accounts = []planning.HouseholdIRA{}
		dobOnlyPlan.HouseholdRMD.RothAccounts = nil
		dobOnlyPlan.HouseholdRMD.Conversions = nil
		dobOnlyPlan.HouseholdRMD.SeniorDeductions = &planning.SeniorDeductions{
			TaxpayerBirthDates: []string{"1952-03-15"},
		}
		if _, err := h.CreateScenario(ctx, "dob-only", dobOnlyPlan); err != nil {
			t.Fatal(err)
		}
		invAcct, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
			Account: planning.InvestmentAccount{
				ID: "inv-ira", Name: "Inventory IRA", Owners: []string{"Alex"}, Institution: "Example",
				Kind: "traditional-ira", AsOf: "2025-12-31",
				Balance: planning.KnownBalance(usd(t, "255000.00")),
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		resInv, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{AsOf: "2026-06-15", Scenario: "dob-only"})
		if err != nil {
			t.Fatal(err)
		}
		secInv := findBriefSection(t, resInv, "rmd_qcd")
		invGross, ok := secInv.HeadlineMetric.Value.Value()
		if secInv.Status != "ready" || secInv.OpportunityCount != 1 || !ok || invGross != usd(t, "10000.00") {
			t.Fatalf("inventory-paired rmd_qcd = (%+v, %s), want ready $10,000.00", secInv, invGross)
		}

		// 2) Active retirement inventory missing exact prior-Dec-31 valuation -> missing_prior_dec31_valuation.
		invNoPrior, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
			Account: planning.InvestmentAccount{
				ID: "inv-401k-no-dec31", Name: "401k", Owners: []string{"Alex"}, Institution: "Example",
				Kind: "401k", AsOf: "2026-06-15",
				Balance: planning.KnownBalance(usd(t, "50000.00")),
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		resNoPrior, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{AsOf: "2026-06-15", Scenario: "dob-only"})
		if err != nil {
			t.Fatal(err)
		}
		secNoPrior := findBriefSection(t, resNoPrior, "rmd_qcd")
		if secNoPrior.Status != "insufficient_input" || len(secNoPrior.Diagnostics) != 1 || secNoPrior.Diagnostics[0].Code != "missing_prior_dec31_valuation" {
			t.Fatalf("missing prior-Dec-31 rmd_qcd = %+v, want missing_prior_dec31_valuation", secNoPrior)
		}

		// 3) Active retirement inventory without scenario birth date -> missing_owner_birth_date.
		if _, err := h.ArchiveInvestmentAccount(ctx, "inv-401k-no-dec31", invNoPrior.Revision); err != nil {
			t.Fatal(err)
		}
		plainPlan := loadExamplePlan(t, "plan.json")
		plainPlan.Years = 3
		if _, err := h.CreateScenario(ctx, "plain-no-dob", plainPlan); err != nil {
			t.Fatal(err)
		}
		resInvNoDOB, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{AsOf: "2026-06-15", Scenario: "plain-no-dob"})
		if err != nil {
			t.Fatal(err)
		}
		if sec := findBriefSection(t, resInvNoDOB, "rmd_qcd"); sec.Status != "insufficient_input" || len(sec.Diagnostics) != 1 || sec.Diagnostics[0].Code != "missing_owner_birth_date" {
			t.Fatalf("inventory without birth date rmd_qcd = %+v, want missing_owner_birth_date", sec)
		}

		// 3b) Multi-owner inventory with only a single TaxpayerBirthDates entry must not fabricate birth date for second owner -> missing_owner_birth_date.
		secondOwnerAcct, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
			Account: planning.InvestmentAccount{
				ID: "inv-ira-spouse", Name: "Spouse IRA", Owners: []string{"Blake"}, Institution: "Example",
				Kind: "traditional-ira", AsOf: "2025-12-31",
				Balance: planning.KnownBalance(usd(t, "100000.00")),
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		resMultiOwnerInv, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{AsOf: "2026-06-15", Scenario: "dob-only"})
		if err != nil {
			t.Fatal(err)
		}
		if sec := findBriefSection(t, resMultiOwnerInv, "rmd_qcd"); sec.Status != "insufficient_input" || len(sec.Diagnostics) != 1 || sec.Diagnostics[0].Code != "missing_owner_birth_date" {
			t.Fatalf("multi-owner inventory with single DOB rmd_qcd = %+v, want missing_owner_birth_date", sec)
		}
		if _, err := h.ArchiveInvestmentAccount(ctx, "inv-ira-spouse", secondOwnerAcct.Revision); err != nil {
			t.Fatal(err)
		}

		// 4) Inline override precedence over DB auto-hydration.
		resInline, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{
			AsOf:     "2026-06-15",
			Scenario: "default",
			RMD: &planning.RMDBriefInput{
				AccountIDs:     []string{"inv-ira"},
				OwnerBirthDate: "1954-03-15",
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		secInline := findBriefSection(t, resInline, "rmd_qcd")
		inlineVal, ok := secInline.HeadlineMetric.Value.Value()
		if secInline.Status != "ready" || secInline.OpportunityCount != 0 || !ok || inlineVal != usd(t, "0.00") {
			t.Fatalf("inline override rmd_qcd = %+v, want ready $0.00", secInline)
		}
		_ = invAcct
	})
}

func makeBriefSocialSecurityPlan(t *testing.T, startAge float64, withDeath bool) planning.Plan {
	t.Helper()
	plan := loadExamplePlan(t, "baseline-income-tax.json")
	plan.Age = new(62.0)
	plan.RetirementAge = new(62.0)
	plan.Years = 30
	plan.LifeExpectancy = new(90.0)
	plan.HouseholdRMD.FirstCalendarYear = 2026
	plan.HouseholdRMD.FilingStatus = planning.FilingStatusSingle
	plan.HouseholdRMD.SeniorDeductions = &planning.SeniorDeductions{
		TaxpayerBirthDates: []string{"1964-06-15"},
	}
	nameA := "Alex"
	age62 := 62.0
	zero := usd(t, "0.00")
	notWorking := planning.EarnersWorkStatusKindNotWorking
	plan.Earners = []planning.Earner{{
		Name:          &nameA,
		Age:           age62,
		RetirementAge: &age62,
		AnnualSalary:  &zero,
		WorkStatus:    &notWorking,
	}}
	earnerIdx := planning.Integer(0)
	fra := 67.0
	plan.SocialSecurity = []planning.SocialSecurity{{
		EarnerIndex:   &earnerIdx,
		StartAge:      startAge,
		FRA:           &fra,
		MonthlyAmount: usd(t, "2500.00"),
	}}
	if withDeath {
		// Origin month is 2026-01; death at age 90 (2054-06) = 28 years + 5 months = 341/12 years.
		plan.LifeEvents = []planning.LifeEvent{{
			Type:        planning.LifeEventsTypeKindEarnerDeath,
			Year:        28.0 + 5.0/12.0,
			EarnerIndex: 0,
		}}
	}
	return plan
}

func TestOpportunityBriefAutoHydrationSocialSecurityCaseF3(t *testing.T) {
	openBriefStores(t, func(t *testing.T, h *planning.Household) {
		ctx := t.Context()

		// Empty DB -> not_configured.
		resEmpty, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{AsOf: "2026-06-15"})
		if err != nil {
			t.Fatal(err)
		}
		if sec := findBriefSection(t, resEmpty, "social_security"); sec.Status != "insufficient_input" || len(sec.Diagnostics) != 1 || sec.Diagnostics[0].Code != "not_configured" {
			t.Fatalf("empty DB social_security = %+v, want not_configured", sec)
		}

		// Case F-3: Single 1964 earner, PIA $2,500.00 at FRA 67, earner_death age 90.
		ssPlan := makeBriefSocialSecurityPlan(t, 67, true)
		if _, err := h.CreateScenario(ctx, "default", ssPlan); err != nil {
			t.Fatal(err)
		}

		resF3, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{AsOf: "2026-06-15"})
		if err != nil {
			t.Fatal(err)
		}
		assertBriefCanonicalSectionsAndNoNulls(t, resF3)

		directSS, err := h.CompareSocialSecurityClaiming(ctx, planning.SocialSecurityClaimingRequest{Scenario: "default"})
		if err != nil || directSS.Status != "complete" || directSS.BestPair == nil {
			t.Fatalf("direct CompareSocialSecurityClaiming failed: %+v (%v)", directSS, err)
		}
		var bestPV, earliestPV planning.USD
		for _, row := range directSS.Pairs {
			if row.Status != "complete" || row.PresentValue == nil {
				continue
			}
			if row.AAgeMonths == directSS.BestPair.AAgeMonths && row.BAgeMonths == directSS.BestPair.BAgeMonths {
				bestPV = *row.PresentValue
			}
			if row.AAgeMonths == 744 {
				earliestPV = *row.PresentValue
			}
		}
		wantUplift := planning.USDFromCents(bestPV.Cents() - earliestPV.Cents())

		secSS := findBriefSection(t, resF3, "social_security")
		gotUplift, ok := secSS.HeadlineMetric.Value.Value()
		if secSS.Status != "ready" || secSS.OpportunityCount != 1 || !ok || gotUplift != wantUplift || gotUplift.Cents() <= 0 {
			t.Fatalf("Case F-3 social_security = (%+v, %s), want exact parity %s", secSS, gotUplift, wantUplift)
		}
		var ssItem *planning.OpportunityItem
		for i := range resF3.Opportunities {
			if resF3.Opportunities[i].Section == "social_security" {
				ssItem = &resF3.Opportunities[i]
				break
			}
		}
		if ssItem == nil || !slices.Contains(ssItem.Caveats, "real_discount_rate_zero_default") {
			t.Fatalf("expected real_discount_rate_zero_default caveat on auto-hydrated SS item, got %+v", ssItem)
		}

		// Partial scenario (missing earner_death) -> incomplete_scenario_social_security.
		noDeathPlan := makeBriefSocialSecurityPlan(t, 67, false)
		if _, err := h.CreateScenario(ctx, "ss-no-death", noDeathPlan); err != nil {
			t.Fatal(err)
		}
		resNoDeath, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{AsOf: "2026-06-15", Scenario: "ss-no-death"})
		if err != nil {
			t.Fatal(err)
		}
		if sec := findBriefSection(t, resNoDeath, "social_security"); sec.Status != "insufficient_input" || len(sec.Diagnostics) != 1 || sec.Diagnostics[0].Code != "incomplete_scenario_social_security" {
			t.Fatalf("missing earner_death social_security = %+v, want incomplete_scenario_social_security", sec)
		}

		// Uninvertible scenario (startAge 62 != FRA 67) -> incomplete_scenario_social_security.
		uninvPlan := makeBriefSocialSecurityPlan(t, 62, true)
		if _, err := h.CreateScenario(ctx, "ss-uninvertible", uninvPlan); err != nil {
			t.Fatal(err)
		}
		resUninv, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{AsOf: "2026-06-15", Scenario: "ss-uninvertible"})
		if err != nil {
			t.Fatal(err)
		}
		if sec := findBriefSection(t, resUninv, "social_security"); sec.Status != "insufficient_input" || len(sec.Diagnostics) != 1 || sec.Diagnostics[0].Code != "incomplete_scenario_social_security" {
			t.Fatalf("uninvertible social_security = %+v, want incomplete_scenario_social_security", sec)
		}

		// Inline override precedence (non-zero discount rate, no real_discount_rate_zero_default caveat).
		pia := usd(t, "2500.00")
		resOverride, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{
			AsOf: "2026-06-15",
			SocialSecurity: &planning.SocialSecurityClaimingRequest{
				Spouses: []planning.SocialSecurityClaimingSpouse{{
					BirthDate:  "1964-06-15",
					MonthlyPIA: &pia,
					DeathMonth: "2054-06",
				}},
				AnnualRealDiscountRate: 0.03,
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		var ovItem *planning.OpportunityItem
		for i := range resOverride.Opportunities {
			if resOverride.Opportunities[i].Section == "social_security" {
				ovItem = &resOverride.Opportunities[i]
				break
			}
		}
		ovVal, _ := findBriefSection(t, resOverride, "social_security").HeadlineMetric.Value.Value()
		if ovVal == gotUplift {
			t.Fatalf("inline 3%% discount rate override should differ from 0%% default (%s)", ovVal)
		}
		if ovItem != nil && slices.Contains(ovItem.Caveats, "real_discount_rate_zero_default") {
			t.Fatalf("inline override must not include real_discount_rate_zero_default caveat: %v", ovItem.Caveats)
		}
	})
}

func makeBriefHealthcareBridgePlan(t *testing.T, magi string, endMonth string) planning.Plan {
	t.Helper()
	plan := loadExamplePlan(t, "marketplace-household.json")
	plan.HouseholdRMD.Conversions = nil
	amt := usd(t, magi)
	plan.DesiredAnnualSpend = &amt
	plan.HouseholdRMD.OtherOrdinaryIncome = amt
	plan.HouseholdRMD.MarketplaceCoverage.EndMonth = endMonth
	return plan
}

func TestOpportunityBriefAutoHydrationHealthcareBridgeCaseF3(t *testing.T) {
	openBriefStores(t, func(t *testing.T, h *planning.Household) {
		ctx := t.Context()

		// Empty DB -> not_configured.
		resEmpty, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{AsOf: "2026-06-15"})
		if err != nil {
			t.Fatal(err)
		}
		if sec := findBriefSection(t, resEmpty, "healthcare_bridge"); sec.Status != "insufficient_input" || len(sec.Diagnostics) != 1 || sec.Diagnostics[0].Code != "not_configured" {
			t.Fatalf("empty DB healthcare_bridge = %+v, want not_configured", sec)
		}

		// Case F-3: 2026 Single 1-person marketplaceCoverage, MAGI $62,500.00 ($100 below 400% FPL $62,600.00).
		hbPlan := makeBriefHealthcareBridgePlan(t, "62500.00", "2026-12")
		if _, err := h.CreateScenario(ctx, "default", hbPlan); err != nil {
			t.Fatal(err)
		}
		resF3, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{AsOf: "2026-06-15"})
		if err != nil {
			t.Fatal(err)
		}
		assertBriefCanonicalSectionsAndNoNulls(t, resF3)

		directHB, err := h.CompareHealthcareBridge(ctx, planning.HealthcareBridgeRequest{Scenario: "default"})
		if err != nil || directHB.Status != "complete" || directHB.MagiSensitivity == nil || directHB.MagiSensitivity.Cliff400Fpl == nil {
			t.Fatalf("direct CompareHealthcareBridge failed: %+v (%v)", directHB, err)
		}

		secHB := findBriefSection(t, resF3, "healthcare_bridge")
		gotNetPrem, ok := secHB.HeadlineMetric.Value.Value()
		if secHB.Status != "ready" || secHB.OpportunityCount != 1 || !ok || gotNetPrem != directHB.Strategies[0].TotalNetPremium {
			t.Fatalf("Case F-3 healthcare_bridge = (%+v, %s), want exact parity %s", secHB, gotNetPrem, directHB.Strategies[0].TotalNetPremium)
		}
		var cliffItem *planning.OpportunityItem
		for i := range resF3.Opportunities {
			if resF3.Opportunities[i].ID == "healthcare_bridge:fpl_cliff_400" {
				cliffItem = &resF3.Opportunities[i]
				break
			}
		}
		if cliffItem == nil {
			t.Fatalf("expected healthcare_bridge:fpl_cliff_400 item in %+v", resF3.Opportunities)
		}
		gotCliffLoss, ok := cliffItem.Metric.Value.Value()
		if !ok || gotCliffLoss != directHB.MagiSensitivity.Cliff400Fpl.CliffSubsidyLoss {
			t.Fatalf("cliff loss = (%s, %v), want exact parity %s", gotCliffLoss, ok, directHB.MagiSensitivity.Cliff400Fpl.CliffSubsidyLoss)
		}

		// Propagate engine unsupported (scenario with RMD active during 2026 bridge -> scenario_rmd_during_bridge).
		rmdDuringBridgePlan := makeBriefHealthcareBridgePlan(t, "62500.00", "2026-12")
		rmdDuringBridgePlan.HouseholdRMD.Accounts[0].BirthYear = 1952
		if _, err := h.CreateScenario(ctx, "hb-rmd-conflict", rmdDuringBridgePlan); err != nil {
			t.Fatal(err)
		}
		resUnsup, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{AsOf: "2026-06-15", Scenario: "hb-rmd-conflict"})
		if err != nil {
			t.Fatal(err)
		}
		if sec := findBriefSection(t, resUnsup, "healthcare_bridge"); sec.Status != "unsupported" || len(sec.Diagnostics) == 0 || sec.Diagnostics[0].Code != "scenario_rmd_during_bridge" {
			t.Fatalf("RMD-during-bridge healthcare_bridge = %+v, want unsupported/scenario_rmd_during_bridge", sec)
		}

		// Convert scenario-incomplete validation error (married_joint with householdSize=1) to incomplete_scenario_healthcare_bridge.
		badHBPlan := makeBriefHealthcareBridgePlan(t, "62500.00", "2026-12")
		badHBPlan.HouseholdRMD.FilingStatus = planning.FilingStatusMarriedJoint
		badHBPlan.HouseholdRMD.SeniorDeductions = &planning.SeniorDeductions{
			TaxpayerBirthDates: []string{"1966-01-02", "1967-01-02"},
		}
		if _, err := h.CreateScenario(ctx, "hb-invalid", badHBPlan); err != nil {
			t.Fatal(err)
		}
		resBadHB, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{AsOf: "2026-06-15", Scenario: "hb-invalid"})
		if err != nil {
			t.Fatal(err)
		}
		if sec := findBriefSection(t, resBadHB, "healthcare_bridge"); sec.Status != "insufficient_input" || len(sec.Diagnostics) != 1 || sec.Diagnostics[0].Code != "incomplete_scenario_healthcare_bridge" {
			t.Fatalf("incomplete scenario healthcare_bridge = %+v, want incomplete_scenario_healthcare_bridge", sec)
		}

		// Inline override precedence (COBRA comparison overrides DB ACA-only auto-hydration).
		hhSize := 1
		ordInc := usd(t, "45000.00")
		resOverride, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{
			AsOf: "2026-06-15",
			HealthcareBridge: &planning.HealthcareBridgeRequest{
				CoverageStartMonth: "2026-01",
				MedicareStartMonth: "2027-01",
				State:              "CA",
				HouseholdSize:      &hhSize,
				FilingStatus:       "single",
				OrdinaryIncome:     &ordInc,
				Marketplace: &planning.HealthcareBridgeMarketplace{
					MonthlyEnrollmentPremium: usd(t, "1221.30"),
					MonthlyBenchmarkPremium:  usd(t, "1221.30"),
					Eligibility:              "eligible_federal_coverage",
				},
				Cobra: &planning.HealthcareBridgeCobra{
					MonthlyPremium: usd(t, "800.00"),
					Months:         12,
				},
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		secOv := findBriefSection(t, resOverride, "healthcare_bridge")
		if secOv.Status != "ready" || secOv.HeadlineMetric == nil || secOv.HeadlineMetric.Kind != "healthcare_bridge_net_savings" {
			t.Fatalf("inline COBRA override healthcare_bridge = %+v, want healthcare_bridge_net_savings", secOv)
		}
	})
}

func TestOpportunityBriefFull11DomainSingleSnapshotHydration(t *testing.T) {
	openBriefStores(t, func(t *testing.T, h *planning.Household) {
		ctx := t.Context()

		// 1. Cash calendar + 2. Bill variance
		if _, err := h.SetOpeningCash(ctx, "2026-06-01", usd(t, "500.00"), ""); err != nil {
			t.Fatal(err)
		}
		for _, e := range []planning.Entry{
			{ID: "internet", Name: "Internet", Kind: planning.Expense, Frequency: planning.Once, StartDate: "2026-06-05", Amount: usd(t, "65.00")},
			{ID: "gym", Name: "Gym", Kind: planning.Expense, Frequency: planning.Once, StartDate: "2026-06-10", Amount: usd(t, "49.99")},
			{ID: "rent", Name: "Rent", Kind: planning.Expense, Frequency: planning.Once, StartDate: "2026-06-20", Amount: usd(t, "600.00")},
		} {
			if _, err := h.SaveEntry(ctx, e, ""); err != nil {
				t.Fatal(err)
			}
		}
		importBriefCSV(t, ctx, h, "Date,Payee,Ref,Amount\n2026-06-05,Internet Autopay,fit-net,-65.00\n")

		// 3. Tax-loss harvesting
		tlhBasis := usd(t, "15000.00")
		if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
			Account: planning.InvestmentAccount{
				ID: "taxable-main", Name: "Taxable", Owners: []string{"Alex"}, Institution: "Example",
				Kind: "brokerage", AsOf: "2026-06-15", Balance: planning.KnownBalance(usd(t, "10000.00")),
				Holdings: []planning.InvestmentHolding{{
					Name: "VTI", Symbol: "VTI", AssetClass: "us_equity",
					Value: usd(t, "10000.00"), CostBasis: &tlhBasis,
					Lot: &planning.BrokerageLot{ID: "lot-1", Acquired: "2024-01-15", Shares: 100},
				}},
			},
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := h.SaveQuotes(ctx, []planning.QuoteObservation{{
			Symbol: "VTI", Price: mustUnitPrice(t, "100.00"), AsOf: time.Date(2026, 6, 15, 20, 0, 0, 0, time.UTC), Source: "test",
		}}); err != nil {
			t.Fatal(err)
		}

		// 5. Debt payoff + 6. Mortgage refinance (saved loans)
		if _, err := h.SaveLenderLoan(ctx, planning.LenderLoan{
			ID: "card-high", Date: "2026-06-01", Principal: usd(t, "1000.00"),
			DefaultAPR: new(0.24), DefaultMinPayment: new(usd(t, "100.00")),
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := h.SaveLenderLoan(ctx, planning.LenderLoan{
			ID: "home-mtg", Date: "2024-06-01", Principal: usd(t, "300000.00"),
			DefaultAPR: new(0.07), DefaultMinPayment: new(usd(t, "1995.91")),
			OriginalTermMonths: new(360),
			PMI:                &planning.MortgagePMIQuote{Monthly: usd(t, "150.00"), Months: 60},
		}); err != nil {
			t.Fatal(err)
		}

		// 9. Education 529
		if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
			Account: planning.InvestmentAccount{
				ID: "kid-529", Name: "Kid 529", Owners: []string{"Alex"}, Institution: "Example",
				Kind: "529", OpenedOn: "2018-09-01", AsOf: "2026-06-15",
				Balance: planning.KnownBalance(usd(t, "25000.00")), ContributionBasis: new(usd(t, "18000.00")),
			},
		}); err != nil {
			t.Fatal(err)
		}

		// 10. HSA inventory + receipt
		if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
			Account: planning.InvestmentAccount{
				ID: "hsa-main", Name: "Main HSA", Owners: []string{"Alex"}, Institution: "Example",
				Kind: "hsa", OpenedOn: "2020-01-01", AsOf: "2026-06-15",
				Balance: planning.KnownBalance(usd(t, "10000.00")),
			},
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := h.SaveHSAReceipt(ctx, planning.SaveHSAReceiptRequest{
			Receipt: planning.HSAReceipt{
				ID: "rx-1", HSAAccountID: "hsa-main", ServiceDate: "2025-05-10",
				Provider: "Clinic", Amount: usd(t, "1250.50"),
			},
		}); err != nil {
			t.Fatal(err)
		}

		// Unified default scenario covering 4 (Roth), 7 (RMD), 8 (Social Security), 10 (HSA), 11 (Healthcare Bridge).
		// Born 1964-06-15 (age 62 in 2026 -> pre-RMD so RMD is ready/$0.00 AND Healthcare Bridge has no RMD conflict).
		unified := makeBriefHealthcareBridgePlan(t, "60000.00", "2026-12")
		unified.Age = new(62.0)
		unified.RetirementAge = new(62.0)
		unified.Years = 10
		unified.LifeExpectancy = new(90.0)
		unified.Stocks.AnnualAppreciationRate = 0.07
		unified.HouseholdRMD.Accounts[0].BirthYear = 1964
		unified.HouseholdRMD.SeniorDeductions = &planning.SeniorDeductions{
			TaxpayerBirthDates: []string{"1964-06-15"},
		}
		unified.HouseholdRMD.IncomeTaxFunding = &planning.IncomeTaxFunding{
			IncomeBasis:              planning.IncomeBasisGross,
			AnnualFederalWithholding: usd(t, "0.00"),
			SocialSecurityTax: &planning.SocialSecurityTaxElection{
				AnnualTaxExemptInterest: usd(t, "0.00"),
			},
		}
		nameA := "Alex"
		age62 := 62.0
		zeroUSD := usd(t, "0.00")
		notWorking := planning.EarnersWorkStatusKindNotWorking
		unified.Earners = []planning.Earner{{
			Name:          &nameA,
			Age:           age62,
			RetirementAge: &age62,
			AnnualSalary:  &zeroUSD,
			WorkStatus:    &notWorking,
		}}
		earnerIdx := planning.Integer(0)
		fra := 67.0
		unified.SocialSecurity = []planning.SocialSecurity{{
			EarnerIndex:   &earnerIdx,
			StartAge:      67,
			FRA:           &fra,
			MonthlyAmount: usd(t, "2500.00"),
		}}
		unified.LifeEvents = []planning.LifeEvent{{
			Type:        planning.LifeEventsTypeKindEarnerDeath,
			Year:        28.0 + 5.0/12.0,
			EarnerIndex: 0,
		}}
		hsaPlan := makeBriefHSARetirementPlan(t, "60000.00", planning.FilingStatusSingle)
		hsaPlan.HSARetirement.CurrentAge = 62
		unified.HSARetirement = hsaPlan.HSARetirement
		if _, err := h.CreateScenario(ctx, "default", unified); err != nil {
			t.Fatal(err)
		}

		// 12. Household risk (DB-native activation via saved entity, annual non-June income/expense, and active umbrella policy)
		for _, e := range []planning.Entry{
			{ID: "annual-salary", Name: "Annual Salary", Kind: planning.Income, Frequency: planning.Annual, StartDate: "2026-01-15", Amount: usd(t, "120000.00")},
			{ID: "umbrella-prem", Name: "Umbrella Premium", Kind: planning.Expense, Frequency: planning.Annual, StartDate: "2026-01-15", Amount: usd(t, "300.00")},
		} {
			if _, err := h.SaveEntry(ctx, e, ""); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := h.SaveHouseholdEntity(ctx, planning.SaveHouseholdEntityRequest{
			EffectiveAt: "2026-01-01",
			Payload: planning.HouseholdEntity{
				ID:          "alex",
				Kind:        planning.HouseholdEntityPerson,
				DisplayName: "Alex",
			},
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := h.SaveInsurancePolicy(ctx, planning.SaveInsurancePolicyRequest{
			EffectiveAt: "2026-01-15",
			Payload: planning.InsurancePolicy{
				ID:                "umb-1",
				Kind:              planning.InsurancePolicyUmbrella,
				Carrier:           "Example Mutual",
				PolicyNumber:      "UMB-2026-001",
				EmployerSponsored: false,
				InsuredEntityID:   "alex",
				OwnerEntityID:     "alex",
				LinkedExpenseID:   "umbrella-prem",
				CoverageAmount:    usd(t, "1000000.00"),
				Deductible:        usd(t, "0.00"),
				AnnualPremium:     usd(t, "300.00"),
				RenewalDate:       "2027-01-15",
			},
		}); err != nil {
			t.Fatal(err)
		}

		// 13. Goal feasibility (DB-native activation via saved active goal and baseline financial plan)
		cashBps := 300
		if _, err := h.SaveHouseholdGoal(ctx, planning.SaveHouseholdGoalRequest{
			EffectiveAt: "2026-01-15",
			Payload: planning.HouseholdGoal{
				ID:                "goal-emergency",
				Name:              "Emergency Reserve",
				Category:          planning.GoalCategoryEmergencyReserve,
				Status:            planning.GoalStatusActive,
				Priority:          planning.GoalPriorityEssential,
				PriorityRank:      1,
				Cadence:           planning.GoalCadenceOneTime,
				TargetAmount:      planning.KnownBalance(usd(t, "10000.00")),
				TargetAmountBasis: planning.GoalTargetBasisNominal,
				TargetDate:        "2027-06-15",
				Flexibility: planning.GoalFlexibility{
					AmountFlexibility: planning.GoalAmountFlexibilityFixed,
					TimingFlexibility: planning.GoalTimingFlexibilityFixed,
				},
				OwnerEntityIDs:       []string{"alex"},
				BeneficiaryEntityIDs: []string{"alex"},
				FundingSources: []planning.GoalFundingSource{{
					SourceKind:                 planning.GoalFundingSourceBudgetCash,
					SourceRef:                  planning.HouseholdGoalBudgetCashRef,
					AllocationBps:              10000,
					PlannedMonthlyContribution: usdPtr(t, "500.00"),
				}},
				DependsOnGoalIDs: []string{},
			},
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := h.SaveBaselinePlan(ctx, planning.SaveBaselinePlanRequest{
			EffectiveAt: "2026-05-01",
			Payload: planning.BaselineFinancialPlan{
				ID:     planning.BaselinePlanDefaultID,
				Name:   "Household Baseline Plan",
				Status: planning.BaselinePlanStatusActive,
				Bindings: planning.BaselineObservationBindings{
					BudgetCashMode:                  planning.BaselineBudgetCashModeLive,
					BindAllActiveInvestmentAccounts: true,
					BindAllActiveLoans:              true,
					BindAllActiveGoals:              true,
					IncomeSource:                    planning.BaselineCashFlowSourceAssumptionOnly,
					ExpenseSource:                   planning.BaselineCashFlowSourceAssumptionOnly,
				},
				Assumptions: planning.BaselinePlanAssumptions{
					AssumptionsReviewedAt:         "2026-05-01",
					HorizonMonths:                 120,
					ExpectedReturnsBps:            planning.BaselineReturnAssumptions{CashBps: &cashBps},
					AssumedMonthlyIncome:          usdPtr(t, "10000.00"),
					AssumedMonthlyExpenses:        usdPtr(t, "8000.00"),
					AssumedMonthlyDebtService:     usdPtr(t, "0.00"),
					AssumedMonthlySavingsCapacity: usdPtr(t, "2000.00"),
				},
			},
		}); err != nil {
			t.Fatal(err)
		}

		stateBefore, err := h.StateSummary(ctx)
		if err != nil {
			t.Fatal(err)
		}

		res1, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{AsOf: "2026-06-15"})
		if err != nil {
			t.Fatal(err)
		}
		res2, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{AsOf: "2026-06-15"})
		if err != nil {
			t.Fatal(err)
		}
		assertBriefCanonicalSectionsAndNoNulls(t, res1)
		if res1.SnapshotDigest != stateBefore.Digest || res2.SnapshotDigest != stateBefore.Digest {
			t.Fatalf("SnapshotDigest mismatch: res1=%s res2=%s state=%s", res1.SnapshotDigest, res2.SnapshotDigest, stateBefore.Digest)
		}
		raw1, _ := json.Marshal(res1)
		raw2, _ := json.Marshal(res2)
		if string(raw1) != string(raw2) {
			t.Fatalf("13-domain brief is non-deterministic")
		}

		// Verify all 13/13 domains hydrated (zero not_configured diagnostics anywhere).
		for _, sec := range res1.Sections {
			for _, d := range sec.Diagnostics {
				if d.Code == "not_configured" {
					t.Fatalf("section %q unexpectedly reported not_configured in full 13-domain household: %+v", sec.Section, sec)
				}
			}
		}

		wantStatuses := map[string]string{
			"cash_calendar":       "ready",
			"bill_variance":       "ready",
			"tax_loss_harvesting": "ready",
			"roth_conversion":     "ready",
			"debt_payoff":         "ready",
			"mortgage_refinance":  "insufficient_input", // missing_refinance_offer naming home-mtg (zero fabrication)
			"rmd_qcd":             "ready",              // age 62 < RMD start age -> $0.00
			"social_security":     "ready",
			"education_529":       "not_applicable", // account_under_15_years
			"hsa_strategy":        "ready",
			"healthcare_bridge":   "ready",
			"household_risk":      "ready",
			"goal_feasibility":    "ready",
			"tax_year_position":   "not_applicable",
		}
		for name, wantStatus := range wantStatuses {
			if sec := findBriefSection(t, res1, name); sec.Status != wantStatus {
				t.Fatalf("section %q status = %q (diags=%+v), want %q", name, sec.Status, sec.Diagnostics, wantStatus)
			}
		}

		stateAfter, err := h.StateSummary(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(stateBefore, stateAfter) {
			t.Fatalf("13-domain OpportunityBrief mutated household state")
		}
	})
}

func TestOpportunityBriefHouseholdRiskCaseR6(t *testing.T) {
	openBriefStores(t, func(t *testing.T, h *planning.Household) {
		ctx := t.Context()
		const asOf = "2026-06-15"

		// Set up baseline household records (R-1..R-4) WITHOUT any insurance policies first
		// to verify Case R-6(a) zero-policy backward compatibility.
		if _, err := h.SetOpeningCash(ctx, "2026-06-01", usd(t, "29999.99"), ""); err != nil {
			t.Fatal(err)
		}
		for _, e := range []planning.Entry{
			{ID: "salary", Name: "Salary", Kind: planning.Income, Frequency: planning.Monthly, StartDate: "2026-01-01", Amount: usd(t, "15000.00")},
			{ID: "housing", Name: "Housing", Kind: planning.Expense, Frequency: planning.Monthly, StartDate: "2026-01-01", Category: "housing", Amount: usd(t, "3000.00")},
			{ID: "groceries", Name: "Groceries", Kind: planning.Expense, Frequency: planning.Monthly, StartDate: "2026-01-01", Category: "groceries", Amount: usd(t, "800.00")},
			{ID: "term-prem", Name: "Term Life Premium", Kind: planning.Expense, Frequency: planning.Annual, StartDate: "2026-01-15", Category: "insurance", Amount: usd(t, "2400.00")},
			{ID: "dining", Name: "Dining", Kind: planning.Expense, Frequency: planning.Monthly, StartDate: "2026-01-01", Category: "dining", Amount: usd(t, "600.00")},
			{ID: "travel", Name: "Travel", Kind: planning.Expense, Frequency: planning.Quarterly, StartDate: "2026-01-15", Category: "travel", Amount: usd(t, "1200.00")},
		} {
			if _, err := h.SaveEntry(ctx, e, ""); err != nil {
				t.Fatal(err)
			}
		}

		// Brokerage holdings + unsettled equity grants (Case R-3).
		if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
			Account: planning.InvestmentAccount{
				ID: "taxable-main", Name: "Taxable Brokerage", Owners: []string{"Alex"}, Institution: "Example",
				Kind: "brokerage", AsOf: asOf, Balance: planning.KnownBalance(usd(t, "800000.00")),
				Holdings: []planning.InvestmentHolding{
					{Name: "ACME Corp", Symbol: "ACME", AssetClass: "us_equity", Value: usd(t, "100000.00")},
					{Name: "Total Stock ETF", Symbol: "VTI", AssetClass: "us_equity", Value: usd(t, "700000.00")},
				},
			},
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := h.SaveQuotes(ctx, []planning.QuoteObservation{{
			Symbol: "ACME", Price: mustUnitPrice(t, "150.00"), AsOf: time.Date(2026, 6, 15, 20, 0, 0, 0, time.UTC), Source: "test",
		}}); err != nil {
			t.Fatal(err)
		}
		if _, err := h.SaveEquityGrant(ctx, planning.SaveEquityGrantRequest{
			Grant: planning.EquityGrant{
				ID: "acme-rsu", Kind: "rsu", Symbol: "ACME", Owner: "Alex", Employer: "Acme Corp",
				GrantDate: "2024-06-01", TotalShares: mustShareQty(t, "2000"),
				VestingSchedule: []planning.EquityVestTranche{
					{ID: "tr-1", VestDate: "2025-06-01", Shares: mustShareQty(t, "1000")},
					{ID: "tr-2", VestDate: "2027-06-01", Shares: mustShareQty(t, "1000")},
				},
			},
		}); err != nil {
			t.Fatal(err)
		}
		strike80 := mustUnitPrice(t, "80.00")
		if _, err := h.SaveEquityGrant(ctx, planning.SaveEquityGrantRequest{
			Grant: planning.EquityGrant{
				ID: "acme-iso", Kind: "iso", Symbol: "ACME", Owner: "Alex", Employer: "Acme Corp",
				GrantDate: "2024-06-01", TotalShares: mustShareQty(t, "1000"),
				StrikePrice: &strike80, ExpirationDate: "2034-06-01",
			},
		}); err != nil {
			t.Fatal(err)
		}
		strike250 := mustUnitPrice(t, "250.00")
		if _, err := h.SaveEquityGrant(ctx, planning.SaveEquityGrantRequest{
			Grant: planning.EquityGrant{
				ID: "acme-iso-uw", Kind: "iso", Symbol: "ACME", Owner: "Alex", Employer: "Acme Corp",
				GrantDate: "2024-06-01", TotalShares: mustShareQty(t, "500"),
				StrikePrice: &strike250, ExpirationDate: "2034-06-01",
			},
		}); err != nil {
			t.Fatal(err)
		}

		// OtherAsset + RealEstateProperty + Mortgage (Case R-1).
		otherVal := usd(t, "100000.00")
		if _, err := h.SaveOtherAsset(ctx, planning.SaveOtherAssetRequest{
			EffectiveAt: "2026-01-01",
			Payload: planning.OtherAsset{
				ID: "treasury-i-bonds", Kind: planning.OtherAssetNote, Name: "I-Bonds",
				ValuationUSD: &otherVal, ValuedAsOf: "2026-06-01",
			},
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := h.SaveRealEstateProperty(ctx, planning.SaveRealEstatePropertyRequest{
			Property: planning.RealEstateProperty{
				ID: "main-home", Name: "Main Home", Kind: "primary_residence", Owner: "Alex",
				PurchaseDate: "2022-01-15", PurchasePrice: usd(t, "450000.00"),
				PrimaryResidenceStartDate: "2022-01-15", PrimaryResidenceEndDate: "2052-01-15",
			},
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := h.SaveLenderLoan(ctx, planning.LenderLoan{
			ID: "main-mtg", Date: "2022-01-15", Principal: usd(t, "400000.00"),
		}); err != nil {
			t.Fatal(err)
		}

		// Case R-6(a): 0 policies and HouseholdRisk == nil -> sections[11] is household_risk
		// with status=insufficient_input, opportunityCount=0, diagnostic code=not_configured,
		// and zero household_risk opportunities.
		briefBefore, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{AsOf: asOf})
		if err != nil {
			t.Fatal(err)
		}
		assertBriefCanonicalSectionsAndNoNulls(t, briefBefore)
		secZero := briefBefore.Sections[11]
		if secZero.Section != "household_risk" || secZero.Status != "insufficient_input" ||
			secZero.OpportunityCount != 0 || secZero.HeadlineMetric != nil ||
			secZero.DetailOp != "assess-household-risk" ||
			len(secZero.Diagnostics) != 1 || secZero.Diagnostics[0].Code != "not_configured" {
			t.Fatalf("Case R-6(a) zero-policy household_risk = %+v, want insufficient_input/not_configured", secZero)
		}
		for _, opp := range briefBefore.Opportunities {
			if opp.Section == "household_risk" {
				t.Fatalf("Case R-6(a) unexpectedly emitted household_risk item: %+v", opp)
			}
		}

		// Save C1 entities and R-1..R-4 policies.
		for _, ent := range []planning.HouseholdEntity{
			{ID: "alex", Kind: planning.HouseholdEntityPerson, DisplayName: "Alex"},
			{ID: "jordan", Kind: planning.HouseholdEntityPerson, DisplayName: "Jordan"},
		} {
			if _, err := h.SaveHouseholdEntity(ctx, planning.SaveHouseholdEntityRequest{
				EffectiveAt: "2026-01-01",
				Payload:     ent,
			}); err != nil {
				t.Fatal(err)
			}
		}

		// Expired-only policy with HouseholdRisk == nil must still keep household_risk not_configured.
		if _, err := h.SaveInsurancePolicy(ctx, planning.SaveInsurancePolicyRequest{
			EffectiveAt: "2025-01-01",
			Payload: planning.InsurancePolicy{
				ID: "term-exp", Kind: planning.InsurancePolicyTermLife, Carrier: "Legacy Life",
				PolicyNumber: "TL-EXP-001", EmployerSponsored: false,
				InsuredEntityID: "alex", OwnerEntityID: "alex",
				CoverageAmount: usd(t, "500000.00"), Deductible: usd(t, "0.00"), AnnualPremium: usd(t, "400.00"),
				RenewalDate: "2026-01-01", TermEndDate: "2026-06-14",
				Beneficiaries: &planning.PolicyBeneficiaries{Primary: []planning.PolicyBeneficiaryShare{{EntityID: "jordan", Bps: 10000}}},
			},
		}); err != nil {
			t.Fatal(err)
		}
		briefExpiredOnly, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{AsOf: asOf})
		if err != nil {
			t.Fatal(err)
		}
		if s := briefExpiredOnly.Sections[11]; s.Status != "insufficient_input" || len(s.Diagnostics) != 1 || s.Diagnostics[0].Code != "not_configured" {
			t.Fatalf("expired-only household_risk = %+v, want not_configured", s)
		}

		// Save active policies (umb-1, term-port, term-emp, ltd-emp).
		for _, pol := range []planning.InsurancePolicy{
			{
				ID: "umb-1", Kind: planning.InsurancePolicyUmbrella, Carrier: "Shield Mutual",
				PolicyNumber: "UMB-001", EmployerSponsored: false,
				InsuredEntityID: "alex", OwnerEntityID: "alex",
				CoverageAmount: usd(t, "1000000.00"), Deductible: usd(t, "0.00"), AnnualPremium: usd(t, "0.00"),
				RenewalDate: "2027-01-01",
			},
			{
				ID: "term-port", Kind: planning.InsurancePolicyTermLife, Carrier: "TermCo",
				PolicyNumber: "TL-PORT-001", EmployerSponsored: false,
				InsuredEntityID: "alex", OwnerEntityID: "alex", LinkedExpenseID: "term-prem",
				CoverageAmount: usd(t, "1000000.00"), Deductible: usd(t, "0.00"), AnnualPremium: usd(t, "2400.00"),
				RenewalDate: "2027-01-15", TermEndDate: "2028-06-15",
				Beneficiaries: &planning.PolicyBeneficiaries{Primary: []planning.PolicyBeneficiaryShare{{EntityID: "jordan", Bps: 10000}}},
			},
			{
				ID: "term-emp", Kind: planning.InsurancePolicyTermLife, Carrier: "Employer Group",
				PolicyNumber: "TL-EMP-001", EmployerSponsored: true,
				InsuredEntityID: "alex", OwnerEntityID: "alex",
				CoverageAmount: usd(t, "800000.00"), Deductible: usd(t, "0.00"), AnnualPremium: usd(t, "0.00"),
				RenewalDate: "2027-01-01", TermEndDate: "2035-12-31",
				Beneficiaries: &planning.PolicyBeneficiaries{Primary: []planning.PolicyBeneficiaryShare{{EntityID: "jordan", Bps: 10000}}},
			},
			{
				ID: "ltd-emp", Kind: planning.InsurancePolicyDisability, Carrier: "Employer Group",
				PolicyNumber: "LTD-EMP-001", EmployerSponsored: true,
				InsuredEntityID: "alex", OwnerEntityID: "alex",
				CoverageAmount: usd(t, "96000.00"), Deductible: usd(t, "0.00"), AnnualPremium: usd(t, "0.00"),
				RenewalDate: "2027-01-01",
			},
		} {
			if _, err := h.SaveInsurancePolicy(ctx, planning.SaveInsurancePolicyRequest{
				EffectiveAt: "2026-01-01",
				Payload:     pol,
			}); err != nil {
				t.Fatal(err)
			}
		}

		// Case R-6(b) part 1: pure DB-native activation with HouseholdRisk == nil.
		// main-home is unvalued -> umbrella incomplete -> section status=incomplete,
		// while runway ($0.01), term-life expiry ($1M), portable life gap ($800k),
		// and ACME/VTI concentration activate with exact-cent parity to AssessHouseholdRisk.
		directDB, err := h.AssessHouseholdRisk(ctx, planning.AssessHouseholdRiskRequest{AsOf: asOf})
		if err != nil {
			t.Fatal(err)
		}
		briefDB, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{AsOf: asOf})
		if err != nil {
			t.Fatal(err)
		}
		assertBriefCanonicalSectionsAndNoNulls(t, briefDB)
		secDB := briefDB.Sections[11]
		if secDB.Section != "household_risk" || secDB.Status != "incomplete" || secDB.DetailOp != "assess-household-risk" {
			t.Fatalf("DB-native household_risk = %+v, want incomplete", secDB)
		}
		hasUnvaluedDiag := false
		for _, d := range secDB.Diagnostics {
			if d.Code == "missing_real_estate_valuation" {
				hasUnvaluedDiag = true
				break
			}
		}
		if !hasUnvaluedDiag {
			t.Fatalf("DB-native household_risk diagnostics missing missing_real_estate_valuation: %+v", secDB.Diagnostics)
		}
		if secDB.HeadlineMetric == nil || secDB.HeadlineMetric.Kind != "emergency_runway_shortfall" {
			t.Fatalf("DB-native household_risk headlineMetric = %+v, want emergency_runway_shortfall", secDB.HeadlineMetric)
		}
		if got, ok := secDB.HeadlineMetric.Value.Value(); !ok || got != usd(t, "0.01") {
			t.Fatalf("DB-native headlineMetric value = (%s, %v), want $0.01", got, ok)
		}
		directShortfall, _ := directDB.JobLossRunway.BaselineShortfallUSD.Value()
		if directShortfall != usd(t, "0.01") {
			t.Fatalf("AssessHouseholdRisk baseline shortfall = %s, want $0.01", directShortfall)
		}

		// Case R-6(b) part 2: full ready R-1..R-4 with realEstateMarketValues,
		// excludeDiversifiedSymbols, discretionaryCategories, AND cashCalendar reserveFloor
		// breach so we verify Rank 1 ordering (cash breach < emergency runway shortfall)
		// and Rank 6 deterministic ordering.
		riskInput := &planning.HouseholdRiskBriefInput{
			RealEstateMarketValues:    map[string]planning.USD{"main-home": usd(t, "500000.00")},
			ExcludeDiversifiedSymbols: []string{"VTI"},
			DiscretionaryCategories:   []string{"dining", "travel"},
		}
		directFull, err := h.AssessHouseholdRisk(ctx, planning.AssessHouseholdRiskRequest{
			AsOf:                      asOf,
			RealEstateMarketValues:    riskInput.RealEstateMarketValues,
			ExcludeDiversifiedSymbols: riskInput.ExcludeDiversifiedSymbols,
			DiscretionaryCategories:   riskInput.DiscretionaryCategories,
		})
		if err != nil {
			t.Fatal(err)
		}
		if !directFull.Complete {
			t.Fatalf("expected directFull.Complete == true, got diags=%+v", directFull.Diagnostics)
		}

		floor := usd(t, "42000.00")
		briefFull, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{
			AsOf:          asOf,
			CashCalendar:  &planning.CashCalendarBriefOptions{ReserveFloor: &floor},
			HouseholdRisk: riskInput,
		})
		if err != nil {
			t.Fatal(err)
		}
		assertBriefCanonicalSectionsAndNoNulls(t, briefFull)
		secFull := briefFull.Sections[11]
		if secFull.Status != "ready" || secFull.OpportunityCount != 5 {
			t.Fatalf("full ready household_risk = %+v, want ready with 5 items", secFull)
		}
		if secFull.HeadlineMetric == nil || secFull.HeadlineMetric.Kind != "emergency_runway_shortfall" {
			t.Fatalf("full headlineMetric = %+v, want emergency_runway_shortfall", secFull.HeadlineMetric)
		}
		if got, ok := secFull.HeadlineMetric.Value.Value(); !ok || got != usd(t, "0.01") {
			t.Fatalf("full headlineMetric value = (%s, %v), want $0.01", got, ok)
		}

		// Verify Rank 1 ordering: cash_calendar reserve breach precedes risk_emergency_runway_shortfall.
		var rank1IDs []string
		var rank6Items []planning.OpportunityItem
		for _, opp := range briefFull.Opportunities {
			if opp.PriorityRank == 1 {
				if opp.PriorityTier != "liquidity_risk" {
					t.Fatalf("rank 1 item has tier %q, want liquidity_risk", opp.PriorityTier)
				}
				rank1IDs = append(rank1IDs, opp.ID)
			}
			if opp.PriorityRank == 6 {
				if opp.PriorityTier != "risk_protection" {
					t.Fatalf("rank 6 item has tier %q, want risk_protection", opp.PriorityTier)
				}
				rank6Items = append(rank6Items, opp)
			}
		}
		if len(rank1IDs) < 2 || !strings.HasPrefix(rank1IDs[0], "cash_calendar:breach:") || rank1IDs[len(rank1IDs)-1] != "household_risk:emergency_runway_shortfall" {
			t.Fatalf("Rank 1 ordering = %v, want cash_calendar breach before household_risk:emergency_runway_shortfall", rank1IDs)
		}

		// Verify Rank 6 exact ordering and exact-cent parity with AssessHouseholdRisk.
		wantRank6IDs := []string{
			"household_risk:term_life_expiring:term-port",
			"household_risk:life_coverage_gap",
			"household_risk:umbrella_liability_gap",
			"household_risk:equity_concentration:ACME",
		}
		if len(rank6Items) != len(wantRank6IDs) {
			t.Fatalf("Rank 6 items = %+v, want %v", rank6Items, wantRank6IDs)
		}
		for i, wantID := range wantRank6IDs {
			if rank6Items[i].ID != wantID {
				t.Fatalf("Rank 6[%d].ID = %q, want %q (all=%+v)", i, rank6Items[i].ID, wantID, rank6Items)
			}
		}
		// Exact-cent parity assertions:
		if got, ok := rank6Items[0].Metric.Value.Value(); !ok || got != usd(t, "1000000.00") || rank6Items[0].Date != "2028-06-15" {
			t.Fatalf("term_life_expiring item = %+v, want $1,000,000.00 on 2028-06-15", rank6Items[0])
		}
		wantPortLifeGap, _ := directFull.LifeAndExpiry.PortableLifeCoverageGapUSD.Value()
		if got, ok := rank6Items[1].Metric.Value.Value(); !ok || got != wantPortLifeGap || !slices.Contains(rank6Items[1].Caveats, "employer_dependent_life_coverage") {
			t.Fatalf("life_coverage_gap item = %+v, want %s with employer_dependent_life_coverage caveat", rank6Items[1], wantPortLifeGap)
		}
		wantUmbGap, _ := directFull.Umbrella.RecommendedGapUSD.Value()
		if got, ok := rank6Items[2].Metric.Value.Value(); !ok || got != wantUmbGap {
			t.Fatalf("umbrella_liability_gap item = %+v, want %s", rank6Items[2], wantUmbGap)
		}
		if got, ok := rank6Items[3].Metric.Value.Value(); !ok || got != directFull.Concentration.Positions[1].CombinedValueUSD || got != usd(t, "320000.00") {
			t.Fatalf("equity_concentration item = %+v, want ACME $320,000.00", rank6Items[3])
		}

		// Verify Rank 6 tie-breaking within term_life_expiring (earliest date -> descending coverage -> ascending id).
		for _, extra := range []planning.InsurancePolicy{
			{
				ID: "term-earlier", Kind: planning.InsurancePolicyTermLife, Carrier: "EarlyCo",
				PolicyNumber: "TL-EARLY-1", EmployerSponsored: false,
				InsuredEntityID: "alex", OwnerEntityID: "alex",
				CoverageAmount: usd(t, "250000.00"), Deductible: usd(t, "0.00"), AnnualPremium: usd(t, "0.00"),
				RenewalDate: "2026-12-01", TermEndDate: "2027-01-15",
				Beneficiaries: &planning.PolicyBeneficiaries{Primary: []planning.PolicyBeneficiaryShare{{EntityID: "jordan", Bps: 10000}}},
			},
			{
				ID: "term-same-bigger", Kind: planning.InsurancePolicyTermLife, Carrier: "BigCo",
				PolicyNumber: "TL-BIG-1", EmployerSponsored: false,
				InsuredEntityID: "alex", OwnerEntityID: "alex",
				CoverageAmount: usd(t, "1500000.00"), Deductible: usd(t, "0.00"), AnnualPremium: usd(t, "0.00"),
				RenewalDate: "2027-01-15", TermEndDate: "2028-06-15",
				Beneficiaries: &planning.PolicyBeneficiaries{Primary: []planning.PolicyBeneficiaryShare{{EntityID: "jordan", Bps: 10000}}},
			},
		} {
			if _, err := h.SaveInsurancePolicy(ctx, planning.SaveInsurancePolicyRequest{
				EffectiveAt: "2026-01-01",
				Payload:     extra,
			}); err != nil {
				t.Fatal(err)
			}
		}
		// Override liquid cash to $30,000.00 so runway shortfall clears -> headline falls through
		// to term_life_expiring_coverage picking earliest expiring policy (term-earlier, $250k).
		cash30k := usd(t, "30000.00")
		briefTermHeadline, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{
			AsOf: asOf,
			HouseholdRisk: &planning.HouseholdRiskBriefInput{
				RealEstateMarketValues:    map[string]planning.USD{"main-home": usd(t, "500000.00")},
				ExcludeDiversifiedSymbols: []string{"VTI"},
				LiquidCashOverrideUSD:     &cash30k,
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		if sec := briefTermHeadline.Sections[11]; sec.HeadlineMetric == nil || sec.HeadlineMetric.Kind != "term_life_expiring_coverage" {
			t.Fatalf("headline without runway shortfall = %+v, want term_life_expiring_coverage", sec.HeadlineMetric)
		} else if got, ok := sec.HeadlineMetric.Value.Value(); !ok || got != usd(t, "250000.00") {
			t.Fatalf("headline term_life_expiring_coverage = (%s, %v), want $250,000.00 (earliest date)", got, ok)
		}
		var expiringOrder []string
		for _, opp := range briefTermHeadline.Opportunities {
			if opp.Kind == "risk_term_life_expiring" {
				expiringOrder = append(expiringOrder, opp.ID)
			}
		}
		wantExpiring := []string{
			"household_risk:term_life_expiring:term-earlier",
			"household_risk:term_life_expiring:term-same-bigger",
			"household_risk:term_life_expiring:term-port",
		}
		if !slices.Equal(expiringOrder, wantExpiring) {
			t.Fatalf("expiring term-life ordering = %v, want %v", expiringOrder, wantExpiring)
		}

		// Verify remaining headline precedence rungs + ready zero-gap $0.00 + incomplete unknown Balance{}.
		// Set warning months to 1 so no term policy is expiring soon -> next rung is umbrella_liability_gap
		// (since portable life coverage is now $2.75M >= $1.8M target, life gap is $0).
		warn1 := 1
		briefUmbHeadline, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{
			AsOf: asOf,
			HouseholdRisk: &planning.HouseholdRiskBriefInput{
				RealEstateMarketValues:    map[string]planning.USD{"main-home": usd(t, "500000.00")},
				ExcludeDiversifiedSymbols: []string{"VTI"},
				LiquidCashOverrideUSD:     &cash30k,
				TermExpiryWarningMonths:   &warn1,
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		if sec := briefUmbHeadline.Sections[11]; sec.HeadlineMetric == nil || sec.HeadlineMetric.Kind != "umbrella_liability_gap" {
			t.Fatalf("headline at umbrella rung = %+v, want umbrella_liability_gap", sec.HeadlineMetric)
		}

		// Zero-gap ready -> KnownBalance($0.00); zero-gap incomplete -> unknown Balance{}.
		nw500k := usd(t, "500000.00")
		briefZeroGapReady, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{
			AsOf: asOf,
			HouseholdRisk: &planning.HouseholdRiskBriefInput{
				NetWorthOverrideUSD:        &nw500k,
				ExcludeDiversifiedSymbols:  []string{"VTI", "ACME"},
				EmployerEquityThresholdBps: func() *int { v := 10000; return &v }(),
				LiquidCashOverrideUSD:      &cash30k,
				TermExpiryWarningMonths:    &warn1,
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		if sec := briefZeroGapReady.Sections[11]; sec.Status != "ready" || sec.OpportunityCount != 0 || sec.HeadlineMetric == nil {
			t.Fatalf("zero-gap ready household_risk = %+v, want ready with 0 items and $0.00 headline", sec)
		} else if got, ok := sec.HeadlineMetric.Value.Value(); !ok || got.Cents() != 0 {
			t.Fatalf("zero-gap ready headline value = (%s, %v), want known $0.00", got, ok)
		}

		// Omit realEstateMarketValues while clearing all other gaps -> incomplete with unknown Balance{}.
		briefZeroGapIncomplete, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{
			AsOf: asOf,
			HouseholdRisk: &planning.HouseholdRiskBriefInput{
				ExcludeDiversifiedSymbols:  []string{"VTI", "ACME"},
				EmployerEquityThresholdBps: func() *int { v := 10000; return &v }(),
				LiquidCashOverrideUSD:      &cash30k,
				TermExpiryWarningMonths:    &warn1,
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		if sec := briefZeroGapIncomplete.Sections[11]; sec.Status != "incomplete" || sec.OpportunityCount != 0 || sec.HeadlineMetric == nil {
			t.Fatalf("zero-gap incomplete household_risk = %+v, want incomplete with 0 items and unknown headline", sec)
		} else if _, ok := sec.HeadlineMetric.Value.Value(); ok {
			t.Fatalf("zero-gap incomplete headline must be unknown Balance{}, got %+v", sec.HeadlineMetric)
		}

		// Verify strict JSON validation on HouseholdRiskBriefInput.
		for _, rawReq := range []string{
			`{"asOf":"2026-06-15","householdRisk":{"unknownField":1}}`,
			`{"asOf":"2026-06-15","householdRisk":{"targetRunwayMonths":0}}`,
			`{"asOf":"2026-06-15","householdRisk":{"annualHouseholdIncomeUsd":{"currency":"USD","amount":"100000.00"},"insuredAnnualIncomes":{"alex":{"currency":"USD","amount":"100000.00"}}}}`,
		} {
			var decoded planning.OpportunityBriefRequest
			if err := json.Unmarshal([]byte(rawReq), &decoded); !errors.Is(err, planning.ErrInvalidInput) {
				t.Fatalf("json.Unmarshal(%s) err = %v, want ErrInvalidInput", rawReq, err)
			}
		}
	})
}

func TestOpportunityBriefGoalFeasibilitySection13(t *testing.T) {
	openBriefStores(t, func(t *testing.T, h *planning.Household) {
		ctx := t.Context()
		asOf := "2026-06-30"

		// 1. Zero active goals and GoalFeasibility == nil -> sections[12] is goal_feasibility
		// with status=insufficient_input, diagnostic=not_configured, 0 items, nil headlineMetric.
		emptyRes, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{AsOf: asOf})
		if err != nil {
			t.Fatalf("OpportunityBrief(empty): %v", err)
		}
		assertBriefCanonicalSectionsAndNoNulls(t, emptyRes)
		secZero := emptyRes.Sections[12]
		if secZero.Section != "goal_feasibility" || secZero.Status != "insufficient_input" ||
			secZero.OpportunityCount != 0 || secZero.DetailOp != "evaluate-goal-feasibility" ||
			secZero.HeadlineMetric != nil || len(secZero.Diagnostics) != 1 || secZero.Diagnostics[0].Code != "not_configured" {
			t.Fatalf("zero-goal sections[12] = %+v, want insufficient_input/not_configured", secZero)
		}

		// 2. Save entity, accounts, opening cash, and active competing goals WITHOUT a baseline plan yet.
		if _, err := h.SaveHouseholdEntity(ctx, planning.SaveHouseholdEntityRequest{
			EffectiveAt: "2026-01-01",
			Payload:     planning.HouseholdEntity{ID: "pat", Kind: planning.HouseholdEntityPerson, DisplayName: "Pat"},
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := h.SetOpeningCash(ctx, "2026-06-01", usd(t, "10000.00"), ""); err != nil {
			t.Fatal(err)
		}
		if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
			Account: planning.InvestmentAccount{
				ID:          "brok-joint",
				Name:        "Joint Brokerage",
				Owners:      []string{"Pat"},
				Institution: "Example",
				Kind:        "brokerage",
				AsOf:        "2026-06-30",
				Balance:     planning.KnownBalance(usd(t, "50000.00")),
			},
		}); err != nil {
			t.Fatal(err)
		}
		for _, g := range []planning.HouseholdGoal{
			{
				ID:                "goal-edu",
				Name:              "College Fund",
				Category:          planning.GoalCategoryEducation,
				Status:            planning.GoalStatusActive,
				Priority:          planning.GoalPriorityEssential,
				PriorityRank:      1,
				Cadence:           planning.GoalCadenceOneTime,
				TargetAmount:      planning.KnownBalance(usd(t, "80000.00")),
				TargetAmountBasis: planning.GoalTargetBasisNominal,
				TargetDate:        "2027-06-30",
				Flexibility: planning.GoalFlexibility{
					AmountFlexibility: planning.GoalAmountFlexibilityFixed,
					TimingFlexibility: planning.GoalTimingFlexibilityFixed,
				},
				OwnerEntityIDs: []string{"pat"},
				FundingSources: []planning.GoalFundingSource{{
					SourceKind:                 planning.GoalFundingSourceInvestmentAccount,
					SourceRef:                  "brok-joint",
					AllocationBps:              7000,
					PlannedMonthlyContribution: usdPtr(t, "500.00"),
				}},
			},
			{
				ID:                "goal-home",
				Name:              "Down Payment",
				Category:          planning.GoalCategoryHomePurchase,
				Status:            planning.GoalStatusActive,
				Priority:          planning.GoalPriorityImportant,
				PriorityRank:      1,
				Cadence:           planning.GoalCadenceOneTime,
				TargetAmount:      planning.KnownBalance(usd(t, "100000.00")),
				TargetAmountBasis: planning.GoalTargetBasisNominal,
				TargetDate:        "2027-06-30",
				Flexibility: planning.GoalFlexibility{
					AmountFlexibility: planning.GoalAmountFlexibilityFixed,
					TimingFlexibility: planning.GoalTimingFlexibilityFixed,
				},
				OwnerEntityIDs: []string{"pat"},
				FundingSources: []planning.GoalFundingSource{{
					SourceKind:                 planning.GoalFundingSourceInvestmentAccount,
					SourceRef:                  "brok-joint",
					AllocationBps:              6000, // 7000 + 6000 = 13000 > 10000 -> overallocated conflict!
					PlannedMonthlyContribution: usdPtr(t, "800.00"),
				}},
			},
		} {
			if _, err := h.SaveHouseholdGoal(ctx, planning.SaveHouseholdGoalRequest{EffectiveAt: "2026-01-01", Payload: g}); err != nil {
				t.Fatal(err)
			}
		}

		noPlanRes, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{AsOf: asOf})
		if err != nil {
			t.Fatalf("OpportunityBrief(no baseline plan): %v", err)
		}
		secNoPlan := noPlanRes.Sections[12]
		if secNoPlan.Status != "insufficient_input" || len(secNoPlan.Diagnostics) != 1 || secNoPlan.Diagnostics[0].Code != "missing_baseline_plan" {
			t.Fatalf("missing-baseline sections[12] = %+v, want insufficient_input/missing_baseline_plan", secNoPlan)
		}

		// 3. Save an active baseline plan with stale assumptions (reviewed 2025-10-01 -> >180 days before 2026-06-30)
		// and low savings capacity ($1000/mo < required monthly -> savings_capacity_deficit conflict).
		brokBps := 600
		if _, err := h.SaveBaselinePlan(ctx, planning.SaveBaselinePlanRequest{
			EffectiveAt: "2025-10-01",
			Payload: planning.BaselineFinancialPlan{
				ID:     planning.BaselinePlanDefaultID,
				Name:   "Default Baseline Plan",
				Status: planning.BaselinePlanStatusActive,
				Bindings: planning.BaselineObservationBindings{
					BudgetCashMode:                  planning.BaselineBudgetCashModeLive,
					BindAllActiveInvestmentAccounts: true,
					BindAllActiveLoans:              true,
					BindAllActiveGoals:              true,
					IncomeSource:                    planning.BaselineCashFlowSourceAssumptionOnly,
					ExpenseSource:                   planning.BaselineCashFlowSourceAssumptionOnly,
				},
				Assumptions: planning.BaselinePlanAssumptions{
					AssumptionsReviewedAt:         "2025-10-01",
					MaxAssumptionAgeDays:          180,
					HorizonMonths:                 120,
					ExpectedReturnsBps:            planning.BaselineReturnAssumptions{TaxableBrokerageBps: &brokBps},
					AssumedMonthlyIncome:          usdPtr(t, "10000.00"),
					AssumedMonthlyExpenses:        usdPtr(t, "9000.00"),
					AssumedMonthlyDebtService:     usdPtr(t, "0.00"),
					AssumedMonthlySavingsCapacity: usdPtr(t, "1000.00"),
				},
			},
		}); err != nil {
			t.Fatal(err)
		}

		// Direct EvaluateGoalFeasibility for exact-cent parity verification.
		directFeas, err := h.EvaluateGoalFeasibility(ctx, planning.EvaluateGoalFeasibilityRequest{AsOf: asOf})
		if err != nil {
			t.Fatalf("EvaluateGoalFeasibility: %v", err)
		}
		briefRes, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{AsOf: asOf})
		if err != nil {
			t.Fatalf("OpportunityBrief(DB-native goal_feasibility): %v", err)
		}
		assertBriefCanonicalSectionsAndNoNulls(t, briefRes)
		sec := briefRes.Sections[12]
		if sec.Section != "goal_feasibility" || sec.Status != "ready" || sec.DetailOp != "evaluate-goal-feasibility" {
			t.Fatalf("DB-native goal_feasibility section = %+v, want ready", sec)
		}
		if sec.HeadlineMetric == nil || sec.HeadlineMetric.Kind != "goal_expected_shortfall" {
			t.Fatalf("headlineMetric = %+v, want goal_expected_shortfall", sec.HeadlineMetric)
		}

		byID := map[string]planning.OpportunityItem{}
		for _, opp := range briefRes.Opportunities {
			if opp.Section == "goal_feasibility" {
				byID[opp.ID] = opp
				if opp.PriorityTier != "goal_planning" || opp.PriorityRank != 7 || opp.DetailOp != "evaluate-goal-feasibility" {
					t.Fatalf("unexpected goal_feasibility item metadata: %+v", opp)
				}
			}
		}

		wantIDs := []string{
			"goal_feasibility:shortfall:goal-edu",
			"goal_feasibility:shortfall:goal-home",
			"goal_feasibility:conflict:overallocated_funding_source:investment_account:brok-joint",
			"goal_feasibility:conflict:savings_capacity_deficit:household:monthly_savings_capacity",
			"goal_feasibility:stale_assumptions:default",
		}
		for _, id := range wantIDs {
			if _, ok := byID[id]; !ok {
				t.Fatalf("missing expected deterministic goal_feasibility item %q; got keys %v", id, byID)
			}
		}
		if sec.OpportunityCount != len(wantIDs) {
			t.Fatalf("sections[12].OpportunityCount = %d, want %d", sec.OpportunityCount, len(wantIDs))
		}

		// Verify exact-cent parity against direct EvaluateGoalFeasibility for every goal shortfall.
		for _, g := range directFeas.Goals {
			sf, ok := g.ExpectedShortfall.Value()
			if !ok || sf.Cents() <= 0 {
				continue
			}
			item := byID["goal_feasibility:shortfall:"+g.GoalID]
			got, gOK := item.Metric.Value.Value()
			if !gOK || got != sf {
				t.Fatalf("shortfall parity for %s: brief=%v (%v), direct=%v", g.GoalID, got, gOK, sf)
			}
		}

		// 4. Verify explicit GoalFeasibility subset override (goalIds: ["goal-edu"]) and strict JSON validation.
		subRes, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{
			AsOf: asOf,
			GoalFeasibility: &planning.GoalFeasibilityBriefInput{
				PlanID:  planning.BaselinePlanDefaultID,
				GoalIDs: []string{"goal-edu"},
			},
		})
		if err != nil {
			t.Fatalf("OpportunityBrief(explicit goalFeasibility): %v", err)
		}
		for _, opp := range subRes.Opportunities {
			if opp.ID == "goal_feasibility:shortfall:goal-home" {
				t.Fatalf("explicit goalIds filter unexpectedly emitted goal-home: %+v", opp)
			}
		}

		for _, badRaw := range []string{
			`{"asOf":"2026-06-30","goalFeasibility":{"unknown":true}}`,
			`{"asOf":"2026-06-30","goalFeasibility":{"planId":""}}`,
			`{"asOf":"2026-06-30","goalFeasibility":{"goalIds":[]}}`,
			`{"asOf":"2026-06-30","goalFeasibility":{"assumptionSensitivity":{"returnDeltaBps":9999}}}`,
		} {
			var decoded planning.OpportunityBriefRequest
			if err := json.Unmarshal([]byte(badRaw), &decoded); !errors.Is(err, planning.ErrInvalidInput) {
				t.Fatalf("json.Unmarshal(%s) err = %v, want ErrInvalidInput", badRaw, err)
			}
		}
	})
}

func TestOpportunityBriefTaxYearPositionSection14(t *testing.T) {
	openBriefStores(t, func(t *testing.T, h *planning.Household) {
		ctx := t.Context()
		const asOf = "2026-07-01"

		// 1. Unused household (no active TaxYearPosition, no active OtherAssetPrivateBusiness)
		// -> sections[13] = tax_year_position with status=not_applicable, leaving sections[11]
		// (household_risk) and sections[12] (goal_feasibility) unchanged.
		emptyRes, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{AsOf: asOf})
		if err != nil {
			t.Fatalf("OpportunityBrief(empty): %v", err)
		}
		assertBriefCanonicalSectionsAndNoNulls(t, emptyRes)
		if emptyRes.Sections[11].Section != "household_risk" || emptyRes.Sections[12].Section != "goal_feasibility" {
			t.Fatalf("unexpected sections[11..12]: %q, %q", emptyRes.Sections[11].Section, emptyRes.Sections[12].Section)
		}
		secEmpty := emptyRes.Sections[13]
		if secEmpty.Section != "tax_year_position" || secEmpty.Status != "not_applicable" ||
			secEmpty.OpportunityCount != 0 || secEmpty.HeadlineMetric != nil ||
			secEmpty.DetailOp != "project-tax-year-position" ||
			len(secEmpty.Diagnostics) != 1 || secEmpty.Diagnostics[0].Code != "no_tax_year_position" {
			t.Fatalf("unused tax_year_position section = %+v, want not_applicable/no_tax_year_position", secEmpty)
		}

		// 2. Active TaxYearPosition + PrivateBusinesses:
		// - Federal safe-harbor shortfall = $1,000.00 (priorYearTarget $44,000 - $34,000 W2 - $9,000 est)
		// - Private business cedar-lp: 2025 final endingCapital $125,000.00 vs 2026 estimated beginningCapital $125,000.01 (+$0.01 continuity mismatch + estimated K-1)
		// - Private business oak-llc: missing 2026 K-1
		// - Missing capital-loss carryforwards (omitted carryforwards)
		val1 := planning.USDFromCents(200_000_00)
		for _, oa := range []planning.OtherAsset{
			{ID: "cedar-lp", Name: "Cedar Partners LP", Kind: planning.OtherAssetPrivateBusiness, ValuationUSD: &val1, ValuedAsOf: "2026-01-01"},
			{ID: "oak-llc", Name: "Oak Ventures LLC", Kind: planning.OtherAssetPrivateBusiness, ValuationUSD: &val1, ValuedAsOf: "2026-01-01"},
		} {
			if _, err := h.SaveOtherAsset(ctx, planning.SaveOtherAssetRequest{EffectiveAt: "2025-01-01", Payload: oa}); err != nil {
				t.Fatalf("SaveOtherAsset(%s): %v", oa.ID, err)
			}
		}
		if _, err := h.SavePrivateBusinessK1(ctx, planning.SavePrivateBusinessK1Request{
			EffectiveAt: "2026-03-01",
			Payload: planning.PrivateBusinessK1{
				ID:           "k1-cedar-2025",
				AssetID:      "cedar-lp",
				TaxYear:      2025,
				EntityForm:   planning.PrivateBusinessK1EntityFormPartnership1065,
				Status:       planning.PrivateBusinessK1StatusFinal,
				ActivityType: planning.PrivateBusinessK1ActivityNonPassive,
				CapitalAccount: &planning.PrivateBusinessCapitalAccount{
					Method:           planning.PrivateBusinessCapitalMethodTaxBasis,
					BeginningCapital: planning.USDFromCents(100_000_00),
					Contributions:    planning.USDFromCents(25_000_00),
					EndingCapital:    planning.USDFromCents(125_000_00),
				},
			},
		}); err != nil {
			t.Fatalf("SavePrivateBusinessK1(2025): %v", err)
		}
		k1_2026_env, err := h.SavePrivateBusinessK1(ctx, planning.SavePrivateBusinessK1Request{
			EffectiveAt: "2026-06-15",
			Payload: planning.PrivateBusinessK1{
				ID:           "k1-cedar-2026",
				AssetID:      "cedar-lp",
				TaxYear:      2026,
				EntityForm:   planning.PrivateBusinessK1EntityFormPartnership1065,
				Status:       planning.PrivateBusinessK1StatusEstimated,
				ActivityType: planning.PrivateBusinessK1ActivityNonPassive,
				CapitalAccount: &planning.PrivateBusinessCapitalAccount{
					Method:           planning.PrivateBusinessCapitalMethodTaxBasis,
					BeginningCapital: planning.USDFromCents(125_000_01),
					EndingCapital:    planning.USDFromCents(125_000_01),
				},
			},
		})
		if err != nil {
			t.Fatalf("SavePrivateBusinessK1(2026): %v", err)
		}
		estTax := planning.USDFromCents(52_000_00)
		posEnv, err := h.SaveTaxYearPosition(ctx, planning.SaveTaxYearPositionRequest{
			EffectiveAt: "2026-01-15",
			Payload: planning.TaxYearPosition{
				TaxYear:                        2026,
				FilingStatus:                   planning.TaxYearFilingStatusMarriedJoint,
				EstimatedCurrentYearFederalTax: &estTax,
				PriorYearSafeHarbor: &planning.PriorYearSafeHarborAnchor{
					ReturnFiled: true,
					AGI:         planning.USDFromCents(150_000_01),
					TotalTax:    planning.USDFromCents(40_000_00),
				},
				WithholdingSnapshots: []planning.TaxWithholdingSnapshot{
					{
						ID:           "w2-fed",
						Source:       planning.TaxWithholdingSourceW2,
						Jurisdiction: planning.TaxJurisdictionFederal,
						AsOf:         "2026-06-30",
						TaxWithheld:  planning.USDFromCents(34_000_00),
					},
				},
				EstimatedTaxPayments: []planning.EstimatedTaxPaymentRecord{
					{ID: "q1", Jurisdiction: planning.TaxJurisdictionFederal, Quarter: 1, PaymentDate: "2026-04-15", Amount: planning.USDFromCents(4_500_00)},
					{ID: "q2", Jurisdiction: planning.TaxJurisdictionFederal, Quarter: 2, PaymentDate: "2026-06-15", Amount: planning.USDFromCents(4_500_00)},
				},
			},
		})
		if err != nil {
			t.Fatalf("SaveTaxYearPosition(2026): %v", err)
		}

		mat := planning.USDFromCents(500_00)
		activeRes, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{
			AsOf:                asOf,
			AlertMaterialityUSD: &mat,
		})
		if err != nil {
			t.Fatalf("OpportunityBrief(active): %v", err)
		}
		assertBriefCanonicalSectionsAndNoNulls(t, activeRes)
		sec := activeRes.Sections[13]
		if sec.Section != "tax_year_position" || sec.Status != "incomplete" || sec.DetailOp != "project-tax-year-position" {
			t.Fatalf("active tax_year_position section = %+v, want incomplete", sec)
		}
		if sec.HeadlineMetric == nil || sec.HeadlineMetric.Kind != "tax_year_safe_harbor_shortfall" {
			t.Fatalf("unexpected headlineMetric: %+v", sec.HeadlineMetric)
		}
		if v, ok := sec.HeadlineMetric.Value.Value(); !ok || v.Cents() != 1_000_00 {
			t.Fatalf("headlineMetric value = (%v, %v), want $1,000.00", v, ok)
		}

		byID := make(map[string]planning.OpportunityItem)
		for _, opp := range activeRes.Opportunities {
			if opp.Section == "tax_year_position" {
				byID[opp.ID] = opp
			}
		}
		wantIDs := []string{
			"tax_year_position:safe_harbor_shortfall:2026",
			"tax_year_position:k1_continuity:2026:cedar-lp",
			"tax_year_position:k1_pending:2026:cedar-lp",
			"tax_year_position:k1_pending:2026:oak-llc",
			"tax_year_position:missing_anchors:2026",
		}
		if sec.OpportunityCount != len(wantIDs) || len(byID) != len(wantIDs) {
			t.Fatalf("tax_year_position opportunity count = %d/%d, want %d (items: %+v)", sec.OpportunityCount, len(byID), len(wantIDs), byID)
		}
		for _, id := range wantIDs {
			if _, ok := byID[id]; !ok {
				t.Fatalf("missing expected tax_year_position item %q", id)
			}
		}
		if byID["tax_year_position:safe_harbor_shortfall:2026"].BelowMateriality {
			t.Fatalf("$1,000.00 safe-harbor shortfall should NOT be below $500 materiality")
		}
		if !byID["tax_year_position:k1_continuity:2026:cedar-lp"].BelowMateriality {
			t.Fatalf("+$0.01 K-1 continuity delta should be flagged belowMateriality=true under $500 threshold")
		}

		// 3. QuietMode + ExceptionState snooze + materiality suppression:
		// Snooze oak-llc pending K-1 until 2026-09-01; quietMode suppresses both oak-llc (snooze)
		// and +$0.01 cedar-lp continuity delta (below_materiality), leaving 3 tax_year_position items.
		if _, err := h.SaveExceptionState(ctx, planning.SaveExceptionStateRequest{
			EffectiveAt: asOf,
			Payload: planning.ExceptionState{
				Fingerprint:  "tax_year_position:k1_pending:2026:oak-llc",
				Status:       planning.ExceptionStatusSnoozed,
				SnoozedUntil: "2026-09-01",
				Note:         "Waiting on Oak LLC K-1 extension",
			},
		}); err != nil {
			t.Fatalf("SaveExceptionState: %v", err)
		}
		qm := true
		inc := true
		quietRes, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{
			AsOf:                asOf,
			AlertMaterialityUSD: &mat,
			QuietMode:           &qm,
			IncludeSuppressed:   &inc,
		})
		if err != nil {
			t.Fatalf("OpportunityBrief(quietMode): %v", err)
		}
		if quietRes.Sections[13].OpportunityCount != 3 {
			t.Fatalf("quietMode sections[13].OpportunityCount = %d, want 3", quietRes.Sections[13].OpportunityCount)
		}
		if quietRes.QuietSummary == nil || quietRes.QuietSummary.SuppressedBySnooze != 1 || quietRes.QuietSummary.SuppressedByMateriality != 1 {
			t.Fatalf("unexpected quietSummary: %+v", quietRes.QuietSummary)
		}

		// 4. Complete tax-year position (safe harbor met, explicit $0.00 carryforwards, final K-1s
		// with $0.00 continuity delta) -> status="ready", opportunityCount=0, headlineMetric=$0.00.
		zero := planning.USDFromCents(0)
		if _, err := h.SaveTaxYearPosition(ctx, planning.SaveTaxYearPositionRequest{
			EffectiveAt:      asOf,
			ExpectedRevision: posEnv.Revision,
			Payload: planning.TaxYearPosition{
				TaxYear:                        2026,
				FilingStatus:                   planning.TaxYearFilingStatusMarriedJoint,
				EstimatedCurrentYearFederalTax: &estTax,
				PriorYearSafeHarbor: &planning.PriorYearSafeHarborAnchor{
					ReturnFiled: true,
					AGI:         planning.USDFromCents(150_000_01),
					TotalTax:    planning.USDFromCents(40_000_00),
				},
				Carryforwards: &planning.TaxYearCarryforwards{
					ShortTermCapitalLoss: &zero,
					LongTermCapitalLoss:  &zero,
				},
				WithholdingSnapshots: []planning.TaxWithholdingSnapshot{
					{
						ID:           "w2-fed",
						Source:       planning.TaxWithholdingSourceW2,
						Jurisdiction: planning.TaxJurisdictionFederal,
						AsOf:         "2026-06-30",
						TaxWithheld:  planning.USDFromCents(35_000_00),
					},
				},
				EstimatedTaxPayments: []planning.EstimatedTaxPaymentRecord{
					{ID: "q1", Jurisdiction: planning.TaxJurisdictionFederal, Quarter: 1, PaymentDate: "2026-04-15", Amount: planning.USDFromCents(4_500_00)},
					{ID: "q2", Jurisdiction: planning.TaxJurisdictionFederal, Quarter: 2, PaymentDate: "2026-06-15", Amount: planning.USDFromCents(4_500_00)},
				},
			},
		}); err != nil {
			t.Fatalf("SaveTaxYearPosition(complete): %v", err)
		}
		if _, err := h.SavePrivateBusinessK1(ctx, planning.SavePrivateBusinessK1Request{
			EffectiveAt:      asOf,
			ExpectedRevision: k1_2026_env.Revision,
			Payload: planning.PrivateBusinessK1{
				ID:           "k1-cedar-2026",
				AssetID:      "cedar-lp",
				TaxYear:      2026,
				EntityForm:   planning.PrivateBusinessK1EntityFormPartnership1065,
				Status:       planning.PrivateBusinessK1StatusFinal,
				ActivityType: planning.PrivateBusinessK1ActivityNonPassive,
				CapitalAccount: &planning.PrivateBusinessCapitalAccount{
					Method:           planning.PrivateBusinessCapitalMethodTaxBasis,
					BeginningCapital: planning.USDFromCents(125_000_00),
					EndingCapital:    planning.USDFromCents(125_000_00),
				},
			},
		}); err != nil {
			t.Fatalf("SavePrivateBusinessK1(cedar final): %v", err)
		}
		if _, err := h.SavePrivateBusinessK1(ctx, planning.SavePrivateBusinessK1Request{
			EffectiveAt: asOf,
			Payload: planning.PrivateBusinessK1{
				ID:           "k1-oak-2026",
				AssetID:      "oak-llc",
				TaxYear:      2026,
				EntityForm:   planning.PrivateBusinessK1EntityFormPartnership1065,
				Status:       planning.PrivateBusinessK1StatusFinal,
				ActivityType: planning.PrivateBusinessK1ActivityNonPassive,
			},
		}); err != nil {
			t.Fatalf("SavePrivateBusinessK1(oak final): %v", err)
		}

		readyRes, err := h.OpportunityBrief(ctx, planning.OpportunityBriefRequest{AsOf: asOf})
		if err != nil {
			t.Fatalf("OpportunityBrief(ready): %v", err)
		}
		secReady := readyRes.Sections[13]
		if secReady.Section != "tax_year_position" || secReady.Status != "ready" || secReady.OpportunityCount != 0 {
			t.Fatalf("complete tax_year_position = %+v, want ready with 0 opportunities", secReady)
		}
		if secReady.HeadlineMetric == nil || secReady.HeadlineMetric.Kind != "tax_year_safe_harbor_shortfall" {
			t.Fatalf("ready headlineMetric = %+v", secReady.HeadlineMetric)
		}
		if v, ok := secReady.HeadlineMetric.Value.Value(); !ok || v.Cents() != 0 {
			t.Fatalf("ready headlineMetric value = (%v, %v), want $0.00", v, ok)
		}
	})
}
