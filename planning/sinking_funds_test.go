package planning_test

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/planning"
)

func newSinkingFundMemoryHousehold(t *testing.T) *planning.Household {
	t.Helper()
	h, err := planning.WithStore(memory.New())
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func mustBalanceValue(t *testing.T, label string, b planning.Balance) planning.USD {
	t.Helper()
	v, ok := b.Value()
	if !ok {
		t.Fatalf("%s: expected known balance, got unknown", label)
	}
	return v
}

func mustBalanceUnknown(t *testing.T, label string, b planning.Balance) {
	t.Helper()
	if v, ok := b.Value(); ok {
		t.Fatalf("%s: expected unknown balance, got known %s", label, v.String())
	}
}

func TestSinkingFundTargetsAC1PartialYearCatchUp(t *testing.T) {
	ctx := context.Background()
	h := newSinkingFundMemoryHousehold(t)

	if _, err := h.SetOpeningCash(ctx, "2026-04-01", planning.USDFromCents(100000), ""); err != nil {
		t.Fatal(err)
	}
	if _, err := h.SaveEntry(ctx, planning.Entry{
		ID:        "auto-insurance",
		Name:      "Auto Insurance",
		Kind:      "expense",
		Category:  "insurance",
		Amount:    planning.USDFromCents(120000),
		Frequency: "annual",
		StartDate: "2026-07-01",
	}, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := h.MoveCategoryFunds(ctx, planning.CategoryMove{
		ID:     "seed-ins",
		Date:   "2026-04-01",
		To:     "insurance",
		Amount: planning.USDFromCents(20000),
	}); err != nil {
		t.Fatal(err)
	}

	res, err := h.SinkingFundTargets(ctx, planning.SinkingFundTargetsRequest{
		Date: "2026-04-01",
	})
	if err != nil {
		t.Fatalf("SinkingFundTargets: %v", err)
	}
	if res.Completeness != "complete" || len(res.MissingInputs) != 0 {
		t.Fatalf("expected complete with no missing inputs, got %+v", res)
	}
	if res.HorizonMonths != 12 || res.HorizonThrough != "2027-04-01" {
		t.Fatalf("unexpected horizon: months=%d through=%s", res.HorizonMonths, res.HorizonThrough)
	}
	if res.TotalSteadyStateMonthly.Cents() != 10000 {
		t.Fatalf("totalSteadyStateMonthly=%d, want 10000", res.TotalSteadyStateMonthly.Cents())
	}
	if got := mustBalanceValue(t, "totalShortfallNow", res.TotalShortfallNow).Cents(); got != 0 {
		t.Fatalf("totalShortfallNow=%d, want 0", got)
	}
	if len(res.Items) != 1 {
		t.Fatalf("expected 1 item, got %d", len(res.Items))
	}
	item := res.Items[0]
	if item.BillID != "auto-insurance" || item.CycleMonths != 12 || item.Opportunities != 3 {
		t.Fatalf("unexpected item metadata: %+v", item)
	}
	if item.SteadyStateMonthly.Cents() != 10000 {
		t.Fatalf("steadyStateMonthly=%d, want 10000", item.SteadyStateMonthly.Cents())
	}
	if got := mustBalanceValue(t, "reserved", item.Reserved).Cents(); got != 20000 {
		t.Fatalf("reserved=%d, want 20000", got)
	}
	if got := mustBalanceValue(t, "remaining", item.Remaining).Cents(); got != 100000 {
		t.Fatalf("remaining=%d, want 100000", got)
	}
	if got := mustBalanceValue(t, "requiredThisMonth", item.RequiredThisMonth).Cents(); got != 33334 {
		t.Fatalf("requiredThisMonth=%d, want 33334", got)
	}
	if got := mustBalanceValue(t, "catchUpDelta", item.CatchUpDelta).Cents(); got != 23334 {
		t.Fatalf("catchUpDelta=%d, want 23334", got)
	}
	if item.Status != "catch_up_needed" {
		t.Fatalf("status=%q, want catch_up_needed", item.Status)
	}
	if len(res.Alerts) != 1 {
		t.Fatalf("expected 1 alert, got %+v", res.Alerts)
	}
	alert := res.Alerts[0]
	if alert.Kind != "catch_up_spike" || alert.Severity != "warning" || alert.BillID != "auto-insurance" || alert.Category != "insurance" {
		t.Fatalf("unexpected alert: %+v", alert)
	}
	if got := mustBalanceValue(t, "alert.amount", alert.Amount).Cents(); got != 23334 {
		t.Fatalf("alert.amount=%d, want 23334", got)
	}
}

func TestSinkingFundTargetsAC2SharedCategoryConservation(t *testing.T) {
	ctx := context.Background()
	h := newSinkingFundMemoryHousehold(t)

	if _, err := h.SetOpeningCash(ctx, "2026-04-01", planning.USDFromCents(200000), ""); err != nil {
		t.Fatal(err)
	}
	for _, entry := range []planning.Entry{
		{ID: "ins-spring", Name: "Spring Insurance", Kind: "expense", Category: "insurance", Amount: planning.USDFromCents(60000), Frequency: "annual", StartDate: "2026-05-01"},
		{ID: "ins-fall", Name: "Fall Insurance", Kind: "expense", Category: "insurance", Amount: planning.USDFromCents(60000), Frequency: "annual", StartDate: "2026-11-01"},
	} {
		if _, err := h.SaveEntry(ctx, entry, ""); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := h.MoveCategoryFunds(ctx, planning.CategoryMove{
		ID:     "seed-ins",
		Date:   "2026-04-01",
		To:     "insurance",
		Amount: planning.USDFromCents(80000),
	}); err != nil {
		t.Fatal(err)
	}

	res, err := h.SinkingFundTargets(ctx, planning.SinkingFundTargetsRequest{Date: "2026-04-01"})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Items) != 2 {
		t.Fatalf("expected 2 items, got %d", len(res.Items))
	}
	spring, fall := res.Items[0], res.Items[1]
	if spring.BillID != "ins-spring" || fall.BillID != "ins-fall" {
		t.Fatalf("unexpected sort order: %s, %s", spring.BillID, fall.BillID)
	}
	if got := mustBalanceValue(t, "spring.reserved", spring.Reserved).Cents(); got != 60000 {
		t.Fatalf("spring.reserved=%d, want 60000", got)
	}
	if got := mustBalanceValue(t, "spring.remaining", spring.Remaining).Cents(); got != 0 {
		t.Fatalf("spring.remaining=%d, want 0", got)
	}
	if spring.Status != "funded" {
		t.Fatalf("spring.status=%q, want funded", spring.Status)
	}
	if got := mustBalanceValue(t, "fall.reserved", fall.Reserved).Cents(); got != 20000 {
		t.Fatalf("fall.reserved=%d, want 20000", got)
	}
	if got := mustBalanceValue(t, "fall.remaining", fall.Remaining).Cents(); got != 40000 {
		t.Fatalf("fall.remaining=%d, want 40000", got)
	}
	if fall.Opportunities != 7 {
		t.Fatalf("fall.opportunities=%d, want 7", fall.Opportunities)
	}
	if got := mustBalanceValue(t, "fall.requiredThisMonth", fall.RequiredThisMonth).Cents(); got != 5715 {
		t.Fatalf("fall.requiredThisMonth=%d, want 5715", got)
	}
	if got := mustBalanceValue(t, "totalReserved", res.TotalReserved).Cents(); got != 80000 {
		t.Fatalf("totalReserved=%d, want 80000 (no double-counting)", got)
	}
}

func TestSinkingFundTargetsAC3BillOverridesAndZeroSkip(t *testing.T) {
	ctx := context.Background()
	h := newSinkingFundMemoryHousehold(t)

	if _, err := h.SetOpeningCash(ctx, "2026-04-01", planning.USDFromCents(200000), ""); err != nil {
		t.Fatal(err)
	}
	hoaRev, err := h.SaveEntry(ctx, planning.Entry{
		ID:        "hoa-dues",
		Name:      "HOA Dues",
		Kind:      "expense",
		Category:  "hoa",
		Amount:    planning.USDFromCents(30000),
		Frequency: "quarterly",
		StartDate: "2026-06-01",
	}, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.SetBillOverride(ctx, planning.BillOverrideRequest{
		ID:       "hoa-dues",
		Month:    "2026-06",
		Amount:   new(planning.USDFromCents(36000)),
		Revision: hoaRev,
	}); err != nil {
		t.Fatal(err)
	}

	skipRev, err := h.SaveEntry(ctx, planning.Entry{
		ID:        "pest-control",
		Name:      "Pest Control",
		Kind:      "expense",
		Category:  "home",
		Amount:    planning.USDFromCents(15000),
		Frequency: "quarterly",
		StartDate: "2026-05-01",
	}, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.SetBillOverride(ctx, planning.BillOverrideRequest{
		ID:       "pest-control",
		Month:    "2026-05",
		Amount:   new(planning.USDFromCents(0)),
		Revision: skipRev,
	}); err != nil {
		t.Fatal(err)
	}

	res, err := h.SinkingFundTargets(ctx, planning.SinkingFundTargetsRequest{Date: "2026-04-01"})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Items) != 2 {
		t.Fatalf("expected 2 items, got %d", len(res.Items))
	}
	hoa := res.Items[0]
	if hoa.BillID != "hoa-dues" || !hoa.Overridden || hoa.UsualAmount.Cents() != 30000 || hoa.NextAmount.Cents() != 36000 || hoa.SteadyStateMonthly.Cents() != 10000 {
		t.Fatalf("unexpected overridden hoa item: %+v", hoa)
	}
	if got := mustBalanceValue(t, "hoa.remaining", hoa.Remaining).Cents(); got != 36000 {
		t.Fatalf("hoa.remaining=%d, want 36000", got)
	}
	if got := mustBalanceValue(t, "hoa.requiredThisMonth", hoa.RequiredThisMonth).Cents(); got != 18000 {
		t.Fatalf("hoa.requiredThisMonth=%d, want 18000", got)
	}

	pest := res.Items[1]
	if pest.BillID != "pest-control" || pest.NextDueDate != "2026-08-01" || pest.Overridden || pest.NextAmount.Cents() != 15000 {
		t.Fatalf("expected $0-overridden 2026-05 skipped to 2026-08-01, got %+v", pest)
	}

	// Narrow horizon (2 months -> through 2026-06-01) should omit pest-control because 2026-05 is $0 and 2026-08 is outside horizon.
	narrow, err := h.SinkingFundTargets(ctx, planning.SinkingFundTargetsRequest{
		Date:          "2026-04-01",
		HorizonMonths: intPtr(2),
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(narrow.Items) != 1 || narrow.Items[0].BillID != "hoa-dues" {
		t.Fatalf("expected only hoa-dues within 2-month horizon, got %+v", narrow.Items)
	}
}

func TestSinkingFundTargetsAC4ImminentAndUnassignedShortfall(t *testing.T) {
	ctx := context.Background()
	h := newSinkingFundMemoryHousehold(t)

	// Cash = $500.00; $100.00 in taxes, $150.00 in groceries => availableToAssign = $250.00.
	if _, err := h.SetOpeningCash(ctx, "2026-04-01", planning.USDFromCents(50000), ""); err != nil {
		t.Fatal(err)
	}
	if _, err := h.SaveEntry(ctx, planning.Entry{
		ID:        "property-tax",
		Name:      "Property Tax",
		Kind:      "expense",
		Category:  "taxes",
		Amount:    planning.USDFromCents(50000),
		Frequency: "annual",
		StartDate: "2026-04-20",
	}, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := h.MoveCategoryFunds(ctx, planning.CategoryMove{
		ID:     "seed-tax",
		Date:   "2026-04-01",
		To:     "taxes",
		Amount: planning.USDFromCents(10000),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.MoveCategoryFunds(ctx, planning.CategoryMove{
		ID:     "seed-groc",
		Date:   "2026-04-01",
		To:     "groceries",
		Amount: planning.USDFromCents(15000),
	}); err != nil {
		t.Fatal(err)
	}

	res, err := h.SinkingFundTargets(ctx, planning.SinkingFundTargetsRequest{Date: "2026-04-05"})
	if err != nil {
		t.Fatal(err)
	}
	if got := mustBalanceValue(t, "availableToAssign", res.AvailableToAssign).Cents(); got != 25000 {
		t.Fatalf("availableToAssign=%d, want 25000", got)
	}
	if len(res.Items) != 1 {
		t.Fatalf("expected 1 item, got %d", len(res.Items))
	}
	item := res.Items[0]
	if item.Opportunities != 1 || item.Status != "imminent_shortfall" {
		t.Fatalf("unexpected item status/opps: %+v", item)
	}
	if got := mustBalanceValue(t, "requiredThisMonth", item.RequiredThisMonth).Cents(); got != 40000 {
		t.Fatalf("requiredThisMonth=%d, want 40000", got)
	}
	if got := mustBalanceValue(t, "totalShortfallNow", res.TotalShortfallNow).Cents(); got != 15000 {
		t.Fatalf("totalShortfallNow=%d, want 15000", got)
	}
	if len(res.Alerts) != 2 {
		t.Fatalf("expected 2 high alerts, got %+v", res.Alerts)
	}
	if res.Alerts[0].Kind != "unassigned_shortfall" || res.Alerts[0].Severity != "high" ||
		mustBalanceValue(t, "alert0.amount", res.Alerts[0].Amount).Cents() != 15000 {
		t.Fatalf("unexpected alert[0]: %+v", res.Alerts[0])
	}
	if res.Alerts[1].Kind != "imminent_shortfall" || res.Alerts[1].Severity != "high" ||
		mustBalanceValue(t, "alert1.amount", res.Alerts[1].Amount).Cents() != 40000 {
		t.Fatalf("unexpected alert[1]: %+v", res.Alerts[1])
	}
}

func TestSinkingFundTargetsAC5ZeroDeficitCommittedAndUncategorized(t *testing.T) {
	ctx := context.Background()
	h := newSinkingFundMemoryHousehold(t)

	if _, err := h.SetOpeningCash(ctx, "2026-04-01", planning.USDFromCents(500000), ""); err != nil {
		t.Fatal(err)
	}
	// 1. Categorized bill with never-funded category -> known $0.00 reserved.
	if _, err := h.SaveEntry(ctx, planning.Entry{
		ID:        "domain-renewal",
		Name:      "Domain Renewal",
		Kind:      "expense",
		Category:  "tech",
		Amount:    planning.USDFromCents(12000),
		Frequency: "annual",
		StartDate: "2027-04-01",
	}, ""); err != nil {
		t.Fatal(err)
	}
	// 2. Negative category balance -$50.00 (via a $50 expense in auto on 2026-04-01) on a $1,200.00 bill -> reserved -$50, remaining $1,250.
	if _, err := h.SaveEntry(ctx, planning.Entry{
		ID:        "oil-change",
		Name:      "Oil Change",
		Kind:      "expense",
		Category:  "auto",
		Amount:    planning.USDFromCents(5000),
		Frequency: "once",
		StartDate: "2026-04-01",
	}, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := h.SaveEntry(ctx, planning.Entry{
		ID:        "auto-policy",
		Name:      "Auto Policy",
		Kind:      "expense",
		Category:  "auto",
		Amount:    planning.USDFromCents(120000),
		Frequency: "annual",
		StartDate: "2026-10-01",
	}, ""); err != nil {
		t.Fatal(err)
	}
	// 3. Future-dated EnvelopeMove covering a bill -> covered_by_commitments.
	if _, err := h.SaveEntry(ctx, planning.Entry{
		ID:        "annual-club",
		Name:      "Annual Club",
		Kind:      "expense",
		Category:  "club",
		Amount:    planning.USDFromCents(24000),
		Frequency: "annual",
		StartDate: "2026-08-01",
	}, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := h.MoveCategoryFunds(ctx, planning.CategoryMove{
		ID:     "future-club",
		Date:   "2026-05-01",
		To:     "club",
		Amount: planning.USDFromCents(24000),
	}); err != nil {
		t.Fatal(err)
	}
	// 4. Uncategorized annual bill -> reserved $0.00 + uncategorized_bill (info).
	if _, err := h.SaveEntry(ctx, planning.Entry{
		ID:        "mystery-fee",
		Name:      "Mystery Fee",
		Kind:      "expense",
		Amount:    planning.USDFromCents(100000),
		Frequency: "annual",
		StartDate: "2027-04-01",
	}, ""); err != nil {
		t.Fatal(err)
	}

	res, err := h.SinkingFundTargets(ctx, planning.SinkingFundTargetsRequest{Date: "2026-04-01"})
	if err != nil {
		t.Fatal(err)
	}
	byID := map[string]planning.SinkingFundItem{}
	for _, item := range res.Items {
		byID[item.BillID] = item
	}

	// Never-funded category: known $0.00, on_track (12 opportunities for $120 -> $10/mo == $10/mo steady-state).
	dom := byID["domain-renewal"]
	if got := mustBalanceValue(t, "dom.reserved", dom.Reserved).Cents(); got != 0 {
		t.Fatalf("dom.reserved=%d, want 0", got)
	}
	if dom.Status != "on_track" {
		t.Fatalf("dom.status=%q, want on_track", dom.Status)
	}

	// Deficit category: -$50.00 reserved, $1,250.00 remaining.
	auto := byID["auto-policy"]
	if got := mustBalanceValue(t, "auto.reserved", auto.Reserved).Cents(); got != -5000 {
		t.Fatalf("auto.reserved=%d, want -5000", got)
	}
	if got := mustBalanceValue(t, "auto.remaining", auto.Remaining).Cents(); got != 125000 {
		t.Fatalf("auto.remaining=%d, want 125000", got)
	}

	// Covered by future commitments.
	club := byID["annual-club"]
	if got := mustBalanceValue(t, "club.committedNet", club.CommittedNet).Cents(); got != 24000 {
		t.Fatalf("club.committedNet=%d, want 24000", got)
	}
	if club.Status != "covered_by_commitments" {
		t.Fatalf("club.status=%q, want covered_by_commitments", club.Status)
	}

	// Uncategorized bill: ceil(100000/12) = 8334 ($83.34), reserved $0, info alert.
	mystery := byID["mystery-fee"]
	if mystery.SteadyStateMonthly.Cents() != 8334 {
		t.Fatalf("mystery.steadyStateMonthly=%d, want 8334", mystery.SteadyStateMonthly.Cents())
	}
	if got := mustBalanceValue(t, "mystery.reserved", mystery.Reserved).Cents(); got != 0 {
		t.Fatalf("mystery.reserved=%d, want 0", got)
	}
	var foundUncat bool
	for _, a := range res.Alerts {
		if a.Kind == "uncategorized_bill" && a.BillID == "mystery-fee" && a.Severity == "info" {
			foundUncat = true
			if got := mustBalanceValue(t, "uncat.amount", a.Amount).Cents(); got != 100000 {
				t.Fatalf("uncat.amount=%d, want 100000", got)
			}
		}
	}
	if !foundUncat {
		t.Fatalf("expected uncategorized_bill alert, got %+v", res.Alerts)
	}
}

func TestSinkingFundTargetsAC6PartialCompleteness(t *testing.T) {
	ctx := context.Background()
	h := newSinkingFundMemoryHousehold(t)

	if _, err := h.SaveEntry(ctx, planning.Entry{
		ID:        "auto-insurance",
		Name:      "Auto Insurance",
		Kind:      "expense",
		Category:  "insurance",
		Amount:    planning.USDFromCents(120000),
		Frequency: "annual",
		StartDate: "2026-07-01",
	}, ""); err != nil {
		t.Fatal(err)
	}

	// 1. No opening cash recorded.
	res, err := h.SinkingFundTargets(ctx, planning.SinkingFundTargetsRequest{Date: "2026-04-01"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Completeness != "partial" || len(res.MissingInputs) != 1 || res.MissingInputs[0] != "opening_cash" {
		t.Fatalf("expected partial with opening_cash, got %+v", res)
	}
	if res.TotalSteadyStateMonthly.Cents() != 10000 {
		t.Fatalf("totalSteadyStateMonthly=%d, want 10000", res.TotalSteadyStateMonthly.Cents())
	}
	mustBalanceUnknown(t, "cash", res.Cash)
	mustBalanceUnknown(t, "cardPaymentReserve", res.CardPaymentReserve)
	mustBalanceUnknown(t, "unassigned", res.Unassigned)
	mustBalanceUnknown(t, "availableToAssign", res.AvailableToAssign)
	mustBalanceUnknown(t, "totalReserved", res.TotalReserved)
	mustBalanceUnknown(t, "totalRemaining", res.TotalRemaining)
	mustBalanceUnknown(t, "totalRequiredThisMonth", res.TotalRequiredThisMonth)
	mustBalanceUnknown(t, "totalShortfallNow", res.TotalShortfallNow)
	if len(res.Items) != 1 || res.Items[0].Status != "cash_unavailable" {
		t.Fatalf("expected cash_unavailable item, got %+v", res.Items)
	}
	mustBalanceUnknown(t, "item.reserved", res.Items[0].Reserved)
	mustBalanceUnknown(t, "item.committedNet", res.Items[0].CommittedNet)
	mustBalanceUnknown(t, "item.remaining", res.Items[0].Remaining)
	mustBalanceUnknown(t, "item.requiredThisMonth", res.Items[0].RequiredThisMonth)
	mustBalanceUnknown(t, "item.catchUpDelta", res.Items[0].CatchUpDelta)

	// 2. Date before opening cash -> opening_cash; date > 10 years after opening cash -> cash_coverage.
	if _, err := h.SetOpeningCash(ctx, "2026-05-01", planning.USDFromCents(100000), ""); err != nil {
		t.Fatal(err)
	}
	beforeRes, err := h.SinkingFundTargets(ctx, planning.SinkingFundTargetsRequest{Date: "2026-04-01"})
	if err != nil {
		t.Fatal(err)
	}
	if beforeRes.Completeness != "partial" || len(beforeRes.MissingInputs) != 1 || beforeRes.MissingInputs[0] != "opening_cash" {
		t.Fatalf("expected opening_cash before opening date, got %+v", beforeRes)
	}
	beyondRes, err := h.SinkingFundTargets(ctx, planning.SinkingFundTargetsRequest{Date: "2040-04-01"})
	if err != nil {
		t.Fatal(err)
	}
	if beyondRes.Completeness != "partial" || len(beyondRes.MissingInputs) != 1 || beyondRes.MissingInputs[0] != "cash_coverage" {
		t.Fatalf("expected cash_coverage beyond 10-year horizon, got %+v", beyondRes)
	}
}

func TestSinkingFundTargetsAC7FilteringWeekdayAndEmpty(t *testing.T) {
	ctx := context.Background()
	h := newSinkingFundMemoryHousehold(t)
	if _, err := h.SetOpeningCash(ctx, "2026-04-01", planning.USDFromCents(100000), ""); err != nil {
		t.Fatal(err)
	}

	// Empty household -> empty slices, $0.00 steady-state, no error.
	emptyRes, err := h.SinkingFundTargets(ctx, planning.SinkingFundTargetsRequest{Date: "2026-04-01"})
	if err != nil {
		t.Fatal(err)
	}
	if len(emptyRes.Items) != 0 || len(emptyRes.Alerts) != 0 || emptyRes.TotalSteadyStateMonthly.Cents() != 0 {
		t.Fatalf("unexpected empty result: %+v", emptyRes)
	}

	// Add excluded schedules + 1 qualifying annual bill with nextWeekday (2026-07-04 is Saturday -> 2026-07-06 Monday).
	entries := []planning.Entry{
		{ID: "paycheck", Name: "Paycheck", Kind: "income", Amount: planning.USDFromCents(500000), Frequency: "annual", StartDate: "2026-06-01"},
		{ID: "rent", Name: "Rent", Kind: "expense", Category: "housing", Amount: planning.USDFromCents(200000), Frequency: "monthly", StartDate: "2026-04-01"},
		{ID: "groceries-wk", Name: "Groceries", Kind: "expense", Category: "food", Amount: planning.USDFromCents(15000), Frequency: "weekly", StartDate: "2026-04-01"},
		{ID: "one-off", Name: "One Off", Kind: "expense", Category: "misc", Amount: planning.USDFromCents(30000), Frequency: "once", StartDate: "2026-05-01"},
		{ID: "expired-sub", Name: "Expired Sub", Kind: "expense", Category: "subs", Amount: planning.USDFromCents(12000), Frequency: "annual", StartDate: "2025-01-01", EndDate: "2026-03-01"},
		{ID: "weekend-bill", Name: "Weekend Annual", Kind: "expense", Category: "subs", Amount: planning.USDFromCents(24000), Frequency: "annual", StartDate: "2026-07-04", NextWeekday: true},
	}
	for _, e := range entries {
		if _, err := h.SaveEntry(ctx, e, ""); err != nil {
			t.Fatal(err)
		}
	}

	res, err := h.SinkingFundTargets(ctx, planning.SinkingFundTargetsRequest{Date: "2026-04-01"})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Items) != 1 || res.Items[0].BillID != "weekend-bill" || res.Items[0].NextDueDate != "2026-07-06" {
		t.Fatalf("expected only weekend-bill rolled to 2026-07-06, got %+v", res.Items)
	}
}

func TestSinkingFundTargetsAC8ValidationAndReadOnlySQLite(t *testing.T) {
	ctx := context.Background()
	seed := func(t *testing.T, h *planning.Household) {
		t.Helper()
		if _, err := h.SetOpeningCash(ctx, "2026-04-01", planning.USDFromCents(100000), ""); err != nil {
			t.Fatal(err)
		}
		if _, err := h.SaveEntry(ctx, planning.Entry{
			ID:        "auto-insurance",
			Name:      "Auto Insurance",
			Kind:      "expense",
			Category:  "insurance",
			Amount:    planning.USDFromCents(120000),
			Frequency: "annual",
			StartDate: "2026-07-01",
		}, ""); err != nil {
			t.Fatal(err)
		}
	}
	assertReadOnlyAndValidation := func(t *testing.T, ro *planning.Household) {
		t.Helper()
		res, err := ro.SinkingFundTargets(ctx, planning.SinkingFundTargetsRequest{Date: "2026-04-01"})
		if err != nil {
			t.Fatalf("SinkingFundTargets on read-only store: %v", err)
		}
		if res.Completeness != "complete" || len(res.Items) != 1 {
			t.Fatalf("unexpected read-only result: %+v", res)
		}

		for _, bad := range []planning.SinkingFundTargetsRequest{
			{Date: ""},
			{Date: "not-a-date"},
			{Date: "1899-12-31"},
			{Date: "2200-01-01"},
			{Date: "2026-04-01", HorizonMonths: intPtr(0)},
			{Date: "2026-04-01", HorizonMonths: intPtr(37)},
		} {
			_, err := ro.SinkingFundTargets(ctx, bad)
			if !errors.Is(err, planning.ErrInvalidInput) {
				t.Errorf("expected invalid_input for %+v, got %v", bad, err)
			}
		}
	}

	t.Run("memory_read_only", func(t *testing.T) {
		store := memory.New()
		h, err := planning.WithStore(store)
		if err != nil {
			t.Fatal(err)
		}
		seed(t, h)
		ro, err := planning.WithReadOnlyStore(store)
		if err != nil {
			t.Fatalf("WithReadOnlyStore: %v", err)
		}
		defer ro.Close()
		assertReadOnlyAndValidation(t, ro)
	})

	t.Run("sqlite_read_only", func(t *testing.T) {
		requireSQLite(t)
		dbPath := filepath.Join(t.TempDir(), "sinking-funds.sqlite")
		h, err := planning.Open(ctx, dbPath)
		if err != nil {
			t.Fatal(err)
		}
		seed(t, h)
		if err := h.Close(); err != nil {
			t.Fatal(err)
		}

		ro, err := planning.OpenReadOnly(ctx, dbPath)
		if err != nil {
			t.Fatalf("OpenReadOnly: %v", err)
		}
		defer ro.Close()
		assertReadOnlyAndValidation(t, ro)
	})
}
