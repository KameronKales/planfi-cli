package planning_test

import (
	"errors"
	"path/filepath"
	"slices"
	"testing"

	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/planning"
)

func TestBillVarianceDetectsPriceHikeMissingAndUpcomingBills(t *testing.T) {
	ctx := t.Context()
	h, err := planning.WithStore(memory.New())
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()

	if _, err := h.SetOpeningCash(ctx, "2026-01-01", planning.USDFromCents(100000), ""); err != nil {
		t.Fatal(err)
	}
	for _, entry := range []planning.Entry{
		{ID: "internet", Name: "Fiber Internet", Kind: planning.Expense, Frequency: planning.Monthly, StartDate: "2026-01-05", Category: "utilities", Amount: planning.USDFromCents(6500)},
		{ID: "gym", Name: "City Gym", Kind: planning.Expense, Frequency: planning.Monthly, StartDate: "2026-01-10", Category: "health", Amount: planning.USDFromCents(5000)},
		{ID: "rent", Name: "Rent", Kind: planning.Expense, Frequency: planning.Monthly, StartDate: "2026-01-25", Category: "housing", Amount: planning.USDFromCents(120000)},
	} {
		if _, err := h.SaveEntry(ctx, entry, ""); err != nil {
			t.Fatal(err)
		}
	}

	// Import a bank statement where Fiber Internet posted at $80.00 (+$15.00 hike) and City Gym never posted.
	csv := "Date,Payee,Ref,Amount\n2026-01-05,Fiber Internet Autopay,fit-net-1,-80.00\n"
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

	report, err := h.BillVariance(ctx, planning.BillVarianceRequest{Month: "2026-01", AsOf: "2026-01-15"})
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Items) != 3 {
		t.Fatalf("expected 3 items, got %d: %+v", len(report.Items), report.Items)
	}
	byID := map[string]planning.BillVarianceItem{}
	for _, item := range report.Items {
		byID[item.EntryID] = item
	}
	net := byID["internet"]
	v, ok := net.Variance.Value()
	if net.Status != "amount_changed" || !ok || v.Cents() != 1500 {
		t.Fatalf("expected internet amount_changed +$15.00, got %+v", net)
	}
	if byID["gym"].Status != "missing_past_due" {
		t.Fatalf("expected gym missing_past_due, got %+v", byID["gym"])
	}
	if byID["rent"].Status != "upcoming" {
		t.Fatalf("expected rent upcoming, got %+v", byID["rent"])
	}
	if report.ScheduledTotal.Cents() != 131500 || report.ActualTotal.Cents() != 8000 {
		t.Fatalf("unexpected totals: scheduled=%s actual=%s", report.ScheduledTotal, report.ActualTotal)
	}

	// Splitting the matched internet bill across two categories must not break BillVariance matching.
	sp, err := h.CategorySpending(ctx, planning.CategorySpendingRequest{Month: "2026-01"})
	if err != nil || len(sp.Postings) != 1 {
		t.Fatalf("expected 1 posting, got %+v %v", sp, err)
	}
	if _, err := h.AttributeBankPosting(ctx, planning.AttributeBankPostingRequest{
		Destination: "checking",
		FITID:       sp.Postings[0].FITID,
		Revision:    sp.Postings[0].Revision,
		Allocations: []planning.PostingAllocation{
			{Category: "utilities", Amount: planning.USDFromCents(6000)},
			{Category: "office", Amount: planning.USDFromCents(2000)},
		},
	}); err != nil {
		t.Fatal(err)
	}
	afterSplit, err := h.BillVariance(ctx, planning.BillVarianceRequest{Month: "2026-01", AsOf: "2026-01-15"})
	if err != nil {
		t.Fatal(err)
	}
	if afterSplit.ActualTotal.Cents() != 8000 || afterSplit.ScheduledTotal.Cents() != 131500 {
		t.Fatalf("split matched bill altered bill variance totals: %+v", afterSplit)
	}
	if afterSplit.EvidenceStatus != "partial_month" || afterSplit.BankPostingCount != 1 || afterSplit.LatestPostingDate != "2026-01-05" {
		t.Fatalf("expected partial_month evidence status through 2026-01-05, got %+v", afterSplit)
	}
}

func TestBillVarianceCrossMonthSplitWeeklyAndCompleteness(t *testing.T) {
	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			ctx := t.Context()
			var h *planning.Household
			var err error
			if backend == "memory" {
				h, err = planning.WithStore(memory.New())
			} else {
				requireSQLite(t)
				h, err = planning.Open(ctx, filepath.Join(t.TempDir(), "bill-var.sqlite"))
			}
			if err != nil {
				t.Fatal(err)
			}
			defer h.Close()

			if _, err := h.SetOpeningCash(ctx, "2026-01-01", planning.USDFromCents(500000), ""); err != nil {
				t.Fatal(err)
			}

			// 1. Zero-posting guard: scheduled bills exist, no bank postings -> no_bank_postings.
			for _, entry := range []planning.Entry{
				{ID: "month-end-rent", Name: "Oakwood Rent", Kind: planning.Expense, Frequency: planning.Monthly, StartDate: "2026-01-31", Category: "housing", Amount: planning.USDFromCents(150000)},
				{ID: "weekly-lawn", Name: "Lawn Care", Kind: planning.Expense, Frequency: planning.Weekly, StartDate: "2026-01-04", Category: "home", Amount: planning.USDFromCents(4000)},
				{ID: "quarterly-water", Name: "City Water", Kind: planning.Expense, Frequency: planning.Quarterly, StartDate: "2026-01-15", Category: "utilities", Amount: planning.USDFromCents(9000)},
				{ID: "annual-ins", Name: "Home Insurance", Kind: planning.Expense, Frequency: planning.Annual, StartDate: "2026-01-20", Category: "insurance", Amount: planning.USDFromCents(120000)},
			} {
				if _, err := h.SaveEntry(ctx, entry, ""); err != nil {
					t.Fatal(err)
				}
			}
			noBank, err := h.BillVariance(ctx, planning.BillVarianceRequest{Month: "2026-01", AsOf: "2026-01-25"})
			if err != nil {
				t.Fatal(err)
			}
			if noBank.EvidenceStatus != "no_bank_postings" || noBank.BankPostingCount != 0 || noBank.LatestPostingDate != "" {
				t.Fatalf("expected no_bank_postings, got %+v", noBank)
			}

			// Invalid dateWindowDays rejected at /dateWindowDays.
			neg := -1
			if _, err := h.BillVariance(ctx, planning.BillVarianceRequest{Month: "2026-01", DateWindowDays: &neg}); !errors.Is(err, planning.ErrInvalidInput) {
				t.Fatalf("expected ErrInvalidInput for dateWindowDays=-1, got %v", err)
			} else if ptr, _ := planning.InputPointer(err); ptr != "/dateWindowDays" {
				t.Fatalf("expected /dateWindowDays pointer, got %q", ptr)
			}
			tooBig := 15
			if _, err := h.BillVariance(ctx, planning.BillVarianceRequest{Month: "2026-01", DateWindowDays: &tooBig}); !errors.Is(err, planning.ErrInvalidInput) {
				t.Fatalf("expected ErrInvalidInput for dateWindowDays=15, got %v", err)
			}

			// 2. Record bank postings with:
			// - Jan 31 rent clearing Feb 1 (cross-month boundary!)
			// - Weekly Lawn Care postings on Jan 4, Jan 11, Jan 18, Jan 25
			// - Quarterly City Water on Jan 15 ($95.00, +$5.00 variance)
			// - Annual Home Insurance on Jan 20 ($1,200.00 exact match)
			for _, post := range []planning.ManualPostingRequest{
				{ID: "fit-lawn-1", Destination: "checking", Date: "2026-01-04", Payee: "Lawn Care Service", Amount: planning.USDFromCents(-4000)},
				{ID: "fit-lawn-2", Destination: "checking", Date: "2026-01-11", Payee: "Lawn Care Service", Amount: planning.USDFromCents(-4000)},
				{ID: "fit-water-1", Destination: "checking", Date: "2026-01-15", Payee: "City Water Dept", Amount: planning.USDFromCents(-9500)},
				{ID: "fit-lawn-3", Destination: "checking", Date: "2026-01-18", Payee: "Lawn Care Service", Amount: planning.USDFromCents(-4000)},
				{ID: "fit-ins-1", Destination: "checking", Date: "2026-01-20", Payee: "Home Insurance", Amount: planning.USDFromCents(-120000)},
				{ID: "fit-lawn-4", Destination: "checking", Date: "2026-01-25", Payee: "Lawn Care Service", Amount: planning.USDFromCents(-4000)},
				{ID: "fit-rent-feb1", Destination: "checking", Date: "2026-02-01", Payee: "Oakwood Rent LLC", Amount: planning.USDFromCents(-150000)},
			} {
				if _, err := h.SaveManualPosting(ctx, post); err != nil {
					t.Fatal(err)
				}
			}

			// Default full-month BillVariance (AsOf omitted -> 2026-01-31, cross-month window includes Feb 1).
			rep, err := h.BillVariance(ctx, planning.BillVarianceRequest{Month: "2026-01"})
			if err != nil {
				t.Fatal(err)
			}
			if rep.EvidenceStatus != "complete" {
				t.Fatalf("expected complete evidenceStatus, got %+v", rep)
			}

			byKey := map[string]planning.BillVarianceItem{}
			for _, it := range rep.Items {
				byKey[it.EntryID+"@"+it.ScheduledDate] = it
			}

			// Jan 31 rent matched Feb 1 posting cleanly!
			rent := byKey["month-end-rent@2026-01-31"]
			if rent.Status != "matched" || rent.MatchedFITID != "fit-rent-feb1" || rent.MatchedDate != "2026-02-01" || !slices.Equal(rent.MatchedFITIDs, []string{"fit-rent-feb1"}) {
				t.Fatalf("expected Jan 31 rent matched to Feb 1 posting, got %+v", rent)
			}

			// Annual Home Insurance matched cleanly.
			ins := byKey["annual-ins@2026-01-20"]
			insActual, ok := ins.Actual.Value()
			insVar, _ := ins.Variance.Value()
			if ins.Status != "matched" || !ok || insActual.Cents() != 120000 || insVar.Cents() != 0 || !slices.Equal(ins.MatchedFITIDs, []string{"fit-ins-1"}) {
				t.Fatalf("expected annual-ins matched to $1,200.00, got %+v", ins)
			}

			// Weekly Lawn Care matched all 4 occurrences to their exact respective dates.
			for i, d := range []string{"2026-01-04", "2026-01-11", "2026-01-18", "2026-01-25"} {
				lawn := byKey["weekly-lawn@"+d]
				wantFIT := "fit-lawn-" + string(rune('1'+i))
				if lawn.Status != "matched" || lawn.MatchedFITID != wantFIT {
					t.Fatalf("weekly-lawn@%s = %+v, want matched %s", d, lawn, wantFIT)
				}
			}

			// Quarterly City Water detected +$5.00 variance.
			water := byKey["quarterly-water@2026-01-15"]
			wv, _ := water.Variance.Value()
			if water.Status != "amount_changed" || wv.Cents() != 500 {
				t.Fatalf("expected quarterly-water +$5.00 amount_changed, got %+v", water)
			}
		})
	}
}

func TestBillVarianceSoleCrossMonthUnlinkedEvidenceStatus(t *testing.T) {
	ctx := t.Context()

	// Case A: Jan 31 bill matched to a sole unlinked Feb 1 posting -> bankPostingCount=1, complete.
	h1, err := planning.WithStore(memory.New())
	if err != nil {
		t.Fatal(err)
	}
	defer h1.Close()
	if _, err := h1.SaveEntry(ctx, planning.Entry{
		ID: "rent", Name: "Oakwood Rent", Kind: planning.Expense, Frequency: planning.Once,
		StartDate: "2026-01-31", Amount: planning.USDFromCents(150000),
	}, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := h1.SaveManualPosting(ctx, planning.ManualPostingRequest{
		ID: "rent-feb1", Destination: "checking", Date: "2026-02-01", Payee: "Oakwood Rent LLC", Amount: planning.USDFromCents(-150000),
	}); err != nil {
		t.Fatal(err)
	}
	rep1, err := h1.BillVariance(ctx, planning.BillVarianceRequest{Month: "2026-01"})
	if err != nil {
		t.Fatal(err)
	}
	if rep1.EvidenceStatus != "complete" || rep1.BankPostingCount != 1 || rep1.LatestPostingDate != "2026-02-01" ||
		len(rep1.Items) != 1 || rep1.Items[0].Status != "matched" {
		t.Fatalf("expected complete sole-Feb1 match, got %+v", rep1)
	}

	// Case B: Feb 1 bill clearing early via sole unlinked Jan 31 posting (both omitted and explicit asOf).
	h2, err := planning.WithStore(memory.New())
	if err != nil {
		t.Fatal(err)
	}
	defer h2.Close()
	if _, err := h2.SaveEntry(ctx, planning.Entry{
		ID: "rent-feb", Name: "Oakwood Rent", Kind: planning.Expense, Frequency: planning.Once,
		StartDate: "2026-02-01", Amount: planning.USDFromCents(150000),
	}, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := h2.SaveManualPosting(ctx, planning.ManualPostingRequest{
		ID: "rent-jan31", Destination: "checking", Date: "2026-01-31", Payee: "Oakwood Rent LLC", Amount: planning.USDFromCents(-150000),
	}); err != nil {
		t.Fatal(err)
	}
	for _, req := range []planning.BillVarianceRequest{
		{Month: "2026-02"},
		{Month: "2026-02", AsOf: "2026-02-15"},
	} {
		rep2, err := h2.BillVariance(ctx, req)
		if err != nil {
			t.Fatal(err)
		}
		if rep2.EvidenceStatus != "complete" || rep2.BankPostingCount != 1 || rep2.LatestPostingDate != "2026-01-31" ||
			len(rep2.Items) != 1 || rep2.Items[0].Status != "matched" {
			t.Fatalf("req %+v: expected complete early-Jan31 match, got %+v", req, rep2)
		}
	}
}

func TestBillVarianceMultiMonthCreepUnmatchedRecurringAndParity(t *testing.T) {
	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			ctx := t.Context()
			var h *planning.Household
			var err error
			if backend == "memory" {
				h, err = planning.WithStore(memory.New())
			} else {
				requireSQLite(t)
				h, err = planning.Open(ctx, filepath.Join(t.TempDir(), "bill-var-multi.sqlite"))
			}
			if err != nil {
				t.Fatal(err)
			}
			defer h.Close()

			if _, err := h.SetOpeningCash(ctx, "2026-01-01", planning.USDFromCents(1000000), ""); err != nil {
				t.Fatal(err)
			}

			// Scheduled recurring bills:
			// - music-sub: $12.99/mo -> creeps to $15.99 in Mar (+$3.00/mo, +$36.00/yr)
			// - fiber-net: $80.00/mo -> drops to $65.00 in Mar (-$15.00/mo, -$180.00/yr)
			// - rent: $1,500.00/mo -> flat across all 3 months (must NOT appear in priceDrift)
			for _, entry := range []planning.Entry{
				{ID: "music-sub", Name: "Cloud Music", Kind: planning.Expense, Frequency: planning.Monthly, StartDate: "2026-01-05", Category: "entertainment", Amount: planning.USDFromCents(1299)},
				{ID: "fiber-net", Name: "Fiber Internet", Kind: planning.Expense, Frequency: planning.Monthly, StartDate: "2026-01-10", Category: "utilities", Amount: planning.USDFromCents(8000)},
				{ID: "rent", Name: "Oakwood Rent", Kind: planning.Expense, Frequency: planning.Monthly, StartDate: "2026-01-01", Category: "housing", Amount: planning.USDFromCents(150000)},
			} {
				if _, err := h.SaveEntry(ctx, entry, ""); err != nil {
					t.Fatal(err)
				}
			}

			// Bank postings across 3 months (2026-01 through 2026-03):
			// - Matched bills:
			//   - Cloud Music: $12.99 (Jan), $12.99 (Feb), $15.99 (Mar) -> +$3.00/mo, +$36.00/yr
			//   - Fiber Internet: $80.00 (Jan), $80.00 (Feb), $65.00 (Mar) -> -$15.00/mo, -$180.00/yr
			//   - Oakwood Rent: $1,500.00 (Jan, Feb, Mar) -> no drift
			// - Unscheduled recurring merchant with noisy suffixes:
			//   - StreamFlix: $14.99 (Jan), $14.99 (Feb), $17.99 (Mar) -> avg $15.99, annual $191.88
			// - Single-month repeated merchant (2x in Jan only) -> must NOT surface in unmatchedRecurring
			// - Multi-month income/credit -> must NOT surface in unmatchedRecurring
			for _, post := range []planning.ManualPostingRequest{
				{ID: "fit-rent-1", Destination: "checking", Date: "2026-01-01", Payee: "Oakwood Rent", Amount: planning.USDFromCents(-150000)},
				{ID: "fit-music-1", Destination: "checking", Date: "2026-01-05", Payee: "Cloud Music Autopay", Amount: planning.USDFromCents(-1299)},
				{ID: "fit-net-1", Destination: "checking", Date: "2026-01-10", Payee: "Fiber Internet", Amount: planning.USDFromCents(-8000)},
				{ID: "fit-sf-1", Destination: "checking", Date: "2026-01-15", Payee: "STREAMFLIX #1042", Amount: planning.USDFromCents(-1499)},
				{ID: "fit-coffee-1", Destination: "checking", Date: "2026-01-18", Payee: "Corner Coffee", Amount: planning.USDFromCents(-650)},
				{ID: "fit-coffee-2", Destination: "checking", Date: "2026-01-25", Payee: "Corner Coffee", Amount: planning.USDFromCents(-650)},
				{ID: "fit-credit-1", Destination: "checking", Date: "2026-01-20", Payee: "Cashback Credit", Amount: planning.USDFromCents(2500)},

				{ID: "fit-rent-2", Destination: "checking", Date: "2026-02-01", Payee: "Oakwood Rent", Amount: planning.USDFromCents(-150000)},
				{ID: "fit-music-2", Destination: "checking", Date: "2026-02-05", Payee: "Cloud Music Autopay", Amount: planning.USDFromCents(-1299)},
				{ID: "fit-net-2", Destination: "checking", Date: "2026-02-10", Payee: "Fiber Internet", Amount: planning.USDFromCents(-8000)},
				{ID: "fit-sf-2", Destination: "checking", Date: "2026-02-15", Payee: "StreamFlix #2091", Amount: planning.USDFromCents(-1499)},
				{ID: "fit-credit-2", Destination: "checking", Date: "2026-02-20", Payee: "Cashback Credit", Amount: planning.USDFromCents(2500)},

				{ID: "fit-rent-3", Destination: "checking", Date: "2026-03-01", Payee: "Oakwood Rent", Amount: planning.USDFromCents(-150000)},
				{ID: "fit-music-3", Destination: "checking", Date: "2026-03-05", Payee: "Cloud Music Autopay", Amount: planning.USDFromCents(-1599)},
				{ID: "fit-net-3", Destination: "checking", Date: "2026-03-10", Payee: "Fiber Internet", Amount: planning.USDFromCents(-6500)},
				{ID: "fit-sf-3", Destination: "checking", Date: "2026-03-15", Payee: "StreamFlix 03/15", Amount: planning.USDFromCents(-1799)},
				{ID: "fit-credit-3", Destination: "checking", Date: "2026-03-20", Payee: "Cashback Credit", Amount: planning.USDFromCents(2500)},
			} {
				if _, err := h.SaveManualPosting(ctx, post); err != nil {
					t.Fatal(err)
				}
			}

			// 1. Single-month backward compatibility: omitting throughMonth == explicit throughMonth==month.
			singleOmitted, err := h.BillVariance(ctx, planning.BillVarianceRequest{Month: "2026-01"})
			if err != nil {
				t.Fatal(err)
			}
			singleExplicit, err := h.BillVariance(ctx, planning.BillVarianceRequest{Month: "2026-01", ThroughMonth: "2026-01"})
			if err != nil {
				t.Fatal(err)
			}
			if singleOmitted.Month != "2026-01" || singleOmitted.ThroughMonth != "2026-01" ||
				len(singleOmitted.Items) != 3 || len(singleOmitted.UnmatchedRecurring) != 0 || len(singleOmitted.PriceDrift) != 0 {
				t.Fatalf("unexpected single-month report: %+v", singleOmitted)
			}
			if singleOmitted.ScheduledTotal != singleExplicit.ScheduledTotal ||
				singleOmitted.ActualTotal != singleExplicit.ActualTotal ||
				singleOmitted.EvidenceStatus != singleExplicit.EvidenceStatus ||
				singleOmitted.BankPostingCount != singleExplicit.BankPostingCount ||
				len(singleOmitted.Items) != len(singleExplicit.Items) {
				t.Fatalf("single-month parity mismatch: omitted=%+v explicit=%+v", singleOmitted, singleExplicit)
			}

			// 2. Multi-month report (2026-01 through 2026-03).
			multi, err := h.BillVariance(ctx, planning.BillVarianceRequest{Month: "2026-01", ThroughMonth: "2026-03"})
			if err != nil {
				t.Fatal(err)
			}
			if multi.Month != "2026-01" || multi.ThroughMonth != "2026-03" || multi.AsOf != "2026-03-31" {
				t.Fatalf("unexpected multi-month range metadata: %+v", multi)
			}
			if multi.EvidenceStatus != "complete" || len(multi.Items) != 9 {
				t.Fatalf("expected 9 matched items with complete status, got status=%s items=%d", multi.EvidenceStatus, len(multi.Items))
			}

			// Verify unmatchedRecurring[]: only StreamFlix (3 distinct months, normalized from #1042/#2091/03/15).
			if len(multi.UnmatchedRecurring) != 1 {
				t.Fatalf("expected 1 unmatched recurring merchant, got %+v", multi.UnmatchedRecurring)
			}
			sf := multi.UnmatchedRecurring[0]
			if sf.Merchant != "StreamFlix" || sf.Occurrences != 3 || sf.LatestDate != "2026-03-15" ||
				sf.LatestAmount.Cents() != 1799 || sf.AverageAmount.Cents() != 1599 ||
				sf.EstimatedAnnualCost.Cents() != 19188 ||
				!slices.Equal(sf.FITIDs, []string{"fit-sf-1", "fit-sf-2", "fit-sf-3"}) {
				t.Fatalf("unexpected StreamFlix unmatchedRecurring entry: %+v", sf)
			}

			// Verify priceDrift[]: sorted by abs(annualizedImpact) desc -> fiber-net (-$180/yr), then music-sub (+$36/yr).
			if len(multi.PriceDrift) != 2 {
				t.Fatalf("expected 2 priceDrift entries (flat rent excluded), got %+v", multi.PriceDrift)
			}
			netDrift := multi.PriceDrift[0]
			if netDrift.EntryID != "fiber-net" || netDrift.Frequency != "monthly" || netDrift.Occurrences != 3 ||
				netDrift.FirstDate != "2026-01-10" || netDrift.FirstAmount.Cents() != 8000 ||
				netDrift.LatestDate != "2026-03-10" || netDrift.LatestAmount.Cents() != 6500 ||
				netDrift.MonthlyDelta.Cents() != -1500 || netDrift.AnnualizedImpact.Cents() != -18000 {
				t.Fatalf("unexpected fiber-net priceDrift: %+v", netDrift)
			}
			musicDrift := multi.PriceDrift[1]
			if musicDrift.EntryID != "music-sub" || musicDrift.Frequency != "monthly" || musicDrift.Occurrences != 3 ||
				musicDrift.FirstDate != "2026-01-05" || musicDrift.FirstAmount.Cents() != 1299 ||
				musicDrift.LatestDate != "2026-03-05" || musicDrift.LatestAmount.Cents() != 1599 ||
				musicDrift.MonthlyDelta.Cents() != 300 || musicDrift.AnnualizedImpact.Cents() != 3600 {
				t.Fatalf("unexpected music-sub priceDrift: %+v", musicDrift)
			}

			// 3. Validation boundaries for throughMonth.
			for _, bad := range []string{"2025-12", "2027-01", "2026-13", "not-a-month"} {
				if _, err := h.BillVariance(ctx, planning.BillVarianceRequest{Month: "2026-01", ThroughMonth: bad}); !errors.Is(err, planning.ErrInvalidInput) {
					t.Fatalf("throughMonth=%q: expected ErrInvalidInput, got %v", bad, err)
				} else if ptr, _ := planning.InputPointer(err); ptr != "/throughMonth" {
					t.Fatalf("throughMonth=%q: expected /throughMonth pointer, got %q", bad, ptr)
				}
			}
			// 12-month inclusive span (2026-01 through 2026-12) is allowed.
			if rep12, err := h.BillVariance(ctx, planning.BillVarianceRequest{Month: "2026-01", ThroughMonth: "2026-12"}); err != nil {
				t.Fatalf("12-month range should succeed, got %v", err)
			} else if rep12.ThroughMonth != "2026-12" {
				t.Fatalf("expected throughMonth=2026-12, got %+v", rep12.ThroughMonth)
			}
		})
	}
}
